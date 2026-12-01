import type { ComputerApi, ComputerSnapshot, ComputerStatus } from "./api.ts"

/**
 * One open Computer panel's traffic: status and picture reads, the person's
 * control lease, and input aimed at the picture on screen.
 *
 * Reads run one at a time — the next starts only after the last settled and
 * at least `intervalMs` later — so a slow machine is never asked twice. Every
 * read carries a number; an answer older than one already shown is dropped,
 * and so is a picture whose snapshot epoch went backwards.
 */

export const MIN_POLL_MS = 1000
export const RENEW_MS = 10_000

export type LiveState = {
  status: ComputerStatus | null
  snapshot: ComputerSnapshot | null
  readError: unknown
  controlEpoch: number
  actError: unknown
  busy: boolean
}

export type LiveTimers = {
  set(fn: () => void, ms: number): unknown
  clear(handle: unknown): void
}

const realTimers: LiveTimers = { set: (fn, ms) => setTimeout(fn, ms), clear: (h) => clearTimeout(h as ReturnType<typeof setTimeout>) }

export class ComputerLive {
  state: LiveState = { status: null, snapshot: null, readError: null, controlEpoch: 0, actError: null, busy: false }
  private readonly api: ComputerApi
  private readonly panelID: string
  private readonly onChange: (state: LiveState) => void
  private readonly timers: LiveTimers
  private readonly intervalMs: number
  private seq = 0
  private shown = 0
  private inFlight = false
  private visible = true
  private closed = false
  private pollTimer: unknown = null
  private renewTimer: unknown = null

  constructor(api: ComputerApi, panelID: string, onChange: (state: LiveState) => void, options: { timers?: LiveTimers; intervalMs?: number } = {}) {
    this.api = api
    this.panelID = panelID
    this.onChange = onChange
    this.timers = options.timers ?? realTimers
    this.intervalMs = Math.max(MIN_POLL_MS, options.intervalMs ?? 1500)
  }

  private set(patch: Partial<LiveState>) {
    this.state = { ...this.state, ...patch }
    if (!this.closed) this.onChange(this.state)
  }

  /** Read once now unless a read is already out. */
  async poll(): Promise<void> {
    if (this.inFlight || this.closed) return
    this.inFlight = true
    const mine = ++this.seq
    try {
      const status = await this.api.status()
      let snapshot = this.state.snapshot
      let snapError: unknown = null
      if (status.enabled && !status.stopped) {
        try {
          const next = await this.api.snapshot(this.panelID)
          if (!snapshot || next.snapshot_epoch >= snapshot.snapshot_epoch) snapshot = next
        } catch (error) { snapError = error }
      }
      if (mine < this.shown) return
      this.shown = mine
      this.set({ status, snapshot, readError: snapError })
    } catch (error) {
      if (mine >= this.shown) { this.shown = mine; this.set({ readError: error }) }
    } finally {
      this.inFlight = false
      this.schedule()
    }
  }

  private schedule() {
    if (this.closed || !this.visible || this.pollTimer !== null) return
    this.pollTimer = this.timers.set(() => { this.pollTimer = null; void this.poll() }, this.intervalMs)
  }

  start() { void this.poll() }

  setVisible(visible: boolean) {
    this.visible = visible
    if (!visible && this.pollTimer !== null) { this.timers.clear(this.pollTimer); this.pollTimer = null }
    if (visible && !this.inFlight) void this.poll()
  }

  private async act<T>(run: () => Promise<T>): Promise<T | undefined> {
    this.set({ busy: true, actError: null })
    try {
      return await run()
    } catch (error) {
      this.set({ actError: error })
      return undefined
    } finally {
      this.set({ busy: false })
    }
  }

  async takeOver(): Promise<boolean> {
    const res = await this.act(() => this.api.control("takeover", this.panelID))
    const epoch = res?.control?.control_epoch ?? 0
    if (!epoch) return false
    this.set({ controlEpoch: epoch })
    this.renewLater()
    void this.poll()
    return true
  }

  private renewLater() {
    if (this.renewTimer !== null) this.timers.clear(this.renewTimer)
    this.renewTimer = this.timers.set(async () => {
      this.renewTimer = null
      const epoch = this.state.controlEpoch
      if (!epoch || this.closed) return
      try {
        const res = await this.api.control("renew", this.panelID, epoch)
        if (res.control?.control_epoch) this.set({ controlEpoch: res.control.control_epoch })
        this.renewLater()
      } catch (error) {
        this.set({ controlEpoch: 0, actError: error })
      }
    }, RENEW_MS)
  }

  async handBack(): Promise<void> {
    const epoch = this.state.controlEpoch
    if (!epoch) return
    if (this.renewTimer !== null) { this.timers.clear(this.renewTimer); this.renewTimer = null }
    this.set({ controlEpoch: 0 })
    await this.act(() => this.api.control("handback", this.panelID, epoch))
  }

  /** One input aimed at the picture on screen; refused locally without control or a picture. */
  async input(tool: string, args: Record<string, unknown>): Promise<boolean> {
    const epoch = this.state.controlEpoch, shot = this.state.snapshot
    if (!epoch || !shot) return false
    const ok = await this.act(async () => { await this.api.input(this.panelID, epoch, shot.snapshot_epoch, tool, args); return true })
    void this.poll()
    return ok === true
  }

  async stop() { await this.act(() => this.api.stop()); void this.poll() }
  async resume() { await this.act(() => this.api.resume()); void this.poll() }

  /** Stop reading and, when this panel holds the computer, hand it back. */
  async close(): Promise<void> {
    if (this.pollTimer !== null) { this.timers.clear(this.pollTimer); this.pollTimer = null }
    const epoch = this.state.controlEpoch
    if (this.renewTimer !== null) { this.timers.clear(this.renewTimer); this.renewTimer = null }
    this.closed = true
    if (epoch) {
      try { await this.api.control("handback", this.panelID, epoch) } catch { /* the lease expires on its own */ }
    }
  }
}

/** A point on the shown picture, in the picture's own pixels. */
export function pictureClick(clientX: number, clientY: number, rect: { left: number; top: number; width: number; height: number }, shot: { width: number; height: number }): { x: number; y: number } {
  const x = Math.round(((clientX - rect.left) / Math.max(1, rect.width)) * shot.width)
  const y = Math.round(((clientY - rect.top) / Math.max(1, rect.height)) * shot.height)
  return { x: Math.min(shot.width, Math.max(0, x)), y: Math.min(shot.height, Math.max(0, y)) }
}

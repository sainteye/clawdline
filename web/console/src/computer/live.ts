import { ComputerRefusal, refusalCode, type ComputerApi, type ComputerSnapshot, type ComputerStatus } from "./api.ts"

/** One open panel's reads and lease. Only input from a current frame may reach the computer. */
export const MIN_POLL_MS = 1000
export const RENEW_MS = 10_000

export type LiveState = {
  status: ComputerStatus | null
  snapshot: ComputerSnapshot | null
  readError: unknown
  fresh: boolean
  controlEpoch: number
  actError: unknown
  busy: boolean
  stopped: boolean
  stopping: boolean
  stopError: unknown
  closing: boolean
  handingBack: boolean
  handbackError: unknown
}

export type LiveTimers = {
  set(fn: () => void, ms: number): unknown
  clear(handle: unknown): void
}

const realTimers: LiveTimers = { set: (fn, ms) => setTimeout(fn, ms), clear: (h) => clearTimeout(h as ReturnType<typeof setTimeout>) }

export function canSendInput(s: LiveState): boolean {
  return !!(s.controlEpoch && s.snapshot && s.fresh && !s.busy && !s.stopping && !s.stopped && !s.closing)
}

export class ComputerLive {
  state: LiveState = {
    status: null, snapshot: null, readError: null, fresh: false, controlEpoch: 0, actError: null, busy: false,
    stopped: false, stopping: false, stopError: null, closing: false, handingBack: false, handbackError: null,
  }
  private readonly api: ComputerApi
  private readonly panelID: string
  private readonly onChange: (state: LiveState) => void
  private readonly timers: LiveTimers
  private readonly intervalMs: number
  private readVersion = 0
  private controlVersion = 0
  private inFlight = false
  private refreshPending = false
  private visible = true
  private closed = false
  private pollTimer: unknown = null
  private renewTimer: unknown = null
  private takeover: Promise<boolean> | null = null
  private handback: Promise<boolean> | null = null
  private handbackEpoch = 0

  constructor(api: ComputerApi, panelID: string, onChange: (state: LiveState) => void, options: { timers?: LiveTimers; intervalMs?: number } = {}) {
    this.api = api
    this.panelID = panelID
    this.onChange = onChange
    this.timers = options.timers ?? realTimers
    this.intervalMs = Math.max(MIN_POLL_MS, options.intervalMs ?? 1500)
  }

  private set(patch: Partial<LiveState>) {
    this.state = { ...this.state, ...patch }
    this.onChange(this.state)
  }

  /** Read one frame at a time. A status can invalidate input before the frame arrives. */
  async poll(): Promise<void> {
    if (this.inFlight || this.closed || !this.visible || this.state.stopping) return
    this.inFlight = true
    this.refreshPending = false
    this.clearTimer("pollTimer")
    const version = this.readVersion
    const current = () => version === this.readVersion && !this.closed && this.visible
    try {
      const status = await this.api.status()
      if (!current()) return
      if (status.stopped) { this.confirmStopped(status); return }
      this.set({ status, stopped: false })
      if (this.state.controlEpoch) {
        if (status.human?.panel_id !== this.panelID || status.human.control_epoch !== this.state.controlEpoch) this.dropControl()
        else if (!status.enabled || status.quarantined) void this.handBack()
      }
      if (!status.enabled) {
        this.set({ snapshot: null, fresh: false, readError: null })
        return
      }
      const next = await this.api.snapshot(this.panelID)
      if (!current()) return
      if (this.state.snapshot && next.snapshot_epoch < this.state.snapshot.snapshot_epoch) {
        throw new ComputerRefusal("computer_target_stale", 409, "")
      }
      this.set({ snapshot: next, fresh: !this.state.busy, readError: null })
    } catch (error) {
      if (!current()) return
      if (refusalCode(error) === "computer_stopped") this.confirmStopped()
      else this.set({ fresh: false, readError: error })
    } finally {
      this.inFlight = false
      if (this.refreshPending) void this.poll()
      else this.schedule()
    }
  }

  private refresh() {
    this.readVersion++
    this.refreshPending = true
    void this.poll()
  }

  private schedule() {
    if (this.closed || !this.visible || this.state.stopping || this.pollTimer !== null) return
    this.pollTimer = this.timers.set(() => { this.pollTimer = null; void this.poll() }, this.intervalMs)
  }

  private clearTimer(timer: "pollTimer" | "renewTimer") {
    if (this[timer] !== null) this.timers.clear(this[timer])
    this[timer] = null
  }

  start() { void this.poll() }

  setVisible(visible: boolean) {
    if (visible === this.visible) return
    this.visible = visible
    if (visible) { this.refresh(); return }
    this.readVersion++
    this.controlVersion++
    this.clearTimer("pollTimer")
    this.set({ fresh: false })
    void this.handBack()
  }

  private async act<T>(run: () => Promise<T>): Promise<T | undefined> {
    this.set({ busy: true, actError: null })
    try {
      return await run()
    } catch (error) {
      if (refusalCode(error) === "computer_stopped") this.confirmStopped()
      else if (!this.closed && !this.state.stopping) this.set({ actError: error })
      return undefined
    } finally {
      this.set({ busy: false })
    }
  }

  takeOver(): Promise<boolean> {
    const s = this.state
    if (this.closed || !this.visible || this.takeover || s.busy || s.stopping || s.stopped || !s.status?.enabled ||
      s.status.quarantined || s.controlEpoch || this.handbackEpoch) return Promise.resolve(false)
    const version = this.controlVersion
    this.takeover = this.acquire(version).finally(() => { this.takeover = null })
    return this.takeover
  }

  private async acquire(version: number): Promise<boolean> {
    const res = await this.act(() => this.api.control("takeover", this.panelID))
    const epoch = res?.control?.control_epoch ?? 0
    if (!epoch) return false
    if (version !== this.controlVersion || this.closed || this.state.stopped || this.state.stopping) {
      await this.release(epoch)
      return false
    }
    this.set({ controlEpoch: epoch, fresh: false })
    this.renewLater(epoch)
    this.refresh()
    return true
  }

  private renewLater(epoch: number) {
    this.clearTimer("renewTimer")
    this.renewTimer = this.timers.set(async () => {
      this.renewTimer = null
      if (this.closed || this.state.controlEpoch !== epoch) return
      try {
        await this.api.control("renew", this.panelID, epoch)
        if (!this.closed && this.state.controlEpoch === epoch) this.renewLater(epoch)
      } catch (error) {
        if (this.state.controlEpoch !== epoch) return
        this.set({ actError: error })
        await this.handBack()
      }
    }, RENEW_MS)
  }

  private dropControl() {
    this.clearTimer("renewTimer")
    this.set({ controlEpoch: 0, fresh: false })
  }

  handBack(): Promise<boolean> {
    return this.release(this.state.controlEpoch || this.handbackEpoch)
  }

  private release(epoch: number): Promise<boolean> {
    if (this.handback) return this.handback
    if (!epoch) return Promise.resolve(true)
    this.handbackEpoch = epoch
    this.dropControl()
    this.set({ handingBack: true, handbackError: null })
    this.handback = this.api.control("handback", this.panelID, epoch).catch((error: unknown) => {
      // The named lease is already gone if it expired or another panel now holds control.
      if (["computer_epoch_mismatch", "computer_person_controlling"].includes(refusalCode(error))) return
      this.set({ handbackError: error })
    }).then(() => {
      if (this.state.handbackError) return false
      this.handbackEpoch = 0
      this.refresh()
      return true
    }).finally(() => {
      this.handback = null
      this.set({ handingBack: false })
    })
    return this.handback
  }

  async input(tool: string, args: Record<string, unknown>): Promise<boolean> {
    const { controlEpoch, snapshot } = this.state
    if (!this.visible || !snapshot || !canSendInput(this.state)) return false
    this.set({ fresh: false })
    const ok = await this.act(async () => {
      await this.api.input(this.panelID, controlEpoch, snapshot.snapshot_epoch, tool, args)
      return true
    })
    this.refresh()
    return ok === true
  }

  private confirmStopped(status = this.state.status) {
    const epoch = this.state.controlEpoch
    this.controlVersion++
    this.clearTimer("renewTimer")
    const actError = this.state.stopped ? this.state.actError : null
    this.set({ status, stopped: true, snapshot: null, fresh: false, controlEpoch: 0, readError: null, actError })
    if (epoch) void this.release(epoch)
  }

  async stop() {
    if (this.state.stopping || this.state.stopped) return
    this.controlVersion++
    this.readVersion++
    this.clearTimer("pollTimer")
    this.set({ stopping: true, stopError: null, fresh: false })
    try {
      await this.api.stop()
      this.confirmStopped()
    } catch (error) {
      this.set({ stopError: error })
    } finally {
      this.set({ stopping: false })
      this.refresh()
    }
  }

  async resume() {
    if (this.closed || this.state.busy || !this.state.stopped) return
    this.readVersion++
    const ok = await this.act(async () => { await this.api.resume(); return true })
    if (ok) this.set({ stopped: false })
    this.refresh()
  }

  /** Reset a driver quarantined after a fault and resume; the next read shows whether it took. */
  async clearQuarantine(): Promise<boolean> {
    if (this.closed || this.state.busy || this.state.stopping || !this.state.status?.quarantined) return false
    this.readVersion++
    const ok = await this.act(async () => { await this.api.resume({ clearQuarantine: true }); return true })
    if (ok && this.state.status) this.set({ status: { ...this.state.status, quarantined: false, stopped: false }, stopped: false })
    this.refresh()
    return ok === true
  }

  /** Stop renewal immediately. An in-flight takeover owns cleanup of its late epoch. */
  async close(): Promise<boolean> {
    this.closed = true
    this.clearTimer("pollTimer")
    this.clearTimer("renewTimer")
    this.set({ closing: true, fresh: false })
    const pending = this.takeover
    if (pending) {
      await pending
      return !this.state.handbackError
    }
    return this.handBack()
  }
}

/** Whether a picture has real dimensions, so points and an aspect ratio can be taken from it. */
export function hasSize(shot: { width: number; height: number } | null | undefined): shot is { width: number; height: number } {
  return !!shot && shot.width > 0 && shot.height > 0
}

/** Project only pointer clicks into picture pixels. A keyboard-synthesized click has detail zero. */
export function pictureClick(event: { detail: number; clientX: number; clientY: number }, rect: { left: number; top: number; width: number; height: number }, shot: { width: number; height: number }): { x: number; y: number } | null {
  if (event.detail <= 0 || rect.width <= 0 || rect.height <= 0 || shot.width <= 0 || shot.height <= 0) return null
  const x = Math.round(((event.clientX - rect.left) / rect.width) * shot.width)
  const y = Math.round(((event.clientY - rect.top) / rect.height) * shot.height)
  return { x: Math.min(shot.width - 1, Math.max(0, x)), y: Math.min(shot.height - 1, Math.max(0, y)) }
}

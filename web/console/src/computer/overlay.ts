import { refusalCode, type ComputerApi, type ComputerApprovalDecision, type ComputerPreview, type ComputerStatus } from "./api.ts"
import type { LiveTimers } from "./live.ts"

/** The global overlay's reads: fast while an agent holds the computer, awaits approval, or a person took over; slower while idle; backed off after 401/403/404. */
export const ACTIVE_POLL_MS = 1000
export const IDLE_POLL_MS = 5000
export const DENIED_POLL_MS = 60_000

export type OverlayPreview = Extract<ComputerPreview, { available: true }>

export type OverlayState = {
  status: ComputerStatus | null
  preview: OverlayPreview | null
  deciding: boolean
  decideError: unknown
  stopping: boolean
  stopError: unknown
  collapsed: boolean
}

const realTimers: LiveTimers = { set: (fn, ms) => setTimeout(fn, ms), clear: (h) => clearTimeout(h as ReturnType<typeof setTimeout>) }

export function overlayPollDelay(status: ComputerStatus | null, now = Date.now()): number {
  if (!status) return IDLE_POLL_MS
  if (status.holder || status.pending_approval || status.human || (status.waiters ?? 0) > 0) {
    return ACTIVE_POLL_MS
  }
  if (status.approved_until) {
    const until = Date.parse(status.approved_until)
    if (Number.isFinite(until) && until > now) return ACTIVE_POLL_MS
  }
  return IDLE_POLL_MS
}

/** True when the desktop app shell owns the floating overlay for this local machine. */
export function nativeOverlayHandles(machine: { remote: boolean }, scope: { __clawdlineNativeComputerOverlay?: boolean } = globalThis as { __clawdlineNativeComputerOverlay?: boolean }): boolean {
  return !machine.remote && scope.__clawdlineNativeComputerOverlay === true
}

/** True when a status refusal is terminal for this viewer/daemon and background polling should stop. */
export function terminalOverlayError(error: unknown): boolean {
  const status = (error as { status?: unknown } | null)?.status
  return status === 401 || status === 403 || status === 404
}

/** Background reads stay silent when this viewer may not read, the daemon is older, or it is offline. */
export function quietOverlayError(error: unknown): boolean {
  const status = (error as { status?: unknown } | null)?.status
  return refusalCode(error) === "computer_unreachable" || status === 0 || terminalOverlayError(error)
}

/** One machine's approval request and floating picture. A new machine gets a new instance. */
export class ComputerOverlay {
  state: OverlayState = { status: null, preview: null, deciding: false, decideError: null, stopping: false, stopError: null, collapsed: false }
  private readonly api: ComputerApi
  private readonly onChange: (state: OverlayState) => void
  private readonly timers: LiveTimers
  private timer: unknown = null
  private inFlight = false
  private visible = true
  private closed = false
  private denied = false
  private previewSeq = 0
  private previewInFlightSeq = 0
  private previewInFlightToken = 0
  private previewReqCounter = 0
  private generation = 0

  constructor(api: ComputerApi, onChange: (state: OverlayState) => void, options: { timers?: LiveTimers } = {}) {
    this.api = api
    this.onChange = onChange
    this.timers = options.timers ?? realTimers
  }

  private set(patch: Partial<OverlayState>) {
    if (this.closed) return
    this.state = { ...this.state, ...patch }
    this.onChange(this.state)
  }

  start() { void this.poll() }

  async poll(): Promise<void> {
    if (this.closed || this.inFlight || !this.visible) return
    this.inFlight = true
    this.clearTimer()
    const generation = this.generation
    try {
      const status = await this.api.status()
      if (this.closed || generation !== this.generation) return
      this.denied = false
      this.apply(status)
    } catch (error) {
      // Background polling never toasts. A missing, unauthorized or offline route means no overlay;
      // any other failure keeps the last status so a single hiccup does not flash the dialog away.
      if (generation === this.generation) {
        if (terminalOverlayError(error)) {
          this.denied = true
        }
        if (quietOverlayError(error)) {
          this.generation++
          this.previewSeq = 0
          this.previewInFlightSeq = 0
          this.previewInFlightToken = 0
          this.set({ status: null, preview: null })
        }
      }
    } finally {
      this.inFlight = false
      this.schedule()
    }
  }

  /** Take one status: clear what no longer applies and fetch a newer picture once per sequence. */
  apply(status: ComputerStatus) {
    const prior = this.state.status?.pending_approval?.id
    const priorHolderId = this.state.status?.holder?.id
    const nextHolderId = status.holder?.id
    const pending = status.pending_approval ?? null
    const patch: Partial<OverlayState> = { status }
    if (pending?.id !== prior) patch.decideError = null
    if (!status.holder || status.stopped || (priorHolderId && nextHolderId !== priorHolderId)) {
      patch.preview = null
      this.previewSeq = 0
      this.previewInFlightSeq = 0
      this.previewInFlightToken = 0
      this.generation++
    }
    this.set(patch)
    const seq = status.last_view?.seq ?? 0
    if (status.holder && !status.stopped && !pending && !this.state.collapsed && seq > this.previewSeq && seq !== this.previewInFlightSeq) {
      void this.fetchPreview(seq)
    }
  }

  private async fetchPreview(seq: number) {
    const token = ++this.previewReqCounter
    this.previewInFlightSeq = seq
    this.previewInFlightToken = token
    const generation = this.generation
    try {
      const preview = await this.api.preview()
      if (this.closed || generation !== this.generation || this.previewInFlightToken !== token) return
      if (preview.available && preview.seq >= seq && preview.seq > this.previewSeq) {
        this.previewSeq = preview.seq
        this.set({ preview })
      }
    } catch {
      // The next status with a newer sequence asks again.
    } finally {
      if (this.previewInFlightToken === token) {
        this.previewInFlightSeq = 0
        this.previewInFlightToken = 0
      }
    }
  }

  async decide(decision: ComputerApprovalDecision): Promise<boolean> {
    const pending = this.state.status?.pending_approval
    if (!pending || this.state.deciding || this.closed) return false
    this.set({ deciding: true, decideError: null })
    try {
      await this.api.decideApproval(pending.id, decision)
      const status = this.state.status
      if (status?.pending_approval?.id === pending.id) this.set({ status: { ...status, pending_approval: null } })
      return true
    } catch (error) {
      this.set({ decideError: error })
      return false
    } finally {
      this.set({ deciding: false })
      void this.poll()
    }
  }

  async stop(): Promise<boolean> {
    if (this.state.stopping || this.closed) return false
    this.generation++
    this.previewSeq = 0
    this.previewInFlightSeq = 0
    this.previewInFlightToken = 0
    this.set({ stopping: true, stopError: null, preview: null })
    try {
      await this.api.stop()
      const status = this.state.status
      if (status) this.set({ status: { ...status, stopped: true, holder: undefined, pending_approval: null } })
      return true
    } catch (error) {
      this.set({ stopError: error })
      return false
    } finally {
      this.set({ stopping: false })
      void this.poll()
    }
  }

  setCollapsed(collapsed: boolean) {
    this.set({ collapsed })
    if (!collapsed && this.state.status) this.apply(this.state.status)
  }

  setVisible(visible: boolean) {
    if (visible === this.visible) return
    this.visible = visible
    if (visible) void this.poll()
    else this.clearTimer()
  }

  close() {
    this.closed = true
    this.generation++
    this.clearTimer()
  }

  private schedule() {
    if (this.closed || !this.visible || this.timer !== null) return
    const delay = this.denied ? DENIED_POLL_MS : overlayPollDelay(this.state.status)
    this.timer = this.timers.set(() => { this.timer = null; void this.poll() }, delay)
  }

  private clearTimer() {
    if (this.timer !== null) this.timers.clear(this.timer)
    this.timer = null
  }
}

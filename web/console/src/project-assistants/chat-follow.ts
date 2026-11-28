import type {SourceClient} from "./client"
import {PushedEventFallbackMs} from "./chat-push"

/** One held events request per open chat. Explicit reads preempt that wait. */
export class ChatFollow {
  private next = false
  private waiting: AbortController | undefined
  private retryAfter = 0

  constructor(private readonly source: Pick<SourceClient,"canFollowView">) {}

  interrupt() {
    this.next = false
    this.waiting?.abort()
  }

  schedule(delay: number, snapshot: boolean, start: () => void) {
    const follow = !snapshot && delay > 0 && this.source.canFollowView?.() === true && performance.now() >= this.retryAfter
    return setTimeout(() => {
      this.next = follow
      start()
    }, follow ? 0 : delay)
  }

  take(control: AbortController, snapshot: boolean) {
    const follow = this.next && !snapshot
    this.next = false
    this.waiting = follow ? control : undefined
    return follow
  }

  failed(control: AbortController): boolean {
    if (this.waiting !== control) return false
    this.retryAfter = performance.now() + PushedEventFallbackMs
    return true
  }

  release(control: AbortController) {
    if (this.waiting === control) this.waiting = undefined
  }
}

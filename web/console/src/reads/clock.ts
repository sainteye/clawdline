/*
 * One timer per pace for every relative time on screen, without React.
 *
 * A component that shows "3 minutes ago" or a running stopwatch only needs to
 * render again when the time it shows changes. Before this module each such
 * component started its own `setInterval`, so a roster of forty Bots ran forty
 * one-minute timers, and each of them kept ticking while the tab was hidden.
 *
 * A `SharedClock` runs one timer for each interval that somebody is watching,
 * stops it when the last watcher leaves, and does not tick while the page is
 * hidden: the value jumps to the present when the page is seen again. `useNow`
 * (`reads/hooks.ts`) binds it with `useSyncExternalStore`.
 */
import type { Visibility } from "../poll.ts"

interface Pace {
  value: number
  watchers: Set<() => void>
  timer: unknown
}

export interface ClockOptions {
  now?: () => number
  visibility?: Visibility
  setTimer?: (fn: () => void, ms: number) => unknown
  clearTimer?: (handle: unknown) => void
}

export class SharedClock {
  private readonly paces = new Map<number, Pace>()
  private readonly now: () => number
  private readonly visibility: Visibility | undefined
  private readonly setTimer: (fn: () => void, ms: number) => unknown
  private readonly clearTimer: (handle: unknown) => void
  private unwatchVisibility: (() => void) | null = null

  constructor(o: ClockOptions = {}) {
    this.now = o.now ?? Date.now
    this.visibility = o.visibility
    // effect-exception(timer): This is the shared clock behind useNow and useEvery; every component clock runs on it.
    this.setTimer = o.setTimer ?? ((fn, ms) => setInterval(fn, ms))
    this.clearTimer = o.clearTimer ?? ((handle) => clearInterval(handle as ReturnType<typeof setInterval>))
  }

  /**
   * The time at the last tick of `ms`. With nobody watching, the value is
   * brought to the present once it is a whole interval old, so a component
   * mounting long after the last watcher left does not start from an old
   * time; between those, repeated calls return the same number, which is what
   * `useSyncExternalStore` requires of a snapshot.
   */
  read(ms: number): number {
    const pace = this.pace(ms)
    if (pace.timer === null && this.now() - pace.value >= ms) pace.value = this.now()
    return pace.value
  }

  /** Watch `ms`; `fn` runs after each tick. Returns the way to stop watching. */
  watch(ms: number, fn: () => void): () => void {
    const pace = this.pace(ms)
    pace.watchers.add(fn)
    if (!this.unwatchVisibility && this.visibility) this.unwatchVisibility = this.visibility.subscribe(() => this.visibilityChanged())
    this.run(ms, pace)
    return () => {
      pace.watchers.delete(fn)
      if (pace.watchers.size) return
      this.halt(pace)
      this.paces.delete(ms)
      if (!this.paces.size) {
        this.unwatchVisibility?.()
        this.unwatchVisibility = null
      }
    }
  }

  /** Paces with a live timer, for tests: one per interval watched, not one per watcher. */
  running(): number {
    let n = 0
    for (const pace of this.paces.values()) if (pace.timer !== null) n++
    return n
  }

  private pace(ms: number): Pace {
    let pace = this.paces.get(ms)
    if (!pace) {
      pace = { value: this.now(), watchers: new Set(), timer: null }
      this.paces.set(ms, pace)
    }
    return pace
  }

  private run(ms: number, pace: Pace): void {
    if (pace.timer !== null || !pace.watchers.size || this.visibility?.hidden()) return
    pace.timer = this.setTimer(() => this.tick(pace), ms)
  }

  private halt(pace: Pace): void {
    if (pace.timer !== null) this.clearTimer(pace.timer)
    pace.timer = null
  }

  private tick(pace: Pace): void {
    pace.value = this.now()
    for (const fn of [...pace.watchers]) fn()
  }

  private visibilityChanged(): void {
    const hidden = this.visibility?.hidden()
    for (const [ms, pace] of this.paces) {
      if (hidden) {
        this.halt(pace)
        continue
      }
      if (pace.timer !== null) continue
      this.tick(pace)
      this.run(ms, pace)
    }
  }
}

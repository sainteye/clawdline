/*
 * A read keyed by what it reads, where the newest ask wins, without React.
 *
 * The hand-written version of this was an effect with an `AbortController`,
 * a `tick` state that a refresh bumped, and a second effect whose
 * `setInterval` bumped it again. Each copy had to remember to check
 * `signal.aborted` before every `setState`, to skip the timer while the page
 * was hidden, and to keep both dependency lists in step. `KeyedRead` holds
 * those rules once, so they can be proved under `node --test`; `useRead`
 * (`reads/hooks.ts`) is this plus a `useState`.
 *
 * - A new key, a refresh, or a stop aborts the read that is out. An answer
 *   that arrives after its read was replaced is dropped, so a slow answer for
 *   the previous key can never overwrite the current one.
 * - With `everyMs`, the next read is made that long after the last one
 *   settled. Nothing is read while the page is hidden; a read that came due
 *   then is made once when the page is seen again.
 * - A null key reads nothing and says so (`idle`).
 * - `replace` shows what a write answered as the current key's data, so a
 *   page that saves does not have to read again or keep a second copy.
 * - With `keep`, a new key keeps showing the last answer while its own first
 *   read is out (`status` is `loading`), and a null key keeps it while
 *   nothing is read: for a view where adding a source should not blank the
 *   others, or a tab that pauses its reads while it is not shown.
 */
import type { Visibility } from "../poll.ts"

export type ReadStatus = "idle" | "loading" | "ready" | "failed"

export interface ReadState<T> {
  /** The key the state below belongs to; null when nothing is asked. */
  key: string | null
  /**
   * `loading` until the current key's first read settles; a refresh of the
   * same key keeps `ready` or `failed` while it is out (`reading` says so).
   */
  status: ReadStatus
  /** The last successful answer for `key`; it survives a failed refresh. */
  data: T | undefined
  /** What the last read threw, while it is the newest outcome. */
  error: unknown
  /** A read is out right now. */
  reading: boolean
}

export type Reader<T> = (signal: AbortSignal) => Promise<T>

export interface ReadPace {
  /** Read again this long after each answer; 0 or absent reads once. */
  everyMs?: number
  /** On a new key, keep the last answer until the new one arrives. */
  keep?: boolean
}

export interface KeyedReadOptions<T> {
  onChange: (state: ReadState<T>) => void
  visibility?: Visibility
  setTimer?: (fn: () => void, ms: number) => unknown
  clearTimer?: (handle: unknown) => void
}

export function idleReadState<T>(): ReadState<T> {
  return { key: null, status: "idle", data: undefined, error: undefined, reading: false }
}

export class KeyedRead<T> {
  private state: ReadState<T> = idleReadState<T>()
  private reader: Reader<T> | null = null
  private everyMs = 0
  private control: AbortController | null = null
  private timer: unknown = null
  /** A timed read came due while hidden. */
  private parked = false
  private unwatch: (() => void) | null = null
  private readonly o: KeyedReadOptions<T>
  private readonly setTimer: (fn: () => void, ms: number) => unknown
  private readonly clearTimer: (handle: unknown) => void

  constructor(options: KeyedReadOptions<T>) {
    this.o = options
    this.setTimer = options.setTimer ?? ((fn, ms) => setTimeout(fn, ms))
    this.clearTimer = options.clearTimer ?? ((handle) => clearTimeout(handle as ReturnType<typeof setTimeout>))
    if (options.visibility) this.unwatch = options.visibility.subscribe(() => this.visibilityChanged())
  }

  get(): ReadState<T> {
    return this.state
  }

  /**
   * Ask for `key` with `read`. The same key again only replaces the reader and
   * the pace, so a caller may pass a new closure on every render; a different
   * key starts over.
   */
  set(key: string | null, read: Reader<T>, { everyMs = 0, keep = false }: ReadPace = {}): void {
    this.reader = read
    const paced = everyMs !== this.everyMs
    this.everyMs = everyMs
    if (key === this.state.key) {
      if (paced && this.timer !== null) {
        this.cancelTimer()
        this.schedule()
      }
      return
    }
    this.abort()
    this.cancelTimer()
    this.parked = false
    if (key === null) {
      this.emit({ ...idleReadState<T>(), data: keep ? this.state.data : undefined })
      return
    }
    this.emit({ key, status: "loading", data: keep ? this.state.data : undefined, error: undefined, reading: false })
    this.start()
  }

  /** Read the current key again now; a read that is out is replaced. */
  refresh(): void {
    if (this.state.key === null) return
    this.abort()
    this.cancelTimer()
    this.parked = false
    this.start()
  }

  /**
   * Show `data` as the current key's answer now: what a write answered is
   * newer than any read that is out, so that read is dropped, and a paced
   * read waits its interval from here. With no key there is nothing to
   * replace.
   */
  replace(data: T): void {
    if (this.state.key === null) return
    this.abort()
    this.cancelTimer()
    this.parked = false
    this.emit({ key: this.state.key, status: "ready", data, error: undefined, reading: false })
    this.schedule()
  }

  stop(): void {
    this.abort()
    this.cancelTimer()
    this.unwatch?.()
    this.unwatch = null
    this.reader = null
  }

  private start(): void {
    const key = this.state.key
    const read = this.reader
    if (key === null || !read) return
    const control = new AbortController()
    this.control = control
    this.emit({ ...this.state, reading: true })
    let promise: Promise<T>
    try {
      promise = Promise.resolve(read(control.signal))
    } catch (error) {
      promise = Promise.reject(error)
    }
    promise.then(
      (data) => this.settle(control, { key, status: "ready", data, error: undefined, reading: false }),
      (error) => this.settle(control, { ...this.state, key, status: "failed", error, reading: false }),
    )
  }

  private settle(control: AbortController, next: ReadState<T>): void {
    if (this.control !== control || control.signal.aborted) return
    this.control = null
    this.emit(next)
    this.schedule()
  }

  private abort(): void {
    this.control?.abort()
    this.control = null
  }

  private schedule(): void {
    if (!this.everyMs || this.state.key === null) return
    this.timer = this.setTimer(() => {
      this.timer = null
      if (this.o.visibility?.hidden()) {
        this.parked = true
        return
      }
      this.start()
    }, this.everyMs)
  }

  private cancelTimer(): void {
    if (this.timer !== null) this.clearTimer(this.timer)
    this.timer = null
  }

  private visibilityChanged(): void {
    if (this.o.visibility?.hidden() || !this.parked || this.control) return
    this.parked = false
    this.start()
  }

  private emit(next: ReadState<T>): void {
    this.state = next
    this.o.onChange(next)
  }
}

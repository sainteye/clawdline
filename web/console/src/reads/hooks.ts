/*
 * The console's shared hooks for reading, polling, ticking and subscribing.
 *
 * Use these instead of writing a `useEffect` for the same job. An effect that
 * reads a route has to abort on unmount and on a change of input, drop an
 * answer that arrives after a newer ask, skip its timer while the page is
 * hidden and keep its dependency list in step with what it reads; every copy
 * that forgot one of those was a bug, and the next copy was made from it.
 * Each hook keeps those rules in one place, tested without React
 * (`poll.ts`, `reads/keyed-read.ts`, `reads/clock.ts`). This file exports the
 * last three; the first two live where they were written, and this file does
 * not re-export them so that importing a clock does not load the client.
 *
 * - `usePoll(read, intervalMs, options)` — one route read on an interval, with
 *   backoff, deadlines and failure kinds (`useFleet.ts`, `poll.ts`).
 * - `useRead(key, read, { everyMs, keep, delayMs })` — a read keyed by its inputs: a new key
 *   or `refresh()` aborts the read that is out and the newest answer wins,
 *   and `replace(data)` shows what a write answered without reading again
 *   (a function of the answer on hand, when changes can overlap); `refresh()`
 *   resolves with the state it settled to; `delayMs` waits before a new
 *   key's first read, so a key typed into a search box is debounced;
 *   with `everyMs` it is read again that long after each answer, never while
 *   the page is hidden. A null key reads nothing.
 * - `useEvery(everyMs, fn, running)` — call a loader the component already has
 *   on a pace: never while the page is hidden, and once when it is seen
 *   again. `fn` is read from the latest render; no dependency list.
 * - `usePace(everyMs, running)` — `useEvery` for a loader an effect puts in
 *   the returned ref's `.current`, when the effect still owns abort/pending.
 * - `useNow(intervalMs, running)` — the time, for relative times and
 *   stopwatches; one shared timer per interval for the whole page, stopped
 *   while the page is hidden.
 * - `useStore(store)` — a module that already keeps state and says when it
 *   changes, bound with `useSyncExternalStore`.
 * - `useChannel(channel, handler)` — a message-bus subscription (`bus/`).
 *
 * The survey these were chosen from (2026-11-29, production files under
 * web/console/src, by the effect body's shape): 883 `useEffect` and 159
 * `useLayoutEffect` calls. Of those, 32 were `setInterval` polls of a route,
 * 34 `setInterval` clocks, 104 one-shot reads that set state from a promise,
 * 20 subscriptions to a store or the bus, 119 window or document listeners,
 * 174 DOM work (focus, measuring, scrolling, observers), 28 timeouts, and 529
 * that synchronise state or do something else. 84 `setInterval` calls (bare
 * or `window.`) sat in 69 files; the first migration onto these hooks left
 * 1014 effects and 52 `setInterval` calls in 44 files, and the second 1006
 * effects and 22 `setInterval` calls in 20 files, all in non-React modules or
 * polls that must run while hidden. The third moved 33 one-shot reads onto
 * `useRead`, leaving 975 effects. The fourth (2026-11-30) added `replace`
 * and moved 46 more reads, leaving 946 effects, 203 of them starting
 * asynchronous work in 112 files. Listeners, DOM work and synchronisation stay effects: those are
 * what effects are for. `web/console/tools/check-effects.mjs` keeps the
 * per-file counts from growing.
 */
import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from "react"
import { documentVisibility } from "../poll.js"
import { SharedClock } from "./clock.js"
import { idleReadState, KeyedRead, type ReadPace, type Reader, type ReadState } from "./keyed-read.js"

export type { ReadPace, ReadState, ReadStatus, Reader } from "./keyed-read.js"

let pageClock: SharedClock | null = null
function clock(): SharedClock {
  pageClock ??= new SharedClock({ visibility: documentVisibility() })
  return pageClock
}

const noWatch = () => () => {}

/**
 * Now, in milliseconds since the epoch, moving every `intervalMs` while
 * `running`. Stopped, it keeps the last time it showed. Every component asking
 * for the same interval shares one timer, and none ticks while the page is
 * hidden: the time jumps to the present when the page is seen again.
 */
export function useNow(intervalMs: number, running = true): number {
  const frozen = useRef<number | null>(null)
  const watch = useCallback((fn: () => void) => clock().watch(intervalMs, fn), [intervalMs])
  // A server render (and the node tests that use one) draws the same time.
  const snapshot = () => (running ? clock().read(intervalMs) : (frozen.current ??= Date.now()))
  const now = useSyncExternalStore(running ? watch : noWatch, snapshot, snapshot)
  if (running) frozen.current = now
  return now
}

/**
 * `fn` every `everyMs` while `running` and the page is shown, plus once when a
 * hidden page is seen again. It has a timer of its own, counted from when it
 * started, so a poll does not fire early to match somebody else's.
 */
export function useEvery(everyMs: number, fn: () => void, running = true): void {
  const latest = useRef(fn)
  latest.current = fn
  useEffect(() => {
    if (!running) return
    return new SharedClock({ visibility: documentVisibility() }).watch(everyMs, () => latest.current())
  }, [everyMs, running])
}

/**
 * `useEvery` for a loader that an effect builds: the effect keeps its abort
 * and pending parts and puts the loader in `.current`; this paces it. Running
 * should match the effect's own guard, so a stale loader is never paced.
 */
export function usePace(everyMs: number, running = true): { current: () => void } {
  const pace = useRef<() => void>(() => {})
  useEvery(everyMs, () => pace.current(), running)
  return pace
}

/**
 * A read keyed by what it reads. `read` may be a new closure on every render;
 * only `key` decides when the answer is for something else. While the state
 * on hand belongs to an older key, the hook reports `loading` for the current
 * one, so an answer for the previous key is never drawn as this key's.
 */
export function useRead<T>(
  key: string | null,
  read: Reader<T>,
  options: ReadPace = {},
): ReadState<T> & { refresh: () => Promise<ReadState<T>>; replace: (data: T | ((current: T | undefined) => T)) => void } {
  const [state, setState] = useState<ReadState<T>>(idleReadState)
  const [reader, setReader] = useState<KeyedRead<T> | null>(null)
  // refresh and replace go through this, so the pair a first render hands out
  // (before the effect below has made the reader) works for good.
  const current = useRef<KeyedRead<T> | null>(null)
  const latest = useRef(read)
  latest.current = read
  const everyMs = options.everyMs ?? 0
  const keep = !!options.keep
  const delayMs = options.delayMs ?? 0
  const asked = useRef({ key, everyMs, keep, delayMs })
  asked.current = { key, everyMs, keep, delayMs }

  useEffect(() => {
    const next = new KeyedRead<T>({ onChange: setState, visibility: documentVisibility() })
    current.current = next
    // The first key is asked for here, so a refresh or replace made by an
    // effect of the same commit (a listener added at mount) already has it.
    const { key: first, ...pace } = asked.current
    next.set(first, (signal) => latest.current(signal), pace)
    setReader(next)
    return () => {
      next.stop()
      if (current.current === next) current.current = null
    }
  }, [])

  useEffect(() => {
    reader?.set(key, (signal) => latest.current(signal), { everyMs, keep, delayMs })
  }, [reader, key, everyMs, keep, delayMs])

  const refresh = useCallback(() => current.current?.refresh() ?? Promise.resolve(idleReadState<T>()), [])
  const replace = useCallback((data: T | ((current: T | undefined) => T)) => current.current?.replace(data), [])
  const shown: ReadState<T> = state.key === key
    ? state
    : key === null
      ? { ...idleReadState<T>(), data: keep ? state.data : undefined }
      : { key, status: "loading", data: keep ? state.data : undefined, error: undefined, reading: false }
  return { ...shown, refresh, replace }
}

const identities = new WeakMap<object, number>()
let identitiesGiven = 0

/**
 * A number that stays the same for the same object, for a `useRead` key when
 * what is read depends on a client or reader function that has no name of its
 * own: a new client is a new key, and the same one is not.
 */
export function identityOf(value: object | null | undefined): string {
  if (!value) return "-"
  let id = identities.get(value)
  if (id === undefined) {
    id = ++identitiesGiven
    identities.set(value, id)
  }
  return "#" + id
}

/** A module's own state: `get()` answers now, `subscribe` says when it changed. */
export interface Store<T> {
  subscribe(listener: () => void): () => void
  get(): T
}

/** `store`'s current value; the component renders again when it changes. */
export function useStore<T>(store: Store<T>): T {
  const subscribe = useCallback((fn: () => void) => store.subscribe(fn), [store])
  const get = useCallback(() => store.get(), [store])
  return useSyncExternalStore(subscribe, get, get)
}

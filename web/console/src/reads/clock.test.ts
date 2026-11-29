import test from "node:test"
import assert from "node:assert/strict"
import { SharedClock } from "./clock.ts"

function harness() {
  let now = 1_000
  let hidden = false
  const timers = new Map<number, { fn: () => void; ms: number }>()
  let next = 1
  const seen: (() => void)[] = []
  const clock = new SharedClock({
    now: () => now,
    visibility: {
      hidden: () => hidden,
      subscribe(fn) { seen.push(fn); return () => seen.splice(seen.indexOf(fn), 1) },
    },
    setTimer: (fn, ms) => { const id = next++; timers.set(id, { fn, ms }); return id },
    clearTimer: (id) => { timers.delete(id as number) },
  })
  return {
    clock,
    timers,
    advance(ms: number) {
      now += ms
      for (const t of [...timers.values()]) if (t.ms <= ms) t.fn()
    },
    setNow(v: number) { now = v },
    hide(v: boolean) { hidden = v; for (const fn of [...seen]) fn() },
    listeners: () => seen.length,
  }
}

test("forty watchers of one interval share one timer", () => {
  const h = harness()
  const stops = Array.from({ length: 40 }, () => h.clock.watch(60_000, () => {}))
  assert.equal(h.clock.running(), 1)
  const other = h.clock.watch(1_000, () => {})
  assert.equal(h.clock.running(), 2, "a different interval has its own")
  for (const stop of stops) stop()
  assert.equal(h.clock.running(), 1, "the last watcher leaving stops the timer")
  other()
  assert.equal(h.clock.running(), 0)
  assert.equal(h.listeners(), 0, "and stops listening for visibility")
})

test("a tick moves the value and tells every watcher", () => {
  const h = harness()
  let heard = 0
  h.clock.watch(1_000, () => heard++)
  h.clock.watch(1_000, () => heard++)
  assert.equal(h.clock.read(1_000), 1_000)
  h.advance(1_000)
  assert.equal(h.clock.read(1_000), 2_000)
  assert.equal(heard, 2)
})

test("the value holds still between ticks, as a snapshot must", () => {
  const h = harness()
  h.clock.watch(1_000, () => {})
  h.setNow(1_400)
  assert.equal(h.clock.read(1_000), 1_000)
  assert.equal(h.clock.read(1_000), 1_000)
})

test("nothing ticks while hidden, and the time jumps to now when seen again", () => {
  const h = harness()
  let heard = 0
  h.clock.watch(1_000, () => heard++)
  h.hide(true)
  assert.equal(h.clock.running(), 0)
  h.advance(5_000)
  assert.equal(heard, 0)
  h.hide(false)
  assert.equal(heard, 1)
  assert.equal(h.clock.read(1_000), 6_000)
  assert.equal(h.clock.running(), 1)
})

test("a first watcher long after the last one left does not start from an old time", () => {
  const h = harness()
  h.clock.watch(60_000, () => {})()
  h.setNow(10 * 60_000)
  assert.equal(h.clock.read(60_000), 10 * 60_000)
})

import test from "node:test"
import assert from "node:assert/strict"
import { KeyedRead, type ReadState } from "./keyed-read.ts"

interface Out { key: string; signal: AbortSignal; resolve: (v: string) => void; reject: (e: unknown) => void }

function harness() {
  const reads: Out[] = []
  let timer: (() => void) | null = null
  let timerMs = 0
  let hidden = false
  let onVisibility: (() => void) | null = null
  let state: ReadState<string> | null = null
  const r = new KeyedRead<string>({
    onChange: (s) => (state = s),
    visibility: { hidden: () => hidden, subscribe(fn) { onVisibility = fn; return () => (onVisibility = null) } },
    setTimer: (fn, ms) => { timer = fn; timerMs = ms; return fn },
    clearTimer: () => (timer = null),
  })
  const reader = (key: string) => (signal: AbortSignal) =>
    new Promise<string>((resolve, reject) => reads.push({ key, signal, resolve, reject }))
  return {
    r,
    reads,
    reader,
    state: () => state!,
    timer: () => timer,
    timerMs: () => timerMs,
    fire: () => { const fn = timer; timer = null; fn?.() },
    hide: (v: boolean) => { hidden = v; onVisibility?.() },
    settle: () => new Promise((done) => setImmediate(done)),
  }
}

test("an answer for the previous key never replaces the current one", async () => {
  const h = harness()
  h.r.set("a", h.reader("a"))
  h.r.set("b", h.reader("b"))
  assert.equal(h.reads[0].signal.aborted, true, "the read for a is aborted")
  h.reads[1].resolve("for b")
  await h.settle()
  h.reads[0].resolve("for a, late")
  await h.settle()
  assert.equal(h.state().key, "b")
  assert.equal(h.state().data, "for b")
  assert.equal(h.state().status, "ready")
})

test("a refresh replaces the read that is out, and the newest answer wins", async () => {
  const h = harness()
  h.r.set("a", h.reader("a"))
  h.r.refresh()
  assert.equal(h.reads.length, 2)
  assert.equal(h.reads[0].signal.aborted, true)
  h.reads[0].resolve("old")
  h.reads[1].resolve("new")
  await h.settle()
  assert.equal(h.state().data, "new")
})

test("the same key with a new reader does not read again", () => {
  const h = harness()
  h.r.set("a", h.reader("a"))
  h.r.set("a", h.reader("a"))
  assert.equal(h.reads.length, 1)
})

test("a failed refresh keeps the last answer and says it failed", async () => {
  const h = harness()
  h.r.set("a", h.reader("a"))
  h.reads[0].resolve("one")
  await h.settle()
  h.r.refresh()
  assert.equal(h.state().status, "ready", "a refresh of the same key is not loading again")
  assert.equal(h.state().reading, true)
  h.reads[1].reject(new Error("down"))
  await h.settle()
  assert.equal(h.state().status, "failed")
  assert.equal(h.state().data, "one")
  assert.equal((h.state().error as Error).message, "down")
})

test("a null key aborts and reads nothing", () => {
  const h = harness()
  h.r.set("a", h.reader("a"))
  h.r.set(null, h.reader("x"))
  assert.equal(h.reads[0].signal.aborted, true)
  assert.equal(h.reads.length, 1)
  assert.equal(h.state().status, "idle")
})

test("with everyMs the next read waits from the last answer, and none is made while hidden", async () => {
  const h = harness()
  h.r.set("a", h.reader("a"), { everyMs: 30_000 })
  assert.equal(h.timer(), null, "no timer while the first read is out")
  h.reads[0].resolve("one")
  await h.settle()
  assert.equal(h.timerMs(), 30_000)
  h.hide(true)
  h.fire()
  assert.equal(h.reads.length, 1, "a read that comes due while hidden waits")
  h.hide(false)
  assert.equal(h.reads.length, 2, "and is made once when the page is seen")
  h.hide(true)
  h.hide(false)
  assert.equal(h.reads.length, 2, "coming back with nothing owed reads nothing")
})

test("stop aborts the read that is out and drops its answer", async () => {
  const h = harness()
  h.r.set("a", h.reader("a"), { everyMs: 1_000 })
  const before = h.state()
  h.r.stop()
  assert.equal(h.reads[0].signal.aborted, true)
  h.reads[0].resolve("late")
  await h.settle()
  assert.equal(h.state(), before)
  assert.equal(h.timer(), null)
})

test("a reader that throws synchronously is a failed read, not a crash", async () => {
  const h = harness()
  h.r.set("a", () => { throw new Error("bad input") })
  await h.settle()
  assert.equal(h.state().status, "failed")
})

test("without keep a new key starts empty; with keep it shows the last answer until its own", async () => {
  const h = harness()
  h.r.set("a", h.reader("a"))
  h.reads[0].resolve("for a")
  await h.settle()
  h.r.set("b", h.reader("b"))
  assert.equal(h.state().data, undefined)
  h.reads[1].resolve("for b")
  await h.settle()
  h.r.set("c", h.reader("c"), { keep: true })
  assert.equal(h.state().status, "loading")
  assert.equal(h.state().data, "for b")
  h.reads[2].resolve("for c")
  await h.settle()
  assert.equal(h.state().data, "for c")
})

test("with keep a pause keeps the last answer, and showing again reads with it on screen", async () => {
  const h = harness()
  h.r.set("a", h.reader("a"), { keep: true })
  h.reads[0].resolve("one")
  await h.settle()
  h.r.set(null, h.reader("a"), { keep: true })
  assert.equal(h.state().status, "idle")
  assert.equal(h.state().data, "one")
  h.r.set("a", h.reader("a"), { keep: true })
  assert.equal(h.reads.length, 2)
  assert.equal(h.state().data, "one")
})

test("replace shows a write's answer at once and drops the read that was out", async () => {
  const h = harness()
  h.r.set("a", h.reader("a"))
  h.r.replace("written")
  assert.equal(h.reads[0].signal.aborted, true, "the read that predates the write is aborted")
  assert.deepEqual([h.state().status, h.state().data, h.state().reading], ["ready", "written", false])
  h.reads[0].resolve("read before the write")
  await h.settle()
  assert.equal(h.state().data, "written")
  h.r.set(null, h.reader("-"))
  h.r.replace("for nothing")
  assert.equal(h.state().data, undefined, "with no key there is nothing to replace")
})

test("replace keeps a paced read's rhythm from the write", () => {
  const h = harness()
  h.r.set("a", h.reader("a"), { everyMs: 1000 })
  h.r.replace("written")
  assert.equal(h.timerMs(), 1000)
  h.fire()
  assert.equal(h.reads.length, 2, "the next read is paced from the write")
})

test("replace with a function updates the answer on hand, so overlapping changes both apply", async () => {
  const h = harness()
  h.r.set("a", h.reader("a"))
  h.reads[0].resolve("x")
  await h.settle()
  h.r.replace((current) => (current ?? "") + "+1")
  h.r.replace((current) => (current ?? "") + "+2")
  assert.equal(h.state().data, "x+1+2")
})

test("with delayMs a new key is read only after that long, and a key that changes in the meantime restarts the wait", () => {
  const h = harness()
  h.r.set("a", h.reader("a"), { delayMs: 250 })
  assert.equal(h.reads.length, 0, "nothing is read at once")
  assert.equal(h.state().status, "loading")
  assert.equal(h.timerMs(), 250)
  h.r.set("ab", h.reader("ab"), { delayMs: 250 })
  h.fire()
  assert.deepEqual(h.reads.map((read) => read.key), ["ab"], "only the last key is read")
})

test("refresh resolves with the state its read settled to, or with the newer one that replaced it", async () => {
  const h = harness()
  h.r.set("a", h.reader("a"))
  h.reads[0].resolve("first")
  await h.settle()
  const asked = h.r.refresh()
  h.reads[1].resolve("second")
  assert.equal((await asked).data, "second")
  const superseded = h.r.refresh()
  h.r.set("b", h.reader("b"))
  h.reads[3].resolve("for b")
  const state = await superseded
  assert.equal(state.key, "b", "a refresh whose read was replaced does not hang")
})

test("a pace change for the same key while the first read waits keeps that wait", () => {
  const h = harness()
  h.r.set("a", h.reader("a"), { delayMs: 250, everyMs: 5000 })
  h.r.set("a", h.reader("a"), { delayMs: 250, everyMs: 0 })
  assert.equal(h.timerMs(), 250, "the first read still comes after the delay")
  h.fire()
  assert.equal(h.reads.length, 1)
})

test("refresh after stop resolves at once", async () => {
  const h = harness()
  h.r.set("a", h.reader("a"))
  h.r.stop()
  const state = await Promise.race([h.r.refresh(), new Promise((done) => setTimeout(() => done("hung"), 50))])
  assert.notEqual(state, "hung")
})

import assert from "node:assert/strict"
import test from "node:test"
import { askChannel, channel, publish, query, request, respond, subscribe } from "./bus.ts"
import { mailbox } from "./mailbox.ts"

test("publish returns after every listener ran, in order, with the detail", () => {
  const said = channel<{ n: number }>("test:said")
  const heard: string[] = []
  const offA = subscribe(said, (d) => heard.push(`a${d.n}`))
  const offB = subscribe(said, (d) => heard.push(`b${d.n}`))
  publish(said, { n: 1 })
  heard.push("after")
  assert.deepEqual(heard, ["a1", "b1", "after"])
  offA()
  publish(said, { n: 2 })
  assert.deepEqual(heard.slice(3), ["b2"])
  offB()
  publish(said, { n: 3 })
  assert.equal(heard.length, 4, "an unsubscribed handler hears nothing")
})

test("a cancelable channel tells the publisher a listener refused", () => {
  const leaving = channel<{ to: string }>("test:leaving", { cancelable: true })
  const plain = channel("test:plain")
  assert.equal(publish(leaving, { to: "a" }), true)
  const off = subscribe(leaving, (d, event) => { if (d.to === "b") event.preventDefault() })
  assert.equal(publish(leaving, { to: "a" }), true)
  assert.equal(publish(leaving, { to: "b" }), false)
  off()
  const offPlain = subscribe(plain, (_d, event) => event.preventDefault())
  assert.equal(publish(plain), true, "a channel that is not cancelable cannot be refused")
  offPlain()
})

test("a raw event with the channel's name reaches a subscriber (the native shell and e2e tests dispatch them)", () => {
  const reloaded = channel("test:reloaded", { target: "window" })
  const target = new EventTarget()
  let heard = 0
  const off = subscribe(reloaded, () => { heard++ }, target)
  target.dispatchEvent(new Event("test:reloaded"))
  publish(reloaded, undefined, target)
  assert.equal(heard, 2)
  off()
})

test("a request is answered, finds no listener, or times out", async () => {
  const ask = askChannel<{ id: string }, boolean>("test:open")
  assert.deepEqual(await request(ask, { id: "x" }, { timeoutMs: 1000 }), { status: "no_listener" })

  const off = respond(ask, (d) => d.id === "known")
  assert.deepEqual(await request(ask, { id: "known" }, { timeoutMs: 1000 }), { status: "answered", value: true })
  assert.deepEqual(await request(ask, { id: "other" }, { timeoutMs: 1000 }), { status: "answered", value: false })
  off()

  const offSlow = respond(ask, () => new Promise<boolean>(() => {}))
  const started = Date.now()
  assert.deepEqual(await request(ask, { id: "x" }, { timeoutMs: 20 }), { status: "timeout" })
  assert.ok(Date.now() - started >= 15)
  offSlow()
})

test("a declining responder leaves the question to the next; only the first claimer acts", async () => {
  const ask = askChannel<void, string>("test:who")
  const acted: string[] = []
  const offA = respond(ask, () => undefined)
  const offB = respond(ask, () => { acted.push("b"); return Promise.resolve("b") })
  const offC = respond(ask, () => { acted.push("c"); return "c" })
  assert.deepEqual(await request(ask, undefined, { timeoutMs: 1000 }), { status: "answered", value: "b" })
  assert.deepEqual(acted, ["b"], "a responder after the claimer never runs")
  offA(); offB(); offC()
})

test("a responder that fails is reported as failed, once", async () => {
  const ask = askChannel<void, number>("test:fails")
  const off = respond(ask, () => Promise.reject(new Error("boom")))
  const result = await request(ask, undefined, { timeoutMs: 1000 })
  assert.equal(result.status, "failed")
  off()
})

test("query takes a synchronous answer before returning", () => {
  const ask = askChannel<void, readonly string[]>("test:boards")
  assert.deepEqual(query(ask), { status: "no_listener" })
  const off = respond(ask, () => ["one"])
  assert.deepEqual(query(ask), { status: "answered", value: ["one"] })
  off()
  const offLater = respond(ask, () => Promise.resolve(["late"]))
  assert.deepEqual(query(ask), { status: "timeout" }, "an answer that arrives later is not one this caller can use")
  offLater()
})

test("a mailbox item is taken only with its key, once; newer supersedes; take-back withdraws", () => {
  const wake = channel("test:wake")
  const box = mailbox<string, { tab: string }>(wake)
  let woken = 0
  const offWake = subscribe(wake, () => { woken++ })
  let superseded = 0
  const first = box.leave("s-a", { tab: "snippet" }, () => { superseded++ })
  assert.equal(woken, 1, "leaving an item wakes a mounted receiver")
  assert.equal(box.take("s-b"), null)
  const second = box.leave("s-b", { tab: "playbook" }, () => assert.fail("not superseded"))
  assert.equal(superseded, 1)
  assert.equal(first(), false)
  assert.equal(box.take("s-a"), null)
  assert.deepEqual(box.take("s-b"), { tab: "playbook" })
  assert.equal(box.take("s-b"), null)
  assert.equal(second(), false, "a taken item cannot be taken back")
  offWake()
})

test("a mailbox ask is answered by the receiver that mounts later, or times out and is withdrawn", async () => {
  const wake = channel("test:wake-ask")
  const box = mailbox<string, { answer: (v: string) => void }>(wake)
  const pending = box.ask<string>("s-1", (answer) => ({ answer }), { timeoutMs: 1000 })
  box.take("s-1")?.answer("started")
  assert.deepEqual(await pending, { status: "answered", value: "started" })

  const late = await box.ask<string>("s-2", (answer) => ({ answer }), { timeoutMs: 10 })
  assert.deepEqual(late, { status: "timeout" })
  assert.equal(box.take("s-2"), null, "a timed-out item is withdrawn")

  const older = box.ask<string>("s-3", (answer) => ({ answer }), { timeoutMs: 1000 })
  const newer = box.ask<string>("s-4", (answer) => ({ answer }), { timeoutMs: 1000 })
  assert.deepEqual(await older, { status: "superseded" })
  box.take("s-4")?.answer("opened")
  assert.deepEqual(await newer, { status: "answered", value: "opened" })
})

test("a mounted receiver takes a mailbox item inside leave and may answer at once", async () => {
  const wake = channel("test:wake-now")
  const box = mailbox<string, { answer: (v: number) => void }>(wake)
  const off = subscribe(wake, () => { box.take("s")?.answer(7) })
  assert.deepEqual(await box.ask<number>("s", (answer) => ({ answer }), { timeoutMs: 1000 }), { status: "answered", value: 7 })
  off()
})

test("mailbox peek reads without consuming and clear removes only matching keys", () => {
  const wake = channel("test:wake-peek")
  const box = mailbox<string, { id: number }>(wake)
  assert.equal(box.peek("a"), null)
  assert.equal(box.clear("a"), false)

  let superseded = 0
  box.leave("a", { id: 1 }, () => { superseded++ })
  assert.equal(box.peek("b"), null)
  assert.deepEqual(box.peek("a"), { id: 1 })
  assert.equal(box.clear("b"), false)
  assert.deepEqual(box.peek("a"), { id: 1 })
  assert.equal(box.clear("a"), true)
  assert.equal(box.clear("a"), false)
  assert.equal(box.peek("a"), null)
  assert.equal(box.take("a"), null)
  assert.equal(superseded, 0)
})

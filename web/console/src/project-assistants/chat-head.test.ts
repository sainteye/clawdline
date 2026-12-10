import { test } from "node:test"
import assert from "node:assert/strict"
import { nextChatHead } from "./chat-head.ts"

const fence = {key: {machine_id: "m", bot_id: "b"}, project: {machine_id: "m", project_id: "p", canonical_id: "c", kind: "git"}, conversation_id: "c1", binding_id: "bind", generation: 3}
const head = (turn: string, extra: object = {}) => ({current_fence: fence, conversation: {active_turn_id: turn}, event_frontier: 1, bot_version: 1, ...extra}) as never
const usage = {live: true, turn_id: "t1", used_tokens: 91900, window_tokens: 1000000}
const model = {turn_id: "t1", name: "Fable 5.2"}
const shown = (before: unknown, mode: string, next: unknown) => {
  const result = nextChatHead(before as never, {mode, head: next} as never)
  return {usage: result.context_usage, model: result.active_model}
}

test("a read the busy Bot did not answer keeps the turn's context usage and model", () => {
  for (const mode of ["events", "snapshot"]) {
    assert.deepEqual(shown(head("t1", {context_usage: usage, active_model: model}), mode, head("t1")), {usage, model})
  }
})

test("a read that names the model without usage clears the usage", () => {
  assert.deepEqual(shown(head("t1", {context_usage: usage, active_model: model}), "events", head("t1", {active_model: model})), {usage: undefined, model})
})

test("readings do not cross into another turn, an idle chat or a replaced session", () => {
  const before = head("t1", {context_usage: usage, active_model: model})
  assert.deepEqual(shown(before, "events", head("t2")), {usage: undefined, model: undefined})
  assert.deepEqual(shown(before, "events", head("")), {usage: undefined, model: undefined})
  assert.deepEqual(shown(before, "events", {...(head("t1") as object), current_fence: {...fence, generation: 4}}), {usage: undefined, model: undefined})
  // The last saved sample of an idle chat is not a live reading of a turn.
  const idle = head("", {context_usage: {...usage, live: false}})
  assert.deepEqual(shown(idle, "snapshot", head("")), {usage: undefined, model: undefined})
})

test("a newer reading replaces the kept one", () => {
  const newer = {...usage, used_tokens: 120000}
  assert.deepEqual(shown(head("t1", {context_usage: usage, active_model: model}), "events", head("t1", {context_usage: newer, active_model: model})), {usage: newer, model})
})

test("other read modes still carry the turn's readings and background tasks", () => {
  const before = head("t1", {context_usage: usage, active_model: model, background_tasks: [{id: "x"}]})
  const result = nextChatHead(before, {mode: "history", head: head("t1")} as never)
  assert.deepEqual([result.context_usage, result.active_model, result.background_tasks], [usage, model, [{id: "x"}]])
})

test("a collection read keeps restart readiness only for the same Bot version and conversation fence", () => {
  const before = head("", {resume_turn_id: "interrupted"})
  assert.equal(nextChatHead(before, {mode: "permissions", head: head("")}).resume_turn_id, "interrupted")
  assert.equal(nextChatHead(before, {mode: "permissions", head: head("", {bot_version: 2})}).resume_turn_id, undefined)
  assert.equal(nextChatHead(before, {mode: "permissions", head: head("", {current_fence: {...fence, generation: 4}})}).resume_turn_id, undefined)
  assert.equal(nextChatHead(before, {mode: "events", head: head("")}).resume_turn_id, undefined)
})

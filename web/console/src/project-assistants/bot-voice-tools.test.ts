import assert from "node:assert/strict"
import test from "node:test"
import type * as W from "@clawdline/contract"
import type { CallInput } from "./bot-call.ts"
import { botVoiceScope, matchApprovalOption, type BotVoiceBackgroundStop, type BotVoiceObservation, type BotVoicePorts } from "./bot-voice-tools.ts"

const fence: W.ProjectAssistantFence = {
  key: { machine_id: "source", bot_id: "bot" }, conversation_id: "conversation", binding_id: "native", generation: 1,
  project: { machine_id: "source", project_id: "project", canonical_id: "project", kind: "repository" },
}
const task = (id: string, state: string): W.ProjectAssistantBackgroundTaskSummary => ({
  id, state, title: "Task " + id, origin_message_id: "", worker: { machine_id: "source", bot_id: "worker-" + id },
})

function fixture(change: Partial<BotVoiceObservation> = {}, results: { turn?: string; background?: Record<string, BotVoiceBackgroundStop>; answer?: string } = {}) {
  const state: BotVoiceObservation = {
    owner: "owner", fence, activeTurn: "", turns: [], messages: [], frontier: 1, caughtUp: true,
    sourceEpoch: "epoch", activity: "", background: [], permissions: [], moreHistory: false, ...change,
  }
  const sent: CallInput[] = [], answered: [string, string][] = [], stoppedTurns: string[] = [], stoppedTasks: string[] = []
  const ports: BotVoicePorts = {
    current: () => state,
    submit: async input => { sent.push(input); return { state: "admitted" } as Awaited<ReturnType<BotVoicePorts["submit"]>> },
    stop: async turn => { stoppedTurns.push(turn); return results.turn ?? "accepted" },
    answer: async (permission, option) => { answered.push([permission, option]); return (results.answer ?? "answered") as "answered" },
    stopBackground: async row => { stoppedTasks.push(row.id); return results.background?.[row.id] ?? "acknowledged" },
    memory: async () => { throw new Error("unused") },
  }
  const scope = botVoiceScope("Bot", "en", state, ports)
  let speech = 0
  const call = (name: string, args: unknown, heard = "words") => {
    speech++
    return scope.invoke(name, JSON.stringify(args), { callID: "call-" + speech, heard, speech, signal: new AbortController().signal } as Parameters<typeof scope.invoke>[2]) as Promise<Record<string, unknown>>
  }
  return { call, sent, answered, stoppedTurns, stoppedTasks }
}

const approval = (id: string, labels: string[]) => ({ id, request: "Run tests", options: labels.map(label => ({ id: label.toLowerCase().replace(/\s+/g, "_"), label })) })

test("answer_approval presses the named option on the latest pending card", async () => {
  const f = fixture({ permissions: [approval("old", ["Allow", "Deny"]), approval("new", ["Allow", "Allow always", "Deny"])] })
  assert.deepEqual(await f.call("answer_approval", { option: "allow ALWAYS" }), { status: "answered", option: "Allow always" })
  assert.deepEqual(await f.call("answer_approval", { option: "Allow once" }, "allow once please"), { status: "answered", option: "Allow" })
  assert.deepEqual(f.answered, [["new", "allow_always"], ["new", "allow"]])
})

test("answer_approval matches an option id and containment either way", () => {
  const options = [{ id: "approve_once", label: "Allow" }, { id: "reject", label: "Deny" }]
  assert.deepEqual(matchApprovalOption(options, "REJECT"), { id: "reject" })
  assert.deepEqual(matchApprovalOption(options, "allow once"), { id: "approve_once" })
  assert.deepEqual(matchApprovalOption(options, "den"), { id: "reject" })
  assert.deepEqual(matchApprovalOption([{ id: "a", label: "Allow" }, { id: "b", label: "Allow always" }], "allow alw"), { error: "option_ambiguous" })
  assert.deepEqual(matchApprovalOption([{ id: "a", label: "Allow for this file" }, { id: "b", label: "Allow for this project" }], "allow"), { error: "option_ambiguous" })
})

test("answer_approval sends nothing for an unmatched, empty or ambiguous option", async () => {
  const f = fixture({ permissions: [approval("p", ["Allow", "Deny"])] })
  assert.deepEqual(await f.call("answer_approval", { option: "maybe later" }), { error: "option_not_recognized", options: ["Allow", "Deny"] })
  assert.deepEqual(await f.call("answer_approval", { option: "  " }), { error: "option_not_recognized", options: ["Allow", "Deny"] })
  const g = fixture({ permissions: [approval("p", ["Allow for this file", "Allow for this project"])] })
  assert.deepEqual(await g.call("answer_approval", { option: "allow" }), { error: "option_ambiguous", options: ["Allow for this file", "Allow for this project"] })
  assert.deepEqual([...f.answered, ...g.answered], [])
})

test("answer_approval without a pending card says so and sends nothing", async () => {
  const f = fixture()
  assert.deepEqual(await f.call("answer_approval", { option: "Allow" }), { status: "no_pending_approval" })
  assert.deepEqual(f.answered, [])
})

test("answer_approval and stop_bot need new words from the person", async () => {
  const f = fixture({ permissions: [approval("p", ["Allow"])], activeTurn: "t1" })
  assert.deepEqual(await f.call("answer_approval", { option: "Allow" }, " "), { error: "new_spoken_request_required" })
  assert.deepEqual(await f.call("stop_bot", {}, ""), { error: "new_spoken_request_required" })
  assert.deepEqual([f.answered, f.stoppedTurns], [[], []])
})

test("an answer whose outcome is unknown is not reported as answered", async () => {
  const f = fixture({ permissions: [approval("p", ["Allow"])] }, { answer: "outcome_unknown" })
  assert.deepEqual(await f.call("answer_approval", { option: "Allow" }), { error: "answer_outcome_unknown", detail: "outcome_unknown" })
})

test("bot_status shows the latest approval's request and option names", async () => {
  const f = fixture({ permissions: [approval("old", ["Deny"]), approval("new", ["Allow", "Deny"])] })
  const status = await f.call("bot_status", {})
  assert.equal(status.pending_approvals, 2)
  assert.deepEqual(status.latest_approval, { request: "Run tests", options: ["Allow", "Deny"] })
})

test("stop_bot stops the current turn and every live background task", async () => {
  const f = fixture({ activeTurn: "t1", background: [task("a", "active"), task("b", "waiting"), task("c", "waiting_permission")] })
  const result = await f.call("stop_bot", {})
  assert.equal(result.status, "stop_requested_for_all")
  assert.deepEqual(f.stoppedTurns, ["t1"])
  assert.deepEqual(f.stoppedTasks, ["a", "b", "c"])
})

test("stop_bot stops background work while no turn is running", async () => {
  const f = fixture({ background: [task("a", "active")] })
  assert.equal((await f.call("stop_bot", {})).status, "stop_requested_for_all")
  assert.deepEqual([f.stoppedTurns, f.stoppedTasks], [[], ["a"]])
  assert.deepEqual(await fixture().call("stop_bot", {}), { status: "nothing_running" })
})

test("an unknown or failed stop is not reported as all stopped", async () => {
  const unknownTask = fixture({ activeTurn: "t1", background: [task("a", "active"), task("b", "active")] }, { background: { a: "unknown" } })
  const first = await unknownTask.call("stop_bot", {})
  assert.equal(first.status, "not_all_stops_confirmed")
  assert.deepEqual(first.background, [{ title: "Task a", result: "unknown" }, { title: "Task b", result: "acknowledged" }])
  assert.deepEqual(unknownTask.stoppedTasks, ["a", "b"])
  const unknownTurn = fixture({ activeTurn: "t1" }, { turn: "stop_outcome_unknown" })
  assert.equal((await unknownTurn.call("stop_bot", {})).status, "not_all_stops_confirmed")
  const failed = fixture({ background: [task("a", "active")] }, { background: { a: "failed" } })
  assert.equal((await failed.call("stop_bot", {})).status, "not_all_stops_confirmed")
})

test("send_to_bot sends on the first call and appends differing words the person said", async () => {
  const f = fixture()
  assert.deepEqual(await f.call("send_to_bot", { text: "Fix the login test" }, "can you fix the login test"),
    { status: "accepted", note: "The Bot's reply arrives separately." })
  assert.equal(f.sent.length, 1)
  assert.equal(f.sent[0].text, "Fix the login test\n\n[The user's own words on the call: «can you fix the login test»]")
})

test("send_to_bot does not repeat identical words and sends without them", async () => {
  const f = fixture()
  await f.call("send_to_bot", { text: "Run the build" }, " Run the build ")
  await f.call("send_to_bot", { text: "Deploy docs" }, "")
  assert.deepEqual(f.sent.map(row => row.text), ["Run the build", "Deploy docs"])
})

test("send_to_bot refuses empty text and sends nothing", async () => {
  const f = fixture()
  assert.deepEqual(await f.call("send_to_bot", { text: "   " }, "do it"), { error: "invalid_arguments" })
  assert.deepEqual(f.sent, [])
})

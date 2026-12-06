import test from "node:test"
import assert from "node:assert/strict"
import type * as W from "@clawdline/contract"
import { BACKOFF } from "../session/transcript-follow.ts"
import { ChatSendStore, ChatSessionStore } from "./chat-session-store.ts"

function sampleFence(generation = 1): W.ProjectAssistantFence {
  return {
    key: { machine_id: "m1", bot_id: "b1" },
    project: { kind: "personal", canonical_id: "p1", machine_id: "m1", project_id: "p1" },
    conversation_id: "c1",
    binding_id: "bind-1",
    generation,
  }
}

function sampleHead(frontier: number, botVersion = 1): W.ProjectAssistantReadViewHead {
  const fence = sampleFence(botVersion)
  return {
    key: fence.key,
    project: fence.project,
    current_fence: fence,
    bot_version: botVersion,
    memory_revision: 1,
    event_frontier: frontier,
    pending_permission_count: 0,
    queued_turn_count: 0,
    unknown_turn_count: 0,
    trace_category_count: 0,
    conversation: {
      key: fence.key,
      id: "c1",
      binding_id: "bind-1",
      generation: botVersion,
      version: botVersion,
      memory_revision: 1,
      active_turn_id: "",
      last_message_seq: frontier,
    },
  }
}

function sampleBot(version = 1): W.ProjectAssistantBot {
  return {
    key: { machine_id: "m1", bot_id: "b1" },
    project: { kind: "registered", machine_id: "m1", project_id: "p1" },
    conversation_id: "c1",
    name: "Bot",
    agent: "claude",
    version,
    permission_policy: "ask",
    appearance: { icon: "bot", color: "blue" },
    instructions: { text: "", revision: 1 },
  } as unknown as W.ProjectAssistantBot
}

function sampleSource(): W.ProjectAssistantSourceStatus {
  return { state: "online", fresh: true, access: "read_write" } as unknown as W.ProjectAssistantSourceStatus
}

test("ChatSessionStore applies snapshot atomically and keeps refs in lockstep", () => {
  const store = new ChatSessionStore(true)
  assert.equal(store.get().recoveryRequired, true)
  assert.equal(store.recoveryRef.current, true)

  let notifications = 0
  const unsub = store.subscribe(() => { notifications++ })

  const head = sampleHead(10, 2)
  const bot = sampleBot(2)
  const fresh: W.ProjectAssistantGetResponse = {
    contract_version: "1",
    bot,
    conversation: head.conversation,
    source: sampleSource(),
  }
  const page = {
    contract_version: "1",
    source_epoch: "epoch-1",
    source: sampleSource(),
    head,
    items: [],
    next_cursor: "cur-1",
    has_more: false,
    next_seq: 10,
    snapshot: {
      bot,
      pending_turns: [],
      queued_messages: [],
      active_work_links: [],
    },
  } as unknown as W.ProjectAssistantReadViewResponse

  store.applySnapshot(page, fresh, [])
  assert.equal(notifications, 1)
  assert.equal(store.get().recoveryRequired, false)
  assert.equal(store.recoveryRef.current, false)
  assert.equal(store.get().data, fresh)
  assert.equal(store.dataRef.current, fresh)
  assert.equal(store.get().head, head)
  assert.equal(store.headRef.current, head)
  assert.equal(store.epochRef.current, "epoch-1")
  assert.equal(store.lastSeqRef.current, 10)
  assert.equal(store.get().more, "cur-1")
  assert.equal(store.get().error, "")
  unsub()
})

test("ChatSessionStore adoptHead rejects stale frontier or bot_version", () => {
  const store = new ChatSessionStore(false)
  const head10 = sampleHead(10, 3)
  const bot3 = sampleBot(3)
  const fresh: W.ProjectAssistantGetResponse = {
    contract_version: "1",
    bot: bot3,
    conversation: head10.conversation,
    source: sampleSource(),
  }
  store.applySnapshot({
    contract_version: "1",
    source_epoch: "e1",
    source: sampleSource(),
    head: head10,
    items: [],
    next_cursor: "",
    has_more: false,
    next_seq: 10,
    snapshot: { bot: bot3, pending_turns: [], queued_messages: [] },
  } as unknown as W.ProjectAssistantReadViewResponse, fresh, [])

  const stale = store.adoptHead({
    source: sampleSource(),
    head: sampleHead(9, 3),
  } as unknown as W.ProjectAssistantReadViewResponse)
  assert.equal(stale, false)
  assert.equal(store.get().head?.event_frontier, 10)

  const newer = store.adoptHead({
    source: sampleSource(),
    head: sampleHead(12, 4),
  } as unknown as W.ProjectAssistantReadViewResponse)
  assert.equal(newer, true)
  assert.equal(store.get().head?.event_frontier, 12)
  assert.equal(store.headRef.current?.bot_version, 4)
})

test("ChatSessionStore applyEventPage updates head, turns, activity, and cursors in one commit", () => {
  const store = new ChatSessionStore(false)
  const head10 = sampleHead(10, 2)
  const bot2 = sampleBot(2)
  store.applySnapshot({
    contract_version: "1",
    source_epoch: "e1",
    source: sampleSource(),
    head: head10,
    items: [],
    next_cursor: "",
    has_more: false,
    next_seq: 10,
    snapshot: { bot: bot2, pending_turns: [], queued_messages: [] },
  } as unknown as W.ProjectAssistantReadViewResponse, {
    contract_version: "1",
    bot: bot2,
    conversation: head10.conversation,
    source: sampleSource(),
  }, [])

  let commits = 0
  const unsub = store.subscribe(() => { commits++ })
  const head15 = sampleHead(15, 2)
  const turn = { id: "t1", state: "running", fence: head15.current_fence } as unknown as W.ProjectAssistantReadTurnSummary
  store.applyEventPage({
    mode: "events",
    source: sampleSource(),
    head: head15,
    has_more: true,
    next_seq: 13,
  } as unknown as W.ProjectAssistantReadViewResponse, [], {
    turns: [turn],
    activity: [{ turn: "t1", text: "Reading files" }],
  })
  assert.equal(commits, 1)
  assert.equal(store.lastSeqRef.current, 13)
  assert.equal(store.callViewFrontierRef.current, 13)
  assert.equal(store.get().turns.length, 1)
  assert.equal(store.get().activity.t1, "Reading files")

  store.setMore("cur-2")
  assert.equal(store.get().more, "cur-2")
  unsub()
})

test("ChatSessionStore failure backoff escalates and resets on recovery", () => {
  const store = new ChatSessionStore(false)
  const d1 = store.applyReadFailure({ lock: true, reconnecting: true, surfaceError: true, retry: true }, "pa_offline", "transport")
  assert.equal(d1, BACKOFF.firstMs)
  assert.equal(store.get().recoveryRequired, true)
  assert.equal(store.get().reconnecting, true)
  assert.equal(store.get().error, "pa_offline")
  assert.equal(store.get().errorField, "transport")

  const d2 = store.applyReadFailure({ lock: false, reconnecting: true, surfaceError: false, retry: true })
  assert.equal(d2, Math.min(BACKOFF.firstMs * 2, BACKOFF.maxMs))
  assert.equal(store.get().error, "")

  store.markRecovered()
  assert.equal(store.get().reconnecting, false)
  assert.equal(store.retryDelayRef.current, BACKOFF.firstMs)
})

test("ChatSendStore manages send flight, left-send settlement, and journal revisions", () => {
  const send = new ChatSendStore({
    text: "hello",
    quote: "",
    busy: false,
    sending: null,
    receipt: null,
    unknown: false,
    recoveringID: "",
    paused: false,
  })
  send.beginSend("cmd-1", "hello", 5)
  assert.equal(send.get().busy, true)
  assert.equal(send.get().sending, "hello")
  assert.equal(send.get().localSend, "cmd-1")
  assert.equal(send.sendBaselineSeqRef.current, 5)
  assert.equal(send.sendInFlightRef.current, true)

  const receipt = { state: "accepted", resource_id: "t1" } as unknown as W.ProjectAssistantReceipt
  send.finishSend(receipt, false, true)
  assert.equal(send.get().busy, false)
  assert.equal(send.get().sending, "hello")
  assert.equal(send.get().receipt, receipt)
  assert.equal(send.get().journalRevision, 1)

  send.settleLeftSend("draft-2", "q1", null, true, null)
  assert.equal(send.get().text, "draft-2")
  assert.equal(send.get().quote, "q1")
  assert.equal(send.get().unknown, true)
  assert.equal(send.get().journalRevision, 2)

  send.setPendingAttachment("k1", { images: [], files: [] })
  assert.ok("k1" in send.get().pendingAttachments)
  send.deletePendingAttachment("k1")
  assert.equal("k1" in send.get().pendingAttachments, false)
})

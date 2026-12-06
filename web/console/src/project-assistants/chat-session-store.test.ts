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

function sampleBot(version = 1, name = "Bot"): W.ProjectAssistantBot {
  return {
    key: { machine_id: "m1", bot_id: "b1" },
    project: { kind: "personal", canonical_id: "p1", machine_id: "m1", project_id: "p1" },
    conversation_id: "c1",
    name,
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

test("ChatSessionStore applies snapshot atomically including turns, callViewFrontier, and refs", () => {
  const store = new ChatSessionStore(true)
  assert.equal(store.get().recoveryRequired, true)
  assert.equal(store.recoveryRef.current, true)

  let notifications = 0
  const unsub = store.subscribe(() => { notifications++ })

  const head = sampleHead(10, 2)
  const bot = sampleBot(2)
  const pendingTurn = { id: "t-pending", state: "queued", fence: head.current_fence } as unknown as W.ProjectAssistantReadTurnSummary
  const lastTurn = { id: "t-last", state: "succeeded", fence: head.current_fence } as unknown as W.ProjectAssistantReadTurnSummary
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
      pending_turns: [pendingTurn],
      last_turn: lastTurn,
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
  assert.equal(store.callViewFrontierRef.current, 10)
  assert.deepEqual(store.get().turns.map(t => t.id), ["t-pending", "t-last"])
  assert.equal(store.get().more, "cur-1")
  assert.equal(store.get().error, "")

  // lockForRecovery clears turns and flips recoveryRef in lockstep.
  store.lockForRecovery()
  assert.equal(store.get().recoveryRequired, true)
  assert.equal(store.recoveryRef.current, true)
  assert.equal(store.get().turns.length, 0)
  unsub()
})

test("ChatSessionStore adoptHead and applyEventPage enforce head monotonicity", () => {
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

  // applyEventPage must not regress head when page has older frontier or bot_version.
  store.applyEventPage({
    mode: "events",
    source: sampleSource(),
    head: sampleHead(11, 4),
    has_more: false,
    next_seq: 12,
  } as unknown as W.ProjectAssistantReadViewResponse, [], { turns: [], activity: [] })
  assert.equal(store.get().head?.event_frontier, 12)
  assert.equal(store.headRef.current?.bot_version, 4)
})

test("ChatSessionStore applyEventPage, prependTimeline, adoptBot, replaceData, and clearHeadContextUsage", () => {
  const store = new ChatSessionStore(false)
  // adoptBot before data loads is a no-op.
  let commits = 0
  const unsub = store.subscribe(() => { commits++ })
  store.adoptBot(sampleBot(1, "Ignored"))
  assert.equal(commits, 0)
  assert.equal(store.get().data, null)

  const head10 = sampleHead(10, 2)
  head10.context_usage = { used_tokens: 100, context_window: 1000 } as unknown as W.ProjectAssistantContextUsage
  const bot2 = sampleBot(2)
  store.applySnapshot({
    contract_version: "1",
    source_epoch: "e1",
    source: sampleSource(),
    head: head10,
    items: [],
    next_cursor: "c0",
    has_more: false,
    next_seq: 10,
    snapshot: { bot: bot2, pending_turns: [], queued_messages: [] },
  } as unknown as W.ProjectAssistantReadViewResponse, {
    contract_version: "1",
    bot: bot2,
    conversation: head10.conversation,
    source: sampleSource(),
  }, [])
  commits = 0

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

  // prependTimeline updates both timeline and cursor in one atomic commit.
  const olderRow = { id: "m0", kind: "message", anchor_message_seq: 1, observed_event_seq: 1 } as unknown as W.ProjectAssistantReadViewItem
  store.prependTimeline([olderRow], "cur-2")
  assert.equal(commits, 2)
  assert.equal(store.get().timeline.length, 1)
  assert.equal(store.timelineRef.current.length, 1)
  assert.equal(store.get().more, "cur-2")

  // clearHeadContextUsage clears only when present.
  store.clearHeadContextUsage()
  assert.equal(store.get().head?.context_usage, undefined)
  const afterClear = commits
  store.clearHeadContextUsage()
  assert.equal(commits, afterClear)

  // adoptBot and replaceData update data and dataRef.
  const renamed = sampleBot(3, "Renamed")
  store.adoptBot(renamed)
  assert.equal(store.get().data?.bot.name, "Renamed")
  assert.equal(store.dataRef.current?.bot.name, "Renamed")
  const fresh2: W.ProjectAssistantGetResponse = {
    contract_version: "1",
    bot: sampleBot(4, "Replaced"),
    conversation: head15.conversation,
    source: sampleSource(),
  }
  store.replaceData(fresh2)
  assert.equal(store.get().data, fresh2)
  assert.equal(store.dataRef.current, fresh2)
  unsub()
})

test("ChatSessionStore failure backoff updates before notify, single-commits, and preserves errorField semantics", () => {
  const store = new ChatSessionStore(false)
  const observedDelays: number[] = []
  let commits = 0
  const unsub = store.subscribe(() => {
    commits++
    observedDelays.push(store.retryDelayRef.current)
  })

  const d1 = store.applyReadFailure({ lock: true, reconnecting: true, surfaceError: true, retry: true }, "pa_offline", "transport")
  assert.equal(d1, BACKOFF.firstMs)
  assert.equal(commits, 1)
  assert.equal(observedDelays[0], Math.min(BACKOFF.firstMs * 2, BACKOFF.maxMs))
  assert.equal(store.get().recoveryRequired, true)
  assert.equal(store.get().reconnecting, true)
  assert.equal(store.get().error, "pa_offline")
  assert.equal(store.get().errorField, "transport")

  // Silent failure clears error code while preserving errorField.
  const d2 = store.applyReadFailure({ lock: false, reconnecting: true, surfaceError: false, retry: true })
  assert.equal(d2, Math.min(BACKOFF.firstMs * 2, BACKOFF.maxMs))
  assert.equal(store.get().error, "")
  assert.equal(store.get().errorField, "transport")

  // clearErrorCodeOnly keeps errorField; clearErrorAndField clears both.
  store.setError("pa_capacity_full", "owned_cleanup")
  store.clearErrorCodeOnly()
  assert.equal(store.get().error, "")
  assert.equal(store.get().errorField, "owned_cleanup")
  store.clearErrorAndField()
  assert.equal(store.get().error, "")
  assert.equal(store.get().errorField, undefined)

  store.markRecovered()
  assert.equal(store.get().reconnecting, false)
  assert.equal(store.retryDelayRef.current, BACKOFF.firstMs)
  unsub()
})

test("ChatSendStore manages send flight, rejection clearing, immutable attachments, and no-op guards", () => {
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
  let commits = 0
  const unsub = send.subscribe(() => { commits++ })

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

  // Equal receipt does not re-notify.
  const beforeSameReceipt = commits
  send.setReceipt(receipt)
  assert.equal(commits, beforeSameReceipt)

  // Unaccepted finishSend clears sending bubble.
  send.beginSend("cmd-2", "retry", 6)
  send.finishSend(null, false, false)
  assert.equal(send.get().sending, null)
  assert.equal(send.get().busy, false)

  send.settleLeftSend("draft-2", "q1", null, true, null)
  assert.equal(send.get().text, "draft-2")
  assert.equal(send.get().quote, "q1")
  assert.equal(send.get().unknown, true)

  send.requestReceiptCheck()
  assert.equal(send.get().receiptCheckRevision, 1)

  // Pending attachments keep prior snapshot immutable and missing-key delete is a no-op.
  const beforeAttach = send.get().pendingAttachments
  send.setPendingAttachment("k1", { images: [], files: [] })
  assert.equal("k1" in beforeAttach, false)
  assert.ok("k1" in send.get().pendingAttachments)
  const beforeMissingDelete = commits
  send.deletePendingAttachment("missing-key")
  assert.equal(commits, beforeMissingDelete)
  send.deletePendingAttachment("k1")
  assert.equal("k1" in send.get().pendingAttachments, false)
  unsub()
})

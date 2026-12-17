import { describe, it } from "node:test"
import assert from "node:assert/strict"
import type * as W from "@clawdline/contract"
import { partitionChatTraces } from "./chat-traces.ts"

const fence: W.ProjectAssistantFence = {
  key: { machine_id: "m1", bot_id: "b1" },
  project: { machine_id: "m1", project_id: "p1", canonical_id: "/repo", kind: "repository" },
  conversation_id: "c1",
  binding_id: "bind-1",
  generation: 1,
}

function msg(overrides: Partial<W.ProjectAssistantMessage> & { id: string; seq: number; kind: W.ProjectAssistantMessage["kind"]; turn_id: string }): W.ProjectAssistantMessage {
  return {
    fence,
    text: overrides.id,
    quote_message_id: "",
    at: "2026-12-17T07:30:00Z",
    ...overrides,
  }
}

function trace(turnID: string, id: string, category = "tool_call"): W.ProjectAssistantReadTraceSummary {
  return {
    id: `${turnID}:${id}`,
    turn_id: turnID,
    category,
    complete: true,
    detail_cursor: `cur-${turnID}-${id}`,
  }
}

describe("partitionChatTraces", () => {
  it("drops historical unloaded turns instead of collapsing 59+ steps under live progress", () => {
    const messages = [
      msg({ id: "m-2750", seq: 2750, kind: "notice", turn_id: "routine-live" }),
      msg({ id: "m-2751", seq: 2751, kind: "user", turn_id: "queued-1" }),
    ]
    const liveTraces = Array.from({ length: 26 }, (_, i) => trace("routine-live", `s-${i}`))
    // 59 non-internal steps across 15 historical turns not in loaded messages/turns
    const oldTraces: W.ProjectAssistantReadTraceSummary[] = []
    for (let t = 0; t < 15; t++) {
      const count = t < 2 ? 16 : t === 2 ? 8 : t === 3 ? 3 : t < 9 ? 2 : 1
      for (let i = 0; i < count; i++) {
        oldTraces.push(trace(`old-turn-${t}`, `s-${i}`))
      }
    }
    assert.equal(oldTraces.length, 59)

    const result = partitionChatTraces({
      messages,
      queuedIDs: new Set(["m-2751"]),
      chatTimeline: [{ id: "m-2750", kind: "message", anchor_message_seq: 2750, observed_event_seq: 1, message: messages[0] }],
      turns: [{ id: "routine-live" }, { id: "queued-1" }],
      traceSummaries: [...liveTraces, ...oldTraces],
      liveTraceTurn: "routine-live",
      traceMore: "cursor-even-older",
      briefID: undefined,
      reviewTask: new Map(),
    })

    assert.equal(result.liveSteps.length, 26)
    assert.deepEqual(result.orphanTraceGroups, [])
  })

  it("anchors in-window notice, exchange, and thread brief rows instead of making them orphans", () => {
    const exchangeRef = {
      id: "ex-1",
      source: { key: { machine_id: "m1", bot_id: "b2" }, conversation_id: "c2" },
      target: { key: { machine_id: "m1", bot_id: "b1" }, conversation_id: "c1" },
      outcome: "answered",
    } as unknown as W.ProjectAssistantExchange

    const messages = [
      msg({ id: "brief-1", seq: 1, kind: "user", turn_id: "brief-turn" }),
      msg({ id: "routine-notice-1", seq: 2, kind: "notice", turn_id: "routine-done" }),
      msg({ id: "ex-msg-1", seq: 3, kind: "notice", turn_id: "exchange-turn", exchange: exchangeRef }),
      msg({ id: "ex-msg-2", seq: 4, kind: "assistant", turn_id: "exchange-turn", exchange: exchangeRef }),
    ]

    const result = partitionChatTraces({
      messages,
      queuedIDs: new Set(),
      chatTimeline: messages.map((m) => ({ id: m.id, kind: "message", anchor_message_seq: m.seq, observed_event_seq: 1, message: m })),
      turns: [],
      traceSummaries: [
        trace("brief-turn", "b-1"),
        trace("routine-done", "r-1"),
        trace("exchange-turn", "e-1"),
      ],
      liveTraceTurn: undefined,
      traceMore: "",
      briefID: "brief-1",
      reviewTask: new Map(),
    })

    assert.equal(result.turnAnchors.get("brief-turn"), "brief-1")
    assert.equal(result.turnAnchors.get("routine-done"), "routine-notice-1")
    // Duplicate exchange message (ex-msg-2) does not render a second card; first exchange message anchors it.
    assert.equal(result.turnAnchors.get("exchange-turn"), "ex-msg-1")
    assert.deepEqual(result.orphanTraceGroups, [])
  })

  it("groups legitimate in-window unanchored turns per turn_id and filters internal traces", () => {
    const messages = [
      msg({ id: "m-restart", seq: 10, kind: "notice", turn_id: "turn-restart", notice: { key: "restart_continuation" } }),
    ]

    const result = partitionChatTraces({
      messages,
      queuedIDs: new Set(),
      chatTimeline: [],
      turns: [{ id: "turn-restart" }, { id: "turn-silent-last" }],
      traceSummaries: [
        trace("turn-silent-last", "t-internal", "tool_activity"),
        trace("turn-silent-last", "t-1"),
        trace("turn-restart", "r-1"),
        trace("turn-silent-last", "t-2"),
        trace("unloaded-old", "o-1"),
      ],
      liveTraceTurn: undefined,
      traceMore: "cursor-more",
      briefID: undefined,
      reviewTask: new Map(),
    })

    assert.equal(result.orphanTraceGroups.length, 2)
    assert.equal(result.orphanTraceGroups[0].turnID, "turn-silent-last")
    assert.equal(result.orphanTraceGroups[0].rows.length, 2)
    assert.equal(result.orphanTraceGroups[0].more, false)
    assert.equal(result.orphanTraceGroups[1].turnID, "turn-restart")
    assert.equal(result.orphanTraceGroups[1].rows.length, 1)
    assert.equal(result.orphanTraceGroups[1].more, false)
  })

  it("re-anchors older turns as soon as earlier messages are loaded into the window", () => {
    const traces = [trace("older-turn", "s-1"), trace("older-turn", "s-2")]
    const before = partitionChatTraces({
      messages: [msg({ id: "m-new", seq: 20, kind: "user", turn_id: "new-turn" })],
      queuedIDs: new Set(),
      chatTimeline: [],
      turns: [{ id: "new-turn" }],
      traceSummaries: traces,
      liveTraceTurn: undefined,
      traceMore: "",
      briefID: undefined,
      reviewTask: new Map(),
    })
    assert.deepEqual(before.orphanTraceGroups, [])
    assert.equal(before.turnAnchors.has("older-turn"), false)

    const loaded = [
      msg({ id: "m-old", seq: 5, kind: "assistant", turn_id: "older-turn" }),
      msg({ id: "m-new", seq: 20, kind: "user", turn_id: "new-turn" }),
    ]
    const after = partitionChatTraces({
      messages: loaded,
      queuedIDs: new Set(),
      chatTimeline: loaded.map((m) => ({ id: m.id, kind: "message", anchor_message_seq: m.seq, observed_event_seq: 1, message: m })),
      turns: [{ id: "new-turn" }],
      traceSummaries: traces,
      liveTraceTurn: undefined,
      traceMore: "",
      briefID: undefined,
      reviewTask: new Map(),
    })
    assert.equal(after.turnAnchors.get("older-turn"), "m-old")
    assert.deepEqual(after.orphanTraceGroups, [])
  })

  it("keeps user > assistant > notice anchor precedence and skips suppressed work-review notices", () => {
    const workLink = { id: "w-1", task_id: "task-1", turn_id: "origin-turn", state: "completed" } as unknown as W.ProjectAssistantWorkLink
    const messages = [
      msg({ id: "m-notice", seq: 1, kind: "notice", turn_id: "t-mixed" }),
      msg({ id: "m-assist", seq: 2, kind: "assistant", turn_id: "t-mixed" }),
      msg({ id: "m-user", seq: 3, kind: "user", turn_id: "t-mixed" }),
      msg({ id: "m-review", seq: 4, kind: "notice", turn_id: "t-review", notice: { key: "work_review", cause: "task-1" } }),
    ]
    const result = partitionChatTraces({
      messages,
      queuedIDs: new Set(),
      chatTimeline: [
        { id: "w-1", kind: "work", anchor_message_seq: 1, observed_event_seq: 1, work: workLink },
      ],
      turns: [],
      traceSummaries: [trace("t-mixed", "s-1"), trace("t-review", "r-1")],
      liveTraceTurn: undefined,
      traceMore: "",
      briefID: undefined,
      reviewTask: new Map([["t-review", "task-1"]]),
    })

    assert.equal(result.turnAnchors.get("t-mixed"), "m-user")
    assert.equal(result.turnAnchors.has("t-review"), false)
    assert.equal(result.cardTrace("t-review"), true)
    assert.deepEqual(result.orphanTraceGroups, [])
  })
})

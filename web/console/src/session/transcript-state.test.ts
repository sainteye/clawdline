import assert from "node:assert/strict"
import test from "node:test"
import type { TranscriptPage } from "@clawdline/contract"
import {
  ASK_MARK,
  appendEarlierPage,
  applyRefreshedEarlierPages,
  blocksOf,
  computeTranscriptFollow,
  firstLine,
  foldKey,
  foldedRunDescription,
  mergeTranscriptEntries,
  nativeRunLength,
  parseAsk,
  settleJumpState,
  toggleFoldExpanded,
  transcriptDrawnSignature,
  transcriptRowMovedKey,
  transcriptScrollDestination,
  transcriptWaitingSince,
  worthDrawing,
} from "./transcript-state.ts"

function page(entries: Array<{ role: string; text: string }>, readBefore?: number): TranscriptPage {
  return {
    id: "%1",
    signature: "sig-" + entries.length,
    evidence: "transcript",
    entries: entries as TranscriptPage["entries"],
    readBefore,
  } as TranscriptPage
}

test("toggleFoldExpanded remembers closed default-open folds and removes closed default-closed folds", () => {
  const s1 = toggleFoldExpanded({}, "k1", false)
  assert.deepEqual(s1, { k1: true })
  const s2 = toggleFoldExpanded(s1, "k1", false)
  assert.deepEqual(s2, {})

  const d1 = toggleFoldExpanded({}, "k2", true)
  assert.deepEqual(d1, { k2: false })
  const d2 = toggleFoldExpanded(d1, "k2", true)
  assert.deepEqual(d2, { k2: true })
})

test("earlier history paging appends, refreshes by cursor, and merges chronologically with latest page", () => {
  const base = page([{ role: "user", text: "mid" }, { role: "assistant", text: "tail" }], 100)
  const older1 = page([{ role: "user", text: "early-2" }], 50)
  const older2 = page([{ role: "user", text: "early-1" }], 20)

  const e1 = appendEarlierPage(null, base, older1)
  const e2 = appendEarlierPage(e1, base, older2)
  const latest = page([{ role: "assistant", text: "tail" }, { role: "user", text: "newest" }])

  assert.deepEqual(
    mergeTranscriptEntries(latest, e2).map((row) => row.text),
    ["early-1", "early-2", "mid", "tail", "newest"],
  )

  const updatedBase = page([{ role: "user", text: "mid-revised" }, { role: "assistant", text: "tail" }], 100)
  const updatedOlder1 = page([{ role: "user", text: "early-2-revised" }], 50)
  const refreshed = applyRefreshedEarlierPages(e2, new Map([[50, updatedOlder1], [100, updatedBase]]))
  assert.deepEqual(
    mergeTranscriptEntries(latest, refreshed).map((row) => row.text),
    ["early-1", "early-2-revised", "mid-revised", "tail", "newest"],
  )
  assert.deepEqual(mergeTranscriptEntries(null, e2), [])
  assert.equal(applyRefreshedEarlierPages(null, new Map()), null)
})

test("follow window, waiting clock, row-moved key, drawn signature, and scroll destination transitions are deterministic", () => {
  const f1 = computeTranscriptFollow({
    cards: [{ state: "sending", sentAt: 1000 }],
    protocolOwned: true,
    previousNativeSendAt: 0,
    now: 1200,
    followWindowMs: 5000,
  })
  assert.deepEqual(f1, { nextNativeSendAt: 1000, newestSendAt: 1000, following: true })

  // Even after the card disappears, protocol-owned sessions stay in the follow window until timeout.
  const f2 = computeTranscriptFollow({
    cards: [],
    protocolOwned: true,
    previousNativeSendAt: f1.nextNativeSendAt,
    now: 4000,
    followWindowMs: 5000,
  })
  assert.equal(f2.following, true)
  const f3 = computeTranscriptFollow({
    cards: [],
    protocolOwned: true,
    previousNativeSendAt: f1.nextNativeSendAt,
    now: 7000,
    followWindowMs: 5000,
  })
  assert.equal(f3.following, false)

  assert.equal(transcriptWaitingSince({ failingSince: null, pending: true, hasData: false, initialReadAt: 500 }), 500)
  assert.equal(transcriptWaitingSince({ failingSince: 800, pending: false, hasData: false, initialReadAt: 500 }), 500)
  assert.equal(transcriptWaitingSince({ failingSince: 800, pending: false, hasData: true, initialReadAt: 500 }), 800)

  assert.equal(
    transcriptRowMovedKey({ agentId: "a1", agentRow: { at: 42, state: "running" }, agentTimed: true }),
    "42:running",
  )
  assert.equal(
    transcriptDrawnSignature({ data: { signature: "abc" }, cards: [{ token: "t1", state: "sending" }], working: true }),
    "abc|t1:sending|working",
  )
  assert.equal(transcriptDrawnSignature({ data: null, cards: [], working: false }), undefined)

  const same = { shown: true, fresh: false }
  assert.equal(settleJumpState(same, { shown: true, fresh: false }), same)
  assert.deepEqual(
    transcriptScrollDestination({ newestFirst: false, scrollHeight: 5000, clientHeight: 500, scrollTop: 100 }),
    { end: 4500, preJumpTop: 4000 },
  )
  assert.deepEqual(
    transcriptScrollDestination({ newestFirst: true, scrollHeight: 5000, clientHeight: 500, scrollTop: 200 }),
    { end: 0, preJumpTop: null },
  )
})

test("blocksOf groups plain, native, explored, structured, and ask blocks and foldKey distinguishes payloads", () => {
  const askText = ASK_MARK + JSON.stringify([{ h: "Mode", q: "Pick one", m: false, o: [{ l: "Fast", d: "Quick" }] }])
  assert.deepEqual(parseAsk(askText), [{ header: "Mode", text: "Pick one", multi: false, options: [{ label: "Fast", note: "Quick" }] }])
  assert.deepEqual(parseAsk(ASK_MARK + "{bad json"), [])
  assert.equal(parseAsk("plain text"), null)

  const entries = [
    { role: "user", text: "hi" },
    { role: "tool", tool: "Bash", text: "ls" },
    { role: "tool", tool: "mcp__github__list", text: "prs" },
    { role: "tool", tool: "AskUserQuestion", text: askText },
    { role: "tool", tool: "Explore", text: "e1", activity: { kind: "explored", actions: [] } },
    { role: "tool", tool: "Explore", text: "e2", activity: { kind: "explored", actions: [] } },
    { role: "tool", tool: "Plan", text: "p1", plan: [{ step: "Do it", status: "pending" }] },
    { role: "tool", tool: "Bash", text: "go test" },
  ] as Parameters<typeof blocksOf>[0]

  const blocks = blocksOf(entries, true, "claude")
  assert.deepEqual(
    blocks.map((b) => ({ kind: b.kind, count: b.rows.length, live: b.kind === "run" ? b.live : undefined })),
    [
      { kind: "entry", count: 1, live: undefined },
      { kind: "run", count: 2, live: false },
      { kind: "ask", count: 1, live: undefined },
      { kind: "explored", count: 2, live: undefined },
      { kind: "entry", count: 1, live: undefined },
      { kind: "run", count: 1, live: true },
    ],
  )
  // Trailing run stays non-live when session is idle.
  assert.equal(blocksOf(entries, false, "claude").at(-1)?.kind, "run")
  assert.equal((blocksOf(entries, false, "claude").at(-1) as { live?: boolean }).live, false)

  // Antigravity groups adjacent native read/search activities into one native block.
  const nativeEntries = [
    { role: "tool", tool: "read", text: "a", activity: { kind: "called" } },
    { role: "tool", tool: "search", text: "b", activity: { kind: "called" } },
    { role: "tool", tool: "write", text: "c", activity: { kind: "called" } },
  ] as Parameters<typeof blocksOf>[0]
  assert.equal(nativeRunLength(nativeEntries, 0), 2)
  assert.deepEqual(
    blocksOf(nativeEntries, false, "antigravity").map((b) => ({ kind: b.kind, count: b.rows.length })),
    [{ kind: "native", count: 2 }, { kind: "native", count: 1 }],
  )

  assert.equal(foldedRunDescription(["mcp__github__pr", "Bash", "Bash", "Read"]), "Called github, ran 2 shell commands, Read")
  assert.equal(firstLine("  first   line \n second"), "first line")
  assert.equal(firstLine("   "), "…")
  assert.equal(worthDrawing({ role: "tool", text: "   ---   " } as never), false)
  assert.equal(worthDrawing({ role: "tool", text: "ok" } as never), true)

  // foldKey must differentiate tool names, text, fileChanges, and detail references.
  const k1 = foldKey([entries[1]!])
  const k2 = foldKey([entries[2]!])
  const kDetail = foldKey([{ ...entries[1]!, detail: { reference: "ref-1" } as never }])
  const kPatch = foldKey([{ ...entries[1]!, fileChanges: [{ path: "a.go", kind: "update" }] as never }])
  assert.notEqual(k1, k2)
  assert.notEqual(k1, kDetail)
  assert.notEqual(k1, kPatch)
})

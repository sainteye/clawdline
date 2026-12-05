import assert from "node:assert/strict"
import test from "node:test"
import type { TranscriptPage } from "@clawdline/contract"
import {
  ASK_MARK,
  appendEarlierPage,
  applyRefreshedEarlierPages,
  blocksOf,
  computeTranscriptFollow,
  foldKey,
  foldedRunDescription,
  mergeTranscriptEntries,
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

  const updatedOlder1 = page([{ role: "user", text: "early-2-revised" }], 50)
  const refreshed = applyRefreshedEarlierPages(e2, new Map([[50, updatedOlder1]]))
  assert.deepEqual(
    mergeTranscriptEntries(latest, refreshed).map((row) => row.text),
    ["early-1", "early-2-revised", "mid", "tail", "newest"],
  )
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

test("blocksOf groups plain tool runs, marks trailing live runs, separates ask blocks, and formats folded descriptions", () => {
  const askText = ASK_MARK + JSON.stringify([{ h: "Mode", q: "Pick one", m: false, o: [{ l: "Fast", d: "Quick" }] }])
  const parsed = parseAsk(askText)
  assert.deepEqual(parsed, [{ header: "Mode", text: "Pick one", multi: false, options: [{ label: "Fast", note: "Quick" }] }])

  const entries = [
    { role: "user", text: "hi" },
    { role: "tool", tool: "Bash", text: "ls" },
    { role: "tool", tool: "mcp__github__list", text: "prs" },
    { role: "tool", tool: "AskUserQuestion", text: askText },
    { role: "tool", tool: "Bash", text: "go test" },
  ] as Parameters<typeof blocksOf>[0]

  const blocks = blocksOf(entries, true, "claude")
  assert.deepEqual(
    blocks.map((b) => ({ kind: b.kind, count: b.rows.length, live: b.kind === "run" ? b.live : undefined })),
    [
      { kind: "entry", count: 1, live: undefined },
      { kind: "run", count: 2, live: false },
      { kind: "ask", count: 1, live: undefined },
      { kind: "run", count: 1, live: true },
    ],
  )
  assert.equal(foldedRunDescription(["mcp__github__pr", "Bash", "Bash", "Read"]), "Called github, ran 2 shell commands, Read")
  assert.equal(worthDrawing({ role: "tool", text: "   ---   " } as never), false)
  assert.equal(worthDrawing({ role: "tool", text: "ok" } as never), true)
  assert.equal(foldKey([entries[1]!]), foldKey([entries[1]!]))
})

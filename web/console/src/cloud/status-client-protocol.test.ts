import assert from "node:assert/strict"
import test from "node:test"
import {
  LOCAL_MACHINE,
  boardReportSelection,
  channelSegment,
  decodedChannelSegment,
  sessionIdentity,
  sessionIdentityKey,
} from "./client-identity.ts"
import {
  READ_COMPRESSION_SUFFIX,
  applyTranscriptDelta,
  pinnedRead,
  pinnedReadName,
  pinnedReplyMatches,
  statusChannel,
} from "./status-client-protocol.ts"

const VERSION_A = "a".repeat(64)
const VERSION_B = "b".repeat(64)

test("client-identity helpers preserve encoding round-trips and validate bounds", () => {
  assert.equal(decodedChannelSegment(channelSegment("mac|one/two")), "mac|one/two")
  assert.deepEqual(sessionIdentity("sess-1"), { machine: LOCAL_MACHINE, session: "sess-1" })
  assert.equal(sessionIdentityKey({ machine: "m1", id: "s1" }), "m1\u0000s1")
  assert.equal(boardReportSelection("item-1", "rep-1"), "report:item-1:rep-1")
  assert.throws(() => boardReportSelection("", "rep-1"), TypeError)
  assert.throws(() => boardReportSelection("i".repeat(195), "r".repeat(10)), TypeError)
})

test("pinnedRead and pinnedReadName handle execution pinning and gzip suffix consistently", () => {
  assert.equal(pinnedRead("transcript", { expected_generation: "0".repeat(32) }), true)
  assert.equal(pinnedRead("transcript", {}), false)
  assert.equal(pinnedRead("sessions.list", { request: "req-1" }), true)
  assert.equal(pinnedReadName("info", { parts: "summary", accept_encoding: "gzip-v1" }), "info.summary" + READ_COMPRESSION_SUFFIX)
  assert.equal(pinnedReadName("transcript", { before: 12, revision: "r2", view: "compact" }), "transcript.before.12.revision.r2.view.compact")
  assert.equal(pinnedReadName("transcript", { before: 0 }), null)
})

test("applyTranscriptDelta splices valid ranges and refuses stale or mismatched cursors", () => {
  const held = {
    id: "sess-1",
    version: VERSION_A,
    signature: "sig-a",
    evidence: "transcript",
    entries: [
      { role: "user", text: "first" },
      { role: "assistant", text: "second" },
      { role: "user", text: "third" },
    ],
  }
  const updated = applyTranscriptDelta(
    held,
    {
      baseVersion: VERSION_A,
      entryCount: 4,
      delta: [
        { start: 1, deleteCount: 1, entries: [{ role: "assistant", text: "revised" }] },
        { start: 3, deleteCount: 0, entries: [{ role: "assistant", text: "fourth" }] },
      ],
      page: {
        id: "sess-1",
        version: VERSION_B,
        signature: "sig-b",
        evidence: "transcript",
        entries: [],
      },
    },
    "sess-1",
  )
  assert.deepEqual(
    updated.entries.map((row) => row.text),
    ["first", "revised", "third", "fourth"],
  )

  assert.throws(
    () =>
      applyTranscriptDelta(
        held,
        {
          baseVersion: VERSION_B,
          entryCount: 3,
          delta: [],
          page: { id: "sess-1", version: VERSION_B, signature: "sig-b", evidence: "transcript", entries: [] },
        },
        "sess-1",
      ),
    { code: "transcript_cursor_stale" },
  )
})

test("pinnedReplyMatches and statusChannel enforce exact matching and ss/ channel validation", () => {
  assert.equal(
    pinnedReplyMatches(
      { read: "skills", machine_id: "m1", session_id: "s1", expected_generation: "g1", seq: 4 },
      { read: "skills", machineID: "m1", sessionID: "s1", generation: "g1", seq: 4 },
    ),
    true,
  )
  assert.equal(
    pinnedReplyMatches(
      { read: "skills", machine_id: "m1", session_id: "s1", expected_generation: "g2", seq: 4 },
      { read: "skills", machineID: "m1", sessionID: "s1", generation: "g1", seq: 4 },
    ),
    false,
  )

  const parsed = statusChannel({
    v: 1,
    ch: "ss/mac%7C1/sess%2F2",
    seq: 1,
    ts: 1_700_000_000_000,
    sender: "mac-1",
    class: "stream",
    key_id: "k-1",
    nonce: "AAAAAAAAAAAAAAAA",
    ct: "AAAAAAAAAAAAAAAAAAAAAA==",
    sig: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==",
  })
  assert.deepEqual(parsed, { machine: "mac|1", session: "sess/2" })
  assert.equal(statusChannel({ ch: "s/mac/sess" }), null)
})

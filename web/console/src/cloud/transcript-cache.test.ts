import assert from "node:assert/strict"
import { describe, it } from "node:test"
import type { TranscriptPage } from "@clawdline/contract"
import {
  AbandonedRead,
  TRANSCRIPT_EXPECT_MS,
  TRANSCRIPT_EXPECT_REREAD_MS,
  TRANSCRIPT_LINE_REREAD_MS,
  TRANSCRIPT_MAX_REUSE_MS,
} from "./relay-read-helpers.ts"
import { TranscriptReadCache } from "./transcript-cache.ts"

function pageOf(signature: string, evidence: TranscriptPage["evidence"] = "screen"): TranscriptPage {
  return {
    id: "sess-1",
    entries: [],
    signature,
    evidence,
  }
}

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (err: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe("TranscriptReadCache", () => {
  it("reuses cached terminal transcript until row moves, line ages past 15s, or max reuse expires", async () => {
    let clock = 10_000
    let fetches = 0
    const cache = new TranscriptReadCache(() => clock)

    const r1 = await cache.read({
      session: "s1", rowKey: "k1", line: "L1", fresh: false,
      fetch: async () => pageOf(`sig-${++fetches}`),
    })
    assert.equal(r1.reused, false)
    assert.equal(r1.page.signature, "sig-1")

    // Unchanged row within reuse window -> reused.
    clock += 5_000
    const r2 = await cache.read({
      session: "s1", rowKey: "k1", line: "L1", fresh: false,
      fetch: async () => pageOf(`sig-${++fetches}`),
    })
    assert.equal(r2.reused, true)
    assert.equal(fetches, 1)

    // Line moved before TRANSCRIPT_LINE_REREAD_MS -> still reused.
    clock += 5_000 // age = 10s
    const r3 = await cache.read({
      session: "s1", rowKey: "k1", line: "L2", fresh: false,
      fetch: async () => pageOf(`sig-${++fetches}`),
    })
    assert.equal(r3.reused, true)
    assert.equal(fetches, 1)

    // Line moved at >= TRANSCRIPT_LINE_REREAD_MS -> refetches.
    clock += TRANSCRIPT_LINE_REREAD_MS // age >= 15s
    const r4 = await cache.read({
      session: "s1", rowKey: "k1", line: "L2", fresh: false,
      fetch: async () => pageOf(`sig-${++fetches}`),
    })
    assert.equal(r4.reused, false)
    assert.equal(r4.page.signature, "sig-2")

    // Row key moved immediately refetches.
    clock += 1_000
    const r5 = await cache.read({
      session: "s1", rowKey: "k2", line: "L2", fresh: false,
      fetch: async () => pageOf(`sig-${++fetches}`),
    })
    assert.equal(r5.reused, false)
    assert.equal(fetches, 3)

    // Reaching TRANSCRIPT_MAX_REUSE_MS refetches even when row and line are unchanged.
    clock += TRANSCRIPT_MAX_REUSE_MS
    const r6 = await cache.read({
      session: "s1", rowKey: "k2", line: "L2", fresh: false,
      fetch: async () => pageOf(`sig-${++fetches}`),
    })
    assert.equal(r6.reused, false)
    assert.equal(fetches, 4)
  })

  it("uses the shorter reread window for native ACP structured transcripts", async () => {
    let clock = 50_000
    let fetches = 0
    const cache = new TranscriptReadCache(() => clock)

    await cache.read({
      session: "acp-1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => pageOf(`acp:${++fetches}`, "structured"),
    })
    clock += TRANSCRIPT_EXPECT_REREAD_MS - 1
    const within = await cache.read({
      session: "acp-1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => pageOf(`acp:${++fetches}`, "structured"),
    })
    assert.equal(within.reused, true)

    clock += 1
    const expired = await cache.read({
      session: "acp-1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => pageOf(`acp:${++fetches}`, "structured"),
    })
    assert.equal(expired.reused, false)
    assert.equal(fetches, 2)
  })

  it("coalesces concurrent non-fresh reads, aborts only when all callers abort, marks stale, and ignores late resolves", async () => {
    const cache = new TranscriptReadCache(() => 1_000)
    const gate = deferred<TranscriptPage>()
    let underlyingAborted = false
    let fetches = 0

    const c1 = new AbortController()
    const c2 = new AbortController()
    const p1 = cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false, signal: c1.signal,
      fetch: async (_held, sig) => {
        fetches++
        sig.addEventListener("abort", () => { underlyingAborted = true })
        return gate.promise
      },
    })
    const p2 = cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false, signal: c2.signal,
      fetch: async () => {
        fetches++
        return pageOf("never")
      },
    })

    // First caller aborts: second caller still keeps underlying fetch alive.
    c1.abort()
    await assert.rejects(p1, AbandonedRead)
    assert.equal(underlyingAborted, false)

    gate.resolve(pageOf("shared-sig"))
    const r2 = await p2
    assert.equal(r2.reused, true)
    assert.equal(r2.page.signature, "shared-sig")
    assert.equal(fetches, 1)

    // Sole caller aborts a fresh read against a warm cache: underlying signal
    // aborts, any late resolve is discarded (not cached), and the warm cache is
    // marked stale so the next read with the same rowKey refetches.
    const gate2 = deferred<TranscriptPage>()
    let secondAborted = false
    const c3 = new AbortController()
    const p3 = cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: true, signal: c3.signal,
      fetch: async (_held, sig) => {
        fetches++
        sig.addEventListener("abort", () => { secondAborted = true })
        return gate2.promise
      },
    })
    c3.abort()
    await assert.rejects(p3, AbandonedRead)
    assert.equal(secondAborted, true)

    // Late resolution of an aborted flight must not overwrite cache or clear stale.
    gate2.resolve(pageOf("late-aborted-sig"))
    await gate2.promise
    await Promise.resolve()

    const afterAbort = await cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false,
      fetch: async (held) => {
        fetches++
        assert.equal(held?.signature, "shared-sig")
        return pageOf("refetched-after-abort")
      },
    })
    assert.equal(afterAbort.reused, false)
    assert.equal(afterAbort.page.signature, "refetched-after-abort")
    assert.equal(fetches, 3)
  })

  it("forces fresh callers to wait out an earlier in-flight read and share a newer flight started after them", async () => {
    const clock = 20_000
    const cache = new TranscriptReadCache(() => clock)
    const gate1 = deferred<TranscriptPage>()
    const gate2 = deferred<TranscriptPage>()
    let fetches = 0

    const p1 = cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => {
        fetches++
        return gate1.promise
      },
    })
    const pFresh1 = cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: true,
      fetch: async (held) => {
        fetches++
        assert.equal(held?.signature, "before-write")
        return gate2.promise
      },
    })
    const pFresh2 = cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: true,
      fetch: async () => {
        fetches++
        return pageOf("should-have-shared-newer-flight")
      },
    })

    gate1.resolve(pageOf("before-write"))
    const r1 = await p1
    assert.equal(r1.page.signature, "before-write")

    gate2.resolve(pageOf("after-write"))
    const [rFresh1, rFresh2] = await Promise.all([pFresh1, pFresh2])
    assert.equal(rFresh1.reused, false)
    assert.equal(rFresh1.page.signature, "after-write")
    assert.equal(rFresh2.reused, true)
    assert.equal(rFresh2.page.signature, "after-write")
    assert.equal(fetches, 2)
  })

  it("honors post-write expectation window and clears it permanently once signature changes", async () => {
    let clock = 30_000
    let fetches = 0
    const cache = new TranscriptReadCache(() => clock)

    await cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => pageOf("sig-a"),
    })
    fetches = 1

    // Refused write marks stale for next read without opening an expectation window.
    cache.wrote("s1", "refused")
    const afterRefused = await cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => { fetches++; return pageOf("sig-a") },
    })
    assert.equal(afterRefused.reused, false)
    assert.equal(fetches, 2)

    clock += TRANSCRIPT_EXPECT_REREAD_MS + 100
    const steadyAfterRefused = await cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => { fetches++; return pageOf("sig-should-not-run") },
    })
    assert.equal(steadyAfterRefused.reused, true)
    assert.equal(fetches, 2)

    // Accepted write opens expectation window: short rereads while signature stays sig-a.
    cache.wrote("s1", "done")
    const firstExpect = await cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => { fetches++; return pageOf("sig-a") },
    })
    assert.equal(firstExpect.reused, false)
    assert.equal(fetches, 3)

    clock += TRANSCRIPT_EXPECT_REREAD_MS - 1
    const reusedDuringExpect = await cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => { fetches++; return pageOf("sig-a") },
    })
    assert.equal(reusedDuringExpect.reused, true)

    clock += 2
    const movedSig = await cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => { fetches++; return pageOf("sig-b") },
    })
    assert.equal(movedSig.reused, false)
    assert.equal(movedSig.page.signature, "sig-b")
    assert.equal(fetches, 4)

    // Even if a later fresh read returns the original signature "sig-a" while
    // still inside the old TRANSCRIPT_EXPECT_MS horizon, the cleared expectUntil
    // ensures normal 30s reuse applies (not the 4s expectation reread window).
    const backToA = await cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: true,
      fetch: async () => { fetches++; return pageOf("sig-a") },
    })
    assert.equal(backToA.page.signature, "sig-a")
    assert.equal(fetches, 5)

    clock += Math.min(TRANSCRIPT_EXPECT_MS - 1_000, TRANSCRIPT_EXPECT_REREAD_MS + 5_000)
    const reusedAfterClearedExpect = await cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => { fetches++; return pageOf("sig-should-not-run") },
    })
    assert.equal(reusedAfterClearedExpect.reused, true)
    assert.equal(fetches, 5)
  })
})

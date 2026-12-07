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

  it("coalesces concurrent non-fresh reads and aborts underlying fetch only when all callers abort", async () => {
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

    // When the sole caller aborts, the underlying signal aborts and marks cache stale.
    const gate2 = deferred<TranscriptPage>()
    let secondAborted = false
    const c3 = new AbortController()
    const p3 = cache.read({
      session: "s1", rowKey: "k2", line: "", fresh: false, signal: c3.signal,
      fetch: async (_held, sig) => {
        sig.addEventListener("abort", () => { secondAborted = true })
        return gate2.promise
      },
    })
    c3.abort()
    await assert.rejects(p3, AbandonedRead)
    assert.equal(secondAborted, true)
    gate2.reject(new AbandonedRead("transcript"))
    await new Promise((r) => setTimeout(r, 0))
  })

  it("forces fresh callers to wait out an earlier in-flight read and then refetch", async () => {
    let clock = 20_000
    const cache = new TranscriptReadCache(() => clock)
    const gate1 = deferred<TranscriptPage>()
    let fetches = 0

    const p1 = cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => {
        fetches++
        return gate1.promise
      },
    })
    const pFresh = cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: true,
      fetch: async (held) => {
        fetches++
        assert.equal(held?.signature, "before-write")
        return pageOf("after-write")
      },
    })

    gate1.resolve(pageOf("before-write"))
    const [r1, rFresh] = await Promise.all([p1, pFresh])
    assert.equal(r1.page.signature, "before-write")
    assert.equal(rFresh.reused, false)
    assert.equal(rFresh.page.signature, "after-write")
    assert.equal(fetches, 2)
  })

  it("honors post-write expectation window and clears it once signature changes", async () => {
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

    // Signature moved -> expectation window cleared -> normal reuse window applies.
    clock += Math.min(TRANSCRIPT_EXPECT_MS, TRANSCRIPT_EXPECT_REREAD_MS + 5_000)
    const reusedNormal = await cache.read({
      session: "s1", rowKey: "k1", line: "", fresh: false,
      fetch: async () => { fetches++; return pageOf("sig-c") },
    })
    assert.equal(reusedNormal.reused, true)
    assert.equal(fetches, 4)
  })
})

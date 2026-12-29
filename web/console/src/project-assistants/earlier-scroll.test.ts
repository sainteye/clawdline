import { test } from "node:test"
import assert from "node:assert/strict"
import {
  earlierLoadThreshold,
  pickReadingAnchor,
  resolveRestoredScrollTop,
  shouldAutoLoadEarlier,
} from "./earlier-scroll.ts"

test("earlierLoadThreshold scales with viewport height", () => {
  assert.equal(earlierLoadThreshold(0), 0)
  assert.equal(earlierLoadThreshold(800), 600)
  assert.equal(earlierLoadThreshold(600), 450)
})

test("shouldAutoLoadEarlier requires upward scroll after user interaction", () => {
  const base = {
    scrollTop: 300,
    lastScrollTop: 500,
    clientHeight: 800,
    hasMore: true,
    loading: false,
    paused: false,
    userInteracted: true,
  }
  assert.equal(shouldAutoLoadEarlier(base), true)
  assert.equal(shouldAutoLoadEarlier({ ...base, userInteracted: false }), false, "programmatic scroll never auto-loads")
  assert.equal(shouldAutoLoadEarlier({ ...base, hasMore: false }), false)
  assert.equal(shouldAutoLoadEarlier({ ...base, loading: true }), false)
  assert.equal(shouldAutoLoadEarlier({ ...base, paused: true }), false)
  assert.equal(shouldAutoLoadEarlier({ ...base, scrollTop: 650, lastScrollTop: 700 }), false, "outside lookahead band")
  assert.equal(shouldAutoLoadEarlier({ ...base, scrollTop: 350, lastScrollTop: 300 }), false, "scrolling downward toward newer messages does not auto-load")
  assert.equal(shouldAutoLoadEarlier({ ...base, scrollTop: 0, lastScrollTop: 0 }), true, "at the top edge still allows auto-load")
})

test("pickReadingAnchor selects the first row visible below the viewport top", () => {
  const anchor = pickReadingAnchor(420, 2400, 100, [
    { key: "above-1", top: -40, bottom: 90 },
    { key: "above-2", top: 90, bottom: 100 },
    { key: "visible-1", top: 112, bottom: 180 },
    { key: "visible-2", top: 190, bottom: 260 },
  ])
  assert.deepEqual(anchor, { top: 420, height: 2400, key: "visible-1", offset: 12 })

  const empty = pickReadingAnchor(0, 800, 100, [{ key: "above", top: 0, bottom: 80 }])
  assert.deepEqual(empty, { top: 0, height: 800 })
})

test("resolveRestoredScrollTop pins the visible row regardless of below-fold changes or native scroll anchoring", () => {
  const anchor = { top: 120, height: 2000, key: "msg-501", offset: 24 }

  // Prepended 1800px above, browser did not adjust scrollTop yet; also 300px arrived below.
  assert.equal(
    resolveRestoredScrollTop({
      anchor,
      currentScrollTop: 120,
      currentScrollHeight: 4100,
      viewportTop: 80,
      matchedRowTop: 80 + 24 + 1800,
    }),
    1920,
    "uses the anchored row delta (1800), ignoring the 300px added below",
  )

  // Browser native overflow-anchor already moved scrollTop to 1920, so the row is back at offset 24.
  assert.equal(
    resolveRestoredScrollTop({
      anchor,
      currentScrollTop: 1920,
      currentScrollHeight: 3800,
      viewportTop: 80,
      matchedRowTop: 80 + 24,
    }),
    1920,
    "does not double-shift when native scroll anchoring already held the row",
  )

  // Final older page removed a 40px top load button while inserting 1600px of messages (net +1560px above row).
  assert.equal(
    resolveRestoredScrollTop({
      anchor,
      currentScrollTop: 120,
      currentScrollHeight: 3560,
      viewportTop: 80,
      matchedRowTop: 80 + 24 + 1560,
    }),
    1680,
    "stays exact when the top load bar disappears on the last page",
  )
})

test("resolveRestoredScrollTop falls back to height delta when row is missing or bounced above zero", () => {
  assert.equal(
    resolveRestoredScrollTop({
      anchor: { top: 80, height: 2000, key: "gone", offset: 10 },
      currentScrollTop: 80,
      currentScrollHeight: 3500,
      viewportTop: 0,
      matchedRowTop: undefined,
    }),
    1580,
  )

  // iOS rubber-band overscroll above top holds the top edge, not the negative bounce.
  assert.equal(
    resolveRestoredScrollTop({
      anchor: { top: -60, height: 2000, key: "msg-501", offset: 72 },
      currentScrollTop: 0,
      currentScrollHeight: 5000,
      viewportTop: 0,
      matchedRowTop: 3072,
    }),
    3000,
  )
})

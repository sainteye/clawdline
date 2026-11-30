import { test } from "node:test"
import assert from "node:assert/strict"
import { byteWords } from "./byte-words.ts"

test("a file size reads as KB, MB or GB, not as a raw byte count", () => {
  // The Library row the person reported: "297,139 B".
  assert.equal(byteWords(297_139), "290 KB")
  assert.equal(byteWords(0), "0 B")
  assert.equal(byteWords(812), "812 B")
  assert.equal(byteWords(1536), "1.5 KB")
  assert.equal(byteWords(1_258_291), "1.2 MB")
  assert.equal(byteWords(5 * 1024 * 1024), "5 MB")
  assert.equal(byteWords(100 * 1024 * 1024), "100 MB")
  assert.equal(byteWords(1024 * 1024 - 100), "1 MB")
  assert.equal(byteWords(3.4 * 1024 ** 3), "3.4 GB")
  assert.equal(byteWords(Number.NaN), "0 B")
})

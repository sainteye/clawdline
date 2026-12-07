// How large an attached SVG is drawn: `node --test web/console/src/session/media/shots-svg.test.ts`.
import { test } from "node:test"
import assert from "node:assert/strict"
import { isSVG, svgRasterSize } from "./shots-svg.ts"

test("an SVG is recognised by its type, or by its name when the type is empty", () => {
  assert.equal(isSVG({ type: "image/svg+xml", name: "logo" }), true)
  assert.equal(isSVG({ type: "", name: "Logo.SVG" }), true)
  assert.equal(isSVG({ type: "image/png", name: "renamed.svg" }), false)
  assert.equal(isSVG({ type: "", name: "notes.txt" }), false)
})

test("a small SVG is drawn large enough to read, in its own shape", () => {
  assert.deepEqual(svgRasterSize({ width: "200", height: "100", viewBox: "0 0 100 100" }),
    { width: 1024, height: 512, viewBox: "0 0 100 100" })
  assert.deepEqual(svgRasterSize({ viewBox: "0 0 24 24" }), { width: 1024, height: 1024, viewBox: "0 0 24 24" })
})

test("an SVG with a size and no viewBox gets one, so its drawing scales with the canvas", () => {
  assert.deepEqual(svgRasterSize({ width: "64px", height: "32px" }), { width: 1024, height: 512, viewBox: "0 0 64 32" })
})

test("an SVG that states no size is drawn in the 300 by 150 shape a browser gives it", () => {
  assert.deepEqual(svgRasterSize({}), { width: 1024, height: 512, viewBox: "0 0 300 150" })
  assert.deepEqual(svgRasterSize({ width: "100%", height: "100%" }), { width: 1024, height: 512, viewBox: "0 0 300 150" })
})

test("one stated side takes the other from the viewBox", () => {
  assert.deepEqual(svgRasterSize({ width: "50", viewBox: "0 0 10 20" }), { width: 512, height: 1024, viewBox: "0 0 10 20" })
  assert.deepEqual(svgRasterSize({ height: "50", viewBox: "0,0,40,20" }), { width: 1024, height: 512, viewBox: "0,0,40,20" })
})

test("a large SVG is brought down to the composer's long edge", () => {
  assert.deepEqual(svgRasterSize({ width: "4000", height: "1000" }), { width: 1600, height: 400, viewBox: "0 0 4000 1000" })
})

test("a size between the two edges is kept, and absolute units are read as CSS pixels", () => {
  assert.deepEqual(svgRasterSize({ width: "1200", height: "600" }), { width: 1200, height: 600, viewBox: "0 0 1200 600" })
  assert.deepEqual(svgRasterSize({ width: "12.5in", height: "900pt" }), { width: 1200, height: 1200, viewBox: "0 0 1200 1200" })
})

test("a sliver never becomes a canvas with no pixels", () => {
  const size = svgRasterSize({ width: "10000", height: "1" })
  assert.equal(size.width, 1600)
  assert.equal(size.height, 1)
})

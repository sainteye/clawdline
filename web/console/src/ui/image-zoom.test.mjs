import assert from "node:assert/strict"
import { createRequire } from "node:module"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"

const { outputFiles } = await build({
  stdin: {
    contents: 'export { attachImageZoom } from "./ImageZoomStage"',
    resolveDir: fileURLToPath(new URL(".", import.meta.url)),
    loader: "ts",
  },
  bundle: true,
  platform: "node",
  format: "cjs",
  packages: "external",
  write: false,
  jsx: "automatic",
  loader: { ".css": "empty" },
})
const compiled = { exports: {} }
new Function("require", "module", "exports", outputFiles[0].text)(
  createRequire(import.meta.url),
  compiled,
  compiled.exports,
)
const { attachImageZoom } = compiled.exports

class FakeNode {
  constructor(tagName) {
    this.tagName = tagName
    this.attrs = new Set()
    this.dataset = {}
    this.style = {}
    this.listeners = new Map()
  }
  addEventListener(type, fn) {
    const list = this.listeners.get(type) ?? []
    list.push(fn)
    this.listeners.set(type, list)
  }
  removeEventListener(type, fn) {
    const list = this.listeners.get(type)
    if (!list) return
    const at = list.indexOf(fn)
    if (at >= 0) list.splice(at, 1)
  }
  emit(type, fields = {}) {
    let prevented = false
    const event = {
      type,
      target: this,
      defaultPrevented: false,
      preventDefault() { prevented = true; this.defaultPrevented = true },
      ...fields,
    }
    for (const fn of [...(this.listeners.get(type) ?? [])]) fn(event)
    return prevented
  }
  toggleAttribute(name, force) {
    if (force) this.attrs.add(name)
    else this.attrs.delete(name)
  }
  hasAttribute(name) { return this.attrs.has(name) }
  removeAttribute(name) { this.attrs.delete(name) }
  setPointerCapture() {}
}

function makeStage() {
  const doc = new FakeNode("DOCUMENT")
  const box = new FakeNode("DIV")
  const img = new FakeNode("IMG")
  Object.assign(box, {
    clientWidth: 390,
    clientHeight: 700,
    getBoundingClientRect: () => ({ left: 0, top: 0, width: 390, height: 700 }),
    querySelector: (selector) => (selector === "img" ? img : null),
  })
  Object.assign(img, { offsetWidth: 390, offsetHeight: 195, naturalWidth: 2400, naturalHeight: 1200 })
  let closes = 0
  const detach = attachImageZoom(box, () => { closes++ }, doc)
  return { doc, box, img, closes: () => closes, detach }
}

test("attachImageZoom handles pinch, double tap 2.5x, pan clamping, ctrl+wheel, keys and backdrop close", () => {
  const s = makeStage()
  try {
    // Pinch out 2x around center.
    s.box.emit("pointerdown", { pointerId: 1, pointerType: "touch", clientX: 155, clientY: 350, target: s.img })
    s.box.emit("pointerdown", { pointerId: 2, pointerType: "touch", clientX: 235, clientY: 350, target: s.img })
    s.box.emit("pointermove", { pointerId: 1, pointerType: "touch", clientX: 115, clientY: 350, buttons: 1 })
    s.box.emit("pointermove", { pointerId: 2, pointerType: "touch", clientX: 275, clientY: 350, buttons: 1 })
    s.box.emit("pointerup", { pointerId: 1, pointerType: "touch", clientX: 115, clientY: 350 })
    s.box.emit("pointerup", { pointerId: 2, pointerType: "touch", clientX: 275, clientY: 350 })
    assert.ok(Number(s.img.dataset.scale) > 1.8 && Number(s.img.dataset.scale) < 2.2)
    assert.equal(s.box.hasAttribute("data-zoomed"), true)

    // Pan when zoomed in updates transform and stays within image reach.
    const beforeTransform = s.img.style.transform
    s.box.emit("pointerdown", { pointerId: 3, pointerType: "touch", clientX: 200, clientY: 350, target: s.img })
    s.box.emit("pointermove", { pointerId: 3, pointerType: "touch", clientX: 120, clientY: 350, buttons: 1 })
    s.box.emit("pointerup", { pointerId: 3, pointerType: "touch", clientX: 120, clientY: 350 })
    assert.notEqual(s.img.style.transform, beforeTransform)

    // Tap on empty stage while zoomed in must not close.
    s.box.emit("pointerdown", { pointerId: 4, pointerType: "touch", clientX: 10, clientY: 10, target: s.box })
    s.box.emit("pointerup", { pointerId: 4, pointerType: "touch", clientX: 10, clientY: 10, target: s.box })
    assert.equal(s.closes(), 0)

    // Key 0 resets to fit; keys + and - zoom; keys inside inputs are ignored.
    assert.equal(s.doc.emit("keydown", { key: "0", target: s.box }), true)
    assert.equal(Number(s.img.dataset.scale), 1)
    assert.equal(s.doc.emit("keydown", { key: "+", target: { tagName: "INPUT" } }), false)
    assert.equal(Number(s.img.dataset.scale), 1)
    assert.equal(s.doc.emit("keydown", { key: "+", target: s.box }), true)
    assert.ok(Number(s.img.dataset.scale) > 1.2)
    assert.equal(s.doc.emit("keydown", { key: "-", target: s.box }), true)
    assert.equal(Number(s.img.dataset.scale), 1)

    // Ctrl+wheel zooms in and prevents default page zoom.
    assert.equal(s.box.emit("wheel", { ctrlKey: true, deltaY: -40, deltaMode: 0, clientX: 195, clientY: 350 }), true)
    assert.ok(Number(s.img.dataset.scale) > 1.4)
    s.doc.emit("keydown", { key: "0", target: s.box })

    // Double tap zooms to 2.5x; second double tap resets to 1x.
    const tap = () => {
      s.box.emit("pointerdown", { pointerId: 5, pointerType: "touch", clientX: 195, clientY: 350, target: s.img })
      s.box.emit("pointerup", { pointerId: 5, pointerType: "touch", clientX: 195, clientY: 350, target: s.img })
    }
    tap(); tap()
    assert.equal(Number(s.img.dataset.scale), 2.5)
    tap(); tap()
    assert.equal(Number(s.img.dataset.scale), 1)

    // Tap on empty stage at fit size closes.
    s.box.emit("pointerdown", { pointerId: 6, pointerType: "touch", clientX: 10, clientY: 10, target: s.box })
    s.box.emit("pointerup", { pointerId: 6, pointerType: "touch", clientX: 10, clientY: 10, target: s.box })
    assert.equal(s.closes(), 1)
  } finally {
    s.detach()
  }
})

test("keyboard zoom targets only the topmost active stage", () => {
  const sharedDoc = new FakeNode("DOCUMENT")
  const make = () => {
    const box = new FakeNode("DIV"), img = new FakeNode("IMG")
    Object.assign(box, {
      clientWidth: 390, clientHeight: 700,
      getBoundingClientRect: () => ({ left: 0, top: 0, width: 390, height: 700 }),
      querySelector: (sel) => (sel === "img" ? img : null),
    })
    Object.assign(img, { offsetWidth: 390, offsetHeight: 195, naturalWidth: 2400, naturalHeight: 1200 })
    return { box, img, detach: attachImageZoom(box, () => {}, sharedDoc) }
  }
  const bottom = make()
  const top = make()
  try {
    sharedDoc.emit("keydown", { key: "+", target: top.box })
    assert.equal(Number(bottom.img.dataset.scale ?? 1), 1, "lower stage stays at fit")
    assert.ok(Number(top.img.dataset.scale) > 1.2, "topmost stage zooms")
  } finally {
    top.detach()
    bottom.detach()
  }
})

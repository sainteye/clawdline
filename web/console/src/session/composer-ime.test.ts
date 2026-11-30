import { test } from "node:test"
import assert from "node:assert/strict"
import {
  composerBoxClass,
  createComposerCompositionHandlers,
  isCompositionInput,
  shouldRefreshKeyboardBar,
} from "./composer-ime.ts"

function fakeBox(initialBlank = true) {
  const classes = new Set<string>(initialBlank ? ["msg", "blank"] : ["msg"])
  return {
    classes,
    classList: {
      toggle(token: string, force?: boolean) {
        const next = force === undefined ? !classes.has(token) : force
        if (next) classes.add(token)
        else classes.delete(token)
        return next
      },
    },
  }
}

test("composition defers composer updates until commit and hides placeholder while composing", () => {
  const composing = { current: false }
  const box = fakeBox(true)
  let raw = ""
  let changed = 0
  let started = 0
  const ime = createComposerCompositionHandlers({
    composing,
    element: () => box,
    readText: () => raw,
    onChanged: () => { changed++ },
    onStart: () => { started++ },
  })

  ime.onCompositionStart()
  assert.equal(composing.current, true)
  assert.equal(started, 1)
  assert.equal(box.classes.has("blank"), false)
  assert.equal(composerBoxClass("", composing.current), "msg")

  // Intermediate Zhuyin keystrokes must not trigger React state re-renders.
  raw = "ㄓㄨˋ"
  ime.onInput({ isComposing: true, inputType: "insertCompositionText" })
  assert.equal(changed, 0)

  // Candidate commit fires compositionend and flushes the committed text once.
  raw = "注"
  ime.onCompositionEnd()
  assert.equal(composing.current, false)
  assert.equal(changed, 1)
  assert.equal(box.classes.has("blank"), false)
})

test("cancelling composition restores the blank class when the box stays empty", () => {
  const composing = { current: false }
  const box = fakeBox(true)
  let raw = ""
  let changed = 0
  const ime = createComposerCompositionHandlers({
    composing,
    element: () => box,
    readText: () => raw,
    onChanged: () => { changed++ },
  })

  ime.onCompositionStart()
  assert.equal(box.classes.has("blank"), false)
  raw = ""
  ime.onCompositionEnd()
  assert.equal(composing.current, false)
  assert.equal(box.classes.has("blank"), true)
  assert.equal(changed, 1)
})

test("blur clears a stranded composition state and syncs committed text", () => {
  const composing = { current: false }
  const box = fakeBox(true)
  let raw = "你好"
  let changed = 0
  const ime = createComposerCompositionHandlers({
    composing,
    element: () => box,
    readText: () => raw,
    onChanged: () => { changed++ },
  })

  ime.onCompositionStart()
  ime.onBlur()
  assert.equal(composing.current, false)
  assert.equal(changed, 1)
  assert.equal(box.classes.has("blank"), false)

  // Ordinary blur outside composition does nothing.
  ime.onBlur()
  assert.equal(changed, 1)
})

test("non-composing input updates immediately while insertCompositionText stays deferred", () => {
  assert.equal(isCompositionInput(false, { isComposing: false, inputType: "insertText" }), false)
  assert.equal(isCompositionInput(false, { isComposing: true, inputType: "insertText" }), true)
  assert.equal(isCompositionInput(false, { isComposing: false, inputType: "insertCompositionText" }), true)
  assert.equal(isCompositionInput(true, { isComposing: false, inputType: "insertText" }), true)
})

test("keyboard bar observer ignores edits inside the box, text-only changes, and active composition", () => {
  const insideNode = {} as Node
  const outsideNode = {} as Node
  const box = { contains: (node: Node | null) => node === insideNode }
  const textNode = { nodeType: 3 }
  const elementNode = { nodeType: 1 }

  assert.equal(shouldRefreshKeyboardBar(box, [{ target: insideNode, addedNodes: [elementNode] }], false), false)
  assert.equal(shouldRefreshKeyboardBar(box, [{ target: outsideNode, addedNodes: [textNode] }], false), false)
  assert.equal(shouldRefreshKeyboardBar(box, [{ target: outsideNode, addedNodes: [elementNode] }], true), false)
  assert.equal(shouldRefreshKeyboardBar(box, [{ target: outsideNode, addedNodes: [elementNode] }], false), true)
})

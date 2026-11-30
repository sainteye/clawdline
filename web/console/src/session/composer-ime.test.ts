import { test } from "node:test"
import assert from "node:assert/strict"
import { createComposerCompositionHandlers } from "./composer-ime.ts"

test("composition defers draft updates until the candidate is committed", () => {
  const composing = { current: false }
  let value = ""
  const drafts: string[] = []
  const ime = createComposerCompositionHandlers({ composing, onChanged: () => { drafts.push(value) } })

  ime.onCompositionStart()
  assert.equal(composing.current, true)
  value = "ㄓㄨˋ"
  ime.onInput({ isComposing: true, inputType: "insertCompositionText" })
  assert.deepEqual(drafts, [])

  value = "注"
  ime.onCompositionEnd()
  assert.equal(composing.current, false)
  assert.deepEqual(drafts, ["注"])
})

test("a final input after compositionend syncs the committed value", () => {
  let value = ""
  let draft = ""
  const ime = createComposerCompositionHandlers({
    composing: { current: false },
    onChanged: () => { draft = value },
  })
  ime.onCompositionStart()
  ime.onCompositionEnd()
  value = "注"
  ime.onInput({ isComposing: false, inputType: "insertCompositionText" })
  assert.equal(draft, "注")
})

test("input reported as composing is deferred without a compositionstart event", () => {
  let changed = 0
  const ime = createComposerCompositionHandlers({
    composing: { current: false },
    onChanged: () => { changed++ },
  })
  ime.onInput({ inputType: "insertCompositionText" })
  ime.onInput({ isComposing: true, inputType: "insertText" })
  assert.equal(changed, 0)
  ime.onInput({ isComposing: false, inputType: "insertText" })
  assert.equal(changed, 1)
})

test("blur clears a stranded composition and syncs the field once", () => {
  const composing = { current: false }
  let changed = 0
  const ime = createComposerCompositionHandlers({ composing, onChanged: () => { changed++ } })

  ime.onCompositionStart()
  ime.onBlur()
  assert.equal(composing.current, false)
  assert.equal(changed, 1)
  ime.onBlur()
  assert.equal(changed, 1)
})

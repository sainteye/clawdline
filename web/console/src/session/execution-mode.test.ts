import assert from "node:assert/strict"
import test from "node:test"
import { inCatalog } from "../catalog-testing.ts"
import {
  executionModeBlocksInput,
  executionModeDetailLabel,
  executionModeReadOnlyNote,
  executionModeShortLabel,
  parseExecutionMode,
  resolveProjectedExecutionMode,
} from "./execution-mode.ts"

test("execution mode parser admits only known non-interactive CLI modes", () => {
  assert.equal(parseExecutionMode("codex_review"), "codex_review")
  assert.equal(parseExecutionMode("codex_exec"), "codex_exec")
  assert.equal(parseExecutionMode("claude_print"), "claude_print")
  assert.equal(parseExecutionMode("arbitrary"), undefined)
  assert.equal(parseExecutionMode(undefined), undefined)
})

test("execution mode labels are localized in English and Traditional Chinese", () => {
  for (const mode of ["codex_review", "codex_exec", "claude_print"] as const) {
    const [enShort, enDetail] = inCatalog("en", () => [
      executionModeShortLabel(mode),
      executionModeDetailLabel(mode),
    ])
    const [zhShort, zhDetail] = inCatalog("zh-Hant", () => [
      executionModeShortLabel(mode),
      executionModeDetailLabel(mode),
    ])
    assert.ok(enShort.length > 0 && enDetail.length > 0, `missing English label for ${mode}`)
    assert.ok(zhShort.length > 0 && zhDetail.length > 0, `missing zh-Hant label for ${mode}`)
    assert.notEqual(zhShort, enShort, `zh-Hant short label fell back to English for ${mode}`)
    assert.notEqual(zhDetail, enDetail, `zh-Hant detail label fell back to English for ${mode}`)
  }
  assert.equal(executionModeShortLabel(undefined), "")
  assert.equal(executionModeDetailLabel("unknown"), "")
})

test("non-interactive CLI execution mode blocks composer input and returns its read-only note", () => {
  assert.equal(executionModeBlocksInput("", { execution_mode: "codex_review" }), true)
  assert.equal(executionModeBlocksInput("", {}), false)
  assert.equal(executionModeBlocksInput("write_disabled", {}), true)
  const enNote = inCatalog("en", () => executionModeReadOnlyNote(false, { execution_mode: "codex_review" }, false, "rc"))
  const zhNote = inCatalog("zh-Hant", () => executionModeReadOnlyNote(false, { execution_mode: "codex_review" }, false, "rc"))
  assert.ok(enNote.length > 0 && zhNote.length > 0 && enNote !== zhNote)
  assert.equal(executionModeReadOnlyNote(false, {}, true, "rc"), "rc")
  assert.equal(resolveProjectedExecutionMode(true, "codex_review", undefined, undefined), "codex_review")
  assert.equal(resolveProjectedExecutionMode(false, "codex_exec", "claude_print", undefined), "claude_print")
})

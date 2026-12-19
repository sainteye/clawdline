import { test } from "node:test"
import assert from "node:assert/strict"
import type * as W from "@clawdline/contract"
import { compactedNoticeText } from "./notice-text.ts"
import { words } from "./words.ts"

const notice = (text: string, ref?: W.ProjectAssistantNoticeRef, id = "compacted-t1") => ({id, kind: "notice" as const, text, notice: ref})

test("a compaction notice reads in one language, the reader's", () => {
  const stored = notice("Earlier context was summarized to make room: 345K → 41K", {key: "compacted", tokens_before: 345000, tokens_after: 41000})
  assert.equal(compactedNoticeText(stored, words("zh-Hant")), "已摘要較早的內容，騰出空間：345K → 41K")
  assert.equal(compactedNoticeText(stored, words("en")), "Earlier context was summarized to make room: 345K → 41K")
  assert.equal(compactedNoticeText(notice("Earlier context was summarized to make room", {key: "compacted"}), words("zh-Hant")), "已摘要較早的內容，騰出空間")
})

test("a notice stored with both languages reads in the reader's alone", () => {
  const old = notice("Earlier context was summarized to make room / 已摘要較早的內容，騰出空間：345K → 41K")
  assert.equal(compactedNoticeText(old, words("en")), "Earlier context was summarized to make room: 345K → 41K")
  assert.equal(compactedNoticeText(old, words("zh-Hant")), "已摘要較早的內容，騰出空間：345K → 41K")
  assert.equal(compactedNoticeText(notice("Earlier context was summarized to make room / 已摘要較早的內容，騰出空間"), words("zh-Hant")), "已摘要較早的內容，騰出空間")
})

test("other notices are shown as stored", () => {
  assert.equal(compactedNoticeText(notice("Daily review", undefined, "routine-1"), words("zh-Hant")), null)
  assert.equal(compactedNoticeText({...notice("x"), kind: "assistant" as const}, words("zh-Hant")), null)
})

test("a release without confirmation reads in the reader's language", () => {
  assert.equal(compactedNoticeText(notice("x", {key: "cleanup_released", cause: "degraded"}), words("zh-Hant")), words("zh-Hant").cleanupReleasedDegraded)
  assert.equal(compactedNoticeText(notice("x", {key: "cleanup_released", cause: "person"}), words("en")), words("en").cleanupReleasedPerson)
})

test("a blocked routine unknown notice reads in the reader's language with or without a title", () => {
  const named = notice("fallback", {key: "routine_unknown", cause: "routine-1", task_title: "Hourly audit"}, "routine-unknown-1")
  assert.equal(compactedNoticeText(named, words("en")), words("en").routineUnknownNoticeNamed.replace("{title}", "Hourly audit"))
  assert.equal(compactedNoticeText(named, words("zh-Hant")), words("zh-Hant").routineUnknownNoticeNamed.replace("{title}", "Hourly audit"))
  const untitled = notice("fallback", {key: "routine_unknown", cause: "routine-1"}, "routine-unknown-2")
  assert.equal(compactedNoticeText(untitled, words("en")), words("en").routineUnknownNotice)
  assert.equal(compactedNoticeText(untitled, words("zh-Hant")), words("zh-Hant").routineUnknownNotice)
})

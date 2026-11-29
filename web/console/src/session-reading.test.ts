import { test } from "node:test"
import assert from "node:assert/strict"
import { inCatalog, withCatalog } from "./catalog-testing.ts"
import { batchReadingWords, inventoryRefreshInProgress, retainedStateWords, scanFailureWords, sessionCountState, totalSessionWords } from "./session-reading.ts"

withCatalog("zh-Hant")

const source = { observed_at: 1_000, provenance: "iterm", freshness: "unverified" as const }

test("a recent retained reading is still the current-looking row, without an age note", () => {
  assert.equal(retainedStateWords({ source, state: "working" }, 1_005, true), null)
  assert.equal(retainedStateWords({ source, state: "working" }, 1_020, true), null)
})

test("an age note starts after three normal ten-second list refreshes", () => {
  assert.equal(retainedStateWords({ source, state: "working" }, 1_029, true), null)
  assert.equal(retainedStateWords({ source, state: "working" }, 1_030, true), "30 秒前在跑")
})

test("an older retained row says what was observed without duplicating unknown", () => {
  assert.equal(retainedStateWords({ source, state: "working" }, 1_090, true), "1 分鐘前在跑")
  assert.equal(retainedStateWords({ source, state: "waiting" }, 1_090, true), "1 分鐘前在等你回答")
  assert.equal(retainedStateWords({ source, state: "idle" }, 1_090, true), "1 分鐘前沒有新輸出")
  assert.equal(retainedStateWords({ source, state: "unknown" }, 1_090, true), "1 分鐘前讀到")
  assert.equal(retainedStateWords({ source: { ...source, freshness: "current" }, state: "working" }, 1_120, true), null)
})

test("the batch owns the failure sentence", () => {
  assert.equal(batchReadingWords(source, 1_120, true), "這次沒有讀完整；其中保留的內容最後在 2 分鐘前讀到。")
  assert.equal(
    batchReadingWords({ observed_at: 0, provenance: "iterm", freshness: "missing" }, 1_120, true),
    "這次沒有讀完整；至少一個來源沒有仍可採用的上次讀數。",
  )
})

test("a whole terminal-source failure says the next action instead of waiting forever", () => {
  assert.equal(
    scanFailureWords(["iTerm2 apple event failed: exit status 1"], [{ source: "iterm", complete: false }], true),
    "Clawdline 讀不到 iTerm2。請到「系統設定 → 隱私權與安全性 → 自動化」，允許 Clawdline 控制 iTerm2。",
  )
  assert.equal(
    scanFailureWords(
      ["tmux is at /opt/homebrew/bin/tmux, which is not on this daemon's PATH, and the tmux backend runs `tmux` from the PATH"],
      [{ source: "tmux", complete: false }],
      true,
    ),
    "Clawdline 在 /opt/homebrew/bin/tmux 找到 tmux，但 daemon 的 PATH 沒有它；這次無法確認 tmux 的 session 清單。",
  )
})

test("an inventory still refreshing is not an iTerm failure", () => {
  const currentNote = "session inventory refresh is in progress; rows from a source that has not answered it are unverified"
  assert.equal(inventoryRefreshInProgress([currentNote]), true)
  assert.equal(inventoryRefreshInProgress(["iTerm2 apple event failed: exit status 1"]), false)
  assert.equal(
    scanFailureWords(
      [currentNote],
      [{ source: "iterm", complete: false }, { source: "ps", complete: false }, { source: "tmux", complete: false }],
      true,
    ),
    null,
  )
  assert.match(
    scanFailureWords(
      ["iTerm2 apple event failed: exit status 1", "session inventory refresh is in progress; prior rows are unverified"],
      [{ source: "iterm", complete: false }],
      true,
    ) ?? "",
    /Clawdline 讀不到 iTerm2/,
  )
})

test("a disabled iTerm2 source does not put a permanent warning above the list", () => {
  assert.equal(scanFailureWords([], [{ source: "iterm", complete: false, disabled: "setting" }], true), null)
})

test("the title's number is the same set as the list", () => {
  assert.equal(totalSessionWords(6, true), "6 個 session")
  assert.equal(inCatalog("en", () => totalSessionWords(1, false)), "1 session")
})

test("the header tells first load, authoritative empty, and no answer apart", () => {
  assert.equal(sessionCountState({ snapshot: null, loaded: false, error: null }).phase, "loading")
  assert.equal(sessionCountState({ snapshot: null, loaded: true, error: "GET /v1/sessions did not complete" }).phase, "unanswered")
  assert.equal(sessionCountState({
    snapshot: { sessions: [], scan: { emptyAuthoritative: true } }, loaded: true, error: null,
  }).phase, "empty_authoritative")
  assert.equal(sessionCountState({
    snapshot: { sessions: [], scan: { emptyAuthoritative: true } }, loaded: true, error: "connection lost",
  }).phase, "unanswered", "a failed refresh does not keep presenting an older empty answer as current")
  assert.equal(sessionCountState({
    snapshot: { sessions: [{ id: "one" }], scan: { emptyAuthoritative: false } }, loaded: true, error: null,
  } as never).phase, "ready")
  assert.equal(sessionCountState({
    snapshot: { sessions: null, scan: { emptyAuthoritative: true } }, loaded: true, error: null,
  } as never).phase, "empty_authoritative", "a null list from an older daemon is an empty list, not a load")
})

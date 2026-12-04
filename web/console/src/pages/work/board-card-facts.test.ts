import assert from "node:assert/strict"
import test from "node:test"
import type { SessionRow } from "@clawdline/contract"
import { conditionWords, deploymentWords, effectiveItemAttention, IMPLEMENTING_STALE_SECONDS, needsPerson, nextActionWords, ownerOnlineWords, phaseStayWords, sessionsForItem, stepProgressWords } from "./board-card-facts.ts"
import { desktopBoardItems } from "./desktop-board.ts"
import { withCatalog } from "../../catalog-testing.ts"

withCatalog("zh-Hant")

const project = { available: true } as const

test("every condition asks for attention in readable words", () => {
  const conditions = ["blocked", "waiting_user", "owner_required", "owner_offline", "evidence_unknown", "assignment_failed", "assigned_unnotified"]
  for (const condition of conditions) {
    assert.equal(needsPerson({ condition, user_action: "" }, 0), true)
    assert.doesNotMatch(conditionWords({ condition, project }), /_|^[a-z]+$/)
  }
  assert.equal(needsPerson({ condition: null, user_action: "" }, 1), true)
  assert.equal(needsPerson({ condition: null, user_action: "" }, 0), false)
})

test("phase stay uses its transition time and exposes missing evidence", () => {
  assert.equal(phaseStayWords(1000, 1000 + 90 * 60), "停留 1 小時 30 分鐘")
  assert.equal(phaseStayWords(null, 1000), "停留時間不明")
})

test("online state needs a current Session reading", () => {
  const row = { sessionId: "owner", state: "idle", source: { freshness: "current" } } as SessionRow
  assert.equal(ownerOnlineWords("owner", [row]), "負責 Session 在線")
  assert.equal(ownerOnlineWords("owner", [{ ...row, source: { freshness: "unverified" } } as SessionRow]), "負責 Session 在線狀態不明")
  assert.equal(ownerOnlineWords("owner", []), "負責 Session 未在線")
})

test("closed cards show the first nonempty deployment line or its reason", () => {
  assert.equal(deploymentWords({ deployment_evidence: "\nCloud build 123\nmore", no_deployment_reason: "" }), "部署證據：Cloud build 123")
  assert.equal(deploymentWords({ deployment_evidence: "", no_deployment_reason: "No release needed\nmore" }), "未部署：No release needed")
  assert.equal(deploymentWords({}), "尚無部署說明")
})

test("a card waiting on a decision names its question, and an older free-text wait still reads", () => {
  const question = { id: "d1", question: "Is the release window confirmed?" }
  assert.equal(needsPerson({ condition: null, user_action: "", decision_id: "d1" }, 0), true)
  assert.equal(nextActionWords({ user_action: "", decision_id: "d1" }, [question]), "等你決定：Is the release window confirmed?")
  // A decision this read does not hold is a question that waits, not nothing.
  assert.equal(nextActionWords({ user_action: "", decision_id: "d2" }, [question]), "等你回答一個問題")
  assert.equal(nextActionWords({ user_action: "Confirm the window." }, []), "下一步：Confirm the window.")
  assert.equal(nextActionWords({ user_action: "" }, [question]), "")
})

test("stale implementing items and ended owners surface clear reasons without false alarms", () => {
  const now = 1_800_000_000
  const monthAgo = now - 31 * 86_400
  const recent = now - 3_600
  const base = {
    kind: "feature" as const,
    phase: "implementing" as const,
    area: "implementing" as const,
    condition: null,
    user_action: "",
    owner_session: "sess-1",
    updated_at: monthAgo,
    closed_at: null,
    project,
  }

  // Ended owner + 31 days silent -> owner_offline + staleDays=31
  const ended = effectiveItemAttention(base, [], now, true)
  assert.equal(ended.condition, "owner_offline")
  assert.equal(ended.staleDays, 31)
  assert.match(ended.reasonText, /31/)
  assert.equal(ended.needsAttention, true)

  // Live idle owner + 31 days silent -> stale
  const idleRow = { sessionId: "sess-1", state: "idle", source: { freshness: "current" } } as SessionRow
  const stale = effectiveItemAttention(base, [idleRow], now, true)
  assert.equal(stale.condition, "stale")
  assert.equal(stale.staleDays, 31)
  assert.match(stale.reasonText, /31/)

  // Actively working owner -> no false alarm
  const workingRow = { sessionId: "sess-1", state: "working", source: { freshness: "current" } } as SessionRow
  const working = effectiveItemAttention(base, [workingRow], now, true)
  assert.equal(working.condition, null)
  assert.equal(working.needsAttention, false)

  // Waiting on user / blocked -> keep original condition, no stale override
  const waiting = effectiveItemAttention({ ...base, condition: "waiting_user", decision_id: "d1" }, [], now, true)
  assert.equal(waiting.condition, "waiting_user")
  assert.equal(waiting.staleDays, 0)

  const blocked = effectiveItemAttention({ ...base, condition: "blocked" }, [], now, true)
  assert.equal(blocked.condition, "blocked")
  assert.equal(blocked.staleDays, 0)

  // Recent update with live idle owner stays normal
  const fresh = effectiveItemAttention({ ...base, updated_at: recent }, [idleRow], now, true)
  assert.equal(fresh.condition, null)
  assert.equal(fresh.needsAttention, false)
  assert.equal(IMPLEMENTING_STALE_SECONDS, 3 * 86_400)
})

test("stepProgressWords reads card step_counts or full steps", () => {
  assert.equal(stepProgressWords({ step_counts: { total: 8, done: 6, open: 2, cancelled: 0 } }), "待辦 6/8 · 2 未處理")
  assert.equal(stepProgressWords({ step_counts: { total: 4, done: 4, open: 0, cancelled: 0 } }), "待辦 4/4")
  assert.equal(stepProgressWords({}), "")
})

test("effectiveItemAttention aligns edge cases and isolates cross-machine sessions", () => {
  const now = 1_800_000_000
  const monthAgo = now - 31 * 86_400
  const recent = now - 120
  const base = {
    kind: "feature" as const,
    phase: "implementing" as const,
    area: "implementing" as const,
    condition: null as string | null,
    user_action: "",
    owner_session: "sess-1",
    updated_at: monthAgo,
    closed_at: null,
    project,
  }

  // Legacy implementing item with no owner_session never false-alarms as stale.
  const noOwner = effectiveItemAttention({ ...base, owner_session: "" }, [], now, true)
  assert.equal(noOwner.condition, null)
  assert.equal(noOwner.needsAttention, false)

  // Assigned (not yet executing) with ended session does not alarm as owner_offline.
  const assigned = effectiveItemAttention({ ...base, phase: "assigned", updated_at: recent }, [], now, true)
  assert.equal(assigned.condition, null)
  assert.equal(assigned.needsAttention, false)

  // A fresher live working Session supersedes an earlier server owner_offline condition.
  const workingRow = { sessionId: "sess-1", state: "working", source: { freshness: "current" } } as SessionRow
  const recovered = effectiveItemAttention({ ...base, condition: "owner_offline", stale_days: 31 }, [workingRow], now, true)
  assert.equal(recovered.condition, null)
  assert.equal(recovered.staleDays, 0)
  assert.equal(recovered.needsAttention, false)

  // All-machines mode never uses machine A's complete Session list to flag machine B's item.
  const scopedB = sessionsForItem({ machine_id: "machine-b" }, [workingRow], true, true, "machine-a")
  assert.deepEqual(scopedB, { sessions: [], sessionsComplete: false })
  const bItem = {
    id: "item-b",
    kind: "feature" as const,
    phase: "implementing" as const,
    area: "implementing" as const,
    condition: null as string | null,
    user_action: "",
    owner_session: "sess-on-b",
    updated_at: recent,
    closed_at: null,
    machine_id: "machine-b",
  }
  const groups = desktopBoardItems([bItem], [], {
    sessions: [workingRow],
    nowSeconds: now,
    sessionsComplete: true,
    allMachines: true,
    sessionsMachineID: "machine-a",
  })
  assert.equal(groups.active.length, 1)
  assert.equal(groups.attention.length, 0)
})

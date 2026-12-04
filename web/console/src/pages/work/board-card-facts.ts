import { localizedLiteralMap } from "../../catalog.ts"
import { catalogFormat } from "../../catalog.ts"
import { catalogWord } from "../../catalog.ts"
import type { SessionRow } from "@clawdline/contract"
import type { WorkV2Item, WorkV2Step, WorkV2StepCounts } from "./api.js"

/** Quiet window (3 days) matching internal/domain/work.ImplementingStaleSecondsLimit. */
export const IMPLEMENTING_STALE_SECONDS = 3 * 24 * 60 * 60

const EXECUTING_PHASES = new Set<WorkV2Item["phase"]>(["implementing", "verifying", "merging", "deploying"])

const CONDITIONS: Record<string, string> = localizedLiteralMap({
  blocked: "4fefeb9ea924",
  waiting_user: "edbff7828d02",
  owner_required: "83d7348506b6",
  owner_offline: "0b7448cc7d28",
  evidence_unknown: "e6067601215a",
  assignment_failed: "c2c72abc5152",
  assigned_unnotified: "d7ee58bbe444",
})

export function conditionWords(item: { condition: WorkV2Item["condition"]; project: { available: boolean } }): string {
  if (!item.project.available) return catalogWord("literal", "aa5b220d59fe")
  if (item.condition === "stale") return catalogWord("work", "conditionStale")
  return item.condition ? CONDITIONS[item.condition] ?? catalogWord("literal", "4a8cf314ecbe") : catalogWord("literal", "3b46754552ca")
}

export function needsPerson(item: Pick<WorkV2Item, "condition" | "user_action" | "decision_id">, decisionCount: number): boolean {
  return !!item.condition || !!item.user_action || !!item.decision_id || decisionCount > 0
}

export type EffectiveOwnerState = "working" | "online" | "ended" | "none" | "unknown"

export interface EffectiveItemAttention {
  condition: string | null
  staleDays: number
  ownerState: EffectiveOwnerState
  needsAttention: boolean
  reasonText: string
}

/**
 * Scope the shared single-machine Session reading to items on that machine so
 * All-machines mode never marks another machine's item as owner-offline or
 * lists foreign Sessions in its assignment picker.
 */
export function sessionsForItem(
  item: { machine_id?: string },
  sessions: readonly SessionRow[],
  sessionsComplete: boolean,
  allMachines = false,
  sessionsMachineID: string | null = null,
): { sessions: readonly SessionRow[]; sessionsComplete: boolean } {
  if (allMachines && item.machine_id && item.machine_id !== sessionsMachineID) {
    return { sessions: [], sessionsComplete: false }
  }
  return { sessions, sessionsComplete }
}

/**
 * Derive live attention state for a Board item. Prefers daemon-provided
 * `condition` and `stale_days`, and falls back to the same 3-day quiet window
 * and complete-inventory owner check for older daemons. Never overrides an
 * explicit wait (`waiting_user`), deliberate block (`blocked`), terminal item,
 * plan, or actively working Session.
 */
export function effectiveItemAttention(
  item: Pick<WorkV2Item, "kind" | "phase" | "condition" | "stale_days" | "user_action" | "decision_id" | "owner_session" | "updated_at" | "closed_at"> & {
    project?: { available: boolean }
  },
  sessions: readonly SessionRow[],
  nowSeconds: number,
  sessionsComplete: boolean,
  decisionCount = 0,
): EffectiveItemAttention {
  const owner = item.owner_session ? sessions.find((s) => s.sessionId === item.owner_session) : undefined
  let ownerState: EffectiveOwnerState = "none"
  if (item.owner_session) {
    if (owner) {
      if (owner.source?.freshness === "current" && owner.state === "working") ownerState = "working"
      else if (owner.source?.freshness === "current" && ["waiting", "idle"].includes(owner.state)) ownerState = "online"
      else ownerState = "unknown"
    } else if (item.condition === "owner_offline") {
      ownerState = "ended"
    } else if (sessionsComplete && item.updated_at > 0 && nowSeconds - item.updated_at >= 60) {
      ownerState = "ended"
    } else {
      ownerState = "unknown"
    }
  }

  const executing = EXECUTING_PHASES.has(item.phase) && Boolean(item.owner_session)
  if (item.closed_at || item.phase === "done" || item.phase === "cancelled" || item.kind === "plan" || !executing) {
    const rawCond = item.condition ?? null
    const cond = (rawCond === "stale" || rawCond === "owner_offline") ? null : rawCond
    const needs = !item.closed_at && item.phase !== "done" && item.phase !== "cancelled" &&
      (Boolean(cond) || Boolean(item.user_action) || Boolean(item.decision_id) || decisionCount > 0)
    return {
      condition: cond,
      staleDays: 0,
      ownerState,
      needsAttention: needs,
      reasonText: cond ? conditionWords({ condition: cond, project: item.project ?? { available: true } }) : "",
    }
  }

  // Respect explicit waits/blocks/conditions other than our derived ones.
  if ((item.condition && item.condition !== "stale" && item.condition !== "owner_offline") || item.decision_id || item.user_action) {
    const cond = item.condition ?? null
    return {
      condition: cond,
      staleDays: 0,
      ownerState,
      needsAttention: true,
      reasonText: cond ? conditionWords({ condition: cond, project: item.project ?? { available: true } }) : "",
    }
  }

  let staleDays = typeof item.stale_days === "number" && item.stale_days > 0 ? item.stale_days : 0
  if (ownerState === "working") {
    staleDays = 0
  } else if (staleDays === 0 && item.updated_at > 0 && nowSeconds > item.updated_at) {
    const elapsed = nowSeconds - item.updated_at
    if (elapsed >= IMPLEMENTING_STALE_SECONDS) {
      staleDays = Math.floor(elapsed / 86_400)
    }
  }

  // A live owner reading supersedes an earlier server-derived owner_offline/stale condition.
  let condition: string | null = item.condition ?? null
  if (ownerState === "working") {
    condition = null
  } else if (ownerState === "ended") {
    condition = "owner_offline"
  } else if (ownerState === "online") {
    condition = staleDays > 0 ? "stale" : null
  } else if (staleDays > 0) {
    condition = "stale"
  }

  let reasonText = ""
  if (condition === "owner_offline" && staleDays > 0) {
    reasonText = catalogFormat("work", "attentionOwnerEndedStale", [staleDays])
  } else if (condition === "owner_offline") {
    reasonText = catalogWord("work", "attentionOwnerEnded")
  } else if (condition === "stale" && staleDays > 0) {
    reasonText = catalogFormat("work", "attentionStaleDays", [staleDays])
  } else if (condition) {
    reasonText = conditionWords({ condition, project: item.project ?? { available: true } })
  }

  return {
    condition,
    staleDays,
    ownerState,
    needsAttention: Boolean(condition) || decisionCount > 0,
    reasonText,
  }
}

export function stepProgressWords(item: { step_counts?: WorkV2StepCounts; steps?: readonly Pick<WorkV2Step, "done" | "status" | "cancelled_at">[] }): string {
  let total = item.step_counts?.total ?? 0
  let done = item.step_counts?.done ?? 0
  let open = item.step_counts?.open ?? 0
  if (total === 0 && item.steps?.length) {
    total = item.steps.length
    for (const step of item.steps) {
      const cancelled = step.status === "cancelled" || !!step.cancelled_at
      if (cancelled) continue
      if (step.status === "done" || step.done) done++
      else open++
    }
  }
  if (total === 0) return ""
  return open > 0
    ? catalogFormat("work", "stepProgressOpen", [done, total, open])
    : catalogFormat("work", "stepProgress", [done, total])
}

export function ownerStateBadgeWords(ownerState: EffectiveOwnerState): string {
  switch (ownerState) {
    case "working": return catalogWord("work", "ownerStateWorking")
    case "online": return catalogWord("work", "ownerStateOnline")
    case "ended": return catalogWord("work", "ownerStateEnded")
    default: return ""
  }
}

/**
 * What the person is asked to do next on a card. An Agent's waiting_user
 * points at a decision, and the card names that decision's question; its
 * answer buttons are in the item's detail. When the decision is not among the
 * open ones this read holds, the card says a question waits rather than
 * showing nothing. A free-text action (the daemon's own waits, or one written
 * before decisions) still reads as before.
 */
export function nextActionWords(
  item: Pick<WorkV2Item, "user_action" | "decision_id">,
  decisions: { id: string; question: string }[],
): string {
  if (item.decision_id) {
    const decision = decisions.find((row) => row.id === item.decision_id)
    return decision ? catalogFormat("template", "9aad7f980e59", [decision.question]) : catalogWord("literal", "712a6cdf60cf")
  }
  return item.user_action ? catalogFormat("template", "56db22485fa2", [item.user_action]) : ""
}

export function phaseStayWords(enteredAt: number | null | undefined, nowSeconds: number): string {
  if (!enteredAt) return catalogWord("literal", "e761602c4ba2")
  const minutes = Math.max(0, Math.floor((nowSeconds - enteredAt) / 60))
  if (minutes < 1) return catalogWord("literal", "3e9f7d914950")
  if (minutes < 60) return catalogFormat("template", "8ecdad22ecbb", [minutes])
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return catalogFormat("template", "26a0dc9801c8", [hours, minutes % 60 ? catalogFormat("template", "f7011fada0cd", [minutes % 60]) : ""])
  return catalogFormat("template", "f49a26639528", [Math.floor(hours / 24), hours % 24])
}

export function ownerOnlineWords(ownerSession: string | null, sessions: SessionRow[]): string {
  if (!ownerSession) return catalogWord("literal", "5d6f2c54d8ec")
  const owner = sessions.find((session) => session.sessionId === ownerSession)
  if (!owner) return catalogWord("literal", "0b7448cc7d28")
  return owner.source?.freshness === "current" && ["working", "waiting", "idle"].includes(owner.state)
    ? catalogWord("literal", "4734166d945d") : catalogWord("literal", "6d7e597d4591")
}

export function deploymentWords(item: Pick<WorkV2Item, "deployment_evidence" | "no_deployment_reason">): string {
  const evidence = item.deployment_evidence?.split(/\r?\n/).find((line) => line.trim())?.trim()
  if (evidence) return catalogFormat("template", "65519076782c", [evidence])
  const reason = item.no_deployment_reason?.split(/\r?\n/).find((line) => line.trim())?.trim()
  return reason ? catalogFormat("template", "292c86e4825b", [reason]) : catalogWord("literal", "dc8d685a64b5")
}

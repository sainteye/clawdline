import type { SessionRow } from "@clawdline/contract"
import type { Decision, WorkV2Item, WorkV2Status } from "./api.js"
import { effectiveItemAttention, needsPerson, sessionsForItem } from "./board-card-facts.ts"

type BoardItem = Pick<WorkV2Item, "id" | "kind" | "phase" | "area" | "closed_at" | "owner_session" | "condition" | "user_action" | "decision_id"> &
  Partial<Pick<WorkV2Item, "stale_days" | "updated_at" | "project" | "machine_id">>

export interface BoardAttentionContext {
  sessions: readonly SessionRow[]
  nowSeconds: number
  sessionsComplete: boolean
  allMachines?: boolean
  sessionsMachineID?: string | null
}

/** Presentation groups do not change the item's phase, owner or condition. */
export function desktopBoardItems<T extends BoardItem>(
  items: readonly T[],
  decisions: readonly Pick<Decision, "work_id">[],
  attention?: BoardAttentionContext,
) {
  const groups: Record<"planning" | "unassigned" | "active" | "attention" | "done", T[]> = {
    planning: [], unassigned: [], active: [], attention: [], done: [],
  }
  const questions = new Set(decisions.map((decision) => decision.work_id))
  for (const item of items) {
    if (item.phase === "cancelled") continue
    if (item.closed_at || item.phase === "done") {
      if (item.phase === "done") groups.done.push(item)
    } else if (item.kind === "plan" || item.area === "planning") groups.planning.push(item)
    else {
      const hasQuestion = questions.has(item.id) ? 1 : 0
      let needs: boolean
      if (attention) {
        const scoped = sessionsForItem(item, attention.sessions, attention.sessionsComplete, attention.allMachines, attention.sessionsMachineID)
        needs = effectiveItemAttention(
          { ...item, updated_at: item.updated_at ?? 0 },
          scoped.sessions,
          attention.nowSeconds,
          scoped.sessionsComplete,
          hasQuestion,
        ).needsAttention
      } else {
        needs = needsPerson(item, hasQuestion)
      }
      if (needs) groups.attention.push(item)
      else if (!item.owner_session && item.phase !== "assigning") groups.unassigned.push(item)
      else groups.active.push(item)
    }
  }
  return groups
}

/** Desktop switches are independent of the phone's existing status filter. */
export function boardReadStatus(desktop: boolean, showDone: boolean, phoneStatus: WorkV2Status): WorkV2Status {
  return desktop ? showDone ? "all" : "open" : phoneStatus
}

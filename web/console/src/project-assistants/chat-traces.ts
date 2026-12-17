import type * as W from "@clawdline/contract"
import { workReviewNotice } from "./chat-items.ts"

export function internalTrace(category: string): boolean {
  return category === "tool_activity" || category === "no_visible_reply" || category === "bot_request"
}

export interface OrphanTraceGroup {
  turnID: string
  rows: W.ProjectAssistantReadTraceSummary[]
  more: boolean
}

export interface PartitionChatTracesInput {
  messages: readonly W.ProjectAssistantMessage[]
  queuedIDs: ReadonlySet<string>
  chatTimeline: readonly W.ProjectAssistantReadViewItem[]
  turns: readonly Pick<W.ProjectAssistantReadTurnSummary, "id">[]
  traceSummaries: readonly W.ProjectAssistantReadTraceSummary[]
  liveTraceTurn: string | undefined
  traceMore: string
  briefID: string | undefined
  reviewTask: ReadonlyMap<string, string>
}

export interface PartitionChatTracesResult {
  traceGroups: Map<string, W.ProjectAssistantReadTraceSummary[]>
  turnAnchors: Map<string, string>
  liveSteps: W.ProjectAssistantReadTraceSummary[]
  moreTraceTurn: string | undefined
  cardTrace: (turn: string) => boolean
  orphanTraceGroups: OrphanTraceGroup[]
}

/**
 * Assign trace summaries to their rendered anchors in the loaded chat window.
 * Historical turns outside the loaded message/turn window stay out of orphan
 * disclosures so older work never stacks beneath the active working row.
 */
export function partitionChatTraces(input: PartitionChatTracesInput): PartitionChatTracesResult {
  const { messages, queuedIDs, chatTimeline, turns, traceSummaries, liveTraceTurn, traceMore, briefID, reviewTask } = input
  const traceGroups = new Map<string, W.ProjectAssistantReadTraceSummary[]>()
  for (const row of traceSummaries) {
    const rows = traceGroups.get(row.turn_id) ?? []
    rows.push(row)
    traceGroups.set(row.turn_id, rows)
  }

  const workIDs = new Set<string>()
  for (const row of chatTimeline) {
    if (row.work) workIDs.add(row.work.task_id)
  }

  const turnAnchors = new Map<string, string>()
  const anchorPriority = new Map<string, number>()
  const seenExchanges = new Set<string>()
  const knownTurns = new Set<string>()
  for (const turn of turns) {
    if (turn.id) knownTurns.add(turn.id)
  }
  for (const turnID of reviewTask.keys()) {
    knownTurns.add(turnID)
  }

  for (const message of messages) {
    if (queuedIDs.has(message.id)) continue
    if (message.turn_id) knownTurns.add(message.turn_id)
    if (!message.turn_id) continue

    const isBrief = message.id === briefID
    if (!isBrief) {
      if (message.kind === "work") continue
      if (message.output?.quiet || message.notice?.key === "restart_continuation") continue
      if (message.kind === "notice" && message.id.startsWith("lead-call-")) continue
      const review = workReviewNotice(message)
      if (review && (workIDs.has(review.task) || review.key !== "work_review_held")) continue
      if (message.exchange) {
        if (seenExchanges.has(message.exchange.id)) continue
        seenExchanges.add(message.exchange.id)
      }
    }

    const priority = isBrief || message.kind === "user" ? 3 : message.kind === "assistant" ? 2 : message.kind === "notice" ? 1 : 0
    if (priority === 0) continue
    const prev = anchorPriority.get(message.turn_id) ?? 0
    if (priority > prev || (priority === 3 && prev === 3)) {
      turnAnchors.set(message.turn_id, message.id)
      anchorPriority.set(message.turn_id, priority)
    }
  }

  const liveSteps = liveTraceTurn ? traceGroups.get(liveTraceTurn) ?? [] : []
  const moreTraceTurn = traceMore ? traceSummaries.at(-1)?.turn_id : undefined
  const cardTrace = (turn: string) => turn !== liveTraceTurn && !turnAnchors.has(turn) && reviewTask.has(turn)

  const orphanByTurn = new Map<string, W.ProjectAssistantReadTraceSummary[]>()
  for (const row of traceSummaries) {
    if (internalTrace(row.category)) continue
    if (row.turn_id === liveTraceTurn || turnAnchors.has(row.turn_id) || cardTrace(row.turn_id)) continue
    if (!knownTurns.has(row.turn_id)) continue
    const rows = orphanByTurn.get(row.turn_id) ?? []
    rows.push(row)
    orphanByTurn.set(row.turn_id, rows)
  }

  const orphanTraceGroups: OrphanTraceGroup[] = []
  for (const [turnID, rows] of orphanByTurn) {
    orphanTraceGroups.push({
      turnID,
      rows,
      more: !!moreTraceTurn && turnID === moreTraceTurn,
    })
  }

  return { traceGroups, turnAnchors, liveSteps, moreTraceTurn, cardTrace, orphanTraceGroups }
}

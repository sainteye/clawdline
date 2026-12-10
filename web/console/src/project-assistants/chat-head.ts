import type * as W from "@clawdline/contract"
import { sameFence } from "./view-state.ts"

/**
 * The head a chat shows after a read. During a turn the machine asks the
 * running Bot for its context usage and model on every read, and answers
 * neither when the Bot is busy with an event at that moment. Such a read says
 * nothing about them, so the same turn's earlier live readings stay. A read
 * that names the model without usage is the machine withholding usage on
 * purpose (after a compaction) and is taken as it is.
 */
export function nextChatHead(before: W.ProjectAssistantReadViewHead | null | undefined, page: Pick<W.ProjectAssistantReadViewResponse, "mode" | "head">): W.ProjectAssistantReadViewHead {
  const head = page.head, turn = head.conversation.active_turn_id
  const sameTurn = !!before && sameFence(head.current_fence, before.current_fence) && turn === before.conversation.active_turn_id
  if (page.mode !== "snapshot" && page.mode !== "events") {
    return {...head, background_tasks: before?.background_tasks,
      resume_turn_id: sameTurn && head.bot_version === before?.bot_version ? before.resume_turn_id : undefined,
      context_usage: sameTurn ? before!.context_usage : undefined, active_model: sameTurn ? before!.active_model : undefined}
  }
  if (!sameTurn || !turn || head.context_usage || head.active_model) return head
  const usage = before!.context_usage?.live && before!.context_usage.turn_id === turn ? before!.context_usage : undefined
  const model = before!.active_model?.turn_id === turn ? before!.active_model : undefined
  return usage || model ? {...head, context_usage: usage, active_model: model} : head
}

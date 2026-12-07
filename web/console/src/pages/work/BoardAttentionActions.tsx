import { RefusalError } from "@clawdline/core"
import { useState } from "react"
import { createPortal } from "react-dom"
import type * as W from "@clawdline/contract"
import type { SessionRow } from "@clawdline/contract"
import { catalogFormat, catalogWord } from "../../catalog.js"
import { isPicture, prepareReferencePicture } from "../../session/media/shots.js"
import { requestOpenBot } from "../../project-assistants/open-bot.js"
import { sessionFragment } from "../../session/address.js"
import { addWorkV2Image, type Decision, type WorkV2Card, type WorkV2Item } from "./api.js"
import { MAX_REFERENCE_PICTURES } from "./ReferencePictures.js"
import { conditionWords, effectiveItemAttention, ownerStateBadgeWords, sessionsForItem, stepProgressWords, type EffectiveItemAttention } from "./board-card-facts.js"
import { CompleteWorkDialog } from "./CompleteWorkDialog.js"
import { when } from "./shared.js"
import { WorkIcon } from "./WorkIcon.js"

/**
 * Find the non-hidden Bot responsible for an item's Project (or fall back to
 * the machine's Lead Bot when the Project has no dedicated Bot).
 */
export function findProjectBot(
  bots: readonly W.ProjectAssistantBot[],
  item: Pick<WorkV2Card, "project" | "machine_id">,
): W.ProjectAssistantBot | null {
  const candidates = bots.filter((bot) => !bot.hidden && (!item.machine_id || bot.key.machine_id === item.machine_id))
  const exact = candidates.find((bot) => bot.project.project_id === item.project.id)
  if (exact) return exact
  return candidates.find((bot) => bot.lead) ?? null
}

/** Whether an attention item should surface the stale / owner-offline recovery actions. */
export function showsStaleRecovery(attention: Pick<EffectiveItemAttention, "condition">): boolean {
  return attention.condition === "stale" || attention.condition === "owner_offline"
}

/**
 * Recovery actions for stale or owner-offline executing items:
 * ask the responsible Bot to take over, return to unassigned, or mark complete.
 */
export function BoardAttentionActions({
  item,
  attention,
  projectBot,
  busy,
  compact = false,
  onAskBot,
  onUnassign,
  onComplete,
}: {
  item: WorkV2Card
  attention: EffectiveItemAttention
  projectBot: W.ProjectAssistantBot | null
  busy: string
  compact?: boolean
  onAskBot: () => void
  onUnassign: () => void
  onComplete: () => void
}) {
  if (!showsStaleRecovery(attention) || item.closed_at) return null
  const botLabel = projectBot
    ? catalogFormat("work", "attentionActionHandoffBotNamed", [projectBot.name])
    : catalogWord("work", "attentionActionHandoffBot")
  const unassignKey = `unassign-${item.id}`
  return <div className={compact ? "work-card-recovery work-card-recovery-compact" : "work-card-recovery"} role="group"
    aria-label={catalogWord("work", "attentionBannerTitle")}>
    <button className="chip on" type="button" disabled={!!busy} onClick={onAskBot}>
      {botLabel}
    </button>
    {!!item.owner_session && (
      <button className="chip" type="button" disabled={!!busy} aria-busy={busy === unassignKey || undefined} onClick={onUnassign}>
        {catalogWord("work", "attentionActionUnassign")}
      </button>
    )}
    <button className="chip" type="button" disabled={!!busy} onClick={onComplete}>
      {catalogWord("work", "attentionActionComplete")}
    </button>
  </div>
}

/** Detail-modal attention banner for stale or owner-offline executing items. */
export function WorkCardAttentionBanner({
  item,
  sessions,
  sessionsComplete,
  nowSeconds,
  bots,
  decisions,
  busy,
  initialFallback = false,
  onFallbackReassign,
  onUnassign,
  onComplete,
}: {
  item: WorkV2Item
  sessions: SessionRow[]
  sessionsComplete: boolean
  nowSeconds: number
  bots: readonly W.ProjectAssistantBot[]
  decisions: Decision[]
  busy: string
  initialFallback?: boolean
  onFallbackReassign: () => void
  onUnassign: () => void
  onComplete: () => void
}) {
  const [fallbackNote, setFallbackNote] = useState(initialFallback)
  const attn = effectiveItemAttention(item, sessions, nowSeconds, sessionsComplete, decisions.length)
  const projectBot = findProjectBot(bots, item)
  if (!showsStaleRecovery(attn) || item.closed_at) return null
  return <section className="work-attention-banner" role="status" aria-label={catalogWord("work", "attentionBannerTitle")}>
    <div className="work-attention-banner-head">
      <strong>{catalogWord("work", "attentionBannerTitle")}</strong>
      <span>{attn.reasonText}</span>
    </div>
    <BoardAttentionActions item={item} attention={attn} projectBot={projectBot} busy={busy}
      onAskBot={() => {
        if (projectBot) { requestOpenBot({ key: projectBot.key }); return }
        setFallbackNote(true); onFallbackReassign()
      }}
      onUnassign={onUnassign}
      onComplete={onComplete} />
    {fallbackNote && !projectBot && <p className="work-attention-fallback">{catalogWord("work", "attentionNoBotFallback")}</p>}
  </section>
}

export function cardSummaryFacts(
  item: WorkV2Card,
  sessions: SessionRow[],
  sessionsComplete: boolean,
  nowSeconds: number,
  decisions: Decision[],
  allMachines: boolean,
  sessionsMachineID: string | null = null,
): {
  attn: EffectiveItemAttention
  executing: boolean
  stepsLine: string
  ownerFact: string
  updatedFact: string
  briefFacts: string[]
  attentionTagText: string
  metaConditionText: string
  ownerBadge: string
} {
  const scoped = sessionsForItem(item, sessions, sessionsComplete, allMachines, sessionsMachineID)
  const attn = effectiveItemAttention(item, scoped.sessions, nowSeconds, scoped.sessionsComplete, decisions.length)
  const executing = !item.closed_at && ["assigning", "assigned", "implementing", "verifying", "merging", "deploying"].includes(item.phase)
  const owner = item.owner_session ? scoped.sessions.find((s) => s.sessionId === item.owner_session) : undefined
  const ownerBadge = ownerStateBadgeWords(attn.ownerState)
  const ownerLabel = owner ? (owner.label || owner.id) : item.owner_session ? `Session ${item.owner_session.slice(0, 8)}` : ""
  const ownerFact = ownerLabel ? (ownerBadge ? `${ownerLabel} · ${ownerBadge}` : ownerLabel) : ""
  const stepsLine = stepProgressWords(item)
  const updatedFact = item.closed_at
    ? catalogFormat("template", "966e0c24f6bc", [when(item.closed_at)])
    : catalogFormat("template", "d15f0c565e65", [when(item.updated_at)])
  const briefFacts = [
    stepsLine,
    (executing || attn.needsAttention) ? updatedFact : "",
    (executing || attn.needsAttention) ? ownerFact : "",
    allMachines && item.machine_name ? item.machine_name : "",
  ].filter(Boolean)
  const attentionTagText = attn.reasonText || (catalogWord("inline", "c85c228e97c0") + (decisions.length > 1 ? catalogFormat("template", "b6aa195d5775", [decisions.length]) : ""))
  const metaConditionText = attn.reasonText || conditionWords({ condition: attn.condition, project: item.project })
  return { attn, executing, stepsLine, ownerFact, updatedFact, briefFacts, attentionTagText, metaConditionText, ownerBadge }
}

/** Footer metadata strip for an opened Board item detail modal. */
export function WorkCardMeta({ item, sessions, sessionsComplete, nowSeconds, decisions }: {
  item: WorkV2Item
  sessions: SessionRow[]
  sessionsComplete: boolean
  nowSeconds: number
  decisions: Decision[]
}) {
  const owner = item.owner_session ? sessions.find((s) => s.sessionId === item.owner_session) : undefined
  const { metaConditionText, ownerBadge } = cardSummaryFacts(item, sessions, sessionsComplete, nowSeconds, decisions, false)
  return <div className="work-meta"><span>{metaConditionText}</span>
    <span>{item.closed_at ? catalogFormat("template", "966e0c24f6bc", [when(item.closed_at)]) : catalogFormat("template", "d15f0c565e65", [when(item.updated_at)])}</span>
    {owner ? <a className="work-session-link" href={sessionFragment(owner.id)}
      aria-label={catalogFormat("template", "e0059ef8ad57", [item.title])}>{catalogWord("inline", "31d7501ec843")} {owner.label || owner.id}<WorkIcon name="open" /></a>
      : item.owner_session && <span>{catalogWord("inline", "6959b4159575")} {item.owner_session.slice(0, 8)}{ownerBadge ? ` · ${ownerBadge}` : ""}</span>}
  </div>
}

/** Confirmation portal when marking an item complete directly from a Board card. */
export function CompleteCardModal({ item, busy, failure, onConfirm, onCancel }: {
  item: WorkV2Card | null
  busy: boolean
  failure: string
  onConfirm: (item: WorkV2Item) => void
  onCancel: () => void
}) {
  if (!item || item.closed_at) return null
  return createPortal(<div className="session-todo-modal work-created-modal" role="dialog" aria-modal="true"
    onClick={(event) => { if (event.target === event.currentTarget && !busy) onCancel() }}>
    <div className="work-created-panel">
      <CompleteWorkDialog item={item as WorkV2Item} busy={busy} failure={failure}
        onConfirm={() => onConfirm(item as WorkV2Item)} onCancel={onCancel} />
    </div>
  </div>, document.body)
}

export async function uploadWorkItemPictures(item: WorkV2Item, rawFiles: FileList | null): Promise<void> {
  const files = Array.from(rawFiles ?? []).filter(isPicture)
  if (!files.length) return
  if ((item.images?.length ?? 0) + files.length > MAX_REFERENCE_PICTURES) {
    throw new RefusalError(507, { error: "images_full", detail: "Each item keeps at most six reference images." })
  }
  let version = item.version
  for (let index = 0; index < files.length; index++) {
    const picture = await prepareReferencePicture(files[index])
    const answer = await addWorkV2Image(item.id, version, picture, (item.images?.length ?? 0) + index, item.machine_id)
    version = answer.item.version
  }
}

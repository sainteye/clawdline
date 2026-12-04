import { useEffect, useRef, useState } from "react"
import { useModalBackdrop } from "../../modal-backdrop.js"
import { ActionProgress } from "../../ui/ActionProgress.js"
import { ProjectPicker } from "../../ui/ProjectPicker.js"
import { catalogWord } from "../../catalog.js"
import { featureLike } from "./epic-gate.js"
import { WorkIcon } from "./WorkIcon.js"
import { IssueSyncField, useIssueSyncSend, type IssueSyncDraft } from "./IssueSync.js"
import { PendingPictures } from "./ReferencePictures.js"
import { VoiceTextarea } from "./VoiceTextarea.js"
import { workV2CreateDecision, type WorkV2CreateDecision } from "./create-decision.js"
import { workWord } from "./words.js"
import type { NewWorkItemDraft } from "./new-item.js"
import type { createWorkV2, ProjectPlace, WorkV2Kind } from "./api.js"

export function ReviewRequiredField({ id, checked, disabled, busy = false, onChange }: {
  id: string
  checked: boolean
  disabled: boolean
  busy?: boolean
  onChange: (checked: boolean) => void
}) {
  return <div className="work-review-required">
    <label htmlFor={id}><input id={id} type="checkbox" checked={checked} disabled={disabled} aria-busy={busy || undefined}
      aria-describedby={`${id}-hint`} onChange={(event) => onChange(event.target.checked)} /> {workWord("reviewRequiredLabel")}</label>
    <small id={`${id}-hint`}>{workWord("reviewRequiredHint")}</small>
  </div>
}

export function useModalDismiss(busy: boolean, onClose: () => void) {
  useEffect(() => {
    const close = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return
      event.preventDefault()
      if (!busy) onClose()
    }
    document.addEventListener("keydown", close)
    return () => document.removeEventListener("keydown", close)
  }, [busy, onClose])
}

export function DeleteWorkModal({ item, busy, failure, onClose, onDelete }: {
  item: { id: string; title: string }
  busy: boolean
  failure: string
  onClose: () => void
  onDelete: () => void
}) {
  useModalDismiss(busy, onClose)
  const backdrop = useModalBackdrop(() => { if (!busy) onClose() })
  return <div className="session-todo-modal work-delete-modal" role="dialog" aria-modal="true" aria-labelledby={`work-delete-title-${item.id}`}
    {...backdrop}>
    <form onSubmit={(event) => { event.preventDefault(); onDelete() }}>
      <div className="work-modal-head"><div><p className="board-eyebrow">{catalogWord("inline", "2f1f9c448f96")}</p><h2 id={`work-delete-title-${item.id}`}>{catalogWord("inline", "4d05a8ee3b50")}</h2></div>
        <button className="work-modal-close" type="button" aria-label={catalogWord("inline", "c7fdddf79eaa")} disabled={busy} onClick={onClose}><WorkIcon name="close" /></button></div>
      <p><strong>{item.title}</strong>{catalogWord("inline", "8e71e614ab8e")}</p>
      {failure && <p className="work-note" role="alert">{failure}</p>}
      <div className="work-actions"><button className="chip danger" type="submit" disabled={busy} aria-busy={busy}><ActionProgress busy={busy}>{busy ? catalogWord("literal", "a5df1fce3ed1") : catalogWord("literal", "2f1a94aefc74")}</ActionProgress></button>
        <button className="chip" type="button" disabled={busy} onClick={onClose}>{catalogWord("inline", "ec3a32317a03")}</button></div>
    </form>
  </div>
}

export function NewWorkModal({ kinds, kindMeta, places, initialProject, initialDraft, busy, failure, onRefreshPlaces, onClose, onCreate }: {
  kinds: WorkV2Kind[]
  kindMeta: Record<WorkV2Kind, { icon: string; label: string; description: string }>
  places: ProjectPlace[]
  initialProject: string
  initialDraft: NewWorkItemDraft
  busy: boolean
  failure: string
  onRefreshPlaces: () => Promise<void>
  onClose: () => void
  onCreate: (body: Parameters<typeof createWorkV2>[0], images: File[], decisionKey: string) => void
}) {
  const [projectID, setProjectID] = useState(initialDraft.projectID || initialProject)
  const [kind, setKind] = useState<WorkV2Kind>(initialDraft.kind || "feature")
  const [title, setTitle] = useState(initialDraft.title || "")
  const [description, setDescription] = useState(initialDraft.description || "")
  const [reviewRequired, setReviewRequired] = useState(false)
  const [issueSync, setIssueSync] = useState<IssueSyncDraft | null>(null)
  const sync = useIssueSyncSend()
  const [images, setImages] = useState<File[]>([])
  const createDecision = useRef<WorkV2CreateDecision | null>(null)
  const projectPlaces = initialDraft.project && !places.some((place) => place.id === initialDraft.project?.id)
    ? [initialDraft.project, ...places]
    : places
  const ready = !!projectID && !!title.trim() && !!description.trim()
  const reviewingDraft = !!(initialDraft.projectID || initialDraft.title || initialDraft.description)
  const dirty = projectID !== (initialDraft.projectID || initialProject) || kind !== (initialDraft.kind || "feature")
    || title !== (initialDraft.title || "") || description !== (initialDraft.description || "") || reviewRequired || !!issueSync || images.length > 0
  const backdrop = useModalBackdrop(() => { if (!busy && !dirty && !sync.authorizing) onClose() })
  useModalDismiss(busy, onClose)
  return <div className="session-todo-modal work-new-modal" role="dialog" aria-modal="true" aria-labelledby="work-new-v2-title"
    {...backdrop}><form onSubmit={(e) => {
    e.preventDefault(); if (!ready || sync.authorizing) return
    void (async () => {
      // Sending a sync this machine is not authorized for authorizes first;
      // cancelling the authorization sends nothing (docs/issue-sync.md).
      const chosen = await sync.ensure(issueSync)
      if (chosen === "cancelled") return
      const body = { project_id: projectID, kind, title: title.trim(), description: description.trim(), deployment_policy: "agent_decides" as const,
        ...(featureLike({ kind }) ? { review_required: reviewRequired } : {}), ...(chosen ? { issue_sync: chosen } : {}) }
      const decision = workV2CreateDecision(body, createDecision.current)
      createDecision.current = decision
      onCreate(body, images, decision.key)
    })()
  }}>
    <div className="work-modal-head"><div><p className="board-eyebrow">{reviewingDraft ? catalogWord("ui", "reviewWorkItem") : catalogWord("ui", "newWorkItem")}</p><h2 id="work-new-v2-title">{reviewingDraft ? catalogWord("literal", "30947e72b04b") : catalogWord("literal", "e2956f80c3ac")}</h2></div>
      <button className="work-modal-close" type="button" aria-label={catalogWord("inline", "c7fdddf79eaa")} disabled={busy} onClick={onClose}><WorkIcon name="close" /></button></div>
    {reviewingDraft && <p className="work-note">{catalogWord("inline", "a2d091d25a73")}</p>}
    <div className="work-modal-field"><span>{catalogWord("inline", "985959785319")}</span><ProjectPicker places={projectPlaces} value={projectID} onChange={setProjectID} onOpen={onRefreshPlaces} /></div>
    <fieldset className="work-kind-field"><legend>{catalogWord("inline", "1588dd8c9e73")}</legend><div className="work-kind-list">
      {kinds.map((value) => { const meta = kindMeta[value]; return <button key={value} type="button" className="work-kind-option"
        aria-pressed={kind === value} onClick={() => setKind(value)}><span className="work-kind-icon" aria-hidden="true">{meta.icon}</span>
        <span><b>{meta.label}</b><small>{catalogWord("literal", meta.description)}</small></span><span className="work-kind-radio"><WorkIcon name={kind === value ? "radio" : "circle"} /></span></button> })}
    </div></fieldset>
    <label>{catalogWord("inline", "6fe38ed1ee10")}<input className="work-input" value={title} maxLength={240} onChange={(e) => setTitle(e.target.value)} /></label>
    <VoiceTextarea label={catalogWord("literal", "8561515b8b34")} value={description} onValue={setDescription} />
    {featureLike({ kind }) && <ReviewRequiredField id="work-new-review-required" checked={reviewRequired} disabled={busy} onChange={setReviewRequired} />}
    <PendingPictures images={images} busy={busy} note={catalogWord("literal", "983dac4efa86")} onChange={setImages} />
    <IssueSyncField id="work-new-issue-sync" value={issueSync} disabled={busy || sync.authorizing} onChange={setIssueSync} />
    {sync.panel}
    {failure && <p className="work-note" role="alert">{failure}</p>}
    <div className="work-actions"><button className="chip on" type="submit" disabled={busy || !ready || sync.authorizing} aria-busy={busy}><ActionProgress busy={busy}>{busy ? catalogWord("literal", "aca2a4fc28ff") : catalogWord("literal", "c5d8aaa266d8")}</ActionProgress></button><button className="chip" type="button" disabled={busy} onClick={onClose}>{catalogWord("inline", "2cd0f3be8738")}</button></div>
  </form></div>
}

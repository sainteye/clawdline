import { useEffect, useRef, useState } from "react"
import { client } from "../../client.js"
import { ActionProgress } from "../../ui/ActionProgress.js"
import { ControlIcon } from "../../ui/ControlIcon.js"
import { focusModalContainer } from "../../modal-focus.js"
import { playbookWord as W } from "../../playbook-words.js"
import { createPlaybook, mintIdempotencyKey, SnippetFailure } from "../../session/snippets-api.js"
import type { Snippet } from "../../session/snippets-data.ts"
import type { ProjectPlace } from "../work/api.js"
import {
  findExistingOfficialPlaybook,
  machineOfPlace,
  nextOfficialImportKey,
  officialPersonaLabel,
  officialPlaybooks,
  resolveOfficialImportTarget,
  type OfficialImportTarget,
  type OfficialPlaybook,
} from "./official-playbooks.js"
import { officialPlaybookWord as OW } from "./official-playbook-words.js"

export interface OfficialPlaybooksDialogProps {
  places: ProjectPlace[]
  currentPlace: ProjectPlace | null
  globalView: boolean
  existingRows: Snippet[]
  onClose: () => void
  onImported: (targetGlobal: boolean, targetPlace: ProjectPlace | null) => Promise<void>
  onCustomize: (draft: { title: string; body: string; global: boolean; place: ProjectPlace | null }) => void
}

function OfficialRoleChips({ personas, savedHere }: { personas: readonly string[]; savedHere?: boolean }) {
  return <span className="playbook-official-role-chips">
    {savedHere && <small className="playbook-official-role-chip playbook-official-role-any">{OW("alreadySaved")}</small>}
    {personas.length > 0
      ? personas.map((id) => <small className="playbook-official-role-chip" key={id}>{officialPersonaLabel(id)}</small>)
      : <small className="playbook-official-role-chip playbook-official-role-any">{OW("noSpecificRole")}</small>}
  </span>
}

function OfficialPlaybookList({
  items, existingRows, globalView, currentPlace, onSelect, onClose,
}: {
  items: OfficialPlaybook[]; existingRows: Snippet[]; globalView: boolean; currentPlace: ProjectPlace | null
  onSelect: (id: string) => void; onClose: () => void
}) {
  return <>
    <div className="playbook-skill-content">
      <div className="playbook-skill-options">
        {items.map((item) => {
          const savedHere = !!findExistingOfficialPlaybook(existingRows, item, globalView, globalView ? "" : (currentPlace?.path ?? ""))
          return <button type="button" key={item.id} onClick={() => onSelect(item.id)}>
            <span><strong>{item.title}</strong><OfficialRoleChips personas={item.personas} savedHere={savedHere} /></span>
            <span className="playbook-skill-summary">{item.summary}</span>
          </button>
        })}
      </div>
    </div>
    <footer><button type="button" onClick={onClose}>{W("cancel")}</button></footer>
  </>
}

function OfficialPlaybookPreview({
  selected, places, targetGlobal, targetPlace, resolvedTarget, duplicate, busy, error,
  onToggleGlobal, onPickPlace, onBack, onCustomize, onImport,
}: {
  selected: OfficialPlaybook; places: ProjectPlace[]; targetGlobal: boolean; targetPlace: ProjectPlace | null
  resolvedTarget: OfficialImportTarget; duplicate: boolean; busy: boolean; error: string
  onToggleGlobal: (next: boolean) => void; onPickPlace: (id: string) => void
  onBack: () => void; onCustomize: () => void; onImport: () => void
}) {
  const canPickProject = places.length > 0
  return <>
    <div className="playbook-skill-content">
      <p className="playbook-skill-description">{selected.summary}</p>
      <div className="playbook-official-roles">
        <span>{OW("rolesLabel")}</span>
        <OfficialRoleChips personas={selected.personas} />
      </div>
      <fieldset className="playbook-scope playbook-official-scope">
        <legend>{OW("destinationLabel")}</legend>
        <label>
          <input type="radio" name="official-playbook-scope" checked={targetGlobal} disabled={busy} onChange={() => onToggleGlobal(true)} />
          <span>{OW("destinationGlobal")}</span>
        </label>
        <label className={!canPickProject ? "playbook-official-scope-disabled" : undefined}>
          <input type="radio" name="official-playbook-scope" checked={!targetGlobal} disabled={busy || !canPickProject} onChange={() => onToggleGlobal(false)} />
          <span>{OW("destinationProject")}</span>
        </label>
      </fieldset>
      {!targetGlobal && canPickProject && <label className="playbook-official-project">
        <span>{OW("chooseProject")}</span>
        <select value={targetPlace?.id ?? ""} disabled={busy} onChange={(event) => onPickPlace(event.target.value)}>
          {places.map((item) => <option key={item.id} value={item.id}>{item.label || item.path}</option>)}
        </select>
      </label>}
      {!resolvedTarget.ok && <p role="status" className="playbook-official-duplicate">
        {resolvedTarget.reason === "machine_unavailable" ? OW("machineUnavailable") : W("projectUnavailable")}
      </p>}
      {duplicate && <p role="status" className="playbook-official-duplicate">{OW("duplicateNotice")}</p>}
      {error && <p role="alert" className="playbook-error">{error}</p>}
      <pre>{selected.body}</pre>
    </div>
    <footer>
      <button type="button" disabled={busy} onClick={onBack}>{OW("backToList")}</button>
      <button type="button" disabled={busy} onClick={onCustomize}>{OW("customizeDraft")}</button>
      <button className="playbook-primary" type="button" disabled={busy || !resolvedTarget.ok} aria-busy={busy} onClick={onImport}>
        <ActionProgress busy={busy} label={OW("importing")}>{OW("importNow")}</ActionProgress>
      </button>
    </footer>
    <p className="playbook-skill-hint">{OW("importHint")}</p>
  </>
}

function importErrorMessage(cause: unknown): { message: string; clientRefusal: boolean } {
  const clientRefusal = cause instanceof SnippetFailure && cause.status !== null && cause.status < 500
  const message = cause instanceof SnippetFailure && cause.code === "snippet_limit_reached"
    ? W("limitReached")
    : clientRefusal ? W("saveRefused") : W("saveUnknown")
  return { message, clientRefusal }
}

function bindOfficialDialogKeys(
  dialog: HTMLDivElement | null,
  busyRef: React.MutableRefObject<boolean>,
  onCloseRef: React.MutableRefObject<() => void>,
): () => void {
  const onKey = (event: KeyboardEvent) => {
    if (event.key === "Escape") { event.preventDefault(); if (!busyRef.current) onCloseRef.current(); return }
    if (event.key !== "Tab") return
    const controls = Array.from(dialog?.querySelectorAll<HTMLElement>("button:not(:disabled), input:not(:disabled), select:not(:disabled)") ?? [])
    if (!controls.length) return
    const first = controls[0], last = controls[controls.length - 1]
    if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last.focus() }
    else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus() }
  }
  document.addEventListener("keydown", onKey)
  return () => document.removeEventListener("keydown", onKey)
}

export function OfficialPlaybooksDialog({
  places, currentPlace, globalView, existingRows, onClose, onImported, onCustomize,
}: OfficialPlaybooksDialogProps) {
  const [selectedID, setSelectedID] = useState<string>("")
  const [targetGlobal, setTargetGlobal] = useState<boolean>(globalView || !places.length)
  const [targetPlaceID, setTargetPlaceID] = useState<string>(currentPlace?.id ?? places[0]?.id ?? "")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const busyRef = useRef(false)
  const mountedRef = useRef(true)
  const skipFocusRestoreRef = useRef(false)
  const pendingKeyRef = useRef<{ signature: string; key: string } | null>(null)
  const onCloseRef = useRef(onClose)
  onCloseRef.current = onClose
  const dialog = useRef<HTMLDivElement>(null)

  const items = officialPlaybooks()
  const selected = items.find((item) => item.id === selectedID) ?? null
  const targetPlace = places.find((item) => item.id === targetPlaceID) ?? currentPlace ?? places[0] ?? null
  const resolvedTarget = resolveOfficialImportTarget({ isCloud: client.isCloud(), targetGlobal, currentPlace, targetPlace })
  const sameMachineRows = resolvedTarget.ok && resolvedTarget.machine === machineOfPlace(currentPlace) ? existingRows : []
  const duplicate = !!(selected && resolvedTarget.ok && findExistingOfficialPlaybook(sameMachineRows, selected, targetGlobal, resolvedTarget.projectPath))

  useEffect(() => {
    mountedRef.current = true
    const previousFocus = document.activeElement as HTMLElement | null
    focusModalContainer(dialog.current)
    const unbind = bindOfficialDialogKeys(dialog.current, busyRef, onCloseRef)
    return () => {
      mountedRef.current = false
      unbind()
      if (skipFocusRestoreRef.current) return
      if (previousFocus?.isConnected) previousFocus.focus()
      else document.querySelector<HTMLElement>("#playbook h1")?.focus()
    }
  }, [])

  useEffect(() => { focusModalContainer(dialog.current) }, [selectedID])

  const importDirect = async () => {
    if (!selected || busyRef.current) return
    if (!resolvedTarget.ok) {
      setError(resolvedTarget.reason === "machine_unavailable" ? OW("machineUnavailable") : W("projectUnavailable"))
      return
    }
    const signature = JSON.stringify([resolvedTarget.machine, resolvedTarget.projectPath, selected.title, selected.body])
    const attempt = nextOfficialImportKey(pendingKeyRef.current, signature, mintIdempotencyKey)
    pendingKeyRef.current = attempt
    busyRef.current = true; setBusy(true); setError("")
    try {
      await createPlaybook(resolvedTarget.machine, resolvedTarget.projectPath, selected.title, selected.body, undefined, attempt.key)
      pendingKeyRef.current = null
      if (!mountedRef.current) return
      await onImported(targetGlobal, resolvedTarget.targetPlace)
      if (mountedRef.current) onCloseRef.current()
    } catch (cause) {
      if (!mountedRef.current) return
      const { message, clientRefusal } = importErrorMessage(cause)
      if (clientRefusal) pendingKeyRef.current = null
      setError(message)
    } finally {
      busyRef.current = false
      if (mountedRef.current) setBusy(false)
    }
  }

  const customize = () => {
    if (!selected || busyRef.current) return
    const useGlobal = targetGlobal || !targetPlace
    skipFocusRestoreRef.current = true
    onCustomize({ title: selected.title, body: selected.body, global: useGlobal, place: useGlobal ? currentPlace : targetPlace })
    onCloseRef.current()
  }

  return <div ref={dialog} className="playbook-skill-overlay" role="dialog" aria-modal="true" aria-labelledby="playbook-official-dialog-title"
    onPointerDown={(event) => { if (event.target === event.currentTarget && !busyRef.current) onCloseRef.current() }}>
    <div className="playbook-skill-dialog playbook-official-dialog">
      <header>
        <div>
          <h2 id="playbook-official-dialog-title">{selected ? OW("previewTitle") : OW("dialogTitle")}</h2>
          <p>{selected ? selected.title : OW("dialogIntro")}</p>
        </div>
        <button type="button" disabled={busy} onClick={() => onCloseRef.current()} aria-label={W("cancel")}><ControlIcon name="close" /></button>
      </header>
      {selected ? <OfficialPlaybookPreview
        selected={selected} places={places} targetGlobal={targetGlobal} targetPlace={targetPlace}
        resolvedTarget={resolvedTarget} duplicate={duplicate} busy={busy} error={error}
        onToggleGlobal={(next) => { setTargetGlobal(next); pendingKeyRef.current = null; setError("") }}
        onPickPlace={(id) => { setTargetPlaceID(id); pendingKeyRef.current = null; setError("") }}
        onBack={() => { setSelectedID(""); pendingKeyRef.current = null; setError("") }}
        onCustomize={customize}
        onImport={() => void importDirect()}
      /> : <OfficialPlaybookList
        items={items} existingRows={existingRows} globalView={globalView} currentPlace={currentPlace}
        onSelect={(id) => { setSelectedID(id); pendingKeyRef.current = null; setError("") }}
        onClose={() => onCloseRef.current()}
      />}
    </div>
  </div>
}

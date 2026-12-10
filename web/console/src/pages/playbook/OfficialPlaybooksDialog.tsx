import { useEffect, useRef, useState } from "react"
import { ActionProgress } from "../../ui/ActionProgress.js"
import { ControlIcon } from "../../ui/ControlIcon.js"
import { focusModalContainer } from "../../modal-focus.js"
import { playbookWord as W } from "../../playbook-words.js"
import { createPlaybook, SnippetFailure } from "../../session/snippets-api.js"
import type { ProjectPlace } from "../work/api.js"
import { officialPersonaLabel, officialPlaybooks, type OfficialPlaybook } from "./official-playbooks.js"
import { officialPlaybookWord as OW } from "./official-playbook-words.js"

const machineOf = (place: ProjectPlace | null): string => ((place as (ProjectPlace & { machine?: string }) | null)?.machine ?? "")

export interface OfficialPlaybooksDialogProps {
  places: ProjectPlace[]
  currentPlace: ProjectPlace | null
  globalView: boolean
  onClose: () => void
  onImported: (targetGlobal: boolean, targetPlace: ProjectPlace | null) => Promise<void>
  onCustomize: (draft: { title: string; body: string; global: boolean; place: ProjectPlace | null }) => void
}

export function OfficialPlaybooksDialog({
  places,
  currentPlace,
  globalView,
  onClose,
  onImported,
  onCustomize,
}: OfficialPlaybooksDialogProps) {
  const [selectedID, setSelectedID] = useState<string>("")
  const [targetGlobal, setTargetGlobal] = useState<boolean>(globalView || !places.length)
  const [targetPlaceID, setTargetPlaceID] = useState<string>(currentPlace?.id ?? places[0]?.id ?? "")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const busyRef = useRef(false)
  const onCloseRef = useRef(onClose)
  onCloseRef.current = onClose
  const dialog = useRef<HTMLDivElement>(null)

  const items = officialPlaybooks()
  const selected: OfficialPlaybook | null = items.find((item) => item.id === selectedID) ?? null
  const targetPlace = places.find((item) => item.id === targetPlaceID) ?? currentPlace ?? places[0] ?? null
  const canPickProject = places.length > 0

  useEffect(() => {
    const previousFocus = document.activeElement as HTMLElement | null
    focusModalContainer(dialog.current)
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault()
        if (!busyRef.current) onCloseRef.current()
        return
      }
      if (event.key !== "Tab") return
      const controls = Array.from(dialog.current?.querySelectorAll<HTMLElement>("button:not(:disabled), input:not(:disabled), select:not(:disabled)") ?? [])
      if (!controls.length) return
      const first = controls[0], last = controls[controls.length - 1]
      if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last.focus() }
      else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus() }
    }
    document.addEventListener("keydown", onKey)
    return () => {
      document.removeEventListener("keydown", onKey)
      previousFocus?.focus()
    }
  }, [])

  const importDirect = async () => {
    if (!selected || busyRef.current) return
    if (!targetGlobal && !targetPlace) { setError(W("projectUnavailable")); return }
    busyRef.current = true
    setBusy(true)
    setError("")
    try {
      const scopePlace = targetGlobal ? currentPlace : targetPlace
      await createPlaybook(machineOf(scopePlace), targetGlobal ? "" : targetPlace!.path, selected.title, selected.body)
      await onImported(targetGlobal, targetGlobal ? currentPlace : targetPlace)
      onCloseRef.current()
    } catch (cause) {
      setError(cause instanceof SnippetFailure && cause.code === "snippet_limit_reached"
        ? W("limitReached")
        : cause instanceof SnippetFailure && cause.status !== null && cause.status < 500
          ? W("saveRefused")
          : W("saveUnknown"))
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }

  const customize = () => {
    if (!selected || busyRef.current) return
    const useGlobal = targetGlobal || !targetPlace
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
      {selected ? <>
        <div className="playbook-skill-content">
          <p className="playbook-skill-description">{selected.summary}</p>
          <div className="playbook-official-roles">
            <span>{OW("rolesLabel")}</span>
            <div className="playbook-official-role-chips">
              {selected.personas.length > 0
                ? selected.personas.map((id) => <span className="playbook-official-role-chip" key={id}>{officialPersonaLabel(id)}</span>)
                : <span className="playbook-official-role-chip playbook-official-role-any">{OW("noSpecificRole")}</span>}
            </div>
          </div>
          <fieldset className="playbook-scope playbook-official-scope">
            <legend>{OW("destinationLabel")}</legend>
            <label>
              <input type="radio" name="official-playbook-scope" checked={targetGlobal} disabled={busy}
                onChange={() => { setTargetGlobal(true); setError("") }} />
              <span>{OW("destinationGlobal")}</span>
            </label>
            <label className={!canPickProject ? "playbook-official-scope-disabled" : undefined}>
              <input type="radio" name="official-playbook-scope" checked={!targetGlobal} disabled={busy || !canPickProject}
                onChange={() => { setTargetGlobal(false); setError("") }} />
              <span>{OW("destinationProject")}</span>
            </label>
          </fieldset>
          {!targetGlobal && canPickProject && <label className="playbook-official-project">
            <span>{OW("chooseProject")}</span>
            <select value={targetPlace?.id ?? ""} disabled={busy} onChange={(event) => setTargetPlaceID(event.target.value)}>
              {places.map((item) => <option key={item.id} value={item.id}>{item.label || item.path}</option>)}
            </select>
          </label>}
          {error && <p role="alert" className="playbook-error">{error}</p>}
          <pre>{selected.body}</pre>
        </div>
        <footer>
          <button type="button" disabled={busy} onClick={() => { setSelectedID(""); setError("") }}>{OW("backToList")}</button>
          <button type="button" disabled={busy} onClick={customize}>{OW("customizeDraft")}</button>
          <button className="playbook-primary" type="button" disabled={busy} aria-busy={busy} onClick={() => void importDirect()}>
            <ActionProgress busy={busy} label={OW("importing")}>{OW("importNow")}</ActionProgress>
          </button>
        </footer>
        <p className="playbook-skill-hint">{OW("importHint")}</p>
      </> : <>
        <div className="playbook-skill-content">
          <div className="playbook-skill-options">
            {items.map((item) => <button type="button" key={item.id} onClick={() => { setSelectedID(item.id); setError("") }}>
              <span>
                <strong>{item.title}</strong>
                <span className="playbook-official-role-chips">
                  {item.personas.length > 0
                    ? item.personas.map((id) => <small className="playbook-official-role-chip" key={id}>{officialPersonaLabel(id)}</small>)
                    : <small className="playbook-official-role-chip playbook-official-role-any">{OW("noSpecificRole")}</small>}
                </span>
              </span>
              <span className="playbook-skill-summary">{item.summary}</span>
            </button>)}
          </div>
        </div>
        <footer><button type="button" onClick={() => onCloseRef.current()}>{W("cancel")}</button></footer>
      </>}
    </div>
  </div>
}

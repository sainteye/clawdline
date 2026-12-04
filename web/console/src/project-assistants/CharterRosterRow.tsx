import { useRef, useState } from "react"
import type { CharterSummary } from "./charter-api"
import { charterProblem, charterRosterLine, charterWord } from "./charter-words"
import { CharterIcon } from "./CharterPage"

/** The first row of a Project section that has a charter, in the group-room row's shape. */
export function CharterRosterRow({ summary, selected, onSelect }: { summary: CharterSummary; selected: boolean; onSelect: () => void }) {
  const line = charterRosterLine(summary)
  return <button type="button" className="pa-bot-row pa-charter-row" data-charter-project={summary.project.project_id} aria-current={selected || undefined}
    onClick={onSelect} aria-label={`${charterWord("title")}, ${line}`}>
    <span className="pa-charter-mark"><CharterIcon/></span>
    <span className="pa-row-body"><strong>{charterWord("title")}</strong><span className="pa-row-preview" title={line}><span>{line}</span></span></span>
  </button>
}

/**
 * The small, quiet + beside a Project heading whose Project has no charter:
 * one click creates the charter from the template and opens it.
 */
export function CharterCreateButton({ summary, busy, onSelect }: { summary: CharterSummary; busy: boolean; onSelect: () => void }) {
  const label = busy ? charterWord("creating") : charterWord("rosterCreate")
  return <button type="button" className="pa-charter-create" data-charter-create={summary.project.project_id} aria-label={label} title={label}
    aria-busy={busy || undefined} disabled={busy} onClick={onSelect}>
    <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round"><path d="M8 3.5v9M3.5 8h9"/></svg>
  </button>
}

/** Whether a Project section offers the +: no charter yet, a machine that can write one, and not while sorting. */
export function charterCreatable(shown: boolean, summary: CharterSummary | undefined, onCreate: unknown): summary is CharterSummary {
  return shown && !!summary && summary.version < 1 && typeof onCreate === "function"
}

/**
 * Runs one creation at a time: a click while one is in flight does nothing,
 * and a refusal comes back as words a person can act on.
 */
export async function createCharterOnce(summary: CharterSummary, onCreate: (summary: CharterSummary) => Promise<void>,
  inFlight: { current: boolean }, show: (busy: boolean, error: string, created?: boolean) => void): Promise<void> {
  if (inFlight.current) return
  inFlight.current = true
  show(true, "")
  // A created charter keeps the + away until the reread listing replaces it with the charter row;
  // re-enabling it in between would offer a second creation that can only conflict.
  try { await onCreate(summary); show(false, "", true) } catch (problem) { show(false, charterProblem(problem)) } finally { inFlight.current = false }
}

/**
 * The + in a Project heading, with its own one-at-a-time creation and a refusal
 * shown just below it, so the heading keeps its height.
 */
export function CharterCreate({ shown, summary, onCreate, writers, dismiss }: {
  shown: boolean; summary?: CharterSummary; onCreate?: (summary: CharterSummary) => Promise<void>
  /** The machines whose roster answered writable; only their Projects offer the +. */
  writers?: ReadonlySet<string>; dismiss: () => void
}) {
  const inFlight = useRef(false)
  // created holds the listing summary the charter was created from: the + stays away only until a
  // reread listing replaces it, so removing that charter later offers the + again.
  const [state, setState] = useState<{ busy: boolean; error: string; created: CharterSummary | null }>({ busy: false, error: "", created: null })
  if ((state.created && state.created === summary) || !charterCreatable(shown, summary, onCreate) || !writers?.has(summary.project.machine_id)) return null
  const select = () => {
    if (inFlight.current) return
    dismiss()
    void createCharterOnce(summary, onCreate!, inFlight, (busy, error, created = false) => setState({ busy, error, created: created ? summary : null }))
  }
  return <span className="pa-charter-create-anchor">
    <CharterCreateButton summary={summary} busy={state.busy} onSelect={select}/>
    {state.error && <span className="pa-charter-create-error" role="alert">{state.error}</span>}
  </span>
}

/** The row in its roster entry, only for a Project section whose charter exists. */
export function CharterRosterEntry({ shown, summary, selected, onOpen, dismiss }: {
  shown: boolean; summary?: CharterSummary; selected: boolean; onOpen?: (summary: CharterSummary) => void; dismiss: () => void
}) {
  if (!shown || !onOpen || !summary || summary.version < 1) return null
  return <div className="pa-roster-entry pa-charter-entry"><CharterRosterRow summary={summary} selected={selected} onSelect={() => { dismiss(); onOpen(summary) }}/></div>
}

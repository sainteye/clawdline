import { LoadingSkeleton } from "../../LoadingSkeleton.js"
import { useState } from "react"
import { useRead } from "../../reads/hooks.js"
import type { Terminal } from "@clawdline/contract"
import { nextWord } from "../../next-strings.js"
import {
  TerminalRequestError,
  hostedConsole,
  listTerminals,
  openTerminal,
  readTerminalMachine,
} from "./api.js"
import { openTerminalPage } from "./navigate.js"
import { TAB } from "./tab.js"
import { holderWords, terminalRefusalWords, terminalStatusWords, unavailableDetail, unavailableWords } from "./words.js"

/**
 * One project's terminals and the button that opens another, folded open
 * under the work page's project scope. A row opens in the Session page's
 * second column, beside the terminal list.
 *
 * Its states, each drawn as itself: reading; could not read (the code's own
 * sentence, never an empty list); none yet; the rows; this machine cannot
 * open terminals at all (the reason, and no button); this device may not use
 * them (the reason alone, and no button to press into the same refusal); the
 * console Clawdline Cloud serves (one sentence, and nothing is asked of the
 * machine).
 */
type Listing =
  | { kind: "loading" }
  | { kind: "failed"; why: string; code: string }
  | { kind: "rows"; rows: Terminal[] }

/** Refusals that no button on this page can get past: said on their own, without "could not read". */
const NO_ACCESS = new Set(["terminal_forbidden", "terminal_cloud_not_supported"])

/**
 * A row's name is when it was opened, which stays the same when another row
 * is closed (a position would renumber). Two opened in the same minute are
 * told apart by their seconds.
 */
export function rowNames(created: readonly number[]): string[] {
  const minute = (at: number) => new Date(at * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
  const counts = new Map<string, number>()
  for (const at of created) counts.set(minute(at), (counts.get(minute(at)) ?? 0) + 1)
  return created.map((at) => (counts.get(minute(at)) ?? 0) > 1 ? new Date(at * 1000).toLocaleTimeString() : minute(at))
}

function errorWords(e: unknown): string {
  if (e instanceof TerminalRequestError) return terminalRefusalWords(e.code)
  return e instanceof Error ? e.message : String(e)
}

type ProjectTerminals = { unavailable: string | null; detail: string | null; listing: Listing }
const noTerminals: ProjectTerminals = { unavailable: null, detail: null, listing: { kind: "loading" } }

/** This machine's terminal capability and one project's terminals, each settled on its own. */
async function readProjectTerminals(project: string): Promise<ProjectTerminals> {
  // refusal-ok: a machine whose diagnostics cannot be read is not called unable; the list below still refuses `terminal_unsupported` in words if it is.
  const [machine, list] = await Promise.allSettled([readTerminalMachine(), listTerminals(project, TAB)])
  return {
    unavailable: machine.status === "fulfilled" ? unavailableWords(machine.value.capability) : null,
    detail: machine.status === "fulfilled" ? unavailableDetail(machine.value.capability) : null,
    listing: list.status === "fulfilled"
      ? { kind: "rows", rows: list.value.terminals }
      : { kind: "failed", why: errorWords(list.reason), code: list.reason instanceof TerminalRequestError ? list.reason.code : "" },
  }
}

/** A first size for a new shell, from this window; the controller's fit corrects it at once. */
export function firstSize(): { cols: number; rows: number } {
  const w = typeof window === "undefined" ? 1024 : window.innerWidth
  const h = typeof window === "undefined" ? 768 : window.innerHeight
  return {
    cols: Math.max(20, Math.min(240, Math.floor((w - 32) / 8.5))),
    rows: Math.max(8, Math.min(80, Math.floor((h - 220) / 18))),
  }
}

export function TerminalProjectList({ project, label, shown, headingLevel = 2 }: {
  project: string
  label: string
  shown: boolean
  headingLevel?: 2 | 3
}) {
  const hosted = hostedConsole()
  // Read on every arrival; until the answer the list says it is reading, and the
  // machine's note stays as the last answer had it.
  const read = useRead<ProjectTerminals>(shown && !hosted && project ? "terminals:" + project : null, () => readProjectTerminals(project), { keep: true })
  const { unavailable, detail } = read.data ?? noTerminals
  const listing: Listing = read.data && read.status !== "loading" ? read.data.listing : { kind: "loading" }
  const [opening, setOpening] = useState(false)
  const [openFailed, setOpenFailed] = useState("")

  if (hosted) return <p className="terminal-note" role="note">{nextWord("terminalCloudUseHostedEntry")}</p>

  const Heading = headingLevel === 2 ? "h2" : "h3"
  const open = async () => {
    setOpening(true)
    setOpenFailed("")
    try {
      const size = firstSize()
      const made = await openTerminal(project, size.cols, size.rows)
      openTerminalPage(project, made.id)
    } catch (e) {
      setOpenFailed(nextWord("terminalOpenFailed", { why: errorWords(e) }))
    } finally {
      setOpening(false)
    }
  }

  const noAccess = listing.kind === "failed" && NO_ACCESS.has(listing.code)
  const names = listing.kind === "rows" ? rowNames(listing.rows.map((t) => t.created)) : []
  return (
    <div className="terminal-list" aria-busy={listing.kind === "loading" ? "true" : undefined}>
      <div className="terminal-list-head">
        <Heading className={"terminal-list-title" + (headingLevel === 3 ? " terminal-sr" : "")}>{nextWord("terminalListTitle", { project: label })}</Heading>
        {!unavailable && !noAccess && (
          <button className="board-button terminal-open-new" type="button" disabled={opening}
            aria-busy={opening ? "true" : undefined} onClick={() => void open()}>
            {opening ? nextWord("terminalOpening") : nextWord("terminalOpenNew")}
          </button>
        )}
      </div>
      {unavailable && <p className="terminal-note" role="note">{unavailable}</p>}
      {unavailable && detail && <p className="terminal-note terminal-detail">{detail}</p>}
      <p className="terminal-status-line" role="status" aria-live="polite">{openFailed}</p>
      {listing.kind === "loading" && <LoadingSkeleton id="SK-19" label={nextWord("terminalListLoading")} />}
      {listing.kind === "failed" && (
        <p className="terminal-note" role="alert">{noAccess ? listing.why : nextWord("terminalListFailed", { why: listing.why })}</p>
      )}
      {listing.kind === "rows" && listing.rows.length === 0 && !unavailable && (
        <p className="terminal-note">{nextWord("terminalListEmpty")}</p>
      )}
      {listing.kind === "rows" && listing.rows.length > 0 && (
        <ul className="terminal-rows">
          {listing.rows.map((t, i) => (
            <li key={t.id}>
              <button className="terminal-row" type="button" onClick={() => openTerminalPage(project, t.id)}
                title={`${new Date(t.created * 1000).toLocaleString()} · ${t.cols}×${t.rows}`}>
                <span className="terminal-row-name">{nextWord("terminalRowName", { time: names[i] })}</span>
                {/* The end of a path is the part that tells folders apart, so it is the part kept. */}
                <span className="terminal-row-dir" title={t.dir}><bdi>{t.dir || ""}</bdi></span>
                <span className="terminal-row-facts">
                  <span data-status={t.status}>{terminalStatusWords(t.status)}</span>
                  <span>{nextWord("terminalControlLabel")} · {holderWords(t.control.held ? t.control.holder : null)}</span>
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <p className="terminal-note terminal-session-note">{nextWord("terminalSessionNote")}</p>
    </div>
  )
}

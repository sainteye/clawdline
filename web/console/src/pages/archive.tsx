import { useEffect, useLayoutEffect, useRef, useState } from "react"
import type { ArchivedSession } from "@clawdline/contract"
import { RefusalError } from "@clawdline/core"
import { catalogRefusalDetail } from "../catalog.js"
import { client } from "../client.js"
import * as L from "../legacy/bridge.js"
import { nextWord } from "../next-strings.js"
import { Mark } from "../session/List.js"
import { PersonaTag, usePersonas } from "../session/PersonaBot.js"
import { sessionFragment } from "../session/address.js"
import { assistantName } from "../session/restore-offer.js"
import { useRead, type ReadState } from "../reads/hooks.js"
import { archivedName, archivedWhen, entryLine, withoutRestored, type Outcome } from "./archive/model.js"
import type { PageModule } from "./types.js"
import "../page-skeleton.css"
import "./archive/archive.css"

/**
 * 封存: the Sessions archived to free their memory, and the way back to each
 * (docs/session-archive.md).
 *
 * One entry per archived conversation, newest first as the daemon lists them,
 * drawn with what its row showed — the project's mark and the title in the
 * same tint — so it is recognised as the row it was. Restore is one press for
 * one conversation; it resumes through the reboot restore's path on the
 * machine, and an entry leaves the list only when its conversation opened.
 *
 * Every read and press goes through `client`, which Clawdline Cloud answers
 * from the relay (`archived-sessions`, `restore-archived`), so the page is the
 * same on the phone as on the machine.
 */

type ListState =
  | { read: false; failure?: string }
  | { read: true; sessions: ArchivedSession[] }

/** One conversation that came back, and the Session it came back as when the machine said. */
interface Reopened {
  conversation: string
  name: string
  id?: string
}

let minted = 0
/** One key per press: the restore's Idempotency-Key. As `press-holds.ts`, unrepeated rather than unguessable. */
function pressKey(): string {
  const c = globalThis.crypto
  if (typeof c?.randomUUID === "function") {
    try {
      return c.randomUUID()
    } catch {
      /* below */
    }
  }
  minted += 1
  return "archive-restore-" + minted + "-" + Date.now().toString(36) + "-" + Math.random().toString(36).slice(2)
}

function language(): string | undefined {
  return typeof document === "undefined" ? undefined : document.documentElement.lang || undefined
}

async function readArchived(): Promise<ArchivedSession[]> {
  const answer = await client.archived()
  return answer.sessions ?? []
}

/** A failed read names its failure in place of the list, as the page always did. */
function listOf(read: ReadState<ArchivedSession[]>): ListState {
  if (read.status === "failed") return { read: false, failure: L.failureSentence(read.error, nextWord("archiveUnreadable")) }
  return read.data ? { read: true, sessions: read.data } : { read: false }
}

/** The list without one conversation, once it was restored or forgotten. */
function without(conversation: string) {
  return (sessions: ArchivedSession[] | undefined) => withoutRestored(sessions ?? [], conversation)
}

function ArchivePageView({ shown }: { shown: boolean }) {
  const T = L.strings
  // Read on every arrival: an archive made from the list a moment ago is the
  // likeliest thing to look for here. The last list stays while it is read again.
  const listRead = useRead(shown ? "archive" : null, readArchived, { keep: true })
  const list = listOf(listRead)
  const busy = listRead.reading || listRead.status === "loading"
  const [outcomes, setOutcomes] = useState<Record<string, Outcome>>({})
  const [reopened, setReopened] = useState<Reopened[]>([])
  const [unknown, setUnknown] = useState(false)
  const [forgetting, setForgetting] = useState<string | null>(null)
  const [confirmForget, setConfirmForget] = useState<string | null>(null)
  const [forgetFailure, setForgetFailure] = useState<string | null>(null)
  const title = useRef<HTMLHeadingElement>(null)
  const personas = usePersonas()

  const load = () => void listRead.refresh()

  useEffect(() => {
    if (!shown) return
    setReopened([])
    setUnknown(false)
  }, [shown])

  useLayoutEffect(() => {
    if (shown) title.current?.focus({ preventScroll: true })
  }, [shown])

  const restore = async (s: ArchivedSession) => {
    const conversation = s.conversation_id
    if (outcomes[conversation]?.kind === "restoring") return
    setOutcomes((o) => ({ ...o, [conversation]: { kind: "restoring" } }))
    setUnknown(false)
    try {
      const answer = await client.restoreArchived([conversation], pressKey())
      const result = (answer.results ?? []).find((r) => r.conversation_id === conversation)
      if (result?.ok) {
        setOutcomes(({ [conversation]: _, ...rest }) => rest)
        listRead.replace(without(conversation))
        setReopened((r) => [{ conversation, name: archivedName(s), id: result.id }, ...r])
        return
      }
      setOutcomes((o) => ({ ...o, [conversation]: { kind: "failed", code: result?.code, message: result?.message, messageLang: result?.message ? "en" : undefined } }))
    } catch (e) {
      if (e instanceof RefusalError) {
        const detail = catalogRefusalDetail(e)
        setOutcomes((o) => ({ ...o, [conversation]: { kind: "failed", code: e.code, message: detail?.text || e.code, messageLang: detail?.lang || "en" } }))
        return
      }
      // No answer: whether it opened is not known, so the list is read again
      // rather than guessed at.
      setOutcomes(({ [conversation]: _, ...rest }) => rest)
      setUnknown(true)
      load()
    }
  }

  const forget = async (s: ArchivedSession) => {
    const conversation = s.conversation_id
    if (forgetting) return
    setForgetting(conversation)
    setForgetFailure(null)
    try {
      const answer = await client.forgetArchived(conversation, pressKey())
      if (!answer.ok || answer.conversation_id !== conversation) throw new Error("Unexpected archive answer")
      listRead.replace(without(conversation))
      setConfirmForget(null)
    } catch (e) {
      setForgetFailure(L.failureSentence(e, nextWord("archiveForgetFailed")))
      // A lost answer may follow a completed write. Read the machine's record.
      load()
    } finally {
      setForgetting(null)
    }
  }

  const open = (id: string) => {
    // The address is how a Session is opened from anywhere (`App`'s
    // `routeTo`), and it waits for the list to have the new row.
    location.hash = sessionFragment(id)
  }

  const now = Date.now()
  return (
    <section
      id="archive"
      className="page board-page archive-page"
      data-page-view="archive"
      hidden={!shown}
      aria-labelledby="archive-title"
    >
      <header className="board-head">
        <div className="work-head-tools">
          <button className="board-button" id="archive-refresh" type="button" disabled={busy} onClick={load}>
            {busy ? T.webLoading : nextWord("archiveRefresh")}
          </button>
        </div>
      </header>
      <div className="archive-wrap">
        <div className="board-intro">
          <p className="board-eyebrow">{nextWord("archiveEyebrow")}</p>
          <h1 id="archive-title" tabIndex={-1} ref={title}>{nextWord("archivePageTitle")}</h1>
          <p className="archive-lede">{nextWord("archiveLede")}</p>
        </div>
        {reopened.length > 0 && (
          <ul className="archive-reopened" role="status">
            {reopened.map((r) => (
              <li key={r.conversation}>
                <span className="archive-reopened-name">{r.name}</span>
                <span>{nextWord("archiveRestored")}</span>
                {r.id ? (
                  <button className="board-button" type="button" onClick={() => open(r.id!)}>
                    {nextWord("archiveOpenSession")}
                  </button>
                ) : null}
              </li>
            ))}
          </ul>
        )}
        {unknown && <p className="archive-failure" role="status">{nextWord("archiveUnknownOutcome")}</p>}
        {!list.read ? (
          list.failure ? (
            <p className="archive-failure" role="status">{list.failure}</p>
          ) : (
            <ArchiveSkeleton label={nextWord("archiveLoading")} />
          )
        ) : list.sessions.length === 0 ? (
          <p className="archive-empty">{nextWord("archiveEmpty")}</p>
        ) : (
          <ul className="archive-list">
            {list.sessions.map((s) => {
              const name = archivedName(s)
              const when = archivedWhen(s.archived_at, now, language())
              const outcome = outcomes[s.conversation_id]
              const line = entryLine(outcome, (key, holes) => nextWord(key, holes))
              const message = outcome?.kind === "failed" ? outcome.message : undefined
              const messageAt = message && outcome?.kind === "failed" && outcome.messageLang === "en" ? line.indexOf(message) : -1
              const where = L.path(s.cwd) || s.place_label
              return (
                <li className="archive-entry" key={s.conversation_id} data-conversation={s.conversation_id}>
                  <Mark icon={s.icon} cellPx={4} />
                  <div className="archive-copy">
                    <b className="archive-title" style={{ color: L.accentTint(s.icon?.accent) }}>{name}</b>
                    <span className="archive-where">
                      <span className="archive-path">{where}</span>
                      <span className="archive-assistant">{assistantName(s.assistant)}</span>
                      <PersonaTag id={s.persona} personas={personas} />
                    </span>
                    <time className="archive-when" dateTime={s.archived_at > 0 ? new Date(s.archived_at * 1000).toISOString() : undefined} title={when.absolute}>
                      {nextWord("archivedAt", { relative: when.relative, when: when.absolute })}
                    </time>
                    {line ? (
                      <p className="archive-outcome" data-failed={outcome?.kind === "failed" || undefined} role="status">
                        {messageAt >= 0 && message ? <>{line.slice(0, messageAt)}<span lang="en">{message}</span>{line.slice(messageAt + message.length)}</> : line}
                      </p>
                    ) : null}
                  </div>
                  <div className="archive-actions">
                  <button
                    className="board-button archive-restore"
                    type="button"
                    disabled={outcome?.kind === "restoring" || forgetting === s.conversation_id}
                    aria-label={nextWord("archiveRestore") + " " + name}
                    onClick={() => void restore(s)}
                  >
                    {outcome?.kind === "restoring" ? nextWord("archiveRestoring") : nextWord("archiveRestore")}
                  </button>
                  <button className="board-button archive-forget" type="button"
                    disabled={outcome?.kind === "restoring" || forgetting === s.conversation_id}
                    aria-label={nextWord("archiveForget") + " " + name}
                    aria-expanded={confirmForget === s.conversation_id}
                    onClick={() => { setConfirmForget(s.conversation_id); setForgetFailure(null) }}>
                    {nextWord("archiveForget")}
                  </button>
                  </div>
                  {confirmForget === s.conversation_id && <div className="archive-forget-confirm" role="group" aria-label={nextWord("archiveForgetTitle", { session: name })}>
                    <strong>{nextWord("archiveForgetTitle", { session: name })}</strong>
                    <p>{nextWord("archiveForgetSay")}</p>
                    {forgetFailure && <p className="archive-failure" role="status">{forgetFailure}</p>}
                    <div className="archive-confirm-actions">
                      <button className="board-button" type="button" disabled={forgetting === s.conversation_id}
                        onClick={() => { setConfirmForget(null); setForgetFailure(null) }}>{nextWord("archiveForgetCancel")}</button>
                      <button className="board-button archive-forget-go" type="button" disabled={forgetting === s.conversation_id}
                        onClick={() => void forget(s)}>{forgetting === s.conversation_id ? nextWord("archiveForgetting") : nextWord("archiveForgetConfirm")}</button>
                    </div>
                  </div>}
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </section>
  )
}

/** The first read: archived Sessions in the entries' own geometry. */
function ArchiveSkeleton({ label }: { label: string }) {
  return <div className="page-skeleton" role="status" aria-label={label}>
    <ul className="archive-list" aria-hidden="true">{[0, 1, 2, 3].map((entry) => <li className="archive-entry archive-skeleton-entry" key={entry}>
      <span className="page-skeleton-line archive-skeleton-mark" />
      <span className="archive-copy"><span className="page-skeleton-line archive-skeleton-title" /><span className="page-skeleton-line archive-skeleton-where" /><span className="page-skeleton-line archive-skeleton-when" /></span>
      <span className="archive-actions"><span className="page-skeleton-line archive-skeleton-button" /><span className="page-skeleton-line archive-skeleton-button" /></span>
    </li>)}</ul>
  </div>
}

// `requiresApiLevel: 1` is the first route level a daemon reports
// (`api_level`, api/v1/routes.json); the archive is the example that a page
// can say which level it needs (pages/types.ts).
export const page: PageModule = { id: "archive", requiresApiLevel: 1, Component: ArchivePageView }

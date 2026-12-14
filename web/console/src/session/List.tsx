import { SessionBoardLead } from "./SessionBoards.js"
import { ChildCloseNotice } from "./ChildCloseNotice.js"
import { TerminalGlyph } from "./TerminalGlyph.js"
import { catalogFormat } from "../catalog.js"
import { catalogWord } from "../catalog.js"
import { useEffect, useId, useLayoutEffect, useRef, useState, type ComponentPropsWithRef } from "react"
import type { SessionRow, TaskRow } from "@clawdline/contract"
import * as L from "./fleet-bridge.js"
import { nextWord } from "../next-strings.js"
import { lastActivityRelative } from "../relative-time.js"
import { detailSessionName, projectedSessionIdentity, sessionCoordinatorBound, sessionMark } from "../brand-mark.js"
import { requestConfirm } from "../overlays/events.js"
import { ACTION_WIDTH, actionWidth, archivable, revealFor, richSessionSwipeActions, swipes, type Reveal } from "./swipe.js"
import { conversationNotStarted } from "./readiness.js"
import { executionModeShortLabel, type ExecutionMode } from "./execution-mode.js"
import { waitingForWords, runningShellCount } from "./waiting-for.js"
import { retainedStateWords, sessionReadingChinese } from "../session-reading.js"
import { rowPersonaLine } from "../personas.js"
import { paintRowSkills, useRowSkills } from "./SkillUse.js"
import { usePersonas } from "./PersonaBot.js"
import { assistantLabel } from "./antigravity-ui.js"
import { listRunningAgents } from "./background.js"
import { runWorkingClock } from "./working-clock.js"
import "./list-density.css"
import "./list-tree.css"
import "./swipe-archive.css"
import { providerBlockWord } from "./provider-block.js"

/** The same selectable list-row frame serves a local row and a light Cloud status row. */
function SessionRowLayout({ children, className, ...props }: ComponentPropsWithRef<"li">) {
  return <li {...props} className={["row", className].filter(Boolean).join(" ")}>{children}</li>
}

/**
 * A Bot-dispatched card is titled by the task it was dispatched for; any other card keeps its
 * Session name. A row cannot tell a name typed in Clawdline from any other label, so the task
 * title wins whenever there is one.
 */
export function listRowTitle(sessionName: string, botDispatch?: SessionRow["bot_dispatch"]): string {
  return botDispatch?.task_title?.trim() || sessionName
}

/** Identity and activity are the same cells in a local or a fleet list. */
function RowIdentity({ title, icon, assistant, crown = false, bound = false, boardLead = false, boardAvatar }: {
  title: string; icon: SessionRow["icon"]; assistant?: SessionRow["assistant"]
  crown?: boolean; bound?: boolean; boardLead?: boolean; boardAvatar?: SessionRow["icon"] | null
}) {
  // The agent is the logo alone, so the title keeps the width; its name stays the
  // logo's accessible name and hover title.
  const who = assistant ? L.assistantLogoHTML(assistant) : ""
  const whoName = assistant ? assistantLabel(assistant) : undefined
  const mark = boardAvatar === null
    ? <span className="mark session-board-unassigned" aria-hidden="true"><TerminalGlyph /></span>
    : <Mark icon={boardAvatar ?? icon} cellPx={boardAvatar && !boardLead ? 3 : 4} />
  return <>
    {crown || boardLead ? <span className="coordinator-mark" aria-hidden="true">{mark}
      <span className="clawdfather-crown" aria-hidden="true" /></span> : mark}
    {bound && <span className="coordinator-identity">Clawdfather</span>}
    <div className="title" style={{ color: L.accentTint(icon?.accent) }}>
      <span className="label">{title}</span>{boardLead && <SessionBoardLead />}
      <span className="who" hidden={!who} role={who ? "img" : undefined} aria-label={who ? whoName : undefined}
        title={who ? whoName : undefined} dangerouslySetInnerHTML={{ __html: who }} />
    </div>
  </>
}

// The relative time alone: the "last activity" lead-in repeated on every row
// cost width without telling the reader anything the position does not; the
// whole sentence stays as the hover title and the accessible name.
function RowActivity({ at }: { at?: number }) {
  const row = { activity: at ? { known: true, at } : undefined }
  const short = sessionActivityRelative(row)
  return short ? <span className="session-activity" title={sessionActivityWord(row)}>{short}</span> : null
}

/**
 * The task place as a small tree glyph. The filled node is always this
 * Session: a Root is a filled node with two hollow branches, a child is a
 * hollow parent with this Session filled at the end of the branch.
 */
function TaskGlyph({ kind }: { kind: "root" | "child" }) {
  return <svg className="task-glyph" viewBox="0 0 12 12" fill="none" stroke="currentColor" strokeWidth="1.1" aria-hidden="true">
    {kind === "root"
      ? <><circle cx="3" cy="2.6" r="1.7" fill="currentColor" /><path d="M3 4.3v6.2M3 6.8h3.6M3 10.5h3.6" />
        <circle cx="8.6" cy="6.8" r="1.2" /><circle cx="8.6" cy="10.5" r="1.2" /></>
      : <><circle cx="3" cy="2.6" r="1.3" /><path d="M3 4v4.6h3.6" /><circle cx="8.8" cy="8.6" r="1.8" fill="currentColor" /></>}
  </svg>
}

function SwipeAction({ kind, title, hidden, onClick, word, closeability, disabled = false }: {
  kind: "archive" | "close"; title: string; hidden: boolean; onClick: (button: HTMLButtonElement) => void; word?: string
  closeability?: string; disabled?: boolean
}) {
  const label = nextWord(kind === "archive" ? "swipeArchiveLabel" : "swipeEndLabel", { session: title })
  return <button className={kind === "archive" ? "swipe-archive" : "swipe-end"} type="button" hidden={hidden}
    data-closeability={closeability} disabled={disabled}
    aria-label={label} title={label} onClick={(event) => { event.stopPropagation(); onClick(event.currentTarget) }}>
    <span className="word">{word ?? nextWord(kind === "archive" ? "swipeArchiveAction" : "swipeCloseAction")}</span>
  </button>
}

/** Status-only rows keep the original list structure without inventing rich Session content. */
export function ProjectedRow({ title, sessionID, machineID, machineName, assistant, executionMode, state, stateLabel, icon,
  machineScope = false, coordinatorBound = false, runningAgents, boardLead = false, boardAvatar, botDispatch,
  freshness, lastMovementAt, attention, open, selectionKey, depth, branchThrough, ancestorThrough, status, lingerCloseAt, swiped = false, onOpen, onClose, onArchive, consumePress }: {
  title: string; sessionID: string; machineID: string; machineName: string
  assistant?: "claude" | "codex" | "antigravity" | "grok"
  executionMode?: ExecutionMode
  icon?: SessionRow["icon"]
  machineScope?: boolean; coordinatorBound?: boolean; boardLead?: boolean; boardAvatar?: SessionRow["icon"] | null
  state: string; stateLabel: string; freshness: string; lastMovementAt?: number; attention: boolean; open: boolean
  depth: number; branchThrough: boolean; ancestorThrough: boolean
  runningAgents?: number | null
  status?: Partial<SessionRow>
  lingerCloseAt?: number
  botDispatch?: SessionRow["bot_dispatch"]
  selectionKey: string; onOpen: (element: HTMLLIElement) => void
  swiped?: boolean; onClose?: (element: HTMLButtonElement) => void; onArchive?: (element: HTMLButtonElement) => void; consumePress?: () => boolean
}) {
  const ref = useRef<HTMLLIElement>(null)
  const lingerNoticeId = useId()
  const identity = projectedSessionIdentity(title, icon, machineScope, coordinatorBound)
  const mark = identity.icon
  const shownTitle = identity.title
  const cardTitle = listRowTitle(shownTitle, botDispatch)
  const role = rowPersonaLine(usePersonas(machineID), status?.persona)
  useLayoutEffect(() => { if (state === "working") L.paintSpinner(ref.current?.querySelector<HTMLCanvasElement>("canvas.spin") ?? null) }, [state])
  const width = onArchive ? actionWidth(status?.sessionId) : ACTION_WIDTH
  useLayoutEffect(() => { if (ref.current) paintSwipe(ref.current, swiped ? "open" : "", swiped ? width : 0) }, [swiped, selectionKey, width])
  const activate = () => { if (!consumePress?.() && ref.current) onOpen(ref.current) }
  return <SessionRowLayout ref={ref} role="option" tabIndex={0} data-id={selectionKey} data-swipe-width={width} data-selection-key={selectionKey}
    data-board-lead={boardLead || undefined} data-state={state} data-attention={attention ? "open" : undefined}
    data-coordinator={coordinatorBound ? "1" : undefined}
    data-machine-pending={identity.pending ? "1" : undefined}
    data-depth={depth ? String(depth) : undefined} data-tree-through={branchThrough ? "1" : undefined}
    aria-selected={open ? "true" : "false"} aria-label={[cardTitle, boardLead ? nextWord("sessionBoardLead") : "", machineName, stateLabel, freshness].filter(Boolean).join(", ")}
    aria-describedby={lingerCloseAt ? lingerNoticeId : undefined}
    className={open ? "open projected-row" : "projected-row"}
    onClick={activate} onKeyDown={(event) => { if (event.key === "Enter" || event.key === " ") {
      event.preventDefault(); activate()
    } }}>
    <span className="kid" hidden={!depth} aria-hidden="true" />
    {ancestorThrough && <span className="tree-ancestor" aria-hidden="true" />}
    <RowIdentity title={cardTitle} icon={mark} assistant={assistant} crown={identity.crown} boardLead={boardLead} boardAvatar={boardAvatar} />
    <div className="meta">
      <RowActivity at={lastMovementAt ? lastMovementAt / 1000 : undefined} />
      {machineScope && coordinatorBound ? <span className="coordinator-chip" aria-hidden="true">Clawdfather</span> : null}</div>
    {status ? <StateLine row={{ ...status, id: sessionID, state, execution_mode: executionMode ?? status.execution_mode } as SessionRow}
      role={role} suffix={freshness} runningAgents={runningAgents} machine={machineID} tasks={[]} sessions={[]} />
      : <div className="state">{state === "working" && <canvas className="spin" aria-hidden="true" />}
        <span>{stateLabel}</span>{executionMode && <span className="session-activity">{executionModeShortLabel(executionMode)}</span>}<RunningAgents count={runningAgents} />{freshness && <span className="session-activity">{freshness}</span>}
        {attention && <span className="session-attention"><span className="session-attention-dot" /></span>}</div>}
    <ReportCloseReason close={status?.report_close} />
    {lingerCloseAt && <ChildCloseNotice at={lingerCloseAt} id={lingerNoticeId} botWork={!!botDispatch} />}
    {identity.pending ? <p className="machine-registration" role="status">{nextWord("machineSessionPendingShort")}</p> : null}
    {onArchive && <SwipeAction kind="archive" title={shownTitle} hidden={!swiped} onClick={onArchive} />}
    {onClose && <SwipeAction kind="close" title={shownTitle} hidden={!swiped} onClick={onClose} />}
  </SessionRowLayout>
}

export function Mark({ icon, cellPx, id }: { icon: SessionRow["icon"]; cellPx: number; id?: string }) {
  const ref = useRef<HTMLCanvasElement>(null)
  const [none, setNone] = useState(false)
  useEffect(() => {
    setNone(!L.paintIcon(ref.current, icon, cellPx))
  }, [icon, cellPx])
  return <canvas className={none ? "mark none" : "mark"} id={id} ref={ref} width={0} height={0} />
}

/**
 * The line under a row's path, and the key it is rebuilt on.
 *
 * Built as one HTML string and set on `.state`, which is what `list.js` does —
 * and the reason is not style. `.state` is a flex row and the pieces the copied
 * modules return are meant to be its direct children; wrapping each one in a
 * span of its own, which is what JSX does, gave them a parent nobody styled and
 * made the row 219 pixels tall instead of 86.
 *
 * The branches and their order are `fillRow`'s, because the order is the
 * precedence: a session that stopped to ask leads with the request whatever
 * else is true of it, and a screen that could not be read says so rather than
 * being drawn as idle — an idle row reads as finished, which is a confident
 * wrong answer about somebody's work.
 *
 * A peer wait (`coordination`) goes first after the state's own piece: it is
 * an overlay on the state, never the state. Background shells go last in every
 * branch, as `shellsSaid` does there.
 *
 * `shape` is the original's `data-shape`: what kind of line this is, compared
 * with the last one drawn. It is written on the element as the original writes
 * it, and it is also what decides whether the markup is rebuilt.
 *
 * This console has no optimistic sends and no in-flight close, so `kind` is the
 * row's own state: the original's `closing` and `pending` branches never apply.
 */
function stateLine(
  row: SessionRow,
  tasks?: readonly TaskRow[] | null,
  sessions?: readonly SessionRow[] | null,
): { html: string; shape: string } {
  const T = L.strings
  const coordination = row.coordination
  const waitingOn = coordination?.waitingOn ?? []
  const waitedOnBy = coordination?.waitedOnBy ?? []
  const callbackLabel = nextWord("sessionCallbackActive")
  const callbackDetail = [callbackLabel, row.heavy_work?.reason].filter(Boolean).join(" · ")
  const callbackSaid = row.heavy_work
    ? `<span class="session-callback-active" title="${L.escapeHTML(callbackDetail)}"><span aria-hidden="true">🏗️</span><span class="session-callback-label">${L.escapeHTML(row.heavy_work.reason || callbackLabel)}</span>${L.workState(row, tasks, sessions).state === "working" ? "" : '<canvas class="spin" aria-hidden="true"></canvas>'}</span>`
    : ""
  const n = runningShellCount(row)
  const shellsSaid = n
    ? `<span class="shells">${L.escapeHTML(n === 1 ? T.sessionShellOne : L.fillString(T.sessionShellMany, { n }))}</span>`
    : ""

  const peerWait = waitingOn[0] ?? null
  const owedWait = waitedOnBy[0] ?? null
  let owedSaid = ""
  if (owedWait) {
    owedSaid = waitedOnBy.length === 1 ? T.sessionWaitedOnByOne : L.fillString(T.sessionWaitedOnByMany, { n: waitedOnBy.length })
  }
  let peerText = ""
  let peerTitle = ""
  if (peerWait) {
    const owner = peerWait.ownerLabel || peerWait.ownerSessionId || "Clawdline"
    peerText = owner + " · " + (peerWait.releaseCondition || "release")
    if (waitingOn.length > 1) peerText += "  +" + String(waitingOn.length - 1)
    if (owedWait) peerText += "  ·  " + owedSaid
    peerTitle = waitingOn
      .map((wait) => [wait.repository, (wait.paths || []).join(", "), wait.releaseCondition].filter(Boolean).join(" · "))
      .join("\n")
  } else if (owedWait) {
    peerText = owedSaid + " · " + (owedWait.releaseCondition || "release")
    peerTitle = waitedOnBy
      .map((wait) => [wait.waiterLabel || wait.waiterSessionId, (wait.paths || []).join(", "), wait.reason].filter(Boolean).join(" · "))
      .join("\n")
  }
  let peerSaid = peerText
    ? `<span class="coordination-wait" title="${L.escapeHTML(peerTitle)}">${L.glyphHTML("⏳", peerText)}</span>`
    : ""

  // A broker-decided wait is the daemon's, proved by the tasks it names in
  // `waiting_for`. No list re-proves it from a task collection of its own:
  // the Cloud lists have none, and a second proof is how the scopes drifted.
  const brokerWait = row.state === "idle" && row.work_state === "waiting_session" && row.work_provenance !== "self"
  const work = brokerWait ? { state: "waiting_session" } : L.workState(row, tasks, sessions)
  const waitingFor = waitingForWords(row, nextWord)
  if (waitingFor.text) {
    peerSaid += `<span class="coordination-wait" title="${L.escapeHTML(waitingFor.title)}">${L.glyphHTML("⏳", waitingFor.text)}</span>`
  }
  if (work.state === "waiting_session" && !peerSaid) {
    if (row.work_provenance === "self" && row.work_note && row.work_moved_by && row.work_person_needed === false) {
      const declaredTitle = row.work_moved_by + " · " + row.work_note
      peerSaid = `<span class="coordination-wait" title="${L.escapeHTML(declaredTitle)}">${L.glyphHTML("⏳", L.selfReportedPeerWait(row))}</span>`
    } else if (waitingFor.text) {
      peerSaid = `<span class="coordination-wait" title="${L.escapeHTML(waitingFor.title)}">${L.glyphHTML("⏳", waitingFor.text)}</span>`
    } else if (!waitingFor.covered) {
      peerSaid = `<span class="coordination-wait">${L.glyphHTML("⏳", nextWord("sessionWaitingOnSession"))}</span>`
    }
  }

  const notStarted = conversationNotStarted(row)
  const retained = retainedStateWords(row)
  const retainedSaid = retained
    ? `<span class="session-work-copy retained-reading" title="${L.escapeHTML(retained)}">${L.escapeHTML(retained)}</span>`
    : ""
  // A pending inventory refresh is not a failed verification. Its prior row
  // becomes worth annotating only after the retained-reading age threshold;
  // an unstarted conversation has no work state to verify at all.
  const pausedSaid = retained && !notStarted && row.source?.freshness === "unverified"
    ? `<span class="session-work-copy retained-reading">${L.escapeHTML(catalogWord("literal", "1ebe900add97"))} · ${L.escapeHTML(new Date(row.source.observed_at * 1000).toLocaleTimeString())}</span>`
    : ""
  const attention = row.attention_count
  const attentionSaid = typeof attention === "number" && attention > 0
    ? `<span class="session-attention" aria-label="${L.escapeHTML(catalogFormat("session", "attentionAria", [attention]))}"><span class="session-attention-dot" aria-hidden="true"></span>${L.escapeHTML(catalogFormat("session", "attentionText", [attention]))}</span>`
    : ""
  // Closeability is not drawn in the list: a lock and "N still open" beside
  // every row told the person nothing they act on there. The swipe's close
  // confirmation states it, with its reasons, at the moment it matters. The
  // batch banner owns the source failure; once an earlier reading is old
  // enough to deserve words, they ride beside the normal state as a quiet,
  // single-line annotation. A conversation that has not started says
  // neither: there is nothing yet to have a state.
  const idleCopyCovered = row.state === "idle" && !!waitingFor.text && ["unknown", "ready", "holding"].includes(work.state)
  const workSaid = notStarted ? "" : work.state === "waiting_session" || idleCopyCovered
    ? L.owedBadgeHTML(row) : L.workStateHTML(row, tasks, sessions)

  const waitShape = [
    ...waitingOn.map((wait) => [wait.id || "wait", wait.ownerLabel || wait.ownerSessionId || "", wait.releaseCondition || ""].join(":")),
    ...waitedOnBy.map((wait) =>
      ["owed", wait.id || "wait", wait.waiterLabel || wait.waiterSessionId || "", wait.releaseCondition || ""].join(":"),
    ),
    ...(row.waiting_for ?? []).map((target) => ["for", target.task_id, target.kind, target.phase || "", target.label].join(":")),
    ...(row.waiting_for_omitted ? ["for+" + String(row.waiting_for_omitted)] : []),
    ...(work.state === "waiting_session" && row.work_provenance === "self"
      ? [["declared", row.work_note || "", row.work_moved_by || "", String(row.work_person_needed)].join(":")]
      : []),
  ].join("+")
  const kind = row.state
  const shape =
    kind +
    "-" +
    row.state +
    "+ws" +
    work.state +
    (n ? "+sh" + n : "") +
    (waitShape ? "+cw" + waitShape : "") +
    (row.heavy_work ? "+heavy" + row.heavy_work.task_id + ":" + row.heavy_work.reason : "") +
    (row.source ? "+src" + row.source.freshness + ":" + row.source.observed_at : "")
    + (attentionSaid ? "+attention" + attention : "")
    + (row.execution_mode ? "+exec" + row.execution_mode : "")
    + (work.state === "working" ? "+line" + (row.line || "") : "")

  let html: string
  if (work.state === "waiting_you") {
    const waitingCopy = providerBlockWord(row.provider_block) || T.sessionWaiting
    html = `<span class="wants">${L.glyphHTML("🙋", waitingCopy)}</span>` + callbackSaid + attentionSaid + peerSaid + workSaid + retainedSaid + shellsSaid
  } else if (work.state === "working") {
    const line = row.line
      ? `<span class="line session-live-line" title="${L.escapeHTML(row.line)}">${L.escapeHTML(row.line)}</span>`
      : ""
    html = '<canvas class="spin"></canvas>' + line + callbackSaid + attentionSaid + peerSaid + workSaid + retainedSaid + shellsSaid
  } else if (notStarted) {
    const word = executionModeShortLabel(row.execution_mode) || (/^(tty|pts\/)/.test(row.id) ? nextWord("processOnlyShort") : nextWord("sessionNotStartedShort"))
    html = `<span class="unread">${L.escapeHTML(word)}</span>` + callbackSaid + attentionSaid + peerSaid + workSaid + shellsSaid
  } else if (work.state === "unknown" && row.state === "unknown") {
    // The label already says the state could not be read; the work copy
    // beside it would say so again. A non-interactive CLI carries its own mode badge.
    const unknownCopy = row.execution_mode ? "" : `<span class="unread">${L.escapeHTML(nextWord("sessionStateUnrecognizedList"))}</span>`
    html = unknownCopy + callbackSaid + attentionSaid + peerSaid + retainedSaid + shellsSaid
  } else {
    html = callbackSaid + attentionSaid + peerSaid + workSaid + retainedSaid + shellsSaid
  }
  return { html: html + pausedSaid, shape }
}

/**
 * The spinner is drawn here, once, when its markup is written — not left to
 * the clock, which does not run while the page is hidden (see
 * `L.paintSpinner`). A layout effect, so the canvas has its size before the
 * row is painted. React rewrites the markup only when the string changes, and
 * only then is there a new, undrawn canvas.
 */
/**
 * The row's third line: the role this session was launched as, when there is
 * one, and then `stateLine`'s words. The role is written into the same markup
 * as the words so that it swipes with them and adds no line of its own.
 */
function ReportCloseReason({ close }: { close: SessionRow["report_close"] }) {
  if (close?.decision !== "keep") return null
  const reason = close.unstated ? catalogWord("session", "reportCloseNotStated") : close.reason
  return <p className="session-report-close">{catalogFormat("session", "reportCloseKeep", [reason ?? ""])}</p>
}

function StateLine({ row, role, tasks, sessions, suffix = "", runningAgents = listRunningAgents(row), machine = null }: { row: SessionRow; role: ReturnType<typeof rowPersonaLine>;
  tasks?: readonly TaskRow[] | null; sessions?: readonly SessionRow[] | null;
  suffix?: string; runningAgents?: number | null; machine?: string | null }) {
  const ref = useRef<HTMLDivElement>(null)
  const { html, shape } = stateLine(row, tasks, sessions)
  // A Skill the role reports, beside its bot (SkillUse.tsx); one shared feed per machine for every row,
  // an all-machines row reading its own machine's.
  const skill = useRowSkills(role ? row : { persona: undefined, sessionId: undefined }, machine)
  const agentWord = runningAgentsWord(runningAgents)
  const remoteControl = row.backend === "claude_remote" ? '<span class="session-activity">' + L.escapeHTML(nextWord("claudeRemoteShort")) + '</span>' : ""
  const execModeWord = executionModeShortLabel(row.execution_mode)
  const execModeTag = execModeWord && !(conversationNotStarted(row) && row.state !== "working")
    ? '<span class="session-activity">' + L.escapeHTML(execModeWord) + '</span>' : ""
  const statusHTML = html + execModeTag + remoteControl + (agentWord ? '<span class="session-agent-count">' + L.escapeHTML(agentWord) + '</span>' : "") + (suffix ? '<span class="session-activity">' + L.escapeHTML(suffix) + "</span>" : "")
  const roleHTML = role
    ? '<span class="persona-state" title="' + L.escapeHTML(role.title) + '">' +
      '<canvas class="persona-state-bot" width="0" height="0" aria-hidden="true"></canvas>' +
      '<span class="persona-state-name">' + L.escapeHTML(role.name) + "</span></span>" + skill.html
    : ""
  useLayoutEffect(() => {
    L.paintSpinner(ref.current?.querySelector<HTMLCanvasElement>("canvas.spin") ?? null)
    if (role) L.paintIcon(ref.current?.querySelector<HTMLCanvasElement>("canvas.persona-state-bot") ?? null, role.persona.icon, 2)
    paintRowSkills(ref.current, skill.icons)
  }, [statusHTML, role?.persona, skill.html])
  // A daemon that sends `working_since` sends the line again only when more
  // than its clock moved, so the clock is drawn here (working-clock.ts). The
  // markup stays as sent and only the line's text moves; without the field the
  // line is drawn exactly as it arrives.
  const since = row.working_since
  useLayoutEffect(() => {
    const live = ref.current?.querySelector<HTMLElement>(".session-live-line")
    if (!live || !row.line || !since) return
    return runWorkingClock(live, row.line, since)
  }, [statusHTML, row.line, since])
  return <div className="state" ref={ref} data-shape={shape} dangerouslySetInnerHTML={{ __html: roleHTML + statusHTML }} />
}

/**
 * Where this row sits in somebody's work, as `fillRow` draws it: a session
 * started for another one, or one that did the starting, or a Feature Root.
 * The chip is a claim about this session, true whether or not its root is on
 * screen; the indent is a claim about the row above, so it is drawn only when
 * that row is there.
 */
type TaskChip = {
  kind: "root" | "child"
  /** Live children of a Root; a child shows the glyph alone. */
  count?: number
  /** The whole claim in words, for the hover title and assistive technology. */
  label: string
  title: string
  live: boolean
  failed?: boolean
}

function taskPlace(
  row: SessionRow,
  depth: number,
  tasks?: readonly TaskRow[] | null,
  sessions?: readonly SessionRow[] | null,
): {
  depth: number
  chip: TaskChip | null
  lingerCloseAt?: number
} {
  const T = L.strings
  const featureRoot = L.featureRootChip(row, tasks, sessions)
  const task = L.taskOfChild(row.id, tasks)
  const kid = task && L.taskShaping(task, sessions) ? task : null
  const roots = L.tasksOfRoot(row.id, tasks, sessions)
  const titles = () => T.webTaskTasks + ": " + roots.map((t) => t.title || t.id).join(" · ")
  if (kid) {
    return {
      depth,
      lingerCloseAt: kid.lingerCloseAt,
      chip: {
        kind: "child",
        label: T.webTaskChild + " · " + L.taskWord(kid),
        title: [T.webTaskChild + " · " + L.taskWord(kid), kid.title || "", roots.length ? titles() : ""].filter(Boolean).join("\n"),
        live: L.taskLive(kid),
        failed: !L.taskLive(kid) && kid.state !== "success",
      },
    }
  }
  const root = (count: number, title: string, live: boolean): TaskChip =>
    ({ kind: "root", count, label: T.webTaskRoot + " · " + count, title: T.webTaskRoot + " · " + count + "\n" + title, live })
  if (featureRoot) return { depth, chip: root(featureRoot.childCount, featureRoot.title + (catalogWord("literal", "788337506c75")), featureRoot.live) }
  if (row.epic_parent && depth) return { depth, chip: root(roots.length, catalogWord("literal", "f1eb32348be4"), roots.some(L.taskLive)) }
  if (roots.length) return { depth: 0, chip: root(roots.length, titles(), roots.some(L.taskLive)) }
  return { depth: 0, chip: null }
}

function runningAgentsWord(count: number | null | undefined): string {
  if (count === null) return nextWord("bgAgentUnknown")
  return count ? nextWord(count === 1 ? "bgAgentRunningOne" : "bgAgentRunningMany", { n: count }) : ""
}

function RunningAgents({ count }: { count: number | null | undefined }) {
  const word = runningAgentsWord(count)
  return word ? <span className="session-agent-count">{word}</span> : null
}

/** A known movement as a relative sentence; an unknown reading owns no cell. */
export function sessionActivityWord(
  row: Pick<SessionRow, "activity">,
  now = Date.now(),
  locale = typeof document === "undefined" ? undefined : document.documentElement.lang || undefined,
): string {
  const relative = sessionActivityRelative(row, now, locale)
  return relative ? nextWord("sessionLastActivity", { time: relative }) : ""
}

/** The relative time of a known movement alone, or "" for an unknown reading. */
export function sessionActivityRelative(
  row: Pick<SessionRow, "activity">,
  now = Date.now(),
  locale = typeof document === "undefined" ? undefined : document.documentElement.lang || undefined,
): string {
  const activity = row.activity
  if (!activity?.known || typeof activity.at !== "number") return ""
  return lastActivityRelative(activity.at, now, locale)
}

/**
 * One row. The highlight and the open session are two things: arrows move
 * `.selected` without opening anything, and a session can stay open while the
 * highlight is elsewhere. A press opens.
 */
export function Row({
  row,
  tasks,
  sessions,
  depth,
  branchThrough,
  ancestorThrough,
  selected,
  open,
  swiped,
  onOpen,
  boardLead = false, boardAvatar,
}: {
  row: SessionRow
  tasks?: readonly TaskRow[] | null
  sessions?: readonly SessionRow[] | null
  boardLead?: boolean
  boardAvatar?: SessionRow["icon"] | null
  depth: number
  branchThrough: boolean
  ancestorThrough: boolean
  selected: boolean
  open: boolean
  /** This row's action is uncovered (`swipe.ts`). A phone thing; nothing else sets it. */
  swiped: boolean
  onOpen: (id: string) => void
}) {
  const coordinator = L.coordinatorRowModel(row)
  const bound = sessionCoordinatorBound(row)
  const place = taskPlace(row, depth, tasks, sessions)
  const waiting = (row.coordination?.waitingOn ?? []).length
  const owed = (row.coordination?.waitedOnBy ?? []).length
  // `fillRow` turns the two classes on and off on the node it already has, so
  // they stand in the order they were last turned on: a row that was open and
  // selected, lost the highlight and got it back reads `row open selected`.
  // React writes `row` once and leaves the attribute to this.
  const ref = useRef<HTMLLIElement>(null)
  useLayoutEffect(() => {
    const node = ref.current
    if (!node) return
    node.classList.toggle("selected", selected)
    node.classList.toggle("open", open)
  }, [selected, open])
  // The swipe's resting position. While a finger is on the row the gesture
  // writes these itself, frame by frame (`Sessions.tsx`, `paint`) — React is
  // told once, when the row settles, which is why a drag does not re-render
  // thirteen rows sixty times a second.
  useLayoutEffect(() => {
    const node = ref.current
    if (!node) return
    paintSwipe(node, swiped ? "open" : "", swiped ? actionWidthOf(node) : 0)
  }, [swiped, row.sessionId])
  const reveal = swipeReveal(row)
  const name = detailSessionName(row)
  // 封存 only where there is a conversation to bring back (`swipe.ts`).
  const actions = richSessionSwipeActions(row)
  const canArchive = archivable(row.sessionId)
  // A gesture that moved the row, or a press on its uncovered body, must not
  // open the Session (`swipe.ts`, `tookRowPress`).
  const onPress = () => {
    if (swipes.tookRowPress(row.id)) return
    onOpen(row.id)
  }
  const icon = sessionMark(row)
  // The role this session was launched as (docs/personas.md), when the
  // machine's catalog names it: its bot and full name at the head of the third
  // line, with name and summary as its title. An id the catalog does not have
  // draws nothing.
  const role = rowPersonaLine(usePersonas(), row.persona)
  return (
    <SessionRowLayout
      ref={ref}
      role="option"
      tabIndex={-1}
      data-id={row.id}
      data-selection-key={L.selectionKey(row)}
      data-board-lead={boardLead || undefined}
      data-state={row.state}
      data-attention={row.attention_count && row.attention_count > 0 ? "open" : undefined}
      data-coordination={waiting ? "waiting" : owed ? "owed" : undefined}
      aria-selected={selected ? "true" : "false"}
      aria-disabled="false"
      data-coordinator={bound ? "1" : undefined}
      data-machine-pending={row.machine_scope && !bound ? "1" : undefined}
      data-depth={place.chip && place.depth ? String(place.depth) : undefined}
      data-tree-through={branchThrough ? "1" : undefined}
      data-epic-parent={row.epic_parent && depth ? row.epic_parent.epic_id : undefined}
      data-swipe-width={actionWidth(row.sessionId)}
      onClick={onPress}
    >
      <span className="kid" hidden={!place.depth} aria-hidden="true" />
      {ancestorThrough ? <span className="tree-ancestor" aria-hidden="true" /> : null}
      {row.epic_parent && depth ? <span className="sr-only">{catalogWord("inline", "9ba541d50c44")}</span> : null}
      <RowIdentity title={listRowTitle(name, row.bot_dispatch)} icon={icon} assistant={row.assistant} crown={!!row.machine_scope || bound} bound={bound} boardLead={boardLead} boardAvatar={boardAvatar} />
      <div className="meta">
        <span className="tty">{row.backend === "claude_remote" ? "" : row.tty || row.backend || ""}</span>
        <RowActivity at={row.activity?.known ? row.activity.at : undefined} />
        {bound && (
          <span className="coordinator-chip" title={coordinator?.label ?? "Clawdfather"} aria-hidden="true">
            Clawdfather
          </span>
        )}
        {/* The original clears the title to "" rather than removing it, so the
            attribute is there, empty, on a row with no task. */}
        <span
          className="task-chip"
          hidden={!place.chip}
          data-live={place.chip ? (place.chip.live ? "1" : "0") : undefined}
          data-kind={place.chip?.kind}
          data-failed={place.chip?.failed ? "1" : undefined}
          title={place.chip ? place.chip.title : ""}
        >
          {place.chip ? <>
            <TaskGlyph kind={place.chip.kind} />
            {place.chip.kind === "root" ? <span className="task-count" aria-hidden="true">{place.chip.count}</span> : null}
            <span className="sr-only">{place.chip.label}</span>
          </> : null}
        </span>
      </div>
      <StateLine row={row} role={role} tasks={tasks} sessions={sessions} />
      <ReportCloseReason close={row.report_close} />
      {place.lingerCloseAt && <ChildCloseNotice at={place.lingerCloseAt} botWork={!!row.bot_dispatch} />}
      {row.machine_scope && !bound ? (
        <p className="machine-registration" role="status">{nextWord("machineSessionPendingRow")}</p>
      ) : null}
      {/* The phone's swipe control, in `buildRow`'s markup and uncovered by
          `swipe.ts`. It never closes anything: it opens the confirmation every
          other close in this console goes through, which is where the reasons
          are and where the second press is. Hidden until a gesture uncovers it,
          as the original starts it — on a desk nothing ever does. */}
      {/* 封存 beside 關閉 (docs/session-archive.md): the same rule — the press
          opens a confirmation that names the row, never the archive itself.
          Not drawn for a row with no conversation id, which the daemon would
          refuse. */}
      {canArchive ? <SwipeAction kind="archive" title={name} hidden={!swiped}
        disabled={!actions.archive}
        onClick={(button) => requestConfirm({ kind: "archive", id: row.id, opener: button, subject: name, focus: "cancel" })} /> : null}
      <SwipeAction kind="close" title={name} hidden={!swiped} word={reveal.word} closeability={reveal.state}
        disabled={!actions.close}
        onClick={(button) => requestConfirm({ kind: "end", id: row.id, opener: button, subject: name, focus: "cancel" })} />
    </SessionRowLayout>
  )
}

/**
 * The action the uncovered control offers, with the row's closeability kept
 * only as state for diagnostics and tests.
 *
 * The list does not draw closeability. The control says only what pressing
 * it does: open the named close
 * confirmation. That confirmation is where the complete reasons and the
 * second press live. `swipe.ts` holds the rule without importing the UI, so
 * `node --test` can guard it.
 */
function swipeReveal(row: SessionRow): Reveal {
  return revealFor(L.closeabilityOf(row), { end: nextWord("swipeCloseAction") })
}

/**
 * Where a row's contents and its action are, right now.
 *
 * Both are custom properties the copied stylesheet reads
 * (`legacy/responsive.css`): the contents move left by `--swipe-x`, and the
 * button comes in from the edge by `--swipe-button-x`, so what leaves and what
 * arrives are one movement. Written on the element rather than rendered,
 * because a gesture is sixty frames and a render is the whole list.
 */
export function paintSwipe(node: HTMLElement, state: "" | "dragging" | "open", offset: number): void {
  if (state) node.dataset.swipe = state
  else delete node.dataset.swipe
  node.style.setProperty("--swipe-x", -offset + "px")
  node.style.setProperty("--swipe-button-x", Math.max(0, actionWidthOf(node) - offset) + "px")
  for (const action of node.querySelectorAll<HTMLElement>(".swipe-end, .swipe-archive")) action.hidden = !state
}

/** A row's action width as the row wrote it (`data-swipe-width`), else the close's alone. */
export function actionWidthOf(node: HTMLElement): number {
  const width = Number(node.dataset.swipeWidth)
  return Number.isFinite(width) && width > 0 ? width : ACTION_WIDTH
}

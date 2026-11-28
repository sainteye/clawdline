import { SessionBoardRows, sessionBoardActor, type SessionBoardSource } from "./session/SessionBoards.js"
import { SessionStateEmpty } from "./session/SessionStateEmpty.js"
import { matchesLocalStateFilter, type SessionStateFilter } from "./session/state-filter.js"
import { stateFilterLabel } from "./session/SessionStateFilter.js"
import { catalogWord } from "./catalog.js"
import { useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode, type RefObject } from "react"
import type { BearingsSource, RestorableSession, ScanSource, SessionRow, TaskList, TaskRow } from "@clawdline/contract"
import { client } from "./client.js"
import { detailSessionName } from "./brand-mark.js"
import * as L from "./legacy/bridge.js"
import { Row } from "./session/List.js"
import { ChildTaskHistory } from "./session/ChildTaskHistory.js"
import { visualBranches, visualDepths, visualParents } from "./session/order.js"
import { Detail } from "./session/Detail.js"
import { indexMessageSenders } from "./session/message-source.js"
import type { FleetDetailProblem, SessionDestination } from "./cloud/all-machine-sessions.js"
import { Start, StartSheet, StartingRow } from "./session/Start.js"
import { placePresence, seedSessionsStarted, sessionsStarted, useFirstRun } from "./session/first-run.js"
import { FirstTour } from "./session/FirstTour.js"
import type { StartAnswer, StartPlaceRow } from "./legacy/start-bridge.js"
import { SessionToolbar } from "./session/SessionToolbar.js"
import { Command, CommandSheet } from "./session/Command.js"
import { Starting } from "./session/Starting.js"
import { StartProgressDialog } from "./session/StartProgress.js"
import { UpdateBanner } from "./machine/UpdateBanner.js"
import { SkillBanner } from "./machine/SkillBanner.js"
import { RestoreCard, RestoreHero, RestoreSheet, useRestoreOffer } from "./session/Restore.js"
import { offerShape } from "./session/restore-offer.js"
import "./session/empty-list.css"
import { taskReads } from "./session/task-read.js"
import { swipes } from "./session/swipe.js"
import { usePullToRefresh } from "./session/use-pull-to-refresh.js"
import { useSwipeToEnd } from "./session/use-swipe.js"
import { pushShape, startPush, subscribePush, togglePush } from "./push/push.js"
import { ScheduleSection } from "./pages/schedules.js"
import { nextWord } from "./next-strings.js"
import { batchReadingWords, inventoryRefreshInProgress, scanFailureWords } from "./session-reading.js"
import { openNewWorkItem } from "./pages/work/new-item.js"
import { sessionsPageHash, sessionsTerminalMode, sessionsTerminalRoute, type TerminalRoute } from "./page-route.js"
import { TerminalList } from "./session/TerminalList.js"
import { TerminalPane } from "./pages/terminal/TerminalPane.js"
import { TERMINAL_ROUTE, forgetNewTerminal, newTerminalProject } from "./pages/terminal/navigate.js"
import { offlinePlacement, type MachineOffline } from "./session/machine-offline.js"
import { machineSeenWord } from "./cloud/machine-seen.js"

/**
 * The session list page: the list, and the conversation beside it.
 *
 * The parts live in ./session/ so they can be worked on without three people
 * editing one file. The markup in each is the original's — same elements, same
 * class names — because the stylesheet beside them is the original's, copied.
 */
export function SessionsPage({
  rows,
  statusFilter = "all", onStatusFilter,
  loaded,
  arrived,
  live,
  machineOffline,
  emptyAuthoritative,
  scanIncomplete = false,
  readingSource,
  scanNotes,
  scanSources,
  shown: onScreen,
  view,
  paneOpen,
  filter,
  onFilter,
  selected,
  openId,
  onOpen,
  onOpenFleetSession,
  onBack,
  onDid,
  onStarted,
  streamTasks = null,
  fleetList,
  fleetDetailKey,
  fleetCoordinatorBound = false,
  fleetDetailPending = false,
  fleetDetailProblem,
  readerMachine,
  viewPane,
  viewReturn,
  sessionBoardSource,
}: {
  rows: SessionRow[]
  statusFilter?: SessionStateFilter
  onStatusFilter?: (value: SessionStateFilter) => void
  /** The first reading has been answered, with a list or with a failure. */
  loaded: boolean
  /** A list has arrived: the original's `S.arrived`. */
  arrived: boolean
  /** The stream is up: the original's `S.conn === "live"`. */
  live: boolean
  /** The machine underneath has stopped reporting; `live` above is only this browser's line. */
  machineOffline?: MachineOffline | null
  emptyAuthoritative: boolean
  /** The latest reading missed part of the machine, so an empty filtered list is not a fact. */
  scanIncomplete?: boolean
  /** The whole batch's freshness; rows carry the source they came from. */
  readingSource?: BearingsSource
  /** Why a terminal source did not finish, plus its named unread regions. */
  scanNotes?: string[]
  scanSources?: ScanSource[]
  /** This is the page on screen. Another page hides it; nothing takes it down. */
  shown: boolean
  /** The phone's one screen at a time: `main#app[data-view]`. */
  view: "list" | "detail"
  /** The desk's second column, on or off (⌘J): `main#app[data-pane]`. */
  paneOpen: boolean
  filter: string
  onFilter: (q: string) => void
  /** The highlight in the list (`li.selected`). */
  selected: string | null
  /** The session in the detail pane (`li.open`). */
  openId: string | null
  onOpen: (id: string) => void
  onOpenFleetSession?: (destination: SessionDestination) => void
  onBack: () => void
  onDid: () => void
  onStarted?: (answer: StartAnswer, place: StartPlaceRow | null, finish: () => boolean) => boolean
  /**
   * The task list the live stream carries (`FleetState.tasks` while
   * `tasksLive`), or null when the stream is not carrying one; then the list is
   * read here on its own lane.
   */
  streamTasks?: TaskList | null
  /** The same page frame and detail, with only the list supplied by the Cloud fleet adapter. */
  fleetList?: ReactNode
  fleetDetailKey?: string
  fleetCoordinatorBound?: boolean
  fleetDetailPending?: boolean
  readerMachine?: string | null
  sessionBoardSource?: SessionBoardSource
  fleetDetailProblem?: FleetDetailProblem | null
  /** A desktop's pinned view for the Session pane, hidden while a Session is open; null keeps the home screen. */
  viewPane?: (hidden: boolean) => ReactNode
  /** The open Session's way back to the pinned view. */
  viewReturn?: string
}) {
  // The task list the chips, the indent and the detail header read: the
  // stream's own while it carries one, fetched here while it does not.
  const tasks = useTasks(arrived, rows, streamTasks)
  const [terminalMode, setTerminalMode] = useState(() => sessionsTerminalMode(location.hash))
  // The terminal in the second column while the list shows terminals: named
  // by the address, or (hosted) a new one being opened in a project, which is
  // never in the address (pages/terminal/navigate.ts).
  const [terminalOpen, setTerminalOpen] = useState<TerminalRoute>(() => sessionsTerminalRoute(location.hash))
  const [creating, setCreating] = useState(newTerminalProject)
  useEffect(() => {
    const onRoute = () => {
      setTerminalMode(sessionsTerminalMode(location.hash))
      setTerminalOpen((was) => {
        const now = sessionsTerminalRoute(location.hash)
        return now.project === was.project && now.terminal === was.terminal ? was : now
      })
      setCreating(newTerminalProject())
    }
    const onPop = () => { forgetNewTerminal(); onRoute() }
    window.addEventListener("hashchange", onRoute)
    window.addEventListener("popstate", onPop)
    document.addEventListener(TERMINAL_ROUTE, onRoute)
    return () => {
      window.removeEventListener("hashchange", onRoute)
      window.removeEventListener("popstate", onPop)
      document.removeEventListener(TERMINAL_ROUTE, onRoute)
    }
  }, [])
  const chooseTerminalMode = (next: boolean) => {
    forgetNewTerminal()
    location.hash = sessionsPageHash(next)
    setTerminalMode(next)
  }
  const terminalPane: TerminalRoute | null = !terminalMode ? null
    : terminalOpen.terminal ? terminalOpen
      : creating ? { project: creating, terminal: "" } : null

  // The copied modules read a module-level object, so it is filled before
  // anything is drawn from them, and the list's own order and filter are used.
  L.publish(rows, openId, filter, selected, tasks)
  // A session started from this page sits at the top while it arrives, and
  // the place it is arriving for stands there until it does (`Start.arrange`,
  // `Start.placeholder`). Both change with the wait, which is not a prop.
  useSyncExternalStore(Start.subscribe, Start.version)
  const shown = Start.arrange(L.orderedRows().filter((row) => matchesLocalStateFilter(row, statusFilter)))
  const arriving = Start.placeholder()
  // From the whole fleet, as `byId` looks it up: a filter that hides the open
  // row does not close it.
  const open = rows.find((r) => r.id === openId) ?? null
  const detailRows = open ? rows : null
  const messageSenders = useMemo(() => indexMessageSenders(detailRows ?? []), [detailRows])
  const openMessageSender = (sender: SessionRow) => {
    if (!fleetList) { onOpen(sender.id); return }
    if (readerMachine && sender.execution_generation) {
      onOpenFleetSession?.({ machineID: readerMachine, sessionID: sender.id, executionGeneration: sender.execution_generation })
    }
  }
  const T = L.strings
  const sourceFailure = scanFailureWords(scanNotes, scanSources)
  const briefRefresh = inventoryRefreshInProgress(scanNotes) &&
    readingSource?.freshness === "unverified" && Date.now() / 1000 - readingSource.observed_at < 30

  // `thawOrder` redraws the list through the session UI seam once the order it
  // held is let go, and this page is that list.
  const [, redraw] = useState(0)
  useEffect(() => {
    L.bindSessionUI({ renderList: () => redraw((n) => n + 1) })
  }, [])

  // The start sheet opens a row the way the list does.
  const openIdRef = useRef(openId)
  openIdRef.current = openId
  const onOpenRef = useRef(onOpen)
  onOpenRef.current = onOpen
  const onDidRef = useRef(onDid)
  onDidRef.current = onDid
  const onStartedRef = useRef(onStarted)
  onStartedRef.current = onStarted
  useEffect(() => {
    Start.host({
      open: (id) => onOpenRef.current(id),
      openId: () => openIdRef.current,
      refresh: () => onDidRef.current(),
      openStarted: (answer, place, finish) => onStartedRef.current?.(answer, place, finish) ?? false,
    })
    Command.host({
      open: (id) => onOpenRef.current(id),
      refresh: () => onDidRef.current(),
    })
  }, [])
  // Every list that arrives, until the one with the started session in it
  // (`Start.check`, which `renderList` calls in the original).
  useEffect(() => {
    Start.check()
  }, [rows])

  // `Waits.list` and `listUnknown()` (`view/waits.js`). Nothing is drawn for
  // the first 150ms; after that a skeleton stands in for the rows, and once up
  // it stays 320ms. The first answer settles it — a failure is an answer too,
  // and the stream opens only after one — and until then neither the list nor
  // the detail head has anything true to say.
  const wait = useWait(loaded)
  const skeleton = wait === "shown"
  const listUnknown = !arrived && wait !== "over"
  const drawn = skeleton ? [] : shown
  const offlineAt = offlinePlacement(machineOffline ?? null, drawn.length)
  const offlineSeen = machineOffline ? machineSeenWord(machineOffline.seenAt) : ""
  const readingSaid = offlineAt === "line" ? nextWord("sessionsMachineOfflineLine", {
    machine: machineOffline?.machine ?? "", seen: offlineSeen })
    : sourceFailure ?? (briefRefresh ? null : batchReadingWords(readingSource))
  const depths = visualDepths(drawn, tasks ?? [], L.taskShaping)
  const parents = visualParents(drawn, tasks ?? [], L.taskShaping)
  const branches = visualBranches(drawn, depths)

  // Every spinner in the list, handed to the one clock that drives them all.
  // Re-registered after each render because the rows are rebuilt: a canvas that
  // has left the document must leave the list with it.
  const listRef = useRef<HTMLUListElement>(null)
  useEffect(() => {
    if (!fleetList) L.registerSpinners([...(listRef.current?.querySelectorAll<HTMLCanvasElement>("canvas.spin") ?? [])])
  })
  useListReorderAnimation(listRef)

  // The empty state, `renderList`'s tail. Four cases told apart: nothing
  // matches what was typed, there are genuinely no sessions, nothing has
  // arrived because there is no line, and — the fourth — a line that is up
  // over a list that has not been stated.
  //
  // **The last two are not the same thing and no longer say the same words.**
  // "Waiting for the app" is true of a page with nothing to talk to. It was
  // also what a page saw with its stream up, its machine in the list and its
  // schedules on screen, waiting on one envelope that machine had no reason to
  // re-send (`internal/transport/cloud/publish.go`'s unchanged-row skip): the
  // sentence sent the person to look at an app that was running and connected.
  // A different fact gets a different sentence, and this one names what is
  // actually missing.
  //
  // The original's fifth, a browser that was refused, has no counterpart on
  // this daemon. What the element holds is only rewritten when it is shown, as
  // there, so a skeleton that has been taken down is still inside it, hidden.
  // An offline machine's empty page is the offline sentence even while the list
  // would otherwise still be "arriving": nothing is on its way from a machine that is off.
  const empty = offlineAt === "empty" || (!skeleton && drawn.length === 0 && !arriving && !listUnknown)
  const homeEmpty = empty && rows.length === 0 && !filter && statusFilter === "all"
  useFirstRun()
  const presence = placePresence()
  // The first complete list decides where this browser's start count begins
  // (./session/first-run.ts): Sessions already here mean an existing user.
  const listSettled = live && !skeleton && (rows.length > 0 || emptyAuthoritative)
  useEffect(() => { if (listSettled) seedSessionsStarted(rows.length > 0) }, [listSettled, rows.length > 0])
  useEffect(() => { if (homeEmpty && live) Start.checkPlaces() }, [homeEmpty, live])
  const said = useRef<"skel" | [string, string] | null>(null)
  if (offlineAt === "empty") said.current = [nextWord("sessionsMachineOfflineTitle"),
    nextWord("sessionsMachineOfflineHint", { machine: machineOffline?.machine ?? "", seen: offlineSeen })]
  else if (skeleton) said.current = "skel"
  else if (empty && statusFilter !== "all") {
    said.current = [nextWord("sessionStateFilterEmpty", { state: stateFilterLabel(statusFilter) }),
      nextWord("sessionStateFilterEmptyHint")]
  }
  else if (empty) {
    said.current = rows.length
      ? [L.fillString(T.webEmptyFilterTitle, { q: filter }), T.webEmptyFilterHint]
      : !live
        ? [T.webEmptyWaitTitle, T.webEmptyWaitHint]
        : emptyAuthoritative
          ? presence === "none"
            ? [nextWord("firstRunListNoProjectTitle"), nextWord("firstRunListNoProjectHint")]
            : [T.noSession, presence === "some" ? nextWord("firstRunListFirstHint") : nextWord("firstSessionEmptyHint")]
          : sourceFailure
            ? [nextWord("sessionsListIncompleteTitle"), sourceFailure]
            : [nextWord("sessionsListWaitTitle"), nextWord("sessionsListWaitHint")]
  }
  const emptyClass = skeleton && offlineAt !== "empty" ? "skel" : "empty" + (homeEmpty ? " home-hero-list" : "")

  // The sessions a reboot took away (docs/session-restore.md). Offered in the
  // home hero's place when the list is empty, and as a card above the rows
  // when the person has already opened something; nothing new is drawn when
  // there is nothing to offer, so the empty words above stay what they were.
  const restore = useRestoreOffer(live)
  const [restoring, setRestoring] = useState<RestorableSession[] | null>(null)
  const offerAt = offerShape(restore.offer, skeleton || listUnknown ? "loading" : homeEmpty ? "home" : "rows")
  const openRestore = () => setRestoring(restore.offer ? [...restore.offer.sessions] : null)

  const scrollRef = useRef<HTMLDivElement>(null)
  const ptrRef = useRef<HTMLDivElement>(null)
  // The swipe binds first, so that by the time pull-to-refresh reads a move
  // the axis has been decided and it knows whether the gesture is its own.
  const swipedId = useSwipeToEnd(scrollRef, swipes)
  const ptrWord = usePullToRefresh(scrollRef, ptrRef, onDid)
  // The terminal list has the same pull, in its own scroller, so reading it
  // again needs no button on the list.
  const terminalScrollRef = useRef<HTMLDivElement>(null)
  const terminalPtrRef = useRef<HTMLDivElement>(null)
  const terminalReload = useRef<(() => Promise<void>) | null>(null)
  const terminalPtrWord = usePullToRefresh(terminalScrollRef, terminalPtrRef, () => terminalReload.current?.())
  useOrderHold(scrollRef, !fleetList)
  // A row that has gone takes its uncovered action with it, rather than
  // leaving a close button standing over whatever row took its place.
  useEffect(() => {
    if (swipedId && !drawn.some((r) => r.id === swipedId)) swipes.closeOpen()
  }, [drawn, swipedId])

  // The pinned view takes the home screen's place, never an open Session's.
  const detailBusy = !!open || !!fleetDetailPending
  const pinnedPane = !terminalMode && paneOpen && viewPane ? viewPane(detailBusy) : null
  return (
    <>
      {/* Before the page, as in `index.html`: the band is news about the Mac,
          and stays in view on whatever page is showing. */}
      <Starting />
      <main
        className="app"
        id="app"
        data-page-view="sessions"
        data-view={terminalMode ? (terminalPane ? "detail" : "list") : view}
        data-pane={terminalMode || paneOpen ? "on" : "off"}
        data-mode={terminalMode ? "terminal" : undefined}
        data-view-pane={pinnedPane && !detailBusy ? "on" : undefined}
        hidden={!onScreen}
      >
        <section className="pane pane-list">
          {/* One line: a newer release for this machine and the press that
              installs it, or the dev build running here and the ways on from
              it (machine/UpdateBanner.tsx). */}
          {fleetList ?? <><UpdateBanner />
          <SkillBanner />
          <SessionToolbar onFilter={onFilter} terminalMode={terminalMode}
            firstRun={listSettled && rows.length === 0 && sessionsStarted() === 0}
            onSessions={() => chooseTerminalMode(false)} onTerminals={() => chooseTerminalMode(true)}
            onVoice={() => Command.openAndListen()} onWork={() => openNewWorkItem()}
            onStart={() => terminalMode ? Start.openTerminal() : Start.open()} />
          <div className="session-reading" role="status" hidden={terminalMode || !readingSaid}>
            {readingSaid}
          </div>
          <div className="scroller list-scroll" id="list-scroll" ref={scrollRef} hidden={terminalMode}>
            <div className="ptr" id="ptr" ref={ptrRef}>
              <span id="ptr-label">{ptrWord === "release" ? T.webPullRelease : ptrWord === "busy" ? T.webPullBusy : T.webPull}</span>
            </div>
            {offerAt === "compact" && restore.offer && <RestoreCard offer={restore.offer} onOpen={openRestore} onChanged={restore.refresh} />}
            <ul className="rows" id="rows" role="listbox" aria-label={T.webListLabel} tabIndex={0} ref={listRef}>
              {!skeleton && arriving && <StartingRow place={arriving} />}
              <SessionBoardRows source={sessionBoardSource}
                candidates={rows.flatMap(r => {
                  const actor = sessionBoardActor(r.assistant, r.sessionId, detailSessionName(r), r.persona, r.icon)
                  return actor ? [actor] : []
                })}
                rows={drawn.map(r => ({ id: r.id, parent: parents.get(r.id), dispatch: r.bot_dispatch,
                  actor: sessionBoardActor(r.assistant, r.sessionId, detailSessionName(r), r.persona, r.icon),
                  render: (board) => <Row boardLead={board?.lead} boardAvatar={board?.avatar}
                  key={L.selectionKey(r)}
                  row={r}
                  depth={board?.depth ?? depths.get(r.id) ?? 0}
                  branchThrough={board?.branchThrough ?? branches.through.has(r.id)}
                  ancestorThrough={board?.ancestorThrough ?? branches.ancestorThrough.has(r.id)}
                  selected={r.id === selected}
                  open={r.id === openId}
                  swiped={r.id === swipedId}
                  onOpen={onOpen}
                /> }))} />
            </ul>
            <ChildTaskHistory tasks={tasks ?? []} liveTerminals={new Set(rows.map(row => row.id))} filter={filter} />
            <div className={statusFilter !== "all" && !skeleton && offlineAt !== "empty" ? "session-state-empty-wrap" : emptyClass} id="list-empty" hidden={!skeleton && !empty}>
              {statusFilter !== "all" && !skeleton && offlineAt !== "empty" ? (
                <SessionStateEmpty filter={statusFilter} incomplete={scanIncomplete} onReset={() => onStatusFilter?.("all")} />
              ) : said.current === "skel" ? (
                <ListSkeleton />
              ) : offerAt === "hero" && restore.offer ? (
                <RestoreHero offer={restore.offer} onOpen={openRestore} onChanged={restore.refresh} />
              ) : said.current ? (
                <>
                  <b>{said.current[0]}</b>
                  <span className="empty-hint">{said.current[1]}</span>
                  {homeEmpty && emptyAuthoritative && live && (
                    presence === "none"
                      ? <button className="chip" type="button" onClick={() => void Start.addProject()}>
                          {nextWord("firstRunAddProject")}
                        </button>
                      : <button className="chip" type="button" onClick={() => Start.open()}>
                          {nextWord("firstSessionStart")}
                        </button>
                  )}
                </>
              ) : null}
            </div>
            <ScheduleSection arrived={arrived} onOpen={onOpen}
              firstRun={presence === "none" || (rows.length === 0 && (sessionsStarted() ?? 0) === 0)} />
          </div>
          <div className="scroller list-scroll" ref={terminalScrollRef} hidden={!terminalMode}>
            <div className="ptr" ref={terminalPtrRef}>
              <span>{terminalPtrWord === "release" ? T.webPullRelease : terminalPtrWord === "busy" ? T.webPullBusy : T.webPull}</span>
            </div>
            {terminalMode && <TerminalList shown={onScreen} filter={filter} openId={terminalPane?.terminal ?? ""} reloadRef={terminalReload} />}
          </div>
          <NotifyFooter /></>}
        </section>

        <Detail key={fleetDetailKey} row={fleetDetailPending ? null : open} active={onScreen && !terminalMode && (view === "detail" || paneOpen)} tasks={tasks} messageSenders={messageSenders}
          onOpenMessageSender={!fleetList || (readerMachine && onOpenFleetSession) ? openMessageSender : undefined}
          messageSenderNeedsGeneration={!!fleetList} onBack={onBack} onDid={onDid}
          scanSources={scanSources}
          readerMachine={readerMachine}
          projectedCoordinatorBound={fleetCoordinatorBound}
          onSent={streamTasks !== null ? undefined : onDid}
          listUnknown={listUnknown || fleetDetailPending} loadingDetail={fleetDetailPending} emptyProblem={fleetDetailProblem}
          sessionCount={listUnknown ? undefined : rows.length} viewReturn={pinnedPane ? viewReturn : undefined} />
        {pinnedPane}
        {/* In terminal mode the second column is the terminal's, as it is the
            open session's otherwise; the session detail stays mounted, hidden. */}
        {terminalMode && (terminalPane
          ? <TerminalPane route={terminalPane} create={!terminalPane.terminal} shown={onScreen} />
          : <section className="pane pane-detail terminal-pane-empty" aria-label={nextWord("terminalListMode")}>
            <p>{nextWord("terminalPaneEmpty")}</p>
          </section>)}
      </main>
      <StartSheet />
      <FirstTour sessionCount={listUnknown ? null : rows.length} shown={!!onScreen && !terminalMode} />
      <StartProgressDialog />
      <CommandSheet />
      {restoring && (
        <RestoreSheet sessions={restoring} onClose={() => setRestoring(null)} onChanged={restore.refresh} />
      )}
    </>
  )
}

/**
 * `Push.draw`'s footer half (`input/push.js`): whether this device is told when
 * a session waits.
 *
 * **Only the two states somebody can act on from here keep a place in the
 * flow.** Off is an offer and needs a button; on iOS in a tab there is no
 * button to have, and the one sentence that gets somebody to a working
 * notification is the whole feature until they have read it. Everything else —
 * already on, blocked, this browser cannot — is a fact rather than a thing to
 * do, and a fact does not get a permanent row of the screen.
 *
 * `settled` first: a footer that has not been decided yet is not in the flow,
 * whatever the placeholder state says. Appearing a few frames late is a layout
 * shift; appearing and then vanishing is a fault.
 */
function NotifyFooter() {
  const T = L.strings
  const push = useSyncExternalStore(subscribePush, pushShape)
  useEffect(startPush, [])
  const inFlow = push.settled && (push.state === "off" || push.state === "homescreen")
  return (
    <div className="notify" id="notify" hidden={!inFlow} data-state={push.state}>
      <button
        className="go"
        id="notify-go"
        type="button"
        hidden={push.state !== "off"}
        disabled={push.busy}
        onClick={togglePush}
      >
        <svg className="bell" viewBox="0 0 16 16" aria-hidden="true" focusable="false">
          <circle cx="8" cy="1.7" r="1" fill="currentColor"></circle>
          <path
            fill="currentColor"
            d="M8 2.2a3.9 3.9 0 0 1 3.9 3.9v2.6l1.05 1.75H3.05L4.1 8.7V6.1A3.9 3.9 0 0 1 8 2.2Z"
          ></path>
          <path fill="currentColor" d="M6.3 11.6h3.4a1.7 1.7 0 0 1-3.4 0Z"></path>
        </svg>
        <span id="notify-go-label">{push.busy ? T.webNotifyAsking : T.webNotifyGo}</span>
      </button>
      <span className="say" id="notify-say">
        {push.state === "homescreen" ? T.webNotifyHomeScreen : T.webNotifyOff}
      </span>
    </div>
  )
}

/**
 * `Waiting` (`view/waits.js`) for the one wait this page has: armed at once,
 * shown after `showAfter`, and once shown kept for `minShown` after it settles.
 */
function useWait(settled: boolean, showAfter = 150, minShown = 320): "armed" | "shown" | "over" {
  const [phase, setPhase] = useState<"armed" | "shown" | "over">(settled ? "over" : "armed")
  const shownAt = useRef(0)
  useEffect(() => {
    if (phase !== "armed" || settled) return
    const timer = setTimeout(() => {
      shownAt.current = Date.now()
      setPhase("shown")
    }, showAfter)
    return () => clearTimeout(timer)
  }, [phase, settled, showAfter])
  useEffect(() => {
    if (!settled || phase === "over") return
    const left = phase === "armed" ? 0 : minShown - (Date.now() - shownAt.current)
    if (left <= 0) {
      setPhase("over")
      return
    }
    const timer = setTimeout(() => setPhase("over"), left)
    return () => clearTimeout(timer)
  }, [phase, settled, minShown])
  return phase
}

/** `drawListSkeleton`: the rows about to arrive, at fixed widths so it never reshuffles. */
function ListSkeleton() {
  const widths = [
    [64, 41],
    [78, 52],
    [49, 37],
    [71, 45],
  ]
  return (
    <div role="status" aria-label={L.strings.webLoading}>
      {widths.map(([line, sub], i) => (
        <div className="skel-row" key={i}>
          <span className="bar mark"></span>
          <span className="bar line" style={{ width: `${line}%` }}></span>
          <span className="bar sub" style={{ width: `${sub}%` }}></span>
        </div>
      ))}
    </div>
  )
}

/**
 * The order is held still while the pointer is inside the list, and for a
 * moment after a finger leaves it (`input/keys.js`): a list that sorts itself
 * can move a row out from under a press.
 */
function useOrderHold(scrollRef: RefObject<HTMLDivElement | null>, enabled: boolean): void {
  useEffect(() => {
    if (!enabled) return
    const scroller = scrollRef.current
    if (!scroller) return
    const touchEnd = () => {
      // And not while a row's action is uncovered: the swipe is still on
      // screen, so the row under it must stay where the finger left it.
      setTimeout(() => {
        if (swipes.openId() === null) L.thawOrder()
      }, 1200)
    }
    scroller.addEventListener("mouseenter", L.freezeOrder)
    scroller.addEventListener("mouseleave", L.thawOrder)
    scroller.addEventListener("touchstart", L.freezeOrder, { passive: true })
    scroller.addEventListener("touchend", touchEnd, { passive: true })
    return () => {
      scroller.removeEventListener("mouseenter", L.freezeOrder)
      scroller.removeEventListener("mouseleave", L.thawOrder)
      scroller.removeEventListener("touchstart", L.freezeOrder)
      scroller.removeEventListener("touchend", touchEnd)
    }
  }, [scrollRef, enabled])
}

/**
 * The original list keeps each row node and uses FLIP when its sorted position
 * changes (`Resources/web/app/js/view/list.js`). React already keeps the keyed
 * nodes; this is the half the port lost: remember their layout positions after
 * each commit, then start the next order at those positions and let it travel
 * to the new ones.
 *
 * `offsetTop` is the untransformed layout answer. Reading a transformed client
 * rect here would feed a still-running animation back into the next render and
 * make a live-line update restart or shorten the movement. An unchanged order
 * records its current layout but leaves the animation alone.
 */
function useListReorderAnimation(listRef: RefObject<HTMLUListElement | null>): void {
  const previous = useRef<{ order: string[]; tops: Map<string, number> } | null>(null)
  const animations = useRef(new Map<string, Animation>())

  useLayoutEffect(() => {
    const list = listRef.current
    if (!list) return
    const nodes = [...list.querySelectorAll<HTMLElement>(":scope > li.row[data-selection-key]")]
    const order = nodes.map((node) => node.dataset.selectionKey ?? "")
    const tops = new Map(nodes.map((node) => [node.dataset.selectionKey ?? "", node.offsetTop]))
    const before = previous.current
    previous.current = { order, tops }

    const sameOrder =
      before?.order.length === order.length && before.order.every((key, index) => key === order[index])
    if (!before || sameOrder || window.matchMedia?.("(prefers-reduced-motion: reduce)").matches) return

    for (const node of nodes) {
      const key = node.dataset.selectionKey ?? ""
      const from = before.tops.get(key)
      if (from === undefined) continue
      const delta = from - node.offsetTop
      if (Math.abs(delta) < 1) continue

      animations.current.get(key)?.cancel()
      const animation = node.animate(
        [{ transform: `translateY(${delta}px)` }, { transform: "none" }],
        { duration: 240, easing: "cubic-bezier(.2, .7, .2, 1)" },
      )
      animations.current.set(key, animation)
      animation.onfinish = animation.oncancel = () => {
        if (animations.current.get(key) === animation) animations.current.delete(key)
      }
    }
  })

  useEffect(
    () => () => {
      for (const animation of animations.current.values()) animation.cancel()
      animations.current.clear()
    },
    [],
  )
}

/**
 * Swiping a row left, phones only: the gesture, bound to the list.
 *
 * The rule is `session/swipe.ts`, which imports nothing and is held by
 * `node --test`; this is the part that has to be in a browser. What it does
 * between a finger going down and coming up is write two custom properties on
 * one `li` — the contents leave by `--swipe-x`, the action arrives by
 * `--swipe-button-x`, both read by the copied `legacy/responsive.css`. React
 * is told once, when the row settles, because a render is the whole list and a
 * drag is sixty frames of one row.
 *
 * **Every listener is passive and none of them calls `preventDefault`**, which
 * a passive listener may not do anyway. Nothing needs it: `.row[data-swipe]`
 * carries `touch-action: pan-y`, so the browser gives the page every
 * horizontal movement over a row and keeps only the vertical ones for itself.
 * The attribute is therefore put on the row the moment a finger lands on it —
 * `arm`, before any movement has been read — and taken off again when the
 * gesture turns out to be the scroller's. Set after the first move instead, the
 * browser has already begun a horizontal scroll and the row jumps.
 *
 * The scroller is where the listeners go, not each row: rows are rebuilt on
 * every frame the daemon sends, and a listener per row would be rebound with
 * them, mid-gesture.
 */
/**
 * The dispatched-work list, `S.tasks` in the original.
 *
 * The original is handed the whole list on its stream's `orchestrator` frame,
 * every time a task moves, and so is this page while its stream carries that
 * frame (`streamTasks`): then nothing is read here at all. When it does not —
 * the relay, the quiet reads while a terminal holds the connection, a dropped
 * stream — the list is read here instead: once
 * when the first session list arrives, again whenever the rows change shape —
 * a tab opens or closes, a session starts or stops working, which is when a
 * task is briefed or finishes — at most every 1.5 seconds, and on a 10-second
 * lane for the moves that change no row. A failed read keeps the last list:
 * a chip that vanished because one request failed would be a false statement
 * that the task is over.
 */
function useTasks(arrived: boolean, rows: SessionRow[], streamTasks: TaskList | null): TaskRow[] | null {
  const [list, setList] = useState<TaskRow[] | null>(null)
  const readRef = useRef<() => void>(() => {})
  const streamed = streamTasks !== null
  useEffect(() => {
    if (streamTasks) setList(streamTasks.tasks ?? [])
  }, [streamTasks])
  useEffect(() => {
    if (!arrived || streamed) return
    const LANE_MS = 10000
    const GAP_MS = 1500
    let alive = true
    let inFlight = false
    let again = false
    let last = 0
    let timer: ReturnType<typeof setTimeout> | null = null
    const read = () => {
      if (inFlight) {
        again = true
        return
      }
      const wait = last + GAP_MS - Date.now()
      if (wait > 0) {
        if (timer === null) {
          timer = setTimeout(() => {
            timer = null
            read()
          }, wait)
        }
        return
      }
      inFlight = true
      last = Date.now()
      client
        .tasks()
        .then((d) => {
          taskReads.arrived()
          if (alive) setList(d.tasks ?? [])
        })
        // Not shown to anybody: a list that did not arrive costs an indent and
        // a chip, and a banner over that would be worse than the thing it
        // reports. But it is said once, by name, because the version of this
        // that said nothing at all is why a phone drew a flat list for as long
        // as it did (`session/task-read.ts`).
        .catch((error: unknown) => {
          taskReads.failed(error)
          if (alive) setList(null)
        })
        .finally(() => {
          inFlight = false
          if (alive && again) {
            again = false
            read()
          }
        })
    }
    readRef.current = read
    read()
    let lane: ReturnType<typeof setInterval> | null = document.hidden ? null : setInterval(read, LANE_MS)
    const onVisibility = () => {
      if (document.hidden) {
        if (lane !== null) clearInterval(lane)
        lane = null
        return
      }
      if (lane !== null) return
      lane = setInterval(read, LANE_MS)
      if (Date.now() - last >= LANE_MS) read()
    }
    document.addEventListener("visibilitychange", onVisibility)
    return () => {
      alive = false
      readRef.current = () => {}
      if (lane !== null) clearInterval(lane)
      if (timer !== null) clearTimeout(timer)
      document.removeEventListener("visibilitychange", onVisibility)
    }
  }, [arrived, streamed])
  // The rows' shape: which sessions exist and what they are doing. A working
  // line that ticks every second is not a change of shape.
  const shape = rows.map((r) => `${r.id}:${r.state}:${r.work_state}`).join("|")
  useEffect(() => {
    readRef.current()
  }, [shape])
  return list
}

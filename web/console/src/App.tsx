import { SessionBoardDock, sessionBoardActor, useLocalSessionBoards, type SessionBoardSource, type SessionBoardTarget } from "./session/SessionBoards.js"
import { ViewPluginIcon } from "./view-plugins/Artwork.js"
import { useViewPlugins } from "./view-plugins/Host.js"
import { useLocalPluginSource } from "./view-plugins/local.js"
import type { ViewSource } from "./view-plugins/bridge.js"
import { supportWord } from "./support/words.js"
import { useProjectAssistantsHost } from "./pages/project-assistants.js"
import { PROJECT_ASSISTANTS_FIRST_RUN_API_LEVEL, type ProjectAssistantRegistry, type AssistantWorkIntent } from "./cloud/project-assistants.js"
import type { ProjectAssistantWorkLink } from "@clawdline/contract"
import { macKeyboard, matchShortcut, shortcutAria, shortcutLabel } from "./shortcuts.js"
import { openNewWorkItem, openWorkItem } from "./pages/work/new-item.js"
import { QuotaBar } from "./provider-quota/QuotaBar.js"
import { SessionStateFilterControl } from "./session/SessionStateFilter.js"
import { matchesLocalStateFilter, stateFilterCounts, type SessionStateFilter } from "./session/state-filter.js"
import { SurveyCoordinator } from "./onboarding/Survey.js"
import { useCloudAccount } from "./cloud/account-context.js"
import { catalogWord, catalogWordLanguage } from "./catalog.js"
import { transparencyURL } from "./pages/transparency/public-url.js"
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from "react"
import type { SessionRow } from "@clawdline/contract"
import { ClawdlineClient } from "@clawdline/core"
import { client, followsRelay, retryConnectionReads, retryFleetStream } from "./client.js"
import { BRAND_IMAGE, detailSessionName } from "./brand-mark.js"
import "./session/first-run.css"
import { connectionLightState, connectionLightWords, type ConnectionLight } from "./connection-state.js"
import { SetupGuide } from "./setup/SetupGuide.js"
import { useFleet, usePoll } from "./useFleet.js"
import { onAttentionRead } from "./session/attention-changed.js"
import { askHealthNow, healthPace, publishHealth, setHealthAsker } from "./health-feed.js"
import { SessionsPage } from "./Sessions.js"
import { toggleOrder } from "./session/Transcript.js"
import { conversationNotStarted } from "./session/readiness.js"
import { closingRowKey, observeClosingRows, useClosingRows } from "./session/closing-rows.js"
import * as L from "./legacy/bridge.js"
import type { PageModule } from "./pages/types.js"
import { drawerEntries, pageNeedsUpdate, pageReady } from "./pages/registry.js"
import { publishMachineVersion, useMachineVersion } from "./machine/NeedsUpdate.js"
import { machineVersionFromHealth } from "./machine/needs-update-model.js"
import { currentUpdateRead, subscribeUpdate } from "./machine/update.js"
import { pageAdmitted, pageFromHash } from "./page-route.js"
import { workWord } from "./pages/work/words.js"
import { verifyWord } from "./pages/verify/words.js"
import { nextWord } from "./next-strings.js"
import { bootLocalCatalog } from "./catalog.js"
import { namesSession, sessionFragment, sessionsInFragment } from "./session/address.js"
import { destinationFragmentWithOutput, destinationFromFragment, destinationKey, identifyOpenedFleetRow, sessionDetailID, withConfirmedFleetTitle,
  type FleetDetailProblem, type ProjectedSession, type SessionDestination } from "./cloud/all-machine-sessions.js"
import { notificationAddress } from "./push/navigation.js"
import { hasDocumentIntent, hasDocumentPageIntent, readPublishedDocument } from "./legacy/documents-bridge.js"
import { bindVideoPreview } from "./session/video-preview.js"
import { videoLocatorFromHash } from "./session/video-preview-links.js"
import "./session/video-preview.css"
import { NewBuild } from "./NewBuild.js"
import { ModuleLoadBoundary } from "./ModuleRecovery.js"
import { MachineDashboard, type DashboardSource } from "./machine/MachineDashboard.js"
import { Start } from "./session/Start.js"
import { startedRow } from "./session/started-row.js"
import { askedSession } from "./session/asked-session.js"
import type { StartAnswer, StartPlaceRow } from "./legacy/start-bridge.js"
import { AdministratorSection } from "./cloud/admin/OperationsDashboardLink.js"
import type { Attention } from "./cloud/admin/health/attention.js"
import { SidebarIcon, type SidebarIconName } from "./SidebarIcon.js"
import { scanRecovering, sessionCountState, sessionReadingChinese, totalSessionWords } from "./session-reading.js"
import type { MachineOffline } from "./session/machine-offline.js"
import { CopilotDockView } from "./realtime/CopilotDockView.js"
import { sessionAddressChanged } from "./overlays/events.js"
import {
  ActionConfirm,
  BEFORE_PAGE_CHANGE,
  GO_PAGE,
  COPILOT_OPEN,
  COPILOT_TITLE,
  Info,
  RoleDetail,
  OPEN_CONFIRM,
  OPEN_INFO,
  Overlays,
  closeKeys,
  getClosingId,
  hostConfirm,
  hostInfo,
  requestConfirm,
  shown,
  toast,
  toggleKeys,
  type ConfirmRequest,
  type PageRequest,
} from "./overlays/index.js"

/**
 * The shell: a wordmark that opens the pages, a connection light, and one page
 * at a time.
 *
 * Same elements and same classes as `Resources/web/index.html`, because the
 * stylesheet is that app's. The drawer is `input/sidebar.js` and the page
 * switch is `core/pages.js`, rule for rule.
 */
type Page = "voice-assistant" | "usage" | "sessions" | "devices" | "projects" | "playbook" | "ops" | "plan" | "settings" | "notifications" | "work" | "verify" | "archive" | "squad" | "documents" | "peer-access" | "transparency"

/** What became of a session the address asked for: see `openAsked`. */
type Asked = "none" | "waiting" | "opened" | "gone"

// The drawer's page registry keeps its ids. The shell groups the entries by
// what a person is trying to do rather than by when each page was added. Pages
// whose backend this daemon does not own stay on screen and
// disabled rather than missing, so what is not here can be seen.
//
const PAGES: { id: Page; nav: string; icon: SidebarIconName; key?: string; text?: string; ready: boolean }[] = [
  { id: "sessions", nav: "nav-sessions", icon: "sessions", key: "webSessions", ready: true },
  { id: "projects", nav: "nav-projects", icon: "projects", key: "webProjects", ready: false },
  { id: "usage", nav: "nav-usage", icon: "usage", ready: false },
  { id: "voice-assistant", nav: "nav-voice-assistant", icon: "voice", ready: true },
  { id: "playbook", nav: "nav-playbook", icon: "playbook", ready: false },
  { id: "ops", nav: "nav-ops", icon: "ops", ready: false },
  { id: "plan", nav: "nav-plan", icon: "plan", key: "webPlan", ready: false },
  { id: "devices", nav: "nav-devices", icon: "devices", key: "webDevices", ready: false },
  { id: "notifications", nav: "nav-notifications", icon: "notifications", ready: false },
  { id: "transparency", nav: "nav-transparency", icon: "access", ready: false },
  { id: "settings", nav: "nav-settings", icon: "settings", key: "webSettings", ready: false },
]

/**
 * Pages built as their own files. Any `pages/*.tsx` exporting `page` is found
 * here at build time; its id turns its drawer item on. See pages/types.ts.
 */
const PAGE_MODULES: Record<string, PageModule> = Object.fromEntries(
  Object.values(import.meta.glob<{ page?: PageModule }>("./pages/*.tsx", { eager: true }))
    .map((m) => m.page)
    .filter((m): m is PageModule => !!m)
    .map((m) => [m.id, m]),
)

/** Whether this console can show a page: built in, or registered in pages/. */
function ready(id: string): boolean {
  return pageReady(id, PAGES.some((p) => p.id === id && p.ready), PAGE_MODULES)
}

/** The pages a fragment may name here: `Pages.knows`, less the ones this daemon cannot show. */
function knows(name: string): name is Page {
  return ready(name)
}

/**
 * `writeHash` (`main.js`): with `replaceState`, because a page is where you are
 * and not a step you took, and the fragment is the whole of it.
 */
function writeHash(hash: string): void {
  try {
    history.replaceState(history.state, "", hash)
  } catch {
    location.hash = hash
  }
  sessionAddressChanged()
}

/** The address of the list: the page's own, with no fragment. */
function listAddress(): string {
  return location.pathname + location.search
}

/** Back to the list's address, in place: no Back step is added. */
function leaveAddress(state: unknown): void {
  try {
    history.replaceState(state, "", listAddress())
  } catch {
    try {
      location.hash = ""
    } catch {
      /* nothing more to do */
    }
  }
  sessionAddressChanged()
}

/**
 * The phone's detail is one step above the list, so that the back gesture means
 * what it looks like (`openSession`, `session/open.js`), and the step carries
 * the session's address.
 *
 * Within this mounted Session view, opening another Session or taking
 * Forward replaces the established detail step. A marker from an earlier
 * view cannot prove its list entry survived a media-return opening gate,
 * whether the document reloaded or only the console remounted.
 * An address that arrived asking for a session, typed
 * or tapped in a notification, had no list under it: the entry it arrived in
 * becomes the list and the detail is pushed over that, so Back from it is the
 * list rather than whatever came before the console.
 */
function stepIntoDetail(id: string, address: string, arrived: boolean, established: { current: boolean }): void {
  const detail = { view: "detail", id }
  try {
    const wasDetail = (history.state as { view?: unknown } | null)?.view === "detail"
    if (wasDetail && established.current) {
      history.replaceState(detail, "", address)
    } else if (arrived || wasDetail) {
      history.replaceState({ view: "list" }, "", listAddress())
      history.pushState(detail, "", address)
    } else {
      history.pushState(detail, "", address)
    }
    established.current = true
  } catch {
    /* the address stays as it was */
  }
  sessionAddressChanged()
}

/** `phone()` (`core/env.js`): the width the stylesheet switches at, asked each time. */
const phone = () => window.matchMedia("(max-width: 899px)").matches
const reduced = !!window.matchMedia?.("(prefers-reduced-motion: reduce)").matches

/** `releaseKeyboardFocus` (`core/env.js`): whatever holds the caret lets go before a phone screen is replaced. */
function releaseKeyboardFocus(): void {
  const el = document.activeElement as HTMLElement | null
  if (el && el !== document.body && typeof el.blur === "function") el.blur()
}

/** `typing` (`input/keys.js`). */
function typing(el: Element | null): el is HTMLElement {
  return !!el && (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || (el as HTMLElement).isContentEditable)
}

/** A control owns Enter, Space and arrow keys before the Session-list shortcuts do. */
function interactive(el: Element | null): boolean {
  // The list's focused option is the shortcut target; a control inside it
  // still owns its own keys.
  return !!el?.closest("button, a[href], input, textarea, select, summary, [contenteditable=true], [role=button], [role=radio], [role=tab], [role=switch]")
}

/** A row's node, as `rowNodes` holds it there. */
function rowNode(id: string): HTMLElement | null {
  for (const node of document.querySelectorAll<HTMLElement>('#rows li.row[role="option"]')) {
    if (node.dataset.id === id) return node
  }
  return null
}

/**
 * `aside` is drawn in the header after the counts. The daemon's console passes
 * nothing and draws the connection light there. A console reading a machine
 * through Clawdline Cloud passes a function: which machine it is and whether
 * that machine answers are one fact there, so the switcher is handed the
 * light and draws both in one control (`cloud/CloudGate.tsx`) — on a phone two
 * pills beside each other left the counts no room to be read.
 */
export default function App({ aside, cloudPairingProgress, cloudSessions, cloudOperationsAccess = false, cloudOperationsAttention = null, cloudPeerAccess, fleetList, sessionBoardSource, sessionBoardTargets, fleetTarget = null, fleetTargetRow = null,
  fleetTargetIdentity = null, fleetReaderMachine = null, executionReadRevision = 0,
  cloudStartedRow = null, onCloudStartedObserved, cloudMachineOffline = null,
  fleetDetailProblem = null, onFleetDetailPending, onFleetClose, onOpenFleetSession, fleetActionIntent = null, onFleetActionIntentHandled,
  fleetCloseIntent = null, onFleetCloseIntentHandled,
  quotaMachineName, hideSessionCounts = false, onChooseDashboardMachine, dashboardSource, dashboardRequested = false, onDashboardClosed, focusCloudSessions = false, onLeaveCloudSessions, onTitleSaved, confirmedTitle, projectAssistants, viewPluginSources, onOpenAssistantWork, assistantWorkIntent, onAssistantWorkOpened }: {
  viewPluginSources?: readonly ViewSource[]
  projectAssistants?: ProjectAssistantRegistry | null
  onOpenAssistantWork?: (work: ProjectAssistantWorkLink) => void
  assistantWorkIntent?: AssistantWorkIntent | null
  onAssistantWorkOpened?: (token:string) => void
  quotaMachineName?: string
  aside?: ReactNode | ((light: ConnectionLight) => ReactNode)
  cloudPairingProgress?: ReactNode
  cloudSessions?: ReactNode
  cloudOperationsAccess?: boolean
  /** The Cloud's operator attention list, read by the gate only for an administrator. */
  cloudOperationsAttention?: Attention | null
  cloudPeerAccess?: ReactNode | ((active: boolean) => ReactNode)
  sessionBoardSource?: SessionBoardSource
  sessionBoardTargets?: readonly SessionBoardTarget[]
  fleetList?: (filter: string, onFilter: (value: string) => void) => ReactNode
  executionReadRevision?: number
  fleetTarget?: SessionDestination | null
  fleetTargetRow?: SessionRow | null
  fleetTargetIdentity?: Pick<ProjectedSession, "machineScope" | "coordinatorBound"> | null
  fleetReaderMachine?: string | null
  cloudStartedRow?: SessionRow | null
  /** The machine this page reads has stopped reporting to the Cloud roster (`session/machine-offline.ts`). */
  cloudMachineOffline?: MachineOffline | null
  onCloudStartedObserved?: (id: string) => void
  fleetDetailProblem?: FleetDetailProblem | null
  /** Whether the opened fleet Session's own row is still missing from this machine's rows. */
  onFleetDetailPending?: (pending: boolean) => void
  onFleetClose?: () => void
  onOpenFleetSession?: (destination: SessionDestination) => void
  fleetActionIntent?: { target: SessionDestination; title: string; kind: "end" | "archive" } | null
  onFleetActionIntentHandled?: () => void
  fleetCloseIntent?: { target: SessionDestination; title: string; kind?: "end" | "archive"; recovered?: boolean } | null
  onFleetCloseIntentHandled?: () => void
  hideSessionCounts?: boolean
  onChooseDashboardMachine?: () => void
  dashboardSource?: DashboardSource
  dashboardRequested?: boolean
  onDashboardClosed?: () => void
  focusCloudSessions?: boolean
  onLeaveCloudSessions?: () => void
  onTitleSaved?: (id: string, title: string | undefined) => void
  confirmedTitle?: string
} = {}) {
  const fleet = useFleet(client)
  useEffect(() => {
    if (fleetList) return
    return onAttentionRead(() => fleet.refresh())
  }, [fleetList, fleet.refresh])
  const light = useConnectionLight(fleet.live, fleet.refresh)
  const machineVersion = useMachineVersion()
  const assistants = useProjectAssistantsHost({registry:projectAssistants,apiLevel:machineVersion.apiLevel,connection:light.state,
    cloud:!!import.meta.env.VITE_HOSTED_CONSOLE,language:document.documentElement.lang || "en",onOpenWork:onOpenAssistantWork})
  const updateRead = useSyncExternalStore(subscribeUpdate, currentUpdateRead, currentUpdateRead)
  const stagedAppVersion = updateRead?.kind === "status" && updateRead.status.apply?.staged_app
    ? updateRead.status.apply.to : null
  // A page this machine reports too low a route level for is offered disabled
  // and says why, rather than missing (pages/registry.ts `pageNeedsUpdate`).
  const tooOld = (id: string) => pageNeedsUpdate(id, PAGE_MODULES, machineVersion.apiLevel)
  const offered = (id: string) => (id === "peer-access" ? !!cloudPeerAccess : ready(id) && !tooOld(id))
  const knowsHere = (name: string): name is Page =>
    pageAdmitted(name, { knows, peerAccess: !!cloudPeerAccess, operationsAccess: cloudOperationsAccess })
  const tooOldTitle = (id: string) => tooOld(id) ? nextWord("machineNeedsUpdate") : undefined
  const tooOldMark = (id: string) => tooOld(id) ? <small className="sidebar-needs-update"> · {nextWord("machineNeedsUpdateShort")}</small> : null
  const [page, setPage] = useState<Page>(() => location.pathname === "/billing/done"
    ? "plan" : hasDocumentPageIntent(location.hash) ? "documents" : "sessions")
  useLayoutEffect(() => bindVideoPreview(document, readPublishedDocument), [])
  useEffect(() => {
    const worker = navigator.serviceWorker
    if (!worker) return
    const follow = (event: MessageEvent) => {
      if (event.data?.type !== "navigate") return
      const address = notificationAddress(event.data.url, location.href)
      if (address) location.assign(address)
    }
    worker.addEventListener("message", follow)
    return () => worker.removeEventListener("message", follow)
  }, [])
  const [menu, setMenu] = useState(false)
  const [statusFilter, setStatusFilter] = useState<SessionStateFilter>("all")
  // The wordmark opens this machine, or asks Cloud to choose one from the fleet.
  const [machine, setMachine] = useState(false)
  useEffect(() => {
    if (dashboardRequested) setMachine(true)
  }, [dashboardRequested])
  const closeMachine = useCallback(() => {
    setMachine(false)
    onDashboardClosed?.()
    document.getElementById("machine-dashboard-open")?.focus({ preventScroll: true })
  }, [onDashboardClosed])
  const [, setLoaded] = useState(0)
  const brandRef = useRef<HTMLButtonElement>(null)
  const sidebarRef = useRef<HTMLElement>(null)
  // A page the address asks for on arrival is reached while the body is still
  // hidden for its words, and nothing hidden can take the keyboard; the landing
  // waits for the words.
  const landOnBrand = useRef(false)

  // The session list's own arrangement, which the original keeps in
  // `SessionSelection` and on `main#app`: the highlight and the open session
  // are two things (`li.selected`, `li.open`), `data-view` is the phone's one
  // screen at a time, and `data-pane` is the desk's second column on or off.
  // Each is mirrored in a ref because the keyboard reads them between renders,
  // as the original reads its state object.
  const surveyAccount = useCloudAccount()
  const [selected, setSelectedState] = useState<string | null>(null)
  const [openId, setOpenState] = useState<string | null>(null)
  const [backgroundFleetClose, setBackgroundFleetClose] = useState<string | null>(null)
  const fleetKey = fleetTarget ? destinationKey(fleetTarget) : null
  const fleetCloseBehindList = backgroundFleetClose !== null && backgroundFleetClose === fleetKey
  useEffect(() => {
    setBackgroundFleetClose((key) => key === fleetKey ? key : null)
  }, [fleetKey])
  const [view, setViewState] = useState<"list" | "detail">("list")
  const [paneOpen, setPaneState] = useState(true)
  const [filter, setFilterState] = useState("")
  const pageRef = useRef<Page>(page)
  const menuRef = useRef(menu)
  menuRef.current = menu
  const selectedRef = useRef(selected)
  const openRef = useRef(openId)
  const viewRef = useRef(view)
  const detailStep = useRef(false)
  const paneRef = useRef(paneOpen)
  const filterRef = useRef(filter)
  const setSelected = (id: string | null) => {
    selectedRef.current = id
    setSelectedState(id)
  }
  const setOpen = (id: string | null) => {
    openRef.current = id
    setOpenState(id)
  }
  const setView = (to: "list" | "detail") => {
    viewRef.current = to
    setViewState(to)
  }
  const setPane = (on: boolean) => {
    paneRef.current = on
    setPaneState(on)
  }
  const setFilter = (q: string) => {
    filterRef.current = q
    setFilterState(q)
  }

  // The door starts this promise too. Its single result is a complete selected
  // catalog or the bundled English fallback, with lang and dir set first.
  useEffect(() => {
    void bootLocalCatalog().finally(() => {
      document.documentElement.classList.remove("booting")
      if (landOnBrand.current) {
        landOnBrand.current = false
        brandRef.current?.focus({ preventScroll: true })
      }
      setLoaded((n) => n + 1)
    })
  }, [])

  // `Sidebar.close`: where the focus is is read before the drawer goes, because
  // hiding the focused row drops focus on the body, from where nothing can give
  // it back. Only when it was in here: closing behind a choice finds focus
  // already where the new page put it.
  const closeMenu = useCallback(() => {
    const drawer = sidebarRef.current
    if (!drawer || drawer.hidden) return
    const held = drawer.contains(document.activeElement)
    if (held) brandRef.current?.focus({ preventScroll: true })
    setMenu(false)
  }, [])

  // Opening the drawer on a machine whose version is not read yet asks again
  // now, rather than at the next tick of the health poll.
  useEffect(() => {
    if (menu && !machineVersion.version) askHealthNow()
  }, [menu, machineVersion.version])

  // `Sidebar.open`: the current page's row takes the keyboard, so a screen
  // reader is told where it is.
  useLayoutEffect(() => {
    if (!menu) return
    const here = sidebarRef.current?.querySelector<HTMLElement>('[aria-current="page"]')
    here?.focus({ preventScroll: true })
  }, [menu])

  // `Pages.go`: asking for the page already on screen does nothing at all, the
  // drawer included. A real move lands the keyboard on the wordmark (the
  // registry's `focusFallback`, since neither page here names a control of its
  // own), writes the page into the address unless the address is what asked,
  // and then closes the drawer behind it (`markSidebarPage`). The page left is
  // hidden, not taken down: `main#app` keeps its scroll and its open session —
  // so coming back to it writes that session's address, not the page's.
  const go = (to: Page, options?: { hash?: boolean }) => {
    if (!knowsHere(to) || to === pageRef.current) return false
    if (!document.dispatchEvent(new CustomEvent(BEFORE_PAGE_CHANGE, {
      cancelable: true, detail: { from: pageRef.current, to, retry: () => goRef.current(to) },
    }))) return false
    pageRef.current = to
    setPage(to)
    if (focusCloudSessions && to !== "sessions") onLeaveCloudSessions?.()
    if (document.documentElement.classList.contains("booting")) landOnBrand.current = true
    else brandRef.current?.focus({ preventScroll: true })
    if (options?.hash !== false) {
      writeHash(to === "sessions" && openRef.current ? sessionFragment(openRef.current) : "#page=" + encodeURIComponent(to))
    }
    closeMenu()
    return true
  }

  useEffect(() => {
    if (!focusCloudSessions || pageRef.current === "sessions") return
    pageRef.current = "sessions"
    setPage("sessions")
    closeMenu()
  }, [focusCloudSessions])

  // `Pages.bind` writes the answer on the root element, and `routeTo`
  // (`input/route.js`) follows the address: once on arrival and on every
  // change, without writing back the address it was just read from. A page
  // this daemon cannot show is not a page here, as an unknown name is not one
  // there. A session the address names is held until the list has it
  // (`openAsked` below): on arrival the list has not come yet.
  useLayoutEffect(() => {
    document.documentElement.setAttribute("data-page", page)
  }, [page])
  const goRef = useRef(go)
  goRef.current = go
  const openedAssistantWork = useRef<string | null>(null)
  useEffect(() => {
    const intent = assistantWorkIntent
    if (!intent || intent.machineID !== fleetReaderMachine || openedAssistantWork.current === intent.token) return
    openedAssistantWork.current = intent.token
    // Child page effects have installed Board's existing modal listener before this parent effect.
    if (intent.current() && PAGE_MODULES.work) {goRef.current("work");openWorkItem(intent.item)}
    onAssistantWorkOpened?.(intent.token)
  },[assistantWorkIntent,fleetReaderMachine,onAssistantWorkOpened])
  const askedRef = useRef<string[] | null>(null)
  const openAskedRef = useRef<() => Asked>(() => "none")
  useEffect(() => {
    const routeTo = () => {
      const documentLink = hasDocumentPageIntent(location.hash)
      const target = documentLink ? "documents" :
        fleetList && destinationFromFragment(location.hash) ? "sessions" : pageFromHash(location.hash, knowsHere)
      const from = pageRef.current
      if (!goRef.current(target, { hash: false }) && target !== from) {
        writeHash("#page=" + encodeURIComponent(from))
        return
      }
      askedRef.current = documentLink || ((cloudSessions || fleetList) && destinationFromFragment(location.hash))
        ? null : sessionsInFragment(location.hash)
      if (askedRef.current) openAskedRef.current()
    }
    routeTo()
    window.addEventListener("hashchange", routeTo)
    return () => window.removeEventListener("hashchange", routeTo)
  }, [!!cloudSessions, !!fleetList])

  const receivedRows = fleet.snapshot?.sessions ?? []
  const [started, setStarted] = useState<SessionRow | null>(null)
  useEffect(() => {
    if (started && receivedRows.some((row) => row.id === started.id)) setStarted(null)
  }, [receivedRows, started])
  useEffect(() => {
    if (cloudStartedRow && receivedRows.some((row) => row.id === cloudStartedRow.id))
      onCloudStartedObserved?.(cloudStartedRow.id)
  }, [receivedRows, cloudStartedRow, onCloudStartedObserved])
  // The fleet already holds a pinned, execution-matched display row. Its
  // conversation may arrive before the old one-machine rich-row stream; the
  // opened pane can use that same row while the stream catches up.
  const pendingRow = started ?? cloudStartedRow
  const availableRows = pendingRow && !receivedRows.some((row) => row.id === pendingRow.id)
    ? [pendingRow, ...receivedRows] : receivedRows
  const unfilteredRows = useMemo(() => withConfirmedFleetTitle(identifyOpenedFleetRow(fleetTarget && fleetReaderMachine === fleetTarget.machineID && fleetTargetRow &&
    fleetTargetRow.id === fleetTarget.sessionID &&
    fleetTargetRow.execution_generation === fleetTarget.executionGeneration &&
    !availableRows.some((row) => row.id === fleetTarget.sessionID &&
      row.execution_generation === fleetTarget.executionGeneration)
    ? [...availableRows, fleetTargetRow] : availableRows, fleetTarget, fleetReaderMachine, fleetTargetIdentity),
    fleetTarget, fleetReaderMachine, confirmedTitle),
  [availableRows, fleetTarget && destinationKey(fleetTarget), fleetReaderMachine, fleetTargetRow,
    fleetTargetIdentity?.machineScope, fleetTargetIdentity?.coordinatorBound, confirmedTitle])
  const closingRows = useClosingRows()
  const closeScope = fleetReaderMachine ?? null
  const rows = useMemo(() => closingRows.size
    ? unfilteredRows.filter((row) => !closingRows.has(closingRowKey(closeScope, row)))
    : unfilteredRows, [unfilteredRows, closeScope, closingRows])
  useEffect(() => {
    if (!fleetList && fleet.snapshot?.scan.complete && closingRows.size) {
      observeClosingRows(closeScope, new Set(unfilteredRows.map((row) => closingRowKey(closeScope, row))))
    }
  }, [fleetList, fleet.snapshot, closeScope, unfilteredRows, closingRows])
  // The opened fleet Session, waiting for its own row. The pane has nothing to
  // draw until the row is here, and the cloud layer decides how long that may
  // go on without being said (`cloud/opened-row.ts`).
  const fleetDetailPending = !!fleetList && !!fleetTarget && !fleetCloseBehindList &&
    (fleetReaderMachine !== fleetTarget.machineID || !rows.some((row) =>
      row.id === fleetTarget.sessionID && row.execution_generation === fleetTarget.executionGeneration))
  useEffect(() => {
    onFleetDetailPending?.(fleetDetailPending)
  }, [fleetDetailPending, onFleetDetailPending])
  const rowsRef = useRef(rows)
  rowsRef.current = rows
  const snapshotRef = useRef(fleet.snapshot)
  snapshotRef.current = fleet.snapshot
  const T = L.strings

  const focusRow = (node: HTMLElement) => {
    node.focus({ preventScroll: true })
    node.scrollIntoView({ block: "nearest", behavior: reduced ? "auto" : "smooth" })
  }

  // `select` (`session/agent.js`): the highlight moves, and the keyboard with it.
  const select = (id: string) => {
    if (!rowsRef.current.some((r) => r.id === id)) return
    setSelected(id)
    const node = rowNode(id)
    if (node) focusRow(node)
  }

  // `move`: through the list as it is drawn, from the highlight, or from an
  // end when there is none.
  const move = (delta: number) => {
    const nextIndex = (at: number, count: number) =>
      at < 0 ? (delta > 0 ? 0 : count - 1) : Math.min(count - 1, Math.max(0, at + delta))

    if (fleetList) {
      const visible = [...document.querySelectorAll<HTMLElement>('.cloud-all-list-scroll li.projected-row[role="option"]')]
        .filter((row) => !row.closest("[inert]") && row.getClientRects().length > 0)
      if (!visible.length) return
      const at = visible.findIndex((row) => row === document.activeElement)
      const from = at >= 0 ? at : visible.findIndex((row) => row.getAttribute("aria-selected") === "true")
      focusRow(visible[nextIndex(from, visible.length)])
      return
    }

    const drawn = document.getElementById("rows")
    const ids = drawn?.querySelector(".session-board-group")
      ? [...drawn.querySelectorAll<HTMLElement>('li[role="option"][data-id]')].map(row => row.dataset.id!)
      : L.orderedRows().filter(row => matchesLocalStateFilter(row, statusFilter)).map(row => row.id)
    if (!ids.length) return
    const at = selectedRef.current ? ids.indexOf(selectedRef.current) : -1
    select(ids[nextIndex(at, ids.length)])
  }

  // Keep the detail in place while the archive is saving its durable record.
  const closing = () =>
    getClosingId() !== null || document.getElementById("detail-head")?.dataset.closing === "on"

  // `openSession` (`session/open.js`). A session lives on the sessions page, so
  // opening one means being there. Either way the address names it, so a
  // reload or a copied link comes back to it. On a phone it is a whole screen,
  // with a history entry so the back gesture means what it looks like
  // (`stepIntoDetail`); on a desk it puts the second column back if it was put
  // away, and the address is replaced, because moving between sessions there
  // is where you are and not a step you took. `keepFocus` is the first list's
  // courtesy open, which must not take the keyboard; `arrived` is an address
  // that asked for this session.
  const openSession = (id: string, keepFocus = false, arrived = false) => {
    if (!rowsRef.current.some((r) => r.id === id)) return
    if (closing() && openRef.current === id) return
    if (!fleetList) {
      // The local route captures this Session's screen and rebuilds the shared
      // list now. Only a successful look may replace the row on this page.
      void fetch("/v1/sessions?look=" + encodeURIComponent(id), { cache: "no-store" })
        .then((answer) => { if (answer.ok) fleet.refresh() }, () => undefined)
    }
    go("sessions")
    setSelected(id)
    setOpen(id)
    // A cold video link opens this Session underneath its modal. Do not
    // replace the modal's address/history step or blur its keyboard landing.
    const videoAddress = arrived && !!videoLocatorFromHash(location.hash)
    if (phone()) {
      if (viewRef.current !== "detail" && !videoAddress) releaseKeyboardFocus()
      setView("detail")
      if (!videoAddress) stepIntoDetail(id, fleetList && fleetTarget ? listAddress() + destinationFragmentWithOutput(fleetTarget, location.hash) :
        listAddress() + sessionFragment(id), arrived, detailStep)
    } else {
      if (!paneRef.current) setPane(true)
      if (!videoAddress) writeHash(fleetList && fleetTarget ? destinationFragmentWithOutput(fleetTarget, location.hash) : sessionFragment(id))
    }
    if (!keepFocus && !phone() && !videoAddress) rowNode(id)?.focus({ preventScroll: true })
  }

  const localViewSource = useLocalPluginSource(rows, fleet.live, fleet.loaded, openSession, openId)
  const showViewPane = useRef(() => {})
  const plugins = useViewPlugins(viewPluginSources ?? [localViewSource], document.documentElement.lang || "en", () => showViewPane.current())
  const localBoards = useLocalSessionBoards(fleet.live)
  const boardSource = sessionBoardSource ?? localBoards
  const availableBoardTargets = sessionBoardTargets ?? (boardSource ? [{
    source: boardSource, machine: fleetReaderMachine ?? undefined, label: quotaMachineName ?? "",
    candidates: rows.flatMap(row => {
      if (row.source && row.source.freshness !== "current") return []
      const actor = sessionBoardActor(row.assistant, row.sessionId, detailSessionName(row), row.persona, row.icon)
      return actor ? [actor] : []
    }),
  }] : [])
  const detailID = sessionDetailID(openId, fleetList && !fleetCloseBehindList ? fleetTarget : null, fleetReaderMachine, rows)
  const detailShown = page === "sessions" && (phone() ? view === "detail" : paneOpen)
  const currentSession = detailID && detailShown ? rows.find(row => row.id === detailID) : undefined
  const currentLead = currentSession && sessionBoardActor(currentSession.assistant, currentSession.sessionId, "")?.id
  const boardTargets = availableBoardTargets.map(target => ({
    ...target,
    preferredLead: (!fleetList || (fleetTarget && target.machine === fleetTarget.machineID)) ? currentLead : undefined,
  }))
  const copilotBoardTargets = useRef(boardTargets)
  copilotBoardTargets.current = boardTargets
  useEffect(() => {
    const read = (event: Event) => {
      const detail = (event as CustomEvent<{ targets?: readonly SessionBoardTarget[] }>).detail
      detail.targets = copilotBoardTargets.current
    }
    document.addEventListener("clawdline:copilot-session-boards", read)
    return () => document.removeEventListener("clawdline:copilot-session-boards", read)
  }, [])


  const openStarted = (answer: StartAnswer, place: StartPlaceRow | null, finish: () => boolean): boolean => {
    if (followsRelay() || import.meta.env.VITE_HOSTED_CONSOLE) return false
    const row = startedRow(answer, place)
    if (!row) return false
    if (!finish()) return true
    rowsRef.current = [row, ...rowsRef.current.filter((item) => item.id !== row.id)]
    setStarted(row)
    Start.afterProgressHidden(() => openSession(row.id))
    return true
  }

  // The session the address asked for (`openWanted`, `input/route.js`), once
  // the list has it. Until a list has arrived it waits; a list read in full
  // that does not have it means it has gone, and that is said — the address
  // is put back to what is on screen and nothing else is opened in its place.
  // A reading that did not complete may not have reached it yet, so it waits
  // for the next one.
  const openAsked = (): Asked => {
    const asked = askedRef.current
    const snapshot = snapshotRef.current
    const answer = askedSession(asked, rowsRef.current, snapshot?.scan.complete ?? false)
    if (answer.kind === "none" || answer.kind === "waiting") return answer.kind
    if (answer.kind === "opened" && answer.id) {
      askedRef.current = null
      openSession(answer.id, false, true)
      return "opened"
    }
    askedRef.current = null
    if (openRef.current) writeHash(sessionFragment(openRef.current))
    else leaveAddress(history.state)
    toast(nextWord("sessionGone"))
    return "gone"
  }
  openAskedRef.current = openAsked

  // The fleet list names a fixed machine, terminal and execution. The reader
  // underneath this one original detail must have that same machine and rich
  // row before it may open; an equal terminal ID on another machine is ignored.
  const openedFleetKey = useRef<string | null>(null)
  useEffect(() => {
    if (!fleetList || !fleetTarget) return
    go("sessions", { hash: false })
    if (phone()) {
      setView("detail")
      stepIntoDetail(fleetTarget.sessionID, listAddress() + destinationFragmentWithOutput(fleetTarget, location.hash), true, detailStep)
    } else if (!paneRef.current) setPane(true)
  }, [fleetList && fleetTarget ? destinationKey(fleetTarget) : null])
  useEffect(() => {
    if (!fleetList || !fleetTarget) { openedFleetKey.current = null; return }
    if (fleetReaderMachine !== fleetTarget.machineID) return
    const row = rows.find((candidate) => candidate.id === fleetTarget.sessionID &&
      candidate.execution_generation === fleetTarget.executionGeneration)
    const key = destinationKey(fleetTarget)
    if (row && !fleetCloseBehindList && openedFleetKey.current !== key) {
      openedFleetKey.current = key
      openSession(row.id, true, true)
    }
  }, [fleetList, fleetReaderMachine, fleetTarget?.machineID, fleetTarget?.sessionID,
    fleetTarget?.executionGeneration, fleetCloseBehindList, rows])

  // A fleet swipe names an exact execution. Wait until its machine's rich
  // session row has arrived before opening the ordinary close confirmation.
  useEffect(() => {
    if (!fleetList || !fleetActionIntent || !fleetTarget ||
      destinationKey(fleetActionIntent.target) !== destinationKey(fleetTarget) ||
      fleetReaderMachine !== fleetActionIntent.target.machineID) return
    const row = rows.find((candidate) => candidate.id === fleetActionIntent.target.sessionID &&
      candidate.execution_generation === fleetActionIntent.target.executionGeneration)
    if (!row) return
    if (fleetActionIntent.kind === "archive" && !row.sessionId) return
    onFleetActionIntentHandled?.()
    requestConfirm({ kind: fleetActionIntent.kind, id: row.id, subject: fleetActionIntent.title, focus: "cancel" })
  }, [fleetList, fleetActionIntent, fleetTarget, fleetReaderMachine, rows])
  useEffect(() => {
    if (!fleetList || !fleetCloseIntent || !fleetTarget ||
      destinationKey(fleetCloseIntent.target) !== destinationKey(fleetTarget) ||
      fleetReaderMachine !== fleetCloseIntent.target.machineID) return
    const row = rows.find((candidate) => candidate.id === fleetCloseIntent.target.sessionID &&
      candidate.execution_generation === fleetCloseIntent.target.executionGeneration)
    if (!row && !fleetCloseIntent.recovered) return
    onFleetCloseIntentHandled?.()
    requestConfirm({ kind: fleetCloseIntent.kind ?? "end", id: fleetCloseIntent.target.sessionID,
      subject: fleetCloseIntent.title, focus: "cancel" })
  }, [fleetList, fleetCloseIntent, fleetTarget, fleetReaderMachine, rows])

  // `closeDetail`: the session goes, the highlight stays. On a phone the list
  // comes back and a `#session=…` or `#page=…` address goes with the detail,
  // replaced rather than pushed so it adds no Back step. On a desk the list
  // never went, and only a `#session=…` address goes: one naming another page
  // is where the reader is.
  // The action's own call can give the detail back before the header redraws.
  // Pinning a view shows it now: leave the Sessions page's open Session, as its own back button would.
  showViewPane.current = () => { if (pageRef.current !== "sessions") go("sessions"); if (openRef.current) closeDetail() }
  const closeDetail = (settled = false, holdFleetTarget = false) => {
    if (!settled && openRef.current && closing()) return
    setOpen(null)
    if (fleetList) {
      setView("list")
      writeHash("#all-machines")
      // The page returns to the list now. Keep the exact execution available
      // to the close sheet in case the machine asks for another decision.
      setBackgroundFleetClose(holdFleetTarget ? fleetKey : null)
      if (!holdFleetTarget) onFleetClose?.()
      return
    }
    if (phone()) {
      setView("list")
      leaveAddress({ view: "list" })
    } else if (namesSession(location.hash)) {
      leaveAddress(history.state)
    }
  }

  // What each list does to the selection (`handlers.js`'s `apply`,
  // `SessionSelection.reconcile`): a session that went away takes its
  // highlight and its detail with it. A session the address asked for is
  // looked for in every list until it is found or known gone. The first list
  // to arrive highlights the top row on a phone. On a desk it opens the first
  // waiting Session when one exists, otherwise the top row, so a pinned machine
  // steward does not hide a conversation needing an answer in the other pane.
  // This default does not apply when the address asked for another page,
  // or for a session: that is answered by the session or by saying it has
  // gone, never by opening a default row in its place.
  const firstList = useRef(true)
  const pinnedPaneRef = useRef(plugins.pinnedPane); pinnedPaneRef.current = plugins.pinnedPane
  useEffect(() => {
    if (selectedRef.current && !rows.some((r) => r.id === selectedRef.current)) setSelected(null)
    if (openRef.current && !rows.some((r) => r.id === openRef.current)) {
      if (fleetList && fleetTarget) setOpen(null)
      else closeDetail()
    }
    const asked = openAsked()
    if (firstList.current && (rows.length || asked === "gone")) {
      firstList.current = false
      if (pageRef.current === "sessions" && asked !== "opened" && !fleetList) {
        const ordered = L.orderedRows()
        const top = ordered[0]
        if (top) {
          // A pinned view is the desk's home: it already puts waiting Sessions in front.
          if (phone() || asked !== "none" || pinnedPaneRef.current) setSelected(top.id)
          else openSession((ordered.find((row) => row.state === "waiting") ?? top).id, true)
        }
      }
    }
  }, [rows])

  // `Info.follow` after every list and every change of the open session: a
  // card about a session that is no longer open closes, and one whose session
  // changed state is redrawn.
  useEffect(() => {
    Info.follow()
  }, [rows, openId])

  // The phone's back gesture (`input/action-confirm.js`), and a window that
  // changes width under an open session (`input/edges.js`).
  const closeTarget = (id: string) => {
    if (fleetCloseBehindList && pageRef.current !== "sessions") return null
    if (fleetTarget && (fleetTarget.machineID !== closeScope || fleetTarget.sessionID !== id)) return null
    const row = unfilteredRows.find((row) => row.id === id &&
      (!fleetTarget || row.execution_generation === fleetTarget.executionGeneration) &&
      (!("machine" in row) || row.machine === closeScope))
    return row ? { machine: closeScope, row, title: detailSessionName(row), pinnedFleet: !!fleetList && !!fleetTarget } : null
  }
  const releaseFleetClose = (key: string) => {
    if (fleetList && fleetKey === key && openRef.current === null && viewRef.current === "list") {
      setBackgroundFleetClose(null)
      onFleetClose?.()
    }
  }
  const layoutRef = useRef({ closeDetail, closeTarget, releaseFleetClose, refresh: fleet.refresh, titleSaved: onTitleSaved, receiveTitle: fleet.titleSaved })
  layoutRef.current = { closeDetail, closeTarget, releaseFleetClose, refresh: fleet.refresh, titleSaved: onTitleSaved, receiveTitle: fleet.titleSaved }

  // What the overlays ask of the page. `writable` is the original's `S.write`,
  // which comes from `/v1/health`; this daemon's health does not carry it, and
  // the composer already takes the page as writable until a send is refused.
  useEffect(() => {
    hostInfo({ openId: () => openRef.current, writable: () => true,
      refreshSessions: (id, title) => {
        layoutRef.current.receiveTitle(id, title)
        layoutRef.current.titleSaved?.(id, title)
        layoutRef.current.refresh()
      } })
    hostConfirm({
      openId: () => openRef.current,
      writable: () => true,
      closeDetail: (holdFleetTarget) => layoutRef.current.closeDetail(true, holdFleetTarget),
      releaseFleetClose: (key) => layoutRef.current.releaseFleetClose(key),
      closeTarget: (id) => layoutRef.current.closeTarget(id),
      refresh: () => layoutRef.current.refresh(),
    })
  }, [])

  // The presses that open an overlay from a component that does not own it
  // (`overlays/events.ts`). `#detail-info` and the menu's Session info row
  // open nothing while no session is open, as there.
  // A page asked for by a component that does not own the router
  // (`requestPage`, overlays/events.ts): `Pages.go` with the options it was
  // given, and no address written when it said not to. The Documents page asks
  // this way because `main.js` does, and because writing the address is a
  // same-document navigation that the phone's back gesture below cannot tell
  // from a gesture.
  useEffect(() => {
    const onGo = (ev: Event) => {
      const want = (ev as CustomEvent<PageRequest | undefined>).detail
      if (!want?.page || !knows(want.page)) return
      goRef.current(want.page, { hash: want.hash })
    }
    document.addEventListener(GO_PAGE, onGo)
    return () => document.removeEventListener(GO_PAGE, onGo)
  }, [])

  // The voice copilot renamed a Session: the same refresh Session info's
  // rename gives (2026-11-13), on the local page and on Cloud alike.
  useEffect(() => {
    const onTitle = (event: Event) => {
      const detail = (event as CustomEvent<{ sessionID: string; title: string }>).detail
      if (!detail?.sessionID || typeof detail.title !== "string") return
      layoutRef.current.receiveTitle(detail.sessionID, detail.title)
      layoutRef.current.titleSaved?.(detail.sessionID, detail.title)
      layoutRef.current.refresh()
    }
    document.addEventListener(COPILOT_TITLE, onTitle)
    return () => document.removeEventListener(COPILOT_TITLE, onTitle)
  }, [])

  // The voice copilot opening a Session on the page it runs in. On Cloud,
  // CloudGate answers instead: it resolves the Session's current execution.
  const openSessionRef = useRef(openSession)
  openSessionRef.current = openSession
  useEffect(() => {
    if (cloudSessions || fleetList) return undefined
    const onOpen = (event: Event) => {
      const detail = (event as CustomEvent<{ sessionID: string; conversationID?: string; answer?: (opened: boolean) => void }>).detail
      if (!detail?.sessionID || !detail.answer) return
      const known = rowsRef.current.some((r) => r.id === detail.sessionID &&
        (!detail.conversationID || r.sessionId === detail.conversationID))
      if (known) openSessionRef.current(detail.sessionID)
      const answer = detail.answer
      detail.answer = undefined
      answer(known)
    }
    document.addEventListener(COPILOT_OPEN, onOpen)
    return () => document.removeEventListener(COPILOT_OPEN, onOpen)
  }, [!!cloudSessions, !!fleetList])

  useEffect(() => {
    const onInfo = () => {
      if (openRef.current) Info.open()
    }
    const onConfirm = (ev: Event) => {
      const ask = (ev as CustomEvent<ConfirmRequest | undefined>).detail
      ActionConfirm.open(ask?.kind || "end", ask?.id, ask?.opener, undefined, {
        subject: ask?.subject,
        focus: ask?.focus,
      })
    }
    document.addEventListener(OPEN_INFO, onInfo)
    document.addEventListener(OPEN_CONFIRM, onConfirm)
    return () => {
      document.removeEventListener(OPEN_INFO, onInfo)
      document.removeEventListener(OPEN_CONFIRM, onConfirm)
    }
  }, [])
  useEffect(() => {
    const onPop = (event: PopStateEvent) => {
      if (assistants.openedRef.current || plugins.openedRef.current) return
      if (!phone()) return
      // A fragment navigation fires popstate before hashchange. The address
      // already names the document while pageRef still names the Session;
      // closing it here would replace that address with the Session list.
      if (hasDocumentIntent(location.hash)) return
      // A document link from the attention card adds a browser history step.
      // Its back gesture returns to the still-open Session, not its list,
      // regardless of whether popstate or hashchange reaches us first.
      if ((event.state as { view?: unknown } | null)?.view === "detail") return
      if (pageRef.current === "sessions" && viewRef.current === "detail") layoutRef.current.closeDetail()
    }
    const onResize = () => {
      if (!phone()) setView("list")
      else if (openRef.current) {
        // A desktop selection replaces its address without adding a Back
        // step. Narrowing the window turns it into a whole-screen detail,
        // which needs the same list underneath as a phone tap or deep link.
        if (pageRef.current === "sessions" && viewRef.current !== "detail")
          stepIntoDetail(openRef.current, location.href, true, detailStep)
        setView("detail")
      }
    }
    window.addEventListener("popstate", onPop)
    window.addEventListener("resize", onResize)
    return () => {
      window.removeEventListener("popstate", onPop)
      window.removeEventListener("resize", onResize)
    }
  }, [])

  // `input/keys.js`, one listener, in its order: one press does one thing, and
  // a `return` here ends this listener and nothing else. Of the sheets it asks
  // about, the confirmation, Info and the keyboard card are here; the door,
  // Start, Command, Settings and the schedule form are not, and neither are an
  // agent's transcript or the pages with a step inside them; `r` has nothing
  // to reverse here. The session menu answers its own Escape before this sees
  // it, as `detail-actions.js` does.
  const onKey = (ev: KeyboardEvent) => {
    if (assistants.openedRef.current || plugins.openedRef.current) return
    if (ev.defaultPrevented || ev.isComposing || ev.keyCode === 229) return
    if (document.querySelector("#session-state-filter[open]")) return
    const key = ev.key
    const meta = ev.metaKey || ev.ctrlKey
    const rowsEl = document.getElementById("rows")
    const filterEl = document.getElementById("filter") as HTMLInputElement | null

    // A confirmation is a decision about one action, not another layer of the
    // page: while it is open nothing behind it runs, and Escape is the way out.
    if (ActionConfirm.isOpen()) {
      if (key === "Escape") {
        ev.preventDefault()
        ActionConfirm.close(true)
      }
      return
    }

    const shortcut = matchShortcut(ev, macKeyboard(), typing(document.activeElement),
      !!document.activeElement?.closest('select, summary, [role="combobox"], [role="menu"], [role="menuitem"], [role="tree"], [role="grid"], [role="slider"], [role="spinbutton"]'))
    const modal = [...document.querySelectorAll<HTMLElement>('dialog[open], [role="dialog"][aria-modal="true"], [role="alertdialog"][aria-modal="true"]')]
      .some((node) => !node.closest("#keys") && node.getClientRects().length > 0)
    if (shown("keys")) {
      if (shortcut === "help" || key === "Escape") {
        ev.preventDefault()
        if (!ev.repeat) closeKeys()
      }
      return
    }
    if (shortcut && !modal) {
      // Never toggle twice on key repeat, or let the browser handle that repeat.
      ev.preventDefault()
      if (ev.repeat) return
      if (shortcut === "help") { closeMenu(); toggleKeys(); return }
      if (shortcut === "sidebar") { if (menuRef.current) closeMenu(); else setMenu(true); return }
      if (shortcut === "board") { if (offered("work")) { go("work"); closeMenu() }; return }
      if (shortcut === "task") { if (offered("work")) { closeMenu(); openNewWorkItem() }; return }
      if (shortcut === "compose" || shortcut === "attention") {
        if (pageRef.current !== "sessions" || !openRef.current) return
        setPane(true)
        if (phone()) setView("detail")
        requestAnimationFrame(() => {
          if (shortcut === "compose") document.getElementById("msg")?.focus()
          else document.querySelector<HTMLButtonElement>(".human-interventions-head")?.click()
        })
        return
      }
      if (pageRef.current !== "sessions" && !go("sessions")) return
      closeMenu()
      if (phone()) setView("list")
      requestAnimationFrame(() => {
        if (shortcut === "sessions") {
          // A fleet has its own rows. Its search field is the stable landing.
          const list = document.getElementById("rows")
          if (!fleetList && !cloudSessions && list?.getClientRects().length) {
            list.focus()
            if (!selectedRef.current) move(1)
            else select(selectedRef.current)
          } else document.getElementById("filter")?.focus()
        } else {
          const button = document.getElementById(shortcut === "start" ? "start-go" : "voice-go") as HTMLButtonElement | null
          if (button && !button.disabled && button.getClientRects().length) button.click()
        }
      })
      return
    }
    // A visible modal owns all keys except its own Escape handling below.
    if (modal && key !== "Escape" && !(meta && key.toLowerCase() === "i" && (Info.isOpen() || RoleDetail.isOpen()))) return

    // Cloud's status list has its own rows, search and pinned destination in
    // both scopes. The original list's shortcuts must not move a hidden row.
    if (cloudSessions && pageRef.current === "sessions") {
      if (key === "Escape" && menuRef.current) { ev.preventDefault(); closeMenu() }
      return
    }

    if (meta && (key === "j" || key === "J")) {
      ev.preventDefault()
      if (phone()) {
        setView(viewRef.current === "detail" ? "list" : "detail")
        return
      }
      setPane(!paneRef.current)
      return
    }
    if (meta && (key === "i" || key === "I")) {
      ev.preventDefault()
      if (RoleDetail.isOpen()) {
        RoleDetail.close()
        return
      }
      if (Info.isOpen()) {
        Info.close()
        return
      }
      // One sheet is not stacked over another: an open drawer or keyboard
      // card owns the next key until it closes.
      if (!menuRef.current && !shown("keys")) Info.open()
      return
    }

    if (key === "Escape") {
      if (RoleDetail.isOpen()) {
        ev.preventDefault()
        RoleDetail.close()
        return
      }
      if (Info.isOpen()) {
        ev.preventDefault()
        Info.close()
        return
      }
      // The drawer is over whatever page is showing, so it goes before the page does.
      if (menuRef.current) {
        ev.preventDefault()
        closeMenu()
        return
      }
      if (shown("keys")) {
        ev.preventDefault()
        closeKeys()
        return
      }
      if (pageRef.current !== "sessions") {
        // Native dialogs and React's modal sheets own their Escape first. A
        // Board detail used to close and navigate back to Sessions on the same
        // key because only native <dialog> elements were recognized here.
        if (document.querySelector('dialog[open], [role="dialog"][aria-modal="true"]')) return
        go("sessions")
        return
      }
      const active = document.activeElement
      if (filterEl && active === filterEl) {
        ev.preventDefault()
        if (filterRef.current) {
          filterEl.value = ""
          setFilter("")
        } else {
          filterEl.blur()
          rowsEl?.focus()
        }
        return
      }
      if (typing(active)) {
        ev.preventDefault()
        active.blur()
        return
      }
      if (openRef.current) closeDetail()
      return
    }

    if (key === "/" && !typing(document.activeElement) && pageRef.current === "sessions" && !meta && !ev.altKey) {
      ev.preventDefault()
      requestAnimationFrame(() => { filterEl?.focus(); filterEl?.select() })
      return
    }
    if (typing(document.activeElement) || interactive(document.activeElement)) return
    if (meta || ev.altKey) return
    // A sheet is over the page, so `j` is not "move down the list behind it",
    // and the drawer is one more thing that is over it (keys.js). Settings is
    // the one such sheet this console has so far.
    if (menuRef.current || pageRef.current !== "sessions" || shown("info") || shown("role-detail")) return

    switch (key) {
      case "ArrowDown":
      case "j":
        ev.preventDefault()
        move(1)
        break
      case "ArrowUp":
      case "k":
        ev.preventDefault()
        move(-1)
        break
      case "Enter":
        if (!fleetList && selectedRef.current) {
          ev.preventDefault()
          openSession(selectedRef.current)
        }
        break
      case "g": {
        ev.preventDefault()
        const tx = document.getElementById("tx-scroll")
        if (tx) tx.scrollTop = 0
        break
      }
      case "G": {
        ev.preventDefault()
        const tx = document.getElementById("tx-scroll")
        if (tx) tx.scrollTop = tx.scrollHeight
        break
      }
      case "r":
        ev.preventDefault()
        toggleOrder()
        break
      default:
        break
    }
  }
  const keyRef = useRef(onKey)
  keyRef.current = onKey
  useEffect(() => {
    const listener = (ev: KeyboardEvent) => keyRef.current(ev)
    document.addEventListener("keydown", listener)
    return () => document.removeEventListener("keydown", listener)
  }, [])

  const sidebarPage = (p: typeof PAGES[number]) => p.id === "transparency" ? (
    <a key={p.id} className="sidebar-item" id={p.nav} href={transparencyURL(catalogWordLanguage("transparency", "title"))}>
      <SidebarIcon name={p.icon} />{catalogWord("transparency", "title")}
    </a>
  ) : (
    <button
      key={p.id}
      className="sidebar-item"
      id={p.nav}
      type="button"
      data-page-to={p.id}
      aria-current={page === p.id ? "page" : undefined}
      disabled={!offered(p.id)}
      onClick={() => go(p.id)}
      title={tooOldTitle(p.id)}
      aria-keyshortcuts={p.id === "sessions" ? shortcutAria("sessions") : undefined}
    >
      <SidebarIcon name={p.icon} />
      {p.id === "voice-assistant" ? nextWord("voiceWorkTitle") : p.id === "usage" ? nextWord("usageOverview") : p.id === "notifications" ? nextWord("notificationNav") : p.id === "playbook" ? catalogWord("playbook", "playbook") : p.id === "ops" ? catalogWord("ops", "nav") : p.key ? T[p.key] : p.text}
      {tooOldMark(p.id)}
      {p.id === "sessions" && <kbd className="sidebar-shortcut" aria-hidden="true">{shortcutLabel("sessions")}</kbd>}
    </button>
  )
  const sidebarPages = drawerEntries(PAGES, PAGE_MODULES)
  // The drawer's pinned way back: the Session list, so a person deep in
  // another page is one press from it.

  return (
    <>
      <header className="top">
        <button
          className="brand"
          id="brand"
          type="button"
          aria-label={nextWord(menu ? "sidebarHide" : "sidebarShow")}
          aria-controls="sidebar"
          aria-keyshortcuts={shortcutAria("sidebar")}
          aria-expanded={menu}
          ref={brandRef}
          onClick={() => (menu ? closeMenu() : setMenu(true))}
        >
          <span className="brand-handle" aria-hidden="true">
            <canvas id="brand-mark" width={0} height={0} />
            <img className="brand-image" src={BRAND_IMAGE} width={24} height={16.5} alt="" draggable={false} />
            <svg className="brand-chevron" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" focusable="false">
              <path d="m10 4-4 4 4 4" />
            </svg>
            <svg className="brand-chevron brand-chevron-open" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" focusable="false">
              <path d="m6 4 4 4-4 4" />
            </svg>
          </span>
          <span className="brand-tooltip" aria-hidden="true">{nextWord(menu ? "sidebarHide" : "sidebarShow")}</span>
        </button>
        <button type="button" className="brand-wordmark" id="machine-dashboard-open"
          title={catalogWord("literal", "b9fcf1d5c799")}
          aria-label={catalogWord("literal", "b9fcf1d5c799")}
          aria-haspopup="dialog"
          onClick={() => onChooseDashboardMachine ? onChooseDashboardMachine() : setMachine(true)}>
          <b>clawdline</b>
        </button>
        {fleetList ? <div className="counts session-state-slot" id="session-state-filter-slot" /> : !hideSessionCounts && <SessionStateFilterControl
          value={statusFilter} onChange={setStatusFilter}
          counts={stateFilterCounts(fleet.snapshot?.sessions ?? [], matchesLocalStateFilter)}
          incomplete={!fleet.snapshot || !fleet.snapshot.scan.complete}
          onRefresh={fleet.refresh} summary={<Counts
          reading={sessionCountState(fleet)}
          recovering={!!fleet.snapshot && scanRecovering(fleet.snapshot.scan)}
          partialCloudList={fleet.snapshot?.scan.provenance === "cloud" && !fleet.snapshot.scan.complete &&
            fleet.snapshot.sessions.length > 0}
          offline={!!cloudMachineOffline}
        />} />}
        {cloudPairingProgress}
        {typeof aside === "function" ? aside(light) : (
          <>
            {aside}
            <SetupGuide autoOpen={machineVersion.apiLevel === undefined ? undefined : machineVersion.apiLevel < PROJECT_ASSISTANTS_FIRST_RUN_API_LEVEL} />
            <Conn light={light} />
          </>
        )}
      </header>

      {/* The dark half is the way out, told from a row by what was hit — not by
          the panel stopping its own clicks (`input/sidebar.js`). */}
      <nav
        className="sidebar"
        id="sidebar"
        hidden={!menu}
        aria-label={T.webPages}
        ref={sidebarRef}
        onClick={(ev) => {
          if (ev.target === ev.currentTarget) closeMenu()
        }}
        // A press on a row this daemon cannot open is not a way out of the
        // drawer: left alone, the browser takes focus off the current row and
        // drops it on the body, from where the keyboard has nowhere to be. A
        // disabled button is sent pointer events and no mouse ones, so this is
        // the press to cancel.
        onPointerDownCapture={(ev) => {
          if ((ev.target as Element).closest?.("button:disabled")) ev.preventDefault()
        }}
      >
        <div className="sidebar-panel" id="sidebar-panel">
          <div className="sidebar-sessions-pin">
            {sidebarPages.filter((p) => p.id === "sessions").map(sidebarPage)}
          </div>
          <section className="sidebar-group" aria-label={nextWord("sidebarMain")}>
            <h2>{nextWord("sidebarMain")}</h2>
            {sidebarPages.filter((p) => p.id === "voice-assistant" || p.id === "projects" || p.id === "usage").map(sidebarPage)}
            <button
              className="sidebar-item"
              id="nav-archive"
              type="button"
              data-page-to="archive"
              aria-current={page === "archive" ? "page" : undefined}
              disabled={!offered("archive")}
              onClick={() => go("archive")}
              title={tooOldTitle("archive")}
            >
              <SidebarIcon name="archive" />
              {nextWord("archiveNav")}
              {tooOldMark("archive")}
            </button>
          </section>
          <section className="sidebar-group" aria-label={nextWord("sidebarWork")}>
            <h2>{nextWord("sidebarWork")}</h2>
            <button
              className="sidebar-item"
              id="nav-work"
              type="button"
              data-page-to="work"
              aria-current={page === "work" ? "page" : undefined}
              disabled={!offered("work")}
              onClick={() => go("work")}
              title={tooOldTitle("work")}
              aria-keyshortcuts={shortcutAria("board")}
            >
              <SidebarIcon name="work" />
              {workWord("nav")}
              {tooOldMark("work")}
              <kbd className="sidebar-shortcut" aria-hidden="true">{shortcutLabel("board")}</kbd>
            </button>
            {sidebarPages.filter((p) => p.id === "playbook" || p.id === "ops").map(sidebarPage)}
            <button
              className="sidebar-item"
              id="nav-squad"
              type="button"
              data-page-to="squad"
              aria-current={page === "squad" ? "page" : undefined}
              disabled={!offered("squad")}
              onClick={() => go("squad")}
              title={tooOldTitle("squad")}
            >
              <SidebarIcon name="squad" />{catalogWord("inline", "a6971f01832f")}
              {tooOldMark("squad")}
            </button>
            {/* 驗收 (docs/verifications.md): what was changed and waits for
                someone to look again by a date. This is where a verdict is
                written down. */}
          <button
            className="sidebar-item"
            id="nav-verify"
            type="button"
            data-page-to="verify"
            aria-current={page === "verify" ? "page" : undefined}
            disabled={!offered("verify")}
            onClick={() => go("verify")}
            title={tooOldTitle("verify")}
          >
            <SidebarIcon name="verify" />
            {verifyWord("nav")}
            {tooOldMark("verify")}
          </button>
          </section>
          <section className="sidebar-group" aria-label={nextWord("sidebarManage")}>
            <h2>{nextWord("sidebarManage")}</h2>
            <button className="sidebar-item" id="nav-machine-monitoring" type="button" aria-haspopup="dialog"
              onClick={() => { closeMenu(); if (onChooseDashboardMachine) onChooseDashboardMachine(); else setMachine(true) }}>
              <SidebarIcon name="usage" />{nextWord("machineMonitoringNav")}
            </button>
            <button className="sidebar-item" id="nav-view-plugins" type="button" aria-haspopup="dialog"
              onClick={event => { closeMenu(); plugins.openManager(brandRef.current ?? event.currentTarget) }}>
              <ViewPluginIcon className="sidebar-icon" />{plugins.managerLabel}
            </button>
            {sidebarPages.filter((p) => p.id === "devices").map(sidebarPage)}
            {cloudPeerAccess && <button className="sidebar-item" id="nav-peer-access" type="button"
              data-page-to="peer-access" aria-current={page === "peer-access" ? "page" : undefined}
              onClick={() => go("peer-access")}>
              <SidebarIcon name="access" />{nextWord("cloudPeerAccessNav")}
            </button>}
            {sidebarPages.filter((p) => p.id === "notifications").map(sidebarPage)}
            {surveyAccount ? <a className="sidebar-item" id="nav-my-questions" href="/community/mine"><SidebarIcon name="questions" />{supportWord("communityMine")}</a> : null}
            {sidebarPages.filter((p) => p.id === "plan").map(sidebarPage)}
            {sidebarPages.filter((p) => p.id === "settings").map(sidebarPage)}
          </section>
          <AdministratorSection allowed={cloudOperationsAccess} attention={cloudOperationsAttention}>
            {sidebarPages.filter((p) => p.id === "transparency").map(sidebarPage)}
          </AdministratorSection>
          <div className="sidebar-shortcuts-entry">
            <button className="sidebar-item" id="nav-shortcuts" type="button" aria-haspopup="dialog"
              aria-keyshortcuts={shortcutAria("help") + " ?"} onClick={() => { closeMenu(); toggleKeys() }}>
              <span className="sidebar-help-mark" aria-hidden="true">?</span>{nextWord("shortcutTitle")}
              <kbd className="sidebar-shortcut" aria-hidden="true">{shortcutLabel("help")}</kbd>
            </button>
          </div>
          <div className="sidebar-version" role="status">
            {focusCloudSessions
              ? nextWord("sidebarChooseMachineVersion")
              : machineVersion.version
                ? nextWord("sidebarServiceVersion", { version: machineVersion.version.replace(/^v/i, "") })
                : machineVersion.pending
                  ? nextWord("sidebarVersionReading")
                  : nextWord("sidebarVersionUnknown")}
            {!focusCloudSessions && stagedAppVersion
              ? <span>{nextWord("sidebarAppStaged", { version: stagedAppVersion.replace(/^v/i, "") })}</span> : null}
          </div>
        </div>
      </nav>

      {cloudSessions ? (page === "sessions" ? cloudSessions : null) : <SessionsPage
        rows={rows}
        statusFilter={statusFilter} onStatusFilter={setStatusFilter}
        loaded={fleet.loaded}
        arrived={fleet.snapshot !== null}
        live={fleet.live}
        machineOffline={cloudMachineOffline}
        emptyAuthoritative={fleet.snapshot?.scan.emptyAuthoritative ?? false}
        scanIncomplete={!fleet.snapshot || !fleet.snapshot.scan.complete}
        readingSource={fleet.snapshot?.scan.source}
        scanNotes={fleet.snapshot?.scan.notes}
        scanSources={fleet.snapshot?.scan.sources}
        shown={page === "sessions" && !assistants.opened && !plugins.opened}
        view={view}
        paneOpen={paneOpen}
        filter={filter}
        onFilter={setFilter}
        selected={selected}
        openId={detailID}
        onOpen={(id) => openSession(id)}
        onOpenFleetSession={onOpenFleetSession}
        onBack={() => closeDetail()}
        onDid={fleet.refresh}
        onStarted={openStarted}
        streamTasks={fleet.tasksLive ? fleet.tasks : null}
        fleetList={fleetList?.(filter, setFilter)}
        sessionBoardSource={boardSource}
        fleetDetailKey={fleetList && fleetTarget && !fleetCloseBehindList ? JSON.stringify([fleetTarget.machineID, fleetTarget.sessionID,
          fleetTarget.executionGeneration, executionReadRevision]) : undefined}
        fleetCoordinatorBound={!!fleetList && !!fleetTarget && fleetTargetIdentity?.machineScope === true &&
          fleetTargetIdentity.coordinatorBound === true}
        fleetDetailPending={fleetDetailPending}
        readerMachine={fleetReaderMachine}
        fleetDetailProblem={fleetList && fleetTarget && !fleetCloseBehindList ? fleetDetailProblem : null}
        viewPane={plugins.viewPane}
        viewReturn={plugins.viewReturn}
      />}
      {cloudPeerAccess && <section id="peer-access" className="page cloud-peer-access-page"
        data-page-view="peer-access" hidden={page !== "peer-access"} aria-labelledby="peer-access-title">
        {typeof cloudPeerAccess === "function" ? cloudPeerAccess(page === "peer-access") : cloudPeerAccess}
      </section>}
      {Object.values(PAGE_MODULES).map(({ id, Component }) => (
        // Mounted once opened and kept, as the original keeps its sections in
        // the document and only hides them.
        <ModuleLoadBoundary key={id} shown={page === id && knowsHere(id)} onSessions={() => { go("sessions") }}>
          <Component shown={page === id && knowsHere(id)} />
        </ModuleLoadBoundary>
      ))}
      {!surveyAccount ? <SurveyCoordinator /> : null}
      <QuotaBar mobileListShown={page === "sessions" && view === "list" && !machine}
        quotaScope={fleetReaderMachine} machineName={quotaMachineName} offline={!!cloudMachineOffline}
        inert={assistants.opened || plugins.opened}
        accessory={<>{assistants.dock}{plugins.dock}<SessionBoardDock targets={boardTargets} /></>} />
      <Overlays />
      {machine ? <MachineDashboard
        key={dashboardSource?.ownerScope ?? "local"}
        apiFetch={dashboardSource?.apiFetch}
        sessions={dashboardSource?.sessions ?? fleet.snapshot?.sessions ?? []}
        readUsage={dashboardSource?.readUsage}
        machineName={dashboardSource?.name}
        onClose={closeMachine}
        onClawdfather={(id) => {
          closeMachine()
          if (dashboardSource) { dashboardSource.onClawdfather(id); return }
          if (id) openSession(id)
          else Start.openMachine()
        }}
      /> : null}
      <NewBuild />
      <CopilotDockView />
      {assistants.content}
      {plugins.content}
    </>
  )
}

/**
 * The count beside the wordmark, `renderCounts` (`view/list.js`).
 *
 * What is working leads, what is waiting is louder, shells running are counted
 * so that "all quiet" cannot be said over a build, and what could not be read is
 * quiet but present. The rows on this wire carry no `shells` yet; the part is
 * read from the field the original reads, so it appears when the field does.
 *
 * The sync parts are the original's `S.sessionSync`: a machine still sending
 * its rows, or one that could not. This daemon reads one machine, and a scan
 * that did not complete is the same fact — the count is not the whole fleet —
 * so it takes the `recovering` part. It reports no per-machine failure, so the
 * `failures` part has no input here; when it does, its words need
 * `describeFailure` (`core/failure-text.js`) from the bridge.
 *
 * Machine load opens from the separate wordmark button.
 */
function Counts({
  reading,
  recovering,
  partialCloudList,
  offline,
}: {
  reading: ReturnType<typeof sessionCountState>
  recovering: boolean
  partialCloudList: boolean
  offline: boolean
}) {
  const T = L.strings
  const rows = reading.phase === "ready" ? reading.value : []
  let working = 0
  let waiting = 0
  let notStarted = 0
  let unknown = 0
  let shells = 0
  for (const s of rows) {
    if (matchesLocalStateFilter(s, "working")) working++
    else if (s.state === "waiting") waiting++
    else if (conversationNotStarted(s)) notStarted++
    else if (s.state === "unknown") unknown++
    shells += (s.shells ?? []).length
  }
  const bits: { cls: string; text: string }[] = []
  // A machine that is off has no list on its way: "loading this machine's
  // Sessions" there was a wait that could not end.
  if (offline) bits.push({ cls: "part quiet", text: nextWord("sessionsMachineOfflineTitle") })
  else if (reading.phase === "ready") bits.push({ cls: "part quiet", text: totalSessionWords(reading.value.length) })
  else if (reading.phase === "empty_authoritative") bits.push({ cls: "part quiet", text: totalSessionWords(0) })
  else if (reading.phase === "refused") {
    bits.push({ cls: "part quiet", text: L.failureSentence(reading.error, nextWord("sessionsListUnansweredTitle")) })
  } else if (reading.phase === "unanswered") {
    bits.push({ cls: "part quiet", text: nextWord("sessionsListUnansweredTitle") })
  } else {
    bits.push({ cls: "part quiet", text: nextWord("sessionsListWaitTitle") })
  }
  if (working) bits.push({ cls: "part", text: L.fillString(T.webCountWorking, { n: working }) })
  if (waiting) bits.push({ cls: "part waiting", text: L.fillString(T.webCountWaiting, { n: waiting }) })
  if (notStarted) bits.push({ cls: "part quiet", text: nextWord("sessionCountNotStarted", { n: notStarted }) })
  if (shells) {
    bits.push({
      cls: "part quiet",
      text: shells === 1 ? T.sessionShellOne : L.fillString(T.sessionShellMany, { n: shells }),
    })
  }
  if (unknown) bits.push({ cls: "part quiet", text: L.fillString(T.webCountUnreadable, { n: unknown }) })
  // The line is up — this band is drawn from a snapshot that arrived — so the
  // sentence is about the list, not about the app (`Sessions.tsx`'s empty
  // state, and `next-strings.ts` on why these are two words and not one).
  if (partialCloudList && reading.phase === "ready")
    bits.push({ cls: "part quiet", text: nextWord("sessionsListIncompleteTitle") })
  else if (recovering && reading.phase === "ready" && !offline)
    bits.push({ cls: "part quiet", text: nextWord("sessionsListWaitTitle") })
  if (rows.length > 0 && !working && !waiting && !unknown && !shells && !recovering) {
    bits.push({ cls: "part quiet", text: catalogWord("literal", "1b40e6344265") })
  }
  return (
    <span
      className="counts"
      id="counts"
      data-waiting={waiting > 0 ? "true" : undefined}
      aria-label={bits.map((bit) => bit.text).join(" · ")}
    >
      {bits.map((b, i) => (
        <span key={i} className={b.cls}>
          {b.text}
        </span>
      ))}
    </span>
  )
}

/**
 * The connection light's reading, `renderConn` (`view/list.js`), polled once
 * for whichever control draws it.
 *
 * The original's version comes from its hello frame; this daemon's
 * `/v1/health` carries none, so the tip ends where the version would start. It
 * is read from the field the original reads, so it appears when the field does.
 */
function useConnectionLight(live: boolean, onRetry: () => void): ConnectionLight {
  const read = useMemo(() => () => client.health(), [])
  // Slow while this machine's own stream is up and health has answered once
  // (health-feed.ts, HEALTH_LIVE_MS); the pace moves back when the stream
  // drops. A pace read before the first answer is the fifteen seconds.
  const [answered, setAnswered] = useState(false)
  const relayed = followsRelay() || !!import.meta.env.VITE_HOSTED_CONSOLE
  const { data, error: healthError, poke } = usePoll(read, healthPace({ live, answered, relayed }))
  useEffect(() => {
    setHealthAsker(poke)
    return () => setHealthAsker(null)
  }, [poke])
  useEffect(() => { if (data !== null) setAnswered(true) }, [data])
  // The stream says the browser's line is open; health says the selected host
  // answered. In Cloud those are different subjects, so the relay opening
  // must not paint "connected" before the chosen machine's health arrives.
  const state = connectionLightState(live, data !== null, healthError !== null)
  const version = (data as unknown as { version?: unknown } | null)?.version
  // The same answer tells a feature whether this machine is too old for it
  // (machine/NeedsUpdate.tsx): one health read, not a second poll. A failed
  // read keeps the last reading, as the light keeps its last state.
  useEffect(() => {
    if (!data) return
    publishMachineVersion(machineVersionFromHealth(data))
    // The door listens to this reading instead of polling health itself.
    publishHealth(data)
  }, [data])
  return {
    state,
    ...connectionLightWords(state, L.strings, version),
    onRetry() {
      retryFleetStream()
      if (relayed) retryConnectionReads()
      onRetry()
    },
  }
}

/** The connection light as its own pill; pressing it asks again (`detail-actions.js`). */
function Conn({ light }: { light: ConnectionLight }) {
  return (
    <button className="conn" id="conn" data-state={light.state} title={light.tip} onClick={light.onRetry}>
      <span className="dot" />
      <span id="conn-label">{light.label}</span>
    </button>
  )
}

export { ClawdlineClient }

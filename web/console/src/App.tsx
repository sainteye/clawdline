import type { WorkDestination } from "./project-assistants/work-destination"
import { SessionBoardDock, sessionBoardActor, useLocalSessionBoards, type SessionBoardSource, type SessionBoardTarget } from "./session/SessionBoards.js"
import { useViewPlugins } from "./view-plugins/Host.js"
import { useLocalPluginSource } from "./view-plugins/local.js"
import type { ViewSource } from "./view-plugins/bridge.js"
import { useProjectAssistantsHost } from "./pages/project-assistants.js"
import type { ProjectAssistantRegistry, AssistantWorkIntent } from "./cloud/project-assistants.js"
import { openWorkItem } from "./pages/work/new-item.js"
import { QuotaBar } from "./provider-quota/QuotaBar.js"
import { matchesLocalStateFilter, type SessionStateFilter } from "./session/state-filter.js"
import { SurveyCoordinator } from "./onboarding/Survey.js"
import { ComputerGlobalOverlay } from "./computer/ComputerGlobalOverlay.js"
import { useCloudAccount } from "./cloud/account-context.js"
import { syncCloudScopeForPage } from "./cloud/board-machine-switch.js"
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from "react"
import type { SessionRow } from "@clawdline/contract"
import { ClawdlineClient } from "@clawdline/core"
import { client, followsRelay, retryConnectionReads, retryFleetStream } from "./client.js"
import { detailSessionName } from "./brand-mark.js"
import "./session/first-run.css"
import { connectionLightState, connectionLightWords, type ConnectionLight } from "./connection-state.js"
import { useFleet, usePoll } from "./useFleet.js"
import { onAttentionRead } from "./session/attention-changed.js"
import { askHealthNow, healthPace, publishHealth, setHealthAsker } from "./health-feed.js"
import { SessionsPage } from "./Sessions.js"
import { closingRowKey, observeClosingRows, useClosingRows } from "./session/closing-rows.js"
import * as L from "./legacy/bridge.js"
import { PAGE_MODULES } from "./pages/catalog.js"
import { LazyPageOutlet } from "./pages/LazyPageOutlet.js"
import { pageNeedsUpdate, pageReady } from "./pages/registry.js"
import { publishMachineVersion, useMachineVersion } from "./machine/NeedsUpdate.js"
import { machineVersionFromHealth } from "./machine/needs-update-model.js"
import { currentUpdateRead, subscribeUpdate } from "./machine/update.js"
import { pageAdmitted } from "./page-route.js"
import { nextWord } from "./next-strings.js"
import { bootLocalCatalog } from "./catalog.js"
import { namesSession, sessionFragment, sessionsInFragment } from "./session/address.js"
import {
  destinationFragmentWithOutput,
  destinationFromFragment,
  destinationKey,
  identifyOpenedFleetRow,
  sessionDetailID,
  withConfirmedFleetTitle,
  type FleetDetailProblem,
  type ProjectedSession,
  type SessionDestination,
} from "./cloud/all-machine-sessions.js"
import { notificationAddress } from "./push/navigation.js"
import { hasDocumentIntent, hasDocumentPageIntent, readPublishedDocument } from "./legacy/documents-bridge.js"
import { bindVideoPreview } from "./session/video-preview.js"
import { videoLocatorFromHash } from "./session/video-preview-links.js"
import "./session/video-preview.css"
import { NewBuild } from "./NewBuild.js"
import type { DashboardSource } from "./machine/MachineDashboard.js"
import { MachineDashboardHost } from "./machine/MachineDashboardHost.js"
import { Start } from "./session/Start.js"
import { startedRow } from "./session/started-row.js"
import { askedSession } from "./session/asked-session.js"
import type { StartAnswer, StartPlaceRow } from "./legacy/start-bridge.js"
import { RefusalStatsMachinesContext, type MachineStatsTarget } from "./pages/refusal-stats/context.js"
import type { Attention } from "./cloud/admin/health/attention.js"
import type { MachineOffline } from "./session/machine-offline.js"
import { CopilotDockView } from "./realtime/CopilotDockView.js"
import { publish } from "./bus/bus.ts"
import { BEFORE_PAGE_CHANGE, COPILOT_OPEN, COPILOT_SESSION_BOARDS, COPILOT_TITLE, GO_PAGE, OPEN_CONFIRM, OPEN_INFO } from "./bus/channels.ts"
import { useChannel } from "./bus/use-channel.ts"
import {
  ActionConfirm,
  Info,
  Overlays,
  getClosingId,
  hostConfirm,
  hostInfo,
  requestConfirm,
  toast,
  type ConfirmRequest,
  type PageRequest,
} from "./overlays/index.js"
import {
  PAGES,
  deriveAvailableRows,
  initialShellPage,
  isFleetDetailPending,
  nextMoveIndex,
  pageDestinationHash,
  pickInitialDesktopSession,
  reconcileShellSelection,
  resolveCloseTarget,
  resolveHashRoute,
  type Asked,
  type Page,
} from "./shell-navigation.ts"
import {
  isPhoneViewport,
  leaveAddress,
  listAddress,
  prefersReducedMotion,
  releaseKeyboardFocus,
  sessionRowNode,
  stepIntoDetail,
  useShellKeyboard,
  writeHash,
} from "./use-shell-keyboard.ts"
import { AppHeader, AppSidebar } from "./AppSidebar.tsx"

function ready(id: string): boolean {
  return pageReady(id, PAGES.some((p) => p.id === id && p.ready), PAGE_MODULES)
}

function knows(name: string): name is Page {
  return ready(name)
}

export interface AppProps {
  consoleScope?: string
  refusalStatsMachines?: readonly MachineStatsTarget[] | null
  viewPluginSources?: readonly ViewSource[]
  projectAssistants?: ProjectAssistantRegistry | null
  onOpenAssistantWork?: (work: WorkDestination) => void
  assistantWorkIntent?: AssistantWorkIntent | null
  onAssistantWorkOpened?: (token: string) => void
  quotaMachineName?: string
  aside?: ReactNode | ((light: ConnectionLight) => ReactNode)
  cloudPairingProgress?: ReactNode
  cloudSessions?: ReactNode
  cloudOperationsAccess?: boolean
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
  cloudMachineOffline?: MachineOffline | null
  onCloudStartedObserved?: (id: string) => void
  fleetDetailProblem?: FleetDetailProblem | null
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
}

export default function App({
  aside, cloudPairingProgress, cloudSessions, cloudOperationsAccess = false, cloudOperationsAttention = null, cloudPeerAccess,
  fleetList, sessionBoardSource, sessionBoardTargets, fleetTarget = null, fleetTargetRow = null,
  fleetTargetIdentity = null, fleetReaderMachine = null, executionReadRevision = 0,
  cloudStartedRow = null, onCloudStartedObserved, cloudMachineOffline = null,
  fleetDetailProblem = null, onFleetDetailPending, onFleetClose, onOpenFleetSession,
  fleetActionIntent = null, onFleetActionIntentHandled, fleetCloseIntent = null, onFleetCloseIntentHandled,
  quotaMachineName, hideSessionCounts = false, onChooseDashboardMachine, dashboardSource,
  dashboardRequested = false, onDashboardClosed, focusCloudSessions = false, onLeaveCloudSessions,
  onTitleSaved, confirmedTitle, projectAssistants, viewPluginSources, onOpenAssistantWork,
  assistantWorkIntent, onAssistantWorkOpened, refusalStatsMachines = null, consoleScope = "local",
}: AppProps = {}) {
  const fleet = useFleet(client)
  useEffect(() => {
    if (fleetList) return
    return onAttentionRead(() => fleet.refresh())
  }, [fleetList, fleet.refresh])
  const light = useConnectionLight(fleet.live, fleet.refresh)
  const machineVersion = useMachineVersion()
  const assistants = useProjectAssistantsHost({
    registry: projectAssistants,
    apiLevel: machineVersion.apiLevel,
    connection: light.state,
    cloud: !!import.meta.env.VITE_HOSTED_CONSOLE,
    language: document.documentElement.lang || "en",
    onOpenWork: onOpenAssistantWork,
  })
  const updateRead = useSyncExternalStore(subscribeUpdate, currentUpdateRead, currentUpdateRead)
  const stagedAppVersion = updateRead?.kind === "status" && updateRead.status.apply?.staged_app ? (updateRead.status.apply.to ?? null) : null

  const tooOld = (id: string) => pageNeedsUpdate(id, PAGE_MODULES, machineVersion.apiLevel)
  const offered = (id: string) => (id === "peer-access" ? !!cloudPeerAccess : ready(id) && !tooOld(id))
  const localOwner = !cloudSessions && !fleetList && !onChooseDashboardMachine
  const knowsHere = (name: string): name is Page =>
    pageAdmitted(name, { knows, peerAccess: !!cloudPeerAccess, operationsAccess: cloudOperationsAccess, localOwner })

  const [page, setPage] = useState<Page>(() => initialShellPage(location.pathname, hasDocumentPageIntent(location.hash)))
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
  const [machine, setMachine] = useState(false)
  useEffect(() => { if (dashboardRequested) setMachine(true) }, [dashboardRequested])
  const closeMachine = useCallback(() => {
    setMachine(false)
    onDashboardClosed?.()
    document.getElementById("machine-dashboard-open")?.focus({ preventScroll: true })
  }, [onDashboardClosed])

  const [, setLoaded] = useState(0)
  const brandRef = useRef<HTMLButtonElement>(null)
  const sidebarRef = useRef<HTMLElement>(null)
  const landOnBrand = useRef(false)

  const surveyAccount = useCloudAccount()
  const [selected, setSelectedState] = useState<string | null>(null)
  const [openId, setOpenState] = useState<string | null>(null)
  const [backgroundFleetClose, setBackgroundFleetClose] = useState<string | null>(null)
  const fleetKey = fleetTarget ? destinationKey(fleetTarget) : null
  const fleetCloseBehindList = backgroundFleetClose !== null && backgroundFleetClose === fleetKey
  useEffect(() => { setBackgroundFleetClose((key) => (key === fleetKey ? key : null)) }, [fleetKey])

  const [view, setViewState] = useState<"list" | "detail">("list")
  const [paneOpen, setPaneState] = useState(true)
  const [filter, setFilterState] = useState("")
  const pageRef = useRef<Page>(page)
  const menuRef = useRef(menu); menuRef.current = menu
  const selectedRef = useRef(selected)
  const openRef = useRef(openId)
  const viewRef = useRef(view)
  const detailStep = useRef(false)
  const paneRef = useRef(paneOpen)
  const filterRef = useRef(filter)
  const setSelected = (id: string | null) => { selectedRef.current = id; setSelectedState(id) }
  const setOpen = (id: string | null) => { openRef.current = id; setOpenState(id) }
  const setView = (to: "list" | "detail") => { viewRef.current = to; setViewState(to) }
  const setPane = (on: boolean) => { paneRef.current = on; setPaneState(on) }
  const setFilter = (q: string) => { filterRef.current = q; setFilterState(q) }

  // effect-exception(boot): Boots the local catalog once and lifts html.booting and the brand focus when it lands; nothing is read into state.
  useEffect(() => {
    void bootLocalCatalog().finally(() => {
      document.documentElement.classList.remove("booting")
      if (landOnBrand.current) { landOnBrand.current = false; brandRef.current?.focus({ preventScroll: true }) }
      setLoaded((n) => n + 1)
    })
  }, [])

  const closeMenu = useCallback(() => {
    const drawer = sidebarRef.current
    if (!drawer || drawer.hidden) return
    if (drawer.contains(document.activeElement)) brandRef.current?.focus({ preventScroll: true })
    setMenu(false)
  }, [])
  useEffect(() => { if (menu && !machineVersion.version) askHealthNow() }, [menu, machineVersion.version])
  useLayoutEffect(() => {
    if (!menu) return
    sidebarRef.current?.querySelector<HTMLElement>('[aria-current="page"]')?.focus({ preventScroll: true })
  }, [menu])

  const go = (to: Page, options?: { hash?: boolean }) => {
    if (!knowsHere(to) || to === pageRef.current) return false
    if (!publish(BEFORE_PAGE_CHANGE, { from: pageRef.current, to, retry: () => goRef.current(to) })) return false
    pageRef.current = to
    setPage(to)
    if (document.documentElement.classList.contains("booting")) landOnBrand.current = true
    else brandRef.current?.focus({ preventScroll: true })
    if (options?.hash !== false) writeHash(pageDestinationHash(to, openRef.current))
    syncCloudScopeForPage(to, focusCloudSessions, options?.hash, onLeaveCloudSessions)
    closeMenu()
    return true
  }

  useEffect(() => {
    if (!focusCloudSessions || pageRef.current === "sessions" || pageRef.current === "work") return
    pageRef.current = "sessions"
    setPage("sessions")
    closeMenu()
  }, [focusCloudSessions])

  useLayoutEffect(() => { document.documentElement.setAttribute("data-page", page) }, [page])
  const goRef = useRef(go); goRef.current = go
  const openedAssistantWork = useRef<string | null>(null)
  useEffect(() => {
    const intent = assistantWorkIntent
    if (!intent || intent.machineID !== fleetReaderMachine || openedAssistantWork.current === intent.token) return
    openedAssistantWork.current = intent.token
    if (intent.current() && PAGE_MODULES.work) { goRef.current("work"); openWorkItem(intent.item) }
    onAssistantWorkOpened?.(intent.token)
  }, [assistantWorkIntent, fleetReaderMachine, onAssistantWorkOpened])

  const askedRef = useRef<string[] | null>(null)
  const openAskedRef = useRef<() => Asked>(() => "none")
  useEffect(() => {
    const routeTo = () => {
      const documentLink = hasDocumentPageIntent(location.hash)
      const hasDestination = !!destinationFromFragment(location.hash)
      const target = resolveHashRoute(location.hash, { documentLink, hasFleetList: !!fleetList, hasDestination, knowsHere })
      const from = pageRef.current
      if (!goRef.current(target, { hash: false }) && target !== from) {
        writeHash("#page=" + encodeURIComponent(from))
        return
      }
      askedRef.current = documentLink || ((cloudSessions || fleetList) && hasDestination) ? null : sessionsInFragment(location.hash)
      if (askedRef.current) openAskedRef.current()
    }
    routeTo()
    window.addEventListener("hashchange", routeTo)
    return () => window.removeEventListener("hashchange", routeTo)
  }, [!!cloudSessions, !!fleetList])

  const receivedRows = fleet.snapshot?.sessions ?? []
  const [started, setStarted] = useState<SessionRow | null>(null)
  useEffect(() => { if (started && receivedRows.some((row) => row.id === started.id)) setStarted(null) }, [receivedRows, started])
  useEffect(() => {
    if (cloudStartedRow && receivedRows.some((row) => row.id === cloudStartedRow.id)) onCloudStartedObserved?.(cloudStartedRow.id)
  }, [receivedRows, cloudStartedRow, onCloudStartedObserved])

  const availableRows = deriveAvailableRows(receivedRows, started ?? cloudStartedRow)
  const unfilteredRows = useMemo(() => withConfirmedFleetTitle(
    identifyOpenedFleetRow(
      fleetTarget && fleetReaderMachine === fleetTarget.machineID && fleetTargetRow &&
        fleetTargetRow.id === fleetTarget.sessionID &&
        fleetTargetRow.execution_generation === fleetTarget.executionGeneration &&
        !availableRows.some((row) => row.id === fleetTarget.sessionID && row.execution_generation === fleetTarget.executionGeneration)
        ? [...availableRows, fleetTargetRow]
        : availableRows,
      fleetTarget, fleetReaderMachine, fleetTargetIdentity,
    ),
    fleetTarget, fleetReaderMachine, confirmedTitle,
  ), [availableRows, fleetTarget && destinationKey(fleetTarget), fleetReaderMachine, fleetTargetRow,
    fleetTargetIdentity?.machineScope, fleetTargetIdentity?.coordinatorBound, confirmedTitle])

  const closingRows = useClosingRows()
  const closeScope = fleetReaderMachine ?? null
  const rows = useMemo(() => (closingRows.size
    ? unfilteredRows.filter((row) => !closingRows.has(closingRowKey(closeScope, row)))
    : unfilteredRows), [unfilteredRows, closeScope, closingRows])
  useEffect(() => {
    if (!fleetList && fleet.snapshot?.scan.complete && closingRows.size) {
      observeClosingRows(closeScope, new Set(unfilteredRows.map((row) => closingRowKey(closeScope, row))))
    }
  }, [fleetList, fleet.snapshot, closeScope, unfilteredRows, closingRows])

  const fleetDetailPending = isFleetDetailPending({
    hasFleetList: !!fleetList, fleetTarget, fleetCloseBehindList, fleetReaderMachine, rows,
  })
  useEffect(() => { onFleetDetailPending?.(fleetDetailPending) }, [fleetDetailPending, onFleetDetailPending])
  const rowsRef = useRef(rows); rowsRef.current = rows
  const snapshotRef = useRef(fleet.snapshot); snapshotRef.current = fleet.snapshot

  const focusRow = (node: HTMLElement) => {
    node.focus({ preventScroll: true })
    node.scrollIntoView({ block: "nearest", behavior: prefersReducedMotion ? "auto" : "smooth" })
  }
  const select = (id: string) => {
    if (!rowsRef.current.some((r) => r.id === id)) return
    setSelected(id)
    const node = sessionRowNode(id)
    if (node) focusRow(node)
  }
  const move = (delta: number) => {
    if (fleetList) {
      const visible = [...document.querySelectorAll<HTMLElement>('.cloud-all-list-scroll li.projected-row[role="option"]')]
        .filter((row) => !row.closest("[inert]") && row.getClientRects().length > 0)
      if (!visible.length) return
      const at = visible.findIndex((row) => row === document.activeElement)
      const from = at >= 0 ? at : visible.findIndex((row) => row.getAttribute("aria-selected") === "true")
      focusRow(visible[nextMoveIndex(from, visible.length, delta)])
      return
    }
    const drawn = document.getElementById("rows")
    const ids = drawn?.querySelector(".session-board-group")
      ? [...drawn.querySelectorAll<HTMLElement>('li[role="option"][data-id]')].map((row) => row.dataset.id!)
      : L.orderedRows().filter((row) => matchesLocalStateFilter(row, statusFilter)).map((row) => row.id)
    if (!ids.length) return
    const at = selectedRef.current ? ids.indexOf(selectedRef.current) : -1
    select(ids[nextMoveIndex(at, ids.length, delta)])
  }

  const closing = () => getClosingId() !== null || document.getElementById("detail-head")?.dataset.closing === "on"
  const openSession = (id: string, keepFocus = false, arrived = false) => {
    if (!rowsRef.current.some((r) => r.id === id)) return
    if (closing() && openRef.current === id) return
    if (!fleetList) {
      void fetch("/v1/sessions?look=" + encodeURIComponent(id), { cache: "no-store" })
        .then((answer) => { if (answer.ok) fleet.refresh() }, () => undefined)
    }
    go("sessions")
    setSelected(id)
    setOpen(id)
    const videoAddress = arrived && !!videoLocatorFromHash(location.hash)
    if (isPhoneViewport()) {
      if (viewRef.current !== "detail" && !videoAddress) releaseKeyboardFocus()
      setView("detail")
      if (!videoAddress) {
        stepIntoDetail(id, fleetList && fleetTarget ? listAddress() + destinationFragmentWithOutput(fleetTarget, location.hash) : listAddress() + sessionFragment(id), arrived, detailStep)
      }
    } else {
      if (!paneRef.current) setPane(true)
      if (!videoAddress) writeHash(fleetList && fleetTarget ? destinationFragmentWithOutput(fleetTarget, location.hash) : sessionFragment(id))
    }
    if (!keepFocus && !isPhoneViewport() && !videoAddress) sessionRowNode(id)?.focus({ preventScroll: true })
  }

  const localViewSource = useLocalPluginSource(rows, fleet.live, fleet.loaded, openSession, openId)
  const showViewPane = useRef(() => {})
  const plugins = useViewPlugins(viewPluginSources ?? [localViewSource], document.documentElement.lang || "en", () => showViewPane.current())
  const localBoards = useLocalSessionBoards(fleet.live)
  const boardSource = sessionBoardSource ?? localBoards
  const availableBoardTargets = sessionBoardTargets ?? (boardSource ? [{
    source: boardSource, machine: fleetReaderMachine ?? undefined, label: quotaMachineName ?? "",
    candidates: rows.flatMap((row) => {
      if (row.source && row.source.freshness !== "current") return []
      const actor = sessionBoardActor(row.assistant, row.sessionId, detailSessionName(row), row.persona, row.icon)
      return actor ? [actor] : []
    }),
  }] : [])
  const detailID = sessionDetailID(openId, fleetList && !fleetCloseBehindList ? fleetTarget : null, fleetReaderMachine, rows)
  const detailShown = page === "sessions" && (isPhoneViewport() ? view === "detail" : paneOpen)
  const currentSession = detailID && detailShown ? rows.find((row) => row.id === detailID) : undefined
  const currentLead = currentSession && sessionBoardActor(currentSession.assistant, currentSession.sessionId, "")?.id
  const boardTargets = availableBoardTargets.map((target) => ({
    ...target,
    preferredLead: (!fleetList || (fleetTarget && target.machine === fleetTarget.machineID)) ? currentLead : undefined,
  }))
  useChannel(COPILOT_SESSION_BOARDS, () => boardTargets)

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

  const openAsked = (): Asked => {
    const answer = askedSession(askedRef.current, rowsRef.current, snapshotRef.current?.scan.complete ?? false)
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

  const openedFleetKey = useRef<string | null>(null)
  useEffect(() => {
    if (!fleetList || !fleetTarget) return
    go("sessions", { hash: false })
    if (isPhoneViewport()) {
      setView("detail")
      stepIntoDetail(fleetTarget.sessionID, listAddress() + destinationFragmentWithOutput(fleetTarget, location.hash), true, detailStep)
    } else if (!paneRef.current) setPane(true)
  }, [fleetList && fleetTarget ? destinationKey(fleetTarget) : null])
  // effect-exception(other): Opens the fleet target's Session once its rich row arrives; navigation, not a read.
  useEffect(() => {
    if (!fleetList || !fleetTarget) { openedFleetKey.current = null; return }
    if (fleetReaderMachine !== fleetTarget.machineID) return
    const row = rows.find((candidate) => candidate.id === fleetTarget.sessionID && candidate.execution_generation === fleetTarget.executionGeneration)
    const key = destinationKey(fleetTarget)
    if (row && !fleetCloseBehindList && openedFleetKey.current !== key) {
      openedFleetKey.current = key
      openSession(row.id, true, true)
    }
  }, [fleetList, fleetReaderMachine, fleetTarget?.machineID, fleetTarget?.sessionID, fleetTarget?.executionGeneration, fleetCloseBehindList, rows])

  useEffect(() => {
    if (!fleetList || !fleetActionIntent || !fleetTarget ||
      destinationKey(fleetActionIntent.target) !== destinationKey(fleetTarget) ||
      fleetReaderMachine !== fleetActionIntent.target.machineID) return
    const row = rows.find((candidate) => candidate.id === fleetActionIntent.target.sessionID && candidate.execution_generation === fleetActionIntent.target.executionGeneration)
    if (!row || (fleetActionIntent.kind === "archive" && !row.sessionId)) return
    onFleetActionIntentHandled?.()
    requestConfirm({ kind: fleetActionIntent.kind, id: row.id, subject: fleetActionIntent.title, focus: "cancel" })
  }, [fleetList, fleetActionIntent, fleetTarget, fleetReaderMachine, rows])
  useEffect(() => {
    if (!fleetList || !fleetCloseIntent || !fleetTarget ||
      destinationKey(fleetCloseIntent.target) !== destinationKey(fleetTarget) ||
      fleetReaderMachine !== fleetCloseIntent.target.machineID) return
    const row = rows.find((candidate) => candidate.id === fleetCloseIntent.target.sessionID && candidate.execution_generation === fleetCloseIntent.target.executionGeneration)
    if (!row && !fleetCloseIntent.recovered) return
    onFleetCloseIntentHandled?.()
    requestConfirm({ kind: fleetCloseIntent.kind ?? "end", id: fleetCloseIntent.target.sessionID, subject: fleetCloseIntent.title, focus: "cancel" })
  }, [fleetList, fleetCloseIntent, fleetTarget, fleetReaderMachine, rows])

  showViewPane.current = () => { if (pageRef.current !== "sessions") go("sessions"); if (openRef.current) closeDetail() }
  const closeDetail = (settled = false, holdFleetTarget = false) => {
    if (!settled && openRef.current && closing()) return
    setOpen(null)
    if (fleetList) {
      setView("list")
      writeHash("#all-machines")
      setBackgroundFleetClose(holdFleetTarget ? fleetKey : null)
      if (!holdFleetTarget) onFleetClose?.()
      return
    }
    if (isPhoneViewport()) { setView("list"); leaveAddress({ view: "list" }) }
    else if (namesSession(location.hash)) leaveAddress(history.state)
  }

  const firstList = useRef(true)
  const pinnedPaneRef = useRef(plugins.pinnedPane); pinnedPaneRef.current = plugins.pinnedPane
  // effect-exception(other): Reconciles the selection and opens the first Session after each list; navigation, not a read.
  useEffect(() => {
    const rec = reconcileShellSelection({
      selected: selectedRef.current, openId: openRef.current, rows,
      hasFleetList: !!fleetList, hasFleetTarget: !!fleetTarget,
    })
    if (rec.clearSelected) setSelected(null)
    if (rec.openAction === "clear_only") setOpen(null)
    else if (rec.openAction === "close_detail") closeDetail()
    const asked = openAsked()
    if (firstList.current && (rows.length || asked === "gone")) {
      firstList.current = false
      if (pageRef.current === "sessions" && asked !== "opened" && !fleetList) {
        const ordered = L.orderedRows()
        const top = ordered[0]
        if (top) {
          if (isPhoneViewport() || asked !== "none" || pinnedPaneRef.current) setSelected(top.id)
          else {
            const initial = pickInitialDesktopSession(ordered)
            if (initial) openSession(initial, true)
          }
        }
      }
    }
  }, [rows])

  useEffect(() => { Info.follow() }, [rows, openId])

  const closeTarget = (id: string) => resolveCloseTarget({
    id, fleetCloseBehindList, page: pageRef.current, fleetTarget, hasFleetList: !!fleetList,
    closeScope, unfilteredRows, titleOf: detailSessionName,
  })
  const releaseFleetClose = (key: string) => {
    if (fleetList && fleetKey === key && openRef.current === null && viewRef.current === "list") {
      setBackgroundFleetClose(null)
      onFleetClose?.()
    }
  }
  const layoutRef = useRef({ closeDetail, closeTarget, releaseFleetClose, refresh: fleet.refresh, titleSaved: onTitleSaved, receiveTitle: fleet.titleSaved })
  layoutRef.current = { closeDetail, closeTarget, releaseFleetClose, refresh: fleet.refresh, titleSaved: onTitleSaved, receiveTitle: fleet.titleSaved }
  useEffect(() => {
    hostInfo({
      openId: () => openRef.current,
      writable: () => true,
      refreshSessions: (id, title) => {
        layoutRef.current.receiveTitle(id, title)
        layoutRef.current.titleSaved?.(id, title)
        layoutRef.current.refresh()
      },
    })
    hostConfirm({
      openId: () => openRef.current,
      writable: () => true,
      closeDetail: (holdFleetTarget) => layoutRef.current.closeDetail(true, holdFleetTarget),
      releaseFleetClose: (key) => layoutRef.current.releaseFleetClose(key),
      closeTarget: (id) => layoutRef.current.closeTarget(id),
      refresh: () => layoutRef.current.refresh(),
    })
  }, [])

  useChannel(GO_PAGE, (want: PageRequest | undefined) => {
    if (want?.page && knows(want.page)) goRef.current(want.page, { hash: want.hash })
  })
  useChannel(COPILOT_TITLE, (detail) => {
    if (!detail?.sessionID || typeof detail.title !== "string") return
    layoutRef.current.receiveTitle(detail.sessionID, detail.title)
    layoutRef.current.titleSaved?.(detail.sessionID, detail.title)
    layoutRef.current.refresh()
  })
  useChannel(COPILOT_OPEN, (detail) => {
    if (cloudSessions || fleetList || !detail?.sessionID) return undefined
    const known = rowsRef.current.some((r) => r.id === detail.sessionID && (!detail.conversationID || r.sessionId === detail.conversationID))
    if (known) openSession(detail.sessionID)
    return known
  })
  useChannel(OPEN_INFO, () => { if (openRef.current) Info.open() })
  useChannel(OPEN_CONFIRM, (ask: ConfirmRequest | undefined) => {
    ActionConfirm.open(ask?.kind || "end", ask?.id, ask?.opener, undefined, { subject: ask?.subject, focus: ask?.focus })
  })

  useEffect(() => {
    const onPop = (event: PopStateEvent) => {
      if (assistants.openedRef.current || plugins.openedRef.current || !isPhoneViewport()) return
      if (hasDocumentIntent(location.hash)) return
      if ((event.state as { view?: unknown } | null)?.view === "detail") return
      if (pageRef.current === "sessions" && viewRef.current === "detail") layoutRef.current.closeDetail()
    }
    const onResize = () => {
      if (!isPhoneViewport()) setView("list")
      else if (openRef.current) {
        if (pageRef.current === "sessions" && viewRef.current !== "detail") stepIntoDetail(openRef.current, location.href, true, detailStep)
        setView("detail")
      }
    }
    window.addEventListener("popstate", onPop)
    window.addEventListener("resize", onResize)
    return () => { window.removeEventListener("popstate", onPop); window.removeEventListener("resize", onResize) }
  }, [])

  useShellKeyboard({
    assistantsOpenedRef: assistants.openedRef, pluginsOpenedRef: plugins.openedRef,
    menuRef, pageRef, openRef, selectedRef, viewRef, paneRef, filterRef,
    hasCloudSessions: !!cloudSessions, hasFleetList: !!fleetList, offered, go,
    openMenu: () => setMenu(true), closeMenu, setView, setPane, setFilter, move, select,
    openSession: (id) => openSession(id), closeDetail: () => closeDetail(),
  })

  const openDashboard = () => (onChooseDashboardMachine ? onChooseDashboardMachine() : setMachine(true))

  return (
    <>
      <AppHeader
        menu={menu} brandRef={brandRef} onToggleMenu={() => (menu ? closeMenu() : setMenu(true))}
        onOpenDashboard={openDashboard} hasFleetList={!!fleetList} hideSessionCounts={hideSessionCounts}
        statusFilter={statusFilter} onStatusFilter={setStatusFilter} fleet={fleet}
        cloudMachineOffline={cloudMachineOffline} cloudPairingProgress={cloudPairingProgress}
        aside={aside} light={light} apiLevel={machineVersion.apiLevel}
      />
      <AppSidebar
        page={page} menu={menu} sidebarRef={sidebarRef} brandRef={brandRef} closeMenu={closeMenu}
        go={(to) => { go(to) }} offered={offered} tooOld={tooOld} onOpenDashboard={openDashboard}
        pluginsManagerLabel={plugins.managerLabel} onOpenPluginsManager={plugins.openManager}
        hasCloudPeerAccess={!!cloudPeerAccess} hasSurveyAccount={!!surveyAccount}
        cloudOperationsAccess={cloudOperationsAccess} cloudOperationsAttention={cloudOperationsAttention}
        localStatsOwner={!cloudOperationsAccess && localOwner} focusCloudSessions={focusCloudSessions}
        machineVersion={machineVersion} stagedAppVersion={stagedAppVersion}
      />
      {cloudSessions ? (page === "sessions" ? cloudSessions : null) : (
        <SessionsPage
          rows={rows} statusFilter={statusFilter} onStatusFilter={setStatusFilter}
          loaded={fleet.loaded} arrived={fleet.snapshot !== null} live={fleet.live}
          machineOffline={cloudMachineOffline}
          emptyAuthoritative={fleet.snapshot?.scan.emptyAuthoritative ?? false}
          scanIncomplete={!fleet.snapshot || !fleet.snapshot.scan.complete}
          readingSource={fleet.snapshot?.scan.source} scanNotes={fleet.snapshot?.scan.notes} scanSources={fleet.snapshot?.scan.sources}
          shown={page === "sessions" && !assistants.opened && !plugins.opened}
          view={view} paneOpen={paneOpen} filter={filter} onFilter={setFilter}
          selected={selected} openId={detailID} onOpen={(id) => openSession(id)}
          onOpenFleetSession={onOpenFleetSession} onBack={() => closeDetail()}
          onDid={fleet.refresh} onStarted={openStarted}
          streamTasks={fleet.tasksLive ? fleet.tasks : null}
          fleetList={fleetList?.(filter, setFilter)} sessionBoardSource={boardSource}
          fleetDetailKey={fleetList && fleetTarget && !fleetCloseBehindList
            ? JSON.stringify([fleetTarget.machineID, fleetTarget.sessionID, fleetTarget.executionGeneration, executionReadRevision])
            : undefined}
          fleetCoordinatorBound={!!fleetList && !!fleetTarget && fleetTargetIdentity?.machineScope === true && fleetTargetIdentity.coordinatorBound === true}
          fleetDetailPending={fleetDetailPending} readerMachine={fleetReaderMachine}
          fleetDetailProblem={fleetList && fleetTarget && !fleetCloseBehindList ? fleetDetailProblem : null}
          viewPane={plugins.viewPane} viewReturn={plugins.viewReturn}
        />
      )}
      {cloudPeerAccess && (
        <section id="peer-access" className="page cloud-peer-access-page" data-page-view="peer-access" hidden={page !== "peer-access"} aria-labelledby="peer-access-title">
          {typeof cloudPeerAccess === "function" ? cloudPeerAccess(page === "peer-access") : cloudPeerAccess}
        </section>
      )}
      <RefusalStatsMachinesContext.Provider value={refusalStatsMachines}>
        <LazyPageOutlet activePage={page} modules={PAGE_MODULES} knowsHere={knowsHere} scope={consoleScope} onSessions={() => { go("sessions") }} />
      </RefusalStatsMachinesContext.Provider>
      {!surveyAccount ? <SurveyCoordinator /> : null}
      <QuotaBar
        mobileListShown={page === "sessions" && view === "list" && !machine}
        quotaScope={fleetReaderMachine} machineName={quotaMachineName} offline={!!cloudMachineOffline}
        inert={assistants.opened || plugins.opened}
        accessory={<>{assistants.dock}{plugins.dock}<SessionBoardDock targets={boardTargets} /></>}
      />
      <Overlays /><ComputerGlobalOverlay />
      <MachineDashboardHost
        open={machine} openExternal={onChooseDashboardMachine} onRequestOpen={() => setMachine(true)}
        source={dashboardSource} fallbackSessions={fleet.snapshot?.sessions ?? []} onClose={closeMachine}
        onClawdfather={(id) => {
          closeMachine()
          if (dashboardSource) { dashboardSource.onClawdfather(id); return }
          if (id) openSession(id)
          else Start.openMachine()
        }}
      />
      <NewBuild />
      <CopilotDockView />
      {assistants.content}
      {plugins.content}
    </>
  )
}

function useConnectionLight(live: boolean, onRetry: () => void): ConnectionLight {
  const read = useMemo(() => () => client.health(), [])
  const [answered, setAnswered] = useState(false)
  const relayed = followsRelay() || !!import.meta.env.VITE_HOSTED_CONSOLE
  const { data, error: healthError, poke } = usePoll(read, healthPace({ live, answered, relayed }))
  useEffect(() => { setHealthAsker(poke); return () => setHealthAsker(null) }, [poke])
  useEffect(() => { if (data !== null) setAnswered(true) }, [data])
  const state = connectionLightState(live, data !== null, healthError !== null)
  const version = (data as unknown as { version?: unknown } | null)?.version
  useEffect(() => {
    if (!data) return
    publishMachineVersion(machineVersionFromHealth(data))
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

export { ClawdlineClient }

import type { WorkDestination } from "../project-assistants/work-destination"
import { onStatusRefresh } from "../status-refresh.js"
import { supportWord } from "../support/words.js"
import type { AssistantWorkIntent } from "./project-assistants.js"
import { words as assistantWords } from "../project-assistants/words.js"
import { errorCode as assistantErrorCode } from "../project-assistants/client.js"
import { toast } from "../overlays/toast.js"
import { dashboardFetch } from "./dashboard-reader.js"
import { useConsoleMachines } from "../pages/refusal-stats/useCloudMachines.js"
import { readMachineUsage } from "../machine/read.js"
import { SurveyCoordinator } from "../onboarding/Survey.js"
import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react"
import { flushSync } from "react-dom"
import type { SessionRow } from "@clawdline/contract"
import App from "../App.js"
import { sessionAddressChanged } from "../overlays/events.js"
import { CLOSE_EXECUTION_CHANGED, COPILOT_FLEET, COPILOT_MACHINES, COPILOT_OPEN, READ_EXECUTION_CHANGED } from "../bus/channels.ts"
import { useChannel } from "../bus/use-channel.ts"
import type { ConnectionLight } from "../connection-state.js"
import * as L from "../legacy/bridge.js"
import { nextWord } from "../next-strings.js"
import { bootCatalog } from "../catalog.js"
import { cardsAreFor } from "../session/send.js"
import { namesSession, sessionFragment } from "../session/address.js"
import { startedRow } from "../session/started-row.js"
import {
  cloudOnboardingMode,
  cloudViewerDeviceMetadata,
  newCloudSession,
  type CloudClientHandle,
  type CloudMachine,
  type CloudUpdate,
  type RecoverableCloudSession,
} from "./copied.js"
import { keepConnectedRecovering, type RecoveringCloudConnection } from "./recovery-line.js"
import { afterForget, forgetMachine, type ForgetOutcome } from "./forget.js"
import { renameMachine, type RenameOutcome } from "./rename.js"
import { setMachineForgetting, setMachinePairing } from "../legacy/devices-bridge.js"
import { consoleScopeKey, isBoardHash, leaveMachineScope, prepareAllMachinesScope, publishBoardMachineSwitch } from "./board-machine-switch.js"
import { ownerDiagnostics } from "./health-owner/client.js"
import { watchIdentityPairing, type HandoverSession } from "./health-owner/handover.js"
import { IdentityHandoverDialog } from "./health-owner/IdentityHandoverDialog.js"
import { VIEWER_HEALTH_BUILD_FLAG, ViewerHealthLifecycle } from "../health-viewer/lifecycle.js"
import { machinePaired } from "./pairing-completion.js"
import { forgetPersonas } from "../personas.js"
import { forgetSkillFeeds } from "../session/skill-feed.js"
import { accountMachineForConfirmation, accountMachineRoster, machineIdentityFacts, withAccountNames } from "./unpaired-rows.js"
import { watchInvitations } from "./pair.js"
import { PairingOverlay, PairingProgressButton } from "./PairPanel.js"
import { useEvery, useStore } from "../reads/hooks.js"
import { readThroughRelay } from "./install.js"
import { clearTerminalCloseStates } from "./terminal-close-state.js"
import { machineForAddress } from "./document-target.js"
import { openingFor } from "./opening.js"
import { toolMovesConsole } from "./machine-tool.js"
import { CloudAccountContext } from "./account-context.js"
import { machinesByCapability, watchStoredMachinePairings } from "./machine-access.js"
import { fleetReaderMachine, type ScheduleMachine } from "./schedule-machines.js"
import { CloudRuntimeController } from "./runtime-controller.ts"
import { browserCloudRuntimeSinks } from "./runtime-sinks.ts"
import { catalogURL } from "./strings.js"
import type { RelayReader } from "./relay-reader.js"
import { OPENED_ROW_QUIET_MS, openedRowShow } from "./opened-row.js"
import type { MachineToolbarAction } from "./FleetSessionList.js"
import { carrierReading, type CarrierReading } from "./carrier-state.js"
import { CloudSessionSheets, type PendingMachineAction } from "./CloudSessionSheets.js"
import {
  destinationAvailable, destinationFragment, destinationFromFragment, destinationKey,
  SessionExecutionRecovery, supersedingDestination,
  type FleetDetailProblem, type MachineSessionProjection, type SessionDestination, type SessionProjectionSource,
} from "./all-machine-sessions.js"
import { statusSource } from "./status-source.js"
import { statusProjection } from "./status-projection.js"
import "./cloud.css"
import { GateCard } from "./CloudGateCard.js"
import { CloudMachineSwitcher } from "./CloudMachineSwitcher.js"
import {
  CHOSEN, MACHINE_PRESENCE_RECHECK_MS, PENDING_TOOL, READ_PROBLEM_SHOW_AFTER_MS,
  SIGNED_IN, fleetDetailAnswer, pendingMachineTool, present, readDeclaration,
} from "./cloud-gate-helpers.js"
import {
  CloudGateFleetBuffer, cloudGateReducer, deriveGateCardScreen, deriveShownMachines,
  initialCloudGateState, type FleetPresentationEntry,
} from "./cloud-gate-state.ts"
import { buildCloudPairingProps, useCloudPairing } from "./cloud-gate-pairing.ts"
import {
  admitFleetMutationOnClient,
  applyCloudConnectionUpdate,
  buildCloudBoardTargets,
  buildCloudDashboardSource,
  buildCloudViewSources,
  buildCopilotMachines,
  buildScheduleMachines,
  CloudFleetListView,
  CloudMachineConnectionSheet,
  CloudPeerAccessView,
  CloudReadProblemBanner,
  cloudSessionBoardSourceFor,
  createCloudAssistantRegistry,
  createCloudRelayReader,
  installCloudTransportSeams,
  pickCloudInstallMachine,
  resolveCopilotOpen,
  syncCloudAssistantGrants,
} from "./cloud-gate-views.tsx"
import { attentionWatch, type Attention } from "./admin/health/attention.js"
export { readDeclaration, type Declared } from "./cloud-gate-helpers.js"

export function CloudGate({ declared, sessionSource = null }: { declared: string; sessionSource?: SessionProjectionSource | null }) {
  const transport = useMemo(() => readDeclaration(declared), [declared])
  const [words, setWords] = useState(false)
  const [, redraw] = useState(0)
  const [gate, dispatch] = useReducer(cloudGateReducer, transport, initialCloudGateState)
  const {
    screen, who, handoverAccount, managingMachines, machineList, problem, chosen,
    forgotten, names, registered, rosterPending, rosterFailed, operationsAccess, clientEpoch, connectionVersion,
  } = gate
  const machines = machineList.phase === "ready" ? machineList.machines : null

  const problemKey = problem ? problem.machine + ":" + problem.code : ""
  const [problemHeldMs, setProblemHeldMs] = useState(0)
  useEffect(() => {
    setProblemHeldMs(0)
    if (!problemKey) return
    const shownTimer = setTimeout(() => setProblemHeldMs(READ_PROBLEM_SHOW_AFTER_MS), READ_PROBLEM_SHOW_AFTER_MS)
    return () => clearTimeout(shownTimer)
  }, [problemKey])

  const [fleetScope, setFleetScope] = useState(() => location.hash === "#all-machines" || !!destinationFromFragment(location.hash))
  const headerMachine = useRef<string | null>(null)
  headerMachine.current = fleetScope ? null : chosen?.id ?? null
  const fleetScopeRef = useRef(fleetScope)
  fleetScopeRef.current = fleetScope
  const [fleetTarget, setFleetTarget] = useState<SessionDestination | null>(() => destinationFromFragment(location.hash))
  const executionRecovery = useRef(new SessionExecutionRecovery())
  const [confirmedStart, setConfirmedStart] = useState<{ machineID: string; row: SessionRow } | null>(null)
  const startedObserved = useCallback((id: string) => {
    setConfirmedStart((current) => current?.row.id === id ? null : current)
  }, [])
  useEffect(() => {
    const followNotification = () => {
      const destination = destinationFromFragment(location.hash)
      if (!destination) return
      executionRecovery.current.reset()
      setFleetScope(true)
      setFleetTarget(destination)
    }
    window.addEventListener("hashchange", followNotification)
    return () => window.removeEventListener("hashchange", followNotification)
  }, [])

  const [fleetDetailProblem, setFleetDetailProblem] = useState<({ key: string; retryable?: boolean } & FleetDetailProblem) | null>(null)
  const fleetDetailRetry = useRef({ key: "", failures: 0 })
  const [fleetReadAgain, setFleetReadAgain] = useState(0)
  const [executionReadRevision, setExecutionReadRevision] = useState(0)
  const [rowPending, setRowPending] = useState(false)
  const [rowAbsent, setRowAbsent] = useState<string | null>(null)
  const noteRowPending = useCallback((pending: boolean) => setRowPending(pending), [])
  const [readerMachine, setReaderMachine] = useState<string | null>(null)
  const fleetTargetRef = useRef<SessionDestination | null>(null)
  fleetTargetRef.current = fleetScope ? fleetTarget : null

  const fleetBuffer = useMemo(() => new CloudGateFleetBuffer(), [])
  const fleetSnapshot = useStore(fleetBuffer)
  const noteFleetWakeAvailability = useCallback((machineID: string, ready: boolean) => {
    fleetBuffer.setWakeAvailability(machineID, ready)
  }, [fleetBuffer])
  const noteFleetProjection = useCallback((machineID: string, reading: MachineSessionProjection) => {
    fleetBuffer.recordProjection(machineID, reading)
  }, [fleetBuffer])
  const noteFleetPresentations = useCallback((machineID: string, rows: readonly FleetPresentationEntry[]) => {
    fleetBuffer.recordPresentations(machineID, rows)
    if (reader.current?.machine === machineID && client.current) reader.current.attach(client.current)
  }, [fleetBuffer])

  const attentionOrigin = operationsAccess && transport.kind === "cloud" ? transport.config.apiOrigin : null
  const attention = useMemo(() => attentionOrigin === null ? null : attentionWatch(attentionOrigin, (...a) => fetch(...a)), [attentionOrigin])
  const [operationsAttention, setOperationsAttention] = useState<Attention | null>(null)
  useEffect(() => { setOperationsAttention(null); return attention?.subscribe(setOperationsAttention) }, [attention])

  const consoleUp = !!chosen && screen.at === "console"
  const reading = readerMachine ?? chosen?.id ?? null
  useEffect(() => {
    const machine = fleetScope && fleetTarget ? fleetTarget.machineID : reading
    if (!consoleUp || !machine) return
    if (fleetScope && !fleetTarget) client.current?.disableClassicSessionView?.()
    else client.current?.enableClassicSessionView?.(machine, fleetScope ? fleetTarget?.sessionID : undefined)
  }, [reading, fleetScope, fleetTarget && destinationKey(fleetTarget), consoleUp])

  const [pendingTool, setPendingTool] = useState<PendingMachineAction | null>(pendingMachineTool)
  const [switcherOpen, setSwitcherOpen] = useState(false)
  const [dashboardPicker, setDashboardPicker] = useState(false)
  const [dashboardMachine, setDashboardMachine] = useState<CloudMachine | null>(null)
  const switchOpener = useRef<HTMLElement | null>(null)
  const dashboardClosed = useCallback(() => setDashboardMachine(null), [])
  const dashboardRead = useMemo(() => dashboardMachine ? dashboardFetch(dashboardMachine.id, () => client.current) : undefined, [dashboardMachine?.id])
  const readDashboardUsage = useMemo(() => dashboardRead ? () => readMachineUsage(dashboardRead) : undefined, [dashboardRead])
  const switcherRef = useRef<HTMLDivElement>(null)
  const switchButtonRef = useRef<HTMLButtonElement>(null)
  const closeSwitcher = useCallback(() => {
    if (switcherRef.current?.querySelector(".cloud-switch-menu")?.contains(document.activeElement)) {
      (switchOpener.current ?? switchButtonRef.current)?.focus({ preventScroll: true })
    }
    setSwitcherOpen(false)
    setDashboardPicker(false)
  }, [])

  const [asking, setAsking] = useState<CloudMachine | null>(null)
  const [forgetting, setForgetting] = useState(false)
  const [told, setTold] = useState<{ machine: string; outcome: ForgetOutcome } | null>(null)
  const forgetReturn = useRef<"machines" | "console">("machines")
  const [naming, setNaming] = useState<CloudMachine | null>(null)
  const [renaming, setRenaming] = useState(false)
  const [renamed, setRenamed] = useState<{ machine: string; outcome: RenameOutcome } | null>(null)
  const [connectionMachineID, setConnectionMachineID] = useState<string | null>(null)
  const runtime = useMemo(() => new CloudRuntimeController(browserCloudRuntimeSinks()), [])

  const namesRef = useRef(names); namesRef.current = names
  const registeredRef = useRef(registered); registeredRef.current = registered
  const gone = useRef<readonly string[]>([]); gone.current = forgotten
  const machinesRef = useRef(machines); machinesRef.current = machines

  const readAccountRoster = useCallback((apiOrigin: string) => {
    const request = runtime.beginRosterRequest()
    if (request === null) return
    dispatch({ type: "roster_loading" })
    runtime.setRosterStatus(request, "loading")
    void accountMachineRoster(apiOrigin).then((roster) => {
      if (!runtime.isCurrentRosterRequest(request)) return
      if (!roster) {
        namesRef.current = new Map()
        registeredRef.current = new Map()
        dispatch({ type: "roster_failed" })
        runtime.setRosterStatus(request, "failed", () => readAccountRoster(apiOrigin))
        return
      }
      namesRef.current = roster.names
      registeredRef.current = roster.registered
      dispatch({ type: "roster_loaded", names: roster.names, registered: roster.registered, revoked: [...roster.revoked] })
      runtime.setRosterStatus(request, "ready")
    })
  }, [runtime])

  const claimedPairings = useRef(new Set<string>())
  const session = useRef<RecoverableCloudSession | null>(null)
  const line = useRef<RecoveringCloudConnection | null>(null)
  const client = useRef<CloudClientHandle | null>(null)
  const startCloudInstallRef = useRef<() => boolean>(() => false)
  const currentActionClient = useCallback(() => client.current, [])
  const currentSession = useCallback(() => session.current, [])

  const [assistantRefresh, setAssistantRefresh] = useState(0)
  const webBuild = transport.kind === "cloud" ? transport.config.build : ""
  const assistantRegistry = useMemo(
    () => createCloudAssistantRegistry(who?.account, webBuild, currentActionClient),
    [who?.account, webBuild, currentActionClient],
  )
  const assistantRegistryRef = useRef(assistantRegistry); assistantRegistryRef.current = assistantRegistry
  const [assistantWorkIntent, setAssistantWorkIntent] = useState<AssistantWorkIntent | null>(null)
  const assistantWorkRequest = useRef(0)
  const assistantWorkOpened = useCallback((token: string) => setAssistantWorkIntent((held) => held?.token === token ? null : held), [])
  useEffect(() => () => assistantRegistry?.revoke(), [assistantRegistry])
  useEffect(() => {
    if (!assistantRegistry || !machines) return
    syncCloudAssistantGrants({ registry: assistantRegistry, machines, forgotten, deviceID: who?.device, getClient: currentActionClient })
  }, [assistantRegistry, machines, clientEpoch, who?.device, forgotten, assistantRefresh, currentActionClient])

  const clientChanges = useRef(new Set<() => void>())
  const liveSessionSource = useMemo(() => sessionSource ?? statusSource(() => client.current, (listener) => {
    clientChanges.current.add(listener)
    return () => { clientChanges.current.delete(listener) }
  }), [sessionSource])
  const carrierOf = useCallback((machine: string): CarrierReading | null => {
    const facts = client.current?.carrierFacts?.(machine)
    return facts ? carrierReading(facts) : null
  }, [])
  const admitFleetMutation = useCallback(
    (target: SessionDestination) => admitFleetMutationOnClient(target, currentActionClient, liveSessionSource),
    [currentActionClient, liveSessionSource],
  )

  useEffect(() => clearTerminalCloseStates(), [who?.account])
  useEffect(() => ownerDiagnostics.bind(who?.account || null, null), [who?.account])
  const viewerHealth = useRef<ViewerHealthLifecycle | null>(null)
  if (!viewerHealth.current) viewerHealth.current = new ViewerHealthLifecycle({ enabled: VIEWER_HEALTH_BUILD_FLAG })
  useEffect(() => {
    viewerHealth.current?.update({
      apiOrigin: transport.kind === "cloud" ? transport.config.apiOrigin : null,
      signedIn: !!who?.account && screen.at !== "sign_in" && screen.at !== "revoked",
      account: who?.account || null,
      targetMachineId: chosen?.id ?? null,
    })
  }, [transport, who?.account, screen.at, chosen?.id])
  useEffect(() => () => viewerHealth.current?.stop(), [])
  useEffect(() => {
    if (transport.kind !== "cloud" || !handoverAccount) return
    return watchIdentityPairing(window, {
      apiOrigin: transport.config.apiOrigin,
      account: handoverAccount,
      session: () => session.current as unknown as HandoverSession | null,
      fetch: (input, init) => fetch(input, init),
    })
  }, [transport, handoverAccount])

  const reader = useRef<RelayReader | null>(null)
  const unlisten = useRef<(() => void) | null>(null)
  const recheck = useRef<ReturnType<typeof setTimeout> | null>(null)
  useEffect(() => () => runtime.dispose(), [runtime])

  // effect-exception(boot): Boots the hosted catalog once per transport and lifts html.booting; it runs on every hosted page load.
  useEffect(() => {
    if (transport.kind === "misdeclared") {
      console.error("clawdline: " + transport.reason)
      document.documentElement.lang = "en"
      document.documentElement.dir = "ltr"
      setWords(true)
      document.documentElement.classList.remove("booting")
      return
    }
    void bootCatalog((tag) => catalogURL(transport.config, tag, document.baseURI)).finally(() => {
      redraw((n) => n + 1)
      setWords(true)
      document.documentElement.classList.remove("booting")
    })
  }, [transport])

  const machineListRequest = useRef(0)
  const listMachines = useCallback(() => {
    const current = client.current
    if (!current) return
    const request = ++machineListRequest.current
    if (recheck.current) clearTimeout(recheck.current)
    machinesByCapability(current, claimedPairings.current).then(
      (answer) => {
        if (client.current !== current || request !== machineListRequest.current) return
        dispatch({ type: "machine_list_answered", answer })
        if (answer.syncing) recheck.current = setTimeout(listMachines, Math.max(1000, answer.retryAfterMs))
      },
      (error) => {
        if (client.current !== current || request !== machineListRequest.current) return
        dispatch({ type: "machine_list_refused", error })
      },
    )
  }, [])

  // effect-exception(stream): Subscribes to the status-refresh signal that retries the line and relists machines.
  useEffect(() => onStatusRefresh(() => {
    line.current?.retry()
    listMachines()
    setAssistantRefresh((n) => n + 1)
  }), [listMachines])

  const anyCurrent = machineList.phase === "ready" && machineList.machines.some((machine) => machine.freshness === "current")
  useEvery(MACHINE_PRESENCE_RECHECK_MS, listMachines, anyCurrent)
  const retryMachineList = useCallback(() => {
    dispatch({ type: "machine_list_loading" })
    listMachines()
  }, [listMachines])

  const registeredPairingIDs = JSON.stringify([...registered.keys()].sort())
  const pairingRecoveryActive = SIGNED_IN.has(screen.at)
  // effect-exception(stream): Watches stored machine pairings and relists machines when they change.
  useEffect(() => {
    const current = client.current
    if (!current || !pairingRecoveryActive) return
    return watchStoredMachinePairings(current, JSON.parse(registeredPairingIDs) as string[], () => {
      if (client.current === current) listMachines()
    }, { document, window })
  }, [clientEpoch, registeredPairingIDs, listMachines, pairingRecoveryActive])

  const pointAt = useCallback((machineID: string, current: CloudClientHandle): RelayReader => {
    if (reader.current?.machine === machineID) return reader.current
    const next = createCloudRelayReader({
      machineID, transport, fleetBuffer,
      getClient: currentActionClient,
      getFleetTarget: () => fleetTargetRef.current,
      liveSessionSource, admitFleetMutation,
    })
    next.attach(current)
    reader.current = next
    setReaderMachine(machineID)
    runtime.pointMachine(machineID, current)
    readThroughRelay(next)
    ;(globalThis as { __clawdlineCloudSeam?: RelayReader }).__clawdlineCloudSeam = next
    cardsAreFor(machineID)
    forgetPersonas()
    forgetSkillFeeds(machineID)
    return next
  }, [transport, fleetBuffer, currentActionClient, admitFleetMutation, liveSessionSource, runtime])

  const choose = useCallback((machine: CloudMachine, remember = true) => {
    const current = client.current
    if (!current || !machine.selectable || forgotten.includes(machine.id)) return
    try { if (remember) sessionStorage.setItem(CHOSEN + (current.account ?? ""), machine.id) } catch { /* ignore */ }
    const moving = reader.current !== null && reader.current.machine !== machine.id
    pointAt(machine.id, current)
    current.enableClassicSessionView?.(machine.id)
    if (moving) clearTerminalCloseStates()
    if (transport.kind === "cloud") {
      runtime.ensureMachineSubscriptions({ machineID: machine.id, apiOrigin: transport.config.apiOrigin, getClient: currentActionClient })
    }
    dispatch({ type: "machine_chosen", machine })
  }, [transport, forgotten, pointAt, runtime, currentActionClient])

  const openAssistantWork = useCallback((work: WorkDestination) => {
    const ticket = ++assistantWorkRequest.current
    const registry = assistantRegistryRef.current
    if (!registry || !work.board_item_id) return
    void registry.captureWorkItem(work, new AbortController().signal).then((captured) => {
      if (ticket !== assistantWorkRequest.current || assistantRegistryRef.current !== registry || !captured.current()) return
      const machine = machinesRef.current?.find((row) => row.id === captured.machineID && row.selectable)
      if (!machine) return
      flushSync(() => {
        setAssistantWorkIntent({ ...captured, token: crypto.randomUUID() })
        setFleetScope(false); setFleetTarget(null); choose(machine, false)
      })
    }).catch((error) => toast(`${assistantWords(document.documentElement.lang).sourceError} (${assistantErrorCode(error)})`))
  }, [choose])

  const remembered = useCallback(() => {
    try { return sessionStorage.getItem(CHOSEN + (who?.account ?? "")) } catch { return null }
  }, [who])

  const forget = useCallback(async (machine: CloudMachine): Promise<ForgetOutcome | null> => {
    if (transport.kind !== "cloud" || forgetting) return null
    setForgetting(true); setTold(null)
    const outcome = await forgetMachine(transport.config.apiOrigin, machine.id)
    setForgetting(false); setAsking(null)
    setTold({ machine: machine.name || machine.label || machine.id, outcome })
    if (outcome.kind !== "forgotten") return outcome
    assistantRegistryRef.current?.revoke(machine.id)
    const next = afterForget({ forgotten: machine.id, remembered: remembered(), reading })
    if (next.clearRemembered) { try { sessionStorage.removeItem(CHOSEN + (who?.account ?? "")) } catch { /* ignore */ } }
    if (next.backToList) reader.current?.lost()
    dispatch({ type: "machine_forgotten", machineID: machine.id, backToList: next.backToList })
    return outcome
  }, [transport, forgetting, remembered, reading, who])

  const rename = useCallback(async (machine: CloudMachine, name: string): Promise<RenameOutcome | null> => {
    if (transport.kind !== "cloud" || renaming) return null
    setRenaming(true); setRenamed(null)
    const outcome = await renameMachine(transport.config.apiOrigin, machine.id, name)
    setRenaming(false)
    setRenamed({ machine: machine.name || machine.label || machine.id, outcome })
    if (outcome.kind === "renamed") {
      runtime.invalidateRosterRequests()
      const account = { name: outcome.name, platform: registeredRef.current.get(machine.id)?.platform ?? "" }
      registeredRef.current = new Map(registeredRef.current).set(machine.id, account)
      namesRef.current = new Map(namesRef.current).set(machine.id, account)
      dispatch({ type: "machine_renamed", machineID: machine.id, name: outcome.name })
      runtime.setRosterStatus(null, "ready")
    }
    if (outcome.kind === "blank" || outcome.kind === "too_long") return outcome
    setNaming(null)
    return outcome
  }, [transport, renaming, runtime])

  const pairingClaimed = useCallback((machine: string) => {
    claimedPairings.current.add(machine)
    listMachines()
    machinePaired(machine)
    dispatch({ type: "bump_connection_version" })
  }, [listMachines])
  const clearMachineModals = useCallback(() => { setAsking(null); setNaming(null) }, [])
  const pairingCtrl = useCloudPairing({
    getSession: currentSession,
    getClient: currentActionClient,
    onPairingClaimed: pairingClaimed,
    onClearModals: clearMachineModals,
  })

  useEffect(() => {
    if (!pairingRecoveryActive) return
    const resume = () => { if (!document.hidden) pairingCtrl.recoverPairing() }
    document.addEventListener("visibilitychange", resume)
    window.addEventListener("pageshow", resume)
    window.addEventListener("online", resume)
    return () => {
      document.removeEventListener("visibilitychange", resume)
      window.removeEventListener("pageshow", resume)
      window.removeEventListener("online", resume)
    }
  }, [pairingRecoveryActive, pairingCtrl.recoverPairing])

  useEffect(() => {
    if (pairingCtrl.pairRequest?.mode !== "invitation" || pairingCtrl.pairState.phase !== "paired") return
    const id = pairingCtrl.pairState.machineID
    const name = machinesRef.current?.find((machine) => machine.id === id)?.label ?? names.get(id)?.name ?? id
    pairingCtrl.closePairing()
    toast(nextWord("cloudPairDoneToast", { machine: name }))
  }, [pairingCtrl.pairRequest?.mode, pairingCtrl.pairState, pairingCtrl.closePairing, names])

  useEffect(() => {
    const stopWatching = watchInvitations(window, pairingCtrl.readInvitation)
    return () => { stopWatching(); pairingCtrl.stopRun() }
  }, [pairingCtrl.readInvitation, pairingCtrl.stopRun])

  useEffect(() => {
    setMachinePairing((id) => {
      const known = machinesRef.current?.find((m) => m.id === id)
      const named = known ? withAccountNames([known], namesRef.current, present)[0] : null
      pairingCtrl.openPairing({ id, name: named ? named.name || named.label || id : id })
    })
    setMachineForgetting((id) => {
      const named = accountMachineForConfirmation(id, machinesRef.current, registeredRef.current, namesRef.current, present, gone.current)
      if (!named) return
      setTold(null); forgetReturn.current = "console"; setAsking(named)
      dispatch({ type: "open_forget_from_console" })
    })
    return () => { setMachinePairing(null); setMachineForgetting(null) }
  }, [pairingCtrl.openPairing])

  const forgetRef = useRef(forget); forgetRef.current = forget
  const renameRef = useRef(rename); renameRef.current = rename
  const openPairingRef = useRef(pairingCtrl.openPairing); openPairingRef.current = pairingCtrl.openPairing
  useEffect(() => {
    if (transport.kind !== "cloud") return
    return installCloudTransportSeams({
      config: transport.config, runtime,
      getClient: currentActionClient, getSession: currentSession,
      getHeaderMachine: () => headerMachine.current, getMachines: () => machinesRef.current,
      getNames: () => namesRef.current, claimedPairings: claimedPairings.current, carrierOf,
      rename: (machine, name) => renameRef.current(machine, name),
      forget: (machine) => forgetRef.current(machine),
      openPairing: (target) => openPairingRef.current(target),
      startCloudInstall: () => startCloudInstallRef.current(),
      onMachineListAnswer: (next) => {
        if (next.phase === "ready") dispatch({ type: "machine_list_answered", answer: { machines: next.machines, syncing: false } })
      },
    })
  }, [transport, carrierOf, runtime, currentActionClient, currentSession])

  const askForget = useCallback((machine: CloudMachine | null) => {
    if (machine) forgetReturn.current = "machines"
    setAsking(machine)
    if (!machine && forgetReturn.current === "console") {
      forgetReturn.current = "machines"
      dispatch({ type: "close_picker" })
    }
  }, [])

  const onUpdate = useCallback((update: CloudUpdate) => {
    applyCloudConnectionUpdate(update, {
      transport, runtime, clientRef: client, readerRef: reader, unlistenRef: unlisten,
      sessionRef: session, assistantRegistryRef, viewerHealthRef: viewerHealth,
      clientChanges: clientChanges.current, claimedPairings: claimedPairings.current,
      registeredRef, namesRef, goneRef: gone, machinesRef, fleetScopeRef, fleetTargetRef,
      readAccountRoster, listMachines, recoverPairing: pairingCtrl.recoverPairing, dispatch,
    })
  }, [listMachines, transport, pairingCtrl.recoverPairing, readAccountRoster, runtime])

  const start = useCallback(() => {
    if (transport.kind !== "cloud") return
    if (cloudOnboardingMode(window) === "install") { dispatch({ type: "set_screen", screen: { at: "install" } }); return }
    if (!session.current) {
      const device = cloudViewerDeviceMetadata(window)
      session.current = newCloudSession({
        config: transport.config, deviceKind: device.kind, deviceName: device.name,
        onOperationsAccess: (allowed) => dispatch({ type: "set_operations_access", allowed }),
      })
    }
    line.current?.stop()
    if (!reader.current) dispatch({ type: "set_screen", screen: { at: "checking" } })
    line.current = keepConnectedRecovering(session.current, { onState: onUpdate })
    runtime.setRetry(() => line.current?.retry())
  }, [transport, onUpdate, runtime])

  const signInForMachineList = useCallback(() => {
    const url = session.current?.signInURL()
    if (url) location.assign(url)
    else start()
  }, [start])

  useEffect(() => {
    start()
    return () => {
      line.current?.stop(); line.current = null
      runtime.clearConnection()
      unlisten.current?.(); unlisten.current = null
      if (recheck.current) clearTimeout(recheck.current)
    }
  }, [start, connectionVersion, runtime])

  const leave = useCallback(() => {
    leaveMachineScope(CHOSEN + (who?.account ?? ""))
    listMachines()
    if (transport.kind === "cloud") readAccountRoster(transport.config.apiOrigin)
    dispatch({ type: "leave_machine" })
  }, [who, listMachines, readAccountRoster, transport])

  const closeMachinePicker = useCallback(() => {
    if (!reading) return
    try { sessionStorage.setItem(CHOSEN + (who?.account ?? ""), reading) } catch { /* ignore */ }
    dispatch({ type: "close_picker" })
  }, [reading, who])

  useEffect(() => {
    if (!switcherOpen) return
    const outside = (event: PointerEvent) => {
      if (!switcherRef.current?.contains(event.target as Node) && !switchOpener.current?.contains(event.target as Node)) closeSwitcher()
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return
      event.preventDefault(); event.stopPropagation(); closeSwitcher()
      ;(switchOpener.current ?? switchButtonRef.current)?.focus()
    }
    document.addEventListener("pointerdown", outside)
    document.addEventListener("keydown", escape, true)
    return () => { document.removeEventListener("pointerdown", outside); document.removeEventListener("keydown", escape, true) }
  }, [switcherOpen, closeSwitcher])

  const shown = useMemo(
    () => deriveShownMachines(machineList, names, registered, forgotten, present, (machineID) => {
      const operation = client.current?.machineDescriptor?.(machineID)?.machine?.operation_allowed
      return typeof operation === "boolean" ? operation : null
    }),
    [machineList, names, registered, forgotten],
  )
  const { quickMachines, refusalStatsMachines } = useConsoleMachines(shown, client)
  const opening = useMemo(() => {
    if (screen.at !== "machines" || managingMachines || rosterPending || rosterFailed || !who ||
      machineList.phase === "loading" || shown.phase !== "ready") return null
    const exact = destinationFromFragment(location.hash)
    const documentTarget = exact ? null : machineForAddress(location.hash, null)
    return openingFor({
      machines: shown.machines,
      addressed: exact ? { machine: exact.machineID, inFleet: true } : documentTarget ? { machine: documentTarget } : null,
      everyMachineAddressed: location.hash === "#all-machines" || isBoardHash(location.hash),
      remembered: remembered(), forgotten,
    })
  }, [screen, managingMachines, rosterPending, rosterFailed, who, machineList.phase, shown, remembered, forgotten])
  useEffect(() => {
    if (opening?.at !== "console" || shown.phase !== "ready") return
    setFleetScope(opening.fleet)
    choose(shown.machines.find((machine) => machine.id === opening.machine)!, opening.remember)
  }, [opening, shown, choose])

  const readingRow = shown.phase === "ready" ? shown.machines.find((machine) => machine.id === reading) : undefined
  const readingOffline = readingRow?.freshness === "stale" ? {
    machine: readingRow.name || readingRow.label || readingRow.id,
    seenAt: machineIdentityFacts(readingRow).seenAt,
  } : null
  const machineNames = useRef(new Map<string, string>())
  machineNames.current = new Map(quickMachines.map((machine) => [machine.id, machine.name || machine.label || machine.id]))

  const leaveFleet = () => { setFleetScope(false); setFleetTarget(null) }
  const openFleetSession = (target: SessionDestination) => {
    executionRecovery.current.reset()
    setFleetCloseIntent(null); setFleetTarget(target)
    history.replaceState(history.state, "", destinationFragment(target))
    sessionAddressChanged()
  }

  const [fleetActionIntent, setFleetActionIntent] = useState<{ target: SessionDestination; title: string; kind: "end" | "archive" } | null>(null)
  const [fleetCloseIntent, setFleetCloseIntent] = useState<{ target: SessionDestination; title: string; kind?: "end" | "archive"; recovered?: boolean } | null>(null)
  const closeFleetTarget = useCallback(() => {
    setFleetActionIntent(null); setFleetCloseIntent(null); setFleetTarget(null); setFleetDetailProblem(null)
    if (destinationFromFragment(location.hash)) {
      history.replaceState(history.state, "", location.pathname + location.search + "#all-machines")
      sessionAddressChanged()
    }
  }, [])

  const recoverExecution = useCallback(async (target: SessionDestination) => {
    const connected = client.current
    return executionRecovery.current.recover(target,
      () => liveSessionSource.readMachine(target.machineID, new AbortController().signal, true),
      () => client.current === connected ? fleetTargetRef.current : null,
      (next) => {
        setFleetActionIntent(null); setFleetCloseIntent(null)
        fleetTargetRef.current = next; setFleetTarget(next)
        setExecutionReadRevision((revision) => revision + 1)
        setFleetReadAgain((revision) => revision + 1)
        setFleetDetailProblem(null)
        history.replaceState(history.state, "", destinationFragment(next))
        sessionAddressChanged()
      })
  }, [liveSessionSource])

  useChannel(READ_EXECUTION_CHANGED, (detail) => {
    const target = fleetTargetRef.current
    if (target && target.machineID === detail.machineID && target.sessionID === detail.sessionID) void recoverExecution(target)
  })
  useChannel(CLOSE_EXECUTION_CHANGED, (detail: { id?: string; kind?: "end" | "archive" } | undefined) => {
    const selected = fleetTargetRef.current
    if (!selected || selected.sessionID !== detail?.id || !client.current) return
    const connected = client.current
    void liveSessionSource.readMachine(selected.machineID, new AbortController().signal).then((projection) => {
      if (client.current !== connected || destinationKey(fleetTargetRef.current ?? selected) !== destinationKey(selected)) return
      const next = supersedingDestination(selected, projection) ?? (destinationAvailable(selected, projection) === "ready" ? selected : null)
      if (!next) { setFleetReadAgain((count) => count + 1); return }
      setFleetTarget(next)
      history.replaceState(history.state, "", destinationFragment(next))
      setFleetCloseIntent({ target: next, title: next.sessionID, kind: detail.kind === "archive" ? "archive" : "end", recovered: true })
    }).catch(() => setFleetReadAgain((count) => count + 1))
  })

  // effect-exception(stream): Points the reader at the fleet target's machine and opens its detail, with execution recovery and closeDetail on cleanup.
  useEffect(() => {
    if (!fleetScope || !fleetTarget || !client.current || !consoleUp) return
    const key = destinationKey(fleetTarget)
    setFleetDetailProblem(null)
    pointAt(fleetTarget.machineID, client.current)
    const abort = new AbortController()
    const target = fleetTarget
    const machine = machineNames.current.get(target.machineID) ?? target.machineID
    void liveSessionSource.readDetail(target, abort.signal).then(async (answer) => {
      if (abort.signal.aborted) return
      if (answer.kind !== "unavailable") { fleetDetailRetry.current = { key, failures: 0 }; return }
      if (answer.reason === "changed" && await recoverExecution(target)) return
      if (abort.signal.aborted) return
      const replaced = answer.reason === "changed" ? await liveSessionSource.readMachine(target.machineID, abort.signal).catch(() => null) : null
      if (abort.signal.aborted) return
      const retryable = answer.code === "command_roster_unreadable"
      if (retryable) fleetDetailRetry.current = { key, failures: fleetDetailRetry.current.key === key ? fleetDetailRetry.current.failures + 1 : 1 }
      setFleetDetailProblem({
        key, retryable,
        ...(retryable
          ? { text: nextWord("cloudAllContentRecovering", { machine }), action: { label: nextWord("cloudAllTryAgain"), run: () => setFleetReadAgain((c) => c + 1) } }
          : fleetDetailAnswer(answer.reason, machine, replaced ? supersedingDestination(target, replaced) : null,
            { open: openFleetSession, close: closeFleetTarget, again: () => setFleetReadAgain((c) => c + 1) })),
      })
    }, (error: unknown) => {
      if (!abort.signal.aborted) setFleetDetailProblem({ key, text: L.failureSentence(error, nextWord("cloudAllContentUnknown")) })
    })
    return () => { abort.abort(); liveSessionSource.closeDetail?.(fleetTarget) }
  }, [fleetScope, fleetTarget && destinationKey(fleetTarget), clientEpoch, consoleUp, liveSessionSource, pointAt, fleetReadAgain, recoverExecution])

  useEffect(() => {
    if (!fleetDetailProblem?.retryable || !fleetScope || !fleetTarget || fleetDetailProblem.key !== destinationKey(fleetTarget)) return
    const delay = Math.min(30_000, 3_000 * 2 ** Math.min(fleetDetailRetry.current.failures - 1, 4))
    let timer: number | undefined
    const retry = () => { if (document.visibilityState === "visible") setFleetReadAgain((c) => c + 1) }
    const visible = () => { if (document.visibilityState === "visible") { window.clearTimeout(timer); retry() } }
    timer = window.setTimeout(retry, delay)
    document.addEventListener("visibilitychange", visible)
    return () => { window.clearTimeout(timer); document.removeEventListener("visibilitychange", visible) }
  }, [fleetDetailProblem, fleetScope, fleetTarget && destinationKey(fleetTarget)])

  useEffect(() => {
    setRowAbsent(null)
    if (!rowPending || !fleetScope || !fleetTarget) return
    const key = destinationKey(fleetTarget)
    const since = Date.now()
    const timer = setTimeout(() => { if (openedRowShow(Date.now() - since) === "absent") setRowAbsent(key) }, OPENED_ROW_QUIET_MS)
    return () => clearTimeout(timer)
  }, [rowPending, fleetScope, fleetTarget && destinationKey(fleetTarget), fleetReadAgain])

  const quickUnpaired = shown.phase === "ready" ? shown.machines.filter((m) => !m.selectable && m.pairing !== "paired") : []
  const scheduleMachines = buildScheduleMachines(quickMachines)
  const scheduleFleetKey = reading ? JSON.stringify([reading, scheduleMachines]) : ""
  useEffect(() => {
    runtime.publishFleet(scheduleFleetKey ? (() => {
      const [current, list] = JSON.parse(scheduleFleetKey) as [string, ScheduleMachine[]]
      return { current, machines: list }
    })() : null)
  }, [scheduleFleetKey, runtime])

  const fleetReader = fleetScope && !fleetTarget ? fleetReaderMachine(reading, scheduleMachines) : reading
  useEffect(() => {
    if (!consoleUp || !fleetScope || fleetTarget || !client.current || !fleetReader || fleetReader === reading) return
    pointAt(fleetReader, client.current)
  }, [consoleUp, fleetScope, fleetTarget && destinationKey(fleetTarget), fleetReader, reading, clientEpoch, pointAt])

  const switchMachine = (machine: CloudMachine) => {
    if (dashboardPicker) { closeSwitcher(); setDashboardMachine(machine); return }
    closeSwitcher(); setFleetScope(false); setFleetTarget(null)
    if (location.hash === "#all-machines" || destinationFromFragment(location.hash) || (machine.id !== reading && namesSession(location.hash))) {
      history.replaceState(history.state, "", location.pathname + location.search + "#page=sessions")
    }
    choose(machine)
  }

  const consumeTool = useCallback(() => { sessionStorage.removeItem(PENDING_TOOL); setPendingTool(null) }, [])
  const runMachineTool = (machineID: string, action: MachineToolbarAction) => {
    const machine = quickMachines.find((candidate) => candidate.id === machineID)
    if (!machine) return
    setPendingTool({ machineID, machineName: machine.name || machine.label || machine.id, action, at: Date.now() })
    if (toolMovesConsole(action)) switchMachine(machine)
  }
  startCloudInstallRef.current = () => {
    const target = pickCloudInstallMachine(quickMachines, currentActionClient)
    if (!target) return false
    runMachineTool(target.id, "cloud_setup")
    return true
  }

  const openAllSessions = () => {
    closeSwitcher()
    prepareAllMachinesScope(CHOSEN + (who?.account ?? ""), location.hash)
    setFleetScope(true); setFleetTarget(null); listMachines()
  }
  publishBoardMachineSwitch(quickMachines, openAllSessions, switchMachine, reading, headerMachine.current)

  const openStarted = useCallback((destination: SessionDestination) => {
    if (fleetScopeRef.current) { openFleetSession(destination); return }
    location.hash = destination.machineID === reader.current?.machine
      ? sessionFragment(destination.sessionID)
      : destinationFragment(destination)
  }, [])

  useChannel(COPILOT_OPEN, (detail) => resolveCopilotOpen(detail, {
    getReaderMachine: () => reader.current?.machine,
    isFleetScope: () => fleetScopeRef.current,
    liveSessionSource,
    openStarted,
  }))

  const copilotMachines = useRef<ReturnType<typeof buildCopilotMachines>>([])
  copilotMachines.current = buildCopilotMachines(quickMachines, reading)
  useChannel(COPILOT_MACHINES, () => copilotMachines.current)
  useChannel(COPILOT_FLEET, () => (
    fleetScopeRef.current
      ? fleetBuffer.buildCopilotFleetAnswer(copilotMachines.current, (id, now) => statusProjection(client.current, id, now))
      : undefined
  ))

  const named = quickMachines.find((machine) => machine.id === reading) ?? chosen
  const boardTargets = buildCloudBoardTargets(fleetScope, quickMachines, fleetBuffer, currentActionClient)
  const aside = (light: ConnectionLight) => named && (
    <CloudMachineSwitcher
      named={named} light={light} fleetScope={fleetScope} reading={reading}
      switcherOpen={switcherOpen} dashboardPicker={dashboardPicker}
      quickMachines={quickMachines} quickUnpaired={quickUnpaired}
      switcherRef={switcherRef} switchButtonRef={switchButtonRef} carrierOf={carrierOf}
      onToggleSwitcher={() => {
        if (switcherOpen) closeSwitcher()
        else { switchOpener.current = switchButtonRef.current; setDashboardPicker(false); setSwitcherOpen(true) }
      }}
      onCloseSwitcher={closeSwitcher} onOpenAllSessions={openAllSessions}
      onSwitchMachine={switchMachine} onOpenPairing={pairingCtrl.openPairing} onManageMachines={leave}
    />
  )

  const pairing = buildCloudPairingProps({
    pairRequest: pairingCtrl.pairRequest, pairState: pairingCtrl.pairState,
    pairHidden: pairingCtrl.pairHidden, pairHiddenRef: pairingCtrl.pairHiddenRef,
    screen, machines, shown, quickMachines, names, registered, transport,
    session: session.current, getClient: currentActionClient,
    pairProgress: pairingCtrl.pairProgress, restoredHelper: pairingCtrl.restoredHelper,
    keepPairProgress: pairingCtrl.keepPairProgress, pairOffer: pairingCtrl.pairOffer,
    pairInvitation: pairingCtrl.pairInvitation, stopRun: pairingCtrl.stopRun,
    closePairing: pairingCtrl.closePairing, hidePairing: pairingCtrl.hidePairing,
    setPairStatus: pairingCtrl.setPairStatus, readPairHelperQuota: pairingCtrl.readPairHelperQuota,
    readPairAgentStatus: pairingCtrl.readPairAgentStatus, readInvitation: pairingCtrl.readInvitation, choose,
  })
  const pairingProgress = pairingCtrl.pairHidden && pairing ? <PairingProgressButton status={pairingCtrl.pairStatus} onShow={pairingCtrl.showPairing} /> : null
  const fleetTargetRow = useMemo(
    () => (fleetScope ? fleetBuffer.buildFleetTargetRow(fleetTarget) : null),
    [fleetScope, fleetTarget && destinationKey(fleetTarget), fleetBuffer, fleetSnapshot.version, fleetSnapshot.titleVersion],
  )
  const fleetTargetIdentity = useMemo(
    () => (fleetScope ? fleetBuffer.findFleetTargetIdentity(fleetTarget) : null),
    [fleetScope, fleetTarget && destinationKey(fleetTarget), fleetBuffer, fleetSnapshot.version],
  )

  const pluginOwner = JSON.stringify([who?.account, who?.device, clientEpoch])
  const pluginKeys = new Set(quickMachines.filter((m) => m.pairing === "paired" && m.selectable && m.operationAllowed === true)
    .map((m) => JSON.stringify([pluginOwner, m.id, m.pairing, m.operationAllowed])))
  const pluginKeysRef = useRef(pluginKeys); pluginKeysRef.current = pluginKeys
  const pluginFocusRef = useRef({ fleetScope, fleetTarget, reading }); pluginFocusRef.current = { fleetScope, fleetTarget, reading }
  const viewSources = buildCloudViewSources({
    pluginOwner, quickMachines, liveSessionSource, pluginKeysRef, pluginFocusRef, fleetBuffer, openFleetSession,
  })

  const activeFleetDetailProblem = fleetScope && fleetTarget
    ? fleetDetailProblem?.key === destinationKey(fleetTarget)
      ? { text: fleetDetailProblem.text, action: fleetDetailProblem.action }
      : rowAbsent === destinationKey(fleetTarget)
        ? fleetDetailAnswer("no_row", machineNames.current.get(fleetTarget.machineID) ?? fleetTarget.machineID, null,
          { open: openFleetSession, close: closeFleetTarget, again: () => setFleetReadAgain((c) => c + 1) })
        : null
    : null
  const gateCardScreen = deriveGateCardScreen(screen, managingMachines, rosterPending, rosterFailed, machineList.phase, opening?.at ?? null)

  return (
    <>
      <IdentityHandoverDialog relay={screen.at === "pairing" ? "pairing_required" : "connected"} />
      <CloudReadProblemBanner
        problem={problem} problemHeldMs={problemHeldMs} showAfterMs={READ_PROBLEM_SHOW_AFTER_MS}
        screen={screen} fleetScope={fleetScope} fleetTarget={fleetTarget}
        machines={machinesRef.current} quickMachines={quickMachines}
        fleetBuffer={fleetBuffer} wakeMachines={fleetSnapshot.wakeMachines}
        onOpenPairing={pairingCtrl.openPairing} onRetry={() => { line.current?.retry(); listMachines() }}
      />
      {words && who && transport.kind === "cloud" ? (
        <SurveyCoordinator
          key={who.account}
          account={{ id: who.account, apiOrigin: transport.config.apiOrigin }}
          eligible={!pairing && !asking && !naming && (screen.at === "machines" || screen.at === "console")}
          productVersion={transport.config.build || "unknown"}
        />
      ) : null}
      {chosen && who && transport.kind === "cloud" && screen.at === "console" && (
        <CloudAccountContext.Provider value={{ apiOrigin: transport.config.apiOrigin, deviceID: who.device }}>
          <App
            consoleScope={consoleScopeKey(who.account, fleetScope, reading, chosen.id)}
            cloudOperationsAccess={operationsAccess} cloudOperationsAttention={operationsAttention}
            refusalStatsMachines={refusalStatsMachines} key={fleetScope ? "fleet" : reading ?? chosen.id}
            aside={aside} hideSessionCounts={fleetScope} cloudPairingProgress={pairingProgress}
            projectAssistants={assistantRegistry} viewPluginSources={viewSources}
            onOpenAssistantWork={openAssistantWork} assistantWorkIntent={assistantWorkIntent} onAssistantWorkOpened={assistantWorkOpened}
            onChooseDashboardMachine={() => {
              if (!fleetScope) { setDashboardMachine(chosen); return }
              switchOpener.current = document.getElementById("machine-dashboard-open")
              setDashboardPicker(true); setSwitcherOpen(true)
            }}
            dashboardRequested={!!dashboardMachine}
            dashboardSource={buildCloudDashboardSource({
              dashboardMachine, readDashboardUsage, dashboardRead, who, fleetBuffer,
              openFleetSession, clearDashboardMachine: () => setDashboardMachine(null), switchMachine,
            })}
            onDashboardClosed={dashboardClosed}
            confirmedTitle={fleetBuffer.confirmedTitle(fleetTarget)}
            onTitleSaved={(id, title) => fleetBuffer.recordConfirmedTitle(fleetTargetRef.current, id, title)}
            cloudStartedRow={!fleetScope && confirmedStart?.machineID === reading ? confirmedStart.row : null}
            cloudMachineOffline={fleetScope ? null : readingOffline}
            onCloudStartedObserved={startedObserved}
            cloudPeerAccess={(active) => (
              <CloudPeerAccessView active={active} machines={shown.phase === "ready" ? shown.machines : []} source={liveSessionSource} current={currentActionClient} />
            )}
            focusCloudSessions={fleetScope} onLeaveCloudSessions={leaveFleet}
            fleetTarget={fleetScope ? fleetTarget : null} executionReadRevision={executionReadRevision}
            fleetTargetRow={fleetTargetRow}
            fleetTargetIdentity={fleetTargetIdentity?.freshness === "current" ? fleetTargetIdentity : null}
            fleetDetailProblem={activeFleetDetailProblem}
            onFleetDetailPending={noteRowPending} quotaMachineName={readingRow?.name || readingRow?.label}
            fleetReaderMachine={readerMachine}
            sessionBoardSource={fleetScope ? undefined : cloudSessionBoardSourceFor(readerMachine ?? chosen.id, quickMachines, currentActionClient)}
            sessionBoardTargets={boardTargets}
            onFleetClose={closeFleetTarget} onOpenFleetSession={openFleetSession}
            fleetActionIntent={fleetActionIntent} onFleetActionIntentHandled={() => setFleetActionIntent(null)}
            fleetCloseIntent={fleetCloseIntent} onFleetCloseIntentHandled={() => setFleetCloseIntent(null)}
            fleetList={fleetScope ? (filter, onFilter) => (
              <CloudFleetListView
                quickMachines={quickMachines} client={client.current} session={session.current}
                apiOrigin={transport.config.apiOrigin} source={liveSessionSource} boardTargets={boardTargets}
                titleRevision={fleetSnapshot.titleVersion} confirmedTitles={fleetBuffer.confirmedTitles}
                target={fleetTarget} filter={filter} onFilter={onFilter} onOpen={openFleetSession}
                carrierOf={carrierOf} onConnection={setConnectionMachineID}
                onPresentations={noteFleetPresentations} onProjection={noteFleetProjection}
                onWakeAvailability={noteFleetWakeAvailability} onSwitchMachine={switchMachine}
                onCloseRequest={(target, title) => { openFleetSession(target); setFleetCloseIntent({ target, title }) }}
                onArchiveRequest={(target, title) => { openFleetSession(target); setFleetCloseIntent({ target, title, kind: "archive" }) }}
                onMachineAction={runMachineTool}
              />
            ) : undefined}
          />
          <CloudMachineConnectionSheet
            connectionMachineID={connectionMachineID}
            quickMachines={quickMachines}
            onClose={() => setConnectionMachineID(null)}
            onStart={(machineID) => runMachineTool(machineID, "start")}
          />
          <CloudSessionSheets
            machineID={reading ?? chosen.id}
            machines={quickMachines.map((machine) => machine.id)}
            source={liveSessionSource}
            pending={pendingTool} onConsumed={consumeTool} onOpened={openStarted}
            onStartConfirmed={(answer, place) => {
              if (fleetScopeRef.current) return
              const row = startedRow(answer, place)
              if (row) flushSync(() => setConfirmedStart({ machineID: place?.machine ?? reading ?? chosen.id, row }))
            }}
          />
        </CloudAccountContext.Provider>
      )}
      {words && screen.at !== "console" ? <a className="help-entry" href="/help/questions">{supportWord("mine")}</a> : null}
      {words && (!pairing || pairingCtrl.pairHidden) && screen.at !== "console" && (
        <GateCard
          screen={gateCardScreen} who={who} machineList={shown} updateClient={client.current}
          onRetryMachineList={retryMachineList} onSignIn={signInForMachineList} problem={problem}
          onChoose={choose}
          onRetry={screen.at === "machines" && rosterFailed && transport.kind === "cloud"
            ? () => readAccountRoster(transport.config.apiOrigin) : start}
          recovery={screen.at === "device_limit" ? session.current : null}
          asking={asking} forgetting={forgetting} forgotten={forgotten} told={told} reading={reading}
          onAsk={askForget} onForget={forget} onLeave={leave} onCloseMachinePicker={closeMachinePicker}
          naming={naming} renaming={renaming} renamed={renamed} onName={setNaming} onRename={rename}
          pairingProgress={pairingProgress} onPair={pairingCtrl.openPairing}
        />
      )}
      {words && pairing && <PairingOverlay pairing={pairing} overConsole={screen.at === "console"} />}
    </>
  )
}

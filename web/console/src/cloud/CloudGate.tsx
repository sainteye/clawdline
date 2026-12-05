import type {WorkDestination} from "../project-assistants/work-destination"
import { cloudSessionBoardSource, sessionBoardActor } from "../session/SessionBoards.js"
import { onStatusRefresh } from "../status-refresh.js"
import { cloudPluginSources } from "../view-plugins/sources.js"
import { supportWord } from "../support/words.js"
import { ProjectAssistantRegistry, capturedAssistantRelayFetch, cloudAssistantGrants, type AssistantWorkIntent } from "./project-assistants.js"
import { words as assistantWords } from "../project-assistants/words.js"
import { errorCode as assistantErrorCode } from "../project-assistants/client.js"
import { nativePairingAvailable } from "./native-pairing.js"
import { accessProblemAfterRead, readProblemIsTransient, readProblemOffersPairing } from "./state.js"
import { toast } from "../overlays/toast.js"
import { CloudReadProblem } from "./CloudReadProblem.js"
import { dashboardFetch } from "./dashboard-reader.js"
import { useConsoleMachines } from "../pages/refusal-stats/useCloudMachines.js"
import { readMachineUsage } from "../machine/read.js"
import { Start } from "../session/Start.js"
import { SurveyCoordinator } from "../onboarding/Survey.js"
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react"
import { MachineSheet } from "../pages/devices/AccountMachines.js"
import { machineManager } from "./machine-manager.js"
import { createPortal, flushSync } from "react-dom"
import type { SessionRow } from "@clawdline/contract"
import App from "../App.js"
import { sessionAddressChanged } from "../overlays/events.js"
import { publish } from "../bus/bus.ts"
import { CLOSE_EXECUTION_CHANGED, COPILOT_FLEET, COPILOT_MACHINES, COPILOT_OPEN, READ_EXECUTION_CHANGED } from "../bus/channels.ts"
import { useChannel } from "../bus/use-channel.ts"
import type { ConnectionLight } from "../connection-state.js"
import * as L from "../legacy/bridge.js"
import { nextWord } from "../next-strings.js"
import { bootCatalog } from "../catalog.js"
import { cardsAreFor } from "../session/send.js"
import { namesSession, sessionFragment, sessionsInFragment } from "../session/address.js"
import { startedRow } from "../session/started-row.js"
import {
  cloudOnboardingMode,
  cloudViewerDeviceMetadata,
  decodePairingInvitation,
  newCloudSession,
  type PairingInvitation,
  type CloudClientHandle,
  type CloudConfig,
  type CloudMachine,
  type CloudSession,
  type CloudUpdate,
  type RecoverableCloudSession,
} from "./copied.js"
import { keepConnectedRecovering, type RecoveringCloudConnection } from "./recovery-line.js"
import { CARRY_TABLE } from "./carry.js"
import { afterForget, forgetMachine, type ForgetOutcome } from "./forget.js"
import { renameMachine, type RenameOutcome } from "./rename.js"
import { setAccountMachines, setAccountRosterStatus, setMachineForgetting, setMachinePairing } from "../legacy/devices-bridge.js"
import { setMachineManager } from "./machine-manager.js"
import { consoleScopeKey, isBoardHash, leaveMachineScope, prepareAllMachinesScope, publishBoardMachineSwitch, selectConsoleMachine } from "./board-machine-switch.js"
import { setOwnerDiagnosticsSource } from "./health-owner/source.js"
import { ownerDiagnostics } from "./health-owner/client.js"
import { forgetHandovers, handover, heldMasterKeyFor, watchIdentityPairing, type HandoverSession } from "./health-owner/handover.js"
import { IdentityHandoverDialog } from "./health-owner/IdentityHandoverDialog.js"
import { VIEWER_HEALTH_BUILD_FLAG, ViewerHealthLifecycle } from "../health-viewer/lifecycle.js"
import { machinePaired } from "./pairing-completion.js"
import { setProjectSyncSeam, syncSeamFor, type SyncClient } from "./project-sync.js"
import { forgetPersonas } from "../personas.js"
import { forgetSkillFeeds } from "../session/skill-feed.js"
import { clearPersonaDisplayCache } from "./persona-cache.js"
import { accountMachineForConfirmation, accountMachineRoster, devicesPageRows, machineIdentityFacts, withAccountNames, withAccountRegistrations, type AccountName } from "./unpaired-rows.js"
import { PairingRun, dropInvitation, pairingEnding, watchInvitations, type OpenedPairing, type PendingOffer, type PairStart, type PairState } from "./pair.js"
import {
  browserPendingPairings,
  durablePairViewer,
  durablePairViewerFromInvitation,
  resumePendingPairing,
} from "./pair-pending.js"
import { readPairProgress, writePairProgress, type PairHelperFollow, type PairProgress, type PairProgressStatus } from "./pair-progress.js"
import { PairingOverlay, PairingProgressButton, type PairRequest, type PairTarget } from "./PairPanel.js"
import { useEvery } from "../reads/hooks.js"
import { FleetUpdateNotice } from "./FleetUpdateNotice.js"
import { readPairAgentComparison, type PairAgentProgress, type PairAgentReply } from "./pair-agent.js"
import { readThroughRelay, setCloudConnectionRetry } from "./install.js"
import { setTerminalHost } from "./terminal-host.js"
import { clearTerminalCloseStates } from "./terminal-close-state.js"
import type { TerminalCloudClient } from "./terminal-transport.js"
import { machineForAddress } from "./document-target.js"
import { openingFor } from "./opening.js"
import { toolMovesConsole } from "./machine-tool.js"
import { CloudAccountContext } from "./account-context.js"
import { machinesByCapability, reportsMachinePresence, watchStoredMachinePairings } from "./machine-access.js"
import { answerSchedulePresence, fleetReaderMachine, publishScheduleFleet, type ScheduleMachine } from "./schedule-machines.js"
import { catalogURL } from "./strings.js"
import { RelayReader, machineApp, machineDescribed, presentsEvery } from "./relay-reader.js"
import { OPENED_ROW_QUIET_MS, openedRowShow } from "./opened-row.js"
import { FleetSessionList, type MachineToolbarAction } from "./FleetSessionList.js"
import { carrierReading, type CarrierReading } from "./carrier-state.js"
import { CloudSessionSheets, type PendingMachineAction } from "./CloudSessionSheets.js"
import { PeerAccessPage } from "./PeerAccessPage.js"
import { fleetMachineOffline, copilotFleetRows, destinationAvailable, destinationFragment, destinationFromFragment, destinationKey, fleetRowTitle,
  SessionExecutionRecovery, supersedingDestination, type FleetDetailProblem, type MachineListPresentation,
  type MachineSessionProjection, type ProjectedSession, type SessionContent, type SessionDestination,
  type SessionListPresentation, type SessionProjectionSource } from "./all-machine-sessions.js"
import { statusSource } from "./status-source.js"
import { STATUS_FRESH_MS, statusProjection } from "./status-projection.js"
import { RelayWriter, writeRoute } from "./relay-writer.js"
import { installScheduleWebhookManagement } from "./schedule-webhooks.js"
import { installCloudPush, type CloudPushClient } from "./cloud-push.js"
import {
  machineAccessProblem,
  machineListAnswer,
  machineListRefusal,
  retryReason,
  screenAfterConnected,
  type AccessProblem,
  type MachineListState,
} from "./state.js"
import "./cloud.css"
import { GateCard } from "./CloudGateCard.js"
import { CloudMachineSwitcher } from "./CloudMachineSwitcher.js"
import {
  CHOSEN,
  MACHINE_PRESENCE_RECHECK_MS,
  PENDING_TOOL,
  READ_PROBLEM_SHOW_AFTER_MS,
  SIGNED_IN,
  catalog,
  fleetDetailAnswer,
  pairDevice,
  pendingMachineTool,
  platformWord,
  present,
  readDeclaration,
  type Screen,
} from "./cloud-gate-helpers.js"
import { attentionWatch, type Attention } from "./admin/health/attention.js"
export { readDeclaration, type Declared } from "./cloud-gate-helpers.js"

export function CloudGate({ declared, sessionSource = null }: { declared: string; sessionSource?: SessionProjectionSource | null }) {
  const transport = useMemo(() => readDeclaration(declared), [declared])
  const [words, setWords] = useState(false)
  // A catalog that arrives late has words for a screen already on show
  // (`legacy/bridge.ts` `loadStrings`), and nothing else here would redraw it.
  const [, redraw] = useState(0)
  const [screen, setScreen] = useState<Screen>(() =>
    transport.kind === "misdeclared"
      ? { at: "misdeclared", reason: transport.reason }
      : transport.kind === "blocked"
        ? { at: "blocked", origin: transport.config.appOrigin }
        : { at: "checking" },
  )
  const [who, setWho] = useState<{ account: string; device: string } | null>(null)
  // The account this page is signed in to, connected or still on the pairing screen; kept through
  // a reconnect's "checking" so a handover in flight is not stopped by a redraw.
  const [handoverAccount, setHandoverAccount] = useState<string | null>(null)
  const [managingMachines, setManagingMachines] = useState(false)
  const [machineList, setMachineList] = useState<MachineListState>({ phase: "loading" })
  const machines = machineList.phase === "ready" ? machineList.machines : null
  const [problem, setProblem] = useState<AccessProblem | null>(null)
  // The banner shows a read problem only once it has lasted. A daemon restart
  // or a phone waking from the background loses a read or two and recovers on
  // the next one; drawing those as "reading failed" flashed a failure at a
  // device that was fine. The clock runs from the first failure of one
  // machine and code: later failures of the same kind replace the problem
  // object but must not start it again, or a machine failing every few
  // seconds would never be shown. Live Session updates clear transient
  // failures; successful reads also clear pairing failures.
  const problemKey = problem ? problem.machine + ":" + problem.code : ""
  const [problemHeldMs, setProblemHeldMs] = useState(0)
  useEffect(() => {
    setProblemHeldMs(0)
    if (!problemKey) return
    const shown = setTimeout(() => setProblemHeldMs(READ_PROBLEM_SHOW_AFTER_MS), READ_PROBLEM_SHOW_AFTER_MS)
    return () => clearTimeout(shown)
  }, [problemKey])
  const [chosen, setChosen] = useState<CloudMachine | null>(null)
  const [fleetScope, setFleetScope] = useState(() => location.hash === "#all-machines" || !!destinationFromFragment(location.hash))
  // The machine the header names, for pages that act on one machine (the Devices page's access
  // section). "All machines" names none.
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
  // A notification can focus an already open Home Screen app. Its worker
  // changes the fragment without remounting CloudGate, so follow that address
  // as well as the one present at boot.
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
  // A detail read that failed for a reason that may pass — a capability not
  // published yet, a status reading still settling — is read again on a press.
  // Without this the first answer was the last one until the whole page was
  // reloaded, which restored the same unreadable target.
  const [fleetReadAgain, setFleetReadAgain] = useState(0)
  const [executionReadRevision, setExecutionReadRevision] = useState(0)
  /**
   * The opened Session whose own row has not arrived, and the one this browser
   * has waited long enough for to say so (`opened-row.ts`).
   */
  const [rowPending, setRowPending] = useState(false)
  const [rowAbsent, setRowAbsent] = useState<string | null>(null)
  const noteRowPending = useCallback((pending: boolean) => setRowPending(pending), [])
  const [readerMachine, setReaderMachine] = useState<string | null>(null)
  const fleetTargetRef = useRef<SessionDestination | null>(null)
  fleetTargetRef.current = fleetScope ? fleetTarget : null
  const fleetPresentations = useRef(new Map<string, SessionListPresentation & {
    destination: SessionDestination; projection?: ProjectedSession }>())
  const fleetPresentationReceivedAt = useRef(new Map<string, number>())
  const fleetProjections = useRef(new Map<string, { reading: MachineSessionProjection; receivedAt: number }>())
  const [fleetWakeMachines, setFleetWakeMachines] = useState<ReadonlySet<string>>(() => new Set())
  const noteFleetWakeAvailability = useCallback((machineID: string, ready: boolean) => {
    setFleetWakeMachines((before) => {
      if (before.has(machineID) === ready) return before
      const next = new Set(before)
      if (ready) next.add(machineID)
      else next.delete(machineID)
      return next
    })
  }, [])
  const [fleetProjectionRevision, refreshFleetProjection] = useState(0)
  const noteFleetProjection = useCallback((machineID: string, reading: MachineSessionProjection) => {
    if (fleetProjections.current.get(machineID)?.reading === reading) return
    fleetProjections.current.set(machineID, { reading, receivedAt: Date.now() })
    refreshFleetProjection((revision) => revision + 1)
  }, [])
  const [fleetPresentationRevision, refreshFleetPresentation] = useState(0)
  const [titleRevision, refreshTitles] = useState(0)
  const confirmedTitles = useRef(new Map<string, string>())
  const noteFleetPresentations = useCallback((machineID: string,
    rows: readonly (SessionListPresentation & { destination: SessionDestination;
      projection?: ProjectedSession })[]) => {
    // A presentation pass may answer only its first row while ss/ replays the
    // rest. Keep the prior verified rows for a machine switch; the reader
    // checks each row's exact execution and freshness against the marker.
    for (const row of rows) {
      for (const [key, held] of fleetPresentations.current) {
        if (held.destination.machineID === machineID &&
          held.destination.sessionID === row.destination.sessionID &&
          held.destination.executionGeneration !== row.destination.executionGeneration) {
          fleetPresentations.current.delete(key)
          fleetPresentationReceivedAt.current.delete(key)
          confirmedTitles.current.delete(key)
        }
      }
      const key = destinationKey(row.destination)
      if (confirmedTitles.current.get(key) === row.title) confirmedTitles.current.delete(key)
      fleetPresentations.current.set(key, row)
      fleetPresentationReceivedAt.current.set(key, Date.now())
    }
    refreshFleetPresentation((revision) => revision + 1)
    if (reader.current?.machine === machineID && client.current)
      reader.current.attach(client.current)
  }, [])
  /** A console is on screen, for a machine this browser can read. */
  const [operationsAccess, setOperationsAccess] = useState(false)
  // One attention reader for the whole gate, so a remounted console never adds a poller. It
  // exists only for an administrator: nobody else ever sends the operator read.
  const attentionOrigin = operationsAccess && transport.kind === "cloud" ? transport.config.apiOrigin : null
  const attention = useMemo(() => attentionOrigin === null ? null : attentionWatch(attentionOrigin, (...a) => fetch(...a)), [attentionOrigin])
  const [operationsAttention, setOperationsAttention] = useState<Attention | null>(null)
  useEffect(() => {
    setOperationsAttention(null)
    return attention?.subscribe(setOperationsAttention)
  }, [attention])
  const consoleUp = !!chosen && screen.at === "console"
  /**
   * The machine the console is reading.
   *
   * Not always the one this tab chose: opening a fleet Session repoints the
   * reader at that Session's machine and leaves the choice alone. Everything a
   * person sees named, and the original one-machine list underneath it, follow
   * the reader, because that is whose rows are on the screen.
   */
  const reading = readerMachine ?? chosen?.id ?? null
  useEffect(() => {
    const machine = fleetScope && fleetTarget ? fleetTarget.machineID : reading
    if (!consoleUp || !machine) return
    if (fleetScope && !fleetTarget) client.current?.disableClassicSessionView?.()
    else client.current?.enableClassicSessionView?.(machine,
      fleetScope ? fleetTarget?.sessionID : undefined)
  }, [reading, fleetScope, fleetTarget && destinationKey(fleetTarget), consoleUp])
  const [pendingTool, setPendingTool] = useState<PendingMachineAction | null>(pendingMachineTool)
  const [switcherOpen, setSwitcherOpen] = useState(false)
  const [dashboardPicker, setDashboardPicker] = useState(false)
  const [dashboardMachine, setDashboardMachine] = useState<CloudMachine | null>(null)
  const switchOpener = useRef<HTMLElement | null>(null)
  const dashboardClosed = useCallback(() => setDashboardMachine(null), [])
  const dashboardRead = useMemo(() => dashboardMachine
    ? dashboardFetch(dashboardMachine.id, () => client.current) : undefined, [dashboardMachine?.id])
  const readDashboardUsage = useMemo(() => dashboardRead
    ? () => readMachineUsage(dashboardRead) : undefined, [dashboardRead])
  const switcherRef = useRef<HTMLDivElement>(null)
  const switchButtonRef = useRef<HTMLButtonElement>(null)
  const closeSwitcher = useCallback(() => {
    // Return focus before inert removes the closing menu from keyboard access.
    if (switcherRef.current?.querySelector(".cloud-switch-menu")?.contains(document.activeElement)) {
      const opener = switchOpener.current ?? switchButtonRef.current
      opener?.focus({ preventScroll: true })
    }
    setSwitcherOpen(false)
    setDashboardPicker(false)
  }, [])
  // Forgetting a machine (`forget.ts`): which one is being asked about, which
  // ones this tab or the account says are forgotten, and what the account
  // answered about the last one. The relay can retain an old snapshot after
  // revocation, so the account roster keeps those rows off the picker and the
  // Devices page alike.
  const [asking, setAsking] = useState<CloudMachine | null>(null)
  const [forgetting, setForgetting] = useState(false)
  const [forgotten, setForgotten] = useState<readonly string[]>([])
  const [told, setTold] = useState<{ machine: string; outcome: ForgetOutcome } | null>(null)
  // Cancel returns to the list that opened the question. A picker press stays
  // on the picker; a Devices-page press uncovers that page again.
  const forgetReturn = useRef<"machines" | "console">("machines")
  // Renaming one (`rename.ts`): which machine is being renamed, and what the
  // account answered about the last one. The new name is not written into the
  // list here, because this list is not the control plane's — it is what the
  // machines published — so the row keeps saying what its machine last said
  // and the answer says where the new name has arrived instead.
  const [naming, setNaming] = useState<CloudMachine | null>(null)
  const [renaming, setRenaming] = useState(false)
  const [renamed, setRenamed] = useState<{ machine: string; outcome: RenameOutcome } | null>(null)
  // Pairing (`pair.ts`): what was asked, how far it got, and the account's
  // names for the machines this browser cannot name itself.
  const [pairRequest, setPairRequest] = useState<PairRequest | null>(null)
  const [pairHidden, setPairHidden] = useState(false)
  const [pairStatus, setPairStatus] = useState<PairProgressStatus>("working")
  const [restoredHelper, setRestoredHelper] = useState<PairHelperFollow>()
  const pairHiddenRef = useRef(false)
  const pairProgress = useRef<PairProgress | null>(null)
  const keepPairProgress = useCallback((progress: PairProgress | null) => {
    pairProgress.current = progress
    writePairProgress(progress)
  }, [])
  const showPairing = useCallback(() => {
    pairHiddenRef.current = false
    setPairHidden(false)
    if (pairProgress.current) keepPairProgress({ ...pairProgress.current, hidden: false })
  }, [keepPairProgress])
  const hidePairing = useCallback(() => {
    pairHiddenRef.current = true
    setPairHidden(true)
    if (pairProgress.current) keepPairProgress({ ...pairProgress.current, hidden: true })
  }, [keepPairProgress])
  const [pairState, setPairState] = useState<PairState>({ phase: "idle" })
  const [names, setNames] = useState<ReadonlyMap<string, AccountName>>(new Map())
  const [registered, setRegistered] = useState<ReadonlyMap<string, AccountName>>(new Map())
  // Whether the account's roster has been asked for and not yet answered. The
  // tab does not open a machine meanwhile: the relay can still list one the
  // account revoked (`opening.ts`).
  const [rosterPending, setRosterPending] = useState(transport.kind === "cloud")
  const [rosterFailed, setRosterFailed] = useState(false)
  const [connectionMachineID, setConnectionMachineID] = useState<string | null>(null)
  const [connectionVersion, setConnectionVersion] = useState(0)
  const pairingStore = useMemo(() => browserPendingPairings(), [])

  /** Apply the account's durable answer, not only the relay's retained snapshots. */
  const rosterRequest = useRef(0)
  const readAccountRoster = useCallback((apiOrigin: string) => {
    const request = ++rosterRequest.current
    setRosterPending(true)
    setRosterFailed(false)
    setAccountRosterStatus("loading")
    void accountMachineRoster(apiOrigin).then((roster) => {
      if (request !== rosterRequest.current) return
      setRosterPending(false)
      if (!roster) {
        setRosterFailed(true)
        namesRef.current = new Map()
        registeredRef.current = new Map()
        setNames(namesRef.current)
        setRegistered(registeredRef.current)
        setAccountRosterStatus("failed", () => readAccountRoster(apiOrigin))
        return
      }
      namesRef.current = roster.names
      registeredRef.current = roster.registered
      setNames(roster.names)
      setRegistered(roster.registered)
      setForgotten((was) => [...new Set([...was, ...roster.revoked])])
      setAccountRosterStatus("ready")
    })
  }, [])
  // An opened handover is the first cryptographic proof for a browser that has
  // never decrypted this machine. Keep it until the reconnect below has read
  // the machine's retained envelopes and `viewerVerified` can take over.
  const claimedPairings = useRef(new Set<string>())
  const run = useRef<PairingRun | null>(null)
  const claimingPairing = useRef<Promise<PairState> | null>(null)
  const recoveringPairing = useRef<Promise<void> | null>(null)
  const invitation = useRef<PairingInvitation | null>(null)
  const namesRef = useRef(names)
  namesRef.current = names
  const registeredRef = useRef(registered)
  registeredRef.current = registered

  const session = useRef<RecoverableCloudSession | null>(null)
  const line = useRef<RecoveringCloudConnection | null>(null)
  const client = useRef<CloudClientHandle | null>(null)
  const startCloudInstallRef = useRef<() => boolean>(() => false)
  const readPairHelperQuota = useCallback(async (helper: string) => {
    const connection = client.current
    return connection?._machineRequestAs?.(crypto.randomUUID(), helper, "provider-quotas", {}, "read", 30_000)
  }, [])
  const [clientEpoch, setClientEpoch] = useState(0)
  const [assistantRefresh, setAssistantRefresh] = useState(0)
  const webBuild = transport.kind === "cloud" ? transport.config.build : ""
  const assistantRegistry = useMemo(() => who?.account ? new ProjectAssistantRegistry(who.account, who.account, evidence => {
    const current = client.current
    if (current?.account !== who.account) return
    current.viewerEvents?.recordImmediately?.("cloud.bots.roster.unavailable", {
      ...evidence, observed_at_ms: Date.now(), web_build: webBuild,
    })
  }, evidence => {
    const current = client.current
    if (current?.account !== who.account) return
    current.viewerEvents?.record?.("cloud.bots.read", {...evidence, web_build: webBuild})
  }) : null, [who?.account, webBuild])
  const assistantRegistryRef = useRef(assistantRegistry)
  const [assistantWorkIntent,setAssistantWorkIntent] = useState<AssistantWorkIntent | null>(null)
  const assistantWorkRequest = useRef(0)
  const assistantWorkOpened = useCallback((token:string) => setAssistantWorkIntent(held => held?.token === token ? null : held),[])
  assistantRegistryRef.current = assistantRegistry
  useEffect(() => () => assistantRegistry?.revoke(),[assistantRegistry])
  useEffect(() => {
    if (!assistantRegistry || !machines) return
    const account = assistantRegistry.accountKey
    const grants = cloudAssistantGrants(account,machines.filter(machine => !forgotten.includes(machine.id)),
      id => {
        const connection = client.current
        return {
          apiLevel: connection ? machineApp(connection,id).api_level : undefined,
          descriptorPending: !connection || !machineDescribed(connection,id),
        }
      },
      id => JSON.stringify([account,who?.device,id,machines.find(machine => machine.id === id)?.pairing,
        machines.find(machine => machine.id === id)?.operationAllowed]))
    const current = () => client.current?.account === account ? client.current : null
    assistantRegistry.sync(grants,grant => capturedAssistantRelayFetch(grant.machineID,current,CARRY_TABLE.carried),failure => {
      current()?.viewerEvents?.record?.("cloud.bots.roster.failed", { ...failure },
        [failure.machine,failure.stage,failure.code,failure.transport_code].join("|"))
    })
  },[assistantRegistry,machines,clientEpoch,who?.device,forgotten,assistantRefresh])
  const currentActionClient = useCallback(() => client.current, [])
  // A renewal replaces the client; the source moves its listeners to the new one.
  const clientChanges = useRef(new Set<() => void>())
  const liveSessionSource = useMemo(() => sessionSource ?? statusSource(() => client.current, (listener) => {
    clientChanges.current.add(listener)
    return () => { clientChanges.current.delete(listener) }
  }), [sessionSource])
  /**
   * Which road this page's reads of one machine take, read while the row is
   * drawn rather than held in state: the carrier opens and closes on its own,
   * and every pass of the list redraws these rows anyway. It opens nothing.
   */
  const carrierOf = useCallback((machine: string): CarrierReading | null => {
    const facts = client.current?.carrierFacts?.(machine)
    return facts ? carrierReading(facts) : null
  }, [])
  const admitFleetMutation = useCallback(async (target: SessionDestination) => {
    const current = client.current
    if (!current) throw Object.assign(new Error("The Cloud connection is unavailable."), { code: "offline" })
    const roster = await current.machines()
    if (!roster.machines.some((machine) => machine.id === target.machineID && machine.freshness === "current")) {
      throw Object.assign(new Error("The destination machine is no longer current."), { code: "execution_generation_changed" })
    }
    const reading = await liveSessionSource.readMachine(target.machineID, new AbortController().signal)
    if (client.current !== current || destinationAvailable(target, reading) !== "ready") {
      throw Object.assign(new Error("The selected Session execution changed."), { code: "execution_generation_changed" })
    }
  }, [liveSessionSource])
  useEffect(() => clearTerminalCloseStates(), [who?.account])
  // Opened diagnostics belong to one signed-in account; another account or none clears them.
  useEffect(() => ownerDiagnostics.bind(who?.account || null, null), [who?.account])
  // This page's own connection-health producer (docs/admin-connection-health-contract.md §11.4):
  // only in a build made with VITE_VIEWER_HEALTH=on, only while signed in to the Cloud, attributed
  // to the machine being read. A sign-out, a revocation, another account or unmounting stops it.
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
  // A machine's `#pairid=` link runs the identity handover once this page is signed in — on the
  // console or on the pairing screen, since signing in already registered this browser's device
  // key. The link waits in this tab's session storage through a sign-in; another account, or
  // none, stops a run. The handover gives a diagnostics key only, never relay access.
  useEffect(() => {
    if (transport.kind !== "cloud" || !handoverAccount) return
    return watchIdentityPairing(window, {
      apiOrigin: transport.config.apiOrigin, account: handoverAccount,
      session: () => session.current as unknown as HandoverSession | null,
      fetch: (input, init) => fetch(input, init),
    })
  }, [transport, handoverAccount])
  const reader = useRef<RelayReader | null>(null)
  const unlisten = useRef<(() => void) | null>(null)
  const recheck = useRef<ReturnType<typeof setTimeout> | null>(null)
  const uninstallScheduleWebhooks = useRef<(() => void) | null>(null)
  const uninstallCloudPush = useRef<(() => void) | null>(null)
  // What this tab has forgotten, where the machine source installed once can
  // read it. The source outlives every render that changes the list.
  const gone = useRef<readonly string[]>([])
  gone.current = forgotten

  // The Devices page's list belongs to this gate's line. A gate that is gone
  // leaves no source behind for a page to read an account through.
  useEffect(() => () => {
    rosterRequest.current += 1
    setAccountMachines(null)
  }, [])
  useEffect(() => () => setProjectSyncSeam(null), [])
  useEffect(() => () => {
    uninstallScheduleWebhooks.current?.()
    uninstallScheduleWebhooks.current = null
    uninstallCloudPush.current?.()
    uninstallCloudPush.current = null
  }, [])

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
    // What the document says it is in has to be what it is showing: a screen
    // reader picks a voice from it, a browser offers to translate against it,
    // and `next-strings.ts` chooses this app's own sentences by it. The
    // catalog sets it when one lands (`applyStrings`); when none does, the
    // words on the screen are the built-in English and this says so, rather
    // than leaving the tag the document was built with.
    void bootCatalog((tag) => catalogURL(transport.config, tag, document.baseURI)).finally(() => {
      redraw((n) => n + 1)
      setWords(true)
      document.documentElement.classList.remove("booting")
    })
  }, [transport])

  /** The machine list as the client computes it from what it has decrypted. */
  const machineListRequest = useRef(0)
  const listMachines = useCallback(() => {
    const current = client.current
    if (!current) return
    const request = ++machineListRequest.current
    if (recheck.current) clearTimeout(recheck.current)
    machinesByCapability(current, claimedPairings.current).then(
      (answer) => {
        if (client.current !== current || request !== machineListRequest.current) return
        setMachineList(machineListAnswer(answer))
        // Inside the window after connecting, machines are still arriving
        // channel by channel; look again when it closes.
        if (answer.syncing) recheck.current = setTimeout(listMachines, Math.max(1000, answer.retryAfterMs))
      },
      (error) => {
        if (client.current !== current || request !== machineListRequest.current) return
        setMachineList(machineListRefusal(error))
      },
    )
  }, [])

  // effect-exception(stream): Subscribes to the status-refresh signal that retries the line and relists machines.
  useEffect(() => onStatusRefresh(() => {
    line.current?.retry()
    listMachines()
    setAssistantRefresh(n => n + 1)
  }), [listMachines])

  // A machine leaves "current" by staying quiet, which is no event, so the list
  // was worked out again only when another machine spoke, and a page whose other
  // machines were quiet too went on showing a closed laptop as there. This is
  // arithmetic on what the page already decrypted; it sends nothing.
  const anyCurrent = machineList.phase === "ready" && machineList.machines.some((machine) => machine.freshness === "current")
  useEvery(MACHINE_PRESENCE_RECHECK_MS, listMachines, anyCurrent)

  const retryMachineList = useCallback(() => {
    setMachineList({ phase: "loading" })
    listMachines()
  }, [listMachines])

  // Account membership names candidates; only their complete saved key tuples
  // restore pairing. Do not wait for the first ss/ or orch/ publication.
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

  // A schedule move asks which machines report in now before it calls one
  // offline (`cloud/schedule-machines.ts`): the list above is not drawn again
  // once a console is on screen, so the fleet it published can be old.
  // effect-exception(boot): Registers the schedule presence answerer once for the gate's lifetime.
  useEffect(() => {
    answerSchedulePresence(async () => {
      const current = client.current
      if (!current) throw new Error("no Cloud client")
      const answer = await machinesByCapability(current, claimedPairings.current)
      setMachineList(machineListAnswer(answer))
      return answer.machines.map((machine) => ({
        id: machine.id,
        online: machine.freshness === "current",
        seenAt: machineIdentityFacts(machine).seenAt,
      }))
    })
    return () => answerSchedulePresence(null)
  }, [])

  /**
   * Point every seam on this page at `machineID`, in place.
   *
   * One machine at a time owns this page's `/v1/` fetches, its session stream,
   * its transcript pictures, its terminal host and the cards kept for it, and
   * `readThroughRelay` already carries all of them over to a new reader — that
   * is how the fleet opens a Session on a machine other than the one under the
   * console. A deliberate machine choice is the same move, so it is this same
   * code. It used to be `location.reload()` instead, which threw away the
   * console the person was looking at, and the list, the schedules and the
   * conversation all came back from nothing to arrive where this arrives
   * directly.
   *
   * Nothing here says which machine the *person* chose; that is `chosen`, and
   * `readerMachine` below is what the page is actually reading.
   */
  const pointAt = useCallback((machineID: string, current: CloudClientHandle): RelayReader => {
    if (reader.current?.machine === machineID) return reader.current
    const config = transport.kind === "cloud" ? transport.config : null
    const heldFleetRows = (machineID: string) => [...fleetPresentations.current.entries()]
      .filter(([key, row]) => row.destination.machineID === machineID &&
        !!row.projection &&
        Date.now() - (fleetPresentationReceivedAt.current.get(key) ?? 0) <= STATUS_FRESH_MS)
      .map(([, row]) => row)
    const next = new RelayReader(machineID, {
      strings: () => (config ? catalog(config) : Promise.resolve({})),
      carry: CARRY_TABLE,
      classicStatus: true,
      onClosed: (destination) => liveSessionSource.confirmedClosed?.(destination),
      onExecutionChanged: (machineID, sessionID) => {
        publish(READ_EXECUTION_CHANGED, { machineID, sessionID })
      },
      fleetTarget: () => fleetTargetRef.current,
      fleetPresentation: (target) => fleetPresentations.current.get(destinationKey(target)) ?? null,
      fleetPresentations: heldFleetRows,
      machineProjection: (machineID, fresh = false) => {
        const held = fleetProjections.current.get(machineID)
        if (!fresh && held && Date.now() - held.receivedAt <= STATUS_FRESH_MS) {
          const live = statusProjection(client.current, machineID)
          if (live.kind === "ready" && live.observedAt > (held.reading.observedAt ?? 0))
            return Promise.resolve(live)
          return Promise.resolve(held.reading)
        }
        return liveSessionSource.readMachine(machineID, new AbortController().signal, fresh)
      },
      listPresentations: async (machineID, expectedCount, expected) => {
        // Reuse the fleet's already verified rows, even if a newer
        // presentation pass has only delivered its first title. A partial
        // batch remains visibly partial until the signed set catches up.
        const held = heldFleetRows(machineID)
        // A partial fleet replay must not become the classic list's permanent
        // answer. Ask the machine for the missing display rows.
        // By identity, not by count: a held row of a Session closed within
        // the last `STATUS_FRESH_MS` made the number while a child a webhook
        // schedule had just opened stayed "Claude Session" with no Project.
        if (held.length && (expectedCount === null || held.length >= expectedCount) && presentsEvery(held, expected))
          return held as MachineListPresentation[]
        const fresh = await liveSessionSource.readMachinePresentations?.(
          machineID, new AbortController().signal) ?? null
        if (!fresh) return held.length ? held as MachineListPresentation[] : null
        const byExecution = new Map(held.map((row) => [destinationKey(row.destination), row as MachineListPresentation]))
        for (const row of fresh) byExecution.set(destinationKey(row.destination), row)
        return [...byExecution.values()]
      },
      resolveSession: async (machineID, sessionID) => {
        const reading = await liveSessionSource.readMachine(machineID, new AbortController().signal)
        return reading.kind === "ready"
          ? reading.rows.find((row) => row.destination.sessionID === sessionID && row.freshness === "current")?.destination ?? null
          : null
      },
      admitFleetMutation,
    })
    const writer = new RelayWriter(next.writeHost)
    next.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
    next.attach(current)
    reader.current = next
    setReaderMachine(machineID)
    setTerminalHost({ client: current as unknown as TerminalCloudClient, machine: machineID })
    readThroughRelay(next)
    // What the seam answered and how, for whoever is looking at this page's
    // behaviour from devtools; nothing reads it back.
    ;(globalThis as { __clawdlineCloudSeam?: RelayReader }).__clawdlineCloudSeam = next
    // Which machine this page is talking to is settled here, and only here, so
    // this is where the cards kept for it come back (F4, `session/persist.ts`).
    // Not before: a session id is a terminal id, and a card kept for one
    // machine's `%1` put back under another's would be words for whatever that
    // one holds.
    cardsAreFor(machineID)
    // Catalogs read once "per page" were read once per machine while a page
    // was one machine's for its whole life. They are not any more.
    forgetPersonas()
    // The Skill feed's cursor and ledger were the last machine's; a row of
    // this machine now shares the page's own feed (session/skill-feed.ts).
    forgetSkillFeeds(machineID)
    return next
  }, [transport, admitFleetMutation, liveSessionSource])

  /**
   * Read `machine`, and — unless `remember` says otherwise — record it as the
   * machine this tab chose.
   *
   * `remember` is false for the machine the fleet reads underneath itself: it
   * is `opening.ts`'s pick, not the person's, and writing it down made the
   * fleet last exactly one page load.
   */
  const choose = useCallback((machine: CloudMachine, remember = true) => {
    const current = client.current
    if (!current || !machine.selectable) return
    // A machine this tab has forgotten still has decrypted snapshots behind it
    // and would open a console reading a line the account has stopped routing.
    if (forgotten.includes(machine.id)) return
    try {
      if (remember) sessionStorage.setItem(CHOSEN + (current.account ?? ""), machine.id)
    } catch {
      /* a tab that cannot remember asks again after a reload */
    }
    const moving = reader.current !== null && reader.current.machine !== machine.id
    pointAt(machine.id, current)
    current.enableClassicSessionView?.(machine.id)
    // A terminal closed on the machine being left is not a terminal closed on
    // the one being opened; its id means nothing here.
    if (moving) clearTerminalCloseStates()
    const config = transport.kind === "cloud" ? transport.config : null
    // Only when there is something to change: a press that lands on the
    // machine already underneath must not tear down a webhook registration
    // that is in flight.
    if (config && (moving || !uninstallScheduleWebhooks.current)) {
      uninstallScheduleWebhooks.current?.()
      uninstallCloudPush.current?.()
      // Notifications are the account's, not this machine's: the browser
      // subscribes once with Cloud's key and every machine on the account is
      // handed the subscription (`cloud-push.ts`).
      uninstallCloudPush.current = installCloudPush({
        apiOrigin: config.apiOrigin,
        connected: () => {
          const active = client.current
          if (!active) throw Object.assign(new Error("the cloud connection is not ready"), { code: "offline" })
          return active as unknown as CloudPushClient
        },
      })
      uninstallScheduleWebhooks.current = installScheduleWebhookManagement({
        apiOrigin: config.apiOrigin,
        machineID: machine.id,
        connected: () => {
          const active = client.current
          if (!active) throw Object.assign(new Error("the cloud connection is not ready"), { code: "offline" })
          return active
        },
      })
    }
    // Always, including when the reader was already on this machine: the fleet
    // repoints the reader under an opened Session, so a choice that lands on
    // the machine already underneath still has to settle the person's choice,
    // or the header keeps naming the machine this tab chose first while the
    // list below it is another machine's.
    setChosen(machine)
    setManagingMachines(false)
    setScreen({ at: "console" })
  }, [transport, forgotten, pointAt])

  const openAssistantWork = useCallback((work: WorkDestination) => {
    const ticket = ++assistantWorkRequest.current
    const registry = assistantRegistryRef.current
    // Task-only links retain their real ID/state until a sanitized task destination exists.
    if (!registry || !work.board_item_id) return
    void registry.captureWorkItem(work,new AbortController().signal).then(captured => {
      if (ticket !== assistantWorkRequest.current || assistantRegistryRef.current !== registry || !captured.current()) return
      const machine = machinesRef.current?.find(row => row.id === captured.machineID && row.selectable)
      if (!machine) return
      // The new App receives the full item as an intent. Its own effect waits for the Board owner.
      flushSync(() => {
        setAssistantWorkIntent({...captured,token:crypto.randomUUID()})
        setFleetScope(false);setFleetTarget(null);choose(machine,false)
      })
    }).catch(error => toast(`${assistantWords(document.documentElement.lang).sourceError} (${assistantErrorCode(error)})`))
  },[choose])

  /** The machine this tab remembers choosing, for the account it is signed in to. */
  const remembered = useCallback(() => {
    try {
      return sessionStorage.getItem(CHOSEN + (who?.account ?? ""))
    } catch {
      return null
    }
  }, [who])

  /**
   * Forget `machine`, once the person has said so to its name.
   *
   * This is the only irreversible, outward-facing thing the gate does, and
   * everything it can be told is said rather than reduced to a boolean: what
   * the account answered, including the sentence about what a revoke does not
   * undo, and which of "refused", "no such machine" and "could not be read" it
   * was. Nothing is retried; a second DELETE on an answer nobody could read
   * would be a second irreversible act on a guess.
   */
  const forget = useCallback(
    async (machine: CloudMachine): Promise<ForgetOutcome | null> => {
      if (transport.kind !== "cloud" || forgetting) return null
      setForgetting(true)
      setTold(null)
      const outcome = await forgetMachine(transport.config.apiOrigin, machine.id)
      setForgetting(false)
      setAsking(null)
      setTold({ machine: machine.name || machine.label || machine.id, outcome })
      if (outcome.kind !== "forgotten") return outcome
      assistantRegistryRef.current?.revoke(machine.id)
      setForgotten((was) => (was.includes(machine.id) ? was : [...was, machine.id]))
      const next = afterForget({
        forgotten: machine.id,
        remembered: remembered(),
        reading,
      })
      if (next.clearRemembered) {
        try {
          sessionStorage.removeItem(CHOSEN + (who?.account ?? ""))
        } catch {
          /* a tab that cannot remember asks again after a reload */
        }
      }
      if (next.backToList) {
        // The console on screen is reading a machine the account no longer
        // routes to. Say so over it, as a dropped line is said over it, and
        // leave the way out where the header's own way out is: another machine
        // is another page (`aside`).
        reader.current?.lost()
        setScreen({ at: "machines" })
      }
      return outcome
    },
    [transport, forgetting, remembered, reading, who],
  )

  /**
   * Call `machine` something else on this account, once the person has typed
   * it against the machine's own name.
   *
   * Nothing is retried and nothing is assumed: `rename.ts` answers which of
   * "refused", "no such machine" and "could not be read" it was. A confirmed
   * rename updates the account labels in this tab immediately; the machine's
   * retained descriptor may still carry the old hostname.
   */
  const rename = useCallback(
    async (machine: CloudMachine, name: string): Promise<RenameOutcome | null> => {
      if (transport.kind !== "cloud" || renaming) return null
      setRenaming(true)
      setRenamed(null)
      const outcome = await renameMachine(transport.config.apiOrigin, machine.id, name)
      setRenaming(false)
      setRenamed({ machine: machine.name || machine.label || machine.id, outcome })
      if (outcome.kind === "renamed") {
        // An earlier roster read must not overwrite the successful PATCH with
        // its pre-rename name when the two requests finish out of order.
        rosterRequest.current += 1
        const account = { name: outcome.name, platform: registeredRef.current.get(machine.id)?.platform ?? "" }
        registeredRef.current = new Map(registeredRef.current).set(machine.id, account)
        namesRef.current = new Map(namesRef.current).set(machine.id, account)
        setRegistered(registeredRef.current)
        setNames(namesRef.current)
        setRosterPending(false)
        setRosterFailed(false)
        setAccountRosterStatus("ready")
      }
      // A name this page would not send, or a bound the account would refuse,
      // never left the browser: the question stays open with what was typed.
      if (outcome.kind === "blank" || outcome.kind === "too_long") return outcome
      setNaming(null)
      return outcome
    },
    [transport, renaming],
  )

  const pairingClaimed = useCallback((machine: string) => {
    claimedPairings.current.add(machine)
    listMachines()
    machinePaired(machine)
    setConnectionVersion((version) => version + 1)
  }, [listMachines])

  const keepPairHandover = useCallback((pending: PendingOffer, opened: OpenedPairing) => {
    const progress = pairProgress.current
    if (progress?.pairingID !== pending.pairingID) return
    keepPairProgress({
      ...progress,
      handover: { ...opened, phase: "paired", fingerprint: pending.fingerprint },
    })
  }, [keepPairProgress])

  /**
   * Continue a live claim after dismissal or reload. Only this tab's saved
   * offer can restore its presentation and the task that was already started.
   */
  const recoverPairing = useCallback(() => {
    const current = session.current
    const account = current?.account
    const device = current?.deviceID
    if (!current || !account || !device || claimingPairing.current || recoveringPairing.current) return
    const active = pairProgress.current
    if (active && (active.account !== account || active.device !== device)) {
      keepPairProgress(null)
      setRestoredHelper(undefined)
      setPairRequest(null)
      setPairState({ phase: "idle" })
    }
    if (pairProgress.current?.handover) return
    const saved = pairProgress.current ? null : readPairProgress(account, device)
    const previousRun = run.current
    const restore = (progress: PairProgress, state: PairState) => {
      if (run.current !== previousRun || session.current?.account !== account || session.current.deviceID !== device) return
      pairProgress.current = progress
      pairHiddenRef.current = progress.hidden
      setPairHidden(progress.hidden)
      setPairStatus(state.phase === "waiting" ? "working" : state.phase === "paired" ? "checking" : "attention")
      setRestoredHelper(state.phase === "waiting" || state.phase === "paired" ? progress.helper : undefined)
      setPairRequest({ mode: "offer", machine: progress.machine })
      setPairState(state)
    }
    if (saved?.handover) {
      restore(saved, saved.handover)
      return
    }

    const recovery = resumePendingPairing(current, pairingStore, {
      onOffer(pending) {
        if (saved?.pairingID === pending.pairingID) {
          const { fragment, fingerprint, expiresAt } = pending
          restore(saved, { phase: "waiting", fragment, fingerprint, expiresAt })
        }
      },
      onOpened(pending, opened) {
        keepPairHandover(pending, opened)
        const progress = pairProgress.current
        if (progress?.pairingID === pending.pairingID && progress.handover) setPairState(progress.handover)
      },
    })
      .then((opened) => {
        if (opened) pairingClaimed(opened.machineID)
        else if (saved && !pairProgress.current) {
          restore(saved, saved.expiresAt <= current.now() ? { phase: "expired" } : { phase: "refused", code: "pairing_gone" })
        }
      })
      .catch((error: unknown) => {
        if (saved && (!pairProgress.current || pairProgress.current.pairingID === saved.pairingID && !pairProgress.current.handover)) {
          restore(saved, pairingEnding(error))
        }
        console.warn("clawdline: pending browser pairing was not settled", error)
      })
      .finally(() => {
        if (recoveringPairing.current === recovery) recoveringPairing.current = null
      })
    recoveringPairing.current = recovery
  }, [keepPairHandover, keepPairProgress, pairingClaimed, pairingStore])

  // effect-exception(other): Visibility, pageshow and online listeners that resume pairing recovery.
  useEffect(() => {
    if (!pairingRecoveryActive) return
    const resume = () => { if (!document.hidden) recoverPairing() }
    document.addEventListener("visibilitychange", resume)
    window.addEventListener("pageshow", resume)
    window.addEventListener("online", resume)
    return () => {
      document.removeEventListener("visibilitychange", resume)
      window.removeEventListener("pageshow", resume)
      window.removeEventListener("online", resume)
    }
  }, [pairingRecoveryActive, recoverPairing])

  /**
   * Start one pairing. It is only ever called from a press — a row, a card,
   * the door's button, a link's confirm — never from a render, because a
   * machine's link accepts one answer and a render can happen twice.
   */
  const pair = useCallback((request: PairRequest, start: PairStart) => {
    run.current?.stop()
    keepPairProgress(null)
    setRestoredHelper(undefined)
    setAsking(null)
    setNaming(null)
    setPairRequest(request)
    const next = new PairingRun(start, (state) => {
      if (run.current === next) setPairState(state)
    })
    run.current = next
    setPairState(next.state)
    const claiming = next.begin()
    claimingPairing.current = claiming
    void claiming.then((state) => {
      if (claimingPairing.current === claiming) claimingPairing.current = null
      // A machine's link is good for one answer, whatever the answer was.
      if (request.mode === "invitation") dropInvitation(sessionStorage)
      if (state.phase === "paired") pairingClaimed(state.machineID)
      // Stopping only puts the card away. Settle the still-live offer after
      // the previous claim has finished.
      if (state.phase === "stopped") recoverPairing()
    })
  }, [keepPairProgress, pairingClaimed, recoverPairing])

  /** Show this browser's code for `machine`, or for whichever machine runs it. */
  const pairOffer = useCallback(
    (machine: PairTarget | null) => {
      const current = session.current
      const account = current?.account
      const device = current?.deviceID
      if (!current || !account || !device) return
      let expectedRun: PairingRun | null = null
      pair({ mode: "offer", machine }, durablePairViewer(current, pairingStore, {
        onOffer(pending) {
          if (run.current !== expectedRun) return
          keepPairProgress({
            account, device, pairingID: pending.pairingID, machine,
            expiresAt: pending.expiresAt, hidden: pairHiddenRef.current,
          })
        },
        onOpened: keepPairHandover,
      }))
      expectedRun = run.current
    },
    [keepPairHandover, keepPairProgress, pair, pairingStore],
  )

  /** Open the guide first; choosing the browser-first path is what mints an offer. */
  const openPairing = useCallback((machine: PairTarget | null) => {
    showPairing()
    if (pairHidden && pairRequest) return
    run.current?.stop()
    run.current = null
    setAsking(null)
    setNaming(null)
    setPairState({ phase: "idle" })
    setPairRequest({ mode: "offer", machine, startLocal: nativePairingAvailable() })
  }, [pairHidden, pairRequest, showPairing])

  /** Answer the machine's link this page was opened with, once the person has said so. */
  const pairInvitation = useCallback(() => {
    const current = session.current
    const link = invitation.current
    if (!current || !link) return
    pair({ mode: "invitation", ok: true, code: "" }, durablePairViewerFromInvitation(current, link, pairingStore))
  }, [pair, pairingStore])

  /** Put the card away. A run still waiting stops waiting; see `PairingRun.stop`. */
  const closePairing = useCallback(() => {
    run.current?.stop()
    run.current = null
    if (pairRequest?.mode === "invitation") dropInvitation(sessionStorage)
    invitation.current = null
    setPairRequest(null)
    keepPairProgress(null)
    setRestoredHelper(undefined)
    showPairing()
    setPairState({ phase: "idle" })
    recoverPairing()
  }, [keepPairProgress, pairRequest, recoverPairing, showPairing])

  // A pairing from the machine's own QR or link needs no comparison
  // afterwards. The invitation's secret travelled only in the fragment, the
  // offer went back sealed with it, and the handover is sealed to this
  // browser's ephemeral key inside that offer, so Cloud could neither read nor
  // replace either side: the machine key that arrived is the machine's. The
  // fingerprint screen would compare that key with itself. A pairing from a
  // code this browser showed (`offer`) keeps the comparison.
  useEffect(() => {
    if (pairRequest?.mode !== "invitation" || pairState.phase !== "paired") return
    const id = pairState.machineID
    const name = machinesRef.current?.find((machine) => machine.id === id)?.label ?? names.get(id)?.name ?? id
    closePairing()
    toast(nextWord("cloudPairDoneToast", { machine: name }))
  }, [pairRequest?.mode, pairState, closePairing, names])

  /**
   * A machine's pairing link, when this page was opened from one — at boot,
   * in place once a standalone window keeps the link (`same-page-links.ts`),
   * or when iOS brings an already-open Home Screen app back to the front. It
   * is read, taken out of the address, and waits for a press.
   */
  const readInvitation = useCallback((raw: string) => {
    showPairing()
    run.current?.stop()
    run.current = null
    setPairState({ phase: "idle" })
    try {
      invitation.current = decodePairingInvitation(raw, Date.now())
      setPairRequest({ mode: "invitation", ok: true, code: "" })
    } catch (error) {
      invitation.current = null
      dropInvitation(sessionStorage)
      const code = error && typeof (error as { code?: unknown }).code === "string" ? (error as { code: string }).code : "bad_invitation"
      setPairRequest({ mode: "invitation", ok: false, code })
    }
  }, [])

  useEffect(() => {
    const stopWatching = watchInvitations(window, readInvitation)
    return () => {
      stopWatching()
      run.current?.stop()
    }
  }, [readInvitation])

  // The Devices page's Pair button opens this card for its machine. A gate
  // that is gone leaves nothing behind for a card to press.
  const machinesRef = useRef(machines)
  machinesRef.current = machines
  useEffect(() => {
    setMachinePairing((id) => {
      const known = machinesRef.current?.find((m) => m.id === id)
      const named = known ? withAccountNames([known], namesRef.current, present)[0] : null
      openPairing({ id, name: named ? named.name || named.label || id : id })
    })
    setMachineForgetting((id) => {
      const named = accountMachineForConfirmation(
        id, machinesRef.current, registeredRef.current, namesRef.current,
        present, gone.current)
      if (!named) return
      setTold(null)
      forgetReturn.current = "console"
      setManagingMachines(true)
      setAsking(named)
      setScreen({ at: "machines" })
    })
    return () => {
      setMachinePairing(null)
      setMachineForgetting(null)
    }
  }, [openPairing])

  // The Devices page's machine sheet acts through the same paths as the gate's
  // own list (`machine-manager.ts`). Refs, because the sheet outlives the
  // renders that replace these callbacks.
  const forgetRef = useRef(forget)
  forgetRef.current = forget
  const renameRef = useRef(rename)
  renameRef.current = rename
  const openPairingRef = useRef(openPairing)
  openPairingRef.current = openPairing
  // effect-exception(boot): Registers the machine manager seam with callbacks for the gate's lifetime.
  useEffect(() => {
    if (transport.kind !== "cloud") return
    const busy = { kind: "unreadable", status: null, code: "busy" } as const
    setMachineManager({
      apiOrigin: transport.config.apiOrigin,
      deviceID: () => client.current?.deviceID ?? null,
      carrier: (machine) => carrierOf(machine),
      tryDirect: async (machine) => {
        const current = client.current
        if (!current?.tryDirect) return { kind: "unsupported" }
        return current.tryDirect(machine)
      },
      sameNetworkAvailable: (machine) => client.current?.sameNetworkAvailable?.(machine) === true,
      enableSameNetwork: async (machine) => {
        const current = client.current
        if (!current?.enableSameNetwork) throw new Error("unsupported")
        await current.enableSameNetwork(machine)
      },
      rename: async (machine, name) => (await renameRef.current(machine, name)) ?? busy,
      forget: async (machine) => (await forgetRef.current(machine)) ?? busy,
      serves: (machine, word) => client.current?.machineDescriptor?.(machine)?.machine?.commands?.includes(word) === true,
      ask: async (machine, word, body, kind) => {
        const request = client.current?._machineRequestAs
        if (!request) throw Object.assign(new Error("machine_unavailable"), { code: "machine_unavailable" })
        return await request.call(client.current, crypto.randomUUID(), machine, word, body, kind, 30_000) as Record<string, unknown>
      },
      invited: () => Boolean((session.current as { invited?: unknown } | null)?.invited),
      headerMachine: () => headerMachine.current,
      selectMachine: selectConsoleMachine,
      pair: (id, approvedName, instaBox) => {
        if (id === null) { openPairingRef.current(null); return }
        const known = machinesRef.current?.find((m) => m.id === id)
        const named = known ? withAccountNames([known], namesRef.current, present)[0] : null
        openPairingRef.current({ id, name: approvedName || named?.name || named?.label || id, instaBox })
      },
      startCloudInstall: () => startCloudInstallRef.current(),
    })
    // The owner-diagnostics reader's authority, read from the session at each call: the account
    // and device, this device's signing key, and the epochs its last device token was minted
    // under (null until one was minted: unknown, never guessed). The master secret comes only
    // from an identity handover record (`health-owner/handover.ts`); a browser paired before that
    // handover holds an AES-only key with no epoch, so it answers key_handover_required.
    type Held = { account?: string | null; deviceID?: string | null; devicePrivateKey?: CryptoKey | null
      tokenIdentity?: { identityEpoch: number; deviceKeyEpoch: number } | null }
    const held = () => session.current as unknown as Held | null
    setOwnerDiagnosticsSource({
      apiOrigin: transport.config.apiOrigin,
      accountID: () => held()?.account ?? null,
      deviceID: () => held()?.deviceID ?? null,
      proofIdentity: () => ({
        signingKey: held()?.devicePrivateKey ?? null,
        deviceKeyEpoch: held()?.tokenIdentity?.deviceKeyEpoch ?? null,
        identityEpoch: held()?.tokenIdentity?.identityEpoch ?? null,
      }),
      heldMasterKey: (machine) => heldMasterKeyFor(held()?.account ?? null, machine),
    })
    return () => {
      setMachineManager(null)
      setOwnerDiagnosticsSource(null)
      ownerDiagnostics.clear("source_removed")
    }
  }, [transport, carrierOf])

  const askForget = useCallback((machine: CloudMachine | null) => {
    if (machine) forgetReturn.current = "machines"
    setAsking(machine)
    if (!machine && forgetReturn.current === "console") {
      forgetReturn.current = "machines"
      setManagingMachines(false)
      setScreen({ at: "console" })
    }
  }, [])

  const onUpdate = useCallback(
    (update: CloudUpdate) => {
      switch (update.state) {
        case "connected": {
          const next = update.client
          if (assistantRegistryRef.current?.accountKey !== next.account) assistantRegistryRef.current?.revoke()
          client.current = next
          for (const listener of [...clientChanges.current]) listener()
          setClientEpoch((epoch) => epoch + 1)
          setWho({ account: next.account ?? "", device: next.deviceID ?? "" })
          setHandoverAccount(next.account || null)
          // The Devices page reads the account's machines through this, and
          // says so under its heading. It is the client at the moment of the
          // call rather than this one, because a renewal replaces it
          // (`legacy/devices-bridge.ts`). A machine this tab or the account
          // has forgotten can still be on the list the relay decrypted; it is
          // left out here as the picker leaves it out, because the account has
          // stopped listing it.
          // Project settings sync reads a source machine while this console
          // shows another (`cloud/project-sync.ts`); the client is read per
          // call because a renewal replaces it.
          setProjectSyncSeam(syncSeamFor(
            () => client.current as unknown as SyncClient | null,
            () => reader.current?.machine ?? null,
          ))
          setAccountMachines(async () => {
            const current = client.current
            if (!current) return { machines: [], syncing: true, retryAfterMs: 1000 }
            const answer = await machinesByCapability(current, claimedPairings.current)
            // The same corrections the gate's list makes: the account's name
            // where this browser has none of its own, no forgotten machine, and
            // no session count where it could not read the sessions to count them.
            const named = withAccountNames(
              withAccountRegistrations(answer.machines, registeredRef.current, present),
              namesRef.current, present)
            return {
              machines: devicesPageRows(named, gone.current),
              syncing: answer.syncing,
              retryAfterMs: answer.retryAfterMs,
            }
          })
          if (transport.kind === "cloud") readAccountRoster(transport.config.apiOrigin)
          unlisten.current?.()
          unlisten.current = next.events((event) => {
            // Machine presence belongs to the machine, not the view. A
            // single-machine page has a reader too; skipping its verified
            // reports stranded the roster at "offline" after a reconnect.
            // When every row was stale the timer below was also stopped, so
            // no later pass could repair either machine's status.
            if (reportsMachinePresence(event)) listMachines()
            // Clear transient warnings on live Session recovery, and pairing failures on a successful read.
            setProblem((held) => accessProblemAfterRead(held, event))
            const listed = machinesRef.current
            const access = machineAccessProblem(
              event,
              next.viewerEvents,
              listed?.length === 1 ? listed[0]!.id : null,
            )
            if (access) {
              if (["revoked","device_revoked","unauthorized","forbidden","machine_pairing_required","unknown_key","unknown_sender","missing_capability","capability_denied"].includes(access.code))
                assistantRegistryRef.current?.revoke(access.machine)
              setProblem(access)
            }
          })
          recoverPairing()
          listMachines()
          if (reader.current) {
            // A renewal or a reconnect: the console keeps reading, through the new client.
            reader.current.attach(next)
            const target = fleetTargetRef.current
            if (fleetScopeRef.current && !target) next.disableClassicSessionView?.()
            else next.enableClassicSessionView?.(reader.current.machine,
              fleetScopeRef.current ? target?.sessionID : undefined)
            setTerminalHost({ client: next as unknown as TerminalCloudClient, machine: reader.current.machine })
            setScreen((current) => screenAfterConnected(current, true))
            return
          }
          setScreen((current) => screenAfterConnected(current, false))
          return
        }
        case "sign_in":
          assistantRegistryRef.current?.revoke()
          forgetPersonas()
          clearPersonaDisplayCache()
          setOperationsAccess(false)
          handover.stop()
          setHandoverAccount(null)
          ownerDiagnostics.clear("sign_out")
          setScreen({ at: "sign_in", url: update.url })
          return
        case "pairing_required":
          setScreen({ at: "pairing", account: update.accountID })
          setHandoverAccount(update.accountID || null)
          if (transport.kind === "cloud") {
            readAccountRoster(transport.config.apiOrigin)
          }
          recoverPairing()
          return
        case "device_limit_reached":
          setScreen({ at: "device_limit", tier: update.tier, limit: update.limit })
          return
        case "retrying":
          reader.current?.lost()
          setTerminalHost(null)
          if (!reader.current) {
            setScreen({
              at: "retrying",
              reason: retryReason(update.error, navigator.onLine !== false),
              seconds: Math.max(1, Math.ceil(update.afterMs / 1000)),
            })
          }
          return
        case "terminal_error":
          reader.current?.lost()
          setTerminalHost(null)
          setScreen({ at: "failed", code: update.error?.code ?? update.reason ?? "terminal_error" })
          return
        case "revoked": {
          assistantRegistryRef.current?.revoke()
          forgetPersonas()
          clearPersonaDisplayCache()
          reader.current?.lost()
          setTerminalHost(null)
          // A revoked device keeps no diagnostics authority: the handover in flight stops, opened
          // plaintext is dropped, and this account's handover keys are deleted from this browser.
          handover.stop()
          setHandoverAccount(null)
          viewerHealth.current?.stop("session_gone")
          ownerDiagnostics.clear("revoked")
          const revokedAccount = session.current?.account
          if (revokedAccount) void forgetHandovers(revokedAccount).catch(() => undefined)
          setOperationsAccess(false)
          setScreen({ at: "revoked", url: session.current?.signInURL() ?? "" })
          return
        }
        case "reconnecting":
          reader.current?.lost()
          setTerminalHost(null)
          return
      }
    },
    [listMachines, transport, recoverPairing, readAccountRoster],
  )

  const start = useCallback(() => {
    if (transport.kind !== "cloud") return
    // Before any session or device exists: a Safari page on an iPhone would
    // spend a device slot on a key the Home Screen app can never read.
    if (cloudOnboardingMode(window) === "install") {
      setScreen({ at: "install" })
      return
    }
    if (!session.current) {
      const device = cloudViewerDeviceMetadata(window)
      session.current = newCloudSession({ config: transport.config, deviceKind: device.kind, deviceName: device.name, onOperationsAccess: setOperationsAccess })
    }
    line.current?.stop()
    if (!reader.current) setScreen({ at: "checking" })
    line.current = keepConnectedRecovering(session.current, { onState: onUpdate })
    setCloudConnectionRetry(() => line.current?.retry())
  }, [transport, onUpdate])

  const signInForMachineList = useCallback(() => {
    const url = session.current?.signInURL()
    if (url) location.assign(url)
    else start()
  }, [start])

  useEffect(() => {
    start()
    return () => {
      line.current?.stop()
      line.current = null
      setCloudConnectionRetry(null)
      setTerminalHost(null)
      unlisten.current?.()
      unlisten.current = null
      if (recheck.current) clearTimeout(recheck.current)
    }
  }, [start, connectionVersion])

  /**
   * Leave the machine this tab chose and start again at the list. This drops
   * only this tab's choice; the machine keeps its place on the account, which
   * is what `forget` above is for.
   */
  const leave = useCallback(() => {
    leaveMachineScope(CHOSEN + (who?.account ?? ""))
    setManagingMachines(true)
    // The open console may have decrypted machine rows since this list was
    // last drawn. Re-read their pairing and observation facts on entry.
    listMachines()
    if (transport.kind === "cloud") readAccountRoster(transport.config.apiOrigin)
    setScreen({ at: "machines" })
  }, [who, listMachines, readAccountRoster, transport])

  /** Put away the in-place picker without changing the machine underneath it. */
  const closeMachinePicker = useCallback(() => {
    if (!reading) return
    try {
      sessionStorage.setItem(CHOSEN + (who?.account ?? ""), reading)
    } catch {
      /* the console still stays on the machine already attached */
    }
    setManagingMachines(false)
    setScreen({ at: "console" })
  }, [reading, who])

  useEffect(() => {
    if (!switcherOpen) return
    const outside = (event: PointerEvent) => {
      if (!switcherRef.current?.contains(event.target as Node) &&
        !switchOpener.current?.contains(event.target as Node)) closeSwitcher()
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return
      event.preventDefault()
      event.stopPropagation()
      closeSwitcher()
      const opener = switchOpener.current ?? switchButtonRef.current
      opener?.focus()
    }
    document.addEventListener("pointerdown", outside)
    document.addEventListener("keydown", escape, true)
    return () => {
      document.removeEventListener("pointerdown", outside)
      document.removeEventListener("keydown", escape, true)
    }
  }, [switcherOpen, closeSwitcher])

  const shown = useMemo<MachineListState>(
    () => {
      if (machineList.phase === "refused") return machineList
      const relay = machineList.phase === "ready" ? machineList.machines : []
      const visible = withAccountNames(withAccountRegistrations(relay, registered, present), names, present)
        .filter((machine) => !forgotten.includes(machine.id))
        .map((machine) => {
          const operation = client.current?.machineDescriptor?.(machine.id)?.machine?.operation_allowed
          return { ...machine, operationAllowed: typeof operation === "boolean" ? operation : null }
        })
      return visible.length ? { phase: "ready", machines: visible }
        : machineList.phase === "ready" ? { phase: "empty_authoritative" } : machineList
    },
    [machineList, names, registered, forgotten],
  )
  const { quickMachines, refusalStatsMachines } = useConsoleMachines(shown, client)
  const opening = useMemo(() => {
    if (screen.at !== "machines" || managingMachines || rosterPending || rosterFailed || !who ||
      machineList.phase === "loading" || shown.phase !== "ready") return null
    const exact = destinationFromFragment(location.hash)
    const document = exact ? null : machineForAddress(location.hash, null)
    return openingFor({
      machines: shown.machines,
      addressed: exact ? { machine: exact.machineID, inFleet: true }
        : document ? { machine: document } : null,
      everyMachineAddressed: location.hash === "#all-machines" || isBoardHash(location.hash),
      remembered: remembered(),
      forgotten,
    })
  }, [screen, managingMachines, rosterPending, rosterFailed, who, machineList.phase, shown, remembered, forgotten])
  useEffect(() => {
    if (opening?.at !== "console" || shown.phase !== "ready") return
    setFleetScope(opening.fleet)
    choose(shown.machines.find((machine) => machine.id === opening.machine)!, opening.remember)
  }, [opening, shown, choose])
  // The roster's word for the one machine a single-machine page reads, so that
  // page says "offline" where its own line to the relay would say "connected".
  const readingRow = shown.phase === "ready" ? shown.machines.find((machine) => machine.id === reading) : undefined
  const readingOffline = readingRow?.freshness === "stale" ? {
    machine: readingRow.name || readingRow.label || readingRow.id,
    seenAt: machineIdentityFacts(readingRow).seenAt,
  } : null
  // The names the detail's own sentences use, read when one is written rather
  // than captured when the effect below was last built.
  const machineNames = useRef(new Map<string, string>())
  machineNames.current = new Map(quickMachines.map((machine) => [machine.id, machine.name || machine.label || machine.id]))

  const leaveFleet = () => { setFleetScope(false); setFleetTarget(null) }

  const openFleetSession = (target: SessionDestination) => {
    executionRecovery.current.reset()
    setFleetCloseIntent(null)
    setFleetTarget(target)
    history.replaceState(history.state, "", destinationFragment(target))
    sessionAddressChanged()
  }

  /**
   * Put the opened Session away, and take it out of the address with it.
   *
   * A destination that can no longer be read used to stay in the fragment, so
   * reloading the page restored the same unreadable target and the same
   * sentence, with nothing on screen that could change either.
   */
  const [fleetActionIntent, setFleetActionIntent] = useState<{ target: SessionDestination; title: string; kind: "end" | "archive" } | null>(null)
  const [fleetCloseIntent, setFleetCloseIntent] = useState<{ target: SessionDestination; title: string; kind?: "end" | "archive"; recovered?: boolean } | null>(null)
  const closeFleetTarget = useCallback(() => {
    setFleetActionIntent(null)
    setFleetCloseIntent(null)
    setFleetTarget(null)
    setFleetDetailProblem(null)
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
        // A read may follow the current execution. An old mutation never does.
        setFleetActionIntent(null)
        setFleetCloseIntent(null)
        fleetTargetRef.current = next
        setFleetTarget(next)
        setExecutionReadRevision((revision) => revision + 1)
        setFleetReadAgain((revision) => revision + 1)
        setFleetDetailProblem(null)
        history.replaceState(history.state, "", destinationFragment(next))
        sessionAddressChanged()
      })
  }, [liveSessionSource])

  useChannel(READ_EXECUTION_CHANGED, (detail) => {
    const target = fleetTargetRef.current
    if (target && target.machineID === detail.machineID && target.sessionID === detail.sessionID)
      void recoverExecution(target)
  })

  useChannel(CLOSE_EXECUTION_CHANGED, (detail: { id?: string; kind?: "end" | "archive" } | undefined) => {
      const selected = fleetTargetRef.current
      if (!selected || selected.sessionID !== detail?.id || !client.current) return
      const connected = client.current
      void liveSessionSource.readMachine(selected.machineID, new AbortController().signal).then((projection) => {
        if (client.current !== connected || destinationKey(fleetTargetRef.current ?? selected) !== destinationKey(selected)) return
        const next = supersedingDestination(selected, projection) ??
          (destinationAvailable(selected, projection) === "ready" ? selected : null)
        if (!next) { setFleetReadAgain((count) => count + 1); return }
        setFleetTarget(next)
        history.replaceState(history.state, "", destinationFragment(next))
        // The old confirmation is spent. The new one names the verified
        // execution, and only its next explicit press may close it.
        setFleetCloseIntent({ target: next, title: next.sessionID, kind: detail.kind === "archive" ? "archive" : "end", recovered: true })
      }).catch(() => setFleetReadAgain((count) => count + 1))
  })

  // The fleet scope shows "所有機器" in the header rather than one machine's
  // name. Only the opened three-part target changes the original Session
  // reader underneath, and `readerMachine` is what it changed it to, so the
  // header names that machine again the moment the fleet scope is left.
  // The exact s/ subscription is opened by the status source after admission.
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
      if (answer.kind !== "unavailable") {
        fleetDetailRetry.current = { key, failures: 0 }
        return
      }
      // Push addresses can outlive their execution. Follow only a unique,
      // current replacement on the same machine and Session, once per opening.
      if (answer.reason === "changed" && await recoverExecution(target)) return
      if (abort.signal.aborted) return
      const replaced = answer.reason === "changed"
        ? await liveSessionSource.readMachine(target.machineID, abort.signal).catch(() => null)
        : null
      if (abort.signal.aborted) return
      const retryable = answer.code === "command_roster_unreadable"
      if (retryable) {
        fleetDetailRetry.current = { key, failures: fleetDetailRetry.current.key === key ? fleetDetailRetry.current.failures + 1 : 1 }
      }
      setFleetDetailProblem({ key, retryable, ...(retryable
        ? { text: nextWord("cloudAllContentRecovering", { machine }),
          action: { label: nextWord("cloudAllTryAgain"), run: () => setFleetReadAgain((count) => count + 1) } }
        : fleetDetailAnswer(answer.reason, machine,
          replaced ? supersedingDestination(target, replaced) : null,
          { open: openFleetSession, close: closeFleetTarget, again: () => setFleetReadAgain((count) => count + 1) })) })
    }, (error: unknown) => {
      if (!abort.signal.aborted) setFleetDetailProblem({ key, text: L.failureSentence(error, nextWord("cloudAllContentUnknown")) })
    })
    return () => {
      abort.abort()
      liveSessionSource.closeDetail?.(fleetTarget)
    }
  }, [fleetScope, fleetTarget && destinationKey(fleetTarget), clientEpoch, consoleUp, liveSessionSource, pointAt,
    fleetReadAgain, recoverExecution])
  useEffect(() => {
    if (!fleetDetailProblem?.retryable || !fleetScope || !fleetTarget ||
      fleetDetailProblem.key !== destinationKey(fleetTarget)) return
    const failures = fleetDetailRetry.current.failures
    const delay = Math.min(30_000, 3_000 * 2 ** Math.min(failures - 1, 4))
    let timer: number | undefined
    const retry = () => {
      if (document.visibilityState === "visible") setFleetReadAgain((count) => count + 1)
    }
    const visible = () => {
      if (document.visibilityState !== "visible") return
      window.clearTimeout(timer)
      retry()
    }
    timer = window.setTimeout(retry, delay)
    document.addEventListener("visibilitychange", visible)
    return () => { window.clearTimeout(timer); document.removeEventListener("visibilitychange", visible) }
  }, [fleetDetailProblem, fleetScope, fleetTarget && destinationKey(fleetTarget)])
  // A row that has not come is news, not a longer wait. The conversation is
  // read and held by then; what is missing is the Session's own rich row, and
  // only the machine can send it, so the sentence names that machine and the
  // press asks it again.
  useEffect(() => {
    setRowAbsent(null)
    if (!rowPending || !fleetScope || !fleetTarget) return
    const key = destinationKey(fleetTarget)
    const since = Date.now()
    const timer = setTimeout(() => {
      if (openedRowShow(Date.now() - since) === "absent") setRowAbsent(key)
    }, OPENED_ROW_QUIET_MS)
    return () => clearTimeout(timer)
  }, [rowPending, fleetScope, fleetTarget && destinationKey(fleetTarget), fleetReadAgain])
  // Machines on the account this browser cannot read yet. They are listed
  // under the ones it can, each with its Pair press, so pairing another
  // machine does not mean finding the full machine screen first.
  const quickUnpaired = shown.phase === "ready"
    ? shown.machines.filter((machine) => !machine.selectable && machine.pairing !== "paired")
    : []

  // The machines a schedule may be on are the ones this switcher offers, in
  // its words (`cloud/schedule-machines.ts`). Published by value, so the
  // schedule page redraws only when one of them changes.
  const scheduleMachines: ScheduleMachine[] = quickMachines.map((machine) => {
    const identity = machineIdentityFacts(machine)
    return {
      id: machine.id,
      name: machine.name || machine.label || machine.id,
      platform: platformWord(identity.platform),
      seenAt: identity.seenAt,
      online: machine.freshness === "current",
    }
  })
  const scheduleFleetKey = reading ? JSON.stringify([reading, scheduleMachines]) : ""
  useEffect(() => {
    publishScheduleFleet(scheduleFleetKey ? (() => {
      const [current, machines] = JSON.parse(scheduleFleetKey) as [string, ScheduleMachine[]]
      return { current, machines }
    })() : null)
  }, [scheduleFleetKey])

  // Every-machine scope reads through an online machine while there is one
  // (`fleetReaderMachine`). An opened Session names its own machine instead.
  const fleetReader = fleetScope && !fleetTarget ? fleetReaderMachine(reading, scheduleMachines) : reading
  // effect-exception(other): Points the page's reader at the fleet reader machine; a side effect on shared seams.
  useEffect(() => {
    if (!consoleUp || !fleetScope || fleetTarget || !client.current || !fleetReader || fleetReader === reading) return
    pointAt(fleetReader, client.current)
  }, [consoleUp, fleetScope, fleetTarget && destinationKey(fleetTarget), fleetReader, reading, clientEpoch, pointAt])

  const switchMachine = (machine: CloudMachine) => {
    if (dashboardPicker) {
      closeSwitcher()
      setDashboardMachine(machine)
      return
    }
    closeSwitcher()
    setFleetScope(false)
    setFleetTarget(null)
    // The address names a fleet that is being left, or a Session on the machine
    // being left. A session id read against another machine is a session that
    // machine has never had, so the address goes back to the list.
    if (location.hash === "#all-machines" || destinationFromFragment(location.hash) ||
      (machine.id !== reading && namesSession(location.hash))) {
      history.replaceState(history.state, "", location.pathname + location.search + "#page=sessions")
    }
    choose(machine)
  }

  const consumeTool = useCallback(() => {
    sessionStorage.removeItem(PENDING_TOOL)
    setPendingTool(null)
  }, [])

  /**
   * A fleet toolbar press that had to name a machine first.
   *
   * Starting a Session is a question about **where**, so the answer is a
   * destination and not a move: the console stays on every machine, and the
   * sheet reads that machine's Projects and roles (`session/Start.tsx`). The
   * Session that arrives opens in the list it was started from, under its
   * machine's heading.
   *
   * The others — the voice command, a work item, the terminal list — are that
   * machine's own console features, read through the one seam this page has,
   * so they still move the console onto it. Moving is in place now, so the
   * person is not taken through an empty page to get there.
   */
  const runMachineTool = (machineID: string, action: MachineToolbarAction) => {
    const machine = quickMachines.find((candidate) => candidate.id === machineID)
    if (!machine) return
    setPendingTool({ machineID, machineName: machine.name || machine.label || machine.id, action, at: Date.now() })
    if (toolMovesConsole(action)) switchMachine(machine)
  }
  startCloudInstallRef.current = () => {
    const ready = quickMachines.filter((machine) => machine.freshness === "current" &&
      machine.pairing === "paired" && machine.operationAllowed !== false &&
      client.current?.machineDescriptor?.(machine.id)?.machine?.commands?.includes("start"))
    const target = ready.find((machine) => machine.kind === "macos") ?? ready[0]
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

  /**
   * A Session that has just been started, now that its row names an execution.
   *
   * Started from the fleet it opens there, under the machine it was started
   * on, because that is the list the person pressed in; the fleet's own
   * address is written by `openFleetSession`. On a one-machine console it
   * opens at the original address, which is the one that page reads
   * (`App.tsx`, `sessionsInFragment`).
   */
  const openStarted = useCallback((destination: SessionDestination) => {
    if (fleetScopeRef.current) { openFleetSession(destination); return }
    location.hash = destination.machineID === reader.current?.machine
      ? sessionFragment(destination.sessionID) : destinationFragment(destination)
  }, [])

  // The voice copilot opening a Session on this page: the reading machine's
  // current execution of it, opened the way a started Session is.
  useChannel(COPILOT_OPEN, (detail) => {
      // A Session from every machine's list names its machine; otherwise it is the reading one's.
      const machine = detail?.machineID || reader.current?.machine
      if (!detail?.sessionID || !machine) return undefined
      const signal = new AbortController().signal
      const findDestination = async () => {
        if (detail.conversationID) {
          const rows = await liveSessionSource.readMachinePresentations?.(machine, signal)
          return rows?.find(row => row.destination.sessionID === detail.sessionID &&
            row.status?.sessionId === detail.conversationID && row.projection?.freshness === "current")?.destination
        }
        const reading = await liveSessionSource.readMachine(machine, signal)
        return reading.kind === "ready"
          ? reading.rows.find(row => row.destination.sessionID === detail.sessionID && row.freshness === "current")?.destination
          : undefined
      }
      return findDestination().then(destination => {
        if (destination) {
          if (detail.conversationID && !fleetScopeRef.current) location.hash = destinationFragment(destination)
          else openStarted(destination)
        }
        return !!destination
      }, () => false)
  })

  // The voice copilot asking where it may start a Session: the machines this
  // page offers, with whether each is online and which one it reads.
  const copilotMachines = useRef<{ id: string; name: string; online: boolean; current: boolean }[]>([])
  copilotMachines.current = quickMachines.map((machine) => ({
    id: machine.id, name: machine.name || machine.label || machine.id,
    online: machine.freshness === "current", current: machine.id === reading,
  }))
  useChannel(COPILOT_MACHINES, () => copilotMachines.current)

  // The voice copilot asking for every machine's Sessions: on 所有機器 the
  // page's own list, each row with its machine and the display facts the same
  // per-machine read carried. Off that view, no answer, and the copilot reads
  // the reading machine's list as before.
  useChannel(COPILOT_FLEET, () => {
      if (!fleetScopeRef.current) return undefined
      const machines = copilotMachines.current
      const names = new Map(machines.map(m => [m.id, m.name]))
      const now = Date.now()
      const readings = machines.filter(m => m.online).map(({ id }) => {
        const live = statusProjection(client.current, id, now)
        const held = fleetProjections.current.get(id)
        if (held?.reading.kind === "ready" && now - held.reading.observedAt <= STATUS_FRESH_MS &&
          held.reading.observedAt >= (live.observedAt ?? 0)) return held.reading
        return live
      })
      const rows = copilotFleetRows(fleetPresentations.current.values(), names, readings)
      const confirmedEmpty = readings.length === machines.length && readings.every(reading =>
        reading.kind === "ready" && reading.complete && !reading.rows.length &&
        now - reading.observedAt <= STATUS_FRESH_MS)
      return rows.length || confirmedEmpty ? rows : { error: "voice_fleet_directory_unavailable" }
  })

  // The row the header names: the machine the console is reading, under the
  // account's own name for it. While the list is still arriving it is the row
  // this tab chose, which is the same machine until a fleet Session repoints
  // the reader.
  const named = quickMachines.find((machine) => machine.id === reading) ?? chosen
  const sessionBoardsFor = (id: string) => {
    const machine = quickMachines.find(row => row.id === id)
    const c = client.current
    if (!c?.account || machine?.pairing !== "paired" ||
      !c.machineDescriptor?.(id)?.machine?.commands?.includes("session-boards.read")) return undefined
    return cloudSessionBoardSource(id, c.account, machine.operationAllowed === true, () => client.current)
  }
  const boardTargets = fleetScope ? quickMachines.flatMap(machine => {
    const source = sessionBoardsFor(machine.id)
    if (!source) return []
    const candidates = [...fleetPresentations.current.values()].flatMap(row => {
      if (row.destination.machineID !== machine.id || row.projection?.freshness !== "current") return []
      const title = fleetRowTitle(row.projection, row, nextWord("cloudAllUnknown"), confirmedTitles.current.get(destinationKey(row.destination)))
      const actor = sessionBoardActor(row.assistant ?? row.projection.assistant, row.status?.sessionId, title, row.status?.persona, row.icon)
      return actor ? [actor] : []
    })
    return [{ machine: machine.id, source, label: machine.name || machine.label || machine.id, candidates }]
  }) : undefined

  // Which machine this is and whether it answers, in one control: the
  // console's connection light is handed in (`App`'s `aside`) and drawn as the
  // dot before the name, so the phone's one header line keeps its room for the
  // counts. Colour is not the only witness — the state's word is in the title
  // and at the top of the menu, with the retry the light's press used to be.
  // Switching is an in-place header choice; the full machine screen remains
  // one explicit step away for pairing, renaming and forgetting.
  const aside = (light: ConnectionLight) => named && (
    <CloudMachineSwitcher
      named={named}
      light={light}
      fleetScope={fleetScope}
      reading={reading}
      switcherOpen={switcherOpen}
      dashboardPicker={dashboardPicker}
      quickMachines={quickMachines}
      quickUnpaired={quickUnpaired}
      switcherRef={switcherRef}
      switchButtonRef={switchButtonRef}
      carrierOf={carrierOf}
      onToggleSwitcher={() => {
        if (switcherOpen) closeSwitcher()
        else {
          switchOpener.current = switchButtonRef.current
          setDashboardPicker(false)
          setSwitcherOpen(true)
        }
      }}
      onCloseSwitcher={closeSwitcher}
      onOpenAllSessions={openAllSessions}
      onSwitchMachine={switchMachine}
      onOpenPairing={openPairing}
      onManageMachines={leave}
    />
  )
  const readPairAgentStatus = useCallback(async (helper: string, task: string): Promise<PairAgentProgress> => {
    const request = client.current?._machineRequestAs
    if (!request) throw Object.assign(new Error("helper_unavailable"), { code: "cloud_reconnecting" })
    const answer = await request.call(client.current, crypto.randomUUID(), helper, "pair-agent-status",
      { task_id: task }, "read", 30_000) as Record<string, unknown>
    const states = ["starting", "dialog", "working", "done", "failed"] as const
    if (!states.some((state) => state === answer?.state)) throw new Error("unreadable_helper_status")
    return {
      stage: answer.state as PairAgentProgress["stage"],
      summary: typeof answer.summary === "string" ? answer.summary : "",
      failedReason: typeof answer.failed_reason === "string" ? answer.failed_reason : "",
      comparison: readPairAgentComparison(answer.comparison),
    }
  }, [])

  const pairingTarget = pairRequest?.mode === "offer" ? pairRequest.machine : null
  const pairingMachine = pairingTarget && shown.phase === "ready"
    ? shown.machines.find(machine => machine.id === pairingTarget.id) : undefined
  const pairingPlatform = pairingTarget ? registered.get(pairingTarget.id)?.platform : undefined
  // A pairing is drawn over whatever is on screen, the console included, but
  // only once this browser is signed in with a device key: a link opened
  // before signing in waits in this tab's storage for the round trip.
  const displayedPairingID = pairProgress.current?.pairingID
  const pairing =
    pairRequest && SIGNED_IN.has(screen.at)
      ? {
          request: pairRequest,
          state: pairState,
          nameOf: (id: string) => {
            const known = machines?.find((m) => m.id === id)
            if (known) {
              const named = withAccountNames([known], names, present)[0]
              return named.name || named.label || id
            }
            // A browser that held no key had no list to find it in; the
            // account still knows what the machine is called.
            const account = names.get(id)
            return account ? present(id, account.name, account.platform).label : id
          },
          onBegin: () => {
            if (pairRequest.mode === "offer") pairOffer(pairRequest.machine)
            else pairInvitation()
          },
          onStop: () => run.current?.stop(),
          onAgain: () => pairOffer(pairRequest.mode === "offer" ? pairRequest.machine : null),
          onClose: closePairing,
          onHide: hidePairing,
          onStatus: setPairStatus,
          restoredHelper,
          restoredExpiry: pairProgress.current?.expiresAt,
          onFollow: (helper: PairHelperFollow) => {
            const progress = pairProgress.current
            if (progress && progress.pairingID === displayedPairingID) keepPairProgress({ ...progress, helper })
          },
          visible: !pairHidden,
          // Pairing already reconnected the line and bootstrapped the row from
          // the authenticated handover. Closing reveals that updated list;
          // comparison remains until the person or the trusted helper verifies it.
          onPaired: () => {
            const id = pairState.phase === "paired" ? pairState.machineID : ""
            closePairing()
            if (id) toast(nextWord("cloudPairDoneToast", { machine: names.get(id)?.name || id }))
          },
          helpers: quickMachines.filter((machine) =>
            machine.id !== (pairRequest.mode === "offer" ? pairRequest.machine?.id : "") &&
            client.current?.machineDescriptor?.(machine.id)?.machine?.commands?.includes("pair-agent-start") &&
            client.current?.machineDescriptor?.(machine.id)?.machine?.commands?.includes("pair-agent-status"),
          ).map((machine) => ({
            id: machine.id,
            name: machine.name || machine.label || machine.id,
            readsQuota: client.current?.machineDescriptor?.(machine.id)?.machine?.commands?.includes("provider-quotas"),
          })),
          readHelperQuota: readPairHelperQuota,
          wakeOrigin: transport.kind === "cloud" && !(session.current as { invited?: unknown } | null)?.invited &&
            (pairingTarget?.instaBox || pairingMachine?.kind === "linux" ||
              pairingMachine?.kind === "linux_aws" || pairingPlatform === "linux")
            ? transport.config.apiOrigin : undefined,
          targetOnline: pairingMachine?.freshness === "current",
          onAgentStart: async (helper: string, offer: string, target: { id: string; name: string }, assistant: "claude" | "codex", requestID: string): Promise<PairAgentReply> => {
            const request = client.current?._machineRequestAs
            if (!request) return { ok: false, error: "helper_unavailable" }
            try {
              const answer = await request.call(client.current, requestID, helper, "pair-agent-start",
                { offer, machine_id: target.id, machine_name: target.name, assistant }, "action", 130_000) as Record<string, unknown>
              if (answer?.mode === "agent" && typeof answer.task_id === "string" && answer.task_id) {
                // The helper owns the new AI Session. Keep its Console mounted
                // behind the pairing card so the person can see its activity.
                const helperMachine = quickMachines.find((machine) => machine.id === helper)
                if (helperMachine && !pairHiddenRef.current) choose(helperMachine, false)
                return { ok: true, mode: "agent", taskID: answer.task_id, trust: typeof answer.trust === "string" ? answer.trust : "" }
              }
              return { ok: false, error: "unreadable_helper_answer" }
            } catch (error) {
              return { ok: false, error: typeof (error as { code?: unknown })?.code === "string"
                ? (error as { code: string }).code : error instanceof Error ? error.message : String(error) }
            }
          },
          onAgentStatus: readPairAgentStatus,
          device: pairDevice(),
          onScan: readInvitation,
          viewerID: session.current?.deviceID ?? "",
          // A comparison failure must never revoke the account's whole machine.
          // Keep the machine-side viewer-revocation instruction in the panel.
          onMismatch: () => {},
        }
      : null
  // Once drawn, the console stays: the copied modules bind to the document
  // once, so a refusal after that (a revoked device, a line that gave up) is
  // drawn over it, as the door is over a local console (`door/Door.tsx`).
  const pairingProgress = pairHidden && pairing ? <PairingProgressButton status={pairStatus} onShow={showPairing} /> : null
  const fleetTargetRow = useMemo(() => {
    if (!fleetScope || !fleetTarget) return null
    const presentation = fleetPresentations.current.get(destinationKey(fleetTarget))
    const status = presentation?.status
    if (!presentation || !status || typeof status.work_state !== "string" ||
      typeof status.state !== "string" || presentation.projection?.freshness !== "current" ||
      presentation.projection.state !== status.state) return null
    // The pinned list deliberately omits closeability and terminal internals.
    // The fallback opens content only; an unknown closeability cannot authorize
    // an end action while the rich stream is catching up. The waiting card
    // reads the same provenance to say a missing menu has not arrived yet,
    // rather than that the machine could not read it (`session/Waiting.tsx`).
    const closeability: SessionRow["closeability"] = {
      activity_generation: 0, attestation_id: null, mover: null,
      obligation_generation: 0, observed_at: 0, provenance: [], reasons: [],
      session_generation: 0, source: { freshness: "unknown", max_age_seconds: 0,
        observed_at: 0, provenance: "pinned_list" }, state: "unknown", version: "",
    }
    return { ...status, id: fleetTarget.sessionID, session: fleetTarget.sessionID,
      machine: fleetTarget.machineID, execution_generation: fleetTarget.executionGeneration,
      label: confirmedTitles.current.get(destinationKey(fleetTarget)) ?? presentation.title,
      cwd: presentation.cwd, icon: presentation.icon,
      backend: presentation.projection.backend, assistant: presentation.projection.assistant,
      isClaude: presentation.projection.assistant === "claude",
      evidence: "none", closeability } as SessionRow
  }, [fleetScope, fleetTarget && destinationKey(fleetTarget), fleetPresentationRevision, titleRevision])
  const fleetTargetIdentity = useMemo(() => {
    if (!fleetScope || !fleetTarget) return null
    const reading = fleetProjections.current.get(fleetTarget.machineID)?.reading
    return reading?.kind === "ready"
      ? reading.rows.find((row) => destinationKey(row.destination) === destinationKey(fleetTarget) &&
        row.freshness === "current") ?? null : null
  }, [fleetScope, fleetTarget && destinationKey(fleetTarget), fleetProjectionRevision])
  const pluginOwner = JSON.stringify([who?.account, who?.device, clientEpoch])
  const pluginKeys = new Set(quickMachines.filter(m => m.pairing === "paired" && m.selectable && m.operationAllowed === true)
    .map(m => JSON.stringify([pluginOwner, m.id, m.pairing, m.operationAllowed])))
  const pluginKeysRef = useRef(pluginKeys); pluginKeysRef.current = pluginKeys
  const pluginFocusRef = useRef({ fleetScope, fleetTarget, reading }); pluginFocusRef.current = { fleetScope, fleetTarget, reading }
  const viewSources = cloudPluginSources({ owner: pluginOwner, machines: quickMachines, source: liveSessionSource,
    current: key => pluginKeysRef.current.has(key), focused: () => {
      const focus = pluginFocusRef.current
      if (focus.fleetScope) return focus.fleetTarget
      const projection = focus.reading ? fleetProjections.current.get(focus.reading)?.reading : null
      const candidates = sessionsInFragment(location.hash)
      return projection?.kind === "ready" && candidates
        ? projection.rows.find(row => row.freshness === "current" && candidates.includes(row.destination.sessionID))?.destination ?? null : null
    }, open: openFleetSession })
  return (
    <>
      <IdentityHandoverDialog relay={screen.at === "pairing" ? "pairing_required" : "connected"} />
      {problem && problemHeldMs >= READ_PROBLEM_SHOW_AFTER_MS && (screen.at === "console" || screen.at === "machines") && (() => {
        const row = machinesRef.current?.find((machine) => machine.id === problem.machine)
        const name = row?.label ?? problem.machine
        const pair = readProblemOffersPairing(problem.code)
        // The fleet already explains a machine's disconnection next to its recovery action.
        if (fleetScope && readProblemIsTransient(problem.code) && quickMachines.some((machine) =>
          machine.id === problem.machine && fleetMachineOffline(machine.freshness,
            fleetProjections.current.get(machine.id)?.reading))) return null
        return <CloudReadProblem key={problem.machine + ":" + problem.code}
          message={nextWord(pair ? "cloudReadNeedsPairing" : "cloudReadUnknownFailure", { machine: name })}
          code={problem.code} trace={problem.trace} retryLabel={nextWord("cloudRetry")}
          fleetWakeAvailable={screen.at === "console" && fleetScope &&
            fleetTarget?.machineID !== problem.machine && fleetWakeMachines.has(problem.machine)}
          dismissLabel={nextWord("updateBannerDismiss")}
          pair={pair ? { label: nextWord("cloudReadPairAgain"), run: () => openPairing({ id: problem.machine, name }) } : undefined}
          onRetry={() => { line.current?.retry(); listMachines() }} />
      })()}
      {words && who && transport.kind === "cloud" ? <SurveyCoordinator key={who.account}
        account={{ id: who.account, apiOrigin: transport.config.apiOrigin }}
        eligible={!pairing && !asking && !naming && (screen.at === "machines" || screen.at === "console")}
        productVersion={transport.config.build || "unknown"} /> : null}
      {chosen && who && transport.kind === "cloud" && screen.at === "console" && (
        <CloudAccountContext.Provider value={{ apiOrigin: transport.config.apiOrigin, deviceID: who.device }}>
          <App consoleScope={consoleScopeKey(who.account, fleetScope, reading, chosen.id)} cloudOperationsAccess={operationsAccess} cloudOperationsAttention={operationsAttention} refusalStatsMachines={refusalStatsMachines} key={fleetScope ? "fleet" : reading ?? chosen.id} aside={aside} hideSessionCounts={fleetScope}
            cloudPairingProgress={pairingProgress}
            projectAssistants={assistantRegistry} viewPluginSources={viewSources}
            onOpenAssistantWork={openAssistantWork} assistantWorkIntent={assistantWorkIntent} onAssistantWorkOpened={assistantWorkOpened}
            onChooseDashboardMachine={() => {
              if (!fleetScope) { setDashboardMachine(chosen); return }
              switchOpener.current = document.getElementById("machine-dashboard-open")
              setDashboardPicker(true)
              setSwitcherOpen(true)
            }}
            dashboardRequested={!!dashboardMachine}
            dashboardSource={dashboardMachine && readDashboardUsage ? {
              name: dashboardMachine.name || dashboardMachine.label || dashboardMachine.id,
              readUsage: readDashboardUsage,
              machineID: dashboardMachine.id,
              ownerScope: `${who.account}|${who.device}|${dashboardMachine.id}`,
              apiFetch: dashboardRead!,
              sessions: [...fleetPresentations.current.values()].filter((row) =>
                row.destination.machineID === dashboardMachine.id && row.projection?.freshness === "current")
                .map((row) => ({ ...row.status, id: row.destination.sessionID, label: row.title,
                  machine_scope: row.projection?.machineScope, coordinator_bound: row.projection?.coordinatorBound }) as SessionRow),
              onClawdfather: (id) => {
                const machine = dashboardMachine
                const projection = fleetProjections.current.get(machine.id)?.reading
                const steward = id && projection?.kind === "ready" ? projection.rows.find((row) =>
                  row.destination.sessionID === id && row.freshness === "current") : null
                if (steward) { openFleetSession(steward.destination); return }
                // Opening Clawdfather is an explicit navigation action, unlike inspecting usage.
                flushSync(() => { setDashboardMachine(null); switchMachine(machine) })
                Start.openMachine()
              },
            } : undefined}
            onDashboardClosed={dashboardClosed}
            confirmedTitle={fleetTarget ? confirmedTitles.current.get(destinationKey(fleetTarget)) : undefined}
            onTitleSaved={(id, title) => {
              const target = fleetTargetRef.current
              if (target?.sessionID === id && typeof title === "string")
                confirmedTitles.current.set(destinationKey(target), title)
              refreshTitles((revision) => revision + 1)
              refreshFleetPresentation((revision) => revision + 1)
            }}
            cloudStartedRow={!fleetScope && confirmedStart?.machineID === reading ? confirmedStart.row : null}
            cloudMachineOffline={fleetScope ? null : readingOffline}
            onCloudStartedObserved={startedObserved}
            cloudPeerAccess={(active) => <PeerAccessPage active={active}
              machines={(shown.phase === "ready" ? shown.machines : []).map((machine) => ({
              id: machine.id, name: machine.name || machine.label || machine.id,
              platform: platformWord(machineIdentityFacts(machine).platform), freshness: machine.freshness,
              paired: machine.pairing === "paired",
            }))} source={liveSessionSource} current={currentActionClient} />}
            focusCloudSessions={fleetScope}
            onLeaveCloudSessions={leaveFleet}
            fleetTarget={fleetScope ? fleetTarget : null}
            executionReadRevision={executionReadRevision}
            fleetTargetRow={fleetTargetRow}
            fleetTargetIdentity={fleetTargetIdentity?.freshness === "current" ? fleetTargetIdentity : null}
            fleetDetailProblem={fleetScope && fleetTarget
              ? fleetDetailProblem?.key === destinationKey(fleetTarget)
                ? { text: fleetDetailProblem.text, action: fleetDetailProblem.action }
                : rowAbsent === destinationKey(fleetTarget)
                  ? fleetDetailAnswer("no_row",
                    machineNames.current.get(fleetTarget.machineID) ?? fleetTarget.machineID, null,
                    { open: openFleetSession, close: closeFleetTarget, again: () => setFleetReadAgain((count) => count + 1) })
                  : null
              : null}
            onFleetDetailPending={noteRowPending}
            quotaMachineName={readingRow?.name || readingRow?.label}
            fleetReaderMachine={readerMachine}
            sessionBoardSource={fleetScope ? undefined : sessionBoardsFor(readerMachine ?? chosen.id)}
            sessionBoardTargets={boardTargets}
            onFleetClose={closeFleetTarget}
            onOpenFleetSession={openFleetSession}
            fleetActionIntent={fleetActionIntent}
            onFleetActionIntentHandled={() => setFleetActionIntent(null)}
            fleetCloseIntent={fleetCloseIntent}
            onFleetCloseIntentHandled={() => setFleetCloseIntent(null)}
            fleetList={fleetScope ? (filter, onFilter) => <><div className="cloud-fleet-update-notices">
              {quickMachines.map((machine) => <FleetUpdateNotice key={machine.id} client={client.current}
                machine={machine} onChoose={switchMachine} />)}
            </div><FleetSessionList
            machines={quickMachines.map((machine) => ({
              id: machine.id, name: machine.name || machine.label || machine.id,
              platform: platformWord(machineIdentityFacts(machine).platform), freshness: machine.freshness,
              seenAt: machineIdentityFacts(machine).seenAt,
              instaBoxWakeOrigin: !(session.current as { invited?: unknown } | null)?.invited &&
                (machine.kind === "linux" || machine.kind === "linux_aws") ? transport.config.apiOrigin : undefined,
            }))}
            source={liveSessionSource}
            sessionBoardTargets={boardTargets}
            titleRevision={titleRevision}
            confirmedTitles={confirmedTitles.current}
            target={fleetTarget}
            filter={filter} onFilter={onFilter}
            onOpen={openFleetSession}
            carrierOf={carrierOf}
            onConnection={setConnectionMachineID}
            onPresentations={noteFleetPresentations}
            onProjection={noteFleetProjection}
            onWakeAvailability={noteFleetWakeAvailability}
            onCloseRequest={(target, title) => { openFleetSession(target); setFleetCloseIntent({ target, title }) }}
            onArchiveRequest={(target, title) => { openFleetSession(target); setFleetCloseIntent({ target, title, kind: "archive" }) }}
            onMachineAction={runMachineTool}
          /></> : undefined} />
          {connectionMachineID && machineManager() && (() => {
            const machine = quickMachines.find((row) => row.id === connectionMachineID)
            return machine ? createPortal(<MachineSheet key={machine.id} machine={{ ...machine }}
              manager={machineManager()!} onClose={() => setConnectionMachineID(null)}
              onStart={() => { setConnectionMachineID(null); runMachineTool(machine.id, "start") }}
              onForgotten={() => setConnectionMachineID(null)} />, document.body) : null
          })()}
          <CloudSessionSheets machineID={reading ?? chosen.id}
            machines={quickMachines.map((machine) => machine.id)}
            source={liveSessionSource}
            pending={pendingTool} onConsumed={consumeTool} onOpened={openStarted}
            onStartConfirmed={(answer, place) => {
              if (fleetScopeRef.current) return
              const row = startedRow(answer, place)
              // The projection may already be cached. Commit the provisional row
              // before its address can be read against the previous complete list.
              if (row) flushSync(() => setConfirmedStart({ machineID: place?.machine ?? reading ?? chosen.id, row }))
            }} />
        </CloudAccountContext.Provider>
      )}
      {words && screen.at !== "console" ? <a className="help-entry" href="/help/questions">{supportWord("mine")}</a> : null}
      {words && (!pairing || pairHidden) && screen.at !== "console" && (
        <GateCard
          screen={screen.at === "machines" && !managingMachines &&
            (rosterPending || machineList.phase === "loading" || opening?.at === "console") ? { at: "checking" }
            : screen.at === "machines" && rosterFailed ? { at: "roster_failed" }
              : screen}
          who={who}
          machineList={shown}
          updateClient={client.current}
          onRetryMachineList={retryMachineList}
          onSignIn={signInForMachineList}
          problem={problem}
          onChoose={choose}
          onRetry={screen.at === "machines" && rosterFailed && transport.kind === "cloud"
            ? () => readAccountRoster(transport.config.apiOrigin) : start}
          recovery={screen.at === "device_limit" ? session.current : null}
          asking={asking}
          forgetting={forgetting}
          forgotten={forgotten}
          told={told}
          reading={reading}
          onAsk={askForget}
          onForget={forget}
          onLeave={leave}
          onCloseMachinePicker={closeMachinePicker}
          naming={naming}
          renaming={renaming}
          renamed={renamed}
          onName={setNaming}
          onRename={rename}
          pairingProgress={pairingProgress}
          onPair={openPairing}
        />
      )}
      {words && pairing && (
        <PairingOverlay pairing={pairing} overConsole={screen.at === "console"} />
      )}
    </>
  )
}

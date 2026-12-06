/*
 * View builders, relay seam factories, and focused presentation components
 * extracted from CloudGate.tsx. Contains no async React effects.
 */
import { createPortal, flushSync } from "react-dom"
import type { SessionRow } from "@clawdline/contract"
import type { DashboardSource } from "../machine/MachineDashboard.js"
import { nextWord } from "../next-strings.js"
import { MachineSheet } from "../pages/devices/AccountMachines.js"
import { Start } from "../session/Start.js"
import { cloudSessionBoardSource, sessionBoardActor, type SessionBoardTarget } from "../session/SessionBoards.js"
import { publish } from "../bus/bus.ts"
import { READ_EXECUTION_CHANGED } from "../bus/channels.ts"
import {
  destinationKey,
  fleetRowTitle,
  type MachineListPresentation,
  type SessionDestination,
  type SessionProjectionSource,
} from "./all-machine-sessions.js"
import { selectConsoleMachine } from "./board-machine-switch.js"
import { CARRY_TABLE } from "./carry.js"
import type { CarrierReading } from "./carrier-state.js"
import { catalog, platformWord, present, type Declared, type Screen } from "./cloud-gate-helpers.js"
import type { ScheduleMachine } from "./schedule-machines.js"
import type { CloudGateFleetBuffer, FleetCopilotMachine, FleetPresentationEntry } from "./cloud-gate-state.ts"
import { shouldSuppressTransientReadProblem } from "./cloud-gate-state.ts"
import { CloudReadProblem } from "./CloudReadProblem.js"
import { cloudPluginSources } from "../view-plugins/sources.js"
import { sessionsInFragment } from "../session/address.js"
import { PeerAccessPage } from "./PeerAccessPage.js"
import { destinationAvailable, destinationFragment } from "./all-machine-sessions.js"
import { ProjectAssistantRegistry, capturedAssistantRelayFetch, cloudAssistantGrants } from "./project-assistants.js"
import { machineApp, machineDescribed } from "./relay-reader.js"
import type { CloudClientHandle, CloudConfig, CloudMachine, CloudUpdate, RecoverableCloudSession } from "./copied.js"
import { FleetSessionList, type MachineToolbarAction } from "./FleetSessionList.js"
import { FleetUpdateNotice } from "./FleetUpdateNotice.js"
import type { ForgetOutcome } from "./forget.js"
import { forgetHandovers, handover, heldMasterKeyFor } from "./health-owner/handover.js"
import type { ViewerHealthLifecycle } from "../health-viewer/lifecycle.js"
import { machinesByCapability, reportsMachinePresence } from "./machine-access.js"
import { machineManager } from "./machine-manager.js"
import type { PairTarget } from "./PairPanel.js"
import { forgetPersonas } from "../personas.js"
import { clearPersonaDisplayCache } from "./persona-cache.js"
import type { ProjectAssistantRegistry as _ProjectAssistantRegistry } from "./project-assistants.js"
import { syncSeamFor, type SyncClient } from "./project-sync.js"
import { RelayReader, presentsEvery } from "./relay-reader.js"
import { RelayWriter, writeRoute } from "./relay-writer.js"
import type { RenameOutcome } from "./rename.js"
import type { CloudRuntimeController } from "./runtime-controller.ts"
import { machineAccessProblem, machineListAnswer, readProblemOffersPairing, type AccessProblem } from "./state.js"
import { statusProjection } from "./status-projection.js"
import { devicesPageRows, machineIdentityFacts, withAccountNames, withAccountRegistrations, type AccountName } from "./unpaired-rows.js"
import { isRevokingAccessCode, type CloudGateAction } from "./cloud-gate-state.ts"

export interface RelayReaderFactoryDeps {
  machineID: string
  transport: Declared
  fleetBuffer: CloudGateFleetBuffer
  getClient: () => CloudClientHandle | null
  getFleetTarget: () => SessionDestination | null
  liveSessionSource: SessionProjectionSource
  admitFleetMutation: (target: SessionDestination) => Promise<void>
}

export function createCloudRelayReader(deps: RelayReaderFactoryDeps): RelayReader {
  const config = deps.transport.kind === "cloud" ? deps.transport.config : null
  const next = new RelayReader(deps.machineID, {
    strings: () => (config ? catalog(config) : Promise.resolve({})),
    carry: CARRY_TABLE,
    classicStatus: true,
    onClosed: (destination) => deps.liveSessionSource.confirmedClosed?.(destination),
    onExecutionChanged: (machineID, sessionID) => {
      publish(READ_EXECUTION_CHANGED, { machineID, sessionID })
    },
    fleetTarget: deps.getFleetTarget,
    fleetPresentation: (target) => deps.fleetBuffer.heldPresentation(target),
    fleetPresentations: (machineID) => deps.fleetBuffer.freshPresentations(machineID),
    machineProjection: (machineID, fresh = false) => {
      if (!fresh) {
        const cached = deps.fleetBuffer.resolveCachedProjection(
          machineID,
          () => statusProjection(deps.getClient(), machineID),
        )
        if (cached) return Promise.resolve(cached)
      }
      return deps.liveSessionSource.readMachine(machineID, new AbortController().signal, fresh)
    },
    listPresentations: async (machineID, expectedCount, expected) => {
      // Reuse the fleet's already verified rows, even if a newer presentation
      // pass has only delivered its first title. Ask the machine for missing
      // display rows by identity rather than count.
      const held = deps.fleetBuffer.freshPresentations(machineID)
      if (held.length && (expectedCount === null || held.length >= expectedCount) && presentsEvery(held, expected)) {
        return held as MachineListPresentation[]
      }
      const fresh = await deps.liveSessionSource.readMachinePresentations?.(
        machineID,
        new AbortController().signal,
      ) ?? null
      if (!fresh) return held.length ? (held as MachineListPresentation[]) : null
      const byExecution = new Map(held.map((row) => [destinationKey(row.destination), row as MachineListPresentation]))
      for (const row of fresh) byExecution.set(destinationKey(row.destination), row)
      return [...byExecution.values()]
    },
    resolveSession: async (machineID, sessionID) => {
      const reading = await deps.liveSessionSource.readMachine(machineID, new AbortController().signal)
      return reading.kind === "ready"
        ? reading.rows.find((row) => row.destination.sessionID === sessionID && row.freshness === "current")?.destination ?? null
        : null
    },
    admitFleetMutation: deps.admitFleetMutation,
  })
  const writer = new RelayWriter(next.writeHost)
  next.carryWrites({
    route: writeRoute,
    answer: (route, method, url, init) => writer.answer(route, method, url, init),
  })
  return next
}

export interface TransportSeamDeps {
  config: CloudConfig
  runtime: CloudRuntimeController
  getClient: () => CloudClientHandle | null
  getSession: () => RecoverableCloudSession | null
  getHeaderMachine: () => string | null
  getMachines: () => readonly CloudMachine[] | null
  getNames: () => ReadonlyMap<string, AccountName>
  claimedPairings: ReadonlySet<string>
  carrierOf: (machine: string) => CarrierReading | null
  rename: (machine: CloudMachine, name: string) => Promise<RenameOutcome | null>
  forget: (machine: CloudMachine) => Promise<ForgetOutcome | null>
  openPairing: (target: PairTarget | null) => void
  startCloudInstall: () => boolean
  onMachineListAnswer: (answer: ReturnType<typeof machineListAnswer>) => void
}

export function installCloudTransportSeams(deps: TransportSeamDeps): () => void {
  const busy = { kind: "unreadable", status: null, code: "busy" } as const
  type Held = {
    account?: string | null
    deviceID?: string | null
    devicePrivateKey?: CryptoKey | null
    tokenIdentity?: { identityEpoch: number; deviceKeyEpoch: number } | null
  }
  const held = () => deps.getSession() as unknown as Held | null
  deps.runtime.installTransportSeams({
    manager: {
      apiOrigin: deps.config.apiOrigin,
      deviceID: () => deps.getClient()?.deviceID ?? null,
      carrier: (machine) => deps.carrierOf(machine),
      tryDirect: async (machine) => {
        const current = deps.getClient()
        if (!current?.tryDirect) return { kind: "unsupported" }
        return current.tryDirect(machine)
      },
      sameNetworkAvailable: (machine) => deps.getClient()?.sameNetworkAvailable?.(machine) === true,
      enableSameNetwork: async (machine) => {
        const current = deps.getClient()
        if (!current?.enableSameNetwork) throw new Error("unsupported")
        await current.enableSameNetwork(machine)
      },
      rename: async (machine, name) => (await deps.rename(machine, name)) ?? busy,
      forget: async (machine) => (await deps.forget(machine)) ?? busy,
      serves: (machine, word) => deps.getClient()?.machineDescriptor?.(machine)?.machine?.commands?.includes(word) === true,
      ask: async (machine, word, body, kind) => {
        const current = deps.getClient()
        const request = current?._machineRequestAs
        if (!request) throw Object.assign(new Error("machine_unavailable"), { code: "machine_unavailable" })
        return await request.call(current, crypto.randomUUID(), machine, word, body, kind, 30_000) as Record<string, unknown>
      },
      invited: () => Boolean((deps.getSession() as { invited?: unknown } | null)?.invited),
      headerMachine: deps.getHeaderMachine,
      selectMachine: selectConsoleMachine,
      pair: (id, approvedName, instaBox) => {
        if (id === null) { deps.openPairing(null); return }
        const known = deps.getMachines()?.find((m) => m.id === id)
        const named = known ? withAccountNames([known], deps.getNames(), present)[0] : null
        deps.openPairing({ id, name: approvedName || named?.name || named?.label || id, instaBox })
      },
      startCloudInstall: deps.startCloudInstall,
    },
    diagnosticsSource: {
      apiOrigin: deps.config.apiOrigin,
      accountID: () => held()?.account ?? null,
      deviceID: () => held()?.deviceID ?? null,
      proofIdentity: () => ({
        signingKey: held()?.devicePrivateKey ?? null,
        deviceKeyEpoch: held()?.tokenIdentity?.deviceKeyEpoch ?? null,
        identityEpoch: held()?.tokenIdentity?.identityEpoch ?? null,
      }),
      heldMasterKey: (machine) => heldMasterKeyFor(held()?.account ?? null, machine),
    },
    schedulePresence: async () => {
      const current = deps.getClient()
      const generation = deps.runtime.currentConnectionGeneration()
      if (!current) throw new Error("no Cloud client")
      const answer = await machinesByCapability(current, deps.claimedPairings)
      if (deps.getClient() !== current || !deps.runtime.isCurrentConnection(generation)) {
        throw new Error("Cloud connection changed")
      }
      deps.onMachineListAnswer(machineListAnswer(answer))
      return answer.machines.map((machine) => ({
        id: machine.id,
        online: machine.freshness === "current",
        seenAt: machineIdentityFacts(machine).seenAt,
      }))
    },
  })
  return () => deps.runtime.clearTransportSeams("source_removed")
}

export function cloudSessionBoardSourceFor(
  machineID: string,
  quickMachines: readonly CloudMachine[],
  getClient: () => CloudClientHandle | null,
) {
  const machine = quickMachines.find((row) => row.id === machineID)
  const c = getClient()
  if (
    !c?.account ||
    machine?.pairing !== "paired" ||
    !c.machineDescriptor?.(machineID)?.machine?.commands?.includes("session-boards.read")
  ) {
    return undefined
  }
  return cloudSessionBoardSource(machineID, c.account, machine.operationAllowed === true, getClient)
}

export function buildCloudBoardTargets(
  fleetScope: boolean,
  quickMachines: readonly CloudMachine[],
  fleetBuffer: CloudGateFleetBuffer,
  getClient: () => CloudClientHandle | null,
): SessionBoardTarget[] | undefined {
  if (!fleetScope) return undefined
  return quickMachines.flatMap((machine) => {
    const source = cloudSessionBoardSourceFor(machine.id, quickMachines, getClient)
    if (!source) return []
    const candidates = [...fleetBuffer.presentations.values()].flatMap((row) => {
      if (row.destination.machineID !== machine.id || row.projection?.freshness !== "current") return []
      const title = fleetRowTitle(
        row.projection,
        row,
        nextWord("cloudAllUnknown"),
        fleetBuffer.confirmedTitles.get(destinationKey(row.destination)),
      )
      const actor = sessionBoardActor(
        row.assistant ?? row.projection.assistant,
        row.status?.sessionId,
        title,
        row.status?.persona,
        row.icon,
      )
      return actor ? [actor] : []
    })
    return [{ machine: machine.id, source, label: machine.name || machine.label || machine.id, candidates }]
  })
}

export function buildCloudDashboardSource(params: {
  dashboardMachine: CloudMachine | null
  readDashboardUsage: (() => Promise<unknown>) | undefined
  dashboardRead: typeof fetch | undefined
  who: { account: string; device: string }
  fleetBuffer: CloudGateFleetBuffer
  openFleetSession: (target: SessionDestination) => void
  clearDashboardMachine: () => void
  switchMachine: (machine: CloudMachine) => void
}): DashboardSource | undefined {
  const { dashboardMachine, readDashboardUsage, dashboardRead } = params
  if (!dashboardMachine || !readDashboardUsage || !dashboardRead) return undefined
  return {
    name: dashboardMachine.name || dashboardMachine.label || dashboardMachine.id,
    readUsage: readDashboardUsage as DashboardSource["readUsage"],
    machineID: dashboardMachine.id,
    ownerScope: `${params.who.account}|${params.who.device}|${dashboardMachine.id}`,
    apiFetch: dashboardRead,
    sessions: params.fleetBuffer.dashboardSessions(dashboardMachine.id) as SessionRow[],
    onClawdfather: (id) => {
      const projection = params.fleetBuffer.heldProjection(dashboardMachine.id)?.reading
      const steward = id && projection?.kind === "ready"
        ? projection.rows.find((row) => row.destination.sessionID === id && row.freshness === "current")
        : null
      if (steward) { params.openFleetSession(steward.destination); return }
      // Opening Clawdfather is an explicit navigation action, unlike inspecting usage.
      flushSync(() => { params.clearDashboardMachine(); params.switchMachine(dashboardMachine) })
      Start.openMachine()
    },
  }
}

export function CloudReadProblemBanner(props: {
  problem: AccessProblem | null
  problemHeldMs: number
  showAfterMs: number
  screen: Screen
  fleetScope: boolean
  fleetTarget: SessionDestination | null
  machines: readonly CloudMachine[] | null
  quickMachines: readonly CloudMachine[]
  fleetBuffer: CloudGateFleetBuffer
  wakeMachines: ReadonlySet<string>
  onOpenPairing: (target: PairTarget) => void
  onRetry: () => void
}) {
  const { problem, problemHeldMs, showAfterMs, screen } = props
  if (!problem || problemHeldMs < showAfterMs || (screen.at !== "console" && screen.at !== "machines")) {
    return null
  }
  const row = props.machines?.find((machine) => machine.id === problem.machine)
  const name = row?.label ?? problem.machine
  const pair = readProblemOffersPairing(problem.code)
  // The fleet already explains a machine's disconnection next to its recovery action.
  if (
    shouldSuppressTransientReadProblem(
      props.fleetScope,
      problem,
      props.quickMachines,
      (id) => props.fleetBuffer.heldProjection(id)?.reading,
    )
  ) {
    return null
  }
  return (
    <CloudReadProblem
      key={problem.machine + ":" + problem.code}
      message={nextWord(pair ? "cloudReadNeedsPairing" : "cloudReadUnknownFailure", { machine: name })}
      code={problem.code}
      trace={problem.trace}
      retryLabel={nextWord("cloudRetry")}
      fleetWakeAvailable={
        screen.at === "console" &&
        props.fleetScope &&
        props.fleetTarget?.machineID !== problem.machine &&
        props.wakeMachines.has(problem.machine)
      }
      dismissLabel={nextWord("updateBannerDismiss")}
      pair={pair ? { label: nextWord("cloudReadPairAgain"), run: () => props.onOpenPairing({ id: problem.machine, name }) } : undefined}
      onRetry={props.onRetry}
    />
  )
}

export function CloudFleetListView(props: {
  quickMachines: readonly CloudMachine[]
  client: CloudClientHandle | null
  session: RecoverableCloudSession | null
  apiOrigin: string
  source: SessionProjectionSource
  boardTargets: SessionBoardTarget[] | undefined
  titleRevision: number
  confirmedTitles: ReadonlyMap<string, string>
  target: SessionDestination | null
  filter: string
  onFilter: (value: string) => void
  onOpen: (target: SessionDestination) => void
  carrierOf: (machine: string) => CarrierReading | null
  onConnection: (machineID: string) => void
  onPresentations: (machineID: string, rows: readonly FleetPresentationEntry[]) => void
  onProjection: (machineID: string, reading: import("./all-machine-sessions.js").MachineSessionProjection) => void
  onWakeAvailability: (machineID: string, ready: boolean) => void
  onSwitchMachine: (machine: CloudMachine) => void
  onCloseRequest: (target: SessionDestination, title: string) => void
  onArchiveRequest: (target: SessionDestination, title: string) => void
  onMachineAction: (machineID: string, action: MachineToolbarAction) => void
}) {
  const invited = Boolean((props.session as { invited?: unknown } | null)?.invited)
  return (
    <>
      <div className="cloud-fleet-update-notices">
        {props.quickMachines.map((machine) => (
          <FleetUpdateNotice key={machine.id} client={props.client} machine={machine} onChoose={props.onSwitchMachine} />
        ))}
      </div>
      <FleetSessionList
        machines={props.quickMachines.map((machine) => ({
          id: machine.id,
          name: machine.name || machine.label || machine.id,
          platform: platformWord(machineIdentityFacts(machine).platform),
          freshness: machine.freshness,
          seenAt: machineIdentityFacts(machine).seenAt,
          instaBoxWakeOrigin: !invited && (machine.kind === "linux" || machine.kind === "linux_aws") ? props.apiOrigin : undefined,
        }))}
        source={props.source}
        sessionBoardTargets={props.boardTargets}
        titleRevision={props.titleRevision}
        confirmedTitles={props.confirmedTitles}
        target={props.target}
        filter={props.filter}
        onFilter={props.onFilter}
        onOpen={props.onOpen}
        carrierOf={props.carrierOf}
        onConnection={props.onConnection}
        onPresentations={props.onPresentations}
        onProjection={props.onProjection}
        onWakeAvailability={props.onWakeAvailability}
        onCloseRequest={props.onCloseRequest}
        onArchiveRequest={props.onArchiveRequest}
        onMachineAction={props.onMachineAction}
      />
    </>
  )
}

export function CloudMachineConnectionSheet(props: {
  connectionMachineID: string | null
  quickMachines: readonly CloudMachine[]
  onClose: () => void
  onStart: (machineID: string) => void
}) {
  const manager = props.connectionMachineID ? machineManager() : null
  if (!props.connectionMachineID || !manager) return null
  const machine = props.quickMachines.find((row) => row.id === props.connectionMachineID)
  if (!machine) return null
  return createPortal(
    <MachineSheet
      key={machine.id}
      machine={{ ...machine }}
      manager={manager}
      onClose={props.onClose}
      onStart={() => { props.onClose(); props.onStart(machine.id) }}
      onForgotten={props.onClose}
    />,
    document.body,
  )
}

export interface CloudConnectionUpdateDeps {
  transport: Declared
  runtime: CloudRuntimeController
  clientRef: { current: CloudClientHandle | null }
  readerRef: { current: RelayReader | null }
  unlistenRef: { current: (() => void) | null }
  sessionRef: { current: RecoverableCloudSession | null }
  assistantRegistryRef: { current: ProjectAssistantRegistry | null }
  viewerHealthRef: { current: ViewerHealthLifecycle | null }
  clientChanges: ReadonlySet<() => void>
  claimedPairings: ReadonlySet<string>
  registeredRef: { current: ReadonlyMap<string, AccountName> }
  namesRef: { current: ReadonlyMap<string, AccountName> }
  goneRef: { current: readonly string[] }
  machinesRef: { current: readonly CloudMachine[] | null }
  fleetScopeRef: { current: boolean }
  fleetTargetRef: { current: SessionDestination | null }
  readAccountRoster: (apiOrigin: string) => void
  listMachines: () => void
  recoverPairing: () => void
  dispatch: (action: CloudGateAction) => void
}

function attachConnectedClient(next: CloudClientHandle, deps: CloudConnectionUpdateDeps): void {
  if (deps.assistantRegistryRef.current?.accountKey !== next.account) deps.assistantRegistryRef.current?.revoke()
  deps.clientRef.current = next
  for (const listener of [...deps.clientChanges]) listener()
  deps.runtime.attachConnection({
    client: next,
    projectSyncSeam: syncSeamFor(() => deps.clientRef.current as unknown as SyncClient | null, () => deps.readerRef.current?.machine ?? null),
    accountMachines: async () => {
      const current = deps.clientRef.current
      if (!current) return { machines: [], syncing: true, retryAfterMs: 1000 }
      const answer = await machinesByCapability(current, deps.claimedPairings)
      const named = withAccountNames(withAccountRegistrations(answer.machines, deps.registeredRef.current, present), deps.namesRef.current, present)
      return { machines: devicesPageRows(named, deps.goneRef.current), syncing: answer.syncing, retryAfterMs: answer.retryAfterMs }
    },
    readerMachine: deps.readerRef.current?.machine ?? null,
  })
  if (deps.transport.kind === "cloud") deps.readAccountRoster(deps.transport.config.apiOrigin)
  deps.unlistenRef.current?.()
  deps.unlistenRef.current = next.events((event) => {
    if (reportsMachinePresence(event)) deps.listMachines()
    deps.dispatch({ type: "access_event", event })
    const listed = deps.machinesRef.current
    const access = machineAccessProblem(event, next.viewerEvents, listed?.length === 1 ? listed[0]!.id : null)
    if (access) {
      if (isRevokingAccessCode(access.code)) deps.assistantRegistryRef.current?.revoke(access.machine)
      deps.dispatch({ type: "access_problem", problem: access })
    }
  })
  deps.recoverPairing()
  deps.listMachines()
  if (deps.readerRef.current) {
    deps.readerRef.current.attach(next)
    const target = deps.fleetTargetRef.current
    if (deps.fleetScopeRef.current && !target) next.disableClassicSessionView?.()
    else next.enableClassicSessionView?.(deps.readerRef.current.machine, deps.fleetScopeRef.current ? target?.sessionID : undefined)
  }
  deps.dispatch({ type: "connected", account: next.account ?? "", device: next.deviceID ?? "", hasReader: !!deps.readerRef.current })
}

export function applyCloudConnectionUpdate(update: CloudUpdate, deps: CloudConnectionUpdateDeps): void {
  switch (update.state) {
    case "connected":
      attachConnectedClient(update.client, deps)
      return
    case "sign_in":
      deps.assistantRegistryRef.current?.revoke()
      forgetPersonas()
      clearPersonaDisplayCache()
      handover.stop()
      deps.runtime.invalidateAuth("sign_out")
      deps.dispatch({ type: "sign_in", url: update.url })
      return
    case "pairing_required":
      deps.dispatch({ type: "pairing_required", account: update.accountID })
      if (deps.transport.kind === "cloud") deps.readAccountRoster(deps.transport.config.apiOrigin)
      deps.recoverPairing()
      return
    case "device_limit_reached":
      deps.dispatch({ type: "device_limit", tier: update.tier, limit: update.limit })
      return
    case "retrying":
      deps.readerRef.current?.lost()
      deps.runtime.suspendTerminalHost()
      deps.dispatch({ type: "retrying", error: update.error, afterMs: update.afterMs, browserOnline: navigator.onLine !== false, hasReader: !!deps.readerRef.current })
      return
    case "terminal_error":
      deps.readerRef.current?.lost()
      deps.runtime.suspendTerminalHost()
      deps.dispatch({ type: "terminal_error", code: update.error?.code ?? update.reason ?? "terminal_error" })
      return
    case "revoked": {
      deps.assistantRegistryRef.current?.revoke()
      forgetPersonas()
      clearPersonaDisplayCache()
      deps.readerRef.current?.lost()
      deps.runtime.suspendTerminalHost()
      handover.stop()
      deps.viewerHealthRef.current?.stop("session_gone")
      deps.runtime.invalidateAuth("revoked")
      const revokedAccount = deps.sessionRef.current?.account
      if (revokedAccount) void forgetHandovers(revokedAccount).catch(() => undefined)
      deps.dispatch({ type: "revoked", url: deps.sessionRef.current?.signInURL() ?? "" })
      return
    }
    case "reconnecting":
      deps.readerRef.current?.lost()
      deps.runtime.suspendTerminalHost()
      return
  }
}

export function resolveCopilotOpen(
  detail: { machineID?: string; sessionID?: string; conversationID?: string } | undefined,
  deps: {
    getReaderMachine: () => string | null | undefined
    isFleetScope: () => boolean
    liveSessionSource: SessionProjectionSource
    openStarted: (destination: SessionDestination) => void
  },
): Promise<boolean> | undefined {
  const machine = detail?.machineID || deps.getReaderMachine()
  if (!detail?.sessionID || !machine) return undefined
  const signal = new AbortController().signal
  const findDestination = async () => {
    if (detail.conversationID) {
      const rows = await deps.liveSessionSource.readMachinePresentations?.(machine, signal)
      return rows?.find(
        (row) =>
          row.destination.sessionID === detail.sessionID &&
          row.status?.sessionId === detail.conversationID &&
          row.projection?.freshness === "current",
      )?.destination
    }
    const readingResult = await deps.liveSessionSource.readMachine(machine, signal)
    return readingResult.kind === "ready"
      ? readingResult.rows.find((row) => row.destination.sessionID === detail.sessionID && row.freshness === "current")?.destination
      : undefined
  }
  return findDestination().then(
    (destination) => {
      if (destination) {
        if (detail.conversationID && !deps.isFleetScope()) location.hash = destinationFragment(destination)
        else deps.openStarted(destination)
      }
      return !!destination
    },
    () => false,
  )
}

export function buildCloudViewSources(params: {
  pluginOwner: string
  quickMachines: readonly CloudMachine[]
  liveSessionSource: SessionProjectionSource
  pluginKeysRef: { current: ReadonlySet<string> }
  pluginFocusRef: { current: { fleetScope: boolean; fleetTarget: SessionDestination | null; reading: string | null } }
  fleetBuffer: CloudGateFleetBuffer
  openFleetSession: (target: SessionDestination) => void
}) {
  return cloudPluginSources({
    owner: params.pluginOwner,
    machines: params.quickMachines,
    source: params.liveSessionSource,
    current: (key) => params.pluginKeysRef.current.has(key),
    focused: () => {
      const focus = params.pluginFocusRef.current
      if (focus.fleetScope) return focus.fleetTarget
      const projection = focus.reading ? params.fleetBuffer.heldProjection(focus.reading)?.reading : null
      const candidates = sessionsInFragment(location.hash)
      return projection?.kind === "ready" && candidates
        ? projection.rows.find((row) => row.freshness === "current" && candidates.includes(row.destination.sessionID))?.destination ?? null
        : null
    },
    open: params.openFleetSession,
  })
}

export function CloudPeerAccessView(props: {
  active: boolean
  machines: readonly CloudMachine[]
  source: SessionProjectionSource
  current: () => CloudClientHandle | null
}) {
  return (
    <PeerAccessPage
      active={props.active}
      machines={props.machines.map((machine) => ({
        id: machine.id,
        name: machine.name || machine.label || machine.id,
        platform: platformWord(machineIdentityFacts(machine).platform),
        freshness: machine.freshness,
        paired: machine.pairing === "paired",
      }))}
      source={props.source}
      current={props.current}
    />
  )
}

export function createCloudAssistantRegistry(
  account: string | undefined,
  webBuild: string,
  getClient: () => CloudClientHandle | null,
): ProjectAssistantRegistry | null {
  if (!account) return null
  return new ProjectAssistantRegistry(
    account,
    account,
    (evidence) => {
      const current = getClient()
      if (current?.account !== account) return
      current.viewerEvents?.recordImmediately?.("cloud.bots.roster.unavailable", {
        ...evidence,
        observed_at_ms: Date.now(),
        web_build: webBuild,
      })
    },
    (evidence) => {
      const current = getClient()
      if (current?.account !== account) return
      current.viewerEvents?.record?.("cloud.bots.read", { ...evidence, web_build: webBuild })
    },
  )
}

export function syncCloudAssistantGrants(params: {
  registry: ProjectAssistantRegistry
  machines: readonly CloudMachine[]
  forgotten: readonly string[]
  deviceID: string | undefined
  getClient: () => CloudClientHandle | null
}): void {
  const account = params.registry.accountKey
  const grants = cloudAssistantGrants(
    account,
    params.machines.filter((machine) => !params.forgotten.includes(machine.id)),
    (id) => {
      const connection = params.getClient()
      return {
        apiLevel: connection ? machineApp(connection, id).api_level : undefined,
        descriptorPending: !connection || !machineDescribed(connection, id),
      }
    },
    (id) =>
      JSON.stringify([
        account,
        params.deviceID,
        id,
        params.machines.find((machine) => machine.id === id)?.pairing,
        params.machines.find((machine) => machine.id === id)?.operationAllowed,
      ]),
  )
  const current = () => (params.getClient()?.account === account ? params.getClient() : null)
  params.registry.sync(
    grants,
    (grant) => capturedAssistantRelayFetch(grant.machineID, current, CARRY_TABLE.carried),
    (failure) => {
      current()?.viewerEvents?.record?.(
        "cloud.bots.roster.failed",
        { ...failure },
        [failure.machine, failure.stage, failure.code, failure.transport_code].join("|"),
      )
    },
  )
}

export async function admitFleetMutationOnClient(
  target: SessionDestination,
  getClient: () => CloudClientHandle | null,
  liveSessionSource: SessionProjectionSource,
): Promise<void> {
  const current = getClient()
  if (!current) throw Object.assign(new Error("The Cloud connection is unavailable."), { code: "offline" })
  const roster = await current.machines()
  if (!roster.machines.some((machine) => machine.id === target.machineID && machine.freshness === "current")) {
    throw Object.assign(new Error("The destination machine is no longer current."), { code: "execution_generation_changed" })
  }
  const readingResult = await liveSessionSource.readMachine(target.machineID, new AbortController().signal)
  if (getClient() !== current || destinationAvailable(target, readingResult) !== "ready") {
    throw Object.assign(new Error("The selected Session execution changed."), { code: "execution_generation_changed" })
  }
}

export function buildScheduleMachines(quickMachines: readonly CloudMachine[]): ScheduleMachine[] {
  return quickMachines.map((machine) => {
    const identity = machineIdentityFacts(machine)
    return {
      id: machine.id,
      name: machine.name || machine.label || machine.id,
      platform: platformWord(identity.platform),
      seenAt: identity.seenAt,
      online: machine.freshness === "current",
    }
  })
}

export function buildCopilotMachines(
  quickMachines: readonly CloudMachine[],
  reading: string | null,
): FleetCopilotMachine[] {
  return quickMachines.map((machine) => ({
    id: machine.id,
    name: machine.name || machine.label || machine.id,
    online: machine.freshness === "current",
    current: machine.id === reading,
  }))
}

export function pickCloudInstallMachine(
  quickMachines: readonly CloudMachine[],
  getClient: () => CloudClientHandle | null,
): CloudMachine | undefined {
  const ready = quickMachines.filter(
    (machine) =>
      machine.freshness === "current" &&
      machine.pairing === "paired" &&
      machine.operationAllowed !== false &&
      getClient()?.machineDescriptor?.(machine.id)?.machine?.commands?.includes("start"),
  )
  return ready.find((machine) => machine.kind === "macos") ?? ready[0]
}

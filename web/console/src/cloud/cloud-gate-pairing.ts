/*
 * Pairing state/callbacks hook, pairing helper protocol calls, and
 * PairingOverlay prop assembly extracted from CloudGate.tsx.
 * Contains no React effects so effect baselines stay flat.
 */
import { useCallback, useMemo, useRef, useState } from "react"
import { nextWord } from "../next-strings.js"
import { toast } from "../overlays/toast.js"
import {
  type CloudClientHandle,
  type CloudMachine,
  type RecoverableCloudSession,
} from "./copied.js"
import { decodePairingInvitation, type PairingInvitation } from "./pairing.ts"
import { nativePairingAvailable } from "./native-pairing.js"
import { readPairAgentComparison, type PairAgentProgress, type PairAgentReply } from "./pair-agent.js"
import {
  browserPendingPairings,
  durablePairViewer,
  durablePairViewerFromInvitation,
  resumePendingPairing,
  type PendingPairingStore,
} from "./pair-pending.js"
import {
  PairingRun,
  dropInvitation,
  pairingEnding,
  type OpenedPairing,
  type PairStart,
  type PairState,
  type PendingOffer,
} from "./pair.js"
import { readPairProgress, writePairProgress, type PairHelperFollow, type PairProgress, type PairProgressStatus } from "./pair-progress.js"
import type { PairRequest, PairTarget } from "./PairPanel.js"
import type { MachineListState } from "./state.js"
import { withAccountNames, type AccountName } from "./unpaired-rows.js"
import { pairDevice, present, SIGNED_IN, type Declared, type Screen } from "./cloud-gate-helpers.js"

const PAIR_AGENT_STATES = ["starting", "dialog", "working", "done", "failed"] as const

export async function readPairAgentStatusFromClient(
  connection: CloudClientHandle | null,
  helper: string,
  task: string,
): Promise<PairAgentProgress> {
  const request = connection?._machineRequestAs
  if (!request) throw Object.assign(new Error("helper_unavailable"), { code: "cloud_reconnecting" })
  const answer = await request.call(
    connection,
    crypto.randomUUID(),
    helper,
    "pair-agent-status",
    { task_id: task },
    "read",
    30_000,
  ) as Record<string, unknown>
  if (!PAIR_AGENT_STATES.some((state) => state === answer?.state)) throw new Error("unreadable_helper_status")
  return {
    stage: answer.state as PairAgentProgress["stage"],
    summary: typeof answer.summary === "string" ? answer.summary : "",
    failedReason: typeof answer.failed_reason === "string" ? answer.failed_reason : "",
    comparison: readPairAgentComparison(answer.comparison),
  }
}

export async function startPairAgentFromClient(
  connection: CloudClientHandle | null,
  quickMachines: readonly CloudMachine[],
  isPairHidden: () => boolean,
  choose: (machine: CloudMachine, remember?: boolean) => void,
  helper: string,
  offer: string,
  target: { id: string; name: string },
  assistant: "claude" | "codex",
  requestID: string,
): Promise<PairAgentReply> {
  const request = connection?._machineRequestAs
  if (!request) return { ok: false, error: "helper_unavailable" }
  try {
    const answer = await request.call(
      connection,
      requestID,
      helper,
      "pair-agent-start",
      { offer, machine_id: target.id, machine_name: target.name, assistant },
      "action",
      130_000,
    ) as Record<string, unknown>
    if (answer?.mode === "agent" && typeof answer.task_id === "string" && answer.task_id) {
      const helperMachine = quickMachines.find((machine) => machine.id === helper)
      if (helperMachine && !isPairHidden()) choose(helperMachine, false)
      return { ok: true, mode: "agent", taskID: answer.task_id, trust: typeof answer.trust === "string" ? answer.trust : "" }
    }
    return { ok: false, error: "unreadable_helper_answer" }
  } catch (error) {
    return {
      ok: false,
      error: typeof (error as { code?: unknown })?.code === "string"
        ? (error as { code: string }).code
        : error instanceof Error ? error.message : String(error),
    }
  }
}

interface PairingRefs {
  pairHiddenRef: { current: boolean }
  pairProgress: { current: PairProgress | null }
  run: { current: PairingRun | null }
  claimingPairing: { current: Promise<PairState> | null }
  recoveringPairing: { current: Promise<void> | null }
  invitation: { current: PairingInvitation | null }
}

interface PairingSetters {
  setPairRequest: (req: PairRequest | null) => void
  setPairHidden: (hidden: boolean) => void
  setPairStatus: (status: PairProgressStatus) => void
  setRestoredHelper: (helper: PairHelperFollow | undefined) => void
  setPairState: (state: PairState) => void
  keepPairProgress: (progress: PairProgress | null) => void
  keepPairHandover: (pending: PendingOffer, opened: OpenedPairing) => void
}

function runPairingRecovery(
  getSession: () => RecoverableCloudSession | null,
  pairingStore: PendingPairingStore,
  onPairingClaimed: (machineID: string) => void,
  refs: PairingRefs,
  setters: PairingSetters,
): void {
  const current = getSession()
  const account = current?.account
  const device = current?.deviceID
  if (!current || !account || !device || refs.claimingPairing.current || refs.recoveringPairing.current) return
  const active = refs.pairProgress.current
  if (active && (active.account !== account || active.device !== device)) {
    setters.keepPairProgress(null)
    setters.setRestoredHelper(undefined)
    setters.setPairRequest(null)
    setters.setPairState({ phase: "idle" })
  }
  if (refs.pairProgress.current?.handover) return
  const saved = refs.pairProgress.current ? null : readPairProgress(account, device)
  const previousRun = refs.run.current
  const restore = (progress: PairProgress, state: PairState) => {
    const live = getSession()
    if (refs.run.current !== previousRun || live?.account !== account || live.deviceID !== device) return
    refs.pairProgress.current = progress
    refs.pairHiddenRef.current = progress.hidden
    setters.setPairHidden(progress.hidden)
    setters.setPairStatus(state.phase === "waiting" ? "working" : state.phase === "paired" ? "checking" : "attention")
    setters.setRestoredHelper(state.phase === "waiting" || state.phase === "paired" ? progress.helper : undefined)
    setters.setPairRequest({ mode: "offer", machine: progress.machine })
    setters.setPairState(state)
  }
  if (saved?.handover) { restore(saved, saved.handover); return }
  const recovery = resumePendingPairing(current, pairingStore, {
    onOffer(pending) {
      if (saved?.pairingID === pending.pairingID) {
        const { fragment, fingerprint, expiresAt } = pending
        restore(saved, { phase: "waiting", fragment, fingerprint, expiresAt })
      }
    },
    onOpened(pending, opened) {
      setters.keepPairHandover(pending, opened)
      const progress = refs.pairProgress.current
      if (progress?.pairingID === pending.pairingID && progress.handover) setters.setPairState(progress.handover)
    },
  })
    .then((opened) => {
      if (opened) onPairingClaimed(opened.machineID)
      else if (saved && !refs.pairProgress.current) {
        restore(saved, saved.expiresAt <= current.now() ? { phase: "expired" } : { phase: "refused", code: "pairing_gone" })
      }
    })
    .catch((error: unknown) => {
      if (saved && (!refs.pairProgress.current || (refs.pairProgress.current.pairingID === saved.pairingID && !refs.pairProgress.current.handover))) {
        restore(saved, pairingEnding(error))
      }
      console.warn("clawdline: pending browser pairing was not settled", error)
    })
    .finally(() => {
      if (refs.recoveringPairing.current === recovery) refs.recoveringPairing.current = null
    })
  refs.recoveringPairing.current = recovery
}

function beginPairingRun(
  request: PairRequest,
  startPairing: PairStart,
  refs: PairingRefs,
  setters: Pick<PairingSetters, "keepPairProgress" | "setRestoredHelper" | "setPairRequest" | "setPairState">,
  callbacks: { onClearModals: () => void; onPairingClaimed: (id: string) => void; onRecover: () => void },
): void {
  refs.run.current?.stop()
  setters.keepPairProgress(null)
  setters.setRestoredHelper(undefined)
  callbacks.onClearModals()
  setters.setPairRequest(request)
  const next = new PairingRun(startPairing, (state) => { if (refs.run.current === next) setters.setPairState(state) })
  refs.run.current = next
  setters.setPairState(next.state)
  const claiming = next.begin()
  refs.claimingPairing.current = claiming
  void claiming.then((state) => {
    if (refs.claimingPairing.current === claiming) refs.claimingPairing.current = null
    if (request.mode === "invitation") dropInvitation(sessionStorage)
    if (state.phase === "paired") callbacks.onPairingClaimed(state.machineID)
    if (state.phase === "stopped") callbacks.onRecover()
  })
}

function decodeInvitationIntoState(
  raw: string,
  refs: Pick<PairingRefs, "run" | "invitation">,
  setPairState: (state: PairState) => void,
  setPairRequest: (req: PairRequest | null) => void,
): void {
  refs.run.current?.stop()
  refs.run.current = null
  setPairState({ phase: "idle" })
  try {
    refs.invitation.current = decodePairingInvitation(raw, Date.now())
    setPairRequest({ mode: "invitation", ok: true, code: "" })
  } catch (error) {
    refs.invitation.current = null
    dropInvitation(sessionStorage)
    const code = error && typeof (error as { code?: unknown }).code === "string" ? (error as { code: string }).code : "bad_invitation"
    setPairRequest({ mode: "invitation", ok: false, code })
  }
}

export interface UseCloudPairingDeps {
  getSession: () => RecoverableCloudSession | null
  getClient: () => CloudClientHandle | null
  onPairingClaimed: (machineID: string) => void
  onClearModals: () => void
}

export function useCloudPairing(deps: UseCloudPairingDeps) {
  const [pairRequest, setPairRequest] = useState<PairRequest | null>(null)
  const [pairHidden, setPairHidden] = useState(false)
  const [pairStatus, setPairStatus] = useState<PairProgressStatus>("working")
  const [restoredHelper, setRestoredHelper] = useState<PairHelperFollow>()
  const [pairState, setPairState] = useState<PairState>({ phase: "idle" })
  const pairHiddenRef = useRef(false)
  const pairProgress = useRef<PairProgress | null>(null)
  const pairingStore = useMemo(() => browserPendingPairings(), [])
  const run = useRef<PairingRun | null>(null)
  const claimingPairing = useRef<Promise<PairState> | null>(null)
  const recoveringPairing = useRef<Promise<void> | null>(null)
  const invitation = useRef<PairingInvitation | null>(null)
  const refs = useMemo<PairingRefs>(() => ({
    pairHiddenRef, pairProgress, run, claimingPairing, recoveringPairing, invitation,
  }), [])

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
  const keepPairHandover = useCallback((pending: PendingOffer, opened: OpenedPairing) => {
    const progress = pairProgress.current
    if (progress?.pairingID !== pending.pairingID) return
    keepPairProgress({ ...progress, handover: { ...opened, phase: "paired", fingerprint: pending.fingerprint } })
  }, [keepPairProgress])

  const recoverPairing = useCallback(() => {
    runPairingRecovery(deps.getSession, pairingStore, deps.onPairingClaimed, refs, {
      setPairRequest, setPairHidden, setPairStatus, setRestoredHelper, setPairState, keepPairProgress, keepPairHandover,
    })
  }, [deps.getSession, deps.onPairingClaimed, keepPairHandover, keepPairProgress, pairingStore, refs])

  const pair = useCallback((request: PairRequest, startPairing: PairStart) => {
    beginPairingRun(request, startPairing, refs, { keepPairProgress, setRestoredHelper, setPairRequest, setPairState }, {
      onClearModals: deps.onClearModals, onPairingClaimed: deps.onPairingClaimed, onRecover: recoverPairing,
    })
  }, [deps.onClearModals, deps.onPairingClaimed, keepPairProgress, recoverPairing, refs])

  const pairOffer = useCallback((machine: PairTarget | null) => {
    const current = deps.getSession()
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
  }, [deps.getSession, keepPairHandover, keepPairProgress, pair, pairingStore])

  const openPairing = useCallback((machine: PairTarget | null) => {
    showPairing()
    if (pairHidden && pairRequest) return
    run.current?.stop()
    run.current = null
    deps.onClearModals()
    setPairState({ phase: "idle" })
    setPairRequest({ mode: "offer", machine, startLocal: nativePairingAvailable() })
  }, [deps.onClearModals, pairHidden, pairRequest, showPairing])

  const pairInvitation = useCallback(() => {
    const current = deps.getSession()
    const link = invitation.current
    if (current && link) pair({ mode: "invitation", ok: true, code: "" }, durablePairViewerFromInvitation(current, link, pairingStore))
  }, [deps.getSession, pair, pairingStore])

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

  const readInvitation = useCallback((raw: string) => {
    showPairing()
    decodeInvitationIntoState(raw, refs, setPairState, setPairRequest)
  }, [refs, showPairing])

  const readPairHelperQuota = useCallback(async (helper: string) => (
    deps.getClient()?._machineRequestAs?.(crypto.randomUUID(), helper, "provider-quotas", {}, "read", 30_000)
  ), [deps.getClient])
  const readPairAgentStatus = useCallback(
    (helper: string, task: string) => readPairAgentStatusFromClient(deps.getClient(), helper, task),
    [deps.getClient],
  )
  const stopRun = useCallback(() => run.current?.stop(), [])

  return {
    pairRequest, pairState, pairHidden, pairHiddenRef, pairStatus, setPairStatus,
    restoredHelper, pairProgress, keepPairProgress, showPairing, hidePairing,
    recoverPairing, pairOffer, openPairing, pairInvitation, closePairing,
    readInvitation, readPairHelperQuota, readPairAgentStatus, stopRun,
  }
}

export interface BuildPairingPropsInput {
  pairRequest: PairRequest | null
  pairState: PairState
  pairHidden: boolean
  pairHiddenRef: { current: boolean }
  screen: Screen
  machines: readonly CloudMachine[] | null
  shown: MachineListState
  quickMachines: readonly CloudMachine[]
  names: ReadonlyMap<string, AccountName>
  registered: ReadonlyMap<string, AccountName>
  transport: Declared
  session: RecoverableCloudSession | null
  getClient: () => CloudClientHandle | null
  pairProgress: { current: PairProgress | null }
  restoredHelper: PairHelperFollow | undefined
  keepPairProgress: (progress: PairProgress | null) => void
  pairOffer: (machine: PairTarget | null) => void
  pairInvitation: () => void
  stopRun: () => void
  closePairing: () => void
  hidePairing: () => void
  setPairStatus: (status: PairProgressStatus) => void
  readPairHelperQuota: (helper: string) => Promise<unknown>
  readPairAgentStatus: (helper: string, task: string) => Promise<PairAgentProgress>
  readInvitation: (raw: string) => void
  choose: (machine: CloudMachine, remember?: boolean) => void
}

function resolveWakeOrigin(
  transport: Declared,
  session: RecoverableCloudSession | null,
  pairingTarget: PairTarget | null,
  pairingMachine: CloudMachine | undefined,
  pairingPlatform: string | undefined,
): string | undefined {
  if (transport.kind !== "cloud") return undefined
  if ((session as { invited?: unknown } | null)?.invited) return undefined
  const isLinux =
    pairingTarget?.instaBox ||
    pairingMachine?.kind === "linux" ||
    pairingMachine?.kind === "linux_aws" ||
    pairingPlatform === "linux"
  return isLinux ? transport.config.apiOrigin : undefined
}

function pairingMachineNameOf(
  id: string,
  machines: readonly CloudMachine[] | null,
  names: ReadonlyMap<string, AccountName>,
): string {
  const known = machines?.find((m) => m.id === id)
  if (known) {
    const named = withAccountNames([known], names, present)[0]
    return named.name || named.label || id
  }
  const account = names.get(id)
  return account ? present(id, account.name, account.platform).label : id
}

export function buildCloudPairingProps(input: BuildPairingPropsInput) {
  const { pairRequest, pairState, screen, machines, shown, quickMachines, names, registered } = input
  if (!pairRequest || !SIGNED_IN.has(screen.at)) return null
  const pairingTarget = pairRequest.mode === "offer" ? pairRequest.machine : null
  const pairingMachine = pairingTarget && shown.phase === "ready"
    ? shown.machines.find((machine) => machine.id === pairingTarget.id)
    : undefined
  const pairingPlatform = pairingTarget ? registered.get(pairingTarget.id)?.platform : undefined
  const displayedPairingID = input.pairProgress.current?.pairingID

  return {
    request: pairRequest,
    state: pairState,
    nameOf: (id: string) => pairingMachineNameOf(id, machines, names),
    onBegin: () => {
      if (pairRequest.mode === "offer") input.pairOffer(pairRequest.machine)
      else input.pairInvitation()
    },
    onStop: input.stopRun,
    onAgain: () => input.pairOffer(pairRequest.mode === "offer" ? pairRequest.machine : null),
    onClose: input.closePairing,
    onHide: input.hidePairing,
    onStatus: input.setPairStatus,
    restoredHelper: input.restoredHelper,
    restoredExpiry: input.pairProgress.current?.expiresAt,
    onFollow: (helper: PairHelperFollow) => {
      const progress = input.pairProgress.current
      if (progress && progress.pairingID === displayedPairingID) input.keepPairProgress({ ...progress, helper })
    },
    visible: !input.pairHidden,
    onPaired: () => {
      const id = pairState.phase === "paired" ? pairState.machineID : ""
      input.closePairing()
      if (id) toast(nextWord("cloudPairDoneToast", { machine: names.get(id)?.name || id }))
    },
    helpers: quickMachines
      .filter((machine) => {
        const commands = input.getClient()?.machineDescriptor?.(machine.id)?.machine?.commands
        return (
          machine.id !== (pairRequest.mode === "offer" ? pairRequest.machine?.id : "") &&
          commands?.includes("pair-agent-start") &&
          commands?.includes("pair-agent-status")
        )
      })
      .map((machine) => ({
        id: machine.id,
        name: machine.name || machine.label || machine.id,
        readsQuota: input.getClient()?.machineDescriptor?.(machine.id)?.machine?.commands?.includes("provider-quotas"),
      })),
    readHelperQuota: input.readPairHelperQuota,
    wakeOrigin: resolveWakeOrigin(input.transport, input.session, pairingTarget, pairingMachine, pairingPlatform),
    targetOnline: pairingMachine?.freshness === "current",
    onAgentStart: (
      helper: string,
      offer: string,
      target: { id: string; name: string },
      assistant: "claude" | "codex",
      requestID: string,
    ) =>
      startPairAgentFromClient(
        input.getClient(),
        quickMachines,
        () => input.pairHiddenRef.current,
        input.choose,
        helper,
        offer,
        target,
        assistant,
        requestID,
      ),
    onAgentStatus: input.readPairAgentStatus,
    device: pairDevice(),
    onScan: input.readInvitation,
    viewerID: input.session?.deviceID ?? "",
    onMismatch: () => {},
  }
}

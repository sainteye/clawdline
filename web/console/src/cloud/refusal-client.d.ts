import type { CloudEnvelope, KeyMaterial, ParsedEnvelopeChannel } from "./crypto.ts"
import type { CloudEvent, CloudIdentity, CloudSchedules, CloudSessions } from "./cloud-client-contract.ts"
import type { CloudMachine } from "./copied.ts"
import type { BotReadObservation } from "../project-assistants/read-observation.ts"
import type { ViewerHealthSpan } from "./viewer-health-hook.ts"

export interface ImageAnswerBytes {
  id: string
  media_type: "image/png" | "image/jpeg"
  bytes: Uint8Array
}

export declare function imageAnswerBytes(id: string, body: unknown): ImageAnswerBytes
export declare function authenticatedRefusalKey(error: unknown): string | null

export interface MachinePairingRecord {
  machineID?: string
  senderID: string
  keyID: string
  masterKey: KeyMaterial
  senderKey: CryptoKey
  [key: string]: unknown
}

export interface MachineDescriptorBody {
  name?: string
  platform?: string
  commands?: string[]
  operation_allowed?: unknown
  session_carrier_v1?: boolean
  read_content_v1?: boolean
  read_compression_v1?: boolean
  info_summary_v1?: boolean
  image_thumbnails_v1?: boolean
  transcript_tools_v1?: boolean
  transcript_tools_v2?: boolean
  transcript_delta_v1?: boolean
  [key: string]: unknown
}

export interface MachineDescriptorRecord {
  id?: string
  machine?: MachineDescriptorBody
  [key: string]: unknown
}

export interface ReadWaiterEntry {
  resolve: (value: unknown) => void
  reject: (reason?: unknown) => void
  signal?: AbortSignal | null
  aborted: (() => void) | null
}

export interface PendingCommandRef {
  sender: string
  seq: number
  request: string | null
}

export interface ReadWaitersGroup {
  waiting: ReadWaiterEntry[]
  timer: ReturnType<typeof setTimeout> | number | null
  ref: PendingCommandRef | null
  machine: string
  type: string
  request: string | null
  action: boolean
  channel: string | null
  retireUncertain: boolean
  observeBotRead?: BotReadObservation["mark"]
  health?: ViewerHealthSpan
}

export interface PendingSequenceRegistration {
  ref: PendingCommandRef
  machine: string
  key: string | null
  ack: unknown
  observeBotRead?: BotReadObservation["mark"]
}

export interface PublishPendingContext {
  key?: string
  waiters?: ReadWaitersGroup
  ack?: unknown
  registered?: PendingSequenceRegistration
  carrier?: unknown
}

export interface ReadRequestOptions {
  signal?: AbortSignal
  observeBotRead?: BotReadObservation["mark"]
  probe?: boolean
  retireUncertain?: boolean
}

export interface VoiceHostSelection {
  machine: string | null
  chosen: boolean
  candidates: readonly string[]
  error: Error | null
}

export interface MachinesForCapabilityResult {
  capable: CloudMachine[]
  unconfirmed: CloudMachine[]
  pairable: CloudMachine[]
  rows: CloudMachine[]
  evidentMac: boolean
}

export interface ViewerEventsLog {
  record(event: string, data: Record<string, unknown>, key?: string): unknown
  recordImmediately?(event: string, data: Record<string, unknown>): unknown
  rememberTarget?(target: unknown): void
  snapshot(): {
    rows?: { n?: number; data?: { machine?: unknown; routed_machine?: unknown } }[]
  }
}

export interface EnvelopeProbe {
  stage: string
  original: unknown
  cause: unknown
  senderKeyFound: unknown
  senderKeySource: unknown
  senderKeyLookupMs: unknown
  routedMachine: string | null
  pairing: unknown
  pairingSource: unknown
  pairingLookupMs: unknown
  pairingFoundBefore: unknown
}

export interface SubscriptionFrameRecord {
  channels?: string[]
  [key: string]: unknown
}

export declare function withCatalogRefusals<TBase extends new (...args: any[]) => object>(BaseClient: TBase): TBase

export declare class CatalogCloudClient {
  account: string | null
  deviceID: string | null
  devicePrivateKey?: CryptoKey | null
  ready: boolean
  retired: boolean
  continuityUnproven?: boolean
  allowWrites?: boolean
  closedFailure?: Error | null
  webBuild?: string | null
  renewalProbe: number | null
  selectionTransportIdentity?: string
  readTimeoutMs: number
  subscriptionLimit: number
  viewerEvents: ViewerEventsLog
  viewerVerified?: ReadonlyMap<string, unknown>
  orchestratorSnapshots: Map<string, Record<string, unknown>>
  machineDescriptors?: Map<string, MachineDescriptorRecord>
  descriptorStorage?: { getItem(key: string): string | null; setItem?(key: string, value: string): void } | null
  machinePairings: Map<string, MachinePairingRecord>
  pairingAbsent: Set<string>
  pairingIncomplete: Map<string, { code?: string; message?: string }>
  pairingSeen: Set<string>
  pairingLookups: Map<string, boolean>
  machineOffline?: Map<string, unknown>
  machineLacks?: Map<string, Set<string>>
  sessionSnapshots: Map<string, Record<string, unknown>>
  readWaiters: Map<string, ReadWaitersGroup>
  pendingBySequence: Map<number, PendingSequenceRegistration>
  subscriptionHolds?: Map<string, number>
  socketSubscriptions: Map<string, number>
  pendingSubscriptions: Set<string>
  resubscribes: Map<string, number>
  subscriptionFrames: SubscriptionFrameRecord[]
  sequenceBySender: Map<string, number>
  realignSequenceByChannel: Map<string, number>
  trail: {
    sealed(entry: { sender: string; seq: number; request: string | null; type: string; machine: string }): void
  }

  now: () => number
  setTimeout: (fn: () => void, ms: number) => ReturnType<typeof setTimeout> | number
  clearTimeout: (timer: ReturnType<typeof setTimeout> | number | null | undefined) => void
  nextSequence?: ((sender: string) => Promise<number>) | null

  constructor(options?: Record<string, unknown>)

  voice(audio: unknown, rate: number): Promise<unknown>
  events<E = CloudEvent>(listener: (event: E) => void): () => void
  sessions(): Promise<CloudSessions>
  transcript(identity: CloudIdentity, phases?: unknown, demand?: { foreground?: boolean; signal?: AbortSignal }): Promise<unknown>
  machines(): Promise<{ machines: CloudMachine[]; syncing: boolean; retryAfterMs: number }>
  schedules(options?: Record<string, unknown>): Promise<CloudSchedules>
  image(value: unknown, id: string): Promise<unknown>
  subscribe(channels: string[]): void
  retire(): void
  stop(): void
  machineDescriptor(machine: string): MachineDescriptorRecord | null
  resolveMachinePairing?: ((machine: string) => Promise<unknown>) | null
  forgetMachinePairingAnswer?(machine: string): void

  _voiceHost(): VoiceHostSelection
  _voiceHostChoice(): string | null
  _machinesFor(type: string): MachinesForCapabilityResult
  _evidentMac(machine: string): boolean
  _machineRequest(
    machine: string,
    word: string,
    body: Record<string, unknown>,
    kind: "read" | "action",
    timeoutMs?: number,
    readOptions?: ReadRequestOptions,
  ): Promise<unknown>
  _machineRequestAs(
    request: string,
    machine: string,
    word: string,
    body: Record<string, unknown>,
    kind: "read" | "action",
    timeoutMs?: number,
    readOptions?: ReadRequestOptions,
  ): Promise<unknown>
  _scheduleViewerEvents(): void
  _rememberDescriptor(machine: string, payload: Record<string, unknown>): void
  _persistMachineDescriptors(): void
  _loadMachineDescriptors(): Map<string, MachineDescriptorRecord>
  _descriptorStorageKey(): string
  _viewerEventTarget(remember: boolean): unknown
  _viewerEventCandidates(): Array<{ machine: string; [key: string]: unknown }>
  _recoverSessions(): void
  _relayAnswered(frame: Record<string, unknown>, refusal: unknown, receivedAt?: number): void
  _machineImplements(machine: string, type: string, options?: Record<string, unknown>): string
  _machinePairing(machine: string, probe?: EnvelopeProbe): Promise<MachinePairingRecord | null>
  _outboundMachinePairing(machine: string): Promise<MachinePairingRecord>
  _knownMachines(): string[]
  _machineRows(): CloudMachine[]
  _offlineRefusal(machine: string): Error | null
  _unsupportedRefusal(machine: string, type: string): Error | null
  _send(frame: Record<string, unknown>): void
  _sendSubscriptionFrame(type: string, channels: string[]): void
  _trimSubscriptions(need: number, keep?: string[]): void
  _subscriptionRoom(channel: string): Error | null
  _subscriptionRefused(code: string): string[]
  _recordReceiveFailure(error: unknown, envelope: unknown, realign: boolean, probe?: EnvelopeProbe | Record<string, unknown>): void
  _compareKeyID(envelope: CloudEnvelope, machine: string, keyID: string): void
  _sawAuthenticatedEnvelope(envelope: CloudEnvelope, channel: ParsedEnvelopeChannel | { kind: string }, machine: string): void
  _observeMachine(machine: string, observedAt: number): void
  _becameReady(hello: Record<string, unknown>): void
  _armViewerEvents(): void
  _applySnapshot(
    channel: ParsedEnvelopeChannel | { kind?: string; machine?: string; session?: string } | null | undefined,
    payload: Record<string, unknown> | null,
    envelope: CloudEnvelope | (Partial<Omit<CloudEnvelope, "ts">> & { ts?: number | string }),
    realign: boolean,
    receivedAt?: number,
    openingAt?: number,
  ): unknown
  _receiveEnvelope(envelope: CloudEnvelope, realign: boolean, receivedAt?: number): Promise<unknown>
  _sessionIdentity(value: unknown): { machine: string; session: string }
  _abortedRead(): Error & { code: string }
  _watchReadAbort(key: string, waiters: ReadWaitersGroup, waiter: ReadWaiterEntry): void
  _readTimedOut(key: string, waiters: ReadWaitersGroup, probe: boolean): void
  _read(
    value: unknown,
    type: string,
    extra: Record<string, unknown> | undefined,
    answer: string,
    timeoutMs?: number,
    readOptions?: ReadRequestOptions,
  ): Promise<unknown>
  _publishCommand(
    machine: string,
    type: string,
    body: Record<string, unknown>,
    envelopeClass: "ctl" | "dispatch",
    pending?: PublishPendingContext,
  ): Promise<unknown>
  _settleRead(key: string, body: unknown, error: unknown): unknown
  _withRef(error: unknown, ref: PendingCommandRef | null | undefined): unknown
  _continueFrom(prior: CatalogCloudClient): void
  _emit(event: CloudEvent & Record<string, unknown>): unknown
  _viaSuccessor<T>(fn: (next: CatalogCloudClient) => T | Promise<T>): Promise<T>
  _cachedImage(key: string): ImageAnswerBytes | null
  _rememberImage(key: string, answer: ImageAnswerBytes): void
  _whenImageSlotFree<T>(fn: () => Promise<T>): Promise<T>
}

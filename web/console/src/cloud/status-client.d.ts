import type {
  StatusChannelTarget,
  TranscriptDeltaAnswer,
  TranscriptPageSnapshot,
  PinnedReplyExpected,
  PinnedReplyPayload,
} from "./status-client-protocol.ts"
import type { CloudEnvelope } from "./crypto.ts"
import type { CloudClientHandle, CloudMachine } from "./copied.ts"
import type { CloudEvent, CloudIdentity, CloudSessions } from "./cloud-client-contract.ts"
import type { CarrierOffer, DirectTry } from "./direct-carrier.ts"
import type { BotReadObservation } from "../project-assistants/read-observation.ts"

export declare const CARRIER_RECEIVE_BYTES: number
export declare const CARRIER_RECEIVE_ROWS: number

export declare function applyTranscriptDelta(
  held: TranscriptPageSnapshot | null | undefined,
  answer: TranscriptDeltaAnswer | null | undefined,
  session: string,
): TranscriptPageSnapshot

export declare function pinnedReplyMatches(
  payload: PinnedReplyPayload | null | undefined,
  expected: PinnedReplyExpected,
): boolean

export declare function statusChannel(
  envelope: Partial<CloudEnvelope> | null | undefined,
): StatusChannelTarget | null

export interface StatusCloudClientOptions {
  relayURL?: string
  deviceToken?: string
  resumeFrom?: StatusCloudClient | {
    voiceUnavailable?: Set<string>
  } | null
  [key: string]: unknown
}

export interface StatusClientViewerEvents {
  record(event: string, data: Record<string, unknown>, key?: string): unknown
  recordImmediately?(event: string, data: Record<string, unknown>): unknown
  snapshot(): {
    rows?: { n?: number; data?: { machine?: unknown; routed_machine?: unknown } }[]
  }
}

export interface StatusClientCarrierHandle {
  channelGeneration: number
  [key: string]: unknown
}

export declare class StatusCloudClient implements CloudClientHandle {
  account: string | null
  deviceID: string | null
  devicePrivateKey?: CryptoKey | null
  ready?: boolean
  closedFailure?: Error | null
  webBuild?: string | null
  viewerEvents: StatusClientViewerEvents
  orchestratorSnapshots: Map<string, Record<string, unknown>>
  pairingAbsent: Set<string>
  pairingLookups: Map<string, Promise<unknown>>
  statusSnapshots: Map<string, unknown>
  statusSequences: Map<string, unknown>
  statusRecoveries: Map<string, unknown>
  readContentCapabilities: Map<string, unknown>
  openedDetails: Set<string>
  detailSnapshots: Map<string, unknown>
  pinnedInfoFlights: Map<string, unknown>
  pinnedTranscriptFlights: Map<string, unknown>
  pinnedReadProofs: Map<string, unknown>
  carrierCapabilities: Map<string, unknown>
  carrierSequences: Map<string, unknown>
  carrierRowSequences: Map<string, unknown>
  carrierReads: Map<string, unknown>
  carrierReceiveQueues?: Map<string, Promise<unknown>>
  directCarriers: unknown
  renewalProbe?: number | null
  carrierWatched: WeakMap<object, unknown>
  carrierMachines: Set<string>
  classicSessionMachine: string | null
  classicSessionReads: Map<string, unknown>
  classicSessionAttempted: Map<string, unknown>
  classicSessionPass: unknown
  voiceUnavailable: Set<string>

  constructor(options: StatusCloudClientOptions)
  voice(audio: unknown, rate: number): Promise<unknown>
  voiceFor(machine: string, audio: unknown, rate: number): Promise<unknown>
  machineDescriptor(machine: string): { machine?: { name?: string; platform?: string; commands?: string[]; operation_allowed?: unknown } } | null
  events(listener: (event: CloudEvent) => void): () => void
  sessions(): Promise<CloudSessions>
  transcript(identity: CloudIdentity, phases?: unknown, demand?: { foreground?: boolean; signal?: AbortSignal }): Promise<unknown>
  machines(): Promise<{ machines: CloudMachine[]; syncing: boolean; retryAfterMs: number }>
  useDirectCarriers(carriers: unknown): void
  tryDirect(machine: string): Promise<DirectTry>
  carrierFacts(machine: string): { known: boolean; supported: boolean; open: boolean }
  _carrierFor(machine: string): StatusClientCarrierHandle | null
  publishCarrierOffer(machine: string, offer: CarrierOffer): Promise<unknown>
  receiveCarrierEnvelope(...args: unknown[]): Promise<void>
  _machinePairing(machine: string): Promise<Record<string, unknown> | null>
  resolveMachinePairing(machine: string): Promise<unknown>
  restoreMachinePairing(machine: string): Promise<void>
  _machineRows(): Array<Record<string, unknown>>
  _becameReady(hello: Record<string, unknown>): void
  _armViewerEvents(): void
  retire(): void
  stop(): void
  enableClassicSessionView(machine: string, session?: string | null): void
  disableClassicSessionView(): void
  sameNetworkAvailable(machine: string): boolean
  enableSameNetwork(machine: string): Promise<void>
  _machineRequestAs(
    request: string,
    machine: string,
    word: string,
    body: Record<string, unknown>,
    kind: "read" | "action",
    timeoutMs?: number,
    readOptions?: { signal?: AbortSignal; observeBotRead?: BotReadObservation["mark"]; probe?: boolean },
  ): Promise<unknown>
  _publishCommand(
    machine: string,
    type: string,
    body: Record<string, unknown>,
    envelopeClass: "ctl",
  ): Promise<unknown>
}

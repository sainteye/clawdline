import type {
  StatusChannelTarget,
  TranscriptDeltaAnswer,
  TranscriptPageSnapshot,
  PinnedReplyExpected,
  PinnedReplyPayload,
} from "./status-client-protocol.ts"
import type { CloudEnvelope } from "./crypto.ts"
import type { CloudClientHandle } from "./copied.ts"
import type { CarrierOffer } from "./direct-carrier.ts"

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
  resumeFrom?: StatusCloudClient | {
    voiceUnavailable?: Set<string>
  } | null
  [key: string]: unknown
}

export interface StatusClientViewerEvents {
  record(event: string, data?: Record<string, unknown>, dedupeKey?: string): void
  recordImmediately?(event: string, data?: Record<string, unknown>, dedupeKey?: string): void
}

export interface StatusClientCarrierHandle {
  channelGeneration: number
  [key: string]: unknown
}

export declare class StatusCloudClient implements CloudClientHandle {
  account?: string
  deviceID?: string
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

  constructor(options?: StatusCloudClientOptions)
  voice(audio: unknown, rate: number): Promise<unknown>
  voiceFor(machine: string, audio: unknown, rate: number): Promise<unknown>
  machineDescriptor(machine: string): { machine?: { commands?: string[]; operation_allowed?: boolean; [key: string]: unknown }; [key: string]: unknown } | undefined
  events(listener: (event: Record<string, unknown>) => void): () => void
  machines(): Promise<{ machines: Array<Record<string, unknown>>; syncing?: boolean; retryAfterMs?: number }>
  useDirectCarriers(carriers: unknown): void
  tryDirect(machine: string): Promise<{ kind: string; [key: string]: unknown }>
  carrierFacts(machine: string): { open: boolean; [key: string]: unknown }
  _carrierFor(machine: string): StatusClientCarrierHandle
  publishCarrierOffer(machine: string, offer: CarrierOffer): Promise<unknown>
  receiveCarrierEnvelope(...args: unknown[]): Promise<void>
  _machinePairing(machine: string): Promise<Record<string, unknown> | null>
  resolveMachinePairing(machine: string): Promise<unknown>
  restoreMachinePairing(machine: string): Promise<unknown>
  _machineRows(): Array<Record<string, unknown>>
  _becameReady(hello: Record<string, unknown>): void
  _armViewerEvents(): void
  retire(): void
  stop(): void
  enableClassicSessionView?(machine: string, sessionID?: string): void
  disableClassicSessionView?(): void
  sameNetworkAvailable?(machine: string): boolean
  enableSameNetwork?(machine: string): Promise<void>
  _machineRequestAs?(requestID: string, machine: string, word: string, body: Record<string, unknown>, kind: string, timeoutMs?: number): Promise<unknown>
  _publishCommand?(machine: string, type: string, body: Record<string, unknown>, envelopeClass: "ctl", pending?: unknown): Promise<unknown>
}

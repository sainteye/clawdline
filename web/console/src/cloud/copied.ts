import type { BotReadObservation } from "../project-assistants/read-observation"
import { keepConnected as keepViewerConnected, type ConnectionClient, type ConnectionOptions,
  type ConnectionUpdate, type ConnectSession } from "./cloud-boot.ts"
import type { CloudConfig } from "./cloud-config.ts"
import { CloudViewerSession, type InvitedBrowser, type PendingPairing, type ViewerClient } from "./cloud-viewer-session.ts"
import type { PairingInvitation } from "./pairing.ts"
import type { CloudReadClient } from "./relay-reader.js"
import type { OpenedPairing } from "./pair.js"
import type { RecoverySession } from "./device-limit.js"
import { StatusCloudClient } from "./status-client.ts"
import { directCarriers, type CarrierClient, type DirectTry } from "./direct-carrier.ts"

export { chooseTransport, readCloudConfig, type CloudConfig } from "./cloud-config.ts"
export { pairViewer, pairViewerFromInvitation, type CloudConnection } from "./cloud-boot.ts"
export { cloudOnboardingMode, cloudViewerDeviceMetadata, pairingFragmentFromScan } from "./cloud-onboarding.ts"
export type { EnsuredSession, InvitedBrowser, PendingPairing } from "./cloud-viewer-session.ts"

// The target machine checks its own pairing and write permission. Older
// tokens can omit the capability the viewer bootstrap reads.
class PairedCloudClient extends StatusCloudClient {
  // These methods come through the JavaScript client mixin.
  declare start: ViewerClient["start"]
  declare whenReady: ViewerClient["whenReady"]

  constructor(options: Record<string, unknown>) {
    super({ ...options, allowWrites: true })
    // The one direct channel this page may have to each machine. The reader above knows nothing
    // of WebRTC; it is given the carrier here, and a build or a test without one reads over the
    // relay exactly as before (`cloud/direct-carrier.ts`).
    // Bind the direct-carrier facade onto the strict TypeScript StatusCloudClient.
    this.useDirectCarriers(directCarriers(this as unknown as CarrierClient))
  }
}

/** One machine as `CloudClient.machines()` lists it (`_machineRows`). */
export interface CloudMachine {
  id: string
  /** The machine's own name, e.g. "Studio Mac". */
  name?: string
  /** The name with its kind in front, e.g. "Mac 電腦 · Studio Mac". */
  label: string
  kind?: string
  observedAt: number | null
  freshness: "current" | "stale" | "unknown"
  pairing: "paired" | "not_paired" | "unknown"
  /** From this machine's encrypted descriptor, or null when not observed. */
  operationAllowed?: boolean | null
  /** Absent when this browser has no readable session inventory for the machine. */
  sessions?: number
  selectable: boolean
  autoSelectable: boolean
}

/** The connected client, as the gate and the seam use it. */
export interface CloudClientHandle extends CloudReadClient {
  enableClassicSessionView?(machine: string, session?: string | null): void
  disableClassicSessionView?(): void
  account: string | null
  deviceID: string | null
  /** The bounded receive log; an error receipt points to the row that names its machine. */
  readonly viewerEvents?: {
    record?(event: string, data: Record<string, unknown>, key?: string): unknown
    recordImmediately?(event: string, data: Record<string, unknown>): unknown
    snapshot(): {
      rows?: { n?: number; data?: { machine?: unknown; routed_machine?: unknown } }[]
    }
  }
  /**
   * Machines for which this client has verified and decrypted an authenticated
   * envelope. The copied client keeps this proof across its token renewals.
   */
  readonly viewerVerified?: ReadonlyMap<string, unknown>
  /** Clear an older negative pairing lookup after stronger capability evidence. */
  forgetMachinePairingAnswer?(machine: string): void
  /** Read and validate saved local keys independently of retained relay data. */
  restoreMachinePairing?(machine: string): Promise<void>
  machines(): Promise<{ machines: CloudMachine[]; syncing: boolean; retryAfterMs: number }>
  /**
   * What the last authenticated `orch/` snapshot of `machine` said it is, or
   * null when this browser has opened none — which is every machine it is not
   * paired with (`cloud-client.js`).
   */
  machineDescriptor?(machine: string): { machine?: { name?: string; platform?: string; commands?: string[]; operation_allowed?: unknown } } | null
  /**
   * What this page's own direct carrier to that machine is doing, for the dot
   * the machine's row draws (`carrier-state.ts`). It opens nothing.
   */
  carrierFacts?(machine: string): { known: boolean; supported: boolean; open: boolean }
  /** One direct attempt the person asked for (`DirectCarrier.tryNow`). */
  tryDirect?(machine: string): Promise<DirectTry>
  sameNetworkAvailable?(machine: string): boolean
  enableSameNetwork?(machine: string): Promise<void>
  /** A request with a stable id, answered on the encrypted machine channel. */
  _machineRequestAs?(
    request: string, machine: string, word: string, body: Record<string, unknown>, kind: "read" | "action", timeoutMs?: number,
    readOptions?: { signal?: AbortSignal; observeBotRead?: BotReadObservation["mark"]; probe?: boolean },
  ): Promise<unknown>
  /** Low-level encrypted command seam used by the original webhook binder. */
  _publishCommand(
    machine: string,
    type: string,
    body: Record<string, unknown>,
    envelopeClass: "ctl",
  ): Promise<unknown>
}

type ConnectedCloudClient = CloudClientHandle & ConnectionClient
export type CloudUpdate = ConnectionUpdate<ConnectedCloudClient>
export type CloudConnectionSession = ConnectSession<ConnectedCloudClient>

export function keepConnected(
  session: CloudConnectionSession,
  options: ConnectionOptions<ConnectedCloudClient> & { onState: (update: CloudUpdate) => void },
) {
  return keepViewerConnected(session, options)
}

export interface CloudSession {
  readonly account: string | null
  readonly deviceID: string | null
  /** Set when this browser is an invited browser rather than an account device. */
  readonly invited?: InvitedBrowser | null
  /** Keep what a browser invitation handed over (`cloud/browser-invite.ts`). */
  adoptInvitedBrowser?(result: import("./browser-invite.js").JoinResult): Promise<void>
  signInURL(): string
  now(): number
  startPairing(durable?: boolean): Promise<PendingPairing>
  acceptPairingInvitation(invitation: PairingInvitation, pending: PendingPairing): Promise<PendingPairing>
  claimPairing(pending: PendingPairing): Promise<OpenedPairing>
}

export type RecoverableCloudSession = CloudSession & RecoverySession & CloudConnectionSession

/** A page of its own, such as /admin, may override the sign-in return URL. */
export function newCloudSession(options: {
  config: CloudConfig
  deviceKind: string
  deviceName: string
  returnTo?: string
  onOperationsAccess?: (allowed: boolean) => void
}) {
  return new CloudViewerSession({ ...options, Client: PairedCloudClient, enableViewerRekey: true })
}

import type { AccountRosterStatus, MachineSource } from "../pages/devices/devices-model.ts"
import type { CloudPushClient } from "./cloud-push.ts"
import type { CloudClientHandle } from "./copied.ts"
import type { ownerDiagnostics } from "./health-owner/client.ts"
import type { OwnerDiagnosticsSource } from "./health-owner/source.ts"
import type { MachineManager } from "./machine-manager.ts"
import type { ProjectSyncSeam } from "./project-sync.ts"
import type { ScheduleFleet, ScheduleMachinePresence } from "./schedule-machines.ts"
import type { TerminalHost } from "./terminal-host.ts"
import type { TerminalCloudClient } from "./terminal-transport.ts"

export type DiagnosticsClearReason = Parameters<typeof ownerDiagnostics.clear>[0]
export type ActiveRosterStatus = Exclude<AccountRosterStatus, "idle">
export type SchedulePresenceAnswerer = () => Promise<readonly ScheduleMachinePresence[]>

export interface CloudRuntimeSinks {
  setAccountMachines(source: MachineSource | null): void
  setAccountRosterStatus(status: ActiveRosterStatus, retry?: (() => void) | null): void
  setMachineManager(manager: MachineManager | null): void
  setOwnerDiagnosticsSource(source: OwnerDiagnosticsSource | null): void
  clearOwnerDiagnostics(reason: DiagnosticsClearReason): void
  setProjectSyncSeam(seam: ProjectSyncSeam | null): void
  setTerminalHost(host: TerminalHost | null): void
  setCloudConnectionRetry(retry: (() => void) | null): void
  installCloudPush(options: { apiOrigin: string; connected: () => CloudPushClient }): () => void
  installScheduleWebhookManagement(options: {
    apiOrigin: string
    machineID: string
    connected: () => CloudClientHandle
  }): () => void
  answerSchedulePresence(ask: SchedulePresenceAnswerer | null): void
  publishScheduleFleet(fleet: ScheduleFleet | null): void
}

export interface TransportSeams {
  manager: MachineManager
  diagnosticsSource: OwnerDiagnosticsSource
  schedulePresence: SchedulePresenceAnswerer
}

export interface ConnectionAttachment {
  client: CloudClientHandle
  accountMachines: MachineSource
  projectSyncSeam: ProjectSyncSeam
  readerMachine?: string | null
}

export interface MachineSubscriptionOptions {
  machineID: string
  apiOrigin: string
  getClient: () => CloudClientHandle | null
}

function offlineError(): Error & { code: string } {
  return Object.assign(new Error("the cloud connection is not ready"), { code: "offline" })
}

/**
 * Owns CloudGate's generation-scoped runtime bridge seams.
 *
 * Account-wide push registration stays alive across same-account machine
 * switches, while per-machine schedule webhook management follows the chosen
 * machine independently. Connection, roster, push, and webhook generations
 * advance on teardown so stale async callbacks cannot overwrite active seams.
 */
export class CloudRuntimeController {
  private readonly sinks: CloudRuntimeSinks

  private connectionGeneration = 0
  private rosterGeneration = 0
  private pushGeneration = 0
  private webhookGeneration = 0

  private connected = false
  private transportInstalled = false
  private disposed = false

  private installedPushOrigin: string | null = null
  private installedWebhookOrigin: string | null = null
  private installedWebhookMachineID: string | null = null
  private uninstallCloudPush: (() => void) | null = null
  private uninstallScheduleWebhooks: (() => void) | null = null

  constructor(sinks: CloudRuntimeSinks) {
    this.sinks = sinks
  }

  currentConnectionGeneration(): number {
    return this.connectionGeneration
  }

  isCurrentConnection(generation: number): boolean {
    return !this.disposed && this.connected && this.connectionGeneration === generation
  }

  beginRosterRequest(): number | null {
    if (this.disposed) return null
    this.rosterGeneration += 1
    return this.rosterGeneration
  }

  isCurrentRosterRequest(generation: number | null): boolean {
    return generation !== null && !this.disposed && this.rosterGeneration === generation
  }

  invalidateRosterRequests(): void {
    this.rosterGeneration += 1
  }

  setRosterStatus(generation: number | null, status: ActiveRosterStatus, retry: (() => void) | null = null): boolean {
    if (this.disposed) return false
    if (generation !== null && !this.isCurrentRosterRequest(generation)) return false
    this.sinks.setAccountRosterStatus(status, retry)
    return true
  }

  installTransportSeams(seams: TransportSeams): void {
    this.disposed = false
    this.sinks.setMachineManager(seams.manager)
    this.sinks.setOwnerDiagnosticsSource(seams.diagnosticsSource)
    this.sinks.answerSchedulePresence(seams.schedulePresence)
    this.transportInstalled = true
  }

  clearTransportSeams(reason: DiagnosticsClearReason = "source_removed"): void {
    if (!this.transportInstalled) return
    this.transportInstalled = false
    this.sinks.setMachineManager(null)
    this.sinks.setOwnerDiagnosticsSource(null)
    this.sinks.clearOwnerDiagnostics(reason)
    this.sinks.answerSchedulePresence(null)
  }

  setRetry(retry: (() => void) | null): void {
    if (retry) this.disposed = false
    this.sinks.setCloudConnectionRetry(retry)
  }

  attachConnection(attachment: ConnectionAttachment): number {
    this.disposed = false
    this.connectionGeneration += 1
    this.connected = true
    this.sinks.setProjectSyncSeam(attachment.projectSyncSeam)
    this.sinks.setAccountMachines(attachment.accountMachines)
    if (attachment.readerMachine) {
      this.sinks.setTerminalHost({
        client: attachment.client as unknown as TerminalCloudClient,
        machine: attachment.readerMachine,
      })
    }
    return this.connectionGeneration
  }

  pointMachine(machineID: string, client: CloudClientHandle): void {
    if (this.disposed) return
    this.sinks.setTerminalHost({
      client: client as unknown as TerminalCloudClient,
      machine: machineID,
    })
  }

  ensureMachineSubscriptions(options: MachineSubscriptionOptions): void {
    if (this.disposed) return
    // Notifications belong to the signed-in account, not one machine: keep an
    // active push registration alive when switching machines on the same origin.
    if (this.uninstallCloudPush === null || this.installedPushOrigin !== options.apiOrigin) {
      this.teardownCloudPush()
      const boundPush = ++this.pushGeneration
      this.installedPushOrigin = options.apiOrigin
      this.uninstallCloudPush = this.sinks.installCloudPush({
        apiOrigin: options.apiOrigin,
        connected: () => {
          if (this.disposed || this.pushGeneration !== boundPush) throw offlineError()
          const active = options.getClient()
          if (!active) throw offlineError()
          return active as unknown as CloudPushClient
        },
      })
    }

    // Schedule webhook management tracks the explicitly chosen machine rather
    // than transient fleet reader repoints.
    if (
      this.uninstallScheduleWebhooks === null ||
      this.installedWebhookOrigin !== options.apiOrigin ||
      this.installedWebhookMachineID !== options.machineID
    ) {
      this.teardownScheduleWebhooks()
      const boundWebhook = ++this.webhookGeneration
      this.installedWebhookOrigin = options.apiOrigin
      this.installedWebhookMachineID = options.machineID
      this.uninstallScheduleWebhooks = this.sinks.installScheduleWebhookManagement({
        apiOrigin: options.apiOrigin,
        machineID: options.machineID,
        connected: () => {
          if (this.disposed || this.webhookGeneration !== boundWebhook) throw offlineError()
          const active = options.getClient()
          if (!active) throw offlineError()
          return active
        },
      })
    }
  }

  suspendTerminalHost(): void {
    this.sinks.setTerminalHost(null)
  }

  invalidateAuth(reason: DiagnosticsClearReason): void {
    this.rosterGeneration += 1
    this.teardownScheduleWebhooks()
    this.teardownCloudPush()
    this.sinks.clearOwnerDiagnostics(reason)
  }

  publishFleet(fleet: ScheduleFleet | null): void {
    if (this.disposed && fleet !== null) return
    this.sinks.publishScheduleFleet(fleet)
  }

  clearConnection(): void {
    this.connectionGeneration += 1
    this.rosterGeneration += 1
    this.connected = false
    this.sinks.setCloudConnectionRetry(null)
    this.sinks.setTerminalHost(null)
  }

  dispose(): void {
    if (this.disposed) return
    this.disposed = true
    this.connectionGeneration += 1
    this.rosterGeneration += 1
    this.connected = false
    this.teardownScheduleWebhooks()
    this.teardownCloudPush()
    this.sinks.setAccountMachines(null)
    this.sinks.setProjectSyncSeam(null)
    this.sinks.setTerminalHost(null)
    this.sinks.setCloudConnectionRetry(null)
    this.sinks.publishScheduleFleet(null)
    this.clearTransportSeams("source_removed")
  }

  private teardownCloudPush(): void {
    this.pushGeneration += 1
    this.installedPushOrigin = null
    this.uninstallCloudPush?.()
    this.uninstallCloudPush = null
  }

  private teardownScheduleWebhooks(): void {
    this.webhookGeneration += 1
    this.installedWebhookOrigin = null
    this.installedWebhookMachineID = null
    this.uninstallScheduleWebhooks?.()
    this.uninstallScheduleWebhooks = null
  }
}

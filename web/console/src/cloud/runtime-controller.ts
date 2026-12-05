import type { AccountRosterStatus, MachineSource } from "../legacy/devices-bridge.ts"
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
  reinstall: boolean
  getClient: () => CloudClientHandle | null
}

export interface CloudRuntimeSnapshot {
  connectionGeneration: number
  machineGeneration: number
  rosterGeneration: number
  activeMachineID: string | null
  connected: boolean
  transportInstalled: boolean
  subscriptionsInstalled: boolean
  disposed: boolean
}

function offlineError(): Error & { code: string } {
  return Object.assign(new Error("the cloud connection is not ready"), { code: "offline" })
}

/**
 * Owns CloudGate's generation-scoped runtime bridge seams.
 *
 * Every connection renewal, machine switch, or gate unmount advances its
 * generation token so late async callbacks cannot overwrite active global
 * bridge seams or leak subscriptions across machines.
 */
export class CloudRuntimeController {
  private readonly sinks: CloudRuntimeSinks
  private readonly listeners = new Set<(snapshot: CloudRuntimeSnapshot) => void>()

  private connectionGeneration = 0
  private machineGeneration = 0
  private subscriptionGeneration = 0
  private rosterGeneration = 0
  private activeMachineID: string | null = null
  private connected = false
  private transportInstalled = false
  private disposed = false

  private uninstallCloudPush: (() => void) | null = null
  private uninstallScheduleWebhooks: (() => void) | null = null

  constructor(sinks: CloudRuntimeSinks) {
    this.sinks = sinks
  }

  getSnapshot(): CloudRuntimeSnapshot {
    return {
      connectionGeneration: this.connectionGeneration,
      machineGeneration: this.machineGeneration,
      rosterGeneration: this.rosterGeneration,
      activeMachineID: this.activeMachineID,
      connected: this.connected,
      transportInstalled: this.transportInstalled,
      subscriptionsInstalled: this.uninstallScheduleWebhooks !== null || this.uninstallCloudPush !== null,
      disposed: this.disposed,
    }
  }

  subscribe(listener: (snapshot: CloudRuntimeSnapshot) => void): () => void {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  private emit(): void {
    if (this.listeners.size === 0) return
    const snapshot = this.getSnapshot()
    for (const listener of [...this.listeners]) listener(snapshot)
  }

  isCurrentConnection(generation: number): boolean {
    return !this.disposed && this.connected && this.connectionGeneration === generation
  }

  isCurrentMachine(generation: number): boolean {
    return !this.disposed && this.machineGeneration === generation
  }

  guardConnection<T>(generation: number, fn: () => T): T | undefined {
    if (!this.isCurrentConnection(generation)) return undefined
    return fn()
  }

  guardMachine<T>(generation: number, fn: () => T): T | undefined {
    if (!this.isCurrentMachine(generation)) return undefined
    return fn()
  }

  beginRosterRequest(): number {
    this.disposed = false
    this.rosterGeneration += 1
    this.emit()
    return this.rosterGeneration
  }

  isCurrentRosterRequest(generation: number): boolean {
    return !this.disposed && this.rosterGeneration === generation
  }

  invalidateRosterRequests(): void {
    this.rosterGeneration += 1
    this.emit()
  }

  setRosterStatus(generation: number | null, status: ActiveRosterStatus, retry: (() => void) | null = null): boolean {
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
    this.emit()
  }

  clearTransportSeams(reason: DiagnosticsClearReason = "source_removed"): void {
    if (!this.transportInstalled) return
    this.transportInstalled = false
    this.sinks.setMachineManager(null)
    this.sinks.setOwnerDiagnosticsSource(null)
    this.sinks.clearOwnerDiagnostics(reason)
    this.sinks.answerSchedulePresence(null)
    this.emit()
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
      this.activeMachineID = attachment.readerMachine
      this.sinks.setTerminalHost({
        client: attachment.client as unknown as TerminalCloudClient,
        machine: attachment.readerMachine,
      })
    }
    this.emit()
    return this.connectionGeneration
  }

  pointMachine(machineID: string, client: CloudClientHandle): number {
    this.disposed = false
    this.machineGeneration += 1
    this.activeMachineID = machineID
    this.sinks.setTerminalHost({
      client: client as unknown as TerminalCloudClient,
      machine: machineID,
    })
    this.emit()
    return this.machineGeneration
  }

  ensureMachineSubscriptions(options: MachineSubscriptionOptions): void {
    if (!options.reinstall && this.uninstallScheduleWebhooks !== null) return
    this.teardownMachineSubscriptions()
    this.disposed = false
    const boundSubscription = ++this.subscriptionGeneration
    const liveClient = (): CloudClientHandle => {
      if (this.disposed || this.subscriptionGeneration !== boundSubscription) {
        throw offlineError()
      }
      const active = options.getClient()
      if (!active) throw offlineError()
      return active
    }
    this.uninstallCloudPush = this.sinks.installCloudPush({
      apiOrigin: options.apiOrigin,
      connected: () => liveClient() as unknown as CloudPushClient,
    })
    this.uninstallScheduleWebhooks = this.sinks.installScheduleWebhookManagement({
      apiOrigin: options.apiOrigin,
      machineID: options.machineID,
      connected: liveClient,
    })
    this.emit()
  }

  suspendTerminalHost(): void {
    this.sinks.setTerminalHost(null)
  }

  clearDiagnostics(reason: DiagnosticsClearReason): void {
    this.sinks.clearOwnerDiagnostics(reason)
  }

  publishFleet(fleet: ScheduleFleet | null): void {
    this.sinks.publishScheduleFleet(fleet)
  }

  clearConnection(): void {
    this.connectionGeneration += 1
    this.connected = false
    this.sinks.setCloudConnectionRetry(null)
    this.sinks.setTerminalHost(null)
    this.emit()
  }

  dispose(): void {
    this.disposed = true
    this.connectionGeneration += 1
    this.machineGeneration += 1
    this.subscriptionGeneration += 1
    this.rosterGeneration += 1
    this.connected = false
    this.activeMachineID = null
    this.teardownMachineSubscriptions()
    this.sinks.setAccountMachines(null)
    this.sinks.setProjectSyncSeam(null)
    this.sinks.setTerminalHost(null)
    this.sinks.setCloudConnectionRetry(null)
    this.sinks.publishScheduleFleet(null)
    this.clearTransportSeams("source_removed")
    this.emit()
  }

  private teardownMachineSubscriptions(): void {
    this.uninstallScheduleWebhooks?.()
    this.uninstallScheduleWebhooks = null
    this.uninstallCloudPush?.()
    this.uninstallCloudPush = null
  }
}

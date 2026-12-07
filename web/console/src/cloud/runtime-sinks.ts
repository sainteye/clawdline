import { setAccountMachines, setAccountRosterStatus } from "../pages/devices/devices-model.js"
import { installCloudPush } from "./cloud-push.js"
import { ownerDiagnostics } from "./health-owner/client.js"
import { setOwnerDiagnosticsSource } from "./health-owner/source.js"
import { setCloudConnectionRetry } from "./install.js"
import { setMachineManager } from "./machine-manager.js"
import { setProjectSyncSeam } from "./project-sync.js"
import { answerSchedulePresence, publishScheduleFleet } from "./schedule-machines.js"
import { installScheduleWebhookManagement } from "./schedule-webhooks.js"
import { setTerminalHost } from "./terminal-host.js"
import type { CloudRuntimeSinks } from "./runtime-controller.ts"

export function browserCloudRuntimeSinks(): CloudRuntimeSinks {
  return {
    setAccountMachines,
    setAccountRosterStatus,
    setMachineManager,
    setOwnerDiagnosticsSource,
    clearOwnerDiagnostics: (reason) => ownerDiagnostics.clear(reason),
    setProjectSyncSeam,
    setTerminalHost,
    setCloudConnectionRetry,
    installCloudPush,
    installScheduleWebhookManagement,
    answerSchedulePresence,
    publishScheduleFleet,
  }
}

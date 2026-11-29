import { useRead } from "../../reads/hooks.js"
import { useCloudAccount } from "../../cloud/account-context.js"
import { readTerminalPermissionDevice } from "../../cloud/terminal-permission.js"
import { nextWord } from "../../next-strings.js"

type State = "loading" | "send" | "missing" | "failed"

/** Terminal access follows sign-in, each machine's pairing and its Cloud command switch. */
export function CloudTerminalPermission({ shown }: { shown: boolean }) {
  const account = useCloudAccount()
  const read = useRead(shown && account ? JSON.stringify([account.apiOrigin, account.deviceID]) : null,
    () => readTerminalPermissionDevice(account!.apiOrigin, account!.deviceID))
  const error = read.error
  const state: State = read.status === "ready" ? "send" : read.status !== "failed" ? "loading" :
    error instanceof Error && error.message === "device_unavailable" ? "missing" : "failed"

  if (!account || !shown) return null
  const status = state === "send" ? "cloudTerminalDefaultSend" :
    state === "missing" ? "cloudTerminalPermissionDeviceMissing" :
    state === "failed" ? "cloudTerminalPermissionConnectionFailed" : "cloudTerminalDefaultLoading"
  return <section className="signed-in cloud-terminal-permission" aria-labelledby="cloud-terminal-permission-title">
    <h2 id="cloud-terminal-permission-title">{nextWord("cloudTerminalPermissionTitle")}</h2>
    <p className="device-help">{nextWord("cloudTerminalDefaultHelp")}</p>
    <p className="devices-status" role="status" aria-live="polite">{nextWord(status)}</p>
  </section>
}

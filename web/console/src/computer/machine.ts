import { useEffect, useState } from "react"
import { apiClient, captureApiTarget } from "../api-client.js"
import { onMachineChanged } from "../cloud/machine-switch.js"
import { terminalHost } from "../cloud/terminal-host.js"
import type { ApiTransport } from "@clawdline/core"
import type { SourceClient } from "../project-assistants/client.js"
import type { ComputerFetch } from "./api.js"

export function captureComputerMachine() {
  const target = captureApiTarget()
  return { ...target, remote: target.mode === "cloud" }
}

export function useComputerMachine() {
  const [machine, setMachine] = useState(captureComputerMachine)
  useEffect(() => {
    const rebind = () => setMachine(captureComputerMachine())
    const unsubscribe = onMachineChanged(rebind)
    if (!machine.current()) rebind()
    return unsubscribe
  }, [machine])
  return machine
}

type BotSource = Pick<SourceClient, "machineID" | "browserRemote" | "current">

function wrongMachine(): Response {
  return Response.json({ ok: false, code: "computer_wrong_machine" }, { status: 409 })
}

function unreachableComputer(): Response {
  return Response.json({ ok: false, code: "computer_unreachable" }, { status: 503 })
}

export function botComputerFetch(machineID: string, source: BotSource | undefined): ComputerFetch {
  const target = captureApiTarget()
  const local = target.mode === "local" && source?.browserRemote !== true
  let pinned: Promise<ApiTransport> | undefined

  return async (path, init) => {
    if (!source || !machineID || source.machineID !== machineID) return wrongMachine()
    if (local) return target.current() && source.current?.() !== false ? target.fetch(path, init) : wrongMachine()
    // There is no viewer to bind to while the Cloud connection renews.
    const viewer = terminalHost()?.client
    if (!apiClient.isCloud() || !viewer?.deviceID || !("account" in viewer) || !viewer.account) return unreachableComputer()
    if (source.current?.() === false) return wrongMachine()
    const transport = await (pinned ??= apiClient.forMachine(machineID))
    if (source.current?.() === false) return wrongMachine()
    const captured = transport.captureTarget()
    return captured.current() ? captured.fetch(path, init) : unreachableComputer()
  }
}

import { useEffect, useState } from "react"
import { apiClient, captureApiTarget } from "../api-client.js"
import { onMachineChanged } from "../cloud/machine-switch.js"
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

export function botComputerFetch(machineID: string, source: BotSource | undefined): ComputerFetch {
  const target = captureApiTarget()
  const local = target.mode === "local" && source?.browserRemote !== true
  let pinned: Promise<ApiTransport> | undefined

  return async (path, init) => {
    if (!source || !machineID || source.machineID !== machineID || source.current?.() === false) {
      return wrongMachine()
    }
    if (local) return target.current() ? target.fetch(path, init) : wrongMachine()
    // A remote Bot must never fall through to requests on the local computer.
    if (!pinned && !apiClient.isCloud()) {
      return Response.json({ ok: false, code: "computer_unreachable" }, { status: 503 })
    }
    const transport = await (pinned ??= apiClient.forMachine(machineID))
    if (source.current?.() === false) return wrongMachine()
    const captured = transport.captureTarget()
    return captured.current() ? captured.fetch(path, init)
      : Response.json({ ok: false, code: "computer_unreachable" }, { status: 503 })
  }
}

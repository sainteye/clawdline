import { useEffect, useState } from "react"
import { CARRY_TABLE } from "../cloud/carry.js"
import { captureMachineFetch } from "../cloud/install.js"
import { currentCloudMachineID, onMachineChanged } from "../cloud/machine-switch.js"
import type { CloudReadClient, RelayReader } from "../cloud/relay-reader.js"
import { terminalHost } from "../cloud/terminal-host.js"
import type { SourceClient } from "../project-assistants/client.js"
import type { ComputerFetch } from "./api.js"

export function captureComputerMachine() {
  return { ...captureMachineFetch(), remote: currentCloudMachineID() !== null }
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

async function computerRelay(machineID: string): Promise<RelayReader> {
  const [{ RelayReader }, { RelayWriter, writeRoute }] = await Promise.all([
    import("../cloud/relay-reader.js"), import("../cloud/relay-writer.js"),
  ])
  const pinned = new RelayReader(machineID, { carry: CARRY_TABLE })
  const writer = new RelayWriter(pinned.writeHost)
  pinned.carryWrites({
    route: (method, pathname) => pathname.startsWith("/v1/computer/") ? writeRoute(method, pathname) : null,
    answer: (route, method, url, options) => writer.answer(route, method, url, options),
  })
  return pinned
}

export function botComputerFetch(machineID: string, source: BotSource | undefined): ComputerFetch {
  const local = source?.browserRemote !== true && currentCloudMachineID() === null ? captureMachineFetch() : null
  let attached: CloudReadClient | null = null
  let pinned: Promise<RelayReader> | null = null

  return async (path, init) => {
    if (!source || !machineID || source.machineID !== machineID || source.current?.() === false) {
      return Response.json({ ok: false, code: "computer_wrong_machine" }, { status: 409 })
    }
    if (local) {
      if (!local.current()) return Response.json({ ok: false, code: "computer_wrong_machine" }, { status: 409 })
      return local.fetch(path, init)
    }
    // Cloud's authenticated connection spans paired machines. Install a private
    // relay reader pinned to the Bot's machine, like dashboardFetch does for reads.
    const reader = await (pinned ??= computerRelay(machineID))
    const client = terminalHost()?.client as CloudReadClient | undefined
    if (source.current?.() === false) return Response.json({ ok: false, code: "computer_wrong_machine" }, { status: 409 })
    if (!client?.deviceID || (attached && (attached.deviceID !== client.deviceID || attached.account !== client.account))) {
      return Response.json({ ok: false, code: "computer_unreachable" }, { status: 503 })
    }
    if (client !== attached) {
      reader.attach(client)
      attached = client
    }
    return reader.fetch(path, init)
  }
}

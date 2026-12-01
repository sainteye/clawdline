import { useMemo, useRef, type MutableRefObject } from "react"
import type { CloudReadClient } from "../../cloud/relay-reader.js"
import { dashboardFetch } from "../../cloud/dashboard-reader.js"
import type { CloudMachine } from "../../cloud/copied.js"
import { identityOf } from "../../reads/hooks.js"
import type { MachineStatsTarget } from "./model.js"

type MachineListLike = { phase: "ready"; machines: readonly CloudMachine[] } | { phase: string }

/** Builds stable per-machine relay fetchers for paired machines without bloating CloudGate. */
export function useConsoleMachines(
  shown: MachineListLike,
  clientRef: MutableRefObject<CloudReadClient | null>,
): {
  quickMachines: readonly CloudMachine[]
  refusalStatsMachines: readonly MachineStatsTarget[]
} {
  const fetchers = useRef(new Map<string, typeof fetch>())
  const quickMachines = shown.phase === "ready" && "machines" in shown
    ? shown.machines.filter((machine) => machine.selectable)
    : []
  const clientKey = identityOf(clientRef.current)
  const refusalStatsMachines = useMemo(() => {
    if (shown.phase !== "ready" || !("machines" in shown)) return []
    return shown.machines
      .filter((machine) => machine.pairing === "paired")
      .map((machine) => {
        let readStats = fetchers.current.get(machine.id)
        if (!readStats) {
          readStats = dashboardFetch(machine.id, () => clientRef.current)
          fetchers.current.set(machine.id, readStats)
        }
        return {
          id: machine.id,
          name: machine.name || machine.label || machine.id,
          online: machine.freshness !== "stale",
          clientKey,
          readStats,
        }
      })
  }, [shown, clientRef, clientKey])
  return { quickMachines, refusalStatsMachines }
}

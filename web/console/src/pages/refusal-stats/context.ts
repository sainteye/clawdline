import { createContext } from "react"
import type { MachineStatsTarget } from "./model.js"
export { sidebarPageTitle } from "./sidebar.js"
export type { MachineStatsTarget }

/** Paired machines provided by CloudGate; null when running against a single local daemon. */
export const RefusalStatsMachinesContext = createContext<readonly MachineStatsTarget[] | null>(null)

import { useEffect, useState } from "react"
import type { SessionRow } from "@clawdline/contract"
import { apiClient } from "../api-client.js"
import { MachineDashboard, type DashboardSource } from "./MachineDashboard.js"
import { registerMachineDashboardOpener, type MachineDashboardPane } from "./dashboard-trigger.js"

export function MachineDashboardHost({
  open,
  openExternal,
  onRequestOpen,
  onClose,
  source,
  fallbackSessions,
  onClawdfather,
}: {
  open: boolean
  openExternal?: () => void
  onRequestOpen: () => void
  onClose: () => void
  source?: DashboardSource | null
  fallbackSessions: readonly SessionRow[]
  onClawdfather: (id: string | null) => void
}) {
  const storageAvailable = apiClient.capabilities().supportsLocalStorage()
  const [pane, setPane] = useState<MachineDashboardPane>("resources")

  useEffect(() => registerMachineDashboardOpener((nextPane) => {
    setPane(nextPane === "storage" && !storageAvailable ? "resources" : nextPane)
    if (openExternal) openExternal()
    else onRequestOpen()
  }), [openExternal, onRequestOpen, storageAvailable])

  if (!open) return null
  return (
    <MachineDashboard
      key={source?.ownerScope ?? "local"}
      pane={pane}
      onPaneChange={setPane}
      storageAvailable={storageAvailable}
      apiFetch={source?.apiFetch}
      sessions={source?.sessions ?? fallbackSessions}
      readUsage={source?.readUsage}
      machineName={source?.name}
      onClose={() => {
        setPane("resources")
        onClose()
      }}
      onClawdfather={(id) => {
        setPane("resources")
        onClawdfather(id)
      }}
    />
  )
}

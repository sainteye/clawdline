import { Suspense, useState } from "react"
import { OPEN_DOCUMENTS, OPEN_NEW_WORK_ITEM, OPEN_WORK_ITEM } from "../bus/channels.js"
import { useChannel } from "../bus/use-channel.js"
import { ModuleLoadBoundary } from "../ModuleRecovery.js"
import type { PageModule } from "./types.js"

/**
 * Mounts lazy page modules on first visit or when woken by a cross-page action
 * (Board modal or Session documents), keeping visited pages mounted while
 * hidden so in-flight state survives page switches.
 */
export function LazyPageOutlet({
  activePage,
  modules,
  knowsHere,
  onSessions,
}: {
  activePage: string
  modules: Record<string, PageModule>
  knowsHere: (id: string) => boolean
  onSessions: () => void
}) {
  const [mountedIds, setMountedIds] = useState<string[]>(() => (activePage in modules ? [activePage] : []))
  const ensure = (id: string) => {
    if (!(id in modules)) return
    setMountedIds((prev) => (prev.includes(id) ? prev : [...prev, id]))
  }
  if (activePage in modules && !mountedIds.includes(activePage)) {
    setMountedIds((prev) => (prev.includes(activePage) ? prev : [...prev, activePage]))
  }
  useChannel(OPEN_NEW_WORK_ITEM, () => ensure("work"))
  useChannel(OPEN_WORK_ITEM, () => ensure("work"))
  useChannel(OPEN_DOCUMENTS, () => ensure("documents"))

  const effective = activePage in modules && !mountedIds.includes(activePage)
    ? [...mountedIds, activePage]
    : mountedIds

  return (
    <>
      {effective.map((id) => {
        const mod = modules[id]
        if (!mod) return null
        const shown = activePage === id && knowsHere(id)
        const PageComponent = mod.Component
        return (
          <ModuleLoadBoundary key={id} shown={shown} onSessions={onSessions}>
            <Suspense fallback={null}>
              <PageComponent shown={shown} />
            </Suspense>
          </ModuleLoadBoundary>
        )
      })}
    </>
  )
}

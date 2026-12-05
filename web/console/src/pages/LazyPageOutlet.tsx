import { Suspense, useEffect, useRef, useState } from "react"
import { DOCUMENTS_REQUEST_WAITING, WORK_INTENT_WAITING } from "../bus/channels.js"
import { useChannel } from "../bus/use-channel.js"
import { ModuleLoadBoundary } from "../ModuleRecovery.js"
import { requestPage } from "../overlays/index.js"
import { clearDocumentsIntent, clearWorkIntent, installLazyIntentMailboxes } from "./lazy-intents.js"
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
  installLazyIntentMailboxes()
  const [mountedIds, setMountedIds] = useState<string[]>(() => (activePage in modules ? [activePage] : []))
  const failedIdsRef = useRef<Set<string>>(new Set())
  const ensure = (id: string) => {
    if (!(id in modules)) return
    setMountedIds((prev) => (prev.includes(id) ? prev : [...prev, id]))
  }
  if (activePage in modules && !mountedIds.includes(activePage)) {
    setMountedIds((prev) => (prev.includes(activePage) ? prev : [...prev, activePage]))
  }

  // Navigating to any page other than Documents while its lazy chunk is still
  // loading withdraws the unclaimed request so the late chunk cannot hijack the route.
  useEffect(() => {
    if (activePage !== "documents") clearDocumentsIntent()
  }, [activePage])

  useChannel(WORK_INTENT_WAITING, () => {
    if (failedIdsRef.current.has("work")) {
      clearWorkIntent()
      requestPage({ page: "work", hash: false })
      return
    }
    ensure("work")
  })
  useChannel(DOCUMENTS_REQUEST_WAITING, () => {
    if (failedIdsRef.current.has("documents")) clearDocumentsIntent()
    ensure("documents")
    requestPage({ page: "documents", hash: false })
  })

  const handleLoadError = (id: string, shown: boolean) => {
    failedIdsRef.current.add(id)
    if (id === "work") {
      clearWorkIntent()
      if (!shown) requestPage({ page: "work", hash: false })
    } else if (id === "documents") {
      clearDocumentsIntent()
      if (!shown) requestPage({ page: "documents", hash: false })
    }
  }

  return (
    <>
      {mountedIds.map((id) => {
        const mod = modules[id]
        if (!mod) return null
        const shown = activePage === id && knowsHere(id)
        const PageComponent = mod.Component
        return (
          <ModuleLoadBoundary
            key={id}
            shown={shown}
            onSessions={onSessions}
            onLoadError={() => handleLoadError(id, shown)}
          >
            <Suspense fallback={null}>
              <PageComponent shown={shown} />
            </Suspense>
          </ModuleLoadBoundary>
        )
      })}
    </>
  )
}

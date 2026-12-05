import { Suspense, useEffect, useRef, useState } from "react"
import { DOCUMENTS_REQUEST_WAITING, WORK_INTENT_WAITING } from "../bus/channels.js"
import { useChannel } from "../bus/use-channel.js"
import { ModuleLoadBoundary } from "../ModuleRecovery.js"
import { requestPage } from "../overlays/index.js"
import {
  clearDocumentsIntent,
  clearWorkIntent,
  hasPendingDocumentsIntent,
  installLazyIntentMailboxes,
  syncLazyIntentScope,
} from "./lazy-intents.js"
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
  scope = "local",
}: {
  activePage: string
  modules: Record<string, PageModule>
  knowsHere: (id: string) => boolean
  onSessions: () => void
  scope?: string
}) {
  installLazyIntentMailboxes()
  syncLazyIntentScope(scope)
  const [mountedIds, setMountedIds] = useState<string[]>(() => (activePage in modules ? [activePage] : []))
  const failedIdsRef = useRef<Set<string>>(new Set())
  const prevPageRef = useRef<string | null>(null)
  const ensure = (id: string) => {
    if (!(id in modules)) return
    setMountedIds((prev) => (prev.includes(id) ? prev : [...prev, id]))
  }
  if (activePage in modules && !mountedIds.includes(activePage)) {
    setMountedIds((prev) => (prev.includes(activePage) ? prev : [...prev, activePage]))
  }

  // On initial mount, honor any pre-mount documents intent instead of wiping it.
  // On subsequent route changes away from Documents, withdraw an unclaimed request
  // so a slow chunk cannot hijack the route later.
  useEffect(() => {
    if (prevPageRef.current === null) {
      prevPageRef.current = activePage
      if (activePage !== "documents" && hasPendingDocumentsIntent()) {
        if (!knowsHere("documents") || failedIdsRef.current.has("documents")) {
          clearDocumentsIntent()
          return
        }
        ensure("documents")
        requestPage({ page: "documents", hash: false })
      }
      return
    }
    if (prevPageRef.current !== activePage) {
      prevPageRef.current = activePage
      if (activePage !== "documents") clearDocumentsIntent()
    }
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
    if (!knowsHere("documents") || failedIdsRef.current.has("documents")) {
      clearDocumentsIntent()
      return
    }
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

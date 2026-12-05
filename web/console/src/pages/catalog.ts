import { lazy, type ComponentType } from "react"
import type { PageMeta, PageModule } from "./types.js"

type PageImport = () => Promise<{ page: PageModule }>

interface LazyPageDescriptor extends PageMeta {
  load: PageImport
}

const LAZY_PAGE_DESCRIPTORS: readonly LazyPageDescriptor[] = [
  { id: "squad", load: () => import("./Squad.js") },
  { id: "archive", requiresApiLevel: 1, load: () => import("./archive.js") },
  { id: "devices", load: () => import("./devices.js") },
  { id: "documents", load: () => import("./documents.js") },
  { id: "notifications", load: () => import("./notifications.js") },
  { id: "ops", load: () => import("./ops.js") },
  { id: "plan", load: () => import("./plan.js") },
  { id: "playbook", requiresApiLevel: 1, load: () => import("./playbook.js") },
  { id: "projects", load: () => import("./projects.js") },
  { id: "refusal-stats", load: () => import("./refusal-stats.js") },
  { id: "settings", load: () => import("./settings.js") },
  { id: "slow-requests", load: () => import("./slow-requests.js") },
  { id: "transparency", load: () => import("./transparency.js") },
  { id: "usage", requiresApiLevel: 22, load: () => import("./usage.js") },
  { id: "voice-assistant", requiresApiLevel: 56, load: () => import("./voice-assistant.js") },
  { id: "work", load: () => import("./work.js") },
]

const NOOP_PAGE: ComponentType<{ shown: boolean }> = () => null

function lazyPage(load: PageImport): ComponentType<{ shown: boolean }> {
  return lazy(() => load().then((mod) => ({ default: mod.page.Component })))
}

/**
 * Eager page metadata paired with on-demand lazy components so initial console
 * boot downloads only the active shell and loads secondary pages on first use.
 */
export const PAGE_MODULES: Record<string, PageModule> = {
  ...Object.fromEntries(
    LAZY_PAGE_DESCRIPTORS.map(({ id, drawer, requiresApiLevel, load }) => [
      id,
      {
        id,
        ...(drawer === undefined ? {} : { drawer }),
        ...(requiresApiLevel === undefined ? {} : { requiresApiLevel }),
        Component: lazyPage(load),
      },
    ]),
  ),
  "project-assistants": {
    id: "project-assistants",
    drawer: false,
    Component: NOOP_PAGE,
  },
}

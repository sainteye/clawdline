import { isBotFragment } from "../project-assistants/bot-destination.ts"

/** Accept only this console's own address from its service worker. */
export function notificationAddress(raw: unknown, here: string): string | null {
  if (typeof raw !== "string") return null
  try {
    const target = new URL(raw, here)
    const current = new URL(here)
    if (target.origin !== current.origin || target.pathname !== current.pathname || !target.hash) return null
    return target.href
  } catch {
    return null
  }
}

export interface NotificationNavigationScope {
  location: Pick<Location, "href" | "assign">
  history?: Pick<History, "state" | "replaceState">
}

/**
 * Apply a notification destination received from the service worker.
 *
 * - If the Bots overlay already owns the history stack (`paView`) and the tap
 *   targets a Bot, replace the URL in place and notify via `onInPlace` so we do
 *   not push a `history.state = null` entry that breaks Bots Back/Close.
 * - If the window is already at the exact same address, `location.assign` would
 *   be a no-op with no `hashchange`; call `onInPlace` so repeated taps still work.
 */
export function navigateFromNotification(
  raw: unknown,
  scope: NotificationNavigationScope,
  onInPlace?: (hash: string) => void,
): boolean {
  const address = notificationAddress(raw, scope.location.href)
  if (!address) return false
  const hash = new URL(address).hash
  const botsHistoryOwned =
    !!scope.history &&
    typeof (scope.history.state as { paView?: unknown } | null)?.paView === "string"
  if (botsHistoryOwned && isBotFragment(hash)) {
    try {
      scope.history!.replaceState(scope.history!.state, "", address)
    } catch {
      scope.location.assign(address)
      return true
    }
    onInPlace?.(hash)
    return true
  }
  if (scope.location.href === address) {
    onInPlace?.(hash)
    return true
  }
  scope.location.assign(address)
  return true
}

type WorkerBus = Pick<ServiceWorkerContainer, "addEventListener" | "removeEventListener">

let activeWorker: WorkerBus | null = null
let activeListener: ((event: MessageEvent) => void) | null = null
let activeCount = 0
let activeNotify: ((hash: string) => void) | undefined

/**
 * Ref-counted binding for service worker `navigate` messages so both CloudGate
 * (before App mounts) and App (local or Cloud) receive taps without duplicates.
 */
export function bindServiceWorkerNavigation(
  worker: WorkerBus | undefined,
  onInPlace?: (hash: string) => void,
): () => void {
  if (!worker) return () => {}
  activeNotify = onInPlace
  if (activeCount === 0 || activeWorker !== worker) {
    if (activeWorker && activeListener) activeWorker.removeEventListener("message", activeListener)
    activeWorker = worker
    activeListener = (event: MessageEvent) => {
      if (event.data?.type !== "navigate") return
      navigateFromNotification(event.data.url, { location, history }, activeNotify)
    }
    worker.addEventListener("message", activeListener)
  }
  activeCount++
  let released = false
  return () => {
    if (released) return
    released = true
    activeCount = Math.max(0, activeCount - 1)
    if (activeCount === 0 && activeWorker && activeListener) {
      activeWorker.removeEventListener("message", activeListener)
      activeWorker = null
      activeListener = null
      activeNotify = undefined
    }
  }
}

/** Combine service worker navigation with a window `hashchange` listener in one teardown. */
export function bindNotificationNavigation(
  worker: WorkerBus | undefined,
  onInPlace: (hash: string) => void,
  onHashChange: () => void,
): () => void {
  const stopWorker = bindServiceWorkerNavigation(worker, onInPlace)
  window.addEventListener("hashchange", onHashChange)
  return () => {
    stopWorker()
    window.removeEventListener("hashchange", onHashChange)
  }
}

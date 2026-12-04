import {errorCode} from "./client.ts"

// A failed catalog read is often a phone briefly losing its Cloud connection.
// Without a retry every Project heading stays "Project", with no mark, until the
// roster is reopened (capacity console.bot_project_catalog_retry_seconds).
export const projectCatalogRetry = {firstMs: 5_000, ceilingMs: 60_000}
// Answers that a repeat cannot change: the source refused this reader or this catalog.
const finalCatalogFailures: ReadonlySet<string> = new Set(["pa_capacity_full", "pa_scope_denied", "pa_revoked", "pa_invalid"])

export function catalogFailureIsFinal(error: unknown) {
  return finalCatalogFailures.has(errorCode(error))
}

type Visibility = EventTarget & {visibilityState: string}
export type RetryWake = (listener: () => void) => () => void

function pause(ms: number, signal: AbortSignal, visibility?: Visibility, wake?: RetryWake) {
  return new Promise<boolean>(resolve => {
    let timer: ReturnType<typeof setTimeout> | undefined
    let stopWake: (() => void) | undefined
    const done = (woken: boolean) => {
      if (timer) clearTimeout(timer)
      stopWake?.()
      signal.removeEventListener("abort", onAbort)
      visibility?.removeEventListener("visibilitychange", shown)
      resolve(woken)
    }
    const onAbort = () => done(false)
    // A hidden page asks again only once it is shown.
    const shown = () => {if (visibility?.visibilityState !== "hidden") done(false)}
    const onWake = () => {
      if (visibility?.visibilityState === "hidden") {
        if (timer) {clearTimeout(timer); timer = undefined}
        visibility.addEventListener("visibilitychange", shown)
        return
      }
      done(true)
    }
    signal.addEventListener("abort", onAbort, {once: true})
    stopWake = wake?.(onWake)
    timer = setTimeout(() => {
      timer = undefined
      if (visibility?.visibilityState === "hidden") visibility.addEventListener("visibilitychange", shown)
      else done(false)
    }, ms)
  })
}

/** Read until the catalog arrives, the source refuses it for good, or the read is abandoned. */
export async function readCatalogUntilFinal<T>(read: () => Promise<T>, signal: AbortSignal, visibility?: Visibility, wake?: RetryWake): Promise<T> {
  for (let delay = projectCatalogRetry.firstMs; ; ) {
    try {
      return await read()
    } catch (error) {
      if (signal.aborted || catalogFailureIsFinal(error)) throw error
    }
    const woken = await pause(delay, signal, visibility, wake)
    if (signal.aborted) throw signal.reason
    delay = woken ? projectCatalogRetry.firstMs : Math.min(delay * 2, projectCatalogRetry.ceilingMs)
  }
}

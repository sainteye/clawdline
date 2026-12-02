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

function pause(ms: number, signal: AbortSignal, visibility?: Visibility) {
  return new Promise<void>(resolve => {
    let timer: ReturnType<typeof setTimeout> | undefined
    const done = () => {
      if (timer) clearTimeout(timer)
      signal.removeEventListener("abort", done)
      visibility?.removeEventListener("visibilitychange", shown)
      resolve()
    }
    // A hidden page asks again only once it is shown.
    const shown = () => {if (visibility?.visibilityState !== "hidden") done()}
    signal.addEventListener("abort", done, {once: true})
    timer = setTimeout(() => {
      timer = undefined
      if (visibility?.visibilityState === "hidden") visibility.addEventListener("visibilitychange", shown)
      else done()
    }, ms)
  })
}

/** Read until the catalog arrives, the source refuses it for good, or the read is abandoned. */
export async function readCatalogUntilFinal<T>(read: () => Promise<T>, signal: AbortSignal, visibility?: Visibility): Promise<T> {
  for (let delay = projectCatalogRetry.firstMs; ; delay = Math.min(delay * 2, projectCatalogRetry.ceilingMs)) {
    try {
      return await read()
    } catch (error) {
      if (signal.aborted || catalogFailureIsFinal(error)) throw error
    }
    await pause(delay, signal, visibility)
    if (signal.aborted) throw signal.reason
  }
}

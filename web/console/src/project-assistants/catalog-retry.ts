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

function waitUntilVisible(signal: AbortSignal, visibility?: Visibility): Promise<void> {
  if (signal.aborted || visibility?.visibilityState !== "hidden") return Promise.resolve()
  return new Promise<void>(resolve => {
    const done = () => {
      signal.removeEventListener("abort", done)
      visibility.removeEventListener("visibilitychange", shown)
      resolve()
    }
    const shown = () => {if (visibility.visibilityState !== "hidden") done()}
    signal.addEventListener("abort", done, {once: true})
    visibility.addEventListener("visibilitychange", shown)
  })
}

function pause(ms: number, signal: AbortSignal, visibility?: Visibility, bindWake?: (onWake: () => void) => () => void) {
  return new Promise<boolean>(resolve => {
    let timer: ReturnType<typeof setTimeout> | undefined
    let stopWake: (() => void) | undefined
    let woken = false
    const done = (resetBackoff: boolean) => {
      if (timer) clearTimeout(timer)
      stopWake?.()
      signal.removeEventListener("abort", onAbort)
      visibility?.removeEventListener("visibilitychange", shown)
      resolve(resetBackoff)
    }
    const onAbort = () => done(false)
    // A hidden page asks again only once it is shown, preserving any wake reset.
    const shown = () => {if (visibility?.visibilityState !== "hidden") done(woken)}
    const onWake = () => {
      woken = true
      if (visibility?.visibilityState === "hidden") {
        if (timer) {clearTimeout(timer); timer = undefined}
        visibility.addEventListener("visibilitychange", shown)
        return
      }
      done(true)
    }
    signal.addEventListener("abort", onAbort, {once: true})
    stopWake = bindWake?.(onWake)
    timer = setTimeout(() => {
      timer = undefined
      if (visibility?.visibilityState === "hidden") visibility.addEventListener("visibilitychange", shown)
      else done(woken)
    }, ms)
  })
}

/** Read until the catalog arrives, the source refuses it for good, or the read is abandoned. */
export async function readCatalogUntilFinal<T>(read: () => Promise<T>, signal: AbortSignal, visibility?: Visibility, wake?: RetryWake): Promise<T> {
  let wakeSeq = 0
  let activeWake: (() => void) | null = null
  const stopWake = wake?.(() => {
    wakeSeq++
    activeWake?.()
  })
  const bindWake = (onWake: () => void) => {
    activeWake = onWake
    return () => {if (activeWake === onWake) activeWake = null}
  }
  try {
    for (let delay = projectCatalogRetry.firstMs; ; ) {
      const attemptWake = wakeSeq
      try {
        return await read()
      } catch (error) {
        if (signal.aborted || catalogFailureIsFinal(error)) throw error
      }
      if (wakeSeq !== attemptWake) {
        await waitUntilVisible(signal, visibility)
        if (signal.aborted) throw signal.reason
        delay = projectCatalogRetry.firstMs
        continue
      }
      const woken = await pause(delay, signal, visibility, bindWake)
      if (signal.aborted) throw signal.reason
      delay = woken ? projectCatalogRetry.firstMs : Math.min(delay * 2, projectCatalogRetry.ceilingMs)
    }
  } finally {
    activeWake = null
    stopWake?.()
  }
}

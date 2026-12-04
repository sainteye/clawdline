import { daemonStopping, errorCode, errorField } from "./client.ts"

export interface ChatReadFailureState {
  lock: boolean
  retry: boolean
  reconnecting: boolean
  surfaceError: boolean
}

export function chatReadFailureState(error: unknown): ChatReadFailureState {
  const code = errorCode(error), field = errorField(error)
  const stopping = daemonStopping(error)
  const retry = stopping || code === "pa_offline" || code === "pa_cursor_expired" || code === "pa_stale_generation"
  const timedOut = field === "read_deadline"
  return {
    lock: code !== "pa_capacity_full",
    retry,
    reconnecting: retry && !timedOut,
    // Keep offline failures visible to ChatErrorLine so the 6-second grace can
    // surface a reconnect notice and manual retry button instead of an endless skeleton.
    surfaceError: timedOut || !retry || code === "pa_offline",
  }
}

export function preemptChatRefresh(
  manual: boolean,
  follow: { interrupt(): void },
  inFlight: { current: AbortController | null },
) {
  follow.interrupt()
  if (manual) inFlight.current?.abort()
}

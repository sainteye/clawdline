import { errorCode, errorField } from "./client.ts"

export interface ChatReadFailureState {
  lock: boolean
  retry: boolean
  reconnecting: boolean
  surfaceError: boolean
}

export function chatReadFailureState(error: unknown): ChatReadFailureState {
  const code = errorCode(error), field = errorField(error)
  // A daemon that is shutting down for a restart refuses reads as disabled with
  // these fields. Bots are not turned off: the next read reaches the new daemon.
  const stopping = code === "pa_disabled" && (field === "host_closed" || field === "server_stopped")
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

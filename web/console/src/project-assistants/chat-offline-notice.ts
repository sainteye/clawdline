import { useEffect, useState } from "react"

/**
 * How long a chat holds back "this computer can't be reached" before showing
 * it. A phone returning from the background, a Cloud connection renewing or
 * the live stream reconnecting usually recovers within the chat's own first
 * two reconnect reads (BACKOFF: 2 s, then 4 s); a successful read clears the
 * error before the notice appears. Registered as
 * console.chat_offline_notice_grace_milliseconds.
 */
export const CHAT_OFFLINE_NOTICE_GRACE_MS = 6_000

/** Codes that only say the machine did not answer this moment. */
export function passingOffline(code: string, field?: string) {
  return code === "pa_offline" && field !== "read_deadline"
}

/**
 * Whether the chat's error line may show `code` now. A passing offline is
 * shown only once it has lasted the grace; every other code at once.
 */
export function useSettledChatError(code: string, field?: string, graceMs = CHAT_OFFLINE_NOTICE_GRACE_MS) {
  const held = passingOffline(code, field)
  const [settled, setSettled] = useState("")
  // The offline notice waits out a reconnect before it is shown.
  useEffect(() => {
    if (!held) return
    const timer = setTimeout(() => setSettled(code), graceMs)
    return () => { clearTimeout(timer); setSettled("") }
  }, [held, code, graceMs])
  return !held || settled === code
}

/**
 * A follow read the machine did not answer, as when a phone returns before
 * Cloud has seen the machine again: the caller keeps what it shows and reads
 * again on its own pace; `settled` turns true only once it outlasts the grace.
 */
export function useQuietOfflineRead() {
  const [offline, setOffline] = useState(false)
  const settled = useSettledChatError(offline ? "pa_offline" : "") && offline
  return {
    settled,
    /** Whether `code` was a passing offline the caller should not show. */
    failed: (code: string) => { const passing = passingOffline(code); setOffline(passing); return passing },
    answered: () => setOffline(false),
  }
}

export function useChatErrorPending(error: string, field?: string): boolean {
  const settled = useSettledChatError(error, field)
  return !error || !settled
}

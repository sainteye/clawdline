import { useEffect, useRef } from "react"
import type { PendingSend } from "./pending.js"
import { TRAIL_MS } from "./transcript-follow.js"

/**
 * Triggers immediate transcript refreshes when either:
 * 1. A pending send card transitions to "accepted" (POST /send succeeded),
 *    avoiding up to FOLLOW_MS (2 s) of idle wait before reading back the turn.
 * 2. The Session row's activity timestamp or state changes (plus a TRAIL_MS
 *    follow-up because activity timestamps have 1-second resolution).
 */
export function useTranscriptPokes(
  rowMoved: string,
  cards: readonly PendingSend[],
  agentId: string | undefined,
  poke: () => void,
): void {
  const rowSeen = useRef(rowMoved)
  const acceptedPoked = useRef(new Set<string>())
  const acceptedKey = agentId
    ? ""
    : cards
        .filter((card) => card.state === "accepted")
        .map((card) => card.token)
        .join(",")

  useEffect(() => {
    const active = acceptedKey ? acceptedKey.split(",") : []
    const activeSet = new Set(active)
    for (const old of acceptedPoked.current) {
      if (!activeSet.has(old)) acceptedPoked.current.delete(old)
    }
    let fresh = false
    for (const token of active) {
      if (!acceptedPoked.current.has(token)) {
        acceptedPoked.current.add(token)
        fresh = true
      }
    }
    if (fresh) poke()
  }, [acceptedKey, poke])

  useEffect(() => {
    if (rowMoved === rowSeen.current) return
    rowSeen.current = rowMoved
    poke()
    const trail = setTimeout(poke, TRAIL_MS)
    return () => clearTimeout(trail)
  }, [rowMoved, poke])
}

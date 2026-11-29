import { publish, subscribe } from "../bus/bus.ts"
import { SESSION_ATTENTION_READ } from "../bus/channels.ts"

/** A verified detail read can be newer than either Session list. */
export function announceAttentionRead(sessionID: string, count: number): void {
  publish(SESSION_ATTENTION_READ, { sessionID, count })
}

export function onAttentionRead(receive: (sessionID: string, count: number) => void): () => void {
  return subscribe(SESSION_ATTENTION_READ, (detail) => {
    if (detail && typeof detail.sessionID === "string" && Number.isSafeInteger(detail.count) && detail.count >= 0)
      receive(detail.sessionID, detail.count)
  })
}

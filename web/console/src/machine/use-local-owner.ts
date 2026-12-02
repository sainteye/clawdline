import { useSyncExternalStore } from "react"
import { currentLocalOwner, onHealth } from "../health-feed.js"

export function useLocalOwner(): boolean | null {
  return useSyncExternalStore(onHealth, currentLocalOwner, currentLocalOwner)
}

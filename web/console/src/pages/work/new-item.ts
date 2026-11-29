import type { WorkV2Item } from "./api.js"
import { publish, subscribe } from "../../bus/bus.ts"
import { OPEN_NEW_WORK_ITEM, OPEN_WORK_ITEM } from "../../bus/channels.ts"

export type NewWorkItemDraft = {
  projectID?: string
  project?: {
    id: string
    label: string
    path: string
    icon?: unknown
  }
  kind?: "feature" | "issue" | "epic" | "refactor" | "plan"
  title?: string
  description?: string
}

/** Open the person-owned Board-item flow without changing the page underneath it. */
export function openNewWorkItem(draft: NewWorkItemDraft = {}): void {
  publish(OPEN_NEW_WORK_ITEM, draft)
}

/** The Board page stays mounted while hidden, so it can own one shared modal. */
export function onOpenNewWorkItem(open: (draft: NewWorkItemDraft) => void): () => void {
  return subscribe(OPEN_NEW_WORK_ITEM, (draft) => open(draft ?? {}))
}

/** Open an existing Board item in the Board's own card, from anywhere the Board is not shown. */
export function openWorkItem(item: WorkV2Item): void {
  publish(OPEN_WORK_ITEM, item)
}

export function onOpenWorkItem(open: (item: WorkV2Item) => void): () => void {
  return subscribe(OPEN_WORK_ITEM, open)
}

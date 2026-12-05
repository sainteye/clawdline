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

let newWorkItemListeners = 0
let workItemListeners = 0
let pendingNewWorkItem: NewWorkItemDraft | null = null
let pendingWorkItem: WorkV2Item | null = null

/** Open the person-owned Board-item flow without changing the page underneath it. */
export function openNewWorkItem(draft: NewWorkItemDraft = {}): void {
  if (newWorkItemListeners === 0) pendingNewWorkItem = draft
  publish(OPEN_NEW_WORK_ITEM, draft)
}

/**
 * Subscribe to the shared Board creation modal. If a draft arrived before the
 * lazy Board page mounted, flush it immediately once the page subscribes.
 */
export function onOpenNewWorkItem(open: (draft: NewWorkItemDraft) => void): () => void {
  newWorkItemListeners++
  const stop = subscribe(OPEN_NEW_WORK_ITEM, (draft) => open(draft ?? {}))
  if (pendingNewWorkItem !== null) {
    const draft = pendingNewWorkItem
    pendingNewWorkItem = null
    open(draft)
  }
  return () => {
    newWorkItemListeners = Math.max(0, newWorkItemListeners - 1)
    stop()
  }
}

/** Open an existing Board item in the Board's own card, from anywhere the Board is not shown. */
export function openWorkItem(item: WorkV2Item): void {
  if (workItemListeners === 0) pendingWorkItem = item
  publish(OPEN_WORK_ITEM, item)
}

/**
 * Subscribe to opening an existing Board item. Flushes any intent buffered
 * while the lazy Board page was loading.
 */
export function onOpenWorkItem(open: (item: WorkV2Item) => void): () => void {
  workItemListeners++
  const stop = subscribe(OPEN_WORK_ITEM, open)
  if (pendingWorkItem !== null) {
    const item = pendingWorkItem
    pendingWorkItem = null
    open(item)
  }
  return () => {
    workItemListeners = Math.max(0, workItemListeners - 1)
    stop()
  }
}

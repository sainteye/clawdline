import type { WorkV2Item } from "./api.js"
import { publish, subscribe } from "../../bus/bus.ts"
import { OPEN_NEW_WORK_ITEM, OPEN_WORK_ITEM, WORK_INTENT_WAITING } from "../../bus/channels.ts"
import { installLazyIntentMailboxes, takeWorkIntentOf } from "../lazy-intents.ts"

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
  installLazyIntentMailboxes()
  publish(OPEN_NEW_WORK_ITEM, draft)
}

/**
 * Subscribe to the shared Board creation modal. Claims any waiting intent left
 * in the mailbox while the lazy Board page was loading.
 */
export function onOpenNewWorkItem(open: (draft: NewWorkItemDraft) => void): () => void {
  installLazyIntentMailboxes()
  const drain = () => {
    const intent = takeWorkIntentOf("new")
    if (intent) open(intent.draft)
  }
  const stop = subscribe(WORK_INTENT_WAITING, drain)
  drain()
  return stop
}

/** Open an existing Board item in the Board's own card, from anywhere the Board is not shown. */
export function openWorkItem(item: WorkV2Item): void {
  installLazyIntentMailboxes()
  publish(OPEN_WORK_ITEM, item)
}

/**
 * Subscribe to opening an existing Board item. Claims any waiting intent left
 * in the mailbox while the lazy Board page was loading.
 */
export function onOpenWorkItem(open: (item: WorkV2Item) => void): () => void {
  installLazyIntentMailboxes()
  const drain = () => {
    const intent = takeWorkIntentOf("item")
    if (intent) open(intent.item)
  }
  const stop = subscribe(WORK_INTENT_WAITING, drain)
  drain()
  return stop
}

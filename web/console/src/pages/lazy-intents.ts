import { subscribe } from "../bus/bus.ts"
import {
  DOCUMENTS_REQUEST_WAITING,
  OPEN_DOCUMENTS,
  OPEN_NEW_WORK_ITEM,
  OPEN_WORK_ITEM,
  WORK_INTENT_WAITING,
} from "../bus/channels.ts"
import { mailbox } from "../bus/mailbox.ts"
import type { DocumentsRequest } from "../legacy/documents-bridge.ts"
import type { WorkV2Item } from "./work/api.ts"
import type { NewWorkItemDraft } from "./work/new-item.ts"

export type WorkModalIntent =
  | { kind: "new"; draft: NewWorkItemDraft }
  | { kind: "item"; item: WorkV2Item }

const documentsBox = mailbox<"documents", DocumentsRequest>(DOCUMENTS_REQUEST_WAITING)
const workBox = mailbox<"work", WorkModalIntent>(WORK_INTENT_WAITING)

let installed = false
let activeScope: string | null = null

/** Leave a Session documents request in the mailbox and wake the Documents receiver. */
export function leaveDocumentsIntent(id: string): void {
  documentsBox.leave("documents", { id }, () => { /* newer request wins */ })
}

/** True while an unclaimed Session documents request is waiting in the mailbox. */
export function hasPendingDocumentsIntent(): boolean {
  return documentsBox.peek("documents") !== null
}

/** Claim any waiting Session documents request, removing it from the mailbox. */
export function takeDocumentsIntent(): DocumentsRequest | null {
  return documentsBox.take("documents")
}

/** Withdraw an unclaimed Session documents request (e.g. user navigated away or chunk failed). */
export function clearDocumentsIntent(): boolean {
  return documentsBox.clear("documents")
}

/** Leave a Board modal intent in the single superseding mailbox slot and wake listeners. */
export function leaveWorkIntent(intent: WorkModalIntent): void {
  workBox.leave("work", intent, () => { /* newer intent supersedes older one */ })
}

/** Claim the waiting Board modal intent only if it matches `kind`. */
export function takeWorkIntentOf<K extends WorkModalIntent["kind"]>(
  kind: K,
): Extract<WorkModalIntent, { kind: K }> | null {
  const waiting = workBox.peek("work")
  if (!waiting || waiting.kind !== kind) return null
  const taken = workBox.take("work")
  if (!taken || taken.kind !== kind) return null
  return taken as Extract<WorkModalIntent, { kind: K }>
}

/** Withdraw any unclaimed Board modal intent (e.g. lazy chunk failed to load). */
export function clearWorkIntent(): boolean {
  return workBox.clear("work")
}

/** Withdraw all unclaimed cross-page intents (e.g. when switching machines or leaving Cloud console scope). */
export function clearAllLazyIntents(): void {
  clearDocumentsIntent()
  clearWorkIntent()
}

/**
 * Bind unclaimed lazy intents to the current console scope (local, machine ID, or fleet).
 * Switching from one non-null scope to another withdraws any unclaimed intents left by the
 * previous machine so they cannot leak into the newly mounted console.
 */
export function syncLazyIntentScope(scope: string): void {
  if (activeScope !== null && activeScope !== scope) {
    clearAllLazyIntents()
  }
  activeScope = scope
}

/**
 * Install the single always-mounted receiver for cross-page wake channels so
 * helper calls and raw DOM events (`clawdline:open-documents`, etc.) populate
 * the same mailbox even before the target lazy page has loaded.
 */
export function installLazyIntentMailboxes(): void {
  if (installed) return
  installed = true
  subscribe(OPEN_DOCUMENTS, (request) => {
    const id = request?.id
    if (typeof id !== "string" || !id) return
    leaveDocumentsIntent(id)
  })
  subscribe(OPEN_NEW_WORK_ITEM, (draft) => {
    leaveWorkIntent({ kind: "new", draft: draft ?? {} })
  })
  subscribe(OPEN_WORK_ITEM, (item) => {
    if (!item) return
    leaveWorkIntent({ kind: "item", item })
  })
}

installLazyIntentMailboxes()

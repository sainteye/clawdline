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

// Track the waiting work intent's kind so each modal subscriber only claims
// its own kind while both kinds still share one superseding mailbox slot.
let waitingWorkKind: WorkModalIntent["kind"] | null = null
let documentsTakeBack: (() => boolean) | null = null
let workTakeBack: (() => boolean) | null = null
let installed = false

/** Leave a Session documents request in the mailbox and wake the Documents receiver. */
export function leaveDocumentsIntent(id: string): void {
  documentsTakeBack = documentsBox.leave("documents", { id }, () => { /* newer request wins */ })
}

/** Claim any waiting Session documents request, removing it from the mailbox. */
export function takeDocumentsIntent(): DocumentsRequest | null {
  const taken = documentsBox.take("documents")
  if (taken) documentsTakeBack = null
  return taken
}

/** Withdraw an unclaimed Session documents request (e.g. user navigated away or chunk failed). */
export function clearDocumentsIntent(): boolean {
  const withdrew = documentsTakeBack ? documentsTakeBack() : documentsBox.take("documents") !== null
  documentsTakeBack = null
  return withdrew
}

/** Leave a Board modal intent in the single superseding mailbox slot and wake listeners. */
export function leaveWorkIntent(intent: WorkModalIntent): void {
  waitingWorkKind = intent.kind
  workTakeBack = workBox.leave("work", intent, () => { /* newer intent supersedes older one */ })
}

/** Claim the waiting Board modal intent only if it matches `kind`. */
export function takeWorkIntentOf<K extends WorkModalIntent["kind"]>(
  kind: K,
): Extract<WorkModalIntent, { kind: K }> | null {
  if (waitingWorkKind !== kind) return null
  const taken = workBox.take("work")
  waitingWorkKind = null
  workTakeBack = null
  if (!taken || taken.kind !== kind) return null
  return taken as Extract<WorkModalIntent, { kind: K }>
}

/** Withdraw any unclaimed Board modal intent (e.g. lazy chunk failed to load). */
export function clearWorkIntent(): boolean {
  const withdrew = workTakeBack ? workTakeBack() : workBox.take("work") !== null
  waitingWorkKind = null
  workTakeBack = null
  return withdrew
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

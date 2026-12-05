import assert from "node:assert/strict"
import { test } from "node:test"
import { publish } from "../../bus/bus.ts"
import { OPEN_DOCUMENTS } from "../../bus/channels.ts"
import {
  clearAllLazyIntents,
  clearDocumentsIntent,
  clearWorkIntent,
  hasPendingDocumentsIntent,
  installLazyIntentMailboxes,
  syncLazyIntentScope,
  takeDocumentsIntent,
} from "../lazy-intents.ts"
import type { WorkV2Item } from "./api.ts"
import { onOpenNewWorkItem, onOpenWorkItem, openNewWorkItem, openWorkItem, type NewWorkItemDraft } from "./new-item.ts"

const sampleItem = {
  id: "item-1",
  title: "Sample board item",
} as WorkV2Item

test("openNewWorkItem buffers until the lazy Board subscribes, then delivers live", () => {
  clearWorkIntent()
  const seen: NewWorkItemDraft[] = []
  openNewWorkItem({ title: "first" })
  openNewWorkItem({ title: "latest-before-mount", kind: "refactor" })

  const stop = onOpenNewWorkItem((draft) => seen.push(draft))
  assert.deepEqual(seen, [{ title: "latest-before-mount", kind: "refactor" }])

  openNewWorkItem({ title: "live-after-mount" })
  assert.deepEqual(seen, [
    { title: "latest-before-mount", kind: "refactor" },
    { title: "live-after-mount" },
  ])
  stop()

  const replayedEmpty: NewWorkItemDraft[] = []
  const stopEmpty = onOpenNewWorkItem((draft) => replayedEmpty.push(draft))
  assert.deepEqual(replayedEmpty, [])
  stopEmpty()

  const replayedAfterUnmount: NewWorkItemDraft[] = []
  openNewWorkItem({ title: "buffered-after-unmount" })
  const stopAgain = onOpenNewWorkItem((draft) => replayedAfterUnmount.push(draft))
  assert.deepEqual(replayedAfterUnmount, [{ title: "buffered-after-unmount" }])
  stopAgain()
})

test("openWorkItem buffers an existing item until subscribed and avoids double delivery", () => {
  clearWorkIntent()
  const seen: WorkV2Item[] = []
  openWorkItem(sampleItem)

  const stop = onOpenWorkItem((item) => seen.push(item))
  assert.deepEqual(seen, [sampleItem])

  const next = { ...sampleItem, id: "item-2" } as WorkV2Item
  openWorkItem(next)
  assert.deepEqual(seen, [sampleItem, next])
  stop()
})

test("mixed cold-start Board intents supersede in one slot so two modals never race", () => {
  clearWorkIntent()
  const drafts: NewWorkItemDraft[] = []
  const items: WorkV2Item[] = []

  openNewWorkItem({ title: "superseded-draft" })
  openWorkItem(sampleItem)

  const stopNew = onOpenNewWorkItem((draft) => drafts.push(draft))
  const stopItem = onOpenWorkItem((item) => items.push(item))
  assert.deepEqual(drafts, [])
  assert.deepEqual(items, [sampleItem])
  stopNew()
  stopItem()

  // A chunk load failure clears the waiting work intent so later mounts do not replay stale work.
  openNewWorkItem({ title: "dropped-on-404" })
  assert.equal(clearWorkIntent(), true)
  const afterFailure: NewWorkItemDraft[] = []
  const stopAfterFailure = onOpenNewWorkItem((draft) => afterFailure.push(draft))
  assert.deepEqual(afterFailure, [])
  stopAfterFailure()
})

test("raw OPEN_DOCUMENTS channel populates the mailbox on cold start and withdraws on route change", () => {
  installLazyIntentMailboxes()
  clearDocumentsIntent()

  publish(OPEN_DOCUMENTS, { id: "session-cold" })
  assert.deepEqual(takeDocumentsIntent(), { id: "session-cold" })
  assert.equal(takeDocumentsIntent(), null)

  // Navigating to another route withdraws the unclaimed request before a late chunk mounts.
  publish(OPEN_DOCUMENTS, { id: "session-cancelled" })
  assert.equal(hasPendingDocumentsIntent(), true)
  assert.equal(clearDocumentsIntent(), true)
  assert.equal(hasPendingDocumentsIntent(), false)
  assert.equal(takeDocumentsIntent(), null)
})

test("switching console scope withdraws unclaimed documents and Board intents so machines cannot leak", () => {
  installLazyIntentMailboxes()
  clearAllLazyIntents()

  syncLazyIntentScope("acct:machine-a")
  publish(OPEN_DOCUMENTS, { id: "session-on-a" })
  openNewWorkItem({ title: "draft-on-a" })
  assert.equal(hasPendingDocumentsIntent(), true)

  // Re-syncing the same scope (e.g. React StrictMode remount) preserves pending intents.
  syncLazyIntentScope("acct:machine-a")
  assert.equal(hasPendingDocumentsIntent(), true)

  // Switching to another machine or fleet clears all unclaimed intents.
  syncLazyIntentScope("acct:machine-b")
  assert.equal(hasPendingDocumentsIntent(), false)
  assert.equal(takeDocumentsIntent(), null)
  const leakedDrafts: NewWorkItemDraft[] = []
  const stop = onOpenNewWorkItem((draft) => leakedDrafts.push(draft))
  assert.deepEqual(leakedDrafts, [])
  stop()
})

test("reentrant leaveWorkIntent during wake does not clobber the newer intent or break clearWorkIntent", () => {
  clearWorkIntent()
  const seen: WorkV2Item[] = []
  let reentered = false
  const stopNew = onOpenNewWorkItem(() => {
    if (!reentered) {
      reentered = true
      openWorkItem(sampleItem)
    }
  })
  openNewWorkItem({ title: "triggers-reentrant-item" })
  stopNew()

  // The reentrantly left work item must still be waiting and claimable by its own kind.
  const stopItem = onOpenWorkItem((item) => seen.push(item))
  assert.deepEqual(seen, [sampleItem])
  stopItem()

  // Leaving a new intent and clearing it must withdraw cleanly without stale take-back handles.
  openNewWorkItem({ title: "to-clear" })
  assert.equal(clearWorkIntent(), true)
  assert.equal(clearWorkIntent(), false)
})

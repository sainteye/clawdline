import assert from "node:assert/strict"
import { test } from "node:test"
import type { WorkV2Item } from "./api.ts"
import { onOpenNewWorkItem, onOpenWorkItem, openNewWorkItem, openWorkItem, type NewWorkItemDraft } from "./new-item.ts"

const sampleItem = {
  id: "item-1",
  title: "Sample board item",
} as WorkV2Item

test("openNewWorkItem buffers until the lazy Board subscribes, then delivers live", () => {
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

  // Once unsubscribed, a second subscriber does not replay an already-flushed draft,
  // but a new intent arriving while unmounted is buffered for the next mount.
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
  const seen: WorkV2Item[] = []
  openWorkItem(sampleItem)

  const stop = onOpenWorkItem((item) => seen.push(item))
  assert.deepEqual(seen, [sampleItem])

  const next = { ...sampleItem, id: "item-2" } as WorkV2Item
  openWorkItem(next)
  assert.deepEqual(seen, [sampleItem, next])
  stop()
})

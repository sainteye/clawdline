import assert from "node:assert/strict"
import test from "node:test"
import { leaveSnippetsRequest, takeSnippetsRequest } from "./snippets-request.ts"

test("a waiting request is taken only by its own Session's sheet, and only once", () => {
  const takeBack = leaveSnippetsRequest("s-new", { tab: "playbook", playbook: "p1" }, () => assert.fail("not superseded"))
  // The previous Session's sheet is still mounted when the copilot asks.
  assert.equal(takeSnippetsRequest("s-old"), null)
  assert.deepEqual(takeSnippetsRequest("s-new"), { tab: "playbook", playbook: "p1" })
  assert.equal(takeSnippetsRequest("s-new"), null)
  assert.equal(takeBack(), false, "a taken request cannot be taken back")
})

test("a sheet that mounts after the request still finds it", () => {
  leaveSnippetsRequest("s-later", { tab: "snippet" }, () => {})
  // No listener existed when the request was left; the sheet takes it on mount.
  assert.deepEqual(takeSnippetsRequest("s-later"), { tab: "snippet" })
})

test("a newer request supersedes a waiting one, and a timed-out request is withdrawn", () => {
  let superseded = 0
  const first = leaveSnippetsRequest("s-a", { tab: "snippet" }, () => { superseded++ })
  const second = leaveSnippetsRequest("s-b", { tab: "playbook" }, () => assert.fail("not superseded"))
  assert.equal(superseded, 1)
  assert.equal(first(), false)
  assert.equal(takeSnippetsRequest("s-a"), null)
  assert.equal(second(), true, "withdrawn before any sheet took it")
  assert.equal(takeSnippetsRequest("s-b"), null)
})

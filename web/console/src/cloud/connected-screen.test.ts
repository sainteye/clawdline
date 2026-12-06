import assert from "node:assert/strict"
import test from "node:test"
import { screenAfterConnected } from "./state.ts"
import { cloudGateReducer, initialCloudGateState } from "./cloud-gate-state.ts"

test("a connected renewal leaves an open machine-management confirmation in place", () => {
  let screen = { at: "console" } as { at: string }
  screen = screenAfterConnected(screen, true)
  assert.equal(screen.at, "console")
  // The Devices page opens the account-only machine's confirmation here.
  screen = { at: "machines" }
  screen = screenAfterConnected(screen, true)
  assert.equal(screen.at, "machines")
  // Losing and renewing the client does not answer the destructive question.
  screen = screenAfterConnected(screen, true)
  assert.equal(screen.at, "machines")
})

test("initial connection and a reader reconnect still reach their intended screens", () => {
  assert.deepEqual(screenAfterConnected({ at: "checking" }, false), { at: "machines" })
  assert.deepEqual(screenAfterConnected({ at: "retrying" }, true), { at: "console" })
  assert.deepEqual(screenAfterConnected({ at: "machines" }, false), { at: "machines" })
})

test("the Devices confirmation owns the picker until cancel, so auto-opening cannot hide it", () => {
  let state = initialCloudGateState({ kind: "cloud" })
  state = cloudGateReducer(state, { type: "connected", account: "acct-1", device: "dev-1", hasReader: true })
  assert.deepEqual(state.screen, { at: "console" })

  state = cloudGateReducer(state, { type: "open_forget_from_console" })
  assert.equal(state.managingMachines, true)
  assert.deepEqual(state.screen, { at: "machines" })

  // A reconnect while the confirmation is open keeps the machines screen and managing flag.
  state = cloudGateReducer(state, { type: "connected", account: "acct-1", device: "dev-1", hasReader: true })
  assert.equal(state.managingMachines, true)
  assert.deepEqual(state.screen, { at: "machines" })

  // Canceling returns to the console and releases ownership of the picker.
  state = cloudGateReducer(state, { type: "close_picker" })
  assert.equal(state.managingMachines, false)
  assert.deepEqual(state.screen, { at: "console" })
})

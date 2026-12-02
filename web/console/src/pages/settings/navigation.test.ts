import assert from "node:assert/strict"
import test from "node:test"
import { COMPUTER_SETTINGS_HASH, COMPUTER_TAB, MACHINE_FROM, MACHINE_PANES, asksForComputerSettings, nextSettingsTab, settingsPanes } from "./navigation.ts"

test("local settings expose each machine pane beside browser, work and status", () => {
  assert.deepEqual(settingsPanes(false, true), ["browser", "work", "status", "workflow", "chrome", "computer", "general", "voice", "remote", "orchestrator", "dispatch-policy"])
})

test("a directly paired device keeps its settings but cannot select dispatch rules", () => {
  const panes = settingsPanes(false, false)
  assert.equal(panes[MACHINE_FROM], "general")
  assert.equal(panes.at(-1), "orchestrator")
  assert.equal(panes.includes("dispatch-policy"), false)
})

test("Cloud navigation exposes remote pairing without local machine controls", () => {
  assert.deepEqual(settingsPanes(true, false), ["browser", "work", "status", "workflow", "chrome", "computer", "remote", "voice"])
})

test("keyboard navigation reaches every pane and wraps in both transports", () => {
  for (const cloud of [true, false]) {
    const panes = settingsPanes(cloud, !cloud)
    let index = 0
    const visited = []
    for (let i = 0; i < panes.length; i++) {
      visited.push(panes[index])
      index = nextSettingsTab(index, "ArrowRight", panes.length)!
    }
    assert.deepEqual(visited, panes)
    assert.equal(index, 0)
    assert.equal(nextSettingsTab(0, "ArrowLeft", panes.length), panes.length - 1)
    assert.equal(nextSettingsTab(1, "Home", panes.length), 0)
    assert.equal(nextSettingsTab(0, "End", panes.length), panes.length - 1)
    assert.equal(nextSettingsTab(0, "Tab", panes.length), null)
  }
})

test("the Computer tab and the machine panes sit where their constants say", () => {
  assert.equal(settingsPanes(true, false)[COMPUTER_TAB], "computer")
  assert.equal(settingsPanes(false, true)[COMPUTER_TAB], "computer")
  assert.equal(settingsPanes(false, true)[MACHINE_FROM], MACHINE_PANES[0])
})

test("only a Settings address with focus=computer opens the Computer tab", () => {
  assert.equal(asksForComputerSettings(COMPUTER_SETTINGS_HASH), true)
  assert.equal(asksForComputerSettings("#focus=computer&page=settings"), true)
  assert.equal(asksForComputerSettings("#page=settings"), false)
  assert.equal(asksForComputerSettings("#page=sessions&focus=computer"), false)
})

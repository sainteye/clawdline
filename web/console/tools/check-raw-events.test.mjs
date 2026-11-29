import assert from "node:assert/strict"
import { dirname, resolve } from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"
import { loadTypeScript } from "../../../tools/check-web-code-shape.mjs"
import { parseBaseline } from "./check-timer-workarounds.mjs"
import { channelConstantsIn, rawEventProblems, rawEventsIn } from "./check-raw-events.mjs"

const ts = loadTypeScript(resolve(dirname(fileURLToPath(import.meta.url)), "..", ".."))

test("a raw dispatch and its listener on a clawdline: name are found", () => {
  // The Snippet sheet's Playbook signal before 2026-11-29.
  const text = `export function started() {
  document.dispatchEvent(new CustomEvent("clawdline:playbook-started"))
}
useEffect(() => {
  const heard = () => refresh()
  document.addEventListener("clawdline:playbook-started", heard)
  return () => document.removeEventListener("clawdline:playbook-started", heard)
}, [])`
  assert.deepEqual(rawEventsIn(ts, "Todos.tsx", text), [
    "2: new CustomEvent",
    "6: addEventListener on a clawdline: name",
    "7: removeEventListener on a clawdline: name",
  ])
})

test("a name held in a constant, here or in another file, or taken from a bus channel, still counts", () => {
  const constants = channelConstantsIn(ts, "names.ts", `export const MENU_READ = "clawdline:menu-read"`)
  assert.deepEqual([...constants], ["MENU_READ"])
  const text = `import { COPILOT_OPEN } from "../bus/channels.ts"
const LOCAL = \`clawdline:local\`
window.dispatchEvent(new Event(LOCAL))
document.addEventListener(MENU_READ, read)
addEventListener(COPILOT_OPEN.name, open)`
  assert.deepEqual(rawEventsIn(ts, "a.ts", text, constants), [
    "3: new Event on a clawdline: name",
    "4: addEventListener on a clawdline: name",
    "5: addEventListener on a clawdline: name",
  ])
})

test("browser events, other names and the bus's own verbs are not raw console events", () => {
  const text = `import { publish } from "../bus/bus.ts"
window.addEventListener("focus", read)
dialog.dispatchEvent(new Event("cancel", { cancelable: true }))
window.addEventListener(OPEN_SETUP_EVENT, onAsk)
const key = "clawdline:routine-command:" + storageKey
publish(PLAYBOOK_STARTED)`
  assert.deepEqual(rawEventsIn(ts, "b.ts", text), [])
})

test("a file may not exceed its baseline, and a shrunken count must be lowered", () => {
  const baseline = parseBaseline("# header\nweb/a.ts\t1\nweb/b.ts\t2\n")
  const found = new Map([["web/a.ts", ["3: new CustomEvent", "9: new CustomEvent"]], ["web/b.ts", ["1: new CustomEvent"]], ["web/new.ts", ["5: new CustomEvent"]]])
  const problems = rawEventProblems(found, baseline)
  assert.equal(problems.length, 3)
  assert.match(problems[0], /^web\/a\.ts: 2 raw events, baseline 1/)
  assert.match(problems[1], /^web\/new\.ts: 1 raw events, baseline 0/)
  assert.match(problems[2], /^web\/b\.ts: baseline 2 but 1 found/)
  assert.deepEqual(rawEventProblems(new Map([["web/a.ts", ["1: new CustomEvent"]]]), parseBaseline("web/a.ts\t1")), [])
})

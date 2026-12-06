import assert from "node:assert/strict"
import test from "node:test"
import type * as W from "@clawdline/contract"
import {
  botDestinationFromFragment,
  grantForBot,
  isBotFragment,
  matchBotDestination,
  reconcileSelectionOnAuthorization,
  restoreAddressAfterBotsClose,
} from "./bot-destination.ts"
import { botIdentity } from "./view-state.ts"

function summary(machine: string, bot: string): W.ProjectAssistantBotSummary {
  return {
    bot: {
      key: { machine_id: machine, bot_id: bot },
      project: { machine_id: machine, project_id: "proj", canonical_id: "proj", kind: "repository" },
      conversation_id: `${bot}-chat`,
      name: bot,
      agent: "claude",
      appearance: { shape: "blob", color: "#e39567" },
      permission_policy: "ask",
      instructions: { revision: 1, text: "", role_snapshot_ref: "" },
      created_at: "2026-12-06T00:00:00Z",
      updated_at: "2026-12-06T00:00:00Z",
      version: 1,
    },
    source: {
      machine_id: machine,
      state: "online",
      access: "interactive",
      readable: true,
      writable: true,
      fresh: true,
      observed_at: "2026-12-06T00:00:00Z",
    },
    status: "idle",
    activity: "",
    activity_at: "2026-12-06T00:00:00Z",
    unread_count: 0,
    pending_permissions: 0,
    latest_message: "",
    version: 1,
  } as W.ProjectAssistantBotSummary
}

test("botDestinationFromFragment captures decision and message up front", () => {
  assert.deepEqual(
    botDestinationFromFragment("#bot=lead&conversation=c1&machine=mac_1&message=msg_9"),
    { bot: "lead", conversation: "c1", machine: "mac_1", decision: "", message: "msg_9" },
  )
  assert.deepEqual(
    botDestinationFromFragment("#bot=lead&conversation=c1&machine=mac_1&decision=dec_4"),
    { bot: "lead", conversation: "c1", machine: "mac_1", decision: "dec_4", message: "" },
  )
  assert.equal(isBotFragment("#bot=lead&conversation=c1"), true)
  assert.equal(isBotFragment("#call-bot"), true)
  assert.equal(isBotFragment("#session=%2514"), false)
  assert.equal(isBotFragment("#page=work"), false)
})

test("matchBotDestination waits for non-cached source and rejects ambiguous multi-machine targets", () => {
  const m1Lead = summary("mac_1", "lead")
  const m2Lead = summary("mac_2", "lead")
  const target = { bot: "lead", conversation: "c1", machine: "mac_1", decision: "", message: "" }
  assert.equal(matchBotDestination([m1Lead], new Set(["mac_1"]), target), null, "cached-only source must wait for live authority")
  assert.equal(matchBotDestination([m1Lead, m2Lead], new Set(), target), m1Lead)
  assert.equal(
    matchBotDestination([m1Lead, m2Lead], new Set(), { ...target, machine: "" }),
    null,
    "ambiguous machine-less link never guesses",
  )
})

test("authorization change on an unrelated machine keeps the selected Bot open", () => {
  const key = { machine_id: "mac_1", bot_id: "lead" }
  const sourcesBefore = [{ machineID: "mac_1", authorizationRevision: "rev-1" }]
  const grant = grantForBot(sourcesBefore, key)
  const sourcesAfter = [
    { machineID: "mac_1", authorizationRevision: "rev-1" },
    { machineID: "mac_2", authorizationRevision: "rev-new" },
  ]
  const res = reconcileSelectionOnAuthorization({
    selected: botIdentity(key),
    selectedGrant: grant,
    sources: sourcesAfter,
    destination: null,
    decisionTarget: null,
  })
  assert.deepEqual(res, { clearSelected: false, restoreDestination: null })
})

test("same-machine revision upgrade unmounts stale chat and queues re-entry with its focus target", () => {
  const key = { machine_id: "mac_1", bot_id: "lead" }
  const id = botIdentity(key)
  const grant = grantForBot([{ machineID: "mac_1", authorizationRevision: "rev-null" }], key)
  const res = reconcileSelectionOnAuthorization({
    selected: id,
    selectedGrant: grant,
    sources: [{ machineID: "mac_1", authorizationRevision: "rev-true" }],
    destination: null,
    decisionTarget: { bot: id, id: "dec_4", message: "", seq: 1 },
  })
  assert.deepEqual(res, {
    clearSelected: true,
    restoreDestination: {
      bot: "lead",
      conversation: "current",
      machine: "mac_1",
      decision: "dec_4",
      message: "",
    },
  })
})

test("removed source closes the chat without queuing re-entry", () => {
  const key = { machine_id: "mac_1", bot_id: "lead" }
  const grant = grantForBot([{ machineID: "mac_1", authorizationRevision: "rev-1" }], key)
  const res = reconcileSelectionOnAuthorization({
    selected: botIdentity(key),
    selectedGrant: grant,
    sources: [{ machineID: "mac_2", authorizationRevision: "rev-2" }],
    destination: null,
    decisionTarget: null,
  })
  assert.deepEqual(res, { clearSelected: true, restoreDestination: null })
})

test("closing Bots clears consumed Bot notification fragments while keeping normal origin hashes", () => {
  const replaced: string[] = []
  restoreAddressAfterBotsClose(
    { hash: "#bot=lead&conversation=c1&machine=mac_1&message=m1", href: "https://app.example.com/#bot=lead&conversation=c1&machine=mac_1&message=m1", state: null },
    {
      location: { hash: "#bot=lead&conversation=c1&machine=mac_1&message=m1", pathname: "/", search: "" },
      history: { replaceState: (_s, _u, url) => replaced.push(String(url)) },
    },
  )
  assert.deepEqual(replaced, ["/"])

  const restored: string[] = []
  restoreAddressAfterBotsClose(
    { hash: "#session=%2514", href: "https://app.example.com/#session=%2514", state: { view: "list" } },
    {
      location: { hash: "#bot=lead&conversation=c1", pathname: "/", search: "" },
      history: { replaceState: (_s, _u, url) => restored.push(String(url)) },
    },
  )
  assert.deepEqual(restored, ["https://app.example.com/#session=%2514"])
})

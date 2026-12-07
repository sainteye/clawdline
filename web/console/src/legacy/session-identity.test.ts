import { describe, it } from "node:test"
import assert from "node:assert/strict"
import {
  LOCAL_SESSION_MACHINE,
  findSessionByConversationId,
  findSessionById,
  machinePresentation,
  machinePresentationForFleet,
  machineShortID,
  sessionSelectionIdentity,
  sessionSelectionKey,
} from "./session-identity.ts"

const COPY = {
  webMachineThisMac: "This computer",
  webStartMachine: "Machine",
  webMachineMac: "Apple",
  webMachineLinux: "Linux",
  webMachineLinuxAWS: "AWS Linux",
}

describe("session-identity", () => {
  it("presents local, linux, aws linux, and unknown machines without guessing", () => {
    const local = machinePresentation({ machine: LOCAL_SESSION_MACHINE }, COPY)
    assert.equal(local.kind, "mac")
    assert.equal(local.label, "Apple · This computer")

    const aws = machinePresentation(
      { machine: "m-aws-12345678", machineName: "Builder", platform: "linux", provider: "aws" },
      COPY,
    )
    assert.equal(aws.kind, "linux-aws")
    assert.equal(aws.label, "AWS Linux · Builder")

    const opaque = machinePresentation({ machine: "mac_abcdef123456" }, COPY)
    assert.equal(opaque.kind, "unknown")
    assert.equal(opaque.label, "Machine · ef123456")
    assert.equal(machineShortID("mac_abcdef123456"), "ef123456")
  })

  it("disambiguates duplicate machine display names across an explicit fleet", () => {
    const rowA = { machine: "id-aaaa-11111111", machineName: "Studio", platform: "linux" }
    const rowB = { machine: "id-bbbb-11111111", machineName: "Studio", platform: "linux" }
    const rowC = { machine: "id-cccc-22222222", machineName: "Studio", platform: "linux" }
    const fleet = [rowA, rowB, rowC]

    const pA = machinePresentationForFleet(rowA, fleet, COPY)
    const pB = machinePresentationForFleet(rowB, fleet, COPY)
    const pC = machinePresentationForFleet(rowC, fleet, COPY)
    assert.equal(pA.label, "Linux · Studio · 11111111-1")
    assert.equal(pB.label, "Linux · Studio · 11111111-2")
    assert.equal(pC.label, "Linux · Studio · 22222222")
  })

  it("mints frozen selection identities and preserves already-minted ones", () => {
    const id = sessionSelectionIdentity({ id: "%1", machine: "m1", sessionId: "conv-1" })
    assert.ok(id)
    assert.equal(id.key, JSON.stringify(["%1", "m1", "conv-1"]))
    assert.equal(sessionSelectionIdentity(id), id)
    assert.equal(sessionSelectionKey(id), id.key)
    // Incomplete pseudo-minted object (missing route/conversation) must not pass through as minted.
    const partial = { key: "fake", rowId: "%1", machine: "m1", session: "%1" }
    const reminted = sessionSelectionIdentity(partial)
    assert.ok(reminted)
    assert.notEqual(reminted, partial)
    assert.deepEqual(reminted.route, { machine: "m1", session: "%1" })
    assert.equal(reminted.conversation, null)
    assert.equal(sessionSelectionIdentity(null), null)
    assert.equal(sessionSelectionIdentity({}), null)
  })

  it("looks up sessions explicitly and rejects ambiguous bare ids across machines", () => {
    const s1 = { id: "%1", machine: "m1", sessionId: "c1" }
    const s2 = { id: "%1", machine: "m2", sessionId: "c2" }
    const s3 = { id: "%3", machine: "m2", sessionId: "c3" }
    const fleet = [s1, s2, s3]

    // Ambiguous bare id returns null instead of guessing across machines.
    assert.equal(findSessionById("%1", fleet), null)
    // Unique bare id matches.
    assert.equal(findSessionById("%3", fleet), s3)
    // Exact selection key and minted identity disambiguate cleanly.
    const k2 = sessionSelectionKey(s2)
    assert.equal(findSessionById(k2, fleet), s2)
    assert.equal(findSessionById(sessionSelectionIdentity(s1), fleet), s1)
    assert.equal(findSessionByConversationId("c2", fleet), s2)
    assert.equal(findSessionByConversationId("missing", fleet), null)
  })
})

import { test } from "node:test"
import assert from "node:assert/strict"
import { skillOffer, skillResult } from "./skill-model.ts"

const reading = (
  claude: string,
  codex: string,
  outcomes: [string?, string?] = [],
  backups: [string?, string?] = [],
) => ({
  targets: [
    { assistant: "claude", path: "/h/.claude/skills/clawdline/SKILL.md", state: claude, outcome: outcomes[0], backup_path: backups[0] },
    { assistant: "codex", path: "/h/.agents/skills/clawdline/SKILL.md", state: codex, outcome: outcomes[1], backup_path: backups[1] },
  ],
})

test("a fresh machine is offered the install", () => {
  assert.deepEqual(skillOffer(reading("missing", "missing"), null), { kind: "install", signature: "claude:missing,codex:missing" })
})

test("an older stub of ours is offered as an update", () => {
  assert.deepEqual(skillOffer(reading("stale", "current"), null), { kind: "update", signature: "claude:stale" })
})

test("current or unreadable states are never offered", () => {
  for (const state of ["current", "unreadable"]) {
    assert.deepEqual(skillOffer(reading(state, state), null), { kind: "none" })
  }
})

test("locally modified or non-clawdline skill files offer an explicit back up and update action", () => {
  assert.deepEqual(skillOffer(reading("changed", "current"), null), {
    kind: "replace",
    signature: "claude:changed",
    assistants: ["Claude"],
    reason: "changed",
  })
  assert.deepEqual(skillOffer(reading("current", "other"), null), {
    kind: "replace",
    signature: "codex:other",
    assistants: ["Codex"],
    reason: "other",
  })
  assert.deepEqual(skillOffer(reading("changed", "other"), null), {
    kind: "replace",
    signature: "claude:changed,codex:other",
    assistants: ["Claude", "Codex"],
    reason: "mixed",
  })
  assert.deepEqual(skillOffer(reading("changed", "current"), "claude:changed"), { kind: "none" })
})

test("a dismissal holds until there is something new to say", () => {
  assert.deepEqual(skillOffer(reading("missing", "missing"), "claude:missing,codex:missing"), { kind: "none" })
  assert.equal(skillOffer(reading("stale", "stale"), "claude:missing,codex:missing").kind, "update")
})

test("an older daemon without the route offers nothing", () => {
  assert.deepEqual(skillOffer({ error: "not_implemented" }, null), { kind: "none" })
  assert.deepEqual(skillOffer(null, null), { kind: "none" })
})

test("a press reports installed, explicit replace needed, partial unreadable, or failed", () => {
  assert.deepEqual(skillResult(200, reading("current", "current", ["installed", "installed"])), {
    kind: "installed",
    backedUp: false,
  })
  assert.deepEqual(
    skillResult(200, reading("current", "current", ["updated", "skipped"], ["/s/skill/replaced-SKILL.md", undefined])),
    { kind: "installed", backedUp: true },
  )
  assert.deepEqual(skillResult(200, reading("changed", "current", ["skipped", "installed"])), {
    kind: "replace",
    signature: "claude:changed",
    assistants: ["Claude"],
    reason: "changed",
  })
  assert.deepEqual(skillResult(200, reading("current", "other", ["installed", "skipped"])), {
    kind: "replace",
    signature: "codex:other",
    assistants: ["Codex"],
    reason: "other",
  })
  assert.deepEqual(skillResult(200, reading("current", "unreadable", ["installed", "skipped"])), { kind: "partial" })
  assert.deepEqual(skillResult(200, reading("current", "missing", ["installed", "failed"])), { kind: "failed" })
  assert.deepEqual(skillResult(403, { error: "forbidden" }), { kind: "failed" })
})

// What this console carries, what it says when it does not, and the words it
// says it in: `node --test web/console/src/cloud/*.test.ts`.
//
// The lists themselves are generated from the vocabulary table, which is held
// to this machine's own catalog by `TestTheVocabularyTableIsTheBridgesCatalog`
// (internal/app/cloudops). This half is what the page does with the table: that the routes and the table cannot
// disagree, that a refusal names the word, that `info` reaches the machine and
// comes back as the status line's own read, and that the document's language
// is the catalog this build ships.
import { test } from "node:test"
import assert from "node:assert/strict"
import { readFileSync, readdirSync } from "node:fs"
import { dirname, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import type { SessionInfo } from "@clawdline/contract"
// @ts-expect-error -- a `.ts` path, for node; see session/order.test.ts.
import { ANSWERED_HERE, CARRIED, CARRY_TABLE, DEFERRED, DEFERRED_ASKED, MACHINE_ONLY, NO_MACHINE_ROUTE, usageOverviewQuery, machineOnly, notCarriedDetail, uncarried, uncarriedWordOf, words } from "./carry.ts"
// @ts-expect-error -- a `.ts` path, for node; see session/order.test.ts.
import { RelayReader, type CloudIdentity, type CloudRow, type CloudSessions } from "./relay-reader.ts"
// @ts-expect-error -- a `.ts` path, for node; see session/order.test.ts.
import { RelayWriter, writeRoute, type CloudWriteClient } from "./relay-writer.ts"
// @ts-expect-error -- a `.ts` path, for node; see session/order.test.ts.
import { BUILTIN_TAG, DEFAULT_TAG, bundledCatalog, catalogTag, catalogURL } from "./strings.ts"
// @ts-expect-error -- a `.ts` path, for node; see session/order.test.ts.
import { contextCell } from "../session/context.ts"

const here = dirname(fileURLToPath(import.meta.url))
const console_ = resolve(here, "../..")
const core_ = resolve(console_, "../core")

/** The `info` answer this daemon writes (`internal/transport/http/usage.go`). */
const INFO = {
  info: {
    session: { id: "s1", title: "clawdline-go", assistant: "claude", model: "claude-opus-5", cwd: "/tmp" },
    models: [],
    usage: { input: 1, output: 2, cacheRead: 3, cacheWrite: 4, total: 10, costUsd: 1.25 },
    context: { usedPercent: 62.4, usedTokens: 124_800, windowTokens: 200_000 },
  },
}

/** The `git` answer this daemon writes (`internal/transport/http/git.go`). */
const GIT = { git: { branch: "main", head: "46203ec", ahead: 46, behind: 0, clean: false, files: [{ path: "a.ts", kind: "modified", staged: false, unstaged: true }] } }

/**
 * The first `screen` answer after the lease lapsed, as this daemon writes it
 * (`internal/transport/http/screen.go`): nothing captured yet, so no `text`.
 */
const SCREEN = { screen: { id: "s1", backend: "iterm2", channel: "on-demand", askAgainAfterMs: 1000, captures: 0, pending: true, readable: true } }

class FakeMac implements CloudWriteClient {
  ready = true
  allowWrites = true
  sessionInventoryByMachine = new Map<string, unknown>([["mac-a", {}]])
  asked: string[] = []
  commands: string[] | null = null
  rows: CloudRow[] = [{ id: "s1", machine: "mac-a", session: "s1", identity: { machine: "mac-a", session: "s1" } }]
  events() {
    return () => undefined
  }
  machines() {
    return Promise.resolve({
      machines: [{ id: "mac-a", freshness: "current" as const }],
      syncing: false,
      retryAfterMs: 0,
    })
  }
  sessions(): Promise<CloudSessions> {
    return Promise.resolve({ sessions: this.rows, at: 1, scan: {} })
  }
  transcript() {
    return Promise.resolve({ id: "s1", entries: [], signature: "1", evidence: "transcript" })
  }
  tasks() {
    return Promise.resolve({ tasks: [] })
  }
  _machineRequest(machine: string, word: string, _body: Record<string, unknown>, kind: string) {
    this.asked.push(`${kind}:${machine}:${word}`)
    return Promise.resolve({ at: 100, [word.split(".")[1]]: [] })
  }
  machineDescriptor(machine: string) {
    return this.commands && machine === "mac-a" ? { machine: { commands: this.commands } } : null
  }
  info(identity: CloudIdentity) {
    this.asked.push("info:" + identity.session)
    return Promise.resolve(INFO)
  }
  skills(identity: CloudIdentity) {
    this.asked.push("skills:" + identity.session)
    return Promise.resolve({ skills: [{ name: "review", description: "Review work", source: "project" }] })
  }
  infoSummary(identity: CloudIdentity) {
    this.asked.push("infoSummary:" + identity.session)
    return Promise.resolve(INFO)
  }
  git(identity: CloudIdentity) {
    this.asked.push("git:" + identity.session)
    return Promise.resolve(GIT)
  }
  screen(identity: CloudIdentity) {
    this.asked.push("screen:" + identity.session)
    return Promise.resolve(this.screenAnswer)
  }
  screenAnswer: unknown = SCREEN
  send() {
    return Promise.resolve({})
  }
  answer() {
    return Promise.resolve({})
  }
  end() {
    return Promise.resolve({})
  }
  focus() {
    return Promise.resolve({})
  }
  places() {
    return Promise.resolve({})
  }
  pastSessions() {
    return Promise.resolve({})
  }
  startPlace() {
    return Promise.resolve({})
  }
  resumePlace() {
    return Promise.resolve({})
  }
  voice() {
    return Promise.resolve({})
  }
  snippets(identity: CloudIdentity) {
    this.asked.push("snippets:" + identity.machine + "/" + identity.session)
    return Promise.resolve({
      snippets: [
        { id: "sn-1", machine: "mac-a", scope: "global", title: "a title", body: "a body" },
        { id: "sn-2", machine: "mac-b", scope: "global", title: "elsewhere", body: "another machine's" },
      ],
      at: 9,
    })
  }
  createSnippet() {
    return Promise.resolve({})
  }
  updateSnippet() {
    return Promise.resolve({})
  }
  deleteSnippet() {
    return Promise.resolve({})
  }
  orderSnippets() {
    return Promise.resolve({})
  }
}

function seam(mac: FakeMac) {
  const reader = new RelayReader("mac-a", { now: () => 1_000, carry: CARRY_TABLE })
  const writer = new RelayWriter(reader.writeHost, { now: () => 1_000 })
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(mac)
  return reader
}

test("one word, one list, and every route names a word the table carries", () => {
  const seen = new Set<string>()
  for (const word of words()) {
    assert.equal(seen.has(word), false, word + " is in more than one list")
    seen.add(word)
  }
  // Every word a route can produce is a carried one. The types say so at
  // compile time (`Carried<K>`); this says so of the parser's actual output,
  // which is what reaches the machine.
  const routes: [string, string][] = [
    ["GET", "/v1/voice/copilot-work"],
    ["POST", "/v1/voice/copilot-work"],
    ["POST", "/v1/sessions/s1/codegraph-guidance"],
    ["POST", "/v1/tool-library"],
    ["POST", "/v1/tool-library/prepare"],
 ["POST","/v1/projects/p1/codegraph"],
 ["POST","/v1/sessions/s1/codegraph"],
    ["GET", "/v1/sessions/s1/native-terminal"],
    ["POST", "/v1/sessions/s1/native-terminal"],
    ["POST", "/v1/sessions/s1/send"],
    ["POST", "/v1/sessions/s1/key"],
    ["POST", "/v1/sessions/s1/close"],
    ["POST", "/v1/sessions/s1/focus"],
    ["GET", "/v1/sessions/s1/info"],
    ["GET", "/v1/sessions/s1/git"],
    ["GET", "/v1/sessions/s1/git/diff"],
    ["GET", "/v1/sessions/s1/screen"],
    ["GET", "/v1/browser/status"],
    ["GET", "/v1/browser/screenshot"],
    ["GET", "/v1/browser/activity"],
    ["POST", "/v1/browser/person"],
    ["POST", "/v1/browser/control"],
    ["POST", "/v1/browser/mute"],
    ["GET", "/v1/browser/settings"],
    ["POST", "/v1/browser/settings"],
    ["POST", "/v1/browser/stop"],
    ["GET", "/v1/browser/audit"],
    ["GET", "/v1/browser/setup"],
    ["POST", "/v1/browser/launch"],
    ["POST", "/v1/browser/reminder"],
    ["POST", "/v1/places/p1/start"],
    ["POST", "/v1/places/p1/resume/claude/abc"],
    ["POST", "/v1/places/p1/start/claude/as/architect"],
    ["POST", "/v1/places/p1/resume/claude/abc/as/architect"],
    ["POST", "/v1/voice"],
    ["POST", "/v1/voice/preview"],
    ["POST", "/v1/intents"],
    ["GET", "/v1/places"],
    ["DELETE", "/v1/places"],
    ["GET", "/v1/places/p1/sessions/claude"],
    ["GET", "/v1/artifacts/images/img-1"],
    ["POST", "/v1/push/subscribe"],
    ["POST", "/v1/push/unsubscribe"],
    ["POST", "/v1/push/test"],
    ["POST", "/v1/orchestrator/schedules"],
    ["PATCH", "/v1/orchestrator/schedules/sch-1"],
    ["DELETE", "/v1/orchestrator/schedules/sch-1"],
    ["POST", "/v1/orchestrator/schedules/sch-1/run"],
    ["POST", "/v1/snippets"],
    ["PATCH", "/v1/snippets/sn-1"],
    ["DELETE", "/v1/snippets/sn-1"],
    ["POST", "/v1/snippets/order"],
    ["POST", "/v1/projects/%2Frepo/worktrees/refresh"],
    ["DELETE", "/v1/projects/%2Frepo/worktrees/wt-0123456789abcdef01234567"],
    ["PUT", "/v1/projects/p1/files/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"],
    ["POST", "/v1/project-sync/mirror"],
    ["DELETE", "/v1/project-sync/mirror"],
    ["POST", "/v1/work/v2/items"],
    ["PATCH", "/v1/work/v2/items/w1"],
    ["POST", "/v1/work/v2/items/w1/cancel"],
    ["POST", "/v1/work/v2/items/w1/complete"],
    ["POST", "/v1/work/v2/items/w1/assign"],
    ["POST", "/v1/work/v2/items/w1/convert"],
    ["POST", "/v1/work/v2/items/w1/persona-suggestion"],
    ["POST", "/v1/work/v2/items/w1/remind"],
    ["GET", "/v1/work/v2/images/img1"],
    ["GET", "/v1/usage/sessions/c1"],
    ["GET", "/v1/usage/tasks/t1"],
    ["GET", "/v1/usage/items/w1"],
    ["GET", "/v1/usage/compare-compaction"],
    ["GET", "/v1/usage/compare-handoff"],
    ["GET", "/v1/usage/work-units"],
    ["GET", "/v1/usage/work-samples"],
    ["GET", "/v1/capacity"],
    ["GET", "/v1/settings/default-models"],
    ["POST", "/v1/settings/default-models"],
    ["GET", "/v1/notification-rules"],
    ["POST", "/v1/notification-rules"],
    ["GET", "/v1/settings/work-gates"],
    ["POST", "/v1/settings/work-gates"],
    ["GET", "/v1/machine/usage"],
    ["GET", "/v1/api-performance"],
    ["GET", "/v1/update"],
    ["GET", "/v1/update/fresh"],
    ["POST", "/v1/update/apply"],
    ["GET", "/v1/verifications"],
    ["GET", "/v1/verifications/v1"],
    ["POST", "/v1/verifications"],
    ["POST", "/v1/verifications/v1/notes"],
    ["POST", "/v1/verifications/v1/criteria/2"],
    ["POST", "/v1/verifications/v1/close"],
    ["DELETE", "/v1/verifications/v1"],
    ["POST", "/v1/work/v2/items/w1/images"],
    ["DELETE", "/v1/work/v2/items/w1/images/img1"],
    ["POST", "/v1/work/v2/session-todos/%251/t1/images"],
    ["POST", "/v1/work/v2/proposals/pr1/accept"],
    ["POST", "/v1/work/v2/session-todos/%251"],
    ["POST", "/v1/work/v2/session-todos/%251/t1/send"],
    ["POST", "/v1/work/v2/human-interventions/conversation%3A10000000-0000-4000-8000-000000000002/10000000-0000-4000-8000-000000000003/read"],
    ["POST", "/v1/sessions/s1/interrupt"],
    ["GET", "/v1/sessions/restorable"],
    ["POST", "/v1/sessions/restorable/restore"],
    ["POST", "/v1/sessions/restorable/dismiss"],
  ]
  for (const [method, path] of routes) {
    const word = writeRoute(method, path)?.word
    assert.ok(word, method + " " + path + " parses to no route")
    assert.ok(word! in CARRIED, method + " " + path + " asks for " + word + ", which CARRIED does not list")
  }
  // `/v1/transcript` and the two lists are carried by the reader rather than
  // by a route, and they are in the table for the same reason the rest are:
  // the guard reads the table.
  assert.ok("transcript" in CARRIED)
  assert.ok("schedules" in CARRIED)
  assert.ok("coordination.leases" in CARRIED)
  assert.ok("coordination.waits" in CARRIED)
  assert.ok("coordination.pauses" in CARRIED)
  assert.ok("snippets" in CARRIED)
  // Including the spoken-intent planner, Work v2 list/detail/search reads and person actions,
  // the single-schedule read, the versioned webhook-binding write, Git's per-file diff, icon copying and the
  // copied client's reconnect ask for every Session row, the token bill's three usage reads, the menu's stop and the
  // compaction comparison, the seven verification words, the Settings page's capacity read, two default-model words and two work-gate words, the three words that
  // offer back the sessions a reboot took away, the live screen, the machine dashboard's read, the update panel's read and its 「立即更新」. Keep the count beside the catalog so
  // a merge that adds a word cannot quietly leave this assertion behind.
  assert.ok("agent" in CARRIED)
  assert.ok("sessions.snapshot" in CARRIED)
  assert.ok("sessions.snapshot.initial" in CARRIED)
  assert.ok("usage.item" in CARRIED)
  assert.ok("interrupt" in CARRIED)
  assert.ok("usage.compare-compaction" in CARRIED)
  assert.ok("usage.compare-handoff" in CARRIED)
  assert.ok("usage.work-units" in CARRIED)
  assert.ok("usage.work-samples" in CARRIED)
  assert.ok("capacity" in CARRIED)
  assert.ok("provider-quotas" in CARRIED)
  assert.equal(CARRIED["provider-quotas-refresh"], "GET /v1/provider-quotas/refresh")
  assert.ok("default-models" in CARRIED)
  assert.ok("default-models-update" in CARRIED)
  assert.ok("notification-rules" in CARRIED)
  assert.ok("notification-rules-update" in CARRIED)
  assert.ok("work-gate-settings" in CARRIED)
  assert.ok("workflow-settings" in CARRIED)
  assert.ok("work-gate-settings-update" in CARRIED)
  assert.ok("workflow-settings-update" in CARRIED)
  assert.equal(CARRIED["integration-settings"], "GET /v1/settings/integrations")
  assert.equal(CARRIED["integration-settings-update"], "POST /v1/settings/integrations")
  assert.ok("machine-usage" in CARRIED)
  assert.ok("update" in CARRIED)
  assert.ok("update-apply" in CARRIED)
  assert.ok("verification.delete" in CARRIED)
  assert.ok("restore-sessions" in CARRIED)
  assert.ok("screen" in CARRIED)
  // And the Shell panel's read, which the phone needs as much as the desk.
  assert.ok("shell" in CARRIED)
  // The personas a start may name (docs/personas.md).
  assert.ok("personas" in CARRIED)
  // Archived Sessions (docs/session-archive.md): the swipe's 封存 and the
  // sidebar's Archive page, carried rather than deferred.
  assert.ok("archive-session" in CARRIED)
  assert.ok("archived-sessions" in CARRIED)
  assert.ok("restore-archived" in CARRIED)
  assert.ok("forget-archived" in CARRIED)
  assert.ok("project-file-list" in CARRIED)
  assert.ok("project-file-read" in CARRIED)
  assert.ok("project-file-save" in CARRIED)
  assert.ok("project-tree-list" in CARRIED)
  assert.ok("project-tree-read" in CARRIED)
  // Unify's plan and apply (docs/project-files.md §Unify): carried since the
  // Project settings block asks for them, and no longer deferred.
  assert.ok("project-unify-plan" in CARRIED)
  assert.ok("project-unify-apply" in CARRIED)
  assert.ok(!("project-unify-plan" in DEFERRED))
  assert.ok(!("project-unify-apply" in DEFERRED))
  // The fleet list's one machine-level title read (5ff7f4ee).
  assert.ok("sessions.list" in CARRIED)
  // An opened waiting Session's one row, asked when its question has not come.
  assert.ok("sessions.row" in CARRIED)
  assert.ok("session-snippets" in CARRIED)
  assert.ok("usage.overview" in CARRIED)
  assert.ok("direct-local-network-enable" in CARRIED)
  assert.equal(CARRIED["project-antigravity-consent-status"], "GET /v1/projects/{project}/antigravity-consent")
  assert.equal(CARRIED["project-antigravity-consent-change"], "POST /v1/projects/{project}/antigravity-consent")
  assert.ok(!("project-antigravity-consent-status" in DEFERRED))
  assert.ok(!("project-antigravity-consent-change" in DEFERRED))
  assert.equal(CARRIED["project-codegraph-build"],"POST /v1/projects/{project}/codegraph")
  assert.equal(CARRIED["session-codegraph-build"],"POST /v1/sessions/{id}/codegraph")
  // Issue sync's tracker connections and Retry (pages/work/IssueSync.tsx).
  assert.equal(CARRIED["jira-connect"], "POST /v1/integrations/jira")
  assert.equal(CARRIED["issue-sync.retry"], "POST /v1/issue-sync/{id}/retry")
  assert.equal(CARRIED["tools.catalog"],"GET /v1/tool-library")
  assert.equal(CARRIED["tools.save"],"POST /v1/tool-library")
  assert.equal(CARRIED["tools.prepare"],"POST /v1/tool-library/prepare")
  // The Ops documents list (docs/ops-documents.md).
  assert.equal(CARRIED["project-ops-list"], "GET /v1/projects/{project}/ops")
  assert.equal(CARRIED["project-ops-update"], "PATCH /v1/projects/{project}/ops/{id}")
  assert.equal(CARRIED["project-ops-resolve-request"], "POST /v1/projects/{project}/ops/{entry}/resolve-request")
  assert.equal(CARRIED["project-folder-create"], "POST /v1/project-folders?machine=")
  // The person's Dismiss on a stale decision (session/Todos.tsx).
  assert.equal(CARRIED["work.decision-dismiss"], "POST /v1/work/decisions/{id}/dismiss")
  // The Session Skill feed's still-state read for the conversations on screen (session/skill-feed-core.ts).
  assert.equal(CARRIED["squad-events.conversations"], "GET /v1/squad/events?conversation=&after=&limit=")
  // The Session list's role rows read their launch snapshots in one batch (session/skill-feed.ts).
  assert.equal(CARRIED["squad-session-snapshots"], "GET /v1/squad/session-snapshots?conversation=")
  // The voice cards on Settings (pages/settings/window/VoiceSettingsCards.tsx).
  assert.equal(CARRIED["voice-live-transcription"], "POST /v1/voice/live-transcription")
  assert.equal(CARRIED["voice-settings"], "GET /v1/settings/voice")
  // Every model picker reads the page machine's one catalog; Bots settings also asks the captured source.
  assert.equal(CARRIED["model-catalog"], "GET /v1/model-catalog")
  assert.equal(CARRIED["voice-settings-update"], "POST /v1/settings/voice")
  // Browser invitations, asked by the machine sheet directly (pages/devices/BrowserInvites.tsx).
  for (const word of ["browser-invite-start", "browser-invite-list", "browser-invite-status",
    "browser-invite-decide", "browser-invite-cancel", "browser-invite-revoke"] as const) {
    assert.match(CARRIED[word], /^BrowserInvites\.tsx /)
  }
  // The Devices page's directly signed-in group, read and revoked from Cloud (pages/devices/MachineAccess.tsx).
  for (const word of ["direct-devices", "direct-device-revoke"] as const) assert.match(CARRIED[word], /^MachineAccess\.tsx /)
  // The voice copilot: its Settings card, a call's client secret and the machine's briefing.
  assert.equal(CARRIED["copilot-settings"], "GET /v1/settings/copilot")
  assert.equal(CARRIED["copilot-settings-update"], "POST /v1/settings/copilot")
  assert.equal(CARRIED["copilot-session"], "POST /v1/voice/copilot-session")
  assert.equal(CARRIED["copilot-briefing"], "POST /v1/voice/copilot-briefing")
  assert.equal(CARRIED["copilot-decide"], "POST /v1/voice/copilot-decide")
  assert.equal(CARRIED["copilot-journal"], "POST /v1/voice/copilot-journal")
  assert.equal(CARRIED["copilot-github-changes"], "GET /v1/voice/copilot-github-changes")
  assert.equal(CARRIED["copilot-question"], "POST /v1/voice/copilot-question")
  assert.equal(CARRIED["copilot-recap"], "POST /v1/voice/copilot-recap")
  assert.equal(CARRIED["copilot-work"], "GET /v1/voice/copilot-work")
  assert.equal(CARRIED["copilot-work-update"], "POST /v1/voice/copilot-work")
  // Captured Bot sources preserve their own complete HTTP request and authority.
  const bots = {
    "project-assistants.projects": "captured Bot source GET /v1/project-assistant-targets",
    "project-assistants.routine-hook": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/routines/{id}/hook",
    "project-assistants.status": "captured Bot source GET /v1/project-assistants/status",
    "project-assistants.input": "captured Bot source GET /v1/project-assistants/{bot_id}/input",
    "project-assistants.upload": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/upload",
    "project-assistants.send-files": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/messages",
    "project-assistants.rename-artifact": "captured Bot source POST /v1/project-assistants/{bot_id}/artifacts/{artifact_id}/rename",
    "project-assistants.output": "captured Bot source GET /v1/project-assistants/{bot_id}/output",
    "project-assistants.list": "captured Bot source GET /v1/project-assistants",
    "project-assistants.create": "captured Bot source POST /v1/project-assistants",
    "project-assistants.get": "captured Bot source GET /v1/project-assistants/{bot_id}",
    "project-assistants.handoff-card": "captured Bot source GET /v1/project-assistants/{bot_id}/handoff-card",
    "project-assistants.handoff-card-write": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/handoff-card",
    "project-assistants.edit": "captured Bot source PATCH /v1/project-assistants/{command.key.bot_id}",
    "project-assistants.history": "captured Bot source GET /v1/project-assistants/{key.bot_id}/messages",
    "project-assistants.send": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/messages",
    "project-assistants.stop": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/stop",
    "project-assistants.answer": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/permissions/{offer_id}/answer",
    "project-assistants.read": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/read",
    "project-assistants.observed": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/observed",
    "project-assistants.events": "captured Bot source GET /v1/project-assistants/{key.bot_id}/events",
    "project-assistants.forget": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/memory/forget",
    "project-assistants.dream-undo": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/memory/dream-undo",
    "project-assistants.memory": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/memory",
    "project-assistants.visibility": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/visibility",
    "project-assistants.delete": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/delete",
    "project-assistants.rules": "captured Bot source GET /v1/project-assistants/{bot_id}/rules",
    "project-assistants.queue-edit": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/queue-edit",
    "project-assistants.send-now": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/send-now",
    "project-assistants.rule-remove": "captured Bot source POST /v1/project-assistants/{command.key.bot_id}/rules/remove",
    "project-assistants.memory-view": "captured Bot source GET /v1/project-assistants/{bot_id}/memory-view",
    "project-assistants.configuration": "captured Bot source GET /v1/project-assistants/{bot_id}/configuration",
    "project-assistants.configuration-profile": "captured Bot source GET /v1/project-assistants/{bot_id}/configuration",
    "project-assistants.react": "captured Bot source POST /v1/project-assistants/{bot_id}/react",
    "project-assistants.network-settings": "captured Bot source GET /v1/project-assistants/{bot_id}/network-settings",
    "project-assistants.network-settings-save": "captured Bot source POST /v1/project-assistants/{bot_id}/network-settings",
    "project-assistants.extensions": "captured Bot source GET /v1/project-assistants/{bot_id}/extensions",
    "project-assistants.login-profiles": "captured Bot source GET /v1/project-assistants/{bot_id}/login-profiles",
    "project-assistants.connector-credential": "captured Bot source POST /v1/project-assistants/{bot_id}/connector-credential",
    "project-assistants.connector-secret": "captured Bot source POST /v1/project-assistants/{bot_id}/connector-secret",
    "project-assistants.login-profile": "captured Bot source POST /v1/project-assistants/{bot_id}/login-profile",
    "project-assistants.view": "captured Bot source GET /v1/project-assistants/{key.bot_id}/view",
    "project-assistants.view-follow": "captured Bot source GET /v1/project-assistants/{key.bot_id}/view-follow",
    "project-assistants.export": "captured Bot source GET /v1/project-assistants/{bot_id}/export",
    "project-assistants.send-receipt": "captured Bot source GET /v1/project-assistants/{bot_id}/send-receipt",
    "project-assistants.shared-settings": "captured Bot source GET /v1/project-assistant-shared-settings",
    "project-assistants.shared-settings-save": "captured Bot source PUT /v1/project-assistant-shared-settings",
  } as const
  for (const word of Object.keys(bots) as (keyof typeof bots)[]) {
    assert.equal(CARRIED[word], bots[word], word)
    assert.ok(!(word in DEFERRED), word)
    assert.ok(!(word in NO_MACHINE_ROUTE), word)
  }
  assert.equal(CARRIED["session-boards.read"], "SessionBoards.tsx, captured machine GET /v1/orchestrator/session-boards")
  assert.equal(CARRIED["session-boards.inbox"], "SessionBoards.tsx, captured machine GET /v1/orchestrator/session-boards/inbox")
  assert.equal(CARRIED["session-boards.threads"], "SessionBoards.tsx, captured machine GET /v1/orchestrator/session-boards?view=threads")
  assert.equal(CARRIED["session-boards.change"], "SessionBoards.tsx, captured machine POST /v1/orchestrator/session-boards")
  assert.equal(CARRIED["project-assistants.group-react"], "captured Bot source POST /v1/project-assistants/rooms/groups/{command.key.bot_id}/reactions")
  // A Bots chat reads and acts on its Bot request cards through the captured source.
  assert.equal(CARRIED["bot-request.cards"], "captured Bot source GET /v1/bot-request/cards")
  assert.equal(CARRIED["bot-request.write"], "captured Bot source POST /v1/bot-request/cards/{id}/{action}")
  assert.equal(CARRIED["child-task-record"], "GET /v1/orchestrator/tasks/{id}/record")
  assert.equal(Object.keys(CARRIED).length, 351)
})

test("the Cloud coordination panel reads current leases, waits and pauses from its selected machine", async () => {
  const mac = new FakeMac()
  const reader = seam(mac)
  for (const name of ["leases", "waits", "pauses"]) {
    const path = `/v1/orchestrator/${name}`
    const response = await reader.fetch(path)
    assert.equal(response.status, 200, path)
    assert.deepEqual(await response.json(), { at: 100, [name]: [] })
    const row = reader.log[reader.log.length - 1]
    assert.equal(row.answer, "relay")
    assert.equal(row.word, `coordination.${name}`)
  }
  assert.deepEqual(mac.asked, [
    "read:mac-a:coordination.leases",
    "read:mac-a:coordination.waits",
    "read:mac-a:coordination.pauses",
  ])
})

test("a first Session recovery extends the wire only when the machine advertises the new word", () => {
  const source = readFileSync(resolve(console_, "src/legacy/js/net/cloud-client.js"), "utf8")
  assert.match(source, /SESSION_SNAPSHOT_INITIAL_COMMAND = "sessions\.snapshot\.initial"/)
})

test("every route the table says is answered here is answered here, with no word behind it", async () => {
  // `ANSWERED_HERE` used to be read by nothing, which is the same shape as the
  // defect this table was built for: a hand-written list of GET paths and no
  // way for it to notice it had stopped being true. The list is a claim about
  // the reader, so it is made of the reader.
  const mac = new FakeMac()
  const reader = seam(mac)
  for (const path of ANSWERED_HERE) {
    const res = await reader.fetch(path)
    assert.equal(res.status, 200, path + " is in ANSWERED_HERE and the seam does not answer it")
    const row = reader.log[reader.log.length - 1]
    assert.equal(row.path, path)
    assert.equal(row.answer, "local", path + " is answered here, so nothing was asked of the machine for it")
    assert.equal(row.word, undefined, path + " is in ANSWERED_HERE and names a Cloud word")
    assert.equal(uncarriedWordOf("GET", path), "", path + " stands for a word, so it is not answered here")
  }
  // And a route in neither list is still refused, so the list is what a page
  // can reach and not merely some of it. `/v1/board` stood here until this
  // console began asking for it; `/v1/devstacks` is no Cloud word at all.
  assert.equal((await reader.fetch("/v1/devstacks")).status, 501)
})

test("a route this console does not carry is refused by the word it stands for", async () => {
  const mac = new FakeMac()
  const reader = seam(mac)
  const res = await reader.fetch("/v1/sessions/s1/skills")
  assert.equal(res.status, 200)
  assert.deepEqual((await res.json() as { skills: { name: string }[] }).skills.map((skill) => skill.name), ["review"])
  assert.ok(mac.asked.includes("skills:s1"))
  assert.equal(uncarriedWordOf("GET", "/v1/snippets"), "", "the snippet list is carried, so it stands for nothing here")
  assert.equal(uncarried("snippets"), "", "a carried word has no refusal sentence")
  assert.equal(uncarriedWordOf("GET", "/v1/sessions/s1/documents"), "", "the document listing is carried")
  assert.equal(uncarriedWordOf("GET", "/v1/sessions/s1/documents/project/report.md"), "", "document text is carried")
  assert.equal(uncarriedWordOf("GET", "/v1/sessions/s1/screen"), "", "the live screen's read is carried")
  assert.equal(uncarried("screen"), "", "a carried word has no refusal sentence")
  assert.equal(uncarriedWordOf("GET", "/v1/sessions/s1/git"), "", "the Git panel's read is carried")
  assert.equal(uncarried("git"), "", "a carried word has no refusal sentence")
  // Retired v1 board reads have no Cloud word; current reads still do.
  assert.equal(uncarriedWordOf("GET", "/v1/work/board"), "")
  assert.match(notCarriedDetail("GET", "/v1/work/board"), /is not carried over Clawdline Cloud/)
  // Both a schedule in full and the schedule list are carried. The detail
  // sheet therefore reaches the selected machine instead of manufacturing a
  // Cloud refusal before it can show webhook state.
  assert.equal(uncarriedWordOf("GET", "/v1/orchestrator/schedules/sch-1"), "")
  assert.equal(uncarried("schedule"), "", "a carried single-schedule read has no refusal sentence")
  assert.equal(uncarriedWordOf("GET", "/v1/orchestrator/schedules"), "", "the list is carried, so it stands for nothing here")
  assert.equal(uncarried("schedules"), "", "a carried word has no refusal sentence")
  // And a route that is no Cloud word at all still says where to go.
  assert.match(notCarriedDetail("GET", "/v1/devstacks"), /is not carried over Clawdline Cloud/)
  assert.equal(uncarried("info"), "", "a carried word has no refusal sentence")
})

test("terminal HTTP routes remain local while hosted terminals use separate encrypted channels", async () => {
  const mac = new FakeMac()
  const reader = seam(mac)
  for (const path of ["/v1/terminals?project=p", "/v1/terminals/trm_x", "/v1/terminals/trm_x/stream?client=c", "/v1/terminals/trm_x/history"]) {
    const res = await reader.fetch(path)
    assert.equal(res.status, 501, path)
    const body = (await res.json()) as { error: string; detail: string }
    assert.equal(body.error, "cloud_not_carried", path + ": the code the screens choose their sentence by")
    assert.equal(body.detail, MACHINE_ONLY[0].sentence, path)
    assert.equal(uncarriedWordOf("GET", path), "", path + " stands for no Cloud word")
  }
  assert.equal(notCarriedDetail("POST", "/v1/terminals/trm_x/input"), MACHINE_ONLY[0].sentence)
  assert.equal(machineOnly("/v1/auth/devices/dev-1/revoke"), "", "a device route is not a terminal route")
  assert.equal(machineOnly("/v1/terminalsx"), "", "a prefix is a whole segment")
  // Only the existing assistant foreground grid crosses the generic Session rail.
  assert.deepEqual(words().filter(word=>/terminal/.test(word)).sort(),["native-terminal-input","native-terminal-screen"])
  assert.equal(mac.asked.length, 0, "nothing was asked of the machine")
})

/**
 * Every `/v1/…` path this console bundle spells, with the pieces it builds one
 * out of joined back together. That includes the shared core client where the
 * session route helpers live.
 *
 * A console route is rarely one literal: `"/v1/sessions/" + encodeURIComponent(id) + "/git"`
 * is three. So each line's double-quoted fragments are joined in the order
 * they appear with `X` where an expression stood, which turns that line into
 * `/v1/sessions/X/git` — a path `uncarriedWordOf` can be asked about. It is a
 * text scan and it is meant to be: it reads what a page would send, not what
 * a module exports, so a route reached through a helper is still found as
 * long as the helper spells the path.
 */
function consolePaths(): { path: string; where: string }[] {
  const out: { path: string; where: string }[] = []
  const walk = (dir: string, root: string, label: string) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = resolve(dir, entry.name)
      if (entry.isDirectory()) {
        // The seam is where a refusal is decided, not where a screen asks, and
        // its own tests spell every route on purpose.
        if (entry.name !== "cloud" && entry.name !== "node_modules") walk(full, root, label)
        continue
      }
      if (!/\.(ts|tsx|js)$/.test(entry.name) || /\.test\.[tj]sx?$/.test(entry.name)) continue
      const source = readFileSync(full, "utf8")
      source.split("\n").forEach((line, index) => {
        if (!line.includes('"/v1/')) return
        const fragments = [...line.matchAll(/"([^"\\]*)"/g)].map((m) => m[1])
        const start = fragments.findIndex((f) => f.startsWith("/v1/"))
        if (start < 0) return
        const lastQuote = line.lastIndexOf('"')
        const terminalExpression = /\+\s*[^,;]+[,;]?\s*$/.test(line.slice(lastQuote + 1)) ? "X" : ""
        const joined = fragments.slice(start).join("X") + terminalExpression
        out.push({ path: joined, where: label + "/" + full.slice(root.length + 1) + ":" + (index + 1) })
      })
    }
  }
  walk(resolve(console_, "src"), console_, "console")
  walk(resolve(core_, "src"), core_, "core")
  return out
}

test("a deferred word a screen in this console already asks for says so", () => {
  // **The guard `git` did not have.** `DEFERRED` says these are words "this
  // console does not ask for yet", and for `git` that had been false since
  // `legacy/git-bridge.ts` was copied in: 「Git 變更」 asked on every press,
  // the seam refused its own page, and nothing anywhere compared the sentence
  // with the tree it was written about. Classification was checked; the claim
  // was not.
  //
  // So the claim is checked, in both directions, against the paths this
  // console actually spells. Deferring stays legal — this is not a red light
  // for a word being in `DEFERRED` — but a deferral that is costing somebody a
  // screen has to be named in `DEFERRED_ASKED`, which makes it the roster a
  // person re-reads instead of a sentence nobody revisits.
  const asked = new Map<string, string>()
  for (const { path, where } of consolePaths()) {
    const word = uncarriedWordOf("GET", path)
    if (word && word in DEFERRED && !asked.has(word)) asked.set(word, where)
  }
  const listed = new Set<string>(DEFERRED_ASKED)
  for (const [word, where] of asked) {
    assert.ok(
      listed.has(word),
      word + " is in DEFERRED and " + where + " asks for it: the refusal is this console's own. " +
        "Carry the word, or name it in DEFERRED_ASKED so the deferral is visible.",
    )
  }
  for (const word of listed) {
    assert.ok(word in DEFERRED, word + " is in DEFERRED_ASKED and not in DEFERRED")
    assert.ok(asked.has(word), "DEFERRED_ASKED names " + word + " and no screen in this console asks for it any more")
  }
  assert.equal(asked.has("documents"), false, "the document listing is carried")
  assert.equal(asked.has("document"), false, "document text is carried")
  assert.equal(asked.has("screen"), false, "the live screen is carried, so no console route for it is a deferral")
})

test("every path the token bill reads is carried, so a phone reads the bill too", async () => {
  // The bill said "讀不到 token 帳單：這件事還不能經由 Clawdline Cloud 做" on
  // every phone until its three routes became words (2026-09-26). The scan
  // above reads only double-quoted paths, and the bill spells its paths as
  // template literals — so it is read here, from every file that asks the
  // token ledger anything, and each path it spells must parse to a carried
  // word. A route the bill adds later that nobody carries fails here by name.
  const asked: { path: string; where: string }[] = []
  const walk = (dir: string) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = resolve(dir, entry.name)
      if (entry.isDirectory()) {
        if (entry.name !== "cloud" && entry.name !== "node_modules") walk(full)
        continue
      }
      if (!/\.(ts|tsx|js)$/.test(entry.name) || /\.test\.[tj]sx?$/.test(entry.name)) continue
      readFileSync(full, "utf8").split("\n").forEach((line, index) => {
        for (const m of line.matchAll(/[`"'](\/v1\/usage[^`"']*)[`"']/g)) {
          asked.push({ path: m[1].replace(/\$\{[^}]*\}/g, "x1"), where: full.slice(console_.length + 1) + ":" + (index + 1) })
        }
      })
    }
  }
  walk(resolve(console_, "src"))
  assert.ok(asked.length >= 2, "the scan found " + asked.length + " token-bill paths; it has stopped reading this tree")
  // And every /v1/usage route the daemon's contract names, whether or not a
  // screen here asks it yet: `clawdline usage --compare-compaction` reads one
  // no page spells (2026-09-26), and a phone must be able to ask it too.
  const contract = resolve(console_, "../../api/v1/usage.schema.json")
  const named = new Set<string>()
  for (const m of readFileSync(contract, "utf8").matchAll(/GET (\/v1\/usage\/[a-z-]+(?:\/\{[a-z]+\})?)/g)) {
    named.add(m[1].replace(/\{[a-z]+\}/g, "x1"))
  }
  assert.ok(named.has("/v1/usage/compare-compaction"), "the contract scan found " + [...named].join(", "))
  assert.ok(named.has("/v1/usage/work-samples"), "the contract scan found " + [...named].join(", "))
  assert.ok(named.size >= 4, "the contract scan found " + named.size + " usage routes; it has stopped reading the contract")
  for (const path of named) asked.push({ path, where: "api/v1/usage.schema.json" })
  for (const { path, where } of asked) {
    const word = writeRoute("GET", path)?.word
    assert.ok(word && word in CARRIED, where + " reads " + path + ", which this console does not carry over Cloud")
  }

  // And carried means asked of the machine, not refused by the page.
  const mac = new FakeMac()
  const machineAsked: [string, unknown][] = []
  Object.assign(mac, {
    _machineRequest(_machine: string, word: string, body: unknown) {
      machineAsked.push([word, body])
      return Promise.resolve({ conversation: "c1", reason: "not_yet_read" })
    },
  })
  const reader = seam(mac)
  for (const { path } of asked) {
    const res = await reader.fetch(path)
    assert.equal(res.status, 200, path)
  }
  assert.deepEqual(machineAsked.map(([word]) => word).sort(), asked.map(({ path }) => writeRoute("GET", path)!.word).sort())
})

test("every verification route is carried, so the 驗收 page works on a phone", async () => {
  // The same guard the token bill has: the 驗收 page spells its routes as
  // template literals beside their method (`pages/verify/api.ts`), which the
  // double-quoted scan cannot see. Each one it spells, and each one the
  // contract names whether or not a page asks it yet, must parse to a
  // carried word. A route added later that nobody carries fails here by name.
  const asked: { method: string; path: string; where: string }[] = []
  const walk = (dir: string) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = resolve(dir, entry.name)
      if (entry.isDirectory()) {
        if (entry.name !== "cloud" && entry.name !== "node_modules") walk(full)
        continue
      }
      if (!/\.(ts|tsx|js)$/.test(entry.name) || /\.test\.[tj]sx?$/.test(entry.name)) continue
      readFileSync(full, "utf8").split("\n").forEach((line, index) => {
        for (const m of line.matchAll(/["'`](GET|POST|DELETE)["'`],\s*[`"'](\/v1\/verifications[^`"'?]*)/g)) {
          asked.push({ method: m[1], path: m[2].replace(/\$\{[^}]*\}/g, "1"), where: full.slice(console_.length + 1) + ":" + (index + 1) })
        }
      })
    }
  }
  walk(resolve(console_, "src"))
  assert.ok(asked.length >= 6, "the scan found " + asked.length + " verification paths; it has stopped reading this tree")
  const contract = resolve(console_, "../../api/v1/verifications.schema.json")
  const named = new Set<string>()
  for (const m of readFileSync(contract, "utf8").matchAll(/(GET|POST|DELETE) (\/v1\/verifications[a-z{}/]*)/g)) {
    named.add(m[1] + " " + m[2].replace(/\{[a-z]+\}/g, "1"))
  }
  assert.equal(named.size, 7, "the contract scan found " + [...named].join(", "))
  for (const route of named) {
    const [method, path] = route.split(" ")
    asked.push({ method, path, where: "api/v1/verifications.schema.json" })
  }
  for (const { method, path, where } of asked) {
    const word = writeRoute(method, path)?.word
    assert.ok(word && word in CARRIED && word.startsWith("verification."),
      where + " asks " + method + " " + path + ", which this console does not carry over Cloud")
  }
})

test("the Git panel's read reaches the machine, and its refusals keep their names", async () => {
  const mac = new FakeMac()
  const reader = seam(mac)

  const res = await reader.fetch("/v1/sessions/s1/git")
  assert.equal(res.status, 200)
  assert.deepEqual(mac.asked, ["git:s1"], "asked of the machine, under this page's identity for the row")
  const body = (await res.json()) as { git?: { ahead?: number; files?: unknown[] } }
  assert.equal(body.git?.ahead, 46)
  assert.equal(body.git?.files?.length, 1)
  const row = reader.log[reader.log.length - 1]
  assert.equal(row.word, "git")
  assert.equal(row.answer, "relay")

  // A refusal from the machine's own route crosses as its code, because that is
  // what the panel branches on (`legacy/git-bridge.ts`, `gitSentence`).
  mac.git = () => Promise.reject(Object.assign(new Error("not a repository"), { code: "not_a_repo", status: 404 }))
  const refused = await reader.fetch("/v1/sessions/s1/git")
  assert.equal(refused.status, 404)
  assert.equal(((await refused.json()) as { error: string }).error, "not_a_repo")

  // A missing row cannot prove the machine has removed the Session. The page
  // refuses the unverified target without addressing the raw id (F5).
  const gone = await reader.fetch("/v1/sessions/s9/git")
  assert.equal(gone.status, 409)
  assert.equal(((await gone.json()) as { error: string }).error, "session_unknown")
})

test("the live screen is a machine read of `screen` for the session, and its answer crosses as sent", async () => {
  const mac = new FakeMac()
  const reader = seam(mac)

  assert.equal(writeRoute("GET", "/v1/sessions/s1/screen")?.word, "screen")
  const res = await reader.fetch("/v1/sessions/s1/screen")
  assert.equal(res.status, 200, "the page asks the machine instead of refusing itself")
  assert.deepEqual(mac.asked, ["screen:s1"], "asked of the machine, under this page's identity for the row")
  const row = reader.log[reader.log.length - 1]
  assert.equal(row.word, "screen")
  assert.equal(row.answer, "relay")
  // The pending first read keeps its shape: no `text` is invented, and
  // `pending`/`readable` are the machine's, so the panel says 載入中 and asks again.
  assert.deepEqual(await res.json(), SCREEN)

  // A captured screen crosses with its text.
  mac.screenAnswer = { screen: { ...SCREEN.screen, captures: 1, pending: false, text: "hello\n", lines: 1, revision: "r1" } }
  const drawn = (await (await reader.fetch("/v1/sessions/s1/screen")).json()) as { screen?: { text?: string } }
  assert.equal(drawn.screen?.text, "hello\n")

  // A refusal from the machine's route keeps its code, which is what the panel
  // chooses its sentence by (`session/screen-state.ts`).
  mac.screen = () => Promise.reject(Object.assign(new Error("gone"), { code: "session_not_found", status: 404 }))
  const refused = await reader.fetch("/v1/sessions/s1/screen")
  assert.equal(refused.status, 404)
  assert.equal(((await refused.json()) as { error: string }).error, "session_not_found")

  // A missing row is unverified rather than proved absent (F5).
  const gone = await reader.fetch("/v1/sessions/s9/screen")
  assert.equal(gone.status, 409)
  assert.equal(((await gone.json()) as { error: string }).error, "session_unknown")
})

test("the status line's read reaches the machine, and its context cell draws", async () => {
  const mac = new FakeMac()
  const reader = seam(mac)

  const summary = await reader.fetch("/v1/sessions/s1/info?parts=summary")
  assert.equal(summary.status, 200)
  const full = await reader.fetch("/v1/sessions/s1/info")
  assert.equal(full.status, 200)
  assert.deepEqual(mac.asked, ["infoSummary:s1", "info:s1"], "each half is asked as its own read")

  // What `overlays/facts.ts` takes out of the answer, and what `StatusLine`
  // draws from it: before this the page never asked, so the cell stayed at
  // "Loading…" for as long as the session was open.
  const info = ((await full.json()) as { info?: SessionInfo }).info
  assert.ok(info)
  const cell = contextCell(info!.context, "tokens")
  assert.deepEqual(cell, { percent: 62, level: "warn", title: "ctx 62% (124,800 / 200,000 tokens)" })
  assert.equal(info!.usage?.costUsd, 1.25)

  const row = reader.log[reader.log.length - 1]
  assert.equal(row.word, "info")
  assert.equal(row.answer, "relay")
})

test("the seam says what this machine can do that this bundle never asks for", async () => {
  const mac = new FakeMac()
  const reader = seam(mac)
  assert.equal(reader.drift(), null, "no descriptor is not agreement")
  // A word this machine knows and this bundle does not ask for.
  // Every pair this test has used before — `board`, `snippets`, `git`,
  // `screen`, and then `shell` — became a carried word, which is exactly the
  // drift this assertion is about.
  mac.commands = [...Object.keys(CARRIED), "diagnostics.report"]
  assert.deepEqual(reader.drift(), { notCarried: ["diagnostics.report"], notOnThisMachine: [] })
  mac.commands = Object.keys(CARRIED).filter((word) => word !== "info")
  assert.deepEqual(reader.drift(), { notCarried: [], notOnThisMachine: ["info"] })

  // And it reaches this page's own log, once, the first time the list is read.
  mac.commands = [...Object.keys(CARRIED), "diagnostics.report"]
  const fresh = seam(mac)
  await fresh.fetch("/v1/sessions")
  await fresh.fetch("/v1/sessions")
  const said = fresh.log.filter((row) => row.code === "cloud_vocabulary_drift")
  assert.equal(said.length, 1, "said once, not on every reading")
  assert.equal(said[0].word, "diagnostics.report")
})

test("the words are this build's own catalog, and the document says which", async () => {
  // One file, shipped in the bundle and served by the daemon from the same
  // place (`public/catalogs/`), so there is nothing for it to drift from.
  const shipped = JSON.parse(readFileSync(resolve(console_, "public/catalogs", DEFAULT_TAG + ".json"), "utf8")) as Record<string, string>
  assert.equal(shipped.lang, DEFAULT_TAG, "the shipped catalog names the language it is in")
  assert.equal(shipped.dir, "ltr")

  // The document ships the tag the default catalog is in, so the page is not
  // in one language before the words land and another after.
  const document = readFileSync(resolve(console_, "index.html"), "utf8")
  assert.match(document, new RegExp(`<html lang="${DEFAULT_TAG}"`), "index.html does not ship " + DEFAULT_TAG)
  assert.equal(DEFAULT_TAG, BUILTIN_TAG)

  // A declaration with no aliases is the one on the hosted build, and it used
  // to mean no catalog at all rather than the default one.
  assert.equal(catalogTag({ build: "b1", strings: {} }, ["en-US"]), DEFAULT_TAG)
  assert.equal(catalogTag({ build: "b1", strings: {} }, []), DEFAULT_TAG)
  // Cloud and local use the same script-aware resolver; legacy aliases do not override it.
  const declared = { build: "b1", strings: { zh: "zh-Hans", "zh-hant": "zh-Hant", ja: "ja" } }
  assert.equal(catalogTag(declared, ["zh-Hant-TW", "en"]), "zh-Hant")
  assert.equal(catalogTag(declared, ["zh-Hant-CN"]), "zh-Hant")
  assert.equal(catalogTag(declared, ["zh-Hans-TW"]), "zh-Hans")
  assert.equal(catalogTag(declared, ["zh-Latn-TW"]), "en")
  assert.equal(catalogTag(declared, ["zh-CN"]), "zh-Hans")
  assert.equal(catalogTag(declared, ["de"]), "de")

  // Where it is read from: the build's immutable directory when the
  // declaration names one, the document's own otherwise.
  assert.equal(catalogURL(declared, "zh-Hant", "https://app.example/x/"), "/app/b1/catalogs/zh-Hant.json")
  assert.equal(
    catalogURL({ build: "", strings: {} }, "zh-Hant", "https://app.example/x/"),
    "https://app.example/x/catalogs/zh-Hant.json",
  )
})

test("the Cloud relay returns English for a damaged static catalog", async () => {
  const config = { build: "", strings: {} }
  const fetchDamaged = async () => ({ ok: true, json: async () => ({ lang: "ja", dir: "ltr", "legacy.webMenu": "" }) }) as Response
  const answer = await bundledCatalog(config, ["ja-JP"], "https://app.example/", fetchDamaged as typeof fetch)
  assert.equal(answer.lang, "en")
  assert.equal(answer["legacy.webMenu"], "Menu")
})

test("the capacity block's read is carried, so the block a capacity push names opens on a phone", () => {
  // Every capacity push ends by naming the Settings page's capacity block, and
  // the phone that got the push is where it is read. The block spells its path
  // beside its method (`pages/settings/capacity.ts`); the double-quoted scan
  // above would see it too, but this names the one screen and the one route.
  const source = readFileSync(resolve(console_, "src/pages/settings/capacity.ts"), "utf8")
  const asked = [...source.matchAll(/"(GET)",\s*"(\/v1\/capacity[^"?]*)"/g)].map((m) => [m[1], m[2]])
  assert.deepEqual(asked, [["GET", "/v1/capacity"]], "the block's read is no longer spelled where this test looks")
  assert.equal(writeRoute("GET", "/v1/capacity")?.word, "capacity")
  assert.ok("capacity" in CARRIED)
})

test("the default-model block stays visible on Cloud and asks only its narrow route", () => {
  const block = readFileSync(resolve(console_, "src/pages/settings/DefaultModelsBlock.tsx"), "utf8")
  const api = readFileSync(resolve(console_, "src/pages/settings/api.ts"), "utf8")
  assert.equal(writeRoute("GET", "/v1/settings/default-models")?.word, "default-models")
  assert.equal(writeRoute("POST", "/v1/settings/default-models")?.word, "default-models-update")
  assert.equal(writeRoute("GET", "/v1/notification-rules")?.word, "notification-rules")
  assert.equal(writeRoute("POST", "/v1/notification-rules")?.word, "notification-rules-update")
})

test("the work-gate block stays visible on Cloud and asks only its narrow route", () => {
  const block = readFileSync(resolve(console_, "src/pages/settings/GateSettingsBlock.tsx"), "utf8")
  const page = readFileSync(resolve(console_, "src/pages/settings.tsx"), "utf8")
  const api = readFileSync(resolve(console_, "src/pages/settings/api.ts"), "utf8")
  assert.match(page, /<GateSettingsBlock shown=\{shown && tab === 1\} \/>/)
  assert.equal(writeRoute("GET", "/v1/settings/work-gates")?.word, "work-gate-settings")
  assert.equal(writeRoute("GET", "/v1/settings/workflow")?.word, "workflow-settings")
  assert.equal(writeRoute("POST", "/v1/settings/work-gates")?.word, "work-gate-settings-update")
  assert.equal(writeRoute("POST", "/v1/settings/workflow")?.word, "workflow-settings-update")
})

test("full browser machine settings stay on the local console", () => {
  const page = readFileSync(resolve(console_, "src/pages/settings.tsx"), "utf8")
  const api = readFileSync(resolve(console_, "src/pages/settings/api.ts"), "utf8")
  assert.match(api, /"\/v1\/settings\/browser"/)
  assert.equal(writeRoute("GET", "/v1/settings/browser"), null)
  assert.equal(writeRoute("POST", "/v1/settings/browser"), null)
})


test("usage overview query carries only a real period and one unmodified opaque project", () => {
  assert.deepEqual(usageOverviewQuery(new URLSearchParams()), { days: "7" })
  assert.deepEqual(usageOverviewQuery(new URLSearchParams("days=28&project=a%2Fb%26c")), { days: "28", project: "a/b&c" })
  assert.deepEqual(usageOverviewQuery(new URLSearchParams("days=7&project=")), { days: "7" })
  for (const query of ["days=", "days=7.0", "days=-7", "days=28&days=28", "project=a&project=", "machine=b", "project=%1F"]) {
    assert.equal(usageOverviewQuery(new URLSearchParams(query)), null, query)
  }
})

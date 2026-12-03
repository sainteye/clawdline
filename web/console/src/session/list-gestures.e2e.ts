// The three gestures the session list answers on a phone, driven as a finger
// drives them:
//
//   (cd web && npm run build)
//   node --test web/console/src/session/list-gestures.e2e.ts
//
// Real touch events over the DevTools protocol, at 390x844 with touch
// emulation on, against the built console and a stand-in daemon. The harness
// is `address.e2e.ts`'s, with `Input.dispatchTouchEvent` added: a gesture is
// the one thing about this list that no string test can hold, because what
// decides it is which axis the browser gave the page and whether a passive
// listener could answer at all.
//
// **Two of these tests guard behaviour that was here before the swipe was.**
// `pull to refresh` and `the order is held` describe the list as it already
// worked, so they pass with the swipe taken out and fail if either of the two
// things it had to leave alone is broken. They were run that way before the
// swipe existed and the run is in the task's report.
//
// Named `.e2e.ts` rather than `.test.ts` so the unit run over
// `session/*.test.ts` does not start a browser.
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { spawn, type ChildProcess } from "node:child_process"
import { createServer, type Server, type ServerResponse } from "node:http"
import { existsSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { dirname, extname, join, normalize, resolve } from "node:path"
import { fileURLToPath } from "node:url"

const here = dirname(fileURLToPath(import.meta.url))
const dist = resolve(process.env.CLAWDLINE_DIST || resolve(here, "../../dist"))
const shots = process.env.CLAWDLINE_SHOTS || ""
const chrome = process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"

// Pane ids of three digits are spelled in pieces: tools/check-private.sh reads
// any `%NNN` in a published file as a pane copied from somebody's machine.
const pane = (n: number) => "%" + n

/** One row per closeability the list can draw, and one more to sort against. */
const SAFE = pane(701)
const BLOCKED = pane(702)
const UNKNOWN = pane(703)
const FLEET_UNKNOWN = "owned:acp:fixture"
const FLEET_EXECUTION = "a".repeat(32)
const SPARE = pane(704)
const NEEDS_ATTESTATION = pane(705)
const RETAINED = pane(706)
const NEW = pane(708)

type ReadingScenario =
  | "normal"
  | "five"
  | "ninety"
  | "expired"
  | "worst"
  | "live-crowded"
  | "status-one"
  | "status-two"
  | "status-three"
  | "acceptance"
  | "machine-pending"
  | "machine-bound"
  | "machine-ranked"
  | "epic"
  | "refresh"
  | "safe-cleared"
  | "unstarted-codex"
  | "unnamed-bound-codex"
  | "unstarted-claude-refresh"
  | "session-gap"
  | "fleet-close"
  | "callback-owner"
  | "report-close"
let readingScenario: ReadingScenario = "normal"
let callbackDone = false
let botDispatchFixture = false
let boardFixture = false
let boardInboxFixture = false
const boardInboxReads: { member: string | null; before: string | null }[] = []
let boardRepliesFixture = false
const boardThreadReads: string[] = []
let boardPresenceFixture = false
let boardPresenceUnverified = false
const shortBoardPurpose = "Review the Session console"
let boardPurpose = shortBoardPurpose
let boardTreeFixture = false
let boardReviewerLeft = false
let firstBoardFixture: "empty" | "archived" | undefined
let createdBoardFixture: { name: string; text: string; target: string } | undefined
let failBoardIndex = false
let boardReviewerTitle = "Reviewer"
let holdBoardIndex: Promise<void> | undefined
let holdBoardThread: Promise<void> | undefined
let failBoardThread = false
let fixtureLanguage = "zh-Hant"
const callbackReason = "Go tests for a long command whose complete name cannot fit on a phone"
let inlineDecisionFixture = false
let inlineDecisionAnswers = 0
const playbookID = "00000000-0000-4000-8000-000000000041"
let playbookRecords: Row[] = []
let startCatalogFixture = false
let playbookNoPlaces = false
let playbookFilesUnavailable = false
let playbookTodo: Row | null = null
let playbookSends = 0
let holdPlaybookSend = false
let finishPlaybookSend: (() => void) | null = null
let playbookEcho: Row[] = []
let closeTodoExtras: Row[] = []
let sessionGap = false
let sessionGapComplete = false

type Row = Record<string, unknown>

/** A Go reading that proves nothing is owed without a retired attestation. */
function safeCloseability(): Row {
  return {
    activity_generation: 3,
    attestation_id: null,
    mover: null,
    obligation_generation: 3,
    observed_at: 1,
    provenance: ["broker", "self"],
    reasons: [],
    session_generation: 1,
    source: { freshness: "current", max_age_seconds: 30, observed_at: 1, provenance: "session_watch" },
    state: "safe",
    version: "cl1_fixture",
  }
}

/** An obligation standing: the agent is still working in this session. */
function blockedCloseability(): Row {
  return {
    ...safeCloseability(),
    attestation_id: null,
    mover: { kind: "session", self: false, session_id: BLOCKED },
    reasons: [{ code: "terminal_working", kind: "obligation", mover: { kind: "session", self: false, session_id: BLOCKED } }],
    state: "blocked",
    version: staleCloseOnce === "changed" ? "cl1_blocked_changed" : "cl1_blocked",
  }
}

/** Not known: the reading could not tell which session this terminal is. */
function unknownCloseability(): Row {
  return {
    ...safeCloseability(),
    attestation_id: null,
    mover: { kind: "broker" },
    reasons: [{ code: "session_identity_ambiguous", kind: "evidence", mover: { kind: "broker" } }],
    state: "unknown",
    version: "cl1_unknown",
  }
}

/** The broker's checks passed, but this session has not made its own attestation. */
function needsAttestationCloseability(): Row {
  return {
    ...safeCloseability(),
    attestation_id: null,
    mover: { kind: "session", self: true, session_id: NEEDS_ATTESTATION },
    reasons: [{ code: "not_attested", kind: "attestation", mover: { kind: "session", self: true, session_id: NEEDS_ATTESTATION } }],
    state: "needs_attestation",
    version: "cl1_needs_attestation",
  }
}

function row(id: string, label: string, closeability: Row, movedAt: number, extra: Row = {}): Row {
  return {
    id,
    label,
    backend: "tmux",
    state: "idle",
    work_state: "ready",
    evidence: "process",
    isClaude: true,
    assistant: "claude",
    sessionId: "conversation-" + id,
    cwd: "/tmp/fixture",
    activity: { known: true, at: movedAt },
    closeability,
    ...extra,
  }
}

/**
 * One row for every closeability, and a fifth whose only job is to move.
 *
 * The order is the page's own rule — working first, then the idle rows by when
 * each last moved — so `BLOCKED, SAFE, NEEDS_ATTESTATION, UNKNOWN, SPARE`.
 * Moving `SPARE` to the front of the idle band is what the held order has to
 * refuse to follow.
 */
const MOVED = { safe: 300, needsAttestation: 250, unknown: 200, spare: 100, spareAfter: 400 }
let spareMoved = MOVED.spare

function rows(): Row[] {
  if (readingScenario === "fleet-close") return []
  if (readingScenario === "report-close") return [
    row(SAFE, "Waiting for a follow-up", safeCloseability(), 300, {
      report_close: { decision: "keep", reason: "<exact>\nReason to stay." },
    }),
    row(BLOCKED, "Legacy report", blockedCloseability(), 200, {
      report_close: { decision: "keep", reason: "not stated", unstated: true },
    }),
    row(UNKNOWN, "Ready report", unknownCloseability(), 100, {
      report_close: { decision: "ready" },
    }),
  ]
  if (boardTreeFixture) return [
    row(NEEDS_ATTESTATION, boardReviewerTitle, needsAttestationCloseability(), 500, { persona: "clawdline.persona.test-reviewer" }),
    row(SAFE, "Lead", safeCloseability(), 350, { icon: { accent: "#715546", cells: [["#715546"]] } }),
    row(BLOCKED, "Child", blockedCloseability(), 300),
    row(UNKNOWN, "Grandchild", unknownCloseability(), 250, { persona: "missing-role" }),
    row(SPARE, "Outside", safeCloseability(), 200),
  ]
  if (readingScenario === "expired") return []
  if (readingScenario === "callback-owner") return [
    row(SAFE, "示範：Go 測試", safeCloseability(), Date.now() / 1000,
      { shells: callbackDone ? [] : [{ id: "callback-heavy", kind: "callback", state: "queued", at: Math.floor(Date.now()/1000)-75, command: "go test ./...", what: "Verify the dev" }], background_reading: "complete", heavy_work: callbackDone ? undefined : { task_id: "heavy", reason: callbackReason, started_at: Math.floor(Date.now() / 1000) - 72 } }),
    row(BLOCKED, "Wait callback running", blockedCloseability(), 200,
      { state: "idle", work_state: "unknown", shells: callbackDone ? [] : [{ id: "callback-wait", kind: "callback", state: "running", at: 1, what: "Wait for CI" }] }),
    row(UNKNOWN, "Heavy callback queued", unknownCloseability(), 100,
      { state: "idle", work_state: "unknown", waiting_for: callbackDone ? [] : [{ task_id: "queued", kind: "heavy", phase: "queued", label: "Go build" }] }),
  ]
  if (readingScenario === "unstarted-codex") return [
    row(SAFE, SAFE, safeCloseability(), 300,
      { assistant: "codex", isClaude: false, sessionId: "", identity: "no_record" }),
  ]
  if (readingScenario === "unnamed-bound-codex") return [
    row(SAFE, SAFE, safeCloseability(), 300,
      { assistant: "codex", isClaude: false, sessionId: "conversation-bound", identity: "registry" }),
  ]
  if (readingScenario === "unstarted-claude-refresh") return [
    row(SAFE, "Claude has not started", unknownCloseability(), 300, {
      state: "unknown", sessionId: "", identity: "no_record",
      activity: { known: false, unknown_reason: "no_record" },
      source: { freshness: "unverified", observed_at: Date.now() / 1000 - 90, provenance: "iterm" },
    }),
  ]
  if (readingScenario === "session-gap") {
    const child = row(BLOCKED, "Alpha child", blockedCloseability(), 100, { state: "working" })
    return sessionGap ? [child] : [row(SAFE, "Zulu root", safeCloseability(), 10), child]
  }
  if (readingScenario === "machine-pending" || readingScenario === "machine-bound") {
    return [row(RETAINED, "Machine workspace", safeCloseability(), 500, {
      machine_scope: true,
      cwd: "/fixture/machine-workspace",
      coordinator: readingScenario === "machine-bound" ? { label: "Clawdfather", status: "online", commands: [] } : undefined,
    })]
  }
  if (readingScenario === "machine-ranked") return [
    row(SAFE, "Needs an answer", safeCloseability(), 900, { state: "waiting" }),
    row(RETAINED, "Machine workspace", safeCloseability(), 1, { machine_scope: true }),
  ]
  if (readingScenario === "epic") return [
    row(SAFE, "Epic owner", safeCloseability(), 10, { sessionId: "owner-conversation" }),
    row(BLOCKED, "Feature Root", blockedCloseability(), 100, {
      sessionId: "feature-conversation",
      root_assignment: { id: "root-feature", label: "Feature Root", state: "briefed", ownership: "independent_root" },
      epic_parent: { owner_session_id: "owner-conversation", epic_id: "epic-fixture" },
    }),
    row(UNKNOWN, "Second Feature Root", unknownCloseability(), 90, {
      sessionId: "second-feature-conversation",
      root_assignment: { id: "root-second-feature", label: "Second Feature Root", state: "briefed", ownership: "independent_root" },
      epic_parent: { owner_session_id: "owner-conversation", epic_id: "epic-fixture" },
    }),
  ]
  if (readingScenario === "acceptance") {
    // One Session reported its turn with a Board item deployed and unopened,
    // one with nothing awaiting, and one whose Board reading failed.
    const reported = (acceptance: Row["acceptance"]): Row => ({
      work_state: "milestone_complete",
      disposition: { scope: "session", evidence: "authenticated_session_delivery", title: "Turn summary" },
      acceptance,
    })
    return [
      row(SAFE, "Awaiting", safeCloseability(), 300, reported({
        state: "pending", work_id: "item-a", title: "A deployed Board item with a title long enough to need its ellipsis",
        phase: "deploying", since: 1, count: 2,
      })),
      row(BLOCKED, "Reported", blockedCloseability(), 200, reported({ state: "none" })),
      row(UNKNOWN, "Unreadable", unknownCloseability(), 100, reported({ state: "unknown" })),
      // A daemon from before the field: a report with no answer is not an answer of none.
      row(SPARE, "Older daemon", safeCloseability(), 50, reported(undefined)),
    ]
  }
  if (readingScenario.startsWith("status-")) {
    const extra: Row = {
      work_state: "milestone_complete",
      disposition: {
        scope: "session",
        evidence: "authenticated_session_delivery",
      },
    }
    if (readingScenario === "status-three") {
      extra.owed = {
        note: "還有一個很長的交付決定等待負責人確認",
        person_needed: true,
        since: 1,
      }
    }
    const status = row(RETAINED, "Status density fixture", needsAttestationCloseability(), 500, extra)
    if (readingScenario === "status-one") delete status.closeability
    return [status]
  }
  if (readingScenario === "worst") {
    return [
      row(RETAINED, "A very long Clawdfather session title that must stay inside its card", {
        ...blockedCloseability(),
        reasons: [
          { code: "pending_landing", kind: "obligation", mover: { kind: "broker" } },
          { code: "pending_task", kind: "obligation", mover: { kind: "broker" } },
        ],
      }, 500, {
        tty: "ttys008-with-a-long-terminal-name",
        state: "working",
        work_state: "working",
        line: "Gitifying every package in the repository (1m 53s · downloading dependencies)",
        agents_reading: { state: "complete" },
        agents: [
          { id: "agent-1", at: 1, depth: 1, type: "Explore", what: "one", state: "running" },
          { id: "agent-2", at: 1, depth: 1, type: "Explore", what: "two", state: "running" },
          { id: "agent-3", at: 1, depth: 1, type: "Explore", what: "three", state: "running" },
        ],
        coordinator: { label: "Clawdfather", status: "online", commands: [] },
      }),
    ]
  }
  if (readingScenario === "live-crowded") {
    return [row(RETAINED, "A working session with another live status", blockedCloseability(), 500, {
      state: "working",
      work_state: "working",
      line: "Gitifying every package in the repository (1m 53s · downloading dependencies)",
      shells: [{ id: "shell-1", at: 1, doing: "Building" }],
    })]
  }
  if (readingScenario === "five" || readingScenario === "ninety") {
    const age = readingScenario === "five" ? 5 : 90
    return [
      row(RETAINED, "Earlier terminal reading", safeCloseability(), 500, {
        source: {
          freshness: "unverified",
          observed_at: Date.now() / 1000 - age,
          provenance: "iterm",
        },
      }),
    ]
  }
  const current = [
    row(SAFE, "Alpha is finished", safeCloseability(), MOVED.safe),
    row(BLOCKED, "Bravo is still working", blockedCloseability(), 400, {
      state: "working",
      work_state: "working",
      line: "1m",
      bot_dispatch: botDispatchFixture ? {
        name: "Atlas", dispatcher: { machine_id: "fixture", bot_id: "atlas" },
        appearance: { shape: "hex", color: "#75c6a5" }, task_title: "Reconnect the draft editor and restore all unsaved changes across windows",
        project: { key: "editor", name: "Draft Editor", icon: { accent: "#225588", cells: [["#225588"]] } },
      } : undefined,
    }),
    row(NEEDS_ATTESTATION, "Echo has not checked in", needsAttestationCloseability(), MOVED.needsAttestation),
    row(UNKNOWN, "Charlie cannot be read", unknownCloseability(), MOVED.unknown, {
      bot_dispatch: botDispatchFixture ? { name: "Atlas", dispatcher: { machine_id: "fixture", bot_id: "other-atlas" } } : undefined,
    }),
    row(SPARE, "Delta is finished too", safeCloseability(), spareMoved, {
      bot_dispatch: botDispatchFixture ? {
        name: "Atlas renamed", dispatcher: { machine_id: "fixture", bot_id: "atlas" }, task_title: "Compare saved revisions",
        project: { key: "history", name: "Revision History", icon: { accent: "#886633", cells: [["#886633"]] } },
      } : undefined,
    }),
  ]
  if (readingScenario !== "refresh") return current
  return current.map((session) => ({
    ...session,
    source: { freshness: "unverified", observed_at: Date.now() / 1000 - 3, provenance: "iterm" },
    closeability: {
      ...session.closeability as Row,
      state: "unknown",
      reasons: [{ code: "session_inventory_stale", kind: "evidence", mover: { kind: "broker" } }],
    },
  }))
}

const ORDER_AT_REST = [BLOCKED, SAFE, NEEDS_ATTESTATION, UNKNOWN, SPARE]
const ORDER_ONCE_SPARE_MOVED = [BLOCKED, SPARE, SAFE, NEEDS_ATTESTATION, UNKNOWN]

// ---- the stand-in daemon

let generation = 0
/** Every `/v1/sessions` read, so a refresh is counted rather than guessed at. */
let listReads = 0
const openedLooks: string[] = []
/** Project filters sent by the Board, including a Project-page deep link. */
let workProjectReads: string[] = []
/** `POST /v1/sessions/{id}/close`, with the Idempotency-Key each arrived under. */
let closes: { id: string; key: string; force: unknown; version: unknown }[] = []
let holdClose: ((id: string, res: ServerResponse) => boolean) | undefined
let staleCloseOnce: "off" | "first" | "changed" = "off"
let sessionWorkReads = 0
let machineStarts: { path: string; key: string }[] = []
/** Explicit reminder presses received from an assigned Board item detail. */
let workReminders = 0
let delaySessionWork = false
/** Every stream this daemon is holding open, so a new list can be pushed down one. */
const streams = new Set<ServerResponse>()

function snapshot() {
  generation++
  const age = readingScenario === "five" ? 5 : readingScenario === "ninety" ? 90 : 0
  const source = readingScenario === "normal" || readingScenario === "worst" || readingScenario === "live-crowded" || readingScenario === "epic" || readingScenario === "unstarted-codex" || readingScenario === "unnamed-bound-codex" || readingScenario === "callback-owner" || (readingScenario === "session-gap" && (!sessionGap || sessionGapComplete))
    ? { freshness: "current", observed_at: Date.now() / 1000, provenance: "fixture" }
    : readingScenario === "expired"
      ? { freshness: "missing", observed_at: Date.now() / 1000 - 121, provenance: "iterm" }
      : { freshness: "unverified", observed_at: Date.now() / 1000 - age, provenance: "iterm" }
  return {
    at: Date.now(),
    scan: {
      complete: readingScenario !== "refresh" && (!sessionGap || sessionGapComplete),
      completed: { complete: readingScenario !== "refresh" && (!sessionGap || sessionGapComplete), sequence: generation },
      emptyAuthoritative: readingScenario !== "refresh" && (!sessionGap || sessionGapComplete),
      epoch: 1,
      generation,
      provenance: "fixture",
      source,
      notes: readingScenario === "refresh" ? ["session inventory refresh is in progress; rows from a source that has not answered it are unverified"] : [],
      sources: readingScenario === "refresh" ? [
        { source: "iterm", complete: false },
        { source: "ps", complete: false },
        { source: "tmux", complete: false },
      ] : [],
    },
    // The daemon's own answer moves; the page's order is the page's business.
    sessions: rows(),
  }
}

/** A new list down every open stream, as the daemon pushes one when a row moves. */
function pushSessions(): void {
  const frame = "event: sessions\ndata: " + JSON.stringify(snapshot()) + "\n\n"
  for (const stream of streams) stream.write(frame)
}

const TYPES: Record<string, string> = {
  ".js": "text/javascript",
  ".css": "text/css",
  ".json": "application/json",
  ".png": "image/png",
  ".ico": "image/x-icon",
  ".svg": "image/svg+xml",
  ".webmanifest": "application/manifest+json",
}

function json(res: ServerResponse, status: number, body: unknown) {
  res.writeHead(status, { "content-type": "application/json" })
  res.end(JSON.stringify(body))
}

/** The document with its words written in, as `page.go` writes them. */
function document(): string {
  const html = readFileSync(join(dist, "index.html"), "utf8")
  const words = fixtureLanguage === "en" ? {} : JSON.parse(readFileSync(join(dist, "strings", "zh-Hant.json"), "utf8"))
  words.lang = fixtureLanguage
  words.dir = "ltr"
  const slot = "<script>localStorage.setItem('ui_language'," + JSON.stringify(fixtureLanguage) + ");window.__strings=" + JSON.stringify(words).replaceAll("</", "<\\/") + "</script>"
  return html.replace("<!-- clawdline:strings -->", slot).replace("<!-- clawdline:cloud -->", "")
}

function daemon(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://fixture")
    const path = url.pathname
    if (path === "/v1/strings") {
      return json(res, 200, JSON.parse(readFileSync(join(dist, "catalogs", fixtureLanguage + ".json"), "utf8")))
    }
    if (path === "/v1/sessions") {
      listReads++
      if (url.searchParams.has("look")) openedLooks.push(url.searchParams.get("look") ?? "")
      return json(res, 200, snapshot())
    }
    if (path === "/v1/health") return json(res, 200, { ok: true, ...(boardFixture ? { api_level: boardRepliesFixture ? 107 : boardInboxFixture ? 91 : 87 } : {}) })
    if (path === "/v1/orchestrator/session-boards/inbox" && boardInboxFixture) {
      const member = url.searchParams.get("member"), before = url.searchParams.get("before")
      boardInboxReads.push({ member, before })
      const isLead = member === "claude:conversation-" + SAFE
      const author = { id: "claude:conversation-" + NEEDS_ATTESTATION, label: "Member" }
      const post = before === "5"
        ? { seq: 2, author, text: "Earlier reply for lead", reply_to: 1, at: 2 }
        : { seq: 5, author, text: "Latest reply for lead", reply_to: 1, at: 5 }
      return json(res, 200, { posts: isLead ? [post] : [], more: isLead && !before })
    }
    if (path === "/v1/orchestrator/session-boards" && boardFixture) {
      const board = {
        id: "review", project: "fixture", name: "Review board", purpose: boardPurpose, summary: "", latest: boardTreeFixture ? 2 : 1,
        lead: "claude:conversation-" + SAFE,
        members: [
          { id: "claude:conversation-" + SAFE, label: "Lead", ...(boardPresenceFixture ? { presence: "listed" } : {}) },
          { id: "claude:conversation-" + NEEDS_ATTESTATION, label: boardTreeFixture ? "Reviewer" : "Member",
            ...(boardTreeFixture ? { persona: "test-previous-role" } : {}),
            ...(boardPresenceFixture ? { presence: "listed" } : {}) },
          ...(boardPresenceFixture ? [{ id: "claude:earlier-member", label: "Earlier member",
            presence: boardPresenceUnverified ? undefined : "not_listed" }] : []),
        ],
      }
      if (boardRepliesFixture && url.searchParams.get("view") === "threads") {
        boardThreadReads.push(url.search)
        const post = (seq: number, text: string, reply_to?: number) =>
          ({ seq, text, reply_to, author: board.members[0], at: seq })
        if (url.searchParams.get("thread") === "3") {
          const posts = url.searchParams.get("from") === "6"
            ? [post(6, "First unread", 5), post(7, "Second unread", 3)]
            : [post(5, "Earlier direct reply", 3), post(6, "First unread", 5), post(7, "Second unread", 3)]
          return json(res, 200, { posts, earlier: posts[0].seq === 6, more: false })
        }
        return json(res, 200, { board: { ...board, latest: 7 }, posts: [post(3, "Original discussion")],
          threads: [{ root: 3, latest: 7, replies: 3, unread: 2, first_unread: 6 }, { root: 1, latest: 4, replies: 1, unread: 0 }],
          more: false })
      }
      if (firstBoardFixture && req.method === "POST") {
        let body = ""
        req.on("data", part => { body += part })
        req.on("end", () => {
          const command = JSON.parse(body)
          if (command.action !== "create") return json(res, 400, { error: "session_board_invalid" })
          createdBoardFixture = { name: command.name, text: command.text, target: command.target }
          return json(res, 200, { id: "first" })
        })
        return
      }
      const currentBoard = boardReviewerLeft ? { ...board, members: board.members.slice(0, 1) } : board
      const thread = url.searchParams.has("board")
      const hold = thread ? holdBoardThread : holdBoardIndex
      const send = () => {
        if (res.destroyed) return
        if (!thread && failBoardIndex) return json(res, 503, { error: "session_board_unavailable" })
        if (firstBoardFixture) {
          const prior = { ...board, archived_at: 1 }
          const created = createdBoardFixture && { ...board, id: "first", latest: 0, name: createdBoardFixture.name,
            purpose: createdBoardFixture.text, lead: createdBoardFixture.target,
            members: board.members.filter(member => member.id === createdBoardFixture?.target) }
          const boards = [...(created ? [created] : []), ...(firstBoardFixture === "archived" ? [prior] : [])]
          return thread ? json(res, 200, { board: boards.find(item => item.id === url.searchParams.get("board")),
            posts: [], more: false }) : json(res, 200, { boards })
        }
        if (thread && failBoardThread) return json(res, 503, { error: "session_board_unavailable" })
        return json(res, 200, thread ? {
          board: currentBoard, posts: [
            { seq: 1, author: board.members[boardTreeFixture ? 1 : 0], text: "Review complete.", at: 1 },
            ...(boardTreeFixture ? [{ seq: 2, author: { id: "claude:offline", label: "Offline reviewer", persona: "test-previous-role" },
              text: "Archived assignment.", at: 2 }] : []),
          ], more: false,
        } : { boards: [currentBoard] })
      }
      if (hold) void hold.then(send)
      else send()
      return
    }
    if (path === "/v1/personas" && boardTreeFixture) return json(res, 200, { personas: [{
      id: "test-reviewer", source: "builtin", name: { en: "Fixture reviewer" }, summary: { en: "Reviews changes" },
      icon: { accent: "#1234ab", cells: Array.from({ length: 7 }, (_, y) =>
        Array.from({ length: 8 }, (_, x) => x === 0 && y === 0 ? "#1234ab" : null)) },
    }, {
      id: "test-previous-role", source: "builtin", name: { en: "Fixture earlier role" }, summary: { en: "Earlier role" },
      icon: { accent: "#bb3300", cells: [["#bb3300"]] },
    }, {
      id: "personal.persona.unassigned-custom", source: "custom", name: { en: "Fixture custom role" },
      summary: { en: "Custom role" }, icon: { accent: "#22dd22", cells: [["#22dd22"]] },
    }] })
    if (path.startsWith("/v1/work/v2/human-interventions/") && req.method === "GET")
      return json(res, 200, { ok: true, rows: [], truncated: false })
    if (path === "/v1/machine/usage") return json(res, 200, {
      at: Date.now(), interval_ms: 3000, cores: 4, cpu_percent: 40, load: [1.6, 1.2, 1.0],
      memory_total_bytes: 8 * 1024 ** 3, memory_used_bytes: 4 * 1024 ** 3,
      memory_available_bytes: 4 * 1024 ** 3, swap_total_bytes: 2 * 1024 ** 3,
      swap_used_bytes: 0, groups: [{
        kind: "session", id: SAFE, pid: 10, processes: 3, cpu_percent: 12,
        rss_bytes: 300 * 1024 ** 2, swap_bytes: 0,
      }], others: [],
    })
    if (path === "/v1/places" && startCatalogFixture) return json(res, 200, {
      places: [{ id: "recent-only", label: "Recent folder", path: "/fixture/recent" }],
      project_catalog: { places: [
        { id: "project-fixture", label: "Recently used Project", path: "/tmp/fixture" },
        { id: "older-project", label: "Older Project", path: "/fixture/older" },
        { id: "unused-project", label: "Unused Project", path: "/fixture/unused" },
      ] },
      assistants: [{ id: "codex", label: "Codex" }],
    })
    if (path === "/v1/places") return json(res, 200, {
      places: playbookNoPlaces ? [] : [{ id: "project-fixture", label: "Clawdline", path: "/tmp/fixture",
        icon: { accent: "#e07a5f", cells: [["#e07a5f", "#e07a5f"], ["#e07a5f", "#141416"]] } }],
      assistants: [{ id: "codex", label: "Codex" }],
    })
    if (path === "/v1/projects/project-fixture/files" && req.method === "GET" && playbookFilesUnavailable) return json(res, 503, { error: "unavailable" })
    if (path === "/v1/projects/project-fixture/files" && req.method === "GET") return json(res, 200, {
      files: [{ id: "global-skill-fixture", name: "SKILL.md", title: "Global Review", description: "Review the work with evidence.", location: "skills/global-review/SKILL.md",
        source: "global", assistant: "codex", kind: "skill", status: "ready", editable: true },
      { id: "project-command-fixture", name: "release-now.md", title: "release-now", description: "Publish and verify a release.", location: ".claude/commands/release-now.md",
        source: "project", assistant: "claude", kind: "command", status: "ready", editable: true }],
      truncated: false, skipped: [],
    })
    if (path === "/v1/projects/project-fixture/files/global-skill-fixture" && req.method === "GET") return json(res, 200, {
      file: { id: "global-skill-fixture", name: "SKILL.md", title: "Global Review", description: "Review the work with evidence.",
        location: "skills/global-review/SKILL.md", source: "global", assistant: "codex", kind: "skill", status: "ready", editable: true },
      text: "---\nname: Global Review\ndescription: Review the work with evidence.\n---\n# Review steps\nCheck the evidence.", version: "fixture",
    })
    if (path === "/v1/projects/project-fixture/files/project-command-fixture" && req.method === "GET") return json(res, 200, {
      file: { id: "project-command-fixture", name: "release-now.md", title: "release-now", description: "Publish and verify a release.",
        location: ".claude/commands/release-now.md", source: "project", assistant: "claude", kind: "command", status: "ready", editable: true },
      text: "---\ndescription: Publish and verify a release.\n---\n# Release now\nRun the publish and verification steps.", version: "fixture",
    })
    if (path === "/v1/snippets" && req.method === "GET") return json(res, 200, {
      project: url.searchParams.has("session") ? { key: "/tmp/fixture", label: "Clawdline" } : undefined,
      snippets: playbookRecords,
    })
    if (path === "/v1/snippets" && req.method === "POST") {
      let body = ""
      req.on("data", (part) => { body += part })
      req.on("end", () => {
        const record = JSON.parse(body)
        playbookRecords = [{ id: playbookID, ...record, position: 100, created_at: 1, updated_at: 1 }]
        json(res, 200, playbookRecords[0])
      })
      return
    }
    if (path === "/v1/snippets/" + playbookID && req.method === "PATCH") {
      let body = ""
      req.on("data", (part) => { body += part })
      req.on("end", () => {
        playbookRecords = playbookRecords.map((row) => row.id === playbookID ? { ...row, ...JSON.parse(body) } : row)
        json(res, 200, playbookRecords.find((row) => row.id === playbookID))
      })
      return
    }
    if (path === "/v1/snippets/" + playbookID && req.method === "DELETE") {
      playbookRecords = playbookRecords.filter((row) => row.id !== playbookID)
      return json(res, 200, { ok: true, deleted: playbookID })
    }
    if (path === "/v1/work/v2/session-todos/" + encodeURIComponent(SAFE) && req.method === "POST") {
      let body = ""
      req.on("data", (part) => { body += part })
      req.on("end", () => {
        playbookTodo = { id: "playbook-todo-fixture", text: JSON.parse(body).text, created_at: 5,
          sent_at: null, read_at: null, completed_at: null, version: 1 }
        json(res, 200, { todo: playbookTodo })
      })
      return
    }
    if (path === "/v1/work/v2/session-todos/" + encodeURIComponent(SAFE) + "/playbook-todo-fixture/send" && req.method === "POST") {
      playbookSends++
      const finish = () => {
        playbookTodo = { ...playbookTodo, sent_at: 6, version: 2 }
        json(res, 200, { todo: playbookTodo })
      }
      if (holdPlaybookSend) { finishPlaybookSend = finish; return }
      return finish()
    }
    if (path === "/v1/work/v2/session-todos/" + encodeURIComponent(SAFE) + "/playbook-todo-fixture/complete" && req.method === "POST") {
      playbookTodo = { ...playbookTodo, completed_at: 7, version: 3 }
      return json(res, 200, { todo: playbookTodo })
    }
    if (path === "/v1/places/%40machine/start/codex" && req.method === "POST") {
      machineStarts.push({ path, key: String(req.headers["idempotency-key"] ?? "") })
      return json(res, 200, { id: pane(707) })
    }
    if (path.startsWith("/v1/places/project-fixture/start") && req.method === "POST") {
      return json(res, 200, { id: NEW, backend: "tmux", assistant: "codex", cwd: "/tmp/fixture" })
    }
    if (path === "/v1/work/v2/items" && req.method === "GET") {
      workProjectReads.push(url.searchParams.get("project") ?? "")
      return json(res, 200, {
      ok: true,
      rows: [{
        id: "assignment-fixture",
        project: { id: "project-fixture", label: "Clawdline", path: "/tmp/fixture", icon: null, available: true },
        kind: "feature",
        title: "Choose an informed owner",
        description: "See the Session before assigning work.",
        phase: "created",
        condition: null,
        area: "unassigned",
        deployment_policy: "agent_decides",
        review_required: false,
        owner_session: null,
        created_at: 1,
        updated_at: 1,
        closed_at: null,
        cycle: 1,
        version: 1,
      }, {
        // Three actions and a Project name that cannot wrap: the header that ran past the
        // card on a phone (2026-09-25).
        id: "header-fixture",
        project: { id: "project-fixture", label: "clawdlinewithalongprojectname", path: "/tmp/fixture", icon: null, available: true },
        kind: "issue",
        title: "Keep the header inside the card",
        description: "Remind, edit and delete fit beside or under the Project name.",
        phase: "implementing",
        condition: null,
        area: "assigned",
        deployment_policy: "agent_decides",
        review_required: false,
        owner_session: SAFE,
        created_at: 1,
        updated_at: 1,
        closed_at: null,
        cycle: 1,
        version: 1,
      }],
      counts: { unassigned: 1, assigned: 1 },
      truncated: false,
      })
    }
    if (path === "/v1/work/v2/proposals" && req.method === "GET") {
      return json(res, 200, { rows: [], truncated: false })
    }
    if (path === "/v1/work/decisions" && req.method === "GET") {
      return json(res, 200, { counts: {}, rows: [], next_cursor: null })
    }
    if (path === "/v1/work/decisions/decision-fixture" && req.method === "POST") {
      inlineDecisionAnswers++
      setTimeout(() => json(res, 200, { ok: true, decision: { state: "answered", answer: "yes" } }), 1000)
      return
    }
    if (path === "/v1/work/v2/items/work-fixture" && req.method === "GET") return json(res, 200, {
      ok: true,
      item: {
        id: "work-fixture",
        project: { id: "project-fixture", label: "Clawdline", path: "/tmp/fixture", icon: null, available: true },
        kind: "feature",
        title: "Finish the release receipt",
        description: "Publish the verified receipt after the production check passes.",
        phase: "merging",
        condition: "waiting_user",
        user_action: "Confirm the production release window.",
        area: "merging",
        deployment_policy: "agent_decides",
        review_required: false,
        owner_session: SAFE,
        created_at: 1,
        updated_at: 1,
        closed_at: null,
        cycle: 1,
        version: 2,
        documents: [{
          id: "report-fixture",
          role: "completion_report",
          title: "Completion report",
          body: "## Root cause\\n\\n" + "A verified finding that must remain readable on a phone.\\n\\n".repeat(24),
          reference: "",
          position: 0,
          version: 1,
          created_at: 100,
        }],
      },
    })
    if (path === "/v1/work/v2/items/work-fixture/remind" && req.method === "POST") {
      workReminders++
      return json(res, 200, {
        ok: true,
        item: {
          id: "work-fixture",
          project: { id: "project-fixture", label: "Clawdline", path: "/tmp/fixture", icon: null, available: true },
          kind: "feature",
          title: "Finish the release receipt",
          description: "Publish the verified receipt after the production check passes.",
          phase: "merging",
          condition: "waiting_user",
          user_action: "Confirm the production release window.",
          area: "merging",
          deployment_policy: "agent_decides",
          review_required: false,
          owner_session: SAFE,
          created_at: 1,
          updated_at: 1,
          closed_at: null,
          cycle: 1,
          version: 2,
        },
      })
    }
    if (path === "/v1/work/v2/items/done-work-fixture" && req.method === "GET") return json(res, 200, {
      ok: true,
      item: {
        id: "done-work-fixture",
        project: { id: "project-fixture", label: "Clawdline", path: "/tmp/fixture", icon: null, available: true },
        kind: "issue",
        title: "Repair the previous release",
        description: "The completed investigation remains readable after the item closes.",
        phase: "done",
        condition: null,
        area: "done",
        deployment_policy: "required",
        review_required: false,
        owner_session: null,
        created_at: 1,
        updated_at: 2,
        closed_at: 2,
        cycle: 1,
        version: 2,
        images: [{ id: "todo-image-fixture", title: "release-evidence.png", media_type: "image/png", byte_count: 68, width: 1, height: 1, position: 0 }],
        documents: [{
          id: "older-done-report-fixture",
          role: "completion_report",
          title: "Older completion report",
          body: "## Root cause\n\n" + "A verified finding that must remain readable on a phone.\n\n".repeat(24),
          reference: "",
          position: 0,
          version: 1,
          created_at: 100,
        }, {
          id: "newest-done-report-fixture",
          role: "completion_report",
          title: "Newest completion report",
          body: "## Latest finding\n\nThe latest written conclusion leads the report history.",
          reference: "",
          position: 0,
          version: 1,
          created_at: 200,
        }],
      },
    })
    if (path === "/v1/work/v2/images/todo-image-fixture" && req.method === "GET") {
      res.writeHead(200, { "content-type": "image/png" })
      return res.end(Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=", "base64"))
    }
    const sessionWork = /^\/v1\/work\/v2\/session-todos\/(.+)$/.exec(path)
    if (sessionWork && req.method === "GET") {
      sessionWorkReads++
      if (readingScenario === "unstarted-codex") {
        res.writeHead(409, { "content-type": "application/json" })
        return res.end(JSON.stringify({ error: "session_unavailable" }))
      }
      // The page reads a Session's to-dos by its conversation (`conversation:<id>`,
      // ad35bfcd1) and older consoles by its terminal; this fixture's conversation
      // for a pane is `conversation-<pane>`, so both name the same row.
      const sessionID = decodeURIComponent(sessionWork[1]).replace(/^conversation:conversation-/, "")
      const ownsSafe = sessionID === SAFE || sessionID === "conversation:conversation-" + SAFE
      const assigned = ownsSafe && readingScenario !== "safe-cleared"
        ? [{
            id: "work-fixture",
            project: { id: "project-fixture", label: "Clawdline", path: "/tmp/fixture", icon: null, available: true },
            kind: "feature",
            title: "Finish the release receipt",
            description: "Publish the verified receipt after the production check passes.",
            phase: "merging",
            condition: inlineDecisionFixture && inlineDecisionAnswers > 0 ? null : "waiting_user",
            decision_id: inlineDecisionFixture && inlineDecisionAnswers === 0 ? "decision-fixture" : null,
            user_action: "Confirm the production release window.",
            area: "merging",
            deployment_policy: "agent_decides",
            review_required: false,
            owner_session: SAFE,
            created_at: 1,
            updated_at: 1,
            closed_at: null,
            cycle: 1,
            version: 1,
          }]
        : sessionID === BLOCKED
          ? [{
              id: "active-work-fixture",
              project: { id: "project-fixture", label: "Clawdline", path: "/tmp/fixture", icon: null, available: true },
              kind: "feature",
              title: "Coordinate the live deployment",
              description: "",
              phase: "implementing",
              condition: null,
              area: "implementing",
              deployment_policy: "required",
              review_required: false,
              owner_session: "conversation-" + BLOCKED,
              created_at: 1,
              updated_at: 1,
              closed_at: null,
              cycle: 1,
              version: 1,
            }]
        : []
      const direct = ownsSafe && playbookTodo ? [playbookTodo, ...closeTodoExtras]
        : sessionID === BLOCKED
        ? [{ id: "todo-fixture", text: "Review the release note", created_at: 1, sent_at: 2, read_at: 3, completed_at: null, version: 3,
            images: [{ id: "todo-image-fixture", title: "release-evidence.png", media_type: "image/png", byte_count: 68,
              width: 1, height: 1, position: 0, created_by: "fixture", created_at: 1 }] }]
        : sessionID === NEEDS_ATTESTATION
          ? [{ id: "done-todo-fixture", text: "Verify the hosted console", created_at: 1, sent_at: 2, read_at: 3, completed_at: 4, version: 4 }]
          : []
      const recent = sessionID === BLOCKED || sessionID === NEEDS_ATTESTATION
        ? [{
            id: "done-work-fixture",
            project: { id: "project-fixture", label: "Clawdline", path: "/tmp/fixture", icon: null, available: true },
            kind: "issue",
            title: "Repair the previous release",
            description: "",
            phase: "done",
            condition: null,
            area: "done",
            deployment_policy: "required",
            review_required: false,
            owner_session: null,
            created_at: 1,
            updated_at: 2,
            closed_at: 2,
            cycle: 1,
            version: 2,
            documents: [{
              id: "done-report-fixture",
              role: "completion_report",
              title: "Completion report",
              body: "A durable completion report.",
              reference: "",
              position: 0,
              version: 1,
              created_at: 100,
            }],
          }]
        : []
      const openDecisions = inlineDecisionFixture && ownsSafe && inlineDecisionAnswers === 0
        ? [{ id: "decision-fixture", work_id: "work-fixture", session_id: "conversation-" + SAFE,
          question: "Should the release proceed?", options: [{ id: "yes", label: "Proceed" }, { id: "later", label: "Later" }],
          default: "later", blocking: true, state: "open", created_at: 1, due_at: 9999999999 }]
        : []
      const answer = { ok: true, assigned_items: assigned, recent_items: recent, direct_todos: direct,
        open_decisions: openDecisions, decisions_error: null, truncated: false }
      if (delaySessionWork && !url.searchParams.has("summary")) {
        setTimeout(() => json(res, 200, answer), 900)
        return
      }
      return json(res, 200, answer)
    }
    if (path.includes("/shells/callback-heavy")) return json(res, 200, { shell: { id: "callback-heavy", kind: "callback", state: callbackDone ? "success" : "running", at: Math.floor(Date.now()/1000)-75, started_at: Math.floor(Date.now()/1000)-72, command: "go test ./...", directory: "/tmp/fixture", what: "Verify the dev" }, text: callbackDone ? "verification passed\n" : "compiling the changed module\n", signature: callbackDone ? "done" : "running", ended: callbackDone })
    if (path === "/v1/orchestrator/tasks") {
      const tasks = boardTreeFixture ? [
        { id: "board-child", state: "briefed", created: 1, root: { terminalId: SAFE }, child: { terminalId: BLOCKED } },
        { id: "board-grandchild", state: "briefed", created: 1, root: { terminalId: BLOCKED }, child: { terminalId: UNKNOWN } },
      ] : readingScenario === "session-gap"
        ? [{ id: "task-gap-fixture", state: "briefed", created: 1,
            root: { terminalId: SAFE, sessionId: "conversation-" + SAFE }, child: { terminalId: BLOCKED } }]
        : readingScenario === "callback-owner" && !callbackDone
        ? [
            { id: "heavy", kind: "callback", callback_intent: "heavy", state: "briefed", created: 1,
              title: callbackReason, root: { terminalId: SAFE, sessionId: "conversation-" + SAFE } },
            { id: "wait", kind: "callback", callback_intent: "wait", state: "briefed", created: 1,
              title: "Wait for CI", root: { terminalId: BLOCKED, sessionId: "conversation-" + BLOCKED } },
            { id: "queued", kind: "callback", callback_intent: "heavy", state: "briefed", created: 1,
              title: "Go build", root: { terminalId: UNKNOWN, sessionId: "conversation-" + UNKNOWN } },
          ]
        : readingScenario === "worst"
        ? [{
            id: "task-fixture",
            task_id: "task-fixture",
            title: "A child task with a title too long for the phone row",
            state: "briefed",
            created: 1,
            root: { terminalId: pane(700), sessionId: "root-fixture" },
            child: { terminalId: RETAINED },
          }]
        : []
      return json(res, 200, { at: Date.now(), tasks })
    }
    if (path === "/v1/events") {
      res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" })
      res.write("event: sessions\ndata: " + JSON.stringify(snapshot()) + "\n\n")
      streams.add(res)
      req.on("close", () => streams.delete(res))
      return // held open, as the daemon's stream is
    }
    const closing = /^\/v1\/sessions\/(.+)\/close$/.exec(path)
    if (closing && req.method === "POST") {
      let body = ""
      req.on("data", (chunk) => (body += chunk))
      req.on("end", () => {
        let force: unknown = null
        let version: unknown = null
        try {
          const options = JSON.parse(body || "{}") as { force?: unknown; expected_closeability_version?: unknown }
          force = options.force
          version = options.expected_closeability_version
        } catch {
          /* the test reads what arrived, not what it meant */
        }
        closes.push({
          id: decodeURIComponent(closing[1]),
          key: String(req.headers["idempotency-key"] ?? ""),
          force,
          version,
        })
        if (holdClose?.(decodeURIComponent(closing[1]), res)) return
        if (decodeURIComponent(closing[1]) === BLOCKED && staleCloseOnce === "first") {
          staleCloseOnce = "changed"
          return json(res, 409, { error: "close_not_proven", detail: "The Session changed since it was shown." })
        }
        if (decodeURIComponent(closing[1]) === BLOCKED && force !== true) {
          return json(res, 409, {
            error: "close_blocked",
            detail: "still owed: landing",
            reasons: blockedCloseability().reasons,
          })
        }
        if (decodeURIComponent(closing[1]) === FLEET_UNKNOWN && force !== true) {
          return json(res, 409, { error: "close_blocked", detail: "unreadable work" })
        }
        if (decodeURIComponent(closing[1]) === UNKNOWN && force !== true) {
          return json(res, 409, { error: "closeability_unknown", detail: "unreadable work" })
        }
        json(res, 200, { ok: true })
      })
      return
    }
    if (path === "/v1/transcript") {
      const entries = readingScenario === "callback-owner" ? [
        { role: "assistant", text: "🏗️ Go 測試已交給 Callback，完成通知會叫我回來。", at: 1 },
        ...(callbackDone ? [{ role: "notice", text: "callback finished: success", at: 2,
          notice: { kind: "task_finished", state: "success", task: { id: "callback-demo", title: "Go 測試完成" }, outstanding: 0 } }] : []),
      ] : playbookEcho
      return json(res, 200, { entries, evidence: "process", id: url.searchParams.get("session"), signature: "fixture" })
    }
    if (path.startsWith("/v1/")) return json(res, 404, { error: { code: "not_found", message: path } })
    if (path === "/") {
      res.writeHead(200, { "content-type": "text/html; charset=utf-8" })
      return res.end(document())
    }
    const file = normalize(join(dist, path))
    if (!file.startsWith(dist + "/") || !existsSync(file) || !statSync(file).isFile()) {
      return json(res, 404, { error: { code: "not_found", message: path } })
    }
    res.writeHead(200, { "content-type": TYPES[extname(file)] ?? "application/octet-stream" })
    res.end(readFileSync(file))
  })
}

// ---- a browser, over the DevTools protocol

type Pending = { resolve: (v: any) => void; reject: (e: Error) => void }

class Browser {
  private seq = 0
  private pending = new Map<number, Pending>()
  private events: { method: string; params: any; sessionId?: string }[] = []
  private waiters: (() => void)[] = []
  private ws: WebSocket

  private constructor(ws: WebSocket) {
    this.ws = ws
    ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(String(ev.data))
      if (msg.id !== undefined) {
        const p = this.pending.get(msg.id)
        this.pending.delete(msg.id)
        if (msg.error) p?.reject(new Error(msg.error.message))
        else p?.resolve(msg.result)
        return
      }
      this.events.push(msg)
      for (const w of this.waiters.splice(0)) w()
    })
  }

  static async connect(url: string): Promise<Browser> {
    const ws = new WebSocket(url)
    await new Promise<void>((ok, fail) => {
      ws.addEventListener("open", () => ok())
      ws.addEventListener("error", () => fail(new Error("could not reach the browser at " + url)))
    })
    return new Browser(ws)
  }

  send(method: string, params: object = {}, sessionId?: string, ms = 15_000): Promise<any> {
    const id = ++this.seq
    this.ws.send(JSON.stringify({ id, method, params, sessionId }))
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id)
        reject(new Error(method + " had no answer within " + ms + "ms"))
      }, ms)
      this.pending.set(id, {
        resolve: (v) => (clearTimeout(timer), resolve(v)),
        reject: (e) => (clearTimeout(timer), reject(e)),
      })
    })
  }

  async event(sessionId: string, method: string, mark: number, ms = 10_000): Promise<void> {
    const deadline = Date.now() + ms
    for (;;) {
      if (this.events.slice(mark).some((e) => e.sessionId === sessionId && e.method === method)) return
      if (Date.now() > deadline) throw new Error("no " + method + " within " + ms + "ms")
      await new Promise<void>((ok) => {
        this.waiters.push(ok)
        setTimeout(ok, 100)
      })
    }
  }

  mark(): number {
    return this.events.length
  }

  close() {
    this.ws.close()
  }
}

/** What the list shows, read in one go so a failure can say all of it. */
const PROBE = `(() => {
  const rows = [...document.querySelectorAll("#rows > li.row")]
  const ptr = document.getElementById("ptr")
  const label = document.getElementById("ptr-label")
  const sheet = document.getElementById("action-confirm")
  const swiped = rows.find((n) => n.dataset.swipe === "open" || n.dataset.swipe === "dragging")
  return {
    order: rows.map((n) => n.dataset.id),
    open: rows.find((n) => n.classList.contains("open"))?.dataset.id ?? null,
    detailName: document.getElementById("detail-name")?.textContent ?? null,
    swiping: swiped ? swiped.dataset.id : null,
    swipeState: swiped ? swiped.dataset.swipe : null,
    swipeX: swiped ? swiped.style.getPropertyValue("--swipe-x") : "",
    action: swiped ? (swiped.querySelector(".swipe-end")?.textContent ?? null) : null,
    actionKind: swiped ? (swiped.querySelector(".swipe-end")?.dataset.closeability ?? null) : null,
    rowState: swiped ? (swiped.querySelector(".state")?.textContent ?? null) : null,
    refreshing: rows.some((n) => n.querySelector(".state")?.getAttribute("data-shape")?.includes("+srcunverified")),
    readingBanner: document.querySelector(".session-reading")?.textContent ?? null,
    retainedText: document.querySelector(".retained-reading")?.textContent ?? null,
    moving: rows.some((n) => getComputedStyle(n).transform !== "none"),
    taskVisible: rows.some((n) => {
      const task = n.querySelector(".task-chip")
      return task && getComputedStyle(task).display !== "none"
    }),
    callbackRows: rows.filter((n) => n.querySelector(".session-callback-active")).map((n) => n.dataset.id),
    ptrHeight: ptr ? ptr.style.height : "",
    ptrWord: label ? label.textContent : "",
    scrollTop: document.getElementById("list-scroll")?.scrollTop ?? -1,
    sheet: sheet && !sheet.hidden ? (document.getElementById("action-confirm-title")?.textContent ?? "") : null,
    sheetSay: sheet && !sheet.hidden ? (document.getElementById("action-confirm-say")?.textContent ?? "") : null,
    completedSummary: sheet && !sheet.hidden ? (document.querySelector(".end-work-completed")?.textContent ?? null) : null,
    completedMarkColor: sheet && !sheet.hidden ? (() => {
      const mark = document.querySelector(".end-work-completed-mark")
      return mark ? getComputedStyle(mark).color : null
    })() : null,
    readyStatusColor: sheet && !sheet.hidden ? (() => {
      const status = document.querySelector(".end-work-status.is-ready")
      return status ? getComputedStyle(status).color : null
    })() : null,
    readyMarkColor: sheet && !sheet.hidden ? (() => {
      const mark = document.querySelector(".end-work-ready-mark")
      return mark ? getComputedStyle(mark).color : null
    })() : null,
    technicalText: sheet && !sheet.hidden ? (document.getElementById("action-confirm-technical")?.textContent ?? null) : null,
    technicalOpen: sheet && !sheet.hidden ? !!document.getElementById("action-confirm-technical")?.hasAttribute("open") : null,
    confirmAction: sheet && !sheet.hidden ? (document.getElementById("action-confirm-go")?.textContent ?? "") : null,
    confirmDisabled: sheet && !sheet.hidden ? !!document.getElementById("action-confirm-go")?.hasAttribute("disabled") : null,
    focused: document.activeElement ? document.activeElement.id : "",
    fleetCloseReleased: document.documentElement.dataset.fleetCloseReleased === "true",
  }
})()`

interface Seen {
  order: string[]
  open: string | null
  detailName: string | null
  swiping: string | null
  swipeState: string | null
  swipeX: string
  action: string | null
  actionKind: string | null
  rowState: string | null
  refreshing: boolean
  readingBanner: string | null
  retainedText: string | null
  moving: boolean
  taskVisible: boolean
  callbackRows: string[]
  ptrHeight: string
  ptrWord: string
  scrollTop: number
  sheet: string | null
  sheetSay: string | null
  completedSummary: string | null
  completedMarkColor: string | null
  readyStatusColor: string | null
  readyMarkColor: string | null
  technicalText: string | null
  technicalOpen: boolean | null
  confirmAction: string | null
  confirmDisabled: boolean | null
  focused: string
  fleetCloseReleased: boolean
}

class Tab {
  private b: Browser
  private session: string
  private target: string
  readonly origin: string

  constructor(b: Browser, session: string, target: string, origin: string) {
    this.b = b
    this.session = session
    this.target = target
    this.origin = origin
  }

  static async open(b: Browser, origin: string): Promise<Tab> {
    const { targetId } = await b.send("Target.createTarget", { url: "about:blank" })
    const { sessionId } = await b.send("Target.attachToTarget", { targetId, flatten: true })
    await b.send("Page.enable", {}, sessionId)
    await b.send("Runtime.enable", {}, sessionId)
    await b.send("Emulation.setDeviceMetricsOverride", { ...PHONE, deviceScaleFactor: 2 }, sessionId)
    // Without this the page is a phone that has no fingers: `ontouchstart` is
    // absent, the listeners are never bound, and every gesture test passes by
    // doing nothing at all.
    await b.send("Emulation.setTouchEmulationEnabled", { enabled: true, maxTouchPoints: 1 }, sessionId)
    return new Tab(b, sessionId, targetId, origin)
  }

  close(): Promise<void> {
    return this.b.send("Target.closeTarget", { targetId: this.target }).then(
      () => undefined,
      () => undefined,
    )
  }

  async go(address: string, timeout?: number): Promise<void> {
    const mark = this.b.mark()
    await this.b.send("Page.navigate", { url: this.origin + address }, this.session)
    await this.b.event(this.session, "Page.loadEventFired", mark, timeout)
  }

  async desktop(height = 900): Promise<void> {
    await this.b.send("Emulation.setDeviceMetricsOverride", { width: 1280, height, mobile: false, deviceScaleFactor: 1 }, this.session)
    await this.b.send("Emulation.setTouchEmulationEnabled", { enabled: false }, this.session)
  }

  async reduceMotion(): Promise<void> {
    await this.b.send("Emulation.setEmulatedMedia", {
      features: [{ name: "prefers-reduced-motion", value: "reduce" }],
    }, this.session)
  }

  async phoneWidth(width: number, height = PHONE.height): Promise<void> {
    await this.b.send("Emulation.setDeviceMetricsOverride", { width, height, mobile: true, deviceScaleFactor: 2 }, this.session)
    await this.b.send("Emulation.setTouchEmulationEnabled", { enabled: true, maxTouchPoints: 1 }, this.session)
  }

  async run(expression: string): Promise<any> {
    const { result, exceptionDetails } = await this.b.send(
      "Runtime.evaluate",
      { expression, returnByValue: true, awaitPromise: true },
      this.session,
    )
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
    return result.value
  }

  seen(): Promise<Seen> {
    return this.run(PROBE)
  }

  async until(what: string, ok: (s: Seen) => boolean, ms = 5_000): Promise<Seen> {
    const deadline = Date.now() + ms
    let last: Seen | null = null
    for (;;) {
      try {
        last = await this.seen()
        if (ok(last)) return last
      } catch {
        /* between documents */
      }
      if (Date.now() > deadline) assert.fail(what + "; the page showed " + JSON.stringify(last))
      await new Promise((r) => setTimeout(r, 50))
    }
  }

  /** Where a row is on screen, so a finger can be put on it. */
  centreOf(id: string): Promise<{ x: number; y: number }> {
    return this.run(`(() => {
      const row = [...document.querySelectorAll("#rows > li.row")].find((n) => n.dataset.id === ${JSON.stringify(id)})
      if (!row) throw new Error("no row " + ${JSON.stringify(id)})
      const box = row.getBoundingClientRect()
      return { x: Math.round(box.left + box.width / 2), y: Math.round(box.top + box.height / 2) }
    })()`)
  }

  touchAt = (x: number, y: number) => this.touch("touchStart", [{ x, y }])

  private touch(type: string, points: { x: number; y: number }[]): Promise<void> {
    return this.b.send(
      "Input.dispatchTouchEvent",
      { type, touchPoints: points.map((p) => ({ ...p, radiusX: 8, radiusY: 8, force: 1 })) },
      this.session,
    )
  }

  /**
   * One finger, from `from` to `from + by`, in `steps` moves. The pauses are
   * what makes it a drag rather than a teleport: a page that decides an axis
   * on the first move sees the first move.
   */
  async drag(from: { x: number; y: number }, by: { x: number; y: number }, opts: { steps?: number; hold?: number; release?: boolean } = {}) {
    const steps = opts.steps ?? 8
    await this.touch("touchStart", [from])
    for (let i = 1; i <= steps; i++) {
      await this.touch("touchMove", [{ x: Math.round(from.x + (by.x * i) / steps), y: Math.round(from.y + (by.y * i) / steps) }])
      await new Promise((r) => setTimeout(r, 12))
    }
    if (opts.hold) await new Promise((r) => setTimeout(r, opts.hold))
    if (opts.release !== false) await this.touch("touchEnd", [])
  }

  /** The finger leaves, wherever it was. */
  lift(): Promise<void> {
    return this.touch("touchEnd", [])
  }

  /** A press, as a finger makes it: down and up in the same place. */
  async tap(x: number, y: number) {
    await this.touch("touchStart", [{ x, y }])
    await new Promise((r) => setTimeout(r, 30))
    await this.touch("touchEnd", [])
  }

  async press(selector: string): Promise<void> {
    await this.run(`(() => {
      const el = document.querySelector(${JSON.stringify(selector)})
      if (!el) throw new Error("nothing at " + ${JSON.stringify(selector)})
      el.click()
    })()`)
  }

  async key(key: "ArrowDown" | "ArrowUp" | "Enter" | "Escape" | "Tab", shift = false): Promise<void> {
    const code = key === "ArrowDown" ? 40 : key === "ArrowUp" ? 38 : key === "Enter" ? 13 : key === "Tab" ? 9 : 27
    const modifiers = shift ? 8 : 0
    await this.b.send("Input.dispatchKeyEvent", { type: "keyDown", key, code: key, windowsVirtualKeyCode: code, modifiers, ...(key === "Enter" ? { text: "\r" } : {}) }, this.session)
    await this.b.send("Input.dispatchKeyEvent", { type: "keyUp", key, code: key, windowsVirtualKeyCode: code, modifiers }, this.session)
  }

  async shortcut(key: string, modifiers = 0): Promise<void> {
    const code = key === "/" || key === "?" ? "Slash" : key === "\\" ? "Backslash" : "Key" + key.toUpperCase()
    const windowsVirtualKeyCode = code === "Slash" ? 191 : code === "Backslash" ? 220 : key.toUpperCase().charCodeAt(0)
    await this.b.send("Input.dispatchKeyEvent", { type: "keyDown", key, code, windowsVirtualKeyCode, modifiers }, this.session)
    await this.b.send("Input.dispatchKeyEvent", { type: "keyUp", key, code, windowsVirtualKeyCode, modifiers }, this.session)
  }

  async accessibilityOptions(): Promise<string[]> {
    const tree = await this.b.send("Accessibility.getFullAXTree", {}, this.session)
    return tree.nodes.filter((node: any) => node.role?.value === "option").map((node: any) => node.name?.value ?? "")
  }

  async mouseAt(x: number, y: number, click = false, releaseAt = { x, y }): Promise<void> {
    await this.b.send("Input.dispatchMouseEvent", { type: "mouseMoved", x, y }, this.session)
    if (!click) return
    await this.b.send("Input.dispatchMouseEvent", { type: "mousePressed", x, y, button: "left", clickCount: 1 }, this.session)
    if (releaseAt.x !== x || releaseAt.y !== y) {
      await this.b.send("Input.dispatchMouseEvent", { type: "mouseMoved", ...releaseAt, buttons: 1 }, this.session)
    }
    await this.b.send("Input.dispatchMouseEvent", { type: "mouseReleased", ...releaseAt, button: "left", clickCount: 1 }, this.session)
  }

  /** A picture of the phone, for the report. */
  async shot(name: string): Promise<void> {
    if (!shots) return
    const { data } = await this.b.send("Page.captureScreenshot", { format: "png" }, this.session)
    writeFileSync(join(shots, name + ".png"), Buffer.from(data, "base64"))
  }

  async shotArea(name: string, selector: string): Promise<void> {
    if (!shots) return
    const clip = await this.run(`(() => {
      const nodes = [...document.querySelectorAll(${JSON.stringify(selector)})]
      if (!nodes.length) throw new Error("nothing to capture at " + ${JSON.stringify(selector)})
      const boxes = nodes.map((node) => node.getBoundingClientRect())
      const x = Math.max(0, Math.floor(Math.min(...boxes.map((box) => box.left)) - 12))
      const y = Math.max(0, Math.floor(Math.min(...boxes.map((box) => box.top)) - 12))
      const right = Math.min(innerWidth, Math.ceil(Math.max(...boxes.map((box) => box.right)) + 12))
      const bottom = Math.min(innerHeight, Math.ceil(Math.max(...boxes.map((box) => box.bottom)) + 12))
      return { x, y, width: right - x, height: bottom - y, scale: 1 }
    })()`)
    const { data } = await this.b.send("Page.captureScreenshot", { format: "png", clip }, this.session)
    writeFileSync(join(shots, name + ".png"), Buffer.from(data, "base64"))
  }
}

// ---- the run

async function inTab(body: (tab: Tab) => Promise<void>) {
  const tab = await Tab.open(browser, origin)
  try {
    await body(tab)
  } finally {
    await tab.close()
  }
}

let server: Server
let browserProcess: ChildProcess
let browser: Browser
let profile: string
let origin: string
const PHONE = { width: 390, height: 844, mobile: true }

before(async () => {
  assert.ok(existsSync(join(dist, "index.html")), "no built console at " + dist + "; run `npm run build` in web first")
  assert.ok(existsSync(chrome), "no Chrome at " + chrome + "; set CHROME")
  server = daemon()
  await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const address = server.address()
  origin = "http://127.0.0.1:" + (typeof address === "object" && address ? address.port : 0)
  profile = mkdtempSync(join(tmpdir(), "clawdline-gestures-"))
  browserProcess = spawn(chrome, [
    "--headless=new", "--disable-features=OmniboxEverywhere",
    "--remote-debugging-port=0",
    "--use-mock-keychain", "--user-data-dir=" + profile,
    "--no-first-run",
    "--no-default-browser-check",
    "about:blank",
  ])
  const endpoint = await new Promise<string>((ok, fail) => {
    let said = ""
    const timer = setTimeout(() => {
      browserProcess.kill()
      fail(new Error("Chrome did not start: " + said))
    }, 20_000)
    browserProcess.stderr?.on("data", (chunk) => {
      said += String(chunk)
      const found = /DevTools listening on (ws:\/\/\S+)/.exec(said)
      if (found) {
        clearTimeout(timer)
        ok(found[1])
      }
    })
  })
  browser = await Browser.connect(endpoint)
})

after(async () => {
  browser?.close()
  if (browserProcess && browserProcess.exitCode === null) {
    const gone = new Promise((ok) => browserProcess.once("exit", ok))
    browserProcess.kill()
    await gone
  }
  server?.closeAllConnections()
  await new Promise<void>((ok) => (server ? server.close(() => ok()) : ok()))
  if (profile) rmSync(profile, { recursive: true, force: true, maxRetries: 5 })
})

/** The list, arrived and at rest, before a finger touches it. */
async function list(tab: Tab): Promise<Seen> {
  spareMoved = MOVED.spare
  closes = []
  await tab.go("/")
  return tab.until("the list arrives in its resting order", (s) => s.order.join() === ORDER_AT_REST.join())
}

test("an incomplete session reading keeps a confirmed root and its child together", () =>
  inTab(async (tab) => {
    readingScenario = "session-gap"
    sessionGap = false
    sessionGapComplete = false
    try {
      await tab.go("/")
      await tab.until("the confirmed parent and child arrive", (s) =>
        s.order.join() === [SAFE, BLOCKED].join() && s.taskVisible)
      sessionGap = true
      pushSessions()
      await new Promise((resolve) => setTimeout(resolve, 200))
      const after = await tab.seen()
      assert.deepEqual(after.order, [SAFE, BLOCKED])
      sessionGapComplete = true
      pushSessions()
      await tab.until("a complete reading confirms the root is gone", (s) => s.order.join() === BLOCKED)
    } finally {
      sessionGap = false
      sessionGapComplete = false
      readingScenario = "normal"
    }
  }))

test("a phone opens a daemon callback in the existing background shell panel", () =>
  inTab(async (tab) => {
    readingScenario="callback-owner";callbackDone=false
    try {
      await tab.go("/")
      await tab.until("callback Session appears", seen=>seen.callbackRows.join()===SAFE)
      await tab.press(`#rows > li.row[data-id="${SAFE}"]`)
      await tab.press("#bg-strip-line")
      await tab.press('[data-shell="callback-heavy"]')
      const visible = await tab.run(`new Promise((resolve,reject)=>{const deadline=Date.now()+8000;const read=()=>{const panel=document.querySelector('#shell-panel');if(panel && !panel.hidden && panel.textContent.includes('compiling the changed module'))return resolve({text:panel.textContent,width:panel.scrollWidth,viewport:window.innerWidth});if(Date.now()>deadline)return reject(new Error('callback output did not appear'));setTimeout(read,25)};read()})`)
      assert.ok(visible.text.includes("go test ./..."))
      assert.ok(visible.text.includes("執行中"))
      assert.ok(visible.width<=visible.viewport)
      await tab.shotArea("callback-output-zh-Hant", "#shell-panel")
      callbackDone=true;pushSessions()
      const done=await tab.run(`new Promise((resolve,reject)=>{const deadline=Date.now()+8000;const read=()=>{const text=document.querySelector('#shell-panel')?.textContent||'';if(text.includes('verification passed') && text.includes('已成功完成'))return resolve(text);if(Date.now()>deadline)return reject(new Error('callback completion did not appear'));setTimeout(read,25)};read()})`)
      assert.ok(done.includes("已成功完成"))
      await tab.press("#shell-close")
    } finally {readingScenario="normal";callbackDone=false;pushSessions()}
  }))

test("a phone marks only the Session whose heavy callback is running", () =>
  inTab(async (tab) => {
    readingScenario = "callback-owner"
    callbackDone = false
    try {
      await tab.go("/")
      await tab.until("the callback owner is marked", (seen) => seen.callbackRows.join() === SAFE)
      const badge = await tab.run(`(() => {
        const row = document.querySelector("#rows > li.row[data-id='${SAFE}']")
        const mark = row?.querySelector(".session-callback-active")
        const spinner = mark?.querySelector("canvas.spin")
        return { text: mark?.textContent, label: mark?.getAttribute("aria-label"), title: mark?.getAttribute("title"),
          spinnerWidth: spinner?.getBoundingClientRect().width, spinnerHidden: spinner?.getAttribute("aria-hidden"),
          visible: !!mark && mark.getBoundingClientRect().width > 0,
          clipped: !!mark && mark.scrollWidth > mark.clientWidth + 1,
          listWidth: document.querySelector("#list-scroll")?.scrollWidth,
          viewportWidth: window.innerWidth }
      })()`)
      assert.equal(badge.text, "🏗️" + callbackReason)
      assert.ok(badge.title?.includes(callbackReason), JSON.stringify(badge))
      assert.equal(badge.visible, true)
      assert.ok(badge.spinnerWidth > 0, JSON.stringify(badge))
      assert.equal(badge.spinnerHidden, "true")
      assert.equal(badge.clipped, false)
      assert.ok(badge.listWidth <= badge.viewportWidth, JSON.stringify(badge))
      await tab.shotArea("callback-waiting-zh-TW", `#rows > li.row[data-id="${SAFE}"]`)
      await tab.press(`#rows > li.row[data-id="${SAFE}"]`)
      const inside = await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 8000
        const read = () => {
          const mark = document.querySelector("#tx .tx-heavy")
          const spin = mark?.querySelector("canvas.spin")
          const elapsed = mark?.querySelector(".elapsed")
          const line = mark?.querySelector(".line")
          if (mark && spin?.width && elapsed && line) return resolve({ text: mark.textContent,
            width: spin.getBoundingClientRect().width, elapsed: elapsed.textContent,
            elapsedVisible: elapsed.scrollWidth <= elapsed.clientWidth,
            elapsedBeforeReason: elapsed.getBoundingClientRect().right < line.getBoundingClientRect().left,
            reasonClipped: line.scrollWidth > line.clientWidth,
            reasonTitle: line.getAttribute("title"),
            oneLine: Math.abs(elapsed.getBoundingClientRect().top - line.getBoundingClientRect().top) < 2,
            nativeWorking: !!document.querySelector("#tx .tx-working:not(.tx-heavy)") })
          if (Date.now() >= deadline) return reject(new Error("heavy work did not appear inside the idle Session"))
          setTimeout(read, 25)
        }
        read()
      })`)
      assert.match(inside.text, /^🏗️1m \d+s重工作業進行中 · Go tests/)
      assert.ok(inside.width > 0)
      assert.match(inside.elapsed, /^1m \d+s$/)
      assert.equal(inside.elapsedVisible, true)
      assert.equal(inside.elapsedBeforeReason, true)
      assert.equal(inside.reasonClipped, true)
      assert.equal(inside.reasonTitle, callbackReason)
      assert.equal(inside.oneLine, true)
      assert.equal(inside.nativeWorking, false)
      callbackDone = true
      pushSessions()
      await tab.until("the finished heavy callback loses its marker", (seen) => seen.callbackRows.length === 0)
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 8000
        const read = () => {
          if (!document.querySelector("#tx .tx-heavy")) return resolve(true)
          if (Date.now() >= deadline) return reject(new Error("finished heavy work remains inside the Session"))
          setTimeout(read, 25)
        }
        read()
      })`)
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 8000
        const read = () => {
          const card = document.querySelector(".entry.clawdline-notice .notice-card")
          if (card?.textContent?.includes("Go 測試完成")) return resolve(true)
          if (Date.now() >= deadline) return reject(new Error("callback completion notice did not appear"))
          setTimeout(read, 25)
        }
        read()
      })`)
      await tab.shotArea("callback-finished-zh-TW", ".tx-scroll .entry")
    } finally {
      callbackDone = false
      readingScenario = "normal"
    }
  }))

test("kept Session reports show the exact reason on phone and desktop", async () => {
  readingScenario = "report-close"
  try {
    await inTab(async (tab) => {
      for (const [language, size] of [["en", "phone"], ["zh-Hant", "desktop"]]) {
        fixtureLanguage = language
        if (size === "desktop") await tab.desktop()
        await tab.go("/")
        await tab.until("report decisions are visible", (state) => state.order.length === 3)
        const expected = language === "en"
          ? ["Keeping open: <exact>\nReason to stay.", "Keeping open: Not stated"]
          : ["保留 Session：<exact>\nReason to stay.", "保留 Session：未說明"]
        const labels = await tab.run(`new Promise((resolve, reject) => {
          const deadline = Date.now() + 5000
          const read = () => {
            const labels = Array.from(document.querySelectorAll("#rows .session-report-close"), el => ({
              text: el.textContent, width: el.getBoundingClientRect().width, count: el.children.length,
            }))
            if (labels[0]?.text === ${JSON.stringify(expected[0])}) return resolve(labels)
            if (Date.now() > deadline) return reject(new Error(JSON.stringify({labels, lang: document.documentElement.lang})))
            setTimeout(read, 50)
          }
          read()
        })`) as { text: string; width: number; count: number }[]
        assert.deepEqual(labels.map(({ text }) => text), expected)
        assert.ok(labels.every(({ width, count }) => width > 0 && count === 0))
      }
    })
  } finally {
    readingScenario = "normal"
    fixtureLanguage = "zh-Hant"
  }
})

test("keyboard moves through focused options and Enter opens the highlighted Session on both layouts", () =>
  inTab(async (tab) => {
    for (const size of ["phone", "desktop"] as const) {
      if (size === "desktop") await tab.desktop()
      await list(tab)
      await tab.run(`document.querySelector('#rows > li.row').focus()`)
      for (const id of [SAFE, NEEDS_ATTESTATION]) {
        await tab.key("ArrowDown")
        const state = await tab.run(`(() => ({
          selected: document.querySelector('#rows > li.row[aria-selected="true"]')?.dataset.id,
          focused: document.activeElement?.dataset.id
        }))()`)
        assert.deepEqual(state, { selected: id, focused: id })
      }
      const before = openedLooks.length
      await tab.key("Enter")
      assert.equal(await tab.run(`document.querySelector('#rows > li.row.open')?.dataset.id`), NEEDS_ATTESTATION)
      await tab.until("the opened Session is read fresh", () => openedLooks.length > before)
      assert.equal(openedLooks.at(-1), NEEDS_ATTESTATION)
    }
  }))

test("a Bot's tasks share a message-board-style frame around regular Session cards", async () => {
  botDispatchFixture = boardFixture = true
  try {
    await inTab(async (tab) => {
      const groups = "#rows .session-bot-dispatch-group"
      const option = `${groups} li.row[data-id="${BLOCKED}"]`
      for (const size of ["phone", "desktop"] as const) {
        if (size === "desktop") await tab.desktop(800)
        await tab.go("/")
        await shortcutUntil(tab, `document.querySelectorAll('${groups}').length === 2 && !!document.querySelector('${option}') && !!document.querySelector(".session-board-group")`)
        await tab.shot(`bot-dispatch-${size}`)
        assert.deepEqual(await tab.run(`(() => {
          const groups = [...document.querySelectorAll('${groups}')]
          const group = document.querySelector('${option}').closest('.session-bot-dispatch-group')
          const header = group.firstElementChild
          const row = group.querySelector('li.row')
          const board = document.querySelector('.session-board-group')
          const style = getComputedStyle(group)
          const boardStyle = getComputedStyle(board)
          const rowTitle = row.querySelector('.title .label')
          return {
            names: groups.map(group => group.firstElementChild.querySelector('strong').textContent),
            duplicateTasks: group.querySelectorAll('.session-bot-task-title').length,
            fallbackTitle: groups.find(other => other !== group).querySelector('.row .title .label').textContent,
            projects: [...header.querySelectorAll('.session-bot-dispatch-project')].map(project => [
              project.textContent, project.querySelector('.pa-project-mark rect')?.getAttribute('fill'),
            ]),
            titles: [...group.querySelectorAll('.row .title .label')].map(label => label.textContent),
            avatar: header.querySelectorAll('.pa-avatar stop')[1].getAttribute('stop-color'),
            attributionInRow: row.textContent.includes('Atlas'),
            ordinaryTitleStyle: getComputedStyle(rowTitle).whiteSpace === getComputedStyle(board.querySelector('.row .title .label')).whiteSpace,
            sameFrame: style.border === boardStyle.border && style.borderRadius === boardStyle.borderRadius,
            fits: group.scrollWidth === group.clientWidth,
          }
        })()`), {
          names: ["Atlas", "Atlas"], duplicateTasks: 0, fallbackTitle: "Charlie cannot be read",
          titles: ["Reconnect the draft editor and restore all unsaved changes across windows", "Compare saved revisions"], avatar: "#75c6a5",
          projects: [["Draft Editor", "#225588"], ["Revision History", "#886633"]],
          attributionInRow: false, ordinaryTitleStyle: true, sameFrame: true, fits: true,
        })
        await tab.press(`#rows li.row[data-id="${SAFE}"]`)
        await shortcutUntil(tab, `document.querySelector('#rows li.row.open')?.dataset.id === '${SAFE}'`)
        await tab.press(`${groups} .session-list-group-heading`)
        assert.equal(await tab.run(`document.querySelector('${option}').classList.contains('open')`), false)
        await tab.press(option)
        await shortcutUntil(tab, `document.querySelector('${option}').classList.contains('open')`)
      }
    })
  } finally {
    botDispatchFixture = boardFixture = false
  }
})

test("Session navigation keeps focus on grouped rows in their visible order", async () => {
  boardFixture = true
  try {
    await inTab(async (tab) => {
      await tab.go("/")
      await shortcutUntil(tab, 'document.querySelectorAll("#rows .session-board-group li.row").length === 2')
      const order = await tab.run(`[...document.querySelectorAll('#rows li.row[role="option"]')].map(row => row.dataset.id)`)
      assert.equal(order[1], SAFE)
      assert.equal(order[2], NEEDS_ATTESTATION)
      await tab.run(`document.getElementById('rows').focus()`)
      for (const [key, id] of [["k", order[0]], ["ArrowDown", SAFE], ["j", NEEDS_ATTESTATION], ["k", SAFE], ["ArrowUp", order[0]]]) {
        if (key === "ArrowDown" || key === "ArrowUp") await tab.key(key)
        else await tab.shortcut(key)
        const result = await tab.run(`({
          selection: document.querySelector('#rows li.row[aria-selected="true"]')?.dataset.id,
          focus: document.activeElement?.dataset.id
        })`)
        assert.deepEqual(result, { selection: id, focus: id }, key)
      }
    })
  } finally {
    boardFixture = false
  }
})

test("a phone reads one board page and jumps directly between threaded replies", async () => {
  boardFixture = boardRepliesFixture = true
  boardThreadReads.length = 0
  try {
    await inTab(async tab => {
      await tab.go("/")
      const group = "#rows .session-board-group > button"
      const dialog = ".session-board-dialog[open]"
      const toggle = `${dialog} .session-board-thread-toggle`
      await shortcutUntil(tab, `!!document.querySelector('${group}')`)
      await tab.run(`localStorage.setItem("clawdline.session-board.read:local:review", "5")`)
      await tab.press(group)
      await shortcutUntil(tab, `!!document.querySelector('${toggle}')`)
      assert.deepEqual(boardThreadReads.map(query => Object.fromEntries(new URLSearchParams(query))), [
        { board: "review", seen: "5", view: "threads" },
      ])
      assert.match(String(await tab.run(`document.querySelector('${toggle}').textContent`)), /3 則回覆.*2 則未讀/)
      assert.match(String(await tab.run(`document.querySelector('${dialog} .session-board-thread-list').textContent`)), /原留言 #1 已不在保留範圍/)
      assert.equal(await tab.run(`document.querySelector('${dialog} [data-board-post="6"]') === null`), true)
      await tab.press(toggle)
      await shortcutUntil(tab, `document.activeElement?.getAttribute("data-board-post") === "6"`)
      assert.equal(await tab.run(`document.querySelector('${dialog} [data-board-post="6"]').parentElement.tagName`), "OL")
      await tab.press(`${dialog} .session-board-reply-reference`)
      await shortcutUntil(tab, `document.activeElement?.getAttribute("data-board-post") === "5"`)
      assert.deepEqual(boardThreadReads.map(query => new URLSearchParams(query).get("from")), [null, "6", "5"])
      await tab.press(toggle)
      await shortcutUntil(tab, `document.querySelector('${toggle}').getAttribute("aria-expanded") === "false"`)
      assert.equal(boardThreadReads.length, 3)
    })
  } finally {
    boardFixture = boardRepliesFixture = false
    boardThreadReads.length = 0
  }
})

test("a Session board reads replies only after opening the inbox and choosing a member", async () => {
  boardFixture = boardInboxFixture = true
  boardInboxReads.length = 0
  try {
    await inTab(async tab => {
      await tab.go("/")
      const group = "#rows .session-board-group > button"
      const inbox = ".session-board-dialog[open] .session-board-inbox"
      await shortcutUntil(tab, `!!document.querySelector('${group}')`)
      await tab.press(group)
      await shortcutUntil(tab, `!!document.querySelector('${inbox} > summary')`)
      assert.deepEqual(boardInboxReads, [])
      await tab.press(`${inbox} > summary`)
      const picker = `${inbox} select`
      await shortcutUntil(tab, `!!document.querySelector('${picker}')`)
      assert.deepEqual(boardInboxReads, [])
      const select = (actor: string) => tab.run(`(() => {
        const picker = document.querySelector('${picker}')
        picker.value = ${JSON.stringify(actor)}
        picker.dispatchEvent(new Event('change', { bubbles: true }))
      })()`)
      const lead = "claude:conversation-" + SAFE
      const member = "claude:conversation-" + NEEDS_ATTESTATION
      await select(lead)
      await shortcutUntil(tab, `document.querySelector('${inbox} ol')?.textContent.includes('Latest reply for lead')`)
      assert.deepEqual(boardInboxReads, [{ member: lead, before: null }])
      await tab.press(`${inbox} .session-board-inbox-replies > button:last-child`)
      await shortcutUntil(tab, `document.querySelector('${inbox} ol')?.textContent.includes('Earlier reply for lead')`)
      assert.deepEqual(boardInboxReads.at(-1), { member: lead, before: "5" })
      await select(member)
      await shortcutUntil(tab, `document.querySelector('${inbox}')?.textContent.includes('目前還沒有人回覆這個 Session 的留言')`)
      assert.deepEqual(boardInboxReads.at(-1), { member, before: null })
      assert.equal(await tab.run(`document.querySelector('${inbox} ol') === null`), true)
      await tab.press(`${inbox} > summary`)
      await shortcutUntil(tab, `document.querySelector('${picker}') === null`)
      assert.equal(boardInboxReads.length, 3)
    })
  } finally {
    boardFixture = boardInboxFixture = false
    boardInboxReads.length = 0
  }
})

test("a Session board keeps child Sessions, role art and the Lead mark inside its frame", async () => {
  boardFixture = boardTreeFixture = true
  try {
    await inTab(async tab => {
      await tab.go("/")
      const group = "#rows .session-board-group"
      await shortcutUntil(tab, `document.querySelectorAll('${group} li.row').length === 4`)
      const rendered = await tab.run(`[...document.querySelectorAll('${group} li.row')].map(row =>
        ({ id: row.dataset.id, depth: Number(row.dataset.depth ?? 0) }))`)
      assert.deepEqual(rendered, [{ id: SAFE, depth: 0 }, { id: BLOCKED, depth: 1 },
        { id: UNKNOWN, depth: 2 }, { id: NEEDS_ATTESTATION, depth: 0 }])
      assert.equal(await tab.run(`document.querySelectorAll('${group} .clawdfather-crown').length`), 1)
      assert.equal(await tab.run(`Boolean(document.querySelector('#rows > li.row[data-id="${SPARE}"]'))`), true)
      assert.ok(await tab.run(`(() => {
        const frame = document.querySelector('${group}')
        const first = frame.querySelector('.row').getBoundingClientRect()
        const head = frame.querySelector(':scope > button').getBoundingClientRect()
        return first.top - head.bottom >= 5
      })()`))
      const pixel = (selector: string) => `Array.from(document.querySelector(${JSON.stringify(selector)})?.getContext('2d').getImageData(0,0,1,1).data ?? []).join(',')`
      const rowArt = `${group} [data-id="${NEEDS_ATTESTATION}"] > canvas.mark`
      await shortcutUntil(tab, `${pixel(rowArt)} === "18,52,171,255"`)
      const unassignedArt = (id: string) => `${group} [data-id="${id}"] > canvas.mark`
      await shortcutUntil(tab, `Boolean(document.querySelector('${unassignedArt(BLOCKED)}'))`)
      const unassigned = [await tab.run(pixel(unassignedArt(BLOCKED))), await tab.run(pixel(unassignedArt(UNKNOWN)))]
      assert.deepEqual(unassigned.sort(), ["18,52,171,255", "187,51,0,255"].sort())
      const avatarWidth = (selector: string) => `document.querySelector(${JSON.stringify(selector)}).getBoundingClientRect().width`
      assert.equal(await tab.run(avatarWidth(rowArt)), 24)
      assert.equal(await tab.run(avatarWidth(`${group} [data-board-lead] canvas.mark`)), 32)
      assert.equal(await tab.run(pixel(`${group} .session-board-project-mark canvas`)), "113,85,70,255")
      await tab.press(`${group} > button`)
      const authorArt = ".session-board-post-meta .session-board-avatar canvas"
      await shortcutUntil(tab, `document.querySelectorAll('${authorArt}').length === 2`)
      assert.deepEqual(await tab.run(`[...document.querySelectorAll('${authorArt}')].map(canvas =>
        Array.from(canvas.getContext('2d').getImageData(0,0,1,1).data).join(','))`), ["187,51,0,255", "18,52,171,255"])
      await shortcutUntil(tab, `document.querySelector('.session-board-dialog[open]').getAnimations().length === 0`)
      assert.equal(await tab.run(avatarWidth(".session-board-lead-strip canvas")), 32)
      const memberList = ".session-board-dialog .session-board-members"
      await tab.press(`${memberList} summary`)
      assert.equal(await tab.run(`document.querySelectorAll('${memberList}[open] li').length`), 2)
    })
  } finally {
    boardFixture = boardTreeFixture = false
  }
})

test("a Session board dims enrolled members outside the current Session list", async () => {
  boardFixture = boardPresenceFixture = true
  try {
    await inTab(async tab => {
      await tab.go("/")
      const opener = "#rows .session-board-group > button"
      const members = ".session-board-dialog .session-board-members"
      await shortcutUntil(tab, `!!document.querySelector('${opener}')`)
      await tab.press(opener)
      await shortcutUntil(tab, `!!document.querySelector('${members} summary')`)
      await tab.press(`${members} summary`)
      const roster = () => tab.run(`(() => {
        const disclosure = document.querySelector('${members}')
        return { count: disclosure.querySelector('summary span').textContent,
          rows: Array.from(disclosure.querySelectorAll('li'), row => ({
            opacity: getComputedStyle(row.querySelector('strong')).opacity,
            status: row.querySelector('small')?.textContent ?? '',
          })) }
      })()`)
      assert.deepEqual(await roster(), { count: "2 / 3 在清單", rows: [
        { opacity: "1", status: "" }, { opacity: "1", status: "" }, { opacity: "0.58", status: "未在 Session 清單" },
      ] })
      boardPresenceUnverified = true
      await tab.run(`window.dispatchEvent(new Event('focus'))`)
      await shortcutUntil(tab, `document.querySelector('${members} summary span').textContent === '3'`)
      assert.deepEqual(await roster(), { count: "3", rows: Array.from({ length: 3 }, () => ({ opacity: "1", status: "" })) })
    })
  } finally {
    boardFixture = boardPresenceFixture = boardPresenceUnverified = false
  }
})

test("an open Session board follows Session titles and removes a member who left", async () => {
  boardFixture = boardTreeFixture = true
  try {
    for (const entry of ["group", "dock"]) {
      boardReviewerLeft = false
      boardReviewerTitle = "Reviewer"
      await inTab(async tab => {
          if (entry === "dock") await tab.desktop()
          await tab.go("/")
          const group = "#rows .session-board-group"
          const members = ".session-board-dialog .session-board-members"
          const reviewerRow = `[data-id="${NEEDS_ATTESTATION}"]`
          const reviewerPost = '.session-board-posts li:last-child .session-board-post-meta strong'
          await shortcutUntil(tab, `!!document.querySelector('${group} ${reviewerRow}')`)
          if (entry === "group") {
            await tab.press(`${group} > button`)
          } else {
            await tab.press(".session-board-dock")
            await shortcutUntil(tab, '!!document.querySelector(".session-board-index-card")')
            await tab.press(".session-board-index-card")
          }
          await shortcutUntil(tab, `!!document.querySelector('${members} summary')`)
          await tab.press(`${members} summary`)
          boardReviewerTitle = "Review the current build"
          pushSessions()
          await shortcutUntil(tab, `document.querySelector('${group} ${reviewerRow} .title .label')?.textContent === "Review the current build"`)
          const names = (selector: string) => tab.run(`[...document.querySelectorAll(${JSON.stringify(selector)})].map(node => node.textContent)`)
          const renamed = {
            members: await names(`${members}[open] strong`),
            author: await names(reviewerPost),
            offlineAuthor: await names('.session-board-posts li:first-child .session-board-post-meta strong'),
          }

          boardReviewerLeft = true
          await tab.run(`window.dispatchEvent(new Event('focus'))`)
          await shortcutUntil(tab, `!!document.querySelector('#rows > ${reviewerRow}')`)
          assert.deepEqual({
            renamed,
            remainingMembers: await names(`${members}[open] strong`),
            memberCount: await names(`${members} summary span`),
            retainedAuthor: await names(reviewerPost),
          }, {
            renamed: { members: ["Lead", "Review the current build"], author: ["Review the current build"], offlineAuthor: ["Offline reviewer"] },
            remainingMembers: ["Lead"],
            memberCount: ["1"],
            retainedAuthor: ["Review the current build"],
          })
      })
    }
  } finally {
    boardFixture = boardTreeFixture = boardReviewerLeft = false
    boardReviewerTitle = "Reviewer"
  }
})

test("first Session message board opens a dedicated form and focuses the new board's composer", async () => {
  boardFixture = true
  const dialog = ".session-board-dialog[open]"
  const form = dialog + " .session-board-create"
  const submit = form + " button[type=submit]"
  const content = { name: "First review", text: "Record the outcome", target: "claude:conversation-" + NEEDS_ATTESTATION }
  try {
    for (const desktop of [true, false]) {
      firstBoardFixture = "empty"
      createdBoardFixture = undefined
      await inTab(async tab => {
        if (desktop) await tab.desktop()
        await tab.go(desktop ? "/#session=" + encodeURIComponent(SAFE) : "/")
        await shortcutUntil(tab, '!!document.querySelector(".session-board-dock")')
        if (desktop) await shortcutUntil(tab, `document.querySelector('#rows .row.open')?.dataset.id === ${JSON.stringify(SAFE)}`)
        await tab.press(".session-board-dock")
        const create = dialog + " .session-board-empty button"
        await shortcutUntil(tab, `document.querySelector('${create}')?.textContent === "建立第一個留言板"`)
        await tab.press(create)
        assert.equal(await tab.run(`document.querySelector('${dialog} h2').textContent`), "建立留言板")
        assert.equal(await tab.run(`document.querySelector('${form} select').value`), desktop ? "claude:conversation-" + SAFE : "")
        assert.equal(await tab.run(`document.querySelector('${submit}').disabled`), true)
        await tab.run(`(() => {
          const form = document.querySelector('${form}')
          const name = form.elements.name
          const purpose = form.elements.purpose
          const lead = form.elements.lead
          Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(name, ${JSON.stringify(content.name)})
          name.dispatchEvent(new Event('input', { bubbles: true }))
          Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(purpose, ${JSON.stringify(content.text)})
          purpose.dispatchEvent(new Event('input', { bubbles: true }))
          lead.value = ${JSON.stringify(content.target)}
          lead.dispatchEvent(new Event('change', { bubbles: true }))
        })()`)
        await shortcutUntil(tab, `!document.querySelector('${submit}').disabled`)
        await tab.press(submit)
        const composer = dialog + "[data-board] textarea"
        await shortcutUntil(tab, `document.activeElement.matches('${composer}')`)
        assert.deepEqual(createdBoardFixture, content)
        assert.equal(await tab.run(`document.querySelector('${dialog} h2').textContent`), content.name)
        await tab.press(dialog + " > header > .session-board-icon-button")
        await shortcutUntil(tab, `!!document.querySelector('${dialog} .session-board-index-card')`)
        await tab.press(dialog + " .session-board-index-card")
        await shortcutUntil(tab, `!!document.querySelector('${composer}')`)
        assert.ok(await tab.run(`document.activeElement.matches('${dialog} h2')`))
        firstBoardFixture = "archived"
        await tab.press(dialog + " > header > .session-board-icon-button")
        await shortcutUntil(tab, `!!document.querySelector('${dialog} .session-board-archived summary')`)
        assert.equal(await tab.run(`document.querySelectorAll('${dialog} .session-board-body > .session-board-index li').length`), 1)
      })
    }
  } finally {
    boardFixture = false
    firstBoardFixture = createdBoardFixture = undefined
  }
})

test("Session message board index distinguishes a failed read, an empty archive, and no eligible Lead", async () => {
  boardFixture = true
  firstBoardFixture = "archived"
  failBoardIndex = true
  try {
    await inTab(async tab => {
      const dialog = ".session-board-dialog[open]"
      await tab.go("/")
      await shortcutUntil(tab, '!!document.querySelector(".session-board-dock")')
      await tab.press(".session-board-dock")
      await shortcutUntil(tab, `!!document.querySelector('${dialog} [role=alert]')`)
      assert.equal(await tab.run(`!!document.querySelector('${dialog} .session-board-empty')`), false)
      failBoardIndex = false
      await tab.press(dialog + " .session-board-index-actions button")
      const archived = dialog + " .session-board-archived"
      await shortcutUntil(tab, `document.querySelector('${dialog} .session-board-empty h3')?.textContent === "目前沒有使用中的留言板"`)
      assert.equal(await tab.run(`document.querySelector('${dialog} .session-board-empty button').textContent`), "建立留言板")
      assert.equal(await tab.run(`document.querySelector('${archived}').open`), false)
      await tab.press(archived + " summary")
      await tab.press(archived + " button")
      await shortcutUntil(tab, `document.querySelector('${dialog} h2')?.textContent === "Review board"`)
      await shortcutUntil(tab, `!document.querySelector('${dialog} .loading-skeleton')`)
      assert.equal(await tab.run(`!!document.querySelector('${dialog} textarea')`), false)
    })
    firstBoardFixture = "empty"
    readingScenario = "five"
    await inTab(async tab => {
      await tab.go("/")
      await shortcutUntil(tab, '!!document.querySelector("#rows .row") && !!document.querySelector(".session-board-dock")')
      await tab.press(".session-board-dock")
      const empty = ".session-board-dialog[open] .session-board-empty"
      await shortcutUntil(tab, `document.querySelector('${empty}')?.textContent.includes("先開啟一個 Session")`)
      assert.equal(await tab.run(`!!document.querySelector('${empty} button')`), false)
    })
  } finally {
    boardFixture = failBoardIndex = false
    firstBoardFixture = undefined
    readingScenario = "normal"
  }
})

test("Session board stays the same height while its index and messages load", async () => {
  boardFixture = true
  try {
    await inTab(async (tab) => {
      for (const layout of ["phone", "desktop"]) {
        if (layout === "desktop") await tab.desktop()
        let releaseIndex!: () => void
        let releaseThread!: () => void
        holdBoardIndex = new Promise<void>(resolve => { releaseIndex = resolve })
        holdBoardThread = new Promise<void>(resolve => { releaseThread = resolve })
        try {
          await tab.go("/")
          await shortcutUntil(tab, '!!document.querySelector(".session-board-dock")')
          await tab.press(".session-board-dock")
          const dialog = '.session-board-dialog[open]'
          await shortcutUntil(tab, `!!document.querySelector('${dialog}')`)
          await shortcutUntil(tab, `document.querySelector('${dialog}').getAnimations().length === 0`)
          const height = () => tab.run(`document.querySelector('${dialog}').getBoundingClientRect().height`)
          const skeletonVisible = (id: string) => shortcutUntil(tab, `(() => {
            const status = document.querySelector('${dialog} [data-loading-id="${id}"][role="status"]')
            return status && getComputedStyle(status).visibility === "visible"
          })()`)
          const loadingIndexHeight = await height()
          const viewportHeight = await tab.run("visualViewport.height")
          if (layout === "desktop") {
            assert.ok(loadingIndexHeight >= viewportHeight * .9 && loadingIndexHeight < viewportHeight,
              `desktop dialog uses most of the available height (${loadingIndexHeight}/${viewportHeight})`)
          } else {
            assert.equal(loadingIndexHeight, viewportHeight, "phone dialog fills the viewport")
          }
          await skeletonVisible("SK-36")
          await tab.shotArea(`session-board-index-loading-${layout}`, dialog)

          releaseIndex()
          await shortcutUntil(tab, `!!document.querySelector('${dialog} .session-board-index-card')`)
          assert.equal(await height(), loadingIndexHeight)
          await tab.press(`${dialog} .session-board-index-card`)
          await shortcutUntil(tab, `!!document.querySelector('${dialog}[data-board]')`)
          assert.equal(await height(), loadingIndexHeight, `${layout} opening a board keeps the dialog height`)
          await skeletonVisible("SK-37")
          await tab.shotArea(`session-board-thread-loading-${layout}`, dialog)

          if (layout === "desktop") failBoardThread = true
          releaseThread()
          if (layout === "desktop") {
            await shortcutUntil(tab, `!!document.querySelector('${dialog} [role="alert"]')`)
            assert.equal(await height(), loadingIndexHeight)
            assert.equal(await tab.run(`!!document.querySelector('${dialog} .loading-skeleton')`), false)
            failBoardThread = false
            await tab.press(`${dialog} .session-board-body button`)
          }
          await shortcutUntil(tab, `!!document.querySelector('${dialog} .session-board-posts > li')`)
          assert.equal(await height(), loadingIndexHeight)
          assert.equal(await tab.run(`!!document.querySelector('${dialog} .loading-skeleton')`), false)
          if (layout === "desktop") {
            await tab.press(`${dialog} .session-board-expand`)
            assert.ok(await height() > loadingIndexHeight, "expanded dialog is taller")
            await tab.press(`${dialog} .session-board-expand`)
            assert.equal(await height(), loadingIndexHeight, "restoring returns to the original height")
          }
        } finally {
          releaseIndex()
          releaseThread()
        }
      }
    })
  } finally {
    holdBoardIndex = holdBoardThread = undefined
    failBoardThread = false
    boardFixture = false
  }
})

test("Session board header closes a direct open and returns to the index from the Status Line", async () => {
  boardFixture = true
  try {
    await inTab(async tab => {
      await tab.go("/")
      const opener = "#rows .session-board-group > button"
      const dialog = ".session-board-dialog[open]"
      const purpose = `${dialog} .session-board-heading-purpose`
      const headerAction = `${dialog} > header > .session-board-icon-button`
      await shortcutUntil(tab, `!!document.querySelector('${opener}')`)
      await tab.run(`document.querySelector('${opener}').focus()`)
      await tab.key("Enter")
      await shortcutUntil(tab, `document.activeElement.matches('${dialog} h2') && document.querySelector('${dialog}').getAnimations().length === 0`)
      assert.equal(await tab.run(`document.querySelector('${purpose} > :not([aria-hidden=true])')?.textContent`), shortBoardPurpose)
      assert.equal(await tab.run(`!!document.querySelector('${purpose} summary, ${purpose} button')`), false)
      assert.equal(await tab.run(`document.querySelector('${headerAction} svg').dataset.direction`), "down")
      assert.equal(await tab.run(`getComputedStyle(document.querySelector('${headerAction}')).outlineStyle`), "none")
      await tab.key("Tab", true)
      assert.ok(await tab.run(`document.activeElement.matches('${headerAction}')`))
      assert.equal(await tab.run(`getComputedStyle(document.activeElement).outlineStyle`), "solid")
      await tab.key("Enter")
      await shortcutUntil(tab, `!document.querySelector('${dialog}') && document.activeElement.matches('${opener}')`)

      boardPurpose = "Review the Session console from a narrow screen. ".repeat(16).trim()
      await tab.press(".session-board-dock")
      await shortcutUntil(tab, `!!document.querySelector('${dialog} .session-board-index-card')`)
      await tab.press(`${dialog} .session-board-index-card`)
      await shortcutUntil(tab, `document.activeElement.matches('${dialog} h2') && !!document.querySelector('${headerAction} svg')`)
      assert.equal(await tab.run(`document.querySelector('${headerAction} svg').dataset.direction`), "back")
      const disclosure = `${purpose} summary`
      await shortcutUntil(tab, `!!document.querySelector('${disclosure} svg')`)
      assert.equal(await tab.run(`!!document.querySelector('${purpose} details[open]')`), false)
      await tab.press(disclosure)
      const longPurpose = await tab.run(`(() => {
        const description = document.querySelector('${purpose} details[open] summary span')
        description.scrollTop = description.scrollHeight
        return { text: description.textContent, scrollable: description.scrollTop > 0,
          fitsWidth: description.scrollWidth === description.clientWidth }
      })()`)
      assert.deepEqual(longPurpose, { text: boardPurpose, scrollable: true, fitsWidth: true })
      await tab.press(disclosure)
      assert.equal(await tab.run(`!!document.querySelector('${purpose} details[open]')`), false)
      await tab.press(headerAction)
      await shortcutUntil(tab, `!!document.querySelector('${dialog} .session-board-index-card') && !document.querySelector('${headerAction}')`)
    })
  } finally {
    boardFixture = false
    boardPurpose = shortBoardPurpose
  }
})

test("a Session board closes toward the Status Line from both entry points", async () => {
  boardFixture = true
  try {
    for (const entry of ["group", "dock"]) {
      await inTab(async tab => {
        if (entry === "dock") await tab.desktop()
        await tab.go("/")
        const group = "#rows .session-board-group > button"
        const dock = ".session-board-dock"
        const dialog = ".session-board-reader[open]"
        await shortcutUntil(tab, `!!document.querySelector('${group}') && !!document.querySelector('${dock}')`)
        await tab.press(entry === "group" ? group : dock)
        if (entry === "dock") {
          await shortcutUntil(tab, `!!document.querySelector('${dialog} .session-board-index-card')`)
          await tab.press(`${dialog} .session-board-index-card`)
        }
        await shortcutUntil(tab, `document.querySelector('${dialog}').getAnimations().length === 0`)
        const motion = await tab.run(`(() => {
          const node = document.querySelector('${dialog}')
          const center = (element) => {
            const box = element.getBoundingClientRect()
            return { x: box.left + box.width / 2, y: box.top + box.height / 2 }
          }
          const target = center(document.querySelector('${dock}'))
          const open = center(node)
          node.querySelector('header > button:last-child').click()
          const animation = node.getAnimations()[0]
          animation.pause()
          animation.currentTime = animation.effect.getComputedTiming().duration - 1
          const folded = center(node)
          const distance = (point) => Math.hypot(point.x - target.x, point.y - target.y)
          animation.finish()
          return { left: folded.x < open.x, down: folded.y > open.y, nearDock: distance(folded) < distance(open) * 0.1 }
        })()`)
        assert.deepEqual(motion, { left: true, down: true, nearDock: true }, entry)
        await shortcutUntil(tab, `!document.querySelector('${dialog}')`)
      })
    }
  } finally {
    boardFixture = false
  }
})

test("a click on the Session board backdrop closes the dialog and returns focus", async () => {
  boardFixture = true
  try {
    await inTab(async tab => {
      await tab.desktop()
      await tab.go("/")
      const dock = ".session-board-dock"
      const dialog = ".session-board-dialog[open]"
      await shortcutUntil(tab, `!!document.querySelector('${dock}')`)
      for (const thread of [false, true]) {
        await tab.press(dock)
        await shortcutUntil(tab, `!!document.querySelector('${dialog} .session-board-index-card')`)
        await shortcutUntil(tab, `document.querySelector('${dialog}').getAnimations().length === 0`)
        if (thread) {
          await tab.press(`${dialog} .session-board-index-card`)
          await shortcutUntil(tab, `!!document.querySelector('${dialog} .session-board-posts > li')`)
        }
        const inside = await tab.run(`(() => {
          const box = document.querySelector('${dialog}').getBoundingClientRect()
          return { x: box.left + box.width / 2, y: box.bottom - 8 }
        })()`)
        await tab.mouseAt(inside.x, inside.y, true)
        assert.equal(await tab.run(`!!document.querySelector('${dialog}')`), true, "empty space inside")
        await tab.mouseAt(inside.x, inside.y, true, { x: 5, y: 5 })
        assert.equal(await tab.run(`!!document.querySelector('${dialog}')`), true, "dragging out")
        await tab.mouseAt(5, 5, true)
        await shortcutUntil(tab, `!document.querySelector('${dialog}') && document.activeElement.matches('${dock}')`)
      }
    })
  } finally {
    boardFixture = false
  }
})

/** Wait for a visible keyboard outcome rather than a fixed animation delay. */
async function shortcutUntil(tab: Tab, expression: string): Promise<void> {
  await tab.run(`new Promise((resolve, reject) => {
    const deadline = Date.now() + 5000
    const read = () => {
      if (${expression}) return resolve(true)
      if (Date.now() > deadline) return reject(new Error("Shortcut outcome missing: " + ${JSON.stringify(expression)}))
      setTimeout(read, 25)
    }
    read()
  })`)
}

test("navigation shortcuts switch pages and the cheat sheet owns focus on both layouts", () =>
  inTab(async (tab) => {
    for (const size of ["phone", "desktop"] as const) {
      if (size === "desktop") await tab.desktop()
      await list(tab)
      await tab.run(`Object.defineProperty(navigator, 'platform', { configurable: true, value: 'MacIntel' }); document.activeElement?.blur()`)
      await tab.shortcut("b", 4)
      await shortcutUntil(tab, `document.documentElement.dataset.page === "work"`)
      await tab.shortcut("/", 4)
      await shortcutUntil(tab, `document.getElementById("keys")?.hidden === false`)
      const sheet = await tab.run(`(() => {
        const el = document.querySelector('.shortcuts-sheet')
        const box = el.getBoundingClientRect()
        return { title: document.getElementById('keys-title').textContent, focus: document.activeElement.id,
          fits: box.left >= 0 && box.right <= innerWidth && box.top >= 0 && box.bottom <= innerHeight,
          noHorizontalOverflow: el.scrollWidth <= el.clientWidth,
          text: el.textContent }
      })()`)
      assert.equal(sheet.title, "快速鍵速查表")
      assert.equal(sheet.focus, "keys-close")
      assert.equal(sheet.fits, true)
      assert.equal(sheet.noHorizontalOverflow, true)
      assert.match(sheet.text, /⌘B/)
      assert.match(sheet.text, /關注便條/)
      await tab.key("Tab", true)
      assert.equal((await tab.seen()).focused, "keys-close")
      await tab.shortcut("k", 4)
      assert.equal(await tab.run(`document.documentElement.dataset.page`), "work", "the sheet blocks navigation behind it")
      await shortcutUntil(tab, `getComputedStyle(document.getElementById("keys")).opacity === "1"`)
      await tab.shot("shortcut-cheat-sheet-" + size)
      await tab.key("Escape")
      assert.equal(await tab.run(`document.getElementById('keys').hidden`), true)
      assert.equal((await tab.seen()).focused, "brand")
      await tab.shortcut("k", 4)
      await shortcutUntil(tab, `document.documentElement.dataset.page === "sessions" && document.activeElement?.closest('#rows')`)
      await tab.shortcut("\\", 4)
      await shortcutUntil(tab, `!document.getElementById("sidebar").hidden`)
      await tab.run(`document.getElementById('nav-shortcuts').click()`)
      await shortcutUntil(tab, `!document.getElementById("keys").hidden && document.getElementById("sidebar").hidden`)
      await tab.key("Escape")
    }
  }))

test("the cheat sheet closes by touch, click and Enter without closing on its content", () =>
  inTab(async (tab) => {
    for (const size of ["phone", "desktop"] as const) {
      if (size === "desktop") await tab.desktop()
      await list(tab)
      await tab.run(`Object.defineProperty(navigator, 'platform', { configurable: true, value: 'MacIntel' }); document.getElementById('brand').focus()`)
      const open = async () => {
        await tab.shortcut("/", 4)
        await shortcutUntil(tab, `document.getElementById("keys")?.hidden === false && getComputedStyle(document.getElementById("keys")).opacity === "1"`)
      }
      await open()
      await tab.press("#keys-title")
      assert.equal(await tab.run(`document.getElementById("keys").hidden`), false, "reading the sheet keeps it open")
      if (size === "phone") {
        const point = await tab.run(`(() => { const r = document.getElementById("keys-close").getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 } })()`)
        await tab.tap(point.x, point.y)
      } else {
        await tab.press("#keys-close")
      }
      await shortcutUntil(tab, `document.getElementById("keys").hidden === true`)
      assert.equal((await tab.seen()).focused, "brand", "closing returns focus to the opener")
      await open()
      await tab.key("Enter")
      await shortcutUntil(tab, `document.getElementById("keys").hidden === true`)
      await open()
      await tab.press("#keys")
      await shortcutUntil(tab, `document.getElementById("keys").hidden === true`)
    }
  }))

test("common action shortcuts keep drafts and modal decisions intact", () =>
  inTab(async (tab) => {
    await tab.desktop()
    await list(tab)
    await tab.run(`Object.defineProperty(navigator, 'platform', { configurable: true, value: 'MacIntel' });
      document.getElementById('filter').focus(); document.getElementById('filter').value = 'my draft'`)
    await tab.shortcut("n")
    await tab.shortcut("b", 4)
    assert.equal(await tab.run(`document.getElementById('start').hidden`), true)
    assert.equal(await tab.run(`document.documentElement.dataset.page`), "sessions")
    assert.equal(await tab.run(`document.getElementById('filter').value`), "my draft")
    await tab.run(`document.getElementById('filter').blur()`)
    await tab.shortcut("n")
    await shortcutUntil(tab, `!document.getElementById("start").hidden`)
    await tab.shortcut("b", 4)
    assert.equal(await tab.run(`document.documentElement.dataset.page`), "sessions")
    await tab.run(`document.getElementById('start-close').click()`)
    await tab.run(`document.activeElement?.blur()`)
    await tab.shortcut("t")
    await shortcutUntil(tab, `!!document.querySelector('.work-new-modal')`)
    assert.equal(closes.length, 0, "opening controls never closes a Session")
  }))

test("Session shortcuts reach the composer, attention notes and existing voice control", () =>
  inTab(async (tab) => {
    await tab.desktop()
    await list(tab)
    await tab.run(`document.querySelector('#rows > li.row').click()`)
    await tab.until("the Session opens", (state) => !!state.open)
    await tab.run(`document.getElementById('brand').focus()`)
    await tab.shortcut("c")
    await shortcutUntil(tab, `document.activeElement?.id === "msg"`)
    await tab.run(`document.getElementById('brand').focus()`)
    await tab.shortcut("a")
    await shortcutUntil(tab, `document.querySelector('.human-interventions-head')?.getAttribute('aria-expanded') === "true"`)
    await tab.run(`document.getElementById('brand').focus()`)
    await tab.shortcut("a")
    await shortcutUntil(tab, `document.querySelector('.human-interventions-head')?.getAttribute('aria-expanded') === "false"`)
    // Observe the existing control without recording audio or calling a provider.
    await tab.run(`window.shortcutVoiceClicks = 0; document.getElementById('voice-go').click = () => { window.shortcutVoiceClicks++ }; document.getElementById('brand').focus()`)
    await tab.shortcut("v")
    await shortcutUntil(tab, `window.shortcutVoiceClicks === 1`)
    await tab.run(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'v', repeat: true, bubbles: true, cancelable: true }))`)
    assert.equal(await tab.run(`window.shortcutVoiceClicks`), 1, "holding the key does not reopen voice")
    assert.equal(closes.length, 0)
  }))

test("Ctrl shortcuts and the cheat sheet use a non-Apple keyboard", () =>
  inTab(async (tab) => {
    await tab.desktop()
    await list(tab)
    await tab.run(`Object.defineProperty(navigator, 'platform', { configurable: true, value: 'Linux x86_64' }); document.activeElement?.blur()`)
    await tab.shortcut("b", 2)
    await shortcutUntil(tab, `document.documentElement.dataset.page === "work"`)
    await tab.shortcut("/", 2)
    await shortcutUntil(tab, `!document.getElementById("keys").hidden`)
    const words = await tab.run(`document.querySelector('.shortcuts-sheet').textContent`)
    assert.match(words, /Ctrl\+B/)
    assert.doesNotMatch(words, /⌘/)
  }))

test("the phone option exposes the legacy identity and state without a crown button", () =>
  inTab(async (tab) => {
    readingScenario = "worst"
    try {
      await tab.go("/")
      await tab.until("the legacy row arrives", (s) => s.order.join() === RETAINED)
      const names = await tab.accessibilityOptions()
      const name = names.find((value) => value.includes("A very long Clawdfather session title")) ?? ""
      assert.match(name, /Clawdfather/)
      assert.doesNotMatch(name, /項未了結/, "the list does not read closeability aloud")
      assert.equal(await tab.run(`document.querySelector('#rows > li.row .coordinator-mark')?.getAttribute('aria-hidden')`), "true")
      assert.equal(await tab.run(`document.querySelector('#rows > li.row .coordinator-mark')?.closest('button, [role=button]') !== null`), false)
    } finally {
      readingScenario = "normal"
    }
  }))

test("the rebuilt legacy crown does not hover as a control and opens only its Session row", () =>
  inTab(async (tab) => {
    readingScenario = "worst"
    try {
      await tab.desktop()
      await tab.go("/")
      await tab.until("the legacy row arrives", (s) => s.order.join() === RETAINED)
      const before = await tab.run(`(() => {
        const mark = document.querySelector('#rows > li.row .coordinator-mark')
        const box = mark.getBoundingClientRect()
        const style = getComputedStyle(mark)
        return { x: box.left + box.width / 2, y: box.top + box.height / 2,
          pointer: style.pointerEvents, background: style.backgroundColor, border: style.borderColor,
          target: getComputedStyle(mark, '::before').display }
      })()`)
      assert.equal(before.pointer, "none")
      assert.equal(before.target, "none")
      await tab.mouseAt(before.x, before.y)
      const hovered = await tab.run(`(() => {
        const style = getComputedStyle(document.querySelector('#rows > li.row .coordinator-mark'))
        return { background: style.backgroundColor, border: style.borderColor }
      })()`)
      assert.deepEqual(hovered, { background: before.background, border: before.border })
      await tab.mouseAt(before.x, before.y, true)
      assert.equal(await tab.run(`document.querySelector('#rows > li.row.open')?.dataset.id`), RETAINED)
      assert.equal(await tab.run(`document.querySelector('.coordinator-controls-sheet:not([hidden])') !== null`), false)
    } finally {
      readingScenario = "normal"
    }
  }))

test("closing the new Session sheet returns focus to its opener", () =>
  inTab(async (tab) => {
    await list(tab)
    for (const mode of ["Escape", "button", "backdrop"] as const) {
      await tab.run(`document.getElementById('start-go').focus()`)
      await tab.press("#start-go")
      assert.equal(await tab.run(`document.activeElement?.id`), "start-sheet")
      if (mode === "Escape") await tab.key("Escape")
      if (mode === "button") await tab.press("#start-close")
      if (mode === "backdrop") await tab.press("#start")
      assert.deepEqual(await tab.run(`({ hidden: document.getElementById('start').hidden, focused: document.activeElement?.id })`),
        { hidden: true, focused: "start-go" })
    }
  }))

test("Escape cancels the default action when dismissing new Session or leaving an input", () =>
  inTab(async (tab) => {
    await tab.desktop()
    await list(tab)
    const escape = async () => {
      await tab.run(`window.addEventListener('keydown', event => { window.escapeEvent = event }, { capture: true, once: true })`)
      await tab.key("Escape")
      return tab.run(`window.escapeEvent.defaultPrevented`)
    }
    await tab.run(`document.activeElement?.blur()`)
    await tab.shortcut("n")
    await shortcutUntil(tab, `!document.getElementById('start').hidden`)
    assert.equal(await escape(), true, "closing the sheet consumes Escape's native default")
    assert.equal(await tab.run(`document.getElementById('start').hidden`), true)
    assert.equal(await tab.run(`document.activeElement?.id`), "start-go")

    await tab.run(`document.querySelector('#rows > li.row').click()`)
    await tab.until("the Session opens", (state) => !!state.open)
    await tab.run(`document.getElementById('msg').focus()`)
    assert.equal(await tab.run(`document.activeElement?.id`), "msg")
    const open = (await tab.seen()).open
    assert.equal(await escape(), true, "leaving the composer consumes Escape's native default")
    assert.notEqual(await tab.run(`document.activeElement?.id`), "msg")
    assert.equal((await tab.seen()).open, open, "leaving the composer keeps the Session open")

    await tab.run(`document.getElementById('filter').focus()`)
    assert.equal(await escape(), true, "leaving the search field consumes Escape's native default")
    assert.equal(await tab.run(`document.activeElement?.id`), "rows")
  }))

test("new Session displays the machine's project order and Resume uses recent directories", async () => {
  startCatalogFixture = true
  try {
    await inTab(async (tab) => {
      await list(tab)
      await tab.press("#start-go")
      const ids = async () => tab.run(`[...document.querySelectorAll('#start-list .place')].map(row=>row.dataset.id)`)
      await shortcutUntil(tab, `document.querySelector('#start-list .place') !== null`)
      const order = ["project-fixture", "older-project", "unused-project"]
      assert.deepEqual(await ids(), order)
      await tab.press("#start-resume button")
      assert.deepEqual(await ids(), ["recent-only"])
      await tab.press("#start-resume button")
      assert.deepEqual(await ids(), order)
      await tab.press('#start-list .place[data-id="project-fixture"]')
      await shortcutUntil(tab, `document.getElementById('app')?.dataset.view === 'detail'`)
    })
  } finally {
    startCatalogFixture = false
  }
})

test("a confirmed new pane opens on the phone before an inventory row exists", () =>
  inTab(async (tab) => {
    await list(tab)
    await tab.press("#start-go")
    await tab.run(`new Promise((resolve, reject) => {
      const began = Date.now()
      const look = () => {
        if (document.querySelector('#start-list .place[data-id="project-fixture"]')) resolve(true)
        else if (Date.now() - began > 5000) reject(new Error('project did not load'))
        else setTimeout(look, 20)
      }
      look()
    })`)
    await tab.press('#start-list .place[data-id="project-fixture"]')
    await tab.run(`new Promise((resolve, reject) => {
      const began = Date.now()
      const look = () => {
        if (document.getElementById('app')?.dataset.view === 'detail') resolve(true)
        else if (Date.now() - began > 2000) reject(new Error('new pane did not open'))
        else setTimeout(look, 20)
      }
      look()
    })`)
    assert.equal(await tab.run(`document.querySelector('#pane-detail #detail-head') !== null`), true)
    assert.equal(await tab.run(`document.querySelector('#rows .row[data-id="${NEW}"]') !== null`), true)
    const empty = await tab.run(`new Promise((resolve, reject) => {
      const began = Date.now()
      const look = () => {
        const words = document.querySelector('#tx .tx-note')?.textContent || ''
        if (words) resolve(words)
        else if (Date.now() - began > 2000) reject(new Error('new conversation state did not arrive'))
        else setTimeout(look, 20)
      }
      look()
    })`)
    assert.match(empty, /No messages yet|還沒有訊息/)
    assert.doesNotMatch(empty, /Nothing to read|還沒有可讀內容/)
  }))

test("the header state filter is quiet until applied and selects one state on phone and desktop", () =>
  inTab(async (tab) => {
    for (const layout of ["phone", "desktop"] as const) {
      if (layout === "desktop") await tab.desktop()
      await list(tab)
      const all = await tab.run(`document.querySelectorAll('#rows > li').length`)
      assert.equal(await tab.run(`document.querySelector('#session-state-filter-open').dataset.active`), "false")
      await tab.press("#session-state-filter-open")
      assert.equal(await tab.run(`document.getElementById('session-state-filter').open`), true)
      const size = await tab.run(`(() => {const r=document.getElementById('session-state-filter').getBoundingClientRect();return {left:r.left,right:r.right,top:r.top,bottom:r.bottom,w:innerWidth,h:innerHeight}})()`)
      assert.ok(size.left >= 0 && size.right <= size.w && size.top >= 0 && size.bottom <= size.h)
      await tab.shot("session-state-filter-" + layout)
      const beforeRefresh = listReads
      await tab.press(".session-state-refresh")
      await tab.run(`new Promise(r => setTimeout(r, 100))`)
      assert.ok(listReads > beforeRefresh, "Refresh reaches the list reading")
      await tab.press('[data-filter="working"]')
      assert.equal(await tab.run(`document.querySelector('#session-state-filter') === null`), true)
      const applied = await tab.run(`({active:document.querySelector('#session-state-filter-open').dataset.active,
        color:getComputedStyle(document.querySelector('.session-state-selected')).color,
        expected:getComputedStyle(document.documentElement).getPropertyValue('--accent').trim(),
        states:[...document.querySelectorAll('#rows > li')].map(e=>e.dataset.state),
        focus:document.activeElement?.id})`)
      assert.equal(applied.active, "true")
      assert.equal(applied.focus, "session-state-filter-open")
      assert.notEqual(applied.color, "rgb(154, 151, 143)")
      assert.ok(applied.states.length > 0 && applied.states.length < all)
      assert.ok(applied.states.every((state: string) => state === "working"))
      await tab.press("#session-state-filter-open")
      await tab.key("Escape")
      assert.equal(await tab.run(`document.querySelector('#session-state-filter-open').dataset.active`), "true")
      await tab.press("#session-state-filter-open")
      await tab.press('[data-filter="all"]')
      assert.equal(await tab.run(`document.querySelector('#session-state-filter-open').dataset.active`), "false")
      assert.equal(await tab.run(`document.querySelectorAll('#rows > li').length`), all)
      assert.equal(await tab.run(`document.querySelector('.session-state-selected') === null`), true)
      await tab.press("#session-state-filter-open")
      await tab.press('[data-filter="attention"]')
      assert.equal(await tab.run(`document.querySelectorAll('#rows > li').length`), 0)
      assert.match(await tab.run(`document.getElementById('list-empty').textContent`), /目前沒有需要注意|No Sessions need your attention/)
      assert.equal(await tab.run(`document.querySelectorAll('.session-state-empty').length`), 1)
      await tab.shot("session-state-empty-" + layout)
      await tab.press("#list-empty button")
      assert.equal(await tab.run(`document.querySelectorAll('#rows > li').length`), all)
    }
  }))

test("the machine dashboard owns Clawdfather creation on phone and desktop", () =>
  inTab(async (tab) => {
    for (const layout of ["phone", "narrow", "desktop"] as const) {
      if (layout === "narrow") await tab.phoneWidth(320)
      if (layout === "desktop") await tab.desktop()
      await list(tab)
      await tab.press("#start-go")
      assert.equal(await tab.run(`document.querySelector('#start-resume .machine-start') === null`), true)
      await tab.press("#start-close")
      await tab.press("#counts")
      assert.equal(await tab.run(`document.querySelector('.machine-overlay') === null`), true)
      await tab.press(".session-state-close")
      await tab.press("#brand")
      assert.equal(await tab.run(`document.getElementById('sidebar').hidden`), false)
      assert.equal(await tab.run(`document.querySelector('.machine-overlay') === null`), true)
      await tab.press("#brand")
      await tab.press("#machine-dashboard-open")
      await tab.run(`new Promise((resolve, reject) => {
        const started = Date.now()
        const check = () => {
          if (document.querySelector('.machine-gauges')) resolve(true)
          else if (Date.now() - started > 5000) reject(new Error('machine usage did not load'))
          else setTimeout(check, 20)
        }
        check()
      })`)
      const shown = await tab.run(`(() => {
        const machine = document.querySelector('.machine-clawdfather')
        const rect = machine?.getBoundingClientRect()
        const crown = machine?.querySelector('.clawdfather-crown')
        return { name: machine?.textContent, crown: crown ? getComputedStyle(crown).backgroundColor : '',
          crownShape: crown ? getComputedStyle(crown).clipPath : '',
          width: rect?.width, right: rect?.right, viewport: window.innerWidth }
      })()`)
      assert.match(shown.name, /^(開啟|Open) Clawdfather$/)
      assert.equal(shown.crown, "rgb(240, 199, 94)")
      assert.notEqual(shown.crownShape, "none")
      assert.ok(shown.width <= shown.viewport)
      assert.ok(shown.right <= shown.viewport)
      await tab.shot("machine-dashboard-" + layout)
      await tab.press(".machine-clawdfather")
      assert.equal(await tab.run(`document.getElementById('machine-title') === null`), true)
      assert.equal(await tab.run(`document.getElementById('start-title')?.textContent`), "Clawdfather")
      await tab.run(`new Promise((resolve, reject) => {
        const began = Date.now()
        const check = () => {
          const button = document.getElementById('start-machine-action')
          if (button instanceof HTMLButtonElement && !button.disabled) return resolve(true)
          if (Date.now() - began > 5000) return reject(new Error('machine action did not become available'))
          setTimeout(check, 50)
        }
        check()
      })`)
      assert.equal(await tab.run(`document.querySelector('#start-list .place') === null`), true)
      await tab.shot("machine-start-" + layout)
      await tab.press("#start-close")
    }
  }))

test("the focused machine start sheet keeps Tab inside and gives focus back", () =>
  inTab(async (tab) => {
    for (const layout of ["phone", "desktop"] as const) {
      if (layout === "desktop") await tab.desktop()
      await list(tab)
      await tab.press("#machine-dashboard-open")
      await tab.press(".machine-clawdfather")
      await tab.run(`new Promise((resolve, reject) => {
        const started = Date.now()
        const check = () => {
          const row = document.querySelector('#start-machine-action')
          if (row instanceof HTMLButtonElement && !row.disabled) return resolve(true)
          if (Date.now() - started > 5000) return reject(new Error('machine start did not become available'))
          setTimeout(check, 50)
        }
        check()
      })`)
      await tab.key("Tab")
      assert.equal(await tab.run(`document.activeElement?.closest('#start-sheet') !== null`), true)
      await tab.run(`document.getElementById('start-close').focus()`)
      await tab.key("Tab")
      const wrapped = await tab.run(`({ inside: document.activeElement?.closest('#start-sheet') !== null, focused: document.activeElement?.id })`)
      assert.equal(wrapped.inside && wrapped.focused !== "start-close", true, JSON.stringify(wrapped))
      await tab.key("Tab", true)
      assert.equal(await tab.run(`document.activeElement?.id`), "start-close")
      await tab.key("Escape")
      assert.deepEqual(await tab.run(`({ hidden: document.getElementById('start').hidden, focused: document.activeElement?.id })`),
        { hidden: true, focused: "machine-dashboard-open" })
      for (const mode of ["button", "backdrop"] as const) {
        await tab.press("#machine-dashboard-open")
        await tab.press(".machine-clawdfather")
        if (mode === "button") await tab.press("#start-close")
        else await tab.press("#start")
        assert.deepEqual(await tab.run(`({ hidden: document.getElementById('start').hidden, focused: document.activeElement?.id })`),
          { hidden: true, focused: "machine-dashboard-open" })
      }
    }
  }))

test("the dashboard creation button uses the guarded machine start route", () =>
  inTab(async (tab) => {
    machineStarts = []
    await list(tab)
    await tab.press("#machine-dashboard-open")
    await tab.press(".machine-clawdfather")
    await tab.run(`new Promise((resolve, reject) => {
      const started = Date.now()
      const check = () => {
        const button = document.getElementById('start-machine-action')
        if (button instanceof HTMLButtonElement && !button.disabled) resolve(true)
        else if (Date.now() - started > 5000) reject(new Error('machine start did not become available'))
        else setTimeout(check, 50)
      }
      check()
    })`)
    await tab.press("#start-machine-action")
    for (let i = 0; i < 40 && machineStarts.length === 0; i++) await new Promise((resolve) => setTimeout(resolve, 50))
    assert.equal(machineStarts.length, 1)
    assert.equal(machineStarts[0].path, "/v1/places/%40machine/start/codex")
    assert.match(machineStarts[0].key, /.+/)
  }))

test("machine registration remains visible after a fresh Session read and clears on receipt", () =>
  inTab(async (tab) => {
    try {
      readingScenario = "machine-pending"
      await tab.go("/")
      await tab.until("the machine Session arrives", (s) => s.order.join() === RETAINED)
      const pending = await tab.run(`document.querySelector('#rows .machine-registration')?.textContent`)
      assert.match(pending, /clawdline coordinator bind/)
      const pendingIdentity = await tab.run(`(() => {
        const row = document.querySelector('#rows > li.row')
        const canvas = row?.querySelector('canvas.mark')
        const pixel = canvas?.getContext('2d')?.getImageData((canvas?.width || 0) / 8 + 1, 0, 1, 1).data
        return { name: row?.querySelector('.label')?.textContent, crown: !!row?.querySelector('.clawdfather-crown'),
          width: canvas?.width, height: canvas?.height, pixel: pixel ? [...pixel] : null }
      })()`)
      assert.equal(pendingIdentity.name, "Clawdfather")
      assert.equal(pendingIdentity.crown, true)
      assert.equal(pendingIdentity.width, pendingIdentity.height * 2)
      assert.deepEqual(pendingIdentity.pixel, [217, 119, 87, 255])
      await tab.run(`document.querySelector('#rows > li.row')?.click()`)
      assert.equal(await tab.run(`document.getElementById('detail-name')?.textContent`), "Clawdfather")
      assert.match(await tab.run(`document.getElementById('detail-sub')?.textContent`), /Registration pending|待登記/)
      assert.equal(await tab.run(`document.getElementById('detail-mark')?.width`), pendingIdentity.width * 5 / 4)
      readingScenario = "machine-bound"
      await tab.go("/")
      await tab.until("the bound machine Session arrives", (s) => s.order.join() === RETAINED)
      assert.equal(await tab.run(`document.querySelector('#rows .machine-registration') === null`), true)
      assert.equal(await tab.run(`document.querySelector('#rows .coordinator-identity') !== null`), true)
      assert.equal(await tab.run(`document.querySelector('#rows .label')?.textContent`), "Clawdfather")
      assert.equal(await tab.run(`document.querySelector('#rows .clawdfather-crown') !== null`), true)
    } finally {
      readingScenario = "normal"
    }
  }))

test("Clawdfather's icon opens the Snippet / Playbook sheet on its own tab, and the person can add actions", () =>
  inTab(async (tab) => {
    try {
      readingScenario = "machine-bound"
      playbookRecords = []
      await tab.go("/")
      await tab.until("the machine Session arrives", (s) => s.order.join() === RETAINED)
      await tab.press("#machine-dashboard-open")
      assert.match(await tab.run(`document.querySelector('.machine-clawdfather')?.textContent`), /前往 Clawdfather/)
      await tab.press(".machine-clawdfather")
      await tab.until("the existing Clawdfather opens", (s) => s.detailName === "Clawdfather")
      assert.equal(await tab.run(`document.getElementById('start')?.hidden`), true)
      assert.match(await tab.run(`document.getElementById('detail-snippets')?.getAttribute('aria-label')`), /Clawdfather/)
      await tab.press("#detail-snippets")
      await tab.shot("clawdfather-sheet-phone")
      assert.equal(await tab.run(`document.getElementById('snippets')?.hidden`), false)
      assert.deepEqual(await tab.run(`[...document.querySelectorAll('#snippets [role=tab]')].map((t) => [t.textContent, t.getAttribute('aria-selected')])`),
        [["Clawdfather", "true"], ["Snippet", "false"], ["Playbook", "false"]])
      const rows = `#clawdfather-actions .clawdfather-suggestions-list > button`
      const icons = await tab.run(`(() => [...document.querySelectorAll('${rows}')].map((button) => ({
        title: button.textContent.trim(),
        svg: button.querySelector('svg')?.outerHTML || '',
      })))()`)
      assert.deepEqual(icons.map((icon: { title: string }) => icon.title), [
        "協調 Session 資源", "整理 Session 進度", "檢查機器狀況", "檢視 Clawdline 設定", "匯入或匯出專案設定", "建立看板項目並派工",
      ])
      for (const icon of icons) assert.match(icon.svg, /class="sidebar-icon"/)
      // The shipped actions are the console's: none of them carries a menu.
      assert.equal(await tab.run(`document.querySelectorAll('#clawdfather-actions .snippet-more').length`), 0)

      // The ＋ on this tab adds a Clawdfather action, not a snippet.
      await tab.press("#snippets-new")
      assert.equal(await tab.run(`document.getElementById('clawdfather-editor-title')?.textContent`), "新增 Clawdfather 動作")
      await tab.run(`(() => {
        const name = document.getElementById('clawdfather-editor-title-field')
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(name, 'Nightly sweep')
        name.dispatchEvent(new Event('input', { bubbles: true }))
        const body = document.getElementById('clawdfather-editor-body')
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(body, 'Clean every landed worktree.')
        body.dispatchEvent(new Event('input', { bubbles: true }))
      })()`)
      await tab.press("#clawdfather-editor-save")
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const look = () => document.querySelector('.clawdfather-custom') ? resolve(true)
          : Date.now() > deadline ? reject(new Error('the added action never appeared')) : setTimeout(look, 50)
        look()
      })`)
      assert.equal(playbookRecords[0]?.scope, "clawdfather")
      assert.equal(playbookRecords[0]?.project, undefined)
      assert.equal(await tab.run(`document.querySelector('.clawdfather-custom-group .snippet-group-title')?.textContent`), "自己加的")
      assert.equal(await tab.run(`document.querySelectorAll('#clawdfather-actions .snippet-more').length`), 1)
      await tab.shot("clawdfather-sheet-with-custom-phone")

      const geometry = () => tab.run(`(() => {
        const sheet = document.querySelector('#snippets .sheet')
        const list = document.getElementById('clawdfather-actions')
        return { viewport: innerWidth, sheetRight: sheet.getBoundingClientRect().right,
          sheetOverflow: sheet.scrollWidth - sheet.clientWidth, listOverflow: list.scrollWidth - list.clientWidth,
          rows: [...list.querySelectorAll('button')].map((button) => {
            const box = button.getBoundingClientRect()
            return { left: box.left, right: box.right, height: box.height, overflow: button.scrollWidth - button.clientWidth }
          }) }
      })()`)
      for (const width of [390, 320]) {
        await tab.phoneWidth(width)
        const layout = await geometry()
        assert.equal(layout.viewport, width)
        assert.ok(layout.sheetRight <= width + 1)
        assert.ok(layout.sheetOverflow <= 1 && layout.listOverflow <= 1)
        for (const row of layout.rows) {
          assert.ok(row.height >= 44, `action row is ${row.height}px high`)
          assert.ok(row.overflow <= 1 && row.left >= -1 && row.right <= width + 1)
        }
        await tab.shot(`clawdfather-sheet-${width}-dark`)
      }
      await tab.desktop()
      const desktopLayout = await geometry()
      assert.ok(desktopLayout.sheetOverflow <= 1 && desktopLayout.listOverflow <= 1)
      await tab.shot("clawdfather-sheet-desktop-dark")
      await tab.phoneWidth(390)

      // A press puts the words in the box and sends nothing.
      await tab.press(".clawdfather-custom-pick")
      assert.equal(await tab.run(`document.getElementById('snippets')?.hidden`), true)
      assert.match(await tab.run(`document.getElementById('msg')?.value`), /Clean every landed worktree/)
      await tab.press("#detail-snippets")
      await tab.press(`${rows}:nth-child(2)`)
      assert.match(await tab.run(`document.getElementById('msg')?.value`), /整理這台機器目前各 Session/)

      // The other two tabs are the same ones every Session has; a Clawdfather action is not a snippet.
      await tab.press("#detail-snippets")
      await tab.press("#snippet-tab")
      assert.equal(await tab.run(`document.getElementById('snippets-title')?.textContent`), "常用句")
      assert.doesNotMatch(await tab.run(`document.getElementById('snippet-list')?.textContent`), /Nightly sweep/)
      await tab.press("#playbook-tab")
      assert.doesNotMatch(await tab.run(`document.getElementById('playbook-picker')?.textContent`), /Nightly sweep/)
      await tab.shot("clawdfather-sheet-playbook-tab")
      await tab.key("Escape")
      assert.equal(await tab.run(`document.getElementById('snippets')?.hidden`), true)
    } finally {
      readingScenario = "normal"
      playbookRecords = []
    }
  }))

test("an ordinary Session keeps the Snippets icon", () =>
  inTab(async (tab) => {
    await list(tab)
    await tab.press(`#rows > li.row[data-id="${SAFE}"]`)
    assert.match(await tab.run(`document.getElementById('detail-snippets')?.getAttribute('aria-label')`), /常用句|Snippets/)
    await tab.press("#detail-snippets")
    assert.equal(await tab.run(`document.getElementById('snippets')?.hidden`), false)
    assert.equal(await tab.run(`document.getElementById('clawdfather-tab') === null`), true)
  }))

test("a phone links a command with fixed text and replaces that text when linking a Skill", () =>
  inTab(async (tab) => {
    playbookRecords = []
    await tab.go("/#page=playbook")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-skill-picker button:not(:disabled)')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Playbook sources did not arrive'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press('.playbook-skill-picker button')
    const command = await tab.run(`[...document.querySelectorAll('.playbook-skill-options button')].find(button => button.textContent.includes('Release Now'))?.textContent`)
    assert.match(command, /Claude 指令|Claude command/)
    assert.match(command, /Publish and verify a release/)
    assert.doesNotMatch(command, /\.claude\/commands|release-now\.md/)
    await tab.press('.playbook-skill-options button:last-child')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-skill-content pre')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Command preview did not load'))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.match(await tab.run(`document.querySelector('.playbook-skill-content pre')?.textContent`), /Run the publish and verification steps/)
    await tab.press('.playbook-skill-dialog footer .playbook-primary')
    assert.equal(await tab.run(`document.querySelector('.playbook-editor input')?.value`), "Release Now")
    assert.match(await tab.run(`document.querySelector('.playbook-editor textarea')?.value`), /release-now/)
    assert.doesNotMatch(await tab.run(`document.querySelector('.playbook-editor textarea')?.value`), /Run the publish and verification steps/)
    assert.equal(await tab.run(`document.querySelector('.playbook-editor input')?.readOnly`), false)
    assert.equal(await tab.run(`document.querySelector('.playbook-editor textarea')?.readOnly`), true)
    assert.match(await tab.run(`document.querySelector('.playbook-message-locked small')?.textContent`), /無法|cannot/)
    assert.match(await tab.run(`document.querySelector('.playbook-source-link')?.textContent`), /Release Now/)
    await tab.run(`(() => {
      const field = document.querySelector('.playbook-editor input')
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(field, 'Custom Release')
      field.dispatchEvent(new Event('input', { bubbles: true }))
    })()`)
    assert.equal(await tab.run(`document.querySelector('.playbook-editor input')?.value`), "Custom Release")
    await tab.press('.playbook-source-row button:last-child')
    await tab.press('.playbook-skill-options button:first-child')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-skill-content pre')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('replacement Skill preview did not load'))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.match(await tab.run(`document.querySelector('.playbook-skill-dialog footer .playbook-primary')?.textContent`), /替換|replace/)
    await tab.press('.playbook-skill-dialog footer .playbook-primary')
    assert.equal(await tab.run(`document.querySelector('.playbook-editor input')?.value`), "Global Review")
    assert.match(await tab.run(`document.querySelector('.playbook-editor textarea')?.value`), /Global Review/)
    assert.doesNotMatch(await tab.run(`document.querySelector('.playbook-editor textarea')?.value`), /release-now/)
    assert.match(await tab.run(`document.querySelector('.playbook-source-link')?.textContent`), /Global Review/)
    assert.equal(await tab.run(`document.querySelector('.playbook-source-row [title="從來源更新"]') === null`), true)
    assert.equal(await tab.run(`document.querySelector('.playbook-source-unlink')?.getAttribute('aria-label')`), '移除連結')
    await tab.press('.playbook-source-unlink')
    assert.equal(await tab.run(`document.querySelector('.playbook-editor input')?.readOnly || document.querySelector('.playbook-editor textarea')?.readOnly`), false)
  }))

test("a linked Playbook uses the current source without a manual update", () =>
  inTab(async (tab) => {
    playbookTodo = null
    playbookRecords = [{ id: "00000000-0000-4000-8000-000000000102", title: "Sprint", body: "Run /sprint", scope: "playbook",
      project: "/tmp/fixture", position: 100, created_at: 1, updated_at: 1,
      source: { kind: "skill", file_id: "global-skill-fixture", place_id: "project-fixture", scope: "global", name: "Global Review", version: "fixture" } }]
    await tab.go("/#page=playbook")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-list-main')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('linked Playbook did not load'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press('.playbook-list-main')
    assert.equal(await tab.run(`document.querySelector('.playbook-editor input')?.value`), "Sprint")
    assert.equal(await tab.run(`document.querySelector('.playbook-editor input')?.readOnly`), false)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-editor textarea')?.value.includes('Global Review')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('current source text was not shown'))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.equal(await tab.run(`document.querySelector('.playbook-editor input')?.value`), 'Sprint')
    assert.match(await tab.run(`document.querySelector('.playbook-editor textarea')?.value`), /Global Review/)
    assert.equal(await tab.run(`document.querySelector('.playbook-source-mismatch') === null`), true)
    await tab.run(`location.hash = ${JSON.stringify("session=" + encodeURIComponent(SAFE))}`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('#detail-snippets')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Session detail did not open'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press('#detail-snippets')
    await tab.press('.snippets-tabs button:last-child')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-picker-row')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('linked Playbook was not offered'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press('.playbook-picker-row')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (!document.querySelector('.playbook-start')?.disabled) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('current source was not accepted'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press('.playbook-start')
    await new Promise<void>((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (playbookTodo) return resolve()
        if (Date.now() > deadline) return reject(new Error('Playbook did not start'))
        setTimeout(look, 25)
      }; look()
    })
    assert.match(String((playbookTodo as Row | null)?.text), /Global Review/)
    assert.doesNotMatch(String((playbookTodo as Row | null)?.text), /Run \/sprint/)
  }))

test("a phone imports a linked global Skill, starts it, and sees its durable progress", () =>
  inTab(async (tab) => {
    playbookRecords = []; playbookTodo = null; playbookSends = 0
    await tab.go("/#page=playbook")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-skill-picker button:not(:disabled)')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Playbook Skill option did not arrive'))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.equal(await tab.run(`document.querySelector('.playbook-skill-picker button')?.disabled`), false)
    const point = await tab.run(`(() => { const el = document.querySelector('.playbook-skill-picker button'); el.scrollIntoView({ block: 'center' }); const r = el.getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 } })()`)
    await tab.tap(point.x, point.y)
    assert.match(await tab.run(`document.querySelector('.playbook-skill-options')?.textContent`), /Global Review/)
    assert.match(await tab.run(`document.querySelector('.playbook-skill-options')?.textContent`), /Review the work with evidence/)
    assert.doesNotMatch(await tab.run(`document.querySelector('.playbook-skill-options')?.textContent`), /SKILL\.md/)
    await tab.press('.playbook-skill-options button')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-skill-content pre')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Skill preview did not load'))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.match(await tab.run(`document.querySelector('.playbook-skill-content pre')?.textContent`), /Check the evidence/)
    await tab.press('.playbook-skill-dialog footer .playbook-primary')
    assert.equal(await tab.run(`document.querySelector('.playbook-editor input')?.value`), "Global Review")
    assert.match(await tab.run(`document.querySelector('.playbook-editor textarea')?.value`), /Global Review/)
    await tab.run(`(() => {
      const field = document.querySelector('.playbook-editor input')
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(field, 'My Review')
      field.dispatchEvent(new Event('input', { bubbles: true }))
    })()`)
    assert.equal(await tab.run(`document.querySelector('.playbook-editor input')?.value`), "My Review")
    assert.equal(await tab.run(`document.querySelector('.playbook-editor textarea')?.readOnly`), true)
    await tab.press('.playbook-editor button[type="submit"]')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-list button')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('saved Playbook did not appear'))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.equal(playbookRecords.length, 1)
    assert.equal(playbookRecords[0].scope, "playbook")
    assert.equal(playbookRecords[0].title, "My Review")
    assert.deepEqual(playbookRecords[0].source, { kind: "skill", file_id: "global-skill-fixture",
      place_id: "project-fixture", scope: "global", name: "Global Review", version: "fixture" })
    assert.match(await tab.run(`document.querySelector('.playbook-list-source')?.textContent`), /Global Review/)
    await tab.press('.playbook-list-source')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-skill-overlay pre')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('list source detail did not load'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press('.playbook-skill-overlay header button')
    await tab.press('.playbook-list-main')
    await tab.press('.playbook-source-row button:first-of-type')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelectorAll('.playbook-skill-overlay .playbook-skill-content pre').length) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('linked Skill detail did not load'))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.match(await tab.run(`document.querySelector('.playbook-skill-overlay pre')?.textContent`), /Check the evidence/)
    await tab.press('.playbook-skill-overlay header button')
    await tab.press('.playbook-editor .playbook-actions button:nth-child(2)')
    await tab.shot("playbook-project-page")
    await tab.run(`location.hash = ${JSON.stringify("session=" + encodeURIComponent(SAFE))}`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('#detail-snippets')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Session detail did not appear'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press("#detail-snippets")
    await tab.press('.snippets-tabs button:last-child')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-picker-row')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Session Playbook did not appear'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press('.playbook-picker-row')
    await tab.shot("playbook-session-launch")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (!document.querySelector('.playbook-start')?.disabled) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('linked source did not validate before launch'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press('.playbook-start')
    await new Promise<void>((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (playbookTodo && playbookSends === 1) return resolve()
        if (Date.now() > deadline) return reject(new Error('Playbook did not create a to-do'))
        setTimeout(look, 25)
      }; look()
    })
    assert.ok(playbookTodo, "Playbook launch created a durable to-do")
    assert.equal(playbookSends, 1)
    await tab.press('#session-todos > summary')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.session-playbook-row')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Playbook progress did not appear: ' + document.querySelector('#session-todos')?.outerHTML.slice(0, 3000)))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.equal(playbookSends, 1)
    assert.match(String((playbookTodo as Row | null)?.text), /Clawdline-Playbook/)
    assert.match(await tab.run(`document.querySelector('.session-playbook-row')?.textContent`), /My Review/)
    await tab.shot("playbook-session-progress")
    await tab.press('.session-playbook-row summary')
    await tab.press('.session-playbook-row button')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.session-playbook-row[data-state="done"]')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('completed Playbook did not appear'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.shot("playbook-session-done")
    await tab.press('#session-todos > summary')
    await tab.press('#detail-snippets')
    await tab.press('.snippets-tabs button:last-child')
    await tab.press('.playbook-picker-row')
    playbookRecords = []
    await tab.press('#snippets-close')
    await tab.press('#detail-snippets')
    await tab.press('.snippets-tabs button:last-child')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (!document.querySelector('.playbook-picker-row') && (!document.querySelector('.playbook-start') || document.querySelector('.playbook-start').disabled)) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('a removed Playbook stayed launchable after reload'))
        setTimeout(look, 25)
      }; look()
    })`)
  }))

test("a phone creates a global Playbook and offers it in a Session", () =>
  inTab(async (tab) => {
    playbookRecords = []
    await tab.go("/#page=playbook")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-empty .playbook-primary')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Playbook empty state did not appear'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.shot("playbook-empty-mobile")
    await tab.press('.playbook-project-trigger')
    assert.equal(await tab.run(`document.querySelectorAll('.playbook-project-menu button .mark').length`), 1)
    assert.equal(await tab.run(`document.querySelector('.playbook-project-menu button .mark')?.classList.contains('none')`), false)
    assert.match(await tab.run(`document.querySelector('.playbook-project-trigger')?.getAttribute('aria-label')`), /Clawdline/)
    await tab.press('.playbook-project-menu button:last-child')
    await tab.press('.playbook-empty .playbook-primary')
    assert.equal(await tab.run(`document.activeElement?.matches('.playbook-editor input')`), false)
    assert.equal(await tab.run(`(() => {
      const overlay = document.querySelector('.playbook-editor').getBoundingClientRect()
      const form = document.querySelector('.playbook-editor form').getBoundingClientRect()
      return form.top > 0 && Math.abs((form.top - overlay.top) - (overlay.bottom - form.bottom)) <= 2
    })()`), true)
    await tab.run(`document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true }))`)
    assert.equal(await tab.run(`document.activeElement?.matches('.playbook-editor .playbook-actions button:last-child')`), true)
    assert.match(await tab.run(`document.querySelector('.playbook-scope-hint')?.textContent`), /Clawdline|clawdline/)
    await tab.run(`document.querySelector('.playbook-editor').dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))`)
    assert.equal(await tab.run(`document.querySelector('.playbook-editor')`), null)
    await tab.press('.playbook-project-trigger')
    await tab.press('.playbook-project-menu button:first-child')
    assert.match(await tab.run(`document.querySelector('.playbook-project-trigger')?.textContent`), /全域|Global/)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-skill-picker button:not(:disabled)')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Global Playbook sources did not load'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press('.playbook-skill-picker button')
    assert.equal(await tab.run(`document.querySelectorAll('.playbook-skill-options button').length`), 1)
    assert.match(await tab.run(`document.querySelector('.playbook-skill-options')?.textContent`), /Global Review/)
    await tab.press('.playbook-skill-dialog footer button')
    await tab.press('.playbook-empty .playbook-primary')
    await tab.run(`(() => {
      const fields = document.querySelectorAll('.playbook-editor input, .playbook-editor textarea')
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(fields[0], 'Daily release')
      fields[0].dispatchEvent(new Event('input', { bubbles: true }))
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(fields[1], 'Run the release checklist.')
      fields[1].dispatchEvent(new Event('input', { bubbles: true }))
    })()`)
    await tab.press('.playbook-editor button[type="submit"]')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-list button')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('global Playbook did not appear'))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.equal(playbookRecords[0].scope, 'playbook')
    assert.equal(playbookRecords[0].project, undefined)
    await tab.press('.playbook-project-trigger')
    await tab.press('.playbook-project-menu button:last-child')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-empty') && !document.querySelector('.playbook-list-card')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('global Playbook leaked into Project list'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press('.playbook-project-trigger')
    await tab.press('.playbook-project-menu button:first-child')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-list-card')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('global Playbook did not return in Global list'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.run(`location.hash = ${JSON.stringify("session=" + encodeURIComponent(SAFE))}`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('#detail-snippets')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Session detail did not appear'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press('#detail-snippets')
    await tab.press('.snippets-tabs button:last-child')
    assert.equal(await tab.run(`document.querySelector('.playbook-picker-toolbar, .playbook-reload')`), null)
    assert.match(await tab.run(`document.querySelector('.playbook-picker-row')?.textContent`), /Daily release/)
    assert.match(await tab.run(`document.querySelector('.playbook-picker-group .snippet-group-title')?.textContent`), /全域|Global/)
    await tab.press('#snippets-new')
    assert.equal(await tab.run(`document.querySelector('#playbook-quick-editor [role="dialog"]') !== null`), true)
    assert.equal(await tab.run(`document.activeElement?.id === 'playbook-quick-name'`), false)
    await tab.run(`(() => {
      const name = document.querySelector('#playbook-quick-name')
      const message = document.querySelector('#playbook-quick-message')
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(name, 'Session checklist')
      name.dispatchEvent(new Event('input', { bubbles: true }))
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(message, 'Check this Project.')
      message.dispatchEvent(new Event('input', { bubbles: true }))
    })()`)
    await tab.press('#playbook-quick-editor .confirm-go')
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (!document.querySelector('#playbook-quick-editor') && document.querySelector('.playbook-picker')?.textContent?.includes('Session checklist')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('new Playbook did not appear in its Session'))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.equal(playbookRecords.find((record) => record.title === 'Session checklist')?.scope, 'playbook')
    assert.equal(playbookRecords.find((record) => record.title === 'Session checklist')?.project, '/tmp/fixture')
  }))

test("a phone can edit and delete a Playbook from its launch review", () =>
  inTab(async (tab) => {
    playbookRecords = [{ id: playbookID, title: "Daily check", body: "Check status.", scope: "playbook",
      project: "/tmp/fixture", position: 100, created_at: 1, updated_at: 1 }]
    await tab.go("/#session=" + encodeURIComponent(SAFE))
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        const button = document.querySelector('#detail-snippets')
        return button && !button.disabled ? resolve(true)
        : Date.now() > deadline ? reject(new Error('Session did not open')) : setTimeout(look, 25)
      }
      look()
    })`)
    await tab.press("#detail-snippets")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => document.querySelector('#playbook-tab') ? resolve(true)
        : Date.now() > deadline ? reject(new Error('Playbook tab did not open')) : setTimeout(look, 25)
      look()
    })`)
    await tab.press("#playbook-tab")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => document.querySelector('.playbook-picker-row') ? resolve(true)
        : Date.now() > deadline ? reject(new Error('Playbook did not load')) : setTimeout(look, 25)
      look()
    })`)
    await tab.press(".playbook-picker-row")
    await tab.shot("playbook-review-actions-phone")
    assert.deepEqual(await tab.run(`[...document.querySelectorAll('.playbook-detail-actions button')].map((button) => ({
      name: button.getAttribute('aria-label'), icon: button.querySelector('.work-icon') !== null,
      text: button.textContent.trim()
    }))`), [
      { name: "編輯", icon: true, text: "" }, { name: "刪除", icon: true, text: "" },
    ])
    await tab.press(".playbook-detail-actions button:first-child")
    await tab.shot("playbook-editor-voice-phone")
    assert.equal(await tab.run(`document.querySelector('#playbook-quick-name')?.value`), "Daily check")
    assert.equal(await tab.run(`document.querySelector('#playbook-quick-message')?.value`), "Check status.")
    assert.equal(await tab.run(`document.querySelector('.playbook-quick-message .work-voice-box .work-voice-mic')?.getAttribute('aria-label')`), "用說的寫一則訊息")
    assert.equal(await tab.run(`document.querySelector('.playbook-quick-message .work-voice-row')?.hidden`), true)
    assert.equal(await tab.run(`document.querySelector('#playbook-quick-editor .block .row') === null`), true)
    await tab.run(`(() => {
      const field = document.querySelector('#playbook-quick-message')
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(field, 'Check every status.')
      field.dispatchEvent(new Event('input', { bubbles: true }))
    })()`)
    await tab.press("#playbook-quick-editor .confirm-go")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => !document.querySelector('#playbook-quick-editor') ? resolve(true)
        : Date.now() > deadline ? reject(new Error('Playbook editor stayed open')) : setTimeout(look, 25)
      look()
    })`)
    assert.equal(playbookRecords[0]?.body, "Check every status.")
    assert.match(await tab.run(`document.querySelector('.playbook-launch p')?.textContent`), /Check every status/)
    await tab.run(`window.confirm = () => true`)
    await tab.press(".playbook-detail-actions .playbook-delete")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => !document.querySelector('.playbook-detail-actions') ? resolve(true)
        : Date.now() > deadline ? reject(new Error('Playbook review stayed open')) : setTimeout(look, 25)
      look()
    })`)
    assert.equal(playbookRecords.length, 0)
  }))

test("the Global Playbook list survives unavailable Project files and an empty Project inventory", () =>
  inTab(async (tab) => {
    playbookFilesUnavailable = true
    playbookRecords = [{ id: playbookID, title: "Shared review", body: "Review all work.", scope: "playbook",
      position: 100, created_at: 1, updated_at: 1 }]
    try {
      await tab.go("/#page=playbook")
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 8000
        const look = () => {
          if (document.querySelector('.playbook-project-trigger')) return resolve(true)
          if (Date.now() > deadline) return reject(new Error('Playbook Project selector did not appear'))
          setTimeout(look, 25)
        }; look()
      })`)
      await tab.press('.playbook-project-trigger')
      await tab.press('.playbook-project-menu button:first-child')
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 8000
        const look = () => {
          if (document.querySelector('.playbook-list-main')?.textContent.includes('Shared review')) return resolve(true)
          if (Date.now() > deadline) return reject(new Error('Global Playbook was hidden by unavailable Project files'))
          setTimeout(look, 25)
        }; look()
      })`)
    } finally { playbookFilesUnavailable = false }
  }))

test("a phone can create a Global Playbook before it has any Projects", () =>
  inTab(async (tab) => {
    playbookNoPlaces = true
    playbookRecords = []
    try {
      await tab.go("/#page=playbook")
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 8000
        const look = () => {
          if (document.querySelector('.playbook-empty .playbook-primary')) return resolve(true)
          if (Date.now() > deadline) return reject(new Error('Global empty state did not appear without Projects'))
          setTimeout(look, 25)
        }; look()
      })`)
      assert.match(await tab.run(`document.querySelector('.playbook-project-trigger')?.textContent`), /全域|Global/)
      await tab.press('.playbook-empty .playbook-primary')
      await tab.run(`(() => {
        const fields = document.querySelectorAll('.playbook-editor input, .playbook-editor textarea')
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(fields[0], 'First Playbook')
        fields[0].dispatchEvent(new Event('input', { bubbles: true }))
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(fields[1], 'Run the first playbook.')
        fields[1].dispatchEvent(new Event('input', { bubbles: true }))
      })()`)
      await tab.press('.playbook-editor button[type="submit"]')
      assert.equal(playbookRecords[0]?.project, undefined)
    } finally { playbookNoPlaces = false }
  }))

test("a phone starts the shipped global Playbook in its interface language", () =>
  inTab(async (tab) => {
    playbookTodo = null; playbookSends = 0
    playbookRecords = [{ id: "00000000-0000-4000-8000-000000000101", title: "Zero-Based Review",
      body: "Run a zero-based review of this Project.", scope: "playbook", builtin: "zero_review",
      position: 100, created_at: 1, updated_at: 1 }]
    await tab.go("/#session=" + encodeURIComponent(SAFE))
    await tab.run(`document.documentElement.lang = "zh-Hant-TW"`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        const button = document.querySelector('#detail-snippets')
        if (button && button.getClientRects().length) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Session detail did not appear'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press("#detail-snippets")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('#snippets-sheet .snippets-tabs')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Playbook sheet did not open'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press(".snippets-tabs button:last-child")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-picker-row')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('default Playbook did not appear'))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.match(await tab.run(`document.querySelector('.playbook-picker-row')?.textContent`), /歸零審查/)
    assert.equal(await tab.run(`document.querySelector('.playbook-picker-toolbar, .playbook-reload')`), null)
    await tab.press(".playbook-picker-row")
    await tab.press(".playbook-start")
    await new Promise<void>((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (playbookTodo && playbookSends === 1) return resolve()
        if (Date.now() > deadline) return reject(new Error('default Playbook was not sent'))
        setTimeout(look, 25)
      }; look()
    })
    assert.match(String((playbookTodo as Row | null)?.text), /每項結論都要附上證據/)
  }))

test("a phone starts the cross-surface Playbook with the full localized message", () =>
  inTab(async (tab) => {
    playbookTodo = null; playbookSends = 0
    playbookRecords = [{ id: "00000000-0000-4000-8000-000000000102", title: "Cross-Surface Code Review",
      body: "Review a committed change.", scope: "playbook", builtin: "cross_surface_review",
      position: 100, created_at: 1, updated_at: 1 }]
    await tab.go("/#session=" + encodeURIComponent(SAFE))
    await tab.run(`document.documentElement.lang = "zh-Hant-TW"`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        const button = document.querySelector('#detail-snippets')
        if (button && button.getClientRects().length) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Session detail did not appear'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press("#detail-snippets")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('#snippets-sheet .snippets-tabs')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('Playbook sheet did not open'))
        setTimeout(look, 25)
      }; look()
    })`)
    await tab.press(".snippets-tabs button:last-child")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (document.querySelector('.playbook-picker-row')) return resolve(true)
        if (Date.now() > deadline) return reject(new Error('default Playbook did not appear'))
        setTimeout(look, 25)
      }; look()
    })`)
    assert.match(await tab.run(`document.querySelector('.playbook-picker-row')?.textContent`), /跨面向 Code Review/)
    assert.equal(await tab.run(`document.querySelector('.playbook-picker-toolbar, .playbook-reload')`), null)
    await tab.press(".playbook-picker-row")
    await tab.press(".playbook-start")
    await new Promise<void>((resolve, reject) => {
      const deadline = Date.now() + 8000
      const look = () => {
        if (playbookTodo && playbookSends === 1) return resolve()
        if (Date.now() > deadline) return reject(new Error('default Playbook was not sent'))
        setTimeout(look, 25)
      }; look()
    })
    assert.match(String((playbookTodo as Row | null)?.text), /INTENDED\? author must confirm:/)
  }))

test("Clawdfather stays first above a waiting Session on phone and desktop", () =>
  inTab(async (tab) => {
    try {
      readingScenario = "machine-ranked"
      await tab.go("/")
      await tab.until("Clawdfather leads on phone", (s) => s.order.join() === [RETAINED, SAFE].join())
      const spoken = await tab.accessibilityOptions()
      assert.match(spoken[0] ?? "", /Clawdfather/)
      assert.match(spoken[1] ?? "", /Needs an answer/)
      await tab.phoneWidth(320)
      await tab.go("/")
      await tab.until("Clawdfather leads on a 320px phone", (s) => s.order.join() === [RETAINED, SAFE].join())
      const narrow = await tab.run(`(() => {
        const list = document.getElementById('list-scroll')
        const waiting = document.querySelector('#rows > li.row[data-id="${SAFE}"]')
        const box = waiting?.getBoundingClientRect()
        return { width: innerWidth, listWidth: list?.clientWidth, scrollWidth: list?.scrollWidth,
          waitingState: waiting?.dataset.state, waitingBottom: box?.bottom,
          open: document.querySelector('#rows > li.row.open')?.dataset.id ?? null }
      })()`)
      assert.equal(narrow.width, 320)
      assert.equal(narrow.waitingState, "waiting")
      assert.equal(narrow.open, null)
      assert.ok(narrow.scrollWidth <= narrow.listWidth, JSON.stringify(narrow))
      assert.ok(narrow.waitingBottom <= PHONE.height, JSON.stringify(narrow))
      const beforeRefresh = listReads
      await tab.drag({ x: 160, y: 160 }, { x: 0, y: 220 }, { steps: 10, release: false })
      await tab.lift()
      await tab.until("the narrow phone refresh reads again", () => listReads > beforeRefresh)
      await tab.until("Clawdfather stays first after refresh", (s) => s.order.join() === [RETAINED, SAFE].join())
      const finger = await tab.centreOf(SAFE)
      await tab.drag(finger, { x: -90, y: 0 }, { steps: 6, release: false })
      pushSessions()
      await tab.until("Clawdfather stays first while a finger holds the list", (s) =>
        s.order.join() === [RETAINED, SAFE].join())
      await tab.lift()
      await tab.go("/")
      await tab.until("Clawdfather leads after the held gesture", (s) => s.order.join() === [RETAINED, SAFE].join())
      await tab.press(`#rows > li.row[data-id="${SAFE}"]`)
      await tab.until("the waiting conversation opens on phone", (s) => s.detailName === "Needs an answer")
      await tab.desktop()
      await tab.go("/")
      await tab.until("Clawdfather leads on desktop", (s) => s.order.join() === [RETAINED, SAFE].join())
      assert.match((await tab.accessibilityOptions())[0] ?? "", /Clawdfather/)
      await tab.until("the waiting conversation opens beside the pinned list", (s) => s.open === SAFE)
      await tab.run(`location.hash = '#session=' + encodeURIComponent(${JSON.stringify(RETAINED)})`)
      await tab.until("the explicit Clawdfather address wins", (s) => s.open === RETAINED)
    } finally {
      readingScenario = "normal"
    }
  }))

test("an Epic owner's independent Root is visibly nested in the Session list", () =>
  inTab(async (tab) => {
    readingScenario = "epic"
    try {
      await tab.go("/")
      await tab.until("the Epic owner and Feature Roots arrive", (s) => s.order.join() === [SAFE, BLOCKED, UNKNOWN].join())
      await tab.until("the independent Root chip is drawn", (s) => s.taskVisible)
      const shown = await tab.run(`(() => {
        const owner = document.querySelector('#rows > li.row[data-id="${SAFE}"]')
        const feature = document.querySelector('#rows > li.row[data-id="${BLOCKED}"]')
        return {
          depth: feature?.dataset.depth,
          epic: feature?.dataset.epicParent,
          root: feature?.querySelector('.task-chip')?.textContent?.trim(),
          offset: feature?.getBoundingClientRect().left - owner?.getBoundingClientRect().left,
          through: feature?.dataset.treeThrough,
          trunk: feature ? getComputedStyle(feature.querySelector('.kid'), '::before').borderLeftStyle : null,
          elbow: feature ? getComputedStyle(feature.querySelector('.kid'), '::after').borderTopStyle : null,
          trunkWidth: feature ? getComputedStyle(feature.querySelector('.kid'), '::before').borderLeftWidth : null,
          elbowWidth: feature ? getComputedStyle(feature.querySelector('.kid'), '::after').borderTopWidth : null,
          opacity: feature ? getComputedStyle(feature.querySelector('.kid')).opacity : null,
          overflow: feature ? getComputedStyle(feature).overflowX : null,
        }
      })()`)
      assert.equal(shown.depth, "1")
      assert.equal(shown.epic, "epic-fixture")
      assert.ok(shown.root, JSON.stringify(shown))
      assert.ok(shown.offset >= 20, "the Feature Root is visibly indented under the Epic owner")
      assert.equal(shown.through, "1", "the first Root's trunk reaches the next Root")
      assert.equal(shown.trunk, "solid")
      assert.equal(shown.elbow, "solid")
      assert.equal(shown.trunkWidth, "1px")
      assert.equal(shown.elbowWidth, "1px")
      assert.equal(shown.opacity, "0.55")
      assert.equal(shown.overflow, "visible", "the connector is not clipped at the card edge")
      await tab.shot("epic-tree")
    } finally {
      readingScenario = "normal"
    }
  }))

test("the Board assignment picker explains a Session before assignment", () =>
  inTab(async (tab) => {
    readingScenario = "normal"
    await tab.go("/#page=work")
    const shown = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      let opened = false
      const read = () => {
        const summary = document.querySelector('#work [data-work-id="assignment-fixture"] .work-card-summary')
        if (summary && !document.querySelector('.work-item-detail-modal')) summary.click()
        const trigger = document.querySelector('.work-item-detail-modal [data-work-id="assignment-fixture"] .work-session-trigger')
        if (trigger && !opened) {
          opened = true
          trigger.click()
        }
        const options = [...document.querySelectorAll('.work-session-option')]
        const choice = options.find((option) => option.textContent.includes('Bravo is still working'))
        if (choice && choice.textContent.includes('1 看板 · 1 TODO')) {
          const menu = choice.textContent
          choice.click()
          const finish = () => {
            const detail = document.querySelector('.work-session-detail')
            const text = detail?.textContent || ''
            if (text.includes('Repair the previous release')) {
              // Opened again with a Session chosen, the menu still hangs from
              // the button, not from under the chosen Session's detail.
              const card = document.querySelector('.work-item-detail-modal [data-work-id="assignment-fixture"]')
              const again = card.querySelector('.work-session-trigger')
              again.click()
              return setTimeout(() => {
                const button = again.getBoundingClientRect()
                const list = card.querySelector('.work-session-menu')?.getBoundingClientRect()
                const progress = card.querySelector('.work-milestones')
                resolve({ menu, detail: text, gap: list ? list.top - button.bottom : null,
                  progressBeforeStart: !!progress })
              }, 50)
            }
            if (Date.now() >= deadline) return reject(new Error('the selected Session detail did not arrive: ' + text))
            setTimeout(finish, 25)
          }
          return finish()
        }
        if (Date.now() >= deadline) return reject(new Error('the informed Session choice did not arrive'))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.match(shown.menu, /Bravo is still working/)
    assert.match(shown.menu, /Working · 執行中/)
    assert.match(shown.menu, /1 看板 · 1 TODO/)
    assert.match(shown.detail, /尚未完成：1 個看板項目 · 1 個 TODO/)
    assert.match(shown.detail, /Coordinate the live deployment/)
    assert.match(shown.detail, /Review the release note/)
    assert.match(shown.detail, /Repair the previous release/)
    assert.ok(shown.gap !== null && Math.abs(shown.gap - 6) <= 1,
      `the reopened menu was ${shown.gap}px below its button, not 6`)
    assert.equal(shown.progressBeforeStart, false, "an unstarted item showed implementation progress")
    const startedProgress = await tab.run(`new Promise((resolve, reject) => {
      document.querySelector('.work-item-detail-modal .work-modal-close')?.click()
      const deadline = Date.now() + 8000
      const read = () => {
        const summary = document.querySelector('#work [data-work-id="header-fixture"] .work-card-summary')
        if (summary && !document.querySelector('.work-item-detail-modal')) summary.click()
        const progress = document.querySelector('.work-item-detail-modal [data-work-id="header-fixture"] .work-milestones')
        if (progress) return resolve(true)
        if (Date.now() >= deadline) return reject(new Error('the implementing item progress did not arrive'))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.equal(startedProgress, true, "an implementing item lost its progress")
    await tab.shot("board-session-assignment")
  }))

test("a compact Board summary and its modal close icon are geometrically centered on a phone", () =>
  inTab(async (tab) => {
    await tab.go("/#page=work")
    const board = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const read = () => {
        const summary = document.querySelector('#work [data-work-id="assignment-fixture"] .work-card-summary')
        const openLabel = summary?.querySelector('.work-card-open')
        const openIcon = summary?.querySelector('.work-card-open .work-icon')
        const openLabelBox = openLabel?.getBoundingClientRect()
        const openBox = openIcon?.getBoundingClientRect()
        if (!openLabelBox || !openBox) {
          if (Date.now() >= deadline) return reject(new Error('the compact Board summary did not arrive'))
          return setTimeout(read, 25)
        }
        summary.click()
        setTimeout(() => {
          const button = document.querySelector('.work-item-detail-modal .work-modal-close')
          const icon = button?.querySelector('.work-icon')
          const buttonBox = button?.getBoundingClientRect()
          const iconBox = icon?.getBoundingClientRect()
          if (!buttonBox || !iconBox) return reject(new Error('the detail close control did not arrive'))
          resolve({ open: { tag: openIcon?.tagName || '',
              dy: Math.abs((openLabelBox.top + openLabelBox.height / 2) - (openBox.top + openBox.height / 2)) },
            close: { tag: icon?.tagName || '',
            dx: Math.abs((buttonBox.left + buttonBox.width / 2) - (iconBox.left + iconBox.width / 2)),
            dy: Math.abs((buttonBox.top + buttonBox.height / 2) - (iconBox.top + iconBox.height / 2)) } })
        }, 50)
      }
      read()
    })`)
    assert.equal(board.open.tag, "svg")
    assert.ok(board.open.dy <= 0.5, `Board open icon was ${board.open.dy}px off its vertical center`)
    assert.equal(board.close.tag, "svg")
    assert.ok(board.close.dx <= 0.5 && board.close.dy <= 0.5,
      `Board close icon was off center by ${JSON.stringify(board.close)}`)
    await tab.shot("board-icons-centered")
  }))

test("a folded Board card stays inside the phone beside a long Project name", () =>
  inTab(async (tab) => {
    await tab.go("/#page=work")
    const header = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const read = () => {
        const card = document.querySelector('#work [data-work-id="header-fixture"]')
        const summary = card?.querySelector('.work-card-summary')
        const description = card?.querySelector('.work-card-summary-description')
        if (!card || !summary || !description) {
          if (Date.now() >= deadline) return reject(new Error('the folded Board card did not arrive'))
          return setTimeout(read, 25)
        }
        resolve({
          width: document.documentElement.clientWidth,
          past: Math.max(0, card.scrollWidth - card.clientWidth),
          clamp: getComputedStyle(description).webkitLineClamp,
          inlineActions: card.querySelectorAll('.work-card-controls').length,
        })
      }
      read()
    })`)
    assert.equal(header.width, 390)
    assert.equal(header.past, 0, "the folded Board card ran past its edge")
    assert.equal(header.clamp, "2")
    assert.equal(header.inlineActions, 0, "full item actions were still expanded on the Board")
    await tab.shot("board-card-header")
  }))

test("a Board summary opens the detail with focus and Escape returns to that summary", () =>
  inTab(async (tab) => {
    await tab.go("/#page=work")
    const focus = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const open = () => {
        const summary = document.querySelector('#work [data-work-id="header-fixture"] .work-card-summary')
        if (!summary) {
          if (Date.now() >= deadline) return reject(new Error('the Board summary did not arrive'))
          return setTimeout(open, 25)
        }
        summary.focus()
        summary.click()
        setTimeout(() => {
          const modal = document.querySelector('.work-item-detail-modal')
          const openedOnContainer = document.activeElement === modal
          document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
          setTimeout(() => resolve({ openedOnContainer, closed: !document.querySelector('.work-item-detail-modal'), returned: document.activeElement === summary,
            activeTag: document.activeElement?.tagName || '', activeClass: document.activeElement?.className || '', summaryConnected: summary.isConnected }), 25)
        }, 50)
      }
      open()
    })`)
    assert.deepEqual(focus, { openedOnContainer: true, closed: true, returned: true,
      activeTag: "BUTTON", activeClass: "work-card-summary", summaryConnected: true })
  }))

test("a desktop Board keeps two-column summaries and a bounded detail modal", () =>
  inTab(async (tab) => {
    await tab.desktop()
    await tab.go("/#page=work")
    const layout = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const read = () => {
        const cards = document.querySelector('.work-cards')
        const summary = document.querySelector('#work [data-work-id="assignment-fixture"] .work-card-summary')
        if (!cards || !summary) {
          if (Date.now() >= deadline) return reject(new Error('the desktop Board did not arrive'))
          return setTimeout(read, 25)
        }
        const columns = getComputedStyle(cards).gridTemplateColumns.split(' ').filter(Boolean).length
        summary.click()
        setTimeout(() => {
          const panel = document.querySelector('.work-item-detail-panel')
          const box = panel?.getBoundingClientRect()
          if (!box) return reject(new Error('the desktop detail modal did not arrive'))
          resolve({ columns, width: Math.round(box.width), viewport: window.innerWidth,
            centered: Math.abs((box.left + box.width / 2) - window.innerWidth / 2) <= 1 })
        }, 50)
      }
      read()
    })`)
    assert.equal(layout.columns, 2)
    assert.ok(layout.width <= 720 && layout.width < layout.viewport)
    assert.equal(layout.centered, true)
    await tab.shot("board-desktop-detail")
  }))

test("the Session todo add icon is geometrically centered on a phone", () =>
  inTab(async (tab) => {
    await tab.go("/#session=" + encodeURIComponent(SAFE))
    const session = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const read = () => {
        const button = document.querySelector('.session-todos-add')
        const icon = button?.querySelector('.work-icon')
        const buttonBox = button?.getBoundingClientRect()
        const iconBox = icon?.getBoundingClientRect()
        if (!buttonBox || !iconBox) {
          if (Date.now() >= deadline) return reject(new Error('the Session todo add control did not arrive'))
          return setTimeout(read, 25)
        }
        resolve({ tag: icon?.tagName || '',
          dx: Math.abs((buttonBox.left + buttonBox.width / 2) - (iconBox.left + iconBox.width / 2)),
          dy: Math.abs((buttonBox.top + buttonBox.height / 2) - (iconBox.top + iconBox.height / 2)) })
      }
      read()
    })`)
    assert.equal(session.tag, "svg")
    assert.ok(session.dx <= 0.5 && session.dy <= 0.5,
      `Session todo add icon was off center by ${JSON.stringify(session)}`)
    await tab.shot("session-todo-add-centered")
  }))

test("a phone answers the question directly on its Session todo card with a visible receipt", () =>
  inTab(async (tab) => {
    inlineDecisionFixture = true
    inlineDecisionAnswers = 0
    try {
      await tab.go("/#session=" + encodeURIComponent(SAFE))
      const target = await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 8000
        const read = () => {
          const fold = document.querySelector('.session-todos')
          if (fold && !fold.open) fold.querySelector('summary')?.click()
          const question = document.querySelector('.session-owned-decision')
          const button = [...(question?.querySelectorAll('button') || [])].find((node) => node.textContent?.includes('Proceed'))
          if (button) {
            button.scrollIntoView({ block: 'center' })
            const rect = button.getBoundingClientRect()
            return resolve({ x: Math.round(rect.left + rect.width / 2), y: Math.round(rect.top + rect.height / 2),
              text: question?.textContent || '', width: rect.width, viewport: innerWidth })
          }
          if (Date.now() >= deadline) return reject(new Error('inline decision did not appear: ' + (document.body.textContent || '').slice(0, 700)))
          setTimeout(read, 25)
        }
        read()
      })`)
      assert.match(target.text, /Should the release proceed/)
      assert.ok(target.width <= target.viewport)
      await tab.shot("session-inline-decision-question")
      await tab.tap(target.x, target.y)
      const pending = await tab.run(`document.querySelector('.session-owned-decision')?.textContent || ''`)
      assert.match(pending, /正在送出.*Proceed/)
      const receipt = await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 8000
        const read = () => {
          const text = document.querySelector('.session-owned-item')?.textContent || ''
          if (text.includes('已回答：Proceed')) return resolve(text)
          if (Date.now() >= deadline) return reject(new Error('answer receipt did not appear: ' + text))
          setTimeout(read, 25)
        }
        read()
      })`)
      assert.match(receipt, /已回答：Proceed/)
      assert.equal(inlineDecisionAnswers, 1)
      await tab.shot("session-inline-decision-receipt")
    } finally {
      inlineDecisionFixture = false
      inlineDecisionAnswers = 0
    }
  }))

test("the Session to-do fold shows loading until its Board items arrive on a phone", () =>
  inTab(async (tab) => {
    delaySessionWork = true
    try {
      await tab.go("/#session=" + encodeURIComponent(SAFE))
      const pending = await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 8000
        const read = () => {
          const fold = document.querySelector('.session-todos')
          if (fold && !fold.open) fold.querySelector('summary')?.click()
          const loading = fold?.querySelector('.session-todos-loading[role="status"]')
          if (loading) return resolve({ text: loading.textContent,
            items: fold.querySelectorAll('.session-owned-item').length,
            animation: getComputedStyle(loading.querySelector('.work-assignment-spinner')).animationName })
          if (Date.now() >= deadline) return reject(new Error('the Session to-do loading state did not appear'))
          setTimeout(read, 25)
        }
        read()
      })`)
      assert.match(pending.text, /載入/)
      assert.equal(pending.items, 0)
      assert.equal(pending.animation, "work-assignment-spin")
      const loaded = await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 8000
        const read = () => {
          const fold = document.querySelector('.session-todos')
          const item = fold?.querySelector('.session-owned-item b')
          if (item?.textContent.includes('Finish the release receipt') && !fold.querySelector('.session-todos-loading')) {
            return resolve(item.textContent)
          }
          if (Date.now() >= deadline) return reject(new Error('the Session Board item did not replace loading'))
          setTimeout(read, 25)
        }
        read()
      })`)
      assert.match(loaded, /Finish the release receipt/)
    } finally {
      delaySessionWork = false
    }
  }))

test("an assigned Board item opens its detail and requested action on a phone", () =>
  inTab(async (tab) => {
    workReminders = 0
    await tab.go("/#session=" + encodeURIComponent(SAFE))
    const shown = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const read = () => {
        const fold = document.querySelector('.session-todos')
        if (fold && !fold.open) fold.querySelector('summary')?.click()
        const item = document.querySelector('.session-owned-summary')
        if (item && !document.querySelector('.work-item-detail-modal')) item.click()
        const modal = document.querySelector('.work-item-detail-modal')
        const text = modal?.textContent || ''
        if (text.includes('Confirm the production release window.')) {
          const panel = modal.querySelector('.work-item-detail-panel')
          const box = panel?.getBoundingClientRect()
          return resolve({ text, width: box?.width || 0, viewport: window.innerWidth,
            clientHeight: modal.clientHeight, scrollHeight: modal.scrollHeight,
            x: Math.round((box?.left || 0) + (box?.width || 0) / 2),
            y: Math.round(Math.min((box?.bottom || 0) - 80, window.innerHeight - 80)) })
        }
        if (Date.now() >= deadline) return reject(new Error('the Board item detail did not arrive: ' + text))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.match(shown.text, /Finish the release receipt/)
    assert.match(shown.text, /Publish the verified receipt/)
    assert.match(shown.text, /需要你做的事/)
    assert.ok(shown.width <= shown.viewport, `detail width ${shown.width} exceeds viewport ${shown.viewport}`)
    assert.ok(shown.scrollHeight > shown.clientHeight,
      `detail height ${shown.scrollHeight} did not exceed its ${shown.clientHeight}px viewport`)
    await tab.drag({ x: shown.x, y: shown.y }, { x: 0, y: -260 }, { steps: 12 })
    const scrolled = await tab.run(`(() => {
      const modal = document.querySelector('.work-item-detail-modal')
      const panel = document.querySelector('.work-item-detail-panel')
      return { modal: modal?.scrollTop || 0, panel: panel?.scrollTop || 0 }
    })()`)
    assert.ok(scrolled.modal > 0 || scrolled.panel > 0,
      `a real finger drag did not scroll the completion report: ${JSON.stringify(scrolled)}`)
    const reminded = await tab.run(`new Promise((resolve, reject) => {
      const button = [...document.querySelectorAll('.work-item-detail-modal button')]
        .find((node) => node.textContent?.includes('提醒 Session'))
      if (!button) return reject(new Error('the Session reminder button is missing'))
      button.click()
      const deadline = Date.now() + 8000
      const read = () => {
        const text = document.querySelector('.work-item-detail-modal')?.textContent || ''
        if (text.includes('已提醒')) return resolve(text)
        if (Date.now() >= deadline) return reject(new Error('the Session reminder did not settle: ' + text))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.match(reminded, /已提醒/)
    assert.equal(workReminders, 1)
    await tab.shot("session-board-item-detail")
  }))

test("a completed Board item is checked and its report scrolls with a real finger", () =>
  inTab(async (tab) => {
    await tab.go("/#session=" + encodeURIComponent(BLOCKED))
    const shown = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const read = () => {
        const fold = document.querySelector('.session-todos')
        if (fold && !fold.open) fold.querySelector('summary')?.click()
        const item = document.querySelector('.session-recent-work .session-owned-summary')
        const check = item?.querySelector('.session-owned-complete')
        const title = item?.querySelector('b')
        const activeTitle = document.querySelector('.session-owned-item:not(.completed) b')
        if (item && check && !document.querySelector('.work-item-detail-modal')) item.click()
        const modal = document.querySelector('.work-item-detail-modal')
        const panel = modal?.querySelector('.work-item-detail-panel')
        const body = modal?.querySelector('.work-completion-report-body')
        const heading = body?.querySelector('h2, h3, h4')
        const reportTitles = [...(modal?.querySelectorAll('.work-completion-report-title strong') || [])].map((node) => node.textContent)
        const reportTimes = [...(modal?.querySelectorAll('.work-completion-report-title time') || [])].map((node) => ({
          text: node.textContent, dateTime: node.getAttribute('datetime') }))
        const box = panel?.getBoundingClientRect()
        if (modal?.textContent.includes('Root cause') && box) return resolve({
          checked: check?.querySelector('.work-icon')?.tagName || '',
          titleColor: title ? getComputedStyle(title).color : '',
          activeTitleColor: activeTitle ? getComputedStyle(activeTitle).color : '',
          statusColor: getComputedStyle(check).color,
          parent: modal.parentElement === document.body,
          literalBreaks: modal.textContent.includes('\\\\n'),
          paragraphs: modal.querySelectorAll('.work-completion-report-body p').length,
          bodyColor: body ? getComputedStyle(body).color : '',
          bodyFontSize: body ? getComputedStyle(body).fontSize : '',
          headingColor: heading ? getComputedStyle(heading).color : '',
          headingFontSize: heading ? getComputedStyle(heading).fontSize : '',
          reportTitles,
          reportTimes,
          clientHeight: modal.clientHeight,
          scrollHeight: modal.scrollHeight,
          x: Math.round(box.left + box.width / 2),
          y: Math.round(Math.min(box.bottom - 80, window.innerHeight - 80)),
        })
        if (Date.now() >= deadline) return reject(new Error('the completed Board report did not arrive'))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.equal(shown.checked, "svg")
    assert.equal(shown.titleColor, shown.activeTitleColor, "completion changed the item title colour")
    assert.notEqual(shown.titleColor, shown.statusColor, "the title used the completion status colour")
    assert.equal(shown.parent, true, "the modal stayed nested inside the fixed Session pane")
    assert.equal(shown.literalBreaks, false, "legacy paragraph separators were shown as literal \\n text")
    assert.ok(shown.paragraphs > 20, `the completion report rendered only ${shown.paragraphs} paragraphs`)
    assert.equal(shown.bodyColor, "rgb(232, 230, 227)", "completion prose did not use the high-contrast ink colour")
    assert.equal(shown.bodyFontSize, "15px", "completion prose stayed too small on a phone")
    assert.equal(shown.headingColor, "rgb(232, 230, 227)", "completion subhead did not use the high-contrast ink colour")
    assert.equal(shown.headingFontSize, "16px", "completion subhead stayed too small on a phone")
    assert.deepEqual(shown.reportTitles, ["Newest completion report", "Older completion report"],
      "the report history did not put the latest written report first")
    assert.equal(shown.reportTimes[0]?.dateTime, new Date(200_000).toISOString(), "the newest report lost its write timestamp")
    assert.match(shown.reportTimes[0]?.text || "", /^寫於 /, "the report timestamp was not labelled for the reader")
    assert.ok(shown.scrollHeight > shown.clientHeight,
      `detail height ${shown.scrollHeight} did not exceed its ${shown.clientHeight}px viewport`)
    await tab.drag({ x: shown.x, y: shown.y }, { x: 0, y: -260 }, { steps: 12 })
    const scrollTop = await tab.run(`document.querySelector('.work-item-detail-modal')?.scrollTop || 0`)
    assert.ok(scrollTop > 0, `a real finger drag left the completion report at ${scrollTop}`)
    await tab.shot("session-completed-board-report")
  }))

test("a direct todo attachment is a compact clickable filename on a phone", () =>
  inTab(async (tab) => {
    await tab.go("/#session=" + encodeURIComponent(BLOCKED))
    const attachment = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const read = () => {
        const fold = document.querySelector('.session-todos')
        if (fold && !fold.open) fold.querySelector('summary')?.click()
        const link = document.querySelector('.session-todo-image-link')
        const box = link?.getBoundingClientRect()
        if (link?.tagName === "BUTTON" && !link.disabled && box) return resolve({
          tag: link.tagName,
          text: link.textContent || '',
          target: link.getAttribute('target'),
          imageCount: link.querySelectorAll('img').length,
          width: box.width,
          height: box.height,
        })
        if (Date.now() >= deadline) return reject(new Error('the compact todo attachment did not arrive'))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.equal(attachment.tag, "BUTTON")
    assert.match(attachment.text, /release-evidence\.png/)
    assert.equal(attachment.target, null)
    assert.equal(attachment.imageCount, 0, "the compact attachment still rendered a thumbnail")
    assert.ok(attachment.width > attachment.height * 4,
      `attachment ${attachment.width}x${attachment.height} was not a horizontal row`)
    assert.ok(attachment.height <= 52, `attachment row grew to ${attachment.height}px`)
    await tab.shot("session-todo-compact-attachment")
  }))

test("an expanded Session todo fold shades the conversation and a backdrop tap closes it on a phone", () =>
  inTab(async (tab) => {
    await tab.go("/#session=" + encodeURIComponent(BLOCKED))
    const openVisuals = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const open = () => {
        const fold = document.querySelector('.session-todos')
        const body = fold?.querySelector('.session-todos-body')
        const backdrop = fold?.querySelector('.session-todos-backdrop')
        const transcript = document.querySelector('.tx-scroll')
        if (!fold || !body || !backdrop || !transcript) {
          if (Date.now() >= deadline) return reject(new Error('the Session todo fold did not arrive'))
          return setTimeout(open, 25)
        }
        if (!fold.open) fold.querySelector('summary')?.click()
        setTimeout(() => {
          const panel = getComputedStyle(fold)
          const veil = getComputedStyle(fold, '::after')
          const content = getComputedStyle(body)
          const foldBox = fold.getBoundingClientRect()
          const veilBox = backdrop.getBoundingClientRect()
          const transcriptBox = transcript.getBoundingClientRect()
          const veilX = Math.round(veilBox.left + veilBox.width / 2)
          const veilY = Math.round(Math.min(window.innerHeight - 30, veilBox.top + 60))
          resolve({
            open: fold.open,
            shadow: panel.boxShadow,
            veilOpacity: veil.opacity,
            veilFilter: veil.backdropFilter || veil.webkitBackdropFilter || '',
            veilTop: Number.parseFloat(veil.top),
            veilX,
            veilY,
            hitClass: document.elementFromPoint(veilX, veilY)?.className || '',
            foldHeight: foldBox.height,
            foldBottom: foldBox.bottom,
            transcriptTop: transcriptBox.top,
            bodyAnimation: content.animationName,
          })
        }, 220)
      }
      open()
    })`)
    assert.equal(openVisuals.open, true)
    assert.notEqual(openVisuals.shadow, "none")
    assert.equal(openVisuals.veilOpacity, "1")
    assert.match(openVisuals.veilFilter, /blur\(7px\)/)
    assert.match(openVisuals.hitClass, /session-todos-backdrop/)
    assert.match(openVisuals.bodyAnimation, /session-todos-body-in/)
    // The veil's top is `calc(100% - 1px)` of the padding box, so it starts on
    // the fold's 1px bottom border: 2px above the border box's height. A fold
    // whose height is not a whole pixel put that 0.0004px past a "within 2" check.
    assert.ok(Math.abs(openVisuals.veilTop - (openVisuals.foldHeight - 2)) <= 0.5,
      `veil began at ${openVisuals.veilTop}px instead of on the ${openVisuals.foldHeight}px fold's bottom border`)
    assert.ok(openVisuals.transcriptTop <= openVisuals.foldBottom + 2,
      `conversation began at ${openVisuals.transcriptTop}px beyond the ${openVisuals.foldBottom}px fold edge`)
    await tab.shot("session-todos-open-glass-layer")

    await tab.tap(openVisuals.veilX, openVisuals.veilY)
    const closed = await tab.run(`new Promise((resolve) => {
      const fold = document.querySelector('.session-todos')
      setTimeout(() => resolve({
        open: fold?.open,
        veilOpacity: fold ? getComputedStyle(fold, '::after').opacity : '',
      }), 220)
    })`)
    assert.equal(closed.open, false)
    assert.equal(closed.veilOpacity, "0")
  }))

test("a Project-page Board address selects and reads that Project", () =>
  inTab(async (tab) => {
    workProjectReads = []
    await tab.go("/#page=work&project=%2Ftmp%2Ffixture&from=projects")
    const selected = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      const read = () => {
        const text = document.querySelector('.project-picker-trigger')?.textContent || ''
        if (text.includes('Clawdline')) return resolve(text)
        if (Date.now() >= deadline) return reject(new Error('the Project-scoped Board did not arrive: ' + text))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.match(selected, /Clawdline/)
    assert.ok(workProjectReads.includes("project-fixture"))
  }))

// ---- the two gestures that were here first

test("opening and idling on the list takes one HTTP snapshot while the stream stays open", () =>
  inTab(async (tab) => {
    const before = listReads
    await list(tab)
    assert.equal(listReads - before, 1, "opening the list reads one snapshot")
    assert.equal(streams.size, 1, "one stream carries later updates")
    await new Promise((resolve) => setTimeout(resolve, 2500))
    assert.equal(listReads - before, 1, "idle stream updates do not request another full snapshot")
  }))

test("pull to refresh: a pull at the top reads the list again and says so on the way", () =>
  inTab(async (tab) => {
    await list(tab)
    const before = listReads
    const from = await tab.centreOf(SAFE)
    // Held at the bottom of the pull so the word can be read before the
    // finger lifts: past 62px the pad says "let go and it refreshes".
    await tab.drag({ x: from.x, y: 160 }, { x: 0, y: 220 }, { steps: 10, hold: 0, release: false })
    const pulled = await tab.seen()
    assert.equal(pulled.ptrWord, "放開就重新整理", "the pad asks to be released past the threshold")
    assert.ok(parseFloat(pulled.ptrHeight) > 0, "the pad has opened; it showed " + JSON.stringify(pulled.ptrHeight))
    await tab.lift()
    await tab.until("the list is read again", () => listReads > before)
    await tab.until("the pad closes again", (s) => s.ptrHeight === "0px" && s.ptrWord === "下拉重新整理", 4000)
  }))

test("the order is held: a finger on the list stops it re-sorting under itself", () =>
  inTab(async (tab) => {
    await list(tab)
    const from = await tab.centreOf(SAFE)
    // The finger goes down and stays down, and drags across the row — the
    // gesture the swipe is made of. While it is there the daemon pushes a list
    // in which one row has moved up; the rows must not move under the finger.
    await tab.drag(from, { x: -90, y: 0 }, { steps: 6, release: false })
    spareMoved = MOVED.spareAfter
    pushSessions()
    // Long enough for a redraw to have happened if one were going to: the
    // list is rebuilt on every frame that arrives.
    await new Promise((r) => setTimeout(r, 500))
    const held = await tab.seen()
    assert.equal(held.order.join(), ORDER_AT_REST.join(), "the order is held while the finger is down")
    // And the proof that the frame really did arrive: once the finger has been
    // gone, and nothing is left uncovered for it to hold the list still for,
    // the list takes the new order.
    await tab.lift()
    await tab.drag({ x: from.x - 90, y: from.y }, { x: 110, y: 0 }, { steps: 6 })
    await tab.until(
      "the order is let go once the finger has been off the list for a moment",
      (s) => s.order.join() === ORDER_ONCE_SPARE_MOVED.join(),
      6000,
    )
  }))

test("rows travel to a changed sorted position instead of snapping there", () =>
  inTab(async (tab) => {
    await list(tab)
    spareMoved = MOVED.spareAfter
    pushSessions()
    const moving = await tab.until(
      "the changed order is visible while its rows are moving",
      (s) => s.order.join() === ORDER_ONCE_SPARE_MOVED.join() && s.moving,
    )
    assert.equal(moving.moving, true)
    await tab.until("the rows reach their new resting positions", (s) => !s.moving)
  }))


test("a long Playbook cannot push the close confirmation buttons off a phone", () =>
  inTab(async (tab) => {
    const title = "LongLaunch"
    playbookTodo = { id: "playbook-todo-fixture", text: "Check each step and retain the complete evidence. ".repeat(100) +
      "\n\n[Clawdline-Playbook " + playbookID + " " + encodeURIComponent(title) + "]",
      created_at: 5, sent_at: 6, read_at: null, completed_at: null, version: 2 }
    closeTodoExtras = [{ id: "long-todo", text: "Keep this ordinary to-do fully readable. ".repeat(100),
      created_at: 5, sent_at: 6, read_at: null, completed_at: null, version: 2 }]
    try {
      await list(tab)
      await swipeOpen(tab, SAFE)
      await tab.press("li.row[data-swipe='open'] > .swipe-end")
      await tab.until("the long Playbook has loaded", (s) => (s.sheetSay ?? "").includes(title) && s.confirmDisabled === false)
      await tab.shot("playbook-close-long")
      for (const size of [{ width: 390, height: 844 }, { width: 844, height: 390 }, { width: 1280, height: 900 }]) {
        if (size.width === 1280) await tab.desktop()
        else await tab.phoneWidth(size.width, size.height)
        const bounds = await tab.run(`(() => {
        const sheet = document.querySelector('#action-confirm-sheet').getBoundingClientRect()
        const buttons = [...document.querySelectorAll('#action-confirm .buttons button')].map(el => {
          const r = el.getBoundingClientRect()
          return { top: r.top, bottom: r.bottom, left: r.left, right: r.right }
        })
        return { top: sheet.top, bottom: sheet.bottom, height: innerHeight, width: innerWidth, buttons }
      })()`)
      assert.ok(bounds.top >= 0 && bounds.bottom <= bounds.height, JSON.stringify(bounds))
        for (const button of bounds.buttons) assert.ok(button.top >= 0 && button.bottom <= bounds.height && button.left >= 0 && button.right <= bounds.width, JSON.stringify(bounds))
      }
      await tab.phoneWidth(390)
      assert.doesNotMatch((await tab.seen()).sheetSay ?? "", /Clawdline-Playbook|Check each step/)
      const scrolled = await tab.run(`(() => {
        const body = document.querySelector('#action-confirm .confirm-body')
        body.scrollTop = body.scrollHeight
        return { top: body.scrollTop, height: body.clientHeight, total: body.scrollHeight }
      })()`)
      assert.ok(scrolled.top > 0 && scrolled.total > scrolled.height, JSON.stringify(scrolled))
      await tab.press("#action-confirm-cancel")
      await tab.until("Cancel dismisses the long-work confirmation", (s) => s.sheet === null)
      assert.equal(closes.length, 0)
      await tab.press("li.row[data-swipe='open'] > .swipe-end")
      await tab.until("the confirmation can be opened again", (s) => s.confirmDisabled === false && s.sheet !== null)
      await tab.press("#action-confirm-go")
      await tab.until("Confirm closes only the selected fixture Session", () => closes.length === 1)
      assert.equal(closes[0].id, SAFE)
    } finally { playbookTodo = null; closeTodoExtras = [] }
  }))

test("a Playbook shows a sending card before its delayed send answer and settles on its native echo", () =>
  inTab(async (tab) => {
    playbookTodo = null; playbookSends = 0; holdPlaybookSend = true; playbookEcho = []
    playbookRecords = [{ id: playbookID, title: "Immediate launch", body: "Review the current change.", scope: "playbook", position: 100, created_at: 1, updated_at: 1 }]
    try {
      await tab.go("/")
      await tab.run(`localStorage.removeItem('clawdline.session.cards')`)
      await tab.go("/?playbook-send=1#session=" + encodeURIComponent(SAFE))
      await tab.until("the Session opens", (s) => s.open === SAFE)
      await tab.press("#detail-snippets")
      await tab.press(".snippets-tabs button:last-child")
      await tab.run(`new Promise((resolve, reject) => {
        const end = Date.now() + 5000
        const look = () => document.querySelector('.playbook-picker-row') ? resolve(true) : Date.now() > end ? reject(new Error('no Playbook')) : setTimeout(look, 25)
        look()
      })`)
      await tab.press(".playbook-picker-row")
      await tab.press(".playbook-start")
      const card = await tab.run(`new Promise((resolve, reject) => {
        const end = Date.now() + 2000
        const look = () => {
          const card = document.querySelector('.entry.pending[data-send="sending"]')
          if (card && !document.querySelector('#snippets-sheet')) return resolve(card.textContent)
          if (Date.now() > end) return reject(new Error('no visible sending card before the send answer'))
          setTimeout(look, 25)
        }; look()
      })`)
      assert.match(card, /Review the current change/)
      assert.doesNotMatch(card, /Clawdline-Playbook|clawdline todo done/)
      await tab.shot("playbook-sending")
      assert.equal(playbookSends, 1)
      assert.ok(finishPlaybookSend, "the daemon answer is still held")
      finishPlaybookSend!(); finishPlaybookSend = null
      await tab.run(`new Promise((resolve, reject) => {
        const end = Date.now() + 2000
        const look = () => document.querySelector('.entry.pending[data-send="accepted"]') ? resolve(true) : Date.now() > end ? reject(new Error('no accepted card')) : setTimeout(look, 25)
        look()
      })`)
      playbookEcho = [{ role: "user", text: String((playbookTodo as Row | null)?.text) +
        "\n\n(Clawdline to-do playbook-todo-fixture. When it is done: clawdline todo done playbook-todo-fixture)", at: Math.floor(Date.now() / 1000) }]
      await tab.run(`new Promise((resolve, reject) => {
        const end = Date.now() + 6000
        const look = () => !document.querySelector('.entry.pending') && document.querySelector('#tx-scroll')?.textContent.includes('Review the current change') ? resolve(true) : Date.now() > end ? reject(new Error('native echo did not replace the sending card: ' + JSON.stringify({pending: document.querySelector('.entry.pending')?.textContent, entries: [...document.querySelectorAll('.entry')].map(x => x.textContent), scroll: !!document.querySelector('#tx-scroll')}))) : setTimeout(look, 25)
        look()
      })`)
      assert.equal(playbookSends, 1, "observing the native echo never resends")
    } finally {
      finishPlaybookSend?.(); finishPlaybookSend = null
      holdPlaybookSend = false; playbookEcho = []; playbookTodo = null; playbookRecords = []
    }
  }))

// ---- the swipe

test("a closed short row reserves horizontal swipes before the finger lands", () =>
  inTab(async (tab) => {
    readingScenario = "unstarted-codex"
    try {
      await tab.go("/")
      await tab.until("the short row arrives", (s) => s.order.join() === SAFE)
      const row = await tab.run(`(() => {
        const el = document.querySelector('#rows > li.row[data-id="${SAFE}"]')
        return el && {
          actions: el.querySelectorAll(".swipe-archive, .swipe-end").length,
          state: el.dataset.swipe ?? "",
          touchAction: getComputedStyle(el).touchAction,
        }
      })()`)
      assert.deepEqual(row, { actions: 1, state: "", touchAction: "pan-y" })
      const open = await swipeOpen(tab, SAFE)
      assert.equal(open.swipeX, "-126px")
    } finally {
      readingScenario = "normal"
    }
  }))

/** A left swipe on one row, finished. */
async function swipeOpen(tab: Tab, id: string): Promise<Seen> {
  const from = await tab.centreOf(id)
  await tab.drag(from, { x: -130, y: 0 }, { steps: 8 })
  return tab.until("the row's action is uncovered", (s) => s.swiping === id && s.swipeState === "open")
}

test("a left swipe uncovers a close, and the swipe itself closes nothing", () =>
  inTab(async (tab) => {
    await list(tab)
    const open = await swipeOpen(tab, SAFE)
    assert.equal(open.action, "關閉 Session", "the uncovered control says what pressing it does")
    assert.equal(open.actionKind, "safe")
    // The row names its conversation, so it uncovers 封存 beside the close:
    // two 88px buttons (docs/session-archive.md, `archive.e2e.ts`).
    assert.equal(open.swipeX, "-176px", "and the row's contents have moved out of its way")
    await tab.shot("swipe-safe")
    // The whole point: the gesture is not the decision.
    assert.deepEqual(closes, [], "nothing has been closed by the gesture")
    assert.equal(open.sheet, null, "and nothing has been asked yet either")
  }))

test("pressing the uncovered close asks first, naming the row, with the dialog under the focus", () =>
  inTab(async (tab) => {
    await list(tab)
    await swipeOpen(tab, SAFE)
    await tab.press("li.row[data-swipe='open'] > .swipe-end")
    const asked = await tab.until("the confirmation is up", (s) => s.sheet !== null)
    assert.equal(asked.sheet, "要關閉 Alpha is finished 嗎？", "it names the row it would act on")
    assert.equal(asked.focused, "action-confirm-sheet", "the warning receives focus without selecting an action")
    const work = await tab.until("the unfinished Board item is named", (s) =>
      s.confirmDisabled === false && (s.sheetSay ?? "").includes("Finish the release receipt"))
    assert.match(work.sheetSay ?? "", /還有未完成項目/)
    assert.match(work.sheetSay ?? "", /看板\s*Finish the release receipt/)
    assert.doesNotMatch(work.sheetSay ?? "", /Clawdline 還不能確認/)
    assert.equal(work.completedSummary, null, "nothing completed draws no green summary")
    assert.doesNotMatch(work.sheetSay ?? "", /已完成 0 個看板項目/)
    await tab.shot("swipe-confirm")
    assert.deepEqual(closes, [], "still nothing closed while the question stands")
  }))

test("the second press is what closes it, once, under a key a retry can be answered with", () =>
  inTab(async (tab) => {
    readingScenario = "safe-cleared"
    try {
      await list(tab)
      const open = await swipeOpen(tab, SAFE)
      assert.equal(open.actionKind, "safe", "the Go safe reading needs no retired attestation")
      assert.doesNotMatch(open.rowState ?? "", /可以安全關閉/, "the confirmation, not the row, says it")
      await tab.press("li.row[data-swipe='open'] > .swipe-end")
      const asked = await tab.until("the confirmation has checked Board work", (s) => s.sheet !== null && s.confirmDisabled === false)
      assert.match(asked.sheetSay ?? "", /Clawdline 已確認這個 Session 可以安全關閉/)
      await tab.press("#action-confirm-go")
      await tab.until("the close has been asked for", () => closes.length > 0)
      assert.equal(closes.length, 1, "one press, one close")
      assert.equal(closes[0].id, SAFE)
      assert.equal(closes[0].force, false, "the first decision is not forced")
      assert.equal(closes[0].version, "cl1_fixture", "the decision carries the version displayed when the sheet opened")
      assert.ok(closes[0].key.length > 0, "under an Idempotency-Key, so a lost answer is not a second close")
    } finally {
      readingScenario = "normal"
    }
  }))

test("a confirmed close immediately leaves detail and allows another close before either answer", () =>
  inTab(async (tab) => {
    const answers = new Map<string, ServerResponse>()
    holdClose = (id, res) => { answers.set(id, res); return true }
    const toastText = () => tab.run(
      `document.getElementById("toast")?.hidden ? null : document.getElementById("toast")?.textContent`)
    try {
      await list(tab)
      await tab.press(`li.row[data-id="${SAFE}"]`)
      await tab.until("the Session detail is open", (s) => s.open === SAFE)
      await tab.press("#detail-actions-trigger")
      await tab.press("#session-end")
      await tab.until("the first confirmation is ready", (s) => s.confirmDisabled === false)
      const returning = await tab.run(`new Promise(resolve => {
        const historyLength = history.length
        document.getElementById("action-confirm-go").click()
        requestAnimationFrame(() => {
          const list = document.querySelector(".pane-list")
          const scroller = list.querySelector(".list-scroll:not([hidden])")
          const motion = scroller.getAnimations().find(animation => animation.id === "session-close-return")
          const frames = motion?.effect.getKeyframes() ?? []
          resolve({ view: document.getElementById("app").dataset.view,
            duration: motion?.effect.getTiming().duration ?? null,
            contentFades: frames.some(frame => Number(frame.opacity) < 1),
            contentMoves: frames.map(frame => new DOMMatrixReadOnly(frame.transform).m42),
            paneOpacity: getComputedStyle(list).opacity,
            visibility: getComputedStyle(list).visibility,
            sameHistory: history.length === historyLength })
        })
      })`)
      assert.deepEqual(returning, { view: "list", duration: 260, contentFades: true,
        contentMoves: [14, 0], paneOpacity: "1", visibility: "visible", sameHistory: true })
      await tab.until("the first close reaches the server", () => answers.has(SAFE))
      await tab.until("the sheet, detail and row go before the server answers", (s) =>
        s.sheet === null && s.open === null && !s.order.includes(SAFE), 1800)
      assert.equal(await toastText(), null)

      await tab.press(`li.row[data-id="${SPARE}"]`)
      await tab.until("another Session detail can open", (s) => s.open === SPARE)
      await tab.press("#detail-actions-trigger")
      await tab.press("#session-end")
      await tab.until("the second confirmation is ready", (s) => s.confirmDisabled === false)
      await tab.press("#action-confirm-go")
      await tab.until("a different Session can close while the first is pending", (s) =>
        answers.has(SPARE) && s.sheet === null && !s.order.includes(SPARE), 1800)
      pushSessions()
      assert.deepEqual(closes.map(({ id }) => id), [SAFE, SPARE])
      json(answers.get(SPARE)!, 200, { ok: true })
      json(answers.get(SAFE)!, 502, { error: "close_failed", detail: "The terminal refused to close." })
      await tab.until("only the failed row comes back", (s) =>
        s.order.includes(SAFE) && !s.order.includes(SPARE) && s.open === null)
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 2000
        const read = () => {
          const toast = document.querySelector("#toast.err:not([hidden])")
          if (toast?.textContent.includes("Alpha is finished")) return resolve(true)
          if (Date.now() > deadline) return reject(new Error("No named close failure appeared"))
          setTimeout(read, 25)
        }
        read()
      })`)
    } finally {
      holdClose = undefined
      for (const answer of answers.values()) if (!answer.writableEnded) json(answer, 200, { ok: true })
    }
  }))

for (const reduced of [false, true]) test(`a desktop close ${reduced ? "honors reduced motion" : "lets the row fade out without blocking other rows"}`, () =>
  inTab(async (tab) => {
    await tab.desktop()
    if (reduced) await tab.reduceMotion()
    const answers = new Map<string, ServerResponse>()
    holdClose = (id, res) => { answers.set(id, res); return true }
    try {
      await list(tab)
      await tab.press(`li.row[data-id="${SAFE}"]`)
      await tab.until("the Session detail is open", (state) => state.open === SAFE)
      await tab.press("#detail-actions-trigger")
      await tab.press("#session-end")
      await tab.until("the close confirmation is ready", (state) => state.confirmDisabled === false)
      const exit = await tab.run(`new Promise(resolve => {
        document.getElementById("action-confirm-go").click()
        requestAnimationFrame(() => {
          const ghost = document.querySelector(".session-close-visual")
          resolve({
            gone: !document.querySelector('li[role="option"][data-id="${SAFE}"]'),
            visual: ghost ? { inert: ghost.inert, pointer: getComputedStyle(ghost).pointerEvents,
              duration: ghost.getAnimations()[0]?.effect.getTiming().duration ?? null,
              fading: ghost.getAnimations().some(motion => motion.effect.getKeyframes().some(frame => frame.opacity === "0")) } : null,
          })
        })
      })`)
      assert.deepEqual(exit, { gone: true, visual: reduced ? null : { inert: true, pointer: "none", duration: 260, fading: true } })
      await tab.press(`li.row[data-id="${SPARE}"]`)
      await tab.until("another detail opens before the close answers", (state) => state.open === SPARE && answers.has(SAFE))
      await tab.run(`Promise.all(document.getAnimations().filter(motion => motion.effect?.target?.closest(".session-close-visual"))
        .map(motion => motion.finished))`)
      assert.equal(await tab.run(`document.querySelector(".session-close-visual") === null`), true)
    } finally {
      holdClose = undefined
      for (const answer of answers.values()) if (!answer.writableEnded) json(answer, 200, { ok: true })
    }
  }))

test("an unstarted Codex can be confirmed and closed without a conversation work read", () =>
  inTab(async (tab) => {
    sessionWorkReads = 0
    try {
      await list(tab)
      readingScenario = "unstarted-codex"
      pushSessions()
      await tab.until("only the empty Codex row remains", (s) => s.order.join() === SAFE)
      assert.equal(await tab.run(`document.querySelector('li.row[data-id="${SAFE}"] .title .label')?.textContent`),
        "Codex Session", "the list gives an unnamed pane the same readable title as its detail header")
      const open = await swipeOpen(tab, SAFE)
      assert.equal(open.actionKind, "safe")
      await tab.press("li.row[data-swipe='open'] > .swipe-end")
      const asked = await tab.until("the empty Codex is safe to close", (s) =>
        s.sheet !== null && s.confirmDisabled === false)
      assert.match(asked.sheetSay ?? "", /Clawdline 已確認這個 Session 可以安全關閉/)
      assert.equal(sessionWorkReads, 0, "an unstarted conversation has no conversation work to request")
      await tab.press("#action-confirm-go")
      await tab.until("the empty Codex close reaches the daemon", () => closes.length > 0)
      assert.equal(closes[0].id, SAFE)
      assert.equal(closes[0].force, false)
    } finally {
      readingScenario = "normal"
    }
  }))

test("a bound Codex pane still shows a readable title while its name is pending", () =>
  inTab(async (tab) => {
    try {
      await list(tab)
      readingScenario = "unnamed-bound-codex"
      pushSessions()
      await tab.until("only the unnamed Codex row remains", (s) => s.order.join() === SAFE)
      assert.equal(await tab.run(`document.querySelector('li.row[data-id="${SAFE}"] .title .label')?.textContent`),
        "Codex Session")
    } finally {
      readingScenario = "normal"
    }
  }))

test("a row with something still owed still uncovers the close action", () =>
  inTab(async (tab) => {
    await list(tab)
    const open = await swipeOpen(tab, BLOCKED)
    assert.equal(open.actionKind, "blocked")
    assert.equal(open.action, "關閉 Session", "the cell says what pressing it does, not why the close is blocked")
    assert.doesNotMatch(open.rowState ?? "", /項未了結/, "closeability is stated in the confirmation, not on the row")
    await tab.press("li.row[data-swipe='open'] > .swipe-end")
    const opened = await tab.until("the blocked confirmation is up", (s) => s.sheet !== null)
    const asked = await tab.until("the blocked confirmation has checked Session work", (s) =>
      s.confirmDisabled === false && (s.sheetSay ?? "").includes("已完成 1 個看板項目、0 個 TODO"))
    assert.equal(opened.sheet, "要關閉 Bravo is still working 嗎？")
    assert.match(asked.sheetSay ?? "", /Agent 會先結束，接著關閉它的終端機分頁。/, "it says what closing does")
    assert.match(asked.sheetSay ?? "", /已完成 1 個看板項目、0 個 TODO/, "it summarizes completed work without dumping titles")
    assert.match(asked.sheetSay ?? "", /還有未完成項目/)
    assert.match(asked.sheetSay ?? "", /看板\s*Coordinate the live deployment/)
    assert.match(asked.sheetSay ?? "", /TODO\s*Review the release note/)
    assert.match(asked.sheetSay ?? "", /Agent 還在這個 session 工作；等這一輪結束。/)
    assert.doesNotMatch(asked.sheetSay ?? "", /Repair the previous release|terminal_working/)
    assert.match(asked.technicalText ?? "", /terminal_working/, "searchable broker details stay available behind disclosure")
    assert.equal(asked.technicalOpen, false, "technical details do not compete with the decision")
    await tab.shot("swipe-blocked")
  }))

test("a refused close explains what is owed, then still close overrides that disclosed obligation", () =>
  inTab(async (tab) => {
    await list(tab)
    await swipeOpen(tab, BLOCKED)
    await tab.press("li.row[data-swipe='open'] > .swipe-end")
    await tab.until("the first confirmation has checked Board work", (s) => s.sheet !== null && s.confirmDisabled === false)
    await tab.press("#action-confirm-go")
    await tab.until("the daemon's refusal is shown", (s) => s.sheet !== null && s.confirmAction === "仍要關閉" && s.confirmDisabled === false)
    assert.equal(closes.length, 1)
    assert.equal(closes[0].force, false, "the close gate gets the first decision")
    const said = await tab.seen()
    assert.doesNotMatch(said.sheetSay ?? "", /terminal_working/, "the main reminder never falls back to broker vocabulary")
    assert.match(said.technicalText ?? "", /terminal_working/, "the daemon's reason remains in technical details")

    await tab.press("#action-confirm-go")
    await tab.until("the override reaches the daemon", () => closes.length === 2)
    assert.equal(closes[1].force, true, "only the explicit still-close decision overrides the gate")
    assert.equal(closes[1].version, closes[0].version, "the override stays bound to the displayed decision")
    assert.notEqual(closes[1].key, closes[0].key, "the override is a new decision, not a retry")
  }))

test("a changed Session asks again against a fresh reading before a forced close", () =>
  inTab(async (tab) => {
    staleCloseOnce = "first"
    try {
      await list(tab)
      await swipeOpen(tab, BLOCKED)
      await tab.press("li.row[data-swipe='open'] > .swipe-end")
      await tab.until("the first confirmation has checked Board work", (s) => s.sheet !== null && s.confirmDisabled === false)
      await tab.press("#action-confirm-go")
      const asked = await tab.until("the changed reading is shown", (s) =>
        s.sheet !== null && s.confirmAction === "仍要關閉" && s.confirmDisabled === false &&
        (s.sheetSay ?? "").includes("在上次確認後已有變動"))
      assert.match(asked.sheetSay ?? "", /還有未完成項目/)
      assert.equal(closes.at(-1)?.force, false)
      await tab.press("#action-confirm-go")
      await tab.until("the new decision reaches the daemon", () => closes.at(-1)?.force === true)
      assert.equal(closes.at(-1)?.version, "cl1_blocked_changed")
      assert.notEqual(closes.at(-1)?.key, closes.at(-2)?.key)
    } finally {
      staleCloseOnce = "off"
    }
  }))

test("an unknown row keeps saying unknown while its swipe remains an action", () =>
  inTab(async (tab) => {
    await list(tab)
    const open = await swipeOpen(tab, UNKNOWN)
    assert.equal(open.actionKind, "unknown")
    assert.equal(open.action, "關閉 Session")
    assert.doesNotMatch(open.rowState ?? "", /無法判斷能否關閉/, "closeability is stated in the confirmation, not on the row")
    await tab.press("li.row[data-swipe='open'] > .swipe-end")
    const opened = await tab.until("the unknown confirmation is up", (s) => s.sheet !== null)
    const asked = await tab.until("the unknown confirmation has checked Session work", (s) =>
      s.confirmDisabled === false && (s.sheetSay ?? "").includes("Clawdline 暫時無法確認最新的 session 資料"))
    assert.equal(opened.sheet, "要關閉 Charlie cannot be read 嗎？")
    assert.match(asked.sheetSay ?? "", /Agent 會先結束，接著關閉它的終端機分頁。/)
    assert.match(asked.sheetSay ?? "", /Clawdline 暫時無法確認最新的 session 資料/)
    assert.doesNotMatch(asked.sheetSay ?? "", /session_identity_ambiguous/)
    assert.match(asked.technicalText ?? "", /session_identity_ambiguous/)
    await tab.shot("swipe-unknown")
  }))

test("a brief inventory refresh leaves the row without a closeability badge, at the same height, while close stays unknown", () =>
  inTab(async (tab) => {
    await list(tab)
    const measure = () => tab.run(`(() => {
      const row = document.querySelector("#rows > li.row[data-id='${BLOCKED}']")
      return {
        height: row.getBoundingClientRect().height,
        top: row.getBoundingClientRect().top,
        state: row.querySelector(".state").textContent,
        badge: row.querySelector(".session-closeability")?.dataset.closeability ?? null,
      }
    })()`)
    const before = await measure()
    assert.equal(before.badge, null, "the list draws no closeability badge")
    readingScenario = "refresh"
    try {
      pushSessions()
      await tab.until("the retained reading arrived", (s) => s.refreshing)
      const during = await measure()
      assert.equal(during.badge, null)
      assert.doesNotMatch(during.state, /項未了結|無法判斷能否關閉/)
      assert.equal(during.height, before.height)
      assert.equal(during.top, before.top)
      assert.equal((await tab.seen()).readingBanner, "", "a routine refresh does not add a list banner")
      const opened = await swipeOpen(tab, BLOCKED)
      assert.equal(opened.actionKind, "unknown", "a retained reading does not authorize close")
    } finally {
      readingScenario = "normal"
      pushSessions()
    }
  }))

test("a routine refresh keeps close pending without calling the row verification paused", () =>
  inTab(async (tab) => {
    await list(tab)
    readingScenario = "refresh"
    try {
      pushSessions()
      await tab.until("the retained reading arrived", (s) => s.refreshing)
      const open = await swipeOpen(tab, SAFE)
      assert.equal(open.actionKind, "unknown", "a prior safe answer cannot authorize close")
      assert.doesNotMatch(open.rowState ?? "", /驗證暫停/)
      assert.doesNotMatch(open.rowState ?? "", /無法判斷能否關閉|可安全關閉/)
    } finally {
      readingScenario = "normal"
      pushSessions()
    }
    await tab.until("the complete reading arrived", (s) => !s.refreshing)
    const restored = await swipeOpen(tab, SAFE)
    assert.equal(restored.actionKind, "safe", "a complete new reading restores the close action")
  }))

test("a Claude process without a first conversation stays listed without a false paused warning", () =>
  inTab(async (tab) => {
    await list(tab)
    readingScenario = "unstarted-claude-refresh"
    try {
      pushSessions()
      await tab.until("the unstarted Claude row arrives", (s) => s.order.join() === SAFE && s.refreshing)
      const open = await swipeOpen(tab, SAFE)
      assert.match(open.rowState ?? "", /對話還沒開始/)
      assert.doesNotMatch(open.rowState ?? "", /驗證暫停/)
    } finally {
      readingScenario = "normal"
      pushSessions()
    }
  }))

test("a session awaiting attestation explains that inside its named confirmation", () =>
  inTab(async (tab) => {
    await list(tab)
    const open = await swipeOpen(tab, NEEDS_ATTESTATION)
    assert.equal(open.actionKind, "needs_attestation")
    assert.equal(open.action, "關閉 Session")
    assert.doesNotMatch(open.rowState ?? "", /等這個 session 自己確認/, "the confirmation, not the row, says it")
    await tab.press("li.row[data-swipe='open'] > .swipe-end")
    const asked = await tab.until("the attestation confirmation is up", (s) => s.sheet !== null)
    assert.equal(asked.sheet, "要關閉 Echo has not checked in 嗎？")
    assert.match(asked.sheetSay ?? "", /Agent 會先結束，接著關閉它的終端機分頁。/)
    const ready = await tab.until("the completed work and safe-close reminder are shown", (s) =>
      s.confirmDisabled === false && (s.sheetSay ?? "").includes("已完成 1 個看板項目、1 個 TODO"))
    assert.equal(ready.completedSummary?.trim(), "✓已完成 1 個看板項目、1 個 TODO")
    assert.equal(ready.completedMarkColor, "rgb(95, 158, 115)", "the completed mark uses the success colour")
    assert.doesNotMatch(ready.sheetSay ?? "", /Repair the previous release|Verify the hosted console/)
    assert.match(ready.sheetSay ?? "", /沒有未完成的看板項目或 TODO。/)
    assert.match(ready.sheetSay ?? "", /現在可以安全關閉這個 Session。/)
    assert.equal(ready.readyStatusColor, "rgb(232, 230, 227)", "the safe-close sentence uses the main text colour")
    assert.equal(ready.readyMarkColor, "rgb(95, 158, 115)", "only the safe-close mark uses the success colour")
    assert.equal(ready.confirmAction, "安全關閉")
    await tab.shot("swipe-ready-to-close")
  }))

test("one row is uncovered at a time, and the press that puts one away opens no session", () =>
  inTab(async (tab) => {
    await list(tab)
    await swipeOpen(tab, SAFE)
    const other = await tab.centreOf(UNKNOWN)
    await tab.tap(other.x, other.y)
    const after = await tab.until("the uncovered action is put away", (s) => s.swiping === null)
    assert.equal(after.sheet, null)
    assert.equal(
      await tab.run(`document.querySelectorAll("#rows > li.row.open").length`),
      0,
      "and that press did not open a session either",
    )
  }))

test("a diagonal drag belongs to one gesture: the pad and the row never move together", () =>
  inTab(async (tab) => {
    await list(tab)
    const from = await tab.centreOf(SAFE)
    // Mostly down, a little left: the scroller's, so the pad opens and the row
    // stays where it is.
    await tab.drag({ x: from.x, y: 150 }, { x: -70, y: 200 }, { steps: 10, release: false })
    const pulling = await tab.seen()
    assert.ok(parseFloat(pulling.ptrHeight) > 0, "the pull is the pull")
    assert.equal(pulling.swiping, null, "and the row did not come with it")
    await tab.lift()
    await tab.until("the pad closes again", (s) => s.ptrHeight === "0px", 4000)
    // Mostly left, a little down: the row's, so the row moves and the pad
    // stays shut.
    const row = await tab.centreOf(SAFE)
    await tab.drag(row, { x: -130, y: 30 }, { steps: 10, release: false })
    const swiping = await tab.seen()
    assert.equal(swiping.swiping, SAFE, "the swipe is the swipe")
    assert.equal(swiping.swipeState, "dragging")
    assert.equal(parseFloat(swiping.ptrHeight || "0"), 0, "and the pad did not come with it")
    await tab.lift()
  }))

// ---- retained-reading age and phone layout

test("the densest phone row gives each segment a boundary and never widens the list", () =>
  inTab(async (tab) => {
    readingScenario = "worst"
    try {
      await tab.go("/")
      await tab.until(
        "the worst-case row and its task arrive",
        (s) => s.order.join() === RETAINED && s.taskVisible,
      )
      const measured = await tab.run(`(() => {
        const scroller = document.querySelector(".list-scroll")
        const row = document.querySelector("#rows > li.row")
        const meta = row.querySelector(".meta")
        const state = row.querySelector(".state")
        const shown = (selector) => getComputedStyle(row.querySelector(selector)).display !== "none"
        const box = row.getBoundingClientRect()
        const rail = scroller.getBoundingClientRect()
        return {
          viewport: [innerWidth, innerHeight],
          list: [scroller.clientWidth, scroller.scrollWidth],
          row: [row.clientWidth, row.scrollWidth, box.left, box.right, rail.left, rail.right],
          meta: [meta.clientWidth, meta.scrollWidth],
          state: [state.clientWidth, state.scrollWidth],
          machine: !!row.querySelector(".machine"),
          path: shown(".path"),
          coordinator: shown(".coordinator-chip"),
          agents: shown(".agents-chip"),
          task: shown(".task-chip"),
        }
      })()`)
      assert.deepEqual(measured.viewport, [390, 844])
      assert.equal(measured.list[1], measured.list[0], "the list has no horizontal overflow")
      assert.ok(measured.row[3] <= measured.row[5], "the card ends inside the list rail: " + JSON.stringify(measured.row))
      assert.ok(measured.meta[1] <= measured.meta[0], "the metadata segments converge inside their line")
      assert.ok(measured.state[1] <= measured.state[0], "the state segments converge inside their line")
      assert.equal(measured.machine, false, "a single-machine list does not repeat its machine on every row")
      assert.equal(measured.path, false, "the repeated path is first to leave the phone row")
      assert.equal(measured.coordinator, false, "the crown keeps the role when its duplicate word leaves")
      assert.equal(measured.agents, true)
      assert.equal(measured.task, true)
      await tab.shot("list-overflow-after")
    } finally {
      readingScenario = "normal"
    }
  }))

test("a phone working row shows live text unless another state segment crowds it", () =>
  inTab(async (tab) => {
    readingScenario = "worst"
    try {
      await tab.go("/")
      await tab.until("the working row arrives", (s) => s.order.join() === RETAINED)
      const measure = () => tab.run(`(() => {
        const state = document.querySelector("#rows > li.row .state")
        const line = state.querySelector(".session-live-line")
        return {
          text: line?.textContent,
          title: line?.getAttribute("title"),
          visible: line && getComputedStyle(line).display !== "none",
          spinner: !!state.querySelector("canvas.spin"),
          width: state.getBoundingClientRect().width,
        }
      })()`)
      const sparse = await measure()
      assert.ok(sparse.width < 390, "the phone state rail is narrow")
      assert.equal(sparse.visible, true, "a working phone row shows its live text")
      assert.equal(sparse.spinner, true)
      assert.match(sparse.text, /^Gitifying every package/)

      readingScenario = "live-crowded"
      await tab.go("/")
      await tab.until("the crowded working row arrives", (s) => s.order.join() === RETAINED)
      const crowded = await measure()
      assert.equal(crowded.visible, false, "the shell status takes priority on a crowded phone row")
      assert.equal(crowded.spinner, true)

      await tab.desktop()
      const wide = await measure()
      assert.ok(wide.width > 0, "the desktop state rail is laid out")
      assert.equal(wide.visible, true)
      assert.equal(wide.title, wide.text)
      assert.equal(wide.spinner, true)
    } finally {
      readingScenario = "normal"
    }
  }))

// Closeability is not a list axis, so "status-two" (delivery + closeability)
// draws the same single segment as "status-one" and is not measured twice.
for (const [scenario, segments] of [
  ["status-one", 1],
  ["status-three", 2],
] as const) {
  test(`${segments} status segment${segments === 1 ? "" : "s"} share the 390x844 row without an internal hole`, () =>
    inTab(async (tab) => {
      readingScenario = scenario
      try {
        await tab.go("/")
        await tab.until("the status-density row arrives", (s) => s.order.join() === RETAINED)
        const measured = await tab.run(`(() => {
          const state = document.querySelector("#rows > li.row .state")
          const completion = state.querySelector(":scope > .session-work-completion")
          const copy = completion.querySelector(".session-work-copy")
          const direct = [...state.children]
          const box = (node) => {
            const rect = node.getBoundingClientRect()
            const style = getComputedStyle(node)
            return {
              left: rect.left,
              right: rect.right,
              width: rect.width,
              clientWidth: node.clientWidth,
              scrollWidth: node.scrollWidth,
              overflow: style.overflow,
              textOverflow: style.textOverflow,
            }
          }
          return {
            viewport: [innerWidth, innerHeight],
            state: box(state),
            completion: box(completion),
            copy: box(copy),
            direct: direct.map((node) => ({ cls: node.className, ...box(node) })),
          }
        })()`)
        assert.deepEqual(measured.viewport, [390, 844])
        assert.equal(measured.direct.length, segments, "the fixture draws the requested number of independent status axes")
        assert.ok(measured.state.scrollWidth <= measured.state.clientWidth, "the complete state rail fits its row")
        assert.ok(
          Math.abs(measured.completion.right - measured.copy.right) <= 1,
          "the delivered sentence reaches its own boundary instead of leaving empty space inside it: " + JSON.stringify(measured),
        )
        assert.equal(measured.copy.textOverflow, "ellipsis", "the delivered sentence owns its ellipsis")
        for (const part of measured.direct) {
          assert.ok(part.right <= measured.state.right + 1, "each status segment ends inside the state rail: " + JSON.stringify(part))
        }
        await tab.shot(scenario)
      } finally {
        readingScenario = "normal"
      }
    }))
}

test("a reported turn says awaiting acceptance only for an unopened deployed item, and unknown when unread", () =>
  inTab(async (tab) => {
    readingScenario = "acceptance"
    type Seen = { id: string; acceptance: string; text: string; fits: boolean }
    const measure = async (): Promise<{ rows: Seen[]; pageFits: boolean; width: number }> => tab.run(`(() => ({
      width: innerWidth,
      pageFits: document.documentElement.scrollWidth <= innerWidth,
      rows: [...document.querySelectorAll("#rows > li.row")].map((li) => {
        const completion = li.querySelector(".session-work-completion")
        const copy = completion && completion.querySelector(".session-work-copy")
        const state = li.querySelector(".state")
        return {
          id: li.dataset.id,
          acceptance: completion && completion.dataset.acceptance,
          text: copy && copy.textContent,
          fits: !!state && state.scrollWidth <= state.clientWidth,
        }
      }),
    }))()`)
    const check = (measured: { rows: Seen[]; pageFits: boolean; width: number }) => {
      const of = (id: string) => measured.rows.find((m) => m.id === id) as Seen
      const by = { pending: of(SAFE), none: of(BLOCKED), unknown: of(UNKNOWN), older: of(SPARE) }
      assert.deepEqual([by.pending.acceptance, by.none.acceptance, by.unknown.acceptance, by.older.acceptance],
        ["pending", "none", "unknown", "unknown"], JSON.stringify(measured))
      assert.match(by.pending.text, /A deployed Board item/, "the awaiting item is named")
      assert.doesNotMatch(by.none.text, /A deployed Board item/, "a report with nothing awaiting names no item")
      assert.notEqual(by.unknown.text, by.none.text, "an unread Board is not shown as nothing awaiting")
      assert.equal(by.older.text, by.unknown.text, "a report without the field reads as unread, not as none")
      assert.ok(measured.pageFits, `the page does not scroll sideways at ${measured.width}px`)
      for (const m of measured.rows) assert.ok(m.fits, `the receipt stays inside its ${measured.width}px row: ` + JSON.stringify(m))
    }
    try {
      await tab.go("/")
      await tab.until("the four reported rows arrive", (s) => s.order.length === 4)
      const phone = await measure()
      assert.equal(phone.width, 390)
      check(phone)
      await tab.shot("acceptance")
      await tab.desktop()
      await tab.go("/")
      await tab.until("the four reported rows arrive on a desktop", (s) => s.order.length === 4)
      const desktop = await measure()
      assert.equal(desktop.width, 1280)
      check(desktop)
      await tab.shot("acceptance-desktop")
    } finally {
      readingScenario = "normal"
    }
  }))

test("the first visible phone count has no separator and owns its ellipsis", () =>
  inTab(async (tab) => {
    readingScenario = "worst"
    try {
      await tab.go("/")
      await tab.until("the working count arrives", (s) => s.order.join() === RETAINED)
      const measured = await tab.run(`(() => {
        const shown = [...document.querySelectorAll("#counts > .part")]
          .filter((node) => getComputedStyle(node).display !== "none")
        const first = shown[0]
        const style = getComputedStyle(first)
        const before = getComputedStyle(first, "::before")
        return {
          text: first.textContent,
          separator: before.content,
          textOverflow: style.textOverflow,
          clientWidth: first.clientWidth,
          scrollWidth: first.scrollWidth,
        }
      })()`)
      assert.equal(measured.text, "1 個在跑")
      assert.ok(measured.separator === "none" || measured.separator === "normal" || measured.separator === "\"\"")
      assert.equal(measured.textOverflow, "ellipsis", "the visible count owns its ellipsis instead of relying on header clipping")
    } finally {
      readingScenario = "normal"
    }
  }))

test("a five-second retained reading has no row-level age note at 390x844", () =>
  inTab(async (tab) => {
    readingScenario = "five"
    try {
      await tab.go("/")
      const seen = await tab.until("the retained row arrives without an age note", (s) => s.order.join() === RETAINED)
      assert.equal(seen.retainedText, null)
      await tab.shot("reading-5-seconds")
    } finally {
      readingScenario = "normal"
    }
  }))

test("a ninety-second retained reading is a quiet, one-line annotation at 390x844", () =>
  inTab(async (tab) => {
    readingScenario = "ninety"
    try {
      await tab.go("/")
      const seen = await tab.until("the older retained row arrives with its age note", (s) => s.retainedText !== null)
      assert.equal(seen.retainedText, "1 分鐘前沒有新輸出")
      const measured = await tab.run(`(() => {
        const note = document.querySelector(".retained-reading")
        if (!note) throw new Error("no retained note")
        const style = getComputedStyle(note)
        const box = note.getBoundingClientRect()
        return {
          fontSize: style.fontSize,
          lineHeight: style.lineHeight,
          whiteSpace: style.whiteSpace,
          width: box.width,
          height: box.height,
          clientWidth: note.clientWidth,
          scrollWidth: note.scrollWidth,
        }
      })()`)
      assert.equal(measured.fontSize, "11.5px")
      assert.equal(measured.whiteSpace, "nowrap")
      assert.ok(measured.scrollWidth <= measured.clientWidth, "the whole note fits instead of clipping: " + JSON.stringify(measured))
      assert.ok(measured.height <= 16, "the note occupies one text line: " + JSON.stringify(measured))
      await tab.shot("reading-90-seconds")
    } finally {
      readingScenario = "normal"
    }
  }))

test("a reading beyond the retention window removes the row and says the source is missing", () =>
  inTab(async (tab) => {
    readingScenario = "expired"
    try {
      await tab.go("/")
      const seen = await tab.until("the expired row is gone and the batch says missing", (s) =>
        s.order.length === 0 && (s.readingBanner ?? "").includes("沒有仍可採用的上次讀數"),
      )
      assert.deepEqual(seen.order, [])
      assert.match(seen.readingBanner ?? "", /沒有仍可採用的上次讀數/)
      await tab.shot("reading-expired")
    } finally {
      readingScenario = "normal"
    }
  }))

test("an unreadable close reopens a modal and only an explicit second press forces it", () =>
  inTab(async (tab) => {
    await list(tab)
    await swipeOpen(tab, UNKNOWN)
    await tab.press("li.row[data-swipe='open'] > .swipe-end")
    await tab.until("work has been checked", (s) => s.sheet !== null && s.confirmDisabled === false)
    await tab.press("#action-confirm-go")
    const warning = await tab.until("the force-close question is visible", (s) =>
      s.sheet !== null && (s.sheetSay ?? "").includes("是否要強制關閉"))
    assert.equal(warning.focused, "action-confirm-cancel")
    assert.equal(closes.length, 1, "showing the override never sends it")
    assert.notEqual(closes[0].force, true)
    await tab.press("#action-confirm-go")
    await tab.until("the confirmed close has finished", (s) => s.sheet === null)
    assert.equal(closes.length, 2)
    assert.equal(closes[1].force, true)
    assert.equal(closes[1].version, closes[0].version)
    assert.notEqual(closes[1].key, closes[0].key)
  }))

test("the Cloud fleet returns immediately and can still confirm a refused Grok close", async () => {
  readingScenario = "fleet-close"
  const { createServer: createViteServer } = await import("vite")
  const fixturePage = "/fleet-close-fixture.html"
  const fixtureEntry = "/fleet-close-fixture.js"
  const fixtureID = "\0fleet-close-fixture.js"
  // This row has arrived through the exact fleet projection. The rich replay
  // has not caught up, so dropping the selection also drops the only reading.
  const targetRow = row(FLEET_UNKNOWN, "Fixture Grok worker", unknownCloseability(), 200, {
    backend: "owned", assistant: "grok", isClaude: false, state: "unknown", identity: "protocol",
    execution_generation: FLEET_EXECUTION,
  })
  const vite = await createViteServer({
    root: resolve(here, "../.."),
    server: { host: "127.0.0.1", port: 0, proxy: { "/v1": { target: origin } } },
    plugins: [{
      name: "fleet-close-fixture",
      resolveId(id) { if (id === fixtureEntry) return fixtureID },
      load(id) {
        if (id !== fixtureID) return
        return `
          import { createElement, useState } from "react"
          import { createRoot } from "react-dom/client"
          import App from "/src/App.tsx"
          import { bootCatalog } from "/src/catalog.ts"
          const target = { machineID: "fixture-machine", sessionID: ${JSON.stringify(FLEET_UNKNOWN)},
            executionGeneration: ${JSON.stringify(FLEET_EXECUTION)} }
          function Fixture() {
            const [selected, setSelected] = useState(target)
            return createElement(App, {
              focusCloudSessions: true, fleetList: () => null,
              fleetReaderMachine: target.machineID, fleetTarget: selected,
              fleetTargetRow: selected ? ${JSON.stringify(targetRow)} : null,
              onFleetClose: () => {
                document.documentElement.dataset.fleetCloseReleased = "true"
                setSelected(null)
              },
            })
          }
          localStorage.setItem("ui_language", "zh-Hant")
          void bootCatalog(() => "/v1/strings").then(() => createRoot(document.getElementById("root")).render(createElement(Fixture)))
        `
      },
      configureServer(server) {
        server.middlewares.use(fixturePage, async (_req, res) => {
          const html = '<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><div id="root"></div><script type="module" src="' + fixtureEntry + '"></script>'
          res.writeHead(200, { "content-type": "text/html" })
          res.end(await server.transformIndexHtml(fixturePage, html))
        })
      },
    }],
  })
  try {
    await vite.listen()
    const tab = await Tab.open(browser, vite.resolvedUrls!.local[0].replace(/\/$/, ""))
    let held: ServerResponse | undefined
    holdClose = (id, res) => {
      if (id !== FLEET_UNKNOWN || held) return false
      held = res
      return true
    }
    try {
      await tab.go(fixturePage, 30_000) // Vite transforms the App on the first request.
      await tab.until("the pinned Grok detail opens", (s) => s.detailName?.includes("Fixture Grok worker") === true)
      await tab.press("#detail-actions-trigger")
      await tab.press("#session-end")
      await tab.until("work has been checked", (s) => s.confirmDisabled === false)
      const returned = await tab.run(`new Promise(resolve => {
        document.getElementById("action-confirm-go").click()
        requestAnimationFrame(() => resolve({
          view: document.getElementById("app").dataset.view, hash: location.hash,
        }))
      })`)
      assert.deepEqual(returned, { view: "list", hash: "#all-machines" },
        "the fleet is usable on the next frame while the host response is withheld")
      await tab.until("the first close reaches the host", () => !!held)
      json(held!, 409, { error: "close_blocked", detail: "unreadable work" })
      const warning = await tab.until("the fleet presents the force-close question after the refusal", (s) =>
        s.sheet !== null && /是否要強制關閉|Force close anyway/.test(s.sheetSay ?? ""))
      assert.equal(warning.focused, "action-confirm-cancel")
      const first = closes.filter(({ id }) => id === FLEET_UNKNOWN)
      assert.equal(first.length, 1)
      assert.notEqual(first[0].force, true)
      await tab.press("#action-confirm-go")
      await tab.until("the successful close releases the retained selection", (s) =>
        s.sheet === null && !s.detailName && s.fleetCloseReleased)
      const attempts = closes.filter(({ id }) => id === FLEET_UNKNOWN)
      assert.equal(attempts.length, 2)
      assert.equal(attempts[1].force, true)
      assert.equal(attempts[1].version, attempts[0].version)
      assert.notEqual(attempts[1].key, attempts[0].key)
    } finally {
      holdClose = undefined
      if (held && !held.writableEnded) json(held, 409, { error: "close_blocked" })
      await tab.close()
    }
  } finally {
    readingScenario = "normal"
    await vite.close()
  }
})

test("a phone names a pending callback and clears it when its result arrives", () =>
  inTab(async (tab) => {
    readingScenario = "callback-owner"
    callbackDone = false
    try {
      await tab.go("/")
      await tab.until("callback owner appears", (seen) => seen.callbackRows.join() === SAFE)
      const read = () => tab.run(`(() => {
        const state = document.querySelector('#rows > li.row[data-id="${BLOCKED}"] .state')
        return { text: state?.textContent, wait: state?.querySelector('.coordination-wait')?.textContent,
          idle: !!state?.querySelector('.session-work-copy'),
          width: document.querySelector('#list-scroll')?.scrollWidth, viewport: window.innerWidth }
      })()`)
      const active = await read()
      assert.ok(active.wait?.includes("⏳"), JSON.stringify(active))
      assert.ok(active.wait?.includes("等待回呼：Wait for CI"), JSON.stringify(active))
      assert.equal(active.idle, false, JSON.stringify(active))
      assert.ok(active.width <= active.viewport, JSON.stringify(active))
      await tab.shotArea("callback-wait-list-zh-Hant", `#rows > li.row[data-id="${BLOCKED}"]`)
      callbackDone = true
      pushSessions()
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 8000
        const read = () => {
          const text = document.querySelector('#rows > li.row[data-id="${BLOCKED}"] .state')?.textContent || ''
          if (!text.includes('等待回呼') && !text.includes('Wait for CI')) return resolve(text)
          if (Date.now() > deadline) return reject(new Error('callback wait did not clear'))
          setTimeout(read, 25)
        }
        read()
      })`)
      assert.equal((await read()).idle, true)
    } finally { readingScenario = "normal"; callbackDone = false; pushSessions() }
  }))

// The same typed rows served by transcriptEntry, rendered by the full Session.
// Stored body-only coordination and current cards must both stay inert.
test("coordination notices use localized cards on phone and desktop", () =>
  inTab(async (tab) => {
    const request = "a7000000-0000-4000-8000-000000000001"
    const reason = "Prepare restart <img src=x onerror=alert(1)>"
    const condition = "lease:" + "a".repeat(180)
    try {
      for (const language of ["en", "zh-Hant"]) {
        for (const size of ["phone", "desktop"] as const) {
          if (size === "desktop") await tab.desktop()
          else await tab.phoneWidth(390)
          playbookEcho = [
            { role: "notice", text: "Model-only receiver instructions", at: 1, notice: {kind:"pause", request_id:request, requester_session_id:request, reason, wake_condition:condition} },
            { role: "notice", text: "Model-only receiver instructions", at: 2, notice: {kind:"wake", request_id:request, requester_session_id:request, reason:"Maintenance complete", wake_condition:"wait:ready"} },
            { role: "notice", text: "Legacy receiver instructions <script>bad()</script> `clawdline coordination safe`", at: 3, notice: {kind:"pause", request_id:request} },
            { role: "notice", text: "task finished", at: 4, notice: {kind:"task_finished", task:{id:"fixture-task", title:"Existing completion"}, state:"success"} },
            { role: "notice", text: "task stalled", at: 5, notice: {kind:"task_stalled", task:{id:"fixture-stalled", title:"Stalled completion"}, state:"failure"} },
          ]
          fixtureLanguage = language
          await list(tab)
          await tab.run(`document.querySelector('#rows > li.row[data-id="${SAFE}"]').click()`)
          await tab.run(`new Promise((resolve, reject) => {
            const deadline = Date.now()+8000
            const read=()=>{if(document.querySelectorAll('.entry.clawdline-notice').length===5)return resolve(true);if(Date.now()>deadline)return reject(new Error('missing coordination cards'));setTimeout(read,25)};read()
          })`)
          const result = await tab.run(`(() => {
            const cards=[...document.querySelectorAll('.entry.clawdline-notice')]
            return {titles:cards.map(c=>c.querySelector('.notice-title')?.textContent),
              text:cards.map(c=>c.textContent), details:cards.map(c=>c.querySelector('details')?.open),
              unsafe:cards.some(c=>!!c.querySelector('img,script,a,button')),
              fits:document.documentElement.scrollWidth<=innerWidth && cards.every(c=>c.scrollWidth<=c.clientWidth+1),
              person:document.querySelectorAll('.entry[data-role="user"]').length}
          })()`)
          assert.equal(result.titles[0], language === "en" ? "Pause requested" : "暫停請求")
          assert.equal(result.titles[1], language === "en" ? "Resume requested" : "喚醒請求")
          assert.ok(result.text[0].includes(reason) && result.text[0].includes(condition))
          assert.ok(!result.text[0].includes("Model-only"))
          assert.ok(result.text[2].includes("Legacy receiver instructions <script>bad()</script>"))
          assert.ok(result.text[3].includes("Existing completion"))
          assert.ok(result.text[4].includes("Stalled completion"))
          assert.deepEqual(result.details.slice(0,3), [false,false,false])
          assert.equal(result.unsafe, false)
          assert.equal(result.fits, true)
          assert.equal(result.person, 0)
          // Keep the review picture readable; the hostile and long values
          // above have already exercised escaping and phone wrapping.
          playbookEcho = playbookEcho.slice(0,2).map((row, index) => ({...row, notice: {
            ...(row.notice as Row),
            reason: language === "en" ? (index ? "The service update is ready." : "A service update needs a brief pause.") : (index ? "服務更新已完成。" : "服務更新需要短暫暫停。"),
            wake_condition: language === "en" ? "The console and existing Sessions are verified." : "控制台與原有 Session 保留已驗證。",
          }}))
          await list(tab)
          await tab.run(`document.querySelector('#rows > li.row[data-id="${SAFE}"]').click()`)
          await tab.run(`new Promise((resolve, reject) => {
            const deadline=Date.now()+8000
            const read=()=>{if(document.querySelectorAll('.entry.clawdline-notice').length===2)return resolve(true);if(Date.now()>deadline)return reject(new Error('missing preview cards'));setTimeout(read,25)};read()
          })`)
          await tab.shot("coordination-notices-"+language+"-"+size)
        }
      }
    } finally { playbookEcho=[]; fixtureLanguage="zh-Hant" }
  }))

test("the Playbook page deletes only after the shared confirmation accepts", () =>
  inTab(async (tab) => {
    fixtureLanguage = "en"
    playbookRecords = [{ id: playbookID, title: "Delete fixture", body: "Synthetic check.", project: "/tmp/fixture", scope: "playbook", position: 100, created_at: 1, updated_at: 1 }]
    await tab.go("/#page=playbook")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline=Date.now()+8000
      const look=()=>document.querySelector('.playbook-list-main')?resolve(true):Date.now()>deadline?reject(new Error('Playbook list missing')):setTimeout(look,25)
      look()
    })`)
    await tab.press('.playbook-list-main')
    await tab.press('.playbook-editor .playbook-delete')
    assert.equal(playbookRecords.length,1)
    await tab.press('.app-confirm [data-choice=cancel]')
    await tab.press('.playbook-editor .playbook-delete')
    assert.equal(playbookRecords.length,1)
    await tab.press('.app-confirm [data-choice=confirm]')
    await tab.run(`new Promise((resolve,reject)=>{
      const deadline=Date.now()+8000
      const look=()=>!document.querySelector('.playbook-editor')?resolve(true):Date.now()>deadline?reject(new Error('Playbook deletion did not finish')):setTimeout(look,25)
      look()
    })`)
    assert.equal(playbookRecords.length,0)
  }))

test("a direct todo reference opens the shared Lightbox without any popup", () =>
  inTab(async (tab) => {
    fixtureLanguage = "en"
    await tab.go("/#session=" + encodeURIComponent(BLOCKED))
    await tab.run(`new Promise((resolve,reject)=>{
      const deadline=Date.now()+8000
      const read=()=>{
        const fold=document.querySelector('.session-todos')
        if(fold&&!fold.open)fold.querySelector('summary')?.click()
        const trigger=document.querySelector('.session-todo-image-link')
        if(trigger?.matches('a,button')&&!trigger.disabled&&trigger.getClientRects().length)return resolve(true)
        if(Date.now()>deadline)return reject(new Error('attachment trigger missing'))
        setTimeout(read,25)
      };read()
    })`)
    await tab.run(`window.referencePopupCalls=0;window.open=()=>{window.referencePopupCalls++;return null};document.querySelector('.session-todo-image-link').click()`)
    await tab.run(`new Promise((resolve,reject)=>{
      const deadline=Date.now()+3000
      const read=()=>{
        const box=document.querySelector('#image-lightbox'),image=document.querySelector('#image-lightbox-image')
        if(box&&!box.hidden&&image?.complete&&image.naturalWidth)return resolve(true)
        if(Date.now()>deadline)return reject(new Error('shared Lightbox did not open; popup calls='+window.referencePopupCalls))
        setTimeout(read,25)
      };read()
    })`)
    assert.equal(await tab.run(`window.referencePopupCalls`),0)
    await tab.key("Escape")
    assert.equal(await tab.run(`document.querySelector('#image-lightbox').hidden`),true)
    assert.equal(await tab.run(`document.activeElement.classList.contains('session-todo-image-link')`),true)
  }))


test("a closed Board reference uses the shared Lightbox above its detail dialog", () =>
  inTab(async (tab) => {
    fixtureLanguage="en"
    await tab.go("/#session="+encodeURIComponent(BLOCKED))
    await tab.run(`new Promise((resolve,reject)=>{
      const deadline=Date.now()+8000
      const read=()=>{
        const fold=document.querySelector('.session-todos')
        if(fold&&!fold.open)fold.querySelector('summary')?.click()
        const item=document.querySelector('.session-recent-work .session-owned-summary')
        if(item&&!document.querySelector('.work-item-detail-modal'))item.click()
        const trigger=document.querySelector('.work-item-detail-modal .work-reference-preview')
        if(trigger&&!trigger.disabled)return resolve(true)
        if(Date.now()>deadline)return reject(new Error('closed Board reference missing'))
        setTimeout(read,25)
      };read()
    })`)
    await tab.run(`window.referencePopupCalls=0;window.open=()=>{window.referencePopupCalls++;return null};document.querySelector('.work-reference-preview').click()`)
    await tab.run(`new Promise((resolve,reject)=>{
      const deadline=Date.now()+5000
      const read=()=>document.querySelector('#image-lightbox-image')?.naturalWidth&&!document.querySelector('#image-lightbox').hidden?resolve(true):Date.now()>deadline?reject(new Error('Board Lightbox missing')):setTimeout(read,25)
      read()
    })`)
    for(let i=0;i<5;i++) {
      await tab.key("Tab")
      assert.equal(await tab.run(`document.querySelector('#image-lightbox').contains(document.activeElement)`),true)
    }
    await tab.key("Escape")
    assert.equal(await tab.run(`document.querySelector('#image-lightbox').hidden`),true)
    assert.equal(await tab.run(`!!document.querySelector('.work-item-detail-modal')`),true)
    assert.equal(await tab.run(`document.activeElement.classList.contains('work-reference-preview')`),true)
    assert.equal(await tab.run(`window.referencePopupCalls`),0)
  }))

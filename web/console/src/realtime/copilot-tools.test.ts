import { test } from "node:test"
import assert from "node:assert/strict"

import { withMark, UPDATE_MARKS } from "./copilot-marks.ts"
import { CHILDREN_NOTE, ACTIVITY_TOTAL_CHARS, UPDATE_PAGES, rowOnScreen, screenFocusEvent, type UpdateMark, ASKS_A_RENAME, SMART_RENAME_SESSIONS, actionNotice as noticeOf, unbackedClaims as claimsOf, countSummary, durationPhrase, whenPhrase, BRIEF_RULE, LONG_RULE, adjustEvent, nextSpeed, choiceOf, progressOf, COPILOT_INSTRUCTIONS, REPLY_CHARS, COPILOT_TOOLS, readRecap, readCallHandover, sessionsSnapshot, SCREEN_READ_ATTEMPTS, activityOf, plainScreenText, runCopilotTool, sessionUpdateEvent, toolReplyEvents, type ToolDeps, instructionsFor, copilotRefusal, resolveSession, CONTENT_NOT_READ, actionNotice, unbackedClaims, toolTrace, microphoneProblem, fleetRowsOf } from "./copilot-tools.ts"
import { SpokenSessions } from "./copilot-reports.ts"

// Rows in the shape `GET /v1/sessions` answers (the daemon's row and the Cloud
// reader's snapshot carry the same keys).
const ROWS = [
  { id: "owned:acp:AAAA", label: "Refactor the billing page", assistant: "antigravity", state: "working", work_state: "working", cwd: "/x", working_since: 1_000_000, line: "Working… (10m)" },
  { id: "%2", label: "Prepare screenshots", assistant: "codex", state: "idle", work_state: "unknown", cwd: "/y", activity: { at: 1_000_300, known: true },
    closeability: { state: "safe", version: "cl1_abc", reasons: [] },
    disposition: { evidence: "authenticated_session_delivery", receiptAt: 1_000_000, scope: "session", title: "Captured six feature screenshots; \x1b[1mabc123\x1b[0m is on main." } },
  { id: "%7", label: "Fix the flaky test", assistant: "claude", state: "waiting", work_state: "waiting", cwd: "/z",
    sessionId: "conversation-of-the-flaky-test", attention_count: 2,
    menu: { question: "\x1b[1mPush to main?\x1b[0m", options: [{ n: 1, label: "Yes", can: true, selected: true }, { n: 2, label: "No", can: true, selected: false }] } },
  { id: "%9", label: "Fix the login test", assistant: "claude", state: "working", work_state: "working", cwd: "/z",
    closeability: { state: "blocked", version: "cl1_def", reasons: [{ code: "terminal_working" }] } },
]

// A capture as the daemon sends it: SGR colour runs and trailing blank rows.
const PAINTED =
  "\x1b[1m$\x1b[0m go test ./...\n" +
  "ok  \tgithub.com/example/pkg\t0.42s\n" +
  "\x1b[38;2;143;179;239m--- FAIL: TestLogin\x1b[39m (0.01s)\n" +
  "    login_test.go:12: want 200, got 500   \n" +
  "\x1b[1m?\x1b[0m for shortcuts\n\n\n"

interface Call { path: string; init?: RequestInit }

function fakeMachine(screens: Record<string, unknown[]>, opts: { sessionsStatus?: number; transcripts?: Record<string, unknown>; notes?: unknown; snippets?: unknown[] } = {}) {
  const calls: Call[] = []
  const sleeps: number[] = []
  const reads: Record<string, number> = {}
  const deps: ToolDeps = {
    async fetch(path, init) {
      calls.push({ path, init })
      if (path === "/v1/sessions") {
        if (opts.sessionsStatus) return Response.json({ error: { code: "unauthorized", message: "sign in again" } }, { status: opts.sessionsStatus })
        return Response.json({ sessions: ROWS, at: 1 })
      }
      if (path.startsWith("/v1/transcript?")) {
        const id = new URLSearchParams(path.split("?")[1]).get("session") ?? ""
        const t = opts.transcripts?.[id]
        if (!t) return Response.json({ error: { code: "no_transcript", message: "no transcript for this session" } }, { status: 404 })
        return Response.json(t)
      }
      const m = /^\/v1\/sessions\/([^/]+)\/(screen|send)$/.exec(path)
      if (m && m[2] === "screen") {
        const id = decodeURIComponent(m[1])
        const answers = screens[id]
        if (!answers) return Response.json({ error: { code: "no_session" } }, { status: 404 })
        const n = reads[id] ?? 0
        reads[id] = n + 1
        return Response.json({ screen: answers[Math.min(n, answers.length - 1)] })
      }
      if (m && m[2] === "send") return Response.json({ ok: true,id:decodeURIComponent(m[1]),action:"typed" })
      if (/^\/v1\/sessions\/[^/]+\/(key|close)$/.test(path)) return Response.json({ ok: true })
      if (path.startsWith("/v1/snippets?")) return Response.json({ snippets: opts.snippets ?? [] })
      if (path.startsWith("/v1/work/v2/human-interventions/")) return Response.json(opts.notes ?? { ok: true, rows: [], pruned_resolved: 0 })
      return new Response("", { status: 404 })
    },
    async sleep(ms) { sleeps.push(ms) },
    newRequestID: () => "req-1",
  }
  return { deps, calls, sleeps }
}

test("list_sessions returns states and deliveries without reading transcripts", async () => {
  const { deps, calls } = fakeMachine({}, { transcripts: {
    "owned:acp:AAAA": { entries: [{ role: "user", text: "go" }, { role: "assistant", text: "Rewrote the invoice table; running the page tests." }] },
    "%7": { entries: [{ role: "assistant", text: "Twenty runs pass now. Should I push to main?" }] },
  } })
  deps.now = () => 1_000_600
  const { output } = await runCopilotTool("list_sessions", "{}", deps)
  const out = JSON.parse(output)
  assert.equal(out.summary, "4 個 Session：1 個等你回應、2 個工作中、1 個閒置")
  assert.deepEqual(out.needs_you.map((r: { id: string }) => r.id), ["%7"])
  assert.equal(out.needs_you[0].question, "Push to main?")
  assert.deepEqual(out.needs_you[0].options, ["1. Yes", "2. No"])
  assert.equal(out.needs_you[0].latest, undefined)
  assert.deepEqual(out.working.map((r: { id: string }) => r.id), ["owned:acp:AAAA", "%9"])
  assert.equal(out.working[0].working_for, "10 分鐘")
  assert.equal(out.working[0].latest, undefined)
  assert.equal(out.working[1].latest, undefined, "an unreadable transcript leaves the row without a latest line")
  assert.deepEqual(out.idle, [{ id: "%2", label: "Prepare screenshots", assistant: "codex", project: "y", message_board_status: "unavailable", delivered: "Captured six feature screenshots; abc123 is on main.", last_active: "5 分鐘前" }])
  const reads = calls.filter((c) => c.path.startsWith("/v1/transcript?"))
  assert.equal(reads.length, 0)
  for (const c of reads) assert.equal((c.init?.headers as Record<string, string>)["X-Clawdline-Unopened-Read"], "1")
})

test("list_sessions says why when the machine refuses", async () => {
  const { deps } = fakeMachine({}, { sessionsStatus: 401 })
  const out = JSON.parse((await runCopilotTool("list_sessions", "", deps)).output)
  assert.match(out.error, /HTTP 401/)
  assert.match(out.error, /sign in again/)
})

test("get_session_screen waits out the first pending read and hands over the words, not the paint", async () => {
  const { deps, calls, sleeps } = fakeMachine({
    "%2": [
      { id: "%2", pending: true, readable: false },
      { id: "%2", pending: false, readable: true, text: PAINTED, lines: 24 },
    ],
  })
  const { output } = await runCopilotTool("get_session_screen", JSON.stringify({ session_id: "%2" }), deps)
  const out = JSON.parse(output)
  assert.deepEqual(calls.map((c) => c.path), ["/v1/sessions", "/v1/sessions/%252/screen", "/v1/sessions/%252/screen"])
  for (const c of calls.slice(1)) assert.equal((c.init?.headers as Record<string, string>)["X-Clawdline-Unopened-Read"], "1")
  assert.equal(sleeps.length, 1)
  assert.equal(out.session_id, "%2")
  assert.equal(out.label, "Prepare screenshots")
  assert.equal(
    out.recent_screen_text,
    "$ go test ./...\nok  \tgithub.com/example/pkg\t0.42s\n--- FAIL: TestLogin (0.01s)\n    login_test.go:12: want 200, got 500\n? for shortcuts",
  )
  assert.doesNotMatch(output, /\\u001b/)
})

test("get_session_screen accepts the row's id as list_sessions gave it", async () => {
  const { deps } = fakeMachine({ "owned:acp:AAAA": [{ pending: false, readable: true, text: "hello\n" }] })
  const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"owned:acp:AAAA"}', deps)).output)
  assert.equal(out.recent_screen_text, "hello")
  assert.equal(out.assistant, "antigravity")
})

test("get_session_screen returns only the tail of a long screen", async () => {
  const long = Array.from({ length: 100 }, (_, i) => `line ${i}`).join("\n")
  const { deps } = fakeMachine({ "%7": [{ pending: false, readable: true, text: long }] })
  const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"%7"}', deps)).output)
  const lines = out.recent_screen_text.split("\n")
  assert.equal(lines.length, 40)
  assert.equal(lines.at(-1), "line 99")
})

test("a name that is no id nor whole label is put back with every Session, not guessed", async () => {
  const { deps, calls } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"claude"}', deps)).output)
  assert.match(out.error, /\u4f9d\u4f7f\u7528\u8005\u7684\u610f\u601d\u6311\u51fa id/)
  assert.ok(out.candidates.some((c: { id: string }) => c.id === "%7") && out.candidates.some((c: { id: string }) => c.id === "%9"))
  assert.deepEqual(calls.map((c) => c.path), ["/v1/sessions"])
})

test("an id finds that one row", async () => {
  const { deps } = fakeMachine({ "%7": [{ pending: false, readable: true, text: "waiting for you" }] })
  const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"%7"}', deps)).output)
  assert.equal(out.session_id, "%7")
})

test("a screen that never arrives is an error after a bounded wait", async () => {
  const { deps, calls, sleeps } = fakeMachine({ "%2": [{ pending: true, readable: false }] })
  const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"%2"}', deps)).output)
  assert.match(out.error, /逾時/)
  assert.equal(calls.length, 1 + SCREEN_READ_ATTEMPTS)
  assert.equal(sleeps.length, SCREEN_READ_ATTEMPTS - 1)
})

test("an unreadable screen is said to be unreadable, not empty", async () => {
  const { deps } = fakeMachine({ "%2": [{ pending: false, readable: false }] })
  const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"%2"}', deps)).output)
  assert.match(out.error, /無法讀取/)
  assert.equal(out.recent_screen_text, undefined)
})

test("send_message_to_session posts the text under an idempotency key", async () => {
  const { deps, calls } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("send_message_to_session", '{"session_id":"%2","session_label":"Prepare screenshots","message":"run the tests"}', deps)).output)
  assert.equal(out.success, true)
  assert.equal(out.sent_to, "Prepare screenshots")
  const post = calls.at(-1)!
  assert.equal(post.path, "/v1/sessions/%252/send")
  assert.equal(post.init?.method, "POST")
  assert.equal((post.init?.headers as Record<string, string>)["Idempotency-Key"], "req-1")
  assert.deepEqual(JSON.parse(String(post.init?.body)), { text: "run the tests" })
})

test("the session configuration is in the Realtime GA shape and carries every tool", () => {
  const ev = sessionUpdateEvent() as { type: string; session: Record<string, any> }
  assert.equal(ev.type, "session.update")
  assert.equal(ev.session.type, "realtime")
  assert.deepEqual(ev.session.output_modalities, ["audio"])
  assert.equal(ev.session.audio.input.transcription.model, "whisper-1")
  assert.equal(ev.session.audio.output.voice, "marin")
  assert.deepEqual(ev.session.audio.input.turn_detection, { type: "semantic_vad", eagerness: "low", create_response: true, interrupt_response: true },
    "it waits for the end of what the person means, not the first pause")
  for (const beta of ["modalities", "voice", "input_audio_transcription"]) assert.equal(beta in ev.session, false, beta)
  assert.deepEqual(ev.session.tools.map((t: { name: string }) => t.name), COPILOT_TOOLS.map((t) => t.name))
  assert.deepEqual(COPILOT_TOOLS.map((t) => t.name), ["list_session_boards", "get_session_board", "prepare_session_board", "confirm_session_board", "get_session_github_changes", "get_status_briefing", "list_sessions", "get_sessions_summary", "get_session_recap", "get_session_summary", "get_session_activity", "explain_session_reply", "get_session_screen", "open_session", "answer_session_question", "get_session_updates", "get_session_notes", "list_snippets", "open_snippets", "run_snippet", "clawdline_help", "get_devstack_links", "set_speaking_speed", "set_answer_length", "get_call_status", "end_call", "smart_rename_sessions", "close_session", "list_machines", "list_projects", "start_session", "send_message_to_session"])
})

test("a tool's answer goes back as its call's output and asks for the spoken reply", () => {
  assert.deepEqual(toolReplyEvents("call_1", '{"count":0}'), [
    { type: "conversation.item.create", item: { type: "function_call_output", call_id: "call_1", output: '{"count":0}' } },
    { type: "response.create" },
  ])
})

test("plain text keeps CJK and drops OSC titles", () => {
  assert.equal(plainScreenText("\x1b]0;title\x07測試 \x1b[32m通過\x1b[0m  "), "測試 通過")
})

// Entries in the shape `GET /v1/transcript?session=` answers.
const TRANSCRIPT = {
  id: "%7",
  entries: [
    { at: "1", role: "user", text: "Make the flaky login test pass and push it." },
    { at: "2", role: "assistant", text: "The test fails because the session cookie expires mid-run." },
    { at: "3", role: "tool", tool: "Bash", text: "go test ./internal/auth -run TestLogin -count=20 " + "x".repeat(400) },
    { at: "4", role: "tool", text: "\x1b[32mok\x1b[0m  github.com/example/auth 1.2s" },
    { at: "5", role: "assistant", text: "Twenty runs pass now. Should I push to main?" },
  ],
}

test("get_session_activity explains a Session from its transcript, goal first and newest last", async () => {
  const { deps, calls } = fakeMachine({}, { transcripts: { "%7": TRANSCRIPT } })
  const { output, logs } = await runCopilotTool("get_session_activity", '{"session_id":"%7"}', deps)
  const out = JSON.parse(output)
  assert.deepEqual(calls.map((c) => c.path).slice(0, 2), ["/v1/sessions", "/v1/transcript?session=%257"])
  assert.equal(out.label, "Fix the flaky test")
  assert.equal(out.state, "waiting")
  assert.deepEqual(out.recent_activity.map((e: { role: string }) => e.role), ["user", "assistant", "tool", "tool", "assistant"])
  assert.equal(out.recent_activity[0].text, "Make the flaky login test pass and push it.")
  assert.equal(out.recent_activity.at(-1).text, "Twenty runs pass now. Should I push to main?")
  assert.equal(out.recent_activity[2].tool, "Bash")
  assert.equal(out.last_report, "Twenty runs pass now. Should I push to main?")
  assert.ok(out.recent_activity[2].text.length <= 163, "a command is clipped")
  assert.equal(out.recent_activity[3].text, "ok github.com/example/auth 1.2s")
  assert.ok(logs.some((l) => l.text.includes("5 records")), "outside a page the log is English")
})

test("get_session_activity says why when the machine has no transcript", async () => {
  const { deps } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("get_session_activity", '{"session_id":"%2"}', deps)).output)
  assert.match(out.error, /HTTP 404/)
  assert.match(out.error, /no transcript for this session/)
})

test("a long transcript keeps the newest turns within budget and still names the goal", () => {
  const entries = [{ role: "user", text: "GOAL" }, ...Array.from({ length: 59 }, (_, i) => ({ role: "assistant", text: `step ${i} ` + "y".repeat(590) }))]
  const kept = activityOf(entries)
  const chars = kept.reduce((n: number, e: { text: string }) => n + e.text.length, 0)
  assert.equal(kept[0].text, "GOAL")
  assert.match(kept.at(-1)?.text ?? "", /^step 58 /)
  assert.ok(chars <= ACTIVITY_TOTAL_CHARS + 10, String(chars))
  assert.ok(kept.length < entries.length)
})

test("a waiting Session's activity carries the question on its screen", async () => {
  const { deps, calls } = fakeMachine(
    { "%7": [{ pending: true }, { pending: false, readable: true, text: "Push to main?\n\x1b[1m❯ 1. Yes\x1b[0m\n  2. No\n" }] },
    { transcripts: { "%7": TRANSCRIPT } },
  )
  const out = JSON.parse((await runCopilotTool("get_session_activity", '{"session_id":"%7"}', deps)).output)
  assert.equal(out.waiting_screen_text, "Push to main?\n❯ 1. Yes\n  2. No")
  assert.equal(calls.filter((c) => c.path.endsWith("/screen")).length, 2)
})

test("a working Session's activity does not read its screen", async () => {
  const { deps, calls } = fakeMachine({}, { transcripts: { "%9": { entries: [{ role: "user", text: "go" }] } } })
  const out = JSON.parse((await runCopilotTool("get_session_activity", '{"session_id":"%9"}', deps)).output)
  assert.equal(out.waiting_screen_text, undefined)
  assert.equal(calls.some((c) => c.path.endsWith("/screen")), false)
})

test("a long report keeps its conclusion", () => {
  const [kept] = activityOf([{ role: "assistant", text: "start " + "z".repeat(2000) + " CONCLUSION" }])
  assert.match(kept.text, /^start /)
  assert.match(kept.text, / CONCLUSION$/)
})

test("a pane id without its sign is that pane, not a position in the list", async () => {
  const { deps } = fakeMachine({ "%2": [{ pending: false, readable: true, text: "two" }], "%7": [{ pending: false, readable: true, text: "seven" }] })
  assert.equal(JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"7"}', deps)).output).session_id, "%7")
  assert.match(JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"3"}', deps)).output).error, /找不到/)
})

test("get_session_summary gives the Session's own delivery words and its last reply in one read", async () => {
  const { deps, calls } = fakeMachine({}, { transcripts: { "%2": { entries: [
    { role: "user", text: "screenshots please" },
    { role: "assistant", text: "Done: six screenshots are in docs/shots and pushed." },
    { role: "tool", tool: "Bash", text: "git push" },
  ] } } })
  deps.now = () => 1_000_600
  const out = JSON.parse((await runCopilotTool("get_session_summary", '{"session_id":"%2"}', deps)).output)
  assert.equal(out.label, "Prepare screenshots")
  assert.equal(out.delivered_summary, "Captured six feature screenshots; abc123 is on main.")
  assert.equal(out.delivered_when, "10 分鐘前")
  assert.equal(out.last_reply, "Done: six screenshots are in docs/shots and pushed.")
  assert.deepEqual(calls.map((c) => c.path), ["/v1/sessions", "/v1/transcript?session=%252", "/v1/work/v2/session-todos/%252"])
  assert.equal((calls[1].init?.headers as Record<string, string>)["X-Clawdline-Unopened-Read"], "1")
  assert.equal(out.progress, undefined, "a Session with nothing on the Board has no count to say")
})

test("a waiting Session's summary says what it asks, and survives an unreadable transcript", async () => {
  const { deps } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("get_session_summary", '{"session_id":"%7"}', deps)).output)
  assert.equal(out.question, "Push to main?")
  assert.deepEqual(out.options, ["1. Yes", "2. No"])
  assert.equal(out.last_reply, undefined)
  assert.equal(out.delivered_summary, undefined)
  assert.match(out.note, /get_session_screen/)
})

// Two pages of one Session's conversation, newest first as the machine pages them.
const NEWER = { entries: [
  { at: "30", role: "user", text: "Now make the call button float." },
  { at: "31", role: "tool", tool: "Bash", text: 'git push && clawdline session report --summary "The call shrinks to a \\"bubble\\"; a497edf is on main." 2>&1 | tail -1' },
  { at: "32", role: "user", text: "<clawdline-notice>{\"kind\":\"task_finished\"}</clawdline-notice>" },
  { at: "33", role: "assistant", text: "The bubble is live." },
], nextBefore: 500 }
const OLDER = { entries: [
  { at: "10", role: "user", text: "Make the copilot read any Session." },
  { at: "11", role: "tool", tool: "Bash", text: "clawdline session report --summary 'Reads any Session over Cloud; 0fbc999 deployed.'" },
  { at: "12", role: "tool", tool: "Bash", text: "clawdline codegraph query \"session report summary\"" },
] }

function pagedMachine() {
  const paths: string[] = []
  const deps: ToolDeps = {
    async fetch(path) {
      paths.push(path)
      if (path === "/v1/sessions") return Response.json({ sessions: ROWS })
      if (path === "/v1/transcript?session=%257") return Response.json(NEWER)
      if (path === "/v1/transcript?session=%257&before=500") return Response.json(OLDER)
      return new Response("", { status: 404 })
    },
    async sleep() {},
  }
  return { deps, paths }
}

test("a recap reads the Session back to its start and keeps the person's asks and each delivery, oldest first", async () => {
  const { deps, paths } = pagedMachine()
  const read = await readRecap(deps, "%7")
  assert.ok(!("error" in read))
  const r = read as Exclude<typeof read, { error: string }>
  assert.deepEqual(paths, ["/v1/transcript?session=%257", "/v1/transcript?session=%257&before=500"])
  assert.deepEqual(r.requests.map((x: { text: string }) => x.text), ["Make the copilot read any Session.", "Now make the call button float."])
  assert.deepEqual(r.deliveries.map((x: { text: string }) => x.text), ["Reads any Session over Cloud; 0fbc999 deployed.", 'The call shrinks to a "bubble"; a497edf is on main.'])
  assert.equal(r.lastReply, "The bubble is live.")
  assert.equal(r.complete, true)
})

test("get_session_recap hands the model the whole story to tell", async () => {
  const { deps } = pagedMachine()
  const out = JSON.parse((await runCopilotTool("get_session_recap", '{"session_id":"%7"}', deps)).output)
  assert.equal(out.label, "Fix the flaky test")
  assert.equal(out.requests.length, 2)
  assert.equal(out.deliveries.length, 2)
  assert.equal(out.question, "Push to main?")
  assert.equal(out.note, undefined, "the whole conversation was read")
})

test("a recap stops at its page budget and says it did", async () => {
  let n = 0
  const deps: ToolDeps = {
    async fetch(path) {
      if (path === "/v1/sessions") return Response.json({ sessions: ROWS })
      if (!path.startsWith("/v1/transcript")) return new Response("", { status: 404 })
      n++
      return Response.json({ entries: [{ role: "user", text: `ask ${n}` }], nextBefore: 1000 - n })
    },
    async sleep() {},
  }
  const out = JSON.parse((await runCopilotTool("get_session_recap", '{"session_id":"%2"}', deps)).output)
  assert.equal(n, 5)
  assert.match(out.note, /只讀了最近的部分/)
  assert.equal(out.requests[0], "ask 5", "the oldest page read comes first")
})

// The 2026-11-13 call: asked what %2 had done, the copilot read its one
// delivery report, an hour old, and said 41 of 56 with 15 left. The Board said
// 46 and 10. The machine could not write the recap, so the call read the
// record itself; it must still be handed the Board's count and the report's age.
function boardMachine(recap: Response | null) {
  const paths: string[] = []
  const deps: ToolDeps = {
    async fetch(path, init) {
      paths.push(`${init?.method ?? "GET"} ${path}`)
      if (path === "/v1/sessions") return Response.json({ sessions: ROWS })
      if (path === "/v1/voice/copilot-recap") return recap ?? new Response('{"error":"copilot_key_missing"}', { status: 409 })
      if (path.startsWith("/v1/transcript")) return Response.json({ entries: [
        { at: 996_400, role: "tool", text: 'clawdline session report --summary "Five cards 41/56, 15 left."' },
        { at: 1_000_240, role: "assistant", text: "Documents committed; still installing." },
      ] })
      if (path === "/v1/work/v2/session-todos/%252") return Response.json({ assigned_items: [
        { title: "PA-05", steps: [...Array(12).fill({ done: true }), ...Array(6).fill({ done: false })] },
        { title: "PA-04", steps: [...Array(9).fill({ status: "done", done: true }), { done: false }, { status: "cancelled", done: false }] },
        { title: "PA-rest", steps: Array(25).fill({ done: true }) },
        { title: "PA-02", steps: [...Array(0).fill({}), { done: false }, { done: false }, { done: false }] },
      ], direct_todos: [] })
      return new Response("", { status: 404 })
    },
    async sleep() {},
    now: () => 1_000_600,
  }
  return { deps, paths }
}

test("a recap the machine cannot write still says the Board's count and how old each report is", async () => {
  const { deps, paths } = boardMachine(null)
  const out = JSON.parse((await runCopilotTool("get_session_recap", '{"session_id":"%2"}', deps)).output)
  assert.equal(out.recap, undefined)
  assert.deepEqual([out.progress.done_steps, out.progress.total_steps, out.progress.remaining_steps], [46, 56, 10])
  assert.deepEqual(out.deliveries, [{ when: "1 小時前", text: "Five cards 41/56, 15 left." }])
  assert.equal(out.last_reply_when, "6 分鐘前")
  assert.ok(paths.includes("POST /v1/voice/copilot-recap"), "the machine was asked first")
})

test("a recap the machine writes is said as it is, with the Board's count", async () => {
  const { deps, paths } = boardMachine(Response.json({ recap: "It aligns with Codync; 46 of 56 steps are done, 10 left.",
    progress: { done_steps: 46, total_steps: 56, remaining_steps: 10, cards: [{ title: "PA-05", done_steps: 12, total_steps: 18 }] }, complete: true }))
  const out = JSON.parse((await runCopilotTool("get_session_recap", '{"session_id":"%2"}', deps)).output)
  assert.match(out.recap, /46 of 56/)
  assert.equal(out.progress.remaining_steps, 10)
  assert.equal(out.deliveries, undefined)
  assert.deepEqual(paths, ["GET /v1/sessions", "POST /v1/voice/copilot-recap"])
})

test("a Session's summary says the Board's count beside its older words", async () => {
  const { deps } = boardMachine(null)
  const out = JSON.parse((await runCopilotTool("get_session_summary", '{"session_id":"%2"}', deps)).output)
  assert.deepEqual([out.progress.done_steps, out.progress.remaining_steps], [46, 10])
  assert.equal(out.progress.cards.length, 4)
})

test("the call opens with the Sessions already in its instructions", async () => {
  const { deps } = fakeMachine({}, { transcripts: {} })
  const snapshot = await sessionsSnapshot(deps)
  assert.match(snapshot, /^【通話開始時的 Session 快照】/)
  assert.match(snapshot, /Fix the flaky test/)
  assert.match(snapshot, /Push to main\?/)
  const ev = sessionUpdateEvent(snapshot) as { session: { instructions: string } }
  assert.ok(ev.session.instructions.startsWith(COPILOT_INSTRUCTIONS))
  assert.ok(ev.session.instructions.includes(snapshot))
  assert.doesNotMatch(ev.session.instructions, /【之前的通話】/)
  const refused: ToolDeps = { async fetch() { return new Response("", { status: 503 }) }, async sleep() {} }
  assert.equal(await sessionsSnapshot(refused), "", "a machine that cannot answer leaves the call to its tools")
})

test("the machine's settings and briefing shape the call's configuration", () => {
  const ev = sessionUpdateEvent("【通話開始時的 Session 快照】y", { eagerness: "high", extra: "叫我 Sean", briefing: "一件事要你處理。" }) as
    { session: { instructions: string; audio: { input: { turn_detection: { eagerness: string } } } } }
  const text = ev.session.instructions
  assert.equal(ev.session.audio.input.turn_detection.eagerness, "high")
  const order = ["【使用者的附加指示】", "【整理好的現況匯報】", "【通話開始時的 Session 快照】"].map((h) => text.lastIndexOf(h))
  assert.ok(order.every((i) => i > 0), JSON.stringify(order))
  assert.deepEqual([...order].sort((a, b) => a - b), order, "extra, briefing, then snapshot")
  const odd = sessionUpdateEvent("", { eagerness: "medium" }) as { session: { audio: { input: { turn_detection: { eagerness: string } } } } }
  assert.equal(odd.session.audio.input.turn_detection.eagerness, "low", "an eagerness the API does not take falls back to patient")
})

test("asked for a briefing, the tool waits for the machine's and says when there is none", async () => {
  const { deps } = fakeMachine({})
  deps.briefing = async () => "一件事要你處理：Fix the flaky test 在等你決定。"
  const got = JSON.parse((await runCopilotTool("get_status_briefing", "{}", deps)).output)
  assert.match(got.briefing, /Fix the flaky test/)
  deps.briefing = async () => null
  assert.match(JSON.parse((await runCopilotTool("get_status_briefing", "{}", deps)).output).error, /list_sessions/)
  delete deps.briefing
  assert.match(JSON.parse((await runCopilotTool("get_status_briefing", "{}", deps)).output).error, /沒有機器整理的匯報/)
})

test("a call speaks in the machine's chosen voice, and an unknown one falls back to marin", () => {
  const voiceOf = (voice?: string) => (sessionUpdateEvent("", { voice }) as { session: { audio: { output: { voice: string } } } }).session.audio.output.voice
  assert.equal(voiceOf("cedar"), "cedar")
  assert.equal(voiceOf(undefined), "marin")
  assert.equal(voiceOf("fable"), "marin")
})

test("open_session opens the named Session on the page the call runs in", async () => {
  const { deps } = fakeMachine({})
  const asked: string[] = []
  deps.openSession = async (id) => { asked.push(id); return true }
  const out = JSON.parse((await runCopilotTool("open_session", '{"session_id":"%2"}', deps)).output)
  assert.deepEqual(asked, ["%2"])
  assert.equal(out.opened, true)
  assert.equal(out.label, "Prepare screenshots")
  deps.openSession = async () => false
  assert.match(JSON.parse((await runCopilotTool("open_session", '{"session_id":"%2"}', deps)).output).error, /沒有在這個畫面上打開/)
  assert.ok(JSON.parse((await runCopilotTool("open_session", '{"session_id":"claude"}', deps)).output).candidates, "an ambiguous name is put back with its candidates")
})

test("explain_session_reply hands over a long reply whole, with the ask it answers", async () => {
  const diagnosis = "Problem 1: the start path skips the default model.\n" + "x".repeat(1800) + "\nShall I open a fix branch?"
  const { deps } = fakeMachine({}, { transcripts: { "%2": { entries: [
    { role: "user", text: "Why does it still open on Argon?" },
    { role: "user", text: "<clawdline-notice>{}</clawdline-notice>" },
    { role: "tool", tool: "Bash", text: "grep -rn DefaultModel" },
    { role: "assistant", text: diagnosis },
  ] } } })
  const out = JSON.parse((await runCopilotTool("explain_session_reply", '{"session_id":"%2"}', deps)).output)
  assert.equal(out.label, "Prepare screenshots")
  assert.equal(out.asked, "Why does it still open on Argon?")
  assert.equal(out.reply, diagnosis)
  assert.equal(out.reply_truncated, undefined)
})

test("explain_session_reply reads the Session when the person says what it said at the end", async () => {
  // 2026-11-16, a GPT-Live call: 「他最後有講幾個訊息」 was taken for "the last Session
  // mentioned"; with no spoken list to check it against, every try was refused in 0.0 s.
  const { deps } = fakeMachine({}, { transcripts: { "%2": { entries: [{ role: "assistant", text: "Three findings, and a question at the end." }] } } })
  // A GPT-Live call keeps no spoken list, so its references resolve against an empty one.
  const spoken = new SpokenSessions()
  Object.assign(deps, { heard: () => "他最後有講幾個訊息,然後裡面講了蠻多資訊的。你可以幫我看一下嗎", spokenReference: (text: string) => spoken.resolve(text) })
  const out = JSON.parse((await runCopilotTool("explain_session_reply", '{"session_id":"%2"}', deps)).output)
  assert.equal(out.error, undefined, JSON.stringify(out))
  assert.equal(out.reply, "Three findings, and a question at the end.")
})

test("a reply over its budget keeps its beginning and the question it ends on", async () => {
  const diagnosis = "Root cause found.\n" + "y".repeat(REPLY_CHARS * 2) + "\nShall I open a fix branch?"
  const { deps } = fakeMachine({}, { transcripts: { "%2": { entries: [{ role: "assistant", text: diagnosis }] } } })
  const out = JSON.parse((await runCopilotTool("explain_session_reply", '{"session_id":"%2"}', deps)).output)
  assert.equal(out.reply_truncated, true)
  assert.ok(out.reply.startsWith("Root cause found."))
  assert.ok(out.reply.endsWith("Shall I open a fix branch?"))
  assert.ok(out.reply.length <= REPLY_CHARS + 3)
})

test("explain_session_reply says so when a Session has no reply to explain", async () => {
  const { deps } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("explain_session_reply", '{"session_id":"%7"}', deps)).output)
  assert.match(out.error ?? out.note, /讀不到|無法讀取/)
})


import { menuFingerprint } from "../session/fingerprint.ts"

test("a chosen option is pressed with the fingerprint of the question it answers", async () => {
  const { deps, calls } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("answer_session_question", JSON.stringify({session_id:"%7",session_label:"Fix the flaky test",choice:"1",expected_question:menuFingerprint(ROWS[2].menu as never)}), deps)).output)
  assert.equal(out.answered, true)
  assert.equal(out.chose, "1. Yes")
  const press = calls.at(-1)!
  assert.equal(press.path, "/v1/sessions/%257/key")
  const sent = JSON.parse(String(press.init?.body))
  const menu = ROWS.find((r) => r.id === "%7")!.menu
  assert.deepEqual(sent, { key: "1", expect: menuFingerprint(menu as never) })
  assert.equal((press.init?.headers as Record<string, string>)["X-Clawdline-Unopened-Read"], "1")
})

test("a choice that names no single option presses nothing", async () => {
  const { deps, calls } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("answer_session_question", '{"session_id":"%7","session_label":"Fix the flaky test","choice":"maybe"}', deps)).output)
  assert.match(out.error, /1\. Yes、2\. No/)
  assert.equal(calls.some((c) => c.path.endsWith("/key")), false)
  const idle = JSON.parse((await runCopilotTool("answer_session_question", '{"session_id":"%2","session_label":"Prepare screenshots","choice":"1"}', deps)).output)
  assert.match(idle.error, /沒有在等問題的答案/)
})

test("get_call_status answers how long the call has lasted and what it has cost", async () => {
  const { deps } = fakeMachine({})
  Object.assign(deps, { callStatus: () => ({ engine: "live", model: "gpt-live-1", seconds: 125.4, usd: 0.10456, priced: true }) })
  const out = JSON.parse((await runCopilotTool("get_call_status", "{}", deps)).output)
  assert.equal(out.engine, "GPT-Live")
  assert.equal(out.duration_seconds, 125)
  assert.equal(out.minutes, 2)
  assert.equal(out.and_seconds, 5)
  assert.equal(out.cost_usd, 0.1046)
  assert.equal(out.cost_is_a_floor, undefined)
  const none = JSON.parse((await runCopilotTool("get_call_status", "{}", fakeMachine({}).deps)).output)
  assert.ok(none.error, "a screen without the call's state says so instead of inventing figures")
})

test("end_call delegates to the active call without reading the transcript", async () => {
  let ended = 0
  const { deps } = fakeMachine({})
  const unavailable = JSON.parse((await runCopilotTool("end_call", "{}", deps)).output)
  assert.ok(unavailable.error)
  deps.endCall = () => { ended++ }
  deps.heard = () => assert.fail("hangup should not read the transcript")
  const ending = JSON.parse((await runCopilotTool("end_call", "{}", deps)).output)
  assert.equal(ending.ending, true)
  assert.equal(ended, 1)
})

test("spoken choices find their option", () => {
  const choices = [{ n: 1, label: "Yes" }, { n: 2, label: "No, and tell Claude what to do differently" }]
  assert.equal((choiceOf(choices, "第一個") as { n: number }).n, 1)
  assert.equal((choiceOf(choices, "2") as { n: number }).n, 2)
  assert.equal((choiceOf(choices, "yes") as { n: number }).n, 1)
  assert.equal((choiceOf(choices, "tell claude") as { n: number }).n, 2)
  assert.equal((choiceOf(choices, "2. No, and tell Claude what to do differently") as { n: number }).n, 2, "an option as it is listed")
  assert.ok("error" in choiceOf(choices, "1. No, and tell Claude what to do differently"), "a number and a label that disagree")
  assert.ok("error" in choiceOf(choices, "3"))
})

test("a Session's notes are read for the person, without resolved, withdrawn or secret ones", async () => {
  const { deps, calls } = fakeMachine({}, { notes: { ok: true, pruned_resolved: 0, rows: [
    { id: "n1", kind: "answer", source_label: "Fix the flaky test", title: "Choose a date", summary: "One release date needs your choice.",
      action: "Choose a date.", reason: "Only you can choose it.", options: [{ label: "Tuesday", draft: "Tuesday works." }, { label: "Wednesday", draft: "Wednesday works." }],
      resolved_at: null },
    { id: "n2", kind: "read", title: "Old", summary: "", action: "", reason: "", options: [], resolved_at: 1 },
    { id: "n3", kind: "secret", title: "API key", summary: "", action: "", reason: "", options: [], resolved_at: null },
    { id: "n4", kind: "read", title: "Withdrawn", summary: "", action: "", reason: "", options: [], resolved_at: null, withdrawn: true },
  ] } })
  const out = JSON.parse((await runCopilotTool("get_session_notes", "{}", deps)).output)
  assert.deepEqual(calls.at(-1)?.path, "/v1/work/v2/human-interventions/conversation%3Aconversation-of-the-flaky-test")
  assert.equal(out.sessions.length, 1)
  assert.deepEqual(out.sessions[0].notes.map((n: { title: string }) => n.title), ["Choose a date"])
  assert.deepEqual(out.sessions[0].notes[0].replies, ["Tuesday", "Wednesday"])
  const list = JSON.parse((await runCopilotTool("list_sessions", "{}", deps)).output)
  assert.equal(list.needs_you[0].notes, 2)
  assert.deepEqual(list.needs_you[0].options, ["1. Yes", "2. No"])
})

test("a busy Session's row says its goal, its last two deliveries and its newest reply", () => {
  const p = progressOf([
    { role: "user", text: "Make the login test pass." },
    { role: "tool", text: 'clawdline session report --summary "First fix pushed."' },
    { role: "tool", text: 'clawdline session report --summary "Twenty runs pass."' },
    { role: "user", text: "<clawdline-notice>{}</clawdline-notice>" },
    { role: "user", text: "Now push it to main." },
    { role: "tool", text: "clawdline session report --summary 'Pushed to main.'" },
    { role: "assistant", text: "Pushed; watching CI." },
  ])
  assert.deepEqual(p, { latest: "Pushed; watching CI.", goal: "Now push it to main.", recent: ["Twenty runs pass.", "Pushed to main."] })
})

test("a call speaks at the machine's speed, a little slower than OpenAI's unless set", () => {
  const speedOf = (speed?: string) => (sessionUpdateEvent("", { speed }) as { session: { audio: { output: { speed: number } } } }).session.audio.output.speed
  assert.equal(speedOf(undefined), 0.9)
  assert.equal(speedOf("0.8"), 0.8)
  assert.equal(speedOf("3"), 0.9)
})

test("short answers are the machine's switch, on unless it says off", () => {
  const text = (brief?: boolean) => (sessionUpdateEvent("", { brief }) as { session: { instructions: string } }).session.instructions
  assert.ok(text(undefined).includes(BRIEF_RULE) && !text(undefined).includes(LONG_RULE))
  assert.ok(text(false).includes(LONG_RULE) && !text(false).includes(BRIEF_RULE))
  assert.match(text(false), /不受三句限制/, "the report exception stays either way")
})

test("the copilot speaks the language the console is shown in", () => {
  const english = (sessionUpdateEvent("", { language: "en" }) as { session: { instructions: string } }).session.instructions
  assert.match(english, /全程用英文（en）說話/)
  assert.doesNotMatch(english, /全程台灣繁體中文/)
  // Chinese, and a console whose language is not known, keep the words as they were.
  assert.equal(instructionsFor(true, "zh-Hant"), instructionsFor(true))
  assert.match(instructionsFor(true), /全程台灣繁體中文/)
  // The short-answer setting still applies in another language.
  assert.ok(instructionsFor(false, "en").includes(LONG_RULE))
})

test("slower and faster move one step and stop at the ends", () => {
  assert.equal(nextSpeed("0.9", "slower"), "0.8")
  assert.equal(nextSpeed("0.8", "slower"), "0.8")
  assert.equal(nextSpeed("1.0", "faster"), "1.1")
  assert.equal(nextSpeed("1.1", "faster"), "1.1")
  assert.equal(nextSpeed("0.8", "normal"), "1.0")
  assert.equal(nextSpeed("0.9", "1.1"), "1.1")
  assert.equal(nextSpeed("0.9", "2.0"), "0.9")
})

test("asked in the call, the copilot changes its speed and length and keeps them for the next call", async () => {
  const { deps } = fakeMachine({})
  let delivery = { speed: "0.9", brief: true }
  const changes: unknown[] = []
  deps.delivery = () => delivery
  deps.adjust = async (change) => { changes.push(change); delivery = { ...delivery, ...change }; return { saved: true } }
  assert.deepEqual(JSON.parse((await runCopilotTool("set_speaking_speed", '{"speed":"slower"}', deps)).output), { speed: "0.8", changed: true, saved_for_next_calls: true })
  assert.match(JSON.parse((await runCopilotTool("set_speaking_speed", '{"speed":"slower"}', deps)).output).note, /最慢/)
  assert.deepEqual(JSON.parse((await runCopilotTool("set_answer_length", '{"brief":false}', deps)).output), { brief: false, saved_for_next_calls: true })
  assert.deepEqual(changes, [{ speed: "0.8" }, { brief: false }], "a step that changes nothing is not sent")
})

test("an in-call change sends the instructions and speed, never the voice", () => {
  const ev = adjustEvent("", { speed: "0.8", brief: false, voice: "cedar" }) as { session: Record<string, any> }
  assert.equal(ev.session.type, "realtime")
  assert.equal(ev.session.audio.output.speed, 0.8)
  assert.equal("voice" in ev.session.audio.output, false)
  assert.ok(ev.session.instructions.includes(LONG_RULE))
  assert.equal("tools" in ev.session, false)
})

test("a Live speed result describes a pacing request rather than promising a measured multiplier", async () => {
  const { deps } = fakeMachine({})
  deps.delivery = () => ({ speed: '0.9', brief: true })
  deps.adjust = async () => ({ saved: true })
  deps.callStatus = () => ({ engine: 'live', model: 'gpt-live-1', seconds: 10, usd: 0, priced: true })
  const answer = await runCopilotTool('set_speaking_speed', '{"speed":"faster"}', deps)
  const result = JSON.parse(answer.output)
  assert.equal(result.speed, '1.0')
  assert.equal(result.saved_for_next_calls, true)
  assert.match(result.note, /not an exact playback multiplier/)
  assert.ok(!answer.logs.some(log => /倍|×/.test(log.text)))
})

test("times are said in words a person uses, never as a count of minutes", () => {
  const zone = "Asia/Taipei"
  const now = Date.UTC(2026, 10, 12, 6, 0, 0) / 1000 // 14:00 in Taipei
  assert.equal(whenPhrase(now - 30, now, zone), "剛剛")
  assert.equal(whenPhrase(now - 12 * 60, now, zone), "12 分鐘前")
  assert.equal(whenPhrase(now - 3 * 3600, now, zone), "3 小時前")
  assert.equal(whenPhrase(Date.UTC(2026, 10, 11, 10, 20) / 1000, now, zone), "昨天 18:20")
  assert.equal(whenPhrase(Date.UTC(2026, 10, 9, 6, 30) / 1000, now, zone), "11/9 14:30")
  assert.equal(durationPhrase(25 * 60), "25 分鐘")
  assert.equal(durationPhrase(80 * 60), "1 小時 20 分")
  assert.equal(durationPhrase(2 * 86400 + 3 * 3600), "2 天 3 小時")
})

test("a finished Session is closed on request, never forced, at the reading that said it was safe", async () => {
  const { deps, calls } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("close_session", '{"session_id":"%2","session_label":"Prepare screenshots"}', deps)).output)
  assert.deepEqual(out, { closed: true, label: "Prepare screenshots" })
  const close = calls.at(-1)!
  assert.equal(close.path, "/v1/sessions/%252/close")
  assert.deepEqual(JSON.parse(String(close.init?.body)), { force: false, expected_closeability_version: "cl1_abc" })
  assert.equal((close.init?.headers as Record<string, string>)["X-Clawdline-Unopened-Read"], "1")
})

test("a Session that cannot close safely is asked about again, and closed with force only once the person says so", async () => {
  const { deps, calls } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("close_session", '{"session_id":"%9","session_label":"Fix the login test"}', deps)).output)
  assert.match(out.error, /cannot be closed safely yet because it is still working/)
  assert.match(out.error, /Do you want to close it anyway/)
  assert.equal(out.needs_confirmation, true)
  assert.equal(calls.some((c) => c.path.endsWith("/close")), false)

  const forced = JSON.parse((await runCopilotTool("close_session", '{"session_id":"%9","session_label":"Fix the login test","force_confirmed":true,"closeability_version":"cl1_def"}', deps)).output)
  assert.deepEqual(forced, { closed: true, label: "Fix the login test", forced: true })
  const close = calls.at(-1)!
  assert.equal(close.path, "/v1/sessions/%259/close")
  assert.deepEqual(JSON.parse(String(close.init?.body)), { force: true, expected_closeability_version: "cl1_def" })
})

test("a fleet close explains the named execution's blockers before sending a close", async () => {
  const { deps, calls } = fakeMachine({})
  const { closeability: _closeability, ...row } = ROWS[3]!
  const execution = "1".repeat(32)
  const id = "fleet:other-machine:%259"
  deps.fleet = async () => [{ machine: "other-machine", machineName: "Studio",
    row: { ...row, execution_generation: execution } }]
  let version = "cl1_first"
  let executionOnMachine = execution
  const fetch = deps.fetch
  deps.fetch = async (path, init) => {
    if (path === "/v1/sessions?look=%259") {
      calls.push({ path, init })
      return Response.json({ sessions: ["%9"], complete: true, row: { session: {
        ...row, execution_generation: executionOnMachine,
        closeability: { state: "blocked", version, reasons: [
          { code: "pending_landing_owned" }, { code: "session_todo_open" },
        ] },
      } } })
    }
    return fetch(path, init)
  }
  const close = async (more = {}) => JSON.parse((await runCopilotTool("close_session", JSON.stringify({
    session_id: id, session_label: row.label, ...more,
  }), deps)).output)

  const first = await close()
  assert.match(first.error, /delivery.*landed/)
  assert.match(first.error, /to-do/)
  assert.equal(first.needs_confirmation, true)
  assert.equal(first.closeability_version, "cl1_first")
  assert.equal(new Headers(calls[0]?.init?.headers).get("X-Clawdline-Unopened-Machine"), "other-machine")

  version = "cl1_second"
  const changed = await close({ force_confirmed: true, closeability_version: first.closeability_version })
  assert.equal(changed.needs_confirmation, true)
  assert.equal(changed.closeability_version, "cl1_second")
  assert.equal(calls.some(c => c.path.endsWith("/close")), false)

  executionOnMachine = "2".repeat(32)
  const replaced = await close({ force_confirmed: true, closeability_version: changed.closeability_version })
  assert.match(replaced.error, /execution changed/)
  assert.equal(replaced.needs_confirmation, undefined)
  assert.equal(calls.some(c => c.path.endsWith("/close")), false)

  executionOnMachine = execution
  assert.equal((await close({ force_confirmed: true, closeability_version: changed.closeability_version })).closed, true)
  assert.deepEqual(JSON.parse(String(calls.at(-1)?.init?.body)), { force: true, expected_closeability_version: "cl1_second" })
})

test("a fleet close with no verified closeability explains the failed read and sends no close", async () => {
  const { deps, calls } = fakeMachine({})
  deps.fleet = async () => [{ machine: "other-machine", machineName: "Studio",
    row: { id: "%9", label: "Fix the login test", execution_generation: "1".repeat(32) } }]
  for (const force_confirmed of [false, true]) {
    const out = JSON.parse((await runCopilotTool("close_session", JSON.stringify({
      session_id: "fleet:other-machine:%259", session_label: "Fix the login test", force_confirmed,
    }), deps)).output)
    assert.match(out.error, /Could not read.*closeability.*HTTP 404/)
    assert.equal(out.needs_confirmation, undefined)
  }
  assert.deepEqual(calls.map(c => c.path), ["/v1/sessions?look=%259", "/v1/sessions?look=%259"])
})

test("a local close refusal explains its flat reasons and detail", async () => {
  const { deps } = fakeMachine({})
  const fetch = deps.fetch
  let refusal = Response.json({
    error: "close_blocked", detail: "This Session still has unfinished work.",
    reasons: [{ code: "board_item_open" }],
  }, { status: 409 })
  deps.fetch = (path, init) => path.endsWith("/close") ? Promise.resolve(refusal) : fetch(path, init)
  const close = async () => JSON.parse((await runCopilotTool("close_session", JSON.stringify({
    session_id: "%2", session_label: "Prepare screenshots",
  }), deps)).output)
  assert.match((await close()).error, /unfinished Board item/)
  refusal = Response.json({ error: "close_not_proven", detail: "The Session changed since it was shown." }, { status: 409 })
  assert.match((await close()).error, /Session changed since it was shown/)
})

test("a Session the machine calls safe is never sent force, even when the copilot says it was confirmed", async () => {
  const { deps, calls } = fakeMachine({})
  await runCopilotTool("close_session", '{"session_id":"%2","session_label":"Prepare screenshots","force_confirmed":true}', deps)
  assert.equal(JSON.parse(String(calls.at(-1)!.init?.body)).force, false)
})

function focused(deps: ToolDeps, id?: string) {
  let focus = id
  deps.focus = { get: () => focus, set: (next) => { focus = next } }
  return () => focus
}

test("a write never goes to a Session named by its assistant or part of its name", async () => {
  const { deps, calls } = fakeMachine({})
  for (const name of ["codex", "flaky", "claude"]) {
    const out = JSON.parse((await runCopilotTool("send_message_to_session", JSON.stringify({ session_id: name, session_label: name, message: "hi" }), deps)).output)
    assert.match(out.error, /不是一個明確的 Session/, name)
    assert.ok(out.candidates.length > 0)
  }
  assert.equal(calls.some((c) => c.path.endsWith("/send")), false)
})

test("a write whose said name is another Session's is refused", async () => {
  const { deps, calls } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("send_message_to_session", '{"session_id":"%9","session_label":"Fix the flaky test","message":"push it"}', deps)).output)
  assert.match(out.error, /「Fix the flaky test」，但 id 對到的是「Fix the login test」/)
  assert.equal(calls.some((c) => c.path.endsWith("/send")), false)
})

test("a write goes to the Session under discussion unless the person confirmed a switch", async () => {
  const { deps, calls } = fakeMachine({ "%7": [{ pending: false, readable: true, text: "Push to main?" }] })
  const focus = focused(deps)
  await runCopilotTool("get_session_screen", '{"session_id":"%7"}', deps)
  assert.equal(focus(), "%7", "reading a Session puts it under discussion")
  const other = JSON.parse((await runCopilotTool("send_message_to_session", '{"session_id":"%9","session_label":"Fix the login test","message":"push it"}', deps)).output)
  assert.match(other.error, /目前在討論的不是「Fix the login test」/)
  assert.equal(calls.some((c) => c.path.endsWith("/send")), false)
  const same = JSON.parse((await runCopilotTool("send_message_to_session", '{"session_id":"%7","session_label":"Fix the flaky test","message":"push it"}', deps)).output)
  assert.equal(same.error, "session_asking", "the focused Session needs a menu answer, not pasted text")
  const switched = JSON.parse((await runCopilotTool("send_message_to_session", '{"session_id":"%9","session_label":"Fix the login test","message":"push it","switch_confirmed":true}', deps)).output)
  assert.equal(switched.sent_to, "Fix the login test")
  assert.equal(focus(), "%9", "the Session a message went to is now the one under discussion")
  assert.deepEqual(calls.filter((c) => c.path.endsWith("/send")).map((c) => c.path), ["/v1/sessions/%259/send"])
})

test("a kind with no Session is not said", () => {
  assert.equal(countSummary(4, [[0, "個等你回應"], [2, "個工作中"], [0, "個已完成"], [2, "個閒置"]]), "4 個 Session：2 個工作中、2 個閒置")
  assert.equal(countSummary(0, [[0, "個工作中"]]), "0 個 Session")
})

function startMachine() {
  const calls: { path: string; init?: RequestInit }[] = []
  const deps: ToolDeps = {
    async fetch(path, init) {
      calls.push({ path, init })
      if (path.startsWith("/v1/places?") || path === "/v1/places") return Response.json({
        places: [{ id: "p-clawdline", label: "clawdline" }, { id: "p-fantease", label: "fantease" }],
        assistants: [{ id: "claude", label: "Claude Code" }, { id: "codex", label: "Codex" }, { id: "grok", label: "Grok", installed: false }],
      })
      if (path === "/v1/settings/default-models") return Response.json({ codex_default_model: "gpt-6.1-sol", claude_default_model: null })
      if (path === "/v1/model-catalog") return Response.json({ agents: [
        { agent: "claude", models: [{ value: "claude-opus-5-5", name: "Opus" }], default_name: "", efforts: [], source: "native", observed_at: "", refreshing: false },
        { agent: "codex", models: [{ value: "gpt-6.1-sol", name: "Sol" }, { value: "gpt-6-luna", name: "Luna" }], default_name: "", efforts: ["high"], source: "agent", observed_at: "", refreshing: false },
      ] })
      if (/^\/v1\/places\/[^/]+\/start\//.test(path)) return Response.json({ id: "%77", backend: "tmux", assistant: "codex" })
      return new Response("", { status: 404 })
    },
    async sleep() {},
    newRequestID: () => "start-1",
  }
  return { deps, calls }
}

test("list_projects offers the machine's projects, its installed assistants and their models", async () => {
  const { deps } = startMachine()
  const out = JSON.parse((await runCopilotTool("list_projects", "{}", deps)).output)
  assert.deepEqual(out.projects, [{ id: "p-clawdline", label: "clawdline" }, { id: "p-fantease", label: "fantease" }])
  assert.deepEqual(out.assistants.map((a: { id: string }) => a.id), ["claude", "codex"], "an assistant not installed is not offered")
  assert.deepEqual(out.models.codex, { default: "gpt-6.1-sol", choices: ["gpt-6.1-sol", "gpt-6-luna"] })
})

test("start_session opens a Session in the confirmed project with the chosen assistant and model", async () => {
  const { deps, calls } = startMachine()
  let focus: string | undefined
  deps.focus = { get: () => focus, set: (id) => { focus = id } }
  const out = JSON.parse((await runCopilotTool("start_session", '{"project_id":"p-clawdline","project_label":"clawdline","assistant":"codex","model":"gpt-6-luna"}', deps)).output)
  assert.deepEqual(out, { started: true, project: "clawdline", assistant: "codex", model: "gpt-6-luna", session_id: "%77" })
  const start = calls.at(-1)!
  assert.equal(start.path, "/v1/places/p-clawdline/start/codex/gpt-6-luna")
  assert.equal((start.init?.headers as Record<string, string>)["Idempotency-Key"], "start-1")
  assert.equal(focus, "%77", "the new Session is the one under discussion")
  const plain = JSON.parse((await runCopilotTool("start_session", '{"project_id":"p-fantease","project_label":"fantease","assistant":"claude"}', deps)).output)
  assert.equal(plain.model, "預設")
  assert.equal(calls.at(-1)!.path, "/v1/places/p-fantease/start/claude")
})

test("start_session opens nothing when the said project is not the id's", async () => {
  const { deps, calls } = startMachine()
  const wrong = JSON.parse((await runCopilotTool("start_session", '{"project_id":"p-fantease","project_label":"clawdline","assistant":"codex"}', deps)).output)
  assert.match(wrong.error, /「clawdline」，但這個 id 是「fantease」/)
  const missing = JSON.parse((await runCopilotTool("start_session", '{"project_id":"p-nope","project_label":"nope","assistant":"codex"}', deps)).output)
  assert.match(missing.error, /沒有 id 為「p-nope」的專案/)
  assert.equal(calls.some((c) => /\/start\//.test(c.path)), false)
})

test("a page that answers no machines leaves the console's own", async () => {
  const { deps } = startMachine()
  const alone = JSON.parse((await runCopilotTool("list_machines", "{}", deps)).output)
  assert.deepEqual(alone.machines, [{ id: "", name: "這台機器", online: true, current: true }])
  assert.deepEqual(alone.current_machine.projects.map((p: { label: string }) => p.label), ["clawdline", "fantease"], "the first question can name real projects")
  deps.machines = async () => [{ id: "mac-a", name: "Studio", online: true, current: true }, { id: "linux-b", name: "Linux", online: true, current: false }]
  assert.equal(JSON.parse((await runCopilotTool("list_machines", "{}", deps)).output).machines.length, 2)
})

test("a just-started Session is waited for before it is opened", async () => {
  let reads = 0
  const deps: ToolDeps = {
    async fetch(path) {
      if (path === "/v1/sessions") { reads++; return Response.json({ sessions: reads < 3 ? ROWS : [...ROWS, { id: "%77", label: "New one", state: "working" }] }) }
      return new Response("", { status: 404 })
    },
    async sleep() {},
    openSession: async () => true,
  }
  const out = JSON.parse((await runCopilotTool("open_session", '{"session_id":"%77"}', deps)).output)
  assert.equal(out.opened, true)
  assert.equal(out.label, "New one")
  assert.equal(reads, 4, "three until it appears, then the status read after opening")
})

test("a copilot-session refusal is read in the Cloud seam's flat spelling and the machine's nested one", () => {
  assert.deepEqual(copilotRefusal({ error: "cloud_machine_unsupported", detail: "copilot-session", route: "/v1/voice/copilot-session" }, 501), { code: "cloud_machine_unsupported", message: "copilot-session" })
  assert.deepEqual(copilotRefusal({ error: "copilot_key_missing", detail: "copilot_key_missing" }, 412), { code: "copilot_key_missing", message: "" })
  assert.deepEqual(copilotRefusal({ error: { code: "copilot_key_missing", message: "no key" } }, 412), { code: "copilot_key_missing", message: "no key" })
  assert.deepEqual(copilotRefusal(null, 501), { code: "HTTP 501", message: "" })
})

test("a Session described in words is the copilot's to pick: it gets every Session, never a guess", () => {
  const row = (id: string, label: string) => ({ id, label, assistant: "claude", state: "idle", work_state: "" })
  const rows = [row("%7", "[Task] Foyer \u6bcf\u65e5 TimeTree \u65e5\u7a0b\u6574\u7406"), row("%2", "Clawdline voice copilot")]
  const byID = resolveSession(rows, "%7")
  assert.ok("row" in byID && byID.row.id === "%7")
  const byName = resolveSession(rows, "clawdline voice copilot")
  assert.ok("row" in byName && byName.row.id === "%2")
  for (const said of ["TimeTree \u76f8\u95dc\u7684", "Time Tree", "copilot"]) {
    const found = resolveSession(rows, said)
    assert.ok("error" in found, said)
    assert.deepEqual(found.candidates?.map((c) => c.id), ["%7", "%2"], said)
  }
  assert.match(COPILOT_INSTRUCTIONS, /用描述的方式說 Session/)
})

test("a send the person already confirmed, or said whole, is not asked about again", () => {
  assert.match(COPILOT_INSTRUCTIONS, /同一件事只確認一次/)
  assert.match(COPILOT_INSTRUCTIONS, /就直接送，不要再問/)
})

test("the copilot keeps its content but drops the opening and the closing pleasantries", () => {
  assert.match(COPILOT_INSTRUCTIONS, /第一句就是內容，最後一個重點講完就停/)
  assert.match(COPILOT_INSTRUCTIONS, /不要收尾/)
  assert.match(COPILOT_INSTRUCTIONS, /絕對不可以講完總數就結束/)
})

test("the copilot speaks as a secretary reporting in person, not as a list or a help desk", () => {
  assert.match(COPILOT_INSTRUCTIONS, /私人秘書/)
  assert.match(COPILOT_INSTRUCTIONS, /不要客服腔/)
})

test("idle and done Sessions are listed with a warning that their content was not read", async () => {
  const { deps } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("list_sessions", "{}", deps)).output)
  assert.ok(out.idle.length > 0)
  assert.equal(out.content_not_read, CONTENT_NOT_READ)
})

test("an opened Session comes with what it did and what is left, for the copilot to tell", async () => {
  const { deps } = fakeMachine({}, { transcripts: { "%2": { entries: [
    { role: "user", text: "Take the six feature screenshots." },
    { role: "assistant", text: "Four are taken; the dark-mode pair is left." },
  ] } } })
  deps.openSession = async () => true
  const out = JSON.parse((await runCopilotTool("open_session", '{"session_id":"%2"}', deps)).output)
  assert.equal(out.status.label, "Prepare screenshots")
  assert.deepEqual(out.status.requests, ["Take the six feature screenshots."])
  assert.match(out.status.last_reply, /dark-mode pair is left/)
  assert.match(COPILOT_INSTRUCTIONS, /進度和卡點/)
})

const SNIPPETS = [
  { id: "s1", title: "Run the checks", body: "Run tools/check.sh and report.", scope: "global" },
  { id: "p1", title: "Daily release", body: "Run the release checklist.", scope: "playbook" },
  { id: "c1", title: "Steward only", body: "x", scope: "clawdfather" },
]

test("list_snippets names a Session's Snippets and Playbooks apart, without Clawdfather's own", async () => {
  const { deps, calls } = fakeMachine({}, { snippets: SNIPPETS })
  const out = JSON.parse((await runCopilotTool("list_snippets", '{"session_id":"%2"}', deps)).output)
  assert.deepEqual(out.snippets, [{ name: "Run the checks", preview: "Run tools/check.sh and report." }])
  assert.deepEqual(out.playbooks, [{ name: "Daily release", preview: "Run the release checklist." }])
  assert.equal(calls.at(-1)!.path, "/v1/snippets?session=%252")
})

test("a Snippet runs as a message to the Session under discussion; a Playbook starts through the page's sheet", async () => {
  const { deps, calls } = fakeMachine({}, { snippets: SNIPPETS })
  const asked: unknown[] = []
  deps.snippets = async (id, request) => { asked.push([id, request]); return "started" }
  const snip = JSON.parse((await runCopilotTool("run_snippet", '{"session_id":"%2","session_label":"Prepare screenshots","name":"Run the checks"}', deps)).output)
  assert.equal(snip.ran, true)
  const send = calls.find((c) => c.path.endsWith("/send"))!
  assert.deepEqual(JSON.parse(String(send.init?.body)), { text: "Run tools/check.sh and report." })
  const play = JSON.parse((await runCopilotTool("run_snippet", '{"session_id":"%2","session_label":"Prepare screenshots","name":"daily release"}', deps)).output)
  assert.equal(play.kind, "playbook")
  assert.deepEqual(asked, [["%2", { tab: "playbook", playbook: "p1", start: true }]])
})

test("a Snippet or Playbook named loosely runs nothing and hands back every name", async () => {
  const { deps, calls } = fakeMachine({}, { snippets: SNIPPETS })
  deps.snippets = async () => { throw new Error("must not be asked") }
  const out = JSON.parse((await runCopilotTool("run_snippet", '{"session_id":"%2","session_label":"Prepare screenshots","name":"release"}', deps)).output)
  assert.match(out.error, /沒有執行/)
  assert.deepEqual(out.names.map((n: { name: string }) => n.name), ["Run the checks", "Daily release"])
  assert.equal(calls.some((c) => c.path.endsWith("/send")), false)
})

test("a Playbook the sheet would not start says why", async () => {
  const { deps } = fakeMachine({}, { snippets: SNIPPETS })
  deps.snippets = async () => "already_running"
  const out = JSON.parse((await runCopilotTool("run_snippet", '{"session_id":"%2","session_label":"Prepare screenshots","name":"Daily release"}', deps)).output)
  assert.match(out.error, /已經有一個 Playbook 在跑/)
})

test("a read follows the Decision API on the sentence the person said, over the copilot's own pick", async () => {
  const { deps } = fakeMachine({ "%9": [{ pending: false, readable: true, text: "login test" }], "%7": [{ pending: false, readable: true, text: "flaky" }] })
  const asked: string[] = []
  deps.heard = () => "the login one, how is it"
  deps.decide = async (said) => { asked.push(said); return { id: "%9" } }
  const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"%7","said":"Fix the flaky test"}', deps)).output)
  assert.equal(out.session_id, "%9")
  assert.deepEqual(asked, ["the login one, how is it"], "the transcribed sentence is judged, not the copilot's paraphrase")
})

test("a sentence that points nowhere, a refused decision, or an unknown id leave the copilot's choice standing", async () => {
  const { deps } = fakeMachine({ "%7": [{ pending: false, readable: true, text: "flaky" }] })
  deps.heard = () => "and that one?"
  for (const decide of [async () => ({ candidates: [] }), async () => { throw new Error("copilot_key_missing") }, async () => ({ id: "%44" })]) {
    deps.decide = decide
    const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"%7","said":"it"}', deps)).output)
    assert.equal(out.session_id, "%7")
  }
})

test("a follow-up that names its Session only by a pronoun stays on the copilot's Session", async () => {
  // 2026-11-13: in one call about one Session, 「請問他說的修正法」 was judged
  // by its word 「修正」 and answered from another Session whose delivery said 已修正.
  const { deps } = fakeMachine({ "%9": [{ pending: false, readable: true, text: "keyboard fix" }], "%7": [{ pending: false, readable: true, text: "voice recap" }] })
  deps.decide = async () => ({ id: "%9" })
  for (const heard of ["請問他說的修正法", "它建議怎麼改", "我這個Session他最後的結論是什麼", "what did it suggest?"]) {
    deps.heard = () => heard
    const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"%7","said":"Fix the flaky test"}', deps)).output)
    assert.equal(out.session_id, "%7", heard)
  }
  // 「其他」 and 「他們」 are not the Session being talked about.
  deps.heard = () => "其他的登入測試呢"
  const other = (await runCopilotTool("get_session_screen", '{"session_id":"%7","said":"Fix the flaky test"}', deps)).output
  assert.equal(JSON.parse(other).session_id, "%9", other)
})

test('latest-result follow-ups read the focused Session and its newest original reply', async () => {
  const { deps, calls } = fakeMachine({}, { transcripts: {
    '%2': { entries: [{role:'user',text:'Check the capture size'}, {role:'assistant',text:'The newest capture is six megabytes.'}] },
    '%9': { entries: [{role:'assistant',text:'The login test passed.'}] },
  } })
  let focus = '%2'
  const decisions: {heard:string; current?:string}[] = []
  deps.focus = { get: () => focus, set: id => { focus = id } }
  deps.decide = async (heard, _rows, current) => { decisions.push({heard,current}); return {id:'%9'} }
  deps.analyzeQuestion = async () => assert.fail('the latest original reply needs no additional analysis')
  const read = async (heard: string, session = '%2', analyze = false) => {
    deps.heard = () => heard
    return JSON.parse((await runCopilotTool('explain_session_reply', JSON.stringify({
      session_id: session, analyze, replies: analyze ? 3 : 1,
    }), deps)).output)
  }

  for (const [heard, id, analysis] of [
    ['幫我看看他最新的分析結果跟數據', '%2', true],
    ['好，好了嗎？', '%2', false],
    ['請看他最新的訊息', '%9', true],
    ['那最新的訊息呢？', '%9', true],
    ["What's its latest reply?", '%9', true],
  ] as const) {
    const answer = await read(heard, id, analysis)
    assert.equal(answer.session_id, '%2', heard)
    assert.equal(answer.reply, 'The newest capture is six megabytes.')
    assert.equal(answer.replies.length, 1)
  }
  assert.deepEqual(decisions, [])
  assert.equal(focus, '%2')
  assert.deepEqual(calls.filter(c => c.path.startsWith('/v1/transcript')).map(c => c.path), Array(5).fill('/v1/transcript?session=%252'))
  assert.equal((await read('其他的登入測試呢')).session_id, '%9')
  assert.deepEqual(decisions, [{heard:'其他的登入測試呢',current:'%2'}])
  assert.equal((await read('Fix the login test 最新的訊息')).session_id, '%9')
  assert.equal(decisions.length, 1, 'a different full name spoken by the person selects that Session directly')
  deps.analyzeQuestion = async (row, _question, replies) => {
    assert.equal(row.id, '%9')
    assert.equal(replies, 3)
    return {analysis:{answer:'Comparison across replies.'}}
  }
  assert.equal((await read('請比較他最新的回覆和前兩則', '%9', true)).analysis.answer, 'Comparison across replies.')
})

test("「我這個 Session」 is the Session on screen, read by the program, never decided by a model", async () => {
  const { deps } = fakeMachine({ "%9": [{ pending: false, readable: true, text: "login" }, { pending: false, readable: true, text: "login" }], "%7": [{ pending: false, readable: true, text: "flaky" }] })
  deps.decide = async () => assert.fail("where the person is is not a model's guess")
  deps.screen = () => ({ ids: ["%9"] })
  for (const heard of ["我這個Session他最後的結論是什麼", "我現在所在的這個 Session 在做什麼", "what is this session doing?"]) {
    deps.heard = () => heard
    const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"%7","said":"Fix the flaky test"}', deps)).output)
    assert.equal(out.session_id, "%9", heard)
  }
})

test("a pronoun follow-up is the Session the call is talking about, whatever id the copilot passed", async () => {
  const { deps } = fakeMachine({ "%9": [{ pending: false, readable: true, text: "voice recap" }] })
  deps.decide = async () => assert.fail("a pronoun is not a model's guess")
  let focus: string | undefined = "%9"
  deps.focus = { get: () => focus, set: (id) => { focus = id } }
  deps.heard = () => "請問他說的修正法"
  const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"%7","said":"Fix the flaky test"}', deps)).output)
  assert.equal(out.session_id, "%9")
})

test("the Decision API is told which Session the copilot is already talking about", async () => {
  const { deps } = fakeMachine({ "%9": [{ pending: false, readable: true, text: "login" }], "%7": [{ pending: false, readable: true, text: "flaky" }] })
  const told: (string | undefined)[] = []
  deps.heard = () => "那修正方法呢"
  deps.decide = async (_said, _sessions, current) => { told.push(current); return {} }
  await runCopilotTool("get_session_screen", '{"session_id":"%7","said":"Fix the flaky test"}', deps)
  deps.heard = () => "the login one"
  await runCopilotTool("get_session_screen", '{"session_id":"the login one","said":"the login one"}', deps)
  assert.deepEqual(told, ["%7", undefined])
})

test("a lone candidate is the Session; two are put to the person", async () => {
  const { deps } = fakeMachine({ "%9": [{ pending: false, readable: true, text: "login" }] })
  deps.heard = () => "the test one"
  deps.decide = async () => ({ candidates: ["%9"] })
  assert.equal(JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"the test one","said":"the test one"}', deps)).output).session_id, "%9")
  deps.decide = async () => ({ candidates: ["%7", "%9"] })
  const two = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"the test one","said":"the test one"}', deps)).output)
  assert.match(two.error, /問使用者是哪一個/)
  assert.deepEqual(two.candidates.map((c: { id: string }) => c.id), ["%7", "%9"])
})

test("only an action the machine confirmed becomes a notice, never a refusal or a read", () => {
  assert.deepEqual(actionNotice("send_message_to_session", JSON.stringify({ success: true, sent_to: "Prepare screenshots" })), { key: "copilotDidSend", params: { label: "Prepare screenshots" } })
  assert.deepEqual(actionNotice("close_session", JSON.stringify({ closed: true, label: "Fix the login test", forced: true })), { key: "copilotDidClose", params: { label: "Fix the login test" } })
  assert.deepEqual(actionNotice("run_snippet", JSON.stringify({ ran: true, kind: "playbook", name: "Daily release", session: "Prepare screenshots" })), { key: "copilotDidRun", params: { label: "Prepare screenshots", name: "Daily release" } })
  assert.equal(actionNotice("send_message_to_session", JSON.stringify({ error: "送到「x」失敗 (HTTP 409)" })), null)
  assert.equal(actionNotice("get_session_summary", JSON.stringify({ label: "x" })), null)
  assert.equal(actionNotice("send_message_to_session", "not json"), null)
})

test("saying a message was sent without the machine confirming a send is caught; asking first is not", () => {
  const none = new Set<never>()
  assert.deepEqual(unbackedClaims("好，已經幫你送過去了。", none), ["send"])
  assert.deepEqual(unbackedClaims("訊息送出去了，它應該很快會回。", none), ["send"])
  assert.deepEqual(unbackedClaims("我已經關閉「準備功能截圖」。", none), ["close"])
  assert.deepEqual(unbackedClaims("送到「準備功能截圖」了。", none), ["send"])
  assert.deepEqual(unbackedClaims("它已經發布了藏王樹冰心得，也已經傳到正式站。", none), [], "a Session's own work in the third person")
  assert.deepEqual(unbackedClaims("它已經關掉舊的服務，現在閒置。", none), [])
  assert.deepEqual(unbackedClaims("要送到「準備功能截圖」：先跑測試，對嗎？", none), [], "a confirmation question claims nothing")
  assert.deepEqual(unbackedClaims("它最後完成的是發布文章，測試都通過了。", none), [], "a Session's own work is not the copilot's action")
  assert.deepEqual(unbackedClaims("已經幫你送過去了。", new Set(["send"] as const)), [], "a confirmed send backs the words")
})

test("a tool call is traced by its name, the Session it named, whether it answered, and its time", () => {
  assert.deepEqual(toolTrace("get_session_summary", JSON.stringify({ session_id: "%2", label: "Prepare screenshots" }), 812.4), { name: "get_session_summary", target: "Prepare screenshots", ok: true, ms: 812, outcome: "done" })
  assert.deepEqual(toolTrace("open_session", JSON.stringify({ opened: true, label: "x", status: { label: "x" } }), 5), { name: "open_session", target: "x", ok: true, ms: 5, outcome: "done" })
  assert.deepEqual(toolTrace("send_message_to_session", JSON.stringify({ error: "refused" }), 40), { name: "send_message_to_session", ok: false, ms: 40, outcome: "failed" })
  assert.equal(toolTrace("list_sessions", "not json", 1).ok, false)
})

test("a microphone that does not open is said by its reason, not by the browser's sentence", () => {
  assert.equal(microphoneProblem("NotAllowedError"), "copilotMicDenied")
  assert.equal(microphoneProblem("NotFoundError"), "copilotMicMissing")
  assert.equal(microphoneProblem("NotReadableError"), "copilotMicBusy")
  assert.equal(microphoneProblem("SecurityError"), "copilotMicUnavailable")
  assert.equal(microphoneProblem("WeirdError"), "copilotMicFailed")
})

test("a question about several Sessions has every one read, and its tool is not marked failed", async () => {
  const { deps } = fakeMachine({ "%7": [{ pending: false, readable: true, text: "a" }], "%9": [{ pending: false, readable: true, text: "b" }] })
  deps.heard = () => "what did the test ones do"
  deps.decide = async () => ({ candidates: ["%7", "%9"], many: true })
  const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"tests","said":"the test ones"}', deps)).output)
  assert.match(out.error, /不要問他要哪一個/)
  assert.equal(toolTrace("get_session_screen", JSON.stringify(out), 10).outcome, "many")
  // Each one read by its id is read, not sent back into the same question.
  const one = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"%9","said":"the test ones"}', deps)).output)
  assert.equal(one.session_id, "%9")
  assert.equal(toolTrace("get_session_summary", JSON.stringify({ error: "可能是", candidates: [{ id: "%7" }] }), 1).outcome, "asked")
})

test("a group summary reads the working, the idle, or all Sessions, newest activity first", async () => {
  const { deps } = fakeMachine({}, { transcripts: {
    "%7": { entries: [{ role: "user", text: "fix the flaky test" }, { role: "assistant", text: "Twenty runs pass now." }] },
    "%2": { entries: [{ role: "assistant", text: "All six screenshots are taken." }] },
  } })
  deps.now = () => 1_000_600
  const working = JSON.parse((await runCopilotTool("get_sessions_summary", '{"which":"working"}', deps)).output)
  assert.ok(working.sessions.every((s: { state: string }) => s.state === "working" || s.state === "needs_you"))
  const idle = JSON.parse((await runCopilotTool("get_sessions_summary", '{"which":"idle","idle_scope":"all"}', deps)).output)
  assert.ok(idle.sessions.length > 0 && idle.sessions.every((s: { state: string }) => s.state !== "working" && s.state !== "needs_you"))
  const all = JSON.parse((await runCopilotTool("get_sessions_summary", '{"which":"all"}', deps)).output)
  assert.equal(all.count, working.count + idle.count)
})

test("a call placed from a Session keeps its exact target without directing the model to improvise an opening", () => {
  const origin = { id: "%7", label: "Landing page" }
  const placed = (sessionUpdateEvent("", { origin }) as { session: { instructions: string; tools: { name: string }[] } }).session
  assert.match(placed.instructions, /Session「Landing page」/)
  assert.match(placed.instructions, /session_id 是 %7/)
  assert.match(placed.instructions, /不要自行打招呼/)
  assert.match(placed.instructions, /依實際工具結果回答/)
  // A call from the Session list says nothing of a Session.
  assert.doesNotMatch((sessionUpdateEvent("", {}) as { session: { instructions: string } }).session.instructions, /打來的/)
})

test("a Session's goal is told as the person's request to it, not as words about the person", () => {
  assert.match(COPILOT_INSTRUCTIONS, /goal 是使用者最近交代那個 Session 的原話/)
  assert.match(COPILOT_INSTRUCTIONS, /不要把不同 Session 的內容混在一起/)
})

test("on a page showing every machine, every machine's Sessions are read, each at its own machine", async () => {
  const fleet = [
    { machine: "m-mac", machineName: "Studio", row: { id: "%2", label: "Prepare screenshots", state: "idle", assistant: "codex" } },
    { machine: "m-linux", machineName: "Build box", row: { id: "%2", label: "Content review", state: "working", assistant: "claude" } },
  ]
  const rows = fleetRowsOf(fleet)
  assert.deepEqual(rows.map((r) => [r.id, r.session, r.machine, r.label]), [
    ["fleet:m-mac:%252", "%2", "m-mac", "Prepare screenshots（Studio）"],
    ["fleet:m-linux:%252", "%2", "m-linux", "Content review（Build box）"],
  ], "two machines' %2 stay two Sessions, each named with its machine")
  const seen: { path: string; machine?: string }[] = []
  const deps: ToolDeps = {
    async fetch(path, init) {
      seen.push({ path, machine: (init?.headers as Record<string, string> | undefined)?.["X-Clawdline-Unopened-Machine"] })
      if (path.startsWith("/v1/transcript?")) return Response.json({ entries: [{ role: "assistant", text: "Reviewing the second page." }] })
      return new Response("", { status: 404 })
    },
    async sleep() {},
    fleet: async () => fleet,
  }
  const out = JSON.parse((await runCopilotTool("get_session_summary", '{"session_id":"fleet:m-linux:%252","said":"the review one"}', deps)).output)
  assert.equal(out.label, "Content review（Build box）")
  assert.deepEqual(seen.filter((s) => s.path.startsWith("/v1/transcript")).map((s) => [s.path, s.machine]), [["/v1/transcript?session=%252", "m-linux"]])
  assert.equal(seen.some((s) => s.path === "/v1/sessions"), false, "the reading machine's list is not what is read")
  const list = JSON.parse((await runCopilotTool("get_sessions_summary", '{"which":"all"}', deps)).output)
  assert.equal(list.count, 2)
})

function sameNameFleet() {
  const fleet = ["machine-a", "machine-b"].map((machine) => ({ machine, machineName: "Office", row: {
    id: "%2", label: "Review", state: "waiting", assistant: "codex", sessionId: "conversation-2",
    closeability: { state: "safe", version: "cl1_test" },
    menu: { question: "Continue?", options: [{ n: 1, label: "Yes", can: true }] },
  } }))
  const calls: Call[] = []
  const opened: [string, string | undefined][] = []
  let focus: string | undefined
  const deps: ToolDeps = {
    fleet: async () => fleet,
    focus: { get: () => focus, set: (id) => { focus = id } },
    openSession: async (id, machine) => { opened.push([id, machine]); return true },
    snippets: async (id, request, machine) => { opened.push([id, machine]); return request.start ? "started" : "opened" },
    async fetch(path, init) {
      calls.push({ path, init })
      if (init?.method === "POST") return Response.json({ ok: true, ...(path.endsWith("/send")?{action:"typed",id:"%2"}:{}) })
      if (path.startsWith("/v1/transcript?")) return Response.json({ entries: [{ role: "assistant", text: "Review ready." }] })
      if (path.endsWith("/screen")) return Response.json({ screen: { pending: false, readable: true, text: "Ready" } })
      if (path.startsWith("/v1/snippets?")) return Response.json({ snippets: [
        { id: "snippet-1", title: "Check", scope: "global", body: "Check the result" },
        { id: "playbook-1", title: "Ship", scope: "playbook", body: "Ship it" },
      ] })
      if (path.startsWith("/v1/work/v2/")) return Response.json({ rows: [] })
      return new Response("", { status: 404 })
    },
    async sleep() {},
    newRequestID: () => "fleet-request",
  }
  return { fleet, deps, calls, opened }
}

test("same-name fleet tools select the second machine for reads, opens, writes and reusable actions", async () => {
  const { fleet, deps, calls, opened } = sameNameFleet()
  const list = JSON.parse((await runCopilotTool("list_sessions", "{}", deps)).output)
  const ids = list.needs_you.map((r: { id: string }) => r.id)
  const menu = fleet[1].row.menu
  fleet[1].row.menu = undefined as unknown as typeof menu
  const sent = JSON.parse((await runCopilotTool("send_message_to_session", JSON.stringify({ session_id: ids[1], session_label: "Review（Office）", message: "check second machine" }), deps)).output)
  assert.equal(sent.success, true)
  assert.equal((calls.at(-1)?.init?.headers as Record<string, string>)["X-Clawdline-Unopened-Machine"], "machine-b", "selecting the second listed Session must send to the second machine")
  assert.notEqual(ids[0], ids[1], "two Office machines must have distinct tool IDs")
  for (const name of ["get_session_recap", "get_session_summary", "get_session_activity", "explain_session_reply", "get_session_screen", "get_session_notes", "list_snippets", "open_session", "open_snippets", "send_message_to_session", "answer_session_question", "close_session", "run_snippet"]) {
    calls.length = 0
    fleet[1].row.menu = ["send_message_to_session", "run_snippet"].includes(name) ? undefined as unknown as typeof menu : menu
    const out = JSON.parse((await runCopilotTool(name, JSON.stringify({ session_id: ids[1], session_label: "Review（Office）", message: "check", choice: "1", expected_question: menuFingerprint(menu as never), name: "Check" }), deps)).output)
    assert.equal(out.error, undefined, `${name}: ${JSON.stringify(out)}`)
    assert.equal(deps.focus?.get(), ids[1], `${name} keeps the canonical focus`)
    for (const call of calls) {
      assert.equal((call.init?.headers as Record<string, string>)["X-Clawdline-Unopened-Machine"], "machine-b", name)
      assert.doesNotMatch(call.path, /fleet:/, "transport uses the raw Session ID")
    }
  }
  const playbook = JSON.parse((await runCopilotTool("run_snippet", JSON.stringify({ session_id: ids[1], session_label: "Review（Office）", name: "Ship" }), deps)).output)
  assert.equal(playbook.ran, true)
  assert.ok(opened.length >= 3)
  assert.ok(opened.every(([id, machine]) => id === "%2" && machine === "machine-b"))
  calls.length = 0
  const switched = JSON.parse((await runCopilotTool("send_message_to_session", JSON.stringify({ session_id: ids[0], session_label: "Review（Office）", message: "check" }), deps)).output)
  assert.ok(switched.error, "same display name does not bypass focus switch confirmation")
  assert.equal(calls.length, 0)
})

test("fleet IDs survive machine renames and refused sends can retry the same destination", async () => {
  const { fleet, deps, calls } = sameNameFleet()
  const before = fleetRowsOf(fleet)
  await runCopilotTool("get_session_screen", JSON.stringify({ session_id: before[1].id }), deps)
  fleet[1].machineName = "Renamed"
  const after = fleetRowsOf(fleet)
  assert.equal(after[1].id, before[1].id)
  assert.equal(after[1].machineName, "Renamed")
  const fetch = deps.fetch
  let refuse = true
  deps.fetch = async (path, init) => {
    if (init?.method === "POST" && refuse) { refuse = false; return new Response("", { status: 503 }) }
    return fetch(path, init)
  }
  fleet[1].row.menu = undefined as unknown as typeof fleet[1]["row"]["menu"]
  const args = JSON.stringify({ session_id: before[1].id, session_label: after[1].label, message: "check" })
  assert.ok(JSON.parse((await runCopilotTool("send_message_to_session", args, deps)).output).error)
  assert.equal(JSON.parse((await runCopilotTool("send_message_to_session", args, deps)).output).success, true)
  assert.equal((calls.at(-1)?.init?.headers as Record<string, string>)["X-Clawdline-Unopened-Machine"], "machine-b")
})

test("fleet decision selection and delayed open retries retain the second machine identity", async () => {
  const { fleet, deps, calls, opened } = sameNameFleet()
  const second = fleetRowsOf(fleet)[1]
  deps.decide = async (_said, sessions) => {
    assert.equal(sessions[1].id, second.id)
    return { candidates: [second.id] }
  }
  const read = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"review","said":"the one on machine b"}', deps)).output)
  assert.equal(read.session_id, second.id)
  assert.equal((calls.at(-1)?.init?.headers as Record<string, string>)["X-Clawdline-Unopened-Machine"], "machine-b")
  deps.decide = undefined
  let snapshots = 0
  deps.fleet = async () => ++snapshots === 1 ? [fleet[0]] : fleet
  const waits: number[] = []
  deps.sleep = async (ms) => { waits.push(ms) }
  const out = JSON.parse((await runCopilotTool("open_session", JSON.stringify({ session_id: second.id }), deps)).output)
  assert.equal(out.opened, true)
  assert.equal(waits.length, 1)
  assert.deepEqual(opened, [["%2", "machine-b"]])
  assert.equal(deps.focus?.get(), second.id)
})

test("fleet selectors refuse legacy, malformed and ambiguous IDs without routing to the first row", async () => {
  const { fleet, deps, calls, opened } = sameNameFleet()
  const canonical = fleetRowsOf(fleet)[1].id
  const invalid = ["%2@Office", "%2", "2", "Review（Office）", "fleet:machine-b:%2", canonical + ":extra"]
  fleet.push({ ...fleet[1], row: { ...fleet[1].row, label: "Duplicate" } })
  invalid.push(canonical, "Duplicate（Office）")
  for (const session_id of invalid) {
    for (const name of ["get_session_screen", "open_session", "send_message_to_session", "answer_session_question", "close_session", "run_snippet"]) {
      const out = JSON.parse((await runCopilotTool(name, JSON.stringify({ session_id, session_label: "Review（Office）", message: "check", choice: "1", name: "Check" }), deps)).output)
      assert.ok(out.error, `${name} refuses ${session_id}`)
    }
  }
  // A model's decision must pass the same uniqueness check as a direct ID.
  for (const decide of [async () => ({ id: canonical }), async () => ({ candidates: [canonical] })]) {
    deps.decide = decide
    const out = JSON.parse((await runCopilotTool("get_session_screen", '{"session_id":"the second review","said":"review"}', deps)).output)
    assert.ok(out.error)
  }
  assert.equal(calls.length, 0)
  assert.equal(opened.length, 0)
})

test("a call placed from a Session on every machine's page can write to it by the raw id it was told", async () => {
  // Call eae13140 on 2026-11-13: told the raw pane id, refused twice, asked three times.
  const { fleet, deps, calls } = sameNameFleet()
  const [first, second] = fleetRowsOf(fleet)
  deps.focus?.set(second.id)
  fleet[1].row.menu = undefined as unknown as typeof fleet[1]["row"]["menu"]
  const sent = JSON.parse((await runCopilotTool("send_message_to_session", JSON.stringify({ session_id: "%2", session_label: "Review（Office）", message: "push and deploy" }), deps)).output)
  assert.equal(sent.success, true, JSON.stringify(sent))
  assert.equal((calls.at(-1)?.init?.headers as Record<string, string>)["X-Clawdline-Unopened-Machine"], "machine-b")
  const read = JSON.parse((await runCopilotTool("explain_session_reply", '{"session_id":"%2"}', deps)).output)
  assert.equal(read.error, undefined, JSON.stringify(read))
  assert.equal(deps.focus?.get(), second.id)
  // The raw id never reaches another machine's Session of the same id.
  calls.length = 0
  deps.focus?.set(first.id + "x")
  const refused = JSON.parse((await runCopilotTool("send_message_to_session", JSON.stringify({ session_id: "%2", session_label: "Review（Office）", message: "check" }), deps)).output)
  assert.ok(refused.error)
  assert.equal(calls.length, 0)
})

test("fleet identity components cannot collide at separators and rows without machines are not routable", () => {
  const rows = fleetRowsOf([
    { machine: "b:c", machineName: "Office", row: { id: "a" } },
    { machine: "c", machineName: "Office", row: { id: "a:b" } },
    { machine: "", machineName: "Office", row: { id: "%2" } },
  ])
  assert.equal(rows.length, 2)
  assert.notEqual(rows[0].id, rows[1].id)
})

test("duplicate local IDs and pane aliases cannot select a first row or fall through to a label", async () => {
  const { deps, calls } = fakeMachine({})
  const fetch = deps.fetch
  const rows = [ROWS[1], { ...ROWS[1], label: "Other" }, { ...ROWS[2], label: "2" }]
  deps.fetch = async (path, init) => path === "/v1/sessions" ? Response.json({ sessions: rows }) : fetch(path, init)
  for (const session_id of ["%2", "2", "Other"]) {
    assert.ok("error" in resolveSession(rows.map((row) => ({ ...row, work_state: row.work_state ?? "" })), session_id))
    const out = JSON.parse((await runCopilotTool("send_message_to_session", JSON.stringify({ session_id, session_label: "Other", message: "check" }), deps)).output)
    assert.ok(out.error)
  }
  assert.equal(calls.length, 0)
})

test("a Project's Dev Stack links are read by its whole name, said by state, and opened on request", async () => {
  const opened: string[] = []
  const deps: ToolDeps = {
    async fetch(path) {
      if (path === "/v1/places") return Response.json({ places: [{ id: "p1", label: "clawdline", path: "/repo/clawdline" }, { id: "p2", label: "festly", path: "/repo/festly" }] })
      if (path === "/v1/projects/p1/devstack") return Response.json({ links: [{ kind: "site", label: "clawdline.com", state: "ok", url: "https://clawdline.com/" }, { kind: "server", label: "guide", state: "down", url: "http://127.0.0.1:7337/", local: true }] })
      return new Response("", { status: 404 })
    },
    async sleep() {},
    devstack: async (place) => { opened.push(place.id); return true },
  }
  const out = JSON.parse((await runCopilotTool("get_devstack_links", '{"project":"Clawdline","open":true}', deps)).output)
  assert.deepEqual(out.links.map((l: { name: string; state?: string }) => [l.name, l.state]), [["clawdline.com", "正常"], ["guide", "沒有回應"]])
  assert.equal(out.opened, true)
  assert.deepEqual(opened, ["p1"])
  const loose = JSON.parse((await runCopilotTool("get_devstack_links", '{"project":"the blog one"}', deps)).output)
  assert.deepEqual(loose.projects, ["clawdline", "festly"], "a loose name is handed back with every Project to choose from")
})

test("a Clawdline help question is answered only from the guide's sections", async () => {
  const guide = [{ doc: "sessions", heading: "Pin", text: "Long-press a row and choose Pin." }, { doc: "notifications", heading: "Turn notifications on", text: "Open Settings, then Notifications." }]
  const deps: ToolDeps = { async fetch() { return new Response("", { status: 404 }) }, async sleep() {}, help: async () => guide }
  const contents = JSON.parse((await runCopilotTool("clawdline_help", '{"question":"通知要怎麼開？"}', deps)).output)
  assert.deepEqual(contents.contents, ["s0 sessions › Pin", "s1 notifications › Turn notifications on"])
  assert.match(contents.next, /不要猜/)
  const read = JSON.parse((await runCopilotTool("clawdline_help", '{"question":"通知要怎麼開？","sections":["s1","s9"]}', deps)).output)
  assert.deepEqual(read.sections.map((s: { heading: string }) => s.heading), ["Turn notifications on"])
})


test("a transcript that never answers cannot delay the directory or opening snapshot", async () => {
 const {deps,calls}=fakeMachine({})
 const before=deps.fetch
 deps.fetch=(path,init)=>path.startsWith('/v1/transcript?')?new Promise<Response>(()=>{}):before(path,init)
 const timeout=AbortSignal.timeout(100)
 const deadline=new Promise<never>((_,reject)=>timeout.addEventListener('abort',()=>reject(new Error('directory waited on a transcript'))))
 const [list,snapshot]=await Promise.race([Promise.all([runCopilotTool('list_sessions','{}',deps),sessionsSnapshot(deps)]),deadline])
 assert.ok(JSON.parse(list.output).working.length);assert.match(snapshot,/Refactor the billing page/)
 assert.equal(calls.filter(c=>c.path.startsWith('/v1/transcript?')).length,0)
})

test("one prepared group member is available while another transcript is still pending", async () => {
 const {deps}=fakeMachine({})
 let slow!:()=>void;const waiting=new Promise<void>(r=>slow=r)
 const before=deps.fetch;deps.fetch=async(path,init)=>{if(path.includes(encodeURIComponent('owned:acp:AAAA')))await waiting;return before(path,init)}
 let ready!:()=>void;const prepared=new Promise<void>(r=>ready=r);const values:string[]=[]
 deps.progress=async value=>{values.push(value);ready()}
 let finished=false;const read=runCopilotTool('get_sessions_summary','{"which":"working"}',deps).then(x=>{finished=true;return x})
 await prepared;assert.equal(finished,false);assert.ok(values.length)
 slow();await read
})

test('a managed answer cannot approve a replacement question in the same conversation',async()=>{
 const {deps,calls}=fakeMachine({})
 const output=JSON.parse((await runCopilotTool('answer_session_question',JSON.stringify({session_id:'%7',session_label:'Fix the flaky test',choice:'1',switch_confirmed:true,expected_question:'0'.repeat(64)}),deps)).output)
 assert.ok(output.error)
 assert.equal(calls.filter(c=>c.path.endsWith('/key')).length,0)
})

/** A machine whose smart-title route names Sessions, or refuses one by its code. */
function namingMachine(refuse: Record<string, { status: number; code: string }> = {}) {
  const posts: { path: string; init?: RequestInit }[] = []
  const deps: ToolDeps = {
    async fetch(path, init) {
      if (path === "/v1/sessions") return Response.json({ sessions: ROWS, at: 1 })
      const m = /^\/v1\/sessions\/([^/]+)\/smart-title$/.exec(path)
      if (m && init?.method === "POST") {
        posts.push({ path, init })
        const id = decodeURIComponent(m[1])
        const r = refuse[id]
        if (r) return Response.json({ error: { code: r.code, message: "refused" } }, { status: r.status })
        return Response.json({ ok: true, title: `Named ${id}`, display_title: `Named ${id}`, named_by: "claude" })
      }
      return new Response("", { status: 404 })
    },
    async sleep() {},
    newRequestID: () => "req-1",
  }
  return { deps, posts }
}

test("smart_rename_sessions names each Session through the machine's smart naming, one after another", async () => {
  const { deps, posts } = namingMachine()
  const out = JSON.parse((await runCopilotTool("smart_rename_sessions", JSON.stringify({ sessions: ["Prepare screenshots", "Fix the login test"], confirmed: true }), deps)).output)
  assert.deepEqual(out.renamed, [{ before: "Prepare screenshots", after: "Named %2" }, { before: "Fix the login test", after: "Named %9" }])
  assert.equal(out.failed, undefined)
  assert.deepEqual(posts.map((p) => p.path), ["/v1/sessions/%252/smart-title", "/v1/sessions/%259/smart-title"])
  assert.equal(posts[0].init?.body, "{}")
  assert.equal((posts[0].init?.headers as Record<string, string>)["Idempotency-Key"], "req-1")
})

test("a voice smart rename tells the page the new titles, so the list and the open Session change at once", async () => {
  // 2026-11-13: the title changed on the machine but not on screen until a later refresh.
  const { deps } = namingMachine()
  const shown: [string, string | undefined, string][] = []
  await runCopilotTool("smart_rename_sessions", JSON.stringify({ sessions: ["Prepare screenshots", "Fix the login test"], confirmed: true }), { ...deps, titleSaved: (id, machine, title) => shown.push([id, machine, title]) })
  assert.deepEqual(shown.map(([id, , title]) => [id, title]), [["%2", "Named %2"], ["%9", "Named %9"]])
})

test("smart_rename_sessions renames nothing until the person has agreed", async () => {
  const { deps, posts } = namingMachine()
  const out = JSON.parse((await runCopilotTool("smart_rename_sessions", JSON.stringify({ sessions: ["Prepare screenshots"] }), deps)).output)
  assert.match(out.error, /confirmed/)
  assert.equal(posts.length, 0)
})

test("smart_rename_sessions refuses a list longer than its bound before any naming turn", async () => {
  const { deps, posts } = namingMachine()
  const names = Array.from({ length: SMART_RENAME_SESSIONS + 1 }, (_, i) => `Session ${i}`)
  const out = JSON.parse((await runCopilotTool("smart_rename_sessions", JSON.stringify({ sessions: names, confirmed: true }), deps)).output)
  assert.match(out.error, /最多/)
  assert.equal(posts.length, 0)
})

test("a Session smart naming refuses, or a name that is not one, is said without stopping the others", async () => {
  const { deps } = namingMachine({ "%2": { status: 409, code: "conversation_empty" } })
  const out = JSON.parse((await runCopilotTool("smart_rename_sessions", JSON.stringify({ sessions: ["Prepare screenshots", "No such Session", "Fix the login test"], confirmed: true }), deps)).output)
  assert.deepEqual(out.renamed, [{ before: "Fix the login test", after: "Named %9" }])
  assert.equal(out.failed.length, 2)
  assert.match(out.failed[0].error, /第一則交代/)
  assert.equal(out.failed[1].session, "No such Session")
})

for (const lostResponse of [false, true]) {
  test(`smart naming needs a returned title and keeps the other Session's result (lost response: ${lostResponse})`, async () => {
    const { deps, posts } = namingMachine()
    const fetch = deps.fetch
    let requests = 0
    deps.fetch = async (path, init) => {
      if (path !== "/v1/sessions/%252/smart-title") return fetch(path, init)
      requests++
      if (lostResponse) throw new Error("reply connection closed")
      return Response.json({ ok: true })
    }
    const { output } = await runCopilotTool("smart_rename_sessions", JSON.stringify({
      sessions: ["Prepare screenshots", "Fix the login test"], confirmed: true,
    }), deps)
    const result = JSON.parse(output)
    assert.deepEqual(result.renamed, [{ before: "Fix the login test", after: "Named %9" }])
    assert.deepEqual(result.failed.map((item: {code:string}) => item.code), ["request_outcome_unknown"])
    assert.equal(toolTrace("smart_rename_sessions", output, 0).outcome, "failed")
    assert.equal(requests, 1)
    assert.equal(posts.length, 1)
  })
}

test("a rename the machine did is a notice, and a claimed one it did not is caught", () => {
  assert.deepEqual(noticeOf("smart_rename_sessions", JSON.stringify({ renamed: [{ before: "a", after: "b" }] })), { key: "copilotDidRename", params: { count: "1" } })
  assert.equal(noticeOf("smart_rename_sessions", JSON.stringify({ failed: [{ session: "a", error: "x" }] })), null)
  assert.deepEqual(claimsOf("我已經幫你重新命名好了。", new Set()), ["rename"])
  assert.deepEqual(claimsOf("要用智慧命名重新命名這幾個嗎？", new Set()), [])
})

test("a message asking a Session to rename itself is refused toward smart naming, and is not sent", async () => {
  const { deps, calls } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("send_message_to_session", JSON.stringify({ session_id: "%2", session_label: "Prepare screenshots", message: "請使用智慧命名功能重新命名此 Session，使其名稱更符合目標" }), deps)).output)
  assert.match(out.error, /smart_rename_sessions/)
  assert.ok(!calls.some((c) => c.path.endsWith("/send")))
})

test("only a request to rename the Session itself counts as one", () => {
  for (const asks of ["請使用智慧命名功能重新命名此 Session", "把這個 Session 改名", "請重新命名 Session 名稱", "Please rename this session to match its work", "use smart naming"]) assert.ok(ASKS_A_RENAME.test(asks), asks)
  for (const work of ["請把變數 foo 重新命名為 bar", "rename the helper to parseRows", "改名後的檔案要更新 import"]) assert.ok(!ASKS_A_RENAME.test(work), work)
})

/** A machine whose one Session's record grows, paged newest first by `before` as the daemon pages it. */
function growingMachine(pageSize = 4) {
  const record: Record<string, unknown>[] = []
  const marks = new Map<string, UpdateMark>()
  let focus: string | undefined
  const reads: string[] = []
  const deps: ToolDeps = {
    async fetch(path) {
      if (path === "/v1/sessions") return Response.json({ sessions: ROWS, at: 1 })
      if (path.startsWith("/v1/transcript?")) {
        reads.push(path)
        const before = Number(new URLSearchParams(path.split("?")[1]).get("before")) || record.length
        const start = Math.max(0, before - pageSize)
        return Response.json({ entries: record.slice(start, before), ...(start > 0 ? { nextBefore: start } : {}) })
      }
      return new Response("", { status: 404 })
    },
    async sleep() {},
    focus: { get: () => focus, set: (id) => { focus = id } },
    marks: { get: (k) => marks.get(k), set: (k, m) => { marks.set(k, m) } },
  }
  const say = (role: string, text: string) => record.push({ id: `e${record.length + 1}`, at: 1000 + record.length, role, text })
  return { deps, say, marks, reads, setFocus: (id: string) => { focus = id } }
}

const updatesOf = async (deps: ToolDeps, id = "%2") => JSON.parse((await runCopilotTool("get_session_updates", JSON.stringify(id ? { session_id: id } : {}), deps)).output)

test("get_session_updates tells only what came after the last report, and remembers where it ended", async () => {
  const m = growingMachine()
  m.say("user", "Make the screenshots")
  m.say("assistant", "Six screenshots are captured.")
  const first = await updatesOf(m.deps)
  assert.equal(first.first_report, true)
  assert.deepEqual(first.updates.map((u: { text: string }) => u.text), ["Make the screenshots", "Six screenshots are captured."])
  m.say("user", "Also crop them")
  m.say("assistant", "Cropped; one failed to upload, should I retry?")
  const second = await updatesOf(m.deps)
  assert.equal(second.first_report, undefined)
  assert.deepEqual(second.updates.map((u: { text: string }) => u.text), ["Also crop them", "Cropped; one failed to upload, should I retry?"])
  const third = await updatesOf(m.deps)
  assert.equal(third.nothing_new, true)
  assert.equal(third.updates, undefined)
})

test("updates page back to the last report, and say so when it is further than they read", async () => {
  const m = growingMachine(2)
  m.say("assistant", "Started.")
  await updatesOf(m.deps)
  for (let i = 0; i < 3; i++) m.say("assistant", `Step ${i}`)
  const near = await updatesOf(m.deps)
  assert.deepEqual(near.updates.map((u: { text: string }) => u.text), ["Step 0", "Step 1", "Step 2"])
  assert.equal(near.partial, undefined)
  for (let i = 0; i < 2 * UPDATE_PAGES + 2; i++) m.say("assistant", `Later ${i}`)
  const far = await updatesOf(m.deps)
  assert.equal(far.partial, true)
  assert.ok(m.reads.length > 0)
})

test("without a name, updates are about the Session on screen; and a handover counts as a report", async () => {
  const m = growingMachine()
  m.say("user", "Make the screenshots")
  m.say("assistant", "Done: six screenshots.")
  m.setFocus("%2")
  const out = await updatesOf(m.deps, "")
  assert.equal(out.label, "Prepare screenshots")
  m.say("assistant", "Pushed them too.")
  await runCopilotTool("get_session_recap", JSON.stringify({ session_id: "%2" }), m.deps)
  assert.equal((await updatesOf(m.deps)).nothing_new, true)
})

test("the Session on screen is found by its id or by its id on its machine, and announced without a reply", () => {
  const rows = [{ id: "fleet:mac:%3", session: "%3", label: "Billing", assistant: "codex", state: "idle", work_state: "" }]
  assert.equal(rowOnScreen(rows, ["%3"])?.label, "Billing")
  assert.equal(rowOnScreen(rows, ["fleet:mac:%3"])?.label, "Billing")
  assert.equal(rowOnScreen(rows, null), undefined)
  const ev = screenFocusEvent({ id: "%3", label: "Billing" }) as { type: string; item: { role: string } }
  assert.equal(ev.type, "conversation.item.create")
  assert.equal(ev.item.role, "system")
})

test("this browser keeps the newest report marks within its bound", () => {
  let marks: Record<string, UpdateMark> = {}
  for (let i = 0; i < UPDATE_MARKS + 5; i++) marks = withMark(marks, `k${i}`, { id: `e${i}`, saved: i })
  assert.equal(Object.keys(marks).length, UPDATE_MARKS)
  assert.ok(!("k0" in marks) && "k104" in marks)
})


test('opening a fleet Session uses its machine for both parallel reads without a decision call', async () => {
  const {fleet,deps,calls}=sameNameFleet()
  const target=fleetRowsOf(fleet)[1]
  deps.decide=async()=>{throw new Error('opening must not ask a model')}
  const result=await readCallHandover({id:target.session!,machine:target.machine,label:target.label},deps)
  const body=JSON.parse(result.output)
  assert.equal(body.session_id,target.id)
  assert.equal(body.recap.error,undefined)
  assert.equal(body.notes.error,undefined)
  assert.ok(calls.some(c=>c.path.startsWith('/v1/transcript?')))
  assert.ok(calls.some(c=>c.path.includes('/human-interventions/')))
  for(const call of calls)assert.equal((call.init?.headers as Record<string,string>)['X-Clawdline-Unopened-Machine'],'machine-b')
})

test('a missing clicked Session is not replaced by a same-name Session', async () => {
  const {deps,calls}=fakeMachine({})
  const body=JSON.parse((await readCallHandover({id:'Fix the flaky test',label:'Fix the flaky test'},deps)).output)
  assert.ok(body.error)
  assert.equal(calls.length,1)
})

test('failed notes remain unavailable and do not erase a successful recap or claim there are none', async () => {
  const {deps}=fakeMachine({}, {transcripts:{'%7':{entries:[{role:'assistant',text:'The test is fixed.'}]}}})
  const fetch=deps.fetch
  deps.fetch=async(path,init)=>path.includes('/human-interventions/')?Response.json({error:'forbidden'},{status:403}):fetch(path,init)
  const body=JSON.parse((await readCallHandover({id:'%7',label:'Fix the flaky test'},deps)).output)
  assert.match(body.recap.last_reply,/test is fixed/)
  assert.match(body.notes.error,/403/)
  assert.equal(body.notes.note,undefined)
})

test('reading an opening only advances the report mark when narration is submitted', async () => {
  const {deps}=fakeMachine({}, {transcripts:{'%7':{entries:[{id:'entry-1',role:'assistant',text:'Done.'}]}}})
  const saved:string[]=[]
  deps.marks={get:()=>undefined,set:key=>{saved.push(key)}}
  const result=await readCallHandover({id:'%7',label:'Fix the flaky test'},deps)
  assert.equal(saved.length,0)
  result.reported?.()
  assert.equal(saved.length,1)
})

test('managed calls expose conversational message sends while other mutations remain in the work list',()=>{
 const session=(sessionUpdateEvent('',{workEnabled:true}) as {session:{tools:{name:string}[];tool_choice:string}}).session
 const names=session.tools.map(t=>t.name)
 assert.ok(names.includes('get_session_recap'))
 assert.ok(names.includes('get_session_updates'))
 assert.ok(names.includes('queue_voice_work'))
 assert.ok(names.includes('get_voice_work'))
 assert.ok(names.includes('retry_voice_work'))
 assert.ok(names.includes('send_message_to_session'))
 assert.ok(!names.includes('smart_rename_sessions'))
 assert.equal(session.tool_choice,'auto')
})

test('opening history cannot turn an earlier approval into a current decision',async()=>{
 const {deps}=fakeMachine({}, {transcripts:{'%7':{entries:[
  {role:'user',text:'Restart now, I approve.'},{role:'assistant',text:'The update is complete. No restart or decision is needed.'},
 ]}}})
 const output=JSON.parse((await readCallHandover({id:'%7',label:'Review'},deps)).output)
 assert.equal(output.recap.requests,undefined)
 assert.doesNotMatch(JSON.stringify(output),/Restart now, I approve/)
 assert.match(output.recap.last_reply,/No restart or decision is needed/)
 assert.equal(output.historical_deliveries_are_not_pending,true)
})

test('recent idle reports use thirty minutes, expand only when empty, and state elapsed idle estimates',async()=>{
 const read:string[]=[];let age=600
 const deps:ToolDeps={now:()=>10000,sleep:async()=>{},fetch:async(path)=>{
  if(path==='/v1/sessions')return Response.json({sessions:[{id:'older',label:'Older',state:'idle',activity:{known:true,at:10000-age}},{id:'newer',label:'Newer',state:'idle',activity:{known:true,at:10000-age+60}},{id:'unknown',label:'Unknown',state:'idle'},{id:'working',label:'Working',state:'working',activity:{known:true,at:9999}}]})
  read.push(path);return Response.json({entries:[{role:'assistant',text:'The requested work is finished.'}]})
 }}
 let result=JSON.parse((await runCopilotTool('get_sessions_summary','{"which":"idle"}',deps)).output)
 assert.equal(result.idle_window_minutes,30);assert.equal(result.count,2);assert.equal(result.sessions[0].session_id,'newer');assert.equal(result.sessions[0].idle_for_seconds,540);assert.equal(result.unknown_idle_time,1)
 assert.equal(result.idle_time_basis,'last_confirmed_activity_estimate')
 age=2700;read.length=0
 result=JSON.parse((await runCopilotTool('get_sessions_summary','{"which":"idle"}',deps)).output)
 assert.equal(result.idle_window_minutes,60);assert.equal(result.expanded_from_minutes,30);assert.equal(result.count,2)
 age=7200;read.length=0
 result=JSON.parse((await runCopilotTool('get_sessions_summary','{"which":"idle"}',deps)).output)
 assert.equal(result.count,0);assert.equal(read.length,0,'older transcripts must not be fetched')
})

test('HTTP acceptance and missing receipts never claim a delivered message',async()=>{
 const {deps}=fakeMachine({});const original=deps.fetch
 let body:unknown={ok:true,action:'accepted',id:'%2'}
 deps.fetch=async(path,init)=>path.endsWith('/send')?Response.json(body):original(path,init)
 const args='{"session_id":"%2","session_label":"Prepare screenshots","message":"Inspect the result"}'
 let result=await runCopilotTool('send_message_to_session',args,deps)
 assert.equal(JSON.parse(result.output).accepted,true);assert.equal(actionNotice('send_message_to_session',result.output),null)
 body={ok:true};result=await runCopilotTool('send_message_to_session',args,deps)
 assert.equal(JSON.parse(result.output).error,'voice_work_send_receipt_missing');assert.equal(actionNotice('send_message_to_session',result.output),null)
})

test('a spoken ordinal keeps the verified Session even when a fresh classifier picks another one',async()=>{
 const {deps,calls}=fakeMachine({'%7':[{text:'Correct Session',readable:true}],'%9':[{text:'Wrong Session',readable:true}]})
 deps.heard=()=> '你最後提到的那個 Session，請讀摘要。'
 let decisions=0;deps.decide=async()=>{decisions++;return {id:'%9'}}
 // The reference came from completed playback, not the model's current pick.
 Object.assign(deps,{spokenReference:()=>({target:{id:'%7',label:'Fix the flaky test',conversation:'conversation-of-the-flaky-test'},candidates:[]})})
 const out=JSON.parse((await runCopilotTool('get_session_screen','{"session_id":"%9"}',deps)).output)
 assert.equal(out.session_id,'%7');assert.equal(decisions,0)
 assert.equal(calls.some(c=>c.path.includes('/%259/')),false)
})

test('an ordinal without playback evidence asks instead of guessing from current directory order',async()=>{
 const {deps,calls}=fakeMachine({});deps.heard=()=> '你講的第二個 Session';deps.decide=async()=>assert.fail('directory order is not spoken order')
 const out=JSON.parse((await runCopilotTool('get_session_summary','{"session_id":"%9"}',deps)).output)
 assert.equal(out.error,'voice_session_reference_unresolved')
 assert.equal(calls.some(c=>c.path.startsWith('/v1/transcript')),false)
})
test('a replaced spoken identity is refused before reading its successor conversation',async()=>{
 const {deps,calls}=fakeMachine({});deps.heard=()=> 'the last session'
 Object.assign(deps,{spokenReference:()=>({target:{id:'%7',label:'Fix the flaky test',conversation:'old-conversation'},candidates:[]})})
 const out=JSON.parse((await runCopilotTool('get_session_summary','{"session_id":"%7"}',deps)).output)
 assert.equal(out.error,'voice_session_reference_unresolved');assert.equal(calls.some(c=>c.path.startsWith('/v1/transcript')),false)
})
test('a whole name in the actual utterance is not replaced by a classifier guess',async()=>{
 const {deps}=fakeMachine({'%7':[{text:'correct screen',readable:true}]});deps.heard=()=> 'Read Fix the flaky test.';deps.decide=async()=>assert.fail('an explicit unique name needs no classifier')
 const out=JSON.parse((await runCopilotTool('get_session_screen','{"session_id":"%9"}',deps)).output)
 assert.equal(out.session_id,'%7')
})

// On 2026-11-13 the machine's recap prompt said 全部用台灣繁體中文 for every
// console; the request now names the console's language.
test("the machine's recap is asked for in the console's language", async () => {
  const bodies: string[] = []
  const deps: ToolDeps = {
    async fetch(path, init) {
      if (path === "/v1/sessions") return Response.json({ sessions: ROWS })
      if (path === "/v1/voice/copilot-recap") { bodies.push(String(init?.body)); return Response.json({ recap: "It is done.", complete: true }) }
      return new Response("", { status: 404 })
    },
    async sleep() {},
    now: () => 1_000_600,
  }
  const page = globalThis as { document?: unknown }
  page.document = { documentElement: { lang: "en" } }
  try {
    await runCopilotTool("get_session_recap", '{"session_id":"%2"}', deps)
  } finally {
    delete page.document
  }
  await runCopilotTool("get_session_recap", '{"session_id":"%2"}', deps)
  assert.equal(JSON.parse(bodies[0]).language, "en")
  assert.equal("language" in JSON.parse(bodies[1]), false, "outside a page nothing is named, and the machine's language answers")
})

// The call's screen lists each tool it ran. Those lines were Chinese only
// until 2026-11-13, whatever the console showed.
test("the call's tool log follows the console's language", async () => {
  const deps: ToolDeps = {
    async fetch(path) {
      if (path === "/v1/sessions") return Response.json({ sessions: ROWS })
      return new Response("", { status: 404 })
    },
    async sleep() {},
    now: () => 1_000_600,
  }
  const page = globalThis as { document?: unknown }
  const logOf = async (lang: string) => {
    page.document = { documentElement: { lang } }
    try {
      return (await runCopilotTool("list_sessions", "{}", deps)).logs.map((l) => l.text).join("\n")
    } finally {
      delete page.document
    }
  }
  const en = await logOf("en"), zh = await logOf("zh-Hant"), hans = await logOf("zh-Hans")
  assert.match(en, /Ran the tool list_sessions/)
  assert.doesNotMatch(en, /[\u4e00-\u9fff]{2}/, "an English console's log has no Chinese sentence")
  assert.match(zh, /執行工具【list_sessions】/)
  assert.match(hans, /Ran the tool list_sessions/, "Simplified Chinese falls back to English, as untranslated copy does")
})

// Session recaps (docs/session-recaps.md): the Session's own assistant's plain
// account of where it got to, from a fork of its conversation.
function recapMachine(rows: unknown[], mode: string, forked?: (body: Record<string, unknown>) => Response) {
  const calls: Call[] = []
  const deps: ToolDeps = {
    async fetch(path, init) {
      calls.push({ path, init })
      if (path === "/v1/sessions") return Response.json({ sessions: rows, at: 1 })
      if (path === "/v1/voice/copilot-recap") return forked ? forked(JSON.parse(String(init?.body))) : new Response("", { status: 404 })
      if (path.startsWith("/v1/transcript?")) return Response.json({ entries: [{ role: "assistant", text: "Ran go test ./internal/... and 48 passed." }] })
      return new Response("", { status: 404 })
    },
    async sleep() {},
    newRequestID: () => "req-1",
    now: () => 2_000_000,
    recapMode: () => mode,
  }
  return { deps, calls }
}

const RECAP_ROWS = [
  { id: "%3", label: "Keyboard jump fix", assistant: "codex", state: "idle", work_state: "unknown", cwd: "/h",
    recap: { text: "It fixed the page jumping when the keyboard closes; it is waiting for you to check on your iPhone.", at: 1_999_400, state: "idle", current: true,
      detail: "The goal was a chat page that stays put. It finished the fix and restarted the site. You need to check on your iPhone; nothing else needs you." } },
  { id: "%4", label: "Bots tower design", assistant: "claude", state: "working", work_state: "working", cwd: "/c",
    recap: { text: "It is designing the Bots tower; the mockups are done.", at: 1_996_400, state: "working", current: false } },
]

test("list_sessions carries each Session's recap and says when a stale one was written", async () => {
  const { deps, calls } = recapMachine(RECAP_ROWS, "background")
  const out = JSON.parse((await runCopilotTool("list_sessions", "{}", deps)).output)
  assert.equal(out.idle[0].recap, RECAP_ROWS[0].recap.text)
  assert.equal(out.idle[0].recap_written, undefined, "a current recap needs no age")
  assert.equal(out.idle[0].recap_detail, undefined, "the list stays short; the fuller account is for one Session")
  assert.equal(out.working[0].recap, RECAP_ROWS[1].recap.text)
  assert.equal(out.working[0].recap_written, "1 小時前")
  assert.equal(calls.filter((c) => c.path === "/v1/voice/copilot-recap").length, 0, "listing never forks")
  assert.match(CONTENT_NOT_READ, /recap/)
})

test("on demand, a summary asks the machine to fork a stale recap and speaks the new one", async () => {
  const bodies: Record<string, unknown>[] = []
  const { deps } = recapMachine(RECAP_ROWS, "on_demand", (body) => {
    bodies.push(body)
    return Response.json({ session_id: body.session, recap: "The tower mockups are done and it is now wiring the floors to real Bots; nothing needs you yet.", detail: "It finished the mockups and the demo. It is wiring the floors. Nothing needs you.", at: 2_000_000, state: "working", current: true, model: "claude-fork", ms: 7000 })
  })
  const out = JSON.parse((await runCopilotTool("get_session_summary", JSON.stringify({ session_id: "Bots tower design" }), deps)).output)
  assert.deepEqual(bodies, [{ session: "%4", fork: true }])
  assert.equal(out.recap, "The tower mockups are done and it is now wiring the floors to real Bots; nothing needs you yet.")
  assert.equal(out.recap_detail, "It finished the mockups and the demo. It is wiring the floors. Nothing needs you.")
  assert.equal(out.recap_written, undefined)
})

test("in the background, a recent recap from the list is read at once with its age, and an old one is written fresh", async () => {
  // 2026-11-15: four working Sessions took 20-22 s, each waiting for a new fork.
  const recent = [{ ...RECAP_ROWS[1], recap: { ...RECAP_ROWS[1].recap, at: 2_000_000 - 600 } }]
  const kept = recapMachine(recent, "background", () => { throw new Error("a recent background recap must not be rewritten") })
  const out = JSON.parse((await runCopilotTool("get_session_summary", JSON.stringify({ session_id: "Bots tower design" }), kept.deps)).output)
  assert.equal(out.recap, RECAP_ROWS[1].recap.text)
  assert.equal(out.recap_written, "10 分鐘前", "its age goes with it")
  assert.equal(kept.calls.filter((c) => c.path === "/v1/voice/copilot-recap").length, 0)
  const group = JSON.parse((await runCopilotTool("get_sessions_summary", JSON.stringify({ which: "working" }), kept.deps)).output)
  assert.equal(group.sessions[0].recap, RECAP_ROWS[1].recap.text)
  assert.equal(kept.calls.filter((c) => c.path === "/v1/voice/copilot-recap").length, 0, "a group report reads the kept recaps too")

  // An hour old: the machine writes a new one.
  const bodies: Record<string, unknown>[] = []
  const old = recapMachine(RECAP_ROWS, "background", (body) => { bodies.push(body); return Response.json({ session_id: body.session, recap: "Fresh.", at: 2_000_000, state: "working", current: true }) })
  const fresh = JSON.parse((await runCopilotTool("get_session_summary", JSON.stringify({ session_id: "Bots tower design" }), old.deps)).output)
  assert.deepEqual(bodies, [{ session: "%4", fork: true }])
  assert.equal(fresh.recap, "Fresh.")
})

test("asked for the latest, a recap over five minutes old is written now and one within five is read", async () => {
  const bodies: Record<string, unknown>[] = []
  const rows = [{ ...RECAP_ROWS[1], recap: { ...RECAP_ROWS[1].recap, at: 2_000_000 - 600 } }]
  const m = recapMachine(rows, "background", (body) => { bodies.push(body); return Response.json({ session_id: body.session, recap: "Just now.", at: 2_000_000, state: "working", current: true }) })
  // Ten minutes old: kept for an ordinary question, rewritten when the latest is asked for.
  const kept = JSON.parse((await runCopilotTool("get_session_summary", JSON.stringify({ session_id: "Bots tower design" }), m.deps)).output)
  assert.equal(kept.recap, RECAP_ROWS[1].recap.text)
  assert.equal(bodies.length, 0)
  const latest = JSON.parse((await runCopilotTool("get_session_summary", JSON.stringify({ session_id: "Bots tower design", fresh: true }), m.deps)).output)
  assert.equal(latest.recap, "Just now.")
  assert.deepEqual(bodies, [{ session: "%4", fork: true }])
  const group = JSON.parse((await runCopilotTool("get_sessions_summary", JSON.stringify({ which: "working", fresh: true }), m.deps)).output)
  assert.equal(group.sessions[0].recap, "Just now.")
  // Three minutes old counts as the latest.
  const recent = recapMachine([{ ...RECAP_ROWS[1], recap: { ...RECAP_ROWS[1].recap, at: 2_000_000 - 180 } }], "background", () => { throw new Error("a recap within five minutes is the latest") })
  const three = JSON.parse((await runCopilotTool("get_session_summary", JSON.stringify({ session_id: "Bots tower design", fresh: true }), recent.deps)).output)
  assert.equal(three.recap, RECAP_ROWS[1].recap.text)
  assert.equal(three.recap_written, "3 分鐘前")
})

test("a current recap is spoken as it is, without asking the machine again", async () => {
  const { deps, calls } = recapMachine(RECAP_ROWS, "on_demand", () => { throw new Error("must not fork") })
  const out = JSON.parse((await runCopilotTool("get_session_summary", JSON.stringify({ session_id: "Keyboard jump fix" }), deps)).output)
  assert.equal(out.recap, RECAP_ROWS[0].recap.text)
  assert.equal(out.recap_detail, RECAP_ROWS[0].recap.detail, "what it finished and what you decide comes with a summary")
  assert.equal(calls.filter((c) => c.path === "/v1/voice/copilot-recap").length, 0)
})

test("with recaps off, nothing is forked and a refused fork keeps the stale recap", async () => {
  const off = recapMachine(RECAP_ROWS, "off", () => { throw new Error("must not fork") })
  const out = JSON.parse((await runCopilotTool("get_session_summary", JSON.stringify({ session_id: "Bots tower design" }), off.deps)).output)
  assert.equal(out.recap, RECAP_ROWS[1].recap.text)
  assert.equal(out.recap_written, "1 小時前")
  const busy = recapMachine(RECAP_ROWS, "on_demand", () => Response.json({ error: { code: "session_recaps_busy", message: "busy" } }, { status: 429 }))
  const again = JSON.parse((await runCopilotTool("get_session_summary", JSON.stringify({ session_id: "Bots tower design" }), busy.deps)).output)
  assert.equal(again.recap, RECAP_ROWS[1].recap.text)
})

test("the instructions tell the copilot to report from a recap first", () => {
  assert.match(COPILOT_INSTRUCTIONS, /recap 是那個 Session 自己的 AI/)
  assert.match(COPILOT_INSTRUCTIONS, /有 recap 就照 recap 講/)
  assert.match(COPILOT_INSTRUCTIONS, /目前為止完成了哪些事情、有哪些事情需要我決定/)
  assert.match(COPILOT_INSTRUCTIONS, /有 recap_detail 就以它為主回答/)
})

// Dispatched children (asked for on 2026-11-15): reports cover main Sessions only.
test("dispatched children are counted under their root, not reported as Sessions of their own", async () => {
  const rows = [
    { id: "%1", label: "Voice realism", assistant: "claude", state: "working", work_state: "working", recap: { text: "Main work.", at: 2_000_000, current: true } },
    { id: "%2", label: "Child: fix tests", assistant: "codex", state: "working", work_state: "working", recap: { text: "Child work.", at: 2_000_000, current: true } },
    { id: "%3", label: "Bots", assistant: "claude", state: "idle", work_state: "idle" },
  ]
  const deps: ToolDeps = {
    async fetch(path) {
      if (path === "/v1/sessions") return Response.json({ sessions: rows })
      if (path === "/v1/orchestrator/tasks") return Response.json({ tasks: [{ child: { terminalId: "%2" }, root: { terminalId: "%1" } }] })
      if (path.startsWith("/v1/transcript?")) return Response.json({ entries: [] })
      return new Response("", { status: 404 })
    },
    async sleep() {},
    now: () => 2_000_000,
    tasks: async () => Response.json({ tasks: [{ child: { terminalId: "%2" }, root: { terminalId: "%1" } }] }),
  }
  const list = JSON.parse((await runCopilotTool("list_sessions", "{}", deps)).output)
  assert.deepEqual(list.working.map((r: { id: string }) => r.id), ["%1"], "the child is not a working Session of its own")
  assert.deepEqual(list.children, [{ id: "%2", label: "Child: fix tests", state: "working", message_board_status: "unavailable", for: "Voice realism" }])
  assert.equal(list.children_note, CHILDREN_NOTE)
  assert.match(list.summary, /^2 個 Session/)
  const group = JSON.parse((await runCopilotTool("get_sessions_summary", JSON.stringify({ which: "all" }), deps)).output)
  assert.deepEqual(group.sessions.map((r: { label: string }) => r.label).sort(), ["Bots", "Voice realism"])
  // A Cloud projection names the root on the row itself.
  const cloud: ToolDeps = { ...deps, async fetch(path) {
    if (path === "/v1/sessions") return Response.json({ sessions: [rows[0], { ...rows[1], parent_session_id: "%1" }, rows[2]] })
    return deps.fetch(path)
  } }
  const viaCloud = JSON.parse((await runCopilotTool("list_sessions", "{}", { ...cloud, tasks: async () => new Response("", { status: 501 }) })).output)
  assert.deepEqual(viaCloud.children.map((r: { id: string }) => r.id), ["%2"])
  // Without task records every row is a Session, as before.
  const plain = JSON.parse((await runCopilotTool("list_sessions", "{}", { ...deps, tasks: async () => new Response("", { status: 403 }) })).output)
  assert.equal(plain.children, undefined)
  assert.equal(plain.working.length, 2)
})


test("person-owned waits and unresolved notes stay visible without a terminal menu", async () => {
  const { deps, calls } = fakeMachine({})
  const rows = [
    { id: "%20", label: "Choose the rollout", state: "idle", work_state: "waiting_you" },
    { id: "%21", label: "Check the device", state: "idle", work_state: "waiting_session", work_person_needed: true },
    { id: "%22", label: "Choose a tool", state: "idle", work_state: "milestone_complete", attention_count: 1 },
    { id: "%23", label: "Wait for another agent", state: "idle", work_state: "waiting_session", work_person_needed: false },
  ]
  deps.fleet = async () => rows.map(row => ({ machine: "machine-a", machineName: "Office", row }))
  const out = JSON.parse((await runCopilotTool("list_sessions", "{}", deps)).output)
  assert.deepEqual(out.needs_you.map((r: { label: string }) => r.label), rows.slice(0, 3).map(r => r.label))
  assert.equal(out.idle[0].label, rows[3].label)
  assert.equal(calls.some(c => c.path.includes("transcript")), false)
})

test("a voice reply to a waiting menu returns its exact answer route before typing", async () => {
  const { deps, calls } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("send_message_to_session", JSON.stringify({
    session_id: "%7", session_label: "Fix the flaky test", message: "Yes, proceed",
  }), deps)).output)
  assert.equal(out.error, "session_asking")
  assert.equal(out.next_tool, "answer_session_question")
  assert.equal(out.question, "Push to main?")
  assert.deepEqual(out.options, ["1. Yes", "2. No"])
  assert.equal(out.expected_question, menuFingerprint(ROWS[2].menu as never))
  assert.equal(calls.some(c => c.init?.method === "POST"), false)
})

test("a fleet menu is read on its own machine before a voice answer", async () => {
  const { deps, calls } = fakeMachine({})
  const base = deps.fetch
  deps.fleet = async () => [{ machine: "machine-a", machineName: "Office", row: {
    id: "%7", label: "Fix the flaky test", state: "waiting", work_state: "waiting_you",
    sessionId: "conversation-of-the-flaky-test",
  } }]
  deps.fetch = async (path, init) => {
    if (path.startsWith("/v1/sessions?look=")) {
      calls.push({ path, init })
      return Response.json({ accepted: true })
    }
    return base(path, init)
  }
  const out = JSON.parse((await runCopilotTool("answer_session_question", JSON.stringify({
    session_id: "fleet:machine-a:%257", session_label: "Fix the flaky test", choice: "Yes", expected_question: menuFingerprint(ROWS[2].menu as never),
  }), deps)).output)
  assert.equal(out.answered, true)
  const press = calls.find(c => c.path.endsWith("/key"))!
  assert.ok(press)
  assert.equal((press.init?.headers as Record<string, string>)["X-Clawdline-Unopened-Machine"], "machine-a")
  assert.equal(JSON.parse(String(press.init?.body)).expect, menuFingerprint(ROWS[2].menu as never))
})

test("a send refused by a newly opened dialog reports choices without retrying the write", async () => {
  const { deps, calls } = fakeMachine({})
  deps.fleet = async () => [{ machine: "machine-a", machineName: "Office", row: {
    id: "%7", label: "Fix the flaky test", state: "idle", sessionId: "conversation-of-the-flaky-test",
  } }]
  const base = deps.fetch
  deps.fetch = async (path, init) => {
    if (path.endsWith("/send")) {
      calls.push({ path, init })
      return Response.json({ error: "session_asking" }, { status: 409 })
    }
    if (path.startsWith("/v1/sessions?look=")) {
      calls.push({ path, init })
      return Response.json({ accepted: true })
    }
    return base(path, init)
  }
  const out = JSON.parse((await runCopilotTool("send_message_to_session", JSON.stringify({
    session_id: "fleet:machine-a:%257", session_label: "Fix the flaky test", message: "Yes, proceed",
  }), deps)).output)
  assert.equal(out.error, "session_asking")
  assert.equal(out.next_tool, "answer_session_question")
  assert.deepEqual(out.options, ["1. Yes", "2. No"])
  assert.equal(calls.filter(c => c.path.endsWith("/send")).length, 1)
  assert.equal(calls.some(c => c.path.endsWith("/key")), false)
})

test("voice question discovery refuses a different conversation or execution", async () => {
  for (const changed of [{ sessionId: "other-conversation" }, { execution_generation: "run-2" }]) {
    const { deps, calls } = fakeMachine({})
    const row = { ...ROWS[2], execution_generation: "run-1" }
    deps.fleet = async () => [{ machine: "machine-a", machineName: "Office", row: { ...row, menu: undefined } }]
    deps.fetch = async (path, init) => {
      calls.push({ path, init })
      return Response.json({ sessions: [{ ...row, ...changed }] })
    }
    const out = JSON.parse((await runCopilotTool("answer_session_question", JSON.stringify({
      session_id: "fleet:machine-a:%257", session_label: row.label, choice: "1",
    }), deps)).output)
    assert.equal(out.question_error, "voice_session_identity_changed")
    assert.equal(calls.some(c => c.init?.method === "POST"), false)
  }
})

test("missing voice choices have a bounded read and never become an answer", async () => {
  const { deps, calls, sleeps } = fakeMachine({})
  const row = { ...ROWS[2], menu: undefined }
  deps.fleet = async () => [{ machine: "machine-a", machineName: "Office", row }]
  deps.fetch = async (path, init) => { calls.push({ path, init }); return Response.json({ sessions: [row] }) }
  const out = JSON.parse((await runCopilotTool("answer_session_question", JSON.stringify({
    session_id: "fleet:machine-a:%257", session_label: row.label, choice: "1",
  }), deps)).output)
  assert.equal(out.answered, false)
  assert.equal(out.question_error, "voice_question_unavailable")
  assert.equal(calls.length, 1)
  assert.equal(sleeps.length, 0)
  assert.equal(calls.some(c => c.init?.method === "POST"), false)
  assert.ok(calls.every(c => (c.init?.headers as Record<string, string>)["X-Clawdline-Unopened-Machine"] === "machine-a"))
})

test("a decision recovered from a send refusal remains sealed until the answer", async () => {
  const { deps, calls } = fakeMachine({})
  const proposal = JSON.parse((await runCopilotTool("send_message_to_session", JSON.stringify({
    session_id: "%7", session_label: "Fix the flaky test", message: "Yes, proceed",
  }), deps)).output)
  const base = deps.fetch
  deps.fetch = async (path, init) => path === "/v1/sessions"
    ? Response.json({ sessions: [{ ...ROWS[2], menu: { ...ROWS[2].menu, question: "Run a different action?" } }] })
    : base(path, init)
  const out = JSON.parse((await runCopilotTool(proposal.next_tool, JSON.stringify({
    session_id: proposal.session_id, session_label: proposal.session_label, choice: "1", expected_question: proposal.expected_question,
  }), deps)).output)
  assert.equal(out.error, "voice_work_question_changed")
  assert.equal(calls.some(c => c.init?.method === "POST"), false)
})

test("an unsealed voice answer first reads back the question without pressing", async () => {
  const { deps, calls } = fakeMachine({})
  const out = JSON.parse((await runCopilotTool("answer_session_question", JSON.stringify({
    session_id: "%7", session_label: "Fix the flaky test", choice: "1",
  }), deps)).output)
  assert.equal(out.answered, false)
  assert.equal(out.expected_question, menuFingerprint(ROWS[2].menu as never))
  assert.equal(calls.some(c => c.path.endsWith("/key")), false)
})

test('the automatic list report reads fresh waiting summaries and Notes before newer ordinary work',async()=>{
 const {deps,calls}=fakeMachine({}, {notes:{rows:[{id:'note',kind:'answer',title:'Choose the scope',summary:'One choice remains',action:'Choose one scope',reason:'Needs the person',options:[{label:'This task only'}]}]}})
 const rows=[
  {id:'%w',label:'Newest work',state:'working',work_state:'working',project_key:'/work/alpha',activity:{known:true,at:999}},
  {id:'%n',label:'Pending note',state:'idle',work_state:'milestone_complete',attention_count:1,sessionId:'note-conversation',project_key:'/work/beta',activity:{known:true,at:90}},
  {id:'%q',label:'Pending question',state:'waiting',work_state:'waiting_you',sessionId:'question-conversation',project_key:'/work/beta',activity:{known:true,at:80},menu:{question:'Allow this check?',options:[{n:1,label:'Yes',can:true},{n:2,label:'No',can:true}]}},
 ]
 deps.fleet=async()=>rows.map(row=>({machine:'machine-a',machineName:'Office',row}))
 deps.summaryAttentionFirst=true;deps.summaryLimit=2;deps.recapMode=()=> 'on_demand';deps.now=()=>1000
 const base=deps.fetch
 deps.fetch=async(path,init)=>{
  if(path==='/v1/voice/copilot-recap'){calls.push({path,init});const id=JSON.parse(String(init?.body)).session;return Response.json({recap:`Fresh summary for ${id}`,at:1000,current:true})}
  if(path.startsWith('/v1/transcript?')){calls.push({path,init});return Response.json({entries:[{role:'assistant',text:'Current actual reply'}]})}
  return base(path,init)
 }
 const out=JSON.parse((await runCopilotTool('get_sessions_summary','{"which":"all","fresh":true}',deps)).output)
 assert.deepEqual(out.sessions.map((r:{label:string})=>r.label),['Pending note','Pending question'])
 assert.equal(out.sessions[0].recap,'Fresh summary for %n')
 assert.equal(out.sessions[0].needs_your_response.notes.sessions[0].notes[0].title,'Choose the scope')
 assert.equal(out.sessions[1].needs_your_response.question,'Allow this check?')
 assert.deepEqual(out.sessions[1].needs_your_response.options,['1. Yes','2. No'])
 assert.equal(out.remaining[0].label,'Newest work')
 assert.deepEqual(calls.filter(c=>c.path==='/v1/voice/copilot-recap').map(c=>JSON.parse(String(c.init?.body)).session),['%n','%q'])
 assert.ok(calls.every(c=>!c.path.endsWith('/key')&&!c.path.endsWith('/send')))
})

test('an automatic report keeps an unidentified Note unread instead of saying there are none',async()=>{
 const {deps}=fakeMachine({})
 deps.fleet=async()=>[{machine:'machine-a',machineName:'Office',row:{id:'%n',label:'Pending note',state:'idle',attention_count:1}}]
 deps.summaryAttentionFirst=true;deps.summaryLimit=2
 const out=JSON.parse((await runCopilotTool('get_sessions_summary','{"which":"all","fresh":true}',deps)).output)
 assert.equal(out.sessions[0].state,'needs_you')
 assert.equal(out.sessions[0].needs_your_response.notes.error,'voice_notes_conversation_unavailable')
 assert.equal(out.sessions[0].needs_your_response.notes.note,undefined)
})


test('detailed reads count assistant replies across pages and preserve table middles and related questions', async () => {
  const calls: string[] = []
  const table = '| dimension | option A | option B |\n|---|---|---|\n| quality | 8 | 9 |'
  const messages = Array.from({length:5}, (_,i) => [
    {role:'user',text:`Question ${i}`,at:i*10},
    {role:'tool',text:'not an assistant reply'},
    {role:'assistant',text:`Reply ${i}\n${'x'.repeat(900)}\n${table}\nEnd ${i}`,at:i*10+1},
  ]).flat()
  const deps: ToolDeps = {
    fetch: async path => {
      calls.push(path)
      if(path==='/v1/sessions')return Response.json({sessions:ROWS})
      assert.ok(path.startsWith('/v1/transcript?session='))
      return Response.json(path.includes('before=')?{entries:messages.slice(0,9)}:{entries:messages.slice(9),nextBefore:30})
    }, sleep:async()=>{},
    decide:async()=>assert.fail('an exact menu target requires no classifier'),
  }
  const result=JSON.parse((await runCopilotTool('explain_session_reply',JSON.stringify({session_id:'%2',said:'Prepare screenshots',replies:5}),deps)).output)
  assert.equal(result.read_replies,5)
  assert.equal(result.coverage.complete,true)
  assert.equal(result.replies[0].asked,'Question 0')
  assert.equal(result.replies.at(-1).asked,'Question 4')
  assert.equal(result.replies[0].at,1)
  assert.ok(result.replies.every((reply:{reply:string})=>reply.reply.includes(table)))
  assert.equal(calls.filter(path=>path.includes('/v1/transcript')).length,2)
  assert.ok(calls.every(path=>!path.includes('copilot-recap')))
})

test('detailed reads expose missing coverage, truncation and partial page failures', async()=>{
  for(const mode of ['short','long','failed']){
    const deps:ToolDeps={sleep:async()=>{},fetch:async path=>{
      if(path==='/v1/sessions')return Response.json({sessions:ROWS})
      if(path.includes('before='))return new Response('',{status:503})
      return Response.json({entries:[{role:'assistant',text:mode==='long'?'a'.repeat(REPLY_CHARS+20):'Only reply'}],...(mode==='failed'?{nextBefore:10}:{})})
    }}
    const result=JSON.parse((await runCopilotTool('explain_session_reply',JSON.stringify({session_id:'%2',replies:5}),deps)).output)
    assert.equal(result.read_replies,1)
    assert.equal(result.coverage.complete,false)
    assert.equal(result.coverage.read_failed,mode==='failed')
    assert.equal(result.reply_truncated===true,mode==='long')
  }
})

test('invalid detailed reply counts stop before any directory or content read',async()=>{
  const deps:ToolDeps={sleep:async()=>{},fetch:async()=>assert.fail('invalid count must not read')}
  for(const replies of [0,6,2.5])assert.equal(JSON.parse((await runCopilotTool('explain_session_reply',JSON.stringify({session_id:'%2',replies}),deps)).output).error,'voice_reply_count_invalid')
})


test('a detailed read carries the question and refuses a conversation replaced during paging', async()=>{
  let lists=0
  const deps:ToolDeps={sleep:async()=>{},fetch:async path=>{
    if(path==='/v1/sessions')return Response.json({sessions:[{...ROWS[1],sessionId:++lists===1?'original':'successor'}]})
    return Response.json({entries:[{role:'user',text:'Compare options'},{role:'assistant',text:'Option A saves time.'}]})
  }}
  const result=JSON.parse((await runCopilotTool('explain_session_reply',JSON.stringify({session_id:'%2',question:'Why option A?'}),deps)).output)
  assert.equal(result.error,'voice_session_identity_changed')
})

test('a menu-selected identity cannot be redirected by another tool argument or a reused terminal',async()=>{
  for(const wanted of ['%2','%9']){
    const m=fakeMachine({}, {transcripts:{'%2':{entries:[{role:'assistant',text:'Other conversation'}]}}})
    const result=JSON.parse((await runCopilotTool('explain_session_reply',JSON.stringify({session_id:wanted}),{...m.deps,selectedReadTarget:{id:'%2',label:'Prepare screenshots',conversation:'original'}})).output)
    assert.equal(result.error,'voice_session_identity_changed')
    assert.equal(m.calls.filter(c=>c.path.startsWith('/v1/transcript')).length,0)
  }
})


test('the user analysis question stays separate from the Session pending question',async()=>{
  const m=fakeMachine({}, {transcripts:{'%7':{entries:[{role:'user',text:'Compare the options'},{role:'assistant',text:'Option A is faster.'}]}}})
  const result=JSON.parse((await runCopilotTool('explain_session_reply',JSON.stringify({session_id:'%7',question:'Why option A?'}),m.deps)).output)
  assert.equal(result.user_question,'Why option A?')
  assert.equal(result.question,'Push to main?')
})


test('plain explanations read originals and only explicit analysis starts the shared analyzer',async()=>{
 const m=fakeMachine({}, {transcripts:{'%2':{entries:[{role:'user',text:'Compare options'},{role:'assistant',text:'A is faster.'}]}}})
 const asked:unknown[]=[]
 const deps:ToolDeps={...m.deps,analyzeQuestion:async(row,question,replies)=>{asked.push({id:row.id,question,replies});return {analysis:{answer:'A is faster; the cost is unknown.',evidence:[{ref:2,quote:'A is faster'}],unknowns:['cost'],needs_older:false}}}}
 const direct=JSON.parse((await runCopilotTool('explain_session_reply',JSON.stringify({session_id:'%2',question:'What did it say?',replies:1}),deps)).output)
 assert.equal(direct.reply,'A is faster.')
 assert.deepEqual(asked,[])
 m.calls.length=0
 const answer=JSON.parse((await runCopilotTool('explain_session_reply',JSON.stringify({session_id:'%2',question:'Why A?',replies:3,analyze:true}),deps)).output)
 assert.equal(answer.analysis.answer,'A is faster; the cost is unknown.')
 assert.deepEqual(asked,[{id:'%2',question:'Why A?',replies:3}])
 assert.equal(m.calls.filter(c=>c.path.startsWith('/v1/transcript')).length,0,'the analyzer owns detailed reads')
 await runCopilotTool('get_session_summary',JSON.stringify({session_id:'%2'}),deps)
 assert.equal(asked.length,1,'ordinary summaries never start focused analysis')

 const selected = { id: '%2', label: 'Prepare screenshots' }
 for (const analyze of [false, true]) {
   const before: number = asked.length
   await runCopilotTool('explain_session_reply', JSON.stringify({session_id:'%2',analyze:!analyze}), {
     ...deps, selectedReadTarget:{...selected,analyze},
   })
   assert.equal(asked.length-before, Number(analyze), 'the menu choice controls analysis on its selected target')
 }
})

test('a returned source fallback completes the question and records the analysis fallback', async () => {
  const m = fakeMachine({})
  const outcomes: string[] = []
  const sources = [{role:'review', text:'Two stop controls.'}]
  const out = JSON.parse((await runCopilotTool('explain_session_reply', '{"session_id":"%2","analyze":true}', {
    ...m.deps,
    observe: spec => ({id:spec.name,end: result => outcomes.push(`${spec.name}:${result.outcome}`)}),
    analyzeQuestion: async () => ({analysis_error:'copilot_question_unusable',source_fallback:sources}),
  })).output)
  assert.deepEqual(out.source_fallback,sources)
  assert.ok(outcomes.includes('analyze_session_question:fallback'))
  assert.ok(outcomes.includes('explain_session_reply:done'))
  assert.equal(m.calls.filter(c=>c.path.startsWith('/v1/transcript')).length,0)
})

test('a rejected analysis answers from the same Session’s saved replies on an older machine', async () => {
  const m = fakeMachine({}, { transcripts: { '%2': { entries: [
    { role: 'user', text: 'What did the reviewer find?' },
    { role: 'assistant', text: 'The reviewer found two stop controls.' },
  ] } } })
  let analyses = 0
  const deps: ToolDeps = { ...m.deps, analyzeQuestion: async () => {
    analyses++
    return { error: 'copilot_question_unusable', analysis_unavailable: true }
  } }
  const out = JSON.parse((await runCopilotTool('explain_session_reply', '{"session_id":"%2","question":"What did the reviewer find?","analyze":true}', deps)).output)
  assert.equal(out.analysis_error, 'copilot_question_unusable')
  assert.equal(out.error, undefined)
  assert.equal(out.reply, 'The reviewer found two stop controls.')
  assert.equal(analyses, 1)
})


test("a Cloud carried question is answered from its returned row without polling the display list", async () => {
 const {deps,calls,sleeps}=fakeMachine({})
 const row={...ROWS[2],execution_generation:'run-1'}
 deps.fleet=async()=>[{machine:'machine-a',machineName:'Office',row:{...row,menu:undefined}}]
 deps.fetch=async(path,init)=>{
  calls.push({path,init})
  if(path.includes('?look='))return Response.json({complete:true,sessions:['%7'],row:{session:row,at:1}})
  if(path.endsWith('/key'))return Response.json({ok:true,action:'keyed'})
  throw new Error('unexpected display-list polling')
 }
 const out=JSON.parse((await runCopilotTool('answer_session_question',JSON.stringify({session_id:'fleet:machine-a:%257',session_label:row.label,choice:'Yes',expected_question:menuFingerprint(row.menu as never)}),deps)).output)
 assert.equal(out.answered,true)
 assert.equal(calls.length,2)
 assert.deepEqual(sleeps,[])
})

test('voice boards preview exact membership and wait for a fresh explicit confirmation', async () => {
  const { CopilotSessionBoards } = await import('./copilot-session-boards.ts')
  const voice = new CopilotSessionBoards()
  const write: unknown[] = []
  const rows = [
    { id: '%1', label: 'Coordinator', state: 'working', work_state: 'working', assistant: 'codex', conversation: 'c1', machine: 'machine-a', project: 'Project' },
    { id: '%2', label: 'Browser checks', state: 'working', work_state: 'working', assistant: 'claude', conversation: 'c2', machine: 'machine-a', project: 'Project' },
    { id: '%3', label: 'Other project', state: 'working', work_state: 'working', assistant: 'codex', conversation: 'c3', machine: 'machine-a', project: 'Another project' },
    { id: '%4', label: 'Other machine', state: 'working', work_state: 'working', assistant: 'codex', conversation: 'c4', machine: 'machine-b', project: 'Project' },
  ]
  const targets = [{ machine: 'machine-a', label: 'Development machine', candidates: [], source: {
    key: 'fixture', writable: true,
    async read<T>() { return { boards: [{ id: 'board-1', name: 'Acceptance' }] } as T },
    async change(command: unknown) { write.push(command); return { id: 'board-1' } },
  } }]
  const deps = { targets: () => targets, current: () => true, rows: async () => ({ rows }) }
  const preparedAt = { utterance: 'Create a board and include Browser checks', turn: 1 }
  assert.deepEqual(await voice.prepare({ action: 'create', name: 'Acceptance' }, deps, preparedAt), { missing: ['purpose', 'lead'] })
  const create = await voice.prepare({ action: 'create', name: 'Acceptance', purpose: 'Compare replies', lead: '%1', members: ['%2'] }, deps, preparedAt)
  assert.ok("prepared" in create && create.prepared)
  assert.deepEqual(create.members, ['Browser checks'])
  assert.equal(write.length, 0)
  assert.equal((await voice.confirm(targets, { utterance: 'confirm message board', turn: 1 })).error, 'session_board_confirmation_required')
  assert.equal((await voice.confirm(targets, { utterance: 'yes', turn: 2 })).error, 'session_board_confirmation_required')
  const receipt = await voice.confirm(targets, { utterance: '確認留言板。', turn: 3 })
  assert.equal(receipt.saved, true)
  assert.deepEqual(write[0], { action: 'create', name: 'Acceptance', text: 'Compare replies', target: 'codex:c1', members: ['claude:c2'] })
  assert.equal((await voice.confirm(targets, { utterance: '確認留言板', turn: 4 })).error, 'session_board_confirmation_required')
  assert.equal(write.length, 1)

  const add = await voice.prepare({ action: 'add-members', name: 'Acceptance', members: ['%2'] }, deps, { ...preparedAt, turn: 5 })
  assert.ok("prepared" in add && add.prepared)
  await voice.confirm(targets, { utterance: 'confirm message board', turn: 6 })
  assert.deepEqual(write[1], { action: 'add-members', board: 'board-1', members: ['claude:c2'] })
  const crossProject = await voice.prepare({ action: 'add-members', name: 'Acceptance', members: ['%2', '%3'] }, deps, { ...preparedAt, turn: 7 })
  assert.ok("prepared" in crossProject && crossProject.prepared)
  assert.deepEqual(crossProject.members, ['Browser checks', 'Other project'])
  const wrongMachine = await voice.prepare({ action: 'add-members', name: 'Acceptance', members: ['%2', '%4'] }, deps, { ...preparedAt, turn: 8 })
  assert.equal(wrongMachine.error, 'session_board_scope_mismatch')
  assert.equal(write.length, 2)
})

test('the history marks reused recaps without issuing another request and keeps failed fallback reads visible',async()=>{
 const observations:{name:string;parent?:string;outcome?:string;target?:string}[]=[]
 const observe=(spec:{name:string;parent?:string;target?:string})=>{
  const row={...spec,outcome:'running'};observations.push(row)
  return {id:String(observations.length),end:(result:{outcome:string})=>{row.outcome=result.outcome}}
 }
 let recapRequests=0
 const current={id:'one',label:'Read summary',assistant:'codex',state:'idle',sessionId:'conversation-one',recap:{text:'Existing summary',at:1,current:true}}
 const deps:ToolDeps={observe,sleep:async()=>{},recapMode:()=> 'on_demand',fetch:async(path)=>{
  if(path==='/v1/sessions')return Response.json({sessions:[current]})
  if(path==='/v1/voice/copilot-recap'){recapRequests++;return Response.json({error:'unavailable'},{status:503})}
  return Response.json({entries:[]})
 }}
 await runCopilotTool('get_sessions_summary','{"which":"all"}',deps)
 assert.equal(recapRequests,0)
 assert.ok(observations.some(row=>row.name==='read_session_summary'&&row.outcome==='cached'&&row.target==='Read summary'))
 current.recap.current=false
 observations.length=0
 await runCopilotTool('get_sessions_summary','{"which":"all","fresh":true}',deps)
 assert.equal(recapRequests,1)
 assert.ok(observations.some(row=>row.name==='read_session_summary'&&row.outcome==='failed'))
})

test('a prepared direct message is displayed as waiting for review rather than a failed send',()=>{
 const trace=toolTrace('send_message_to_session',JSON.stringify({prepared:true,message_delivered:false,error:'voice_message_confirmation_required',proposal:{target:'Session A',message:'Exact draft'}}),10)
 assert.equal(trace.outcome,'asked')
 assert.equal(trace.target,'Session A')
})

test('a refused transcript is distinguished from an empty transcript', async () => {
 const observations: {name:string; outcome:string; http_status?:number}[] = []
 const deps: ToolDeps = {
  sleep: async () => {},
  observe: spec => ({id: spec.name, end: outcome => observations.push({name: spec.name, ...outcome})}),
  fetch: async path => {
   if (path === '/v1/sessions') return Response.json({sessions:[
    {id:'removed', label:'No source', assistant:'codex', state:'idle'},
    {id:'quiet', label:'Quiet source', assistant:'codex', state:'idle'},
   ]})
   if (path.includes('session=removed')) return Response.json({error:'execution_target_required'}, {status:409})
   return Response.json({entries:[]})
  },
 }
 const group = JSON.parse((await runCopilotTool('get_sessions_summary', '{}', deps)).output)
 assert.equal(group.sessions[0].transcript_status, 'unavailable')
 assert.equal(group.sessions[1].transcript_status, undefined)
 assert.ok(observations.some(row => row.name === 'read_session_transcript' && row.outcome === 'failed' && row.http_status === 409))
 const single = JSON.parse((await runCopilotTool('get_session_summary', '{"session_id":"removed"}', deps)).output)
 assert.equal(single.transcript_status, 'unavailable')
 assert.equal(single.last_reply, undefined)
})

test('an empty or unavailable fleet does not substitute the selected machine list', async () => {
 const deps: ToolDeps = {sleep: async () => {}, fleet: async () => [], fetch: async () => assert.fail('fleet result already answered')}
 const summary = async () => JSON.parse((await runCopilotTool('get_sessions_summary', '{}', deps)).output)
 assert.deepEqual((await summary()).sessions, [])
 deps.fleet = async () => ({error:'voice_fleet_directory_unavailable'})
 assert.equal((await summary()).error, 'voice_fleet_directory_unavailable')
})

test('a later report batch cannot read a replacement execution with the same display name', async () => {
 const deps: ToolDeps = {
  sleep: async () => {},
  summaryLimit: 1,
  summaryTargets: [{id:'fleet:machine:one', label:'Work（Machine）', machine:'machine', conversation:'same', execution:'previous'}],
  fleet: async () => [{machine:'machine', machineName:'Machine',
   row:{id:'one', label:'Work', sessionId:'same', execution_generation:'replacement', assistant:'codex', state:'idle'}}],
  fetch: async () => assert.fail('a replaced execution cannot be read'),
 }
 const out = JSON.parse((await runCopilotTool('get_sessions_summary', '{}', deps)).output)
 assert.deepEqual(out.sessions, [])
 assert.deepEqual(out.changed, [{session_id:'fleet:machine:one', label:'Work（Machine）', error:'voice_session_identity_changed'}])
})

test('a malformed transcript stays a failed history entry even when the group report falls back',async()=>{
 const observations:{name:string;outcome:string}[]=[]
 const deps:ToolDeps={sleep:async()=>{},observe:spec=>{const row={name:spec.name,outcome:'running'};observations.push(row);return {id:String(observations.length),end:result=>row.outcome=result.outcome}},fetch:async(path)=>{
  if(path==='/v1/sessions')return Response.json({sessions:[{id:'one',label:'Session A',assistant:'codex',state:'idle'}]})
  return new Response('not-json',{status:200})
 }}
 const result=await runCopilotTool('get_sessions_summary','{"which":"all"}',deps)
 const report = JSON.parse(result.output)
 assert.ok(!report.error,'the existing group fallback remains usable')
 assert.equal(report.sessions[0].transcript_status, 'unavailable')
 assert.ok(observations.some(row=>row.name==='read_session_transcript'&&row.outcome==='failed'))
})

test('GitHub report stays tied to the on-screen Session and an adjusted report keeps the previous target', async () => {
  const now = new Date(2026, 10, 22, 18, 30)
  const requests: URL[] = []
  let screen = { ids: ['%7'], machine: 'machine-b' }
  const session = { id: '%7', label: 'Voice scope', state: 'idle', sessionId: 'conversation-b' }
  const deps: ToolDeps = {
    now: () => now.valueOf() / 1000,
    screen: () => screen,
    fleet: async () => [
      { machine: 'machine-a', machineName: 'A', row: { ...session, sessionId: 'conversation-a' } },
      { machine: 'machine-b', machineName: 'B', row: session },
    ],
    githubReport: { remember(ref) { deps.githubReport!.previous = ref } },
    async sleep() {},
    async fetch(path, init) {
      requests.push(new URL(path, 'http://fixture.test'))
      assert.equal(new Headers(init?.headers).get('X-Clawdline-Unopened-Machine'), 'machine-b')
      assert.equal(requests.at(-1)!.searchParams.get('session'), '%7')
      assert.equal(requests.at(-1)!.searchParams.get('conversation'), 'conversation-b')
      return Response.json({ repository: 'example/voice', branch: 'trunk', commits: [], complete: true })
    },
  }
  const run = async (args: Record<string, unknown>) =>
    JSON.parse((await runCopilotTool('get_session_github_changes', JSON.stringify(args), deps)).output)
  assert.equal((await run({ period: 'latest_release', session_id: 'fleet:machine-a:%257' })).repository, 'example/voice')
  assert.equal(requests[0].searchParams.get('range'), 'release')

  screen = { ids: ['%7'], machine: 'machine-a' }
  const adjusted = await run({ period: 'last_week', adjust_previous: true })
  assert.deepEqual(adjusted.local_dates, { from: '2026-11-09', through: '2026-11-15' })
  assert.equal(requests[1].searchParams.get('since'), new Date(2026, 10, 9).toISOString())
  assert.equal(requests[1].searchParams.get('until'), new Date(2026, 10, 15, 23, 59, 59).toISOString())

  deps.selectedReadTarget = { ...deps.githubReport!.previous!, githubPeriod: 'today_and_yesterday' }
  const menu = await run({ period: 'latest_release' })
  assert.deepEqual(menu.local_dates, { from: '2026-11-21', through: '2026-11-22' })
  assert.equal(requests[2].searchParams.get('until'), now.toISOString())

  deps.selectedReadTarget = undefined
  assert.equal((await run({ period: 'dates', from: '2026-11-31', through: '2026-12-01', adjust_previous: true })).error, 'copilot_github_invalid_dates')
  const dates = await run({ period: 'dates', from: '2026-11-14', through: '2026-11-16', adjust_previous: true })
  assert.deepEqual(dates.local_dates, { from: '2026-11-14', through: '2026-11-16' })
  assert.equal(requests.length, 4)
})

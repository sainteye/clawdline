// The relay seam's writes: `node --test web/console/src/cloud/*.test.ts`.
//
// A fake CloudClient stands in for the copied one. Each method records what it
// was asked and answers the way the copied client does: the machine's own body on
// success, a `CloudFailure`-shaped rejection otherwise — code, layer, status
// and the envelope's `ref` — so what is asserted here is what the page's
// readers (`ClawdlineClient`, `start-bridge.ts`, `waiting-bridge.ts`) are
// handed.
import { test } from "node:test"
import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import type { TranscriptPage } from "@clawdline/contract"
import { ApiClient, LocalHttpTransport } from "../../../core/src/api-client.ts"
import { TransportError } from "../../../core/src/refusal.ts"
import { CloudRelayTransport } from "./api-transport.ts"
import { RelayReader, TRANSCRIPT_EXPECT_MS, TRANSCRIPT_EXPECT_REREAD_MS, type CloudEvent, type CloudIdentity, type CloudRow } from "./relay-reader.ts"
import { CARRIED_READS, RelayWriter, writeRoute, type CloudWriteClient } from "./relay-writer.ts"
import { runCopilotTool, toolTrace } from "../realtime/copilot-tools.ts"
// The copied client's own failure constructor: what the machine's refusal really becomes.
import { failureFromMac } from "./cloud-failure.ts"
import { CatalogCloudClient } from "./refusal-client.js"
import { CloudClient } from "./cloud-runtime.ts"
import japanese from "../../public/catalogs/ja.json" with { type: "json" }
import { activateCatalog, catalogRefusalDetail, resetCatalogForTest } from "../catalog.ts"

type Call = [string, ...unknown[]]

/** A question's name, as `session/fingerprint.ts` and `session.MenuFingerprint` write one. */
const FINGERPRINT = "8eca80fffc9359d5f0fca31f3e36b741bd50218b658fc086f05931747bd4c5ce"
/** The words the Go daemon's descriptor lists (`cloudops.Implemented`), the ones these tests use. */
// A durable exact-execution action needs the machine to declare its own word as well as
// `session-receipt` (20f03679); the daemon lists the two naming commands (cloudops ops_local_commands.go).
const GO_DAEMON = { machine: { commands: ["send", "answer", "key", "end", "archive-session", "interrupt", "focus", "smart-title", "title", "codegraph-guidance", "session-receipt"] } }
const EXECUTION = "0123456789abcdef0123456789abcdef"
/** The envelope a failure was sent under: sealed, written, and so possibly run. */
const REF = { sender: "web_abcdef123456", seq: 12, request: null }

function refusal(code: string, fields: Record<string, unknown> = {}) {
  return Object.assign(new Error(code + " (English, never shown)"), { code, layer: "mac_preflight", ...fields })
}

class FakeClient implements CloudWriteClient {
  ready = true
  allowWrites = true
  macCapabilities = new Set<string>()
  descriptors = new Map<string, { machine: { commands?: string[]; name?: string; platform?: string } }>([["mac-a", GO_DAEMON]])
  machineDescriptors = new Map<string, unknown>()
  orchestratorSnapshots = new Map<string, unknown>()
  sessionInventoryByMachine = new Map<string, unknown>()
  rows: CloudRow[] = []
  calls: Call[] = []
  transcriptAsks = 0
  signature = "1-1"
  fail: Record<string, Error | undefined> = {}
  listPresentationsForMachine?: (machine: string, signal: AbortSignal, options?: { fresh?: boolean }) => Promise<unknown>
  voiceHostFor?: CloudWriteClient["voiceHostFor"]
  voiceFor?: CloudWriteClient["voiceFor"]
  /** What `_machineRequestAs` settles with, as the copied client resolves a payload's `body`. */
  machineAnswer: unknown = undefined
  videoReply: Record<string, unknown> | null = null
  documentReply: Record<string, unknown> | null = null
  events(_listener: (event: CloudEvent) => void) {
    return () => {}
  }
  async sessions() {
    return { sessions: this.rows, at: 100, scan: { emptyAuthoritative: true, recovering: [], failures: [] } }
  }
  async transcript() {
    this.transcriptAsks += 1
    return { id: "s1", entries: [], signature: this.signature, evidence: "transcript", nextAfter: 42 }
  }
  machineDescriptor(machine: string) {
    return this.descriptors.get(machine) ?? null
  }
  private act(name: string, args: unknown[], body: unknown): Promise<unknown> {
    this.calls.push([name, ...args])
    const failure = this.fail[name]
    return failure ? Promise.reject(failure) : Promise.resolve(body)
  }
  send(identity: CloudIdentity, text: string, images: string[]) {
    return this.act("send", [identity, text, images], {
      ok: true, id: identity.session, action: "typed", optimisticIdentity: identity, optimisticRequest: "r-1",
    })
  }
  answer(identity: CloudIdentity, key: string) {
    return this.act("answer", [identity, key], { type: "envelope" })
  }
  _read(identity: CloudIdentity, type: string, extra: Record<string, unknown>, answer: string, timeoutMs?: number, options?: unknown) {
    return this.act("_read", [identity, type, extra, answer, timeoutMs, options], type === "document"
      ? this.documentReply ?? { scope: "project", path: "demo.md", media_type: "text/markdown; charset=utf-8", byte_count: 7, data: "IyBEZW1vCg==" }
      : type === "video" ? this.videoReply
      : type === "documents" ? { documents: [{ scope: "project", path: "demo.md", bytes: 7, modified: 1 }] }
      : { ok: true, id: identity.session, action: "keyed" })
  }
  end(identity: CloudIdentity, acceptLoss: boolean, version: string) {
    return this.act("end", [identity, acceptLoss, version], { ok: true, id: identity.session, action: "closed" })
  }
  focus(identity: CloudIdentity) {
    return this.act("focus", [identity], { ok: true, id: identity.session })
  }
  info(identity: CloudIdentity) {
    return this.act("info", [identity], { info: { session: { id: identity.session } } })
  }
  infoSummary(identity: CloudIdentity) {
    return this.act("infoSummary", [identity], { info: { session: { id: identity.session } } })
  }
  git(identity: CloudIdentity) {
    return this.act("git", [identity], { git: { branch: "main", ahead: 0, behind: 0, clean: true, files: [] } })
  }
  screen(identity: CloudIdentity) {
    return this.act("screen", [identity], { screen: { id: identity.session, backend: "iterm2", channel: "on-demand", captures: 0, pending: true, readable: true } })
  }
  places(machine: string) {
    return this.act("places", [machine], { places: [{ id: "mac-a\u0000p1", label: "api" }], assistants: [{ id: "claude" }] })
  }
  pastSessions(place: string, assistant: string, cursor?: string) {
    return this.act("pastSessions", cursor ? [place, assistant, cursor] : [place, assistant], { sessions: [] })
  }
  startPlace(place: string, assistant: string, model: string) {
    return this.act("startPlace", [place, assistant, model], { ok: true, id: "new-1", backend: "iterm" })
  }
  resumePlace(place: string, past: string, assistant: string, requestId?: string) {
    return this.act("resumePlace", [place, past, assistant, requestId], { ok: true, id: "new-2", backend: "iterm" })
  }
  voice(audio: string, rate: number) {
    return this.act("voice", [audio, rate], { text: "hello there", ms: 900 })
  }
  voiceHost() {
    return this.act("voiceHost", [], { machine: "mac-a" }) as Promise<{ machine: string }>
  }
  setVoiceHost(machine: string) {
    this.fail.voice = undefined
    return this.act("setVoiceHost", [machine], {})
  }
  pushSubscribe(subscription: unknown) {
    return this.act("pushSubscribe", [subscription], { ok: true, id: "sub-1" })
  }
  pushUnsubscribe(id: string) {
    return this.act("pushUnsubscribe", [id], { ok: true })
  }
  pushTest(session: string | null) {
    return this.act("pushTest", [session], { ok: true, sent: 1, failed: 0 })
  }
  createSchedule(schedule: unknown) {
    return this.act("createSchedule", [schedule], { ok: true, schedule: { id: "sch-9", title: "a schedule" }, dispatch_enabled: true })
  }
  _scheduleBody(schedule: unknown) {
    return { machine: "mac-a", schedule: schedule as Record<string, unknown> }
  }
  _place(value: unknown) {
    if (value === "cloud-p1") return { machine: "mac-a", id: "p1", path: "/repo" }
    throw refusal("not_found", { status: 404, layer: "browser" })
  }
  _machineRequest(machine: string, word: string, body: Record<string, unknown>, kind: "read" | "action", timeoutMs?: number) {
    const args: unknown[] = [machine, word, body, kind]
    if (timeoutMs !== undefined) args.push(timeoutMs)
    return this.act("_machineRequest", args,
      word === "chrome-settings" ? this.machineAnswer ?? { ok: true } :
      word === "schedule-run" ? { ok: true, task_id: "t-1" } :
      word === "intents" ? { draft: { place_id: "p1", kind: "work", title: "Voice draft" }, ms: 7 } :
      word === "documents" ? { documents: [{ scope: "project", path: "demo.md", bytes: 7, modified: 1 }] } :
      word === "document" ? { scope: "project", path: "demo.md", media_type: "text/markdown; charset=utf-8", byte_count: 7, data: "IyBEZW1vCg==" } :
      word === "work.v2.image" ? { id: body.id, media_type: "image/png", data: "iVBORw==" } : { ok: true })
  }
  _machineRequestAs(request: string, machine: string, word: string, body: Record<string, unknown>, kind: "read" | "action", timeoutMs?: number) {
    const args: unknown[] = [request, machine, word, body, kind]
    if (timeoutMs !== undefined) args.push(timeoutMs)
    return this.act("_machineRequestAs", args, this.machineAnswer ?? { ok: true })
  }
  updateSchedule(id: string, schedule: unknown) {
    return this.act("updateSchedule", [id, schedule], { ok: true, schedule: { id, title: "a schedule" } })
  }
  deleteSchedule(id: string) {
    return this.act("deleteSchedule", [id], { ok: true, deleted: id })
  }
  runSchedule(id: string) {
    return this.act("runSchedule", [id], { ok: true, task_id: "t-1" })
  }
  createSnippet(snippet: unknown, identity: CloudIdentity) {
    return this.act("createSnippet", [snippet, identity], { id: "sn-9", title: "a title", body: "a body", scope: "global", position: 0 })
  }
  updateSnippet(id: string, snippet: unknown, identity: CloudIdentity) {
    return this.act("updateSnippet", [id, snippet, identity], { id, title: "a title", body: "a body", scope: "global", position: 0 })
  }
  deleteSnippet(id: string, identity: CloudIdentity) {
    return this.act("deleteSnippet", [id, identity], { ok: true, deleted: id })
  }
  orderSnippets(scope: string, project: string, order: string[], identity: CloudIdentity) {
    return this.act("orderSnippets", [scope, project, order, identity], { ok: true, scope, snippets: [] })
  }
  image(identity: CloudIdentity, id: string) {
    return this.act("image", [identity, id], { id, media_type: "image/png", bytes: new Uint8Array([137, 80, 78, 71]) }) as Promise<{
      id: string
      media_type: string
      bytes: Uint8Array
    }>
  }
}

function row(session: string, extra: Record<string, unknown> = {}): CloudRow {
  return { id: session, machine: "mac-a", session, identity: { machine: "mac-a", session }, execution_generation: EXECUTION, state: "idle", ...extra }
}

function seam(client: FakeClient, clock = { t: 1_000 }, fleet = false, featureWaitMs = 5_000, onClosed?: (destination: { machineID: string; sessionID: string; executionGeneration: string }) => void) {
  const reader = new RelayReader("mac-a", { now: () => clock.t,
    featureWaitMs, onClosed,
    ...(fleet ? { fleetTarget: () => ({ machineID: "mac-a", sessionID: "s1", executionGeneration: EXECUTION }),
      admitFleetMutation: async () => {} } : {}) })
  const writer = new RelayWriter(reader.writeHost, { now: () => clock.t, requestID: () => "req-1" })
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  return { reader, clock }
}

test("the typed client keys every lifecycle action on Local HTTP and Cloud", async () => {
  const client = new FakeClient()
  client.rows = ["interrupt", "close", "archive"].map((id) => row(id, { closeability: { version: "cv" } }))
  const { reader } = seam(client)
  const localKeys: string[] = []
  const local = new LocalHttpTransport(() => async (_input, init) => {
    localKeys.push(new Headers(init?.headers).get("Idempotency-Key") ?? "")
    return Response.json({ ok: true })
  })
  const cloud = new CloudRelayTransport(reader, () => client)
  const run = async (api: ApiClient) => {
    assert.equal((await api.interrupt("interrupt")).ok, true)
    assert.equal((await api.close("close")).ok, true)
    assert.equal((await api.archive("archive")).ok, true)
    assert.equal((await api.interrupt("interrupt", "caller-key")).ok, true)
  }
  await run(new ApiClient({ transport: local }))
  await run(new ApiClient({ transport: cloud }))
  const actions = client.calls.filter(([call]) => call === "_read")
  assert.deepEqual(actions.map(([, , word]) => word), ["interrupt", "end", "archive-session", "interrupt"])
  for (const keys of [localKeys, actions.map(([, , , fields]) => (fields as { request: string }).request)]) {
    for (const key of keys.slice(0, 3)) assert.match(key, /^web-[a-f0-9]{32}$/)
    assert.equal(new Set(keys).size, 4)
    assert.equal(keys[3], "caller-key")
  }
})

test("a default Cloud read forwards caller aborts through the writer", { timeout: 1500 }, async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  for (const failure of [
    new DOMException("Canceled", "AbortError"),
    Object.assign(new Error("Canceled"), { code: "cloud_read_abandoned" }),
  ]) {
    const controller = new AbortController()
    let requested = () => {}
    const started = new Promise<void>((resolve) => { requested = resolve })
    client._machineRequest = (...args: Parameters<NonNullable<CloudWriteClient["_machineRequest"]>>) => {
      assert.equal(args[1], "update")
      const signal = args[5]?.signal
      requested()
      if (signal !== controller.signal) return Promise.reject(new Error("caller signal missing"))
      return new Promise((_, reject) => signal.addEventListener("abort", () => reject(failure), { once: true }))
    }
    const request = assert.rejects(reader.fetch("/v1/update", { signal: controller.signal }), (error) => error === failure)
    await started
    controller.abort()
    await request
  }
})

test("ApiClient timeoutMs abandons a pending Cloud read", { timeout: 1500 }, async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] })
  const client = new FakeClient()
  const { reader } = seam(client)
  let received = () => {}
  const started = new Promise<void>((resolve) => { received = resolve })
  client._machineRequest = (...args: Parameters<NonNullable<CloudWriteClient["_machineRequest"]>>) => {
    const signal = args[5]?.signal
    received()
    if (!signal) return Promise.resolve({ ok: true })
    return new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason), { once: true }))
  }
  const api = new ApiClient({ transport: new CloudRelayTransport(reader, () => client), timeoutMs: 10 })
  const stopped = assert.rejects(api.providerQuotas(), (error) =>
    error instanceof TransportError && (error.cause as Error)?.name === "AbortError")
  await started
  t.mock.timers.tick(10)
  await stopped
})

test("a Cloud Request carries its action key, JSON body and cancellation together", { timeout: 1500 }, async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const controller = new AbortController()
  const input = new Request("https://fixture.invalid/v1/computer/control", {
    method: "POST",
    body: JSON.stringify({ action: "takeover", panel_id: "fixture-panel" }),
    headers: { "Idempotency-Key": "fixture-key", "Content-Type": "application/json" },
    signal: controller.signal,
    cache: "no-store",
  })
  let received: (args: unknown[]) => void = () => {}
  const sent = new Promise<unknown[]>((resolve) => { received = resolve })
  client._machineRequestAs = (...args: Parameters<NonNullable<CloudWriteClient["_machineRequestAs"]>>) => {
    received(args)
    const signal = args[6]?.signal
    if (!signal) return Promise.resolve({ ok: true })
    return new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason), { once: true }))
  }
  const pending = reader.fetch(input, { body: undefined })
  const fields = await sent
  const canceled = assert.rejects(pending, { name: "AbortError" })
  controller.abort()
  await canceled
  assert.deepEqual(fields, [
    "fixture-key", "mac-a", "computer-control", { item: { action: "takeover", panel_id: "fixture-panel" } },
    "action", undefined, { signal: input.signal },
  ])
  assert.equal(input.signal.aborted, true)
})

const post = (body: unknown, headers: Record<string, string> = {}): RequestInit => ({
  method: "POST",
  headers: { "Content-Type": "application/json", ...headers },
  body: JSON.stringify(body),
})

async function json<T = Record<string, unknown>>(res: Response): Promise<T> {
  return (await res.json()) as T
}

test("each console route is the Cloud word the machine lists, and nothing else", () => {
  const cases: [string, string, string | null][] = [
    ["POST", "/v1/sessions/s%201/send", "send"],
    ["POST", "/v1/sessions/s1/key", "answer"],
    ["POST", "/v1/sessions/s1/close", "end"],
    ["POST", "/v1/sessions/s1/archive", "archive-session"],
    ["GET", "/v1/sessions/archived", "archived-sessions"],
    ["GET", "/v1/sessions/s1/documents", "documents"],
    ["GET", "/v1/sessions/s1/documents/project/demo.md", "document"],
    ["POST", "/v1/sessions/archived/restore", "restore-archived"],
    ["POST", "/v1/sessions/archived/forget", "forget-archived"],
    ["POST", "/v1/sessions/s1/focus", "focus"],
    ["POST", "/v1/places/p1/start", "start"],
    ["POST", "/v1/places/p1/start/codex/gpt-5", "start"],
    ["POST", "/v1/places/p1/resume/abc", "resume"],
    ["POST", "/v1/places/p1/resume/claude/abc", "resume"],
    ["POST", "/v1/voice", "voice"],
    ["POST", "/v1/voice/preview", "voice-preview"],
    ["GET", "/v1/voice/source", "voice"],
    ["GET", "/v1/places", "places"],
    ["GET", "/v1/settings/default-models", "default-models"],
    ["GET", "/v1/settings/voice", "voice-settings"],
    ["POST", "/v1/settings/default-models", "default-models-update"],
    ["POST", "/v1/settings/voice", "voice-settings-update"],
    ["GET", "/v1/notification-rules", "notification-rules"],
    ["POST", "/v1/notification-rules", "notification-rules-update"],
    ["GET", "/v1/settings/work-gates", "work-gate-settings"],
    ["GET", "/v1/settings/workflow", "workflow-settings"],
    ["GET", "/v1/settings/integrations", "integration-settings"],
    ["POST", "/v1/settings/work-gates", "work-gate-settings-update"],
    ["POST", "/v1/settings/workflow", "workflow-settings-update"],
    ["POST", "/v1/settings/integrations", "integration-settings-update"],
    ["GET", "/v1/integrations/github", "github-connection"],
    ["POST", "/v1/integrations/github/device", "github-connect"],
    ["DELETE", "/v1/integrations/github", "github-disconnect"],
    ["GET", "/v1/integrations/jira", "jira-connection"],
    ["POST", "/v1/integrations/jira", "jira-connect"],
    ["DELETE", "/v1/integrations/jira", "jira-disconnect"],
    ["GET", "/v1/integrations/jira/projects", "jira-projects"],
    ["POST", "/v1/issue-sync/w1/retry", "issue-sync.retry"],
    ["POST", "/v1/update/apply", "update-apply"],
    ["POST", "/v1/board", "board-command"],
    ["GET", "/v1/places/p1/sessions/claude", "past-sessions"],
    ["GET", "/v1/artifacts/images/img-1", "image"],
    ["POST", "/v1/sessions/s1/interrupt", "interrupt"],
    ["POST", "/v1/sessions/s1/smart-title", "smart-title"],
    ["POST", "/v1/sessions/s1/title", "title"],
    ["POST", "/v1/push/subscribe", "push-subscribe"],
    ["POST", "/v1/push/unsubscribe", "push-unsubscribe"],
    ["POST", "/v1/push/test", "push-test"],
    ["POST", "/v1/orchestrator/schedules", "schedule-create"],
    ["PATCH", "/v1/orchestrator/schedules/sch-1", "schedule-update"],
    ["DELETE", "/v1/orchestrator/schedules/sch-1", "schedule-delete"],
    ["POST", "/v1/orchestrator/schedules/sch-1/run", "schedule-run"],
    ["POST", "/v1/projects/%2Frepo/worktrees/refresh", "project-worktree-lifecycle-refresh"],
    ["DELETE", "/v1/projects/%2Frepo/worktrees/wt-0123456789abcdef01234567", "project-worktree-remove"],
    ["POST", "/v1/projects/cloud-p1/memory/release-local/review", "project-memory-review"],
    ["POST", "/v1/projects/cloud-p1/memory/release-local/restore", "project-memory-restore"],
    ["PUT", "/v1/projects/cloud-p1/files/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "project-file-save"],
    ["POST", "/v1/projects/cloud-p1/antigravity-consent", "project-antigravity-consent-change"],
    ["POST", "/v1/projects/cloud-p1/unify", "project-unify-apply"],
 ["POST","/v1/projects/cloud-p1/codegraph","project-codegraph-build"],
 ["POST","/v1/sessions/s1/codegraph","session-codegraph-build"],
    // The plan is a read, answered by `relay-reader.ts`.
    ["GET", "/v1/projects/cloud-p1/unify", null],
    // The list is a read and is answered by `relay-reader.ts`, not here, and
    // so is one schedule in full — which this machine has no route for at all.
    ["GET", "/v1/orchestrator/schedules", null],
    ["GET", "/v1/orchestrator/schedules/sch-1", null],
    ["POST", "/v1/orchestrator/schedules/sch-1", null],
    ["DELETE", "/v1/orchestrator/schedules", null],
    ["POST", "/v1/snippets", "snippet-create"],
    ["PATCH", "/v1/snippets/sn-1", "snippet-update"],
    ["DELETE", "/v1/snippets/sn-1", "snippet-delete"],
    ["POST", "/v1/snippets/order", "snippet-order"],
    // `order` is a name no snippet id may be, on this side as on the machine's
    // (internal/transport/http/snippets.go says so of its own mux), so the
    // group's order is never parsed as a snippet called "order".
    ["PATCH", "/v1/snippets/order", null],
    ["DELETE", "/v1/snippets/order", null],
    // The list is a read and is answered by `relay-reader.ts`, not here.
    ["GET", "/v1/snippets", null],
    ["GET", "/v1/snippets/sn-1", null],
    ["POST", "/v1/snippets/sn-1", null],
    // The key is a read and is answered by `relay-reader.ts`, not here.
    ["GET", "/v1/push/key", null],
    ["POST", "/v1/push/key", null],
    ["GET", "/v1/sessions", null],
    ["GET", "/v1/transcript", null],
    ["POST", "/v1/orchestrator/tasks", null],
    ["DELETE", "/v1/sessions/s1/send", null],
    ["POST", "/v1/places/p1/resume", null],
  ]
  for (const [method, path, word] of cases) {
    assert.equal(writeRoute(method, path)?.word ?? null, word, method + " " + path)
  }
  assert.deepEqual(writeRoute("POST", "/v1/sessions/s%201/send"), { op: "send", word: "send", session: "s 1" })
  assert.deepEqual(writeRoute("POST", "/v1/places/p1/resume/claude/abc"), {
    op: "resume", word: "resume", place: "p1", assistant: "claude", past: "abc", persona: "",
  })
  assert.deepEqual(writeRoute("POST", "/v1/sessions/s1/interrupt"), {
    op: "interrupt", word: "interrupt", session: "s1",
  })
  assert.equal(writeRoute("POST", "/v1/sessions/s1/rename")?.op, "uncarried")
  assert.deepEqual(writeRoute("POST", "/v1/sessions/s1/smart-title"), {
    op: "smart-title", word: "smart-title", session: "s1",
  })
  assert.equal(writeRoute("GET", "/v1/work/v2/images/img-1")?.word, "work.v2.image")
  assert.equal(writeRoute("POST", "/v1/work/v2/items/w1/images")?.word, "work.v2.image-create")
  assert.equal(writeRoute("POST", "/v1/work/v2/items/w1/persona-suggestion")?.word, "work.v2.persona-suggestion")
  assert.equal(writeRoute("POST", "/v1/work/v2/items/w1/gate-decision")?.word, "work.v2.gate-decision")
  assert.equal(writeRoute("POST", "/v1/work/v2/items/w1/gate-purge")?.word, "work.v2.gate-purge")
  assert.equal(writeRoute("DELETE", "/v1/work/v2/items/w1/images/img-1")?.word, "work.v2.image-delete")
  assert.equal(writeRoute("POST", "/v1/work/v2/session-todos/%251/t1/images")?.word, "work.v2.todo-image-create")
})

test("a Cloud document link reads bytes on its named machine and rejects another machine", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const list = await reader.fetch("/v1/sessions/s1/documents?machine=mac-a")
  assert.equal(list.status, 200)
  assert.deepEqual(await json(list), { documents: [{ scope: "project", path: "demo.md", bytes: 7, modified: 1 }] })
  const document = await reader.fetch("/v1/sessions/s1/documents/project/demo.md?machine=mac-a")
  assert.equal(document.status, 200)
  assert.equal(document.headers.get("content-type"), "text/markdown; charset=utf-8")
  assert.equal(await document.text(), "# Demo\n")
  assert.equal(client.calls.some((call) => call[0] === "_machineRequest" && (call[2] === "document" || call[2] === "documents")), false)
  const listing = client.calls.find((call) => call[0] === "_read" && call[2] === "documents")
  assert.deepEqual(listing?.slice(1, 5), [{ machine: "mac-a", session: "s1" }, "documents", {}, "documents"],
    "the listing uses the Session channel and its legacy answer name")
  const read = client.calls.find((call) => call[0] === "_read" && call[2] === "document")
  assert.deepEqual(read?.[1], { machine: "mac-a", session: "s1" }, "the document answer returns on the Session channel")
  assert.deepEqual({ ...(read?.[3] as Record<string, unknown>), request: null },
    { request: null, scope: "project", task: "", path: "demo.md" })
  assert.equal(read?.[4], "read:" + (read?.[3] as { request: string }).request)
  const calls = client.calls.length
  const wrong = await reader.fetch("/v1/sessions/s1/documents/project/demo.md?machine=mac-b")
  assert.equal(wrong.status, 400)
  assert.equal(client.calls.length, calls, "a mismatched locator never crosses the relay")
})

test("a send goes as the machine's `send` under the row's own identity, and answers as the local route does", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/send", post({ text: "hello", images: ["data:image/jpeg;base64,AA=="] }, { "Idempotency-Key": "send-1" }))
  assert.equal(res.status, 200)
  assert.deepEqual(await json(res), { ok: true, id: "s1", action: "keyed" })
  assert.deepEqual(client.calls, [["_read", { machine: "mac-a", session: "s1" }, "send",
    { request: "send-1", execution_generation: EXECUTION, text: "hello", images: ["data:image/jpeg;base64,AA=="] },
    "action:send-1", undefined, undefined]])
  const last = reader.log[reader.log.length - 1]
  assert.equal(last.word, "send")
  assert.equal(last.answer, "relay")
  assert.equal(typeof last.ms, "number")
})

test("a send uses the machine's fresh execution when the retained Session row is stale", async () => {
  const client = new FakeClient()
  const current = "abcdef0123456789abcdef0123456789"
  client.rows = [row("s1")]
  client.listPresentationsForMachine = async (machine, _signal, options) => {
    assert.equal(machine, "mac-a")
    assert.deepEqual(options, { fresh: true })
    return { sessions: [{ id: "s1", execution_generation: current }] }
  }
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/send", post({ text: "hello" }, { "Idempotency-Key": "send-fresh" }))
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls[0]?.[3],
    { request: "send-fresh", execution_generation: current, text: "hello", images: [] })
})

test("a machine that predates the fresh list is asked for its plain list before a send", async () => {
  const client = new FakeClient()
  const current = "abcdef0123456789abcdef0123456789"
  client.rows = [row("s1")]
  const asked: unknown[] = []
  client.listPresentationsForMachine = async (_machine, _signal, options) => {
    asked.push(options)
    if (options?.fresh) throw Object.assign(new Error("This Cloud read is malformed."), { code: "malformed_read" })
    return { sessions: [{ id: "s1", execution_generation: current }] }
  }
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/send", post({ text: "hello" }, { "Idempotency-Key": "send-older" }))
  assert.equal(res.status, 200)
  assert.deepEqual(asked, [{ fresh: true }, undefined])
  assert.deepEqual(client.calls[0]?.[3],
    { request: "send-older", execution_generation: current, text: "hello", images: [] })
})

test("an unreadable fresh Session list never falls back to a retained send target", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  client.listPresentationsForMachine = async () => { throw new Error("offline") }
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/send", post({ text: "hello" }, { "Idempotency-Key": "send-unverified" }))
  assert.equal(res.status, 503)
  assert.equal((await json(res)).error, "execution_check_unavailable")
  assert.deepEqual(client.calls, [])
})

test("an opened exact Session sends while the legacy rich-row replay is missing", async () => {
  const client = new FakeClient()
  const { reader } = seam(client, { t: 1_000 }, true)
  const res = await reader.fetch("/v1/sessions/s1/send", post({ text: "hello" }, { "Idempotency-Key": "send-pinned" }))
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls, [["_read", { machine: "mac-a", session: "s1" }, "send",
    { request: "send-pinned", execution_generation: EXECUTION, text: "hello", images: [] },
    "action:send-pinned", undefined, undefined]])
})

test("an opened exact Session is not sent after its execution changes", async () => {
  const client = new FakeClient()
  const reader = new RelayReader("mac-a", {
    fleetTarget: () => ({ machineID: "mac-a", sessionID: "s1", executionGeneration: EXECUTION }),
    admitFleetMutation: async () => { throw refusal("execution_generation_changed", { status: 409 }) },
  })
  const writer = new RelayWriter(reader.writeHost)
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const res = await reader.fetch("/v1/sessions/s1/send", post({ text: "hello" }, { "Idempotency-Key": "send-changed" }))
  assert.equal(res.status, 409)
  assert.equal((await json(res)).error, "execution_generation_changed")
  assert.deepEqual(client.calls, [])
})

test("a send to a background Session delivers to that Session's execution when another Session is open", async () => {
  const client = new FakeClient()
  const opened = "s2", background = "s1"
  const reader = new RelayReader("mac-a", {
    fleetTarget: () => ({ machineID: "mac-a", sessionID: opened, executionGeneration: "2".repeat(32) }),
    admitFleetMutation: async () => {},
    resolveSession: async (machine, session) => {
      return machine === "mac-a" && session === background
        ? { machineID: "mac-a", sessionID: background, executionGeneration: "1".repeat(32) } : null
    },
  })
  const writer = new RelayWriter(reader.writeHost)
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const res = await reader.fetch(`/v1/sessions/${background}/send`, post({ text: "from voice" }, { "Idempotency-Key": "send-bg-1" }))
  assert.equal(res.status, 200)
  const call = client.calls.find(call => call[0] === "_read" && call[2] === "send")
  assert.ok(call)
  assert.deepEqual(call.slice(1, 4), [{ machine: "mac-a", session: background }, "send", {
    request: "send-bg-1", execution_generation: "1".repeat(32), text: "from voice", images: []
  }])
})

test("a send to a background Session is refused when the background Session cannot be verified", async () => {
  const client = new FakeClient()
  const opened = "s2", background = "s1"
  const reader = new RelayReader("mac-a", {
    fleetTarget: () => ({ machineID: "mac-a", sessionID: opened, executionGeneration: "2".repeat(32) }),
    admitFleetMutation: async () => {},
    resolveSession: async () => null,
  })
  const writer = new RelayWriter(reader.writeHost)
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const res = await reader.fetch(`/v1/sessions/${background}/send`, post({ text: "from voice" }, { "Idempotency-Key": "send-bg-2" }))
  assert.equal(res.status, 409)
  assert.equal((await json(res)).error, "execution_target_required")
  assert.deepEqual(client.calls, [])
})

test("archive reaches machine admission when the browser projection cannot verify it", async () => {
  const client = new FakeClient()
  const reader = new RelayReader("mac-a", {
    fleetTarget: () => ({ machineID: "mac-a", sessionID: "s1", executionGeneration: EXECUTION }),
    admitFleetMutation: async () => { throw refusal("execution_generation_changed", { status: 409 }) },
  })
  const writer = new RelayWriter(reader.writeHost)
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const res = await reader.fetch("/v1/sessions/s1/archive", post({}, { "Idempotency-Key": "archive-pinned" }))
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls.filter((call) => call[0] === "_read").map((call) => call[2]), ["archive-session"])
})

test("a session mutation without a key or current generation never leaves the browser", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader } = seam(client)
  const unkeyed = await reader.fetch("/v1/sessions/s1/send", post({ text: "hello" }))
  assert.equal((await json(unkeyed)).error, "idempotency_key_required")
  assert.deepEqual(client.calls, [])
  client.rows = [row("s1", { execution_generation: "" })]
  const unknown = await reader.fetch("/v1/sessions/s1/send", post({ text: "hello" }, { "Idempotency-Key": "send-1" }))
  assert.equal((await json(unknown)).error, "execution_generation_required")
  assert.deepEqual(client.calls, [])
})

test("a receipt lookup keeps the original request and destination without sending an action", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const res = await reader.fetch(`/v1/sessions/s1/cloud-receipts/press-1?action=send&execution_generation=${EXECUTION}`)
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls, [["_read", { machine: "mac-a", session: "s1" }, "session-receipt",
    { request: "req-1", target_request: "press-1", execution_generation: EXECUTION, action: "send" },
    "read:req-1", undefined, undefined]])
})

test("smart naming reaches the session once under the confirmation's idempotency key", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader } = seam(client)
  const res = await reader.fetch(
    "/v1/sessions/s1/smart-title",
    post({}, { "Idempotency-Key": "smart-press-1" }),
  )
  assert.equal(res.status, 200)
  assert.deepEqual(await json(res), { ok: true, id: "s1", action: "keyed" })
  assert.deepEqual(client.calls, [[
    "_read",
    { machine: "mac-a", session: "s1" },
    "smart-title",
    { request: "smart-press-1" },
    "action:smart-press-1",
    undefined,
    undefined,
  ]])

  client.calls = []
  const unkeyed = await reader.fetch("/v1/sessions/s1/smart-title", post({}))
  assert.equal(unkeyed.status, 400)
  assert.equal((await json(unkeyed)).error, "bad_request")
  assert.deepEqual(client.calls, [], "an unreceipted model turn never leaves the browser")
})

test("a manual Session title reaches the selected machine and may be cleared", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader } = seam(client, { t: 1_000 }, true)
  for (const value of ["New name", ""]) {
    const res = await reader.fetch("/v1/sessions/s1/title", post({ title: value }))
    assert.equal(res.status, 200)
    assert.deepEqual(client.calls.at(-1)?.slice(0, 4), [
      "_read", { machine: "mac-a", session: "s1" }, "title",
      { request: "req-1", text: value, execution_generation: EXECUTION },
    ])
  }
  client.calls = []
  const bad = await reader.fetch("/v1/sessions/s1/title", post({ title: 12 }))
  assert.equal(bad.status, 400)
  assert.deepEqual(client.calls, [])
})

test("fleet focus and smart naming keep the selected Session execution", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader } = seam(client, { t: 1_000 }, true)
  assert.equal((await reader.fetch("/v1/sessions/s1/focus", post({}))).status, 200)
  assert.equal((await reader.fetch("/v1/sessions/s1/smart-title",
    post({}, { "Idempotency-Key": "smart-press-1" }))).status, 200)
  assert.deepEqual(client.calls.map((call) => [call[0], call[2], call[3]]), [
    ["_read", "focus", { request: "req-1", execution_generation: EXECUTION }],
    ["_read", "smart-title", { request: "smart-press-1", execution_generation: EXECUTION }],
  ])
})

for (const replaced of [0, 1, 2]) {
  test(`voice smart naming pins each named machine and execution (replaced: ${replaced})`, async () => {
    const targets = [
      { machineID: "mac-a", sessionID: "%42", executionGeneration: "a".repeat(32) },
      { machineID: "mac-b", sessionID: "%42", executionGeneration: "b".repeat(32) },
    ]
    const fleet = targets.map((target, index) => ({
      machine: target.machineID,
      machineName: `Machine ${index + 1}`,
      row: { id: target.sessionID, execution_generation: target.executionGeneration, title: `Fixture ${index + 1}` },
    }))
    const names = fleet.map(({ machine, row: item }) => `fleet:${machine}:${encodeURIComponent(item.id)}`)
    const resolved: [string, string][] = []
    class NamingClient extends FakeClient {
      override async _read(identity: CloudIdentity, word: string, fields: Record<string, unknown>, answer: string) {
        await super._read(identity, word, fields, answer)
        assert.equal(word, "smart-title")
        return { ok: true, title: `New name on ${identity.machine}` }
      }
    }
    const client = new NamingClient()
    client.descriptors.set("mac-b", GO_DAEMON)
    const reader = new RelayReader("mac-a", {
      fleetTarget: () => ({ machineID: "mac-a", sessionID: "%99", executionGeneration: EXECUTION }),
      resolveSession: async (machine, session) => {
        resolved.push([machine, session])
        const index = targets.findIndex(target => target.machineID === machine && target.sessionID === session)
        if (index < 0) return null
        const target = targets[index]
        return index < replaced ? { ...target, executionGeneration: "c".repeat(32) } : target
      },
      admitFleetMutation: async () => {},
    })
    const writer = new RelayWriter(reader.writeHost)
    reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
    reader.attach(client)

    let request = 0
    const { output } = await runCopilotTool("smart_rename_sessions", JSON.stringify({ sessions: names, confirmed: true }), {
      fleet: async () => fleet,
      fetch: (path, init) => reader.fetch(path, init),
      sleep: async () => {},
      newRequestID: () => `rename-${++request}`,
    })
    assert.deepEqual(resolved, targets.map(target => [target.machineID, target.sessionID]))
    assert.deepEqual(client.calls.map(call => call.slice(0, 5)), targets.slice(replaced).map((target, index) => [
      "_read", { machine: target.machineID, session: target.sessionID }, "smart-title",
      { request: `rename-${replaced + index + 1}`, execution_generation: target.executionGeneration },
      `action:rename-${replaced + index + 1}`,
    ]))
    const result = JSON.parse(output)
    assert.deepEqual((result.renamed ?? []).map((item: {after:string}) => item.after),
      targets.slice(replaced).map(target => `New name on ${target.machineID}`))
    assert.deepEqual((result.failed ?? []).map((item: {code:string}) => item.code),
      Array(replaced).fill("execution_generation_changed"))
    assert.equal(toolTrace("smart_rename_sessions", output, 0).outcome, replaced ? "failed" : "done")
  })
}

test("a stop reaches the session once under the press's idempotency key", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/interrupt", post({}, { "Idempotency-Key": "stop-press-1" }))
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls, [[
    "_read",
    { machine: "mac-a", session: "s1" },
    "interrupt",
    { request: "stop-press-1", execution_generation: EXECUTION },
    "action:stop-press-1",
    undefined,
    undefined,
  ]])

  client.calls = []
  const unkeyed = await reader.fetch("/v1/sessions/s1/interrupt", post({}))
  assert.equal(unkeyed.status, 400)
  assert.equal((await json(unkeyed)).error, "bad_request")
  assert.deepEqual(client.calls, [], "a stop that a retry could press twice never leaves the browser")
})

test("a machine's refusal comes back typed, in the flat spelling `ClawdlineClient` recognises", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  client.fail._read = refusal("cloud_commands_disabled", { status: 403, ref: { sender: "web_abcdef123456", seq: 12 } })
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/send", post({ text: "hello" }, { "Idempotency-Key": "send-2" }))
  assert.equal(res.status, 403)
  const body = await json(res)
  assert.equal(body.error, "cloud_commands_disabled")
  assert.equal(typeof body.detail, "string", "`isRefusal` needs a string detail")
  assert.equal(body.layer, "mac_preflight")
  assert.equal(body.ref, "abcdef12·12")
  assert.equal(body.outcome, "not_done")
  assert.equal(reader.log[reader.log.length - 1].code, "cloud_commands_disabled")
})

test("a command the machine may have run without answering says so, and nothing sent says that", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  client.fail._read = refusal("cloud_read_timeout", { layer: "browser" })
  const { reader } = seam(client)
  const timedOut = await json(await reader.fetch("/v1/sessions/s1/send", post({ text: "hi" }, { "Idempotency-Key": "send-3" })))
  assert.equal(timedOut.error, "cloud_read_timeout")
  assert.equal(timedOut.outcome, "unknown")

  client.ready = false
  const res = await reader.fetch("/v1/sessions/s1/send", post({ text: "hi" }, { "Idempotency-Key": "send-3" }))
  assert.equal(res.status, 503, "a send with no returning line is refused after the bounded wait")
  const offline = await json(res)
  assert.equal(offline.error, "cloud_reconnecting")
  assert.equal(offline.outcome, "not_done")
})

test("after a send, the transcript is asked for on every poll until it changes, then reused again", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader, clock } = seam(client)
  const read = async (init?: RequestInit) => json<TranscriptPage>(await reader.fetch("/v1/transcript?session=s1&limit=200", init))

  await read()
  clock.t += 4_000
  await read()
  assert.equal(client.transcriptAsks, 1, "nothing moved: reused")

  await reader.fetch("/v1/sessions/s1/send", post({ text: "hi" }, { "Idempotency-Key": "send-4" }))
  clock.t += 4_000
  await read()
  clock.t += 4_000
  await read()
  assert.equal(client.transcriptAsks, 3, "the turn is awaited: every poll asks")

  client.signature = "2-2" // the turn arrived
  clock.t += 4_000
  await read()
  clock.t += 4_000
  await read()
  assert.equal(client.transcriptAsks, 4, "it arrived: the ordinary rule again")

  // An awaited change that never comes stops being awaited.
  await reader.fetch("/v1/sessions/s1/send", post({ text: "again" }, { "Idempotency-Key": "send-5" }))
  for (let t = 0; t <= TRANSCRIPT_EXPECT_MS + 8_000; t += 4_000) {
    clock.t += 4_000
    await read()
  }
  const asked = client.transcriptAsks
  clock.t += 4_000
  await read()
  assert.equal(client.transcriptAsks, asked, "past the window the answer is reused")
})

test("after a send, a page asking every second reaches the machine when the row moves, else every four seconds", async () => {
  const client = new FakeClient()
  client.rows = [row("s1", { activity: { known: true, at: 100 } })]
  const { reader, clock } = seam(client)
  const read = async () => json<TranscriptPage>(await reader.fetch("/v1/transcript?session=s1&limit=200"))
  await read()
  await reader.fetch("/v1/sessions/s1/send", post({ text: "hi" }, { "Idempotency-Key": "send-7" }))
  for (let i = 0; i < 8; i++) {
    clock.t += 1_000
    await read()
  }
  assert.equal(client.transcriptAsks, 3, `the machine is asked every ${TRANSCRIPT_EXPECT_REREAD_MS} ms, not on every poll`)
  client.rows = [row("s1", { activity: { known: true, at: 101 } })]
  clock.t += 1_000
  await read()
  assert.equal(client.transcriptAsks, 4, "the row moved: asked at once")
})

test("an appended read is not carried over the relay, and its cursor is not handed to the page", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader } = seam(client)
  const page = await json<TranscriptPage & { nextAfter?: number }>(await reader.fetch("/v1/transcript?session=s1&limit=200"))
  assert.equal(page.nextAfter, undefined)
  const refused = await reader.fetch("/v1/transcript?session=s1&limit=200&after=10")
  assert.equal(refused.status, 501)
  assert.equal((await json<{ error: string }>(refused)).error, "cloud_not_carried")
})

test("a refusal costs one fresh read, not a window of them; `no-store` always asks", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  client.fail._read = refusal("cloud_commands_disabled", { status: 403 })
  const { reader, clock } = seam(client)
  const read = async (init?: RequestInit) => reader.fetch("/v1/transcript?session=s1&limit=200", init)
  await read()
  await reader.fetch("/v1/sessions/s1/send", post({ text: "hi" }, { "Idempotency-Key": "send-6" }))
  clock.t += 4_000
  await read()
  clock.t += 4_000
  await read()
  assert.equal(client.transcriptAsks, 2, "one read after the refusal, then reuse")
  await read({ cache: "no-store" })
  assert.equal(client.transcriptAsks, 3, "a caller that must see the machine's answer is never handed an old one")
})

test("a waiting card's press is answered by the machine itself, never by the relay's `delivered`", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  client.descriptors.set("mac-a", GO_DAEMON)
  const { reader } = seam(client)
  // The Go daemon: lists `answer`, publishes no cloud_status. Asked with a
  // request id, settled by the machine's own answer.
  const res = await reader.fetch("/v1/sessions/s1/key", post({ key: "2", expect: FINGERPRINT }, { "Idempotency-Key": "press-1" }))
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls.pop(), [
    "_read", { machine: "mac-a", session: "s1" }, "answer", { request: "press-1", execution_generation: EXECUTION, answer: "2", expect: FINGERPRINT },
    "action:press-1", undefined, { retireUncertain: true },
  ])
  assert.ok(!client.calls.some((c) => c[0] === "answer"), "the copied `answer`, which settles on the relay, is never used")
})

test("a Git file diff carries its exact changed path and waits for the machine's answer", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/git/diff?path=web%2Fconsole%2Fsrc%2Fsession%2FDetail.tsx")
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls.pop(), [
    "_read",
    { machine: "mac-a", session: "s1" },
    "git-diff",
    { request: "req-1", path: "web/console/src/session/Detail.tsx" },
    "read:req-1",
    undefined,
    undefined,
  ])
})

test("a close carries the displayed version even when the relay has a newer row", async () => {
  const client = new FakeClient()
  client.rows = [row("s1", { closeability: { version: "cv-7" } })]
  const { reader } = seam(client)
  await reader.fetch("/v1/sessions/s1/close", post({ force: true, expected_closeability_version: "cv-older" }, { "Idempotency-Key": "close-1" }))
  assert.deepEqual(client.calls.pop(), ["_read", { machine: "mac-a", session: "s1" }, "end",
    { request: "close-1", execution_generation: EXECUTION, accept_loss: true, expected_closeability_version: "cv-older" },
    "action:close-1", undefined, undefined])
  // A blocked close's reasons: see the two F6 tests below, which go through
  // the copied client's own failure path rather than an error built by hand.
})

test("a confirmed close removes an older Cloud row until the terminal speaks again", async () => {
  const client = new FakeClient()
  const clock = { t: 100_500 }
  client.rows = [row("s1", { source: { freshness: "current", observed_at: 100, provenance: "iterm" } })]
  const { reader } = seam(client, clock)
  assert.deepEqual((await reader.snapshot()).sessions.map((s) => s.id), ["s1"])

  const closed = await reader.fetch("/v1/sessions/s1/close", post({ force: false }, { "Idempotency-Key": "close-2" }))
  assert.equal(closed.status, 200)
  assert.deepEqual((await reader.snapshot()).sessions, [],
    "the row retained by the Cloud client predates the terminal's successful close")

  clock.t = 102_000
  client.rows = [row("s1", { source: { freshness: "current", observed_at: 102, provenance: "iterm" } })]
  assert.deepEqual((await reader.snapshot()).sessions.map((s) => s.id), ["s1"],
    "a later current terminal enumeration is the new existence truth")
})

test("start and resume go as the machine's words; a refusal keeps `app` in the nested spelling the sheet reads", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const places = await json(await reader.fetch("/v1/places"))
  assert.deepEqual(client.calls.pop(), ["places", "mac-a"], "the places of the machine this page reads")
  assert.ok(Array.isArray(places.places))

  const started = await json(await reader.fetch("/v1/places/mac-a%00p1/start/codex/gpt-5", post({})))
  assert.equal(started.id, "new-1")
  assert.deepEqual(client.calls.pop(), ["startPlace", "mac-a\u0000p1", "codex", "gpt-5"])

  await reader.fetch("/v1/places/p1/resume/claude/past-9", post({}, { "Idempotency-Key": "press-1" }))
  assert.deepEqual(client.calls.pop(), ["resumePlace", "p1", "past-9", "claude", "press-1"], "one press, one request id")

  client.fail.startPlace = refusal("terminal_closed", { status: 409, layer: "mac_route", detail: { app: "iTerm" } })
  const res = await reader.fetch("/v1/places/p1/start", post({}))
  const body = await json<{ error: { code: string; app?: string; outcome: string } }>(res)
  assert.equal(body.error.code, "terminal_closed")
  assert.equal(body.error.app, "iTerm")
  assert.equal(body.error.outcome, "not_done")
})

test("Cloud routes a registered Project absent from the recent list to the machine that supplied it", async () => {
  const client = new CloudClient({ relayURL: "wss://relay.example.test/v1/connect", deviceToken: "fixture" })
  const asked: unknown[][] = []
  client._knownMachines = () => ["first", "second"]
  client._machineRequest = async (machine: string, word: string, body: unknown, kind: unknown) => {
    asked.push([machine, word, body, kind])
    if (word === "start") return { id: "started" }
    return {
      places: [{ id: "recent", label: "Recent folder", path: "/fixture/recent" }],
      assistants: [{ id: "codex" }],
      project_catalog: { places: [{ id: "registered", label: "Registered Project", path: "/fixture/project" }] },
    }
  }
  const second = await client.places("second")
  const first = await client.places("first")
  assert.deepEqual(second.places.map((place: { label: string }) => place.label), ["Recent folder"])
  const [project] = second.project_catalog.places
  assert.equal(project.machine, "second")
  assert.notEqual(first.project_catalog.places[0].id, project.id)
  assert.deepEqual(await client.startPlace(project.id, "codex"), { id: "started" })
  assert.deepEqual(asked, [
    ["second", "places", {}, "read"],
    ["first", "places", {}, "read"],
    ["second", "start", { place: "registered", assistant: "codex", model: "" }, "action"],
  ])
})

test("the machine workspace starts on this machine without entering the Project map", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  await reader.fetch("/v1/places/%40machine/start/codex", post({}, { "Idempotency-Key": "machine-press-1" }))
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "machine-press-1", "mac-a", "start",
    { place: "@machine", assistant: "codex", model: "" }, "action"])
  assert.equal(client.calls.some((call) => call[0] === "_place" || call[0] === "startPlace"), false)
})

test("`/as/<persona>` is read off a start or a resume exactly where the machine's route reads it", () => {
  const cases: [string, Record<string, unknown> | null][] = [
    ["/v1/places/p1/start/claude/as/architect",
      { op: "start", word: "start", place: "p1", assistant: "claude", model: "", persona: "architect" }],
    ["/v1/places/p1/start/codex/gpt-5/as/security",
      { op: "start", word: "start", place: "p1", assistant: "codex", model: "gpt-5", persona: "security" }],
    ["/v1/places/p1/resume/claude/abc/as/code-reviewer",
      { op: "resume", word: "resume", place: "p1", assistant: "claude", past: "abc", persona: "code-reviewer" }],
    ["/v1/places/p1/start/codex/gpt-5",
      { op: "start", word: "start", place: "p1", assistant: "codex", model: "gpt-5", persona: "" }],
    // `as` only as the second-to-last segment of a route that names its
    // assistant: `/start/claude/as` is a model called "as", and the machine
    // refuses it; `/start/as/x` names an assistant called "as".
    ["/v1/places/p1/start/claude/as",
      { op: "start", word: "start", place: "p1", assistant: "claude", model: "as", persona: "" }],
    ["/v1/places/p1/start/as/architect",
      { op: "start", word: "start", place: "p1", assistant: "as", model: "architect", persona: "" }],
    // A resume with a persona must name its assistant, as the route requires.
    ["/v1/places/p1/resume/abc/as/architect", null],
    ["/v1/places/p1/start/claude/opus/extra/as/architect", null],
    ["/v1/places/p1/resume/claude/abc/as", null],
  ]
  for (const [path, want] of cases) {
    assert.deepEqual(writeRoute("POST", path), want, path)
  }
  assert.equal(writeRoute("POST", "/v1/places/p1/start/claude/as/a%2Fb")?.op, "start")
  assert.equal((writeRoute("POST", "/v1/places/p1/start/claude/as/a%2Fb") as { persona: string }).persona, "a/b")
})

test("a start or a resume as a persona goes as the same word with `persona`, to the Project's machine, under the press's key", async () => {
  const client = new FakeClient()
  client.descriptors.set("mac-a", { machine: { commands: ["start", "resume", "personas"] } })
  const { reader } = seam(client)

  const started = await reader.fetch("/v1/places/cloud-p1/start/codex/gpt-5/as/architect", post({}, { "Idempotency-Key": "press-7" }))
  assert.equal(started.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "press-7", "mac-a", "start",
    { place: "p1", assistant: "codex", model: "gpt-5", persona: "architect" }, "action"])

  // Without a key the generic mints its own request, as `startPlace` does.
  await reader.fetch("/v1/places/cloud-p1/start/claude/as/security", post({}))
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "start",
    { place: "p1", assistant: "claude", model: "", persona: "security" }, "action"])

  await reader.fetch("/v1/places/cloud-p1/resume/claude/past-9/as/backend", post({}, { "Idempotency-Key": "press-8" }))
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "press-8", "mac-a", "resume",
    { place: "p1", past: "past-9", assistant: "claude", persona: "backend" }, "action"], "one press, one request id")

  // Without a persona nothing changes: the copied client's own methods.
  await reader.fetch("/v1/places/cloud-p1/start/claude", post({}))
  assert.deepEqual(client.calls.pop(), ["startPlace", "cloud-p1", "claude", ""])
  await reader.fetch("/v1/places/cloud-p1/resume/claude/past-9", post({}, { "Idempotency-Key": "press-9" }))
  assert.deepEqual(client.calls.pop(), ["resumePlace", "cloud-p1", "past-9", "claude", "press-9"])
})

test("a persona start to a machine from before personas is refused before anything is sealed", async () => {
  const client = new FakeClient()
  client.descriptors.set("mac-a", { machine: { commands: ["start", "resume"] } })
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/places/cloud-p1/start/claude/as/architect", post({}, { "Idempotency-Key": "press-1" }))
  assert.equal(res.status, 501)
  const body = await json<{ error: { code: string; outcome: string } }>(res)
  assert.equal(body.error.code, "cloud_machine_unsupported")
  assert.equal(body.error.outcome, "not_done")
  assert.deepEqual(client.calls, [], "nothing was asked of the machine")

  // A Project this page never read is refused by the client's own code.
  const unknown = await reader.fetch("/v1/places/nowhere/resume/claude/past-9/as/architect", post({}))
  assert.equal((await json<{ error: { code: string } }>(unknown)).error.code, "not_found")
  assert.deepEqual(client.calls, [])
})

test("a machine without `past-sessions` refuses the resume list by the client's own code", async () => {
  const client = new FakeClient()
  client.fail.pastSessions = refusal("cloud_feature_unavailable", { layer: "browser" })
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/places/p1/sessions/claude")
  assert.equal(res.status, 501)
  const body = await json<{ error: { code: string; word: string } }>(res)
  assert.equal(body.error.code, "cloud_feature_unavailable")
  assert.equal(body.error.word, "past-sessions")
})

test("dictation picks the machine this page reads when the voice machine is ambiguous, once", async () => {
  const client = new FakeClient()
  client.fail.voice = refusal("cloud_voice_host_ambiguous", { layer: "browser" })
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/voice", post({ audio: "AAAA", rate: 16000 }))
  assert.equal(res.status, 200)
  assert.deepEqual(await json(res), { text: "hello there", ms: 900 })
  assert.deepEqual(client.calls.map((c) => c[0]), ["voice", "setVoiceHost", "voice"])
  assert.equal(client.calls[1][1], "mac-a")
})

test("a Whisper preview goes only to the selected voice host with the preview command", async () => {
  const client = new FakeClient()
  client.descriptors.set("mac-b", { machine: { commands: ["voice-preview"], name: "Local voice host" } })
  client.voiceHostFor = (view: string) => {
    assert.equal(view, "mac-a")
    return Promise.resolve({ machine: "mac-b" })
  }
  const { reader } = seam(client)
  const response = await reader.fetch("/v1/voice/preview", post({ audio: "AAAA", rate: 16000 }))
  assert.equal(response.status, 200)
  assert.deepEqual(client.calls, [["_machineRequest", "mac-b", "voice-preview", { audio: "AAAA", rate: 16000 }, "action"]])
})

test("Whisper previews wait for the live command list rather than a cached prefix", async () => {
  const client = new FakeClient()
  const cut = { machine: { commands: Array.from({ length: 64 }, (_, n) => `saved-${n}`) } }
  client.descriptors.set("mac-a", cut)
  client.machineDescriptors.set("mac-a", cut)
  const answered = { text: "第一段預覽" }
  const abort = new AbortController()
  let observedSignal: AbortSignal | undefined
  Object.assign(client, {
    _machineRequestAs: async (_request: string, _machine: string, word: string, _fields: unknown,
      _kind: string, _timeout: number | undefined, options?: { signal?: AbortSignal }) => {
      const live = client.orchestratorSnapshots.get("mac-a") as typeof cut | undefined
      if (!live?.machine.commands.includes(word)) throw refusal("cloud_feature_unavailable", { status: 501 })
      observedSignal = options?.signal
      return answered
    },
  })
  const { reader } = seam(client, { t: 1_000 }, false, 30)
  const answer = reader.fetch("/v1/voice/preview", {
    ...post({ audio: "AAAA", rate: 16000 }, { "Idempotency-Key": "preview-window-1" }),
    signal: abort.signal,
  })
  setTimeout(() => client.orchestratorSnapshots.set("mac-a", { machine: { commands: ["voice-preview"] } }), 5)
  const response = await answer
  assert.equal(response.status, 200)
  assert.deepEqual(await response.json(), answered)
  assert.equal(observedSignal, abort.signal)
})

test("the voice source names the actual selected Whisper machine without sending audio", async () => {
  const client = new FakeClient()
  client.descriptors.set("mac-a", { machine: { commands: ["voice"], name: "Build host", platform: "linux" } })
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/voice/source")
  assert.equal(res.status, 200)
  assert.deepEqual(await json(res), { machine: "mac-a", name: "Build host", platform: "linux" })
  assert.deepEqual(client.calls, [["voiceHost"]])
})

test("voice source, dictation and spoken intents follow the machine that owns this Session", async () => {
  const client = new FakeClient()
  client.descriptors.set("mac-a", { machine: { commands: ["voice"], name: "Linux host", platform: "linux" } })
  client.voiceHostFor = (machine: string) => {
    client.calls.push(["voiceHostFor", machine])
    return Promise.resolve({ machine })
  }
  client.voiceFor = (machine: string, audio: string, rate: number) => {
    client.calls.push(["voiceFor", machine, audio, rate])
    return Promise.resolve({ text: "hello there", ms: 900 })
  }
  const { reader } = seam(client)

  const source = await reader.fetch("/v1/voice/source")
  assert.deepEqual(await json(source), { machine: "mac-a", name: "Linux host", platform: "linux" })
  const voice = await reader.fetch("/v1/voice", post({ audio: "AAAA", rate: 16000 }))
  assert.deepEqual(await json(voice), { text: "hello there", ms: 900 })
  const intent = await reader.fetch("/v1/intents", post({ text: "start the review" }))
  assert.equal((await json<{ draft: { place_id: string } }>(intent)).draft.place_id,
    "cloud.WyJtYWMtYSIsInAxIl0")
  assert.deepEqual(client.calls, [
    ["voiceHostFor", "mac-a"],
    ["voiceFor", "mac-a", "AAAA", 16000],
    ["voiceHostFor", "mac-a"],
    ["_machineRequest", "mac-a", "intents", { text: "start the review" }, "action", 130_000],
  ])
})

test("a spoken intent follows dictation to the chosen voice machine", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/intents", post({ text: "start the review" }))
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls, [
    ["voiceHost"],
    ["_machineRequest", "mac-a", "intents", { text: "start the review" }, "action", 130_000],
  ])
  assert.equal((await json<{ draft: { place_id: string } }>(res)).draft.place_id, "cloud.WyJtYWMtYSIsInAxIl0",
    "the machine-local Project id uses the same Cloud id as the Project picker")
})

test("a route with no Cloud word is refused by name before anything is sealed", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/rename", post({}))
  assert.equal(res.status, 501)
  const body = await json(res)
  assert.equal(body.error, "cloud_not_carried")
  assert.equal(body.word, "title")
  assert.deepEqual(client.calls, [])
})

test("a worktree refresh reaches the selected machine and returns its new observation", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/projects/%2Frepo/worktrees/refresh", post({}))
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls.pop(), [
    "_machineRequest",
    "mac-a",
    "project-worktree-lifecycle-refresh",
    { project: "/repo" },
    "action",
  ])
})

test("Work v2 person actions keep their exact route subject and body across Cloud", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const cases: [string, Record<string, unknown>, string, Record<string, unknown>][] = [
    ["/v1/work/v2/items", { project_id: "cloud-p1", kind: "feature", title: "A", description: "B", acceptance_criteria: "- Done", deployment_policy: "agent_decides" },
      "work.v2.create", { item: { project_id: "p1", kind: "feature", title: "A", description: "B", acceptance_criteria: "- Done", deployment_policy: "agent_decides" } }],
    ["/v1/work/v2/items", { project_id: "cloud-p1", kind: "feature", title: "A", description: "B", deployment_policy: "agent_decides", review_required: true },
      "work.v2.create", { item: { project_id: "p1", kind: "feature", title: "A", description: "B", deployment_policy: "agent_decides", review_required: true } }],
    ["/v1/work/v2/items/w1/gate-decision", { expected_version: 7, action: "override", reason: "Evidence reviewed" },
      "work.v2.gate-decision", { id: "w1", item: { expected_version: 7, action: "override", reason: "Evidence reviewed" } }],
    ["/v1/work/v2/items/w1/gate-purge", { expected_version: 7, sha256: "abc" },
      "work.v2.gate-purge", { id: "w1", item: { expected_version: 7, sha256: "abc" } }],
    ["/v1/work/v2/items/w1/assign", { expected_version: 1, mode: "new_session", assistant: "codex", model: "default" },
      "work.v2.assign", { id: "w1", item: { expected_version: 1, mode: "new_session", assistant: "codex", model: "default" } }],
    ["/v1/work/v2/items/w1/convert", { expected_version: 2, kind: "plan" },
      "work.v2.convert", { id: "w1", item: { expected_version: 2, kind: "plan" } }],
    ["/v1/work/v2/items/w1/persona-suggestion", { expected_version: 1 },
      "work.v2.persona-suggestion", { id: "w1", item: { expected_version: 1 } }],
    ["/v1/work/v2/items/w1/remind", { expected_version: 2 },
      "work.v2.remind", { id: "w1", item: { expected_version: 2 } }],
    ["/v1/work/v2/items/w1/images", { expected_version: 2, title: "state.png", data_url: "data:image/png;base64,cG5n" },
      "work.v2.image-create", { id: "w1", item: { expected_version: 2, title: "state.png", data_url: "data:image/png;base64,cG5n" } }],
    ["/v1/work/v2/proposals/pr1/accept", {}, "work.v2.proposal-resolve", { id: "pr1", decision: "accept", item: {} }],
    ["/v1/work/v2/session-todos/%251", { text: "Ship it" }, "work.v2.todo-create", { terminal: "%1", item: { text: "Ship it" } }],
    ["/v1/work/v2/session-todos/%251/t1/images", { expected_version: 1, title: "screen.png", data_url: "data:image/png;base64,cG5n" },
      "work.v2.todo-image-create", { terminal: "%1", id: "t1", item: { expected_version: 1, title: "screen.png", data_url: "data:image/png;base64,cG5n" } }],
    ["/v1/work/v2/session-todos/%251/t1/send", {}, "work.v2.todo-action", { terminal: "%1", id: "t1", action: "send", item: {} }],
    ["/v1/work/v2/session-todos/%251/t1/reopen", {}, "work.v2.todo-action", { terminal: "%1", id: "t1", action: "reopen", item: {} }],
    ["/v1/work/v2/session-todos/%251/t1/edit", { text: "Revised", expected_version: 2 }, "work.v2.todo-action", { terminal: "%1", id: "t1", action: "edit", item: { text: "Revised", expected_version: 2 } }],
    ["/v1/work/v2/human-interventions/conversation%3A10000000-0000-4000-8000-000000000002/10000000-0000-4000-8000-000000000003/read", { expected_version: 1 }, "work.v2.human-intervention-action", { terminal: "conversation:10000000-0000-4000-8000-000000000002", id: "10000000-0000-4000-8000-000000000003", action: "read", item: { expected_version: 1 } }],
    ["/v1/work/v2/human-interventions/conversation%3A10000000-0000-4000-8000-000000000002/10000000-0000-4000-8000-000000000003/handoff", { value: "SAFE_FIXTURE" }, "work.v2.human-intervention-action", { terminal: "conversation:10000000-0000-4000-8000-000000000002", id: "10000000-0000-4000-8000-000000000003", action: "handoff", item: { value: "SAFE_FIXTURE" } }],
  ]
  for (const [path, sent, word, body] of cases) {
    const response = await reader.fetch(path, post(sent))
    assert.equal(response.status, 200, path)
    assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", word, body, "action"], path)
  }
  const removed = await reader.fetch("/v1/work/v2/items/w1/images/img1", {
    ...post({ expected_version: 3 }), method: "DELETE",
  })
  assert.equal(removed.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "work.v2.image-delete",
    { id: "w1", image: "img1", item: { expected_version: 3 } }, "action"])

  const edited = await reader.fetch("/v1/work/v2/items/w1", {
    ...post({ expected_version: 4, title: "Edited", description: "Changed", acceptance_criteria: "# Changed" }), method: "PATCH",
  })
  assert.equal(edited.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "work.v2.edit", {
    id: "w1", item: { expected_version: 4, title: "Edited", description: "Changed", acceptance_criteria: "# Changed" },
  }, "action"])

  const reviewRequired = await reader.fetch("/v1/work/v2/items/w1", {
    ...post({ expected_version: 5, review_required: true }), method: "PATCH",
  })
  assert.equal(reviewRequired.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "work.v2.edit", {
    id: "w1", item: { expected_version: 5, review_required: true },
  }, "action"])

  const cancelled = await reader.fetch("/v1/work/v2/items/w1/cancel", post({
    expected_version: 5, reason: "Deleted by the person from the Board.",
  }))
  assert.equal(cancelled.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "work.v2.cancel", {
    id: "w1", item: { expected_version: 5, reason: "Deleted by the person from the Board." },
  }, "action"])

  const completed = await reader.fetch("/v1/work/v2/items/w1/complete", post({ expected_version: 6 }))
  assert.equal(completed.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "work.v2.complete", {
    id: "w1", item: { expected_version: 6 },
  }, "action"])

  const unassigned = await reader.fetch("/v1/work/v2/items/w1/unassign?machine=mac-b", post({ expected_version: 7 }))
  assert.equal(unassigned.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-b", "work.v2.unassign", {
    id: "w1", item: { expected_version: 7 },
  }, "action"])

  for (const phase of ["deploying", "done"]) {
    const seen = await reader.fetch("/v1/work/v2/items/w1/seen", post({ phase }))
    assert.equal(seen.status, 200, phase)
    assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "work.v2.seen", {
      id: "w1", item: { phase },
    }, "action"], phase)
  }
})

test("a Work v2 create resolves the Cloud Project id and keeps the press id through the machine", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const response = await reader.fetch("/v1/work/v2/items", post({
    project_id: "cloud-p1", kind: "issue", title: "A", description: "B", deployment_policy: "agent_decides",
  }, { "Idempotency-Key": "press-create-1" }))
  assert.equal(response.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "press-create-1", "mac-a", "work.v2.create", {
    item: { project_id: "p1", kind: "issue", title: "A", description: "B", deployment_policy: "agent_decides" },
  }, "action"])
})

test("a decision answer keeps its question and press id across Cloud", async () => {
  const id = "10000000-0000-4000-8000-000000000001"
  const path = `/v1/work/decisions/${id}`
  assert.equal(writeRoute("POST", path)?.word, "work.decision-answer")
  for (const invalid of ["../other", "INVALID", `${id}/resolve`, `${id}/extra`]) {
    assert.equal(writeRoute("POST", `/v1/work/decisions/${invalid}`), null)
  }
  const client = new FakeClient()
  const { reader } = seam(client)
  const first = await reader.fetch(path, post({ answer: "Proceed" }, { "Idempotency-Key": "press-decision-1" }))
  assert.equal(first.status, 200)
  const retry = await reader.fetch(path, post({ answer: "Proceed" }, { "Idempotency-Key": "press-decision-1" }))
  assert.equal(retry.status, 200)
  assert.deepEqual(client.calls, [
    ["_machineRequestAs", "press-decision-1", "mac-a", "work.decision-answer", { id, answer: "Proceed" }, "action"],
    ["_machineRequestAs", "press-decision-1", "mac-a", "work.decision-answer", { id, answer: "Proceed" }, "action"],
  ])
  client.fail._machineRequestAs = failureFromMac({ code: "decision_already_answered", layer: "mac_route", message: "This decision was already answered." }, 409, REF)
  const answered = await reader.fetch(path, post({ answer: "Proceed" }, { "Idempotency-Key": "press-decision-2" }))
  assert.equal(answered.status, 409)
  assert.equal(((await json(answered)).error as { code: string }).code, "decision_already_answered")
  client.fail._machineRequestAs = failureFromMac({ code: "store_unavailable", layer: "mac_route", message: "Try again." }, 503, REF)
  const failed = await reader.fetch(path, post({ answer: "Proceed" }, { "Idempotency-Key": "press-decision-3" }))
  assert.equal(failed.status, 503)
  assert.equal(((await json(failed)).error as { code: string }).code, "store_unavailable")
})

test("a decision dismissal crosses Cloud with only its id", async () => {
  const id = "10000000-0000-4000-8000-000000000001"
  const path = `/v1/work/decisions/${id}/dismiss`
  assert.equal(writeRoute("POST", path)?.word, "work.decision-dismiss")
  assert.equal(writeRoute("POST", `/v1/work/decisions/INVALID/dismiss`), null)
  assert.equal(writeRoute("POST", `${path}/extra`), null)
  const client = new FakeClient()
  const { reader } = seam(client)
  const response = await reader.fetch(path, post({}, { "Idempotency-Key": "dismiss-1" }))
  assert.equal(response.status, 200)
  assert.deepEqual(client.calls, [["_machineRequestAs", "dismiss-1", "mac-a", "work.decision-dismiss", { id }, "action"]])
  const refused = await reader.fetch(path, post({ answer: "Proceed" }, { "Idempotency-Key": "dismiss-2" }))
  assert.equal(refused.status, 400)
})

test("a refused Work v2 create settles as the route's flat refusal", async () => {
  const client = new FakeClient()
  client.fail._machineRequestAs = failureFromMac({
    code: "project_not_found", layer: "mac_route", message: "Choose a current Project.",
  }, 422, REF)
  const { reader } = seam(client)
  const response = await reader.fetch("/v1/work/v2/items", post({
    project_id: "cloud-p1", kind: "issue", title: "A", description: "B", deployment_policy: "agent_decides",
  }, { "Idempotency-Key": "press-create-2" }))
  assert.equal(response.status, 422)
  assert.deepEqual(await json(response), {
    error: "project_not_found", detail: "Choose a current Project.", route: "/v1/work/v2/items",
    layer: "mac_route", ref: "abcdef12·12", retryable: false, word: "work.v2.create",
  })
})

test("a signed Cloud refusal keeps its detail key through flat and nested writes", async () => {
  const verified = new CatalogCloudClient({ relayURL: "wss://relay.example.test/v1/connect", deviceToken: "fixture" })
  let signed: Error | null = null
  verified.events((event: { type?: string; error?: Error }) => { if (event.type === "read") signed = event.error ?? null })
  const detail = "No decision has that id."
  const key = "http.2abbea69ae9bec02"
  verified._applySnapshot({ kind: "transcript", machine: "mac-a", session: "s1" }, {
    read: "action:press-1", status: 404,
    error: { code: "decision_not_found", layer: "mac_route", message: detail, detail_key: key, ref: REF },
  }, { seq: 3, ts: "2026-10-07T00:00:00Z" }, false)
  assert.ok(signed, "the copied CloudClient emitted its parsed refusal")
  const client = new FakeClient()
  client.fail._machineRequestAs = signed
  const { reader } = seam(client)
  const id = "10000000-0000-4000-8000-000000000001"
  const nested = await reader.fetch(`/v1/work/decisions/${id}`, post({ answer: "Proceed" }, { "Idempotency-Key": "press-decision-1" }))
  const nestedBody = await json(nested) as { error: { detail_key?: string; message?: string } }
  assert.equal(nestedBody.error.detail_key, key)
  assert.equal(nestedBody.error.message, detail)
  const oldDocument = globalThis.document
  Object.defineProperty(globalThis, "document", { configurable: true, value: { documentElement: { lang: "en", dir: "ltr", setAttribute() {} } } })
  try {
    assert.equal(activateCatalog(japanese, "ja"), "ja")
    assert.deepEqual(catalogRefusalDetail(nestedBody), { text: japanese[key], lang: "ja" })
  } finally {
    resetCatalogForTest()
    Object.defineProperty(globalThis, "document", { configurable: true, value: oldDocument })
  }

  verified._applySnapshot({ kind: "transcript", machine: "mac-a", session: "s1" }, {
    read: "action:press-2", status: 403,
    error: { code: "forbidden", layer: "mac_route", message: "Only this machine's own token may change its settings.",
      detail_key: "http.9989084eae5cdab3" },
  }, { seq: 4, ts: "2026-10-07T00:00:01Z" }, false)
  client.fail._machineRequestAs = signed ?? undefined
  const flat = await reader.fetch("/v1/work/v2/items", post({
    project_id: "cloud-p1", kind: "issue", title: "A", description: "B", deployment_policy: "agent_decides",
  }, { "Idempotency-Key": "press-create-2" }))
  assert.equal((await json(flat) as { detail_key?: string }).detail_key, "http.9989084eae5cdab3")

  const raw = failureFromMac({ code: "decision_not_found", layer: "mac_route", message: detail }, 404, REF)
  ;(raw as Error & { detailKey?: string }).detailKey = key
  client.fail._machineRequestAs = raw
  const untrusted = await reader.fetch(`/v1/work/decisions/${id}`, post({ answer: "Proceed" }, { "Idempotency-Key": "press-decision-2" }))
  assert.equal(((await json(untrusted)).error as { detail_key?: string }).detail_key, undefined)
})

test("a Board reference picture is read as machine-scoped bytes", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/work/v2/images/img-1")
  assert.equal(res.status, 200)
  assert.equal(res.headers.get("content-type"), "image/png")
  assert.deepEqual([...new Uint8Array(await res.arrayBuffer())], [137, 80, 78, 71])
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "work.v2.image", { id: "img-1" }, "read"])
})

test("a Board card's thumbnail carries its size to the machine, and the answer's JPEG type crosses whole", async () => {
  const client = new FakeClient()
  const machineRequest = client._machineRequest.bind(client)
  client._machineRequest = async (machine, word, body, kind, timeoutMs) => {
    const answer = await machineRequest(machine, word, body, kind, timeoutMs)
    return word === "work.v2.image" && body.size === "thumb" ? { ...(answer as object), media_type: "image/jpeg" } : answer
  }
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/work/v2/images/img-1?size=thumb")
  assert.equal(res.status, 200)
  assert.equal(res.headers.get("content-type"), "image/jpeg")
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "work.v2.image", { id: "img-1", size: "thumb" }, "read"])
})

test("a reference picture's query the wire has no field for is refused, not dropped", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  for (const query of ["?size=large", "?width=480", "?size=thumb&width=480"]) {
    const res = await reader.fetch("/v1/work/v2/images/img-1" + query)
    assert.equal(res.status, 501, query)
    assert.equal((await json<{ error: { code: string } }>(res)).error.code, "cloud_not_carried", query)
  }
  assert.equal(client.calls.filter((call) => call[0] === "_machineRequest").length, 0)
})

test("a reference picture the machine could not fit on its reply channel answers 429 cloud_read_busy", async () => {
  const client = new FakeClient()
  client.fail._machineRequest = failureFromMac({
    code: "cloud_read_busy", layer: "mac_transport", message: "the channel that answer goes on is full",
    detail: { retry_after: 5, lane: "egress", limit: 4 << 20 },
  }, 429, REF)
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/work/v2/images/img-1?size=thumb")
  assert.equal(res.status, 429)
  assert.equal((await json<{ error: { code: string } }>(res)).error.code, "cloud_read_busy")
})

test("a transcript's picture is read as bytes through the machine's `image`", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/artifacts/images/img-1?session=s1")
  assert.equal(res.status, 200)
  assert.equal(res.headers.get("content-type"), "image/png")
  assert.deepEqual([...new Uint8Array(await res.arrayBuffer())], [137, 80, 78, 71])
  assert.deepEqual(client.calls.pop(), ["image", { machine: "mac-a", session: "s1" }, "img-1"])
  const bare = await reader.fetch("/v1/artifacts/images/img-1")
  assert.equal((await json<{ error: { code: string } }>(bare)).error.code, "malformed_read")
})

// ---- F1, F2, F3, F5, F6, F12: what the writer must say, and send, and not send.


test("F2: every attempt of one card is one Cloud request, the card's own", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader } = seam(client)
  for (let attempt = 0; attempt < 2; attempt++) {
    await reader.fetch("/v1/sessions/s1/send", post({ text: "delete it" }, { "Idempotency-Key": "card-7" }))
  }
  const sends = client.calls.filter((c) => c[0] === "_read")
  assert.equal(sends.length, 2, "each attempt is asked of the machine and settled by its answer")
  for (const call of sends) {
    assert.deepEqual(call.slice(1, 5), [
      { machine: "mac-a", session: "s1" }, "send", { request: "card-7", execution_generation: EXECUTION, text: "delete it", images: [] }, "action:card-7",
    ])
  }
})

test("an older machine without durable receipt capability never receives a session write", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  client.descriptors.set("mac-a", { machine: { commands: ["send"] } })
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/send", post({ text: "hello" }, { "Idempotency-Key": "card-7" }))
  assert.equal(res.status, 501)
  assert.equal((await json<{ error: string }>(res)).error, "cloud_machine_unsupported")
  assert.deepEqual(client.calls, [])
})

test("a live descriptor restores durable note replies missing from the saved 64-word prefix", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  client.descriptors.set("mac-a", { machine: { commands: ["send", ...Array.from({ length: 63 }, (_, i) => `earlier-${i}`)] } })
  client.orchestratorSnapshots.set("mac-a", GO_DAEMON)
  const { reader } = seam(client)

  const sent = await reader.fetch("/v1/sessions/s1/send", post({ text: "suggested reply" }, { "Idempotency-Key": "note-1" }))
  assert.equal(sent.status, 200)
  assert.deepEqual(client.calls[0]?.slice(0, 3), ["_read", { machine: "mac-a", session: "s1" }, "send"])

  const receipt = await reader.fetch(`/v1/sessions/s1/cloud-receipts/note-1?action=send&execution_generation=${EXECUTION}`)
  assert.equal(receipt.status, 200)
  assert.equal(client.calls[1]?.[2], "session-receipt")
})

test("a cut cache without a live descriptor cannot reject or send a note reply as unsupported", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const saved = ["send", ...Array.from({ length: 63 }, (_, i) => `earlier-${i}`)]
  client.descriptors.set("mac-a", { machine: { commands: saved } })
  client.machineDescriptors.set("mac-a", { machine: { commands: saved } })
  const { reader } = seam(client, { t: 1_000 }, false, 1)
  const sent = await reader.fetch("/v1/sessions/s1/send", post({ text: "suggested reply" }, { "Idempotency-Key": "note-3" }))
  assert.equal(sent.status, 503)
  assert.equal((await json<{ error: string }>(sent)).error, "cloud_reconnecting")
  assert.deepEqual(client.calls, [], "the uncertain cached prefix cannot authorize a write")
})

test("a live descriptor that lacks durable receipts still refuses a note reply", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  client.orchestratorSnapshots.set("mac-a", { machine: { commands: ["send"] } })
  const { reader } = seam(client)
  const sent = await reader.fetch("/v1/sessions/s1/send", post({ text: "suggested reply" }, { "Idempotency-Key": "note-2" }))
  assert.equal(sent.status, 501)
  assert.deepEqual(client.calls, [], "an unsupported machine receives no write")
})

test("F1: a press names the question it answers, under the press's own request", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  client.descriptors.set("mac-a", GO_DAEMON)
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/key", post({ key: "2", expect: FINGERPRINT }, { "Idempotency-Key": "press-3" }))
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls.pop(), [
    "_read", { machine: "mac-a", session: "s1" }, "answer", { request: "press-3", execution_generation: EXECUTION, answer: "2", expect: FINGERPRINT },
    "action:press-3", undefined, { retireUncertain: true },
  ])
})

test("an Enter on words typed and never submitted names the words, not a question", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  client.descriptors.set("mac-a", GO_DAEMON)
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/key", post({ key: "enter", typed: "readCHILD.md" }, { "Idempotency-Key": "enter-1" }))
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls.pop(), [
    "_read", { machine: "mac-a", session: "s1" }, "answer", { request: "enter-1", execution_generation: EXECUTION, answer: "enter", typed: "readCHILD.md" },
    "action:enter-1", undefined, { retireUncertain: true },
  ])
  for (const [name, body] of [
    ["an Enter naming no words", { key: "enter" }],
    ["an Enter naming a question instead", { key: "enter", typed: "x", expect: FINGERPRINT }],
    ["a digit naming words instead of its question", { key: "2", typed: "x" }],
  ] as [string, Record<string, unknown>][]) {
    const refused = await reader.fetch("/v1/sessions/s1/key", post(body, { "Idempotency-Key": "invalid-press" }))
    assert.equal(refused.status, 428, name)
  }
  assert.deepEqual(client.calls.filter((c) => c[0] === "_read"), [], "nothing else was sealed")
})

test("F1, F7: a press that cannot be checked against the machine's screen is refused here, and nothing is sent", async () => {
  const cases: [string, (c: FakeClient) => void, Record<string, unknown>][] = [
    ["no question named", (c) => c.descriptors.set("mac-a", GO_DAEMON), { key: "2" }],
    ["a machine whose words are not known yet", (c) => c.descriptors.clear(), { key: "2", expect: FINGERPRINT }],
    ["a Mac that answers without checking (a Swift app)", (c) => {
      c.descriptors.set("mac-a", GO_DAEMON)
      c.macCapabilities.add("mac-a")
    }, { key: "2", expect: FINGERPRINT }],
  ]
  for (const [name, set, body] of cases) {
    const client = new FakeClient()
    client.rows = [row("s1")]
    set(client)
    const { reader } = seam(client)
    const res = await reader.fetch("/v1/sessions/s1/key", post(body, { "Idempotency-Key": "invalid-press" }))
    assert.equal(res.status, name === "a machine whose words are not known yet" ? 501 : 428, name)
    const refused = await json(res)
    assert.equal(refused.error, name === "a machine whose words are not known yet" ? "cloud_machine_unsupported" : "menu_unverified", name)
    assert.equal(refused.outcome, "not_done", name)
    assert.deepEqual(client.calls, [], name + ": nothing was sealed")
  }
})

test("F3: a write is `not_done` only when this page can prove it never reached the machine", async () => {
  // [what failed, the outcome the page must be told]
  const cases: [string, Error, string | undefined][] = [
    ["never sealed: the copied client refused before publishing", refusal("cloud_read_only", { layer: "browser", ref: null }), "not_done"],
    ["the relay said the machine is not connected", refusal("machine_offline", { layer: "relay", ref: REF }), "not_done"],
    ["the machine refused before acting", refusal("cloud_commands_disabled", { layer: "mac_preflight", ref: REF }), "not_done"],
    ["the machine's queue was full", refusal("cloud_ingress_busy", { layer: "mac_transport", ref: REF }), "not_done"],
    ["the socket dropped after the envelope was written", refusal("offline", { layer: "browser", ref: REF }), "unknown"],
    ["the token was replaced mid-flight", refusal("token_superseded", { layer: "relay", ref: REF }), "unknown"],
    ["the relay closed with an internal error", refusal("internal", { layer: "relay", ref: REF }), "unknown"],
    ["an error nobody named", refusal("unexpected_error", { layer: "browser", ref: REF }), "unknown"],
    ["the machine ran it and the reply was lost", refusal("command_answer_undeliverable", { layer: "mac_reply", ref: REF }), "unknown"],
    ["nothing answered in time", refusal("cloud_read_timeout", { layer: "browser", ref: null }), "unknown"],
    // The route's own refusal is read by its code, as the same refusal from a
    // daemon on this machine is (`session/outcome.ts`).
    ["the machine's route refused", refusal("terminal_io_failed", { layer: "mac_route", ref: REF }), undefined],
  ]
  for (const [name, failure, outcome] of cases) {
    const client = new FakeClient()
    client.rows = [row("s1")]
    client.fail._read = failure
    const { reader } = seam(client)
    const body = await json(await reader.fetch("/v1/sessions/s1/send", post({ text: "hi" }, { "Idempotency-Key": "card-1" })))
    assert.equal(body.outcome, outcome, name)
  }
})

test("F5: a write with neither an exact target nor a rich row is refused as unverified", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/gone/send", post({ text: "hi" }, { "Idempotency-Key": "card-1" }))
  assert.equal(res.status, 409)
  const body = await json(res)
  assert.equal(body.error, "session_unknown")
  assert.equal(body.outcome, "not_done")
  assert.deepEqual(client.calls, [])
})

test("a just-started Session sends through its verified projection before rich-row replay", async () => {
  const client = new FakeClient()
  let admitted = 0
  const reader = new RelayReader("mac-a", {
    resolveSession: async (machine, session) => machine === "mac-a" && session === "s1"
      ? { machineID: "mac-a", sessionID: "s1", executionGeneration: EXECUTION } : null,
    admitFleetMutation: async () => { admitted++ },
  })
  const writer = new RelayWriter(reader.writeHost)
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const response = await reader.fetch("/v1/sessions/s1/send", post({ text: "hi" }, { "Idempotency-Key": "first" }))
  assert.equal(response.status, 200)
  assert.equal(admitted, 1)
  assert.ok(client.calls.some((call) => call[0] === "_read" && call[2] === "send"))
})

test("F12: showing a session on the machine does not make every poll re-read its transcript", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const { reader, clock } = seam(client)
  const read = async () => reader.fetch("/v1/transcript?session=s1&limit=200")
  await read()
  await reader.fetch("/v1/sessions/s1/focus", post({}))
  for (let i = 0; i < 3; i++) {
    clock.t += 4_000
    await read()
  }
  assert.equal(client.transcriptAsks, 1, "focus changes nothing a transcript holds")
})

// F6. The machine's refusal reaches the writer through the copied client's own
// `failureFromMac`, which this test now uses instead of an error built by
// hand — the hand-built one carried `reasons` the real path never does.
test("F6: a blocked close, through the copied client's real failure path", async () => {
  const client = new FakeClient()
  client.rows = [row("s1")]
  const reasons = [{ kind: "obligation", code: "landing", subject_id: "t1", subject_kind: "task" }]
  client.fail._read = failureFromMac({ code: "close_blocked", layer: "mac_route", message: "still owed", reasons }, 409, REF)
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/sessions/s1/close", post({ force: false }, { "Idempotency-Key": "close-blocked-1" }))
  assert.equal(res.status, 409)
  const body = await json(res)
  assert.equal(body.error, "close_blocked")
  // What the page is really handed today. `cloud-failure.ts` keeps only the
  // §11.6 detail fields and `close_blocked` has none there, so the reasons
  // stop at the copied client. The close sheet reads them back from the row
  // it was refused against (`overlays/close-release.ts` `refusedReasons`);
  // carrying them here belongs in that copied file's source (the Swift app's
  // console) and is named by the todo below.
  assert.equal(body.reasons, undefined)
})

test("F6: a blocked close keeps its reasons across Clawdline Cloud",
  { todo: "cloud-failure.ts drops reasons outside the allowed detail fields" },
  async () => {
    const client = new FakeClient()
    client.rows = [row("s1")]
    const reasons = [{ kind: "obligation", code: "landing", subject_id: "t1", subject_kind: "task" }]
    client.fail._read = failureFromMac({ code: "close_blocked", layer: "mac_route", message: "still owed", reasons }, 409, REF)
    const { reader } = seam(client)
    const body = await json(await reader.fetch("/v1/sessions/s1/close", post({ force: false }, { "Idempotency-Key": "close-blocked-2" })))
    assert.deepEqual(body.reasons, reasons)
  })

// The three requests that change something about notifications. Each goes as
// the word the machine lists, with the browser's own subscription handed over
// whole: it is the browser's endpoint and the browser's keys, and anything
// reshaped on the way past is a chance to get a credential wrong.
test("registering for notifications goes as the machine's own three words", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const subscription = {
    endpoint: "https://web.push.apple.com/QWxpY2U",
    keys: { p256dh: "BPk", auth: "c2VjcmV0" },
  }

  const subscribed = await reader.fetch("/v1/push/subscribe", post(subscription))
  assert.equal(subscribed.status, 200)
  assert.deepEqual(await json(subscribed), { ok: true, id: "sub-1" })

  const tested = await reader.fetch("/v1/push/test", post({ session_id: "s1" }))
  assert.equal(tested.status, 200)
  assert.deepEqual(await json(tested), { ok: true, sent: 1, failed: 0 })

  // No session to tap back to is the account's test, and the word carries it
  // as an empty target rather than leaving the key out.
  await reader.fetch("/v1/push/test", post({}))
  await reader.fetch("/v1/push/unsubscribe", post({ id: "sub-1" }))

  assert.deepEqual(client.calls, [
    ["pushSubscribe", subscription],
    ["pushTest", "s1"],
    ["pushTest", ""],
    ["pushUnsubscribe", "sub-1"],
  ])
  assert.deepEqual(reader.log.map((x: { word?: string }) => x.word), [
    "push-subscribe", "push-test", "push-test", "push-unsubscribe",
  ])
})

// `push/api.ts` says it at the top: these four routes answer the gate's
// nested envelope, not the flat `{error, detail}` the rest of this daemon
// uses. It reads both, and what must not happen is a third spelling.
test("a refused registration comes back in the nested spelling `push/api.ts` reads", async () => {
  const client = new FakeClient()
  client.fail.pushSubscribe = failureFromMac(
    { code: "subscriptions_full", layer: "mac_route", message: "already notifies as many devices as it keeps" },
    507, REF,
  )
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/push/subscribe", post({ endpoint: "https://web.push.apple.com/QWxpY2U" }))
  assert.equal(res.status, 507)
  const body = await json<{ error: { code: string; message: string; layer: string; word: string } }>(res)
  assert.equal(typeof body.error, "object", "the flat spelling would put a string here")
  assert.equal(body.error.code, "subscriptions_full")
  assert.equal(typeof body.error.message, "string")
  assert.equal(body.error.layer, "mac_route")
  assert.equal(body.error.word, "push-subscribe")
  assert.equal(reader.log[reader.log.length - 1].code, "subscriptions_full")
})

// With the line down, the page is told so rather than left waiting: a write
// settles with a typed refusal, never a silence.
test("a registration with the line down is refused, not left to a transport error", async () => {
  const client = new FakeClient()
  client.ready = false
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/push/subscribe", post({ endpoint: "https://web.push.apple.com/QWxpY2U" }))
  assert.equal(res.status, 503)
  const body = await json<{ error: { code: string } }>(res)
  assert.equal(body.error.code, "offline")
})

// Making, saving, removing and running a schedule from a phone. The form's
// own requests, unchanged — `schedules-model.ts` spells them against a
// daemon on this machine's own network — reaching the copied client's four
// schedule methods, which route each one to the machine that owns it.
test("the schedule form's four writes reach the machine as its own four words", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const form = { title: "a schedule", at: "09:00", days: "daily", place_id: "mac-a\u0000p1", assistant: "claude",
    model: "", instructions: "do the thing", enabled: true, close_tab: "on_success", catch_up_hours: 6,
    notify_on_failure: true, timeout_minutes: 30 }

  const made = await reader.fetch("/v1/orchestrator/schedules", post(form, { "Idempotency-Key": "press-1" }))
  assert.equal(made.status, 200)
  assert.deepEqual(await json(made), { ok: true, schedule: { id: "sch-9", title: "a schedule" }, dispatch_enabled: true })

  const saved = await reader.fetch("/v1/orchestrator/schedules/sch%209", {
    ...post(form, { "Idempotency-Key": "press-2" }), method: "PATCH",
  })
  assert.equal(saved.status, 200)

  const removed = await reader.fetch("/v1/orchestrator/schedules/sch-9", {
    method: "DELETE", headers: { "Idempotency-Key": "press-3" },
  })
  assert.equal(removed.status, 200)

  const ran = await reader.fetch("/v1/orchestrator/schedules/sch-9/run", post({}, { "Idempotency-Key": "press-4" }))
  assert.equal(ran.status, 200)
  assert.deepEqual(await json(ran), { ok: true, task_id: "t-1" })

  const forced = await reader.fetch("/v1/orchestrator/schedules/sch-9/run",
    post({ force: true }, { "Idempotency-Key": "press-5" }))
  assert.equal(forced.status, 200)

  assert.deepEqual(client.calls, [
    // The form's body whole: the copied client reads `place_id` out of it to
    // find the machine, so nothing may be reshaped on the way past.
    ["createSchedule", form],
    ["_machineRequest", "mac-a", "schedule-update", { id: "sch 9", schedule: form }, "action"],
    ["_machineRequest", "mac-a", "schedule-delete", { id: "sch-9" }, "action"],
    ["_machineRequest", "mac-a", "schedule-run", { id: "sch-9" }, "action"],
    ["_machineRequest", "mac-a", "schedule-run", { id: "sch-9", force: true }, "action"],
  ])
  assert.deepEqual(reader.log.map((x: { word?: string; answer: string }) => [x.word, x.answer]), [
    ["schedule-create", "relay"], ["schedule-update", "relay"],
    ["schedule-delete", "relay"], ["schedule-run", "relay"], ["schedule-run", "relay"],
  ])
})

// Reading one schedule goes directly to the selected machine, so it can still
// open after a retained inventory has been replaced by a snapshot that does
// not carry schedules. Saving must use that same selected machine instead of
// looking the id up in the now-empty inventory a second time.
test("saving an open schedule does not depend on a retained schedule inventory", async () => {
  const client = new FakeClient()
  client.fail.updateSchedule = Object.assign(new Error("this schedule is not in the Cloud inventory"), {
    code: "not_found",
  })
  const { reader } = seam(client)
  const form = { title: "a schedule", place_id: "mac-a\u0000p1" }
  const saved = await reader.fetch("/v1/orchestrator/schedules/sch-9", {
    ...post(form), method: "PATCH",
  })
  assert.equal(saved.status, 200)
  assert.deepEqual(client.calls, [
    ["_machineRequest", "mac-a", "schedule-update", { id: "sch-9", schedule: form }, "action"],
  ])
})

// A schedule lives on the machine that runs it, and the list shows every
// machine's rows (docs/schedules.md). Each action on a row names the row's
// machine, and goes there rather than to this page's machine; a save naming
// another machine's Project is still refused, because a move is three writes,
// not one save (`cloud/schedule-move.ts`).
test("an action on another machine's schedule goes to that machine", async () => {
  const client = new FakeClient()
  client._scheduleBody = (schedule: unknown) => {
    const body = schedule as Record<string, unknown>
    return { machine: String(body.place_id).split("\u0000")[0], schedule: body }
  }
  const { reader } = seam(client)
  const form = { title: "a schedule", place_id: "linux-b\u0000p2" }
  const saved = await reader.fetch("/v1/orchestrator/schedules/sch-9?machine=linux-b", { ...post(form), method: "PATCH" })
  assert.equal(saved.status, 200)
  const removed = await reader.fetch("/v1/orchestrator/schedules/sch-9?machine=linux-b", { method: "DELETE" })
  assert.equal(removed.status, 200)
  const ran = await reader.fetch("/v1/orchestrator/schedules/sch-9/run?machine=linux-b", post({}))
  assert.equal(ran.status, 200)
  const places = await reader.fetch("/v1/places?machine=linux-b")
  assert.equal(places.status, 200)
  assert.deepEqual(client.calls, [
    ["_machineRequest", "linux-b", "schedule-update", { id: "sch-9", schedule: form }, "action"],
    ["_machineRequest", "linux-b", "schedule-delete", { id: "sch-9" }, "action"],
    ["_machineRequest", "linux-b", "schedule-run", { id: "sch-9" }, "action"],
    ["places", "linux-b"],
  ])

  client.calls.length = 0
  const crossed = await reader.fetch("/v1/orchestrator/schedules/sch-9?machine=mac-a", { ...post(form), method: "PATCH" })
  assert.equal(crossed.status, 409)
  assert.equal((await json<{ error: { code: string } }>(crossed)).error.code, "cloud_schedule_machine_mismatch")
  assert.deepEqual(client.calls, [], "nothing is written for a save that names another machine's Project")
})

// The schedule routes refuse through `writeAuthRefusal` and
// `writeBrokerRefusal` (internal/transport/http/schedules.go), both of which
// send `{"error":{"code","message",…}}` — and the form reads a broker
// refusal's extra fields out of that same object.
test("a refused schedule write comes back in the spelling its own route answers", async () => {
  const client = new FakeClient()
  client.fail._machineRequest = failureFromMac(
    { code: "task_already_running", layer: "mac_route", message: "that schedule is already running" },
    409, REF,
  )
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/orchestrator/schedules/sch-9/run", post({}))
  assert.equal(res.status, 409)
  const body = await json<{ error: { code: string; message: string; layer: string; word: string } }>(res)
  assert.equal(typeof body.error, "object", "the flat spelling would put a string here")
  assert.equal(body.error.code, "task_already_running")
  assert.equal(body.error.word, "schedule-run")
  assert.equal(reader.log[reader.log.length - 1].code, "task_already_running")
})

// A copied client older than the four words. Refused by name rather than
// thrown as a `TypeError` inside the form's own `then`.
test("a client that cannot write schedules is refused by name", async () => {
  const client = new FakeClient()
  const older = client as unknown as Record<string, unknown>
  for (const name of ["createSchedule", "_scheduleBody", "_machineRequest"]) older[name] = undefined
  const { reader } = seam(client)
  for (const [method, path] of [
    ["POST", "/v1/orchestrator/schedules"],
    ["PATCH", "/v1/orchestrator/schedules/sch-9"],
    ["DELETE", "/v1/orchestrator/schedules/sch-9"],
    ["POST", "/v1/orchestrator/schedules/sch-9/run"],
  ]) {
    const res = await reader.fetch(path, { ...post({}), method })
    assert.equal(res.status, 501, method + " " + path)
    assert.equal((await json<{ error: { code: string } }>(res)).error.code, "cloud_not_carried")
  }
  assert.deepEqual(client.calls, [], "nothing was asked of the machine")
})

// 常用句 from a phone: the sheet's own five requests, unchanged
// (`session/snippets-api.ts` spells them against a daemon on this machine's
// own network), reaching the copied client's four snippet methods — each of
// which names the machine whose settings change through the session the sheet was
// opened on.
test("the snippet sheet's four writes reach the machine as its own four words", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const identity = { machine: "mac-a", session: "s1" }
  const draft = { title: "a title", body: "a body", scope: "global" }

  const made = await reader.fetch("/v1/snippets?session=s1", post(draft, { "Idempotency-Key": "press-1" }))
  assert.equal(made.status, 200)
  assert.deepEqual(await json(made), { id: "sn-9", title: "a title", body: "a body", scope: "global", position: 0 })

  const saved = await reader.fetch("/v1/snippets/sn%209?session=s1", {
    ...post(draft, { "Idempotency-Key": "press-2" }), method: "PATCH",
  })
  assert.equal(saved.status, 200)

  const removed = await reader.fetch("/v1/snippets/sn-9?session=s1", {
    method: "DELETE", headers: { "Idempotency-Key": "press-3" },
  })
  assert.equal(removed.status, 200)

  const ordered = await reader.fetch("/v1/snippets/order?session=s1",
    post({ scope: "project", project: "/tmp/p", order: ["sn-9", "sn-8"] }, { "Idempotency-Key": "press-4" }))
  assert.equal(ordered.status, 200)

  assert.deepEqual(client.calls, [
    ["createSnippet", draft, identity],
    ["updateSnippet", "sn 9", draft, identity],
    ["deleteSnippet", "sn-9", identity],
    // Taken apart here and put back together by the copied client, which is
    // the producer for this word: `ordering` is its spelling and the local
    // route reads the same three fields under no name at all.
    ["orderSnippets", "project", "/tmp/p", ["sn-9", "sn-8"], identity],
  ])
  assert.deepEqual(reader.log.map((x: { word?: string; answer: string }) => [x.word, x.answer]), [
    ["snippet-create", "relay"], ["snippet-update", "relay"],
    ["snippet-delete", "relay"], ["snippet-order", "relay"],
  ])
})

// The snippet routes answer the flat `{"error":"code","detail":"…"}`
// (internal/transport/http/snippets.go), which is what `snippets-api.ts`
// branches on — and the limits ride beside it in `counts`, where the sheet
// reads them.
test("a refused snippet write comes back in the spelling its own route answers", async () => {
  const client = new FakeClient()
  client.fail.createSnippet = failureFromMac(
    { code: "snippet_limit_reached", layer: "mac_route", message: "this machine holds as many snippets as it may" },
    409, REF,
  )
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/snippets?session=s1", post({ title: "a title", body: "a body", scope: "global" }))
  assert.equal(res.status, 409)
  const body = await json<{ error: string; detail: string; word: string }>(res)
  assert.equal(typeof body.error, "string", "the nested spelling would put an object here")
  assert.equal(body.error, "snippet_limit_reached")
  assert.equal(reader.log[reader.log.length - 1].code, "snippet_limit_reached")
})

// A write that names no session is aimed at no machine, and is refused here
// rather than sent to a guess.
test("a snippet write that names no session is refused before anything is sealed", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/snippets", post({ title: "a title", body: "a body", scope: "global" }))
  assert.equal(res.status, 400)
  assert.equal((await json<{ error: string }>(res)).error, "bad_request")
  assert.deepEqual(client.calls, [], "nothing was asked of the machine")
})

// A copied client older than the four words, refused by name rather than
// thrown as a `TypeError` inside the sheet's own `then`.
test("a client that cannot write snippets is refused by name", async () => {
  const client = new FakeClient()
  const older = client as unknown as Record<string, unknown>
  for (const name of ["createSnippet", "updateSnippet", "deleteSnippet", "orderSnippets"]) older[name] = undefined
  const { reader } = seam(client)
  for (const [method, path] of [
    ["POST", "/v1/snippets?session=s1"],
    ["PATCH", "/v1/snippets/sn-9?session=s1"],
    ["DELETE", "/v1/snippets/sn-9?session=s1"],
    ["POST", "/v1/snippets/order?session=s1"],
  ]) {
    const res = await reader.fetch(path, { ...post({}), method })
    assert.equal(res.status, 501, method + " " + path)
    assert.equal((await json<{ error: string }>(res)).error, "cloud_not_carried")
  }
  assert.deepEqual(client.calls, [], "nothing was asked of the machine")
})

test("adding a Project on the selected machine carries its folder", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const folders = await reader.fetch("/v1/project-folders?machine=linux-b&path=%2Fprojects")
  assert.equal(folders.status, 200, await folders.text())
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "linux-b", "project-folders", { path: "/projects" }, "read"])
  const response = await reader.fetch("/v1/places?machine=linux-b", post({ paths: ["/projects/example"] }, { "Idempotency-Key": "add-1" }))
  assert.equal(response.status, 200, await response.text())
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "add-1", "linux-b", "project-add", { path: "/projects/example" }, "action"])
})

test("creating a folder keeps its name, parent, machine and retry key", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const init = post({ parent: "/projects", name: "sample" }, { "Idempotency-Key": "create-folder-1" })
  const response = await reader.fetch("/v1/project-folders?machine=linux-b", init)
  assert.equal(response.status, 200, await response.text())
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "create-folder-1", "linux-b", "project-folder-create", { parent: "/projects", name: "sample" }, "action"])
  const retry = await reader.fetch("/v1/project-folders?machine=linux-b", init)
  assert.equal(retry.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "create-folder-1", "linux-b", "project-folder-create", { parent: "/projects", name: "sample" }, "action"])
  for (const [path, body, headers] of [
    ["/v1/project-folders?machine=linux-b", { parent: "/projects", name: "sample" }, {}],
    ["/v1/project-folders?other=1", { parent: "/projects", name: "sample" }, { "Idempotency-Key": "x" }],
    ["/v1/project-folders", { parent: "/projects", name: "sample", extra: true }, { "Idempotency-Key": "x" }],
  ] as const) {
    const refused = await reader.fetch(path, post(body, headers))
    assert.equal(refused.status, 400)
  }
  assert.deepEqual(client.calls, [])
})

test("removing a Project uses its selected machine and rejects a changed path", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const init = { ...post({ place: "cloud-p1", paths: ["/repo"] }), method: "DELETE", headers: { "Idempotency-Key": "hide-1" } }
  const response = await reader.fetch("/v1/places", init)
  assert.equal(response.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "hide-1", "mac-a", "project-hide", { path: "/repo" }, "action"])
  const stale = await reader.fetch("/v1/places", { ...post({ place: "cloud-p1", paths: ["/other"] }), method: "DELETE", headers: { "Idempotency-Key": "hide-2" } })
  assert.equal(stale.status, 400)
  client._place = () => ({ machine: "different-machine", id: "p1", path: "/repo" })
  const foreign = await reader.fetch("/v1/places", init)
  assert.equal(foreign.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "hide-1", "different-machine", "project-hide", { path: "/repo" }, "action"])
})

test("a Project file save keeps its key, Project machine and exact file id", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const path = "/v1/projects/cloud-p1/files/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  const item = { expected_version: "v1", content: "updated" }
  const saved = await reader.fetch(path, { ...post(item), method: "PUT", headers: { "Idempotency-Key": "save-1" } })
  assert.equal(saved.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "save-1", "mac-a", "project-file-save",
    { project: "p1", file: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", item }, "action"])
  const missingKey = await reader.fetch(path, { ...post(item), method: "PUT" })
  assert.equal(missingKey.status, 400)
  client._place = () => ({ machine: "different-machine", id: "p1", path: "/fixture" })
  const wrongMachine = await reader.fetch(path, { ...post(item), method: "PUT", headers: { "Idempotency-Key": "save-2" } })
  assert.equal(wrongMachine.status, 409)
  assert.equal(writeRoute("PUT", "/v1/projects/cloud-p1/files/%2Fetc%2Fpasswd"), null)
})

test("Project memory review and restore keep their receipt keys and source machine", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const base = "/v1/projects/cloud-p1/memory/release-local"
  const item = { action: "merge", expected: "old", replacement: "release-shipped", expected_replacement: "new", body: "Combined evidence." }
  const reviewed = await reader.fetch(base + "/review", { ...post(item), headers: { "Idempotency-Key": "review-1" } })
  assert.equal(reviewed.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "review-1", "mac-a", "project-memory-review",
    { project: "p1", entry: "release-local", item }, "action"])
  const original = { action: "archive_original", expected: "old" }
  for (let attempt = 0; attempt < 2; attempt++) {
    const archived = await reader.fetch(base + "/review", { ...post(original), headers: { "Idempotency-Key": "archive-original-1" } })
    assert.equal(archived.status, 200)
    assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "archive-original-1", "mac-a", "project-memory-review",
      { project: "p1", entry: "release-local", item: original }, "action"])
  }
  const restore = await reader.fetch(base + "/restore", { method: "POST", headers: { "Idempotency-Key": "restore-1" } })
  assert.equal(restore.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "restore-1", "mac-a", "project-memory-restore",
    { project: "p1", entry: "release-local" }, "action"])
  const invalidRestore = await reader.fetch(base + "/restore", { ...post(item), headers: { "Idempotency-Key": "restore-2" } })
  assert.equal(invalidRestore.status, 400)
  client._place = () => ({ machine: "different-machine", id: "p1", path: "/fixture" })
  const foreign = await reader.fetch(base + "/review", { ...post(item), headers: { "Idempotency-Key": "review-2" } })
  assert.equal(foreign.status, 409)
  assert.deepEqual(client.calls, [])
})

test("an Antigravity consent change keeps its key, exact approval and Project machine", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const path = "/v1/projects/cloud-p1/antigravity-consent"
  const item = { action: "disable", revision: 2, scope: "project-and-linked-worktrees" }
  const applied = await reader.fetch(path, { ...post(item), headers: { "Idempotency-Key": "unify-1" } })
  assert.equal(applied.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "unify-1", "mac-a", "project-antigravity-consent-change", { project: "p1", item }, "action"])
  const missingKey = await reader.fetch(path, post(item))
  assert.equal(missingKey.status, 400)
  assert.equal((await json<{ error: string }>(missingKey)).error, "idempotency_key_required")
  const withQuery = await reader.fetch(path + "?force=1", { ...post(item), headers: { "Idempotency-Key": "unify-2" } })
  assert.equal(withQuery.status, 501)
  client._place = () => ({ machine: "different-machine", id: "p1", path: "/fixture" })
  const wrongMachine = await reader.fetch(path, { ...post(item), headers: { "Idempotency-Key": "unify-3" } })
  assert.equal(wrongMachine.status, 409)
  assert.deepEqual(client.calls, [], "only the first apply reached the machine")
  assert.equal(writeRoute("POST", "/v1/projects/cloud-p1/antigravity-consent/extra"), null)
  assert.equal(writeRoute("PUT", "/v1/projects/cloud-p1/antigravity-consent"), null)
})

test("a unify apply keeps its key and Project machine, and carries only the plan version", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const path = "/v1/projects/cloud-p1/unify"
  const item = { version: "plan-v1" }
  const applied = await reader.fetch(path, { ...post(item), headers: { "Idempotency-Key": "unify-1" } })
  assert.equal(applied.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "unify-1", "mac-a", "project-unify-apply", { project: "p1", item }, "action"])
  const missingKey = await reader.fetch(path, post(item))
  assert.equal(missingKey.status, 400)
  assert.equal((await json<{ error: string }>(missingKey)).error, "idempotency_key_required")
  const withQuery = await reader.fetch(path + "?force=1", { ...post(item), headers: { "Idempotency-Key": "unify-2" } })
  assert.equal(withQuery.status, 501)
  client._place = () => ({ machine: "different-machine", id: "p1", path: "/fixture" })
  const wrongMachine = await reader.fetch(path, { ...post(item), headers: { "Idempotency-Key": "unify-3" } })
  assert.equal(wrongMachine.status, 409)
  assert.deepEqual(client.calls, [], "only the first apply reached the machine")
  assert.equal(writeRoute("POST", "/v1/projects/cloud-p1/unify/extra"), null)
  assert.equal(writeRoute("PUT", "/v1/projects/cloud-p1/unify"), null)
})

test("a unify apply that stopped part-way over Cloud carries the local route's stopped answer", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const stopped = {
    outcome: "stopped",
    ran: [{ kind: "rules_add_import", paths: ["CLAUDE.md"], description: "Add the import.", edits: [] }],
    failed: { kind: "skill_link", paths: [".claude/skills/review"], description: "Link review.", edits: [] },
    plan: { status: "drifting", version: "plan-v2", links_available: true, rules: {}, skills: [], actions: [], conflicts: [] },
    error: "file_permission",
    detail: "Unify stopped: A file or directory could not be written with this machine's permissions.",
  }
  // `cloudops.stoppedUnify` sends this as the payload's body beside status 500,
  // and the copied client settles a body whatever the status.
  client.machineAnswer = stopped
  const raw = await reader.fetch("/v1/projects/cloud-p1/unify", { ...post({ version: "plan-v1" }), headers: { "Idempotency-Key": "unify-stopped" } })
  assert.equal(raw.status, 500, "the same status the local route answers")
  const answer = await raw.json()
  assert.equal(answer.outcome, "stopped")
  assert.deepEqual(answer.ran.map((action: { kind: string }) => action.kind), ["rules_add_import"])
  assert.equal(answer.failed?.kind, "skill_link")
  assert.equal(answer.plan.version, "plan-v2")
  assert.equal(answer.error, "file_permission")
  const api = readFileSync(new URL("../pages/projects/project-files-api.ts", import.meta.url), "utf8")
  // The screen's stopped view is drawn from exactly that answer.
  const source = readFileSync(new URL("../pages/projects/ProjectUnify.tsx", import.meta.url), "utf8")
})

test("a project settings apply and detach reach the mirror as its own words, and a read reaches the machine", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const item = { source: { machine: "mac-b", name: "Studio" }, project: { repo: "github.com/o/n" }, clone: false }
  const applied = await reader.fetch("/v1/project-sync/mirror", post(item))
  assert.equal(applied.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "project-mirror-apply", { item }, "action"])
  const detached = await reader.fetch("/v1/project-sync/mirror?repo=github.com%2Fo%2Fn", { method: "DELETE" })
  assert.equal(detached.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "project-mirror-detach", { repo: "github.com/o/n" }, "action"])
  assert.equal(writeRoute("GET", "/v1/project-sync/mirror"), null)
  assert.equal(writeRoute("PUT", "/v1/project-sync/mirror"), null)
})

test("the token bill's three reads cross as the machine's usage words, with the id and nothing else", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const cases: [string, string, string][] = [
    ["/v1/usage/sessions/c0ffee00-0000-4000-8000-000000000005", "usage.session", "c0ffee00-0000-4000-8000-000000000005"],
    ["/v1/usage/tasks/7a000000-0000-4000-8000-000000000001", "usage.task", "7a000000-0000-4000-8000-000000000001"],
    ["/v1/usage/items/w1", "usage.item", "w1"],
    // What `pages/work/api.ts` sends is `encodeURIComponent`'d; the machine is
    // asked for the id, not for its spelling in a URL.
    ["/v1/usage/items/w.1_a-b", "usage.item", "w.1_a-b"],
  ]
  for (const [path, word, id] of cases) {
    assert.equal(writeRoute("GET", path)?.word, word, path)
    const res = await reader.fetch(path)
    assert.equal(res.status, 200, path)
    assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", word, { id }, "read"], path)
  }
  // Nothing else under /v1/usage is a word, and a write to one is not a read.
  assert.equal(writeRoute("GET", "/v1/usage/sessions"), null)
  assert.equal(writeRoute("GET", "/v1/usage/sessions/c1/more"), null)
  assert.equal(writeRoute("GET", "/v1/usage/other/c1"), null)
  assert.equal(writeRoute("POST", "/v1/usage/items/w1"), null)

  // A query this wire has no field for is refused by name rather than dropped.
  const queried = await reader.fetch("/v1/usage/items/w1?since=1")
  assert.equal(queried.status, 501)
  assert.equal((await json(queried)).error, "cloud_not_carried")

  // The route's own refusal crosses with its code, in the flat spelling the
  // bill's reader takes (`pages/work/api.ts`, `RefusalError`).
  client.fail._machineRequest = refusal("unknown_item", { status: 404, layer: "mac_route", message: "No Board item has this id." })
  const unknown = await reader.fetch("/v1/usage/items/w404")
  assert.equal(unknown.status, 404)
  assert.equal((await json(unknown)).error, "unknown_item")
})

test("the compaction comparison crosses as its machine word, with since and nothing else", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  assert.equal(writeRoute("GET", "/v1/usage/compare-compaction")?.word, "usage.compare-compaction")
  const plain = await reader.fetch("/v1/usage/compare-compaction")
  assert.equal(plain.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "usage.compare-compaction", {}, "read"])
  const ranged = await reader.fetch("/v1/usage/compare-compaction?since=30d")
  assert.equal(ranged.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "usage.compare-compaction", { since: "30d" }, "read"])

  // Nothing under it is a word, and a write to it is not a read.
  assert.equal(writeRoute("GET", "/v1/usage/compare-compaction/more"), null)
  assert.equal(writeRoute("POST", "/v1/usage/compare-compaction"), null)

  // A field the word does not carry, or since twice, is refused by name.
  for (const path of ["/v1/usage/compare-compaction?limit=3", "/v1/usage/compare-compaction?since=1d&since=2d"]) {
    const res = await reader.fetch(path)
    assert.equal(res.status, 501, path)
    assert.equal((await json(res)).error, "cloud_not_carried", path)
  }

  // The route's own refusal of a since it cannot read crosses with its code.
  client.fail._machineRequest = refusal("bad_request", { status: 400, layer: "mac_route", message: "since: out of range." })
  const bad = await reader.fetch("/v1/usage/compare-compaction?since=0d")
  assert.equal(bad.status, 400)
  assert.equal((await json(bad)).error, "bad_request")
})

test("the work samples cross as their machine word, with since, until and nothing else", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  assert.equal(writeRoute("GET", "/v1/usage/work-samples")?.word, "usage.work-samples")
  const plain = await reader.fetch("/v1/usage/work-samples")
  assert.equal(plain.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "usage.work-samples", {}, "read"])
  const ranged = await reader.fetch("/v1/usage/work-samples?since=1790000000&until=1791000000")
  assert.equal(ranged.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "usage.work-samples", { since: "1790000000", until: "1791000000" }, "read"])

  assert.equal(writeRoute("GET", "/v1/usage/work-samples/more"), null)
  assert.equal(writeRoute("POST", "/v1/usage/work-samples"), null)

  for (const path of ["/v1/usage/work-samples?limit=3", "/v1/usage/work-samples?until=1&until=2"]) {
    const res = await reader.fetch(path)
    assert.equal(res.status, 501, path)
    assert.equal((await json(res)).error, "cloud_not_carried", path)
  }
})

test("retired verification routes do not send Cloud requests", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  for (const [method, path] of [
    ["GET", "/v1/verifications"],
    ["GET", "/v1/verifications/old-record"],
    ["POST", "/v1/verifications"],
    ["POST", "/v1/verifications/old-record/notes"],
    ["POST", "/v1/verifications/old-record/criteria/0"],
    ["POST", "/v1/verifications/old-record/close"],
    ["DELETE", "/v1/verifications/old-record"],
  ]) {
    assert.equal((await reader.fetch(path, { method })).status, 501, path)
  }
  assert.deepEqual(client.calls, [])
})

test("the capacity block crosses as its machine word, with no field of its own", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  assert.equal(writeRoute("GET", "/v1/capacity")?.word, "capacity")
  const read = await reader.fetch("/v1/capacity")
  assert.equal(read.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "capacity", {}, "read"])

  // Nothing under it is a word, and a write to it is not a read.
  assert.equal(writeRoute("GET", "/v1/capacity/artifacts.drops"), null)
  assert.equal(writeRoute("POST", "/v1/capacity"), null)

  // A query the route does not read is refused by name, not dropped.
  const extra = await reader.fetch("/v1/capacity?all=1")
  assert.equal(extra.status, 501)
  assert.equal((await json<{ error: { code: string } }>(extra)).error.code, "cloud_not_carried")

  // The route's own refusal crosses with its code.
  client.fail._machineRequest = refusal("bad_request", { status: 405, layer: "mac_route", message: "The capacity panel is read with GET." })
  const bad = await reader.fetch("/v1/capacity")
  assert.equal(bad.status, 405)
  assert.equal((await json<{ error: { code: string } }>(bad)).error.code, "bad_request")
})

test("a phone reads and changes the voice cards on the machine it follows", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)

  assert.deepEqual(writeRoute("GET", "/v1/settings/voice"), { op: "voice-settings", word: "voice-settings" })
  const read = await reader.fetch("/v1/settings/voice")
  assert.equal(read.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "voice-settings", {}, "read"])

  const write = await reader.fetch("/v1/settings/voice", post({ voice_transcription: "openai_realtime", voice_polish: true, voice_vocabulary: ["Tailscale"] }))
  assert.equal(write.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "voice-settings-update", {
    changes: { voice_transcription: "openai_realtime", voice_polish: true, voice_vocabulary: ["Tailscale"] },
  }, "action"])

  const grant = await reader.fetch("/v1/voice/live-transcription", post({}, { "Idempotency-Key": "dictation-1" }))
  assert.equal(grant.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "dictation-1", "mac-a", "voice-live-transcription", {}, "action"])

  for (const path of ["/v1/settings/voice/extra", "/v1/settings/voice?all=1"]) {
    const res = await reader.fetch(path)
    assert.equal(res.status, 501, path)
  }
  // The rest of the machine's settings still do not cross.
  assert.equal(writeRoute("POST", "/v1/settings/browser"), null)
})

test("a phone reads and changes only the two default models", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)

  assert.deepEqual(writeRoute("GET", "/v1/settings/default-models"), {
    op: "default-models", word: "default-models",
  })
  const read = await reader.fetch("/v1/settings/default-models")
  assert.equal(read.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "default-models", {}, "read"])

  const write = await reader.fetch("/v1/settings/default-models", post({ codex_default_model: "gpt-6" }))
  assert.equal(write.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "default-models-update", {
    changes: { codex_default_model: "gpt-6" },
  }, "action"])

  for (const path of ["/v1/settings/default-models/extra", "/v1/settings/default-models?all=1"]) {
    const res = await reader.fetch(path)
    assert.equal(res.status, 501, path)
  }
  assert.equal(writeRoute("POST", "/v1/settings"), null)
  assert.equal(writeRoute("POST", "/v1/settings/browser"), null)
})

test("a phone manages machine notification switches without subscribing this browser", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const read = await reader.fetch("/v1/settings/notifications")
  assert.equal(read.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "notification-settings", {}, "read"])
  const write = await reader.fetch("/v1/settings/notifications", post({ push_on_waiting: false, push_on_model_capacity: false }))
  assert.equal(write.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "notification-settings-update", {
    changes: { push_on_waiting: false, push_on_model_capacity: false },
  }, "action"])
  assert.equal((await reader.fetch("/v1/settings/notifications?all=1")).status, 501)
})

test("a phone reads and changes only the two work gates", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)

  assert.deepEqual(writeRoute("GET", "/v1/settings/work-gates"), {
    op: "work-gate-settings", word: "work-gate-settings",
  })
  const read = await reader.fetch("/v1/settings/work-gates")
  assert.equal(read.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "work-gate-settings", {}, "read"])

  const write = await reader.fetch("/v1/settings/work-gates", post({ planning_gate: true, verify_gate: true }))
  assert.equal(write.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "work-gate-settings-update", {
    changes: { planning_gate: true, verify_gate: true },
  }, "action"])

  for (const path of ["/v1/settings/work-gates/extra", "/v1/settings/work-gates?all=1"]) {
    const res = await reader.fetch(path)
    assert.equal(res.status, 501, path)
  }
  assert.equal(writeRoute("POST", "/v1/settings"), null)
})

test("a phone can save the Board AI consent under the command's own receipt", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const command = {
    operation: "set_ai_consent",
    provider: "codex",
    enabled: true,
    policy: "board-reading-v1",
    expectedRevision: 4,
    requestId: "board-setting-1",
  }

  const write = await reader.fetch("/v1/board", post(command))
  assert.equal(write.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "board-setting-1", "mac-a", "board-command", {
    command,
  }, "action"])

  const missing = await reader.fetch("/v1/board", post({ ...command, requestId: "" }))
  assert.equal(missing.status, 400)
  assert.equal(client.calls.length, 0)
})

test("the sessions a reboot took away cross as the machine's three words, under the press's key", async () => {
  // Parsed before the session writes, which would take `restorable` for a
  // session id and `restore` for an action it does not have.
  assert.deepEqual(writeRoute("GET", "/v1/sessions/restorable"), { op: "restorable", word: "restorable-sessions" })
  assert.deepEqual(writeRoute("POST", "/v1/sessions/restorable/restore"), { op: "restore", word: "restore-sessions" })
  assert.deepEqual(writeRoute("POST", "/v1/sessions/restorable/dismiss"), { op: "restore", word: "dismiss-restorable" })
  assert.equal(writeRoute("POST", "/v1/sessions/restorable"), null)
  assert.equal(writeRoute("GET", "/v1/sessions/restorable/restore"), null)
  assert.equal(writeRoute("POST", "/v1/sessions/restorable/other"), null)
  // A session that happens to be called `restorable` still has a git read.
  assert.equal(writeRoute("GET", "/v1/sessions/restorable/git")?.word, "git")

  const client = new FakeClient()
  const { reader } = seam(client)
  const list = await reader.fetch("/v1/sessions/restorable")
  assert.equal(list.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "restorable-sessions", {}, "read"])

  const restored = await reader.fetch("/v1/sessions/restorable/restore",
    post({ conversations: ["c1", "c2"] }, { "Idempotency-Key": "press-restore-1" }))
  assert.equal(restored.status, 200)
  assert.deepEqual(client.calls.pop(),
    ["_machineRequestAs", "press-restore-1", "mac-a", "restore-sessions", { conversations: ["c1", "c2"] }, "action"])

  // "Skip all" names no list, and the word keeps that: absent, not empty.
  const all = await reader.fetch("/v1/sessions/restorable/dismiss", post({}, { "Idempotency-Key": "press-dismiss-1" }))
  assert.equal(all.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "press-dismiss-1", "mac-a", "dismiss-restorable", {}, "action"])
  const some = await reader.fetch("/v1/sessions/restorable/dismiss",
    post({ conversations: ["c3"] }, { "Idempotency-Key": "press-dismiss-2" }))
  assert.equal(some.status, 200)
  assert.deepEqual(client.calls.pop(),
    ["_machineRequestAs", "press-dismiss-2", "mac-a", "dismiss-restorable", { conversations: ["c3"] }, "action"])

  // A command without the press's key is refused here, as the route refuses
  // it, and nothing is sealed.
  const keyless = await reader.fetch("/v1/sessions/restorable/restore", post({ conversations: ["c1"] }))
  assert.equal(keyless.status, 400)
  assert.equal((await json<{ error: string }>(keyless)).error, "bad_request")
  assert.equal(client.calls.length, 0)

  // A query the route does not read is refused by name, not dropped.
  const extra = await reader.fetch("/v1/sessions/restorable?all=1")
  assert.equal(extra.status, 501)

  // The route's refusal crosses flat, with its code.
  client.fail._machineRequestAs = failureFromMac({
    code: "restore_batch_too_large", layer: "mac_route", message: "At most 20 conversations.",
  }, 400, REF)
  const tooMany = await reader.fetch("/v1/sessions/restorable/restore",
    post({ conversations: ["c1"] }, { "Idempotency-Key": "press-restore-2" }))
  assert.equal(tooMany.status, 400)
  assert.equal((await json<{ error: string }>(tooMany)).error, "restore_batch_too_large")
})

test("an archive rides its Session's channel, and the archive's list and restore are the machine's", async () => {
  // Parsed before the session writes, which would take `archived` for a
  // session id and `restore` for an action it does not have.
  assert.deepEqual(writeRoute("POST", "/v1/sessions/s1/archive"), { op: "archive", word: "archive-session", session: "s1" })
  assert.deepEqual(writeRoute("GET", "/v1/sessions/archived"), { op: "archived", word: "archived-sessions" })
  assert.deepEqual(writeRoute("POST", "/v1/sessions/archived/restore"), { op: "restore-archived", word: "restore-archived" })
  assert.deepEqual(writeRoute("POST", "/v1/sessions/archived/forget"), { op: "forget-archived", word: "forget-archived" })
  assert.equal(writeRoute("POST", "/v1/sessions/archived"), null)
  assert.equal(writeRoute("GET", "/v1/sessions/archived/restore"), null)
  assert.equal(writeRoute("POST", "/v1/sessions/archived/other"), null)

  const client = new FakeClient()
  client.rows = [row("s1", { closeability: { version: "cv-archive" } })]
  const { reader } = seam(client)
  assert.deepEqual((await reader.snapshot()).sessions.map((s) => s.id), ["s1"])

  // The archive is the close's decision: its key is the command's request and
  // `force` is carried as the word spells it.
  const archived = await reader.fetch("/v1/sessions/s1/archive", post({ force: true, expected_closeability_version: "cv-stale" }, { "Idempotency-Key": "press-archive-1" }))
  assert.equal(archived.status, 200)
  assert.deepEqual(client.calls.pop(), [
    "_read", { machine: "mac-a", session: "s1" }, "archive-session",
    { request: "press-archive-1", execution_generation: EXECUTION, force: true, expected_closeability_version: "cv-stale" }, "action:press-archive-1", undefined, undefined,
  ])
  assert.deepEqual((await reader.snapshot()).sessions, [], "an archive is a close: the row goes with it")

  // Without the press's key nothing is sealed.
  client.rows = [row("s2")]
  const keyless = await reader.fetch("/v1/sessions/s2/archive", post({}))
  assert.equal(keyless.status, 400)
  assert.equal(client.calls.filter((c) => c[0] === "_read").length, 0)

  const list = await reader.fetch("/v1/sessions/archived")
  assert.equal(list.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "archived-sessions", {}, "read"])
  const extra = await reader.fetch("/v1/sessions/archived?all=1")
  assert.equal(extra.status, 501)

  const restored = await reader.fetch("/v1/sessions/archived/restore",
    post({ conversations: ["c1"] }, { "Idempotency-Key": "press-restore-archived-1" }))
  assert.equal(restored.status, 200)
  assert.deepEqual(client.calls.pop(),
    ["_machineRequestAs", "press-restore-archived-1", "mac-a", "restore-archived", { conversations: ["c1"] }, "action"])
  const restoreKeyless = await reader.fetch("/v1/sessions/archived/restore", post({ conversations: ["c1"] }))
  assert.equal(restoreKeyless.status, 400)

  // The route's refusal crosses flat, with its code.
  client.fail._machineRequestAs = failureFromMac({
    code: "archive_batch_too_large", layer: "mac_route", message: "At most 20 conversations.",
  }, 400, REF)
  const tooMany = await reader.fetch("/v1/sessions/archived/restore",
    post({ conversations: ["c1"] }, { "Idempotency-Key": "press-restore-archived-2" }))
  assert.equal(tooMany.status, 400)
  assert.equal((await json<{ error: string }>(tooMany)).error, "archive_batch_too_large")
})

test("the machine dashboard crosses as its machine word, with no field of its own", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  assert.equal(writeRoute("GET", "/v1/machine/usage")?.word, "machine-usage")
  const read = await reader.fetch("/v1/machine/usage")
  assert.equal(read.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "machine-usage", {}, "read"])

  assert.equal(writeRoute("GET", "/v1/machine"), null)
  assert.equal(writeRoute("GET", "/v1/machine/usage/1"), null)
  assert.equal(writeRoute("POST", "/v1/machine/usage"), null)

  const extra = await reader.fetch("/v1/machine/usage?pid=1")
  assert.equal(extra.status, 501)
  assert.equal((await json<{ error: { code: string } }>(extra)).error.code, "cloud_not_carried")

  // A machine without a reader says so with its own code.
  client.fail._machineRequest = refusal("machine_usage_unsupported", { status: 501, layer: "mac_route", message: "machine usage is read on Linux only" })
  const bad = await reader.fetch("/v1/machine/usage")
  assert.equal(bad.status, 501)
  assert.equal((await json<{ error: { code: string } }>(bad)).error.code, "machine_usage_unsupported")
})

test("the update read crosses as its machine word, with no field of its own", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  assert.equal(writeRoute("GET", "/v1/update")?.word, "update")
  const read = await reader.fetch("/v1/update")
  assert.equal(read.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "update", {}, "read"])

  const fresh = await reader.fetch("/v1/update/fresh")
  assert.equal(fresh.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "update-fresh", {}, "read"])

  assert.equal(writeRoute("GET", "/v1/update/1"), null)
  assert.equal(writeRoute("POST", "/v1/update"), null)
  assert.equal(writeRoute("GET", "/v1/update/apply"), null)

  const extra = await reader.fetch("/v1/update?apply=1")
  assert.equal(extra.status, 501)
  assert.equal((await json<{ error: { code: string } }>(extra)).error.code, "cloud_not_carried")

  // A machine whose daemon predates the word says so with its own code.
  client.fail._machineRequest = refusal("unknown_command", { status: 501, layer: "mac_route", message: "update" })
  const old = await reader.fetch("/v1/update")
  assert.equal(old.status, 501)
  assert.equal((await json<{ error: { code: string } }>(old)).error.code, "unknown_command")
})

test("the update press crosses as a machine command with nothing but its key", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  assert.equal(writeRoute("POST", "/v1/update/apply")?.word, "update-apply")
  const pressed = await reader.fetch("/v1/update/apply", post({}, { "Idempotency-Key": "press-1" }))
  assert.equal(pressed.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "press-1", "mac-a", "update-apply", {}, "action"])

  // Naming a release or forcing one is the machine's own CLI, never a phone's.
  for (const body of [{ version: "v9.9.9" }, { force: true }]) {
    const refused = await reader.fetch("/v1/update/apply", post(body, { "Idempotency-Key": "press-2" }))
    assert.equal(refused.status, 501, JSON.stringify(body))
    assert.equal(client.calls.length, 0)
  }
  const query = await reader.fetch("/v1/update/apply?version=v1", post({}))
  assert.equal(query.status, 501)

  // A machine that predates the word says so with its own code.
  client.fail._machineRequestAs = refusal("unknown_command", { status: 501, layer: "mac_route", message: "update-apply" })
  const old = await reader.fetch("/v1/update/apply", post({}, { "Idempotency-Key": "press-3" }))
  assert.equal(old.status, 501)
  assert.equal((await json<{ error: string }>(old)).error, "unknown_command")
})

test("squad settings carry per-field patches and package reads never gain write authority", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const patch = { definition_id: "role-a", expected_version: 3, overrides: { handbook: { present: true, value: "" } } }
  const saved = await reader.fetch("/v1/squad/settings", {
    method: "PUT", headers: { "Content-Type": "application/json", "Idempotency-Key": "save-1" }, body: JSON.stringify(patch),
  })
  assert.equal(saved.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "save-1", "mac-a", "squad.settings.update", { changes: patch }, "action"])

  const archive = { archive_base64: "UEs=", scope_id: "global" }
  assert.equal((await reader.fetch("/v1/squad-packages/preview", post(archive))).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "squad.packages.preview", { package: archive }, "read"])

  const publicExport = { private_scopes: [], confirm_private: false }
  assert.equal((await reader.fetch("/v1/squad-packages/export", post(publicExport))).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "squad.packages.export", { package: publicExport }, "read"])

  const privateExport = { private_scopes: ["global", "project-a"], confirm_private: true }
  assert.equal((await reader.fetch("/v1/squad-packages/export", post(privateExport, { "Idempotency-Key": "export-1" }))).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "export-1", "mac-a", "squad.packages.export.private", { package: privateExport }, "action"])

  const adopt = { ...archive, preview_token: "token", choices: { "role-a": "keep" } }
  assert.equal((await reader.fetch("/v1/squad-packages/adopt", post(adopt, { "Idempotency-Key": "adopt-1" }))).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "adopt-1", "mac-a", "squad.packages.adopt", { package: adopt }, "action"])

  const sent = client.calls.length
  assert.equal((await reader.fetch("/v1/squad-packages/export", post({ private_scopes: ["global"], confirm_private: false }))).status, 400)
  assert.equal((await reader.fetch("/v1/squad-packages/adopt", post(adopt))).status, 400)
  assert.equal((await reader.fetch("/v1/squad/session-events", post({ skill_id: "x" }))).status, 501)
  assert.equal(client.calls.length, sent, "refused commands never reach the machine")
})

// Measured in a production browser: while the page's own relay socket was
// renewing, `GET /v1/places` answered 503 `offline` (layer `browser`) for
// minutes, because the writer carries that read and asked `connected()`, which
// throws the moment the attached client is not ready. The reader's own machine
// reads already waited for the client `keepConnected` attaches next; the reads
// the writer carries now wait the same bound. Receipt-keyed sends do too.
type Pausable = FakeClient & { lifecycle?: (reason: string) => boolean }

function pausedSeam(coming: boolean, waitMs: number) {
  const retired = new FakeClient() as Pausable
  retired.ready = false
  const demands: string[] = []
  retired.lifecycle = (reason) => {
    demands.push(reason)
    return coming
  }
  const reader = new RelayReader("mac-a", { now: () => 1_000, reconnectWaitMs: waitMs })
  const writer = new RelayWriter(reader.writeHost, { now: () => 1_000, requestID: () => "req-1" })
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(retired)
  return { reader, retired, demands }
}

test("a carried read asked while the page's connection renews waits for the next client", async () => {
  const { reader, retired, demands } = pausedSeam(true, 5_000)
  const renewed = new FakeClient()
  const asked = reader.fetch("/v1/places")
  await new Promise((resolve) => setTimeout(resolve, 5))
  reader.attach(renewed)
  const res = await asked
  assert.equal(res.status, 200)
  assert.ok(Array.isArray((await json(res)).places))
  assert.deepEqual(demands, ["demand"], "the paused client is asked to reconnect")
  assert.deepEqual(retired.calls, [], "nothing is sent through the retired client")
  assert.deepEqual(renewed.calls, [["places", "mac-a"]])
})

test("a carried read nobody reconnects for is refused as reconnecting and retryable, not offline", async () => {
  const { reader, retired } = pausedSeam(true, 20)
  const started = Date.now()
  const res = await reader.fetch("/v1/places")
  assert.ok(Date.now() - started >= 15, "it waited the bound")
  assert.equal(res.status, 503)
  const body = await json<{ error: { code: string; message: string; layer: string; retryable: boolean; outcome: string } }>(res)
  assert.equal(body.error.code, "cloud_reconnecting")
  assert.equal(body.error.layer, "browser")
  assert.equal(body.error.retryable, true)
  assert.equal(body.error.outcome, "not_done")
  assert.match(body.error.message, /renewing/)
  assert.match(body.error.message, /machine was not asked/)
  assert.deepEqual(retired.calls, [])
})

test("a carried read is refused as reconnecting at once when no client is coming", async () => {
  const { reader, retired } = pausedSeam(false, 5_000)
  const started = Date.now()
  const res = await reader.fetch("/v1/places/p1/sessions/claude")
  assert.ok(Date.now() - started < 1_000, "it did not wait")
  assert.equal(res.status, 503)
  const body = await json<{ error: { code: string; retryable: boolean; layer: string } }>(res)
  assert.equal(body.error.code, "cloud_reconnecting")
  assert.equal(body.error.retryable, true)
  assert.equal(body.error.layer, "browser")
  assert.deepEqual(retired.calls, [])
})

test("the caller's signal ends a carried read's wait for the connection", async () => {
  const { reader, retired } = pausedSeam(true, 5_000)
  const controller = new AbortController()
  const started = Date.now()
  const asked = reader.fetch("/v1/places", { signal: controller.signal })
  setTimeout(() => controller.abort(), 5)
  await assert.rejects(asked, (error: Error) => error.name === "AbortError")
  assert.ok(Date.now() - started < 1_000, "it stopped waiting when asked to")
  reader.attach(new FakeClient())
  assert.deepEqual(retired.calls, [])
})

test("a receipt-keyed send during the gap waits for reconnection and is carried once", async () => {
  const { reader, retired, demands } = pausedSeam(true, 5_000)
  const sent = reader.fetch("/v1/sessions/s1/send", post({ text: "hi" }, { "Idempotency-Key": "send-during-gap" }))
  await new Promise((resolve) => setTimeout(resolve, 5))
  const renewed = new FakeClient()
  renewed.rows = [row("s1")]
  reader.attach(renewed)
  const res = await sent
  assert.equal(res.status, 200)
  assert.deepEqual(demands, ["demand"])
  assert.deepEqual(retired.calls, [])
  assert.equal(renewed.calls.filter(([name]) => name === "_read").length, 1, "the original press is carried once")
})

test("a send is refused without writing when reconnection never arrives", async () => {
  const { reader, retired } = pausedSeam(true, 20)
  const res = await reader.fetch("/v1/sessions/s1/send", post({ text: "hi" }, { "Idempotency-Key": "send-no-line" }))
  assert.equal(res.status, 503)
  const body = await json<{ error: string; outcome: string }>(res)
  assert.equal(body.error, "cloud_reconnecting")
  assert.equal(body.outcome, "not_done")
  assert.deepEqual(retired.calls, [])
})

test("a send whose capability wait crosses a client renewal uses the successor's descriptor", async () => {
  const old = new FakeClient()
  const cut = { machine: { commands: Array.from({ length: 64 }, (_, n) => `saved-${n}`) } }
  old.descriptors.set("mac-a", cut)
  old.machineDescriptors.set("mac-a", cut)
  const { reader } = seam(old, { t: 1_000 }, true, 20)
  const asked = reader.fetch("/v1/sessions/s1/send", post({ text: "hi" }, { "Idempotency-Key": "send-after-renewal" }))
  await new Promise((resolve) => setTimeout(resolve, 5))
  const renewed = new FakeClient()
  reader.attach(renewed)
  const answer = await asked
  assert.equal(answer.status, 200)
  assert.equal(old.calls.length, 0)
  assert.equal(renewed.calls.filter(([name]) => name === "_read").length, 1)
})

test("a rejected send reports which browser gate stopped it without its contents", async () => {
  const old = new FakeClient()
  const cut = { machine: { commands: Array.from({ length: 64 }, (_, n) => `saved-${n}`) } }
  old.descriptors.set("mac-a", cut)
  old.machineDescriptors.set("mac-a", cut)
  const recorded: Array<{ event: string; data: Record<string, unknown> }> = []
  Object.assign(old, { viewerEvents: { record: (event: string, data: Record<string, unknown>) => recorded.push({ event, data }) } })
  const { reader } = seam(old, { t: 1_000 }, true, 10)
  const answer = await reader.fetch("/v1/sessions/s1/send", post({ text: "private words" }, { "Idempotency-Key": "send-incomplete" }))
  assert.equal(answer.status, 503)
  assert.deepEqual(recorded.map(({ event, data }) => [event, data.word, data.code, data.stage]),
    [["cloud.write.failed", "send", "cloud_reconnecting", "command_list_incomplete"]])
  assert.equal(JSON.stringify(recorded).includes("private words"), false)
  assert.equal(old.calls.length, 0)
})

test("a persisted complete command list admits close before the next descriptor", async () => {
  const client = new FakeClient()
  const commands = Array.from({ length: 151 }, (_, n) => `saved-${n}`)
  commands[149] = "end"
  commands[150] = "session-receipt"
  client.machineDescriptors.set("mac-a", { machine: { commands } })
  const { reader } = seam(client, { t: 1_000 }, true, 10)
  const result = await reader.fetch("/v1/sessions/s1/close",
    post({ force: false }, { "Idempotency-Key": "close-from-cache" }))
  assert.equal(result.status, 200)
  assert.equal(client.calls.filter(([name]) => name === "_read").length, 1)
})

test("every read the writer carries is one it waits for", () => {
  const reads: [string, string][] = [
    ["/v1/voice/source", "voice-source"],
    ["/v1/work/v2/images/a1", "work-v2-image"],
    ["/v1/usage/compare-compaction", "usage-compare"],
    ["/v1/usage/compare-handoff", "usage-compare"],
    ["/v1/usage/overview", "usage-overview"],
    ["/v1/usage/work-samples", "usage-work-samples"],
    ["/v1/usage/sessions/s1", "usage"],
    ["/v1/capacity", "capacity"],
    ["/v1/provider-quotas", "provider-quotas"],
    ["/v1/provider-quotas/refresh", "provider-quotas-refresh"],
    ["/v1/browser/status", "chrome-tab-status"],
    ["/v1/browser/screenshot", "chrome-tab-screenshot"],
    ["/v1/browser/activity", "chrome-tab-activity"],
    ["/v1/browser/settings", "chrome-settings"],
    ["/v1/browser/audit", "chrome-audit"],
    ["/v1/browser/setup", "chrome-setup"],
    ["/v1/computer/status", "computer-read"],
    ["/v1/computer/settings", "computer-read"],
    ["/v1/computer/audit", "computer-read"],
    ["/v1/doctor", "doctor"],
    ["/v1/settings/default-models", "default-models"],
    ["/v1/model-catalog", "machine-read"],
    ["/v1/settings/voice", "voice-settings"],
    ["/v1/notification-rules", "notification-rules"],
    ["/v1/settings/notifications", "notification-settings"],
    ["/v1/settings/work-gates", "work-gate-settings"],
    ["/v1/settings/workflow", "workflow-settings"],
    ["/v1/settings/integrations", "integration-settings"],
    ["/v1/integrations/github", "issue-tracker-read"],
    ["/v1/integrations/jira", "issue-tracker-read"],
    ["/v1/integrations/jira/projects", "issue-tracker-read"],
    ["/v1/sessions/restorable", "restorable"],
    ["/v1/sessions/archived", "archived"],
    ["/v1/machine/usage", "machine-read"],
    ["/v1/api-performance", "api-performance"],
    ["/v1/refusal-stats", "refusal-stats"],
    ["/v1/update", "update"],
    ["/v1/update/fresh", "update-fresh"],
    ["/v1/places", "places"],
    ["/v1/places/p1/sessions/claude", "past"],
    ["/v1/artifacts/images/a1", "image"],
    ["/v1/sessions/s1/info", "info"],
    ["/v1/sessions/s1/git", "git"],
    ["/v1/sessions/s1/git/diff", "git-diff"],
    ["/v1/sessions/s1/screen", "screen"],
    ["/v1/sessions/s1/native-terminal", "native-terminal-screen"],
    ["/v1/sessions/s1/outputs", "outputs"],
    ["/v1/sessions/s1/outputs/" + "a".repeat(64), "output-file"],
    ["/v1/sessions/s1/documents", "documents"],
    ["/v1/sessions/s1/documents/project/demo.md", "document"],
    ["/v1/sessions/s1/documents/project/clip.mp4", "video"],
    ["/v1/sessions/s1/cloud-receipts/press-1", "session-receipt"],
    // The Session page's skills picker on another machine (e13a02e6).
    ["/v1/sessions/s1/skills", "skills"],
    // Settings › Voice copilot (pages/settings/window/CopilotSettingsCard.tsx).
    ["/v1/settings/copilot", "copilot-settings"],
    ["/v1/voice/copilot-work", "copilot-work"],
  ]
  for (const [path, op] of reads) {
    const route = writeRoute("GET", path)
    assert.equal(route?.op, op, path)
    assert.ok(CARRIED_READS.has(route!.op), `${op} waits for the connection`)
  }
  assert.deepEqual([...CARRIED_READS].sort(), [...new Set(reads.map(([, op]) => op))].sort(), "the list is exactly the GET routes")
  for (const [method, path] of [["POST", "/v1/places/p1/start"]]) {
    assert.ok(!CARRIED_READS.has(writeRoute(method, path)!.op), `${method} ${path} is not a carried read`)
  }
})

test("a phone edits a custom notification rule on the chosen machine", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const rule = { id: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", enabled: true, after_minutes: 3, label_contains: "urgent" }
  assert.equal(writeRoute("GET", "/v1/notification-rules")?.word, "notification-rules")
  assert.equal((await reader.fetch("/v1/notification-rules")).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "notification-rules", {}, "read"])
  assert.equal((await reader.fetch("/v1/notification-rules", post({ action: "create", rule }))).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "notification-rules-update", { changes: { action: "create", rule } }, "action"])
  assert.equal((await reader.fetch("/v1/notification-rules?all=1")).status, 501)
})

test("refusal stats read carries its filter parameters across Cloud relay", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const res = await reader.fetch("/v1/refusal-stats?hours=168&source=bot_tool&kind=permission_denied&recent_limit=50")
  assert.equal(res.status, 200)
  assert.deepEqual(client.calls.pop(), [
    "_machineRequest",
    "mac-a",
    "refusal-stats",
    { hours: "168", source: "bot_tool", kind: "permission_denied", recent_limit: 50 },
    "read",
  ])
})


test("usage overview carries a validated period and opaque project to the selected machine", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  assert.equal(writeRoute("GET", "/v1/usage/overview")?.word, "usage.overview")
  assert.equal(writeRoute("POST", "/v1/usage/overview"), null)
  assert.equal(writeRoute("GET", "/v1/usage/overview/more"), null)
  const response = await reader.fetch("/v1/usage/overview?days=28&project=opaque%2Fproject%26one")
  assert.equal(response.status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "usage.overview", { days: "28", project: "opaque/project&one" }, "read"])
  const count = client.calls.length
  for (const query of ["days=8", "days=07", "days=7&days=28", "project=a&project=b", "project=%00", "since=1", "machine=other"]) {
    assert.equal((await reader.fetch("/v1/usage/overview?" + query)).status, 400, query)
  }
  assert.equal(client.calls.length, count, "invalid queries never reach the machine")
})


test("usage overview browser bodies match the fixtures accepted by the daemon decoder", async () => {
  const fixtures = JSON.parse(readFileSync(new URL("../../../../internal/app/cloudops/testdata/usage-overview-browser.json", import.meta.url), "utf8")) as { query: string; body: Record<string, string> }[]
  const client = new FakeClient()
  const { reader } = seam(client)
  for (const fixture of fixtures) {
    const response = await reader.fetch("/v1/usage/overview?" + fixture.query)
    assert.equal(response.status, 200)
    const call = client.calls.pop()
    assert.equal(call?.[2], "usage.overview")
    assert.deepEqual(JSON.parse(JSON.stringify(call?.[3])), fixture.body, "browser wire must be accepted by the real daemon fixture")
  }
})


test("a static HTML document crosses the Cloud reader transport with its exact MIME and bytes", async () => {
  const client = new FakeClient()
  const text = "<p>report</p>"
  client.documentReply = {scope: "project", path: "report.html", media_type: "text/html; charset=utf-8", byte_count: text.length, data: btoa(text)}
  const {reader} = seam(client)
  const response = await reader.fetch("/v1/sessions/s1/documents/project/report.html?machine=mac-a")
  assert.equal(response.status, 200)
  assert.equal(response.headers.get("content-type"), "text/html; charset=utf-8")
  assert.equal(await response.text(), text)
  for (const change of [{media_type: "application/xhtml+xml"}, {media_type: "text/html"}, {byte_count: 1}, {data: "%%%"}]) {
    client.documentReply = {...client.documentReply, ...change}
    const rejected = await reader.fetch("/v1/sessions/s1/documents/project/report.html?machine=mac-a")
    assert.equal(rejected.status, 502)
    assert.equal((await json<{error: string}>(rejected)).error, "malformed_answer")
    client.documentReply = {scope: "project", path: "report.html", media_type: "text/html; charset=utf-8", byte_count: text.length, data: btoa(text)}
  }
})

test("older history pages preserve their opaque cursor across the Cloud seam", async () => {
 const client = new FakeClient()
 const { reader } = seam(client)
 const cursor = "older/+?= page"
 const res = await reader.fetch("/v1/places/p1/sessions/codex?cursor=" + encodeURIComponent(cursor))
 assert.equal(res.status,200)
 assert.deepEqual(client.calls, [["pastSessions", "p1", "codex", cursor]])
})

// A machine's `viewer_read_only` that arrives without a status of its own is
// still 403, so the page treats it as a refusal of this device and not as a
// machine that broke (502).
test("a readonly viewer's refusal without a status of its own answers 403 viewer_read_only", async () => {
  for (const code of ["viewer_read_only", "cloud_read_only"]) {
    const client = new FakeClient()
    client.rows = [row("s1")]
    client.fail._read = refusal(code)
    const { reader } = seam(client)
    const res = await reader.fetch("/v1/sessions/s1/send", post({ text: "hello" }, { "Idempotency-Key": "send-ro-" + code }))
    assert.equal(res.status, 403, code)
    const body = await json(res)
    assert.equal(body.error, code)
    assert.equal(body.outcome, "not_done", code)
  }
})


test("the website workflow tab carries its preferences only to the selected machine", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  assert.equal((await reader.fetch("/v1/settings/workflow")).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "workflow-settings", {}, "read"])
  for (const on of [true, false]) {
    assert.equal((await reader.fetch("/v1/settings/workflow", post({ iterm_integration: on }))).status, 200)
    assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "workflow-settings-update", { changes: { iterm_integration: on } }, "action"])
  }
  for (const on of [true, false]) {
    assert.equal((await reader.fetch("/v1/settings/workflow", post({ bot_decision_items: on }))).status, 200)
    assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "workflow-settings-update", { changes: { bot_decision_items: on } }, "action"])
  }
  assert.equal((await reader.fetch("/v1/settings/workflow", post({ terminal: "tmux" }))).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "workflow-settings-update", { changes: { terminal: "tmux" } }, "action"])
  assert.equal((await reader.fetch("/v1/settings/workflow", post({ codex_permission_mode: "auto_review" }))).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "workflow-settings-update", { changes: { codex_permission_mode: "auto_review" } }, "action"])
})


test("provider quota metadata crosses Cloud as a machine read without credentials", async () => {
  assert.deepEqual(writeRoute("GET", "/v1/provider-quotas"), { op: "provider-quotas", word: "provider-quotas" })
  assert.equal(writeRoute("POST", "/v1/provider-quotas"), null)
  const client = new FakeClient()
  const { reader } = seam(client)
  assert.equal((await reader.fetch("/v1/provider-quotas")).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "provider-quotas", {}, "read"])
  assert.equal((await reader.fetch("/v1/provider-quotas/refresh")).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "provider-quotas-refresh", {}, "read"])
  assert.equal((await reader.fetch("/v1/provider-quotas?account=other")).status, 501)
  assert.equal((await reader.fetch("/v1/provider-quotas/refresh?account=other")).status, 501)
})


test("MP4 reads cross Cloud as bounded JSON on the named Session and propagate cancellation", async () => {
  const client = new FakeClient()
  client.videoReply = { scope: "project", path: "clip.mp4", media_type: "video/mp4", total_bytes: 3,
    offset: 0, revision: "rev-1", byte_count: 3, data: "YWJj" }
  const { reader } = seam(client)
  const signal = new AbortController().signal
  const address = "/v1/sessions/s1/documents/project/clip.mp4?machine=mac-a&offset=0&revision="
  const response = await reader.fetch(address, { signal })
  assert.equal(response.status, 200)
  assert.deepEqual(await response.json(), client.videoReply)
  const call = client.calls.find((c) => c[0] === "_read" && c[2] === "video")!
  assert.deepEqual(call[1], { machine: "mac-a", session: "s1" })
  assert.equal((call[3] as { offset: number }).offset, 0)
  assert.equal((call[6] as { signal: AbortSignal }).signal, signal)
  const before = client.calls.length
  assert.equal((await reader.fetch(address.replace("mac-a", "other"))).status, 400)
  assert.equal((await reader.fetch(address + "&offset=0")).status, 400)
  assert.equal(client.calls.length, before)
  client.videoReply = { ...client.videoReply, path: "secret.mp4" }
  assert.equal((await reader.fetch(address)).status, 502)
})

function linkedContentSeam() {
  const machine = "mac-a", opened = "terminal:%17", linked = "terminal:%0"
  let generation = "b".repeat(32), resolves = 0
  const client = new FakeClient()
  client.videoReply = { scope: "project", path: "clip.mp4", media_type: "video/mp4", total_bytes: 3,
    offset: 0, revision: "rev-1", byte_count: 3, data: "YWJj" }
  class PinnedClient extends FakeClient {
    async readForGeneration(target: { machineID: string; sessionID: string; executionGeneration: string },
      word: string, fields: Record<string, unknown>, signal?: AbortSignal) {
      this.calls.push(["readForGeneration", target, word, fields, signal])
      if (this.fail.readForGeneration) throw this.fail.readForGeneration
      if (target.executionGeneration !== generation) throw refusal("execution_generation_changed", { status: 409 })
      return word === "video" ? client.videoReply : { scope: "project", path: "demo.md",
        media_type: "text/markdown; charset=utf-8", byte_count: 7, data: "IyBEZW1vCg==" }
    }
  }
  const pinned = new PinnedClient()
  const reader = new RelayReader(machine, {
    fleetTarget: () => ({ machineID: machine, sessionID: opened, executionGeneration: EXECUTION }),
    resolveSession: async (namedMachine, session) => {
      resolves++
      return namedMachine === machine && session === linked
        ? { machineID: machine, sessionID: linked, executionGeneration: generation } : null
    },
  })
  const writer = new RelayWriter(reader.writeHost, { requestID: () => "linked-read" })
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(pinned)
  return { reader, client: pinned, opened, linked, machine, resolves: () => resolves,
    replace: () => { generation = "c".repeat(32) },
    video: `/v1/sessions/${encodeURIComponent(linked)}/documents/project/clip.mp4?machine=${machine}&offset=0&revision=` }
}

test("a conversation reads another Session's linked video and document without selecting it", async () => {
  const f = linkedContentSeam(), controller = new AbortController()
  for (const address of [f.video, f.video + "rev-1"]) {
    assert.equal((await f.reader.fetch(address, { signal: controller.signal })).status, 200)
  }
  assert.equal(f.resolves(), 1, "all chunks share the linked execution pin")
  const calls = f.client.calls.filter(([name]) => name === "readForGeneration")
  assert.equal(calls.length, 2)
  for (const call of calls) {
    assert.deepEqual(call[1], { machineID: f.machine, sessionID: f.linked, executionGeneration: "b".repeat(32) })
    assert.equal(call[4], controller.signal)
  }
  const doc = `/v1/sessions/${encodeURIComponent(f.linked)}/documents/project/demo.md?machine=${f.machine}`
  assert.equal(await (await f.reader.fetch(doc)).text(), "# Demo\n")
  assert.equal((await f.reader.fetch(f.video.replace("mac-a", "mac-b"))).status, 400)
  assert.equal((await f.reader.fetch(f.video.replace(encodeURIComponent(f.linked), "terminal%3A%25999"))).status, 409)
})

test("linked video pins survive source replacement and propagate revocation and cancellation", async () => {
  const f = linkedContentSeam(), controller = new AbortController()
  assert.equal((await f.reader.fetch(f.video, { signal: controller.signal })).status, 200)
  f.replace()
  const changed = await f.reader.fetch(f.video + "rev-1", { signal: controller.signal })
  assert.equal(changed.status, 409)
  assert.equal((await json(changed)).error, "execution_generation_changed")
  assert.equal(f.resolves(), 1, "a transfer must not rebind to a replacement execution")
  const retry = new AbortController()
  assert.equal((await f.reader.fetch(f.video, { signal: retry.signal })).status, 200, "explicit retry gets a new pin")
  f.client.fail.readForGeneration = refusal("permission_revoked", { status: 403 })
  const revoked = await f.reader.fetch(f.video, { signal: retry.signal })
  assert.equal(revoked.status, 403)
  assert.equal((await json(revoked)).error, "permission_revoked")
  const before = f.client.calls.length
  retry.abort()
  assert.equal((await f.reader.fetch(f.video, { signal: retry.signal })).status >= 400, true)
  assert.equal(f.client.calls.length, before, "cancelled transfers send no additional content reads")
})

test("linked content refuses mismatched source proof and cancellation during resolution", async () => {
  for (const invalid of [null,
    { machineID: "other-machine", sessionID: "terminal:%0", executionGeneration: EXECUTION },
    { machineID: "mac-a", sessionID: "%0", executionGeneration: EXECUTION },
    { machineID: "mac-a", sessionID: "terminal:%0", executionGeneration: "" }]) {
    const f = linkedContentSeam()
    const writer = new RelayWriter({ ...f.reader.writeHost, resolveSession: async () => invalid })
    const url = new URL(f.video, "https://app.example")
    const response = await writer.answer(writeRoute("GET", url.pathname)!, "GET", url)
    assert.equal(response.status, 409)
    assert.equal(f.client.calls.length, 0, "unverified destinations never reach the wire")
  }
  const f = linkedContentSeam(), controller = new AbortController()
  const writer = new RelayWriter({ ...f.reader.writeHost, resolveSession: async () => {
    controller.abort()
    return { machineID: f.machine, sessionID: f.linked, executionGeneration: EXECUTION }
  } })
  const url = new URL(f.video, "https://app.example")
  const response = await writer.answer(writeRoute("GET", url.pathname)!, "GET", url, { signal: controller.signal })
  assert.equal(response.status >= 400, true)
  assert.equal(f.client.calls.length, 0)
})


test("RC permission inspection keeps its intent separate from routine info on both Cloud paths", async () => {
 for(const pinned of [false,true]){
  const client=Object.assign(new FakeClient(),{
   async readForGeneration(this: FakeClient,target:unknown,word:string,fields:Record<string,unknown>){
    this.calls.push(["readForGeneration",target,word,fields]);return {info:{remotePermissionKnown:true}}
   },
  })
  client.rows=[row("s1")]
  client.descriptors.set("mac-a",{machine:{commands:[...GO_DAEMON.machine.commands,"info"]}})
  const {reader}=seam(client,undefined,pinned)
  const response=await reader.fetch("/v1/sessions/s1/info?parts=remote-permission")
  assert.equal(response.status,200)
  const call=client.calls.find(([name])=>name===(pinned?"readForGeneration":"_read"))
  assert.ok(call,"permission inspection must not become ordinary full info")
  assert.deepEqual(call[3],{parts:"remote-permission"})
  if(pinned) assert.deepEqual(call[1],{machineID:"mac-a",sessionID:"s1",executionGeneration:EXECUTION})
  else assert.equal(call[4],"info.remote-permission")
 }
})

test("output list and file chunks use the opened Session's exact content-read destination", async () => {
  const client=new FakeClient()
  Object.assign(client,{async readForGeneration(target:unknown,word:string,fields:Record<string,unknown>,signal?:AbortSignal){client.calls.push(["readForGeneration",target,word,fields,signal]);return {}}})
  const {reader}=seam(client,{t:1000},true),abort=new AbortController()
  const base="/v1/sessions/s1/outputs"
  assert.equal((await reader.fetch(base,{signal:abort.signal})).status,200)
  assert.equal((await reader.fetch(base+"/"+"a".repeat(64)+"?offset=0&revision=&size=thumb",{signal:abort.signal})).status,200)
  const reads=client.calls.filter(call=>call[0]==="readForGeneration")
  assert.equal(reads.length,2)
  assert.deepEqual(reads.map(call=>call[2]),["outputs","output-file"])
  for(const call of reads) assert.deepEqual(call[1],{machineID:"mac-a",sessionID:"s1",executionGeneration:EXECUTION})
  assert.equal((reads[1][3] as Record<string,unknown>).size,"thumb")
  assert.notEqual((await reader.fetch(base,{method:"POST",body:JSON.stringify({path:"/private/example"})})).status,200)
  assert.equal(client.calls.filter(call=>call[0]==="readForGeneration").length,2)
})

test("single-machine outputs pin the resolved execution across file chunks and fail on replacement", async () => {
  let generation = EXECUTION, resolves = 0
  const client = new FakeClient()
  Object.assign(client, { async readForGeneration(target: { machineID: string; sessionID: string; executionGeneration: string }, word: string, fields: Record<string, unknown>, signal?: AbortSignal) {
    client.calls.push(["readForGeneration", target, word, fields, signal])
    if (target.executionGeneration !== generation) throw refusal("execution_generation_changed", { status: 409 })
    return {}
  } })
  const reader = new RelayReader("mac-a", { resolveSession: async (machineID, sessionID) => {
    resolves++
    return { machineID, sessionID, executionGeneration: generation }
  } })
  const writer = new RelayWriter(reader.writeHost)
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const controller = new AbortController(), base = "/v1/sessions/s1/outputs"
  assert.equal((await reader.fetch(base, { signal: controller.signal })).status, 200)
  const file = base + "/" + "a".repeat(64) + "?offset=0&revision=&size="
  assert.equal((await reader.fetch(file, { signal: controller.signal })).status, 200)
  assert.equal(resolves, 1)
  generation = "c".repeat(32)
  assert.equal((await reader.fetch(file, { signal: controller.signal })).status, 409)
  assert.equal(resolves, 1, "a transfer cannot silently rebind to the replacement")
  assert.equal((await reader.fetch(file, { signal: new AbortController().signal })).status, 200)
  const before = client.calls.length
  controller.abort()
  assert.equal((await reader.fetch(file, { signal: controller.signal })).status >= 400, true)
  assert.equal(client.calls.length, before)
  for (const call of client.calls) assert.equal((call[1] as { machineID: string }).machineID, "mac-a")
})

test("single-machine outputs refuse missing, mismatched and invalid execution proof before content reads", async () => {
  for (const target of [null,
    { machineID: "mac-b", sessionID: "s1", executionGeneration: EXECUTION },
    { machineID: "mac-a", sessionID: "s2", executionGeneration: EXECUTION },
    { machineID: "mac-a", sessionID: "s1", executionGeneration: "" }]) {
    const client = new FakeClient(), reader = new RelayReader("mac-a", { resolveSession: async () => target })
    Object.assign(client, { async readForGeneration() { client.calls.push(["unexpected"]); return {} } })
    const writer = new RelayWriter(reader.writeHost)
    reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
    reader.attach(client)
    assert.equal((await reader.fetch("/v1/sessions/s1/outputs")).status, 409)
    assert.equal(client.calls.length, 0)
  }
})


test("issue tracker connections and Retry reach the selected machine with their fields", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  assert.equal((await reader.fetch("/v1/integrations/github")).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "github-connection", {}, "read"])
  assert.equal((await reader.fetch("/v1/integrations/github/device", post({}))).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "github-connect", {}, "action"])
  const connection = { site: "https://acme.atlassian.net", email: "pat", token: "t" }
  assert.equal((await reader.fetch("/v1/integrations/jira", post(connection))).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "jira-connect", { connection }, "action"])
  assert.equal((await reader.fetch("/v1/issue-sync/w1/retry", post({}))).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "issue-sync.retry", { id: "w1" }, "action"])
  assert.equal((await reader.fetch("/v1/integrations/jira?site=x", post(connection))).status, 501)
})

test("integration opt-ins read and write only the selected machine", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  assert.equal((await reader.fetch("/v1/settings/integrations")).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "integration-settings", {}, "read"])
  for (const key of ["workflow_skills_enabled", "codegraph_enabled", "space_saving_images"]) {
    for (const on of [true, false]) {
      assert.equal((await reader.fetch("/v1/settings/integrations", post({ [key]: on }))).status, 200)
      assert.deepEqual(client.calls.pop(), ["_machineRequest", "mac-a", "integration-settings-update", { changes: { [key]: on } }, "action"])
    }
  }
  assert.equal((await reader.fetch("/v1/settings/integrations?project=other")).status, 501)
  assert.equal((await reader.fetch("/v1/settings/integrations?project=other", post({ codegraph_enabled: true }))).status, 501)
})

 test("CodeGraph builds carry explicit machine writes and pinned Session commands",async()=>{
  const client=new FakeClient();client.rows=[row("s1")]
  client.descriptors.set("mac-a",{machine:{commands:[...GO_DAEMON.machine.commands,"project-codegraph-build","session-codegraph-build"]}})
  const {reader}=seam(client)
  const headers={"Idempotency-Key":"build-1"}
  assert.equal((await reader.fetch("/v1/projects/cloud-p1/codegraph",post({},headers))).status,200)
  assert.deepEqual(client.calls.pop(),["_machineRequestAs","build-1","mac-a","project-codegraph-build",{project:"p1"},"action"])
  assert.equal((await reader.fetch("/v1/sessions/s1/codegraph",post({},headers))).status,200)
  assert.deepEqual(client.calls.pop(),["_read",{machine:"mac-a",session:"s1"},"session-codegraph-build",{request:"build-1",execution_generation:EXECUTION},"action:build-1",undefined,undefined])
  for(const path of ["/v1/projects/cloud-p1/codegraph","/v1/sessions/s1/codegraph"]){
   client.calls=[]
   for(const body of [{path:"/outside"},{backend:"openai"},{command:"run"}])assert.equal((await reader.fetch(path,post(body,headers))).status,400)
   assert.equal((await reader.fetch(path+"?path=/outside",post({},headers))).status,400)
   assert.equal((await reader.fetch(path,post({}))).status,400)
   assert.equal(client.calls.length,0)
  }
  client.allowWrites=false
  assert.equal((await reader.fetch("/v1/projects/cloud-p1/codegraph",post({},headers))).status,403)
 })

test("native Terminal input pins the execution and carries one press id",async()=>{
 const client=new FakeClient()
 client.descriptors.set("mac-a",{machine:{commands:[...GO_DAEMON.machine.commands,"native-terminal-screen","native-terminal-input"]}})
 client.rows=[row("s1")]
 const {reader}=seam(client)
 const res=await reader.fetch('/v1/sessions/s1/native-terminal',post({expect:FINGERPRINT,key:"down"},{"Idempotency-Key":"native-key-1"}))
 assert.equal(res.status,200)
 const call=client.calls.find(call=>call[0]==="_read"&&call[2]==="native-terminal-input")
 assert.deepEqual(call?.slice(1,5),[{machine:"mac-a",session:"s1"},"native-terminal-input",{request:"native-key-1",execution_generation:EXECUTION,expect:FINGERPRINT,key:"down"},"action:native-key-1"])
 const before=client.calls.length
 const unkeyed=await reader.fetch('/v1/sessions/s1/native-terminal',post({expect:FINGERPRINT,key:"enter"}))
 assert.equal(unkeyed.status,400)
 assert.equal(client.calls.length,before)
})

test("native Terminal cannot type after an opened exact execution is replaced",async()=>{
 const client=new FakeClient()
 const reader=new RelayReader("mac-a",{fleetTarget:()=>({machineID:"mac-a",sessionID:"s1",executionGeneration:EXECUTION}),admitFleetMutation:async()=>{throw refusal("execution_generation_changed",{status:409})}})
 const writer=new RelayWriter(reader.writeHost)
 reader.carryWrites({route:writeRoute,answer:(route,method,url,init)=>writer.answer(route,method,url,init)})
 reader.attach(client)
 const res=await reader.fetch('/v1/sessions/s1/native-terminal',post({expect:FINGERPRINT,key:"enter"},{"Idempotency-Key":"old-native-key"}))
 assert.equal(res.status,409)
 assert.deepEqual(client.calls,[])
})


test("native Terminal reads keep the opened execution and receipts keep the original press",async()=>{
 const client=new FakeClient()
 client.descriptors.set("mac-a",{machine:{commands:[...GO_DAEMON.machine.commands,"native-terminal-screen","native-terminal-input"]}})
 Object.assign(client,{async readForGeneration(target:unknown,word:string,fields:Record<string,unknown>){client.calls.push(["readForGeneration",target,word,fields]);return {text:"model menu",expect:FINGERPRINT}}})
 const reader=new RelayReader("mac-a",{fleetTarget:()=>({machineID:"mac-a",sessionID:"s1",executionGeneration:EXECUTION})})
 const writer=new RelayWriter(reader.writeHost,{requestID:()=>"lookup-1"})
 reader.carryWrites({route:writeRoute,answer:(route,method,url,init)=>writer.answer(route,method,url,init)})
 reader.attach(client)
 const screen=await reader.fetch('/v1/sessions/s1/native-terminal')
 assert.equal(screen.status,200)
 assert.deepEqual(await screen.json(),{text:"model menu",expect:FINGERPRINT})
 assert.deepEqual(client.calls.shift(),["readForGeneration",{machineID:"mac-a",sessionID:"s1",executionGeneration:EXECUTION},"native-terminal-screen",{}])
 const receipt=await reader.fetch(`/v1/sessions/s1/cloud-receipts/native-key-1?action=native-terminal-input&execution_generation=${EXECUTION}`)
 assert.equal(receipt.status,200)
 assert.deepEqual(client.calls.pop()?.slice(1,5),[{machine:"mac-a",session:"s1"},"session-receipt",{request:"lookup-1",target_request:"native-key-1",execution_generation:EXECUTION,action:"native-terminal-input"},"read:lookup-1"])
})


test("tool library carries preparation to the chosen machine without sending the task", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  for (const [path, word, changes] of [
    ["/v1/tool-library", "tools.save", {expected_version:0,remove:"example--skills"}],
    ["/v1/tool-library/prepare", "tools.prepare", {session:"%tools",conversation:"conversation-a",generation:"execution-a",project_id:"example--skills",mode:"task",task:"Review"}],
  ] as const) {
    const request = word + "-1"
    assert.equal((await reader.fetch(path, post(changes, {"Idempotency-Key":request}))).status,200)
    assert.deepEqual(client.calls.pop(), ["_machineRequestAs",request,"mac-a",word,{changes},"action"])
    const count = client.calls.length
    assert.equal((await reader.fetch(path,post(changes))).status,400)
    assert.equal(client.calls.length,count)
  }
})


test("CodeGraph preferences and send suffixes cross Cloud with the pinned target and original request",async()=>{
 const client=new FakeClient(),{reader}=seam(client,{t:1000},true)
 const body={conversation:"native-one",revision:0,enabled:true,again:false,language:"en"}
 let res=await reader.fetch("/v1/sessions/s1/codegraph-guidance",post(body,{"Idempotency-Key":"pref-one"}))
 assert.equal(res.status,200)
 assert.deepEqual(client.calls[0]?.slice(0,5),["_read",{machine:"mac-a",session:"s1"},"codegraph-guidance",{...body,request:"pref-one",execution_generation:EXECUTION},"action:pref-one"])
 client.fail._read=failureFromMac({code:"send_unsubmitted",message:"typed but not submitted",layer:"mac_route",seq:12,codegraph_suffix:"Synthetic public guidance",private_extra:"must not cross"},502,REF)
 res=await reader.fetch("/v1/sessions/s1/send",post({text:"original",conversation:"native-one"},{"Idempotency-Key":"send-one"}))
 assert.equal(res.status,502)
 const failure=await json(res)
 assert.equal(failure.codegraph_suffix,"Synthetic public guidance")
 assert.equal(failure.private_extra,undefined)
 assert.deepEqual(client.calls.at(-1)?.[3],{request:"send-one",execution_generation:EXECUTION,text:"original",images:[],conversation:"native-one"})
})


test("an older Cloud daemon still accepts ordinary messages from the new composer",async()=>{
 const client=new FakeClient()
 client.descriptors.set("mac-a",{machine:{commands:GO_DAEMON.machine.commands.filter(word=>word!=="codegraph-guidance")}})
 const {reader}=seam(client,{t:1000},true)
 const res=await reader.fetch("/v1/sessions/s1/send",post({text:"original",conversation:"native-one"},{"Idempotency-Key":"older-send"}))
 assert.equal(res.status,200)
 assert.deepEqual(client.calls.at(-1)?.[3],{request:"older-send",execution_generation:EXECUTION,text:"original",images:[]})
})


test("end and archive notify the shared list only after the exact execution was successfully closed", async () => {
  for (const action of ["close", "archive"]) {
    const client = new FakeClient()
    client.rows = [row("s1")]
    const receipts: unknown[] = []
    const { reader } = seam(client, {t: 100_000}, true, 5_000, destination => receipts.push(destination))
    client.fail._read = refusal("close_blocked", { status: 409, layer: "mac_route" })
    const request = () => reader.fetch("/v1/sessions/s1/" + action, post({}, { "Idempotency-Key": "receipt-" + action }))
    assert.equal((await request()).status, 409)
    assert.deepEqual(receipts, [], "a refusal or unknown outcome is never a confirmed removal")
    delete client.fail._read
    assert.equal((await request()).status, 200)
    assert.deepEqual(receipts, [{machineID: "mac-a", sessionID: "s1", executionGeneration: EXECUTION}])
  }
})

test("close keeps the selected execution when the detail immediately selects another Session", async () => {
  const client = new FakeClient()
  const original = { machineID: "mac-a", sessionID: "s1", executionGeneration: EXECUTION }
  let selected = original
  const admitted: unknown[] = []
  const reader = new RelayReader("mac-a", {
    fleetTarget: () => selected,
    admitFleetMutation: async (target) => { admitted.push(target) },
  })
  const writer = new RelayWriter(reader.writeHost)
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const answer = reader.fetch("/v1/sessions/s1/close",
    post({ expected_closeability_version: "cl1_original" }, { "Idempotency-Key": "close-pinned" }))
  selected = { ...original, sessionID: "s2" }
  assert.equal((await answer).status, 200)
  assert.deepEqual(admitted, [original])
  assert.deepEqual(client.calls[0]?.slice(1, 4), [{ machine: "mac-a", session: "s1" }, "end", {
    request: "close-pinned", execution_generation: EXECUTION, accept_loss: false,
    expected_closeability_version: "cl1_original",
  }])
})


test("a new Grok Session reads full and summary facts before rich-row replay",async()=>{
 const client=new FakeClient(),target={machineID:"mac-a",sessionID:"owned:acp:grok",executionGeneration:EXECUTION}
 Object.assign(client,{
  async infoForGeneration(t:unknown){client.calls.push(["infoForGeneration",t]);return {info:{session:{id:target.sessionID,model:"grok-4.7"}}}},
  async infoSummaryForGeneration(t:unknown){client.calls.push(["infoSummaryForGeneration",t]);return {info:{session:{id:target.sessionID,model:"grok-4.7"}}}},
 })
 const reader=new RelayReader("mac-a",{resolveSession:async()=>target})
 const writer=new RelayWriter(reader.writeHost)
 reader.carryWrites({route:writeRoute,answer:(route,method,url,init)=>writer.answer(route,method,url,init)});reader.attach(client)
 for(const suffix of ["","?parts=summary"]){
  const reply=await reader.fetch("/v1/sessions/"+encodeURIComponent(target.sessionID)+"/info"+suffix)
  assert.equal(reply.status,200);assert.equal((await reply.json()).info.session.model,"grok-4.7")
 }
 assert.deepEqual(client.calls.map(c=>c[0]),["infoForGeneration","infoSummaryForGeneration"])
})

test("Session panels reject unresolved or mismatched executions without a legacy fallback", async () => {
  const sessionID = "owned:acp:grok"
  for (const destination of [null,
    { machineID: "other", sessionID, executionGeneration: EXECUTION },
    { machineID: "mac-a", sessionID: "other", executionGeneration: EXECUTION },
    { machineID: "mac-a", sessionID, executionGeneration: "invalid" }]) {
    const client = new FakeClient()
    const reader = new RelayReader("mac-a", { resolveSession: async () => destination })
    const writer = new RelayWriter(reader.writeHost)
    reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
    reader.attach(client)
    for (const panel of ["info", "info?parts=summary", "skills", "git", "git/diff?path=hello.txt"]) {
      const response = await reader.fetch(`/v1/sessions/${encodeURIComponent(sessionID)}/${panel}`)
      assert.equal(response.status, 409, panel)
    }
    assert.deepEqual(client.calls, [])
  }
})

test("closing Info during source resolution sends no read", async () => {
  const client = new FakeClient(), controller = new AbortController()
  const reader = new RelayReader("mac-a", { resolveSession: async () => {
    controller.abort()
    return { machineID: "mac-a", sessionID: "owned:acp:grok", executionGeneration: EXECUTION }
  } })
  const writer = new RelayWriter(reader.writeHost)
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const response = await reader.fetch("/v1/sessions/owned%3Aacp%3Agrok/info?parts=summary", { signal: controller.signal })
  assert.equal(response.status >= 400, true)
  assert.deepEqual(client.calls, [])
})

// The voice copilot is opened from one Session's composer and asked about
// another. Its reads name the Session they mean with this header; without it a
// read of an unopened Session is still refused, as before.
function unopenedReadSeam() {
  const machine = "mac-a", opened = "%17", other = "%2"
  const generation = "d".repeat(32)
  class PinnedClient extends FakeClient {
    async readForGeneration(target: { machineID: string; sessionID: string; executionGeneration: string },
      word: string, fields: Record<string, unknown>) {
      this.calls.push(["readForGeneration", target, word, fields])
      if (word === "screen") return { screen: { id: target.sessionID, pending: false, readable: true, text: "hello\n" } }
      if (word === "transcript") return { id: target.sessionID, entries: [{ role: "user", text: "goal" }], signature: "s", evidence: "transcript" }
      throw new Error("unexpected word " + word)
    }
  }
  const client = new PinnedClient()
  const reader = new RelayReader(machine, {
    fleetTarget: () => ({ machineID: machine, sessionID: opened, executionGeneration: EXECUTION }),
    resolveSession: async (namedMachine, session) =>
      namedMachine === machine && session === other ? { machineID: machine, sessionID: other, executionGeneration: generation } : null,
  })
  const writer = new RelayWriter(reader.writeHost, { requestID: () => "unopened-read" })
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  return { reader, client, machine, other, generation }
}

test("the copilot reads another Session's screen while one Session is open", async () => {
  const f = unopenedReadSeam()
  const path = `/v1/sessions/${encodeURIComponent(f.other)}/screen`
  assert.equal((await f.reader.fetch(path)).status, 409, "an unmarked read stays pinned to the opened Session")
  const res = await f.reader.fetch(path, { headers: { "X-Clawdline-Unopened-Read": "1" } })
  assert.equal(res.status, 200)
  assert.equal(((await json(res)) as { screen: { text: string } }).screen.text, "hello\n")
  const call = f.client.calls.find(([name, , word]) => name === "readForGeneration" && word === "screen")
  assert.deepEqual(call?.[1], { machineID: f.machine, sessionID: f.other, executionGeneration: f.generation })
})

test("a Cloud composer request carries the completed turn and the opened execution", async () => {
  const f = unopenedReadSeam()
  const turn = "a".repeat(64)
  const path = "/v1/sessions/%2517/screen?suggestion=" + turn
  assert.equal((await f.reader.fetch(path)).status, 200)
  assert.deepEqual(f.client.calls.find(([name, , word]) => name === "readForGeneration" && word === "screen"),
    ["readForGeneration", { machineID: f.machine, sessionID: "%17", executionGeneration: EXECUTION }, "screen", { suggestion: turn }])
  assert.equal((await f.reader.fetch(path, { headers: { "X-Clawdline-Unopened-Read": "1" } })).status, 400)
  assert.equal((await f.reader.fetch("/v1/sessions/%252/screen?suggestion=" + turn)).status, 409)
})

test("the copilot reads another Session's transcript while one Session is open", async () => {
  const f = unopenedReadSeam()
  const res = await f.reader.fetch(`/v1/transcript?session=${encodeURIComponent(f.other)}`, { headers: { "X-Clawdline-Unopened-Read": "1" } })
  assert.equal(res.status, 200)
  const page = await json(res)
  assert.equal(page.id, f.other)
  assert.deepEqual(page.entries, [{ role: "user", text: "goal" }])
  const call = f.client.calls.find(([name, , word]) => name === "readForGeneration" && word === "transcript")
  assert.deepEqual(call?.[1], { machineID: f.machine, sessionID: f.other, executionGeneration: f.generation })
})

test("an unopened read of a Session the machine cannot verify is refused", async () => {
  const f = unopenedReadSeam()
  const res = await f.reader.fetch(`/v1/sessions/${encodeURIComponent("%99")}/screen`, { headers: { "X-Clawdline-Unopened-Read": "1" } })
  assert.equal(res.status, 409)
  assert.equal(f.client.calls.some(([name]) => name === "readForGeneration"), false)
})

test("the copilot pages back through another Session's transcript while one Session is open", async () => {
  const f = unopenedReadSeam()
  const res = await f.reader.fetch(`/v1/transcript?session=${encodeURIComponent(f.other)}&before=4522709`, { headers: { "X-Clawdline-Unopened-Read": "1" } })
  assert.equal(res.status, 200)
  const call = f.client.calls.find(([name, , word]) => name === "readForGeneration" && word === "transcript")
  assert.deepEqual(call?.[1], { machineID: f.machine, sessionID: f.other, executionGeneration: f.generation })
  assert.equal((call?.[3] as { before?: number }).before, 4522709)
  assert.equal((await f.reader.fetch(`/v1/transcript?session=${encodeURIComponent(f.other)}&before=nope`, { headers: { "X-Clawdline-Unopened-Read": "1" } })).status, 400)
})

test("the copilot answers another Session's question while one Session is open, at that Session's current execution", async () => {
  const other = "e".repeat(32)
  const client = new FakeClient()
  client.rows = [row("s1"), row("s2")]
  client.descriptors.set("mac-a", GO_DAEMON)
  const admitted: unknown[] = []
  const reader = new RelayReader("mac-a", {
    fleetTarget: () => ({ machineID: "mac-a", sessionID: "s1", executionGeneration: EXECUTION }),
    admitFleetMutation: async (target) => { admitted.push(target) },
    resolveSession: async (machine, session) => machine === "mac-a" && session === "s2"
      ? { machineID: "mac-a", sessionID: "s2", executionGeneration: other } : null,
  })
  const writer = new RelayWriter(reader.writeHost, { requestID: () => "req-1" })
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const pinned = await reader.fetch("/v1/sessions/s2/key", post({ key: "1", expect: FINGERPRINT }, { "Idempotency-Key": "press-copilot-0" }))
  assert.equal(pinned.status, 409, "an unmarked press stays pinned to the opened Session")
  const res = await reader.fetch("/v1/sessions/s2/key", post({ key: "1", expect: FINGERPRINT },
    { "Idempotency-Key": "press-copilot-1", "X-Clawdline-Unopened-Read": "1" }))
  assert.equal(res.status, 200)
  assert.deepEqual(admitted, [{ machineID: "mac-a", sessionID: "s2", executionGeneration: other }])
  assert.deepEqual(client.calls.pop()?.slice(0, 4), [
    "_read", { machine: "mac-a", session: "s2" }, "answer", { request: "press-copilot-1", execution_generation: other, answer: "1", expect: FINGERPRINT },
  ])
  const unknown = await reader.fetch("/v1/sessions/s9/key", post({ key: "1", expect: FINGERPRINT },
    { "Idempotency-Key": "press-copilot-2", "X-Clawdline-Unopened-Read": "1" }))
  assert.equal(unknown.status, 409, "a Session the machine cannot verify is not pressed")
})

test("the copilot closes another Session while one Session is open, at that Session's current execution", async () => {
  const other = "f".repeat(32)
  const client = new FakeClient()
  client.rows = [row("s1"), row("s2")]
  client.descriptors.set("mac-a", GO_DAEMON)
  const reader = new RelayReader("mac-a", {
    fleetTarget: () => ({ machineID: "mac-a", sessionID: "s1", executionGeneration: EXECUTION }),
    admitFleetMutation: async () => {},
    resolveSession: async (machine, session) => machine === "mac-a" && session === "s2"
      ? { machineID: "mac-a", sessionID: "s2", executionGeneration: other } : null,
  })
  const writer = new RelayWriter(reader.writeHost, { requestID: () => "req-1" })
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  assert.equal((await reader.fetch("/v1/sessions/s2/close", post({ force: false }, { "Idempotency-Key": "close-copilot-0" }))).status, 409)
  await reader.fetch("/v1/sessions/s2/close", post({ force: false }, { "Idempotency-Key": "close-copilot-1", "X-Clawdline-Unopened-Read": "1" }))
  const sent = client.calls.find((c) => c[2] === "end")
  assert.deepEqual(sent?.[1], { machine: "mac-a", session: "s2" })
  assert.equal((sent?.[3] as { execution_generation?: string })?.execution_generation, other)
})

test("a GPT-Live call start carries the offer and instructions to a machine with a key", async () => {
  class Fleet extends FakeClient {
    _machinesFor() { return { capable: [{ id: "mac-a", freshness: "current" }, { id: "mac-b", freshness: "current" }] } }
    _machineRequestAs(request: string, machine: string, word: string, body: Record<string, unknown>, kind: "read" | "action") {
      this.calls.push(["_machineRequestAs", request, machine, word, body, kind])
      if (machine === "mac-a") return Promise.reject(refusal("copilot_key_missing", { status: 412, layer: "mac_route", message: "no key" }))
      return Promise.resolve({ session_id: "sess_1", sdp: "v=0 answer", model: "gpt-live-1" })
    }
  }
  const client = new Fleet()
  const { reader } = seam(client)
  const opened = await reader.fetch("/v1/voice/copilot-live", post({ sdp: "v=0 offer", instructions: "Speak briefly.", call:"call-live-1" }, { "Idempotency-Key": "live-1" }))
  assert.equal(opened.status, 200)
  assert.equal((await json<{ sdp: string }>(opened)).sdp, "v=0 answer")
  assert.deepEqual(client.calls.map((call) => call[2]), ["mac-a", "mac-b"])
  assert.equal(client.calls[1][3], "copilot-live")
  assert.deepEqual(client.calls[1][4], { live: { sdp: "v=0 offer", instructions: "Speak briefly.",call:"call-live-1" } })
  // Later reads of this call go to the machine that opened it.
  client.calls.length = 0
  await reader.fetch("/v1/voice/copilot-briefing", post({}, { "Idempotency-Key": "brief-live" }))
  assert.equal(client.calls[0][2], "mac-b")
})

test("a call pass is asked only of machines that offer the voice copilot, passing on one without a key", async () => {
  class Fleet extends FakeClient {
    _machinesFor(type: string) {
      assert.equal(type, "copilot-session")
      return { capable: [{ id: "mac-a", freshness: "current" }, { id: "mac-stale", freshness: "stale" }, { id: "mac-b", freshness: "current" }] }
    }
    _machineRequestAs(request: string, machine: string, word: string, body: Record<string, unknown>, kind: "read" | "action") {
      this.calls.push(["_machineRequestAs", request, machine, word, body, kind])
      if (machine === "mac-a") return Promise.reject(refusal("copilot_key_missing", { status: 412, layer: "mac_route", message: "no key" }))
      return Promise.resolve({ client_secret: "ek_test", model: "gpt-realtime-mini" })
    }
  }
  const client = new Fleet()
  const { reader } = seam(client)
  const opened = await reader.fetch("/v1/voice/copilot-session", post({}, { "Idempotency-Key": "call-1" }))
  assert.equal(opened.status, 200)
  assert.equal((await json<{ client_secret: string }>(opened)).client_secret, "ek_test")
  assert.deepEqual(client.calls.map((call) => call[2]), ["mac-a", "mac-b"])
  assert.equal(client.calls[0][1], "call-1")

  // The briefing is prepared by the machine that gave the pass.
  client.calls.length = 0
  await reader.fetch("/v1/voice/copilot-briefing", post({}, { "Idempotency-Key": "brief-1" }))
  assert.deepEqual(client.calls[0].slice(1, 4), ["brief-1", "mac-b", "copilot-briefing"])

  // So is the decision on which Session a sentence means, with only the sentence.
  client.calls.length = 0
  await reader.fetch("/v1/voice/copilot-decide", post({ said: "the clothes photo one", extra: 1 }, { "Idempotency-Key": "decide-1" }))
  assert.deepEqual(client.calls[0].slice(1, 5), ["decide-1", "mac-b", "copilot-decide", { decision: { said: "the clothes photo one" } }])

  // A Session's recap is written where the Session is: the page's machine,
  // or the one a page showing every machine names for the row.
  client.calls.length = 0
  await reader.fetch("/v1/voice/copilot-recap", post({ session: "%2", conversation: "c1", extra: 1 }, { "Idempotency-Key": "recap-1" }))
  assert.deepEqual(client.calls[0].slice(1, 5), ["recap-1", "mac-a", "copilot-recap", { recap: { session: "%2", conversation: "c1" } }])
  client.calls.length = 0
  await reader.fetch("/v1/voice/copilot-recap", post({ session: "%7", fork: true, language: "zh-Hant", extra: "discard" }, { "Idempotency-Key": "recap-2", "X-Clawdline-Unopened-Machine": "mac-c" }))
  assert.deepEqual(client.calls[0].slice(1, 5), ["recap-2", "mac-c", "copilot-recap", { recap: { session: "%7", fork: true, language: "zh-Hant" } }])

  // Detailed question analysis follows the selected Session machine and preserves its context.
  client.calls.length = 0
  await reader.fetch("/v1/voice/copilot-question", post({session:"%7",conversation:"c7",question:"Why option A?",replies:3,context:"source-context",language:"zh-Hant",allow_source_fallback:true,extra:"discard"}, {"Idempotency-Key":"question-1","X-Clawdline-Unopened-Machine":"mac-c"}))
  assert.deepEqual(client.calls[0].slice(1,5),["question-1","mac-c","copilot-question",{question:{session:"%7",conversation:"c7",question:"Why option A?",replies:3,context:"source-context",language:"zh-Hant",allow_source_fallback:true}}])

  // A late final receipt keeps the old call's machine even after routing changes.
  client.calls.length=0
  await reader.fetch('/v1/voice/copilot-journal',post({call:'call-old',entries:[]},{'Idempotency-Key':'journal-old','X-Clawdline-Unopened-Machine':'mac-a'}))
  assert.equal(client.calls[0][2],'mac-a')
  // And the call's journal lines are kept there too.
  client.calls.length = 0
  await reader.fetch("/v1/voice/copilot-journal", post({ call: "call-0001", entries: [{ at: 1, kind: "heard", text: "hi" }] }, { "Idempotency-Key": "journal-1" }))
  assert.deepEqual(client.calls[0].slice(1, 5), ["journal-1", "mac-b", "copilot-journal", { journal: { call: "call-0001", entries: [{ at: 1, kind: "heard", text: "hi" }] } }])
})

test("a page reading a Linux machine holds its voice call on the macOS machine, settings and all", async () => {
  class Fleet extends FakeClient {
    _machinesFor() { return { capable: [{ id: "box-l", freshness: "current" }, { id: "mac-m", freshness: "current" }] } }
    _machineRequestAs(request: string, machine: string, word: string, body: Record<string, unknown>, kind: "read" | "action") {
      this.calls.push(["_machineRequestAs", request, machine, word, body, kind])
      return Promise.resolve(word === "copilot-session" ? { client_secret: "ek_mac", model: "gpt-realtime-mini" } : {})
    }
  }
  const client = new Fleet()
  client.descriptors.set("box-l", { machine: { ...GO_DAEMON.machine, platform: "linux" } })
  client.descriptors.set("mac-m", { machine: { ...GO_DAEMON.machine, platform: "darwin" } })
  const reader = new RelayReader("box-l", {})
  const writer = new RelayWriter(reader.writeHost, { requestID: () => "req-1" })
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const call = { "X-Clawdline-Voice-Call": "1" }

  // Before the pass: the call reads the Mac's mode and voice work, not the page's.
  await reader.fetch("/v1/settings/copilot", { headers: call })
  await reader.fetch("/v1/voice/copilot-work")
  assert.deepEqual(client.calls.map((c) => [c[0], c[1]]), [["_machineRequest", "mac-m"], ["_machineRequest", "mac-m"]])
  // The Settings page, which sends no header, still shows the machine it reads.
  client.calls.length = 0
  await reader.fetch("/v1/settings/copilot")
  assert.deepEqual(client.calls.map((c) => [c[0], c[1]]), [["_machineRequest", "box-l"]])

  client.calls.length = 0
  const opened = await reader.fetch("/v1/voice/copilot-session", post({}, { "Idempotency-Key": "call-mac" }))
  assert.equal((await json<{ client_secret: string }>(opened)).client_secret, "ek_mac")
  assert.deepEqual(client.calls.map((c) => c[2]), ["mac-m"], "the macOS machine is asked first and the Linux one not at all")

  // The call's own speed change is kept on the Mac; the Settings page's on the page's machine.
  client.calls.length = 0
  await reader.fetch("/v1/settings/copilot", post({ speed: "1.2" }, { "Idempotency-Key": "speed-1", ...call }))
  await reader.fetch("/v1/settings/copilot", post({ speed: "1.1" }, { "Idempotency-Key": "speed-2" }))
  assert.deepEqual(client.calls.map((c) => c[2]), ["mac-m", "box-l"])
})

test("a call pass still falls back to the reading Linux machine when the macOS one has no key", async () => {
  class Fleet extends FakeClient {
    _machinesFor() { return { capable: [{ id: "mac-m", freshness: "current" }] } }
    _machineRequestAs(request: string, machine: string, word: string) {
      this.calls.push(["_machineRequestAs", request, machine, word])
      if (machine === "mac-m") return Promise.reject(refusal("copilot_key_missing", { status: 412, layer: "mac_route", message: "no key" }))
      return Promise.resolve({ client_secret: "ek_linux" })
    }
  }
  const client = new Fleet()
  client.descriptors.set("box-l", { machine: { ...GO_DAEMON.machine, platform: "linux" } })
  client.descriptors.set("mac-m", { machine: { ...GO_DAEMON.machine, platform: "macos" } })
  const reader = new RelayReader("box-l", {})
  const writer = new RelayWriter(reader.writeHost, { requestID: () => "req-1" })
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const opened = await reader.fetch("/v1/voice/copilot-session", post({}, { "Idempotency-Key": "call-x" }))
  assert.equal((await json<{ client_secret: string }>(opened)).client_secret, "ek_linux")
  assert.deepEqual(client.calls.map((c) => c[2]), ["mac-m", "box-l"])
  // Once Linux gave the pass, the call's briefing is prepared there.
  client.calls.length = 0
  await reader.fetch("/v1/voice/copilot-briefing", post({}, { "Idempotency-Key": "brief-x" }))
  assert.equal(client.calls[0][2], "box-l")
})

test("a call pass no machine can give names the missing key, in the flat spelling the page reads", async () => {
  class Keyless extends FakeClient {
    _machinesFor() { return { capable: [{ id: "mac-b", freshness: "current" }] } }
    _machineRequestAs(_request: string, machine: string) {
      return Promise.reject(machine === "mac-a"
        ? refusal("unknown_command", { status: 501, layer: "mac_route", message: "copilot-session" })
        : refusal("copilot_key_missing", { status: 412, layer: "mac_route", message: "no key" }))
    }
  }
  const { reader } = seam(new Keyless())
  const refused = await reader.fetch("/v1/voice/copilot-session", post({}, { "Idempotency-Key": "call-2" }))
  assert.equal((await json<{ error: string }>(refused)).error, "copilot_key_missing")
})

test("on a page showing every machine, the copilot reads a Session on the machine it names", async () => {
  const generation = "e".repeat(32)
  class PinnedClient extends FakeClient {
    async readForGeneration(target: { machineID: string; sessionID: string; executionGeneration: string }, word: string) {
      this.calls.push(["readForGeneration", target, word])
      if (word === "screen") return { screen: { id: target.sessionID, pending: false, readable: true, text: "linux\n" } }
      return { id: target.sessionID, entries: [{ role: "assistant", text: "on linux" }], signature: "s", evidence: "transcript" }
    }
  }
  const client = new PinnedClient()
  const asked: string[] = []
  const reader = new RelayReader("mac-a", {
    resolveSession: async (machine, session) => { asked.push(machine); return machine === "box-b" && session === "%2" ? { machineID: "box-b", sessionID: "%2", executionGeneration: generation } : null },
  })
  const writer = new RelayWriter(reader.writeHost, { requestID: () => "fleet-read" })
  reader.carryWrites({ route: writeRoute, answer: (route, method, url, init) => writer.answer(route, method, url, init) })
  reader.attach(client)
  const headers = { "X-Clawdline-Unopened-Read": "1", "X-Clawdline-Unopened-Machine": "box-b" }
  assert.equal((await reader.fetch("/v1/transcript?session=%252", { headers })).status, 200)
  assert.equal((await reader.fetch("/v1/sessions/%252/screen", { headers })).status, 200)
  assert.deepEqual(client.calls.map((c) => (c[1] as { machineID: string }).machineID), ["box-b", "box-b"])
  assert.deepEqual(asked, ["box-b", "box-b"])
  // Without the machine the reading one is asked, which has no such Session.
  assert.equal((await reader.fetch("/v1/transcript?session=%252", { headers: { "X-Clawdline-Unopened-Read": "1" } })).status, 409)
})

test("browser picture requests preserve their selected Chrome mode over Cloud", async () => {
  const client = new FakeClient()
  const descriptor = { machine: { commands: ["chrome-tab-screenshot"] } }
  client.machineDescriptors.set("mac-a", descriptor)
  client.descriptors.set("mac-a", descriptor)
  const { reader } = seam(client)
  const result = await reader.fetch("/v1/browser/screenshot?tab=9&quality=45&browser_mode=user_chrome")
  assert.equal(result.status, 200)
  const request = client.calls.find(call => call[0] === "_machineRequest")
  assert.equal(request?.[2], "chrome-tab-screenshot")
  assert.deepEqual(request?.[3], { tab: "9", quality: "45", browser_mode: "user_chrome" })
})


test("voice work reads and writes stay on the selected machine and keep their own bodies", async () => {
 const client=new FakeClient();const {reader}=seam(client)
 assert.equal((await reader.fetch("/v1/voice/copilot-work")).status,200)
 assert.deepEqual(client.calls.pop(),["_machineRequest","mac-a","copilot-work",{},"read"])
 const work={action:"input",id:"utterance-one",text:"List Sessions",deferred:true,focus:{id:"fleet:remote:%257",label:"Review",machine:"remote",conversation:"conversation-a"},context:"Bounded earlier evidence"}
 assert.equal((await reader.fetch("/v1/voice/copilot-work",post(work))).status,200)
 assert.deepEqual(client.calls.pop(),["_machineRequest","mac-a","copilot-work-update",{work},"action"])
 assert.equal((await reader.fetch("/v1/voice/copilot-work?other=1")).status,400)
})


test("preparing the current extension carries only an explicit press and returns the real directory", async () => {
  const client = new FakeClient()
  const prepared = { ok: true, directory: "/test/state/chrome-extension-revision", extension_id: "a".repeat(32), platform: "darwin", open_command: "open '/test/state/chrome-extension-revision'", connect_command: "clawdline browser install-host --mode user_chrome --extension-id " + "a".repeat(32) }
  client.machineAnswer = prepared
  const { reader } = seam(client)
  const result = await reader.fetch("/v1/browser/prepare", post({}, { "Idempotency-Key": "prepare-current" }))
  assert.equal(result.status, 200)
  assert.deepEqual(await json(result), prepared)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "prepare-current", "mac-a", "chrome-prepare", {}, "action"])
  const count = client.calls.length
  assert.equal((await reader.fetch("/v1/browser/prepare?directory=other", post({}))).status, 501)
  assert.equal((await reader.fetch("/v1/browser/prepare", post({ directory: "other" }))).status, 501)
  assert.equal(client.calls.length, count, "unsupported path/body never reaches the machine")
})

test("browser tab limit can be read and updated through Cloud", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  client.machineAnswer = { browser_open_tab_limit: 16 }
  const read = await reader.fetch("/v1/browser/settings")
  assert.equal(read.status, 200)
  assert.deepEqual(await json(read), { browser_open_tab_limit: 16 })
  assert.deepEqual(client.calls.pop()?.slice(0, 5), ["_machineRequest", "mac-a", "chrome-settings", {}, "read"])
  client.machineAnswer = { browser_open_tab_limit: 8 }
  const change = { browser_open_tab_limit: 8 }
  const write = await reader.fetch("/v1/browser/settings", post(change, { "Idempotency-Key": "browser-tab-limit-1" }))
  assert.equal(write.status, 200)
  assert.deepEqual(await json(write), change)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "browser-tab-limit-1", "mac-a", "chrome-settings-update", { changes: change }, "action"])
})

test("browser policy carries independent switches and profile-scoped reads over Cloud", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const policy = { order: ["native", "user_chrome", "isolated"], automatic: { native: true, isolated: false, user_chrome: true } }
  assert.equal((await reader.fetch("/v1/browser/settings", post({ browser_policy: policy }, { "Idempotency-Key": "browser-priority-1" }))).status, 200)
  assert.deepEqual(client.calls.pop(), ["_machineRequestAs", "browser-priority-1", "mac-a", "chrome-settings-update", { changes: { browser_policy: policy } }, "action"])
  assert.equal((await reader.fetch("/v1/browser/status?conversation=20000000-0000-4000-8000-000000000051")).status, 200)
  assert.deepEqual(client.calls.pop()?.slice(0,5), ["_machineRequest", "mac-a", "chrome-tab-status", { conversation: "20000000-0000-4000-8000-000000000051" }, "read"])
  assert.equal((await reader.fetch("/v1/browser/setup?browser_mode=user_chrome")).status, 200)
  assert.deepEqual(client.calls.pop()?.slice(0,5), ["_machineRequest", "mac-a", "chrome-setup", { browser_mode: "user_chrome" }, "read"])
  const before = client.calls.length
  for (const path of ["/v1/browser/status?conversation=one&conversation=two", "/v1/browser/status?browser_mode=isolated", "/v1/browser/setup?browser_mode=native", "/v1/browser/setup?browser_mode="]) {
    assert.equal((await reader.fetch(path)).status, 400, path)
  }
  assert.equal(client.calls.length, before, "invalid scopes never reach the machine")
})

test("computer reads and controls stay on their Cloud machine", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  for (const [path, word, fields] of [
    ["status", "computer-status", {}],
    ["settings", "computer-settings-read", {}],
    ["audit", "computer-audit", {}],
    ["audit?limit=20", "computer-audit", { limit: 20 }],
  ] as const) {
    assert.equal((await reader.fetch(`/v1/computer/${path}`)).status, 200, path)
    assert.deepEqual(client.calls.pop()?.slice(0, 5), ["_machineRequest", "mac-a", word, fields, "read"])
  }
  const snapshot = { image_base64: "cG5n", media_type: "image/png", width: 10, height: 10, snapshot_epoch: 2 }
  client.machineAnswer = snapshot
  for (const [path, word, item] of [
    ["settings", "computer-settings-write", { enabled: true }],
    ["control", "computer-control", { action: "takeover", panel_id: "panel-a" }],
    ["stop", "computer-stop", {}],
    ["resume", "computer-resume", { clear_quarantine: true }],
    ["person/snapshot", "computer-person-snapshot", { panel_id: "panel-a" }],
    ["person/input", "computer-person-input", { panel_id: "panel-a", control_epoch: 1, snapshot_epoch: 2, tool: "click", args: { x: 1, y: 1 } }],
    ["setup/request-permission", "computer-setup-request-permission", { permission: "accessibility" }],
    ["setup/install-driver", "computer-setup-install-driver", {}],
  ] as const) {
    const response = await reader.fetch(`/v1/computer/${path}`, post(item, { "Idempotency-Key": word }))
    assert.equal(response.status, 200, path)
    assert.deepEqual(client.calls.pop()?.slice(0, 6), ["_machineRequestAs", word, "mac-a", word, { item }, "action"])
    if (path === "person/snapshot") {
      assert.equal(response.headers.get("Cache-Control"), "no-store")
      assert.deepEqual(await response.json(), snapshot)
    }
  }
  for (const path of ["audit?limit=20&limit=21", "audit?limit=0", "audit?limit=1e2", "status?conversation=other"]) {
    const response = await reader.fetch(`/v1/computer/${path}`)
    assert.equal(response.status, 400, path)
    assert.equal((await response.json()).code, "invalid_query")
  }
  const invalid = await reader.fetch("/v1/computer/stop", { method: "POST", body: "[]" })
  assert.equal(invalid.status, 400)
  assert.equal(client.calls.length, 0, "invalid requests never reach the machine")
  assert.equal(writeRoute("POST", "/v1/computer/commands"), null)
})

test("computer permissions carry the machine's typed refusal over Cloud", async () => {
  const client = new FakeClient()
  const { reader } = seam(client)
  const message = "permission prompts open only at this machine"
  client.fail._machineRequestAs = Object.assign(new Error(message), { code: "computer_local_action_required", status: 403, layer: "mac_route" })
  const result = await reader.fetch("/v1/computer/setup/request-permission", post({ permission: "accessibility" }, { "Idempotency-Key": "grant" }))
  assert.equal(result.status, 403)
  const body = await result.json()
  assert.equal(body.code, "computer_local_action_required")
  assert.equal(body.error, message)
})


test("voice batch continuation keeps the exact reviewed task versions over Cloud", async()=>{
 const client=new FakeClient();const {reader}=seam(client)
 const work={action:"continue_batch",batch:{epoch:7,limit:3,tasks:[{id:"read-one",version:2},{id:"read-two",version:4}]},call:"call-one",input_ids:["spoken-consent"]}
 assert.equal((await reader.fetch("/v1/voice/copilot-work",post(work))).status,200)
 assert.deepEqual(client.calls.pop(),["_machineRequest","mac-a","copilot-work-update",{work},"action"])
})

test("cloudProjectID encodes machine and project into base64url cloud id", async () => {
  const { cloudProjectID } = await import("./cloud-client-contract.ts")
  const id = cloudProjectID("mac-1", "proj/alpha")
  assert.ok(id.startsWith("cloud."))
  const decoded = JSON.parse(Buffer.from(id.slice("cloud.".length), "base64url").toString("utf8"))
  assert.deepEqual(decoded, ["mac-1", "proj/alpha"])
})

test("writeRoute rejects encoded-slash aliases and prototype keys while preserving precedence", async () => {
  const { spellingOf } = await import("./relay-write-routes.ts")
  // Encoded slashes (%2F) must not spoof multi-segment static routes.
  assert.equal(writeRoute("GET", "/v1/usage%2Foverview"), null)
  assert.equal(writeRoute("POST", "/v1/settings%2Fvoice"), null)
  assert.equal(writeRoute("POST", "/v1/sessions%2Frestorable%2Frestore"), null)
  // Real paths still match cleanly.
  assert.deepEqual(writeRoute("GET", "/v1/usage/overview"), { op: "usage-overview", word: "usage.overview" })
  assert.deepEqual(writeRoute("POST", "/v1/settings/voice"), { op: "voice-settings-update", word: "voice-settings-update" })
  assert.deepEqual(writeRoute("POST", "/v1/sessions/restorable/restore"), { op: "restore", word: "restore-sessions" })
  // Object.prototype keys must never match any route table.
  for (const key of ["constructor", "toString", "hasOwnProperty", "valueOf", "__proto__"]) {
    assert.equal(writeRoute("GET", `/v1/${key}`), null, `GET /v1/${key}`)
    assert.equal(writeRoute("POST", `/v1/${key}`), null, `POST /v1/${key}`)
    assert.equal(writeRoute("GET", `/v1/sessions/s/${key}`), null, `GET /v1/sessions/s/${key}`)
    assert.equal(writeRoute("POST", `/v1/sessions/s/${key}`), null, `POST /v1/sessions/s/${key}`)
    assert.equal(writeRoute("GET", `/v1/usage/${key}/id1`), null, `GET /v1/usage/${key}/id1`)
  }
  // Codegraph build precedence matches original behavior before restorable/archived guard.
  assert.deepEqual(writeRoute("POST", "/v1/sessions/restorable/codegraph"), { op: "session-codegraph-build", word: "session-codegraph-build", session: "restorable" })
  assert.deepEqual(writeRoute("POST", "/v1/sessions/archived/codegraph"), { op: "session-codegraph-build", word: "session-codegraph-build", session: "archived" })
  // Spelling lookup preserves flat vs nested classification.
  assert.equal(spellingOf({ op: "send", word: "send", session: "%1" }), "flat")
  assert.equal(spellingOf({ op: "schedule-create", word: "schedule-create" }), "nested")
  assert.equal(spellingOf({ op: "push-subscribe", word: "push-subscribe" }), "nested")
  assert.equal(spellingOf({ op: "computer-read", word: "computer-status" }), "nested")
})

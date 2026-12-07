import type { CarriedWord } from "./carry.js"
import { CARRIED, decodedRelayPath } from "./carry.ts"
import {
  archiveBody, chromeActivity, chromeAudit, chromeScreenshot, chromeSelector, copilotDecision, copilotJournal,
  copilotQuestion, copilotRecap, emptyBody, historyStats, rejectQuery, usageOverview, usageWindow,
} from "./relay-write-machine.ts"
import { bodyOf, failure, rejectAnyQuery, type WriteContext } from "./relay-write-helpers.ts"
import type { CloudFailureLike } from "./cloud-client-contract.js"
import {
  keyedChanges, machineActionPolicy, machineBodyAction, machineChanges, machineReadPolicy,
  sessionWorkPolicy, workItemPolicy, type WritePolicy,
} from "./relay-write-policy.ts"
import { isWorkV2ItemActionWord, matchWorkV2ItemAction, type WorkV2ItemActionRoute } from "./relay-work-write.ts"

/** Ties a route's Cloud command word to the generated CARRIED vocabulary at compile time. */
type Carried<K extends CarriedWord> = K

export type ComputerWord = Extract<CarriedWord, `computer-${string}`>
export type ComputerRoute = { op: "computer-read"; word: ComputerWord } | { op: "computer-write"; word: ComputerWord }

export const COMPUTER_ROUTES = new Map<string, ComputerWord>(Object.entries(CARRIED).flatMap(([word, route]) =>
  word.startsWith("computer-") ? [[route, word as ComputerWord] as const] : []))

// The daemon allows three minutes for installation. Leave time for its relay reply.
export const COMPUTER_INSTALL_REPLY_TIMEOUT_MS = 190_000

export type VideoRoute = { op: "video"; word: "video"; session: string; scope: "project" | "task"; task: string; path: string }

type ExtendedRoute =
  | ComputerRoute
  | WorkV2ItemActionRoute
  | { op: "usage"; word: "usage.session" | "usage.task" | "usage.item"; id: string }
  | { op: "start"; word: "start"; place: string; assistant: string; model: string; persona: string }
  | { op: "resume"; word: "resume"; place: string; assistant: string; past: string; persona: string }
  | { op: "past"; word: "past-sessions"; place: string; assistant: string }
  | VideoRoute
  | { op: "document"; word: "document"; session: string; scope: "project" | "task"; task: string; path: string }
  | { op: "uncarried"; word: string; session?: string }

export type WriteRoute = ExtendedRoute | TableRoute

export function computerRoute(method: "GET" | "POST", path: string): ComputerRoute | null {
  const word = COMPUTER_ROUTES.get(`${method} ${path}`)
  return word ? { op: method === "GET" ? "computer-read" : "computer-write", word } : null
}

const USAGE_WORD = new Map<string, Carried<"usage.session" | "usage.task" | "usage.item">>([
  ["sessions", "usage.session"],
  ["tasks", "usage.task"],
  ["items", "usage.item"],
])

const SENT_UNANSWERED = new Set([
  "cloud_read_timeout",
  "reply_not_received",
  "command_answer_undeliverable",
  "read_answer_undeliverable",
  "delivery_unconfirmed",
  "receipt_expired",
  "ready_expired",
  "peer_rejected",
  "receipt_outcome_unknown",
  "receipt_pending",
  "receipt_unavailable",
])

const REFUSED_BEFORE_RUNNING = new Set(["mac_preflight", "mac_transport"])

export function outcomeOf(error: CloudFailureLike): "not_done" | "unknown" | undefined {
  const code = typeof error?.code === "string" ? error.code : ""
  if (SENT_UNANSWERED.has(code)) return "unknown"
  const seq = error?.ref?.seq
  if (!Number.isSafeInteger(seq)) return "not_done"
  if (error.layer === "relay" && code === "machine_offline") return "not_done"
  if (typeof error.layer === "string" && REFUSED_BEFORE_RUNNING.has(error.layer)) return "not_done"
  if (error.layer === "mac_route") return undefined
  return "unknown"
}

export const HTTP_STATUS: Readonly<Record<string, number>> = {
  offline: 503,
  socket_error: 503,
  cloud_starting: 503,
  cloud_reconnecting: 503,
  machine_offline: 503,
  cloud_read_timeout: 504,
  cloud_read_busy: 429,
  viewer_read_only: 403,
  cloud_read_only: 403,
  cloud_read_needs_send_prompt: 403,
  cloud_commands_disabled: 403,
  unknown_sender: 403,
  cloud_feature_unavailable: 501,
  cloud_machine_unsupported: 501,
  cloud_not_carried: 501,
}

// A colon names one decoded segment; encoded slashes cannot become route separators.
type Capture<Path extends string> = Path extends `${infer First}/${infer Rest}`
  ? Capture<First> | Capture<Rest> : Path extends `:${infer Key}` ? Key : never

type Constraint = RegExp | readonly string[] | ((value: string) => boolean)
type RouteOptions<Path extends string> = {
  op?: string
  flat?: true
  policy?: WritePolicy
  checks?: Partial<Record<Capture<Path>, Constraint>>
  defaults?: Record<string, string>
}
type CaptureValue<Checks, Key> = Key extends keyof Checks
  ? Checks[Key] extends readonly (infer Value extends string)[] ? Value : string : string
type Captures<Path extends string, Options> = {
  [Key in Capture<Path>]: CaptureValue<Options extends { checks: infer Checks } ? Checks : never, Key>
}

function route<const Method extends string, const Path extends string, const Word extends CarriedWord,
  const Options extends RouteOptions<Path> = Record<never, never>>(
  method: Method, path: Path, word: Word, options?: Options,
) {
  type Head = { op: Options extends { op: infer Op } ? Op : Word; word: Word }
  type Fields = Captures<Path, Options> & (Options extends { defaults: infer Defaults } ? Defaults : object)
  const head = { op: options?.op ?? word, word } as Head
  return {
    method, parts: path.split("/"), head, options: (options ?? {}) as Options,
    withCaptures: (fields: Record<string, string>) => ({ ...head, ...fields }) as Head & Fields,
  }
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
const MEMORY_ENTRY = /^[a-z0-9-]{1,64}$/u
const activeSession = (session: string) => session !== "restorable" && session !== "archived"
const notOrder = (snippet: string) => snippet !== "order"

const projectOpsPolicy = { kind: "project", queryError: "Ops writes take no query fields.", idempotency: "An Ops change needs an Idempotency-Key." } as const
const projectSettingsPolicy = { kind: "project", queryError: "Project settings changes take no query fields.", idempotency: "Changing Project settings needs an Idempotency-Key.", body: "item" } as const
const projectMemoryPolicy = { kind: "project", queryError: "Project memory changes take no query fields.", badQuery: true, idempotency: "Changing Project memory needs an Idempotency-Key.", fields: ["entry"] } as const
const projectFilePolicy = { kind: "project", queryError: "Project file saves take no query fields.", idempotency: "Saving a Project file needs an Idempotency-Key.", fields: ["file"], body: "item" } as const

async function restoreMemoryBody(ctx: WriteContext) {
  if (Object.keys(await bodyOf(ctx.init)).length) throw failure("bad_request", "Restore takes no fields.", 400)
  return {}
}

async function scheduleRunBody(ctx: WriteContext) {
  return (await bodyOf(ctx.init)).force === true ? { force: true } : {}
}

async function workDecisionAnswer(ctx: WriteContext) {
  const body = await bodyOf(ctx.init)
  if (Object.keys(body).length !== 1 || typeof body.answer !== "string" || !body.answer.trim() || body.answer.length > 4096) {
    throw failure("invalid_command", "A decision answer is required.", 400)
  }
  return { answer: body.answer }
}

async function workDecisionDismiss(ctx: WriteContext) {
  if (Object.keys(await bodyOf(ctx.init)).length) throw failure("invalid_command", "A dismissal carries no answer.", 400)
  return {}
}

const rejectVoiceWorkQuery = rejectQuery("Voice work has no query parameters.")
const voiceWorkQuery = (ctx: WriteContext) => { rejectVoiceWorkQuery(ctx); return {} }
const chromeSettingsQuery = ({ url }: WriteContext) => { rejectAnyQuery(url); return {} }
const updateQuery = (ctx: WriteContext) => rejectAnyQuery(ctx.url, ": update on the machine")

const ROUTES = [
  route("GET", "voice/source", "voice", { op: "voice-source" }),
  route("GET", "usage/overview", "usage.overview", { op: "usage-overview", flat: true, policy: { kind: "read", signal: true, queryFields: usageOverview } }),
  route("GET", "usage/compare-compaction", "usage.compare-compaction", { op: "usage-compare", flat: true, policy: { kind: "read", body: usageWindow() } }),
  route("GET", "usage/compare-handoff", "usage.compare-handoff", { op: "usage-compare", flat: true, policy: { kind: "read", body: usageWindow() } }),
  route("GET", "usage/work-units", "usage.work-units", { op: "usage-compare", flat: true, policy: { kind: "read", body: usageWindow() } }),
  route("GET", "usage/work-samples", "usage.work-samples", { op: "usage-work-samples", flat: true, policy: { kind: "read", body: usageWindow(true) } }),
  route("GET", "doctor", "doctor", { policy: machineReadPolicy }),
  route("GET", "provider-quotas", "provider-quotas", { policy: machineReadPolicy }),
  route("GET", "provider-quotas/refresh", "provider-quotas-refresh", { policy: machineReadPolicy }),
  route("GET", "browser/status", "chrome-tab-status", { flat: true, policy: { kind: "read", signal: true, queryFields: chromeSelector("conversation") } }),
  route("GET", "browser/screenshot", "chrome-tab-screenshot", { flat: true, policy: { kind: "read", signal: true, queryFields: chromeScreenshot } }),
  route("GET", "browser/activity", "chrome-tab-activity", { flat: true, policy: { kind: "read", signal: true, queryFields: chromeActivity } }),
  route("GET", "browser/settings", "chrome-settings", { flat: true, policy: { kind: "read", queryFields: chromeSettingsQuery, signal: true } }),
  route("GET", "browser/audit", "chrome-audit", { flat: true, policy: { kind: "read", signal: true, queryFields: chromeAudit } }),
  route("GET", "browser/setup", "chrome-setup", { flat: true, policy: { kind: "read", signal: true, queryFields: chromeSelector("browser_mode") } }),
  route("GET", "capacity", "capacity", { policy: machineReadPolicy }),
  route("GET", "settings/default-models", "default-models", { flat: true, policy: machineReadPolicy }),
  route("GET", "settings/voice", "voice-settings", { flat: true, policy: machineReadPolicy }),
  route("GET", "settings/copilot", "copilot-settings", { flat: true, policy: { ...machineReadPolicy, scope: "voice-call" } }),
  route("GET", "notification-rules", "notification-rules", { flat: true, policy: machineReadPolicy }),
  route("GET", "settings/work-gates", "work-gate-settings", { flat: true, policy: machineReadPolicy }),
  route("GET", "settings/workflow", "workflow-settings", { flat: true, policy: machineReadPolicy }),
  route("GET", "settings/integrations", "integration-settings", { flat: true, policy: machineReadPolicy }),
  route("GET", "integrations/github", "github-connection", { op: "issue-tracker-read", flat: true, policy: machineReadPolicy }),
  route("GET", "integrations/jira", "jira-connection", { op: "issue-tracker-read", flat: true, policy: machineReadPolicy }),
  route("GET", "integrations/jira/projects", "jira-projects", { op: "issue-tracker-read", flat: true, policy: machineReadPolicy }),
  route("GET", "settings/notifications", "notification-settings", { flat: true, policy: machineReadPolicy }),
  route("GET", "sessions/restorable", "restorable-sessions", { op: "restorable", flat: true, policy: machineReadPolicy }),
  route("GET", "sessions/archived", "archived-sessions", { op: "archived", flat: true, policy: machineReadPolicy }),
  route("GET", "voice/copilot-work", "copilot-work", { flat: true, policy: { kind: "read", signal: true, scope: "call", queryFields: voiceWorkQuery } }),
  route("GET", "api-performance", "api-performance", { policy: { kind: "read", signal: true, queryFields: historyStats("api-performance") } }),
  route("GET", "refusal-stats", "refusal-stats", { policy: { kind: "read", signal: true, queryFields: historyStats("refusal-stats") } }),
  route("GET", "machine/usage", "machine-usage", { op: "machine-read", policy: machineReadPolicy }),
  route("GET", "model-catalog", "model-catalog", { op: "machine-read", policy: machineReadPolicy }),
  route("GET", "update", "update", { policy: machineReadPolicy }),
  route("GET", "update/fresh", "update-fresh", { policy: machineReadPolicy }),
  route("GET", "places", "places"),
  route("POST", "project-folders", "project-folder-create", { flat: true }),
  route("POST", "places", "project-add", { flat: true }),
  route("POST", "tool-library", "tools.save", { op: "tool-library-write", flat: true, policy: keyedChanges }),
  route("POST", "tool-library/prepare", "tools.prepare", { op: "tool-library-write", flat: true, policy: keyedChanges }),
  route("POST", "integrations/github/device", "github-connect", { op: "issue-tracker-write", flat: true, policy: machineActionPolicy }),
  route("POST", "integrations/jira", "jira-connect", { op: "issue-tracker-write", flat: true, policy: { ...machineActionPolicy, body: "connection" } }),
  route("POST", "squad/catalog", "squad.catalog.update", { op: "squad-write", flat: true, policy: keyedChanges }),
  route("POST", "squad/role-draft", "squad.role-draft", { op: "squad-write", flat: true, policy: keyedChanges }),
  route("POST", "squad-packages/preview", "squad.packages.preview", { op: "squad-package", flat: true }),
  route("POST", "squad-packages/adopt", "squad.packages.adopt", { op: "squad-package", flat: true }),
  route("POST", "squad-packages/export", "squad.packages.export", { op: "squad-package", flat: true }),
  route("POST", "settings/default-models", "default-models-update", { flat: true, policy: machineChanges }),
  route("POST", "settings/voice", "voice-settings-update", { flat: true, policy: machineChanges }),
  route("POST", "settings/copilot", "copilot-settings-update", { flat: true, policy: { ...machineChanges, scope: "voice-call" } }),
  route("POST", "voice/copilot-session", "copilot-session", { flat: true }),
  route("POST", "voice/preview", "voice-preview", { flat: true }),
  route("POST", "voice/live-transcription", "voice-live-transcription", { flat: true, policy: machineActionPolicy }),
  route("POST", "voice/copilot-live", "copilot-live", { flat: true }),
  route("POST", "voice/copilot-briefing", "copilot-briefing", { flat: true, policy: { ...machineActionPolicy, scope: "call" } }),
  route("POST", "voice/copilot-decide", "copilot-decide", { flat: true, policy: { ...machineActionPolicy, scope: "call", body: copilotDecision } }),
  route("POST", "voice/copilot-question", "copilot-question", { flat: true, policy: { kind: "action", scope: "unopened", query: rejectQuery("Question analysis has no query parameters."), body: copilotQuestion } }),
  route("POST", "voice/copilot-recap", "copilot-recap", { flat: true, policy: { ...machineActionPolicy, scope: "unopened", body: copilotRecap } }),
  route("POST", "voice/copilot-work", "copilot-work-update", { flat: true, policy: { kind: "action", scope: "call", query: rejectVoiceWorkQuery, body: "work" } }),
  route("POST", "voice/copilot-journal", "copilot-journal", { flat: true, policy: { ...machineActionPolicy, scope: "unopened-call", body: copilotJournal } }),
  route("POST", "notification-rules", "notification-rules-update", { flat: true, policy: { ...machineActionPolicy, body: "changes" } }),
  route("POST", "update/apply", "update-apply", { flat: true, policy: { kind: "action", query: updateQuery, body: emptyBody("Choosing a release is not carried over Clawdline Cloud: run clawdline update on the machine.") } }),
  route("POST", "settings/work-gates", "work-gate-settings-update", { flat: true, policy: machineChanges }),
  route("POST", "settings/workflow", "workflow-settings-update", { flat: true, policy: machineChanges }),
  route("POST", "settings/integrations", "integration-settings-update", { flat: true, policy: machineChanges }),
  route("POST", "browser/person", "chrome-tab-input", { flat: true, policy: machineBodyAction }),
  route("POST", "browser/control", "chrome-tab-control", { flat: true, policy: machineBodyAction }),
  route("POST", "browser/mute", "chrome-tab-mute", { flat: true, policy: machineBodyAction }),
  route("POST", "browser/open", "chrome-tab-open", { flat: true, policy: machineBodyAction }),
  route("POST", "browser/settings", "chrome-settings-update", { flat: true, policy: machineChanges }),
  route("POST", "browser/stop", "chrome-stop", { flat: true, policy: machineBodyAction }),
  route("POST", "browser/reminder", "chrome-remind", { flat: true, policy: machineBodyAction }),
  route("POST", "browser/prepare", "chrome-prepare", { flat: true, policy: { ...machineActionPolicy, body: emptyBody("Extension preparation does not accept a folder or other options over Clawdline Cloud.") } }),
  route("POST", "browser/launch", "chrome-launch", { flat: true, policy: machineActionPolicy }),
  route("POST", "settings/notifications", "notification-settings-update", { flat: true, policy: machineChanges }),
  route("POST", "board", "board-command", { flat: true }),
  route("POST", "project-sync/mirror", "project-mirror-apply", { flat: true, policy: { kind: "action", body: "item" } }),
  route("POST", "snippets", "snippet-create", { flat: true }),
  route("POST", "snippets/order", "snippet-order", { flat: true }),
  route("POST", "orchestrator/schedules", "schedule-create"),
  route("POST", "sessions/restorable/restore", "restore-sessions", { op: "restore", flat: true, policy: { kind: "keyed-action", body: archiveBody("restorable") } }),
  route("POST", "sessions/restorable/dismiss", "dismiss-restorable", { op: "restore", flat: true, policy: { kind: "keyed-action", body: archiveBody("restorable") } }),
  route("POST", "sessions/archived/restore", "restore-archived", { flat: true, policy: { kind: "keyed-action", body: archiveBody("archived") } }),
  route("POST", "sessions/archived/forget", "forget-archived", { flat: true, policy: { kind: "keyed-action", body: archiveBody("one") } }),
  route("POST", "voice", "voice"),
  route("POST", "intents", "intents"),
  route("POST", "push/subscribe", "push-subscribe"),
  route("POST", "push/unsubscribe", "push-unsubscribe"),
  route("POST", "push/test", "push-test"),
  route("PUT", "squad/settings", "squad.settings.update", { op: "squad-write", flat: true, policy: keyedChanges }),
  route("PUT", "squad/motion", "squad.motion.update", { op: "squad-write", flat: true, policy: keyedChanges }),
  route("DELETE", "integrations/github", "github-disconnect", { op: "issue-tracker-write", flat: true, policy: machineActionPolicy }),
  route("DELETE", "integrations/jira", "jira-disconnect", { op: "issue-tracker-write", flat: true, policy: machineActionPolicy }),
  route("DELETE", "places", "project-hide", { flat: true }),
  route("DELETE", "project-sync/mirror", "project-mirror-detach", { flat: true, policy: { kind: "action", body: ({ url }: WriteContext) => ({ repo: url.searchParams.get("repo") ?? "" }) } }),

  route("GET", "sessions/:session/cloud-receipts/:request", "session-receipt"),
  route("GET", "sessions/:session/outputs/:id", "output-file", { flat: true }),
  route("GET", "sessions/:session/git/diff", "git-diff", { flat: true }),
  route("GET", "work/v2/images/:artifact", "work.v2.image", { op: "work-v2-image" }),
  route("GET", "artifacts/images/:artifact", "image"),
  route("POST", "projects/:project/memory/:entry/restore", "project-memory-restore", { op: "project-memory-write", flat: true, policy: { ...projectMemoryPolicy, body: restoreMemoryBody }, checks: { entry: MEMORY_ENTRY } }),
  route("POST", "projects/:project/memory/:entry/review", "project-memory-review", { op: "project-memory-write", flat: true, policy: { ...projectMemoryPolicy, body: "item" }, checks: { entry: MEMORY_ENTRY } }),
  route("PUT", "projects/:project/files/:file", "project-file-save", { flat: true, policy: projectFilePolicy, checks: { file: /^[0-9a-f]{32}$/ } }),
  route("POST", "projects/:project/ops", "project-ops-create", { op: "project-ops-write", flat: true, policy: { ...projectOpsPolicy, body: "item" }, defaults: { id: "" } }),
  route("PATCH", "projects/:project/ops/:id", "project-ops-update", { op: "project-ops-write", flat: true, policy: { ...projectOpsPolicy, fields: ["id"], body: "item" } }),
  route("DELETE", "projects/:project/ops/:id", "project-ops-delete", { op: "project-ops-write", flat: true, policy: { ...projectOpsPolicy, fields: ["id"] } }),
  route("POST", "projects/:project/ops/:id/resolve-request", "project-ops-resolve-request", { op: "project-ops-write", flat: true, policy: { ...projectOpsPolicy, fields: { entry: "id" }, body: "item" } }),
  route("POST", "projects/:project/antigravity-consent", "project-antigravity-consent-change", { flat: true, policy: projectSettingsPolicy }),
  route("POST", "projects/:project/codegraph", "project-codegraph-build", { flat: true }),
  route("POST", "projects/:project/unify", "project-unify-apply", { flat: true, policy: projectSettingsPolicy }),
  route("DELETE", "projects/:project/worktrees/:worktree", "project-worktree-remove", { op: "worktree-remove", flat: true, policy: { kind: "direct-action", fields: ["project", "worktree"] }, checks: { worktree: /^wt-[0-9a-f]{24}$/ } }),
  route("POST", "projects/:project/worktrees/refresh", "project-worktree-lifecycle-refresh", { op: "worktree-refresh", flat: true, policy: { kind: "direct-action", fields: ["project"] } }),
  route("PATCH|PUT", "orchestrator/schedules/:schedule", "schedule-update"),
  route("DELETE", "orchestrator/schedules/:schedule", "schedule-delete", { policy: { kind: "direct-action", fields: { id: "schedule" }, scope: "named" } }),
  route("POST", "orchestrator/schedules/:schedule/run", "schedule-run", { policy: { kind: "direct-action", fields: { id: "schedule" }, scope: "named", body: scheduleRunBody } }),
  route("PATCH|PUT", "snippets/:snippet", "snippet-update", { flat: true, checks: { snippet: notOrder } }),
  route("DELETE", "snippets/:snippet", "snippet-delete", { flat: true, checks: { snippet: notOrder } }),
  route("DELETE", "work/v2/items/:id/images/:image", "work.v2.image-delete", { op: "work-v2-image-delete", flat: true, policy: { ...workItemPolicy, fields: ["id", "image"] } }),
  route("PATCH", "work/v2/items/:id", "work.v2.edit", { op: "work-v2-edit", flat: true, policy: { ...workItemPolicy, fields: ["id"] } }),
  route("POST", "work/decisions/:id", "work.decision-answer", { op: "work-decision-answer", policy: { kind: "action", scope: "query", fields: ["id"], body: workDecisionAnswer }, checks: { id: UUID } }),
  route("POST", "work/decisions/:id/dismiss", "work.decision-dismiss", { op: "work-decision-dismiss", policy: { kind: "action", scope: "query", fields: ["id"], body: workDecisionDismiss }, checks: { id: UUID } }),
  route("POST", "work/v2/items", "work.v2.create", { op: "work-v2-create", flat: true }),
  route("POST", "work/v2/proposals/:id/:decision", "work.v2.proposal-resolve", { op: "work-v2-proposal-resolve", flat: true, policy: { ...workItemPolicy, fields: ["id", "decision"] }, checks: { decision: ["accept", "reject"] } }),
  route("POST", "work/v2/session-todos/:terminal", "work.v2.todo-create", { op: "work-v2-todo-create", flat: true, policy: { ...sessionWorkPolicy, fields: ["terminal"] } }),
  route("POST", "work/v2/session-todos/:terminal/:id/images", "work.v2.todo-image-create", { op: "work-v2-todo-image-create", flat: true, policy: { ...sessionWorkPolicy, fields: ["terminal", "id"] } }),
  route("POST", "work/v2/session-todos/:terminal/:id/:action", "work.v2.todo-action", { op: "work-v2-todo-action", flat: true, policy: { ...sessionWorkPolicy, fields: ["terminal", "id", "action"] }, checks: { action: ["send", "complete", "reopen", "delete", "edit"] } }),
  route("POST", "work/v2/human-interventions/:terminal/:id/:action", "work.v2.human-intervention-action", { op: "work-v2-human-intervention-action", policy: { ...sessionWorkPolicy, fields: ["terminal", "id", "action"] }, checks: { action: ["read", "resolve", "reopen", "handoff"] } }),
  route("POST", "issue-sync/:id/retry", "issue-sync.retry", { op: "issue-sync-retry", flat: true, policy: { ...machineActionPolicy, fields: ["id"] } }),
  route("POST", "sessions/:session/codegraph", "session-codegraph-build", { flat: true }),
  route("GET", "sessions/:session/info", "info", { flat: true }),
  route("GET", "sessions/:session/skills", "skills", { flat: true }),
  route("GET", "sessions/:session/outputs", "outputs", { flat: true }),
  route("GET", "sessions/:session/git", "git", { flat: true }),
  route("GET", "sessions/:session/native-terminal", "native-terminal-screen", { flat: true }),
  route("GET", "sessions/:session/screen", "screen", { flat: true }),
  route("GET", "sessions/:session/documents", "documents", { flat: true }),
  route("POST", "sessions/:session/native-terminal", "native-terminal-input", { flat: true, checks: { session: activeSession } }),
  route("POST", "sessions/:session/send", "send", { flat: true, checks: { session: activeSession } }),
  route("POST", "sessions/:session/key", "answer", { flat: true, checks: { session: activeSession } }),
  route("POST", "sessions/:session/close", "end", { flat: true, checks: { session: activeSession } }),
  route("POST", "sessions/:session/archive", "archive-session", { op: "archive", flat: true, checks: { session: activeSession } }),
  route("POST", "sessions/:session/focus", "focus", { flat: true, checks: { session: activeSession } }),
  route("POST", "sessions/:session/smart-title", "smart-title", { flat: true, checks: { session: activeSession } }),
  route("POST", "sessions/:session/title", "title", { flat: true, checks: { session: activeSession } }),
  route("POST", "sessions/:session/codegraph-guidance", "codegraph-guidance", { flat: true, checks: { session: activeSession } }),
  route("POST", "sessions/:session/interrupt", "interrupt", { flat: true, checks: { session: activeSession } }),
] as const

type Entry = typeof ROUTES[number]
type TableRoute = ReturnType<Entry["withCaptures"]>
export type PolicyOperation = Extract<Entry, { options: { policy: WritePolicy } }>["head"]["op"] | "work-v2-item-action"

const readOnlyRoutes = ROUTES.filter(({ method }) => method === "GET").map(({ head }) => head.op)
export const CARRIED_READS: ReadonlySet<WriteRoute["op"]> = new Set([
  ...readOnlyRoutes, "computer-read", "usage", "past", "document", "video",
])

const flatRoutes: ReadonlySet<WriteRoute["op"]> = new Set([
  ...ROUTES.flatMap(({ head, options }) => ("flat" in options ? [head.op] : [])),
  "video", "document", "uncarried", "usage", "work-v2-item-action",
])

type RouteEntry = {
  parts: string[]
  head: { op: string; word: CarriedWord }
  options: RouteOptions<string>
  withCaptures: (fields: Record<string, string>) => TableRoute
}
const policies = new Map<CarriedWord, WritePolicy>()
const exactRoutes = new Map<string, RouteEntry>()
const patternRoutes = new Map<string, RouteEntry[]>()
for (const { method: methods, ...entry } of ROUTES) {
  if ("policy" in entry.options) policies.set(entry.head.word, entry.options.policy)
  for (const method of methods.split("|")) {
    if (entry.parts.some((part) => part.startsWith(":"))) {
      const index = method + " " + entry.parts[0]
      const alternatives = patternRoutes.get(index) ?? []
      alternatives.push(entry)
      patternRoutes.set(index, alternatives)
    } else {
      exactRoutes.set(method + " " + entry.parts.join("/"), entry)
    }
  }
}

export function writePolicy(word: CarriedWord): WritePolicy | undefined {
  return policies.get(word) ?? (isWorkV2ItemActionWord(word) ? { ...workItemPolicy, fields: ["id"] } : undefined)
}

function accepts(value: string, constraint: Constraint | undefined): boolean {
  if (!constraint) return true
  if (constraint instanceof RegExp) return constraint.test(value)
  return typeof constraint === "function" ? constraint(value) : constraint.includes(value)
}

function patternFields(entry: RouteEntry, segments: string[]): Record<string, string> | null {
  if (entry.parts.length !== segments.length) return null
  const fields = { ...entry.options.defaults }
  const checks = entry.options.checks as Record<string, Constraint> | undefined
  for (const [index, part] of entry.parts.entries()) {
    const value = segments[index]
    if (part.startsWith(":")) {
      const key = part.slice(1)
      if (!value || !accepts(value, checks?.[key])) return null
      fields[key] = value
    } else if (value !== part) return null
  }
  return fields
}

function matchTable(method: string, segments: string[]): TableRoute | null {
  const exact = segments.every((segment) => !segment.includes("/"))
    ? exactRoutes.get(method + " " + segments.join("/")) : undefined
  if (exact) return exact.head as TableRoute
  for (const entry of patternRoutes.get(method + " " + segments[0]) ?? []) {
    const captures = patternFields(entry, segments)
    if (captures) return entry.withCaptures(captures)
  }
  return null
}

function matchDocument(session: string, tail: string[]): WriteRoute | null {
  const [scope, first] = tail
  if (scope !== "project" && scope !== "task") return null
  const task = scope === "task" ? first : ""
  const parts = tail.slice(scope === "task" ? 2 : 1)
  if ((scope === "task" && !task) || !parts.length || !parts.every(Boolean)) return null
  const path = parts.join("/")
  const target = { session, scope, task, path } as const
  return /\.mp4$/i.test(path) ? { ...target, op: "video", word: "video" } : { ...target, op: "document", word: "document" }
}

function matchPostPlaceRoute(segments: string[]): WriteRoute | null {
  const [, a, b] = segments
  if (!a || (b !== "start" && b !== "resume")) return null
  const n = segments.length
  let persona = ""
  let rest = segments
  if (n >= 6 && segments[n - 2] === "as" && (b === "start" && n <= 7 || b === "resume" && n === 7)) {
    persona = segments[n - 1]
    rest = segments.slice(0, n - 2)
  }
  const [, , , assistant, tail] = rest
  if (b === "start" && rest.length <= 5) {
    return { op: "start", word: "start", place: a, assistant: assistant ?? "", model: tail ?? "", persona }
  }
  if (b === "resume" && rest.length === 4 && assistant) {
    return { op: "resume", word: "resume", place: a, assistant: "", past: assistant, persona }
  }
  if (b === "resume" && rest.length === 5 && assistant && tail) {
    return { op: "resume", word: "resume", place: a, assistant, past: tail, persona }
  }
  return null
}

/** Parse the console path without letting a captured ID introduce a route segment. */
export function writeRoute(method: string, path: string): WriteRoute | null {
  const segments = decodedRelayPath(path)
  if (!segments) return null
  const route = matchTable(method, segments)
  if (route) return route
  const [head, id, sub, tail] = segments
  if (head === "sessions") {
    if (!id) return null
    if (method === "GET" && sub === "documents") return matchDocument(id, segments.slice(3))
    if (method === "POST" && activeSession(id) && sub === "rename" && segments.length === 3) {
      return { op: "uncarried", word: "title", session: id }
    }
    return null
  }
  if (head === "places") {
    if (method === "POST") return matchPostPlaceRoute(segments)
    if (method === "GET" && id && sub === "sessions" && segments.length <= 4) {
      return { op: "past", word: "past-sessions", place: id, assistant: tail ?? "" }
    }
  }
  if (method === "POST" && head === "work" && id === "v2" && sub === "items" && tail && segments[4] && segments.length === 5) {
    return matchWorkV2ItemAction(tail, segments[4])
  }
  if (method === "GET" && head === "usage" && sub && segments.length === 3) {
    const word = USAGE_WORD.get(id)
    return word ? { op: "usage", word, id: sub } : null
  }
  return method === "GET" || method === "POST" ? computerRoute(method, path) : null
}

export type Spelling = "flat" | "nested" | "computer"

/** The refusal envelope spelling each route's console reader parses. */
export function spellingOf(route: WriteRoute): Spelling {
  return flatRoutes.has(route.op) ? "flat" : "nested"
}

import type { CarriedWord } from "./carry.js"
import { CARRIED } from "./carry.ts"
import type { CloudFailureLike } from "./cloud-client-contract.js"
import { matchWorkV2ItemAction, type WorkV2ItemActionRoute } from "./relay-work-write.ts"

/** Ties a route's Cloud command word to the generated CARRIED vocabulary at compile time. */
type Carried<K extends CarriedWord> = K

export type ComputerWord = Extract<CarriedWord, `computer-${string}`>
export type ComputerRoute = { op: "computer-read"; word: ComputerWord } | { op: "computer-write"; word: ComputerWord }

export const COMPUTER_ROUTES = new Map<string, ComputerWord>(Object.entries(CARRIED).flatMap(([word, route]) =>
  word.startsWith("computer-") ? [[route, word as ComputerWord] as const] : []))

// The daemon allows three minutes for installation. Leave time for its relay reply.
export const COMPUTER_INSTALL_REPLY_TIMEOUT_MS = 190_000

export type WriteRoute =
  | ComputerRoute
  | StaticRoute
  | { op: "native-terminal-screen"; word: Carried<"native-terminal-screen">; session: string }
  | { op: "native-terminal-input"; word: Carried<"native-terminal-input">; session: string }
  | { op: "project-codegraph-build"; word: Carried<"project-codegraph-build">; project: string }
  | { op: "session-codegraph-build"; word: Carried<"session-codegraph-build">; session: string }
  | { op: "project-memory-write"; word: Carried<"project-memory-restore" | "project-memory-review">; project: string; entry: string }
  | { op: "project-file-save"; word: Carried<"project-file-save">; project: string; file: string }
  | { op: "project-ops-write"; word: Carried<"project-ops-create" | "project-ops-update" | "project-ops-delete" | "project-ops-resolve-request">; project: string; id: string }
  | { op: "project-antigravity-consent-change"; word: Carried<"project-antigravity-consent-change">; project: string }
  | { op: "project-unify-apply"; word: Carried<"project-unify-apply">; project: string }
  | { op: "send"; word: Carried<"send">; session: string }
  | { op: "session-receipt"; word: Carried<"session-receipt">; session: string; request: string }
  | { op: "info"; word: Carried<"info">; session: string }
  | { op: "skills"; word: Carried<"skills">; session: string }
  | { op: "git"; word: Carried<"git">; session: string }
  | { op: "outputs"; word: Carried<"outputs">; session: string }
  | { op: "output-file"; word: Carried<"output-file">; session: string; id: string }
  | { op: "git-diff"; word: Carried<"git-diff">; session: string }
  | { op: "screen"; word: Carried<"screen">; session: string }
  | { op: "documents"; word: Carried<"documents">; session: string }
  | { op: "video"; word: Carried<"video">; session: string; scope: "project" | "task"; task: string; path: string }
  | { op: "document"; word: Carried<"document">; session: string; scope: "project" | "task"; task: string; path: string }
  | { op: "answer"; word: Carried<"answer">; session: string }
  | { op: "end"; word: Carried<"end">; session: string }
  | { op: "focus"; word: Carried<"focus">; session: string }
  | { op: "smart-title"; word: Carried<"smart-title">; session: string }
  | { op: "title"; word: Carried<"title">; session: string }
  | { op: "codegraph-guidance"; word: Carried<"codegraph-guidance">; session: string }
  | { op: "interrupt"; word: Carried<"interrupt">; session: string }
  | { op: "start"; word: Carried<"start">; place: string; assistant: string; model: string; persona: string }
  | { op: "resume"; word: Carried<"resume">; place: string; assistant: string; past: string; persona: string }
  | { op: "past"; word: Carried<"past-sessions">; place: string; assistant: string }
  | { op: "image"; word: Carried<"image">; artifact: string }
  | { op: "work-v2-image"; word: Carried<"work.v2.image">; artifact: string }
  | { op: "usage"; word: Carried<"usage.session" | "usage.task" | "usage.item">; id: string }
  | { op: "issue-sync-retry"; word: Carried<"issue-sync.retry">; id: string }
  | { op: "archive"; word: Carried<"archive-session">; session: string }
  | { op: "schedule-update"; word: Carried<"schedule-update">; schedule: string }
  | { op: "schedule-delete"; word: Carried<"schedule-delete">; schedule: string }
  | { op: "schedule-run"; word: Carried<"schedule-run">; schedule: string }
  | { op: "snippet-update"; word: Carried<"snippet-update">; snippet: string }
  | { op: "snippet-delete"; word: Carried<"snippet-delete">; snippet: string }
  | { op: "worktree-refresh"; word: Carried<"project-worktree-lifecycle-refresh">; project: string }
  | { op: "worktree-remove"; word: Carried<"project-worktree-remove">; project: string; worktree: string }
  | { op: "work-v2-create"; word: Carried<"work.v2.create"> }
  | { op: "work-decision-answer"; word: Carried<"work.decision-answer">; id: string }
  | { op: "work-decision-dismiss"; word: Carried<"work.decision-dismiss">; id: string }
  | { op: "work-v2-edit"; word: Carried<"work.v2.edit">; id: string }
  | WorkV2ItemActionRoute
  | { op: "work-v2-image-delete"; word: Carried<"work.v2.image-delete">; id: string; image: string }
  | { op: "work-v2-proposal-resolve"; word: Carried<"work.v2.proposal-resolve">; id: string; decision: "accept" | "reject" }
  | { op: "work-v2-todo-create"; word: Carried<"work.v2.todo-create">; terminal: string }
  | { op: "work-v2-todo-image-create"; word: Carried<"work.v2.todo-image-create">; terminal: string; id: string }
  | { op: "work-v2-todo-action"; word: Carried<"work.v2.todo-action">; terminal: string; id: string; action: "send" | "complete" | "reopen" | "delete" | "edit" }
  | { op: "work-v2-human-intervention-action"; word: Carried<"work.v2.human-intervention-action">; terminal: string; id: string; action: "read" | "resolve" | "reopen" | "handoff" }
  | { op: "uncarried"; word: string; session?: string }

export function computerRoute(method: "GET" | "POST", path: string): ComputerRoute | null {
  const word = COMPUTER_ROUTES.get(`${method} ${path}`)
  return word ? { op: method === "GET" ? "computer-read" : "computer-write", word } : null
}

const USAGE_WORD = new Map<string, Carried<"usage.session" | "usage.task" | "usage.item">>([
  ["sessions", "usage.session"],
  ["tasks", "usage.task"],
  ["items", "usage.item"],
])

const NO_CLOUD_WORD = new Map<string, string>([
  ["rename", "title"],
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

type StaticSpec = readonly [path: string, word: CarriedWord, operation?: string]

type StaticRouteOf<T extends StaticSpec> =
  T extends readonly [string, infer W extends CarriedWord, infer O extends string] ? { op: O; word: W }
    : T extends readonly [string, infer W extends CarriedWord] ? { op: W; word: W } : never

function staticRoutes<const T extends readonly StaticSpec[]>(entries: T): ReadonlyMap<string, StaticRouteOf<T[number]>> {
  return new Map(entries.map(([path, word, op]) => [path, { op: op ?? word, word } as StaticRouteOf<T[number]>]))
}

type StaticRoute = NonNullable<ReturnType<typeof STATIC_GET_ROUTES.get> | ReturnType<typeof STATIC_POST_ROUTES.get>
  | ReturnType<typeof STATIC_PUT_ROUTES.get> | ReturnType<typeof STATIC_DELETE_ROUTES.get>>

const STATIC_GET_ROUTES = staticRoutes([
  ["voice/source", "voice", "voice-source"],
  ["usage/overview", "usage.overview", "usage-overview"],
  ["usage/compare-compaction", "usage.compare-compaction", "usage-compare"],
  ["usage/compare-handoff", "usage.compare-handoff", "usage-compare"],
  ["usage/work-units", "usage.work-units", "usage-compare"],
  ["usage/work-samples", "usage.work-samples", "usage-work-samples"],
  ["doctor", "doctor"],
  ["provider-quotas", "provider-quotas"],
  ["provider-quotas/refresh", "provider-quotas-refresh"],
  ["browser/status", "chrome-tab-status"],
  ["browser/screenshot", "chrome-tab-screenshot"],
  ["browser/activity", "chrome-tab-activity"],
  ["browser/settings", "chrome-settings"],
  ["browser/audit", "chrome-audit"],
  ["browser/setup", "chrome-setup"],
  ["capacity", "capacity"],
  ["settings/default-models", "default-models"],
  ["settings/voice", "voice-settings"],
  ["settings/copilot", "copilot-settings"],
  ["notification-rules", "notification-rules"],
  ["settings/work-gates", "work-gate-settings"],
  ["settings/workflow", "workflow-settings"],
  ["settings/integrations", "integration-settings"],
  ["integrations/github", "github-connection", "issue-tracker-read"],
  ["integrations/jira", "jira-connection", "issue-tracker-read"],
  ["integrations/jira/projects", "jira-projects", "issue-tracker-read"],
  ["settings/notifications", "notification-settings"],
  ["sessions/restorable", "restorable-sessions", "restorable"],
  ["sessions/archived", "archived-sessions", "archived"],
  ["voice/copilot-work", "copilot-work"],
  ["api-performance", "api-performance"],
  ["refusal-stats", "refusal-stats"],
  ["machine/usage", "machine-usage", "machine-read"],
  ["model-catalog", "model-catalog", "machine-read"],
  ["update", "update"],
  ["update/fresh", "update-fresh"],
  ["places", "places"],
])

const STATIC_POST_ROUTES = staticRoutes([
  ["project-folders", "project-folder-create"],
  ["places", "project-add"],
  ["tool-library", "tools.save", "tool-library-write"],
  ["tool-library/prepare", "tools.prepare", "tool-library-write"],
  ["integrations/github/device", "github-connect", "issue-tracker-write"],
  ["integrations/jira", "jira-connect", "issue-tracker-write"],
  ["squad/catalog", "squad.catalog.update", "squad-write"],
  ["squad/role-draft", "squad.role-draft", "squad-write"],
  ["squad-packages/preview", "squad.packages.preview", "squad-package"],
  ["squad-packages/adopt", "squad.packages.adopt", "squad-package"],
  ["squad-packages/export", "squad.packages.export", "squad-package"],
  ["settings/default-models", "default-models-update"],
  ["settings/voice", "voice-settings-update"],
  ["settings/copilot", "copilot-settings-update"],
  ["voice/copilot-session", "copilot-session"],
  ["voice/preview", "voice-preview"],
  ["voice/live-transcription", "voice-live-transcription"],
  ["voice/copilot-live", "copilot-live"],
  ["voice/copilot-briefing", "copilot-briefing"],
  ["voice/copilot-decide", "copilot-decide"],
  ["voice/copilot-question", "copilot-question"],
  ["voice/copilot-recap", "copilot-recap"],
  ["voice/copilot-work", "copilot-work-update"],
  ["voice/copilot-journal", "copilot-journal"],
  ["notification-rules", "notification-rules-update"],
  ["update/apply", "update-apply"],
  ["settings/work-gates", "work-gate-settings-update"],
  ["settings/workflow", "workflow-settings-update"],
  ["settings/integrations", "integration-settings-update"],
  ["browser/person", "chrome-tab-input"],
  ["browser/control", "chrome-tab-control"],
  ["browser/mute", "chrome-tab-mute"],
  ["browser/open", "chrome-tab-open"],
  ["browser/settings", "chrome-settings-update"],
  ["browser/stop", "chrome-stop"],
  ["browser/reminder", "chrome-remind"],
  ["browser/prepare", "chrome-prepare"],
  ["browser/launch", "chrome-launch"],
  ["settings/notifications", "notification-settings-update"],
  ["board", "board-command"],
  ["project-sync/mirror", "project-mirror-apply"],
  ["snippets", "snippet-create"],
  ["snippets/order", "snippet-order"],
  ["orchestrator/schedules", "schedule-create"],
  ["sessions/restorable/restore", "restore-sessions", "restore"],
  ["sessions/restorable/dismiss", "dismiss-restorable", "restore"],
  ["sessions/archived/restore", "restore-archived"],
  ["sessions/archived/forget", "forget-archived"],
  ["voice", "voice"],
  ["intents", "intents"],
  ["push/subscribe", "push-subscribe"],
  ["push/unsubscribe", "push-unsubscribe"],
  ["push/test", "push-test"],
])

const STATIC_PUT_ROUTES = staticRoutes([
  ["squad/settings", "squad.settings.update", "squad-write"],
  ["squad/motion", "squad.motion.update", "squad-write"],
])

const STATIC_DELETE_ROUTES = staticRoutes([
  ["integrations/github", "github-disconnect", "issue-tracker-write"],
  ["integrations/jira", "jira-disconnect", "issue-tracker-write"],
  ["places", "project-hide"],
  ["project-sync/mirror", "project-mirror-detach"],
])

const STATIC_ROUTES: ReadonlyMap<string, ReadonlyMap<string, StaticRoute>> = new Map<string, ReadonlyMap<string, StaticRoute>>([
  ["GET", STATIC_GET_ROUTES], ["POST", STATIC_POST_ROUTES],
  ["PUT", STATIC_PUT_ROUTES], ["DELETE", STATIC_DELETE_ROUTES],
])

export const CARRIED_READS: ReadonlySet<WriteRoute["op"]> = new Set<WriteRoute["op"]>([
  ...Array.from(STATIC_GET_ROUTES.values(), (route) => route.op),
  "computer-read",
  "native-terminal-screen",
  "work-v2-image",
  "usage",
  "past",
  "image",
  "info",
  "skills",
  "git",
  "git-diff",
  "outputs",
  "output-file",
  "screen",
  "documents",
  "document",
  "video",
  "session-receipt",
])

// Match literals against decoded segments, never against joined captures:
// an encoded slash in an ID cannot turn it into another route.
type Pattern = readonly [method: string, path: string, build: (captures: string[]) => WriteRoute | null]

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
const TODO_ACTIONS = ["send", "complete", "reopen", "delete", "edit"] as const
const INTERVENTION_ACTIONS = ["read", "resolve", "reopen", "handoff"] as const

function member<const T extends string>(values: readonly T[], value: string): value is T {
  return values.some((entry) => entry === value)
}

const PATTERNS: readonly Pattern[] = [
  ["GET", "sessions/:session/cloud-receipts/:request", ([session, request]) => ({ op: "session-receipt", word: "session-receipt", session, request })],
  ["GET", "sessions/:session/outputs/:id", ([session, id]) => ({ op: "output-file", word: "output-file", session, id })],
  ["GET", "sessions/:session/git/diff", ([session]) => ({ op: "git-diff", word: "git-diff", session })],
  ["GET", "work/v2/images/:artifact", ([artifact]) => ({ op: "work-v2-image", word: "work.v2.image", artifact })],
  ["GET", "usage/:category/:id", ([category, id]) => {
    const word = USAGE_WORD.get(category)
    return word ? { op: "usage", word, id } : null
  }],
  ["GET", "artifacts/images/:artifact", ([artifact]) => ({ op: "image", word: "image", artifact })],
  ["POST", "projects/:project/memory/:entry/:action", ([project, entry, action]) => {
    if (!/^[a-z0-9-]{1,64}$/u.test(entry) || (action !== "restore" && action !== "review")) return null
    return { op: "project-memory-write", word: action === "restore" ? "project-memory-restore" : "project-memory-review", project, entry }
  }],
  ["PUT", "projects/:project/files/:file", ([project, file]) => /^[0-9a-f]{32}$/.test(file)
    ? { op: "project-file-save", word: "project-file-save", project, file } : null],
  ["POST", "projects/:project/ops", ([project]) => ({ op: "project-ops-write", word: "project-ops-create", project, id: "" })],
  ["PATCH", "projects/:project/ops/:id", ([project, id]) => ({ op: "project-ops-write", word: "project-ops-update", project, id })],
  ["DELETE", "projects/:project/ops/:id", ([project, id]) => ({ op: "project-ops-write", word: "project-ops-delete", project, id })],
  ["POST", "projects/:project/ops/:id/resolve-request", ([project, id]) => ({ op: "project-ops-write", word: "project-ops-resolve-request", project, id })],
  ["POST", "projects/:project/antigravity-consent", ([project]) => ({ op: "project-antigravity-consent-change", word: "project-antigravity-consent-change", project })],
  ["POST", "projects/:project/codegraph", ([project]) => ({ op: "project-codegraph-build", word: "project-codegraph-build", project })],
  ["POST", "projects/:project/unify", ([project]) => ({ op: "project-unify-apply", word: "project-unify-apply", project })],
  ["DELETE", "projects/:project/worktrees/:worktree", ([project, worktree]) => /^wt-[0-9a-f]{24}$/.test(worktree)
    ? { op: "worktree-remove", word: "project-worktree-remove", project, worktree } : null],
  ["POST", "projects/:project/worktrees/refresh", ([project]) => ({ op: "worktree-refresh", word: "project-worktree-lifecycle-refresh", project })],
  ["PATCH|PUT", "orchestrator/schedules/:schedule", ([schedule]) => ({ op: "schedule-update", word: "schedule-update", schedule })],
  ["DELETE", "orchestrator/schedules/:schedule", ([schedule]) => ({ op: "schedule-delete", word: "schedule-delete", schedule })],
  ["POST", "orchestrator/schedules/:schedule/run", ([schedule]) => ({ op: "schedule-run", word: "schedule-run", schedule })],
  ["PATCH|PUT", "snippets/:snippet", ([snippet]) => snippet !== "order" ? { op: "snippet-update", word: "snippet-update", snippet } : null],
  ["DELETE", "snippets/:snippet", ([snippet]) => snippet !== "order" ? { op: "snippet-delete", word: "snippet-delete", snippet } : null],
  ["DELETE", "work/v2/items/:id/images/:image", ([id, image]) => ({ op: "work-v2-image-delete", word: "work.v2.image-delete", id, image })],
  ["PATCH", "work/v2/items/:id", ([id]) => ({ op: "work-v2-edit", word: "work.v2.edit", id })],
  ["POST", "work/decisions/:id", ([id]) => UUID_RE.test(id) ? { op: "work-decision-answer", word: "work.decision-answer", id } : null],
  ["POST", "work/decisions/:id/dismiss", ([id]) => UUID_RE.test(id) ? { op: "work-decision-dismiss", word: "work.decision-dismiss", id } : null],
  ["POST", "work/v2/items", () => ({ op: "work-v2-create", word: "work.v2.create" })],
  ["POST", "work/v2/items/:id/:action", ([id, action]) => matchWorkV2ItemAction(id, action)],
  ["POST", "work/v2/proposals/:id/:decision", ([id, decision]) => member(["accept", "reject"], decision)
    ? { op: "work-v2-proposal-resolve", word: "work.v2.proposal-resolve", id, decision } : null],
  ["POST", "work/v2/session-todos/:terminal", ([terminal]) => ({ op: "work-v2-todo-create", word: "work.v2.todo-create", terminal })],
  ["POST", "work/v2/session-todos/:terminal/:id/images", ([terminal, id]) => ({ op: "work-v2-todo-image-create", word: "work.v2.todo-image-create", terminal, id })],
  ["POST", "work/v2/session-todos/:terminal/:id/:action", ([terminal, id, action]) => member(TODO_ACTIONS, action)
    ? { op: "work-v2-todo-action", word: "work.v2.todo-action", terminal, id, action } : null],
  ["POST", "work/v2/human-interventions/:terminal/:id/:action", ([terminal, id, action]) => member(INTERVENTION_ACTIONS, action)
    ? { op: "work-v2-human-intervention-action", word: "work.v2.human-intervention-action", terminal, id, action } : null],
  ["POST", "issue-sync/:id/retry", ([id]) => ({ op: "issue-sync-retry", word: "issue-sync.retry", id })],
  ["POST", "sessions/:session/codegraph", ([session]) => ({ op: "session-codegraph-build", word: "session-codegraph-build", session })],
]

const METHODS = new Map<string, { parts: string[]; build: Pattern[2] }[]>()
for (const [methods, pattern, build] of PATTERNS) {
  const parts = pattern.split("/")
  for (const method of methods.split("|")) {
    const routes = METHODS.get(method) ?? []
    routes.push({ parts, build })
    METHODS.set(method, routes)
  }
}

function matchPattern(method: string, segments: string[]): WriteRoute | null {
  for (const { parts, build } of METHODS.get(method) ?? []) {
    if (parts.length !== segments.length) continue
    if (!parts.every((part, i) => part.startsWith(":") ? !!segments[i] : part === segments[i])) continue
    return build(segments.filter((_, i) => parts[i].startsWith(":")))
  }
  return null
}

const SESSION_GET = staticRoutes([
  ["info", "info"], ["skills", "skills"], ["outputs", "outputs"], ["git", "git"],
  ["native-terminal", "native-terminal-screen"], ["screen", "screen"], ["documents", "documents"],
])
const SESSION_POST = staticRoutes([
  ["native-terminal", "native-terminal-input"], ["send", "send"], ["key", "answer"], ["close", "end"],
  ["archive", "archive-session", "archive"], ["focus", "focus"], ["smart-title", "smart-title"],
  ["title", "title"], ["codegraph-guidance", "codegraph-guidance"], ["interrupt", "interrupt"],
])

function matchSession(method: string, segments: string[]): WriteRoute | null {
  const [, session, sub] = segments
  if (!session || !sub) return null
  if (method === "GET") {
    if (segments.length === 3) {
      const route = SESSION_GET.get(sub)
      return route ? { ...route, session } : null
    }
    return sub === "documents" ? matchDocument(session, segments.slice(3)) : null
  }
  if (method !== "POST" || segments.length !== 3 || session === "restorable" || session === "archived") return null
  const route = SESSION_POST.get(sub)
  if (route) return { ...route, session }
  const word = NO_CLOUD_WORD.get(sub)
  return word ? { op: "uncarried", word, session } : null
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

/** Parse the console path without allowing an escaped slash to create another route segment. */
export function writeRoute(method: string, path: string): WriteRoute | null {
  const parts = path.split("/").slice(1)
  if (parts[0] !== "v1") return null
  let segments: string[]
  try {
    segments = parts.slice(1).map((part) => decodeURIComponent(part))
  } catch {
    return null
  }
  const exact = STATIC_ROUTES.get(method)
  const fixed = segments.every((part) => !part.includes("/")) ? exact?.get(segments.join("/")) : undefined
  if (fixed) return fixed
  const match = matchPattern(method, segments)
  if (match) return match
  const [head, place, action, assistant] = segments
  if (head === "sessions") return matchSession(method, segments)
  if (head === "places") {
    if (method === "POST") return matchPostPlaceRoute(segments)
    if (method === "GET" && place && action === "sessions" && segments.length <= 4) {
      return { op: "past", word: "past-sessions", place, assistant: assistant ?? "" }
    }
  }
  return method === "GET" || method === "POST" ? computerRoute(method, path) : null
}

export type Spelling = "flat" | "nested" | "computer"

const FLAT_SPELLING_OPS: ReadonlySet<WriteRoute["op"]> = new Set<WriteRoute["op"]>([
  "native-terminal-screen", "native-terminal-input", "send", "codegraph-guidance", "answer", "end",
  "archive", "focus", "smart-title", "title", "interrupt", "info", "skills", "git", "git-diff",
  "outputs", "output-file", "screen", "video", "document", "documents", "uncarried",
  "chrome-tab-status", "chrome-tab-screenshot", "chrome-tab-activity", "chrome-tab-input",
  "chrome-tab-control", "chrome-tab-mute", "chrome-tab-open", "chrome-settings",
  "chrome-settings-update", "chrome-remind", "chrome-stop", "chrome-audit", "chrome-setup",
  "chrome-launch", "chrome-prepare",
  "snippet-create", "snippet-update", "snippet-delete", "snippet-order",
  "worktree-refresh", "worktree-remove", "default-models", "default-models-update",
  "voice-settings", "voice-settings-update", "copilot-settings", "copilot-settings-update",
  "copilot-session", "copilot-live", "voice-preview", "voice-live-transcription",
  "copilot-briefing", "copilot-decide", "copilot-question", "copilot-recap",
  "copilot-work", "copilot-work-update", "copilot-journal",
  "notification-rules", "notification-rules-update", "work-gate-settings",
  "integration-settings", "workflow-settings", "work-gate-settings-update",
  "integration-settings-update", "workflow-settings-update",
  "issue-tracker-read", "issue-tracker-write", "issue-sync-retry",
  "notification-settings", "notification-settings-update",
  "tool-library-write", "squad-write", "squad-package", "board-command",
  "project-hide", "project-add", "project-folder-create", "project-file-save",
  "project-memory-write", "project-ops-write", "project-codegraph-build",
  "session-codegraph-build", "project-antigravity-consent-change",
  "project-unify-apply", "project-mirror-apply", "project-mirror-detach",
  "update-apply",
  "work-v2-create", "work-v2-edit", "work-v2-item-action", "work-v2-image-delete",
  "work-v2-proposal-resolve", "work-v2-todo-create", "work-v2-todo-image-create",
  "work-v2-todo-action",
  "usage", "usage-compare", "usage-overview", "usage-work-samples",
  "restorable", "restore", "archived", "restore-archived", "forget-archived",
])

/** The refusal envelope spelling each route's console reader parses. */
export function spellingOf(route: WriteRoute): Spelling {
  return FLAT_SPELLING_OPS.has(route.op) ? "flat" : "nested"
}

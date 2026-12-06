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
  | { op: "tool-library-write"; word: Carried<"tools.save" | "tools.prepare"> }
  | { op: "native-terminal-screen"; word: Carried<"native-terminal-screen">; session: string }
  | { op: "native-terminal-input"; word: Carried<"native-terminal-input">; session: string }
  | { op: "project-codegraph-build"; word: Carried<"project-codegraph-build">; project: string }
  | { op: "session-codegraph-build"; word: Carried<"session-codegraph-build">; session: string }
  | { op: "squad-write"; word: Carried<"squad.settings.update" | "squad.motion.update" | "squad.catalog.update" | "squad.role-draft"> }
  | { op: "squad-package"; word: Carried<"squad.packages.preview" | "squad.packages.adopt" | "squad.packages.export"> }
  | { op: "project-hide"; word: Carried<"project-hide"> }
  | { op: "project-add"; word: Carried<"project-add"> }
  | { op: "project-folder-create"; word: Carried<"project-folder-create"> }
  | { op: "project-memory-write"; word: Carried<"project-memory-restore" | "project-memory-review">; project: string; entry: string }
  | { op: "project-file-save"; word: Carried<"project-file-save">; project: string; file: string }
  | { op: "project-ops-write"; word: Carried<"project-ops-create" | "project-ops-update" | "project-ops-delete" | "project-ops-resolve-request">; project: string; id: string }
  | { op: "project-antigravity-consent-change"; word: Carried<"project-antigravity-consent-change">; project: string }
  | { op: "project-unify-apply"; word: Carried<"project-unify-apply">; project: string }
  | { op: "project-mirror-apply"; word: Carried<"project-mirror-apply"> }
  | { op: "project-mirror-detach"; word: Carried<"project-mirror-detach"> }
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
  | { op: "voice"; word: Carried<"voice"> }
  | { op: "voice-source"; word: Carried<"voice"> }
  | { op: "intents"; word: Carried<"intents"> }
  | { op: "places"; word: Carried<"places"> }
  | { op: "past"; word: Carried<"past-sessions">; place: string; assistant: string }
  | { op: "image"; word: Carried<"image">; artifact: string }
  | { op: "work-v2-image"; word: Carried<"work.v2.image">; artifact: string }
  | { op: "usage"; word: Carried<"usage.session" | "usage.task" | "usage.item">; id: string }
  | { op: "usage-compare"; word: Carried<"usage.compare-compaction" | "usage.compare-handoff" | "usage.work-units"> }
  | { op: "usage-overview"; word: Carried<"usage.overview"> }
  | { op: "usage-work-samples"; word: Carried<"usage.work-samples"> }
  | { op: "capacity"; word: Carried<"capacity"> }
  | { op: "provider-quotas"; word: Carried<"provider-quotas"> }
  | { op: "provider-quotas-refresh"; word: Carried<"provider-quotas-refresh"> }
  | { op: "chrome-tab-status"; word: Carried<"chrome-tab-status"> }
  | { op: "chrome-tab-activity"; word: Carried<"chrome-tab-activity"> }
  | { op: "chrome-tab-screenshot"; word: Carried<"chrome-tab-screenshot"> }
  | { op: "chrome-tab-input"; word: Carried<"chrome-tab-input"> }
  | { op: "chrome-tab-control"; word: Carried<"chrome-tab-control"> }
  | { op: "chrome-tab-mute"; word: Carried<"chrome-tab-mute"> }
  | { op: "chrome-tab-open"; word: Carried<"chrome-tab-open"> }
  | { op: "chrome-settings"; word: Carried<"chrome-settings"> }
  | { op: "chrome-settings-update"; word: Carried<"chrome-settings-update"> }
  | { op: "chrome-stop"; word: Carried<"chrome-stop"> }
  | { op: "chrome-audit"; word: Carried<"chrome-audit"> }
  | { op: "chrome-setup"; word: Carried<"chrome-setup"> }
  | { op: "chrome-remind"; word: Carried<"chrome-remind"> }
  | { op: "chrome-launch"; word: Carried<"chrome-launch"> }
  | { op: "chrome-prepare"; word: Carried<"chrome-prepare"> }
  | { op: "doctor"; word: Carried<"doctor"> }
  | { op: "default-models"; word: Carried<"default-models"> }
  | { op: "default-models-update"; word: Carried<"default-models-update"> }
  | { op: "voice-settings"; word: Carried<"voice-settings"> }
  | { op: "voice-settings-update"; word: Carried<"voice-settings-update"> }
  | { op: "copilot-settings"; word: Carried<"copilot-settings"> }
  | { op: "copilot-settings-update"; word: Carried<"copilot-settings-update"> }
  | { op: "copilot-session"; word: Carried<"copilot-session"> }
  | { op: "copilot-live"; word: Carried<"copilot-live"> }
  | { op: "voice-preview"; word: Carried<"voice-preview"> }
  | { op: "voice-live-transcription"; word: Carried<"voice-live-transcription"> }
  | { op: "copilot-briefing"; word: Carried<"copilot-briefing"> }
  | { op: "copilot-decide"; word: Carried<"copilot-decide"> }
  | { op: "copilot-recap"; word: Carried<"copilot-recap"> }
  | { op: "copilot-question"; word: Carried<"copilot-question"> }
  | { op: "copilot-journal"; word: Carried<"copilot-journal"> }
  | { op: "copilot-work"; word: Carried<"copilot-work"> }
  | { op: "copilot-work-update"; word: Carried<"copilot-work-update"> }
  | { op: "notification-rules"; word: Carried<"notification-rules"> }
  | { op: "notification-rules-update"; word: Carried<"notification-rules-update"> }
  | { op: "work-gate-settings"; word: Carried<"work-gate-settings"> }
  | { op: "workflow-settings"; word: Carried<"workflow-settings"> }
  | { op: "integration-settings"; word: Carried<"integration-settings"> }
  | { op: "work-gate-settings-update"; word: Carried<"work-gate-settings-update"> }
  | { op: "workflow-settings-update"; word: Carried<"workflow-settings-update"> }
  | { op: "integration-settings-update"; word: Carried<"integration-settings-update"> }
  | { op: "issue-tracker-read"; word: Carried<"github-connection" | "jira-connection" | "jira-projects"> }
  | { op: "issue-tracker-write"; word: Carried<"github-connect" | "github-disconnect" | "jira-connect" | "jira-disconnect"> }
  | { op: "issue-sync-retry"; word: Carried<"issue-sync.retry">; id: string }
  | { op: "notification-settings"; word: Carried<"notification-settings"> }
  | { op: "notification-settings-update"; word: Carried<"notification-settings-update"> }
  | { op: "board-command"; word: Carried<"board-command"> }
  | { op: "machine-read"; word: Carried<"machine-usage" | "model-catalog"> }
  | { op: "api-performance"; word: Carried<"api-performance"> }
  | { op: "refusal-stats"; word: Carried<"refusal-stats"> }
  | { op: "update"; word: Carried<"update"> }
  | { op: "update-fresh"; word: Carried<"update-fresh"> }
  | { op: "update-apply"; word: Carried<"update-apply"> }
  | { op: "restorable"; word: Carried<"restorable-sessions"> }
  | { op: "restore"; word: Carried<"restore-sessions" | "dismiss-restorable"> }
  | { op: "archive"; word: Carried<"archive-session">; session: string }
  | { op: "archived"; word: Carried<"archived-sessions"> }
  | { op: "restore-archived"; word: Carried<"restore-archived"> }
  | { op: "forget-archived"; word: Carried<"forget-archived"> }
  | { op: "push-subscribe"; word: Carried<"push-subscribe"> }
  | { op: "push-unsubscribe"; word: Carried<"push-unsubscribe"> }
  | { op: "push-test"; word: Carried<"push-test"> }
  | { op: "schedule-create"; word: Carried<"schedule-create"> }
  | { op: "schedule-update"; word: Carried<"schedule-update">; schedule: string }
  | { op: "schedule-delete"; word: Carried<"schedule-delete">; schedule: string }
  | { op: "schedule-run"; word: Carried<"schedule-run">; schedule: string }
  | { op: "snippet-create"; word: Carried<"snippet-create"> }
  | { op: "snippet-update"; word: Carried<"snippet-update">; snippet: string }
  | { op: "snippet-delete"; word: Carried<"snippet-delete">; snippet: string }
  | { op: "snippet-order"; word: Carried<"snippet-order"> }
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

export const CARRIED_READS: ReadonlySet<WriteRoute["op"]> = new Set<WriteRoute["op"]>([
  "computer-read",
  "native-terminal-screen",
  "voice-source",
  "work-v2-image",
  "usage-compare",
  "usage-overview",
  "usage-work-samples",
  "usage",
  "capacity",
  "provider-quotas",
  "provider-quotas-refresh",
  "chrome-tab-status",
  "chrome-tab-screenshot",
  "chrome-tab-activity",
  "chrome-settings",
  "chrome-audit",
  "chrome-setup",
  "doctor",
  "default-models",
  "voice-settings",
  "copilot-settings",
  "notification-rules",
  "work-gate-settings",
  "workflow-settings",
  "integration-settings",
  "issue-tracker-read",
  "notification-settings",
  "restorable",
  "archived",
  "machine-read",
  "api-performance",
  "refusal-stats",
  "copilot-work",
  "update",
  "update-fresh",
  "places",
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

const STATIC_GET_ROUTES = new Map<string, WriteRoute>([
  ["voice/source", { op: "voice-source", word: "voice" }],
  ["usage/overview", { op: "usage-overview", word: "usage.overview" }],
  ["usage/compare-compaction", { op: "usage-compare", word: "usage.compare-compaction" }],
  ["usage/compare-handoff", { op: "usage-compare", word: "usage.compare-handoff" }],
  ["usage/work-units", { op: "usage-compare", word: "usage.work-units" }],
  ["usage/work-samples", { op: "usage-work-samples", word: "usage.work-samples" }],
  ["doctor", { op: "doctor", word: "doctor" }],
  ["provider-quotas", { op: "provider-quotas", word: "provider-quotas" }],
  ["provider-quotas/refresh", { op: "provider-quotas-refresh", word: "provider-quotas-refresh" }],
  ["browser/status", { op: "chrome-tab-status", word: "chrome-tab-status" }],
  ["browser/screenshot", { op: "chrome-tab-screenshot", word: "chrome-tab-screenshot" }],
  ["browser/activity", { op: "chrome-tab-activity", word: "chrome-tab-activity" }],
  ["browser/settings", { op: "chrome-settings", word: "chrome-settings" }],
  ["browser/audit", { op: "chrome-audit", word: "chrome-audit" }],
  ["browser/setup", { op: "chrome-setup", word: "chrome-setup" }],
  ["capacity", { op: "capacity", word: "capacity" }],
  ["settings/default-models", { op: "default-models", word: "default-models" }],
  ["settings/voice", { op: "voice-settings", word: "voice-settings" }],
  ["settings/copilot", { op: "copilot-settings", word: "copilot-settings" }],
  ["notification-rules", { op: "notification-rules", word: "notification-rules" }],
  ["settings/work-gates", { op: "work-gate-settings", word: "work-gate-settings" }],
  ["settings/workflow", { op: "workflow-settings", word: "workflow-settings" }],
  ["settings/integrations", { op: "integration-settings", word: "integration-settings" }],
  ["integrations/github", { op: "issue-tracker-read", word: "github-connection" }],
  ["integrations/jira", { op: "issue-tracker-read", word: "jira-connection" }],
  ["integrations/jira/projects", { op: "issue-tracker-read", word: "jira-projects" }],
  ["settings/notifications", { op: "notification-settings", word: "notification-settings" }],
  ["sessions/restorable", { op: "restorable", word: "restorable-sessions" }],
  ["sessions/archived", { op: "archived", word: "archived-sessions" }],
  ["voice/copilot-work", { op: "copilot-work", word: "copilot-work" }],
  ["api-performance", { op: "api-performance", word: "api-performance" }],
  ["refusal-stats", { op: "refusal-stats", word: "refusal-stats" }],
  ["machine/usage", { op: "machine-read", word: "machine-usage" }],
  ["model-catalog", { op: "machine-read", word: "model-catalog" }],
  ["update", { op: "update", word: "update" }],
  ["update/fresh", { op: "update-fresh", word: "update-fresh" }],
  ["places", { op: "places", word: "places" }],
])

const STATIC_POST_ROUTES = new Map<string, WriteRoute>([
  ["project-folders", { op: "project-folder-create", word: "project-folder-create" }],
  ["places", { op: "project-add", word: "project-add" }],
  ["tool-library", { op: "tool-library-write", word: "tools.save" }],
  ["tool-library/prepare", { op: "tool-library-write", word: "tools.prepare" }],
  ["integrations/github/device", { op: "issue-tracker-write", word: "github-connect" }],
  ["integrations/jira", { op: "issue-tracker-write", word: "jira-connect" }],
  ["squad/catalog", { op: "squad-write", word: "squad.catalog.update" }],
  ["squad/role-draft", { op: "squad-write", word: "squad.role-draft" }],
  ["squad-packages/preview", { op: "squad-package", word: "squad.packages.preview" }],
  ["squad-packages/adopt", { op: "squad-package", word: "squad.packages.adopt" }],
  ["squad-packages/export", { op: "squad-package", word: "squad.packages.export" }],
  ["settings/default-models", { op: "default-models-update", word: "default-models-update" }],
  ["settings/voice", { op: "voice-settings-update", word: "voice-settings-update" }],
  ["settings/copilot", { op: "copilot-settings-update", word: "copilot-settings-update" }],
  ["voice/copilot-session", { op: "copilot-session", word: "copilot-session" }],
  ["voice/preview", { op: "voice-preview", word: "voice-preview" }],
  ["voice/live-transcription", { op: "voice-live-transcription", word: "voice-live-transcription" }],
  ["voice/copilot-live", { op: "copilot-live", word: "copilot-live" }],
  ["voice/copilot-briefing", { op: "copilot-briefing", word: "copilot-briefing" }],
  ["voice/copilot-decide", { op: "copilot-decide", word: "copilot-decide" }],
  ["voice/copilot-question", { op: "copilot-question", word: "copilot-question" }],
  ["voice/copilot-recap", { op: "copilot-recap", word: "copilot-recap" }],
  ["voice/copilot-work", { op: "copilot-work-update", word: "copilot-work-update" }],
  ["voice/copilot-journal", { op: "copilot-journal", word: "copilot-journal" }],
  ["notification-rules", { op: "notification-rules-update", word: "notification-rules-update" }],
  ["update/apply", { op: "update-apply", word: "update-apply" }],
  ["settings/work-gates", { op: "work-gate-settings-update", word: "work-gate-settings-update" }],
  ["settings/workflow", { op: "workflow-settings-update", word: "workflow-settings-update" }],
  ["settings/integrations", { op: "integration-settings-update", word: "integration-settings-update" }],
  ["browser/person", { op: "chrome-tab-input", word: "chrome-tab-input" }],
  ["browser/control", { op: "chrome-tab-control", word: "chrome-tab-control" }],
  ["browser/mute", { op: "chrome-tab-mute", word: "chrome-tab-mute" }],
  ["browser/open", { op: "chrome-tab-open", word: "chrome-tab-open" }],
  ["browser/settings", { op: "chrome-settings-update", word: "chrome-settings-update" }],
  ["browser/stop", { op: "chrome-stop", word: "chrome-stop" }],
  ["browser/reminder", { op: "chrome-remind", word: "chrome-remind" }],
  ["browser/prepare", { op: "chrome-prepare", word: "chrome-prepare" }],
  ["browser/launch", { op: "chrome-launch", word: "chrome-launch" }],
  ["settings/notifications", { op: "notification-settings-update", word: "notification-settings-update" }],
  ["board", { op: "board-command", word: "board-command" }],
  ["project-sync/mirror", { op: "project-mirror-apply", word: "project-mirror-apply" }],
  ["snippets", { op: "snippet-create", word: "snippet-create" }],
  ["snippets/order", { op: "snippet-order", word: "snippet-order" }],
  ["orchestrator/schedules", { op: "schedule-create", word: "schedule-create" }],
  ["sessions/restorable/restore", { op: "restore", word: "restore-sessions" }],
  ["sessions/restorable/dismiss", { op: "restore", word: "dismiss-restorable" }],
  ["sessions/archived/restore", { op: "restore-archived", word: "restore-archived" }],
  ["sessions/archived/forget", { op: "forget-archived", word: "forget-archived" }],
  ["voice", { op: "voice", word: "voice" }],
  ["intents", { op: "intents", word: "intents" }],
  ["push/subscribe", { op: "push-subscribe", word: "push-subscribe" }],
  ["push/unsubscribe", { op: "push-unsubscribe", word: "push-unsubscribe" }],
  ["push/test", { op: "push-test", word: "push-test" }],
])

const SESSION_GET_SINGLE = new Map<string, "info" | "skills" | "outputs" | "git" | "native-terminal-screen" | "screen" | "documents">([
  ["info", "info"],
  ["skills", "skills"],
  ["outputs", "outputs"],
  ["git", "git"],
  ["native-terminal", "native-terminal-screen"],
  ["screen", "screen"],
  ["documents", "documents"],
])

const SESSION_POST_ACTIONS = new Map<string, { op: WriteRoute["op"]; word: CarriedWord }>([
  ["native-terminal", { op: "native-terminal-input", word: "native-terminal-input" }],
  ["send", { op: "send", word: "send" }],
  ["key", { op: "answer", word: "answer" }],
  ["close", { op: "end", word: "end" }],
  ["archive", { op: "archive", word: "archive-session" }],
  ["focus", { op: "focus", word: "focus" }],
  ["smart-title", { op: "smart-title", word: "smart-title" }],
  ["title", { op: "title", word: "title" }],
  ["codegraph-guidance", { op: "codegraph-guidance", word: "codegraph-guidance" }],
  ["interrupt", { op: "interrupt", word: "interrupt" }],
])

function lookupStaticRoute(table: ReadonlyMap<string, WriteRoute>, segments: string[]): WriteRoute | null {
  // Decoded segments containing '/' (from %2F) must never join into a multi-segment static route.
  if (!segments.every((s) => !s.includes("/"))) return null
  return table.get(segments.join("/")) ?? null
}

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
const TODO_ACTIONS = new Set(["send", "complete", "reopen", "delete", "edit"])
const INTERVENTION_ACTIONS = new Set(["read", "resolve", "reopen", "handoff"])

function matchGetSessionRoute(segments: string[]): WriteRoute | null {
  const [, session, sub, c, d] = segments
  if (!session || !sub) return null
  if (segments.length === 4 && sub === "cloud-receipts" && c) {
    return { op: "session-receipt", word: "session-receipt", session, request: c }
  }
  if (segments.length === 3) {
    const op = SESSION_GET_SINGLE.get(sub)
    if (op) return { op, word: op, session } as WriteRoute
  }
  if (sub === "outputs" && segments.length === 4 && c) {
    return { op: "output-file", word: "output-file", session, id: c }
  }
  if (sub === "git" && c === "diff" && segments.length === 4) {
    return { op: "git-diff", word: "git-diff", session }
  }
  if (sub === "documents") {
    if (c === "project" && segments.length >= 5 && segments.slice(4).every(Boolean)) {
      const p = segments.slice(4).join("/")
      return /\.mp4$/i.test(p)
        ? { op: "video", word: "video", session, scope: "project", task: "", path: p }
        : { op: "document", word: "document", session, scope: "project", task: "", path: p }
    }
    if (c === "task" && d && segments.length >= 6 && segments.slice(5).every(Boolean)) {
      const p = segments.slice(5).join("/")
      return /\.mp4$/i.test(p)
        ? { op: "video", word: "video", session, scope: "task", task: d, path: p }
        : { op: "document", word: "document", session, scope: "task", task: d, path: p }
    }
  }
  return null
}

function matchGetRoute(segments: string[], path: string): WriteRoute | null {
  const exact = lookupStaticRoute(STATIC_GET_ROUTES, segments)
  if (exact) return exact
  const [head, a, b, c] = segments
  if (head === "sessions") return matchGetSessionRoute(segments)
  if (head === "work" && a === "v2" && b === "images" && c && segments.length === 4) {
    return { op: "work-v2-image", word: "work.v2.image", artifact: c }
  }
  if (head === "usage" && b && segments.length === 3) {
    const word = USAGE_WORD.get(a ?? "")
    if (word) return { op: "usage", word, id: b }
  }
  if (head === "places" && a && b === "sessions" && segments.length <= 4) {
    return { op: "past", word: "past-sessions", place: a, assistant: c ?? "" }
  }
  if (head === "artifacts" && a === "images" && b && segments.length === 3) {
    return { op: "image", word: "image", artifact: b }
  }
  return computerRoute("GET", path)
}

function matchProjectMutationRoute(method: string, segments: string[]): WriteRoute | null {
  const [, a, b, c, d] = segments
  if (!a) return null
  if (b === "memory" && c && /^[a-z0-9-]{1,64}$/u.test(c) && segments.length === 5 && method === "POST") {
    if (d === "restore" || d === "review") {
      return { op: "project-memory-write", word: d === "restore" ? "project-memory-restore" : "project-memory-review", project: a, entry: c }
    }
  }
  if (b === "files" && c && segments.length === 4 && method === "PUT" && /^[0-9a-f]{32}$/.test(c)) {
    return { op: "project-file-save", word: "project-file-save", project: a, file: c }
  }
  if (b === "ops") {
    if (segments.length === 3 && method === "POST") return { op: "project-ops-write", word: "project-ops-create", project: a, id: "" }
    if (segments.length === 4 && c && method === "PATCH") return { op: "project-ops-write", word: "project-ops-update", project: a, id: c }
    if (segments.length === 4 && c && method === "DELETE") return { op: "project-ops-write", word: "project-ops-delete", project: a, id: c }
    if (segments.length === 5 && c && d === "resolve-request" && method === "POST") return { op: "project-ops-write", word: "project-ops-resolve-request", project: a, id: c }
  }
  if (segments.length === 3 && method === "POST") {
    if (b === "antigravity-consent") return { op: "project-antigravity-consent-change", word: "project-antigravity-consent-change", project: a }
    if (b === "codegraph") return { op: "project-codegraph-build", word: "project-codegraph-build", project: a }
    if (b === "unify") return { op: "project-unify-apply", word: "project-unify-apply", project: a }
  }
  if (b === "worktrees" && c && segments.length === 4) {
    if (method === "DELETE" && /^wt-[0-9a-f]{24}$/.test(c)) return { op: "worktree-remove", word: "project-worktree-remove", project: a, worktree: c }
    if (method === "POST" && c === "refresh") return { op: "worktree-refresh", word: "project-worktree-lifecycle-refresh", project: a }
  }
  return null
}

function matchNonPostRoute(method: string, segments: string[]): WriteRoute | null {
  const [head, a, b, c, d] = segments
  if (head === "projects") return matchProjectMutationRoute(method, segments)
  if (head === "orchestrator" && a === "schedules" && b && segments.length === 3) {
    if (method === "PATCH" || method === "PUT") return { op: "schedule-update", word: "schedule-update", schedule: b }
    if (method === "DELETE") return { op: "schedule-delete", word: "schedule-delete", schedule: b }
  }
  if (head === "snippets" && a && a !== "order" && segments.length === 2) {
    if (method === "PATCH" || method === "PUT") return { op: "snippet-update", word: "snippet-update", snippet: a }
    if (method === "DELETE") return { op: "snippet-delete", word: "snippet-delete", snippet: a }
  }
  if (head === "work" && a === "v2" && b === "items" && c) {
    if (d === "images" && segments[5] && segments.length === 6 && method === "DELETE") {
      return { op: "work-v2-image-delete", word: "work.v2.image-delete", id: c, image: segments[5] }
    }
    if (segments.length === 4 && method === "PATCH") return { op: "work-v2-edit", word: "work.v2.edit", id: c }
  }
  if (head === "integrations" && (a === "github" || a === "jira") && segments.length === 2 && method === "DELETE") {
    return { op: "issue-tracker-write", word: a === "github" ? "github-disconnect" : "jira-disconnect" }
  }
  if (head === "places" && segments.length === 1 && method === "DELETE") return { op: "project-hide", word: "project-hide" }
  if (head === "squad" && segments.length === 2 && method === "PUT") {
    if (a === "settings") return { op: "squad-write", word: "squad.settings.update" }
    if (a === "motion") return { op: "squad-write", word: "squad.motion.update" }
  }
  if (head === "project-sync" && a === "mirror" && segments.length === 2 && method === "DELETE") {
    return { op: "project-mirror-detach", word: "project-mirror-detach" }
  }
  return null
}

function matchPostWorkRoute(segments: string[]): WriteRoute | null {
  const [, a, b, c, d] = segments
  if (a === "decisions" && b && UUID_RE.test(b)) {
    if (segments.length === 3) return { op: "work-decision-answer", word: "work.decision-answer", id: b }
    if (c === "dismiss" && segments.length === 4) return { op: "work-decision-dismiss", word: "work.decision-dismiss", id: b }
    return null
  }
  if (a !== "v2") return null
  if (b === "items" && segments.length === 3) return { op: "work-v2-create", word: "work.v2.create" }
  if (b === "items" && c && d && segments.length === 5) return matchWorkV2ItemAction(c, d)
  if (b === "proposals" && c && (d === "accept" || d === "reject") && segments.length === 5) {
    return { op: "work-v2-proposal-resolve", word: "work.v2.proposal-resolve", id: c, decision: d }
  }
  if (b === "session-todos" && c && segments.length === 4) {
    return { op: "work-v2-todo-create", word: "work.v2.todo-create", terminal: c }
  }
  const todoID = segments[4]
  const action = segments[5]
  if (segments.length === 6 && c && todoID && action) {
    if (b === "session-todos" && action === "images") return { op: "work-v2-todo-image-create", word: "work.v2.todo-image-create", terminal: c, id: todoID }
    if (b === "session-todos" && TODO_ACTIONS.has(action)) {
      return { op: "work-v2-todo-action", word: "work.v2.todo-action", terminal: c, id: todoID, action: action as "send" | "complete" | "reopen" | "delete" | "edit" }
    }
    if (b === "human-interventions" && INTERVENTION_ACTIONS.has(action)) {
      return { op: "work-v2-human-intervention-action", word: "work.v2.human-intervention-action", terminal: c, id: todoID, action: action as "read" | "resolve" | "reopen" | "handoff" }
    }
  }
  return null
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

function matchPostRoute(segments: string[], path: string): WriteRoute | null {
  const exact = lookupStaticRoute(STATIC_POST_ROUTES, segments)
  if (exact) return exact
  const [head, a, b, c] = segments
  if (head === "projects") return matchProjectMutationRoute("POST", segments)
  if (head === "work") return matchPostWorkRoute(segments)
  if (head === "places") return matchPostPlaceRoute(segments)
  if (head === "issue-sync" && a && b === "retry" && segments.length === 3) {
    return { op: "issue-sync-retry", word: "issue-sync.retry", id: a }
  }
  if (head === "orchestrator" && a === "schedules" && segments.length === 4 && b && c === "run") {
    return { op: "schedule-run", word: "schedule-run", schedule: b }
  }
  if (head === "sessions" && a && segments.length === 3) {
    if (b === "codegraph") return { op: "session-codegraph-build", word: "session-codegraph-build", session: a }
    if (a === "restorable" || a === "archived") return null
    const matched = b ? SESSION_POST_ACTIONS.get(b) : undefined
    if (matched) return { op: matched.op, word: matched.word, session: a } as WriteRoute
    const uncarried = b ? NO_CLOUD_WORD.get(b) : undefined
    if (uncarried) return { op: "uncarried", word: uncarried, session: a }
    return null
  }
  return computerRoute("POST", path)
}

/** Parse a console route into the command it stands for, or null for one this file does not carry. */
export function writeRoute(method: string, path: string): WriteRoute | null {
  const parts = path.split("/").slice(1)
  if (parts[0] !== "v1") return null
  let segments: string[]
  try {
    segments = parts.slice(1).map((p) => decodeURIComponent(p))
  } catch {
    return null
  }
  if (method === "GET") return matchGetRoute(segments, path)
  if (method === "POST") return matchPostRoute(segments, path)
  return matchNonPostRoute(method, segments)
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

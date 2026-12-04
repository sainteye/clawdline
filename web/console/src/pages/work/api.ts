import { RefusalError, TransportError, isRefusal } from "@clawdline/core"
import { fetchWithDeadline } from "./fetch-deadline.js"
import { readSessionListWith } from "./session-assignment.js"
import { editWorkV2Body, type WorkV2EditBase } from "./edit-request.js"
import type { Assistant, PersonaSuggestionReply, SessionsSnapshot, UsageItem, UsageSession, WorkGateCompactRead, WorkGateDetailRead, WorkGateDecisionAction } from "@clawdline/contract"
import type { CreatedVia } from "./words.js"

/**
 * The board's routes as this page reads them (internal/transport/http/work.go,
 * proposals.go, todos.go). The shapes are the wire's, field for field; nothing
 * here is derived, so what the page shows is what the daemon answered.
 *
 * A person's command goes to `/v1/work/*` and nowhere else. Every one carries
 * an Idempotency-Key, minted once per decision: a retry after the connection
 * dropped reuses it, so the daemon answers the first attempt's outcome rather
 * than carrying the decision out twice (D03).
 */

/** `withdrawn`: the Session that asked stopped waiting before anyone answered. */
export type DecisionState = "open" | "answered" | "defaulted" | "withdrawn"

export interface Decision {
  id: string
  session_id: string
  work_id: string | null
  project: string | null
  question: string
  options: { id: string; label: string }[]
  default: string
  blocking: boolean
  state: DecisionState
  answer?: string | null
  created_at: number
  due_at: number
  /** Client-attached origin when reading decisions across multiple machines. */
  machine_id?: string
  machine_name?: string
}

export interface DecisionPage {
  counts: Record<string, number>
  rows: Decision[]
  next_cursor: string | null
}

export interface ProjectPlace {
  id: string
  label: string
  path: string
  icon?: unknown
  repo?: string
  setup?: ProjectSetupEvidence
  /** Set on the hosted Cloud console when merging places across machines. */
  machine_id?: string
}

export interface ProjectSetupEvidence {
  icon: "mirrored" | "override" | "registry" | "generated"
  deploy: "ready" | "missing" | "attention" | "not_applicable"
  deploy_activity: "idle" | "running" | "succeeded" | "failed" | "unknown"
  servers: "ready" | "missing" | "empty" | "attention"
  server_count: number
  sync: "ready" | "missing"
}

export interface ProjectPlacePage {
  places: ProjectPlace[]
}

async function call<T>(path: string, init: RequestInit = {}, timeoutMs = 15_000, answerMs = 0): Promise<T> {
  let res: Response
  try {
    res = await fetchWithDeadline(path, { credentials: "same-origin", ...init }, timeoutMs, answerMs)
  } catch (cause) {
    throw new TransportError(`${init.method ?? "GET"} ${path} did not complete`, cause)
  }
  const text = await res.text()
  let parsed: unknown = null
  try {
    parsed = text ? JSON.parse(text) : null
  } catch (cause) {
    throw new TransportError(`${path} answered with something that is not JSON`, cause)
  }
  if (!res.ok) {
    if (isRefusal(parsed)) throw new RefusalError(res.status, parsed, path)
    throw new TransportError(`${path} answered ${res.status} with no refusal in it`)
  }
  return parsed as T
}

function query(params: Record<string, string | undefined>): string {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v) q.set(k, v)
  const s = q.toString()
  return s ? "?" + s : ""
}

export const readDecisions = (machine?: string) => call<DecisionPage>("/v1/work/decisions" + query({ machine }))
export const readDecision = (id: string, machine?: string) => call<{ decision: Decision }>(`/v1/work/decisions/${encodeURIComponent(id)}` + query({ machine }))
/** The machine's real project directory: existing places it recognizes, newest first (at most forty). */
export const readProjectPlaces = (machine?: string) => call<ProjectPlacePage>("/v1/places" + query({ machine }))
export interface ProjectFolderPage {
  path: string
  parent?: string
  folders: { name: string; path: string }[]
  truncated: boolean
}
export const readProjectFolders = (path?: string, machine?: string) =>
  call<ProjectFolderPage>("/v1/project-folders" + query({ path, machine }))
/** Folder names containing `q`, up to two levels under home on this machine. */
export interface ProjectFolderSearch {
  query: string
  folders: { name: string; path: string }[]
  truncated: boolean
  protected_skipped?: boolean
}
export const searchProjectFolders = (q: string) =>
  call<ProjectFolderSearch>("/v1/project-folders" + query({ q }))
export const createProjectFolder = (parent: string, name: string, key: string, machine?: string) =>
  call<{ path: string; name: string }>("/v1/project-folders" + query({ machine }), {
    method: "POST", headers: { "Content-Type": "application/json", "Idempotency-Key": key },
    body: JSON.stringify({ parent, name }),
  })
export const addProjectPlace = (path: string, machine?: string) =>
  mutate<{ registered: boolean }>("/v1/places" + query({ machine }), { paths: [path] })
export const removeProjectPlace = (place: ProjectPlace) =>
  mutate<{ registered: boolean }>("/v1/places", { place: place.id, paths: [place.path] }, "DELETE")
/** Project settings sync (docs/project-sync.md), as internal/domain/projectsync spells it. */
export interface SyncFile { path: string; sha256: string; size: number; content?: string }
export interface SyncEntry { repo: string; clone_url: string; label: string; icon: unknown; files: SyncFile[]; withheld?: string[]; revision: string }
export interface SyncManifest { version: number; at: number; revision: string; projects: SyncEntry[]; skipped: { label: string; path: string; reason: string }[] }
export interface SyncSource { machine: string; name: string }
export interface SyncRecord { repo: string; path: string; source: SyncSource; revision: string; label: string; icon: unknown; files: Record<string, string>; applied_at: number }
export interface SyncClone { repo: string; state: "cloning" | "clone_failed"; dest: string; source: SyncSource; started: number; error?: string }
export interface SyncMirror { clone_root: string; projects: SyncRecord[]; clones: SyncClone[] }
export interface SyncResult { repo: string; state: "applied" | "unchanged" | "missing" | "cloning"; path?: string; revision: string; written: string[]; deleted: string[]; kept: { path: string; reason: string }[] }
export const readProjectMirror = () => call<SyncMirror>("/v1/project-sync/mirror")
export const applyProjectMirror = (source: SyncSource, project: SyncEntry, clone: boolean, replaceSource = false) =>
  mutate<{ ok: boolean; result: SyncResult }>("/v1/project-sync/mirror", { source, project, clone, replace_source: replaceSource })
export const detachProjectMirror = (repo: string) =>
  call<{ ok: boolean; removed: boolean }>("/v1/project-sync/mirror" + query({ repo }), { method: "DELETE", headers: { "Idempotency-Key": mintKey() } })
/**
 * A fresh Idempotency-Key. `crypto.randomUUID` exists only in a secure
 * context, and a paired phone on this Mac's own network reaches the page over
 * plain http; `getRandomValues` is there in both.
 */
export function mintKey(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  return "web-" + Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("")
}

/**
 * One decision, sent under one key. A connection that dropped is asked again
 * with the same key — the daemon replays what it answered the first time, or
 * says the first attempt is still being carried out — twice at most; a
 * refusal is the answer and is never retried.
 */
async function decide<T>(path: string, body: unknown, key = mintKey()): Promise<T> {
  const init: RequestInit = {
    method: "POST",
    headers: { "Content-Type": "application/json", "Idempotency-Key": key },
    body: JSON.stringify(body),
  }
  for (let attempt = 0; ; attempt++) {
    try {
      return await call<T>(path, init)
    } catch (e) {
      const again =
        (e instanceof TransportError && attempt < 2) ||
        (e instanceof RefusalError && e.code === "request_in_progress" && attempt < 2)
      if (!again) throw e
      await new Promise((r) => setTimeout(r, 400 * (attempt + 1)))
    }
  }
}

async function mutate<T>(path: string, body: unknown, method = "POST"): Promise<T> {
  const key = mintKey()
  return call<T>(path, {
    method,
    headers: { "Content-Type": "application/json", "Idempotency-Key": key },
    body: JSON.stringify(body),
  })
}

export type WorkV2Kind = "feature" | "issue" | "epic" | "refactor" | "plan"
export type WorkV2ExecutableKind = Extract<WorkV2Kind, "feature" | "issue" | "epic" | "refactor">
export type WorkV2Phase = "created" | "assigning" | "assigned" | "implementing" | "verifying" | "merging" | "deploying" | "done" | "cancelled"
export type WorkV2Status = "open" | "done" | "all"

export interface WorkV2Project {
  id: string
  label: string
  path: string
  icon: unknown
  available: boolean
}

/** The person's issue sync choice on the create and assign forms (docs/issue-sync.md). */
export type IssueSyncChoice = { provider: "github" } | { provider: "jira"; jira_project: string; jira_issue_type: string }

/** An item's GitHub or Jira issue, as the card shows it. */
export interface IssueSyncState {
  provider: "github" | "jira"
  repo?: string
  jira_site?: string
  jira_project?: string
  /** waiting: no issue yet; failed: the last call failed and is tried again. */
  state: "waiting" | "open" | "closed" | "failed"
  external_key?: string
  url?: string
  error?: string
  retry_at?: number
}

export interface WorkV2StepCounts {
  total: number
  done: number
  open: number
  cancelled: number
}

export interface WorkV2Item {
  id: string
  /** Populated on the hosted Cloud console when reading across multiple machines. */
  machine_id?: string
  machine_name?: string
  issue_sync?: IssueSyncState
  project: WorkV2Project
  kind: WorkV2Kind
  title: string
  description: string
  acceptance_criteria: string
  acceptance_version: number
  acceptance_digest: string
  gate_snapshot_cycle: number
  gate_snapshot_at: number | null
  planning_gate: boolean
  verify_gate: boolean
  verification?: WorkGateCompactRead | WorkGateDetailRead
  phase: WorkV2Phase
  condition: string | null
  stale_days?: number
  user_action: string
  /** The open decision an Agent's waiting_user points at; absent otherwise. */
  decision_id?: string
  area: "planning" | "unassigned" | WorkV2Phase
  deployment_policy: "required" | "not_required" | "agent_decides"
  /**
   * The person's "Needs independent review" choice. Meaningful only for a
   * Feature: with the planning gate on, a checked Feature needs a plan and an
   * independent plan review before implementing; an unchecked one needs only
   * acceptance criteria. Always false on other kinds.
   */
  review_required: boolean
  owner_session: string | null
  created_by?: string
  /** Present when a Session created the item on the person's message through Clawdline. */
  created_via?: CreatedVia
  /** Present when the owning Session claimed the item on the person's message through Clawdline. */
  claimed_via?: CreatedVia
  /** The Epic this item was created under by the Epic's owning Session; empty or absent when none. */
  parent_id?: string
  created_at: number
  updated_at: number
  closed_at: number | null
  phase_entered_at?: number | null
  deployment_evidence?: string
  no_deployment_reason?: string
  cycle: number
  version: number
  documents?: WorkV2Document[]
  images?: WorkV2Image[]
  steps?: WorkV2Step[]
  step_counts?: WorkV2StepCounts
}

/** A list row cannot be used as an editable, fully loaded item. */
export type WorkV2Card = Omit<WorkV2Item, "acceptance_criteria" | "documents" | "steps" | "images"> & {
  summary?: true
  acceptance_present?: boolean
}

export function workItemIsFull(item: WorkV2Card): item is WorkV2Item {
  return item.summary !== true
}

export type WorkV2CardPage = Omit<WorkV2Page, "rows"> & { rows: WorkV2Card[] }

export interface WorkV2Document {
  id: string
  role: "spec" | "design" | "test" | "deploy" | "completion_report" | "plan" | "plan_review" | "other"
  title: string
  body: string
  reference: string
  position: number
  version: number
  created_at: number
}

export interface WorkV2Step {
  /** Older daemons omit these fields; done remains the compatibility flag. */
  status?: "todo" | "done" | "cancelled"
  cancelled_at?: number | null
  cancelled_by?: string
  cancel_reason?: string
  id: string
  title: string
  done: boolean
  position: number
  created_by: string
  completed_by: string
  completed_at: number | null
  version: number
}

export interface WorkV2Image {
  id: string
  title: string
  // A photograph is stored as the JPEG it is; anything else, and every picture
  // stored before that, as PNG.
  media_type: "image/png" | "image/jpeg"
  byte_count: number
  width: number
  height: number
  position: number
  created_by: string
  created_at: number
}

export interface DirectTodoV2 {
  id: string
  text: string
  created_at: number
  sent_at: number | null
  read_at: number | null
  completed_at: number | null
  completed_by?: string
  /** Who wrote the row: the person's actor, or the Session's own conversation id. */
  created_by?: string
  /** When the Session took this row at its own turn boundary (session_todo_auto_take); absent if never. */
  taken_at?: number | null
  version: number
  images?: WorkV2Image[]
}

export interface SessionWorkV2 {
  ok: boolean
  assigned_items: WorkV2Item[]
  recent_items: WorkV2Item[]
  direct_todos: DirectTodoV2[]
  open_decisions: Decision[]
  decisions_error?: string | null
  truncated: boolean
}

export interface SessionWorkSummaryV2 {
  ok: boolean
  done: number
  active: number
  waiting: number
  truncated: boolean
}

export interface HumanInterventionV2 {
  id: string
  source_conversation: string
  source_label: string
  target_conversation: string
  target_session: string
  kind: "read" | "answer" | "action" | "report" | "secret" | "browser" | "computer"
  title: string
  summary: string
  action: string
  reason: string
  detail?: string
  options: { label: string; draft: string }[]
  document_url?: string
  created_at: number
  read_at: number | null
  resolved_at: number | null
  withdrawn?: boolean
  resolution?: string
  secret_received?: boolean
  version: number
}

export interface HumanInterventionsV2 {
  ok: boolean
  rows: HumanInterventionV2[]
  pruned_resolved: number
}

export interface WorkV2Proposal {
  id: string
  machine_id?: string
  project_id: string
  kind: WorkV2Kind
  title: string
  description: string
  reason: string
  suggested_acceptance: string
  session_id: string
  source_work_id: string
  source_todo_id: string
  state: string
  created_at: number
}

export interface WorkV2Page {
  ok: boolean
  rows: WorkV2Item[]
  counts: Record<string, number>
  next_cursor: string | null
  page_size: number
  truncated: boolean
}

export const readWorkV2 = (projectID?: string, status: WorkV2Status = "open", search = "", cursor = "", machine?: string) =>
  call<WorkV2Page>(
    "/v1/work/v2/items" + query({ project: projectID, status, q: search || undefined, cursor: cursor || undefined, machine }),
  )
/** New Cloud readers select an advertised cards word; old local daemons get one bounded fallback. */
export const readWorkV2Cards = async (projectID?: string, status: WorkV2Status = "open", search = "", cursor = "", machine?: string): Promise<WorkV2CardPage> => {
  try {
    return await call<WorkV2CardPage>("/v1/work/v2/items" + query({ view: "cards-v1", project: projectID, status, q: search || undefined, cursor: cursor || undefined, machine }))
  } catch (error) {
    if (!(error instanceof RefusalError) || !["bad_request", "unknown_command", "cloud_machine_unsupported", "cloud_feature_unavailable"].includes(error.code)) throw error
    return readWorkV2(projectID, status, search, cursor, machine)
  }
}

export const readWorkV2Item = (id: string, machine?: string) =>
  call<{ ok: boolean; item: WorkV2Item }>(`/v1/work/v2/items/${id}` + query({ machine }))
/** The person opened this item while it showed `phase`; a Session card stops showing it as awaiting acceptance. */
export const markWorkV2Seen = (id: string, phase: WorkV2Phase, machine?: string) =>
  call<{ ok: boolean; marked: boolean }>(`/v1/work/v2/items/${id}/seen` + query({ machine }), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ phase }),
  })
export const readWorkV2Proposals = (machine?: string) =>
  call<{ rows: WorkV2Proposal[]; truncated: boolean }>("/v1/work/v2/proposals" + query({ state: "pending", machine }))
export const resolveWorkV2Proposal = (id: string, decision: "accept" | "reject", machine?: string) =>
  mutate<unknown>(`/v1/work/v2/proposals/${id}/${decision}` + query({ machine }), {})

export type CreateWorkV2Body = {
  project_id: string
  kind: WorkV2Kind
  title: string
  description: string
  acceptance_criteria?: string
  deployment_policy: "required" | "not_required" | "agent_decides"
  /** Sent only for a Feature; the daemon refuses `true` on any other kind. */
  review_required?: boolean
  issue_sync?: IssueSyncChoice
}

export const createWorkV2 = (body: CreateWorkV2Body, key?: string, machine?: string) =>
  decide<{ item: WorkV2Item }>("/v1/work/v2/items" + query({ machine }), body, key)

export const assignWorkV2 = (item: WorkV2Item, terminalID: string, issueSync?: IssueSyncChoice) =>
  mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${item.id}/assign` + query({ machine: item.machine_id }), {
    expected_version: item.version,
    mode: "existing_session",
    terminal_id: terminalID,
    ...(issueSync ? { issue_sync: issueSync } : {}),
  })

/** `persona` is sent only when one was chosen: a new Session with none is the Session it always was. */
export const assignNewWorkV2 = (item: WorkV2Item, assistant: Assistant, persona?: string, model = "default", issueSync?: IssueSyncChoice) =>
  mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${item.id}/assign` + query({ machine: item.machine_id }), {
    expected_version: item.version,
    mode: "new_session",
    assistant,
    model,
    ...(persona ? { persona } : {}),
    ...(issueSync ? { issue_sync: issueSync } : {}),
  })

/** This machine's GitHub connection for issue sync. No answer carries a token. */
export interface GitHubConnection {
  state: "disconnected" | "pending" | "connected" | "denied" | "expired" | "failed" | "reauthorize"
  login?: string
  user_code?: string
  verification_uri?: string
  expires_at?: string
  error?: string
}
export interface JiraConnection {
  state: "disconnected" | "connected" | "failed"
  site?: string
  email?: string
  account?: string
  error?: string
}
export interface JiraProject { key: string; name: string; issue_types: string[] }

export const readGitHubConnection = () => call<GitHubConnection>("/v1/integrations/github")
/** Starting again while a code is waiting answers the same code. */
export const startGitHubConnection = () => mutate<GitHubConnection>("/v1/integrations/github/device", {})
export const disconnectGitHub = () => call<GitHubConnection>("/v1/integrations/github", { method: "DELETE" })
export const readJiraConnection = () => call<JiraConnection>("/v1/integrations/jira")
export const connectJira = (site: string, email: string, token: string) =>
  mutate<JiraConnection>("/v1/integrations/jira", { site, email, token })
export const disconnectJira = () => call<JiraConnection>("/v1/integrations/jira", { method: "DELETE" })
export const readJiraProjects = () => call<{ site: string; projects: JiraProject[] }>("/v1/integrations/jira/projects")
export const retryIssueSync = (itemID: string) =>
  mutate<{ accepted: boolean }>(`/v1/issue-sync/${encodeURIComponent(itemID)}/retry`, {})

/** One explicit press; reading or rendering an item never calls this route. */
export const suggestPersonaWorkV2 = (item: WorkV2Item) =>
  decide<PersonaSuggestionReply>(`/v1/work/v2/items/${item.id}/persona-suggestion`, {
    expected_version: item.version,
  })

export const remindWorkV2 = (item: WorkV2Item) =>
  mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${item.id}/remind` + query({ machine: item.machine_id }), {
    expected_version: item.version,
  })

/**
 * With `base`, the item as the editor opened it, an agent's step, document or
 * phase write meanwhile does not refuse the edit; only a field changed both
 * here and elsewhere is a `field_conflict`, and `overwrite` keeps this edit's value.
 * `base` is sent only to a machine whose API level knows it (edit-request.ts).
 */
export const editWorkV2 = (item: WorkV2Item, title: string, description: string, acceptance?: string, based?: WorkV2EditBase) =>
  mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${item.id}` + query({ machine: item.machine_id }), editWorkV2Body(item, title, description, acceptance, based), "PATCH")

/** The editable fields a draft changed from its base that the live item also changed, to a different value. */
export function editConflictFields(base: WorkV2Item, live: WorkV2Item, title: string, description: string): ("title" | "description")[] {
  const out: ("title" | "description")[] = []
  if (title !== base.title && live.title !== base.title && live.title !== title) out.push("title")
  if (description !== base.description && live.description !== base.description && live.description !== description) out.push("description")
  return out
}

/** The person's one-press "Needs independent review" choice on a Feature; nothing else on the item changes. */
export const setWorkV2ReviewRequired = (item: WorkV2Item, required: boolean) =>
  mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${item.id}` + query({ machine: item.machine_id }), {
    expected_version: item.version,
    review_required: required,
  }, "PATCH")

export interface GateExport {
  ok: boolean
  manifest: { item_id: string; item_version: number; sha256: string; byte_count: number; round_count: number }
  /** Exact UTF-8 export bytes, including the trailing newline, for manifest verification. */
  document: string
}

/** Person-only gate actions. Parent-Epic decisions deliberately have no UI route here. */
export const decideWorkGate = (item: WorkV2Item, action: WorkGateDecisionAction, reason: string,
  extra: { direction?: string; acceptance_criteria?: string; target_session_id?: string } = {}) =>
  mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${item.id}/gate-decision` + query({ machine: item.machine_id }), {
    expected_version: item.version, action, reason, ...extra,
  })
export const exportWorkGate = (itemID: string, machine?: string) =>
  call<GateExport>(`/v1/work/v2/items/${itemID}/gate-export` + query({ machine }))
export const purgeWorkGate = (itemID: string, expectedVersion: number, sha256: string, machine?: string) =>
  mutate<{ ok: boolean; purged_rounds: number; sha256: string }>(`/v1/work/v2/items/${itemID}/gate-purge` + query({ machine }), {
    expected_version: expectedVersion, sha256,
  })

export const convertWorkV2 = (item: WorkV2Item, kind: WorkV2ExecutableKind | "plan") =>
  mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${item.id}/convert` + query({ machine: item.machine_id }), {
    expected_version: item.version,
    kind,
  })

// The lifecycle calls this cancellation rather than erasing its audit trail.
// To the person it is Delete: the item leaves the Board and its Session to-do
// immediately, while Clawdline retains why an assigned item disappeared.
export const deleteWorkV2 = (item: WorkV2Item) =>
  mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${item.id}/cancel` + query({ machine: item.machine_id }), {
    expected_version: item.version,
    reason: "Deleted by the person from the Board.",
  })

// The person's override: closes the item as done without the evidence an
// owning Session must give, whatever its steps say.
export const completeWorkV2 = (item: WorkV2Item) =>
  mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${item.id}/complete${query({ machine: item.machine_id })}`, {
    expected_version: item.version,
  })

/** Releases the current owner and returns the item to unassigned. */
export const unassignWorkV2 = (item: Pick<WorkV2Item, "id" | "version" | "machine_id">) =>
  mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${item.id}/unassign${query({ machine: item.machine_id })}`, {
    expected_version: item.version,
  })

export const addWorkV2Image = (itemID: string, expectedVersion: number, picture: {
  url: string
  name: string
}, position: number, machine?: string) => mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${itemID}/images` + query({ machine }), {
  expected_version: expectedVersion,
  title: picture.name,
  data_url: picture.url,
  position,
})

export const deleteWorkV2Image = (item: WorkV2Item, imageID: string) =>
  mutate<{ item: WorkV2Item }>(`/v1/work/v2/items/${item.id}/images/${imageID}` + query({ machine: item.machine_id }), {
    expected_version: item.version,
  }, "DELETE")

// A durable conversation selector lets a read survive a temporarily
// unverified terminal inventory. Mutations still use the terminal id because
// Send and the other actions need the live target they act on.
export const readSessionWorkV2 = (terminalID: string, conversationID = "") => {
  const target = conversationID ? `conversation:${conversationID}` : terminalID
  return call<SessionWorkV2>(`/v1/work/v2/session-todos/${encodeURIComponent(target)}`, {}, 30_000)
}
export const readSessionWorkSummaryV2 = (terminalID: string, conversationID = "") => {
  const target = conversationID ? `conversation:${conversationID}` : terminalID
  return call<SessionWorkSummaryV2>(`/v1/work/v2/session-todos/${encodeURIComponent(target)}?summary=1`, {}, 15_000)
}
export const readHumanInterventionsV2 = (conversationID: string) =>
  call<HumanInterventionsV2>(`/v1/work/v2/human-interventions/${encodeURIComponent(`conversation:${conversationID}`)}`, {}, 30_000)
export const humanInterventionActionV2 = (
  conversationID: string, note: HumanInterventionV2, action: "read" | "resolve" | "reopen",
) => mutate<{ note: HumanInterventionV2 }>(
  `/v1/work/v2/human-interventions/${encodeURIComponent(`conversation:${conversationID}`)}/${note.id}/${action}`,
  { expected_version: note.version },
)
export const submitSecretHandoffV2 = (conversationID: string, noteID: string, value: string) =>
  mutate<{ ok: boolean; received: boolean }>(
    `/v1/work/v2/human-interventions/${encodeURIComponent(`conversation:${conversationID}`)}/${noteID}/handoff`,
    { value },
  )
export const readSessionsForWorkV2 = () => readSessionListWith<SessionsSnapshot>(call)
/** The token ledger's bill of a Board item, and of one session (docs/token-ledger.md). */
export const readItemUsage = (itemID: string) => call<UsageItem>(`/v1/usage/items/${encodeURIComponent(itemID)}`)
export const readSessionUsage = (conversation: string) =>
  call<UsageSession>(`/v1/usage/sessions/${encodeURIComponent(conversation)}`)

export const createDirectTodoV2 = (terminalID: string, text: string) =>
  mutate<{ todo: DirectTodoV2 }>(`/v1/work/v2/session-todos/${encodeURIComponent(terminalID)}`, { text })

export const addDirectTodoV2Image = (terminalID: string, todoID: string, expectedVersion: number, picture: {
  url: string
  name: string
}, position: number) => mutate<{ todo: DirectTodoV2 }>(
  `/v1/work/v2/session-todos/${encodeURIComponent(terminalID)}/${todoID}/images`,
  { expected_version: expectedVersion, title: picture.name, data_url: picture.url, position },
)

export const directTodoActionV2 = (terminalID: string, todoID: string, action: "send" | "complete" | "reopen" | "delete") =>
  mutate<{ todo?: DirectTodoV2; deleted?: string }>(
    `/v1/work/v2/session-todos/${encodeURIComponent(terminalID)}/${todoID}/${action}`,
    {},
  )

export const editDirectTodoV2 = (terminalID: string, todoID: string, text: string, expectedVersion: number) =>
  mutate<{ todo: DirectTodoV2 }>(
    `/v1/work/v2/session-todos/${encodeURIComponent(terminalID)}/${todoID}/edit`,
    { text, expected_version: expectedVersion },
  )

export const answerDecision = (id: string, option: string, machine?: string) =>
  decide<unknown>(`/v1/work/decisions/${id}` + query({ machine }), { answer: option })

/** The person sets a decision aside without choosing any option. */
export const dismissDecision = (id: string, machine?: string) =>
  decide<unknown>(`/v1/work/decisions/${id}/dismiss` + query({ machine }), {})

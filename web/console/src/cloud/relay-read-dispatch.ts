import type { Health, SessionsSnapshot, TranscriptPage } from "@clawdline/contract"
import type { CarriedWord } from "./carry.js"
import { usageOverviewQuery } from "./carry.ts"
import type { CloudReadClient } from "./cloud-client-contract.js"
import type { SessionDestination } from "./all-machine-sessions.js"
import { MAX_SQUAD_EVENT_CONVERSATIONS, MAX_SQUAD_SNAPSHOT_CONVERSATIONS } from "../session/skill-event-bounds.ts"
import { readPersonaDisplay } from "./persona-cache.ts"
import { readWorkV2ItemsRoute } from "./relay-work-read.ts"
import { readSquadSessionSnapshots } from "./squad-session-snapshots.ts"
import { isUnopenedRead, unopenedMachine } from "./unopened-read.ts"
import {
  CLOUD_AGENT_LIMIT,
  CLOUD_SHELL_BYTES,
  CLOUD_TRANSCRIPT_LIMIT,
  descriptorObject,
  failureCode,
  historyCursor,
  json,
  machineApp,
  machineDescribed,
  projectFileRoute,
  projectOpsRoute,
  projectTreeRoute,
  projectUnifyRoute,
  sessionAgent,
  sessionShell,
  squadEventConversations,
  taskList,
  transcriptPage,
  workV2HumanInterventionConversation,
  workV2ItemActionID,
  workV2ItemID,
  workV2SessionTodosTerminal,
  worktreeLifecycleProject,
} from "./relay-read-helpers.ts"

export interface ReadDispatchContext {
  readonly machine: string
  readonly now: () => number
  readonly currentClient: () => CloudReadClient | null
  readonly classicStatus: boolean
  readonly fleetTarget: () => SessionDestination | null
  readonly resolveSession?: (machineID: string, sessionID: string) => Promise<SessionDestination | null>
  readonly strings?: () => Promise<Record<string, string>>
  readonly only: (url: URL, path: string, ...allowed: string[]) => Record<string, string | undefined>
  readonly window: (path: string, name: string, value: string | undefined, carried: number) => void
  readonly refuse: (
    method: string,
    path: string,
    status: number,
    code: string,
    detail: string,
    detailKey?: string,
    version?: string,
  ) => Response
  readonly note: (method: string, path: string, answer: "local" | "cache" | "relay" | "refused" | "unanswered", code?: string, extra?: { word?: string }) => void
  readonly notCarried: (method: string, path: string) => string
  readonly connected: () => CloudReadClient
  readonly connectedFor: (signal?: AbortSignal | null) => Promise<CloudReadClient | null>
  readonly machineImplements: (word: CarriedWord, machine?: string, client?: CloudReadClient | null) => boolean
  readonly machineRead: (
    signal: AbortSignal | null | undefined,
    method: string,
    path: string,
    word: CarriedWord,
    body: Record<string, unknown>,
    machine?: string,
  ) => Promise<Response>
  readonly sessionRead: (
    signal: AbortSignal | null | undefined,
    method: string,
    path: string,
    word: CarriedWord,
    ask: (client: CloudReadClient) => Promise<unknown> | undefined,
  ) => Promise<Response>
  readonly coherentSession: (session: string, signal?: AbortSignal | null, word?: CarriedWord) => Promise<SessionDestination>
  readonly brokerRecordRead: (url: URL, method: string, path: string, signal?: AbortSignal | null) => Promise<Response> | null
  readonly scheduleList: (method: string, path: string, url: URL, signal?: AbortSignal) => Promise<Response>
  readonly initialSnapshot: (signal?: AbortSignal | null, initial?: boolean) => Promise<SessionsSnapshot>
  readonly askRow: (signal: AbortSignal | null | undefined, method: string, path: string, session: string, machine?: string) => Promise<Response>
  readonly transcript: (session: string, fresh?: boolean, signal?: AbortSignal | null) => Promise<{ page: TranscriptPage; reused: boolean }>
  readonly clearQuestionAsked: () => void
}

type ExactReadHandler = (
  ctx: ReadDispatchContext,
  url: URL,
  method: string,
  path: string,
  init: RequestInit | undefined,
) => Promise<Response> | Response

function resolveReaderPlace(
  ctx: ReadDispatchContext,
  projectID: string | (() => string),
  notCarriedMessage = "the Cloud client cannot resolve this Project",
  mismatchMessage = "this Project belongs to another machine",
): { machine: string; id: string; path: string } {
  const client = ctx.connected()
  if (typeof client._place !== "function") {
    throw Object.assign(new Error(notCarriedMessage), { code: "cloud_not_carried", status: 501 })
  }
  const resolved = typeof projectID === "function" ? projectID() : projectID
  const place = client._place(resolved)
  if (place.machine !== ctx.machine) {
    throw Object.assign(new Error(mismatchMessage), { code: "cloud_project_machine_mismatch", status: 409 })
  }
  return place
}

function dispatchProjectRead(
  ctx: ReadDispatchContext,
  url: URL,
  method: string,
  path: string,
  signal: AbortSignal | null | undefined,
): Promise<Response> | Response | null {
  const devStackProject = projectUnifyRoute(path, "devstack")
  if (devStackProject) {
    ctx.only(url, path)
    const place = resolveReaderPlace(ctx, devStackProject)
    return ctx.machineRead(signal, method, path, "project-devstack", { project: place.id })
  }
  const graphProject = projectUnifyRoute(path, "codegraph")
  if (graphProject) {
    ctx.only(url, path)
    const place = resolveReaderPlace(ctx, graphProject, "This console cannot resolve this Project.", "This Project belongs to another machine.")
    return ctx.machineRead(signal, method, path, "project-codegraph", { project: place.id })
  }
  const projectMemory = /^\/v1\/projects\/([^/]+)\/(memory-dream|memory-search|memory)(?:\/([a-z0-9-]{1,64}))?$/u.exec(path)
  if (projectMemory && !(projectMemory[2] !== "memory" && projectMemory[3])) {
    const search = projectMemory[2] === "memory-search"
    const query = ctx.only(url, path, ...(search ? ["query"] : []))
    const place = resolveReaderPlace(ctx, () => decodeURIComponent(projectMemory[1]!))
    const entry = projectMemory[3]
    const word: CarriedWord = search
      ? "project-memory-search"
      : projectMemory[2] === "memory-dream"
        ? "project-memory-dream"
        : entry ? "project-memory-read" : "project-memory-list"
    return ctx.machineRead(signal, method, path, word, {
      project: place.id,
      ...(entry ? { entry } : {}),
      ...(search ? { query: query.query ?? "" } : {}),
    })
  }
  const projectFile = projectFileRoute(path)
  if (projectFile) {
    ctx.only(url, path)
    const place = resolveReaderPlace(ctx, projectFile.project)
    return ctx.machineRead(signal, method, path,
      projectFile.file ? "project-file-read" : "project-file-list",
      { project: place.id, ...(projectFile.file ? { file: projectFile.file } : {}) })
  }
  const consentProject = projectUnifyRoute(path, "antigravity-consent")
  if (consentProject) {
    ctx.only(url, path)
    const place = resolveReaderPlace(ctx, consentProject)
    return ctx.machineRead(signal, method, path, "project-antigravity-consent-status", { project: place.id })
  }
  const unifyProject = projectUnifyRoute(path)
  if (unifyProject) {
    ctx.only(url, path)
    const place = resolveReaderPlace(ctx, unifyProject)
    return ctx.machineRead(signal, method, path, "project-unify-plan", { project: place.id })
  }
  const ops = projectOpsRoute(path)
  if (ops) {
    const query = ctx.only(url, path, ...(ops.entry === "setup" ? ["probe"] : []))
    const place = resolveReaderPlace(ctx, ops.project)
    if (!ops.entry) return ctx.machineRead(signal, method, path, "project-ops-list", { project: place.id })
    if (ops.entry === "setup") {
      return ctx.machineRead(signal, method, path, "project-ops-setup",
        { project: place.id, ...(query.probe !== undefined ? { probe: query.probe } : {}) })
    }
    return ctx.machineRead(signal, method, path, "project-ops-read", { project: place.id, entry: ops.entry })
  }
  const projectTree = projectTreeRoute(path)
  if (projectTree) {
    const query = ctx.only(url, path, projectTree.file ? "path" : "directory")
    const place = resolveReaderPlace(ctx, projectTree.project)
    return ctx.machineRead(signal, method, path,
      projectTree.file ? "project-tree-read" : "project-tree-list",
      { project: place.id, ...(projectTree.file ? { path: query.path ?? "" } : { directory: query.directory ?? "" }) })
  }
  return null
}

function dispatchSessionPatternRead(
  ctx: ReadDispatchContext,
  url: URL,
  method: string,
  path: string,
  signal: AbortSignal | null | undefined,
): Promise<Response> | Response | null {
  const graphSession = /^\/v1\/sessions\/([^/]+)\/codegraph$/u.exec(path)
  if (graphSession) {
    ctx.only(url, path)
    const id = decodeURIComponent(graphSession[1]!)
    return ctx.sessionRead(signal, method, path, "session-codegraph", (client) =>
      ctx.fleetTarget()
        ? ctx.coherentSession(id, signal, "session-codegraph").then((target) =>
          client.readForGeneration?.(target, "session-codegraph", {}, signal ?? undefined))
        : client._read?.({ machine: ctx.machine, session: id }, "session-codegraph", {}, "session-codegraph"))
  }
  const project = worktreeLifecycleProject(path)
  if (project) {
    ctx.only(url, path)
    return ctx.machineRead(signal, method, path, "project-worktree-lifecycle", { project })
  }
  const brokerRecord = ctx.brokerRecordRead(url, method, path, signal)
  if (brokerRecord) return brokerRecord
  const agent = sessionAgent(path)
  if (agent) {
    const q = ctx.only(url, path, "limit", "before")
    ctx.window(path, "limit", q.limit, CLOUD_AGENT_LIMIT)
    const before = historyCursor(q.before)
    if (q.before !== undefined && !before) return ctx.refuse(method, path, 400, "invalid_cursor", "Invalid transcript cursor.")
    return ctx.sessionRead(signal, method, path, "agent", (client) =>
      ctx.fleetTarget()
        ? ctx.coherentSession(agent.session, signal, "agent").then((target) => client.readForGeneration?.(target, "agent",
          { agent: agent.agent, limit: CLOUD_AGENT_LIMIT, ...(before ? { before } : {}) }, signal ?? undefined))
        : before
          ? client._read?.({ machine: ctx.machine, session: agent.session }, "agent",
            { agent: agent.agent, limit: CLOUD_AGENT_LIMIT, before }, `agent:${agent.agent}.before.${before}`, undefined, { signal: signal ?? undefined })
          : client.agent?.({ machine: ctx.machine, session: agent.session }, agent.agent, signal ?? undefined))
  }
  const shell = sessionShell(path)
  if (shell) {
    const q = ctx.only(url, path, "bytes")
    ctx.window(path, "bytes", q.bytes, CLOUD_SHELL_BYTES)
    return ctx.sessionRead(signal, method, path, "shell", (client) =>
      ctx.fleetTarget()
        ? ctx.coherentSession(shell.session, signal, "shell").then((target) => client.readForGeneration?.(target, "shell",
          { shell: shell.shell, bytes: CLOUD_SHELL_BYTES }, signal ?? undefined))
        : client.shell?.({ machine: ctx.machine, session: shell.session }, shell.shell))
  }
  return null
}

function dispatchWorkAndSquadPatternRead(
  ctx: ReadDispatchContext,
  url: URL,
  method: string,
  path: string,
  signal: AbortSignal | null | undefined,
): Promise<Response> | Response | null {
  const workTerminal = workV2SessionTodosTerminal(path)
  if (workTerminal) {
    const q = ctx.only(url, path, "summary")
    if (q.summary && q.summary !== "1") return ctx.refuse(method, path, 400, "invalid_summary", "Summary must be 1.")
    return ctx.machineRead(signal, method, path, "work.v2.session-todos",
      { terminal: workTerminal, ...(q.summary ? { summary: true } : {}) })
  }
  const humanConversation = workV2HumanInterventionConversation(path)
  if (humanConversation) {
    ctx.only(url, path)
    return ctx.machineRead(signal, method, path, "work.v2.human-interventions", { terminal: humanConversation })
  }
  const workItem = workV2ItemID(path)
  if (path.startsWith("/v1/work/decisions/")) {
    const q = ctx.only(url, path, "machine")
    const id = path.slice("/v1/work/decisions/".length)
    if (!/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(id)) {
      return ctx.refuse(method, path, 404, "not_found", "No such decision route.")
    }
    return ctx.machineRead(signal, method, path, "work.decision", { id }, q.machine || undefined)
  }
  if (path.startsWith("/v1/squad/definitions/")) {
    const q = ctx.only(url, path, "version")
    const id = decodeURIComponent(path.slice("/v1/squad/definitions/".length))
    if (!id || id.includes("/")) return ctx.refuse(method, path, 404, "unknown_definition", "No definition has that ID.")
    return ctx.machineRead(signal, method, path, "squad.definition", { definition_id: id, ...(q.version ? { version: q.version } : {}) })
  }
  if (path.startsWith("/v1/squad/session-snapshots/")) {
    const machine = ctx.only(url, path, "machine").machine || ctx.machine
    const conversation = decodeURIComponent(path.slice("/v1/squad/session-snapshots/".length))
    if (!conversation || conversation.includes("/")) return ctx.refuse(method, path, 404, "snapshot_not_found", "No role snapshot belongs to that conversation.")
    return ctx.machineRead(signal, method, path, "squad-session-snapshot", { conversation }, machine)
  }
  const gateExport = workV2ItemActionID(path, "gate-export")
  if (gateExport) {
    ctx.only(url, path)
    return ctx.machineRead(signal, method, path, "work.v2.gate-export", { id: gateExport })
  }
  if (workItem) {
    const q = ctx.only(url, path, "machine")
    return ctx.machineRead(signal, method, path, "work.v2.item", { id: workItem }, q.machine || undefined)
  }
  return null
}

async function handleSquadEventsRead(ctx: ReadDispatchContext, url: URL, method: string, path: string, init: RequestInit | undefined): Promise<Response> {
  const q = ctx.only(url, path, "after", "limit", "conversation", "machine")
  const machine = q.machine || ctx.machine
  const after = q.after ?? "0", limit = q.limit ?? "50"
  if (!/^(0|[1-9][0-9]*)$/.test(after) || !/^[1-9][0-9]*$/.test(limit) || !Number.isSafeInteger(Number(after)) || !Number.isSafeInteger(Number(limit))) {
    return ctx.refuse(method, path, 400, "invalid_cursor", "The squad event cursor or limit is invalid.")
  }
  if (url.searchParams.has("conversation")) {
    const conversations = squadEventConversations(url.searchParams.getAll("conversation"))
    if (!conversations) {
      return ctx.refuse(method, path, 400, "bad_request", "Name at most " + MAX_SQUAD_EVENT_CONVERSATIONS + " conversations, each non-empty and printable.")
    }
    if (ctx.machineImplements("squad-events.conversations", machine)) {
      return ctx.machineRead(init?.signal, method, path, "squad-events.conversations",
        { after: Number(after), limit: Number(limit), conversations: conversations.join(",") }, machine)
    }
    const reply = await ctx.machineRead(init?.signal, method, path, "squad-events", { after: Number(after), limit: Number(limit) }, machine)
    if (!reply.ok) return reply
    const page = await reply.json() as Record<string, unknown> | null
    return json(200, page && typeof page === "object" ? { ...page, unfiltered: true } : page)
  }
  return ctx.machineRead(init?.signal, method, path, "squad-events", { after: Number(after), limit: Number(limit) }, machine)
}

async function handleSnippetsRead(ctx: ReadDispatchContext, url: URL, method: string, path: string): Promise<Response> {
  if (url.searchParams.has("machine") && !url.searchParams.has("session")) {
    const machine = url.searchParams.get("machine") || ctx.machine
    const client = ctx.connected()
    if (typeof client.snippets !== "function") {
      return ctx.refuse(method, path, 501, "cloud_not_carried", "This console cannot read Playbooks.")
    }
    const answer = await client.snippets(undefined, { fresh: true })
    const snippets = (answer.snippets ?? []).filter((row) => row?.machine === machine)
    ctx.note(method, path, "relay", undefined, { word: "snippets" })
    return json(200, { snippets })
  }
  const session = url.searchParams.get("session")
  if (!session) return ctx.refuse(method, path, 400, "bad_request", "No session was named.")
  const client = ctx.connected()
  if (typeof client.snippets !== "function") {
    return ctx.refuse(method, path, 501, "cloud_not_carried", "This console cannot read this machine's snippets.")
  }
  const answer = await client.snippets({ machine: ctx.machine, session }, { fresh: true })
  const snippets = (answer.snippets ?? []).filter((row) => row?.machine === ctx.machine)
  const word: CarriedWord = "snippets"
  ctx.note(method, path, "relay", undefined, { word })
  return json(200, { snippets })
}

async function handleTranscriptRead(ctx: ReadDispatchContext, url: URL, method: string, path: string, init: RequestInit | undefined): Promise<Response> {
  const session = url.searchParams.get("session")
  if (!session) return ctx.refuse(method, path, 400, "bad_request", "No session was named.")
  if (isUnopenedRead(init) && !url.searchParams.has("after") && !url.searchParams.has("view")) {
    const machine = unopenedMachine(init) ?? ctx.machine
    const target = await ctx.resolveSession?.(machine, session)
    const client = ctx.connected()
    if (!target || target.machineID !== machine || target.sessionID !== session || !client.readForGeneration) {
      return ctx.refuse(method, path, 409, "execution_target_required", "This Session's current execution cannot be verified.")
    }
    const beforeRaw = url.searchParams.get("before")
    const before = historyCursor(beforeRaw)
    if (beforeRaw !== null && !before) return ctx.refuse(method, path, 400, "invalid_cursor", "Invalid transcript cursor.")
    const body = await client.readForGeneration(target, "transcript",
      { limit: CLOUD_TRANSCRIPT_LIMIT, ...(before ? { before } : {}) }, init?.signal ?? undefined)
    ctx.note(method, path, "relay", undefined, { word: "transcript" })
    return json(200, transcriptPage(body, session))
  }
  const view = url.searchParams.get("view")
  if (view?.startsWith("tool-v1:") || view?.startsWith("tool-v1z:") || view?.startsWith("entry-v1:") || view?.startsWith("entry-v1z:")) {
    const body = await ctx.connected().readForGeneration!(await ctx.coherentSession(session, init?.signal),
      "transcript", { limit: CLOUD_TRANSCRIPT_LIMIT, view }, init?.signal ?? undefined)
    ctx.note(method, path, "relay", undefined, { word: "transcript" })
    return json(200, body)
  }
  if (url.searchParams.has("after")) {
    return ctx.refuse(method, path, 501, "cloud_not_carried", "Appended transcript reads are not carried over Clawdline Cloud.")
  }
  const beforeRaw = url.searchParams.get("before")
  const before = historyCursor(beforeRaw)
  if (beforeRaw !== null && !before) return ctx.refuse(method, path, 400, "invalid_cursor", "Invalid transcript cursor.")
  if (before) {
    const revision = url.searchParams.get("revision") || undefined
    const client = ctx.connected()
    if (ctx.classicStatus ? !client.transcriptPageForGeneration : !client._read) {
      return ctx.refuse(method, path, 501, "cloud_not_carried", "This console cannot read earlier messages.")
    }
    const body = ctx.classicStatus
      ? await client.transcriptPageForGeneration!(await ctx.coherentSession(session, init?.signal), before, init?.signal ?? undefined, revision)
      : await client._read?.({ machine: ctx.machine, session }, "transcript",
        { limit: CLOUD_TRANSCRIPT_LIMIT, before, ...(revision ? { revision } : {}), priority: "foreground" },
        `transcript.before.${before}${revision ? `.revision.${revision}` : ""}`, undefined, { signal: init?.signal ?? undefined })
    const page = transcriptPage(body, session)
    ctx.note(method, path, "relay", undefined, { word: "transcript" })
    return json(200, page)
  }
  const fresh = init?.cache === "no-store" || init?.cache === "reload" || init?.cache === "no-cache"
  const { page, reused } = await ctx.transcript(session, fresh, init?.signal)
  const word: CarriedWord = "transcript"
  ctx.note(method, path, reused ? "cache" : "relay", undefined, { word })
  return json(200, page)
}

async function handleHealthRead(ctx: ReadDispatchContext, _url: URL, method: string, path: string): Promise<Response> {
  const client = ctx.connected()
  if (typeof client.machines !== "function") {
    return ctx.refuse(method, path, 503, "machine_freshness_unavailable", "This console cannot measure whether the chosen machine is current.")
  }
  const answer = await client.machines()
  const machine = answer.machines.find((row) => row.id === ctx.machine)
  if (!machine) {
    return ctx.refuse(method, path, 503, "machine_not_reported", "The chosen machine has not reported to this account.")
  }
  if (machine.freshness !== "current") {
    const code = machine.freshness === "stale" ? "machine_stale" : "machine_freshness_unknown"
    return ctx.refuse(method, path, 503, code, "The chosen machine is not currently reporting through Clawdline Cloud.")
  }
  const app = machineApp(client, ctx.machine)
  const health: Health = {
    at: Math.floor(ctx.now() / 1000),
    authed: true,
    ok: true,
    password: false,
    served_by: "cloud-machine-via-relay",
    ...app,
    ...(app.version === undefined && !machineDescribed(client, ctx.machine) ? { version_pending: true } : {}),
  }
  ctx.note(method, path, "local")
  return json(200, health)
}

async function handlePersonasRead(ctx: ReadDispatchContext, url: URL, method: string, path: string, init: RequestInit | undefined): Promise<Response> {
  const q = ctx.only(url, path, "machine", "view")
  const machine = q.machine || ctx.machine
  if (q.view && q.view !== "display-v1") {
    return ctx.refuse(method, path, 400, "invalid_persona_view", "Use display-v1 and a SHA-256 catalog version.", "http.f5873bd0885dfca2")
  }
  const client = await ctx.connectedFor(init?.signal)
  const descriptor = descriptorObject(descriptorObject(client?.orchestratorSnapshots?.get(machine))?.machine)
  if (q.view !== "display-v1" || descriptor?.persona_display_v1 !== true) {
    return ctx.machineRead(init?.signal, method, path, "personas", {}, machine)
  }
  const scope = client?.account && client.deviceID ? JSON.stringify([client.account, client.deviceID, machine]) : null
  const ask = (fields: Record<string, unknown>) => ctx.machineRead(init?.signal, method, path, "personas", fields, machine)
  let response: Response
  try {
    response = await readPersonaDisplay(ask, scope, init?.signal)
  } catch (error) {
    if (!init?.signal?.aborted && ["malformed_read", "unknown_command"].includes(failureCode(error))) {
      return ctx.machineRead(init?.signal, method, path, "personas", {}, machine)
    }
    throw error
  }
  if (!response.ok && !init?.signal?.aborted) {
    const body = await response.clone().json().catch(() => null) as { error?: string; code?: string } | null
    if (["malformed_read", "unknown_command"].includes(body?.error ?? body?.code ?? "")) {
      return ctx.machineRead(init?.signal, method, path, "personas", {}, machine)
    }
  }
  return response
}

function simpleMachineRead(word: CarriedWord): ExactReadHandler {
  return (ctx, url, method, path, init) => {
    ctx.only(url, path)
    return ctx.machineRead(init?.signal, method, path, word, {})
  }
}

const EXACT_READ_HANDLERS: Readonly<Record<string, ExactReadHandler>> = {
  "/v1/voice/copilot-github-changes": (ctx, url, method, path, init) => {
    const q = ctx.only(url, path, "session", "conversation", "range", "since", "until")
    return ctx.machineRead(init?.signal, method, path, "copilot-github-changes", {
      target: q.session ?? "", conversation: q.conversation ?? "", range: q.range ?? "",
      ...(q.since === undefined ? {} : { since: q.since }),
      ...(q.until === undefined ? {} : { until: q.until }),
    }, unopenedMachine(init) ?? undefined)
  },
  "/v1/usage/overview": (ctx, url, method, path, init) => {
    const body = usageOverviewQuery(url.searchParams)
    if (!body) return ctx.refuse(method, path, 400, "invalid_query", "Usage overview accepts days=7 or days=28 and one project.")
    return ctx.machineRead(init?.signal, method, path, "usage.overview", body)
  },
  "/v1/tool-library": simpleMachineRead("tools.catalog"),
  "/v1/squad/catalog": simpleMachineRead("squad.catalog"),
  "/v1/squad/scopes": simpleMachineRead("squad.scopes"),
  "/v1/squad/skill-sources": (ctx, url, method, path, init) => {
    const q = ctx.only(url, path, "provider", "place_id", "id", "folder")
    if (!q.provider || !["project", "claude-code", "codex"].includes(q.provider) ||
      (!!q.id !== !!q.folder) || (q.folder && q.folder !== "true" && q.folder !== "false")) {
      return ctx.refuse(method, path, 400, "invalid_source", "Choose a listed skill source.")
    }
    return ctx.machineRead(init?.signal, method, path, "squad.skill-sources", q)
  },
  "/v1/squad/settings": (ctx, url, method, path, init) => {
    const q = ctx.only(url, path, "place_id", "scope_id", "machine")
    if (q.place_id && q.scope_id) return ctx.refuse(method, path, 400, "scope_mismatch", "Name one Project scope.")
    return ctx.machineRead(init?.signal, method, path, "squad.settings",
      q.place_id ? { place_id: q.place_id } : q.scope_id ? { scope_id: q.scope_id } : {}, q.machine || ctx.machine)
  },
  "/v1/squad/session-snapshots": (ctx, url, method, path, init) => {
    const q = ctx.only(url, path, "conversation", "machine")
    const machine = q.machine || ctx.machine
    const conversations = squadEventConversations(url.searchParams.getAll("conversation"), MAX_SQUAD_SNAPSHOT_CONVERSATIONS)
    if (!conversations?.length) {
      return ctx.refuse(method, path, 400, "bad_request", "Name 1 to " + MAX_SQUAD_SNAPSHOT_CONVERSATIONS + " conversations, each non-empty and printable.")
    }
    const activeClient = ctx.currentClient()
    return readSquadSessionSnapshots(conversations, activeClient && machineApp(activeClient, machine).api_level,
      ctx.machineImplements("squad-session-snapshots", machine, activeClient),
      (word, body) => ctx.machineRead(init?.signal, method, path, word, body, machine))
  },
  "/v1/squad/session-bindings": simpleMachineRead("squad-session-bindings"),
  "/v1/squad/events/head": (ctx, url, method, path, init) => {
    const machine = ctx.only(url, path, "machine").machine || ctx.machine
    return ctx.machineRead(init?.signal, method, path, "squad-event-head", {}, machine)
  },
  "/v1/squad/events": handleSquadEventsRead,
  "/v1/sessions": async (ctx, url, method, path, init) => {
    if (url.searchParams.has("look")) {
      const look = ctx.only(url, path, "look").look ?? ""
      if (!look) return ctx.refuse(method, path, 400, "invalid_session", "No Session was named to read again.")
      ctx.clearQuestionAsked()
      return ctx.askRow(init?.signal, method, path, look, unopenedMachine(init) ?? ctx.machine)
    }
    ctx.note(method, path, "local")
    return json(200, await ctx.initialSnapshot(init?.signal, new Headers(init?.headers).get("X-Clawdline-Initial-Read") === "1"))
  },
  "/v1/orchestrator/tasks": async (ctx, _url, method, path) => {
    const client = ctx.connected()
    if (typeof client.tasks !== "function") {
      return ctx.refuse(method, path, 501, "cloud_not_carried", "This console cannot read this machine's dispatched work.")
    }
    const list = taskList(await client.tasks(), ctx.machine, Math.floor(ctx.now() / 1000))
    ctx.note(method, path, "local")
    return json(200, list)
  },
  "/v1/orchestrator/leases": simpleMachineRead("coordination.leases"),
  "/v1/orchestrator/waits": simpleMachineRead("coordination.waits"),
  "/v1/orchestrator/pauses": simpleMachineRead("coordination.pauses"),
  "/v1/orchestrator/schedules": (ctx, url, method, path, init) => ctx.scheduleList(method, path, url, init?.signal ?? undefined),
  "/v1/playbook-project": (ctx, url, method, path, init) => {
    const selectedSession = url.searchParams.get("session")
    if (!selectedSession) return ctx.refuse(method, path, 400, "bad_request", "No session was named.")
    return ctx.machineRead(init?.signal, method, path, "session-snippets", { row: selectedSession })
  },
  "/v1/snippets": (ctx, url, method, path) => handleSnippetsRead(ctx, url, method, path),
  "/v1/transcript": handleTranscriptRead,
  "/v1/health": handleHealthRead,
  "/v1/update": simpleMachineRead("update"),
  "/v1/push/key": async (ctx, _url, method, path) => {
    const client = ctx.connected()
    if (typeof client.pushKey !== "function") {
      return ctx.refuse(method, path, 501, "cloud_not_carried", "This console cannot ask this machine for a notification key.")
    }
    const key = await client.pushKey()
    ctx.note(method, path, "relay", undefined, { word: "push-key" })
    return json(200, key)
  },
  "/v1/board": (ctx, url, method, path, init) => {
    const q = ctx.only(url, path, "project", "item")
    return ctx.machineRead(init?.signal, method, path, "board", { project: q.project ?? "", item: q.item ?? "" })
  },
  "/v1/work/proposals": (ctx, url, method, path, init) => {
    const q = ctx.only(url, path, "project")
    return ctx.machineRead(init?.signal, method, path, "work.proposals", { project: q.project ?? "" })
  },
  "/v1/work/decisions": (ctx, url, method, path, init) => {
    const q = ctx.only(url, path, "machine")
    return ctx.machineRead(init?.signal, method, path, "work.decisions", {}, q.machine || undefined)
  },
  "/v1/work/digests": (ctx, url, method, path, init) => {
    const q = ctx.only(url, path, "kind")
    return ctx.machineRead(init?.signal, method, path, "work.digests", { kind: q.kind ?? "" })
  },
  "/v1/work/v2/items": (ctx, url, method, path, init) =>
    readWorkV2ItemsRoute({
      machine: ctx.machine,
      only: ctx.only,
      refuse: (m, p, s, c, d) => ctx.refuse(m, p, s, c, d),
      connected: ctx.connected,
      machineImplements: ctx.machineImplements,
      machineRead: ctx.machineRead,
    }, url, path, method, init?.signal),
  "/v1/work/v2/proposals": (ctx, url, method, path, init) => {
    const q = ctx.only(url, path, "state", "machine")
    return ctx.machineRead(init?.signal, method, path, "work.v2.proposals", { state: q.state ?? "" }, q.machine || undefined)
  },
  "/v1/projects": simpleMachineRead("projects"),
  "/v1/project-folders": (ctx, url, method, path, init) => {
    const q = ctx.only(url, path, "path", "machine")
    return ctx.machineRead(init?.signal, method, path, "project-folders", { path: q.path ?? "" }, q.machine || undefined)
  },
  "/v1/personas": handlePersonasRead,
  "/v1/project-sync/manifest": simpleMachineRead("project-manifest"),
  "/v1/project-sync/entry": (ctx, url, method, path, init) => {
    const q = ctx.only(url, path, "repo")
    return ctx.machineRead(init?.signal, method, path, "project-entry", { repo: q.repo ?? "" })
  },
  "/v1/project-sync/mirror": simpleMachineRead("project-mirror"),
  "/v1/strings": async (ctx, _url, method, path) => {
    const words = ctx.strings ? await ctx.strings() : {}
    ctx.note(method, path, "local", Object.keys(words).length ? undefined : "no_catalog")
    return json(200, words)
  },
}

export function dispatchGetRead(
  ctx: ReadDispatchContext,
  url: URL,
  method: string,
  path: string,
  init: RequestInit | undefined,
): Promise<Response> | Response {
  const projectMatch = dispatchProjectRead(ctx, url, method, path, init?.signal)
  if (projectMatch) return projectMatch
  const sessionMatch = dispatchSessionPatternRead(ctx, url, method, path, init?.signal)
  if (sessionMatch) return sessionMatch
  const workMatch = dispatchWorkAndSquadPatternRead(ctx, url, method, path, init?.signal)
  if (workMatch) return workMatch
  const exact = Object.hasOwn(EXACT_READ_HANDLERS, path) ? EXACT_READ_HANDLERS[path] : undefined
  if (exact) return exact(ctx, url, method, path, init)
  return ctx.refuse(method, path, 501, "cloud_not_carried", ctx.notCarried(method, path))
}

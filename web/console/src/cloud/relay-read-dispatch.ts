import type { Health } from "@clawdline/contract"
import type { CarriedWord } from "./carry.js"
import { usageOverviewQuery } from "./carry.ts"
import type { CloudReadClient } from "./cloud-client-contract.js"
import type { RelayReader } from "./relay-reader.ts"
import { MAX_SQUAD_EVENT_CONVERSATIONS, MAX_SQUAD_SNAPSHOT_CONVERSATIONS } from "../session/skill-event-bounds.ts"
import { readPersonaDisplay } from "./persona-cache.ts"
import { readSquadSessionSnapshots } from "./squad-session-snapshots.ts"
import { isUnopenedRead, unopenedMachine } from "./unopened-read.ts"
import {
  AbandonedRead,
  abandonable,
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
  scheduleDetailID,
} from "./relay-read-helpers.ts"

export type ReadDispatchContext = ReturnType<RelayReader["readDispatchContext"]>

type ReadResponse = Response | Promise<Response>

function readRequest(ctx: ReadDispatchContext, url: URL, method: string, path: string, init?: RequestInit) {
  const signal = init?.signal
  return {
    ctx, url, method, path, init, signal,
    only: (...fields: string[]) => ctx.only(url, path, ...fields),
    refuse: (status: number, code: string, detail: string, detailKey?: string) =>
      ctx.refuse(method, path, status, code, detail, detailKey),
    read: (word: CarriedWord, body: Record<string, unknown> = {}, machine?: string) =>
      ctx.machineRead(signal, method, path, word, body, machine),
    answer: (body: unknown, source: "local" | "cache" | "relay", word?: CarriedWord, code?: string) => {
      ctx.note(method, path, source, code, word ? { word } : undefined)
      return json(200, body)
    },
    session: (id: string, word: CarriedWord, fields: Record<string, unknown>,
      readLegacy: (client: CloudReadClient, identity: { machine: string; session: string }) => Promise<unknown> | undefined) =>
      ctx.sessionRead(signal, method, path, word, (client) => ctx.fleetTarget()
        ? ctx.coherentSession(id, signal, word).then((target) => client.readForGeneration?.(target, word, fields, signal ?? undefined))
        : readLegacy(client, { machine: ctx.machine, session: id })),
  }
}

type ReadRequest = ReturnType<typeof readRequest>
type ExactReadHandler = (req: ReadRequest) => ReadResponse
type PatternRead = (req: ReadRequest) => ReadResponse | null

function patternRead<T>(match: (path: string) => T | null, answer: (req: ReadRequest, match: T) => ReadResponse): PatternRead {
  return (req) => {
    const captured = match(req.path)
    return captured ? answer(req, captured) : null
  }
}

function readerPlace(req: ReadRequest, projectID: string | (() => string), machine = req.ctx.machine, codegraph = false): string {
  const client = req.ctx.connected()
  if (typeof client._place !== "function") {
    throw Object.assign(new Error(codegraph ? "This console cannot resolve this Project." : "the Cloud client cannot resolve this Project"),
      { code: "cloud_not_carried", status: 501 })
  }
  const place = client._place(typeof projectID === "function" ? projectID() : projectID)
  if (place.machine !== machine) {
    throw Object.assign(new Error(codegraph ? "This Project belongs to another machine." : "this Project belongs to another machine"),
      { code: "cloud_project_machine_mismatch", status: 409 })
  }
  return place.id
}

function projectRead(suffix: string, word: CarriedWord): PatternRead {
  return patternRead((path) => projectUnifyRoute(path, suffix), (req, project) => {
    req.only()
    return req.read(word, { project: readerPlace(req, project, undefined, suffix === "codegraph") })
  })
}

const PROJECT_MEMORY = /^\/v1\/projects\/([^/]+)\/(memory-dream|memory-search|memory)(?:\/([a-z0-9-]{1,64}))?$/u
function readProjectMemory(req: ReadRequest, [, rawProject, action, entry]: RegExpExecArray): ReadResponse {
  const search = action === "memory-search"
  const q = search ? req.only("query") : req.only()
  const project = readerPlace(req, () => decodeURIComponent(rawProject))
  const word = search ? "project-memory-search" : action === "memory-dream" ? "project-memory-dream"
    : entry ? "project-memory-read" : "project-memory-list"
  return req.read(word, { project, ...(entry ? { entry } : {}), ...(search ? { query: q.query ?? "" } : {}) })
}

function readAgent(req: ReadRequest, { session, agent }: NonNullable<ReturnType<typeof sessionAgent>>): ReadResponse {
  const q = req.only("limit", "before")
  req.ctx.window(req.path, "limit", q.limit, CLOUD_AGENT_LIMIT)
  const before = historyCursor(q.before)
  if (q.before !== undefined && !before) return req.refuse(400, "invalid_cursor", "Invalid transcript cursor.")
  const fields = { agent, limit: CLOUD_AGENT_LIMIT, ...(before ? { before } : {}) }
  const signal = req.signal ?? undefined
  return req.session(session, "agent", fields, (client, identity) => before
    ? client._read?.(identity, "agent", fields, `agent:${agent}.before.${before}`, undefined, { signal })
    : client.agent?.(identity, agent, signal))
}

function prefixRead(prefix: string, answer: (req: ReadRequest, rest: string) => ReadResponse): PatternRead {
  return (req) => req.path.startsWith(prefix) ? answer(req, req.path.slice(prefix.length)) : null
}

function capturedMachineRead(match: (path: string) => string, word: CarriedWord, field: string,
  selectMachine = false): PatternRead {
  return patternRead(match, (req, id) => {
    const { machine } = selectMachine ? req.only("machine") : req.only()
    return req.read(word, { [field]: id }, machine || undefined)
  })
}

const PATTERN_READS: readonly PatternRead[] = [
  projectRead("devstack", "project-devstack"),
  projectRead("codegraph", "project-codegraph"),
  projectRead("antigravity-consent", "project-antigravity-consent-status"),
  projectRead("unify", "project-unify-plan"),
  patternRead((path) => {
    const match = PROJECT_MEMORY.exec(path)
    return match && (match[2] === "memory" || !match[3]) ? match : null
  }, readProjectMemory),
  patternRead(projectFileRoute, (req, { project, file }) => {
    req.only()
    return req.read(file ? "project-file-read" : "project-file-list",
      { project: readerPlace(req, project), ...(file ? { file } : {}) })
  }),
  patternRead(projectOpsRoute, (req, { project, entry }) => {
    const q = entry === "setup" ? req.only("probe") : req.only()
    const scope = { project: readerPlace(req, project) }
    if (!entry) return req.read("project-ops-list", scope)
    if (entry === "setup") return req.read("project-ops-setup", { ...scope, ...(q.probe === undefined ? {} : { probe: q.probe }) })
    return req.read("project-ops-read", { ...scope, entry })
  }),
  patternRead(projectTreeRoute, (req, { project, file }) => {
    const key = file ? "path" : "directory"
    const q = req.only(key)
    return req.read(file ? "project-tree-read" : "project-tree-list", { project: readerPlace(req, project), [key]: q[key] ?? "" })
  }),
  patternRead((path) => /^\/v1\/sessions\/([^/]+)\/codegraph$/u.exec(path), (req, [, rawID]) => {
    req.only()
    return req.session(decodeURIComponent(rawID), "session-codegraph", {},
      (client, identity) => client._read?.(identity, "session-codegraph", {}, "session-codegraph"))
  }),
  capturedMachineRead(worktreeLifecycleProject, "project-worktree-lifecycle", "project"),
  patternRead((path) => /^\/v1\/orchestrator\/tasks\/([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\/record$/u.exec(path),
    (req, [, id]) => req.read("child-task-record", { id }, req.only("machine").machine || undefined)),
  capturedMachineRead(scheduleDetailID, "schedule", "id", true),
  patternRead(sessionAgent, readAgent),
  patternRead(sessionShell, (req, { session, shell }) => {
    req.ctx.window(req.path, "bytes", req.only("bytes").bytes, CLOUD_SHELL_BYTES)
    return req.session(session, "shell", { shell, bytes: CLOUD_SHELL_BYTES }, (client, identity) => client.shell?.(identity, shell))
  }),
  patternRead(workV2SessionTodosTerminal, (req, terminal) => {
    const { summary } = req.only("summary")
    if (summary && summary !== "1") return req.refuse(400, "invalid_summary", "Summary must be 1.")
    return req.read("work.v2.session-todos", { terminal, ...(summary ? { summary: true } : {}) })
  }),
  capturedMachineRead(workV2HumanInterventionConversation, "work.v2.human-interventions", "terminal"),
  prefixRead("/v1/work/decisions/", (req, id) => {
    const { machine } = req.only("machine")
    return /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(id)
      ? req.read("work.decision", { id }, machine || undefined)
      : req.refuse(404, "not_found", "No such decision route.")
  }),
  prefixRead("/v1/squad/definitions/", (req, rawID) => {
    const { version } = req.only("version")
    const id = decodeURIComponent(rawID)
    if (!id || id.includes("/")) return req.refuse(404, "unknown_definition", "No definition has that ID.")
    return req.read("squad.definition", { definition_id: id, ...(version ? { version } : {}) })
  }),
  prefixRead("/v1/squad/session-snapshots/", (req, rawConversation) => {
    const machine = req.only("machine").machine || req.ctx.machine
    const conversation = decodeURIComponent(rawConversation)
    if (!conversation || conversation.includes("/")) return req.refuse(404, "snapshot_not_found", "No role snapshot belongs to that conversation.")
    return req.read("squad-session-snapshot", { conversation }, machine)
  }),
  capturedMachineRead((path) => workV2ItemActionID(path, "gate-export"), "work.v2.gate-export", "id"),
  capturedMachineRead(workV2ItemID, "work.v2.item", "id", true),
]

function handleWorkV2Items(req: ReadRequest): ReadResponse {
  const { view, status, q, cursor, machine, project } = req.only("project", "status", "q", "cursor", "view", "machine")
  if (view && view !== "cards-v1") return req.refuse(400, "bad_request", "Unknown board query field.")
  const target = machine || req.ctx.machine
  const fields = { project: project ? readerPlace(req, project, target) : "", ...(cursor ? { cursor } : {}) }
  const search = { ...fields, status: status ?? "open", query: q ?? "" }
  if (view === "cards-v1" && req.ctx.machineImplements("work.v2.cards", target)) {
    return req.read("work.v2.cards", search, machine || undefined)
  }
  return status !== undefined || q !== undefined
    ? req.read("work.v2.search", search, machine || undefined)
    : req.read("work.v2.items", fields, machine || undefined)
}

async function handleSquadEventsRead(req: ReadRequest): Promise<Response> {
  const { ctx, url } = req
  const q = req.only("after", "limit", "conversation", "machine")
  const machine = q.machine || ctx.machine
  const after = q.after ?? "0", limit = q.limit ?? "50"
  if (!/^(0|[1-9][0-9]*)$/.test(after) || !/^[1-9][0-9]*$/.test(limit) || !Number.isSafeInteger(Number(after)) || !Number.isSafeInteger(Number(limit))) {
    return req.refuse(400, "invalid_cursor", "The squad event cursor or limit is invalid.")
  }
  if (url.searchParams.has("conversation")) {
    const conversations = squadEventConversations(url.searchParams.getAll("conversation"))
    if (!conversations) {
      return req.refuse(400, "bad_request", "Name at most " + MAX_SQUAD_EVENT_CONVERSATIONS + " conversations, each non-empty and printable.")
    }
    if (ctx.machineImplements("squad-events.conversations", machine)) {
      return req.read("squad-events.conversations",
        { after: Number(after), limit: Number(limit), conversations: conversations.join(",") }, machine)
    }
    const reply = await req.read("squad-events", { after: Number(after), limit: Number(limit) }, machine)
    if (!reply.ok) return reply
    const page = await reply.json() as Record<string, unknown> | null
    return json(200, page && typeof page === "object" ? { ...page, unfiltered: true } : page)
  }
  return req.read("squad-events", { after: Number(after), limit: Number(limit) }, machine)
}

async function handleScheduleRead(req: ReadRequest): Promise<Response> {
  const { machine } = req.only("machine")
  const { ctx, signal } = req
  const client = await ctx.connectedFor(signal)
  if (signal?.aborted) throw new AbandonedRead("schedules")
  if (!client) return ctx.reconnecting(req.method, req.path)
  if (typeof client.schedules !== "function")
    return req.refuse(501, "cloud_not_carried", "This console cannot read this machine's schedules.")

  const options = { fresh: true, ...(machine ? { machine } : {}), ...(signal ? { signal } : {}) }
  const answer = await abandonable(client.schedules(options), signal, "schedules")
  // A partial fan-out preserves the owning machine and its refusal code.
  const unanswered = [
    ...(answer.unanswered ?? []).flatMap((row) => typeof row?.machine === "string" && row.machine
      ? [{ machine: row.machine, label: row.label ?? row.machine, code: failureCode(row.error) }] : []),
    ...(answer.unconfirmed ?? []).map((id) => ({ machine: id, label: id, code: "cloud_read_unavailable" })),
  ]
  const schedules = (answer.schedules ?? []).filter((row) => typeof row?.machine === "string" && row.machine &&
    (!machine || row.machine === machine))
  return req.answer({ schedules, at: answer.at || Math.floor(ctx.now() / 1000), unanswered }, "relay", "schedules")
}

async function handleSnippetsRead(req: ReadRequest): Promise<Response> {
  const { ctx, url } = req
  const query = url.searchParams
  const playbooks = query.has("machine") && !query.has("session")
  const session = query.get("session")
  if (!playbooks && !session) return req.refuse(400, "bad_request", "No session was named.")
  const machine = playbooks ? query.get("machine") || ctx.machine : ctx.machine
  const client = ctx.connected()
  if (typeof client.snippets !== "function") {
    const message = playbooks ? "This console cannot read Playbooks." : "This console cannot read this machine's snippets."
    return req.refuse(501, "cloud_not_carried", message)
  }
  const answer = await client.snippets(playbooks ? undefined : { machine, session: session! }, { fresh: true })
  return req.answer({ snippets: (answer.snippets ?? []).filter((row) => row?.machine === machine) }, "relay", "snippets")
}

async function handleTranscriptRead(req: ReadRequest): Promise<Response> {
  const { ctx, url, init } = req
  const session = url.searchParams.get("session")
  if (!session) return req.refuse(400, "bad_request", "No session was named.")
  const beforeRaw = url.searchParams.get("before")
  const before = historyCursor(beforeRaw)
  const invalidCursor = () => req.refuse(400, "invalid_cursor", "Invalid transcript cursor.")
  const transcript = (body: unknown) => req.answer(transcriptPage(body, session), "relay", "transcript")
  if (isUnopenedRead(init) && !url.searchParams.has("after") && !url.searchParams.has("view")) {
    const machine = unopenedMachine(init) ?? ctx.machine
    const target = await ctx.resolveSession?.(machine, session)
    const client = ctx.connected()
    if (!target || target.machineID !== machine || target.sessionID !== session || !client.readForGeneration) {
      return req.refuse(409, "execution_target_required", "This Session's current execution cannot be verified.")
    }
    if (beforeRaw !== null && !before) return invalidCursor()
    const body = await client.readForGeneration(target, "transcript",
      { limit: CLOUD_TRANSCRIPT_LIMIT, ...(before ? { before } : {}) }, init?.signal ?? undefined)
    return transcript(body)
  }
  const view = url.searchParams.get("view")
  if (view?.startsWith("tool-v1:") || view?.startsWith("tool-v1z:") || view?.startsWith("entry-v1:") || view?.startsWith("entry-v1z:")) {
    const body = await ctx.connected().readForGeneration!(await ctx.coherentSession(session, init?.signal),
      "transcript", { limit: CLOUD_TRANSCRIPT_LIMIT, view }, init?.signal ?? undefined)
    return req.answer(body, "relay", "transcript")
  }
  if (url.searchParams.has("after")) {
    return req.refuse(501, "cloud_not_carried", "Appended transcript reads are not carried over Clawdline Cloud.")
  }
  if (beforeRaw !== null && !before) return invalidCursor()
  if (before) {
    const revision = url.searchParams.get("revision") || undefined
    const client = ctx.connected()
    if (ctx.classicStatus ? !client.transcriptPageForGeneration : !client._read) {
      return req.refuse(501, "cloud_not_carried", "This console cannot read earlier messages.")
    }
    const body = ctx.classicStatus
      ? await client.transcriptPageForGeneration!(await ctx.coherentSession(session, init?.signal), before, init?.signal ?? undefined, revision)
      : await client._read?.({ machine: ctx.machine, session }, "transcript",
        { limit: CLOUD_TRANSCRIPT_LIMIT, before, ...(revision ? { revision } : {}), priority: "foreground" },
        `transcript.before.${before}${revision ? `.revision.${revision}` : ""}`, undefined, { signal: init?.signal ?? undefined })
    return transcript(body)
  }
  const fresh = init?.cache === "no-store" || init?.cache === "reload" || init?.cache === "no-cache"
  const { page, reused } = await ctx.transcript(session, fresh, init?.signal)
  return req.answer(page, reused ? "cache" : "relay", "transcript")
}

async function handleHealthRead(req: ReadRequest): Promise<Response> {
  const { ctx } = req
  const client = ctx.connected()
  if (typeof client.machines !== "function") {
    return req.refuse(503, "machine_freshness_unavailable", "This console cannot measure whether the chosen machine is current.")
  }
  const answer = await client.machines()
  const machine = answer.machines.find((row) => row.id === ctx.machine)
  if (!machine) {
    return req.refuse(503, "machine_not_reported", "The chosen machine has not reported to this account.")
  }
  if (machine.freshness !== "current") {
    const code = machine.freshness === "stale" ? "machine_stale" : "machine_freshness_unknown"
    return req.refuse(503, code, "The chosen machine is not currently reporting through Clawdline Cloud.")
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
  return req.answer(health, "local")
}

async function handlePersonasRead(req: ReadRequest): Promise<Response> {
  const { ctx, init } = req
  const q = req.only("machine", "view")
  const machine = q.machine || ctx.machine
  if (q.view && q.view !== "display-v1") {
    return req.refuse(400, "invalid_persona_view", "Use display-v1 and a SHA-256 catalog version.", "http.f5873bd0885dfca2")
  }
  const client = await ctx.connectedFor(init?.signal)
  const descriptor = descriptorObject(descriptorObject(client?.orchestratorSnapshots?.get(machine))?.machine)
  const ask = (fields: Record<string, unknown> = {}) => req.read("personas", fields, machine)
  if (q.view !== "display-v1" || descriptor?.persona_display_v1 !== true) return ask()
  const scope = client?.account && client.deviceID ? JSON.stringify([client.account, client.deviceID, machine]) : null
  let response: Response
  try {
    response = await readPersonaDisplay(ask, scope, init?.signal)
  } catch (error) {
    if (!init?.signal?.aborted && ["malformed_read", "unknown_command"].includes(failureCode(error))) {
      return ask()
    }
    throw error
  }
  if (!response.ok && !init?.signal?.aborted) {
    const body = await response.clone().json().catch(() => null) as { error?: string; code?: string } | null
    if (["malformed_read", "unknown_command"].includes(body?.error ?? body?.code ?? "")) {
      return ask()
    }
  }
  return response
}

function machineRead(word: CarriedWord, fields: readonly string[] = [], selectMachine = false): ExactReadHandler {
  return (req) => {
    const q = req.only(...fields, ...(selectMachine ? ["machine"] : []))
    const body = Object.fromEntries(fields.map((key) => [key, q[key] ?? ""]))
    return req.read(word, body, selectMachine ? q.machine || undefined : undefined)
  }
}

const EXACT_READ_HANDLERS: Readonly<Record<string, ExactReadHandler>> = {
  "/v1/voice/copilot-github-changes": (req) => {
    const { init } = req
    const q = req.only("session", "conversation", "range", "since", "until")
    return req.read("copilot-github-changes", {
      target: q.session ?? "", conversation: q.conversation ?? "", range: q.range ?? "",
      ...(q.since === undefined ? {} : { since: q.since }),
      ...(q.until === undefined ? {} : { until: q.until }),
    }, unopenedMachine(init) ?? undefined)
  },
  "/v1/usage/overview": (req) => {
    const { url } = req
    const body = usageOverviewQuery(url.searchParams)
    if (!body) return req.refuse(400, "invalid_query", "Usage overview accepts days=7 or days=28 and one project.")
    return req.read("usage.overview", body)
  },
  "/v1/tool-library": machineRead("tools.catalog"),
  "/v1/squad/catalog": machineRead("squad.catalog"),
  "/v1/squad/scopes": machineRead("squad.scopes"),
  "/v1/squad/skill-sources": (req) => {
    const q = req.only("provider", "place_id", "id", "folder")
    if (!q.provider || !["project", "claude-code", "codex"].includes(q.provider) ||
      (!!q.id !== !!q.folder) || (q.folder && q.folder !== "true" && q.folder !== "false")) {
      return req.refuse(400, "invalid_source", "Choose a listed skill source.")
    }
    return req.read("squad.skill-sources", q)
  },
  "/v1/squad/settings": (req) => {
    const { ctx } = req
    const q = req.only("place_id", "scope_id", "machine")
    if (q.place_id && q.scope_id) return req.refuse(400, "scope_mismatch", "Name one Project scope.")
    return req.read("squad.settings",
      q.place_id ? { place_id: q.place_id } : q.scope_id ? { scope_id: q.scope_id } : {}, q.machine || ctx.machine)
  },
  "/v1/squad/session-snapshots": (req) => {
    const { ctx, url } = req
    const q = req.only("conversation", "machine")
    const machine = q.machine || ctx.machine
    const conversations = squadEventConversations(url.searchParams.getAll("conversation"), MAX_SQUAD_SNAPSHOT_CONVERSATIONS)
    if (!conversations?.length) {
      return req.refuse(400, "bad_request", "Name 1 to " + MAX_SQUAD_SNAPSHOT_CONVERSATIONS + " conversations, each non-empty and printable.")
    }
    const activeClient = ctx.currentClient()
    return readSquadSessionSnapshots(conversations, activeClient && machineApp(activeClient, machine).api_level,
      ctx.machineImplements("squad-session-snapshots", machine, activeClient),
      (word, body) => req.read(word, body, machine))
  },
  "/v1/squad/session-bindings": machineRead("squad-session-bindings"),
  "/v1/squad/events/head": (req) => {
    const { ctx } = req
    const machine = req.only("machine").machine || ctx.machine
    return req.read("squad-event-head", {}, machine)
  },
  "/v1/squad/events": handleSquadEventsRead,
  "/v1/sessions": async (req) => {
    const { ctx, url, init } = req
    if (url.searchParams.has("look")) {
      const look = req.only("look").look ?? ""
      if (!look) return req.refuse(400, "invalid_session", "No Session was named to read again.")
      ctx.clearQuestionAsked()
      return ctx.askRow(req.signal, req.method, req.path, look, unopenedMachine(init) ?? ctx.machine)
    }
    ctx.note(req.method, req.path, "local")
    return json(200, await ctx.initialSnapshot(init?.signal, new Headers(init?.headers).get("X-Clawdline-Initial-Read") === "1"))
  },
  "/v1/orchestrator/tasks": async (req) => {
    const { ctx } = req
    const client = ctx.connected()
    if (typeof client.tasks !== "function") {
      return req.refuse(501, "cloud_not_carried", "This console cannot read this machine's dispatched work.")
    }
    const list = taskList(await client.tasks(), ctx.machine, Math.floor(ctx.now() / 1000))
    return req.answer(list, "local")
  },
  "/v1/orchestrator/leases": machineRead("coordination.leases"),
  "/v1/orchestrator/waits": machineRead("coordination.waits"),
  "/v1/orchestrator/pauses": machineRead("coordination.pauses"),
  "/v1/orchestrator/schedules": handleScheduleRead,
  "/v1/playbook-project": (req) => {
    const { url } = req
    const selectedSession = url.searchParams.get("session")
    if (!selectedSession) return req.refuse(400, "bad_request", "No session was named.")
    return req.read("session-snippets", { row: selectedSession })
  },
  "/v1/snippets": handleSnippetsRead,
  "/v1/transcript": handleTranscriptRead,
  "/v1/health": handleHealthRead,
  "/v1/update": machineRead("update"),
  "/v1/push/key": async (req) => {
    const { ctx } = req
    const client = ctx.connected()
    if (typeof client.pushKey !== "function") {
      return req.refuse(501, "cloud_not_carried", "This console cannot ask this machine for a notification key.")
    }
    const key = await client.pushKey()
    return req.answer(key, "relay", "push-key")
  },
  "/v1/board": machineRead("board", ["project", "item"]),
  "/v1/work/proposals": machineRead("work.proposals", ["project"]),
  "/v1/work/decisions": machineRead("work.decisions", [], true),
  "/v1/work/digests": machineRead("work.digests", ["kind"]),
  "/v1/work/v2/items": handleWorkV2Items,
  "/v1/work/v2/proposals": machineRead("work.v2.proposals", ["state"], true),
  "/v1/projects": machineRead("projects"),
  "/v1/project-folders": machineRead("project-folders", ["path"], true),
  "/v1/personas": handlePersonasRead,
  "/v1/project-sync/manifest": machineRead("project-manifest"),
  "/v1/project-sync/entry": machineRead("project-entry", ["repo"]),
  "/v1/project-sync/mirror": machineRead("project-mirror"),
  "/v1/strings": async (req) => {
    const { ctx } = req
    const words = ctx.strings ? await ctx.strings() : {}
    return req.answer(words, "local", undefined, Object.keys(words).length ? undefined : "no_catalog")
  },
}

export function dispatchGetRead(
  ctx: ReadDispatchContext,
  url: URL,
  method: string,
  path: string,
  init: RequestInit | undefined,
): Promise<Response> | Response {
  const req = readRequest(ctx, url, method, path, init)
  for (const match of PATTERN_READS) {
    const response = match(req)
    if (response) return response
  }
  if (Object.hasOwn(EXACT_READ_HANDLERS, path)) return EXACT_READ_HANDLERS[path](req)
  return req.refuse(501, "cloud_not_carried", ctx.notCarried(method, path))
}

import type * as W from "@clawdline/contract"
import type { CarriedWord } from "./carry.ts"
import { failure } from "../project-assistants/client.ts"
import { readViewRequest } from "../project-assistants/read-views.ts"
import { discoveryQueryFields, discoveryRoute } from "./discovery-relay.ts"
import { wireRecord } from "./cloud-wire-shared.ts"
const base = "/v1/project-assistants"
export const chartersPath = "/v1/project-assistant-charters"

interface AssistantRelayDescriptor {
  word: string
  kind: "read" | "action"
  fields: Record<string, unknown>
  id: string
}

type Fields = Record<string, unknown>
type FieldCheck = (value: unknown) => boolean
type Query = Record<string, string>
type QuerySchema = {
  keys: readonly string[]
  optional?: readonly string[]
  present?: readonly string[]
  bodyAllowed?: boolean
  repeatsAllowed?: boolean
}

const nonempty = (value: unknown): value is string => typeof value === "string" && !!value
const object = (value: unknown): value is Fields => wireRecord(value) !== null
const whole = (value: unknown, min = 0): boolean => typeof value === "number" && Number.isSafeInteger(value) && value >= min
const pick = (fields: Query, keys: readonly string[]) => Object.fromEntries(keys.map((key) => [key, fields[key] ?? ""]))
const read = (word: CarriedWord, fields: Fields = {}): AssistantRelayDescriptor => ({ word, kind: "read", fields, id: "" })
const actionDescriptor = (word: CarriedWord, fields: Fields, id: string): AssistantRelayDescriptor => ({ word, kind: "action", fields, id })

function queryFields(url: URL, init: RequestInit | undefined, schema: QuerySchema): Query {
  const q = Object.fromEntries(url.searchParams)
  const keys = Object.keys(q)
  if ((!schema.bodyAllowed && init?.body != null) || (!schema.repeatsAllowed && url.searchParams.size !== keys.length) ||
    schema.keys.some((key) => !Object.hasOwn(q, key)) ||
    keys.some((key) => !schema.keys.includes(key) && !schema.optional?.includes(key)) ||
    schema.present?.some((key) => !q[key])) throw failure("pa_invalid")
  return q
}

function unsigned(raw: string, min = 0, max = Number.MAX_SAFE_INTEGER): number {
  if (!(min === 0 ? /^(0|[1-9][0-9]*)$/ : /^[1-9][0-9]*$/).test(raw)) throw failure("pa_invalid")
  const value = Number(raw)
  if (!Number.isSafeInteger(value) || value > max) throw failure("pa_invalid")
  return value
}

function exactFields(fields: unknown, required: readonly string[], optional: readonly string[] = []): fields is Fields {
  return object(fields) && required.every((key) => Object.hasOwn(fields, key)) &&
    Object.keys(fields).every((key) => required.includes(key) || optional.includes(key))
}

function commandBody(url: URL, init?: RequestInit, allowQuery = false): Fields {
  if ((!allowQuery && url.search) || typeof init?.body !== "string") throw failure("pa_invalid")
  return JSON.parse(init.body)
}

function checkedBody(url: URL, init?: RequestInit): Fields {
  try { return commandBody(url, init) } catch { throw failure("pa_invalid") }
}

function relayIdempotencyHeader(init?: RequestInit): string | null {
  return new Headers(init?.headers).get("Idempotency-Key")
}

function idempotency(value: unknown, init: RequestInit | undefined, allowEmpty = false): string {
  if (typeof value !== "string" || (!allowEmpty && !value) ||
    relayIdempotencyHeader(init) !== value) throw failure("pa_invalid")
  return value
}

function bodyAction(word: CarriedWord, fields: Fields, init?: RequestInit) {
  return actionDescriptor(word, fields, idempotency(fields.idempotency_key, init))
}

const botKey = (machine_id: string, bot_id: string): W.ProjectAssistantBotKey => ({ machine_id, bot_id })
const machineQuery = { keys: ["machine_id"], present: ["machine_id"] } as const

export const PROJECT_ASSISTANTS_COMMANDS_API_LEVEL = 136
export const PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL = 135
export const PROJECT_ASSISTANTS_MESSAGE_SEARCH_API_LEVEL = 143

const commandRoute = /^\/v1\/project-assistants\/([^/]+)\/commands(?:\/([^/]+))?$/

function commandRelayRequest(url: URL, method: string, init?: RequestInit) {
  const route = commandRoute.exec(url.pathname)
  const bot = route ? decodeURIComponent(route[1]) : "", id = route?.[2] ? decodeURIComponent(route[2]) : ""
  if (!bot || method !== "GET") throw failure("pa_invalid")
  const q = queryFields(url, init, id ? { ...machineQuery, keys: ["machine_id", "bytes"] } : machineQuery)
  const key = botKey(q.machine_id, bot)
  return id ? read("project-assistants.command-output", { key, id, bytes: unsigned(q.bytes, 1) })
    : read("project-assistants.commands", { key })
}

export function libraryRelayRequest(input: string | URL, init?: RequestInit) {
  const url = assistantRelayURL(input), method = init?.method ?? "GET"
  const match = /^\/v1\/project-assistants\/([^/]+)\/library\/(usage|prune)$/.exec(url.pathname)
  if (!match) return null
  const bot_id = decodeURIComponent(match[1])
  if (match[2] === "usage" && method === "GET") {
    return read("project-assistants.library-usage", { ...queryFields(url, init, machineQuery), bot_id })
  }
  if (match[2] !== "prune" || method !== "POST") throw failure("pa_invalid")
  const fields = commandBody(url, init)
  const command = fields.command as Fields | undefined
  if (!command || typeof command !== "object" || !commandMatchesBot(command, bot_id)) throw failure("pa_invalid")
  return actionDescriptor("project-assistants.library-prune", fields, idempotency(command.idempotency_key, init))
}

export function modelCatalogRelayRequest(input: string | URL, init?: RequestInit) {
  const url = assistantRelayURL(input)
  if (url.pathname !== "/v1/model-catalog") return null
  if ((init?.method ?? "GET") !== "GET") throw failure("pa_invalid")
  const fields = queryFields(url, init, { keys: [], optional: ["agent"] })
  if (fields.agent === "") throw failure("pa_invalid")
  return read("model-catalog", fields)
}

export function messageSearchRelayRequest(input: string, init?: RequestInit) {
  return messageSearchRead(new URL(input, "http://source.invalid"), init?.method ?? "GET", init)
}

function messageSearchRead(url: URL, method: string, init?: RequestInit) {
  if (url.pathname !== "/v1/project-assistant-message-search") return null
  if (method !== "GET") throw failure("pa_invalid")
  const q = queryFields(url, init, { keys: ["machine_id", "query"], optional: ["bot_id"], present: ["machine_id", "query"] })
  if (q.bot_id === "") throw failure("pa_invalid")
  return read("project-assistants.message-search", { machine_id: q.machine_id, query: q.query, bot_id: q.bot_id ?? "" })
}

export const knownProjectsAPILevel = 137
export type RegisterBotProject = { machine_id: string; idempotency_key: string; paths: [string] }

export function projectCatalogPath(request: W.ProjectAssistantProjectsRequest, apiLevel: number, includeGemini: boolean) {
  const { machine_id, cursor, page_size, include_known } = request
  const query = new URLSearchParams({ machine_id, cursor, page_size: String(page_size) })
  if (includeGemini) query.set("include_gemini", "true")
  if (include_known && apiLevel >= knownProjectsAPILevel) query.set("include_known", "true")
  return "/v1/project-assistant-targets?" + query
}

export function registeredProjectID(answer: W.PlaceRegistryAnswer) {
  const ids = answer?.added_place_ids
  if (answer?.registered !== true || !Array.isArray(ids) || ids.length !== 1 || typeof ids[0] !== "string" || !ids[0]) throw failure("pa_outcome_unknown")
  return ids[0]
}

function catalogRelayRequest(url: URL, method: string, init?: RequestInit) {
  if (url.pathname === "/v1/places" && method === "POST") {
    let body: RegisterBotProject
    try { body = JSON.parse(String(init?.body)) } catch { throw failure("pa_invalid") }
    const id = idempotency(body?.idempotency_key, init)
    if (url.search || !Array.isArray(body.paths) || body.paths.length !== 1 || !nonempty(body.paths[0])) throw failure("pa_invalid")
    return actionDescriptor("project-add", { path: body.paths[0] }, id)
  }
  if (url.pathname !== "/v1/project-assistant-targets" || method !== "GET") return null
  const flags = ["include_gemini", "include_known"]
  const q = queryFields(url, init, { keys: ["machine_id", "cursor", "page_size"], present: ["machine_id"], optional: flags, bodyAllowed: true })
  return read("project-assistants.projects", { ...pick(q, ["machine_id", "cursor"]), page_size: unsigned(q.page_size, 1, 100), ...queryFlags(q, flags) })
}

function queryFlags(q: Query, flags: readonly string[]): Record<string, true> {
  return Object.fromEntries(flags.flatMap((flag) => {
    if (!Object.hasOwn(q, flag)) return []
    if (q[flag] !== "true") throw failure("pa_invalid")
    return [[flag, true]]
  }))
}

function discoveryRelayRequest(url: URL, method: string, init?: RequestInit) {
  const match = discoveryRoute.exec(url.pathname)
  if (!match) return
  const bot_id = decodeURIComponent(match[1])
  if (method === "GET") {
    const { type, offset, ...fields } = queryFields(url, init, { keys: discoveryQueryFields, present: ["machine_id", "collection"] })
    return read("project-assistants.discovery", { bot_id, ...fields, type_filter: type, offset: unsigned(offset) })
  }
  if (method !== "POST") throw failure("pa_invalid")
  const fields = commandBody(url, init)
  return actionDescriptor("project-assistants.discovery-action", { ...fields, bot_id }, idempotency(fields?.idempotency_key, init))
}

// The team charter's fifteen Cloud words (docs/project-assistants-cloud-wire.md), each
// with its exact local query or body. Over Cloud a save always names its reason;
// optional body fields ride a second shape of the same word.
const charterRoutes: Record<string, { method: string; word: CarriedWord; query?: string[]; body?: string[]; optional?: string[] }> = {
  "": { method: "GET", word: "project-assistants.charters", query: ["machine_id"] },
  "/charter GET": { method: "GET", word: "project-assistants.charter", query: ["machine_id", "project_id", "version"] },
  "/charter PUT": { method: "PUT", word: "project-assistants.charter-save", body: ["expected_version", "idempotency_key", "machine_id", "project_id", "reason", "text"] },
  "/readers": { method: "GET", word: "project-assistants.charter-readers", query: ["machine_id", "project_id"] },
  "/proposals": { method: "GET", word: "project-assistants.charter-proposals", query: ["machine_id", "project_id"] },
  "/restore": { method: "POST", word: "project-assistants.charter-restore", body: ["expected_version", "idempotency_key", "machine_id", "project_id", "version"] },
  "/remove": { method: "POST", word: "project-assistants.charter-remove", body: ["expected_version", "idempotency_key", "machine_id", "project_id"] },
  "/proposal-apply": { method: "POST", word: "project-assistants.charter-proposal-apply", body: ["expected_version", "idempotency_key", "machine_id", "project_id", "proposal_id"], optional: ["playbook_id"] },
  "/proposal-dismiss": { method: "POST", word: "project-assistants.charter-proposal-dismiss", body: ["idempotency_key", "machine_id", "project_id", "proposal_id"] },
  "/change-request": { method: "POST", word: "project-assistants.charter-change-request", body: ["idempotency_key", "machine_id", "project_id", "text"], optional: ["target"] },
  "/conflicts": { method: "GET", word: "project-assistants.charter-conflicts", query: ["machine_id", "project_id"] },
  "/conflict-resolve": { method: "POST", word: "project-assistants.charter-conflict-resolve", body: ["action", "conflict_id", "idempotency_key", "machine_id", "project_id"] },
  "/playbook": { method: "PUT", word: "project-assistants.charter-playbook-save", body: ["expected_version", "idempotency_key", "machine_id", "playbook", "project_id", "reason"] },
  "/playbook-remove": { method: "POST", word: "project-assistants.charter-playbook-remove", body: ["expected_version", "id", "idempotency_key", "machine_id", "project_id"] },
  "/workflow": { method: "PUT", word: "project-assistants.charter-workflow-save", body: ["expected_version", "idempotency_key", "machine_id", "project_id", "reason", "workflow"] },
}

// Fields without an entry here retain the wire vocabulary's own validation.
const CHARTER_CHECKS: Readonly<Record<string, FieldCheck>> = {
  machine_id: nonempty, project_id: nonempty, playbook_id: nonempty, proposal_id: nonempty, id: nonempty,
  text: (value) => typeof value === "string",
  reason: (value) => typeof value === "string",
  target: (value) => value === "text" || value === "workflow",
  expected_version: (value) => whole(value),
  version: (value) => whole(value, 1),
  playbook: object,
  workflow: (value) => object(value) && Array.isArray(value.states) && Array.isArray(value.transitions),
}

export function charterRelayRequest(url: URL, method: string, init?: RequestInit): AssistantRelayDescriptor {
  const rest = url.pathname.slice(chartersPath.length)
  const route = charterRoutes[rest === "/charter" ? `${rest} ${method}` : rest]
  if (!route || route.method !== method) throw failure("pa_invalid")
  if (route.query) {
    const q = queryFields(url, init, { keys: route.query, present: route.query })
    return read(route.word, "version" in q ? { ...q, version: unsigned(q.version) } : q)
  }
  const fields = checkedBody(url, init)
  if (!exactFields(fields, route.body!, route.optional) ||
    Object.entries(CHARTER_CHECKS).some(([key, check]) => key in fields && !check(fields[key]))) throw failure("pa_invalid")
  return bodyAction(route.word, fields, init)
}

const BROWSER_ROUTES: Record<string, { method: string; word: CarriedWord; fields: string[]; required: string[] }> = {
  status: { method: "GET", word: "chrome-tab-status", fields: [], required: [] },
  activity: { method: "GET", word: "chrome-tab-activity", fields: [], required: [] },
  audit: { method: "GET", word: "chrome-audit", fields: ["limit", "site", "since"], required: ["limit"] },
  screenshot: { method: "GET", word: "chrome-tab-screenshot", fields: ["tab", "browser_mode", "quality"], required: ["tab"] },
  control: { method: "POST", word: "chrome-tab-control", fields: ["tab", "browser_mode", "person"], required: ["tab", "person"] },
  person: { method: "POST", word: "chrome-tab-input", fields: ["op", "tab", "browser_mode", "args"], required: ["op", "tab", "args"] },
  open: { method: "POST", word: "chrome-tab-open", fields: ["url", "layout"], required: ["url"] },
  mute: { method: "POST", word: "chrome-tab-mute", fields: ["muted"], required: ["muted"] },
}
/** Exact browser vocabulary; neither client authority nor an owner crosses this boundary. */
export function browserRelayRequest(url: URL, method: string, body?: Record<string, unknown>, id = ""): AssistantRelayDescriptor {
  const route = BROWSER_ROUTES[url.pathname.replace(/^\/v1\/browser\//, "")]
  const fields: Record<string, unknown> = body ? { ...body } : Object.fromEntries(url.searchParams)
  if (!route || route.method !== method || !fields.bot_id || typeof fields.bot_id !== "string" || !fields.conversation || typeof fields.conversation !== "string" ||
    !exactFields(fields, ["bot_id", "conversation", ...route.required], route.fields) || (!body && url.searchParams.size !== Object.keys(fields).length) ||
    (method === "POST" && (!body || !id || url.search)) || (method === "GET" && body)) {
    throw failure("pa_invalid")
  }
  for (const key of (route.word === "chrome-tab-screenshot" ? [] : ["tab", "limit", "since"])) {
    if (key in fields) {
      const value = Number(fields[key])
      if (!whole(value)) throw failure("pa_invalid")
      fields[key] = value
    }
  }
  return method === "GET" ? read(route.word, fields) : actionDescriptor(route.word, fields, id)
}

// A picture-only room line has a text-less shape; the relay cannot carry an empty text.
function removeEmptyPictureText(fields: Fields): void {
  if (fields.text === "" && Array.isArray(fields.images) && fields.images.length) delete fields.text
}

const VIEW_KEYS = ["machine_id", "conversation_id", "mode", "source_epoch", "cursor", "after_seq", "page_size"] as const
const VIEW_FLAGS = ["team_cards", "defer_trace_count", "exchange_excerpts"] as const

function assistantViewRelayRequest(key: W.ProjectAssistantBotKey, url: URL, init: RequestInit | undefined, tail: string): AssistantRelayDescriptor {
  const q = queryFields(url, init, { keys: VIEW_KEYS, optional: VIEW_FLAGS })
  const request: W.ProjectAssistantReadViewRequest = {
    key, conversation_id: q.conversation_id, mode: q.mode as W.ProjectAssistantReadViewMode,
    source_epoch: q.source_epoch, cursor: q.cursor, after_seq: unsigned(q.after_seq),
    page_size: unsigned(q.page_size, 1), ...queryFlags(q, VIEW_FLAGS),
  }
  readViewRequest(request)
  if (tail === "/view") return read("project-assistants.view", { ...request })
  if (request.mode !== "events" || !request.team_cards || !request.defer_trace_count) throw failure("pa_invalid")
  const { conversation_id, source_epoch, after_seq, page_size } = request
  return read("project-assistants.view-follow", { key, conversation_id, source_epoch, after_seq, page_size })
}

const MACHINE_SETTINGS_ROUTES = {
  "/v1/project-assistant-floors": {
    read: "project-assistants.tower-floors", write: "project-assistants.tower-floor-save", method: "POST",
    fields: ["project_id", "floor"],
    accepts: (f: Record<string, unknown>) => typeof f.project_id === "string" && !!f.project_id
      && typeof f.floor === "number" && Number.isInteger(f.floor) && f.floor >= 0 && f.floor <= 3,
  },
  "/v1/project-assistant-shared-settings": {
    read: "project-assistants.shared-settings", write: "project-assistants.shared-settings-save", method: "PUT",
    fields: ["settings"],
    accepts: (f: Record<string, unknown>) => !!f.settings && typeof f.settings === "object" && !Array.isArray(f.settings),
  },
} as const

function machineSettingsRelayRequest(
  route: typeof MACHINE_SETTINGS_ROUTES[keyof typeof MACHINE_SETTINGS_ROUTES], url: URL, method: string, init?: RequestInit,
): AssistantRelayDescriptor {
  if (method === "GET") return read(route.read, queryFields(url, init, machineQuery))
  if (method !== route.method) throw failure("pa_invalid")
  const fields = checkedBody(url, init)
  if (!exactFields(fields, ["machine_id", "idempotency_key", "expected_version", ...route.fields]) ||
    !nonempty(fields.machine_id) || !whole(fields.expected_version) || !route.accepts(fields)) throw failure("pa_invalid")
  return bodyAction(route.write, fields, init)
}

const GROUP_WRITES = {
  "POST /": "create", "PATCH /:group": "edit", "DELETE /:group": "delete",
  "POST /:group/messages": "send", "POST /:group/stop": "stop", "POST /:group/reactions": "react",
} as const

function groupRoomRelayRequest(group: RegExpExecArray, url: URL, method: string, init?: RequestInit): AssistantRelayDescriptor {
  const id = group[1] ? decodeURIComponent(group[1]) : ""
  if (method === "GET") {
    if (group[2]) throw failure("pa_invalid")
    if (!id) return read("project-assistants.groups", queryFields(url, init, machineQuery))
    const q = queryFields(url, init, { ...machineQuery, keys: ["machine_id", "before_seq", "page_size"] })
    return read("project-assistants.group-history", {
      key: botKey(q.machine_id, id), before_seq: unsigned(q.before_seq), page_size: unsigned(q.page_size, 1, 100),
    })
  }
  const fields = commandBody(url, init)
  const cmd = fields.command as { key?: W.ProjectAssistantBotKey; operation?: string; idempotency_key?: unknown } | undefined
  const path = id ? "/:group" + (group[2] ? "/" + group[2] : "") : "/"
  const operation = GROUP_WRITES[`${method} ${path}` as keyof typeof GROUP_WRITES]
  if (!operation || !cmd?.key?.machine_id || !cmd.key.bot_id || id && cmd.key.bot_id !== id || cmd.operation !== operation) throw failure("pa_invalid")
  const requestID = idempotency(cmd.idempotency_key, init)
  if (operation === "send") removeEmptyPictureText(fields)
  return actionDescriptor(`project-assistants.group-${operation}`, fields, requestID)
}

function devServerRelayRequest(bot: string, server: RegExpExecArray, url: URL, method: string, init?: RequestInit): AssistantRelayDescriptor {
  const id = server[1] ? decodeURIComponent(server[1]) : "", operation = server[2] as "logs" | "start" | "restart" | "stop" | "remove"
  if (!bot) throw failure("pa_invalid")
  if (method === "GET") {
    if (id && operation !== "logs") throw failure("pa_invalid")
    const key = botKey(queryFields(url, init, machineQuery).machine_id, bot)
    return id ? read("project-assistants.dev-server-logs", { key, id }) : read("project-assistants.dev-servers", { key })
  }
  if (method !== "POST" || !id || operation === "logs") throw failure("pa_invalid")
  const fields = checkedBody(url, init)
  if (!exactFields(fields, ["key", "id", "fingerprint", "attempt", "revision", "idempotency_key"]) ||
    !exactFields(fields.key, ["machine_id", "bot_id"]) || !nonempty(fields.key.machine_id) || fields.key.bot_id !== bot ||
    fields.id !== id || typeof fields.fingerprint !== "string" || !/^[0-9a-fA-F]{64}$/.test(fields.fingerprint) ||
    typeof fields.attempt !== "string" || !whole(fields.revision)) throw failure("pa_invalid")
  return bodyAction(`project-assistants.dev-server-${operation}`, fields, init)
}

const BOT_SETTINGS = {
  "/memory-view": ["source_epoch", "layer", "entry_id", "revision"],
  "/configuration": ["agent", "model"],
  "/login-profiles": ["agent"],
  "/extensions": [],
  "/network-settings": [],
} as const

function botSettingsReadRelayRequest(key: W.ProjectAssistantBotKey, url: URL, init: RequestInit | undefined, tail: keyof typeof BOT_SETTINGS) {
  const fields = ["conversation_id", ...BOT_SETTINGS[tail]]
  const paged = tail === "/memory-view" && (url.searchParams.has("page") || url.searchParams.has("page_size"))
  if (tail === "/configuration" && url.searchParams.has("login_profile")) fields.push("login_profile")
  if (paged) fields.push("page", "page_size")
  const exact = paged || tail === "/network-settings"
  const q = queryFields(url, init, {
    keys: ["machine_id", ...(exact ? fields : ["conversation_id"])],
    optional: exact ? [] : fields, present: ["machine_id", "conversation_id"], repeatsAllowed: !exact,
  })
  const value = { ...key, ...pick(q, fields) }
  if (paged) return read("project-assistants.memory-view", { ...value, page: unsigned(q.page), page_size: unsigned(q.page_size, 1) })
  const operation = fields.includes("login_profile") ? "configuration-profile" : tail.slice(1)
  return read(`project-assistants.${operation}` as CarriedWord, value)
}

type AssistantWord = Extract<CarriedWord, `project-assistants.${string}`>
interface BotQueryRead {
  word: AssistantWord
  fields: readonly string[]
  require?: readonly string[]
  validate?: (q: Query) => boolean
  nestedKey?: boolean
}

const ARTIFACT_FIELDS = ["conversation_id", "message_id", "artifact_id"] as const
const ARTIFACT_REQUIRED = ["conversation_id", "artifact_id"] as const
const SHA256 = /^[0-9a-f]{64}$/
const BOT_QUERY_READS: Readonly<Record<string, BotQueryRead>> = {
  "/handoff-card": { word: "project-assistants.handoff-card", fields: ["conversation_id"], require: ["machine_id", "conversation_id"] },
  "/team-plans": { word: "project-assistants.team-plans", fields: [], require: ["machine_id"], nestedKey: true },
  "/output-thumb": { word: "project-assistants.output-thumb", fields: ["conversation_id", "message_id", "id", "kind"],
    validate: ({ kind }) => kind === "output" || kind === "input" },
  "/artifact-view": { word: "project-assistants.artifact-view", fields: ARTIFACT_FIELDS, require: ARTIFACT_REQUIRED },
  "/artifact-asset": { word: "project-assistants.artifact-asset", fields: [...ARTIFACT_FIELDS, "output_sha256", "asset_sha256", "variant"],
    require: ARTIFACT_REQUIRED, validate: (q) => SHA256.test(q.output_sha256) && SHA256.test(q.asset_sha256) &&
      (q.variant === "preview" || q.variant === "full") },
  "/send-receipt": { word: "project-assistants.send-receipt", fields: ["conversation_id", "idempotency_key"],
    require: ["machine_id", "conversation_id", "idempotency_key"] },
}

function exactBotQuery(spec: BotQueryRead, key: W.ProjectAssistantBotKey, url: URL, init?: RequestInit): AssistantRelayDescriptor {
  const q = queryFields(url, init, { keys: ["machine_id", ...spec.fields], present: spec.require })
  if (spec.validate && !spec.validate(q)) throw failure("pa_invalid")
  return read(spec.word, { ...(spec.nestedKey ? { key } : key), ...pick(q, spec.fields) })
}

function routineRead(key: W.ProjectAssistantBotKey, url: URL, init: RequestInit | undefined, match: RegExpExecArray | null) {
  const scope = ["machine_id", "project_id", "canonical_id", "kind"]
  const fields = match ? ["cursor", "page_size"] : ["expression", "time_zone"]
  const q = queryFields(url, init, { keys: [...scope, "conversation_id", ...fields] })
  const identity = { key, project: pick(q, scope), conversation_id: q.conversation_id }
  if (!match) return read("project-assistants.routine-preview", { ...identity, ...pick(q, fields) })
  return read(match[1] ? "project-assistants.routine-runs" : "project-assistants.routines", {
    ...identity, cursor: q.cursor, page_size: unsigned(q.page_size, 1, 100),
    ...(match[1] ? { routine_id: decodeURIComponent(match[1]) } : {}),
  })
}

const SIMPLE_BOT_READS = new Map<string, AssistantWord>([
  ["", "project-assistants.get"], ["/export", "project-assistants.export"], ["/rules", "project-assistants.rules"],
])

function botReadRelayRequest(bot: string, tail: string, url: URL, q: Query, init?: RequestInit): AssistantRelayDescriptor {
  if (bot === "status" && !tail) return read("project-assistants.status")
  if (!bot) return read("project-assistants.list", { ...q, page_size: Number(q.page_size) })
  const key = botKey(q.machine_id, bot)
  if (Object.hasOwn(BOT_QUERY_READS, tail)) return exactBotQuery(BOT_QUERY_READS[tail], key, url, init)
  if (tail === "/view" || tail === "/view-follow") return assistantViewRelayRequest(key, url, init, tail)
  const routine = /^\/routines(?:\/([^/]+)\/runs)?$/.exec(tail)
  if (routine || tail === "/routines/preview") return routineRead(key, url, init, routine)
  if (tail === "/input" || tail === "/output") {
    const fields = ["conversation_id", "message_id", "id", ...(tail === "/output" ? ["artifact_id"] : [])]
    const parts = queryFields(url, init, { keys: ["machine_id", ...fields, "offset"] })
    return read(tail === "/input" ? "project-assistants.input" : "project-assistants.output",
      { ...key, ...pick(parts, fields), offset: unsigned(parts.offset, 0, 100 * 1024 * 1024) })
  }
  if (Object.hasOwn(BOT_SETTINGS, tail)) return botSettingsReadRelayRequest(key, url, init, tail as keyof typeof BOT_SETTINGS)
  const picture = /^\/attachments\/([0-9a-f]{64})$/.exec(tail)
  if (picture) {
    queryFields(url, init, { ...machineQuery, bodyAllowed: true })
    return read("project-assistants.attachment", { ...key, id: picture[1] })
  }
  if (tail === "/messages") return read("project-assistants.history", {
    key, conversation_id: q.conversation_id, before_seq: Number(q.before_seq), page_size: Number(q.page_size),
  })
  if (tail === "/events") return read("project-assistants.events", { key, after_seq: Number(q.after_seq), page_size: Number(q.page_size) })
  const word = SIMPLE_BOT_READS.get(tail)
  if (!word) throw failure("pa_invalid")
  return read(word, { ...key })
}

const POST_BOT_ACTIONS: Readonly<Record<string, string>> = {
  "/messages": "send",
  "/upload": "upload",
  "/stop": "stop",
  "/read": "read",
  "/observed": "observed",
  "/visibility": "visibility",
  "/delete": "delete",
  "/queue-edit": "queue-edit",
  "/react": "react",
  "/network-settings": "network-settings-save",
  "/connector-secret": "connector-secret",
  "/connector-credential": "connector-credential",
  "/login-secret": "login-secret",
  "/secret-handoff": "secret-handoff",
  "/login-profile": "login-profile",
  "/send-now": "send-now",
  "/rules/remove": "rule-remove",
  "/memory/forget": "forget", "/memory/dream-undo": "dream-undo", "/memory": "memory",
}

function commandMatchesBot(command: Record<string, unknown>, bot: string): boolean {
  const key = command.key
  return !!key && typeof key === "object" && "bot_id" in key && (key as { bot_id?: unknown }).bot_id === bot
}

const SCOPED_BOT_WRITES = new Map<string, CarriedWord>([
  ["/handoff-card", "project-assistants.handoff-card-write"],
  ["/team-answer", "project-assistants.team-answer"],
  ["/team-settings", "project-assistants.team-settings"],
])

function botWriteRelayRequest(bot: string, tail: string, url: URL, method: string, init?: RequestInit): AssistantRelayDescriptor {
  const fields = commandBody(url, init, true)
  const command = fields.command as Fields | undefined
  if (!command || typeof command !== "object") throw failure("pa_invalid")
  const id = idempotency(command.idempotency_key, init, true)
  const scoped = SCOPED_BOT_WRITES.get(tail)
  if (scoped) {
    if (method !== "POST" || url.search || !commandMatchesBot(command, bot)) throw failure("pa_invalid")
    return actionDescriptor(scoped, fields, id)
  }
  const rename = /^\/artifacts\/([^/]+)\/rename$/.exec(tail)
  if (rename) {
    if (method !== "POST" || url.search || decodeURIComponent(rename[1]) !== fields.artifact_id || !commandMatchesBot(command, bot)) throw failure("pa_invalid")
    return actionDescriptor("project-assistants.rename-artifact", fields, id)
  }
  const routine = /^\/routines(?:\/([^/]+)(?:\/(enabled|runs|hook))?)?$/.exec(tail)
  if (routine) {
    const action = method === "DELETE" && routine[1] && !routine[2] ? "routine-delete"
      : method === "POST" && !routine[1] ? "routine-save"
      : method === "POST" && routine[2] === "enabled" ? "routine-enabled"
      : method === "POST" && routine[2] === "runs" ? "routine-test"
      : method === "POST" && routine[2] === "hook" ? "routine-hook" : null
    if (!action || (routine[1] && decodeURIComponent(routine[1]) !== fields.id)) throw failure("pa_invalid")
    return { word: "project-assistants." + action, kind: "action", fields, id }
  }
  const action = !bot && method === "POST" ? "create"
    : bot && !tail && method === "PATCH" ? "edit"
    : method !== "POST" ? null
    : Object.hasOwn(POST_BOT_ACTIONS, tail) ? POST_BOT_ACTIONS[tail]
    : /^\/permissions\/[^/]+\/answer$/.test(tail) ? "answer" : null
  if (!action) throw failure("pa_invalid")
  const controls = [fields.compact === true, fields.call_started === true, typeof fields.resume_turn_id === "string" && !!fields.resume_turn_id]
  if (action === "send" && controls.some(Boolean)) {
    if (fields.text !== "" || fields.quote_message_id !== "" || fields.images || fields.upload_ids || fields.handoff ||
      controls.filter(Boolean).length !== 1) throw failure("pa_invalid")
    delete fields.text
  }
  const attempt = action === "send" && "client_attempt_id" in command ? command.client_attempt_id : undefined
  if (attempt !== undefined && (typeof attempt !== "string" || !attempt)) throw failure("pa_invalid")
  const wordSuffix = action === "send" && Array.isArray(fields.upload_ids) && fields.upload_ids.length
    ? "send-files"
    : action === "send" && Array.isArray(fields.images) && fields.images.length ? "send-pictures" : action
  return { word: `project-assistants.${wordSuffix}`, kind: "action", fields, id: attempt ?? id }
}

function assistantRelayURL(input: string | URL): URL {
  return typeof input === "string" ? new URL(input, "http://source.invalid") : input
}

export function capturedAssistantRequest(input: string, init?: RequestInit): AssistantRelayDescriptor {
  const url = assistantRelayURL(input)
  return modelCatalogRelayRequest(url, init) ?? libraryRelayRequest(url, init) ?? assistantRelayRequest(url, init)
}

export function assistantRelayRequest(input: string | URL, init?: RequestInit): AssistantRelayDescriptor {
  const url = assistantRelayURL(input), method = init?.method ?? "GET"
  if (commandRoute.test(url.pathname)) return commandRelayRequest(url, method, init)
  if (url.pathname === chartersPath || url.pathname.startsWith(chartersPath + "/"))
    return charterRelayRequest(url, method, init)
  if (url.pathname.startsWith("/v1/browser/")) {
    const body = init?.body ? JSON.parse(String(init.body)) : undefined
    return browserRelayRequest(url, method, body, relayIdempotencyHeader(init) ?? "")
  }
  if (url.pathname === base + "/roster-events") throw failure("pa_unsupported")
  if (url.pathname === "/v1/projects" && method === "GET") return { word: "projects", kind: "read", fields: {}, id: "" }
  const catalog = catalogRelayRequest(url, method, init) ?? messageSearchRead(url, method, init) ?? discoveryRelayRequest(url, method, init)
  if (catalog) return catalog
  if (Object.hasOwn(MACHINE_SETTINGS_ROUTES, url.pathname)) {
    const route = MACHINE_SETTINGS_ROUTES[url.pathname as keyof typeof MACHINE_SETTINGS_ROUTES]
    return machineSettingsRelayRequest(route, url, method, init)
  }
  const work = /^\/v1\/work\/v2\/items\/([^/]+)$/.exec(url.pathname)
  if (work && method === "GET") return { word: "work.v2.item", kind: "read", fields: { id: decodeURIComponent(work[1]) }, id: "" }
  const group = /^\/v1\/project-assistants\/rooms\/groups(?:\/([^/]+)(?:\/(messages|stop|reactions))?)?$/.exec(url.pathname)
  if (group) return groupRoomRelayRequest(group, url, method, init)
  const match = /^\/v1\/project-assistants(?:\/([^/]+))?(.*)$/.exec(url.pathname)
  if (!match) throw failure("pa_invalid")
  const bot = match[1] ? decodeURIComponent(match[1]) : "", tail = match[2], q = Object.fromEntries(url.searchParams)
  const server = /^\/dev-servers(?:\/([^/]+)\/(logs|start|restart|stop|remove))?$/.exec(tail)
  if (server) return devServerRelayRequest(bot, server, url, method, init)
  if (method === "GET") return botReadRelayRequest(bot, tail, url, q, init)
  return botWriteRelayRequest(bot, tail, url, method, init)
}

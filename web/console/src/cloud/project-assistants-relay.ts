import type * as W from "@clawdline/contract"
import type { CarriedWord } from "./carry.ts"
import { failure } from "../project-assistants/client.ts"
import { readViewRequest } from "../project-assistants/read-views.ts"
const base = "/v1/project-assistants"
export const chartersPath = "/v1/project-assistant-charters"

export interface AssistantRelayDescriptor {
  word: string
  kind: "read" | "action"
  fields: Record<string, unknown>
  id: string
}

/** A Bot's background commands and their output, read-only, from this API level. */
export const PROJECT_ASSISTANTS_COMMANDS_API_LEVEL = 136

/** The Bot command routes, `GET …/{bot}/commands` and `…/commands/{id}`. */
export const commandRoute = /^\/v1\/project-assistants\/([^/]+)\/commands(?:\/([^/]+))?$/

/** The two read words a Bot's commands cross Cloud as; nothing else is carried. */
export function commandRelayRequest(url: URL, method: string, init?: RequestInit) {
  const route = commandRoute.exec(url.pathname)
  const q = Object.fromEntries(url.searchParams)
  const bot = route ? decodeURIComponent(route[1]) : "", id = route?.[2] ? decodeURIComponent(route[2]) : ""
  const names = id ? ["machine_id","bytes"] : ["machine_id"]
  if (!bot || method !== "GET" || init?.body != null || url.searchParams.size !== names.length || names.some(n=>!url.searchParams.has(n)) || !q.machine_id ||
    (id && (!/^[1-9][0-9]*$/.test(q.bytes) || !Number.isSafeInteger(Number(q.bytes))))) throw failure("pa_invalid")
  const key = {machine_id:q.machine_id,bot_id:bot}
  return id ? {word:"project-assistants.command-output",kind:"read" as const,fields:{key,id,bytes:Number(q.bytes)},id:""} :
    {word:"project-assistants.commands",kind:"read" as const,fields:{key},id:""}
}

/** A Bot's Library space and deleting its files older than N days (API 135). */
export const PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL = 135

/** The Cloud word for a Bot Library route, or null for any other route.
 * GET …/library/usage reads only machine_id; POST …/library/prune carries
 * its command, whose idempotency key names the request. */
export function libraryRelayRequest(input: string, init?: RequestInit) {
  const url = new URL(input,"http://source.invalid"), method = init?.method ?? "GET"
  const match = /^\/v1\/project-assistants\/([^/]+)\/library\/(usage|prune)$/.exec(url.pathname)
  if (!match) return null
  const bot = decodeURIComponent(match[1]), q = Object.fromEntries(url.searchParams)
  if (match[2] === "usage") {
    if (method !== "GET" || init?.body != null || url.searchParams.size !== 1 || !q.machine_id) throw failure("pa_invalid")
    return {word:"project-assistants.library-usage",kind:"read" as const,fields:{machine_id:q.machine_id,bot_id:bot},id:""}
  }
  if (method !== "POST" || url.search || typeof init?.body !== "string") throw failure("pa_invalid")
  const fields: Record<string,unknown> = JSON.parse(init.body)
  const command = fields.command as {key?:{bot_id?:unknown};idempotency_key?:unknown}|undefined
  if (!command || typeof command !== "object" || typeof command.idempotency_key !== "string" || !command.idempotency_key || command.key?.bot_id !== bot ||
    new Headers(init.headers).get("Idempotency-Key") !== command.idempotency_key) throw failure("pa_invalid")
  return {word:"project-assistants.library-prune",kind:"action" as const,fields,id:command.idempotency_key}
}

// Searching the person's and Bots' messages, GET /v1/project-assistant-message-search, arrives at 143.
export const PROJECT_ASSISTANTS_MESSAGE_SEARCH_API_LEVEL = 143

/** GET /v1/model-catalog[?agent=] is the Cloud word model-catalog; any other path is null. */
export function modelCatalogRelayRequest(input: string, init?: RequestInit) {
  const url = new URL(input,"http://source.invalid"), method = init?.method ?? "GET"
  if (url.pathname !== "/v1/model-catalog") return null
  const agent=url.searchParams.get("agent")
  if (method !== "GET" || init?.body != null || [...url.searchParams.keys()].some(key=>key!=="agent") || url.searchParams.getAll("agent").length>1 || agent==="") throw failure("pa_invalid")
  return {word:"model-catalog",kind:"read" as const,fields:agent?{agent}:{},id:""}
}

/** GET /v1/project-assistant-message-search is the Cloud word project-assistants.message-search; any other path is null. */
export function messageSearchRelayRequest(input: string, init?: RequestInit) {
  return messageSearchRead(new URL(input, "http://source.invalid"), init?.method ?? "GET", init)
}

function messageSearchRead(url: URL, method: string, init?: RequestInit) {
  const q = url.searchParams
  if (url.pathname !== "/v1/project-assistant-message-search") return null
  const names=[...q.keys()]
  if (method !== "GET" || init?.body != null || !q.get("machine_id") || !q.get("query") ||
    names.some(name=>!["machine_id","query","bot_id"].includes(name)) || new Set(names).size !== names.length || q.has("bot_id") && !q.get("bot_id")) throw failure("pa_invalid")
  return {word:"project-assistants.message-search",kind:"read" as const,fields:{machine_id:q.get("machine_id")!,query:q.get("query")!,bot_id:q.get("bot_id")??""},id:""}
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

export function catalogRelayRequest(url: URL, method: string, init?: RequestInit) {
  if (url.pathname === "/v1/places" && method === "POST") {
    const id = new Headers(init?.headers).get("Idempotency-Key")
    let body: RegisterBotProject
    try { body = JSON.parse(String(init?.body)) } catch { throw failure("pa_invalid") }
    if (url.search || !id || body?.idempotency_key !== id || !Array.isArray(body.paths) ||
      body.paths.length !== 1 || typeof body.paths[0] !== "string" || !body.paths[0]) throw failure("pa_invalid")
    return {word:"project-add",kind:"action" as const,fields:{path:body.paths[0]},id}
  }
  if (url.pathname === "/v1/project-assistant-targets" && method === "GET") {
    const q=Object.fromEntries(url.searchParams), flags=["include_gemini","include_known"]
    const enabled=flags.filter(flag=>q[flag]==="true")
    if (url.searchParams.size !== 3+enabled.length || Object.keys(q).some(key=>!["machine_id","cursor","page_size",...enabled].includes(key)) ||
      !q.machine_id || typeof q.cursor !== "string" || !/^[1-9][0-9]*$/.test(q.page_size) || Number(q.page_size)>100) throw failure("pa_invalid")
    return {word:"project-assistants.projects",kind:"read" as const,fields:{machine_id:q.machine_id,cursor:q.cursor,page_size:Number(q.page_size),...Object.fromEntries(enabled.map(flag=>[flag,true]))},id:""}
  }
  return null
}

export function discoveryRelayRequest(url:URL,method:string,init?:RequestInit) {
  const match=/^\/v1\/project-assistants\/([^/]+)\/discovery$/.exec(url.pathname)
  if(!match)return
  const bot_id=decodeURIComponent(match[1])
  if(method==="GET"){
    const keys=["machine_id","collection","project_id","round_id","group","type","offset"]
    const q=Object.fromEntries(url.searchParams)
    const offset=Number(q.offset)
    if(init?.body!=null||url.searchParams.size!==keys.length||keys.some(k=>url.searchParams.getAll(k).length!==1)||
      !q.machine_id||!q.collection||!/^(0|[1-9][0-9]*)$/.test(q.offset)||!Number.isSafeInteger(offset))throw failure("pa_invalid")
    return {word:"project-assistants.discovery",kind:"read" as const,id:"",
      fields:{bot_id,machine_id:q.machine_id,collection:q.collection,project_id:q.project_id,round_id:q.round_id,
        group:q.group,type_filter:q.type,offset}}
  }
  if(method!=="POST"||url.search||typeof init?.body!=="string")throw failure("pa_invalid")
  const fields=JSON.parse(init.body)
  const id=fields?.idempotency_key
  if(typeof id!=="string"||!id||new Headers(init.headers).get("Idempotency-Key")!==id)throw failure("pa_invalid")
  return {word:"project-assistants.discovery-action",kind:"action" as const,id,fields:{...fields,bot_id}}
}

// The team charter's fifteen Cloud words (docs/project-assistants-cloud-wire.md), each
// with its exact local query or body. Over Cloud a save always names its reason;
// optional body fields ride a second shape of the same word.
const charterRoutes: Record<string, { method: string; word: string; query?: string[]; body?: string[]; optional?: string[] }> = {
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

export function charterRelayRequest(url: URL, method: string, init?: RequestInit): AssistantRelayDescriptor {
  const rest = url.pathname.slice(chartersPath.length)
  const route = charterRoutes[rest === "/charter" ? `${rest} ${method}` : rest]
  if (!route || route.method !== method) throw failure("pa_invalid")
  const whole = (value: unknown, min: number) => Number.isSafeInteger(value) && (value as number) >= min
  if (route.query) {
    const q = Object.fromEntries(url.searchParams)
    if (init?.body != null || url.searchParams.size !== route.query.length || route.query.some((name) => !q[name])) throw failure("pa_invalid")
    const fields: Record<string, unknown> = { ...q }
    if ("version" in fields) {
      if (!/^(0|[1-9][0-9]*)$/.test(q.version)) throw failure("pa_invalid")
      fields.version = Number(q.version)
      if (!whole(fields.version, 0)) throw failure("pa_invalid")
    }
    return { word: route.word, kind: "read", fields, id: "" }
  }
  if (url.search || typeof init?.body !== "string") throw failure("pa_invalid")
  let fields
  try { fields = JSON.parse(init.body) } catch { throw failure("pa_invalid") }
  const names = route.body!, optional = (route.optional ?? []).filter((name) => fields && typeof fields === "object" && Object.hasOwn(fields, name))
  if (!fields || typeof fields !== "object" || Array.isArray(fields) || Object.keys(fields).length !== names.length + optional.length || names.some((name) => !Object.hasOwn(fields, name)) ||
    "playbook_id" in fields && (typeof fields.playbook_id !== "string" || !fields.playbook_id) ||
    "target" in fields && fields.target !== "text" && fields.target !== "workflow" ||
    "workflow" in fields && (!fields.workflow || typeof fields.workflow !== "object" || Array.isArray(fields.workflow) || !Array.isArray(fields.workflow.states) || !Array.isArray(fields.workflow.transitions)) ||
    typeof fields.machine_id !== "string" || !fields.machine_id || typeof fields.project_id !== "string" || !fields.project_id ||
    typeof fields.idempotency_key !== "string" || !fields.idempotency_key || new Headers(init.headers).get("Idempotency-Key") !== fields.idempotency_key ||
    "expected_version" in fields && !whole(fields.expected_version, 0) || "version" in fields && !whole(fields.version, 1) ||
    "proposal_id" in fields && (typeof fields.proposal_id !== "string" || !fields.proposal_id) ||
    "text" in fields && typeof fields.text !== "string" || "reason" in fields && typeof fields.reason !== "string" ||
    "id" in fields && (typeof fields.id !== "string" || !fields.id) || "playbook" in fields && (!fields.playbook || typeof fields.playbook !== "object" || Array.isArray(fields.playbook))) {
    throw failure("pa_invalid")
  }
  return { word: route.word, kind: "action", fields: fields as Record<string, unknown>, id: fields.idempotency_key as string }
}

/** Exact browser vocabulary; neither client authority nor an owner crosses this boundary. */
export function browserRelayRequest(url: URL, method: string, body?: Record<string, unknown>, id = ""): AssistantRelayDescriptor {
  const routes: Record<string, { method: string; word: string; fields: string[]; required: string[] }> = {
    status: { method: "GET", word: "chrome-tab-status", fields: [], required: [] },
    activity: { method: "GET", word: "chrome-tab-activity", fields: [], required: [] },
    audit: { method: "GET", word: "chrome-audit", fields: ["limit", "site", "since"], required: ["limit"] },
    screenshot: { method: "GET", word: "chrome-tab-screenshot", fields: ["tab", "browser_mode", "quality"], required: ["tab"] },
    control: { method: "POST", word: "chrome-tab-control", fields: ["tab", "browser_mode", "person"], required: ["tab", "person"] },
    person: { method: "POST", word: "chrome-tab-input", fields: ["op", "tab", "browser_mode", "args"], required: ["op", "tab", "args"] },
    open: { method: "POST", word: "chrome-tab-open", fields: ["url", "layout"], required: ["url"] },
    mute: { method: "POST", word: "chrome-tab-mute", fields: ["muted"], required: ["muted"] },
  }
  const route = routes[url.pathname.replace(/^\/v1\/browser\//, "")]
  const fields: Record<string, unknown> = body ? { ...body } : Object.fromEntries(url.searchParams)
  if (!route || route.method !== method || !fields.bot_id || typeof fields.bot_id !== "string" || !fields.conversation || typeof fields.conversation !== "string" ||
    route.required.some((k) => !(k in fields)) || Object.keys(fields).some((k) => !["bot_id", "conversation", ...route.fields].includes(k)) || (!body && url.searchParams.size !== Object.keys(fields).length) ||
    (method === "POST" && (!body || !id || url.search)) || (method === "GET" && body)) {
    throw failure("pa_invalid")
  }
  for (const key of (route.word === "chrome-tab-screenshot" ? [] : ["tab", "limit", "since"])) {
    if (key in fields) {
      const value = Number(fields[key])
      if (!Number.isSafeInteger(value) || value < 0) throw failure("pa_invalid")
      fields[key] = value
    }
  }
  return { word: route.word, kind: method === "GET" ? "read" : "action", fields, id: method === "GET" ? "" : id }
}

function prefixedRelayRequest(url: URL, method: string, init?: RequestInit): AssistantRelayDescriptor {
  if (commandRoute.test(url.pathname)) return commandRelayRequest(url, method, init)
  if (!url.pathname.startsWith("/v1/browser/")) return charterRelayRequest(url, method, init)
  return browserRelayRequest(url, method, init?.body ? JSON.parse(String(init.body)) : undefined, new Headers(init?.headers).get("Idempotency-Key") ?? "")
}

// A picture-only room line has a text-less shape; the relay cannot carry an empty text.
function groupRelayFields(action: string, fields: Record<string, unknown>): Record<string, unknown> {
  if (action === "send" && fields.text === "" && Array.isArray(fields.images) && fields.images.length) delete fields.text
  return fields
}

function assistantViewRelayRequest(
  key: W.ProjectAssistantBotKey,
  url: URL,
  q: Record<string, string>,
  init: RequestInit | undefined,
  tail: string,
): AssistantRelayDescriptor {
  const fields = ["machine_id", "conversation_id", "mode", "source_epoch", "cursor", "after_seq", "page_size"]
  for (const flag of ["team_cards", "defer_trace_count", "exchange_excerpts"]) {
    if (!url.searchParams.has(flag)) continue
    if (q[flag] !== "true") throw failure("pa_invalid")
    fields.push(flag)
  }
  if (init?.body != null || url.searchParams.size !== fields.length || fields.some((field) => !url.searchParams.has(field)) ||
    Object.keys(q).some((field) => !fields.includes(field)) || !/^(0|[1-9][0-9]*)$/.test(q.after_seq) || !/^[1-9][0-9]*$/.test(q.page_size)) {
    throw failure("pa_invalid")
  }
  const request: W.ProjectAssistantReadViewRequest = {
    key,
    conversation_id: q.conversation_id,
    mode: q.mode as W.ProjectAssistantReadViewMode,
    source_epoch: q.source_epoch,
    cursor: q.cursor,
    after_seq: Number(q.after_seq),
    page_size: Number(q.page_size),
    ...Object.fromEntries(fields.slice(7).map((flag) => [flag, true])),
  }
  readViewRequest(request)
  if (tail === "/view-follow") {
    if (request.mode !== "events" || !request.team_cards || !request.defer_trace_count) throw failure("pa_invalid")
    return {
      word: "project-assistants.view-follow",
      kind: "read",
      fields: { key, conversation_id: request.conversation_id, source_epoch: request.source_epoch, after_seq: request.after_seq, page_size: request.page_size },
      id: "",
    }
  }
  return { word: "project-assistants.view", kind: "read", fields: { ...request }, id: "" }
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
  if (method === "GET") {
    const machine_id = url.searchParams.get("machine_id")
    if (init?.body != null || url.searchParams.size !== 1 || !machine_id) throw failure("pa_invalid")
    return { word: route.read, kind: "read", fields: { machine_id }, id: "" }
  }
  if (method !== route.method || url.search || typeof init?.body !== "string") throw failure("pa_invalid")
  let fields
  try { fields = JSON.parse(init.body) } catch { throw failure("pa_invalid") }
  const names = ["machine_id", "idempotency_key", "expected_version", ...route.fields]
  if (!fields || typeof fields !== "object" || Array.isArray(fields) ||
    Object.keys(fields).length !== names.length || names.some((name) => !Object.hasOwn(fields, name)) ||
    typeof fields.machine_id !== "string" || !fields.machine_id ||
    !Number.isSafeInteger(fields.expected_version) || fields.expected_version < 0 ||
    typeof fields.idempotency_key !== "string" || !fields.idempotency_key ||
    new Headers(init.headers).get("Idempotency-Key") !== fields.idempotency_key || !route.accepts(fields)) throw failure("pa_invalid")
  return { word: route.write, kind: "action", fields, id: fields.idempotency_key }
}

function groupRoomRelayRequest(group: RegExpExecArray, url: URL, method: string, init?: RequestInit): AssistantRelayDescriptor {
  const id = group[1] ? decodeURIComponent(group[1]) : "", q = Object.fromEntries(url.searchParams)
  if (method === "GET") {
    const names = id ? ["machine_id", "before_seq", "page_size"] : ["machine_id"]
    if (init?.body != null || group[2] || url.searchParams.size !== names.length || names.some((n) => !url.searchParams.has(n)) || !q.machine_id) throw failure("pa_invalid")
    if (!id) return { word: "project-assistants.groups", kind: "read", fields: { machine_id: q.machine_id }, id: "" }
    if (!/^(0|[1-9][0-9]*)$/.test(q.before_seq) || !/^[1-9][0-9]*$/.test(q.page_size) || !Number.isSafeInteger(Number(q.before_seq)) || Number(q.page_size) > 100) {
      throw failure("pa_invalid")
    }
    return { word: "project-assistants.group-history", kind: "read", fields: { key: { machine_id: q.machine_id, bot_id: id }, before_seq: Number(q.before_seq), page_size: Number(q.page_size) }, id: "" }
  }
  if (url.search || typeof init?.body !== "string") throw failure("pa_invalid")
  const fields = JSON.parse(init.body), cmd = fields.command
  const action = !id && method === "POST" ? "create"
    : id && !group[2] && method === "PATCH" ? "edit"
    : id && !group[2] && method === "DELETE" ? "delete"
    : id && method === "POST" && group[2] === "messages" ? "send"
    : id && method === "POST" && group[2] === "stop" ? "stop"
    : id && method === "POST" && group[2] === "reactions" ? "react" : ""
  if (!action || !cmd?.key?.machine_id || !cmd.key.bot_id || id && cmd.key.bot_id !== id || cmd.operation !== action ||
    !cmd.idempotency_key || new Headers(init.headers).get("Idempotency-Key") !== cmd.idempotency_key) {
    throw failure("pa_invalid")
  }
  return { word: "project-assistants.group-" + action, kind: "action", fields: groupRelayFields(action, fields), id: cmd.idempotency_key as string }
}

function devServerRelayRequest(
  bot: string,
  server: RegExpExecArray,
  url: URL,
  q: Record<string, string>,
  method: string,
  init?: RequestInit,
): AssistantRelayDescriptor {
  const id = server[1] ? decodeURIComponent(server[1]) : "", action = server[2]
  if (!bot) throw failure("pa_invalid")
  if (method === "GET") {
    if (init?.body != null || url.searchParams.size !== 1 || !q.machine_id || (id && action !== "logs")) throw failure("pa_invalid")
    const key = { machine_id: q.machine_id, bot_id: bot }
    return id
      ? { word: "project-assistants.dev-server-logs", kind: "read", fields: { key, id }, id: "" }
      : { word: "project-assistants.dev-servers", kind: "read", fields: { key }, id: "" }
  }
  if (method !== "POST" || !id || action === "logs" || url.search || typeof init?.body !== "string") throw failure("pa_invalid")
  let fields
  try { fields = JSON.parse(init.body) } catch { throw failure("pa_invalid") }
  const names = ["key", "id", "fingerprint", "attempt", "revision", "idempotency_key"]
  if (!fields || typeof fields !== "object" || Array.isArray(fields) || Object.keys(fields).length !== names.length ||
    names.some((name) => !Object.hasOwn(fields, name)) || !fields.key || typeof fields.key !== "object" || Array.isArray(fields.key) ||
    Object.keys(fields.key).length !== 2 || typeof fields.key.machine_id !== "string" || !fields.key.machine_id || fields.key.bot_id !== bot || fields.id !== id ||
    typeof fields.fingerprint !== "string" || !/^[0-9a-fA-F]{64}$/.test(fields.fingerprint) || typeof fields.attempt !== "string" ||
    !Number.isSafeInteger(fields.revision) || fields.revision < 0 || typeof fields.idempotency_key !== "string" || !fields.idempotency_key ||
    new Headers(init.headers).get("Idempotency-Key") !== fields.idempotency_key) {
    throw failure("pa_invalid")
  }
  return { word: "project-assistants.dev-server-" + action, kind: "action", fields: fields as Record<string, unknown>, id: fields.idempotency_key as string }
}

function botSettingsReadRelayRequest(
  key: W.ProjectAssistantBotKey,
  url: URL,
  q: Record<string, string>,
  init: RequestInit | undefined,
  tail: "/memory-view" | "/configuration" | "/login-profiles" | "/extensions" | "/network-settings",
): AssistantRelayDescriptor {
  const fields = tail === "/memory-view"
    ? ["machine_id", "conversation_id", "source_epoch", "layer", "entry_id", "revision"]
    : tail === "/extensions" || tail === "/network-settings"
      ? ["machine_id", "conversation_id"]
      : tail === "/login-profiles"
        ? ["machine_id", "conversation_id", "agent"]
        : ["machine_id", "conversation_id", "agent", "model", ...(url.searchParams.has("login_profile") ? ["login_profile"] : [])]
  if (init?.body != null || [...url.searchParams.keys()].some((f) => !fields.includes(f) && !(tail === "/memory-view" && (f === "page" || f === "page_size"))) || !q.conversation_id || !q.machine_id) {
    throw failure("pa_invalid")
  }
  if (tail === "/memory-view" && (url.searchParams.has("page") || url.searchParams.has("page_size"))) {
    const page = Number(q.page), page_size = Number(q.page_size)
    if (!/^(0|[1-9][0-9]*)$/.test(q.page) || !/^[1-9][0-9]*$/.test(q.page_size) || !Number.isSafeInteger(page) || !Number.isSafeInteger(page_size) ||
      url.searchParams.size !== fields.length + 2 || [...fields, "page", "page_size"].some((name) => url.searchParams.getAll(name).length !== 1)) {
      throw failure("pa_invalid")
    }
    return { word: "project-assistants.memory-view", kind: "read", fields: { ...key, ...q, page, page_size }, id: "" }
  }
  if (tail === "/network-settings" && (url.searchParams.size !== fields.length || fields.some((field) => url.searchParams.getAll(field).length !== 1))) {
    throw failure("pa_invalid")
  }
  return {
    word: "project-assistants." + (tail === "/configuration" && url.searchParams.has("login_profile") ? "configuration-profile" : tail.slice(1)),
    kind: "read",
    fields: { ...key, ...Object.fromEntries(fields.filter((f) => f !== "machine_id").map((f) => [f, q[f] ?? ""])) },
    id: "",
  }
}

interface BotQueryRead {
  word: CarriedWord
  fields: readonly string[]
  require?: readonly string[]
  validate?: (q: Record<string, string>) => boolean
  nestedKey?: boolean
}

const BOT_QUERY_READS: Readonly<Record<string, BotQueryRead>> = {
  "/handoff-card": { word: "project-assistants.handoff-card", fields: ["conversation_id"], require: ["machine_id", "conversation_id"] },
  "/team-plans": { word: "project-assistants.team-plans", fields: [], require: ["machine_id"], nestedKey: true },
  "/output-thumb": {
    word: "project-assistants.output-thumb", fields: ["conversation_id", "message_id", "id", "kind"],
    validate: (q) => q.kind === "output" || q.kind === "input",
  },
  "/artifact-view": {
    word: "project-assistants.artifact-view", fields: ["conversation_id", "message_id", "artifact_id"],
    require: ["conversation_id", "artifact_id"],
  },
  "/artifact-asset": {
    word: "project-assistants.artifact-asset",
    fields: ["conversation_id", "message_id", "artifact_id", "output_sha256", "asset_sha256", "variant"],
    require: ["conversation_id", "artifact_id"],
    validate: (q) => /^[0-9a-f]{64}$/.test(q.output_sha256) && /^[0-9a-f]{64}$/.test(q.asset_sha256)
      && (q.variant === "preview" || q.variant === "full"),
  },
  "/send-receipt": {
    word: "project-assistants.send-receipt", fields: ["conversation_id", "idempotency_key"],
    require: ["machine_id", "conversation_id", "idempotency_key"],
  },
}

function exactBotQuery(
  spec: BotQueryRead, key: W.ProjectAssistantBotKey, url: URL, q: Record<string, string>, init?: RequestInit,
): AssistantRelayDescriptor {
  if (init?.body != null || url.searchParams.size !== spec.fields.length + 1 || !url.searchParams.has("machine_id") ||
    spec.fields.some((field) => !url.searchParams.has(field)) || spec.require?.some((field) => !q[field]) ||
    (spec.validate && !spec.validate(q))) throw failure("pa_invalid")
  const fields = Object.fromEntries(spec.fields.map((field) => [field, q[field]]))
  return { word: spec.word, kind: "read", fields: { ...(spec.nestedKey ? { key } : key), ...fields }, id: "" }
}

function botReadRelayRequest(bot: string, tail: string, url: URL, q: Record<string, string>, init?: RequestInit): AssistantRelayDescriptor {
  if (bot === "status" && !tail) return { word: "project-assistants.status", kind: "read", fields: {}, id: "" }
  if (!bot) return { word: "project-assistants.list", kind: "read", fields: { ...q, page_size: Number(q.page_size) }, id: "" }
  const key: W.ProjectAssistantBotKey = { machine_id: q.machine_id, bot_id: bot }
  if (Object.hasOwn(BOT_QUERY_READS, tail)) return exactBotQuery(BOT_QUERY_READS[tail], key, url, q, init)
  if (tail === "/view" || tail === "/view-follow") return assistantViewRelayRequest(key, url, q, init, tail)
  if (tail === "/routines/preview") {
    const fields = ["machine_id", "project_id", "canonical_id", "kind", "conversation_id", "expression", "time_zone"]
    if (init?.body != null || url.searchParams.size !== fields.length || fields.some((field) => url.searchParams.getAll(field).length !== 1)) throw failure("pa_invalid")
    return {
      word: "project-assistants.routine-preview",
      kind: "read",
      fields: {
        key,
        project: { machine_id: q.machine_id, project_id: q.project_id, canonical_id: q.canonical_id, kind: q.kind },
        conversation_id: q.conversation_id,
        expression: q.expression,
        time_zone: q.time_zone,
      },
      id: "",
    }
  }
  const routines = /^\/routines(?:\/([^/]+)\/runs)?$/.exec(tail)
  if (routines) {
    const fields = ["machine_id", "project_id", "canonical_id", "kind", "conversation_id", "cursor", "page_size"]
    if (init?.body != null || url.searchParams.size !== fields.length || fields.some((f) => !url.searchParams.has(f)) || !/^[1-9][0-9]*$/.test(q.page_size)) throw failure("pa_invalid")
    const page_size = Number(q.page_size)
    if (!Number.isSafeInteger(page_size) || page_size > 100) throw failure("pa_invalid")
    return {
      word: "project-assistants." + (routines[1] ? "routine-runs" : "routines"),
      kind: "read",
      fields: {
        key,
        project: { machine_id: q.machine_id, project_id: q.project_id, canonical_id: q.canonical_id, kind: q.kind },
        conversation_id: q.conversation_id,
        cursor: q.cursor,
        page_size,
        ...(routines[1] ? { routine_id: decodeURIComponent(routines[1]) } : {}),
      },
      id: "",
    }
  }
  if (tail === "/input" || tail === "/output") {
    const fields = tail === "/input"
      ? ["machine_id", "conversation_id", "message_id", "id", "offset"]
      : ["machine_id", "conversation_id", "message_id", "id", "artifact_id", "offset"]
    if (init?.body != null || url.searchParams.size !== fields.length || fields.some((f) => !url.searchParams.has(f)) || !/^(0|[1-9][0-9]*)$/.test(q.offset)) throw failure("pa_invalid")
    const offset = Number(q.offset)
    if (!Number.isSafeInteger(offset) || offset > 100 * 1024 * 1024) throw failure("pa_invalid")
    return {
      word: tail === "/input" ? "project-assistants.input" : "project-assistants.output",
      kind: "read",
      fields: { ...key, conversation_id: q.conversation_id, message_id: q.message_id, id: q.id, ...(tail === "/output" ? { artifact_id: q.artifact_id } : {}), offset },
      id: "",
    }
  }
  if (tail === "/memory-view" || tail === "/configuration" || tail === "/login-profiles" || tail === "/extensions" || tail === "/network-settings") {
    return botSettingsReadRelayRequest(key, url, q, init, tail)
  }
  const picture = /^\/attachments\/([0-9a-f]{64})$/.exec(tail)
  if (picture) {
    if (url.searchParams.size !== 1 || !q.machine_id) throw failure("pa_invalid")
    return { word: "project-assistants.attachment", kind: "read", fields: { ...key, id: picture[1] }, id: "" }
  }
  const action = tail === "/messages" ? "history" : tail === "/events" ? "events" : tail === "/export" ? "export" : tail === "/rules" ? "rules" : tail === "" ? "get" : null
  if (!action) throw failure("pa_invalid")
  const fields: Record<string, unknown> = action === "history"
    ? { key, conversation_id: q.conversation_id, before_seq: Number(q.before_seq), page_size: Number(q.page_size) }
    : action === "events" ? { key, after_seq: Number(q.after_seq), page_size: Number(q.page_size) } : { ...key }
  return { word: `project-assistants.${action}`, kind: "read", fields, id: "" }
}

// Memory writes a Bot source carries, by the path after the Bot.
const memoryActions: Record<string, string> = { "/memory/forget": "forget", "/memory/dream-undo": "dream-undo", "/memory": "memory" }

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
  "/login-profile": "login-profile",
  "/send-now": "send-now",
  "/rules/remove": "rule-remove",
}

function commandMatchesBot(command: Record<string, unknown>, bot: string): boolean {
  const key = command.key
  return !!key && typeof key === "object" && "bot_id" in key && (key as { bot_id?: unknown }).bot_id === bot
}

function botWriteRelayRequest(bot: string, tail: string, url: URL, method: string, init?: RequestInit): AssistantRelayDescriptor {
  if (typeof init?.body !== "string") throw failure("pa_invalid")
  const fields: Record<string, unknown> = JSON.parse(init.body)
  const command = fields.command as Record<string, unknown> | undefined
  if (!command || typeof command !== "object" || typeof command.idempotency_key !== "string") throw failure("pa_invalid")
  if (new Headers(init.headers).get("Idempotency-Key") !== command.idempotency_key) throw failure("pa_invalid")
  if (tail === "/handoff-card") {
    if (method !== "POST" || url.search || !commandMatchesBot(command, bot)) throw failure("pa_invalid")
    return { word: "project-assistants.handoff-card-write", kind: "action", fields, id: command.idempotency_key }
  }
  if (tail === "/team-answer" || tail === "/team-settings") {
    if (method !== "POST" || url.search || !commandMatchesBot(command, bot)) throw failure("pa_invalid")
    return { word: "project-assistants." + (tail === "/team-answer" ? "team-answer" : "team-settings"), kind: "action", fields, id: command.idempotency_key }
  }
  const rename = /^\/artifacts\/([^/]+)\/rename$/.exec(tail)
  if (rename) {
    if (method !== "POST" || url.search || decodeURIComponent(rename[1]) !== fields.artifact_id || !commandMatchesBot(command, bot)) throw failure("pa_invalid")
    return { word: "project-assistants.rename-artifact", kind: "action", fields, id: command.idempotency_key }
  }
  const routine = /^\/routines(?:\/([^/]+)(?:\/(enabled|runs|hook))?)?$/.exec(tail)
  if (routine) {
    const action = method === "DELETE" && routine[1] && !routine[2] ? "routine-delete"
      : method === "POST" && !routine[1] ? "routine-save"
      : method === "POST" && routine[2] === "enabled" ? "routine-enabled"
      : method === "POST" && routine[2] === "runs" ? "routine-test"
      : method === "POST" && routine[2] === "hook" ? "routine-hook" : null
    if (!action || (routine[1] && decodeURIComponent(routine[1]) !== fields.id)) throw failure("pa_invalid")
    return { word: "project-assistants." + action, kind: "action", fields, id: command.idempotency_key }
  }
  const action = !bot && method === "POST" ? "create"
    : bot && !tail && method === "PATCH" ? "edit"
    : method !== "POST" ? null
    : Object.hasOwn(POST_BOT_ACTIONS, tail) ? POST_BOT_ACTIONS[tail]
    : /^\/permissions\/[^/]+\/answer$/.test(tail) ? "answer"
    : Object.hasOwn(memoryActions, tail) ? memoryActions[tail] : null
  if (!action) throw failure("pa_invalid")
  if (action === "send" && fields.compact === true) {
    if (fields.text !== "" || fields.quote_message_id !== "" || fields.images || fields.upload_ids || fields.handoff || fields.call_started) throw failure("pa_invalid")
    delete fields.text // Compact now has a host prompt and no user text.
  }
  if (action === "send" && fields.call_started === true) {
    if (fields.text !== "" || fields.quote_message_id !== "" || fields.images || fields.upload_ids || fields.handoff) throw failure("pa_invalid")
    delete fields.text // This existing carry word has a host greeting shape without user text.
  }
  const attempt = action === "send" && "client_attempt_id" in command ? command.client_attempt_id : undefined
  if (attempt !== undefined && (typeof attempt !== "string" || !attempt)) throw failure("pa_invalid")
  const wordSuffix = action === "send" && Array.isArray(fields.upload_ids) && fields.upload_ids.length
    ? "send-files"
    : action === "send" && Array.isArray(fields.images) && fields.images.length ? "send-pictures" : action
  return { word: `project-assistants.${wordSuffix}`, kind: "action", fields, id: attempt ?? command.idempotency_key }
}

export function assistantRelayRequest(input: string, init?: RequestInit): AssistantRelayDescriptor {
  const url = new URL(input, "http://source.invalid"), method = init?.method ?? "GET"
  if (commandRoute.test(url.pathname) || url.pathname.startsWith("/v1/browser/") || url.pathname === chartersPath || url.pathname.startsWith(chartersPath + "/")) {
    return prefixedRelayRequest(url, method, init)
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
  if (server) return devServerRelayRequest(bot, server, url, q, method, init)
  if (method === "GET") return botReadRelayRequest(bot, tail, url, q, init)
  return botWriteRelayRequest(bot, tail, url, method, init)
}

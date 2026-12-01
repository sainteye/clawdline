import { BotReadObservation, type BotReadMode } from "../project-assistants/read-observation.ts"
import { base64Bytes } from "../legacy/js/net/cloud-crypto.js"
import { isFailureCode, RELAY_CTL_MAX_BYTES } from "../legacy/js/net/cloud-failure.js"
import type * as W from "@clawdline/contract"
import type { CapabilityGap } from "../project-assistants/source-errors.ts"
import type { CharterRequestBody, MemoryReadDetail, ProjectMemoryPage, RosterFailure, RosterScreenEvidence, SharedSettingsAnswer, SharedSettingsWrite, SourceClient } from "../project-assistants/client.js"
import { errorCode, failure, projectChoices, notSent, provablyNotSent } from "../project-assistants/client.ts"
import { libraryRelayRequest, PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL } from "./library-relay.ts"
import { commandRelayRequest, commandRoute, PROJECT_ASSISTANTS_COMMANDS_API_LEVEL } from "./command-relay.ts"
import { readViewRequest, readView } from "../project-assistants/read-views.ts"
import { RosterSSEDecoder, validateRosterRequest, RosterStreamFailure } from "../project-assistants/roster-stream.ts"
import { createViewState, canRead } from "../project-assistants/view-state.ts"
import { rosterMood, rosterShownState, type BotMood } from "../project-assistants/working.ts"
import type { CloudClientHandle, CloudMachine } from "./copied.js"
import { machineCommands } from "./machine-commands.ts"
import { checkCloudViewCommands, checkCloudViewGrant, cloudViewErrorField } from "./project-assistants-view-policy.ts"
import {validRoutineTrigger, isHookTrigger} from "../project-assistants/routine-events.ts"
import {validRoutineHookAnswer} from "../project-assistants/routine-hook-intent.ts"
import type { WorkV2Item } from "../pages/work/api.js"

// Bot routes were built at levels 58/59 on a branch while main used 57-59
// for other routes; they first reached main together at 61. No released
// daemon has 60, so base routes and the view route stay distinct tiers.
export const PROJECT_ASSISTANTS_GROK_API_LEVEL = 100
export const PROJECT_ASSISTANTS_GEMINI_API_LEVEL = 102
const PROJECT_ASSISTANTS_LEAD_TEAM_API_LEVEL = 103
const PROJECT_ASSISTANTS_PERSONAL_GROUPS_API_LEVEL = 105
export const PROJECT_ASSISTANTS_QUEUE_EDIT_API_LEVEL = 104
export const PROJECT_ASSISTANTS_NETWORK_API_LEVEL = 84
export const PROJECT_ASSISTANTS_KEY_PROFILES_API_LEVEL = 82
export const PROJECT_ASSISTANTS_CONNECTOR_CREDENTIALS_API_LEVEL = 83
export const PROJECT_ASSISTANTS_LOGIN_API_LEVEL = 81
export const PROJECT_ASSISTANTS_TOPIC_MEMORY_API_LEVEL = 89
export const PROJECT_ASSISTANTS_MEMORY_SETTINGS_API_LEVEL = 79
export const PROJECT_ASSISTANTS_RENAME_API_LEVEL = 78
export const PROJECT_ASSISTANTS_BROWSER_API_LEVEL = 74
export const PROJECT_ASSISTANTS_GROUPS_API_LEVEL = 76
export const PROJECT_ASSISTANTS_GROUP_CONTEXT_API_LEVEL = 88
export const PROJECT_ASSISTANTS_GROUP_REACTIONS_API_LEVEL = 90
// What a group works on (Codync's group description).
export const PROJECT_ASSISTANTS_GROUP_DESCRIPTION_API_LEVEL = 101
export const PROJECT_ASSISTANTS_HANDOFF_API_LEVEL = 93
export const PROJECT_ASSISTANTS_ROUTINE_EVENTS_API_LEVEL = 75
export const PROJECT_ASSISTANTS_ROUTINES_API_LEVEL = 73
export const PROJECT_ASSISTANTS_FALLBACKS_API_LEVEL = 72
export const PROJECT_ASSISTANTS_INPUTS_API_LEVEL = 70
export const PROJECT_ASSISTANTS_ROSTER_API_LEVEL = 71
export const PROJECT_ASSISTANTS_OUTPUTS_API_LEVEL = 69
export const PROJECT_ASSISTANTS_API_LEVEL = 60
export const PROJECT_ASSISTANTS_VIEW_API_LEVEL = 61
const PROJECT_ASSISTANTS_FOLLOW_API_LEVEL = 132
// Pictures with a message and their read route arrived at 62.
export const PROJECT_ASSISTANTS_PICTURES_API_LEVEL = 62
export const PROJECT_ASSISTANTS_CLOUD_PICTURES_API_LEVEL = 68
// Stopping a queued turn removes that one message, and turns carry started_at, from 63.
export const PROJECT_ASSISTANTS_UNQUEUE_API_LEVEL = 63
// Send now (Codync's steer) arrived at 64; this machine's own console only, until the Cloud relay carries it.
export const PROJECT_ASSISTANTS_SEND_NOW_API_LEVEL = 64
// Listing and revoking a Claude Bot's standing rules arrived at 66; this machine's own console only.
export const PROJECT_ASSISTANTS_RULES_API_LEVEL = 66
// Source-owned server tools and exact rules arrive at 92; earlier sources keep native rules only.
export const PROJECT_ASSISTANTS_SOURCE_RULES_API_LEVEL = 92
// Hiding and deleting a Bot arrived at 67; this machine's own console only, until the Cloud relay carries them.
export const PROJECT_ASSISTANTS_MANAGE_API_LEVEL = 67
export const PROJECT_ASSISTANTS_ROSTER_ACTIONS_API_LEVEL = 95
export const PROJECT_ASSISTANTS_ROUTINE_PREVIEW_API_LEVEL = 96
// The Bots tower's floor placements, one document per machine, arrive at 97.
export const PROJECT_ASSISTANTS_TOWER_FLOORS_API_LEVEL = 97
export const PROJECT_ASSISTANTS_MEMORY_PAGES_API_LEVEL = 98
// Machine-named Bots shared settings, carried over Cloud, arrive at 116.
export const PROJECT_ASSISTANTS_SHARED_SETTINGS_API_LEVEL = 116
// The daemon's one model catalog, GET /v1/model-catalog and its Cloud word, arrives at 120.
export const MODEL_CATALOG_API_LEVEL = 120
/** Team charters: /v1/project-assistant-charters (API 122). */
export const PROJECT_ASSISTANTS_CHARTERS_API_LEVEL = 122
/** Removing a Project's team charter: POST /v1/project-assistant-charters/remove (API 123). */
export const PROJECT_ASSISTANTS_CHARTER_REMOVE_API_LEVEL = 123
export const PROJECT_ASSISTANTS_CHARTER_CONFLICTS_API_LEVEL = 124
/** Charter playbooks: PUT /playbook, POST /playbook-remove and the readers' delivery versions (API 127). */
export const PROJECT_ASSISTANTS_CHARTER_PLAYBOOKS_API_LEVEL = 127
/** Charter workflows, workflow proposals, the change-request target and PUT …/workflow (API 128). */
export const PROJECT_ASSISTANTS_CHARTER_WORKFLOW_API_LEVEL = 128
export const PROJECT_ASSISTANTS_CHARTER_PLAYBOOK_PROPOSALS_API_LEVEL = 131
/** Bot request cards, their person actions and the stalled light, read from a Bot's own machine (API 130). */
export const BOT_REQUESTS_API_LEVEL = 130
const base = "/v1/project-assistants"
export const PROJECT_ASSISTANTS_FIRST_RUN_API_LEVEL = 109
const PROJECT_ASSISTANTS_TEAM_CARDS_API_LEVEL = 110
const PROJECT_ASSISTANTS_DEFER_TRACE_COUNT_API_LEVEL = 113
const PROJECT_ASSISTANTS_EXCHANGE_EXCERPTS_API_LEVEL = 125
const PROJECT_ASSISTANTS_REPLY_INPUT_API_LEVEL = 121
const PROJECT_ASSISTANTS_PROGRESS_API_LEVEL = 118
const PROJECT_ASSISTANTS_SETTINGS_BASE_API_LEVEL = 117
const LOCAL_BOT_READ_TIMEOUT_MS = 15_000
type AssistantRequestMode = "standard" | "plain-send" | "cloud-roster" | "cloud-view" | "local-view"
export type AssistantFetch = (input: string, init?: RequestInit, observation?: BotReadObservation) => Promise<Response>
export interface AssistantWorkIntent {token:string;machineID:string;item:WorkV2Item;current:()=>boolean}
export interface AssistantGrant {
  accountKey: string
  readerID: string
  machineID: string
  authorizationRevision: string
  apiLevel: number | undefined
  descriptorPending?: boolean
  paired: boolean
  online: boolean
  writable: boolean
  /** The machine's own name, when Cloud knows it. */
  name?: string
}

/** Preserve source refusals verbatim; transport failures retain their original evidence. */
export class AssistantTransportFailure extends Error {
  readonly contract_version = "project-assistants.v1"
  readonly error: W.ProjectAssistantFailure
  readonly response: unknown
  constructor(code: W.ProjectAssistantErrorCode, response: unknown, field = "") {
    super(code)
    this.error = {...failure(code).error, field}
    this.response = response
  }
}

/** Layers whose refusal is decided before this machine runs anything. */
const REFUSED_BEFORE_RUNNING = new Set(["mac_preflight", "mac_transport"])
const PREFLIGHT_CODES: Readonly<Record<string, W.ProjectAssistantErrorCode>> = {
  malformed_command: "pa_invalid", malformed_read: "pa_invalid", unserializable_read: "pa_invalid",
  unknown_command: "pa_unsupported", cloud_commands_disabled: "pa_read_only", wrong_machine: "pa_scope_denied",
}
/**
 * A write the machine refused at its door, or the relay could not hand to a
 * connected machine, never ran: it stays a typed, not-sent refusal whose
 * field names the layer, instead of becoming outcome unknown.
 */
export function refusedBeforeRunning(evidence: unknown): AssistantTransportFailure | null {
  const e = evidence as {code?: unknown; layer?: unknown} | null
  if (!e || typeof e !== "object" || typeof e.layer !== "string") return null
  const code = typeof e.code === "string" ? e.code : ""
  if (e.layer === "relay" && code === "machine_offline") return notSent(new AssistantTransportFailure("pa_offline",evidence,"relay"))
  if (!REFUSED_BEFORE_RUNNING.has(e.layer)) return null
  return notSent(new AssistantTransportFailure(PREFLIGHT_CODES[code] ?? "pa_offline",evidence,e.layer))
}
function sourceFailure(value: unknown): value is W.ProjectAssistantErrorResponse {
  return typeof value === "object" && value !== null && "contract_version" in value &&
    "error" in value && typeof value.error === "object" && value.error !== null && "code" in value.error
}
function endpoint(key: W.ProjectAssistantBotKey, suffix = "") { return `${base}/${encodeURIComponent(key.bot_id)}${suffix}` }
function query(fields: Record<string, string | number>) { return "?" + new URLSearchParams(Object.entries(fields).map(([k,v]) => [k,String(v)])) }

/** One immutable authority, independent of the console's selected machine. */
export class ProjectAssistantSourceClient implements SourceClient {
  readonly machineID: string
  readonly authorizationRevision: string
  readonly grant: Readonly<AssistantGrant>
  canTeamCards() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_TEAM_CARDS_API_LEVEL }
  canDeferTraceCount() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_DEFER_TRACE_COUNT_API_LEVEL }
  canExchangeExcerpts() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_EXCHANGE_EXCERPTS_API_LEVEL }
  canReadProgress() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_PROGRESS_API_LEVEL }
  canSettingsBase() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_SETTINGS_BASE_API_LEVEL }
  canGroups() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_GROUPS_API_LEVEL }
  capabilityGap(): CapabilityGap {
    const live = this.currentGrant()
    if (!live || !live.online) return "offline"
    if (live.apiLevel === undefined) return live.descriptorPending ? "pending" : "outdated"
    return "outdated"
  }
  canLeadTeamDefault() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_LEAD_TEAM_API_LEVEL }
  canGroupContext() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_GROUP_CONTEXT_API_LEVEL }
  canGroupDescription() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_GROUP_DESCRIPTION_API_LEVEL }
  canPersonalGroups() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_PERSONAL_GROUPS_API_LEVEL }
  canGroupReactions() { try { this.check(new AbortController().signal,true,true,PROJECT_ASSISTANTS_GROUP_REACTIONS_API_LEVEL);return true } catch { return false } }
  groupReact(r:W.ProjectAssistantGroupReactRequest,s:AbortSignal) {
    return this.request<W.ProjectAssistantReceiptResponse>(base+"/rooms/groups/"+encodeURIComponent(r.command.key.bot_id)+"/reactions",s,r,"POST",true,PROJECT_ASSISTANTS_GROUP_REACTIONS_API_LEVEL)
  }
  async groups(r:W.ProjectAssistantGroupListRequest,s:AbortSignal) {
    this.key({machine_id:r.machine_id,bot_id:""})
    const answer=await this.request<W.ProjectAssistantGroupListResponse>(base+"/rooms/groups"+query({machine_id:this.machineID}),s,undefined,"GET",true,PROJECT_ASSISTANTS_GROUPS_API_LEVEL)
    return {...answer,source:this.observeRosterSource(answer.contract_version,answer.source)}
  }
  groupHistory(r:W.ProjectAssistantGroupHistoryRequest,s:AbortSignal) { this.key(r.key);return this.request<W.ProjectAssistantGroupHistoryResponse>(base+"/rooms/groups/"+encodeURIComponent(r.key.bot_id)+query({machine_id:this.machineID,before_seq:r.before_seq,page_size:r.page_size}),s,undefined,"GET",true,PROJECT_ASSISTANTS_GROUPS_API_LEVEL) }
  createGroup(r:W.ProjectAssistantGroupCreateRequest,s:AbortSignal) {
    const level=r.settings.target.project_id===""?PROJECT_ASSISTANTS_PERSONAL_GROUPS_API_LEVEL:r.settings.description!==undefined?PROJECT_ASSISTANTS_GROUP_DESCRIPTION_API_LEVEL:PROJECT_ASSISTANTS_GROUPS_API_LEVEL
    return this.request<W.ProjectAssistantGroupResponse>(base+"/rooms/groups",s,r,"POST",true,level)
  }
  editGroup(r:W.ProjectAssistantGroupEditRequest,s:AbortSignal) { return this.request<W.ProjectAssistantGroupResponse>(base+"/rooms/groups/"+encodeURIComponent(r.command.key.bot_id),s,r,"PATCH",true,r.settings.description!==undefined?PROJECT_ASSISTANTS_GROUP_DESCRIPTION_API_LEVEL:PROJECT_ASSISTANTS_GROUPS_API_LEVEL) }
  deleteGroup(r:W.ProjectAssistantGroupDeleteRequest,s:AbortSignal) { return this.request<W.ProjectAssistantReceiptResponse>(base+"/rooms/groups/"+encodeURIComponent(r.command.key.bot_id),s,r,"DELETE",true,PROJECT_ASSISTANTS_GROUPS_API_LEVEL) }
  stopGroup(r:W.ProjectAssistantGroupStopRequest,s:AbortSignal) { return this.request<W.ProjectAssistantGroupStopResponse>(base+"/rooms/groups/"+encodeURIComponent(r.command.key.bot_id)+"/stop",s,r,"POST",true,PROJECT_ASSISTANTS_GROUPS_API_LEVEL) }
  sendGroup(r:W.ProjectAssistantGroupSendRequest,s:AbortSignal) {
    if(r.quote&&(!Number.isSafeInteger(r.quote.seq)||r.quote.seq<1))return Promise.reject(notSent(failure("pa_invalid")))
    return this.request<W.ProjectAssistantGroupSendResponse>(base+"/rooms/groups/"+encodeURIComponent(r.command.key.bot_id)+"/messages",s,r,"POST",true,r.quote?PROJECT_ASSISTANTS_GROUP_CONTEXT_API_LEVEL:PROJECT_ASSISTANTS_GROUPS_API_LEVEL)
  }
  teamPlans(r:W.ProjectAssistantTeamPlansRequest,s:AbortSignal) { this.key(r.key);return this.request<W.ProjectAssistantTeamPlansResponse>(endpoint(r.key,"/team-plans")+query({machine_id:this.machineID}),s,undefined,"GET",true,PROJECT_ASSISTANTS_GROUPS_API_LEVEL) }
  answerTeamPlan(r:W.ProjectAssistantTeamAnswerRequest,s:AbortSignal) { return this.request<W.ProjectAssistantTeamAnswerResponse>(endpoint(r.command.key,"/team-answer"),s,r,"POST",true,PROJECT_ASSISTANTS_GROUPS_API_LEVEL) }
  private readonly transport: AssistantFetch
  private readonly currentGrant: () => AssistantGrant | null
  private readonly reportRosterFailure?: (failure: RosterFailure) => void
  private readonly reportRead?: (data: Record<string, unknown>) => void
  private readonly lifetime = new AbortController()
  private access: W.ProjectAssistantAccess = "hidden"
  private lastStatus: W.ProjectAssistantSourceStatus | null = null
  private observedWriteAccess: boolean | null = null
  private rememberSource(source: W.ProjectAssistantSourceStatus) {
    this.access=source.access;this.lastStatus=source
    if(source.fresh&&source.state==="online")this.observedWriteAccess=source.readable&&source.writable&&source.access==="interactive"
  }
  constructor(grant: AssistantGrant, transport: AssistantFetch, currentGrant: () => AssistantGrant | null,
    reportRosterFailure?: (failure: RosterFailure) => void, reportRead?: (data: Record<string, unknown>) => void) {
    this.grant = { ...grant }; this.machineID = grant.machineID; this.authorizationRevision = grant.authorizationRevision
    this.transport = transport; this.currentGrant = currentGrant
    this.reportRosterFailure = reportRosterFailure
    this.reportRead = reportRead
  }
  revoke() { this.lifetime.abort() }
  get machineName() {
    const grant=this.currentGrant()
    return grant?.authorizationRevision===this.authorizationRevision?grant.name:undefined
  }
  get browserRemote() { return this.grant.accountKey !== "local" }
  browserUnavailable(): string {
    try { this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_BROWSER_API_LEVEL); return "" }
    catch (error) { return sourceFailure(error) ? error.error.code : "pa_offline" }
  }
  async browser<T>(key: W.ProjectAssistantBotKey, conversation: string, method: "GET" | "POST", path: string, body: unknown, signal: AbortSignal): Promise<T> {
    const minimum = PROJECT_ASSISTANTS_BROWSER_API_LEVEL, write = method === "POST"
    const url = new URL(path,"http://source.invalid")
    let fields: Record<string,unknown>
    try {
      this.key(key)
      if (!key.bot_id || !conversation || url.origin !== "http://source.invalid") throw failure("pa_invalid")
      this.check(signal,write,true,minimum)
      fields = write ? {...body as Record<string,unknown>} : Object.fromEntries(url.searchParams)
      // Target fields are owned here, and never accepted from panel arguments.
      if (["bot_id","owner","machine_id"].some(field => field in fields)) throw failure("pa_invalid")
      fields = {...fields,bot_id:key.bot_id,conversation}
      if (!write) { url.search=""; for(const [k,v] of Object.entries(fields))url.searchParams.set(k,String(v)) }
      browserRelayRequest(url,method,write?fields:undefined,write?"validation":"")
    } catch(error) { throw notSent(error) }
    const control=new AbortController(),abort=()=>control.abort()
    signal.addEventListener("abort",abort,{once:true});this.lifetime.signal.addEventListener("abort",abort,{once:true})
    try {
      const response=await this.transport(url.pathname+url.search,{method,signal:control.signal,cache:"no-store",...(write?{headers:{"Content-Type":"application/json","Idempotency-Key":crypto.randomUUID()},body:JSON.stringify(fields)}:{})})
      this.recheck(signal,write,true,minimum,response)
      const answer=await response.json()
      this.recheck(signal,write,true,minimum,answer)
      const raw=answer?.error, code=typeof raw==="string"?raw:raw?.code
      if(!response.ok||code) {
        const error=Object.assign(new Error(typeof answer?.detail==="string"?answer.detail:code??"browser_unavailable"),{code:code??"browser_unavailable",response:answer})
        throw error
      }
      return answer as T
    } finally { signal.removeEventListener("abort",abort);this.lifetime.signal.removeEventListener("abort",abort) }
  }
  current(): boolean { try {this.check(new AbortController().signal,false,false);return true} catch {return false} }
  private check(signal: AbortSignal, write: boolean, content: boolean, minimum = PROJECT_ASSISTANTS_API_LEVEL, mode: AssistantRequestMode = "standard") {
    const live = this.currentGrant()
    if (!live || this.lifetime.signal.aborted || live.accountKey !== this.grant.accountKey ||
      live.readerID !== this.grant.readerID || live.machineID !== this.machineID || live.authorizationRevision !== this.authorizationRevision) throw failure("pa_revoked")
    if (signal.aborted) throw new DOMException("Aborted", "AbortError")
    if (!live.paired) throw failure("pa_unpaired")
    if (mode === "cloud-view") { checkCloudViewGrant(live, minimum); return }
    // A machine that is not reporting may have been updated since its version was
    // last read; "too old" would send the person to update a machine that is down.
    if (!live.online && (live.apiLevel === undefined || live.apiLevel < minimum)) throw failure("pa_offline")
    if (live.apiLevel === undefined) {
      if (mode !== "cloud-roster") throw failure("pa_unsupported")
    } else if (live.apiLevel < minimum) throw failure("pa_unsupported")
    if (mode === "plain-send") {
      if (!live.writable || this.observedWriteAccess === false) throw failure("pa_read_only")
      return
    }
    if (!live.online) throw failure("pa_offline")
    if (minimum === PROJECT_ASSISTANTS_SOURCE_RULES_API_LEVEL) {
      const status = this.lastStatus
      if (status?.dev_servers_supported !== true || !status.fresh || status.state !== "online") throw failure("pa_unsupported")
      if (status.machine_id !== this.machineID || !status.readable || status.access === "hidden") throw failure("pa_scope_denied")
    }
    if (write && content && (!live.writable || this.access !== "interactive" || !this.lastStatus?.writable || !this.lastStatus.fresh)) throw failure("pa_read_only")
    if (write && !content) {
      if (!this.lastStatus?.fresh || this.lastStatus.state !== "online") throw failure("pa_offline")
      if (!this.lastStatus.readable) throw failure("pa_scope_denied")
    }
  }
  private key(key: W.ProjectAssistantBotKey) { if (key.machine_id !== this.machineID) throw failure("pa_scope_denied") }
  private async request<T>(path: string, signal: AbortSignal, body?: { command: W.ProjectAssistantCommand } | W.ProjectAssistantDevServerControlRequest | W.ProjectAssistantTowerFloorRequest | SharedSettingsWrite | CharterRequestBody, method = "GET", content = true, minimum = PROJECT_ASSISTANTS_API_LEVEL, mode: AssistantRequestMode = "standard", observation?: BotReadObservation): Promise<T> {
    const write = method !== "GET"
    // Refusals here precede the transport, so they prove the write never left.
    try { this.check(signal,write,content,minimum,mode); if (body) this.key("command" in body ? body.command.key : "key" in body ? body.key : {machine_id:body.machine_id,bot_id:""}) } catch (error) { throw notSent(error) }
    const control = new AbortController(), abort = () => control.abort()
    signal.addEventListener("abort",abort,{once:true}); this.lifetime.signal.addEventListener("abort",abort,{once:true})
    const expired = mode === "local-view" ? new DOMException("Bot read timed out", "TimeoutError") : undefined
    const deadline = expired ? setTimeout(() => control.abort(expired), LOCAL_BOT_READ_TIMEOUT_MS) : undefined
    let answered = false
    try {
      const response = await this.transport(path,{method,signal:control.signal,cache:"no-store",
        ...(body ? {body:JSON.stringify(body),headers:{"Content-Type":"application/json","Idempotency-Key":"command" in body ? body.command.idempotency_key : body.idempotency_key}} : {})},observation)
      this.recheck(signal,write,content,minimum,response,mode)
      const answer: unknown = await response.json()
      this.recheck(signal,write,content,minimum,answer,mode)
      if (expired && control.signal.reason === expired) throw expired
      answered = true
      if (sourceFailure(answer)) throw answer
      if (!response.ok) throw (write && refusedBeforeRunning(answer)) || new AssistantTransportFailure(response.status === 501 ? "pa_unsupported" : write ? "pa_outcome_unknown" : "pa_offline",answer)
      return answer as T
    } catch (error) {
      if (answered || error instanceof AssistantTransportFailure) throw error
      if (expired && control.signal.reason === expired) {
        this.recheck(signal,write,content,minimum,error,mode)
        throw new AssistantTransportFailure("pa_offline",error,"read_deadline")
      }
      // A transport that refused before sending says so; nothing crossed.
      if (provablyNotSent(error)) {
        try { this.check(signal,write,content,minimum,mode) } catch (current) { throw notSent(current) }
        throw sourceFailure(error) ? error : notSent(new AssistantTransportFailure("pa_offline",error))
      }
      this.recheck(signal,write,content,minimum,error,mode)
      if (sourceFailure(error)) throw error
      const refused = write ? refusedBeforeRunning(error) : null
      if (refused) throw refused
      const unsupportedRead = (mode === "cloud-roster" || mode === "cloud-view") && (error as {code?: unknown} | null)?.code === "unknown_command"
      throw new AssistantTransportFailure(write ? "pa_outcome_unknown" : unsupportedRead ? "pa_unsupported" : "pa_offline",error,cloudViewErrorField(mode,error))
    } finally { clearTimeout(deadline); signal.removeEventListener("abort",abort); this.lifetime.signal.removeEventListener("abort",abort) }
  }
  /**
   * After a write reached the transport, a changed grant or an abort cannot
   * prove that nothing happened. Reads keep their typed refusal; writes become
   * outcome unknown and retain what the transport returned as evidence.
   */
  private recheck(signal: AbortSignal, write: boolean, content: boolean, minimum: number, evidence: unknown, mode: AssistantRequestMode = "standard") {
    try { this.check(signal,write,content,minimum,mode) }
    catch (error) { if (!write) throw error; throw new AssistantTransportFailure("pa_outcome_unknown",{evidence,authority:error}) }
  }
  canFirstRun() {
    return this.grant.accountKey === "local" && (this.grant.apiLevel ?? 0) >= PROJECT_ASSISTANTS_FIRST_RUN_API_LEVEL
  }
  firstRun(signal: AbortSignal) {
    if (!this.canFirstRun()) throw failure("pa_unsupported")
    return this.request<W.ProjectAssistantFirstRun>(base + "/first-run", signal, undefined, "GET", true, PROJECT_ASSISTANTS_FIRST_RUN_API_LEVEL)
  }
  async status(s: AbortSignal): Promise<W.ProjectAssistantSourcesResponse> {
    // An unavailable source is a typed status, never an authoritative empty roster.
    const grant = this.currentGrant()
    if (!grant || this.lifetime.signal.aborted) throw failure("pa_revoked")
    const state: W.ProjectAssistantSourceState | null = !grant.paired ? "unpaired" : !grant.online ? "offline" : grant.apiLevel === undefined || grant.apiLevel < PROJECT_ASSISTANTS_API_LEVEL ? "unsupported" : null
    if (s.aborted) throw new DOMException("Aborted","AbortError")
    if (state) return {contract_version:"project-assistants.v1",sources:[(state === "offline" || state === "unsupported") && this.lastStatus
      ? {...this.lastStatus,state,writable:false,fresh:false}
      : {machine_id:this.machineID,state,access:"hidden",readable:false,writable:false,fresh:false,observed_at:"",capabilities:[]}]}
    try {
      const answer = await this.request<W.ProjectAssistantSourcesResponse>(base+"/status",s)
      const own = answer.sources.find(source => source.machine_id === this.machineID)
      if (!own || answer.contract_version !== "project-assistants.v1") throw new AssistantTransportFailure("pa_invalid",answer)
      const effective = {...own,writable:own.writable && this.currentGrant()?.writable === true}
      this.rememberSource(effective)
      return {...answer,sources:[effective]}
    } catch (error) {
      this.access="hidden"
      if (this.lastStatus) this.lastStatus={...this.lastStatus,fresh:false,writable:false}
      throw error
    }
  }
  async projects(r: W.ProjectAssistantProjectsRequest,s: AbortSignal) {
    this.key({machine_id:r.machine_id,bot_id:""})
    if(typeof r.cursor!=="string"||!Number.isInteger(r.page_size)||r.page_size<1||r.page_size>100)throw failure("pa_invalid")
    const answer = projectChoices(await this.request<W.ProjectAssistantProjectsResponse>("/v1/project-assistant-targets"+query({...r,...(this.canGemini()?{include_gemini:"true"}:{})}),s),r)
    this.check(s,false,false)
    const source={...answer.source,writable:answer.source.writable && this.currentGrant()?.writable === true}
    this.rememberSource(source)
    return {...answer,source}
  }
  async list(r: W.ProjectAssistantListRequest,s: AbortSignal,onFailure?: (failure: RosterFailure) => void) {
    this.key({machine_id:r.machine_id,bot_id:""})
    let answered = false
    try {
      const mode = this.grant.accountKey === "local" ? "standard" : "cloud-roster"
      const answer=await this.request<W.ProjectAssistantListResponse>(base+query({...r}),s,undefined,"GET",true,PROJECT_ASSISTANTS_API_LEVEL,mode)
      answered = true
      const source=this.observeRosterSource(answer.contract_version,answer.sources?.find(item=>item.machine_id===this.machineID))
      return {...answer,sources:[source]}
    } catch (error) {
      if ((this.reportRosterFailure || onFailure) && !s.aborted && !this.lifetime.signal.aborted) {
        const transport = error instanceof AssistantTransportFailure
          ? error.response as {code?: unknown; status?: unknown; ref?: {seq?: unknown}} | null : null
        const sourceCode = sourceFailure(error) ? error.error.code : null
        const transportCode = transport?.code
        const seq = transport?.ref?.seq
        const evidence: RosterFailure = {
          machine: this.machineID,
          code: typeof sourceCode === "string" && isFailureCode(sourceCode) ? sourceCode : "unavailable",
          stage: answered ? "answer" : provablyNotSent(error) ? "admission" : "request",
          transport_code: typeof transportCode === "string" && isFailureCode(transportCode) ? transportCode : null,
          status: typeof transport?.status === "number" && Number.isInteger(transport.status) ? transport.status : null,
          has_ref: typeof seq === "number" && Number.isSafeInteger(seq),
          request_seq: typeof seq === "number" && Number.isSafeInteger(seq) ? seq : null,
          api_level: this.currentGrant()?.apiLevel ?? null,
        }
        try { onFailure?.(evidence) } catch { /* Diagnostics cannot change the roster result. */ }
        try { this.reportRosterFailure?.(evidence) } catch { /* Diagnostics cannot change the roster result. */ }
      }
      throw error
    }
  }
  private observeRosterSource(version: string,source: W.ProjectAssistantSourceStatus|undefined) {
    if(version!=="project-assistants.v1"||!source||source.machine_id!==this.machineID)throw failure("pa_invalid")
    const grant = this.currentGrant()
    const effective={...source,writable:source.writable&&grant?.writable===true&&grant.apiLevel!==undefined}
    this.rememberSource(effective)
    return effective
  }
  canRoster() {
    if (this.grant.accountKey !== "local" || (this.grant.apiLevel ?? 0) < PROJECT_ASSISTANTS_ROSTER_API_LEVEL) return false
    try { this.check(this.lifetime.signal,false,false,PROJECT_ASSISTANTS_ROSTER_API_LEVEL); return true } catch { return false }
  }
  /** One local connection. The caller alone owns application, cursors and retries. */
  async subscribeRoster(r: W.ProjectAssistantRosterRequest, receive: (frame: W.ProjectAssistantRosterFrame) => void, s: AbortSignal): Promise<void> {
    this.check(s,false,false,PROJECT_ASSISTANTS_ROSTER_API_LEVEL)
    if (this.grant.accountKey !== "local" || (this.grant.apiLevel ?? 0) < PROJECT_ASSISTANTS_ROSTER_API_LEVEL) throw failure("pa_unsupported")
    validateRosterRequest(r); this.key({machine_id:r.machine_id,bot_id:""})
    // Capture input too: caller mutation must not replace the frame's scope.
    const request = { ...r }, decoder = new RosterSSEDecoder(request), control = new AbortController()
    let reader: ReadableStreamDefaultReader<Uint8Array> | undefined
    let body: ReadableStream<Uint8Array> | null = null
    const abort = () => { control.abort(); if (reader) void reader.cancel().catch(() => undefined) }
    s.addEventListener("abort",abort,{once:true}); this.lifetime.signal.addEventListener("abort",abort,{once:true})
    try {
      const response = await this.transport(base+"/roster-events"+query({machine_id:request.machine_id,...(request.project_id !== undefined ? {project_id:request.project_id} : {}),...(request.cursor !== undefined ? {cursor:request.cursor} : {})}),{method:"GET",signal:control.signal,cache:"no-store",headers:{Accept:"text/event-stream"}})
      body = response.body
      this.check(s,false,false,PROJECT_ASSISTANTS_ROSTER_API_LEVEL)
      if (!response.ok) {
        const answer: unknown = await response.json()
        this.check(s,false,false,PROJECT_ASSISTANTS_ROSTER_API_LEVEL)
        if (sourceFailure(answer)) throw answer
        throw new AssistantTransportFailure(response.status === 501 ? "pa_unsupported" : "pa_offline",answer)
      }
      if (response.headers.get("Content-Type")?.split(";",1)[0].trim().toLowerCase() !== "text/event-stream" || !response.body) throw new RosterStreamFailure("invalid")
      reader = response.body.getReader()
      for (;;) {
        const chunk = await reader.read()
        this.check(s,false,false,PROJECT_ASSISTANTS_ROSTER_API_LEVEL)
        if (chunk.done) return decoder.end()
        decoder.push(chunk.value, frame => {
          this.check(s,false,false,PROJECT_ASSISTANTS_ROSTER_API_LEVEL)
          // Wire read identities are source-issued (including the local owner
          // digest), not the host's logical "local"/account reader label.
          receive({...frame,changes:frame.changes?.map(row => row.summary ? {...row,summary:{...row.summary,source:{...row.summary.source,writable:row.summary.source.writable && this.currentGrant()?.writable === true}}} : row)})
        })
      }
    } catch (error) {
      this.check(s,false,false,PROJECT_ASSISTANTS_ROSTER_API_LEVEL)
      if (sourceFailure(error)) throw error
      throw new AssistantTransportFailure("pa_offline",error)
    } finally {
      s.removeEventListener("abort",abort); this.lifetime.signal.removeEventListener("abort",abort)
      control.abort()
      if (reader) { void reader.cancel().catch(() => undefined); reader.releaseLock() }
      else if (body) void body.cancel().catch(() => undefined)
    }
  }
  canRoutineEvents() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_ROUTINE_EVENTS_API_LEVEL }
  canRoutines() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_ROUTINES_API_LEVEL }
  canRoutinePreview() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_ROUTINE_PREVIEW_API_LEVEL }
  async routinePreview(r: W.ProjectAssistantRoutinePreviewRequest, s: AbortSignal) {
    this.key(r.key)
    if(r.project.machine_id!==this.machineID || !r.conversation_id)throw failure("pa_scope_denied")
    const answer=await this.request<W.ProjectAssistantRoutinePreviewResponse>(endpoint(r.key,"/routines/preview")+query({
      machine_id:this.machineID, project_id:r.project.project_id, canonical_id:r.project.canonical_id,
      kind:r.project.kind, conversation_id:r.conversation_id, expression:r.expression, time_zone:r.time_zone,
    }),s,undefined,"GET",true,PROJECT_ASSISTANTS_ROUTINE_PREVIEW_API_LEVEL)
    if(answer?.contract_version!=="project-assistants.v1" || !Number.isFinite(Date.parse(answer.next_due)))throw failure("pa_invalid")
    return answer
  }
  async routines(r: W.ProjectAssistantRoutineListRequest,s: AbortSignal) {
    this.key(r.key)
    if(r.project.machine_id!==this.machineID || !Number.isInteger(r.page_size) || r.page_size<1 || r.page_size>100 || !r.conversation_id || r.cursor.length>4096)throw failure("pa_invalid")
    const suffix="/routines"+(r.routine_id?"/"+encodeURIComponent(r.routine_id)+"/runs":"")
    const answer=await this.request<W.ProjectAssistantRoutineListResponse>(endpoint(r.key,suffix)+query({machine_id:this.machineID,project_id:r.project.project_id,canonical_id:r.project.canonical_id,kind:r.project.kind,conversation_id:r.conversation_id,cursor:r.cursor,page_size:r.page_size}),s,undefined,"GET",true,PROJECT_ASSISTANTS_ROUTINES_API_LEVEL)
    const same=(a:W.ProjectAssistantBotKey,b:W.ProjectAssistantBotKey)=>a?.machine_id===b.machine_id&&a.bot_id===b.bot_id
    const scope=(a:W.ProjectAssistantProjectScope)=>a?.machine_id===r.project.machine_id&&a.project_id===r.project.project_id&&a.canonical_id===r.project.canonical_id&&a.kind===r.project.kind
    if(answer.contract_version!=="project-assistants.v1" || answer.source?.machine_id!==this.machineID || !answer.fence || !same(answer.fence.key,r.key) || !scope(answer.fence.project) || answer.fence.conversation_id!==r.conversation_id || !Array.isArray(answer.definitions) || !Array.isArray(answer.runs) || answer.definitions.length+answer.runs.length>r.page_size || typeof answer.next_cursor!=="string")throw failure("pa_scope_denied")
    for(const d of answer.definitions)if(!same(d.key,r.key)||!scope(d.project)||d.conversation_id!==r.conversation_id)throw failure("pa_scope_denied")
    for(const run of answer.runs)if(run.routine_id!==r.routine_id)throw failure("pa_scope_denied")
    answer.source={...answer.source,writable:answer.source.writable&&this.currentGrant()?.writable===true};this.rememberSource(answer.source)
    return answer
  }
  private async routineWrite(path:string,r:{command:W.ProjectAssistantCommand},s:AbortSignal,method="POST",minimum=PROJECT_ASSISTANTS_ROUTINES_API_LEVEL) {
    const answer=await this.request<W.ProjectAssistantReceiptResponse>(path,s,r,method,true,minimum)
    const receipt=answer?.receipt,c=receipt?.command,key=r.command.key
    if(answer?.contract_version!=="project-assistants.v1"||!receipt?.id||!receipt.resource_id||!c||c.key?.machine_id!==key.machine_id||c.key.bot_id!==key.bot_id||c.operation!=="edit"||c.idempotency_key!==r.command.idempotency_key||!['accepted','delivered'].includes(receipt.state))throw new AssistantTransportFailure("pa_outcome_unknown",answer)
    return answer
  }
  saveRoutine(r:W.ProjectAssistantRoutineSaveRequest,s:AbortSignal) {
    if(!Array.isArray(r.triggers)||r.triggers.some(t=>!validRoutineTrigger(t)))throw notSent(failure("pa_invalid"))
    if(r.triggers.some(isHookTrigger)&&!this.canRoutineEvents())throw notSent(failure("pa_unsupported"))
    return this.routineWrite(endpoint(r.command.key,"/routines"),r,s,"POST",r.triggers.some(isHookTrigger)?PROJECT_ASSISTANTS_ROUTINE_EVENTS_API_LEVEL:PROJECT_ASSISTANTS_ROUTINES_API_LEVEL)
  }
  async routineHook(r:W.ProjectAssistantRoutineHookRequest,s:AbortSignal) {
    try {
      const k=r.command.key,f=r.fence
      if(!r.id||!Number.isSafeInteger(r.expected_revision)||r.expected_revision<1||typeof r.rotate!=="boolean"||r.command.operation!=="edit"||f.key.machine_id!==k.machine_id||f.key.bot_id!==k.bot_id||f.project.machine_id!==k.machine_id||!f.project.project_id||!f.project.canonical_id||!f.conversation_id)throw notSent(failure("pa_scope_denied"))
      const answer=await this.request<W.ProjectAssistantRoutineHookResponse>(endpoint(k,"/routines/"+encodeURIComponent(r.id)+"/hook"),s,r,"POST",true,PROJECT_ASSISTANTS_ROUTINE_EVENTS_API_LEVEL)
      if(!validRoutineHookAnswer(answer,r.id,k.machine_id))throw new AssistantTransportFailure("pa_outcome_unknown",null)
      return answer
    } catch(error) {
      // A hook response may contain a key. Never retain it in diagnostic evidence.
      if(error instanceof AssistantTransportFailure)throw new AssistantTransportFailure(error.error.code,null)
      throw error
    }
  }
  enableRoutine(r:W.ProjectAssistantRoutineEnabledRequest,s:AbortSignal) { return this.routineWrite(endpoint(r.command.key,"/routines/"+encodeURIComponent(r.id)+"/enabled"),r,s) }
  deleteRoutine(r:W.ProjectAssistantRoutineActionRequest,s:AbortSignal) { return this.routineWrite(endpoint(r.command.key,"/routines/"+encodeURIComponent(r.id)),r,s,"DELETE") }
  testRoutine(r:W.ProjectAssistantRoutineActionRequest,s:AbortSignal) { return this.routineWrite(endpoint(r.command.key,"/routines/"+encodeURIComponent(r.id)+"/runs"),r,s) }
  create(r: W.ProjectAssistantCreateRequest,s: AbortSignal) { return this.request<W.ProjectAssistantBotResponse>(base,s,r,"POST",true,r.settings?.agent==="antigravity"?PROJECT_ASSISTANTS_GEMINI_API_LEVEL:r.settings?.agent==="grok"?PROJECT_ASSISTANTS_GROK_API_LEVEL:r.settings?.fallback_steps!==undefined?PROJECT_ASSISTANTS_KEY_PROFILES_API_LEVEL:PROJECT_ASSISTANTS_API_LEVEL) }
  async get(r: W.ProjectAssistantBotKey,s: AbortSignal) {
    this.key(r)
    const answer = await this.request<W.ProjectAssistantGetResponse>(endpoint(r)+query({machine_id:this.machineID}),s)
    this.check(s,false,false)
    if (answer.source) {
      if (answer.source.machine_id !== this.machineID || answer.bot.key.machine_id !== this.machineID || answer.bot.key.bot_id !== r.bot_id) throw failure("pa_scope_denied")
      answer.source={...answer.source,writable:answer.source.writable && this.currentGrant()?.writable === true}
      this.rememberSource(answer.source)
    }
    return answer
  }
  canGrok() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_GROK_API_LEVEL }
  canGemini() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_GEMINI_API_LEVEL }
  canFallbacks() { try { this.check(this.lifetime.signal,false,false,PROJECT_ASSISTANTS_FALLBACKS_API_LEVEL); return true } catch { return false } }
  canReplyInput() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_REPLY_INPUT_API_LEVEL }
  edit(r: W.ProjectAssistantEditRequest,s: AbortSignal) {
    const settings=r.settings
    const modern=settings?.agent!==undefined||settings?.runtime_settings!==undefined||settings?.notify!==undefined||settings?.work_review!==undefined
    const team=settings?.manage_team!==undefined
    const replyInput=settings?.reply_input!==undefined||settings?.base?.reply_input!==undefined
    const minimum=replyInput?PROJECT_ASSISTANTS_REPLY_INPUT_API_LEVEL:
      settings?.agent==="antigravity"?PROJECT_ASSISTANTS_GEMINI_API_LEVEL:settings?.agent==="grok"?PROJECT_ASSISTANTS_GROK_API_LEVEL:
      settings?.roster!==undefined?PROJECT_ASSISTANTS_ROSTER_ACTIONS_API_LEVEL:settings?.fallback_steps!==undefined?PROJECT_ASSISTANTS_KEY_PROFILES_API_LEVEL:
      settings?.login_profile!==undefined||settings?.extensions!==undefined?PROJECT_ASSISTANTS_LOGIN_API_LEVEL:
      modern?PROJECT_ASSISTANTS_MEMORY_SETTINGS_API_LEVEL:team?PROJECT_ASSISTANTS_GROUPS_API_LEVEL:settings?.fallback_agents!==undefined?PROJECT_ASSISTANTS_FALLBACKS_API_LEVEL:PROJECT_ASSISTANTS_API_LEVEL
    return this.request<W.ProjectAssistantBotResponse>(endpoint(r.command.key,team?"/team-settings":""),s,r,team?"POST":"PATCH",true,minimum)
  }
  history(r: W.ProjectAssistantHistoryRequest,s: AbortSignal) { this.key(r.key); return this.request<W.ProjectAssistantHistoryResponse>(endpoint(r.key,"/messages")+query({machine_id:this.machineID,conversation_id:r.conversation_id,before_seq:r.before_seq,page_size:r.page_size}),s) }
  beginReadObservation(mode: BotReadMode, start: number, interactionID?: string) {
    const report = this.reportRead
    if (report && this.grant.accountKey !== "local") {
      return new BotReadObservation(mode,start,data => report({...data,machine:this.machineID}),interactionID)
    }
  }
  canFollowView(): boolean {
    return this.grant.accountKey !== "local" && (this.currentGrant()?.apiLevel ?? 0) >= PROJECT_ASSISTANTS_FOLLOW_API_LEVEL
  }
  async view(r: W.ProjectAssistantReadViewRequest,s: AbortSignal,observation?: BotReadObservation,follow=false) {
    this.key(r.key);readViewRequest(r)
    if(follow&&(!this.canFollowView()||r.mode!=="events"||!r.team_cards||!r.defer_trace_count))throw failure("pa_unsupported")
    const level=r.mode==="progress"?PROJECT_ASSISTANTS_PROGRESS_API_LEVEL:r.exchange_excerpts?PROJECT_ASSISTANTS_EXCHANGE_EXCERPTS_API_LEVEL:r.defer_trace_count?PROJECT_ASSISTANTS_DEFER_TRACE_COUNT_API_LEVEL:r.team_cards?PROJECT_ASSISTANTS_TEAM_CARDS_API_LEVEL:PROJECT_ASSISTANTS_VIEW_API_LEVEL
    const mode = this.grant.accountKey === "local" ? r.mode === "snapshot" ? "local-view" : "standard" : "cloud-view"
    const answer=await this.request<W.ProjectAssistantReadViewResponse>(endpoint(r.key,follow?"/view-follow":"/view")+query({
      machine_id:this.machineID,conversation_id:r.conversation_id,mode:r.mode,source_epoch:r.source_epoch,cursor:r.cursor,after_seq:r.after_seq,page_size:r.page_size,
      ...(r.team_cards?{team_cards:"true"}:{}),...(r.defer_trace_count?{defer_trace_count:"true"}:{}),...(r.exchange_excerpts?{exchange_excerpts:"true"}:{})
    }),s,undefined,"GET",true,follow?PROJECT_ASSISTANTS_FOLLOW_API_LEVEL:level,mode,observation)
    this.check(s,false,false,PROJECT_ASSISTANTS_VIEW_API_LEVEL,mode)
    if(!answer?.head)throw failure("pa_invalid")
    // The path owns Bot identity. Chat independently checks the captured Project scope.
    readView(answer,r,{key:r.key,project:answer.head.project,conversation_id:r.conversation_id})
    const source=answer.source
    answer.source={...source,writable:source.writable&&this.currentGrant()?.writable===true}
    this.rememberSource(answer.source)
    return answer
  }
  send(r: W.ProjectAssistantSendRequest,s: AbortSignal) {
    const minimum=r.handoff?PROJECT_ASSISTANTS_HANDOFF_API_LEVEL:r.upload_ids?.length?PROJECT_ASSISTANTS_INPUTS_API_LEVEL:r.images?.length?(this.grant.accountKey==="local"?PROJECT_ASSISTANTS_PICTURES_API_LEVEL:PROJECT_ASSISTANTS_CLOUD_PICTURES_API_LEVEL):PROJECT_ASSISTANTS_API_LEVEL
    const plain=typeof r.text==="string"&&!!r.text.trim()&&!r.call_started&&!r.handoff&&!r.images?.length&&!r.upload_ids?.length
    return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/messages"),s,r,"POST",true,minimum,plain ? "plain-send" : "standard")
  }
  canInputs() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_INPUTS_API_LEVEL }
  upload(r:W.ProjectAssistantUploadRequest,s:AbortSignal) { return this.request<W.ProjectAssistantUploadResponse>(endpoint(r.command.key,"/upload"),s,r,"POST",true,PROJECT_ASSISTANTS_INPUTS_API_LEVEL) }
  input(r:W.ProjectAssistantInputRequest,s:AbortSignal) { this.key(r.key);const {key,...fields}=r;return this.request<W.ProjectAssistantInputResponse>(endpoint(key,"/input")+query({machine_id:key.machine_id,...fields}),s,undefined,"GET",true,PROJECT_ASSISTANTS_INPUTS_API_LEVEL) }
  get intentAccount() { return this.grant.accountKey }
  canRenameArtifact() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_RENAME_API_LEVEL && this.currentGrant()?.writable===true }
  renameArtifact(r:W.ProjectAssistantRenameArtifactRequest,s:AbortSignal) { return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/artifacts/"+encodeURIComponent(r.artifact_id)+"/rename"),s,r,"POST",true,PROJECT_ASSISTANTS_RENAME_API_LEVEL) }
  canLibraryUsage() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL }
  canLibraryPrune() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL && this.currentGrant()?.writable===true }
  libraryUsage(key:W.ProjectAssistantBotKey,s:AbortSignal) { this.key(key);return this.request<W.ProjectAssistantLibraryUsage>(endpoint(key,"/library/usage")+query({machine_id:key.machine_id}),s,undefined,"GET",true,PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL) }
  pruneLibrary(r:W.ProjectAssistantLibraryPruneRequest,s:AbortSignal) { return this.request<W.ProjectAssistantLibraryPruneResult>(endpoint(r.command.key,"/library/prune"),s,r,"POST",true,PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL) }
  canOutputs() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_OUTPUTS_API_LEVEL }
  output(r:W.ProjectAssistantOutputRequest,s:AbortSignal):Promise<W.ProjectAssistantOutputResponse> {
    this.key(r.key)
    const {key,...fields}=r
    return this.request<W.ProjectAssistantOutputResponse>(endpoint(key,"/output")+query({machine_id:key.machine_id,...fields}),s,undefined,"GET",true,PROJECT_ASSISTANTS_OUTPUTS_API_LEVEL)
  }
  pictures() { return (this.grant.apiLevel ?? 0) >= (this.grant.accountKey==="local"?PROJECT_ASSISTANTS_PICTURES_API_LEVEL:PROJECT_ASSISTANTS_CLOUD_PICTURES_API_LEVEL) }
  attachmentURL(key: W.ProjectAssistantBotKey, id: string) { return this.grant.accountKey==="local" && this.pictures() && key.machine_id === this.machineID ? endpoint(key,`/attachments/${encodeURIComponent(id)}`)+query({machine_id:this.machineID}) : null }
  private async localAttachment(path:string,id:string,s:AbortSignal,minimum:number):Promise<Blob> {
    try { this.check(s,false,true,minimum) } catch (error) { throw notSent(error) }
    let response:Response
    try { response=await this.transport(path,{method:"GET",signal:s,cache:"no-store"}) }
    catch (error) { if (sourceFailure(error)) throw error; throw new AssistantTransportFailure("pa_offline",error) }
    this.recheck(s,false,true,minimum,response)
    const type=(response.headers.get("Content-Type")??"").split(";")[0].trim().toLowerCase()
    if(!response.ok||!type.startsWith("image/")){
      let answer:unknown
      try{answer=await response.json()}catch{answer=undefined}
      if(sourceFailure(answer))throw answer
      throw new AssistantTransportFailure(response.status===501?"pa_unsupported":"pa_offline",answer)
    }
    if(!["image/png","image/jpeg","image/gif","image/webp"].includes(type))throw failure("pa_invalid")
    const bytes=new Uint8Array(await response.arrayBuffer())
    if(bytes.length<=0)throw failure("pa_invalid")
    const digest=Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256",bytes))).map(b=>b.toString(16).padStart(2,"0")).join("")
    this.check(s,false,false,minimum)
    if(digest!==id)throw failure("pa_invalid")
    return new Blob([bytes],{type})
  }
  async attachment(key: W.ProjectAssistantBotKey,id:string,s:AbortSignal):Promise<Blob> {
    this.key(key)
    if(!/^[0-9a-f]{64}$/.test(id))throw failure("pa_invalid")
    const minimum=this.grant.accountKey==="local"?PROJECT_ASSISTANTS_PICTURES_API_LEVEL:PROJECT_ASSISTANTS_CLOUD_PICTURES_API_LEVEL
    const path=endpoint(key,`/attachments/${id}`)+query({machine_id:this.machineID})
    // The local daemon answers with the picture's bytes; Cloud wraps them in a
    // JSON envelope. Both pass the same type, size and digest checks.
    if(this.grant.accountKey==="local")return this.localAttachment(path,id,s,minimum)
    const answer=await this.request<{contract_version:string;id:string;media_type:string;byte_count:number;data:string}>(path,s,undefined,"GET",true,minimum)
    if(answer.contract_version!=="project-assistants.v1"||answer.id!==id||!["image/png","image/jpeg","image/gif","image/webp"].includes(answer.media_type)||!Number.isSafeInteger(answer.byte_count)||answer.byte_count<=0)throw failure("pa_invalid")
    let bytes:Uint8Array
    try{bytes=base64Bytes(answer.data,"attachment")}catch{throw failure("pa_invalid")}
    if(bytes.length!==answer.byte_count)throw failure("pa_invalid")
    const digest=Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256",new Uint8Array(bytes)))).map(b=>b.toString(16).padStart(2,"0")).join("")
    this.check(s,false,false,minimum)
    if(digest!==id)throw failure("pa_invalid")
    return new Blob([new Uint8Array(bytes)],{type:answer.media_type})
  }
  stop(r: W.ProjectAssistantStopRequest,s: AbortSignal) { return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/stop"),s,r,"POST") }
  unqueue(r: W.ProjectAssistantStopRequest,s: AbortSignal) { return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/stop"),s,r,"POST",true,PROJECT_ASSISTANTS_UNQUEUE_API_LEVEL) }
  canUnqueue() { return (this.grant.apiLevel ?? 0) >= PROJECT_ASSISTANTS_UNQUEUE_API_LEVEL }
  canEditQueue() { return (this.grant.apiLevel ?? 0) >= PROJECT_ASSISTANTS_QUEUE_EDIT_API_LEVEL }
  editQueue(r: W.ProjectAssistantQueueEditRequest,s: AbortSignal) { return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/queue-edit"),s,r,"POST",true,PROJECT_ASSISTANTS_QUEUE_EDIT_API_LEVEL) }
  sendNow(r: W.ProjectAssistantSendNowRequest,s: AbortSignal) { return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/send-now"),s,r,"POST",true,PROJECT_ASSISTANTS_SEND_NOW_API_LEVEL) }
  rules(key: W.ProjectAssistantBotKey,s: AbortSignal) { return this.request<W.ProjectAssistantRulesResponse>(endpoint(key,"/rules")+query({machine_id:this.machineID}),s,undefined,"GET",true,PROJECT_ASSISTANTS_RULES_API_LEVEL) }
  removeRule(r: W.ProjectAssistantRuleRemoveRequest,s: AbortSignal) { return this.request<W.ProjectAssistantRulesResponse>(endpoint(r.command.key,"/rules/remove"),s,r,"POST",true,PROJECT_ASSISTANTS_RULES_API_LEVEL) }
  setHidden(r: W.ProjectAssistantVisibilityRequest,s: AbortSignal) { return this.request<W.ProjectAssistantBotResponse>(endpoint(r.command.key,"/visibility"),s,r,"POST",true,PROJECT_ASSISTANTS_MANAGE_API_LEVEL) }
  deleteBot(r: W.ProjectAssistantDeleteRequest,s: AbortSignal) { return this.request<W.ProjectAssistantRulesResponse>(endpoint(r.command.key,"/delete"),s,r,"POST",true,PROJECT_ASSISTANTS_MANAGE_API_LEVEL) }
  // Hide and delete are carried over Cloud too, so a phone can remove a Bot.
  canRosterActions() { return (this.grant.apiLevel ?? 0) >= PROJECT_ASSISTANTS_ROSTER_ACTIONS_API_LEVEL }
  canManage() { return (this.grant.apiLevel ?? 0) >= PROJECT_ASSISTANTS_MANAGE_API_LEVEL }
  canRules() { return (this.grant.apiLevel ?? 0) >= PROJECT_ASSISTANTS_RULES_API_LEVEL }
  canSourceRules() { try {this.check(this.lifetime.signal,false,true,PROJECT_ASSISTANTS_SOURCE_RULES_API_LEVEL);return true} catch {return false} }
  canCommands() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_COMMANDS_API_LEVEL }
  commands(key:W.ProjectAssistantBotKey,s:AbortSignal){this.key(key);return this.request<W.ProjectAssistantBackgroundCommandsResponse>(endpoint(key,"/commands")+query({machine_id:this.machineID}),s,undefined,"GET",true,PROJECT_ASSISTANTS_COMMANDS_API_LEVEL)}
  commandOutput(key:W.ProjectAssistantBotKey,id:string,bytes:number,s:AbortSignal){this.key(key);return this.request<W.ProjectAssistantBackgroundCommandsResponse>(endpoint(key,"/commands/"+encodeURIComponent(id))+query({machine_id:this.machineID,bytes:String(bytes)}),s,undefined,"GET",true,PROJECT_ASSISTANTS_COMMANDS_API_LEVEL)}
  canDevServers() { return this.canSourceRules() }
  devServers(key:W.ProjectAssistantBotKey,s:AbortSignal){this.key(key);return this.request<W.ProjectAssistantDevServersResponse>(endpoint(key,"/dev-servers")+query({machine_id:this.machineID}),s,undefined,"GET",true,PROJECT_ASSISTANTS_SOURCE_RULES_API_LEVEL)}
  devServerLogs(key:W.ProjectAssistantBotKey,id:string,s:AbortSignal){this.key(key);return this.request<W.ProjectAssistantDevServersResponse>(endpoint(key,"/dev-servers/"+encodeURIComponent(id)+"/logs")+query({machine_id:this.machineID}),s,undefined,"GET",true,PROJECT_ASSISTANTS_SOURCE_RULES_API_LEVEL)}
  controlDevServer(action:"start"|"restart"|"stop"|"remove",r:W.ProjectAssistantDevServerControlRequest,s:AbortSignal){this.key(r.key);if(!["start","restart","stop","remove"].includes(action))throw notSent(failure("pa_invalid"));return this.request<W.ProjectAssistantDevServersResponse>(endpoint(r.key,"/dev-servers/"+encodeURIComponent(r.id)+"/"+action),s,r,"POST",true,PROJECT_ASSISTANTS_SOURCE_RULES_API_LEVEL)}
  canHandoff() {
    try {
      this.check(new AbortController().signal,true,true,PROJECT_ASSISTANTS_HANDOFF_API_LEVEL)
      return true
    } catch { return false }
  }
  async handoff(key: W.ProjectAssistantBotKey, conversation: string, signal: AbortSignal) {
    this.key(key)
    this.check(signal,true,true,PROJECT_ASSISTANTS_HANDOFF_API_LEVEL)
    return this.request<W.ProjectAssistantHandoffResponse>(
      endpoint(key,"/handoff-card")+query({machine_id:this.machineID,conversation_id:conversation}),
      signal,undefined,"GET",true,PROJECT_ASSISTANTS_HANDOFF_API_LEVEL)
  }
  writeHandoff(r: W.ProjectAssistantHandoffRequest, signal: AbortSignal) {
    return this.request<W.ProjectAssistantHandoffResponse>(
      endpoint(r.command.key,"/handoff-card"),signal,r,"POST",true,PROJECT_ASSISTANTS_HANDOFF_API_LEVEL)
  }
  canSendNow() { return (this.grant.apiLevel ?? 0) >= PROJECT_ASSISTANTS_SEND_NOW_API_LEVEL }
  answer(r: W.ProjectAssistantPermissionAnswerRequest,s: AbortSignal) {
    // A machine whose answer route predates this console refuses the shape at
    // its door (mac_preflight); request() keeps that a typed pa_invalid.
    return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,`/permissions/${encodeURIComponent(r.offer_id)}/answer`),s,r,"POST")
  }
  markRead(r: W.ProjectAssistantReadRequest,s: AbortSignal) { const request: W.ProjectAssistantReadRequest = {...r,cursor:{...r.cursor,reader_id:this.grant.readerID}}; return this.request<W.ProjectAssistantReadResponse>(endpoint(r.command.key,"/read"),s,request,"POST",false) }
  observe(r: W.ProjectAssistantObserveRequest,s: AbortSignal) { return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/observed"),s,r,"POST",false) }
  events(r: W.ProjectAssistantEventsRequest,s: AbortSignal) { this.key(r.key); return this.request<W.ProjectAssistantEventsResponse>(endpoint(r.key,"/events")+query({machine_id:this.machineID,after_seq:r.after_seq,page_size:r.page_size}),s) }
  extensions(key:W.ProjectAssistantBotKey,conversation:string,signal:AbortSignal){this.key(key);return this.request<W.ProjectAssistantExtensionsResponse>(endpoint(key,"/extensions")+query({machine_id:this.machineID,conversation_id:conversation}),signal,undefined,"GET",true,PROJECT_ASSISTANTS_LOGIN_API_LEVEL)}
  canReactions(){try{this.check(new AbortController().signal,true,true,85);return true}catch{return false}}
  react(r:W.ProjectAssistantReactRequest,s:AbortSignal){return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/react"),s,r,"POST",true,85)}
  canTowerFloors(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_TOWER_FLOORS_API_LEVEL);return true}catch{return false}}
  canCharters(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_CHARTERS_API_LEVEL);return true}catch{return false}}
  /** One team charter route; the paths and bodies are shaped by charter-api.ts. */
  canRemoveCharter(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_CHARTER_REMOVE_API_LEVEL);return true}catch{return false}}
  canCharterConflicts(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_CHARTER_CONFLICTS_API_LEVEL);return true}catch{return false}}
  canCharterPlaybooks(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_CHARTER_PLAYBOOKS_API_LEVEL);return true}catch{return false}}
  canCharterWorkflow(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_CHARTER_WORKFLOW_API_LEVEL);return true}catch{return false}}
  charterRequest<T>(path:string,method:"GET"|"PUT"|"POST",body:CharterRequestBody|undefined,s:AbortSignal){
    if(!path.startsWith(chartersPath))throw failure("pa_invalid")
    const route=new URL(path,"http://source.invalid").pathname
    const level=route===chartersPath+"/proposal-apply"&&body!==undefined&&"playbook_id" in body?PROJECT_ASSISTANTS_CHARTER_PLAYBOOK_PROPOSALS_API_LEVEL:
      route===chartersPath+"/remove"?PROJECT_ASSISTANTS_CHARTER_REMOVE_API_LEVEL:route===chartersPath+"/conflicts"||route===chartersPath+"/conflict-resolve"?PROJECT_ASSISTANTS_CHARTER_CONFLICTS_API_LEVEL
      :route===chartersPath+"/playbook"||route===chartersPath+"/playbook-remove"?PROJECT_ASSISTANTS_CHARTER_PLAYBOOKS_API_LEVEL
      :route===chartersPath+"/workflow"||route===chartersPath+"/change-request"&&body!==undefined&&"target" in body?PROJECT_ASSISTANTS_CHARTER_WORKFLOW_API_LEVEL:PROJECT_ASSISTANTS_CHARTERS_API_LEVEL
    return this.request<T>(path,s,body,method,true,level)
  }
  canBotRequests(){try{this.check(new AbortController().signal,false,true,BOT_REQUESTS_API_LEVEL);return true}catch{return false}}
  canWriteBotRequests(){try{this.check(new AbortController().signal,true,true,BOT_REQUESTS_API_LEVEL);return true}catch{return false}}
  /** The card routes answer their own JSON and typed refusals; bot-request.ts reads them alike locally and over Cloud. */
  botRequestFetch(){
    return async (input:string,init:RequestInit={}) => {
      const write=(init.method??"GET")!=="GET", signal=init.signal??new AbortController().signal
      if(!input.startsWith(botRequestPath+"/"))throw notSent(failure("pa_invalid"))
      // Off the Bots window (the Board) the machine's status may not have been read yet; a write needs it.
      if(write&&!this.lastStatus)await this.status(signal).catch(()=>undefined)
      try{this.check(signal,write,true,BOT_REQUESTS_API_LEVEL)}catch(error){
        // A device that may only read is told so in the card's own words; nothing was sent.
        if(write&&errorCode(error)==="pa_read_only")return Response.json({error:"bot_request_forbidden",detail:"device"},{status:403})
        throw notSent(error)
      }
      return this.transport(input,{...init,cache:"no-store"})
    }
  }
  towerFloors(s:AbortSignal){return this.request<W.ProjectAssistantTowerFloorsResponse>("/v1/project-assistant-floors"+query({machine_id:this.machineID}),s,undefined,"GET",true,PROJECT_ASSISTANTS_TOWER_FLOORS_API_LEVEL)}
  saveTowerFloor(r:W.ProjectAssistantTowerFloorRequest,s:AbortSignal){return this.request<W.ProjectAssistantTowerFloorsResponse>("/v1/project-assistant-floors",s,r,"POST",true,PROJECT_ASSISTANTS_TOWER_FLOORS_API_LEVEL)}
  canModelCatalog(){return (this.grant.apiLevel??0)>=MODEL_CATALOG_API_LEVEL}
  modelCatalog(agent:string|undefined,s:AbortSignal){return this.request<W.ModelCatalogAnswer>("/v1/model-catalog"+(agent?query({agent}):""),s,undefined,"GET",true,MODEL_CATALOG_API_LEVEL)}
  sharedSettings(s:AbortSignal){return this.request<SharedSettingsAnswer>("/v1/project-assistant-shared-settings"+query({machine_id:this.machineID}),s,undefined,"GET",true,PROJECT_ASSISTANTS_SHARED_SETTINGS_API_LEVEL)}
  saveSharedSettings(r:SharedSettingsWrite,s:AbortSignal){return this.request<SharedSettingsAnswer>("/v1/project-assistant-shared-settings",s,r,"PUT",true,PROJECT_ASSISTANTS_SHARED_SETTINGS_API_LEVEL)}
  canNetworkSettings(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_NETWORK_API_LEVEL);return true}catch{return false}}
  networkSettings(key:W.ProjectAssistantBotKey,conversation:string,signal:AbortSignal){this.key(key);return this.request<W.ProjectAssistantNetworkSettingsResponse>(endpoint(key,"/network-settings")+query({machine_id:this.machineID,conversation_id:conversation}),signal,undefined,"GET",true,PROJECT_ASSISTANTS_NETWORK_API_LEVEL)}
  saveNetworkSettings(r:W.ProjectAssistantNetworkSettingsRequest,signal:AbortSignal){return this.request<W.ProjectAssistantNetworkSettingsResponse>(endpoint(r.command.key,"/network-settings"),signal,r,"POST",true,PROJECT_ASSISTANTS_NETWORK_API_LEVEL)}
  canConnectorCredentials(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_CONNECTOR_CREDENTIALS_API_LEVEL);return true}catch{return false}}
  connectorCredential(r:W.ProjectAssistantConnectorCredentialAction,signal:AbortSignal){return this.request<W.ProjectAssistantConnectorCredentialResponse>(endpoint(r.command.key,"/connector-credential"),signal,r,"POST",true,PROJECT_ASSISTANTS_CONNECTOR_CREDENTIALS_API_LEVEL)}
  connectorSecret(r:W.ProjectAssistantConnectorCredentialAction,value:string,signal:AbortSignal){const submission:W.ProjectAssistantConnectorSecretSubmission={...r,value};return this.request<W.ProjectAssistantConnectorCredentialResponse>(endpoint(r.command.key,"/connector-secret"),signal,submission,"POST",true,PROJECT_ASSISTANTS_CONNECTOR_CREDENTIALS_API_LEVEL)}
  canKeyProfiles(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_KEY_PROFILES_API_LEVEL);return true}catch{return false}}
  canFallbackProfiles(){return this.canKeyProfiles()}
  loginSecret(r:W.ProjectAssistantLoginProfileAction,value:string,signal:AbortSignal){const submission:W.ProjectAssistantLoginSecretSubmission={...r,target:r.target??"",value};return this.request<W.ProjectAssistantLoginProfileResponse>(endpoint(r.command.key,"/login-secret"),signal,submission,"POST",true,PROJECT_ASSISTANTS_KEY_PROFILES_API_LEVEL)}
  canLoginProfiles(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_LOGIN_API_LEVEL);return true}catch{return false}}
  loginProfiles(key:W.ProjectAssistantBotKey,conversation:string,agent:W.ProjectAssistantAgent,signal:AbortSignal){this.key(key);return this.request<W.ProjectAssistantLoginProfilesResponse>(endpoint(key,"/login-profiles")+query({machine_id:this.machineID,conversation_id:conversation,agent}),signal,undefined,"GET",true,PROJECT_ASSISTANTS_LOGIN_API_LEVEL)}
  loginProfileAction(r:W.ProjectAssistantLoginProfileAction,signal:AbortSignal){return this.request<W.ProjectAssistantLoginProfileResponse>(endpoint(r.command.key,"/login-profile"),signal,r,"POST",true,r.kind==="api_key"||r.action==="prepare-key"?PROJECT_ASSISTANTS_KEY_PROFILES_API_LEVEL:PROJECT_ASSISTANTS_LOGIN_API_LEVEL)}
  canTopicMemory(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_TOPIC_MEMORY_API_LEVEL);return true}catch{return false}}
  canMemorySettings(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_MEMORY_SETTINGS_API_LEVEL);return true}catch{return false}}
  canProjectMemoryPages(){return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_MEMORY_PAGES_API_LEVEL}
  async memoryView(key:W.ProjectAssistantBotKey,conversation:string,signal:AbortSignal,detail?:MemoryReadDetail,page?:ProjectMemoryPage){
    const mode = this.grant.accountKey === "local" ? "local-view" : "standard"
    this.key(key);const answer=await this.request<W.ProjectAssistantMemoryViewResponse>(endpoint(key,"/memory-view")+query({machine_id:this.machineID,conversation_id:conversation,source_epoch:"",layer:"",entry_id:"",revision:"",...detail,...page}),signal,undefined,"GET",true,page?PROJECT_ASSISTANTS_MEMORY_PAGES_API_LEVEL:PROJECT_ASSISTANTS_MEMORY_SETTINGS_API_LEVEL,mode)
    const v=answer.view;if(v.bot.key.machine_id!==key.machine_id||v.bot.key.bot_id!==key.bot_id||v.bot.conversation_id!==conversation||v.conversation_id!==conversation||!answer.source_epoch||detail&&(answer.source_epoch!==detail.source_epoch||detail.entry_id&&(answer.detail?.id!==detail.entry_id||answer.detail?.layer!==detail.layer||answer.detail?.revision!==detail.revision)))throw failure("pa_scope_denied")
    if(page&&page.page>0&&!detail?.entry_id){
      const layer=v.layers?.[0]
      if(v.layers?.length!==1||layer?.layer!=="project"||!Array.isArray(layer.entries)||layer.entries.length>page.page_size||
        !Number.isSafeInteger(layer.used)||layer.used<layer.entries.length||layer.available&&!layer.revision)throw failure("pa_invalid")
    }
    return answer
  }
  configuration(key:W.ProjectAssistantBotKey,conversation:string,agent:W.ProjectAssistantAgent,model:string,signal:AbortSignal,loginProfile?:string){this.key(key);return this.request<W.ProjectAssistantConfigurationResponse>(endpoint(key,"/configuration")+query({machine_id:this.machineID,conversation_id:conversation,agent,model,...(loginProfile!==undefined?{login_profile:loginProfile}:{})}),signal,undefined,"GET",true,agent==="antigravity"?PROJECT_ASSISTANTS_GEMINI_API_LEVEL:agent==="grok"?PROJECT_ASSISTANTS_GROK_API_LEVEL:loginProfile!==undefined?PROJECT_ASSISTANTS_LOGIN_API_LEVEL:PROJECT_ASSISTANTS_MEMORY_SETTINGS_API_LEVEL)}
  forget(r: W.ProjectAssistantForgetRequest,s: AbortSignal) { return this.request<W.ProjectAssistantMemoryResponse>(endpoint(r.command.key,"/memory/forget"),s,r,"POST") }
  undoDream(r: W.ProjectAssistantDreamUndoRequest,s: AbortSignal) { return this.request<W.ProjectAssistantMemoryResponse>(endpoint(r.command.key,"/memory/dream-undo"),s,r,"POST") }
  saveMemory(r: W.ProjectAssistantMemoryWriteRequest,s: AbortSignal) { return this.request<W.ProjectAssistantMemoryResponse>(endpoint(r.command.key,"/memory"),s,r,"POST",true,r.entry?.kind!==undefined||r.entry?.title!==undefined||r.entry?.summary!==undefined?PROJECT_ASSISTANTS_TOPIC_MEMORY_API_LEVEL:PROJECT_ASSISTANTS_API_LEVEL) }
  canRecoverSend(){ return (this.grant.apiLevel??0)>=112 }
  sendReceipt(r: W.ProjectAssistantSendRequest,s: AbortSignal) {
    this.key(r.command.key)
    return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/send-receipt")+query({
      machine_id:this.machineID,conversation_id:r.fence.conversation_id,idempotency_key:r.command.idempotency_key,
    }),s,undefined,"GET",true,112)
  }
  export(r: W.ProjectAssistantBotKey,s: AbortSignal) { this.key(r); return this.request<W.ProjectAssistantExport>(endpoint(r,"/export")+query({machine_id:this.machineID}),s) }
  /** Board remains its existing owner; this only reads its full item on the captured source. */
  async workItem(work: W.ProjectAssistantWorkLink,s: AbortSignal): Promise<WorkV2Item> {
    this.key(work.fence.key)
    if (!work.board_item_id || work.fence.project.machine_id !== this.machineID) throw failure("pa_scope_denied")
    const answer = await this.request<{item:WorkV2Item}>("/v1/work/v2/items/"+encodeURIComponent(work.board_item_id),s)
    if (answer.item.id !== work.board_item_id || answer.item.project.id !== (work.target_project_id || work.fence.project.project_id)) throw failure("pa_scope_denied")
    return answer.item
  }
}

const chartersPath = "/v1/project-assistant-charters"
const botRequestPath = "/v1/bot-request"
const BOT_REQUEST_ACTIONS = new Set(["handoff","check","complete","cancel","reopen"])
/**
 * The three Bot request card words: the list (bot, state and cursor, each
 * only when set), one card, and the person's action on a card, whose body
 * repeats its Idempotency-Key.
 */
export function botRequestRelayRequest(url: URL, method: string, init?: RequestInit) {
  const parts = url.pathname.slice(botRequestPath.length+1).split("/")
  if (parts[0] !== "cards") throw failure("pa_invalid")
  if (method === "GET") {
    if (init?.body != null) throw failure("pa_invalid")
    if (parts.length === 1) {
      const q = Object.fromEntries(url.searchParams)
      if ([...url.searchParams.keys()].some(key => !["bot","state","cursor"].includes(key)) || Object.keys(q).length !== url.searchParams.size ||
        Object.values(q).some(value => !value) || q.state !== undefined && !["open","done","cancelled","merged"].includes(q.state)) throw failure("pa_invalid")
      return {word:"bot-request.cards",kind:"read" as const,fields:q as Record<string,unknown>,id:""}
    }
    if (parts.length === 2 && parts[1] && !url.search) return {word:"bot-request.card",kind:"read" as const,fields:{id:decodeURIComponent(parts[1])},id:""}
    throw failure("pa_invalid")
  }
  if (method !== "POST" || parts.length !== 3 || !parts[1] || !BOT_REQUEST_ACTIONS.has(parts[2]) || url.search || typeof init?.body !== "string") throw failure("pa_invalid")
  let body
  try { body = JSON.parse(init.body) } catch { throw failure("pa_invalid") }
  const id = decodeURIComponent(parts[1]), action = parts[2]
  if (!body || typeof body !== "object" || Array.isArray(body) || "id" in body && body.id !== id || "action" in body && body.action !== action ||
    typeof body.idempotency_key !== "string" || !body.idempotency_key || new Headers(init.headers).get("Idempotency-Key") !== body.idempotency_key ||
    !Number.isSafeInteger(body.expected_version) || body.expected_version < 1) throw failure("pa_invalid")
  return {word:"bot-request.write",kind:"action" as const,fields:{...body,id,action} as Record<string,unknown>,id:body.idempotency_key as string}
}
// The team charter's fifteen Cloud words (docs/project-assistants-cloud-wire.md), each
// with its exact local query or body. Over Cloud a save always names its reason;
// optional body fields ride a second shape of the same word.
const charterRoutes: Record<string,{method:string;word:string;query?:string[];body?:string[];optional?:string[]}> = {
  "":{method:"GET",word:"project-assistants.charters",query:["machine_id"]},
  "/charter GET":{method:"GET",word:"project-assistants.charter",query:["machine_id","project_id","version"]},
  "/charter PUT":{method:"PUT",word:"project-assistants.charter-save",body:["expected_version","idempotency_key","machine_id","project_id","reason","text"]},
  "/readers":{method:"GET",word:"project-assistants.charter-readers",query:["machine_id","project_id"]},
  "/proposals":{method:"GET",word:"project-assistants.charter-proposals",query:["machine_id","project_id"]},
  "/restore":{method:"POST",word:"project-assistants.charter-restore",body:["expected_version","idempotency_key","machine_id","project_id","version"]},
  "/remove":{method:"POST",word:"project-assistants.charter-remove",body:["expected_version","idempotency_key","machine_id","project_id"]},
  "/proposal-apply":{method:"POST",word:"project-assistants.charter-proposal-apply",body:["expected_version","idempotency_key","machine_id","project_id","proposal_id"],optional:["playbook_id"]},
  "/proposal-dismiss":{method:"POST",word:"project-assistants.charter-proposal-dismiss",body:["idempotency_key","machine_id","project_id","proposal_id"]},
  "/change-request":{method:"POST",word:"project-assistants.charter-change-request",body:["idempotency_key","machine_id","project_id","text"],optional:["target"]},
  "/conflicts":{method:"GET",word:"project-assistants.charter-conflicts",query:["machine_id","project_id"]},
  "/conflict-resolve":{method:"POST",word:"project-assistants.charter-conflict-resolve",body:["action","conflict_id","idempotency_key","machine_id","project_id"]},
  "/playbook":{method:"PUT",word:"project-assistants.charter-playbook-save",body:["expected_version","idempotency_key","machine_id","playbook","project_id","reason"]},
  "/playbook-remove":{method:"POST",word:"project-assistants.charter-playbook-remove",body:["expected_version","id","idempotency_key","machine_id","project_id"]},
  "/workflow":{method:"PUT",word:"project-assistants.charter-workflow-save",body:["expected_version","idempotency_key","machine_id","project_id","reason","workflow"]},
}
export function charterRelayRequest(url: URL, method: string, init?: RequestInit) {
  const rest = url.pathname.slice(chartersPath.length)
  const route = charterRoutes[rest === "/charter" ? `${rest} ${method}` : rest]
  if (!route || route.method !== method) throw failure("pa_invalid")
  const whole = (value: unknown, min: number) => Number.isSafeInteger(value) && (value as number) >= min
  if (route.query) {
    const q = Object.fromEntries(url.searchParams)
    if (init?.body != null || url.searchParams.size !== route.query.length || route.query.some(name => !q[name])) throw failure("pa_invalid")
    const fields: Record<string, unknown> = { ...q }
    if ("version" in fields) {
      if (!/^(0|[1-9][0-9]*)$/.test(q.version)) throw failure("pa_invalid")
      fields.version = Number(q.version)
      if (!whole(fields.version, 0)) throw failure("pa_invalid")
    }
    return { word: route.word, kind: "read" as const, fields, id: "" }
  }
  if (url.search || typeof init?.body !== "string") throw failure("pa_invalid")
  let fields
  try { fields = JSON.parse(init.body) } catch { throw failure("pa_invalid") }
  const names = route.body!, optional = (route.optional ?? []).filter(name => fields && typeof fields === "object" && Object.hasOwn(fields, name))
  if (!fields || typeof fields !== "object" || Array.isArray(fields) || Object.keys(fields).length !== names.length + optional.length || names.some(name => !Object.hasOwn(fields, name)) ||
    "playbook_id" in fields && (typeof fields.playbook_id !== "string" || !fields.playbook_id) ||
    "target" in fields && fields.target !== "text" && fields.target !== "workflow" ||
    "workflow" in fields && (!fields.workflow || typeof fields.workflow !== "object" || Array.isArray(fields.workflow) || !Array.isArray(fields.workflow.states) || !Array.isArray(fields.workflow.transitions)) ||
    typeof fields.machine_id !== "string" || !fields.machine_id || typeof fields.project_id !== "string" || !fields.project_id ||
    typeof fields.idempotency_key !== "string" || !fields.idempotency_key || new Headers(init.headers).get("Idempotency-Key") !== fields.idempotency_key ||
    "expected_version" in fields && !whole(fields.expected_version, 0) || "version" in fields && !whole(fields.version, 1) ||
    "proposal_id" in fields && (typeof fields.proposal_id !== "string" || !fields.proposal_id) ||
    "text" in fields && typeof fields.text !== "string" || "reason" in fields && typeof fields.reason !== "string" ||
    "id" in fields && (typeof fields.id !== "string" || !fields.id) || "playbook" in fields && (!fields.playbook || typeof fields.playbook !== "object" || Array.isArray(fields.playbook))) throw failure("pa_invalid")
  return { word: route.word, kind: "action" as const, fields: fields as Record<string, unknown>, id: fields.idempotency_key as string }
}

// The two route families with their own vocabulary tables: browser tabs and team charters.
function prefixedRelayRequest(url: URL, method: string, init?: RequestInit) {
  if (commandRoute.test(url.pathname)) return commandRelayRequest(url, method, init)
  if (url.pathname.startsWith(botRequestPath+"/")) return botRequestRelayRequest(url, method, init)
  if (!url.pathname.startsWith("/v1/browser/")) return charterRelayRequest(url, method, init)
  return browserRelayRequest(url,method,init?.body?JSON.parse(String(init.body)):undefined,new Headers(init?.headers).get("Idempotency-Key")??"")
}

/** Exact browser vocabulary; neither client authority nor an owner crosses this boundary. */
function browserRelayRequest(url: URL, method: string, body?: Record<string,unknown>, id = "") {
  const routes: Record<string,{method:string;word:string;fields:string[];required:string[]}> = {
    status:{method:"GET",word:"chrome-tab-status",fields:[],required:[]},
    activity:{method:"GET",word:"chrome-tab-activity",fields:[],required:[]},
    audit:{method:"GET",word:"chrome-audit",fields:["limit","site","since"],required:["limit"]},
    screenshot:{method:"GET",word:"chrome-tab-screenshot",fields:["tab","browser_mode","quality"],required:["tab"]},
    control:{method:"POST",word:"chrome-tab-control",fields:["tab","browser_mode","person"],required:["tab","person"]},
    person:{method:"POST",word:"chrome-tab-input",fields:["op","tab","browser_mode","args"],required:["op","tab","args"]},
    open:{method:"POST",word:"chrome-tab-open",fields:["url","layout"],required:["url"]},
    mute:{method:"POST",word:"chrome-tab-mute",fields:["muted"],required:["muted"]},
  }
  const route=routes[url.pathname.replace(/^\/v1\/browser\//,"")]
  const fields:Record<string,unknown>=body?{...body}:Object.fromEntries(url.searchParams)
  if(!route||route.method!==method||!fields.bot_id||typeof fields.bot_id!=="string"||!fields.conversation||typeof fields.conversation!=="string"||
    route.required.some(k=>!(k in fields))||Object.keys(fields).some(k=>!["bot_id","conversation",...route.fields].includes(k))||(!body&&url.searchParams.size!==Object.keys(fields).length)||
    (method==="POST"&&(!body||!id||url.search))||(method==="GET"&&body))throw failure("pa_invalid")
  // Screenshot query fields stay strings in Cloud's existing vocabulary.
  for(const key of (route.word==="chrome-tab-screenshot"?[]:["tab","limit","since"]))if(key in fields) {
    const value=Number(fields[key]);if(!Number.isSafeInteger(value)||value<0)throw failure("pa_invalid");fields[key]=value
  }
  return {word:route.word,kind:method==="GET"?"read" as const:"action" as const,fields,id:method==="GET"?"":id}
}

/** Route metadata used by the captured encrypted transport; never a second UI model. */
/** GET /v1/model-catalog[?agent=] is the Cloud word model-catalog; any other path is null. */
export function modelCatalogRelayRequest(input: string, init?: RequestInit) {
  const url = new URL(input,"http://source.invalid"), method = init?.method ?? "GET"
  if (url.pathname !== "/v1/model-catalog") return null
  const agent=url.searchParams.get("agent")
  if (method !== "GET" || init?.body != null || [...url.searchParams.keys()].some(key=>key!=="agent") || url.searchParams.getAll("agent").length>1 || agent==="") throw failure("pa_invalid")
  return {word:"model-catalog",kind:"read" as const,fields:agent?{agent}:{},id:""}
}

// A picture-only room line has a text-less shape; the relay cannot carry an empty text.
function groupRelayFields(action: string, fields: Record<string, unknown>) {
  if (action === "send" && fields.text === "" && Array.isArray(fields.images) && fields.images.length) delete fields.text
  return fields
}

function assistantViewRelayRequest(key:W.ProjectAssistantBotKey, url:URL, q:Record<string,string>, init:RequestInit|undefined, tail:string) {
  const fields=["machine_id","conversation_id","mode","source_epoch","cursor","after_seq","page_size"]
  for(const flag of ["team_cards","defer_trace_count","exchange_excerpts"]){
    if(!url.searchParams.has(flag))continue
    if(q[flag]!=="true")throw failure("pa_invalid")
    fields.push(flag)
  }
  if(init?.body!=null||url.searchParams.size!==fields.length||fields.some(field=>!url.searchParams.has(field))||Object.keys(q).some(field=>!fields.includes(field))||! /^(0|[1-9][0-9]*)$/.test(q.after_seq)||! /^[1-9][0-9]*$/.test(q.page_size))throw failure("pa_invalid")
  const request:W.ProjectAssistantReadViewRequest={key,conversation_id:q.conversation_id,mode:q.mode as W.ProjectAssistantReadViewMode,source_epoch:q.source_epoch,cursor:q.cursor,after_seq:Number(q.after_seq),page_size:Number(q.page_size),...Object.fromEntries(fields.slice(7).map(flag=>[flag,true]))}
  readViewRequest(request)
  if(tail==="/view-follow"){
    if(request.mode!=="events"||!request.team_cards||!request.defer_trace_count)throw failure("pa_invalid")
    return {word:"project-assistants.view-follow",kind:"read" as const,
      fields:{key,conversation_id:request.conversation_id,source_epoch:request.source_epoch,after_seq:request.after_seq,page_size:request.page_size},id:""}
  }
  return {word:"project-assistants.view",kind:"read" as const,fields:{...request},id:""}
}

// Memory writes a Bot source carries, by the path after the Bot.
const memoryActions: Record<string, string> = { "/memory/forget": "forget", "/memory/dream-undo": "dream-undo", "/memory": "memory" }

export function assistantRelayRequest(input: string, init?: RequestInit) {
  const url = new URL(input,"http://source.invalid"), method = init?.method ?? "GET"
  if(commandRoute.test(url.pathname)||url.pathname.startsWith("/v1/browser/")||url.pathname===chartersPath||url.pathname.startsWith(chartersPath+"/")||url.pathname.startsWith(botRequestPath+"/"))return prefixedRelayRequest(url,method,init)
  if (url.pathname === base+"/roster-events") throw failure("pa_unsupported")
  if (url.pathname === "/v1/projects" && method === "GET") return {word:"projects",kind:"read" as const,fields:{},id:""}
  if (url.pathname === "/v1/project-assistant-targets" && method === "GET") {
    const q=Object.fromEntries(url.searchParams)
    const includeGemini=q.include_gemini==="true"
    if (url.searchParams.size !== (includeGemini?4:3) || Object.keys(q).some(key=>!["machine_id","cursor","page_size","include_gemini"].includes(key)) ||
      (q.include_gemini!==undefined&&!includeGemini) || typeof q.machine_id !== "string" || !q.machine_id ||
      typeof q.cursor !== "string" || !/^[1-9][0-9]*$/.test(q.page_size) || Number(q.page_size)>100) throw failure("pa_invalid")
    return {word:"project-assistants.projects",kind:"read" as const,fields:{machine_id:q.machine_id,cursor:q.cursor,page_size:Number(q.page_size),...(includeGemini?{include_gemini:true}:{})},id:""}
  }
  if (url.pathname === "/v1/project-assistant-floors") {
    if (method === "GET") {
      if (init?.body != null || url.searchParams.size !== 1 || !url.searchParams.get("machine_id")) throw failure("pa_invalid")
      return {word:"project-assistants.tower-floors",kind:"read" as const,fields:{machine_id:url.searchParams.get("machine_id")},id:""}
    }
    if (method !== "POST" || url.search || typeof init?.body !== "string") throw failure("pa_invalid")
    let fields
    try { fields = JSON.parse(init.body) } catch { throw failure("pa_invalid") }
    const names = ["machine_id","idempotency_key","expected_version","project_id","floor"]
    if (!fields || typeof fields !== "object" || Array.isArray(fields) || Object.keys(fields).length !== names.length || names.some(name=>!Object.hasOwn(fields,name)) ||
      typeof fields.machine_id !== "string" || !fields.machine_id || typeof fields.project_id !== "string" || !fields.project_id ||
      !Number.isSafeInteger(fields.expected_version) || fields.expected_version < 0 || !Number.isInteger(fields.floor) || fields.floor < 0 || fields.floor > 3 ||
      typeof fields.idempotency_key !== "string" || !fields.idempotency_key || new Headers(init.headers).get("Idempotency-Key") !== fields.idempotency_key) throw failure("pa_invalid")
    return {word:"project-assistants.tower-floor-save",kind:"action" as const,fields:fields as Record<string,unknown>,id:fields.idempotency_key as string}
  }
  if (url.pathname === "/v1/project-assistant-shared-settings") {
    if (method === "GET") {
      if (init?.body != null || url.searchParams.size !== 1 || !url.searchParams.get("machine_id")) throw failure("pa_invalid")
      return {word:"project-assistants.shared-settings",kind:"read" as const,fields:{machine_id:url.searchParams.get("machine_id")},id:""}
    }
    if (method !== "PUT" || url.search || typeof init?.body !== "string") throw failure("pa_invalid")
    let fields
    try { fields = JSON.parse(init.body) } catch { throw failure("pa_invalid") }
    const names = ["machine_id","idempotency_key","expected_version","settings"]
    if (!fields || typeof fields !== "object" || Array.isArray(fields) || Object.keys(fields).length !== names.length || names.some(name=>!Object.hasOwn(fields,name)) ||
      typeof fields.machine_id !== "string" || !fields.machine_id || !Number.isSafeInteger(fields.expected_version) || fields.expected_version < 0 ||
      !fields.settings || typeof fields.settings !== "object" || Array.isArray(fields.settings) ||
      typeof fields.idempotency_key !== "string" || !fields.idempotency_key || new Headers(init.headers).get("Idempotency-Key") !== fields.idempotency_key) throw failure("pa_invalid")
    return {word:"project-assistants.shared-settings-save",kind:"action" as const,fields:fields as Record<string,unknown>,id:fields.idempotency_key as string}
  }
  const work = /^\/v1\/work\/v2\/items\/([^/]+)$/.exec(url.pathname)
  if (work && method === "GET") return {word:"work.v2.item",kind:"read" as const,fields:{id:decodeURIComponent(work[1])},id:""}
  const group=/^\/v1\/project-assistants\/rooms\/groups(?:\/([^/]+)(?:\/(messages|stop|reactions))?)?$/.exec(url.pathname)
  if(group) {
    const id=group[1]?decodeURIComponent(group[1]):"",q=Object.fromEntries(url.searchParams)
    if(method==="GET") {
      const names=id?["machine_id","before_seq","page_size"]:["machine_id"]
      if(init?.body!=null||group[2]||url.searchParams.size!==names.length||names.some(n=>!url.searchParams.has(n))||!q.machine_id)throw failure("pa_invalid")
      if(!id)return {word:"project-assistants.groups",kind:"read" as const,fields:{machine_id:q.machine_id},id:""}
      if(!/^(0|[1-9][0-9]*)$/.test(q.before_seq)||! /^[1-9][0-9]*$/.test(q.page_size)||!Number.isSafeInteger(Number(q.before_seq))||Number(q.page_size)>100)throw failure("pa_invalid")
      return {word:"project-assistants.group-history",kind:"read" as const,fields:{key:{machine_id:q.machine_id,bot_id:id},before_seq:Number(q.before_seq),page_size:Number(q.page_size)},id:""}
    }
    if(url.search||typeof init?.body!=="string")throw failure("pa_invalid")
    const fields=JSON.parse(init.body),cmd=fields.command
    const action=!id&&method==="POST"?"create":id&&!group[2]&&method==="PATCH"?"edit":id&&!group[2]&&method==="DELETE"?"delete":id&&method==="POST"&&group[2]==="messages"?"send":id&&method==="POST"&&group[2]==="stop"?"stop":id&&method==="POST"&&group[2]==="reactions"?"react":""
    if(!action||!cmd?.key?.machine_id||!cmd.key.bot_id||id&&cmd.key.bot_id!==id||cmd.operation!==action||!cmd.idempotency_key||new Headers(init.headers).get("Idempotency-Key")!==cmd.idempotency_key)throw failure("pa_invalid")
    return {word:"project-assistants.group-"+action,kind:"action" as const,fields:groupRelayFields(action,fields),id:cmd.idempotency_key as string}
  }
  const match = /^\/v1\/project-assistants(?:\/([^/]+))?(.*)$/.exec(url.pathname)
  if (!match) throw failure("pa_invalid")
  const bot = match[1] ? decodeURIComponent(match[1]) : "", tail = match[2]
  const q = Object.fromEntries(url.searchParams)
  const server = /^\/dev-servers(?:\/([^/]+)\/(logs|start|restart|stop|remove))?$/.exec(tail)
  if (server) {
    const id = server[1] ? decodeURIComponent(server[1]) : "", action = server[2]
    if (!bot) throw failure("pa_invalid")
    if (method === "GET") {
      if (init?.body != null || url.searchParams.size !== 1 || !q.machine_id || (id && action !== "logs")) throw failure("pa_invalid")
      const key = {machine_id:q.machine_id,bot_id:bot}
      return id ? {word:"project-assistants.dev-server-logs",kind:"read" as const,fields:{key,id},id:""} :
        {word:"project-assistants.dev-servers",kind:"read" as const,fields:{key},id:""}
    }
    if (method !== "POST" || !id || action === "logs" || url.search || typeof init?.body !== "string") throw failure("pa_invalid")
    let fields
    try { fields = JSON.parse(init.body) } catch { throw failure("pa_invalid") }
    const names = ["key","id","fingerprint","attempt","revision","idempotency_key"]
    if (!fields || typeof fields !== "object" || Array.isArray(fields) || Object.keys(fields).length !== names.length ||
      names.some(name=>!Object.hasOwn(fields,name)) || !fields.key || typeof fields.key !== "object" || Array.isArray(fields.key) ||
      Object.keys(fields.key).length !== 2 || typeof fields.key.machine_id !== "string" || !fields.key.machine_id || fields.key.bot_id !== bot || fields.id !== id ||
      typeof fields.fingerprint !== "string" || !/^[0-9a-fA-F]{64}$/.test(fields.fingerprint) || typeof fields.attempt !== "string" ||
      !Number.isSafeInteger(fields.revision) || fields.revision < 0 || typeof fields.idempotency_key !== "string" || !fields.idempotency_key ||
      new Headers(init.headers).get("Idempotency-Key") !== fields.idempotency_key) throw failure("pa_invalid")
    return {word:"project-assistants.dev-server-"+action,kind:"action" as const,fields:fields as Record<string,unknown>,id:fields.idempotency_key as string}
  }
  if (method === "GET") {
    if (bot === "status" && !tail) return {word:"project-assistants.status",kind:"read" as const,fields:{},id:""}
    if (!bot) return {word:"project-assistants.list",kind:"read" as const,fields:{...q,page_size:Number(q.page_size)},id:""}
    const key = {machine_id:q.machine_id,bot_id:bot}
    if(tail==="/handoff-card") {
      if(init?.body!=null||url.searchParams.size!==2||!q.machine_id||!q.conversation_id)throw failure("pa_invalid")
      return {word:"project-assistants.handoff-card",kind:"read" as const,fields:{...key,conversation_id:q.conversation_id},id:""}
    }
    if(tail==="/team-plans") {
      if(init?.body!=null||url.searchParams.size!==1||!q.machine_id)throw failure("pa_invalid")
      return {word:"project-assistants.team-plans",kind:"read" as const,fields:{key},id:""}
    }
    if(tail==="/view"||tail==="/view-follow")return assistantViewRelayRequest(key,url,q,init,tail)
    if(tail==="/routines/preview") {
      const fields=["machine_id","project_id","canonical_id","kind","conversation_id","expression","time_zone"]
      if(init?.body!=null||url.searchParams.size!==fields.length||fields.some(field=>url.searchParams.getAll(field).length!==1))throw failure("pa_invalid")
      return {word:"project-assistants.routine-preview",kind:"read" as const,fields:{
        key,project:{machine_id:q.machine_id,project_id:q.project_id,canonical_id:q.canonical_id,kind:q.kind},
        conversation_id:q.conversation_id,expression:q.expression,time_zone:q.time_zone,
      },id:""}
    }
    const routines=/^\/routines(?:\/([^/]+)\/runs)?$/.exec(tail)
    if(routines) {
      const fields=["machine_id","project_id","canonical_id","kind","conversation_id","cursor","page_size"]
      if(init?.body!=null||url.searchParams.size!==fields.length||fields.some(f=>!url.searchParams.has(f))||!/^[1-9][0-9]*$/.test(q.page_size))throw failure("pa_invalid")
      const page_size=Number(q.page_size);if(!Number.isSafeInteger(page_size)||page_size>100)throw failure("pa_invalid")
      return {word:"project-assistants."+(routines[1]?"routine-runs":"routines"),kind:"read" as const,fields:{key,project:{machine_id:q.machine_id,project_id:q.project_id,canonical_id:q.canonical_id,kind:q.kind},conversation_id:q.conversation_id,cursor:q.cursor,page_size,...(routines[1]?{routine_id:decodeURIComponent(routines[1])}:{})},id:""}
    }
    if(tail==="/input") {
      const fields=["machine_id","conversation_id","message_id","id","offset"]
      if(init?.body!=null||url.searchParams.size!==fields.length||fields.some(f=>!url.searchParams.has(f))||!/^(0|[1-9][0-9]*)$/.test(q.offset))throw failure("pa_invalid")
      const offset=Number(q.offset);if(!Number.isSafeInteger(offset)||offset>100*1024*1024)throw failure("pa_invalid")
      return {word:"project-assistants.input",kind:"read" as const,fields:{...key,conversation_id:q.conversation_id,message_id:q.message_id,id:q.id,offset},id:""}
    }
    if(tail==="/output") {
      const fields=["machine_id","conversation_id","message_id","id","artifact_id","offset"]
      if(init?.body!=null||url.searchParams.size!==fields.length||fields.some(f=>!url.searchParams.has(f))||! /^(0|[1-9][0-9]*)$/.test(q.offset))throw failure("pa_invalid")
      const offset=Number(q.offset);if(!Number.isSafeInteger(offset)||offset>100*1024*1024)throw failure("pa_invalid")
      return {word:"project-assistants.output",kind:"read" as const,fields:{...key,conversation_id:q.conversation_id,message_id:q.message_id,id:q.id,artifact_id:q.artifact_id,offset},id:""}
    }
    if(tail==="/memory-view"||tail==="/configuration"||tail==="/login-profiles"||tail==="/extensions"||tail==="/network-settings"){
      const fields=tail==="/memory-view"?["machine_id","conversation_id","source_epoch","layer","entry_id","revision"]:tail==="/extensions"||tail==="/network-settings"?["machine_id","conversation_id"]:tail==="/login-profiles"?["machine_id","conversation_id","agent"]:["machine_id","conversation_id","agent","model",...(url.searchParams.has("login_profile")?["login_profile"]:[])]
      if(init?.body!=null||[...url.searchParams.keys()].some(f=>!fields.includes(f)&&!(tail==="/memory-view"&&(f==="page"||f==="page_size")))||!q.conversation_id||!q.machine_id)throw failure("pa_invalid")
      if(tail==="/memory-view"&&(url.searchParams.has("page")||url.searchParams.has("page_size"))){
        const page=Number(q.page),page_size=Number(q.page_size)
        if(!/^(0|[1-9][0-9]*)$/.test(q.page)||! /^[1-9][0-9]*$/.test(q.page_size)||!Number.isSafeInteger(page)||!Number.isSafeInteger(page_size)||
          url.searchParams.size!==fields.length+2||[...fields,"page","page_size"].some(key=>url.searchParams.getAll(key).length!==1))throw failure("pa_invalid")
        return {word:"project-assistants.memory-view",kind:"read" as const,fields:{...key,...q,page,page_size},id:""}
      }
      if(tail==="/network-settings"&&(url.searchParams.size!==fields.length||fields.some(field=>url.searchParams.getAll(field).length!==1)))throw failure("pa_invalid")
      return {word:"project-assistants."+(tail==="/configuration"&&url.searchParams.has("login_profile")?"configuration-profile":tail.slice(1)),kind:"read" as const,fields:{...key,...Object.fromEntries(fields.filter(f=>f!=="machine_id").map(f=>[f,q[f]??""]))},id:""}
    }
    const picture=/^\/attachments\/([0-9a-f]{64})$/.exec(tail)
    if(picture){if(url.searchParams.size!==1||!q.machine_id)throw failure("pa_invalid");return {word:"project-assistants.attachment",kind:"read" as const,fields:{...key,id:picture[1]},id:""}}
    if(tail==="/send-receipt"){
      const keys=["machine_id","conversation_id","idempotency_key"]
      if(init?.body!=null||url.searchParams.size!==keys.length||keys.some(k=>url.searchParams.getAll(k).length!==1||!q[k]))throw failure("pa_invalid")
      return {word:"project-assistants.send-receipt",kind:"read" as const,fields:{...key,conversation_id:q.conversation_id,idempotency_key:q.idempotency_key},id:""}
    }
    const action = tail === "/messages" ? "history" : tail === "/events" ? "events" : tail === "/export" ? "export" : tail === "/rules" ? "rules" : tail === "" ? "get" : null
    if (!action) throw failure("pa_invalid")
    const fields = action === "history" ? {key,conversation_id:q.conversation_id,before_seq:Number(q.before_seq),page_size:Number(q.page_size)} : action === "events" ? {key,after_seq:Number(q.after_seq),page_size:Number(q.page_size)} : key
    return {word:`project-assistants.${action}`,kind:"read" as const,fields,id:""}
  }
  if (typeof init?.body !== "string") throw failure("pa_invalid")
  const fields: Record<string,unknown> = JSON.parse(init.body)
  const command = fields.command
  if (!command || typeof command !== "object" || !("idempotency_key" in command) || typeof command.idempotency_key !== "string") throw failure("pa_invalid")
  if (new Headers(init.headers).get("Idempotency-Key") !== command.idempotency_key) throw failure("pa_invalid")
  if(tail==="/handoff-card") {
    if(method!=="POST"||url.search||!("key" in command)||!command.key||typeof command.key!=="object"||!("bot_id" in command.key)||command.key.bot_id!==bot)throw failure("pa_invalid")
    return {word:"project-assistants.handoff-card-write",kind:"action" as const,fields,id:command.idempotency_key}
  }
  if(tail==="/team-answer"||tail==="/team-settings") {
    if(method!=="POST"||url.search||!("key" in command)||!command.key||typeof command.key!=="object"||!("bot_id" in command.key)||command.key.bot_id!==bot)throw failure("pa_invalid")
    return {word:"project-assistants."+(tail==="/team-answer"?"team-answer":"team-settings"),kind:"action" as const,fields,id:command.idempotency_key}
  }
  const rename=/^\/artifacts\/([^/]+)\/rename$/.exec(tail)
  if(rename) {
    if(method!=="POST"||url.search||decodeURIComponent(rename[1])!==fields.artifact_id||!("key" in command)||!command.key||typeof command.key!=="object"||!("bot_id" in command.key)||command.key.bot_id!==bot)throw failure("pa_invalid")
    return {word:"project-assistants.rename-artifact",kind:"action" as const,fields,id:command.idempotency_key}
  }
  const routine=/^\/routines(?:\/([^/]+)(?:\/(enabled|runs|hook))?)?$/.exec(tail)
  if(routine) {
    const action=method==="DELETE"&&routine[1]&&!routine[2]?"routine-delete":method==="POST"&&!routine[1]?"routine-save":method==="POST"&&routine[2]==="enabled"?"routine-enabled":method==="POST"&&routine[2]==="runs"?"routine-test":method==="POST"&&routine[2]==="hook"?"routine-hook":null
    if(!action||(routine[1]&&decodeURIComponent(routine[1])!==fields.id))throw failure("pa_invalid")
    return {word:"project-assistants."+action,kind:"action" as const,fields,id:command.idempotency_key}
  }
  const action = !bot && method === "POST" ? "create" : bot && !tail && method === "PATCH" ? "edit" : method !== "POST" ? null :
    tail === "/messages" ? "send" : tail === "/upload" ? "upload" : tail === "/stop" ? "stop" : /^\/permissions\/[^/]+\/answer$/.test(tail) ? "answer" :
    tail === "/read" ? "read" : tail === "/observed" ? "observed" : Object.hasOwn(memoryActions, tail) ? memoryActions[tail] :
    tail === "/visibility" ? "visibility" : tail === "/delete" ? "delete" : tail === "/queue-edit" ? "queue-edit" :
    tail === "/react" ? "react" : tail === "/network-settings" ? "network-settings-save" : tail === "/connector-secret" ? "connector-secret" : tail === "/connector-credential" ? "connector-credential" : tail === "/login-secret" ? "login-secret" : tail === "/login-profile" ? "login-profile" : tail === "/send-now" ? "send-now" : tail === "/rules/remove" ? "rule-remove" : null
  if (!action) throw failure("pa_invalid")
  if(action==="send"&&fields.compact===true){
    if(fields.text!==""||fields.quote_message_id!==""||fields.images||fields.upload_ids||fields.handoff||fields.call_started)throw failure("pa_invalid")
    delete fields.text // Compact now has a host prompt and no user text.
  }
  if(action==="send"&&fields.call_started===true){
    if(fields.text!==""||fields.quote_message_id!==""||fields.images||fields.upload_ids||fields.handoff)throw failure("pa_invalid")
    delete fields.text // This existing carry word has a host greeting shape without user text.
  }
  const attempt = action==="send" && "client_attempt_id" in command ? command.client_attempt_id : undefined
  if(attempt!==undefined&&(typeof attempt!=="string"||!attempt))throw failure("pa_invalid")
  return {word:`project-assistants.${action==="send"&&Array.isArray(fields.upload_ids)&&fields.upload_ids.length?"send-files":action==="send"&&Array.isArray(fields.images)&&fields.images.length?"send-pictures":action}`,kind:"action" as const,fields,id:attempt??command.idempotency_key}
}

/** Uses the passed machine and authenticated connection, never install.ts's active reader. */
export type AssistantRelayConnection = Pick<CloudClientHandle,"_machineRequest" | "_machineRequestAs" | "machineDescriptor" | "orchestratorSnapshots">
export function capturedAssistantRelayFetch(machineID: string, current: () => AssistantRelayConnection | null, carried: readonly string[]): AssistantFetch {
  return async (input,init,observation) => {
    let request: ReturnType<typeof assistantRelayRequest>, client: AssistantRelayConnection | null
    // Everything before the encrypted request is a refusal that sent nothing.
    try {
      request = modelCatalogRelayRequest(input,init) ?? libraryRelayRequest(input,init) ?? assistantRelayRequest(input,init); client = current()
      if (!carried.includes(request.word)) return Response.json({error:{code:"cloud_not_carried"}},{status:501})
      if (!client) throw failure("pa_offline")
      if (init?.signal?.aborted) throw new DOMException("Aborted","AbortError")
      const advertised=machineCommands(client,machineID)
      if (request.word === "project-assistants.list") {
        // During reconnect the retained descriptor can lag behind the machine.
        // This named read can use the machine's authenticated reply in its place.
        if (advertised.fromSnapshot && !advertised.commands?.includes(request.word)) throw failure("pa_unsupported")
      } else if (request.word === "project-assistants.view") {
        checkCloudViewCommands(advertised, request.word)
      } else {
        if (advertised.incomplete) throw failure("pa_offline")
        if (!advertised.commands?.includes(request.word)) throw failure("pa_unsupported")
      }
      if(request.word==="project-assistants.send-pictures"){
        // AES-GCM adds its 16-byte authentication tag to the complete plaintext.
        const bytes=new TextEncoder().encode(JSON.stringify({type:request.word,session:"__clawdline_machine__",request:request.id,...request.fields})).byteLength
        if(bytes+16>RELAY_CTL_MAX_BYTES)throw {...failure("pa_capacity_full"),error:{...failure("pa_capacity_full").error,field:"cloud_command_bytes"}}
      }
    } catch (error) { throw notSent(error) }
    // The connection's authenticated principal is authoritative; body reader_id is only a hint.
    const connection = client!, read = request.kind === "read"
    const traced = request.word === "project-assistants.view" && connection._machineRequestAs ? observation : undefined
    if (!(read ? traced || connection._machineRequest : connection._machineRequestAs)) throw notSent(failure("pa_unsupported"))
    observation?.mark("admitted")
    const boundedView=request.word==="project-assistants.view"||request.word==="project-assistants.view-follow"
    const viewTimeout=boundedView?LOCAL_BOT_READ_TIMEOUT_MS:undefined
    const answer = traced ? await connection._machineRequestAs!(traced.id,machineID,request.word,request.fields,"read",viewTimeout,{signal:init?.signal ?? undefined, observeBotRead:traced.mark, probe:false}) :
      read ? await connection._machineRequest?.(machineID,request.word,request.fields,"read",viewTimeout,{signal:init?.signal ?? undefined,...(boundedView?{probe:false}:{})}) :
      await connection._machineRequestAs?.(request.id,machineID,request.word,request.fields,"action")
    if (answer === undefined) throw failure("pa_unsupported")
    if (init?.signal?.aborted) throw new DOMException("Aborted","AbortError")
    return Response.json(answer)
  }
}

function browserStorage(): Storage | undefined {
  try { return typeof window === "undefined" ? undefined : window.localStorage } catch { return undefined }
}

/** Account-owned state survives App's active-machine key and token renewal. */
export class ProjectAssistantRegistry {
  readonly accountKey: string
  readonly readerID: string
  // Drafts are keyed by account and Bot; without browser storage every chat
  // showed "Draft could not be saved on this device".
  readonly viewState = createViewState(browserStorage())
  private grants = new Map<string,AssistantGrant>()
  private revisions = new Map<string,string>()
  private clients = new Map<string,ProjectAssistantSourceClient>()
  private listeners = new Set<() => void>()
  private snapshot: readonly SourceClient[] = []
  readonly reportRosterScreen?: (evidence: RosterScreenEvidence) => void
  private readonly reportRead?: (data: Record<string, unknown>) => void
  constructor(accountKey: string, readerID: string, reportRosterScreen?: (evidence: RosterScreenEvidence) => void, reportRead?: (data: Record<string, unknown>) => void) {
    this.accountKey = accountKey; this.readerID = readerID; this.reportRosterScreen = reportRosterScreen
    this.reportRead = reportRead
  }
  subscribe = (listener: () => void) => { this.listeners.add(listener); return () => {this.listeners.delete(listener)} }
  getSnapshot = () => this.snapshot
  async captureWorkItem(work: W.ProjectAssistantWorkLink,signal: AbortSignal) {
    const source = this.clients.get(work.fence.key.machine_id)
    if (!source) throw failure("pa_revoked")
    const item = await source.workItem(work,signal)
    return {item,machineID:source.machineID,current:() => this.clients.get(source.machineID) === source && source.current()}
  }
  sync(grants: readonly AssistantGrant[], transport: (grant: AssistantGrant) => AssistantFetch,
    reportRosterFailure?: (failure: RosterFailure) => void) {
    if (grants.some(grant => grant.accountKey !== this.accountKey || grant.readerID !== this.readerID)) throw failure("pa_revoked")
    const next = new Map(grants.map(grant => [grant.machineID,grant]))
    let changed = this.grants.size !== next.size || grants.some(grant => {
      const old = this.grants.get(grant.machineID)
      return !old || JSON.stringify({...old,authorizationRevision:grant.authorizationRevision}) !== JSON.stringify(grant)
    })
    for (const [id,client] of this.clients) {
      // The first roster can precede the signed API descriptor. Capability
      // controls belong to that descriptor, so replace its captured client.
      if (next.get(id)?.authorizationRevision !== this.revisions.get(id) || next.get(id)?.apiLevel !== this.grants.get(id)?.apiLevel) {client.revoke(); this.clients.delete(id);this.revisions.delete(id); changed = true}
    }
    const effective = new Map<string,AssistantGrant>()
    for (const grant of grants) {
      const revision = this.clients.get(grant.machineID)?.authorizationRevision ?? `${grant.authorizationRevision}:${crypto.randomUUID()}`
      const held = {...grant,authorizationRevision:revision}
      effective.set(grant.machineID,held)
      if (!this.clients.has(grant.machineID)) {
        this.clients.set(grant.machineID,new ProjectAssistantSourceClient(held,transport(held),() => this.grants.get(grant.machineID) ?? null,reportRosterFailure,this.reportRead))
        this.revisions.set(grant.machineID,grant.authorizationRevision);changed = true
      }
    }
    this.grants = effective
    if (changed) {this.snapshot = [...this.clients.values()]; for (const listener of this.listeners) listener()}
  }
  revoke(machineID?: string) {
    for (const [id,client] of this.clients) if (!machineID || id === machineID) {client.revoke(); this.clients.delete(id); this.grants.delete(id);this.revisions.delete(id)}
    this.snapshot = [...this.clients.values()]; for (const listener of this.listeners) listener()
  }
}
export function cloudAssistantGrants(account: string, machines: readonly CloudMachine[],
  capabilities: (id: string) => Pick<AssistantGrant,"apiLevel" | "descriptorPending">, revisions: (id: string) => string): AssistantGrant[] {
  return machines.map(machine => ({accountKey:account,readerID:account,machineID:machine.id,
    authorizationRevision:revisions(machine.id),...capabilities(machine.id),paired:machine.pairing === "paired",
    // Every paired device may act (the person, 2026-11-14). Only a machine
    // that turned Cloud operation off is read-only here; an operation flag not
    // yet received is not a refusal, and the daemon still checks each write.
    online:machine.freshness === "current",writable:machine.operationAllowed !== false,name:machine.name||undefined}))
}

/** The icon counts what the list marks: each row's unread number plus one
 * for each row showing "!" (waiting for the person), never more questions
 * than the list can show. */
export function assistantBadge(items: readonly W.ProjectAssistantBotSummary[], authorized: readonly SourceClient[], showDispatched = true) {
  return items.reduce((count,item) => {
    const source=authorized.find(source=>source.machineID===item.bot.key.machine_id)
    if(item.bot.hidden||!source||!canRead(item.source))return count
    // current() also becomes false while offline. Preserve the existing unread
    // badge in that case, but never animate the cached activity.
    const offline=source.current?.()===false
    const mood=offline?"idle":rosterMood(item,showDispatched)
    const waiting=!offline&&rosterShownState(item,showDispatched)==="needsInput"?1:0
    return {unread:count.unread+item.unread_count,pendingPermissions:count.pendingPermissions+waiting,
      mood:count.mood==="needsInput"||mood==="needsInput"?"needsInput" as const:count.mood==="working"||mood==="working"?"working" as const:"idle" as const}
  },{unread:0,pendingPermissions:0,mood:"idle" as BotMood})
}

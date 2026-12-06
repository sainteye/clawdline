import type {WorkDestination} from "../project-assistants/work-destination"
import type {DiscoveryActionBody} from "../project-assistants/discovery-model.ts"
import {discoveryClient} from "./discovery-relay.ts"
import { BotReadObservation, type BotReadMode } from "../project-assistants/read-observation.ts"
import { base64Bytes } from "./crypto.ts"
import { isFailureCode, RELAY_CTL_MAX_BYTES } from "../legacy/js/net/cloud-failure.js"
import type * as W from "@clawdline/contract"
import type { CapabilityGap } from "../project-assistants/source-errors.ts"
import type { ArtifactAssetRequest, ArtifactAssetResult, ArtifactViewRequest, ArtifactViewResponse, CharterRequestBody, MemoryReadDetail, OutputThumbRequest, ProjectMemoryPage, RosterFailure, RosterScreenEvidence, SharedSettingsAnswer, SharedSettingsWrite, SourceClient } from "../project-assistants/client.js"
import { errorCode, failure, projectChoices, notSent, provablyNotSent } from "../project-assistants/client.ts"
import { libraryRelayRequest, PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL } from "./library-relay.ts"
import { modelCatalogRelayRequest, PROJECT_ASSISTANTS_MESSAGE_SEARCH_API_LEVEL } from "./read-relay.ts"
export { modelCatalogRelayRequest }
import { knownProjectsAPILevel, projectCatalogPath, registeredProjectID, type RegisterBotProject } from "./project-catalog-relay.ts"
import { PROJECT_ASSISTANTS_COMMANDS_API_LEVEL } from "./command-relay.ts"
import { assistantRelayRequest, browserRelayRequest, charterRelayRequest, chartersPath } from "./project-assistants-relay.ts"
import { fetchArtifactAsset, fetchOutputRaw, fetchOutputThumb, type MediaTransportContext } from "./project-assistants-media.ts"
export { assistantRelayRequest, charterRelayRequest }
import { readViewRequest, readView } from "../project-assistants/read-views.ts"
import { RosterSSEDecoder, validateRosterRequest, RosterStreamFailure } from "../project-assistants/roster-stream.ts"
import { createViewState, canRead } from "../project-assistants/view-state.ts"
import { rosterMood, rosterShownState, type BotMood } from "../project-assistants/working.ts"
import type { CloudClientHandle, CloudMachine } from "./copied.js"
import { machineCommands } from "./machine-commands.ts"
import { assumedPendingLevel, attachmentsAssumed, checkCloudCommands, checkCloudViewCommands, checkCloudViewGrant, cloudViewErrorField, isCloudViewSuccess, isPendingDirectReadWord } from "./project-assistants-view-policy.ts"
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
export const PROJECT_ASSISTANTS_OUTPUT_FAST_API_LEVEL = 146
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
const base = "/v1/project-assistants"
export const PROJECT_ASSISTANTS_FIRST_RUN_API_LEVEL = 109
const PROJECT_ASSISTANTS_TEAM_CARDS_API_LEVEL = 110
const PROJECT_ASSISTANTS_DEFER_TRACE_COUNT_API_LEVEL = 113
const PROJECT_ASSISTANTS_EXCHANGE_EXCERPTS_API_LEVEL = 125
const PROJECT_ASSISTANTS_REPLY_INPUT_API_LEVEL = 121
const PROJECT_ASSISTANTS_PROGRESS_API_LEVEL = 118
const PROJECT_ASSISTANTS_SETTINGS_BASE_API_LEVEL = 117
const LOCAL_BOT_READ_TIMEOUT_MS = 15_000
type AssistantRequestMode = "standard" | "plain-send" | "cloud-base-write" | "cloud-roster" | "cloud-catalog" | "cloud-view" | "local-view"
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
  readonly discoverySource=discoveryClient(()=>this.grant.apiLevel??0,(path,signal,body,method,level)=>this.request(path,signal,body,method,true,level),key=>this.key(key))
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
  private observedView = false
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
  canReadCatalog(): boolean { try {this.check(new AbortController().signal,false,false,PROJECT_ASSISTANTS_API_LEVEL,this.grant.accountKey==="local"?"standard":"cloud-catalog");return true} catch {return false} }
  private check(signal: AbortSignal, write: boolean, content: boolean, minimum = PROJECT_ASSISTANTS_API_LEVEL, mode: AssistantRequestMode = "standard") {
    const live = this.currentGrant()
    if (!live || this.lifetime.signal.aborted || live.accountKey !== this.grant.accountKey ||
      live.readerID !== this.grant.readerID || live.machineID !== this.machineID || live.authorizationRevision !== this.authorizationRevision) throw failure("pa_revoked")
    if (signal.aborted) throw new DOMException("Aborted", "AbortError")
    if (!live.paired) throw failure("pa_unpaired")
    if (mode === "cloud-view") { checkCloudViewGrant(live, minimum); return }
    const viewProven = this.observedView && (mode === "cloud-base-write" || mode === "plain-send") && minimum <= PROJECT_ASSISTANTS_VIEW_API_LEVEL
    const apiLevel = live.apiLevel ?? (assumedPendingLevel(live, minimum, write, { pictures: PROJECT_ASSISTANTS_CLOUD_PICTURES_API_LEVEL, inputs: PROJECT_ASSISTANTS_INPUTS_API_LEVEL, outputs: PROJECT_ASSISTANTS_OUTPUTS_API_LEVEL, libraryUsage: PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL }) ?? (viewProven && live.descriptorPending ? PROJECT_ASSISTANTS_VIEW_API_LEVEL : undefined))
    if (!live.online && !viewProven && (apiLevel === undefined || apiLevel < minimum)) throw failure("pa_offline")
    if (apiLevel === undefined) { if (mode !== "cloud-roster" && !(mode === "cloud-catalog" && live.descriptorPending)) throw failure(live.descriptorPending ? "pa_offline" : "pa_unsupported") }
    else if (apiLevel < minimum) throw failure("pa_unsupported")
    if (mode === "plain-send") { if (!live.writable || this.observedWriteAccess === false) throw failure("pa_read_only"); return }
    if (!live.online && !(viewProven && this.lastStatus?.fresh === true && this.lastStatus.state === "online")) throw failure("pa_offline")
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
  private async request<T>(path: string, signal: AbortSignal, body?: { command: W.ProjectAssistantCommand } | W.ProjectAssistantDevServerControlRequest | W.ProjectAssistantTowerFloorRequest | SharedSettingsWrite | CharterRequestBody | RegisterBotProject | DiscoveryActionBody, method = "GET", content = true, minimum = PROJECT_ASSISTANTS_API_LEVEL, mode: AssistantRequestMode = "standard", observation?: BotReadObservation): Promise<T> {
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
      const unsupportedRead = (mode === "cloud-roster" || mode === "cloud-catalog" || mode === "cloud-view") && (error as {code?: unknown} | null)?.code === "unknown_command"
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
    const state: W.ProjectAssistantSourceState | null = !grant.paired ? "unpaired" : !grant.online ? "offline" : grant.apiLevel === undefined ? (grant.descriptorPending ? "offline" : "unsupported") : grant.apiLevel < PROJECT_ASSISTANTS_API_LEVEL ? "unsupported" : null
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
    const path = projectCatalogPath(r,this.grant.apiLevel??0,this.canGemini()), mode = this.grant.accountKey === "local" ? "standard" : "cloud-catalog"
    const answer = projectChoices(await this.request<W.ProjectAssistantProjectsResponse>(path,s,undefined,"GET",true,PROJECT_ASSISTANTS_API_LEVEL,mode),r)
    this.check(s,false,false,PROJECT_ASSISTANTS_API_LEVEL,mode)
    const source={...answer.source,writable:answer.source.writable && this.currentGrant()?.writable === true}
    this.rememberSource(source)
    return {...answer,source}
  }
  async registerProject(path: string, signal: AbortSignal) {
    const body: RegisterBotProject = {machine_id:this.machineID,idempotency_key:crypto.randomUUID(),paths:[path]}
    return registeredProjectID(await this.request<W.PlaceRegistryAnswer>("/v1/places",signal,body,"POST",true,knownProjectsAPILevel))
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
    if (answer.source.fresh && answer.source.state === "online") this.observedView = true
    return answer
  }
  send(r: W.ProjectAssistantSendRequest,s: AbortSignal) {
    const minimum=r.handoff?PROJECT_ASSISTANTS_HANDOFF_API_LEVEL:r.upload_ids?.length?PROJECT_ASSISTANTS_INPUTS_API_LEVEL:r.images?.length?(this.grant.accountKey==="local"?PROJECT_ASSISTANTS_PICTURES_API_LEVEL:PROJECT_ASSISTANTS_CLOUD_PICTURES_API_LEVEL):PROJECT_ASSISTANTS_API_LEVEL
    const plain=typeof r.text==="string"&&!!r.text.trim()&&!r.call_started&&!r.handoff&&!r.images?.length&&!r.upload_ids?.length
    return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/messages"),s,r,"POST",true,minimum,plain ? "plain-send" : "standard")
  }
  canInputs() { return attachmentsAssumed(this.grant) || (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_INPUTS_API_LEVEL }
  upload(r:W.ProjectAssistantUploadRequest,s:AbortSignal) { return this.request<W.ProjectAssistantUploadResponse>(endpoint(r.command.key,"/upload"),s,r,"POST",true,PROJECT_ASSISTANTS_INPUTS_API_LEVEL) }
  input(r:W.ProjectAssistantInputRequest,s:AbortSignal) { this.key(r.key);const {key,...fields}=r;return this.request<W.ProjectAssistantInputResponse>(endpoint(key,"/input")+query({machine_id:key.machine_id,...fields}),s,undefined,"GET",true,PROJECT_ASSISTANTS_INPUTS_API_LEVEL) }
  get intentAccount() { return this.grant.accountKey }
  canRenameArtifact() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_RENAME_API_LEVEL && this.currentGrant()?.writable===true }
  renameArtifact(r:W.ProjectAssistantRenameArtifactRequest,s:AbortSignal) { return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/artifacts/"+encodeURIComponent(r.artifact_id)+"/rename"),s,r,"POST",true,PROJECT_ASSISTANTS_RENAME_API_LEVEL) }
  canLibraryUsage() { return attachmentsAssumed(this.grant) || (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL }
  canLibraryPrune() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL && this.currentGrant()?.writable===true }
  libraryUsage(key:W.ProjectAssistantBotKey,s:AbortSignal) { this.key(key);return this.request<W.ProjectAssistantLibraryUsage>(endpoint(key,"/library/usage")+query({machine_id:key.machine_id}),s,undefined,"GET",true,PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL) }
  pruneLibrary(r:W.ProjectAssistantLibraryPruneRequest,s:AbortSignal) { return this.request<W.ProjectAssistantLibraryPruneResult>(endpoint(r.command.key,"/library/prune"),s,r,"POST",true,PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL) }
  canOutputs() { return attachmentsAssumed(this.grant) || (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_OUTPUTS_API_LEVEL }
  output(r:W.ProjectAssistantOutputRequest,s:AbortSignal):Promise<W.ProjectAssistantOutputResponse> {
    this.key(r.key)
    const {key,...fields}=r
    return this.request<W.ProjectAssistantOutputResponse>(endpoint(key,"/output")+query({machine_id:key.machine_id,...fields}),s,undefined,"GET",true,PROJECT_ASSISTANTS_OUTPUTS_API_LEVEL)
  }
  private mediaContext(): MediaTransportContext {
    return {
      accountKey: this.grant.accountKey,
      apiLevel: this.grant.apiLevel,
      minLevel: PROJECT_ASSISTANTS_OUTPUT_FAST_API_LEVEL,
      check: (s, write, fresh, min) => this.check(s, write, fresh, min),
      recheck: (s, write, fresh, min, res) => this.recheck(s, write, fresh, min, res),
      transport: (input, init) => this.transport(input, init),
      requestGet: (path, s, min) => this.request(path, s, undefined, "GET", true, min),
      sourceFailure,
      transportFailure: (code, cause) => new AssistantTransportFailure(code, cause),
    }
  }
  outputRaw(r:Omit<W.ProjectAssistantOutputRequest,"offset">,s:AbortSignal):Promise<{output:W.ProjectAssistantOutput;blob:Blob}> {
    this.key(r.key);const {key,...fields}=r
    return fetchOutputRaw(this.mediaContext(),endpoint(key,"/output-raw")+query({machine_id:key.machine_id,...fields}),r,s)
  }
  canOutputThumb() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_OUTPUT_FAST_API_LEVEL }
  outputThumb(r:OutputThumbRequest,s:AbortSignal):Promise<Blob> {
    this.key(r.key);const {key,...fields}=r
    return fetchOutputThumb(this.mediaContext(),endpoint(key,"/output-thumb")+query({machine_id:key.machine_id,...fields}),r,s)
  }
  canArtifactView() { return (this.grant.apiLevel??0)>=PROJECT_ASSISTANTS_OUTPUT_FAST_API_LEVEL }
  artifactView(r:ArtifactViewRequest,s:AbortSignal):Promise<ArtifactViewResponse> {
    this.key(r.key);const {key,...fields}=r
    return this.request<ArtifactViewResponse>(endpoint(key,"/artifact-view")+query({machine_id:key.machine_id,...fields}),s,undefined,"GET",true,PROJECT_ASSISTANTS_OUTPUT_FAST_API_LEVEL)
  }
  artifactAsset(r:ArtifactAssetRequest,s:AbortSignal):Promise<ArtifactAssetResult> {
    this.key(r.key);const {key,...fields}=r
    return fetchArtifactAsset(this.mediaContext(),endpoint(key,"/artifact-asset")+query({machine_id:key.machine_id,...fields}),r,s)
  }
  pictures() { return attachmentsAssumed(this.grant) || (this.grant.apiLevel ?? 0) >= (this.grant.accountKey==="local"?PROJECT_ASSISTANTS_PICTURES_API_LEVEL:PROJECT_ASSISTANTS_CLOUD_PICTURES_API_LEVEL) }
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
  private baseWriteMode(): AssistantRequestMode { return this.grant.accountKey === "local" ? "standard" : "cloud-base-write" }
  stop(r: W.ProjectAssistantStopRequest,s: AbortSignal) { return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/stop"),s,r,"POST",true,PROJECT_ASSISTANTS_API_LEVEL,this.baseWriteMode()) }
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
    return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,`/permissions/${encodeURIComponent(r.offer_id)}/answer`),s,r,"POST",true,PROJECT_ASSISTANTS_API_LEVEL,this.baseWriteMode())
  }
  markRead(r: W.ProjectAssistantReadRequest,s: AbortSignal) { const request: W.ProjectAssistantReadRequest = {...r,cursor:{...r.cursor,reader_id:this.grant.readerID}}; return this.request<W.ProjectAssistantReadResponse>(endpoint(r.command.key,"/read"),s,request,"POST",false,PROJECT_ASSISTANTS_API_LEVEL,this.baseWriteMode()) }
  observe(r: W.ProjectAssistantObserveRequest,s: AbortSignal) { return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/observed"),s,r,"POST",false,PROJECT_ASSISTANTS_API_LEVEL,this.baseWriteMode()) }
  events(r: W.ProjectAssistantEventsRequest,s: AbortSignal) { this.key(r.key); return this.request<W.ProjectAssistantEventsResponse>(endpoint(r.key,"/events")+query({machine_id:this.machineID,after_seq:r.after_seq,page_size:r.page_size}),s) }
  extensions(key:W.ProjectAssistantBotKey,conversation:string,signal:AbortSignal){this.key(key);return this.request<W.ProjectAssistantExtensionsResponse>(endpoint(key,"/extensions")+query({machine_id:this.machineID,conversation_id:conversation}),signal,undefined,"GET",true,PROJECT_ASSISTANTS_LOGIN_API_LEVEL)}
  canReactions(){try{this.check(new AbortController().signal,true,true,85);return true}catch{return false}}
  react(r:W.ProjectAssistantReactRequest,s:AbortSignal){return this.request<W.ProjectAssistantReceiptResponse>(endpoint(r.command.key,"/react"),s,r,"POST",true,85)}
  canTowerFloors(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_TOWER_FLOORS_API_LEVEL);return true}catch{return false}}
  canMessageSearch(){try{this.check(new AbortController().signal,false,true,PROJECT_ASSISTANTS_MESSAGE_SEARCH_API_LEVEL);return true}catch{return false}}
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
  messageSearch(text:string,botID:string|undefined,s:AbortSignal){return this.request<W.ProjectAssistantMessageSearchResponse>("/v1/project-assistant-message-search"+query({machine_id:this.machineID,query:text,...(botID?{bot_id:botID}:{})}),s,undefined,"GET",true,PROJECT_ASSISTANTS_MESSAGE_SEARCH_API_LEVEL)}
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
  async workItem(work: WorkDestination,s: AbortSignal): Promise<WorkV2Item> {
    this.key(work.fence.key)
    if (!work.board_item_id || work.fence.project.machine_id !== this.machineID) throw failure("pa_scope_denied")
    const answer = await this.request<{item:WorkV2Item}>("/v1/work/v2/items/"+encodeURIComponent(work.board_item_id),s)
    if (answer.item.id !== work.board_item_id || answer.item.project.id !== (work.target_project_id || work.fence.project.project_id)) throw failure("pa_scope_denied")
    return answer.item
  }
}

/** Uses the passed machine and authenticated connection, never install.ts's active reader. */
export type AssistantRelayConnection = Pick<CloudClientHandle,"_machineRequest" | "_machineRequestAs" | "machineDescriptor" | "orchestratorSnapshots">
export function capturedAssistantRelayFetch(machineID: string, current: () => AssistantRelayConnection | null, carried: readonly string[]): AssistantFetch {
  let viewProven = false
  return async (input,init,observation) => {
    let request: ReturnType<typeof assistantRelayRequest>, client: AssistantRelayConnection | null
    // Everything before the encrypted request is a refusal that sent nothing.
    try {
      request = modelCatalogRelayRequest(input,init) ?? libraryRelayRequest(input,init) ?? assistantRelayRequest(input,init); client = current()
      if (!carried.includes(request.word)) return Response.json({error:{code:"cloud_not_carried"}},{status:501})
      if (!client) throw failure("pa_offline")
      if (init?.signal?.aborted) throw new DOMException("Aborted","AbortError")
      const advertised=machineCommands(client,machineID)
      if (isPendingDirectReadWord(request.word)) {
        // During reconnect the retained descriptor can lag behind the machine.
        // These named reads can use the machine's authenticated reply in its place.
        if (advertised.fromSnapshot && !advertised.commands?.includes(request.word)) throw failure("pa_unsupported")
      } else if (request.word === "project-assistants.view") {
        checkCloudViewCommands(advertised, request.word)
      } else {
        checkCloudCommands(advertised, request.word, !!client.orchestratorSnapshots, viewProven)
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
    if (isCloudViewSuccess(request.word, answer)) viewProven = true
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
  readonly projectCatalogs = new Map<string,{revision:string;items:ReadonlyMap<string,W.ProjectAssistantProjectOption>}>()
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
  async captureWorkItem(work: WorkDestination,signal: AbortSignal) {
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
      if (next.get(id)?.authorizationRevision !== this.revisions.get(id) || next.get(id)?.apiLevel !== this.grants.get(id)?.apiLevel) {client.revoke(); this.clients.delete(id);this.revisions.delete(id); changed = true}
    }
    for (const id of [...this.projectCatalogs.keys()]) if (!next.has(id)) this.projectCatalogs.delete(id)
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
    for (const [id,client] of this.clients) if (!machineID || id === machineID) {client.revoke(); this.clients.delete(id); this.grants.delete(id);this.revisions.delete(id);this.projectCatalogs.delete(id)}
    if (!machineID) this.projectCatalogs.clear()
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

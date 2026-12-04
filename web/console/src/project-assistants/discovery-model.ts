import type {ProjectAssistantBotKey} from "@clawdline/contract"

export const findingTypes = ["ui", "efficiency", "capability", "clarity", "workflow"] as const
export const findingGroups = ["pending", "revisit", "judged"] as const
export type FindingType = typeof findingTypes[number]
export type FindingGroup = typeof findingGroups[number]
export type DiscoveryProject = {id:string;name:string;pending:number;rounds:number;running:boolean;unseen:boolean}
export type DiscoveryRound = {
  id:string;project_id:string;project_name:string;focus:string;sources:string[]|null
  card_message_id:string;started_at?:string;ended_at?:string;seen_at?:string;time_budget?:number
  status:string;progress:{looking_at:string;found:number;discarded:number};pending:number;accepted:number
}
export type DiscoveryAsset = {worker_id:string;message_id:string;output_id:string;kind:"image"|"html"|"video"}
export type DiscoveryEvidence = {steps:string[]|null;seconds?:number;quote?:string;asset?:DiscoveryAsset}
export type DiscoveryProposal = {
  id:string;title:string;state:"pending"|"accepted"|"rejected";version:number;revisit:boolean
  work_id?:string;reason?:string;deployed:boolean
  finding:{round_id:string;type:FindingType;topic:string;before:DiscoveryEvidence;after:DiscoveryEvidence
    benefit:string;source:string;source_kind:"walkthrough"|"person"|"history"|"docs";size:"small"|"medium"|"large"}
}
export type DiscoveryRule = {id:string;topic:string;reason?:string}
export type DiscoveryDiscarded = {id:string;title:string;reason:string;round_id:string}
export type DiscoveryPage<T> = {items:T[];next:number|string}
export type DiscoveryQuery = {collection:"projects"|"rounds"|"findings"|"rules"|"discarded"|"cards"
  project_id?:string;round_id?:string;group?:FindingGroup;type?:FindingType;offset?:number;cursor?:string}
export type DiscoveryAction = {
  action:"judge"|"seen"|"stop"|"save_rule"|"remove_rule";decision?:"accept"|"reject"|"revisit"|"undo"
  project_id?:string;id?:string;topic?:string;reason?:string;dont_raise?:boolean;version?:number
}
export type DiscoveryActionBody = Omit<Required<DiscoveryAction>,"decision"> & {decision:NonNullable<DiscoveryAction["decision"]>|""} & {machine_id:string;idempotency_key:string}
export type DiscoveryAnswer = {ok:boolean;work_id?:string;version?:number}

export interface DiscoverySource {
  canDiscovery?():boolean
  discovery?<T>(key:ProjectAssistantBotKey,query:DiscoveryQuery,signal:AbortSignal):Promise<T>
  discoveryAction?(key:ProjectAssistantBotKey,action:DiscoveryAction,signal:AbortSignal):Promise<DiscoveryAnswer>
}

export function roundRunning(round:DiscoveryRound) {
  return round.status==="active" || round.status==="waiting"
}

export function discoveryBadge(projects:DiscoveryProject[]) {
  const pending=projects.reduce((sum,project)=>sum+project.pending,0)
  const running=projects.some(project=>project.running)
  return {pending,running,done:pending===0&&!running&&projects.some(project=>project.unseen)}
}

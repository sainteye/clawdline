import type {ProjectAssistantBotKey} from "@clawdline/contract"
import type {DiscoveryActionBody,DiscoveryAnswer,DiscoveryQuery,DiscoverySource} from "../project-assistants/discovery-model.ts"
import {failure} from "../project-assistants/client.ts"

const discoveryAPILevel=144
export const discoveryRoute = /^\/v1\/project-assistants\/([^/]+)\/discovery$/
export const discoveryQueryFields = ["machine_id", "collection", "project_id", "round_id", "group", "type", "offset"] as const
type Request=<T>(path:string,signal:AbortSignal,body:DiscoveryActionBody|undefined,method:"GET"|"POST",level:number)=>Promise<T>
type DiscoveryEnvelope<T>={contract_version:string;key:ProjectAssistantBotKey;discovery:T}
function discoveryAnswer<T>(key:ProjectAssistantBotKey,answer:DiscoveryEnvelope<T>):T {
  if(answer?.contract_version!=="project-assistants.v1"||answer.key?.machine_id!==key.machine_id||
    answer.key?.bot_id!==key.bot_id||answer.discovery==null)throw failure("pa_scope_denied")
  return answer.discovery
}

const discoveryPath=(key:ProjectAssistantBotKey)=>"/v1/project-assistants/"+encodeURIComponent(key.bot_id)+"/discovery"

export function discoveryClient(apiLevel:()=>number,request:Request,check:(key:ProjectAssistantBotKey)=>void):DiscoverySource {
  return {
    canDiscovery:()=>apiLevel()>=discoveryAPILevel,
    discovery:<T>(key:ProjectAssistantBotKey,q:DiscoveryQuery,signal:AbortSignal)=>{
      check(key)
      const fields = {machine_id:key.machine_id,collection:q.collection,project_id:q.project_id??"",
        round_id:q.cursor??q.round_id??"",group:q.group??"",type:q.type??"",offset:String(q.offset??0)}
      const params = new URLSearchParams(discoveryQueryFields.map((field) => [field, fields[field]]))
      return request<DiscoveryEnvelope<T>>(discoveryPath(key)+"?"+params.toString(),signal,undefined,"GET",discoveryAPILevel).then(answer=>discoveryAnswer(key,answer))
    },
    discoveryAction:(key,q,signal)=>{
      check(key)
      const body:DiscoveryActionBody={machine_id:key.machine_id,idempotency_key:crypto.randomUUID(),
        action:q.action,decision:q.decision??"",project_id:q.project_id??"",id:q.id??"",topic:q.topic??"",
        reason:q.reason??"",dont_raise:q.dont_raise??false,version:q.version??0}
      return request<DiscoveryEnvelope<DiscoveryAnswer>>(discoveryPath(key),signal,body,"POST",discoveryAPILevel).then(answer=>discoveryAnswer(key,answer))
    },
  }
}

import type {ProjectAssistantBotKey} from "@clawdline/contract"
import type {DiscoveryActionBody,DiscoveryAnswer,DiscoveryQuery,DiscoverySource} from "../project-assistants/discovery-model.ts"
import {failure} from "../project-assistants/client.ts"

const discoveryAPILevel=144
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
      const params=new URLSearchParams({machine_id:key.machine_id,collection:q.collection,project_id:q.project_id??"",
        round_id:q.cursor??q.round_id??"",group:q.group??"",type:q.type??"",offset:String(q.offset??0)})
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

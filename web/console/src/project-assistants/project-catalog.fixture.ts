import type * as W from "@clawdline/contract"
import { failure } from "./client"

export function fixtureProjectCatalog(machineID: string, status: () => W.ProjectAssistantSourceStatus,
  check: (method: string, request: unknown, signal: AbortSignal, write?: boolean) => void) {
  const contractVersion = "project-assistants.v1"
  let projectCount=1,projectRevision=1,projectFailure:W.ProjectAssistantErrorCode|null=null,projectInvalid:string|null=null
  let shortProjectPages=false, projectAdded=false, expireProjectPage=false
  let projectGate:Promise<void>|null=null,releaseProjects:(()=>void)|null=null
  return {
    async projects(r:W.ProjectAssistantProjectsRequest,signal:AbortSignal){
      check("projects",r,signal)
      if(r.machine_id!==machineID)throw failure("pa_scope_denied")
      if(projectFailure)throw failure(projectFailure)
      const offset=r.cursor?Number(r.cursor.split(":")[1]):0
      if(r.cursor&&!r.cursor.startsWith(`${projectRevision}:`))throw failure("pa_cursor_expired")
      if(expireProjectPage&&r.cursor){
        expireProjectPage=false
        projectRevision++
        throw failure("pa_cursor_expired")
      }
      const items=Array.from({length:projectCount},(_,i)=>({target:{machine_id:machineID,project_id:i?`project-${i}`:"project"},label:i<2?"Clawdline":`Project ${i+1}`})).map((item,i)=>{
        if(!shortProjectPages)return item
        if(i===0)return {...item,label:"harbor-notes"}
        if(i===1)return {...item,label:"plain-folder"}
        if(i===2)return {...item,label:"history-only",...(!projectAdded?{eligibility:"not_registered" as const,path:"/fixture/history-only"}:{})}
        return item
      }).slice(offset,offset+(shortProjectPages&&offset===0?1:r.page_size))
      const more=offset+items.length<projectCount
      const answer:W.ProjectAssistantProjectsResponse={contract_version:contractVersion,source:status(),agents:["claude","codex","antigravity"],revision:String(projectRevision),items,next_cursor:more?`${projectRevision}:${offset+items.length}`:"",has_more:more}
      if(projectInvalid==="foreign"&&items[0])items[0].target.machine_id="foreign"
      if(projectInvalid==="duplicate"&&items[0])items.push(items[0])
      if(projectInvalid==="cursor"){answer.next_cursor=r.cursor;answer.has_more=true}
      if(projectInvalid==="revision"&&r.cursor)answer.revision="different"
      // Deliberately ignore cancellation after capture to test the publication fence.
      if(projectGate)await projectGate
      return answer
    },
    async registerProject(path:string,signal:AbortSignal){
      check("registerProject",path,signal,true)
      if(path!=="/fixture/history-only")throw failure("pa_invalid")
      projectAdded=true
      projectRevision++
      return "project-2"
    },
    useShortProjectPages(){shortProjectPages=true;projectCount=102;expireProjectPage=true},configureProjects(options:{count?:number;failure?:W.ProjectAssistantErrorCode|null;invalid?:"duplicate"|"foreign"|"cursor"|"revision"|null}){if(options.count!==undefined){projectCount=options.count;projectRevision++}if("failure" in options)projectFailure=options.failure??null;if("invalid" in options)projectInvalid=options.invalid??null},
    holdProjects(){projectGate=new Promise(resolve=>{releaseProjects=resolve})},releaseProjects(){releaseProjects?.();projectGate=null;releaseProjects=null}
  }
}

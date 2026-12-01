import { useEffect, useRef, useState, type Dispatch, type RefObject, type SetStateAction } from "react"
import type { ProjectAssistantAgent } from "@clawdline/contract"
import { authorized, errorCode, type SourceClient } from "./client"
import { PaSelect, type PaOption } from "./PaSelect"
import { ProjectMark } from "./ProjectMark"
import { projectCatalog } from "./project-catalog"
import { canWrite } from "./view-state"
import type { Words } from "./words"

type Catalog = Awaited<ReturnType<typeof projectCatalog>>

export function useCreateProjectCatalog(source: SourceClient | undefined, current: () => readonly SourceClient[],
  setAgent: Dispatch<SetStateAction<ProjectAssistantAgent>>) {
  const [loaded,setLoaded]=useState<{source:SourceClient;catalog:Catalog}|null>(null)
  const [project,setProject]=useState("")
  const [loading,setLoading]=useState(true),[error,setError]=useState("")
  const [registering,setRegistering]=useState(false),[registrationError,setRegistrationError]=useState("")
  const selected=useRef(source);selected.current=source
  const read=useRef<AbortController|null>(null),preferredProject=useRef("")
  const cancel=()=>read.current?.abort()
  const load=async()=>{
    if(!source){
      setLoading(false);setError("pa_revoked")
      return
    }
    cancel()
    const control=new AbortController();read.current=control
    setLoading(true);setError("")
    const active=()=>!control.signal.aborted&&selected.current===source
    try {
      const catalog=await projectCatalog(source,current,control.signal)
      if(!active())return
      setLoaded({source,catalog})
      const preferred=preferredProject.current
      setProject(old=>{
        const entry=catalog.items.get(old)
        return preferred||(entry&&!entry.eligibility?old:"")
      })
      setAgent(old=>catalog.agents.includes(old)?old:catalog.agents[0]??"claude")
    }catch(e){
      if(active())setError(errorCode(e))
    }finally{
      if(active())setLoading(false)
    }
  }
  // effect-exception(edited-state): Changing sources clears the previous catalog and Project selection.
  useEffect(()=>{
    setLoaded(null);setProject("");preferredProject.current=""
    setRegistering(false);setRegistrationError("")
    void load()
    return cancel
  },[source,current,setAgent])
  const own=loaded&&loaded.source===source?loaded.catalog:null
  const ready=!!own&&!loading&&!error&&canWrite(own.source)
  const selectedProject=own?.items.get(project)
  const validWorkspace=project ? !!selectedProject&&!selectedProject.eligibility : own?.personal_workspace===true
  const choose=(id:string)=>{preferredProject.current="";setProject(id);setRegistrationError("")}
  const register=async(path:string,signal:AbortSignal|undefined)=>{
    const add=source?.registerProject
    if(!ready||registering||!source||!add||!signal||signal.aborted)return
    setRegistering(true);setRegistrationError("")
    const active=()=>!signal.aborted&&selected.current===source
    try {
      const id=await authorized(source,current,s=>add.call(source,path,s),signal)
      if(!active())return
      preferredProject.current=id
      await load()
    }catch(e){
      if(active())setRegistrationError(errorCode(e))
    }finally{
      if(active())setRegistering(false)
    }
  }
  return {own,project,ready,validWorkspace,loading,error,registrationError,registering,
    canRegister:ready&&!!source?.registerProject,choose,register,load,cancel}
}

export function BotProjectPicker({picker,w,signal,locked}: {
  picker:ReturnType<typeof useCreateProjectCatalog>; w:Words; signal:RefObject<AbortController|null>; locked:boolean
}) {
  const {own,project,canRegister,registering,loading,error,registrationError}=picker
  const options:PaOption[]=own?.personal_workspace?[{value:"",label:w.personalWorkspace}]:[]
  for(const row of own?.items.values()??[]){
    const option:PaOption={value:row.target.project_id,label:row.label,icon:<ProjectMark icon={row.icon} size={16}/>}
    if(row.eligibility==="not_registered"){
      option.hint=w.projectNotRegistered
      const path=row.path
      if(canRegister&&path)option.action={label:w.addAsProject,run:()=>void picker.register(path,signal.current?.signal)}
      else option.disabled=true
    }
    options.push(option)
  }
  return <>
    <PaSelect label={own?.personal_workspace?w.workspace:w.project} value={project} busy={loading||registering}
      disabled={loading||!!error||!own} placeholder={w.chooseProject} options={options} onChange={picker.choose}/>
    {loading&&<p role="status" className="pa-create-note">{w.projectsLoading}</p>}
    {registering&&!loading&&<p role="status" className="pa-create-note">{w.projectRegistering}</p>}
    {error&&<p role="alert" className="pa-form-error">{w.projectsFailed} <small>({error})</small></p>}
    {error&&!locked&&<button type="button" className="pa-create-link" disabled={loading} onClick={()=>void picker.load()}>{w.reloadProjects}</button>}
    {registrationError&&<p role="alert" className="pa-form-error">{w.projectRegisterFailed} <small>({registrationError})</small></p>}
  </>
}

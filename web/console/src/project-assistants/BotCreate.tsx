import { useModalBackdrop } from "../modal-backdrop.js"
import { useEffect, useRef, useState, type ReactNode } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { authorized, command, errorCode, failure, provablyNotSent } from "./client"
import { AppearancePicker, BotAvatar } from "./BotAvatar"
import { canRead, canWrite, sameBot } from "./view-state"
import type { Words } from "./words"
import { ApprovalSelect } from "./ApprovalSelect"
import { AgentMark, agentName } from "./AgentMark"
import { botFailureText } from "./source-errors"
import { withApproval } from "./approvals"
import { ChevronIcon } from "../ui/ChevronIcon.js"
import { MachineChoiceDialog } from "../ui/MachineChoiceDialog.js"
import { focusModalContainer } from "../modal-focus.js"

import { BotProjectPicker, useCreateProjectCatalog } from "./BotProjectPicker"
import { PaSelect } from "./PaSelect"
import { catalogWord } from "../catalog"
import { useModelCatalog } from "../model-catalog/useModelCatalog"
import { BotPrerequisites } from "./BotPrerequisites"

type CreateOperation = "create" | "check"

function createActionText(w:Words,operation:CreateOperation|null,wantsCheck:boolean,uncertain:boolean):string {
  if(operation==="check")return w.checkingSend
  if(operation==="create")return w.createSaving
  if(wantsCheck)return w.checkSend
  return uncertain?w.retry:w.createSubmit
}

interface CreateAttempt {
  source:SourceClient
  request:W.ProjectAssistantCreateRequest
  unknown:boolean
  missing:boolean
}
export function BotCreate({sources,machineNames,current,onClose,onCreated,w}: {sources:readonly SourceClient[];machineNames:ReadonlyMap<string,string>;current:()=>readonly SourceClient[];onClose:()=>void;onCreated:(bot:W.ProjectAssistantBot)=>void;w:Words}) {
  const [machine,setMachine]=useState(sources.length===1?sources[0]!.machineID:""), [name,setName]=useState("")
  const [appearance,setAppearance]=useState<W.ProjectAssistantAppearance>({shape:"blob",color:"#e39567"})
  const [agent,setAgent]=useState<W.ProjectAssistantAgent>("claude"),[instructions,setInstructions]=useState("")
  const [policy,setPolicy]=useState<W.ProjectAssistantPermissionPolicy>("ask"),[mode,setMode]=useState<string|undefined>(undefined)
  const [operation,setOperation]=useState<CreateOperation|null>(null),[createError,setCreateError]=useState("")
  const pending=useRef<CreateAttempt|null>(null)
  const source=sources.find(s=>s.machineID===machine),selected=useRef(source);selected.current=source
  const lifetime=useRef<AbortController|null>(null)
  const picker=useCreateProjectCatalog(source,current,setAgent)
  const {own,project,validWorkspace,ready,loading}=picker
  const [routerModel,setRouterModel]=useState("")
  const busy=operation!==null||picker.registering
  const machineName=(id:string)=>machineNames.get(id)||sources.find(candidate=>candidate.machineID===id)?.machineName||(sources.length===1?w.thisMachine:id)
  // effect-exception(edited-state): A source change ends the previous source's create/check lifetime.
  useEffect(()=>{
    if(!machine)return
    const control=new AbortController();lifetime.current=control
    setOperation(null)
    return()=>control.abort()
  },[machine,source,current])
  const canRetryCreate=!!pending.current&&pending.current.source===source&&!!own&&canWrite(own.source)&&!loading
  const verify=async(held:CreateAttempt,control:AbortController)=>{
    held.missing=false
    const key=held.request.command.key
    try {
      const answer=await authorized(held.source,current,signal=>held.source.get(key,signal),control.signal)
      if(control.signal.aborted||selected.current!==held.source)return
      if(answer?.contract_version!=="project-assistants.v1"||!answer.bot?.key||!answer.source)throw failure("pa_invalid")
      if(!sameBot(answer.bot.key,key)||answer.source.machine_id!==key.machine_id||!canRead(answer.source))throw failure("pa_scope_denied")
      if(!answer.source.fresh||answer.source.state!=="online")throw failure("pa_offline")
      onCreated(answer.bot)
    }catch(e){
      if(control.signal.aborted||selected.current!==held.source)return
      const code=errorCode(e)
      held.missing=code==="pa_not_found"
      setCreateError(code)
    }
  }
  const check=async()=>{
    const held=pending.current,control=lifetime.current
    if(busy||!held||held.source!==source||!control||control.signal.aborted)return
    setOperation("check");setCreateError("")
    try {await verify(held,control)}
    finally {if(!control.signal.aborted&&selected.current===source)setOperation(null)}
  }
  const submit=async()=>{
    if(!source||busy||(!ready&&!canRetryCreate)||!name.trim()||!validWorkspace||!own?.agents.includes(agent)||pending.current&&pending.current.source!==source)return
    const control=lifetime.current
    if(!control||control.signal.aborted)return
    setOperation("create");setCreateError("")
    const settings:W.ProjectAssistantCreateSettings={name:name.trim(),appearance,agent,...newBotModel(agent,routerModel),instructions,permission_policy:policy,...(mode?{mode}:{}),role_snapshot_ref:"",target:{machine_id:machine,project_id:project}}
    // Unknown outcomes retain this exact source, command and settings for manual retry.
    if(!pending.current)pending.current={source,unknown:false,missing:false,request:{command:command({machine_id:machine,bot_id:crypto.randomUUID()},"create"),settings}}
    const held=pending.current
    let attempted=false
    try {
      const response=await submitCreation(held,current,control.signal,()=>selected.current===source,()=>{attempted=true})
      if(!response?.bot?.key||!sameBot(response.bot.key,held.request.command.key))throw failure("pa_outcome_unknown")
      if(!control.signal.aborted&&selected.current===source)onCreated(response.bot)
    }catch(e){
      if(!control.signal.aborted&&selected.current===source){
        const code=errorCode(e);setCreateError(code)
        if(attempted&&!provablyNotSent(e)&&["pa_outcome_unknown","execution_effect_unknown","pa_revoked","unavailable"].includes(code)){
          held.unknown=true
          setOperation("check")
          await verify(held,control)
        }else if(!held.unknown)pending.current=null
      }
    }finally{if(!control.signal.aborted&&selected.current===source)setOperation(null)}
  }
  const uncertain=pending.current?.unknown===true
  const wantsCheck=uncertain&&!pending.current?.missing
  const actionText=createActionText(w,operation,wantsCheck,uncertain)
  const actionDisabled=busy||(wantsCheck?pending.current?.source!==source:(!ready&&!canRetryCreate)||!name.trim()||!validWorkspace||!own?.agents.includes(agent))
  const action=()=>void(wantsCheck?check():submit())
  const close=()=>{lifetime.current?.abort();onClose()}
  if(!machine)return <MachineChoiceDialog open title={w.createChooseMachine} cancel={w.cancel}
    machines={sources.map(candidate=>({id:candidate.machineID,name:machineName(candidate.machineID)}))}
    onClose={close} onChoose={setMachine}/>
  const changeMachine=()=>{
    setRouterModel("");setMode(undefined);setCreateError("");setMachine("")
  }
  // Codync's NewBotView: the face, a centred name, the looks, then where it
  // works; the rest keeps its defaults and changes later in Bot settings.
  return <BotCreateSheet w={w} machine={machineName(machine)}
    onChangeMachine={sources.length>1?changeMachine:undefined} locked={busy||!!pending.current}
    dismissBackdrop={!busy&&!pending.current&&!name&&!instructions} onClose={close}>
    <div className="pa-form-body pa-create-body"><fieldset disabled={busy||!!pending.current}>
      <div className="pa-create-identity"><BotAvatar appearance={appearance} size={96}/>
        <input className="pa-create-name" aria-label={w.name} placeholder={w.createNamePlaceholder} required value={name} onChange={e=>setName(e.target.value)}
          onKeyDown={event=>{if(event.key==="Enter"&&!event.nativeEvent.isComposing&&event.keyCode!==229){event.preventDefault();if(!actionDisabled)action()}}}/>
      </div>
      <AppearancePicker value={appearance} onChange={setAppearance} w={w}/>
      <BotProjectPicker picker={picker} w={w} signal={lifetime} locked={!!pending.current}/>
      <NewBotAgent source={source} agents={own?.agents} agent={agent} routerModel={routerModel} w={w}
        choose={(next,model)=>{setAgent(next);setRouterModel(model);setMode(undefined)}}/>
      <details className="pa-create-more" open={!!instructions||undefined}><summary><span>{w.createMore}</span><small>{w.createMoreHint}</small><ChevronIcon className="pa-settings-chevron"/></summary>
        <div className="pa-create-more-body">
          <ApprovalSelect agent={agent} policy={policy} mode={mode} w={w} onChange={id=>{const next=withApproval(id);setPolicy(next.permission_policy);setMode(next.mode)}}/>
          <label>{w.instructions}<textarea value={instructions} onChange={e=>setInstructions(e.target.value)}/></label>
        </div>
      </details>
    </fieldset><p className="pa-create-note">{w.createHint}</p>
      {createError&&!busy&&<p role="alert" className="pa-form-error">{uncertain&&createError==="pa_not_found"?w.createCheckMissing:wantsCheck?w.createCheckUnknown:botFailureText(createError,w as unknown as Record<string,string>)} <small>({createError})</small></p>}
    </div>
    <footer className="pa-create-footer">
      <span className="pa-create-spacer"/>
      <button type="button" className="pa-create-cancel" onClick={close}>{uncertain?w.close:w.cancel}</button>
      <button type="button" className="pa-create-bottom" disabled={actionDisabled} onClick={action}>{actionText}</button>
    </footer>
  </BotCreateSheet>
}

function BotCreateSheet({w,machine,onChangeMachine,locked,dismissBackdrop,onClose,children}: {
  w:Words; machine:string; onChangeMachine?:()=>void; locked:boolean; dismissBackdrop:boolean; onClose:()=>void; children:ReactNode
}) {
  const focused=useRef(false)
  // The sheet takes focus once, when it first appears.
  const mount=(node:HTMLElement|null)=>{
    if(!node||focused.current)return
    focused.current=true
    focusModalContainer(node)
  }
  const backdrop=useModalBackdrop(()=>{if(dismissBackdrop)onClose()})
  return <div className="pa-form-scrim" {...backdrop}>
    <section ref={mount} className="pa-form-panel pa-create-sheet" role="dialog" aria-modal="true" aria-label={w.create}
      onKeyDown={event=>{
        if(event.key==="Escape"){event.preventDefault();onClose();return}
        if(event.key!=="Tab"||event.defaultPrevented)return
        const nodes=[...event.currentTarget.querySelectorAll<HTMLElement>('button,input,textarea,summary')].filter(node=>!node.matches(":disabled")&&node.getClientRects().length>0)
        if(event.shiftKey&&document.activeElement===nodes[0]){event.preventDefault();nodes.at(-1)?.focus()}
        else if(!event.shiftKey&&document.activeElement===nodes.at(-1)){event.preventDefault();nodes[0]?.focus()}
      }}>
      <header className="pa-create-header">
        <h2>{w.create}</h2>
        <div className="pa-create-machine">
          <span>{w.createOn} <strong>{machine}</strong></span>
          {onChangeMachine&&<button type="button" disabled={locked} onClick={onChangeMachine}>{w.createChangeMachine}</button>}
        </div>
      </header>
      {children}
    </section>
  </div>
}

function newBotModel(agent:W.ProjectAssistantAgent,model:string) {
  return agent==="codex"&&model?{model}:{}
}

function NewBotAgent({source,agents,agent,routerModel,w,choose}:{
  source:SourceClient|undefined;agents:readonly W.ProjectAssistantAgent[]|undefined;agent:W.ProjectAssistantAgent
  routerModel:string;w:Words;choose:(agent:W.ProjectAssistantAgent,model:string)=>void
}){
  const models=useModelCatalog(agents?.includes("codex")?source:undefined).get("codex")
  const routerChoices=models.status==="ready"?models.catalog.models.filter(m=>m.value.startsWith("openrouter-")):[]
  const routed=agent==="codex"&&!!routerModel
  return <>
      <div className="pa-field" role="radiogroup" aria-label={w.agent}><span>{w.agent}</span><div className="pa-agent-choices">{(agents??["claude","codex"]).map(a=><button key={a} type="button" role="radio" aria-checked={!routed&&agent===a} className="pa-agent-choice" disabled={!agents?.includes(a)} onClick={()=>{choose(a,"")}}><AgentMark agent={a}/><span>{agentName(a)}</span></button>)}
        {agents?.includes("codex")&&routerChoices.length>0&&<button type="button" role="radio" aria-checked={routed} className="pa-agent-choice"
          onClick={()=>{choose("codex",routerModel||routerChoices[0]!.value)}}><span>GLM / DeepSeek</span></button>}
      </div>{agent==="grok"&&<small className="pa-approval-detail">{w.grokUsesExistingLogin}</small>}{agent==="antigravity"&&<small className="pa-approval-detail">{w.geminiUsesExistingLogin}</small>}</div>
      {routed?<>
        <PaSelect label={w.model} value={routerModel} options={routerChoices.map(m=>({value:m.value,label:m.name,hint:m.description}))} onChange={model=>choose("codex",model)}/>
        <small className="pa-approval-detail">{catalogWord("next","openRouterHint")}</small>
      </>:<BotPrerequisites source={source} agent={agent} w={w}/>}
  </>
}

async function submitCreation(held:CreateAttempt,current:()=>readonly SourceClient[],signal:AbortSignal,active:()=>boolean,markSent:()=>void){
  const source=held.source
  const status=await authorized(source,current,s=>source.status(s),signal)
  const own=status.sources.find(s=>s.machine_id===source.machineID)
  if(!own||!canWrite(own))throw failure("pa_read_only")
  if(signal.aborted||!active())throw failure("pa_revoked")
  return authorized(source,current,s=>{markSent();return source.create(held.request,s)},signal)
}

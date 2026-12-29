import {useEffect,useRef,useState,type ReactNode,type RefObject} from "react"
import type * as W from "@clawdline/contract"
import {AppearancePicker} from "./BotAvatar"
import type {Words} from "./words"
import {errorCode} from "./client"
import {ApprovalSelect} from "./ApprovalSelect"
import {withApproval} from "./approvals"
import {FallbackSettings,SelectedFallbackSettings,useFallbackSource,useSettingsSource} from "./FallbackSettings"
import {agentName,fallbackEdit} from "./fallback-settings"
import {ExtensionSettings} from "./ExtensionSettings"
import {LoginProfiles} from "./LoginProfiles"
import {PaSelect} from "./PaSelect"
import {configurationError,useBotConfiguration} from "./RuntimeSettings"
import {useModelCatalog} from "../model-catalog/useModelCatalog"
import {AgentModelPicker} from "./AgentModelPicker"
import {NetworkSettingsPanel} from "./NetworkSettingsPanel"
import {SettingsDisclosure} from "./SettingsDisclosure"
import {catalogWord} from "../catalog"
import {botFailureText,capabilityHint,providerSetupFailure} from "./source-errors"
import {settingsBase,settingsConflicts} from "./settings-conflicts"
import {replyInputPatch,replyInputPreference} from "./read-views"
import "./bot-settings.css"
import { useSharedMemorySwitch } from "./BotsSettingsModal"
import {BotComputerPanelEntry,BotComputerSettings,useBotComputerDraft} from "./BotComputerEntry"
import {botToolSelection} from "./bot-tools"
import {BotToolsSettings,useBotToolsDraft} from "./BotToolsSettings"


export function settingsSaveFailure({code,field}:{code:string;field?:string},w:Words,conflict=w.fallbackSaveStale,agent?:W.ProjectAssistantAgent):string {
  if(code==="pa_outcome_unknown")return w.fallbackSaveUnknown
  if(code==="pa_stale_version")return conflict
  if(code==="pa_stale_generation")return w.fallbackSaveStale
  const detail=providerSetupFailure(field,w,agent,code)??(code==="pa_capacity_full"?configurationError(code,w,field,agent):botFailureText(code,w))
  return `${detail} (${code})`
}

/** Other Bot activity can advance the version without touching the settings draft. */
export function sameEditableSettings(a:W.ProjectAssistantBot,b:W.ProjectAssistantBot):boolean {
  const fields=(bot:W.ProjectAssistantBot)=>[
    bot.name,bot.appearance,bot.instructions.text,bot.agent,bot.permission_policy,bot.mode,
    bot.runtime_settings,bot.login_profile,bot.extensions,bot.fallback_agents,bot.fallback_steps,
    bot.notify,bot.work_review,replyInputPreference(bot),bot.background_threads,bot.manage_team,
    bot.computer_enabled??false,bot.computer_allowed_apps??[],botToolSelection(bot),
  ]
  return JSON.stringify(fields(a))===JSON.stringify(fields(b))
}

function canonical(value:unknown):string {
  if(Array.isArray(value))return "["+value.map(canonical).join(",")+"]"
  if(value&&typeof value==="object")return "{"+Object.keys(value).sort().filter(k=>(value as Record<string,unknown>)[k]!==undefined).map(k=>JSON.stringify(k)+":"+canonical((value as Record<string,unknown>)[k])).join(",")+"}"
  return JSON.stringify(value??null)
}

/** Whether every editable field a save attempted is what the source now holds. */
export function attemptedSettingsPersisted(attempted:W.ProjectAssistantEditSettings,bot:W.ProjectAssistantBot):boolean {
  const same=(a:unknown,b:unknown)=>canonical(a)===canonical(b)
  if(attempted.name!==bot.name||attempted.instructions!==bot.instructions.text||!same(attempted.appearance,bot.appearance))return false
  if(attempted.permission_policy!==undefined&&attempted.permission_policy!==bot.permission_policy)return false
  if((attempted.mode||"")!==(bot.mode||""))return false
  if(attempted.agent!==undefined&&attempted.agent!==bot.agent)return false
  if(attempted.runtime_settings!==undefined&&!same(attempted.runtime_settings,bot.runtime_settings??{model:"",options:{}}))return false
  if(attempted.notify!==undefined&&(attempted.notify==="off")!==(bot.notify==="off"))return false
  if(attempted.reply_input!==undefined&&attempted.reply_input!==replyInputPreference(bot))return false
  if(attempted.work_review!==undefined&&(attempted.work_review==="off")!==(bot.work_review==="off"))return false
  if(attempted.login_profile!==undefined&&(attempted.login_profile.id||"")!==(bot.login_profile??""))return false
  if(attempted.extensions!==undefined&&!same(attempted.extensions,bot.extensions??{skills:[],connectors:[]}))return false
  if(attempted.background_threads!==undefined&&attempted.background_threads!==(bot.background_threads??3))return false
  if(attempted.manage_team!==undefined&&attempted.manage_team!==(bot.manage_team??false))return false
  if(attempted.tools!==undefined&&!same(botToolSelection({tools:attempted.tools}),botToolSelection(bot)))return false
  if(!same({e:attempted.computer_enabled??bot.computer_enabled??false,a:attempted.computer_allowed_apps??bot.computer_allowed_apps??[]},{e:bot.computer_enabled??false,a:bot.computer_allowed_apps??[]}))return false
  if(attempted.fallback_agents!==undefined&&!same(attempted.fallback_agents,bot.fallback_agents??[]))return false
  if(attempted.fallback_steps!==undefined&&!same(attempted.fallback_steps,bot.fallback_steps??(bot.fallback_agents??[]).map(agent=>({agent}))))return false
  return true
}

function settingsFallbackPatch(
  original: W.ProjectAssistantBot, agent: W.ProjectAssistantAgent, defaultAgents: W.ProjectAssistantAgent[],
  steps: W.ProjectAssistantFallbackStep[], initialSteps: W.ProjectAssistantFallbackStep[],
  selectedProfiles: boolean, available: ReturnType<typeof useFallbackSource>,
) {
  if(!selectedProfiles)return fallbackEdit(agent===original.agent?original.fallback_agents:[],defaultAgents,available)
  if(agent===original.agent&&JSON.stringify(initialSteps)===JSON.stringify(steps))return {}
  return {fallback_steps:steps,...(steps.length===0?{fallback_agents:[]}: {})}
}

/** The outcome of reading the source after an unconfirmed save. */
export type SettingsCheck=""|"checking"|"confirmed"|"unchanged"|"diverged"|"failed"|"superseded"

type BotSettingsProps=Parameters<typeof BotSettingsForm>[0]

/** In the Bot's side panel, Cancel discards the draft and stays on the tab; the
 *  panel is closed by its own close button. A standalone editor closes on Cancel. */
export function BotSettings(props:BotSettingsProps) {
  const [round,setRound]=useState(0),holder=useRef<HTMLDivElement>(null)
  useEffect(()=>{if(round)holder.current?.querySelector<HTMLElement>("textarea,input")?.focus({preventScroll:true})},[round])
  if(!props.embedded)return <BotSettingsForm {...props}/>
  return <div ref={holder} className="pa-settings-draft"><BotSettingsForm key={round} {...props} onClose={()=>setRound(n=>n+1)}/></div>
}

/** One mounted editor owns the draft across the Details and Settings tabs. */
function BotSettingsForm({bot,onSave,onClose,w,enabled,reason="",rules,manage,data,workspace,teamAvailable=false,embedded=false,shown=true,onCheck,nameInput}:{bot:W.ProjectAssistantBot;onCheck?:()=>Promise<W.ProjectAssistantBot>;onSave:(settings:W.ProjectAssistantEditSettings,original:W.ProjectAssistantBot)=>Promise<void>;onClose:()=>void;w:Words;enabled:boolean;reason?:string;rules?:ReactNode;manage?:ReactNode;data?:ReactNode;workspace?:{project:string;machine:string};teamAvailable?:boolean;embedded?:boolean;shown?:boolean;nameInput?:RefObject<HTMLInputElement|null>}) {
  const [original,setOriginal]=useState(bot)
  // The exact values of the save whose outcome is unknown; reconciliation compares against these.
  const attempted=useRef<W.ProjectAssistantEditSettings|undefined>(undefined),[check,setCheck]=useState<SettingsCheck>("")
  const [name,setName]=useState(bot.name),[appearance,setAppearance]=useState(bot.appearance),[instructions,setInstructions]=useState(bot.instructions.text)
  const [busy,setBusy]=useState(false),[error,setError]=useState<{code:string;field?:string}>(),[unknown,setUnknown]=useState(false)
  const [approval,setApproval]=useState<{permission_policy:W.ProjectAssistantPermissionPolicy;mode?:string}>(bot.mode?{permission_policy:bot.permission_policy,mode:bot.mode}:{permission_policy:bot.permission_policy})
  const [originalSteps]=useState(()=>bot.fallback_steps??(bot.fallback_agents??[]).map(agent=>({agent})))
  const available=useFallbackSource(),source=useSettingsSource(),modern=source?.canMemorySettings?.()===true
  const [fallbacks,setFallbacks]=useState(bot.fallback_agents??[]),[fallbackSteps,setFallbackSteps]=useState<W.ProjectAssistantFallbackStep[]>(originalSteps)
  const [agent,setAgent]=useState(bot.agent),[runtime,setRuntime]=useState<W.ProjectAssistantRuntimeSettings>(bot.runtime_settings??{model:"",options:{}})
  const [backgroundThreads,setBackgroundThreads]=useState(bot.background_threads??3)
  const [replyInput,setReplyInput]=useState(replyInputPreference(bot))
  const replyInputChanged=replyInput!==replyInputPreference(original)
  const [workReview,setWorkReview]=useState(bot.work_review!=="off"),computer=useBotComputerDraft(original),tools=useBotToolsDraft(original)
  const sharedMemory=useSharedMemorySwitch(source,bot.key.bot_id)
  const [notify,setNotify]=useState(bot.notify!=="off"),[manageTeam,setManageTeam]=useState(bot.manage_team??false)
  const showTeamSetting=!(bot.lead&&source?.canLeadTeamDefault?.())
  const teamChanged=showTeamSetting&&manageTeam!==(original.manage_team??false)
  const [extensions,setExtensions]=useState<W.ProjectAssistantExtensionSelection>(bot.extensions??{skills:[],connectors:[]})
  const [loginProfile,setLoginProfile]=useState(bot.login_profile??""),[loginState,setLoginState]=useState("")
  const selectedFallbacks=source?.canFallbackProfiles?.()===true
  // As in Codync, the model list loads with the editor so the summary names the model in use:
  // the machine's model catalog for the models, this Bot's ACP answer for its other options.
  const discovery=useBotConfiguration(source,bot,agent,runtime.model,loginProfile,loginState,enabled),catalogs=useModelCatalog(source)
  const runtimeChanged=JSON.stringify(runtime)!==JSON.stringify(original.runtime_settings??{model:"",options:{}})
  const awaitingModel=runtimeChanged&&discovery.pending
  const validFallbacks=fallbacks.filter(step=>step!==agent)
  const validSteps=fallbackSteps.filter(step=>step.agent!==agent||(step.login_profile??"")!==loginProfile)
  const rebased=source?.canSettingsBase?.()===true
  const save=async(overwrite=false)=>{
    if(!enabled||busy||unknown||check==="diverged"||(check==="confirmed"&&!dirty)||awaitingModel||!name.trim())return
    setBusy(true);setError(undefined);setCheck("")
    const settings:W.ProjectAssistantEditSettings={name:name.trim(),appearance,instructions,expected_version:original.version,...approval,
        ...settingsFallbackPatch(original,agent,validFallbacks,validSteps,originalSteps,selectedFallbacks,available),
        ...(rebased?{base:settingsBase(original),...(overwrite?{overwrite_conflicts:true}:{})}:{}),
        ...(source?.canLoginProfiles?.()?{login_profile:{id:loginProfile},extensions}:{}),
        ...(modern?{agent,runtime_settings:runtime,notify:notify?"on" as const:"off" as const}:{}),
        ...replyInputPatch(original,replyInput),
        ...(workReview!==(original.work_review!=="off")?{work_review:workReview?"on" as const:"off" as const}:{}),
        ...(backgroundThreads!==(original.background_threads??3)?{background_threads:backgroundThreads}:{}),
        ...(teamChanged?{manage_team:manageTeam}:{}),...tools.patch,...computer.patch}
    try{await onSave(settings,original)}catch(e){
      const code=errorCode(e),field=(e as Partial<W.ProjectAssistantErrorResponse>|null)?.error?.field
      setError({code,field})
      if(code==="pa_outcome_unknown"){attempted.current=settings;setUnknown(true)}
    }
    finally{setBusy(false)}
  }
  // A read of the same source and fence decides; it never writes or replays the save.
  const checkSaved=async()=>{
    const intended=attempted.current
    if(!onCheck||!intended||!unknown||check==="checking")return
    setCheck("checking")
    let fresh:W.ProjectAssistantBot
    // An older answer than the source already observed keeps the draft locked until a fresh read decides.
    try{fresh=await onCheck()}catch(e){setCheck(errorCode(e)==="pa_stale_version"?"superseded":"failed");return}
    if(attemptedSettingsPersisted(intended,fresh)){setOriginal(fresh);setCheck("confirmed")}
    else setCheck(sameEditableSettings(original,fresh)?"unchanged":"diverged")
    attempted.current=undefined;setUnknown(false);setError(undefined)
  }
  const conflicts=settingsConflicts(error)
  // A refusal for a whole-Bot version (an older source, or activity that kept winning) offers the same two choices.
  const changedElsewhere=error?.code==="pa_stale_version"&&!unknown
  const [resolving,setResolving]=useState(false)
  // Each named field, or every field when the source named none, takes the newest saved value; other edits stay in the draft.
  const takeLatest=(fresh:W.ProjectAssistantBot,fields:string[])=>{
    const all=fields.length===0,has=(f:string)=>all||fields.includes(f)
    if(has("name"))setName(fresh.name)
    if(has("appearance"))setAppearance(fresh.appearance)
    if(has("instructions"))setInstructions(fresh.instructions.text)
    if(has("approval"))setApproval(fresh.mode?{permission_policy:fresh.permission_policy,mode:fresh.mode}:{permission_policy:fresh.permission_policy})
    if(has("agent"))setAgent(fresh.agent)
    if(has("runtime_settings")||has("agent"))setRuntime(fresh.runtime_settings??{model:"",options:{}})
    if(has("login_profile")||has("agent"))setLoginProfile(fresh.login_profile??"")
    if(has("extensions")||has("agent"))setExtensions(fresh.extensions??{skills:[],connectors:[]})
    if(has("fallbacks")||has("agent")){setFallbacks(fresh.fallback_agents??[]);setFallbackSteps(fresh.fallback_steps??(fresh.fallback_agents??[]).map(agent=>({agent})))}
    if(has("reply_input"))setReplyInput(replyInputPreference(fresh))
    if(has("notify"))setNotify(fresh.notify!=="off")
    if(has("background_threads"))setBackgroundThreads(fresh.background_threads??3)
    if(has("manage_team"))setManageTeam(fresh.manage_team??false)
  }
  const resolve=async(keepMine:boolean)=>{
    if(resolving||busy)return
    if(keepMine&&rebased){void save(true);return}
    if(!onCheck)return
    setResolving(true)
    try{
      const fresh=await onCheck()
      if(!keepMine)takeLatest(fresh,conflicts)
      setOriginal(fresh);setError(undefined)
    }catch(e){setError({code:errorCode(e),field:(e as Partial<W.ProjectAssistantErrorResponse>|null)?.error?.field})}
    finally{setResolving(false)}
  }
  const conflictLabel=(field:string)=>({name:w.name,appearance:w.appearance,instructions:w.instructions,agent:w.settingsAgentHeading,approval:w.policy,runtime_settings:w.model,login_profile:w.loginProfile,extensions:w.extensions,fallbacks:w.fallbacks,notify:w.botNotify,reply_input:w.botReplyInput,background_threads:w.backgroundConcurrency,manage_team:catalogWord("projectAssistants","teamManage")} as Record<string,string>)[field]??w.settings
  const conflictText=w.settingsSaveConflict.replace("{fields}",conflicts.length?conflicts.map(conflictLabel).join(w.settingsConflictSeparator):w.settings)
  const checkText=check==="confirmed"?w.settingsCheckConfirmed:check==="unchanged"?w.settingsCheckUnchanged:check==="diverged"?w.settingsCheckDiverged:check==="failed"?w.settingsCheckFailed:check==="superseded"?w.settingsCheckSuperseded:""
  const chooseAgent=(next:W.ProjectAssistantAgent)=>{
    setAgent(next);setLoginProfile("");setExtensions({skills:extensions.skills,connectors:[]})
    setRuntime({model:"",options:{}})
    setApproval({permission_policy:approval.permission_policy})
  }
  const dirty=[computer.changed,tools.changed].includes(true)||replyInputChanged||workReview!==(original.work_review!=="off")||backgroundThreads!==(original.background_threads??3)||name!==original.name||JSON.stringify(appearance)!==JSON.stringify(original.appearance)||instructions!==original.instructions.text||agent!==original.agent||runtimeChanged||JSON.stringify(approval)!==JSON.stringify(original.mode?{permission_policy:original.permission_policy,mode:original.mode}:{permission_policy:original.permission_policy})||JSON.stringify(fallbacks)!==JSON.stringify(original.fallback_agents??[])||JSON.stringify(fallbackSteps)!==JSON.stringify(originalSteps)||notify!==(original.notify!=="off")||teamChanged||loginProfile!==(original.login_profile??"")||JSON.stringify(extensions)!==JSON.stringify(original.extensions??{skills:[],connectors:[]})
  const agentChoices=availableAgents(agent,source)
  const chain=selectedFallbacks?validSteps.map(step=>step.agent):validFallbacks
  // Titled groups with one row per control; long lists open on demand.
  const switchRow=(title:string,hint:string,on:boolean,disabled:boolean,change:(on:boolean)=>void)=><div className="pa-settings-row">
    <div><strong>{title}</strong><small>{hint}</small></div>
    <button type="button" role="switch" className="pa-switch" aria-checked={on} aria-label={title} disabled={disabled} onClick={()=>change(!on)}><span/></button>
  </div>
  const savebar=<footer className="pa-toolbar pa-settings-savebar" hidden={embedded&&!dirty&&!busy&&!error&&!unknown&&!check}>
    {error&&<p className="pa-settings-save-error" role="alert">{unknown&&onCheck?w.settingsSaveUnknownCheck:changedElsewhere&&(rebased||onCheck)?conflictText:settingsSaveFailure(error,w,undefined,agent)}</p>}
    {changedElsewhere&&(rebased||onCheck)&&<div className="pa-settings-conflict-actions">
      <button type="button" className="pa-settings-save" disabled={busy||resolving||!enabled} onClick={()=>void resolve(true)}>{w.settingsConflictKeepMine}</button>
      {onCheck&&<button type="button" disabled={busy||resolving} aria-busy={resolving||undefined} onClick={()=>void resolve(false)}>{w.settingsConflictLoadLatest}</button>}
    </div>}
    {checkText&&<p className={check==="confirmed"?"pa-settings-check-result":"pa-settings-save-error"} role={check==="confirmed"?"status":"alert"}>{checkText}</p>}
    {unknown&&onCheck&&<button type="button" className="pa-settings-check-saved" disabled={check==="checking"} aria-busy={check==="checking"||undefined} onClick={()=>void checkSaved()}>{check==="checking"?w.settingsChecking:w.settingsCheckSaved}</button>}
    {embedded&&<small>{w.settingsDraftHint}</small>}
    <button type="button" disabled={busy} onClick={onClose}>{w.cancel}</button>{!embedded&&<h2>{w.settings}</h2>}<button type="button" className="pa-settings-save" disabled={!enabled||busy||unknown||check==="diverged"||check==="checking"||(check==="confirmed"&&!dirty)||awaitingModel||!name.trim()} aria-busy={busy||undefined} onClick={()=>void save()}>{busy?w.settingsSaving:w.save}</button>
  </footer>
  return <section className={`${embedded?"pa-embedded-form":"pa-form-panel"} pa-settings-editor`} role={embedded?undefined:"dialog"} aria-modal={embedded?undefined:true} aria-label={w.settings}>
    {!embedded&&savebar}
    <div className="pa-form-body">
      <fieldset disabled={!enabled||busy||unknown}>
        <SettingsGroup title={w.settingsInstructionsHeading} footer={w.nextIdle}>
          <label className="pa-settings-instructions">{w.instructions}<small>{w.settingsInstructionsHint}</small><textarea value={instructions} onChange={e=>setInstructions(e.target.value)} rows={4}/></label>
        </SettingsGroup>
        <SettingsGroup title={w.settingsAgentHeading}>
          <AgentModelPicker agent={agent} agents={agentChoices} onAgent={chooseAgent} agentEditable={modern} discovery={discovery} models={catalogs.get(agent)} modelsRetry={catalogs.retry} editable={enabled} reason={reason} value={runtime} onChange={setRuntime} w={w}/>
          {runtime.model.startsWith("openrouter-")?null:agent==="grok"||agent==="antigravity"?<p className="pa-approval-detail">{agent==="grok"?w.grokUsesExistingLogin:w.geminiUsesExistingLogin}</p>:<LoginProfiles compact source={source} bot={bot} agent={agent} value={loginProfile} onChange={setLoginProfile} onStatusChange={setLoginState} w={w}/>}
          <SettingsDisclosure title={w.fallbacks} summary={chain.length?chain.map(agentName).join(" → "):w.settingsNoFallbacks}>
            {selectedFallbacks?<SelectedFallbackSettings bot={{...bot,agent,login_profile:loginProfile}} steps={validSteps} onChange={setFallbackSteps} mode={approval.mode} w={w}/>:<FallbackSettings bot={{...bot,agent}} agents={validFallbacks} onChange={setFallbacks} available={available} mode={approval.mode} w={w}/>}
          </SettingsDisclosure>
        </SettingsGroup>
        <SettingsGroup title={w.settingsIdentity}>
          <label className="pa-settings-field">{w.name}<input ref={nameInput} aria-label={w.name} value={name} onChange={e=>setName(e.target.value)}/></label>
          <AppearancePicker value={appearance} onChange={setAppearance} w={w}/>
        </SettingsGroup>
        {workspace&&<SettingsGroup title={w.workspace}>
          <div className="pa-settings-value"><span>{w.workspace}</span><strong>{workspace.project||w.unnamedProject}</strong></div>
          <div className="pa-settings-value"><span>{w.machine}</span><strong>{workspace.machine||w.thisMachine}</strong></div>
        </SettingsGroup>}
        <SettingsGroup title={w.settingsAccess}>
          {source?.canReplyInput?.()&&switchRow(w.botReplyInput,w.botReplyInputHint,replyInput==="steer",false,on=>setReplyInput(on?"steer":"queue"))}
          {switchRow(w.botNotify,w.botNotifyHint,notify,!modern,setNotify)}
          {switchRow(w.botWorkReview,w.botWorkReviewHint,workReview,false,setWorkReview)}
          {sharedMemory.available&&switchRow(catalogWord("botsSettings","useShared"),catalogWord("botsSettings","useSharedHint"),sharedMemory.use,false,sharedMemory.set)}
          {bot.background_threads!==undefined&&<PaSelect label={w.backgroundConcurrency} value={String(backgroundThreads)}
            onChange={value=>setBackgroundThreads(Number(value))} options={[1,2,3,4,5,6].map(n=>({value:String(n),label:String(n)}))}/>}
          <ApprovalSelect agent={agent} policy={approval.permission_policy} mode={approval.mode} w={w} onChange={id=>setApproval(withApproval(id))}/>
          <BotComputerSettings {...computer.props}/>
          {showTeamSetting&&switchRow(catalogWord("projectAssistants","teamManage"),!teamAvailable?capabilityHint(source,catalogWord("projectAssistants","teamUnavailable"),w):catalogWord("projectAssistants","teamManageHint"),manageTeam,!teamAvailable,setManageTeam)}
        </SettingsGroup>
        <BotToolsSettings draft={tools} w={w}/>
        <SettingsGroup>
          <SettingsDisclosure title={w.extensions}>
            <ExtensionSettings bare source={source} bot={{...bot,agent}} value={extensions} onChange={setExtensions} w={w}/>
          </SettingsDisclosure>
        </SettingsGroup>
      </fieldset>
      {shown&&original.computer_enabled&&<BotComputerPanelEntry machineID={bot.key.machine_id} source={source}/>}
      {source&&source.canNetworkSettings?.()===true&&<SettingsGroup title={w.settingsNetwork}><NetworkSettingsPanel bare source={source} bot={bot} enabled={enabled&&!busy&&!unknown} w={w}/></SettingsGroup>}
      {rules&&<SettingsGroup>
        <SettingsDisclosure title={w.settingsRules}>{rules}</SettingsDisclosure>
      </SettingsGroup>}
      {data&&<SettingsGroup>{data}</SettingsGroup>}
      {manage&&<SettingsGroup title={w.manageTitle}>{manage}</SettingsGroup>}
      {!enabled&&reason&&<p role="status" className="pa-warning">{w.cannotEdit}: {reason}</p>}
    </div>
    {embedded&&savebar}
  </section>
}

/** One titled settings group: the title above an outlined card whose rows are separated by hairlines. */
function SettingsGroup({title,footer,children}:{title?:string;footer?:string;children:ReactNode}) {
  return <section className="pa-settings-group" aria-label={title}>
    {title&&<h3>{title}</h3>}
    <div className="pa-settings-card">{children}</div>
    {footer&&<p className="pa-settings-footer">{footer}</p>}
  </section>
}

function availableAgents(agent:W.ProjectAssistantAgent,source:ReturnType<typeof useSettingsSource>):W.ProjectAssistantAgent[]{
  return ["claude","codex",...(agent==="grok"||source?.canGrok?.()?["grok" as const]:[]),...(agent==="antigravity"||source?.canGemini?.()?["antigravity" as const]:[])]
}

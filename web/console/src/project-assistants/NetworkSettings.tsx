import {useEffect,useRef,useState} from "react"
import {words,type Words} from "./words"
import "./network-settings.css"

export interface NetworkPreference {
 scope:{account_id:string;key:{machine_id:string;bot_id:string};project:{machine_id:string;project_id:string;canonical_id:string;kind:string}}
 revision:number
 offered_to_network:boolean
 reachable_by_assistants:boolean
}
export interface NetworkCapability {state:string;reason?:string}
export interface NetworkSettingsView {settings:NetworkPreference;capabilities:{peer:NetworkCapability;assistants:NetworkCapability}}
export interface NetworkSettingsPatch {offered_to_network?:boolean;reachable_by_assistants?:boolean}
export interface NetworkCloudLogin {phase:string;user_code?:string;verification_url?:string}

/** What the person can do from this card. The source still refuses an enable until the rail is ready. */
export function networkSetupAction(capability:NetworkCapability):""|"connect"|"enable"|"recheck"{
 switch(capability.reason){
  case "bot_cloud_disabled":return "enable"
  case "bot_cloud_unconfigured":
  case "network_not_configured":
  case "bot_cloud_identity":
  case "bot_cloud_identity_changed":
  case "bot_cloud_key":
  case "bot_cloud_key_changed":return "connect"
  case "bot_cloud_connecting":return "recheck"
  default:return capability.state==="setup_required"?"connect":capability.state==="ready"?"":"recheck"
 }
}
function networkSetupText(w:Words,capability:NetworkCapability){
 switch(capability.reason){
  case "bot_cloud_disabled":return w.networkCloudOff
  case "bot_cloud_unconfigured":
  case "network_not_configured":
  case "bot_cloud_identity":
  case "bot_cloud_identity_changed":
  case "bot_cloud_key":
  case "bot_cloud_key_changed":return w.networkCloudAccount
  case "bot_cloud_connecting":return w.networkCloudConnecting
  default:return capability.state==="setup_required"?w.networkSetup:w.networkUnavailable
 }
}

/** Only a source with current authenticated infrastructure offers a switch. */
export function NetworkSettings({value,readOnly,language="en",onSave,onSetup,setupBusy=false,setupNote="",cloudLogin,bare=false}:{bare?:boolean;value:NetworkSettingsView;readOnly:boolean;language?:string;onSave:(patch:NetworkSettingsPatch)=>Promise<NetworkSettingsView>;onSetup?:(action:""|"connect"|"enable"|"recheck")=>void;setupBusy?:boolean;setupNote?:string;cloudLogin?:NetworkCloudLogin|null}){
 const w=words(language),[current,setCurrent]=useState(value),[busy,setBusy]=useState(false),[status,setStatus]=useState<"saved"|"error"|"">("")
 const generation=useRef(0),scope=JSON.stringify(value.settings.scope)
 useEffect(()=>{generation.current++;setCurrent(value);setBusy(false);setStatus("");return()=>{generation.current++}},[value,scope])
 const save=async(patch:NetworkSettingsPatch)=>{
  const n=generation.current;setBusy(true);setStatus("")
  try{const next=await onSave(patch);if(n===generation.current){setCurrent(next);setStatus("saved")}}
  catch{if(n===generation.current)setStatus("error")}
  finally{if(n===generation.current)setBusy(false)}
 }
 const peer=current.capabilities.peer,assistants=current.capabilities.assistants
 const action=peer.state==="ready"?"":networkSetupAction(peer)
 const actionLabel=action==="enable"?w.networkCloudEnable:action==="connect"?w.networkCloudConnect:action==="recheck"?w.networkCloudRecheck:""
 const row=(kind:"peer"|"assistants",title:string,hint:string,on:boolean,key:keyof NetworkSettingsPatch)=>{
  const capability=current.capabilities[kind]
  return <div className="pa-network-row pa-settings-row"><div><strong>{title}</strong><small>{hint}</small>{on&&capability.state!=="ready"&&<p role="status">{w.networkSavedInactive}</p>}</div>{capability.state==="ready"&&<button type="button" role="switch" className="pa-switch" aria-label={title} aria-checked={on} disabled={readOnly||busy||status==="error"} onClick={()=>void save({[key]:!on})}><span/></button>}</div>
 }
 return <section className="pa-network-settings" aria-label={w.networkTitle}>{!bare&&<h3>{w.networkTitle}</h3>}<p className="pa-settings-note">{w.networkHint}</p>{row("peer",w.networkPeer,w.networkPeerHint,current.settings.offered_to_network,"offered_to_network")}{row("assistants",w.networkAssistants,w.networkAssistantsHint,current.settings.reachable_by_assistants,"reachable_by_assistants")}{peer.state!=="ready"&&<div className="pa-network-setup"><p className="pa-settings-note" role="status">{networkSetupText(w,peer)}</p>{cloudLogin?.phase==="waiting"&&cloudLogin.user_code&&<p className="pa-settings-note" role="status">{w.networkCloudWaiting.replace("{code}",cloudLogin.user_code)}{cloudLogin.verification_url&&<> <a href={cloudLogin.verification_url} target="_blank" rel="noopener noreferrer">{w.networkCloudOpen}</a></>}</p>}{actionLabel&&cloudLogin?.phase!=="waiting"&&<button type="button" disabled={readOnly||busy||setupBusy} onClick={()=>onSetup?.(action)}>{actionLabel}</button>}{setupNote&&<p className="pa-settings-note" role="status">{setupNote}</p>}</div>}{assistants.state!=="ready"&&<p className="pa-settings-note" role="status">{w.networkAssistantMissing}</p>}{busy&&<p role="status">{w.networkSaving}</p>}{status==="saved"&&<p role="status">{w.networkSaved}</p>}{status==="error"&&<p role="alert">{w.networkSaveFailed}</p>}</section>
}

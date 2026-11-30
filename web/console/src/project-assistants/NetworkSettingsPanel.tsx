import {useEffect,useRef,useState} from "react"
import type * as W from "@clawdline/contract"
import {RefusalError} from "@clawdline/core"
import {currentCatalogTag} from "../catalog"
import {MACHINE_ONLY,readCloudLogin,readCloudStatus,setCloudEnabled,startCloudLogin,type CloudLogin} from "../pages/settings/cloud"
import {command,errorCode,type SourceClient} from "./client"
import {NetworkSettings,networkSetupAction} from "./NetworkSettings"
import type {Words} from "./words"
import {identityOf,useRead} from "../reads/hooks.js"

const networkReadKey=(source:SourceClient,bot:W.ProjectAssistantBot,supported:boolean)=>
 supported&&source.networkSettings?JSON.stringify([identityOf(source),bot.key.machine_id,bot.key.bot_id,bot.conversation_id]):null
const readNetwork=(source:SourceClient,bot:W.ProjectAssistantBot,signal:AbortSignal)=>
 source.networkSettings!(bot.key,bot.conversation_id,signal).then(answer=>answer.network)

/** Each read and save stays on the source captured by the settings dialog. */
export function NetworkSettingsPanel({source,bot,enabled,w,bare=false}:{bare?:boolean;source:SourceClient;bot:W.ProjectAssistantBot;enabled:boolean;w:Words}){
 const supported=source.canNetworkSettings?.()===true
 const key=networkReadKey(source,bot,supported),epoch=useRef(key);epoch.current=key
 const read=useRead(key,signal=>readNetwork(source,bot,signal)),view=read.data??null
 const error=read.status==="failed"?errorCode(read.error):""
 const [setupBusy,setSetupBusy]=useState(false),[setupNote,setSetupNote]=useState(""),[cloudLogin,setCloudLogin]=useState<CloudLogin|null>(null)
 const setupEpoch=useRef(0),refresh=useRef(read.refresh);refresh.current=read.refresh
 useEffect(()=>{
  if(cloudLogin?.phase!=="waiting")return
  const epoch=setupEpoch.current
  const timer=setInterval(()=>{
   void readCloudLogin().then(async login=>{
    if(epoch!==setupEpoch.current)return
    setCloudLogin(login)
    if(login.phase==="complete"){await setCloudEnabled(true).catch(()=>undefined);if(epoch===setupEpoch.current)void refresh.current()}
    if(login.phase==="failed")setSetupNote(w.networkCloudFailed)
   }).catch(()=>undefined)
  },2000)
  return ()=>clearInterval(timer)
 },[cloudLogin?.phase,w.networkCloudFailed])
 const setup=async(action:""|"connect"|"enable"|"recheck")=>{
  const epoch=++setupEpoch.current
  setSetupBusy(true);setSetupNote("")
  try{
   if(action==="recheck"){await read.refresh();return}
   const status=await readCloudStatus()
   if(epoch!==setupEpoch.current)return
   if(status===MACHINE_ONLY||status==null){setSetupNote(w.networkCloudMachine);return}
   if(!status.configured||status.last_error_kind==="not_signed_in"||status.last_error_kind==="device_not_approved"){
    const login=await startCloudLogin(status.last_error_kind==="device_not_approved")
    if(epoch===setupEpoch.current)setCloudLogin(login)
    return
   }
   if(!status.enabled)await setCloudEnabled(true)
   if(epoch===setupEpoch.current)await read.refresh()
  }catch(caught){
   if(epoch!==setupEpoch.current)return
   setSetupNote(caught instanceof RefusalError&&caught.status===403?w.networkCloudMachine:w.networkCloudFailed)
  }finally{if(epoch===setupEpoch.current)setSetupBusy(false)}
 }
 if(!supported)return null
 if(error)return <p role="status">{w.networkUnavailable} ({error})</p>
 if(!view)return <p role="status">{w.loading}</p>
 const suggested=networkSetupAction(view.capabilities.peer)
 return <NetworkSettings bare={bare} value={view} readOnly={!enabled} language={currentCatalogTag()} setupBusy={setupBusy} setupNote={setupNote} cloudLogin={cloudLogin} onSetup={action=>void setup(action||suggested)} onSave={async patch=>{
  const n=epoch.current
  const response=await source.saveNetworkSettings!({command:command(bot.key,"network-settings"),fence:view.fence,expected_version:view.bot_version,expected_revision:view.settings.revision,patch:{...(patch.offered_to_network!==undefined?{offered_to_network:{enabled:patch.offered_to_network}}:{}),...(patch.reachable_by_assistants!==undefined?{reachable_by_assistants:{enabled:patch.reachable_by_assistants}}:{})}},new AbortController().signal)
  if(n!==epoch.current)throw Error("network_source_changed")
  read.replace(response.network);return response.network
 }}/>
}

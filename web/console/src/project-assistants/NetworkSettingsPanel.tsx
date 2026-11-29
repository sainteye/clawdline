import {useRef} from "react"
import type * as W from "@clawdline/contract"
import {currentCatalogTag} from "../catalog"
import {command,errorCode,type SourceClient} from "./client"
import {NetworkSettings} from "./NetworkSettings"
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
 if(!supported)return null
 if(error)return <p role="status">{w.networkUnavailable} ({error})</p>
 if(!view)return <p role="status">{w.loading}</p>
 return <NetworkSettings bare={bare} value={view} readOnly={!enabled} language={currentCatalogTag()} onSave={async patch=>{
  const n=epoch.current
  const response=await source.saveNetworkSettings!({command:command(bot.key,"network-settings"),fence:view.fence,expected_version:view.bot_version,expected_revision:view.settings.revision,patch:{...(patch.offered_to_network!==undefined?{offered_to_network:{enabled:patch.offered_to_network}}:{}),...(patch.reachable_by_assistants!==undefined?{reachable_by_assistants:{enabled:patch.reachable_by_assistants}}:{})}},new AbortController().signal)
  if(n!==epoch.current)throw Error("network_source_changed")
  read.replace(response.network);return response.network
 }}/>
}

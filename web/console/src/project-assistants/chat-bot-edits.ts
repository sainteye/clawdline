import { useState, type RefObject } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { authorized, command, errorCode, failure } from "./client"
import { sameEditableSettings } from "./BotSettings"
import { modelEdit } from "./ChatModel"
import { toast } from "../overlays/toast"
import type { ChatMutate } from "./chat-outcome"
import type { Words } from "./words"

export interface BotEditsInput {
  source: SourceClient
  botKey: W.ProjectAssistantBotKey
  mutate: ChatMutate
  valid: () => boolean
  headRef: RefObject<W.ProjectAssistantReadViewHead | null>
  /** Shows a Bot the source returned in this chat. */
  adoptBot: (bot:W.ProjectAssistantBot)=>void
  onBotChanged: (bot:W.ProjectAssistantBot)=>void
  /** The settings editor saved; it closes and starts again from the saved Bot. */
  onSaved: ()=>void
  w: Words
}

/** Saving a Bot's settings or model, and reading back what a save left. */
export function useBotEdits({source,botKey,mutate,valid,headRef,adoptBot,onBotChanged,onSaved,w}:BotEditsInput) {
  const editBot=async(settings:W.ProjectAssistantEditSettings,original?:W.ProjectAssistantBot)=>{
    const result=await mutate(({bot:fresh},signal)=>{
      // A save that names its base is rebased by the source, field by field.
      if(original&&!settings.base&&fresh.version!==original.version){
        if(!sameEditableSettings(original,fresh))throw failure("pa_stale_version")
        settings={...settings,expected_version:fresh.version}
      }
      return source.edit({command:command(botKey,"edit"),settings},signal)
    })
    if(!valid())throw failure("pa_outcome_unknown")
    adoptBot(result.bot)
    onBotChanged(result.bot)
  }
  const saveSettings=async(settings:W.ProjectAssistantEditSettings,original:W.ProjectAssistantBot)=>{
    try{await editBot(settings,original)}catch(e){
      // The editor shows an unknown outcome inline with its own check action; a toast would contradict a later check.
      if(valid()&&errorCode(e)!=="pa_outcome_unknown")toast(w.settingsSaveFailed,true)
      throw e
    }
    onSaved()
    toast(w.settingsSaved)
  }
  // Reconciliation reads the Bot through the same authorized, epoch- and fence-checked preflight as a write.
  const checkSettings=async()=>{
    const fresh=await mutate(async({bot},_,page)=>{
      // A snapshot answered after a newer head was observed describes an older source; it neither confirms nor reverts.
      const seen=headRef.current
      if(!seen||page.head.event_frontier<seen.event_frontier||page.head.bot_version<seen.bot_version||bot.version<seen.bot_version)throw failure("pa_stale_version")
      return bot
    })
    if(!valid())throw failure("pa_read_only")
    adoptBot(fresh)
    onBotChanged(fresh)
    return fresh
  }
  const saveModel=(original:W.ProjectAssistantBot,model:string,overwrite=false)=>editBot(modelEdit(original,model,source.canSettingsBase?.()===true,overwrite),original)
  return {editBot,saveSettings,checkSettings,saveModel}
}

/** Downloads the Bot's export as a JSON file; `reads` holds the request so leaving the chat aborts it. */
export function useBotExport(source:SourceClient,current:()=>readonly SourceClient[],botKey:W.ProjectAssistantBotKey,valid:()=>boolean,reads:RefObject<Set<AbortController>>) {
  const [exporting,setExporting]=useState(false)
  const [exportError,setExportError]=useState("")
  const exportBot=async()=>{
    const control=new AbortController()
    reads.current.add(control);setExporting(true);setExportError("")
    try{
      const value=await authorized(source,current,s=>source.export(botKey,s),control.signal)
      if(!valid()||control.signal.aborted)return
      const url=URL.createObjectURL(new Blob([JSON.stringify(value,null,2)],{type:"application/json"}))
      const link=document.createElement("a")
      link.href=url;link.download="bot-export.json";link.click();URL.revokeObjectURL(url)
    }catch(error){if(valid()&&!control.signal.aborted)setExportError(errorCode(error))}
    finally{reads.current.delete(control);if(valid())setExporting(false)}
  }
  return {exporting,exportError,exportBot}
}

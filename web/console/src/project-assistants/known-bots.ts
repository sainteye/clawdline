import { useMemo, useRef } from "react"
import type * as W from "@clawdline/contract"
import { botIdentity } from "./view-state.ts"

type Seen = Map<string, {revision:string;item:W.ProjectAssistantBotSummary}>

/**
 * Every Bot this view has seen on each source's current authorization, newest
 * summary first. A source read through Cloud filters its roster pages by the
 * typed name, so while a query is typed the loaded rows lack the Bots whose
 * chats matched; chat results and the chat they open look Bots up here.
 */
export function knownBots(seen:Seen,items:readonly W.ProjectAssistantBotSummary[],cached:Readonly<Record<string,{revision:string;items:readonly W.ProjectAssistantBotSummary[]}>>|undefined,
  sources:readonly {machineID:string;authorizationRevision:string}[]):W.ProjectAssistantBotSummary[] {
  const revisions=new Map(sources.map(source=>[source.machineID,source.authorizationRevision]))
  for(const [machine,row] of Object.entries(cached??{})){
    if(row.revision!==revisions.get(machine))continue
    for(const item of row.items){const id=botIdentity(item.bot.key);if(!seen.has(id))seen.set(id,{revision:row.revision,item})}
  }
  for(const item of items){
    const revision=revisions.get(item.bot.key.machine_id)
    if(revision!==undefined)seen.set(botIdentity(item.bot.key),{revision,item})
  }
  for(const [id,entry] of seen)if(entry.revision!==revisions.get(entry.item.bot.key.machine_id))seen.delete(id)
  const loaded=new Set(items.map(item=>botIdentity(item.bot.key)))
  return [...items,...[...seen].filter(([id])=>!loaded.has(id)).map(([,entry])=>entry.item)]
}

/** The loaded rows, or while a query is typed, every Bot seen (knownBots). */
export function useKnownBots(items:readonly W.ProjectAssistantBotSummary[],cached:Parameters<typeof knownBots>[2],
  sources:Parameters<typeof knownBots>[3],searching:boolean):readonly W.ProjectAssistantBotSummary[] {
  const seen=useRef<Seen>(new Map())
  const known=useMemo(()=>knownBots(seen.current,items,cached,sources),[items,cached,sources])
  return searching?known:items
}

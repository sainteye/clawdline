import { useMemo, useRef } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { errorCode } from "./client"
import { useRead } from "../reads/hooks"
import { MESSAGE_SEARCH_DELAY_MS, mergeMessageSearch, searchableQuery, settledQuery, type MessageSearchAnswer } from "./message-search"

interface RawSearch extends Pick<MessageSearchAnswer,"unsupported"|"failed"> {answers:{machineID:string;response:W.ProjectAssistantMessageSearchResponse}[]}

async function searchSources(sources:readonly SourceClient[],query:string,signal:AbortSignal):Promise<RawSearch> {
  const unsupported:string[]=[],failed:RawSearch["failed"]=[]
  const answers=await Promise.all(sources.map(async source=>{
    if(!source.canMessageSearch?.()||!source.messageSearch){unsupported.push(source.machineID);return null}
    try{return {machineID:source.machineID,response:await source.messageSearch(query,undefined,signal)}}
    catch(error){
      if(signal.aborted)throw error
      failed.push({machineID:source.machineID,code:errorCode(error)})
      return null
    }
  }))
  return {answers:answers.filter(answer=>answer!==null),unsupported,failed}
}

/** The typed query without its half-typed Zhuyin: the previous settled query while composing. */
export function useSettledQuery(typed:string):string {
  const last=useRef("")
  last.current=settledQuery(last.current,typed)
  return last.current
}

/**
 * Searches every source's chats for the roster's query, after typing pauses.
 * The answers are joined with the roster as it is now, so a Bot that loads
 * after the answer still appears.
 */
export function useMessageSearch(sources:readonly SourceClient[],query:string,items:readonly W.ProjectAssistantBotSummary[]):{status:"idle"|"loading"|"ready"|"failed";answer?:MessageSearchAnswer} {
  const text=searchableQuery(query)
  const key=text&&sources.length?JSON.stringify([text,sources.map(s=>[s.machineID,s.authorizationRevision])]):null
  const read=useRead<RawSearch>(key,signal=>searchSources(sources,text??"",signal),{delayMs:MESSAGE_SEARCH_DELAY_MS})
  const answer=useMemo(()=>read.data?{...mergeMessageSearch(read.data.answers,items),unsupported:read.data.unsupported,failed:read.data.failed}:undefined,[read.data,items])
  if(!key)return {status:"idle"}
  return {status:read.status==="ready"?"ready":read.status==="failed"?"failed":"loading",answer:read.status==="ready"?answer:undefined}
}

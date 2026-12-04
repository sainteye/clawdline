import {useCallback,useEffect,useRef,useState} from "react"
import type {ProjectAssistantBotKey} from "@clawdline/contract"
import {authorized,type SourceClient} from "./client"
import {identityOf,useRead} from "../reads/hooks"
import type {DiscoveryPage,DiscoveryQuery} from "./discovery-model"

export type DiscoveryRead = <T>(q:DiscoveryQuery,signal:AbortSignal)=>Promise<T>

export function useDiscoveryRead(source:SourceClient,current:()=>readonly SourceClient[],key:ProjectAssistantBotKey):DiscoveryRead {
  const {bot_id,machine_id}=key
  return useCallback(<T>(query:DiscoveryQuery,signal:AbortSignal)=>
    authorized(source,current,live=>source.discoverySource!.discovery!<T>({bot_id,machine_id},query,live),signal),[source,current,machine_id,bot_id])
}

// The previously opened depth is part of refreshing the same query. Reread
// each cursor from the fresh response because a judgment can move its boundary.
async function readDiscoveryPages<T extends {id:string}>(read:DiscoveryRead,q:DiscoveryQuery,pages:number,signal:AbortSignal) {
  let page=await read<DiscoveryPage<T>>(q,signal)
  const items=new Map(page.items.map(item=>[item.id,item]))
  let loaded=1
  for(;loaded<pages&&page.next;loaded++){
    page=await read<DiscoveryPage<T>>(nextDiscoveryPage(q,page.next),signal)
    for(const item of page.items)items.set(item.id,item)
  }
  return {items:[...items.values()],next:page.next,pages:loaded}
}

function nextDiscoveryPage(q:DiscoveryQuery,next:number|string):DiscoveryQuery {
  return typeof next==="string"?{...q,cursor:next}:{...q,offset:next}
}

export function useDiscoveryPage<T extends {id:string}>(read:DiscoveryRead,q:DiscoveryQuery,revision:number,active=true) {
  // A new revision rereads the same query: its rows stay on screen until the
  // answer replaces them. A different query never shows the previous rows.
  const query=JSON.stringify([identityOf(read),q])
  const key=active?JSON.stringify([query,revision]):null
  const depth=useRef({query,pages:1})
  const result=useRead(key,async signal=>({
    query,...await readDiscoveryPages<T>(read,q,depth.current.query===query?depth.current.pages:1,signal),
  }),{keep:true})
  const data=result.data?.query===query?result.data:undefined
  const control=useRef<AbortController|null>(null)
  const [pending,setPending]=useState<string|null>(null)
  const [nextError,setNextError]=useState<string|null>(null)
  useEffect(()=>()=>control.current?.abort(),[key])
  const more=async()=>{
    const offset=data?.next
    if(!key||!offset||control.current&&!control.current.signal.aborted)return
    const next=new AbortController()
    control.current=next
    setPending(key);setNextError(null)
    try{
      const page=await read<DiscoveryPage<T>>(nextDiscoveryPage(q,offset),next.signal)
      if(next.signal.aborted)return
      result.replace(old=>{
        const merged=new Map(old?.query===query?old.items.map(item=>[item.id,item]):[])
        for(const item of page.items)merged.set(item.id,item)
        const pages=(old?.query===query?old.pages:1)+1
        return {query,items:[...merged.values()],next:page.next,pages}
      })
    }catch{
      if(!next.signal.aborted)setNextError(key)
    }finally{
      if(!next.signal.aborted)setPending(null)
      if(control.current===next)control.current=null
    }
  }
  if(data)depth.current={query,pages:data.pages}
  else if(depth.current.query!==query)depth.current={query,pages:1}
  const loading=result.status==="loading"
  return {items:data?.items??[],loaded:!!data,initial:loading&&!data,
    busy:loading&&!data||pending!==null&&pending===key,
    error:result.status==="failed"||nextError!==null&&nextError===key,hasMore:!!data?.next,next:more,
    refresh:result.refresh,retry:()=>{if(nextError===key)void more();else void result.refresh()}}
}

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

export function useDiscoveryPage<T extends {id:string}>(read:DiscoveryRead,q:DiscoveryQuery,revision:number,active=true) {
  // A new revision rereads the same query: its rows stay on screen until the
  // answer replaces them. A different query never shows the previous rows.
  const query=JSON.stringify([identityOf(read),q])
  const key=active?JSON.stringify([query,revision]):null
  const result=useRead(key,async signal=>({query,...await read<DiscoveryPage<T>>(q,signal)}),{keep:true})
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
      const page=await read<DiscoveryPage<T>>(typeof offset==="string"?{...q,cursor:offset}:{...q,offset},next.signal)
      if(next.signal.aborted)return
      result.replace(old=>{
        const merged=new Map(old?.query===query?old.items.map(item=>[item.id,item]):[])
        for(const item of page.items)merged.set(item.id,item)
        return {query,items:[...merged.values()],next:page.next}
      })
    }catch{
      if(!next.signal.aborted)setNextError(key)
    }finally{
      if(!next.signal.aborted)setPending(null)
      if(control.current===next)control.current=null
    }
  }
  const loading=result.status==="loading"
  return {items:data?.items??[],loaded:!!data,initial:loading&&!data,
    busy:loading&&!data||pending!==null&&pending===key,
    error:result.status==="failed"||nextError!==null&&nextError===key,hasMore:!!data?.next,next:more,
    retry:()=>{if(nextError===key)void more();else void result.refresh()}}
}

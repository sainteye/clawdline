import { useCallback, useEffect, useRef, useState } from "react"
import { requestKey, SupportFailure, SUPPORT_UI_LIMITS } from "../support/api.js"
import { identityOf, useEvery, useRead } from "../reads/hooks.js"
export type CommunityCall = <T>(path:string,method?:string,body?:unknown,key?:string)=>Promise<T>
const readFailure=(e:unknown)=>e instanceof SupportFailure?e.code:"community_unavailable"
/** One path, read again on a pace and on focus; a failed refresh keeps the last answer, a new path or client starts empty. */
export function useCommunityRead<T>(path:string|null,call:CommunityCall) {
  const read=useRead<T>(path?path+"|"+identityOf(call):null,()=>call<T>(path!))
  // The pace and the focus listener call these from earlier renders.
  const latest=useRef(read)
  latest.current=read
  const refresh=useCallback(()=>latest.current.refresh(),[])
  const replace=useCallback((data:T)=>latest.current.replace(data),[])
  useEvery(SUPPORT_UI_LIMITS.refreshMs,refresh)
  useEffect(()=>{
    const update=()=>{if(!document.hidden)refresh()}
    window.addEventListener("focus",update)
    return()=>window.removeEventListener("focus",update)
  },[path,refresh])
  return {data:read.data??null,error:read.status==="failed"&&!read.reading?readFailure(read.error):null,loading:!!path&&(read.status==="loading"||read.reading),refresh,replace}
}
type Pending={path:string;body:unknown;key:string}
export function useCommunityMutation(call:CommunityCall,scope:string) {
  const storageKey="clawdline-community-pending:"+scope
  const [pending,setPending]=useState<Pending|null>(()=>{try{const p=JSON.parse(sessionStorage.getItem(storageKey)??"null");return p&&typeof p.path==="string"&&/^\/(su\/)?v1\/community\/topics(?:\/|$)/.test(p.path)&&typeof p.key==="string"?p:null}catch{return null}})
  const [busy,setBusy]=useState(false),[error,setError]=useState<string|null>(pending?"community_outcome_unknown":null)
  const lock=useRef(false),mounted=useRef(true)
  useEffect(()=>{mounted.current=true;return()=>{mounted.current=false}},[])
  useEffect(()=>{
    try{const p=JSON.parse(sessionStorage.getItem(storageKey)??"null");const value=p&&typeof p.path==="string"&&/^\/(su\/)?v1\/community\/topics(?:\/|$)/.test(p.path)&&typeof p.key==="string"?p:null;setPending(value);setError(value?"community_outcome_unknown":null)}catch{setPending(null)}
  },[storageKey])
  const save=(p:Pending|null)=>{setPending(p);try{if(p)sessionStorage.setItem(storageKey,JSON.stringify(p));else sessionStorage.removeItem(storageKey)}catch{}}
  const run=async<T,>(path:string,body:unknown,done:(value:T)=>void)=>{
    if(lock.current)return
    const input=pending??{path,body,key:requestKey()}
    lock.current=true;save(input);setBusy(true);setError(null)
    try{
      const value=await call<T>(input.path,"POST",input.body,input.key)
      // Clear a committed request even when navigation unmounted its form.
      try{sessionStorage.removeItem(storageKey)}catch{}
      if(mounted.current){setPending(null);done(value)}
    }catch(e){
      if(mounted.current){if(e instanceof SupportFailure&&e.definite)save(null);setError(e instanceof SupportFailure&&e.definite?e.code:"community_outcome_unknown")}
    }finally{lock.current=false;if(mounted.current)setBusy(false)}
  }
  return{run,busy,error,uncertain:!!pending,locked:busy||!!pending}
}

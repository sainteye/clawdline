import type * as W from "@clawdline/contract"
import type {ArtifactAssetMeta,SourceClient} from "./client"

export type CachedOutput={output:W.ProjectAssistantOutput;blob:Blob}
export type CachedArtifactView={output:W.ProjectAssistantOutput;html:string;assets:ArtifactAssetMeta[]}
export type CachedArtifactAsset={bytes:Uint8Array<ArrayBuffer>;mediaType:string;variant:"preview"|"full"}

class ByteLRU<V> {
  private readonly limit:number
  private readonly entries=new Map<string,{value:V;bytes:number}>()
  private held=0
  constructor(limit:number){this.limit=limit}
  get(key:string):V|undefined {
    const found=this.entries.get(key)
    if(!found)return undefined
    this.entries.delete(key)
    this.entries.set(key,found)
    return found.value
  }
  set(key:string,value:V,bytes:number):void {
    const size=Math.max(1,bytes)
    if(size>this.limit)return
    const prior=this.entries.get(key)
    if(prior){this.held-=prior.bytes;this.entries.delete(key)}
    this.entries.set(key,{value,bytes:size})
    this.held+=size
    while(this.held>this.limit&&this.entries.size>0){
      const oldest=this.entries.keys().next().value
      if(oldest===undefined)break
      const victim=this.entries.get(oldest)!
      this.held-=victim.bytes
      this.entries.delete(oldest)
    }
  }
  clear():void {this.entries.clear();this.held=0}
}

export const outputBlobCache=new ByteLRU<CachedOutput>(32*1024*1024)
export const outputThumbCache=new ByteLRU<Blob>(12*1024*1024)
export const artifactViewCache=new ByteLRU<CachedArtifactView>(8*1024*1024)
export const artifactAssetCache=new ByteLRU<CachedArtifactAsset>(48*1024*1024)

type Flight<T>={
  control:AbortController
  promise:Promise<T>
  waiters:number
}
const inFlight=new Map<string,Flight<unknown>>()

export function sourceScopeKey(source:SourceClient,key:W.ProjectAssistantBotKey):string {
  return JSON.stringify([source.authorizationRevision??"",key.machine_id,key.bot_id])
}

export function clearOutputCaches():void {
  outputBlobCache.clear()
  outputThumbCache.clear()
  artifactViewCache.clear()
  artifactAssetCache.clear()
  for(const f of inFlight.values())f.control.abort()
  inFlight.clear()
}

/**
 * Coalesces concurrent reads for the same immutable key while preserving each
 * caller's independent AbortSignal. The underlying transfer is aborted only
 * when every caller waiting on it aborts.
 */
export function dedupeFlight<T>(flightKey:string,signal:AbortSignal,run:(sharedSignal:AbortSignal)=>Promise<T>):Promise<T> {
  if(signal.aborted)return Promise.reject(new DOMException("Aborted","AbortError"))
  let flight=inFlight.get(flightKey) as Flight<T>|undefined
  if(!flight){
    const control=new AbortController()
    const created:Flight<T>={
      control,
      waiters:0,
      promise:run(control.signal).finally(()=>{if(inFlight.get(flightKey)===created)inFlight.delete(flightKey)}),
    }
    inFlight.set(flightKey,created as Flight<unknown>)
    flight=created
  }
  const active=flight
  active.waiters++
  return new Promise<T>((resolve,reject)=>{
    let settled=false
    const release=()=>{
      if(settled)return
      settled=true
      signal.removeEventListener("abort",onAbort)
      active.waiters--
      if(active.waiters<=0){
        active.control.abort()
        if(inFlight.get(flightKey)===active)inFlight.delete(flightKey)
      }
    }
    const onAbort=()=>{
      release()
      reject(new DOMException("Aborted","AbortError"))
    }
    signal.addEventListener("abort",onAbort,{once:true})
    active.promise.then(
      value=>{if(!settled){settled=true;signal.removeEventListener("abort",onAbort);active.waiters--;resolve(value)}},
      error=>{if(!settled){settled=true;signal.removeEventListener("abort",onAbort);active.waiters--;reject(error)}},
    )
  })
}

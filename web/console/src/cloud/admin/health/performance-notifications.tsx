import { useState } from "react"
import { identityOf, useRead } from "../../../reads/hooks.js"
import type { HealthSay } from "./words"
import { PERFORMANCE_LIMITS } from "./performance"

/** Separate consent for an existing revocable Admin notification device. */
type Monitoring={available:boolean;enabled:boolean}
const monitorFailure=(error:unknown)=>error instanceof Error ? error.message : "monitor_unavailable"
/** The consent as the Cloud holds it, bounded by the monitoring deadline. */
async function readMonitoring(get:typeof fetch,origin:string,signal:AbortSignal):Promise<Monitoring|null>{
  const ctl=new AbortController(),timer=setTimeout(()=>ctl.abort(),PERFORMANCE_LIMITS.timeoutMs),stop=()=>ctl.abort()
  signal.addEventListener("abort",stop)
  try{
    const r=await get(origin+"/su/v1/health/performance/notifications",{credentials:"include",cache:"no-store",signal:ctl.signal})
    if(!r.ok)throw new Error(`monitor_http_${r.status}`);const data=await r.json() as {available?:unknown;enabled?:unknown}
    if(typeof data.available!=="boolean"||typeof data.enabled!=="boolean")throw new Error("monitor_contract")
    return {available:data.available,enabled:data.enabled}
  }finally{clearTimeout(timer);signal.removeEventListener("abort",stop)}
}

/** Separate consent for an existing revocable Admin notification device. */
export function MonitoringNotifications({ get, origin, say }: { get: typeof fetch; origin: string; say: HealthSay }) {
  // One read per reader and origin; a toggle's answer replaces it.
  const source=identityOf(get)+"|"+origin
  const read=useRead(source,signal=>readMonitoring(get,origin,signal))
  const value=read.data??null,setValue=read.replace
  // A toggle's failure belongs to the reader and origin it was made with.
  const [toggleFailed,setFailedFor]=useState<{source:string;text:string}|null>(null),[busy,setBusy]=useState(false)
  const setFailed=(text:string|null)=>setFailedFor(text===null?null:{source,text})
  const failed=(toggleFailed?.source===source?toggleFailed.text:null)??(read.status==="failed"?monitorFailure(read.error):null)
  async function toggle(){
    if(!value||busy)return
    setBusy(true);setFailed(null)
    const ctl=new AbortController(),timer=setTimeout(()=>ctl.abort(),PERFORMANCE_LIMITS.timeoutMs)
    try{
      const r=await get(origin+"/su/v1/health/performance/notifications",{method:"PUT",credentials:"include",cache:"no-store",headers:{"content-type":"application/json"},body:JSON.stringify({enabled:!value.enabled}),signal:ctl.signal})
      if(r.status===401||r.status===403||r.status===404){setValue(null);throw new Error(`monitor_http_${r.status}`)}
      if(!r.ok)throw new Error(`monitor_http_${r.status}`);const data=await r.json() as {available:boolean;enabled:boolean}
      if(typeof data.available!=="boolean"||typeof data.enabled!=="boolean")throw new Error("monitor_contract");setValue(data)
    }catch(error){setFailed(error instanceof Error ? error.message : "monitor_unavailable")}finally{clearTimeout(timer);setBusy(false)}
  }
  return <section className="adm-panel"><h2>{say("pf_notifyTitle")}</h2><p className="adm-fine">{say("pf_notifyCopy")}</p>{value?.available?<button type="button" className="adm-btn adm-btn-small" disabled={busy} onClick={()=>void toggle()}>{say(value.enabled?"pf_notifyDisable":"pf_notifyEnable")}</button>:value?<a className="adh-link" href="/help/admin">{say("pf_notifySetup")}</a>:null}{failed?<p role="status">{say("pf_notifyUnavailable")} <code>{failed}</code></p>:null}<p className="adm-fine">{say("pf_notifyDelivery")}</p></section>
}

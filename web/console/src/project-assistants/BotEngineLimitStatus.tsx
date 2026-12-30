import {useEffect,useState} from "react"
import type {ProjectAssistantEngineLimit,ProjectAssistantReadViewHead} from "@clawdline/contract"
import {engineLimitText} from "./source-errors"
import type {Words} from "./words"

const MAX_TIMEOUT_MS=2_147_483_647

export function BotEngineLimitStatus({limit,head,thread,w,language}:{
  limit?:ProjectAssistantEngineLimit
  head?:ProjectAssistantReadViewHead|null
  thread:boolean
  w:Words
  language:string
}) {
  const effective=head?head.engine_limit:limit
  const resetAt=Date.parse(effective?.reset_at??"")
  const [now,setNow]=useState(()=>Date.now())
  useEffect(()=>{
    if (!Number.isFinite(resetAt)) return
    const current=Date.now()
    if (resetAt<=current) {
      if (now<resetAt) setNow(current)
      return
    }
    const delay=Math.min(resetAt-current,MAX_TIMEOUT_MS)
    const timer=window.setTimeout(()=>setNow(Date.now()),delay)
    return ()=>window.clearTimeout(timer)
  },[resetAt,now])
  const status=engineLimitText(effective,w,language,now)
  if (thread||!status) return null
  return <div className="pa-chat-error" role="status">
    <strong className="pa-warning">{status.title}</strong>
    {status.reset&&<span>{status.reset}</span>}
  </div>
}

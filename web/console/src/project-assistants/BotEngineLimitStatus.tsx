import {useEffect,useState} from "react"
import type {ProjectAssistantBotSummary,ProjectAssistantEngineLimit,ProjectAssistantReadViewHead} from "@clawdline/contract"
import {useNow} from "../reads/hooks.js"
import {engineLimitText,nextEngineLimitExpiry} from "./source-errors"
import type {Words} from "./words"

const MAX_TIMEOUT_MS=2_147_483_647

/** Keeps relative timestamps ticking once a minute and repaints when the soonest engine limit expires. */
export function useRosterExpiryClock(items:readonly ProjectAssistantBotSummary[],active:boolean) {
  useNow(60_000,active)
  const [,setTick]=useState(0)
  const nextExpiry=active?nextEngineLimitExpiry(items.map(item=>item.bot.engine_limit),Date.now()):undefined
  useEffect(()=>{
    if (nextExpiry===undefined) return
    const delay=Math.min(Math.max(nextExpiry-Date.now(),0),MAX_TIMEOUT_MS)
    const timer=window.setTimeout(()=>setTick(n=>n+1),delay)
    return ()=>window.clearTimeout(timer)
  },[nextExpiry])
}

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

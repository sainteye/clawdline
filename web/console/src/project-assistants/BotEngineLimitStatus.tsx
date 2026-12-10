import type {ProjectAssistantEngineLimit,ProjectAssistantReadViewHead} from "@clawdline/contract"
import {engineLimitText} from "./source-errors"
import type {Words} from "./words"

export function BotEngineLimitStatus({limit,head,thread,w,language}:{
  limit?:ProjectAssistantEngineLimit
  head?:ProjectAssistantReadViewHead|null
  thread:boolean
  w:Words
  language:string
}) {
  const status=engineLimitText(head?head.engine_limit:limit,w,language)
  if (thread||!status) return null
  return <div className="pa-chat-error" role="status">
    <strong className="pa-warning">{status.title}</strong>
    {status.reset&&<span>{status.reset}</span>}
  </div>
}

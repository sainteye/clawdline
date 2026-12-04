import { useMemo, useState } from "react"
import type { SourceClient } from "./client"
import { requestFind } from "./ChatFind"
import { useMessageSearch } from "./use-message-search"
import type * as W from "@clawdline/contract"
import { lastActivityRelative } from "../relative-time"
import { BotAvatar } from "./BotAvatar"
import { highlightParts, type MessageSearchAnswer } from "./message-search"
import type { Words } from "./words"
import { botFailureText } from "./source-errors"
import "./message-search.css"

export function Highlighted({text,terms}:{text:string;terms:readonly string[]}) {
  return <>{highlightParts(text,terms).map((part,i)=>part.hit?<mark key={i}>{part.text}</mark>:part.text)}</>
}

/**
 * The roster's chat results: one row per Bot with its newest matching
 * message, newest Bot first; the Bot's other matches open on request.
 */
export function MessageSearchResults({status,answer,w,language,now,machineName,onOpen}:{
  status:"idle"|"loading"|"ready"|"failed";answer?:MessageSearchAnswer;w:Words;language:string;now:number
  machineName:(machineID:string)=>string
  onOpen:(item:W.ProjectAssistantBotSummary,hit:W.ProjectAssistantMessageSearchHit,terms:string[])=>void
}) {
  const [open,setOpen]=useState<ReadonlySet<string>>(new Set())
  if(status==="idle")return null
  const total=answer?.groups.reduce((sum,group)=>sum+group.count,0)??0
  const skipped=[...answer?.unsupported.map(id=>w.messageSearchUnsupported.replace("{machine}",machineName(id)))??[],
    ...answer?.failed.map(f=>w.messageSearchMachineFailed.replace("{machine}",machineName(f.machineID)).replace("{reason}",botFailureText(f.code,w)).replace("{code}",f.code))??[]]
  return <section className="pa-message-search" aria-label={w.messageSearchHeading} aria-busy={status==="loading"||undefined}>
    <h3 className="pa-project-heading"><span>{w.messageSearchHeading}</span>{status==="ready"&&total>0&&<small>{(answer?.truncated?w.messageSearchCountMore:w.messageSearchCount).replace("{count}",String(total))}</small>}</h3>
    {status==="loading"&&<p className="pa-message-search-note" role="status">{w.messageSearchLoading}</p>}
    {status==="failed"&&<p className="pa-message-search-note" role="status">{w.messageSearchFailed}</p>}
    {status==="ready"&&answer&&!answer.groups.length&&<p className="pa-message-search-note">{w.messageSearchEmpty}</p>}
    {answer?.groups.map(group=>{
      const id=JSON.stringify([group.item.bot.key.machine_id,group.item.bot.key.bot_id]),expanded=open.has(id)
      const shown=expanded?group.hits:group.hits.slice(0,1),more=group.count-shown.length
      return <div className="pa-message-search-group" key={id}>
        {shown.map((hit,i)=><button type="button" key={hit.message_id} className="pa-message-search-hit" data-first={i===0||undefined} onClick={()=>onOpen(group.item,hit,answer.terms)}>
          {i===0?<BotAvatar appearance={group.item.bot.appearance} size={32}/>:<span className="pa-message-search-indent" aria-hidden="true"/>}
          <span className="pa-message-search-body">
            {i===0&&<span className="pa-message-search-line"><strong>{group.item.bot.name}</strong><time dateTime={hit.at}>{lastActivityRelative(Date.parse(hit.at)/1000,now,language)}</time></span>}
            {i>0&&<time className="pa-message-search-later" dateTime={hit.at}>{lastActivityRelative(Date.parse(hit.at)/1000,now,language)}</time>}
            <span className="pa-message-search-snippet">{hit.kind==="user"&&<span className="pa-message-search-who">{w.messageSearchYou}</span>}<Highlighted text={hit.snippet} terms={answer.terms}/></span>
          </span>
        </button>)}
        {more>0&&<button type="button" className="pa-message-search-more" aria-expanded={!expanded&&group.hits.length>1?false:undefined}
          onClick={()=>!expanded&&group.hits.length>1?setOpen(old=>new Set(old).add(id)):onOpen(group.item,shown[shown.length-1],answer.terms)}>
          {w.messageSearchMore.replace("{count}",String(more))}</button>}
        {expanded&&<button type="button" className="pa-message-search-more" aria-expanded={true}
          onClick={()=>setOpen(old=>{const next=new Set(old);next.delete(id);return next})}>{w.messageSearchLess}</button>}
      </div>
    })}
    {status==="ready"&&answer?.truncated&&<p className="pa-message-search-note">{w.messageSearchTruncated}</p>}
    {status==="ready"&&skipped.length>0&&<p className="pa-message-search-note pa-message-search-skipped">{w.messageSearchSkipped.replace("{machines}",new Intl.ListFormat(language,{type:"unit"}).format(skipped))}</p>}
  </section>
}

/** Searches the listed Bots' chats for the roster's query and opens a match. */
export function RosterMessageSearch({sources,query,items,machineNames,w,language,onOpen}:{
  sources:readonly SourceClient[];query:string;items:readonly W.ProjectAssistantBotSummary[];machineNames:ReadonlyMap<string,string>
  w:Words;language:string;onOpen:(item:W.ProjectAssistantBotSummary)=>void
}) {
  const listed=useMemo(()=>items.filter(item=>!item.bot.hidden),[items])
  const search=useMessageSearch(sources,query,listed)
  return <MessageSearchResults status={search.status} answer={search.answer} w={w} language={language} now={Date.now()}
    machineName={id=>machineNames.get(id)||w.thisMachine}
    onOpen={(item,hit,terms)=>{requestFind(item.bot.key,terms.join(" "),hit.message_id);onOpen(item)}}/>
}

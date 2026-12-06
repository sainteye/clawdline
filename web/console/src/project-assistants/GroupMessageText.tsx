import type * as W from "@clawdline/contract"
import { BotAvatar } from "./BotAvatar"
import { BotMessageMarkdown } from "./BotMessageMarkdown"
import { shownGroupMentions, sourceGroupMentions, type GroupMentionSpan } from "./group-mentions"
import type { Words } from "./words"
import "./bot-mentions.css"

type Member={id:string;name:string;appearance?:W.ProjectAssistantAppearance}

export function GroupMessageText({line,members,w}:{line:W.ProjectAssistantRoomEntry;members:readonly Member[];w:Words}) {
  const mentions=sourceGroupMentions(line.mentions)
  if(line.kind!=="member")return <GroupPersonMessageText text={line.text} mentions={mentions} members={members}/>
  const runs=shownGroupMentions(mentions).map(run=>({...run,title:members.find(member=>member.id===run.id)?.name}))
  return <BotMessageMarkdown text={line.text} w={w} mentions={runs}/>
}

export function GroupPersonMessageText({text,mentions,members}:{text:string;mentions:readonly GroupMentionSpan[];members:readonly Member[]}) {
  const runs=shownGroupMentions(mentions)
  if(!runs.length)return <p>{text}</p>
  const out=[]
  let at=0
  for(const run of runs){
    if(run.start>at)out.push(text.slice(at,run.start))
    const member=members.find(candidate=>candidate.id===run.id)
    out.push(<span key={run.start} className="pa-mention-chip" data-mention={run.id} title={member?.name}>{member?.appearance&&<BotAvatar appearance={member.appearance} size={16}/>}{text.slice(run.start,run.end)}</span>)
    at=run.end
  }
  out.push(text.slice(at))
  return <p>{out}</p>
}

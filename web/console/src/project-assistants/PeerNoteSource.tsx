import type * as W from "@clawdline/contract"
import type {SourceClient} from "./client"
import type {exchangeWords} from "./exchange-words"
import {exchangeBot, exchangePeer, type ExchangeEntry, type ExchangeScope} from "./exchanges"
import {sameConversation} from "./view-state"
import {BotAvatar} from "./BotAvatar"
import {ChevronIcon} from "../ui/ChevronIcon.js"

// A note a Bot wrote to its person while handling another Bot's request names
// that requester here, in the reader's language; the note's text is the Bot's
// words alone. When the request is in view the label opens it.
export function PeerNoteSource({message,messages,exchanges,scope,participants,source,words,onOpen}:{
  message:W.ProjectAssistantMessage;messages:readonly W.ProjectAssistantMessage[];exchanges:ReadonlyMap<string,ExchangeEntry>
  scope?:ExchangeScope;participants?:readonly W.ProjectAssistantBot[];source?:SourceClient
  words:ReturnType<typeof exchangeWords>;onOpen:(open:{message:W.ProjectAssistantMessage;source:SourceClient})=>void
}) {
  const id=message.peer_exchange_id
  if(!id)return null
  const entry=exchanges.get(id)
  const bot=entry&&scope?exchangeBot(participants,exchangePeer(entry.exchange,scope.key)):undefined
  const name=bot?.name
  const label=name?words.peerNote.replace("{name}",name):words.peerNoteUnknown
  const title=entry?.exchange.title?.trim()
  const anchor=entry&&scope?messages.find(m=>m.exchange?.id===id&&sameConversation(m.fence,scope)):undefined
  // The request it answers reads as a quote: who asked, and what the request was called.
  const body=<>{bot&&<BotAvatar appearance={bot.appearance} size={16}/>}<span className="pa-peer-quote-label">{label}</span>
    {title&&<span className="pa-peer-quote-title">{title}</span>}</>
  if(!anchor||!source)return <small className="pa-peer-note-source pa-peer-quote">{body}</small>
  return <button type="button" className="pa-peer-note-source pa-peer-quote" aria-haspopup="dialog" title={words.open}
    onClick={e=>{e.stopPropagation();onOpen({message:anchor,source})}}>{body}<ChevronIcon direction="right"/></button>
}

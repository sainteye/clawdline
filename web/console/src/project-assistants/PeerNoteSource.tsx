import type * as W from "@clawdline/contract"
import type {SourceClient} from "./client"
import type {exchangeWords} from "./exchange-words"
import {exchangeBot, exchangePeer, type ExchangeEntry, type ExchangeScope} from "./exchanges"
import {sameConversation} from "./view-state"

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
  const name=entry&&scope?exchangeBot(participants,exchangePeer(entry.exchange,scope.key))?.name:undefined
  const label=name?words.peerNote.replace("{name}",name):words.peerNoteUnknown
  const anchor=entry&&scope?messages.find(m=>m.exchange?.id===id&&sameConversation(m.fence,scope)):undefined
  if(!anchor||!source)return <small className="pa-peer-note-source">{label}</small>
  return <button type="button" className="pa-peer-note-source" aria-haspopup="dialog" title={words.open}
    onClick={e=>{e.stopPropagation();onOpen({message:anchor,source})}}>{label}<span aria-hidden="true"> ›</span></button>
}

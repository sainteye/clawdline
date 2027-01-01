import {discoveryWord} from "./discovery-copy"
// A Bot's reply is Markdown, read as Claude Code's answers are elsewhere in the console:
// richText escapes everything first and leaves anything it does not recognise as text.
import {DecisionPointer} from "./DecisionCard"
import {MessageReactions} from "./MessageReactions"
import { botReplyHasBrowser } from "./bot-browser-entry"
import { catalogWord } from "../catalog"
import { ChevronIcon } from "../ui/ChevronIcon.js"
import {InputCard} from "./InputCard"
import {ArtifactIcon,type ArtifactComposerAccess} from "./ArtifactWorkspace"
import {OutputCard} from "./OutputCard"
import {OutputViewer} from "./OutputViewer"
import {ImagePreviewDialog} from "./ImageViewer"
import { BotMessageMarkdown } from "./BotMessageMarkdown"
import { richText } from "../lib/markdown.ts"
import { compactedNoticeText } from "./notice-text"
import { BotMentionText, type BotMentionCandidate } from "./BotMentionField"
import type {SourceClient} from "./client"
import {errorCode} from "./client"
import type * as W from "@clawdline/contract"
import { Fragment, useCallback, useEffect, useRef, useState } from "react"
import type React from "react"
import { buildTimelineChat, peerDispatchNoticeText, workReviewHeldSummary, workReviewNotice, type ChatItem } from "./chat-items"
import { chatTimeFormat } from "./chat-time"
import { PeerDispatchStatusCard } from "./WorkResultCard"
import { WorkTaskRow } from "./WorkEventRow"
import { useChatWork, supplementOf, SupplementSpeaker, workReviews } from "./ChatWork"
import { type WorkTone } from "./work-event"
import { WorkIcon } from "./WorkIcon"
import { usePeerDispatchCards } from "./BotsSettingsModal"
import { ExchangePanel } from "./ExchangePanel"
import { PeerNoteSource } from "./PeerNoteSource"
import { exchangeWords } from "./exchange-words"
import { BotAvatar } from "./BotAvatar"
import { exchangeBot, exchangeEntries, exchangeOutcome, exchangeParticipant, exchangePeer, exchangeSummary, loadExchangeBot } from "./exchanges"
import type { ExchangeScope } from "./exchanges"
import { sameConversation, sameBot } from "./view-state"
import type { Words } from "./words"
import { decisionReplyOf } from "./decision-reply"
import { sessionRelayOf } from "./session-relay"
import { SessionRelayCard } from "./SessionRelayCard"
import type { OpenWorkDestination } from "./work-destination"

function renderTimelineFact(item: Exclude<ChatItem,{kind:"message"}>, {
  timeFormat, reviews, w, renderPermission, renderMemoryCard, peerDispatchCards, afterWork, openPanel,
}: {
  openPanel: (task:string)=>void;
  timeFormat: Intl.DateTimeFormat; reviews: ReadonlyMap<string,{text?:string;details?:string}>; w: Words;
  renderPermission?: (offer:W.ProjectAssistantPermissionOffer)=>React.ReactNode;
  renderMemoryCard?: (id:string)=>React.ReactNode; peerDispatchCards: boolean;
  afterWork?: (work:W.ProjectAssistantWorkLink)=>React.ReactNode;
}) {
  const key = JSON.stringify(item.kind==="work"&&item.dispatch?["dispatch",item.dispatch.task]:[item.kind,item.id])
  if(item.kind==="separator")return <div className="pa-separator" key={key}><time dateTime={item.at}>{timeFormat.format(Date.parse(item.at))}</time></div>
  if(item.kind==="work")return <Fragment key={key}><div className="pa-work-event-anchor" data-task-id={item.work.task_id} data-message-id={item.dispatch?.messageID} data-message-seq={item.dispatch?.messageSeq}>
    <WorkTaskRow work={item.work} review={reviews.get(item.work.task_id)?.text} onOpen={()=>openPanel(item.work.task_id)} w={w}/></div>{afterWork?.(item.work)}</Fragment>
  if(item.kind==="dispatch")return <Fragment key={key}><PeerDispatchStatusCard dispatch={item.dispatch} showRequester={peerDispatchCards} w={w}/></Fragment>
  if(item.kind==="memory")return <Fragment key={key}>{renderMemoryCard?.(item.id)}</Fragment>
  return <Fragment key={key}>{renderPermission?.(item.offer)}</Fragment>
}

const previewEntities:Record<string,string>={"&amp;":"&","&lt;":"<","&gt;":">","&quot;":'"',"&#39;":"'"}

function exchangePreview(text:string) {
  const lines=richText(text,{codeCopy:false})
    .replace(/<\/(?:p|h[1-6]|li|blockquote|pre|td|th)>|<br>|<li>/g,"\n")
    .replace(/<[^>]+>/g,"")
    .replace(/&(amp|lt|gt|quot|#39);/g,entity=>previewEntities[entity]!)
    .replace(/^[\s·]+/,"")
    .split("\n").map(line=>line.trim()).filter(Boolean)
  // Recognize ASCII and wide sentence punctuation in the original reply.
  const sentenceEnd=/[.?!:;\u3002\uFF01\uFF0E\uFF1A\uFF1B\uFF1F]$/u
  return lines.map((line,index)=>{
    if(index===0)return line
    return (sentenceEnd.test(lines[index-1]!)?" ":" · ")+line
  }).join("")
}

function systemNoticeText(message:W.ProjectAssistantMessage,compactTurn:boolean,w:Words) {
  if(message.kind!=="notice")return null
  // Older transcript pages carry the stored text even when their turn summary is no longer loaded.
  if(compactTurn||message.text==="Compact now / 立即壓縮")return w.compactNow
  if(message.notice?.key==="compacted"||!message.notice&&message.id.startsWith("compacted-"))return compactedNoticeText(message,w)
  return null
}

function systemNoticeLabels(messages:readonly W.ProjectAssistantMessage[],turns:readonly W.ProjectAssistantReadTurnSummary[],w:Words) {
  const compactRequests=new Set(turns.filter(turn=>turn.origin==="compact").map(turn=>turn.message_id))
  const labels=new Map<string,string>()
  for(const message of messages){
    const label=systemNoticeText(message,compactRequests.has(message.id),w)
    if(label)labels.set(message.id,label)
  }
  return labels
}

function ExchangeArrow({outgoing}:{outgoing:boolean}) {
  return <svg className="pa-exchange-arrow" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor"
    strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
    <path d={outgoing?"M3 8h10M9 4l4 4-4 4":"M13 8H3M7 4 3 8l4 4"}/></svg>
}

type ExchangeState="queued"|"sent"|"completed"|"failed"|"cancelled"|"unknown"|"needs_person"
function exchangeState(reference:W.ProjectAssistantExchange):ExchangeState {
  return reference.outcome==="needs_person"?"needs_person":exchangeOutcome(reference.outcome)
}
function exchangeStateLabel(state:ExchangeState,reference:W.ProjectAssistantExchange,words:ReturnType<typeof exchangeWords>) {
  if(state==="needs_person")return words.needsPerson
  if(state==="completed")return reference.reply?words.replied:words.completed
  return words[state]
}

function ExchangeCard({bot,name,participants,outgoing,reference,words,onOpen,children}: {
  bot?:W.ProjectAssistantBot;name:string;participants?:readonly W.ProjectAssistantBot[];outgoing:boolean;reference:W.ProjectAssistantExchange
  words:ReturnType<typeof exchangeWords>;onOpen:()=>void;children?:React.ReactNode
}) {
  const state=exchangeState(reference)
  const failed=state==="failed"||state==="cancelled"||state==="unknown"
  const tone=failed?"bad":state==="completed"?"done":"active"
  // The recipient's latest line: its reply, or until then the last note in the request's thread.
  // Bind each middle dot to the preceding text so it cannot start a wrapped line.
  const line=reference.reply||reference.notes?.at(-1)?.text
  // The recipient is the peer in the requester's chat, and this Bot in its own.
  const speaker=outgoing?name:exchangeBot(participants,exchangeParticipant(reference,"target"))?.name
  const preview=line?exchangeSummary({...reference,reply:exchangePreview(line)}).replaceAll(" · ","\u00a0· "):""
  // The daemon owns the title: the sender's own, else the full request's first sentence.
  const title=reference.title?.trim()??""
  const direction=outgoing?words.to:words.from
  const stateLabel=exchangeStateLabel(state,reference,words)
  // A request this Bot sent reads like a work event: the icon's shape is the state.
  const icon:WorkTone=state==="completed"?"done":state==="failed"||state==="cancelled"?"failed":state==="needs_person"?"you":state==="sent"?"running":state==="queued"?"queued":"unknown"
  return <div className="pa-exchange-card" data-direction={outgoing?"out":"in"}>
    <button type="button" className="pa-exchange-entry" data-failed={failed||undefined} onClick={onOpen}
      aria-label={`${direction} ${name}${title?words.speakerSeparator+title:""}${words.stateSuffix.replace("{state}",stateLabel)}`} aria-haspopup="dialog" title={words.open}>
      <ExchangeArrow outgoing={outgoing}/>
      {failed&&!outgoing&&<span className="pa-exchange-alert" aria-hidden="true">!</span>}
      {bot&&<BotAvatar appearance={bot.appearance} size={17}/>}<strong>{name}</strong>
      {title&&<span className="pa-exchange-title">{title}</span>}
      <span className="pa-exchange-state" data-tone={tone} data-icon={outgoing?icon:undefined}>{outgoing&&<WorkIcon tone={icon} size={13}/>}{stateLabel}</span>
      <ChevronIcon direction="right"/>
    </button>
    {preview&&<p className="pa-exchange-summary">{speaker&&<span className="pa-exchange-speaker">{speaker}{words.speakerSeparator}</span>}<span className="pa-exchange-preview">{preview}</span></p>}
    {children}
  </div>
}

function copyCodeFromMessage(e:React.MouseEvent) {
  const button=(e.target as Element).closest?.<HTMLButtonElement>("button.codecopy")
  const code=button?.getAttribute("data-code-copy")
  if(button&&code){
    void navigator.clipboard?.writeText(code).then(()=>{
      button.classList.add("copied")
      setTimeout(()=>button.classList.remove("copied"),1500)
    })
  }
}

const INTERACTIVE_BUBBLE_TARGET="a,button,input,textarea,select,label,summary,[role=button],[role=link],[contenteditable]"
type MessageTap={id:string;pointer:string;wasOpen:boolean}
const isTouchViewport=()=>typeof window!=="undefined"&&!!window.matchMedia?.("(hover:none), (pointer:coarse)").matches

function recordMessagePointerDown(e:React.PointerEvent<HTMLElement>,id:string,tapRef:{current:MessageTap|null}) {
  const trigger=e.currentTarget.querySelector<HTMLButtonElement>(".pa-message-more")
  const dismissed=trigger?.dataset.paDismissed==="1"
  if(dismissed)delete trigger.dataset.paDismissed
  tapRef.current={id,pointer:e.pointerType,wasOpen:dismissed||trigger?.getAttribute("aria-expanded")==="true"}
}

function handleMessageClick(e:React.MouseEvent<HTMLElement>,id:string,tapRef:{current:MessageTap|null}) {
  copyCodeFromMessage(e)
  const tap=tapRef.current;tapRef.current=null
  const touchOnly=isTouchViewport()
  const isTouch=tap?.id===id?tap.pointer==="touch"||tap.pointer==="pen"||touchOnly:touchOnly
  if(!isTouch||e.defaultPrevented||(tap?.id===id&&tap.wasOpen))return
  const target=e.target instanceof Element?e.target:null
  if(!target?.closest(".pa-message-bubble")||target.closest(INTERACTIVE_BUBBLE_TARGET))return
  if(window.getSelection?.()?.toString())return
  e.currentTarget.querySelector<HTMLButtonElement>(".pa-message-more")?.click()
}

export function ChatRows({afterWork,onOpenBot,renderExchangeDecision,renderExchangeMemory,renderExchangeWork,timeline,turns=[],onQuote,onOpenWork,w,language,attachmentURL,source,botKey,browserTraces=[],onOpenBrowser,dismissActionsKey,arrivals,onArrivalEnd,afterMessage,renderCommandLog,renderPermission,renderMemoryCard,roster,artifactComposer,mentions}: {mentions?:readonly BotMentionCandidate[];artifactComposer?:ArtifactComposerAccess;roster?:readonly W.ProjectAssistantBot[];dismissActionsKey?:string;browserTraces?:readonly W.ProjectAssistantTrace[];onOpenBrowser?:(opener:HTMLButtonElement)=>void;timeline:readonly W.ProjectAssistantReadViewItem[];turns?:readonly W.ProjectAssistantReadTurnSummary[];onOpenWork?:OpenWorkDestination;onQuote?:(m:W.ProjectAssistantMessage)=>void;w:Words;language:string;attachmentURL?:(id:string)=>string|null;source?:SourceClient;botKey?:W.ProjectAssistantBotKey;arrivals?:ReadonlySet<string>;onArrivalEnd?:(id:string)=>void;afterMessage?:(message:W.ProjectAssistantMessage)=>React.ReactNode;renderCommandLog?:(message:W.ProjectAssistantMessage)=>React.ReactNode;afterWork?:(work:W.ProjectAssistantWorkLink)=>React.ReactNode;renderPermission?:(offer:W.ProjectAssistantPermissionOffer)=>React.ReactNode;renderMemoryCard?:(id:string)=>React.ReactNode;onOpenBot?:(key:W.ProjectAssistantBotKey)=>void;renderExchangeDecision?:(exchangeID:string)=>React.ReactNode;renderExchangeMemory?:(exchange:W.ProjectAssistantExchange)=>React.ReactNode;renderExchangeWork?:(exchangeID:string,sender:W.ProjectAssistantBot|undefined,name:string)=>React.ReactNode}) {
  const messages=timeline.flatMap(row=>row.message?[row.message]:[])
  const byID=new Map(timeline.filter(row=>row.message).map(row=>[row.message!.id,row]))
  const artifacts=new Map<string,W.ProjectAssistantMessage>();for(const m of messages){if(m.output?.artifact_id)artifacts.set(m.output.artifact_id,m)}
  const workIDs=new Set(timeline.flatMap(row=>row.work?[row.work.task_id]:[]))
  const systemNotices=systemNoticeLabels(messages,turns,w)
  const reviews=workReviews(messages,turns,w)
  const timeFormat=chatTimeFormat(language),peerDispatchCards=usePeerDispatchCards(source)
  const chat=buildTimelineChat(timeline.filter(item=>{
    const message=item.message
    if(!message)return true
    if(message.output?.quiet||message.notice?.key==="restart_continuation")return false
    const review=workReviewNotice(message)
    return !review||!workIDs.has(review.task)&&review.key==="work_review_held"
  }),peerDispatchCards)
  // A reply can follow a publication by several bubbles. Keep the original
  // card in sequence and make its latest version reachable from that reply.
  const lastReplyByTurn=new Map<string,W.ProjectAssistantMessage>()
  for(const item of chat){
    if(item.kind!=="message")continue
    const m=item.message
    if(m.kind==="assistant"&&m.turn_id&&m.text.trim()&&!m.output&&!m.exchange)lastReplyByTurn.set(m.turn_id,m)
  }
  const artifactsByReply=new Map<string,Map<string,W.ProjectAssistantMessage>>()
  for(const item of chat){
    if(item.kind!=="message")continue
    const m=item.message,id=m.output?.artifact_id,reply=lastReplyByTurn.get(m.turn_id)
    if(!id||!reply||m.seq>=reply.seq||!sameConversation(reply.fence,m.fence))continue
    const links=artifactsByReply.get(reply.id)??new Map<string,W.ProjectAssistantMessage>()
    links.set(id,artifacts.get(id)??m)
    artifactsByReply.set(reply.id,links)
  }
  const [openArtifact,setOpenArtifact]=useState<{source:SourceClient;revision:string;id:string}|null>(null)
  const closeArtifact=useCallback(()=>setOpenArtifact(null),[])
  const canOpenArtifact=!!source?.output&&source.canOutputs?.()!==false
  const selectedArtifact=openArtifact&&openArtifact.source===source&&openArtifact.revision===source?.authorizationRevision&&canOpenArtifact
    ?artifacts.get(openArtifact.id):undefined
  const [copied,setCopied]=useState<string|null>(null)
  const tapRef=useRef<MessageTap|null>(null)
  const [exchange,setExchange]=useState<{message:W.ProjectAssistantMessage;source:SourceClient}|null>(null)
  const exchangeWord=exchangeWords(language)
  const exchangeScope=messages.find(m=>botKey&&sameBot(m.fence.key,botKey))?.fence
  const entries=exchangeScope?exchangeEntries(messages,exchangeScope):[]
  const exchanges=new Map(entries.map(entry=>[entry.exchange.id,entry]))
  const exchangeMessage=exchange?.source===source&&exchange?messages.find(m=>m.id===exchange.message.id&&sameConversation(m.fence,exchange.message.fence)&&m.exchange?.id===exchange.message.exchange?.id):null
  const first=new Set<string>()
  const peers=exchangeScope?entries.map(entry=>exchangePeer(entry.exchange,exchangeScope.key)):[]
  const resolved=useExchangeParticipants(source,roster,peers)
  const participants=resolved.length?[...roster??[],...resolved]:roster
  const copy=(m:W.ProjectAssistantMessage)=>{void navigator.clipboard?.writeText(m.text).then(()=>setCopied(m.id),()=>{})}
  const work=useChatWork({timeline,messages,chat,reviews,source,language,timeFormat,onOpenWork,arrivals,onArrivalEnd,afterMessage,w})
  return <>{chat.map(item=>item.kind!=="message"?renderTimelineFact(item,{timeFormat,reviews,w,renderPermission,renderMemoryCard,peerDispatchCards,afterWork,openPanel:work.open})
    :item.message.kind==="work"?work.row(item)
    :item.message.exchange&&source&&botKey&&exchangeScope?(()=>{
    const entry=exchanges.get(item.message.exchange.id)
    if(!entry||first.has(entry.exchange.id)||!sameConversation(item.message.fence,exchangeScope))return null
    first.add(entry.exchange.id)
    const {exchange:reference}=entry,bot=exchangeBot(participants,exchangePeer(reference,botKey)),name=bot?.name||exchangeWord.unknownBot
    const outgoing=sameBot(reference.source.key,botKey)
    return <div key={item.id} className="pa-exchange-attribution" data-message-id={item.id} data-message-seq={item.message.seq}>
      <ExchangeCard bot={bot} name={name} participants={participants} outgoing={outgoing} reference={reference} words={exchangeWord} onOpen={()=>setExchange({message:item.message,source})}>
        {!outgoing&&renderExchangeWork?.(reference.id,bot,name)}
      </ExchangeCard>
      {outgoing&&reference.outcome==="needs_person"&&<DecisionPointer name={name} w={w} onOpen={onOpenBot?()=>onOpenBot(reference.target.key):undefined}/>}
      {!outgoing&&renderExchangeDecision?.(reference.id)}
      {outgoing&&renderExchangeMemory?.(reference)}
      {afterMessage?.(item.message)}
    </div>
  })():systemNotices.has(item.id)?<Fragment key={JSON.stringify([item.kind,item.id])}>
    <article className="pa-message pa-notice pa-system-notice" data-message-id={item.id} data-message-seq={item.message.seq}
      data-arrival={arrivals?.has(item.id)||undefined} onAnimationEnd={e=>{if(e.animationName==="pa-bubble-enter")onArrivalEnd?.(item.id)}}>
      <div className="pa-message-bubble"><p>{systemNotices.get(item.id)}</p></div>
    </article>
    {afterMessage?.(item.message)}
  </Fragment>:(relay=>
  <Fragment key={JSON.stringify([item.kind,item.id])}><article data-arrival={arrivals?.has(item.id)||undefined} onAnimationEnd={e=>{if(e.animationName==="pa-bubble-enter")onArrivalEnd?.(item.id)}} data-message-id={item.id} data-message-seq={item.message.seq} onPointerDown={e=>recordMessagePointerDown(e,item.id,tapRef)} onClick={e=>handleMessageClick(e,item.id,tapRef)} tabIndex={0} onKeyDown={(e:React.KeyboardEvent)=>{if((e.key==="Enter"||e.key===" ")&&e.target===e.currentTarget){e.preventDefault();e.currentTarget.querySelector<HTMLButtonElement>(".pa-message-more")?.click()}}} onContextMenu={e=>{e.preventDefault();e.currentTarget.querySelector<HTMLButtonElement>(".pa-message-more")?.click()}} className={`pa-message ${item.message.kind==="user"?"pa-mine":""} ${item.message.kind!=="notice"?"":relay?"pa-session-relay":supplementOf(item.message)?"pa-supplement":"pa-notice"} ${item.groupStart?"pa-group-start":""}`}>
    <div className="pa-message-bubble">
      <SupplementSpeaker message={item.message} w={w}/>
      <PeerNoteSource message={item.message} messages={messages} exchanges={exchanges} scope={exchangeScope} participants={participants} source={source} words={exchangeWord} onOpen={setExchange}/>{source&&item.message.files?.map(file=><InputCard key={file.id} message={item.message} file={file} source={source} w={w}/>)}{item.message.quote_message_id&&<blockquote>{systemNotices.get(item.message.quote_message_id)??byID.get(item.message.quote_message_id)?.message?.text??w.quoteMissing}</blockquote>}{(item.message.attachments?.length??0)>0&&<div className="pa-message-pictures">{item.message.attachments!.map(a=><BotPicture key={a.id} id={a.id} mediaType={a.media_type} deleted={a.deleted} localURL={attachmentURL?.(a.id)??null} source={source} botKey={botKey} w={w}/>)}</div>}{item.message.output&&source&&<OutputCard artifactComposer={artifactComposer} message={item.message.output.artifact_id?(artifacts.get(item.message.output.artifact_id)??item.message):item.message} source={source} w={w}/>}
      {relay?<SessionRelayCard sender={relay.sender} text={relay.text} botKey={botKey} onOpen={onOpenWork} w={w}/>:item.message.text&&!item.message.output&&(
        item.message.kind==="assistant"?<BotMessageMarkdown text={item.message.text} w={w}/>:
          foldedMessageBody(item.message,w)??<p>{item.dispatch?peerDispatchNoticeText(item.dispatch,w):item.message.kind==="notice"&&item.message.text.startsWith("[Clawdline restarted")?w.resumedNotice:compactedNoticeText(item.message,w)??<BotMentionText text={item.message.text} candidates={mentions}/>}</p>
      )}
      {item.message.notice?.key==="native_command_no_exit"&&item.message.notice.command_id&&renderCommandLog?.(item.message)}
      {byID.get(item.id)?.joined_turn_id&&<small className="pa-steered-status">{w.steeredMessage}</small>}
      {onOpenBrowser&&botReplyHasBrowser(item.message,browserTraces)&&<button type="button" className="pa-reply-browser pa-pill" onClick={event=>onOpenBrowser(event.currentTarget)}>{catalogWord("botBrowser","openReply")}</button>}
    {source&&artifactsByReply.has(item.id)&&<div className="pa-reply-artifacts">
      {Array.from(artifactsByReply.get(item.id)!,([id,publication])=><button type="button" key={id} aria-haspopup="dialog" disabled={!canOpenArtifact}
        onClick={()=>setOpenArtifact({source,revision:source.authorizationRevision,id})}>
        <ArtifactIcon size={18}/><span>{publication.output!.name}</span><span aria-hidden="true">›</span>
      </button>)}
    </div>}</div>
    <MessageReactions key={JSON.stringify([source?.machineID,source?.authorizationRevision,item.message.id])} message={item.message} source={onQuote?source:undefined} dismissKey={dismissActionsKey} onQuote={onQuote?()=>onQuote(item.message):undefined} onCopy={item.message.text?()=>copy(item.message):undefined} copyLabel={copied===item.id?w.copiedMessage:w.copyMessage}/>

  </article>{afterMessage?.(item.message)}</Fragment>)(sessionRelayOf(item.message)))}
    {selectedArtifact&&source&&<OutputViewer artifactComposer={artifactComposer} item={{kind:"output",key:selectedArtifact.output!.artifact_id,message:selectedArtifact}}
      source={source} w={w} onClose={closeArtifact}/>}
    {exchangeMessage?.exchange&&source&&botKey&&exchangeMessage.fence.key.machine_id===botKey.machine_id&&exchangeMessage.fence.key.bot_id===botKey.bot_id&&<ExchangePanel key={JSON.stringify([source.authorizationRevision,exchangeMessage.fence.key,exchangeMessage.fence.conversation_id,exchangeMessage.exchange.id])} source={source} scope={exchangeMessage.fence} reference={exchangeMessage.exchange} entries={entries} roster={participants} language={language} w={w} onClose={()=>setExchange(null)}/>}
    {work.dialog}</>
}

/** Resolve peers outside the loaded roster with one captured read in flight. */
function useExchangeParticipants(source:SourceClient|undefined,roster:readonly W.ProjectAssistantBot[]|undefined,peers:readonly ExchangeScope[]) {
  const missingByKey=new Map<string,ExchangeScope>()
  for(const peer of peers){
    if(exchangeBot(roster,peer))continue
    missingByKey.set(JSON.stringify({key:peer.key,project:peer.project}),{key:peer.key,project:peer.project,conversation_id:peer.conversation_id})
  }
  const missing=JSON.stringify([...missingByKey.entries()].sort(([a],[b])=>a.localeCompare(b)).map(([,party])=>party))
  const revision=source?.authorizationRevision
  const [result,setResult]=useState<{source:SourceClient;revision:string;bots:W.ProjectAssistantBot[]}|null>(null)
  const loaded=result&&result.source===source&&result.revision===revision&&source?.current?.()!==false?result.bots:[]
  // effect-exception(other): Publishes each resolved exchange participant as it arrives, accumulating onto the previous answer.
  useEffect(()=>{
    if(!source||revision===undefined||missing==="[]")return
    const control=new AbortController()
    const bots=[...loaded]
    void (async()=>{
      for(const party of JSON.parse(missing) as ExchangeScope[]){
        if(control.signal.aborted||source.current?.()===false||source.authorizationRevision!==revision)return
        if(exchangeBot(bots,party))continue
        try {
          bots.push(await loadExchangeBot(source,party,control.signal))
          if(!control.signal.aborted)setResult({source,revision,bots:[...bots]})
        }catch{/* A missing or inaccessible profile keeps its fallback label. */}
      }
    })()
    return()=>control.abort()
  },[source,revision,missing])
  return loaded
}

const PICTURE_EXTENSIONS:Record<string,string>={"image/png":"png","image/jpeg":"jpg","image/gif":"gif","image/webp":"webp"}
function pictureMediaType(blobType?:string,declared?:string,url?:string):string {
  if(blobType)return blobType
  if(declared)return declared
  const match=url?.match(/^data:([^;,]+)/i)
  return match?match[1].toLowerCase():""
}

/** Each mounted picture owns its request; a source change discards late bytes. */
export function BotPicture({id,mediaType,deleted=false,localURL,source,botKey,w}:{id:string;mediaType?:string;deleted?:boolean;localURL:string|null;source?:SourceClient;botKey?:W.ProjectAssistantBotKey;w:Words}){
  const [result,setResult]=useState<{source:SourceClient;id:string;machine:string;bot:string;url?:string;mediaType?:string;error?:string}|null>(null)
  const [attempt,setAttempt]=useState(0)
  const [openURL,setOpenURL]=useState<string|null>(null)
  const machine=botKey?.machine_id??"",bot=botKey?.bot_id??""
  // effect-exception(object-url): Owns and revokes the picture's object URL.
  useEffect(()=>{
    if(deleted||localURL||!source?.attachment||!machine||!bot)return
    const controller=new AbortController();let objectURL:string|undefined
    setResult(null)
    void source.attachment({machine_id:machine,bot_id:bot},id,controller.signal).then(blob=>{
      if(!controller.signal.aborted){objectURL=URL.createObjectURL(blob);setResult({source,id,machine,bot,url:objectURL,mediaType:blob.type})}
    },error=>{if(!controller.signal.aborted)setResult({source,id,machine,bot,error:errorCode(error)})})
    return()=>{controller.abort();if(objectURL)URL.revokeObjectURL(objectURL)}
  },[deleted,localURL,source,machine,bot,id,attempt])
  const current=result?.source===source&&result?.id===id&&result?.machine===machine&&result?.bot===bot?result:null
  const url=localURL??current?.url
  const activeURL=deleted?null:(url??null)
  if(openURL!==null&&openURL!==activeURL)setOpenURL(null)
  const open=openURL!==null&&openURL===activeURL
  const mime=pictureMediaType(current?.mediaType,mediaType,url)
  const ext=PICTURE_EXTENSIONS[mime]??"bin"
  const save=()=>{
    if(!url||source?.current?.()===false)return
    const a=document.createElement("a")
    a.href=url;a.download=`${id.replace(/[\/\\]/g,"_")}.${ext}`;a.click()
  }
  if(deleted)return <span className="pa-picture-missing pa-file-deleted" role="status">{w.fileDeleted}</span>
  return url?<><button type="button" className="pa-picture-open" aria-label={w.picture} onClick={()=>setOpenURL(url)}><img src={url} alt={w.picture} loading="lazy"/></button>{open&&<ImagePreviewDialog title={w.picture} url={url} w={w} canDownload={true} onDownload={save} onClose={()=>setOpenURL(null)}/>}</>:<span className="pa-picture-missing" role="status">{current?.error?<>{w.pictureUnavailable} ({current.error}) <button type="button" onClick={()=>setAttempt(n=>n+1)}>{w.retry}</button></>:source?.attachment?w.pictureLoading:w.picture}</span>
}

/** A message shown folded: a decision card's answer, or a held work review. */
function foldedMessageBody(message:W.ProjectAssistantMessage,w:Words){
  const reply=decisionReplyOf(message)
  if(reply)return <DecisionReplyBody reply={reply} w={w}/>
  if(message.notice?.key==="discovery_handoff")return <p>{discoveryWord("handoff")}</p>
  if(supplementOf(message))return <SupplementBody text={message.text} w={w}/>
  if(workReviewNotice(message)?.key==="work_review_held"){
    const review=workReviewHeldSummary(message,w)
    return review.details?<details><summary>{review.text}</summary><p>{review.details}</p></details>:<p>{review.text}</p>
  }
  return null
}

/** Another Bot's addition to a request reads as that Bot speaking; a long one folds after six lines. */
function SupplementBody({text,w}:{text:string;w:Words}){
  const [open,setOpen]=useState(false)
  const long=text.split("\n").length>6||text.length>360
  return <>
    <div className="pa-supplement-body" data-open={open||!long||undefined}><BotMessageMarkdown text={text} w={w}/></div>
    {long&&<button type="button" className="pa-supplement-toggle" aria-expanded={open} onClick={()=>setOpen(value=>!value)}>{open?w.supplementShowLess:w.supplementShowAll}</button>}
  </>
}

/** A person's answer to a decision card: the card it answered, then the reply. */
function DecisionReplyBody({reply,w}:{reply:{question:string;answer:string};w:Words}){
  return <div className="pa-decision-reply">
    <span className="pa-decision-reply-label">{w.decisionReplyLabel}</span>
    <p className="pa-decision-reply-answer">{reply.answer}</p>
    {reply.question&&<details className="pa-decision-reply-question">
      <summary>{w.decisionReplyQuestion.replace("{text}",reply.question)}</summary>
      <p>{reply.question}</p>
    </details>}
  </div>
}

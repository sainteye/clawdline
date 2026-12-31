import type {OpenWorkDestination} from "./work-destination"
import { useCallback, useEffect, useMemo, useRef, useState } from "react"
import type * as W from "@clawdline/contract"
import type { ConnectionLightState } from "../connection-state"
import type { RosterFailure, RosterScreenEvidence, SourceClient } from "./client"
import { authorized, command, errorCode, rosterReadCode } from "./client"
import { useBotDestination } from "./useBotDestination"
import {useProjectCatalog,type ProjectCatalogCache} from "./project-catalog"
import { markConversationRead, canMarkConversationRead, hasUnreadNews } from "./conversation-read"
import { rosterIcon } from "./roster-icons"
import { useRosterFeedback } from "./roster-feedback"
import { RosterActionDialog, type RosterPrompt } from "./RosterActionDialog"
import type { PaMenuItem } from "./PaMenu"
import { BotRoster } from "./BotRoster"
import { FallbackSourceScope } from "./FallbackSettings"
import { BotCreate } from "./BotCreate"
import { BotsSettingsModal, sharedSettingsProjects } from "./BotsSettingsModal"
import { settingsMachine } from "./settings-machine"
import { HiddenBots } from "./HiddenBots"
import { Chat, EventRefreshMs } from "./Chat"
import { createRosterReconnect, followLiveRoster } from "./live-roster"
import { readSnapshotRoster, serialSnapshotRefresh, followSnapshotRoster } from "./snapshot-roster"
import { botIdentity, canRead, canWrite, createViewState, mergeRoster, type ViewState } from "./view-state"
import { words } from "./words"
import { retryableSourceError } from "./source-errors"
import { matchesRosterQuery, snapshotRosterQuery } from "./roster-search"
import { RosterMessageSearch } from "./MessageSearchResults"
import { useKnownBots } from "./known-bots"
import { useSettledQuery } from "./use-message-search"
import { firstCallableBot } from "./roster-conversations"
import { emptyRosterState, getRosterState } from "./roster-state"
import { TowerSlot, savedBotsView, saveBotsView, type BotsView } from "./tower/TowerSlot"
import { useSheetSwipe } from "./tower/sheet-swipe"
import { requestStatusRefresh } from "../status-refresh"
import { charterAppearances, personalWorkspaceNames, useCharterView } from "./useCharterView"
import type { CharterProject } from "./charter-api"
import "./styles.css"
import { ControlIcon } from "../ui/ControlIcon.js"
import { personalBotsIcon, withPersonalBotsMark } from "./roster-project-filter"

function botProjectIcon(icons: ReadonlyMap<string, W.Icon>, bot: W.ProjectAssistantBot): W.Icon | undefined {
  return bot.project.kind === "personal" ? personalBotsIcon : icons.get(JSON.stringify([bot.key.machine_id, bot.project.project_id]))
}

type CachedRoster = Readonly<Record<string, {revision:string;items:readonly W.ProjectAssistantBotSummary[]}>>

export interface BotsProps {
  cachedRoster?:CachedRoster
  catalogCache?:ProjectCatalogCache
  onRosterRefused?:(source:SourceClient)=>void
  onRosterUnavailable?:(evidence:RosterScreenEvidence)=>void
  /** completeSources: sources whose whole unfiltered roster is loaded, so the host badge can adopt it. */
  onRosterObserved?:(items:readonly W.ProjectAssistantBotSummary[],loadedSources:readonly string[],completeSources:readonly string[])=>void
  sources: readonly SourceClient[]
  connection?: ConnectionLightState
  onClose:()=>void
  language?:string
  /** Authenticated account namespace and reader principal, supplied by the integration host. */
  accountKey?:string
  readerID?:string
  viewState?:ViewState
  returnFocus?:HTMLElement|null
  onOpenWork?:OpenWorkDestination
  /** The shell may own route history instead. A mount always begins with no selection. */
  manageHistory?:boolean
  onSelectionChange?:(key:W.ProjectAssistantBotKey|null)=>void
  voiceShortcut?:number
  /** One Bot to open at mount, by its stable key (the Sessions list's dispatch frame). */
  openBot?:W.ProjectAssistantBotKey
}
interface SourcePage {revision:string;query:string;requestQuery:string;items:W.ProjectAssistantBotSummary[];cursor:string;statuses:W.ProjectAssistantSourceStatus[];error:string;failure?:RosterFailure;loadedPages?:number;checked?:number;waitingForConnection?:boolean}
type SourcePages=Record<string,SourcePage>

/** The host's last complete list can paint early. Only a source response can grant authority. */
function cachedRosterRows(sources:readonly SourceClient[],cached:CachedRoster|undefined,pages:SourcePages) {
  const rows=new Map<string,W.ProjectAssistantBotSummary[]>()
  if (!cached) return rows
  for (const source of sources) {
    const saved=cached[source.machineID]
    if (saved?.revision!==source.authorizationRevision) continue
    const page=pages[source.machineID]
    if (page?.revision===source.authorizationRevision &&
      (!retryableSourceError(page.error)||page.statuses.length||page.items.length)) continue
    const items=saved.items.filter(item=>!item.bot.hidden&&canRead(item.source)).map(item=>({
      ...item,source:{...item.source,state:"offline" as const,fresh:false,writable:false},
    }))
    if (items.length) rows.set(source.machineID,items)
  }
  return rows
}

function visibleRoster(sources:readonly SourceClient[],cached:CachedRoster|undefined,pages:SourcePages) {
  const cachedRows=cachedRosterRows(sources,cached,pages)
  const sourceRows=Object.entries(pages).filter(([id,page])=>sources.some(source=>source.machineID===id&&source.authorizationRevision===page.revision)).map(([,page])=>page.items)
  return { allItems:mergeRoster([...sourceRows,...cachedRows.values()]), cachedSources:new Set(cachedRows.keys()) }
}

function snapshotPage(source:SourceClient,response:Awaited<ReturnType<typeof readSnapshotRoster>>,
  status:W.ProjectAssistantSourceStatus|undefined,previous:SourcePage|undefined,
  query:string,requestQuery:string,append:boolean,coverage:number,checked:number):SourcePage {
  const statuses=status?[status]:[]
  const items=status&&canRead(status)
    ? response.items.filter(item=>item.bot.key.machine_id===source.machineID&&canRead(item.source)).map(item=>({...item,source:status}))
    : []
  const extending=!!status&&canRead(status)&&append&&previous?.revision===source.authorizationRevision&&previous.query===query&&previous.requestQuery===requestQuery
  return {revision:source.authorizationRevision,query,requestQuery,statuses,
    items:extending?mergeRoster([previous.items,items]):items,cursor:response.cursor,
    loadedPages:append?coverage+response.loadedPages:response.loadedPages,error:"",checked}
}

function failedSnapshotPage(previous:SourcePage|undefined,
  attempt:Pick<SourcePage,"revision"|"query"|"requestQuery"|"error"|"failure"|"checked"|"waitingForConnection">):SourcePage {
  const denied=["pa_revoked","pa_scope_denied","pa_unpaired","pa_disabled"].includes(attempt.error)
  const sameSource=!denied&&previous?.revision===attempt.revision
  const sameQuery=sameSource&&previous.query===attempt.query&&previous.requestQuery===attempt.requestQuery
  const stale={fresh:false,writable:false}
  return {...attempt,
    items:sameQuery?previous.items.map(item=>({...item,source:{...item.source,...stale}})):[],
    cursor:sameQuery?previous.cursor:"",
    loadedPages:sameQuery?previous.loadedPages:undefined,
    statuses:sameSource?previous.statuses.map(status=>({...status,...stale})):[],
  }
}

/** A settled live roster, or a whole unfiltered snapshot, holds every row the badge counts. */
function completeRosterSources(pages:SourcePages,livePending:Record<string,boolean>,loaded:readonly string[]) {
  return loaded.filter(id=>!livePending[id]&&!pages[id].requestQuery&&!pages[id].cursor)
}

function useManualRosterRefresh(sources:readonly SourceClient[],pages:SourcePages) {
  const [rosterRetry,setRosterRetry]=useState(0)
  const manualRefresh=useRef<{attempt:number;promise:Promise<void>;resolve:()=>void}|null>(null)
  const refreshRoster=useCallback(()=>{
    if(manualRefresh.current)return manualRefresh.current.promise
    const attempt=rosterRetry+1
    let resolve!:()=>void
    const promise=new Promise<void>(done=>{resolve=done})
    manualRefresh.current={attempt,promise,resolve}
    requestStatusRefresh()
    setRosterRetry(attempt)
    return promise
  },[rosterRetry])
  useEffect(()=>{
    const refresh=manualRefresh.current
    if(!refresh||refresh.attempt!==rosterRetry||!sources.every(source=>{
      const page=pages[source.machineID]
      return page?.revision===source.authorizationRevision&&page.checked===refresh.attempt
    }))return
    manualRefresh.current=null
    refresh.resolve()
  },[pages,rosterRetry,sources])
  useEffect(()=>()=>manualRefresh.current?.resolve(),[])
  return {rosterRetry,refreshRoster}
}

function rosterIsLoading(connection:ConnectionLightState,readable:boolean,sources:readonly SourceClient[],pages:SourcePages,
  snapshotPending:ReadonlySet<SourceClient>,livePending:Record<string,boolean>) {
  if(!readable&&(connection==="connecting"||connection==="retrying"))return true
  return sources.some(source=>{
    const page=pages[source.machineID]
    // The failed read made before reconnection is superseded by a fresh attempt.
    return snapshotPending.has(source)||livePending[source.machineID]||page?.revision!==source.authorizationRevision||
      (connection==="live"&&page.waitingForConnection)
  })
}

function useRosterRecovery(sources:readonly SourceClient[],connection:ConnectionLightState,pages:{current:SourcePages},
  live:{current:ReadonlyMap<SourceClient,()=>void>},snapshots:{current:ReadonlyMap<SourceClient,(append?:boolean)=>Promise<void>>},
  wakeCatalog:()=>void) {
  const previous=useRef({connection,offline:new Set<SourceClient>(),pending:new Set<SourceClient>()})
  useEffect(()=>{
    // A machine can return or publish its descriptor without replacing its authorized client or changing the fleet connection.
    const offline=new Set(sources.filter(source=>source.capabilityGap?.()==="offline"))
    const pending=new Set(sources.filter(source=>source.capabilityGap?.()==="pending"))
    const before=previous.current
    previous.current={connection,offline,pending}
    const reconnected=connection==="live"&&before.connection!=="live"
    const described=sources.some(source=>before.pending.has(source)&&!pending.has(source))
    if(reconnected||described)wakeCatalog()
    for(const source of sources){
      const returned=before.offline.has(source)&&!offline.has(source)
      const ready=before.pending.has(source)&&!pending.has(source)
      if(!reconnected&&!returned&&!ready)continue
      const page=pages.current[source.machineID]
      if(page?.revision!==source.authorizationRevision)continue
      const needsWritable=ready&&!page.error&&!page.statuses.some(canWrite)
      if(!needsWritable&&!retryableSourceError(page.error))continue
      const retry=live.current.get(source)??snapshots.current.get(source)
      void retry?.()
    }
  },[sources,connection,pages,live,snapshots,wakeCatalog])
}

export function Bots({sources,cachedRoster,catalogCache,onRosterRefused,connection="live",onClose,language="en",accountKey,readerID,viewState,returnFocus,onOpenWork,onRosterObserved,onRosterUnavailable,manageHistory=false,onSelectionChange,voiceShortcut=0,openBot}:BotsProps) {
  const w=words(language),[selected,setSelected]=useState<string|null>(null),[typed,setQuery]=useState(""),query=useSettledQuery(typed),[machine,setMachine]=useState("")
  const [pages,setPages]=useState<SourcePages>({}),[creating,setCreating]=useState(false),[botsSettings,setBotsSettings]=useState(false)
  const {rosterRetry,refreshRoster}=useManualRosterRefresh(sources,pages)
  const [snapshotPending,setSnapshotPending]=useState<ReadonlySet<SourceClient>>(()=>new Set(sources))
  const [rosterPrompt,setRosterPrompt]=useState<RosterPrompt|null>(null)
  const {rosterNotice,setRosterNotice,newSessionCount,notifyRosterEdit}=useRosterFeedback(selected,w)
  const [profileRequest,setProfileRequest]=useState<{id:string;count:number}|null>(null)
  useEffect(()=>{setProfileRequest(request=>request?.id===selected?request:null)},[selected])
  const [groupOpen,setGroupOpen]=useState(false)
  const [savedView,setSavedView]=useState<BotsView|null>(savedBotsView)
  const changeView=(next:BotsView)=>{setSavedView(next);saveBotsView(next)}
  const narrow=useNarrow()
  const [rosterHover,setRosterHover]=useState<string|null>(null)
  const [groupRoute,setGroupRoute]=useState<string|null>(null)
  const selectedRef=useRef(selected);selectedRef.current=selected
  const selectBotRef=useRef<(item:W.ProjectAssistantBotSummary)=>void>(()=>{})
  const [livePending,setLivePending]=useState<Record<string,boolean>>({})
  // Existing browser preferences still guide the voice shortcut.
  const leadPreferenceKey=JSON.stringify(["clawdline.defaultLead",accountKey??"local",readerID??""])
  const [preferredLead,setPreferredLead]=useState("")
  useEffect(()=>{try{setPreferredLead(localStorage.getItem(leadPreferenceKey)??"")}catch{setPreferredLead("")}},[leadPreferenceKey])
  const [callTarget,setCallTarget]=useState<{key:string;request:number}|null>(null)
  const handledShortcut=useRef(0)
  const host=useRef<HTMLDivElement>(null),sourceRef=useRef(sources),closeRef=useRef(onClose),selectRef=useRef(onSelectionChange)
  sourceRef.current=sources;closeRef.current=onClose;selectRef.current=onSelectionChange
  const current=useCallback(()=>sourceRef.current,[])
  const authorization=sources.map(s=>JSON.stringify([s.machineID,s.authorizationRevision])).join("|")
  const {allItems,cachedSources}=visibleRoster(sources,cachedRoster,pages),known=useKnownBots(allItems,cachedRoster,sources,!!query.trim())
  const botNav=useBotDestination({openBot,allItems,cachedSources,pages,authorization,selected,onSelect:item=>selectBotRef.current(item),
    setQuery,setMachine,setCreating,setBotsSettings,setRosterPrompt,setGroupOpen,setGroupRoute})
  const {projectNames,projectIcons,wakeCatalog}=useProjectCatalog(sources,current,authorization,connection,rosterRetry,catalogCache,allItems)
  const namespace=accountKey??authorization
  const view=useMemo(()=>{if(viewState)return viewState;try{return createViewState(window.localStorage)}catch{return createViewState()}},[viewState,namespace])
  const historyID=useRef(typeof crypto!=="undefined"?crypto.randomUUID():"")
  const lastSelected=useRef<string|null>(null)
  const snapshotLoaders=useRef(new Map<SourceClient,(append?:boolean)=>Promise<void>>())
  const rosterReconnects=useRef(new Map<SourceClient,()=>void>())
  const deniedSnapshots=useRef(new Set<SourceClient>())
  const connectionRef=useRef(connection);connectionRef.current=connection
  const pagesRef=useRef(pages);pagesRef.current=pages
  useEffect(()=>{
    const loaded=Object.entries(pages).filter(([id,p])=>!p.error&&sources.some(s=>s.machineID===id&&s.authorizationRevision===p.revision)).map(([id])=>id)
    if(loaded.length)onRosterObserved?.(allItems,loaded,completeRosterSources(pages,livePending,loaded))
  },[pages,livePending,authorization,onRosterObserved])
  const matching=allItems.filter(i=>matchesRosterQuery(i,query,projectNames))
  const items=matching.filter(i=>!i.bot.hidden),hiddenItems=matching.filter(i=>i.bot.hidden)
  const unhide=async(item:W.ProjectAssistantBotSummary)=>{const source=sources.find(s=>s.machineID===item.bot.key.machine_id);if(!source?.setHidden)return;await authorized(source,current,s=>source.setHidden!({command:command(item.bot.key,"visibility"),hidden:false},s),new AbortController().signal);void load()}
  const callableLeads=sources.flatMap(source=>allItems.filter(item=>item.bot.key.machine_id===source.machineID&&item.bot.lead&&!item.bot.hidden&&canWrite(item.source)))
  const availableLead=callableLeads.find(item=>botIdentity(item.bot.key)===preferredLead)??callableLeads[0]
  const statuses=Object.entries(pages).flatMap(([id,p])=>!p.error&&sources.some(s=>s.machineID===id&&s.authorizationRevision===p.revision)?p.statuses:[])
  const scopedSources=sources.filter(source=>!machine||source.machineID===machine)
  const readableRoster=statuses.some(status=>(!machine||status.machine_id===machine)&&canRead(status))
  const rosterLoading=rosterIsLoading(connection,readableRoster,scopedSources,pages,snapshotPending,livePending)
  const rosterUnavailable=!rosterLoading&&!readableRoster
  const reportUnavailable = onRosterUnavailable && ((order: string) => {
    onRosterUnavailable({
      machine: machine || null,
      source_count: scopedSources.length,
      searching: query.trim().length > 0,
      order,
      online: navigator.onLine,
      sources: scopedSources.map(source => {
        const page = pages[source.machineID]
        if (page?.revision !== source.authorizationRevision) return `${source.machineID}|no_answer`
        const failure = page.failure
        return [source.machineID, page.error || "not_readable", failure?.stage, failure?.transport_code,
          failure?.status, failure?.request_seq, failure?.api_level].join("|")
      }),
    })
  })
  // The tower shows every visible Bot of the chosen machine; search narrows only the list.
  const towerItems=allItems.filter(i=>!i.bot.hidden&&(!machine||i.bot.key.machine_id===machine))
  // Until the person chooses, a desktop with Bots opens on the tower; a phone opens on the list.
  const botsView:BotsView=savedView??(!narrow&&towerItems.length>0?"tower":"list")
  // A typed search shows matching rows and chats in place of the tower picture.
  const tower=botsView==="tower"&&!query.trim()&&(!rosterUnavailable||towerItems.length>0)?<TowerSlot items={towerItems} highlight={narrow?null:rosterHover} w={w} language={language} paused={groupOpen} onList={()=>changeView("list")} onSelect={item=>select(item)} loading={rosterLoading} sources={sources} current={current} projectName={item=>item.bot.project.kind==="personal"?w.personalWorkspace:projectNames.get(JSON.stringify([item.bot.key.machine_id,item.bot.project.project_id]))} projectIcon={item=>botProjectIcon(projectIcons,item.bot)}/>:undefined
  const selectedItem=known.find(i=>botIdentity(i.bot.key)===selected)
  const selectedSource=selectedItem?sources.find(s=>s.machineID===selectedItem.bot.key.machine_id):undefined
  const machineNames=new Map(sources.map(s=>[s.machineID,s.machineName??""] as [string,string]))
  const load=useCallback(async(append=false,source?:SourceClient)=>{
    if(source){await snapshotLoaders.current.get(source)?.(append);return}
    await Promise.all([...snapshotLoaders.current.values()].map(refresh=>refresh(append)))
  },[])
  // Live sources publish absolute unread counts. Snapshot sources read them back
  // after the observed cursor is acknowledged, including arrivals during the write.
  const refreshAfterRead=async(source:SourceClient)=>{
    if(current().includes(source))await load(false,source)
  }
  const searchProjectNames=query?projectNames:null
  // effect-exception(edited-state): Per-source snapshot roster loaders with cursor paging and merges into the shared pages map that the live roster also writes.
  useEffect(()=>{
    const control=new AbortController()
    const loaders=new Map<SourceClient,(append?:boolean)=>Promise<void>>(),pending=new Set<SourceClient>()
    deniedSnapshots.current.clear()
    for(const source of current()) {
      if(source.canRoster?.()&&source.subscribeRoster)continue
      const requestQuery=searchProjectNames?snapshotRosterQuery(source.machineID,query,searchProjectNames):""
      const previous=pagesRef.current[source.machineID]
      if(previous?.revision!==source.authorizationRevision||previous.query!==query||previous.requestQuery!==requestQuery||previous.error)pending.add(source)
      loaders.set(source,serialSnapshotRefresh(async append=>{
        if(deniedSnapshots.current.has(source)||!current().includes(source))return
        const previous=pagesRef.current[source.machineID],sameQuery=previous?.query===query&&previous.requestQuery===requestQuery,cursor=append&&previous?.revision===source.authorizationRevision&&sameQuery?previous.cursor:""
        if(append&&!cursor)return
        if(append)setSnapshotPending(old=>new Set(old).add(source))
        let failure: RosterFailure | undefined
        try {
          const coverage=previous?.revision===source.authorizationRevision&&sameQuery?previous.loadedPages??1:1
          const response=await readSnapshotRoster(source,current,requestQuery,append?1:coverage,control.signal,cursor,evidence=>{failure=evidence})
          if(control.signal.aborted||!current().includes(source))return
          const own=response.sources.find(s=>s.machine_id===source.machineID)
          if (!own||!canRead(own)) onRosterRefused?.(source)
          setPages(old=>({...old,[source.machineID]:snapshotPage(source,response,own,old[source.machineID],query,requestQuery,append,coverage,rosterRetry)}))
        } catch (error) {
          if (control.signal.aborted || !current().includes(source)) return
          const code = rosterReadCode(error)
          const retryable=retryableSourceError(code)
          if (!retryable) {
            deniedSnapshots.current.add(source)
            onRosterRefused?.(source)
          }
          const waitingForConnection=retryable&&connectionRef.current!=="live"
          setPages(old=>({...old,[source.machineID]:failedSnapshotPage(old[source.machineID],{
            revision:source.authorizationRevision,query,requestQuery,error:code,failure,checked:rosterRetry,waitingForConnection,
          })}))
        } finally {
          if(!control.signal.aborted)setSnapshotPending(old=>{
            if(!old.has(source))return old
            const pending=new Set(old)
            pending.delete(source)
            return pending
          })
        }
      },control.signal))
    }
    snapshotLoaders.current=loaders
    setSnapshotPending(pending)
    if(selected)void load()
    return()=>control.abort()
  },[authorization,query,current,searchProjectNames,load,rosterRetry,onRosterRefused])
  useEffect(()=>{
    if(botNav.reconcileAuthorization(selectedRef.current,current()))setSelected(null)
    setPages(old=>Object.fromEntries(Object.entries(old).filter(([id,page])=>
      current().some(source=>source.machineID===id&&source.authorizationRevision===page.revision))))
    setMachine(was=>current().some(source=>source.machineID===was)?was:"")
  },[authorization,current,botNav.reconcileAuthorization])
  // effect-exception(stream): Follows each snapshot roster on events with its own cadence through followSnapshotRoster.
  useEffect(()=>{
    if(selectedItem)return
    const observers:AbortController[]=[]
    // Each source owns its refresh cadence and in-flight read. A slow source
    // cannot hold up successful machines or cause overlapping retries.
    for(const [source,refresh] of snapshotLoaders.current) {
      if(deniedSnapshots.current.has(source))continue
      const control=new AbortController()
      observers.push(control)
      followSnapshotRoster(async()=>{
        await refresh()
        if(deniedSnapshots.current.has(source))control.abort()
      },control.signal,EventRefreshMs,document,window,{readOnEntry:true})
    }
    return()=>{for(const control of observers)control.abort()}
  },[Boolean(selectedItem),authorization,query,searchProjectNames,rosterRetry])
  // effect-exception(stream): Subscribes to each live roster stream with reconnects.
  useEffect(()=>{
    const control=new AbortController()
    const reconnects=new Map<SourceClient,()=>void>()
    rosterReconnects.current=reconnects
    setLivePending({})
    for(const source of sources) {
      if(!source.canRoster?.()||!source.subscribeRoster)continue
      const reconnect=createRosterReconnect()
      reconnects.set(source,reconnect.retry)
      void followLiveRoster(source,current,control.signal,EventRefreshMs,value=>{
        if(control.signal.aborted||!current().includes(source))return
        const waitingForConnection=value.retryable&&connectionRef.current!=="live"
        setLivePending(old=>({...old,[source.machineID]:value.pending}))
        setPages(old=>{
          const previous=old[source.machineID]?.revision===source.authorizationRevision?old[source.machineID]:undefined
          const items=value.items??(value.error?previous?.items.map(i=>({...i,source:{...i.source,fresh:false,writable:false}})):previous?.items)??[]
          return {...old,[source.machineID]:{revision:source.authorizationRevision,query:"",requestQuery:"",items,cursor:"",statuses:value.statuses??previous?.statuses??[],error:value.error,checked:value.pending?previous?.checked:rosterRetry,waitingForConnection}}
        })
      },reconnect.wait)
    }
    return()=>control.abort()
  },[sources,current,rosterRetry])
  useRosterRecovery(sources,connection,pagesRef,rosterReconnects,snapshotLoaders,wakeCatalog)
  const writeHistory=(bot:string|null,group:string|null,replace:boolean,charter:CharterProject|null=null)=>{
    const current=history.state
    const depth=current?.paView===historyID.current?(current.paDepth??1):1
    // A member chat is a step above its group. Switching conversations on
    // desktop replaces only the current step and keeps the actual depth.
    const state={...current,paView:historyID.current,paBot:bot,paGroup:group,paCharter:charter,paDepth:depth+(replace?0:1)}
    if(replace)history.replaceState(state,"")
    else history.pushState(state,"")
  }
  const chatOpened=useRef<{ id: string; at: number } | null>(null),charter=useCharterView({sources,current,statuses,projectNames,personalNames:personalWorkspaceNames(allItems),appearances:charterAppearances(allItems),w,language,narrow,manageHistory,historyID,writeHistory,selected,groupOpen,
    setSettings:setBotsSettings,clear:{setSelected,setDestination:botNav.clearDestination,setGroupRoute,selectRef,lastSelected}})
  const select=(item:W.ProjectAssistantBotSummary,fromGroup=false)=>{
    if(cachedSources.has(item.bot.key.machine_id))return
    const id=botIdentity(item.bot.key)
    botNav.noteSelected(sourceRef.current,item.bot.key)
    if (selected !== id) chatOpened.current={id,at:performance.now()}
    lastSelected.current=id
    setSelected(id);selectRef.current?.(item.bot.key)
    if(manageHistory){
      const previous=history.state
      const group=fromGroup&&previous?.paView===historyID.current?previous.paGroup??null:null
      setGroupRoute(group)
      writeHistory(id,group,previous?.paView===historyID.current&&!!(previous.paBot||previous.paGroup&&!fromGroup))
    }
  }
  selectBotRef.current=select
  const removeFromList=(key:W.ProjectAssistantBotKey)=>{
    const id=botIdentity(key)
    if(selected===id)back()
    setPages(old=>Object.fromEntries(Object.entries(old).map(([machine,p])=>[machine,{...p,items:p.items.filter(i=>botIdentity(i.bot.key)!==id)}])))
  }
  // As in Codync the new Bot is confirmed by name and project, but the person
  // stays where they are until they choose to open it.
  const created=(bot:W.ProjectAssistantBot)=>{
    setCreating(false)
    const project=bot.project.kind==="personal"?w.personalWorkspace:projectNames.get(JSON.stringify([bot.key.machine_id,bot.project.project_id]))??""
    const template=project?w.botCreatedIn:w.botCreated
    const text=template.replace(/\{(name|project)\}/g,(_,field)=>field==="name"?bot.name:project)
    setRosterNotice({text,open:bot.key})
    void load()
  }
  const openCreated=(key:W.ProjectAssistantBotKey)=>{
    setRosterNotice(null)
    const row=allItems.find(item=>botIdentity(item.bot.key)===botIdentity(key))
    if(row)select(row)
    else botNav.queueDestination({bot:key.bot_id,machine:key.machine_id,conversation:"",decision:"",message:""})
  }
  const updateBot=(bot:W.ProjectAssistantBot)=>setPages(old=>Object.fromEntries(Object.entries(old).map(([id,p])=>[id,{...p,items:p.items.map(i=>botIdentity(i.bot.key)===botIdentity(bot.key)?{...i,bot}:i)}])))
  const withBot=<T,>(item:W.ProjectAssistantBotSummary,action:(source:SourceClient,signal:AbortSignal)=>Promise<T>,signal?:AbortSignal)=>{
    const source=sources.find(client=>client.machineID===item.bot.key.machine_id)
    if(!source)return Promise.reject(new Error("Source unavailable"))
    return authorized(source,current,s=>action(source,s),signal??new AbortController().signal)
  }
  const changeRoster=async(item:W.ProjectAssistantBotSummary,roster:W.ProjectAssistantRosterEdit,signal?:AbortSignal)=>{
    const result=await withBot(item,async(source,s)=>{
      const {bot}=await authorized(source,current,s=>source.get(item.bot.key,s),s)
      // The source checks the version captured by this read at publication.
      return authorized(source,current,s=>source.edit({command:command(item.bot.key,"edit"),settings:{
        expected_version:bot.version,name:bot.name,appearance:bot.appearance,instructions:bot.instructions.text,roster
      }},s),s)
    },signal)
    updateBot(result.bot)
    notifyRosterEdit(botIdentity(item.bot.key),roster.fresh_context)
  }
  const runRoster=(action:()=>Promise<void>)=>{
    setRosterNotice(null)
    void Promise.resolve().then(action).catch(error=>setRosterNotice({text:`${w.unavailable} (${errorCode(error)})`,error:true}))
  }
  const updateSidebar=(item:W.ProjectAssistantBotSummary,roster:W.ProjectAssistantRosterEdit)=>runRoster(()=>changeRoster(item,roster))
  const applyPrompt=async(prompt:RosterPrompt,name:string,signal:AbortSignal)=>{
    switch(prompt.action){
      case "section": await changeRoster(prompt.item,{section:{name}},signal);break
      case "new-session": await changeRoster(prompt.item,{fresh_context:true},signal);break
      case "delete":
        await withBot(prompt.item,(source,s)=>source.deleteBot!({command:command(prompt.item.bot.key,"delete")},s),signal)
        removeFromList(prompt.item.bot.key)
    }
  }
  const botActions=(item:W.ProjectAssistantBotSummary):PaMenuItem[]=>{
    const {bot}=item, id=botIdentity(bot.key), source=sources.find(client=>client.machineID===bot.key.machine_id)
    const writable=!!source&&canWrite(item.source), modern=writable&&source.canRosterActions?.()===true
    const manage=writable&&source.canManage?.()===true
    return [
      {id:"read",label:w.rosterMarkRead,icon:rosterIcon("read"),disabled:!source||!readerID||!hasUnreadNews(item)||!canMarkConversationRead(item.source),onSelect:()=>runRoster(async()=>{
        await withBot(item,(source,s)=>markConversationRead(source,current,bot,readerID!,s))
        await refreshAfterRead(source!)
        setRosterNotice({text:w.readMarked})
      })},
      {id:"profile",label:w.rosterEditProfile,icon:rosterIcon("edit"),disabled:!writable,onSelect:()=>{
        if(selected!==id)select(item)
        setProfileRequest(old=>({id,count:(old?.count??0)+1}))
      }},
      {id:"copy",label:w.rosterCopyID,icon:rosterIcon("copy"),disabled:!navigator.clipboard,onSelect:()=>{
        // Start the clipboard operation while the pointer or key activation is current.
        void navigator.clipboard.writeText(bot.conversation_id).then(()=>setRosterNotice({text:w.rosterCopiedID}),error=>setRosterNotice({text:`${w.unavailable} (${errorCode(error)})`,error:true}))
      }},
      {id:"session",label:w.rosterNewSession,icon:rosterIcon("renew"),disabled:!modern,onSelect:()=>setRosterPrompt({item,action:"new-session"})},
      ...(!bot.lead?[{id:"lead",label:w.rosterSetLead,icon:rosterIcon("lead"),disabled:!modern,onSelect:()=>updateSidebar(item,{designate_lead:true})}]:[]),
      ...(!bot.lead?[{id:"hide",label:w.rosterHide,icon:rosterIcon("hide"),disabled:!manage||!source?.setHidden,onSelect:()=>runRoster(async()=>{
        const result=await withBot(item,(source,s)=>source.setHidden!({command:command(bot.key,"visibility"),hidden:true},s))
        updateBot(result.bot)
        if(selected===id)back()
        setRosterNotice({text:w.rosterUpdated})
      })}]:[]),
      {id:"delete",label:w.deleteBot,icon:rosterIcon("delete"),danger:true,disabled:!manage||!source?.deleteBot,onSelect:()=>setRosterPrompt({item,action:"delete"})}
    ]
  }
  const groupOpened=(key:W.ProjectAssistantBotKey)=>{
    lastSelected.current=null;botNav.noteSelected(sourceRef.current,null)
    setGroupOpen(true);botNav.clearDestination();setSelected(null);selectRef.current?.(null)
    if(manageHistory){
      const id=botIdentity(key),previous=history.state
      setGroupRoute(id)
      writeHistory(null,id,previous?.paView===historyID.current&&!!(previous.paBot||previous.paGroup))
    }
  }
  const groupBack=()=>{
    if(!manageHistory||history.state?.paView!==historyID.current||!history.state.paGroup||history.state.paBot)return false
    history.back()
    return true
  }
  const groupOpenChanged=useCallback((open:boolean)=>{setGroupOpen(open);if(!open)lastSelected.current=null},[])
  useEffect(()=>{
    if(!voiceShortcut||handledShortcut.current===voiceShortcut||rosterLoading)return
    let target: W.ProjectAssistantBotSummary|undefined=selectedItem&&canWrite(selectedItem.source)?selectedItem:availableLead
    if(!target&&!narrow){
      let order=emptyRosterState()
      try{order=getRosterState(namespace,window.localStorage)}catch{/* The list still has its default order. */}
      target=firstCallableBot(allItems,order)
    }
    handledShortcut.current=voiceShortcut
    if(!target){changeView("list");return}
    if(selected!==botIdentity(target.bot.key))select(target)
    setCallTarget({key:botIdentity(target.bot.key),request:voiceShortcut})
  },[voiceShortcut,rosterLoading,selected,selectedItem,availableLead,narrow,namespace,allItems])
  const back=()=>{
    botNav.clearDestination()
    if(manageHistory&&history.state?.paView===historyID.current&&history.state?.paBot){history.back();return}
    botNav.noteSelected(sourceRef.current,null);setSelected(null);selectRef.current?.(null)
  }
  useEffect(()=>{
    const opener=returnFocus??(document.activeElement instanceof HTMLElement?document.activeElement:null)
    const scrollX=window.scrollX,scrollY=window.scrollY
    if(manageHistory&&history.state?.paView!==historyID.current)history.pushState({...history.state,paView:historyID.current,paBot:null,paGroup:null,paDepth:1},"")
    const pop=(event:PopStateEvent)=>{
      const state=event.state
      if(state?.paView!==historyID.current){closeRef.current();return}
      const id=state.paBot??null
      chatOpened.current=null
      const row=Object.values(pagesRef.current).flatMap(page=>page.items).find(item=>botIdentity(item.bot.key)===id)
      botNav.noteSelected(sourceRef.current,row?.bot.key??null)
      setSelected(id);setGroupRoute(state.paGroup??null);selectRef.current?.(row?.bot.key??null)
    }
    if(manageHistory)window.addEventListener("popstate",pop)
    return()=>{window.removeEventListener("popstate",pop);requestAnimationFrame(()=>{if(opener?.isConnected)opener.focus({preventScroll:true});window.scrollTo(scrollX,scrollY)})}
  },[manageHistory])
  // Pointing at or focusing a roster row raises that Bot's tag in the tower beside it.
  useEffect(()=>{
    const root=host.current
    if(!root)return
    const row=(t:EventTarget|null)=>t instanceof Element?t.closest<HTMLElement>(".pa-roster [data-bot-key]")?.dataset.botKey??null:null
    const enter=(e:Event)=>setRosterHover(row(e.target))
    const leave=(e:Event)=>{const next=row((e as PointerEvent|FocusEvent).relatedTarget);setRosterHover(next)}
    root.addEventListener("pointerover",enter);root.addEventListener("pointerout",leave)
    root.addEventListener("focusin",enter);root.addEventListener("focusout",leave)
    return()=>{root.removeEventListener("pointerover",enter);root.removeEventListener("pointerout",leave);root.removeEventListener("focusin",enter);root.removeEventListener("focusout",leave)}
  },[])
  useEffect(()=>{if(!selected&&!groupOpen&&lastSelected.current){const button=[...host.current?.querySelectorAll<HTMLButtonElement>(botsView==="tower"?'.pa-tower [data-bot-key]':'[data-bot-key]')??[]].find(b=>b.dataset.botKey===lastSelected.current);button?.focus({preventScroll:true})}},[selected,groupOpen])
  // On a phone, a chat opened from the tower rises as a bottom sheet over it,
  // so the floor stays in view and another Bot can be tapped from there.
  const towerSheet=narrow&&botsView==="tower"&&!!selectedItem&&!groupOpen
  // Swiped up the sheet fills the screen; down, a full one returns to half and
  // a half one closes like the back button. Each chat opens as a half sheet.
  const [sheetFull,setSheetFull]=useState(false)
  useEffect(()=>{setSheetFull(false)},[selected,towerSheet])
  const swipe=useSheetSwipe(towerSheet,sheetFull,release=>{if(release==="expand")setSheetFull(true);else if(release==="collapse")setSheetFull(false);else back()})
  return <div ref={host} className={`project-assistants pa-shell ${selectedItem||charter.page?"pa-selected":""}${towerSheet?" pa-tower-sheet":""}${towerSheet&&sheetFull?" pa-tower-sheet-full":""}`} lang={language}>
    {charter.summaryReads}
    {rosterNotice&&<div className="pa-roster-notice" data-tone={rosterNotice.error?"error":"ok"} role={rosterNotice.error?"alert":"status"}>
      <span>{rosterNotice.text}</span>{rosterNotice.open&&<button type="button" className="pa-roster-notice-open" onClick={()=>openCreated(rosterNotice.open!)}>{w.openBot}</button>}<button type="button" onClick={()=>setRosterNotice(null)} aria-label={w.close}><ControlIcon name="close"/></button>
    </div>}
    {rosterPrompt&&<RosterActionDialog prompt={rosterPrompt} w={w} onClose={()=>setRosterPrompt(null)} apply={applyPrompt}/>}
    <BotRoster charters={charter.charters} selectedCharter={charter.selectedKey} onOpenCharter={summary=>charter.openCharter(summary.project)} onCreateCharter={charter.createFrom} charterWriters={new Set(statuses.filter(canWrite).map(status=>status.machine_id))} onSettings={sources.length?()=>setBotsSettings(true):undefined} botActions={botActions} saveRoster={updateSidebar} newSection={item=>setRosterPrompt({item,action:"section"})} key={namespace} view={botsView} onView={changeView} tower={narrow?tower:undefined} rosterScope={namespace} sources={sources} groupsItems={allItems} items={items} machines={sources.map(s=>s.machineID)} selected={selected} onOpenGroup={groupOpened} onGroupOpenChange={groupOpenChanged} groupRoute={manageHistory?groupRoute:undefined} onGroupBack={groupBack} query={query} typed={typed} onQuery={setQuery} machine={machine} onMachine={setMachine} onSelect={select} onClose={onClose} onCreate={statuses.some(canWrite)?()=>setCreating(true):undefined} w={w} language={language} loading={rosterLoading} cachedSources={cachedSources} unavailable={rosterUnavailable} onUnavailable={reportUnavailable} onRetry={sources.length?refreshRoster:undefined} onRefresh={refreshRoster} machineNames={machineNames} projectIcons={withPersonalBotsMark(projectIcons,sources.map(s=>s.machineID))} hidden={hiddenItems.length?<HiddenBots items={hiddenItems} onUnhide={item=>void unhide(item).catch(()=>{})} w={w}/>:undefined} onMore={!rosterLoading&&Object.values(pages).some(p=>p.query===query&&!!p.cursor)?()=>void load(true):undefined} projectNames={projectNames}
      messageResults={<RosterMessageSearch sources={sources} query={query} items={known} machineNames={machineNames} w={w} language={language} onOpen={select}/>}/>
    <main className="pa-main" {...(towerSheet?swipe:{})}>{towerSheet&&<div className="pa-sheet-grip" aria-hidden="true"/>}{charter.page??(selectedItem&&selectedSource?<FallbackSourceScope source={selectedSource}><Chat key={JSON.stringify([namespace,selected,selectedSource.authorizationRevision])} summary={selectedItem} pushed={livePending[selectedSource.machineID]===false&&!pages[selectedSource.machineID]?.error} openedAt={chatOpened.current?.id===selected?chatOpened.current.at:undefined} projectNameOf={b=>projectNames.get(JSON.stringify([b.key.machine_id,b.project.project_id]))} projectIconOf={b=>botProjectIcon(projectIcons,b)} voiceShortcut={callTarget?.key===selected?callTarget?.request:undefined} roster={allItems.map(item=>item.bot)} editProfileRequest={profileRequest?.id===selected?profileRequest?.count:undefined} projectName={selectedItem.bot.project.kind==="personal"?w.personalWorkspace:projectNames.get(JSON.stringify([selectedItem.bot.key.machine_id,selectedItem.bot.project.project_id]))} projectIcon={botProjectIcon(projectIcons,selectedItem.bot)} machineName={sources.length>1?machineNames.get(selectedItem.bot.key.machine_id)||w.thisMachine:undefined} source={selectedSource} current={current} accountKey={namespace} readerID={readerID} view={view} w={w} language={language} showBack={groupOpen||botsView==="tower"} backLabel={groupOpen?w.backToGroup:botsView==="tower"?w.towerBack:undefined} onBack={back} onOpenWork={onOpenWork} onRead={()=>void refreshAfterRead(selectedSource)} onDeleted={()=>removeFromList(selectedItem.bot.key)} focusDecision={botNav.decisionTarget?.bot===selected?botNav.decisionTarget.id:undefined} onDecisionFocused={botNav.clearDecisionTarget} focusMessage={botNav.decisionTarget?.bot===selected?botNav.decisionTarget.message:undefined} onMessageFocused={botNav.clearDecisionTarget} onNewSession={()=>setRosterPrompt({item:selectedItem,action:"new-session"})} newSessionCount={newSessionCount} onBotChanged={updateBot} onOpenBot={key=>{const item=allItems.find(i=>i.bot.key.machine_id===key.machine_id&&i.bot.key.bot_id===key.bot_id);if(!item)return;select(item);window.setTimeout(()=>document.querySelector(".pa-decision[data-state=\"pending\"]")?.scrollIntoView({block:"center"}),400)}}/></FallbackSourceScope>:!narrow&&tower?tower:<p className="pa-select-prompt">{w.selectBot}</p>)}</main>
    {botsSettings&&<BotsSettingsModal projects={sharedSettingsProjects(projectNames,w.personalWorkspace)} machines={sources.map(s=>({source:s,name:machineNames.get(s.machineID)||(sources.length>1?s.machineID:w.thisMachine)}))} initialMachine={settingsMachine(sources.map(s=>s.machineID),allItems.map(i=>i.bot.key.machine_id),machine||selectedItem?.bot.key.machine_id)} onClose={()=>setBotsSettings(false)} charter={charter.settings}/>}
    {creating&&<BotCreate sources={sources} machineNames={machineNames} current={current} w={w} onClose={()=>setCreating(false)} onCreated={created}/>}
  </div>
}

/** The phone layout puts the tower in the roster; wider screens use the main pane. */
function useNarrow() {
  const query=typeof matchMedia==="function"?matchMedia("(max-width:700px)"):undefined
  const [narrow,setNarrow]=useState(!!query?.matches)
  useEffect(()=>{
    if(!query)return
    const change=()=>setNarrow(query.matches)
    query.addEventListener("change",change)
    return()=>query.removeEventListener("change",change)
  },[])
  return narrow
}

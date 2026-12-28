import type {WorkDestination} from "../project-assistants/work-destination"
import { subscribe } from "../bus/bus.ts"
import { OPEN_BOT } from "../bus/channels.ts"
import { useCallback, useEffect, useRef, useState, useSyncExternalStore, type Dispatch, type SetStateAction } from "react"
import { useEvery } from "../reads/hooks.js"
import type * as W from "@clawdline/contract"
import type { ConnectionLightState } from "../connection-state.js"
import { onStatusRefresh } from "../status-refresh.js"
import { Bots } from "../project-assistants/Bots.js"
import { browserBotVoiceAvailable } from "../project-assistants/BotVoicePanel"
import { botCallAudioAvailable } from "../project-assistants/bot-call-audio.js"
import { BotOrb } from "../project-assistants/BotOrb.js"
import { useBotsWindowViewport } from "../project-assistants/window-viewport.js"
import { canRead } from "../project-assistants/view-state.js"
import { useDispatchedWorkShown } from "../project-assistants/dispatched-work-preference.js"
import { ProjectAssistantRegistry, assistantBadge, PROJECT_ASSISTANTS_API_LEVEL } from "../cloud/project-assistants.js"
import type { PageModule } from "./types.js"
import { assistantHistoryBackSteps, assistantWorkTarget } from "../page-route.js"
import { openWorkItem } from "./work/new-item.js"
import { requestPage } from "../overlays/events.js"
import { toast } from "../overlays/toast.js"
import { openOnThisPage } from "../realtime/copilot-open.js"
import { words } from "../project-assistants/words.js"
import { errorCode, botFromFragment } from "../project-assistants/client.js"
import { bindBotNoticeListener, restoreAddressAfterBotsClose } from "../project-assistants/bot-destination.ts"
import {createCompletionTracker,startBotCompletionSound} from "../project-assistants/completion-sound.js"
import { followLiveRoster } from "../project-assistants/live-roster.js"
import { openableBot, publishBotDirectory, type BotDirectoryState, type OpenBotRequest } from "../project-assistants/open-bot.js"

const BADGE_REFRESH_MS = 15_000

type BadgeMetadata=Record<string,{revision:string;readable:boolean;items:W.ProjectAssistantBotSummary[];directoryState:BotDirectoryState}>
type HostSource=ReturnType<ProjectAssistantRegistry["getSnapshot"]>[number]

/** While Bots is open its roster is the one unread projection: the badge adopts each complete
 * source it reports, and the host's own reads stop overwriting that source until Bots closes. */
function useBadgeMetadata(opened:boolean,openedRef:{current:boolean},sources:readonly HostSource[],useCachedRoster:boolean) {
  const [metadata,setMetadata]=useState<BadgeMetadata>({})
  const projected=useRef(new Set<string>())
  useEffect(()=>{if(!opened)projected.current.clear()},[opened])
  const adopt=useCallback((items:readonly W.ProjectAssistantBotSummary[],completeSources:readonly string[])=>{
    const adopted=sources.filter(source=>completeSources.includes(source.machineID))
    if(!openedRef.current||!adopted.length)return
    for(const source of adopted)projected.current.add(source.machineID)
    setMetadata(old=>{
      const next={...old}
      for(const source of adopted){
        const own=items.filter(item=>item.bot.key.machine_id===source.machineID&&canRead(item.source)),previous=old[source.machineID]
        // Source authority still comes from the host's status read; the roster supplies the rows.
        next[source.machineID]={revision:source.authorizationRevision,readable:previous?.revision===source.authorizationRevision?previous.readable:own.length>0,items:own,directoryState:"ready"}
      }
      return next
    })
  },[sources,openedRef])
  const owns=useCallback((machineID:string)=>openedRef.current&&projected.current.has(machineID),[openedRef])
  const discard=useCallback((source:HostSource)=>{
    projected.current.add(source.machineID)
    setMetadata(old=>{
      const cached=old[source.machineID]
      if(cached?.revision!==source.authorizationRevision||!cached.items.length)return old
      return {...old,[source.machineID]:{...cached,items:[]}}
    })
  },[])
  return {metadata,setMetadata,adopt,owns,recovery:useCachedRoster?{cachedRoster:metadata,onRosterRefused:discard}:{}}
}

function useBadgeRoster(sources:readonly HostSource[],opened:boolean,cloud:boolean,
  setMetadata:Dispatch<SetStateAction<BadgeMetadata>>,owns:(machineID:string)=>boolean,
  observeSource:(source:HostSource,items:readonly W.ProjectAssistantBotSummary[])=>void) {
  const badgeRefresh=useRef(()=>{})
  // effect-exception(edited-state): Per-source badge metadata merged across status, paged list and live roster reads, with refreshes from the status bus.
  useEffect(() => {
    const requests=new Map<HostSource,{control:AbortController;statusPending:boolean}>()
    const refreshSource=async(source:HostSource)=>{
      const prior=requests.get(source)
      // A refresh can replace a badge read, but must let the first authority response arrive.
      if(prior?.statusPending)return
      prior?.control.abort()
      const control=new AbortController(),request={control,statusPending:true}
      requests.set(source,request)
      try {
        const status = await source.status(control.signal)
        if(control.signal.aborted)return
        request.statusPending=false
        const readable = status.sources.some(canRead)
        // Voice shortcuts can use source authority before the paged badge read finishes.
        if (!control.signal.aborted) setMetadata(old => {
          const previous=old[source.machineID]?.revision===source.authorizationRevision?old[source.machineID]:undefined
          return {...old,[source.machineID]:{revision:source.authorizationRevision,readable,
            items:readable?previous?.items??[]:[],directoryState:readable?previous?.directoryState??"loading":"ready"}}
        })
        // The open Cloud roster already reads List and shares complete results with the badge.
        if (opened && cloud && readable) return
        const items: W.ProjectAssistantBotSummary[] = []
        if (readable) {
          let cursor = ""
          const seen = new Set<string>()
          do {
            const answer = await source.list({machine_id:source.machineID,cursor,query:"",page_size:100},control.signal)
            items.push(...answer.items.filter(item => item.bot.key.machine_id === source.machineID && canRead(item.source)))
            cursor = answer.next_cursor
            if (cursor && seen.has(cursor)) throw new Error("Repeated source cursor")
            seen.add(cursor)
          } while (cursor && !control.signal.aborted)
        }
        if (!control.signal.aborted&&!owns(source.machineID)) {observeSource(source,items);setMetadata(old => ({...old,[source.machineID]:{revision:source.authorizationRevision,readable,items,directoryState:"ready"}}))}
      } catch (error) {
        // Keep counts through a transport failure. Explicit denials clear them.
        // Cached work stops animating after either failed read.
        const denied=["pa_revoked","pa_scope_denied","pa_unpaired","pa_disabled"].includes(errorCode(error))
        if(!control.signal.aborted)setMetadata(old=>{
          const previous=old[source.machineID]?.revision===source.authorizationRevision?old[source.machineID]:undefined
          return {...old,[source.machineID]:{revision:source.authorizationRevision,readable:!denied&&!!previous?.readable,
            items:denied?[]:previous?.items.map(item=>({...item,source:{...item.source,fresh:false}}))??[],
            directoryState:denied?"ready":"unavailable"}}
        })
      } finally {
        if(requests.get(source)===request)requests.delete(source)
      }
    }
    const refresh=()=>{
      for(const source of sources)if(opened||!source.canRoster?.()||!source.subscribeRoster)void refreshSource(source)
    }
    refresh()
    badgeRefresh.current=refresh
    const unsubscribe=onStatusRefresh(refresh)
    return ()=>{
      badgeRefresh.current=()=>{}
      unsubscribe()
      for(const request of requests.values())request.control.abort()
    }
  },[sources,opened,cloud,observeSource,owns])
  // Closed, a source without a live roster is read again on a pace.
  useEvery(BADGE_REFRESH_MS,()=>badgeRefresh.current(),!opened&&sources.some(source=>!source.canRoster?.()||!source.subscribeRoster))
  // effect-exception(stream): Follows each source's live roster subscription while Bots is closed.
  useEffect(()=>{
    if(opened)return
    const control=new AbortController()
    for(const source of sources){
      if(!source.canRoster?.()||!source.subscribeRoster)continue
      void followLiveRoster(source,()=>sources,control.signal,BADGE_REFRESH_MS,value=>{
        if(control.signal.aborted)return
        if(value.items)observeSource(source,value.items)
        setMetadata(old=>{
          const previous=old[source.machineID]?.revision===source.authorizationRevision?old[source.machineID]:undefined
          const items=value.items??(value.error?previous?.items.map(item=>({...item,source:{...item.source,fresh:false}})):previous?.items)??[]
          const directoryState=value.items?"ready":!value.pending?"unavailable":previous?.directoryState==="ready"?"ready":"loading"
          return {...old,[source.machineID]:{revision:source.authorizationRevision,readable:value.statuses?.some(canRead)??previous?.readable??false,items,directoryState}}
        })
      })
    }
    return()=>control.abort()
  },[sources,opened,observeSource])
}

// The status bar opens the window; each source controls access to its own Bots.
export const page: PageModule = {id:"project-assistants",drawer:false,Component:() => null}

export function useProjectAssistantsHost({registry: supplied, apiLevel, connection, cloud, language, onOpenWork}: {
  registry?: ProjectAssistantRegistry | null
  apiLevel?: number
  connection?: ConnectionLightState
  cloud: boolean
  language: string
  onOpenWork?: (work: WorkDestination) => void
}) {
  const [local] = useState(() => new ProjectAssistantRegistry("local","local"))
  const registry = supplied ?? local
  const sources = useSyncExternalStore(registry.subscribe,registry.getSnapshot,registry.getSnapshot)
  const [opened,setOpened] = useState(false), [entry,setEntry] = useState(0),[voiceShortcut,setVoiceShortcut]=useState(0)
  const openedRef = useRef(false), opener = useRef<HTMLElement | null>(null)
  // The Bot another surface asked for by key; the orb opens without one.
  const [target,setTarget] = useState<W.ProjectAssistantBotKey | null>(null)
  const pendingWork = useRef<{ work: WorkDestination; view?: "session" } | null>(null)
  const ownedHistory = useRef("")
  const workHandler = useRef(onOpenWork)
  workHandler.current = onOpenWork
  const windowOrigin = useRef("100% 100%")
  const origin = useRef<{hash:string;href:string;state:unknown;scrolls:[HTMLElement,number,number][];x:number;y:number} | null>(null)
  useEffect(() => {if (opened && typeof history.state?.paView === "string") ownedHistory.current=history.state.paView},[opened,entry])
  // The orb's count follows new replies while Bots is closed, so it can ring.
  const completion=useRef(createCompletionTracker()),sound=useRef<ReturnType<typeof startBotCompletionSound>|null>(null)
  useEffect(()=>{sound.current=startBotCompletionSound();return()=>{sound.current?.stop();sound.current=null}},[])
  const completionScope=useCallback((source: typeof sources[number])=>JSON.stringify([registry.accountKey,source.machineID,source.authorizationRevision]),[registry.accountKey])
  useEffect(()=>completion.current.retain(sources.map(completionScope)),[sources,completionScope])
  const {metadata,setMetadata,...roster}=useBadgeMetadata(opened,openedRef,sources,!!supplied)
  const observeCompletions=useCallback((items:readonly W.ProjectAssistantBotSummary[],loadedSources:readonly string[],completeSources:readonly string[]=[])=>{
    let done=false
    for(const source of sources.filter(source=>loadedSources.includes(source.machineID)))done=completion.current.observe(completionScope(source),items.filter(item=>item.bot.key.machine_id===source.machineID))||done
    if(done)sound.current?.play()
    roster.adopt(items,completeSources)
  },[sources,completionScope,roster.adopt])
  const observeSource=useCallback((source:typeof sources[number],items:readonly W.ProjectAssistantBotSummary[])=>{
    if(completion.current.observe(completionScope(source),items))sound.current?.play()
  },[completionScope])
  // effect-exception(other): Reads the local daemon's sources once into the local registry module (local.sync), not into component state.
  useEffect(() => {
    if (cloud || supplied || apiLevel === undefined || apiLevel < PROJECT_ASSISTANTS_API_LEVEL) return
    const control = new AbortController(), transport = globalThis.fetch.bind(globalThis)
    void transport("/v1/project-assistants/status",{signal:control.signal,cache:"no-store"}).then(async response => {
      if (!response.ok) return
      const answer: W.ProjectAssistantSourcesResponse = await response.json()
      if (control.signal.aborted || answer.contract_version !== "project-assistants.v1") return
      local.sync(answer.sources.map(source => ({accountKey:"local",readerID:"local",machineID:source.machine_id,
        authorizationRevision:"local",apiLevel,paired:true,online:true,writable:true})),() => transport)
    }).catch(() => {})
    return () => control.abort()
  },[cloud,supplied,apiLevel,local])
  useBadgeRoster(sources,opened,!!supplied,setMetadata,roster.owns,observeSource)
  const current = Object.entries(metadata).filter(([id,data]) => sources.some(source => source.machineID === id && source.authorizationRevision === data.revision))
  const hasReadableSource = current.some(([,data]) => data.readable)
  const readableItems = current.flatMap(([,data]) => data.readable ? data.items : [])
  const readableRef = useRef(readableItems)
  readableRef.current = readableItems
  useEffect(() => {
    const states = Object.fromEntries(sources.map(source => [source.machineID,
      metadata[source.machineID]?.revision === source.authorizationRevision ? metadata[source.machineID].directoryState : "loading"]))
    publishBotDirectory(readableItems, sources, states)
  })
  const badge = assistantBadge(current.flatMap(([,data]) => data.items),sources,useDispatchedWorkShown())
  // Bots folds back into the orb before it closes; a second close (the popstate
  // that history.go below triggers) finishes at once.
  const [closing,setClosing] = useState(false)
  const animating = useRef(false), folded = useRef(false)
  const motion = () => !matchMedia("(prefers-reduced-motion: reduce)").matches
  const finish = useCallback(() => {
    // Bots owns its roster and conversation entries. The host only closes the stack.
    const steps = assistantHistoryBackSteps(history.state,ownedHistory.current)
    if (steps) { history.go(-steps); return }
    openedRef.current = false; setOpened(false);setVoiceShortcut(0)
    noticeOpened.current = ""
    const saved = origin.current
    restoreAddressAfterBotsClose(saved)
    requestAnimationFrame(() => {
      for (const [node,top,left] of saved?.scrolls ?? []) if (node.isConnected) {node.scrollTop=top;node.scrollLeft=left}
      if (saved) window.scrollTo(saved.x,saved.y)
      opener.current?.focus({preventScroll:true})
      const target = pendingWork.current; pendingWork.current = null
      if (!target) return
      const { work, view } = target
      if (view === "session") {
        const source = registry.getSnapshot().find(entry => entry.machineID === work.fence.key.machine_id)
        if (!source || source.current?.() === false || !work.worker_terminal || !work.worker_session) return
        void openOnThisPage(work.worker_terminal, source.machineID, work.worker_session).then(opened => {
          if (!opened) toast(words(language).workSessionUnavailable)
        })
        return
      }
      if (workHandler.current) {workHandler.current(work);return}
      // Local App's Board owner stays mounted. Cloud supplies a machine-switch handshake instead.
      void registry.captureWorkItem(work,new AbortController().signal).then(captured => {
        if (!captured.current()) return
        requestPage({page:"work"});openWorkItem(captured.item)
      }).catch(error => toast(`${words(language).sourceError} (${errorCode(error)})`))
    })
  },[registry,language])
  const close = useCallback(() => {
    if (animating.current) return
    if (folded.current || !motion()) { finish(); return }
    animating.current = true; setClosing(true)
    window.setTimeout(() => { animating.current = false; folded.current = true; setClosing(false); finish() }, 200)
  },[finish])
  const open = (element?: HTMLElement | null, key?: W.ProjectAssistantBotKey) => {
    opener.current = element ?? null
    setTarget(key ?? null)
    // Capture the real opener and scroll before hidden blurs the origin.
    origin.current = {hash:location.hash,href:location.href,state:history.state,x:window.scrollX,y:window.scrollY,scrolls:
      [...document.querySelectorAll<HTMLElement>('#app .scroller, #app .cloud-fleet-scroll')].map(node => [node,node.scrollTop,node.scrollLeft])}
    // The window grows out of the orb (or its docked icon).
    const box = element?.getBoundingClientRect()
    windowOrigin.current = box ? `${Math.round(box.left+box.width/2)}px ${Math.round(box.top+box.height/2)}px` : "100% 100%"
    folded.current = false
    openedRef.current = true; setEntry(value => value+1); setOpened(true)
  }
  const openRef = useRef(open)
  openRef.current = open
  useEffect(() => {
    const follow = ({key,opener:element}: OpenBotRequest) => {
      if (openedRef.current) return
      // A Bot deleted, hidden or unreadable since the press was offered never opens another one.
      if (!openableBot(readableRef.current,key)) { toast(words(language).botUnavailable); return }
      openRef.current(element,key)
    }
    return subscribe(OPEN_BOT,follow)
  },[language])
  // A notice may arrive before source metadata, or focus an already open app.
  const noticeOpened=useRef("")
  useEffect(()=>bindBotNoticeListener((hash,force)=>{
    const call=hash==="#call-bot"
    if(call ? !hasReadableSource : !botFromFragment(hash))return
    if(!force&&noticeOpened.current===hash)return
    noticeOpened.current=hash
    if(call&&(browserBotVoiceAvailable()||botCallAudioAvailable()))setVoiceShortcut(count=>count+1)
    if(!openedRef.current)open()
  },true),[hasReadableSource])
  useEffect(()=>{
    const call=(event:KeyboardEvent)=>{
      if(!hasReadableSource||event.defaultPrevented||event.repeat||event.isComposing||!event.altKey||!event.shiftKey||event.ctrlKey||event.metaKey||event.code!=="KeyV"||!(browserBotVoiceAvailable()||botCallAudioAvailable()))return
      event.preventDefault()
      setVoiceShortcut(count=>count+1)
      if(!openedRef.current)open()
    }
    window.addEventListener("keydown",call)
    return()=>window.removeEventListener("keydown",call)
  },[hasReadableSource])
  const [ox,oy] = windowOrigin.current.split(" "), panel = useBotsWindowViewport(opened)
  const content = opened ? <section data-page-view="project-assistants" aria-label="Bots" className="pa-window" ref={panel} data-closing={closing || undefined}
    style={{position:"fixed",inset:0,zIndex:1000,height:"100dvh",["--pa-ox" as string]:ox,["--pa-oy" as string]:oy}}>
    <Bots key={entry} {...roster.recovery} catalogCache={registry.projectCatalogs} onRosterObserved={observeCompletions} onRosterUnavailable={registry.reportRosterScreen} sources={sources} connection={connection} language={language} accountKey={registry.accountKey} readerID={registry.readerID}
      viewState={registry.viewState} openBot={target ?? undefined} voiceShortcut={voiceShortcut} returnFocus={opener.current} manageHistory onClose={close}
      onOpenWork={(work, view) => {
        const target = assistantWorkTarget(work)
        if (!target || (view !== "session" && target.kind !== "board")) return
        pendingWork.current = { work, view }
        close()
      }}/>
  </section> : null
  return {opened,openedRef,content,dock:<BotOrb language={language} {...badge} onOpen={element => open(element)}/>}
}

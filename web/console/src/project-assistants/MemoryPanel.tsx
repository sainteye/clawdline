import { useEffect, useId, useRef, useState, type ReactNode, type SyntheticEvent } from "react"
import type * as W from "@clawdline/contract"
import { errorCode } from "./client"
import type { MemoryReadDetail, ProjectMemoryPage } from "./client"
import { MemoryBrowser } from "./MemoryBrowser"
import { MemoryDreams } from "./MemoryDreams"
import { MemoryRelated } from "./MemoryBrowser"
import { ChevronIcon } from "../ui/ChevronIcon.js"
import type { Words } from "./words"
import { LoadingSkeleton } from "../LoadingSkeleton"
import "./topic-memory.css"

export const projectMemoryPageSize=25

export type MemoryNoteDraft={entry_id:string;title:string;summary:string;text:string;expected_revision:number}

type MemoryProps={
  embedded?:boolean;pendingText?:string;
  /** The Bot has a running or queued turn, a Bot request included; forgetting then asks first. */
  working?:boolean;pendingSources?:string[];enabled:boolean;w:Words;
  onSave:(text:string)=>Promise<void>;
  onSaveNote?:(note:MemoryNoteDraft)=>Promise<void>;noteDraft?:MemoryNoteDraft|null;onNoteDraft?:(draft:MemoryNoteDraft|null)=>void;pendingNote?:MemoryNoteDraft;
  onForget:(ids:string[])=>Promise<void>;
  /** Reverses one kept dream run; absent where the source cannot. */
  onUndoDream?:(id:string)=>Promise<void>;
  onRefresh:()=>Promise<void>;onClose:()=>void;
  readDetail:(detail:MemoryReadDetail,page?:ProjectMemoryPage)=>Promise<W.ProjectAssistantMemoryViewResponse>;
  readProjectPage?:(epoch:string,page:ProjectMemoryPage,signal:AbortSignal)=>Promise<W.ProjectAssistantMemoryLayer>
}

/** Open as soon as it is asked for: placeholders stand where the memory will be until its read answers. */
export function MemoryPanel({value,...props}:MemoryProps&{value:W.ProjectAssistantMemoryViewResponse|null}) {
  return value?<MemoryContent key={value.source_epoch} value={value} {...props}/>:<MemoryLoading w={props.w} onClose={props.onClose} embedded={props.embedded}/>
}

/** Dreams appear only where the source keeps a dream history; until a writer
 * exists that tab would always say there is nothing to show. */
function MemoryScopes({layer,dreams,onSwitch,w}:{layer:string;dreams:boolean;onSwitch:(layer:string)=>void;w:Words}) {
  const scopes=[["bot", w.memoryBot], ["project", w.memoryProject], ...(dreams ? [["dreams", w.memoryDreams]] : [])]
  return <nav className="pa-memory-scopes" aria-label={w.memory}>
    {scopes.map(([id, label]) => <button key={id} type="button" aria-pressed={layer === id} onClick={() => onSwitch(id)}>{label}</button>)}
  </nav>
}

/** A chosen Dreams tab falls back to this Bot's memory once the history is gone. */
const shownLayer=(chosen:string,view:W.ProjectAssistantMemoryView)=>chosen==="dreams"&&!view.dreams?"bot":chosen

function MemoryLoading({w,onClose,embedded=false}:{w:Words;onClose:()=>void;embedded?:boolean}) {
  const panel=useRef<HTMLElement>(null)
  useEffect(()=>{panel.current?.scrollIntoView({block:"nearest"});panel.current?.querySelector<HTMLElement>("h3")?.focus({preventScroll:true})},[])
  return <section ref={panel} className={embedded?"pa-memory pa-memory-embedded":"pa-card pa-memory"} aria-label={w.memory} aria-busy="true">
    {!embedded&&<header className="pa-toolbar"><h3 tabIndex={-1}>{w.memory}</h3><button type="button" onClick={onClose}>{w.close}</button></header>}
    <LoadingSkeleton kind="text" id="bots-memory" label={w.memoryLoading}/>
  </section>
}

function MemoryContent({value,embedded=false,working=false,pendingText,pendingSources,pendingNote,noteDraft,onNoteDraft,enabled,onSave,onSaveNote,onForget,onUndoDream,onRefresh,onClose,readDetail,readProjectPage,w}:MemoryProps&{value:W.ProjectAssistantMemoryViewResponse}) {
  const [text,setText]=useState(pendingText??""),[selected,setSelected]=useState<string[]>(()=>(value.view.layers.find(layer=>layer.layer==="bot")?.entries??[]).filter(entry=>entry.sources.some(source=>pendingSources?.includes(source.id))).map(entry=>entry.id))
  const [busy,setBusy]=useState(false),[error,setError]=useState(pendingNote?"pa_outcome_unknown":""),[uncertain,setUncertain]=useState(!!pendingNote)
  const [localNote,setLocalNote]=useState<MemoryNoteDraft|null>(pendingNote??null)
  const note=noteDraft===undefined?localNote:noteDraft,setNote=onNoteDraft??setLocalNote
  const noteForm=useRef<HTMLFormElement>(null)
  useEffect(()=>{
    if (!note?.entry_id) return
    noteForm.current?.scrollIntoView({block:"nearest"})
    noteForm.current?.querySelector<HTMLInputElement>("input")?.focus({preventScroll:true})
  },[note?.entry_id])
  const [chosenLayer, setLayer] = useState("bot"), layer = shownLayer(chosenLayer, value.view)
  const [read, setRead] = useState<{ snapshot: string; detail?: W.ProjectAssistantMemoryDetail } | null>(null)
  const detailSequence = useRef(0)
  const detailHeading = useRef<HTMLHeadingElement>(null), detailOpener = useRef<HTMLButtonElement>(null)
  const [pageRequest,setPageRequest]=useState({page:1})
  const [projectPage,setProjectPage]=useState<{request:typeof pageRequest;layer?:W.ProjectAssistantMemoryLayer;error?:string}|null>(null)
  const readProjectPageRef=useRef(readProjectPage)
  readProjectPageRef.current=readProjectPage
  const pagedProject=layer==="project"&&!!readProjectPage
  useEffect(()=>{
    const readPage=readProjectPageRef.current
    if(!pagedProject||!readPage)return
    const control=new AbortController()
    void readPage(value.source_epoch,{...pageRequest,page_size:projectMemoryPageSize},control.signal).then(
      layer=>{if(!control.signal.aborted)setProjectPage({request:pageRequest,layer})},
      error=>{if(!control.signal.aborted)setProjectPage({request:pageRequest,error:errorCode(error)})}
    )
    return()=>control.abort()
  },[pagedProject,value.source_epoch,pageRequest])
  const currentProjectPage=projectPage?.request===pageRequest?projectPage:null
  const shown=pagedProject?currentProjectPage?.layer:value.view.layers.find(item=>item.layer===layer)
  const pageLoading=pagedProject&&!currentProjectPage
  const pageTotal=Math.max(1,Math.ceil((projectPage?.layer?.used??0)/projectMemoryPageSize))
  const snapshot=JSON.stringify([layer,value.source_epoch,shown?.revision,pagedProject?pageRequest.page:undefined])
  const detail = read?.snapshot === snapshot ? read.detail : undefined
  const reading = read?.snapshot === snapshot && !read.detail

  useEffect(() => () => { detailSequence.current++ }, [snapshot])
  useEffect(() => {
    if (!detail) return
    detailHeading.current?.scrollIntoView({block:"nearest"})
    detailHeading.current?.focus({preventScroll:true})
  }, [detail])

  const changeProjectPage=(page:number)=>{
    detailSequence.current++
    setRead(null)
    setError("")
    setPageRequest({page})
  }
  const refresh=()=>{
    if(pagedProject)changeProjectPage(1)
    else void onRefresh().catch(error=>setError(errorCode(error)))
  }
  const switchLayer = (next: string) => {
    if (next === layer) return
    changeProjectPage(1)
    setLayer(next)
  }
  const open = async (entry: W.ProjectAssistantMemoryRow, opener: HTMLButtonElement) => {
    if (!shown?.available) return
    const sequence = ++detailSequence.current
    detailOpener.current = opener
    setRead({ snapshot })
    setError("")
    try {
      const answer = await readDetail({ source_epoch: value.source_epoch, layer, entry_id: entry.id, revision: shown.revision },pagedProject?{...pageRequest,page_size:projectMemoryPageSize}:undefined)
      if (sequence !== detailSequence.current) return
      setRead(answer.detail ? { snapshot, detail: answer.detail } : null)
    } catch (e) {
      if (sequence !== detailSequence.current) return
      setRead(null)
      setError(errorCode(e))
    }
  }
  const pending=useRef(false),panel=useRef<HTMLElement>(null)
  useEffect(()=>{
    const target=panel.current?.querySelector<HTMLElement>("textarea:not(:disabled)")??panel.current?.querySelector<HTMLElement>("h3")
    panel.current?.scrollIntoView({block:"nearest"})
    target?.focus({preventScroll:true})
  },[])
  const entries=(value.view.layers.find(layer=>layer.layer==="bot")?.entries??[])
  const sourceIDs=[...new Set(entries.filter(entry=>selected.includes(entry.id)).flatMap(entry=>[...(entry.kind==="note"?[entry.id]:[]),...entry.sources.map(source=>source.id)]))]
  const run=async(action:()=>Promise<void>,done:()=>void=()=>{})=>{
    if(pending.current||!enabled)return
    pending.current=true;setBusy(true);setError("")
    try{await action();setUncertain(false);done()}catch(error){const code=errorCode(error);setError(code);setUncertain(["unavailable","pa_outcome_unknown","execution_effect_unknown","pa_revoked"].includes(code)||(error as Error)?.name==="AbortError")}
    finally{pending.current=false;setBusy(false)}
  }
  const {forget,ask}=useForgetAsk({working,enabled,busy,run,onForget,w})
  return <section ref={panel} className={embedded?"pa-memory pa-memory-embedded":"pa-card pa-memory"} aria-label={w.memory}>
    {!embedded&&<header className="pa-toolbar"><h3 tabIndex={-1}>{w.memory}</h3><button type="button" onClick={onClose}>{w.close}</button></header>}
    <MemoryScopes layer={layer} dreams={!!value.view.dreams} onSwitch={switchLayer} w={w}/>
    <div className="pa-memory-card">
    {layer==="dreams"&&<div className="pa-memory-content-head"><p className="pa-memory-usage">{w.memoryDreams}</p><button className="pa-memory-refresh" type="button" onClick={refresh}>{w.memoryRefresh}</button></div>}
    {reading && <p role="status">{w.memoryLoading}</p>}
    {detail && <section className="pa-memory-detail" aria-label={w.memoryRead}>
      <header>
        <h4 ref={detailHeading} tabIndex={-1}>{detail.title || (layer === "project" ? detail.id : w.memoryFacts)}</h4>
        <button type="button" className="pa-memory-detail-close" onClick={() => {
          setRead(null)
          if (detailOpener.current?.isConnected) detailOpener.current.focus()
        }}>{w.close}</button>
      </header>
      {layer === "bot" && detail.kind === "note" && onSaveNote && <div className="pa-toolbar">
        <button type="button" disabled={!enabled || busy || !!note || uncertain}
          onClick={() => setNote({ entry_id: detail.id, title: detail.title ?? "", summary: detail.summary ?? "", text: detail.text, expected_revision: value.view.memory.revision })}>{w.memoryEditNote}</button>
        <button type="button" disabled={!enabled || busy || !!note || uncertain} onClick={() =>
          forget([detail.id, ...(entries.find(entry => entry.id === detail.id)?.sources.map(source => source.id) ?? [])], () => setRead(null), "detail")}>{w.forget}</button>
      </div>}
      {layer === "bot" && detail.kind === "note" && onSaveNote && (ask("detail") ?? <p className="pa-memory-forget-note">{w.memoryForgetFresh}</p>)}
      <pre tabIndex={0}>{detail.text}</pre>
      {detail.truncated && <p>{w.memoryTruncated}</p>}
      {shown && layer !== "project" && <MemoryRelated entry={shown.entries.find(entry => entry.id === detail.id)} entries={shown.entries} onOpen={(entry, opener) => void open(entry, opener)} w={w}/>}
    </section>}
    {layer==="bot"&&note&&onSaveNote&&<form ref={noteForm} className="pa-memory-note-editor" aria-label={w.memoryEditNote} onSubmit={event=>{event.preventDefault();void run(()=>onSaveNote(note),()=>setNote(null))}}>
      <label>{w.memoryNoteTitle}<input value={note.title} disabled={!enabled||busy||uncertain} onChange={event=>setNote({...note,title:event.target.value})}/></label>
      <label>{w.memoryNoteSummary}<textarea value={note.summary} disabled={!enabled||busy||uncertain} onChange={event=>setNote({...note,summary:event.target.value})}/></label>
      <p>{w.memoryNoteHint}</p>
      <label>{w.memoryNoteBody}<textarea className="pa-memory-note-body" value={note.text} disabled={!enabled||busy||uncertain} onChange={event=>setNote({...note,text:event.target.value})}/></label>
      <div className="pa-toolbar"><button type="button" disabled={busy||uncertain} onClick={()=>setNote(null)}>{w.cancel}</button><button type="submit" disabled={!enabled||busy||!note.title.trim()||!note.summary.trim()||!note.text.trim()}>{uncertain?w.retry:w.save}</button></div>
    </form>}
    {pagedProject&&(pageTotal>1||pageRequest.page>1)&&<div className="pa-memory-pages" role="group" aria-label={w.memoryProjectFiles}>
      <button className="pa-pill" type="button" aria-disabled={pageLoading||pageRequest.page===1} onClick={()=>{if(!pageLoading&&pageRequest.page>1)changeProjectPage(pageRequest.page-1)}}>{w.memoryPreviousPage}</button>
      {shown&&<span role="status">{w.memoryPage.replace("{page}",String(pageRequest.page)).replace("{total}",String(pageTotal))}</span>}
      <button className="pa-pill" type="button" aria-disabled={pageLoading||pageRequest.page>=pageTotal} onClick={()=>{if(!pageLoading&&pageRequest.page<pageTotal)changeProjectPage(pageRequest.page+1)}}>{w.memoryNextPage}</button>
    </div>}
    {layer === "dreams" ? <MemoryDreams history={value.view.dreams} w={w} enabled={enabled} onUndo={onUndoDream}/> : pageLoading ? <p role="status">{w.memoryLoading}</p> :
      pagedProject&&currentProjectPage?.error ? <p role="alert">{currentProjectPage.error==="pa_context_stale"?w.memoryDetailStale:w.unavailable} ({currentProjectPage.error})
        <button type="button" onClick={()=>changeProjectPage(currentProjectPage.error==="pa_context_stale"?1:pageRequest.page)}>{w.retry}</button></p> : !shown?.available ? <p role="status">{w.memoryUnavailable}</p> : <>
      <div className="pa-memory-content-head">
        <p className="pa-memory-usage">{w.memoryUsage.replace("{used}", String(shown.used)).replace("{cap}", String(shown.cap))}</p>
        <span className="pa-memory-head-actions">
        {layer === "bot" && onSaveNote && <button className="pa-memory-create-note" type="button" disabled={!enabled || busy || !!note || uncertain}
          onClick={() => setNote({ entry_id: crypto.randomUUID(), title: "", summary: "", text: "", expected_revision: value.view.memory.revision })}>{w.memoryCreateNote}</button>}
        <button className="pa-memory-refresh" type="button" onClick={refresh}>{w.memoryRefresh}</button>
        </span>
      </div>
      {shown.truncated && <p role="status">{w.memoryTruncated}</p>}
      <MemoryBrowser key={value.source_epoch} layer={shown} onOpen={(entry, opener) => void open(entry, opener)} w={w}/>
    </>}
    </div>
    <div className="pa-memory-tools">
    <details className="pa-memory-policy"><summary><span>{w.memoryPolicyLabel}</span><ChevronIcon className="pa-settings-chevron"/></summary><p>{w.memoryPolicy}</p></details>
    {layer==="bot"&&<><details className="pa-memory-short-facts" open={!!pendingText||undefined}><summary><span>{w.memoryShortFacts}</span><ChevronIcon className="pa-settings-chevron"/></summary><p>{w.forgetScope}</p>
    <form onSubmit={event=>{event.preventDefault();void run(()=>onSave(text.trim()),()=>setText(""))}}>
      <label>{w.memoryNote}<textarea value={text} disabled={!enabled||busy} onChange={event=>setText(event.target.value)}/></label>
      <button type="submit" disabled={!enabled||busy||!text.trim()}>{w.remember}</button>
    </form>
    </details><details className="pa-memory-forget" onToggle={revealForgetConfirm}><summary><span>{w.forget}</span><ChevronIcon className="pa-settings-chevron"/></summary><fieldset disabled={!enabled||busy}><legend>{w.savedMemory}</legend>
      <ForgetSources entries={entries} selected={selected} onSelect={setSelected} disabled={!enabled||busy||!sourceIDs.length} confirm={ask("list")} w={w}
        onForget={()=>forget(sourceIDs,()=>setSelected([]),"list")}/>
    </fieldset></details>
    </>}</div><p className="pa-memory-revision">{w.memoryRevision}: {value.view.memory.revision} · {w.forgotten}: {value.view.memory.forgotten_count}</p>
    {error&&<p role="alert">{uncertain?w.unknown:["pa_context_stale","pa_stale_version"].includes(error)?w.memoryDetailStale:w.unavailable} ({error}) <button type="button" disabled={busy} onClick={()=>{setError("");refresh()}}>{w.memoryRefresh}</button></p>}
    {busy&&<p role="status">{w.savingMemory}</p>}
  </section>
}

type ForgetFrom="detail"|"list"

/** An opened forget section can start near the panel's bottom edge, where its
 *  sticky confirm cannot rise above the section itself; bring the section's
 *  heading to the top of the panel so the list and its confirm both show. */
function revealForgetConfirm(event:SyntheticEvent<HTMLDetailsElement>) {
  const section=event.currentTarget,foot=section.querySelector(".pa-memory-forget-foot"),panel=section.closest(".pa-info-panel")
  if(!section.open||!foot||!panel)return
  if(foot.getBoundingClientRect().bottom>panel.getBoundingClientRect().bottom)section.querySelector("summary")?.scrollIntoView({block:"start"})
}

/** Forgetting starts a fresh conversation. While the Bot works it first asks,
 *  where it was asked, whether to wait or forget now. */
function useForgetAsk({working,enabled,busy,run,onForget,w}:{working:boolean;enabled:boolean;busy:boolean;run:(action:()=>Promise<void>,done?:()=>void)=>Promise<void>;onForget:(ids:string[])=>Promise<void>;w:Words}) {
  const [asked,setAsked]=useState<{ids:string[];after:()=>void;from:ForgetFrom}|null>(null)
  const forget=(ids:string[],after:()=>void,from:ForgetFrom)=>{
    if(working){setAsked({ids,after,from});return}
    setAsked(null);void run(()=>onForget(ids),after)
  }
  const proceed=()=>{if(!asked)return;const chosen=asked;setAsked(null);void run(()=>onForget(chosen.ids),chosen.after)}
  const ask=(from:ForgetFrom)=>asked?.from===from&&working?<>
    <p role="alert">{w.memoryForgetWorking}</p>
    <div className="pa-toolbar">
      <button type="button" onClick={()=>setAsked(null)}>{w.memoryForgetWait}</button>
      <button type="button" disabled={!enabled||busy} onClick={proceed}>{w.memoryForgetAnyway}</button>
    </div>
  </>:null
  return {forget,ask}
}

/** The saved memories to choose from, each checkbox named by its entry, above a confirm that stays in view. */
function ForgetSources({entries,selected,onSelect,disabled,confirm,onForget,w}:{entries:readonly W.ProjectAssistantMemoryRow[];selected:string[];onSelect:(update:(old:string[])=>string[])=>void;disabled:boolean;confirm:ReactNode;onForget:()=>void;w:Words}) {
  const label=useId()
  return <>
    {entries.length?entries.map((entry,index)=><label className="pa-memory-entry" key={entry.id}>
      <input type="checkbox" aria-labelledby={`${label}-${index}`} checked={selected.includes(entry.id)} disabled={!entry.sources.length} onChange={event=>onSelect(old=>event.target.checked?[...old,entry.id]:old.filter(id=>id!==entry.id))}/>
      <span id={`${label}-${index}`}>{entry.title||entry.text}</span>
    </label>):<p>{w.emptyMemory}</p>}
    <div className="pa-memory-forget-foot">
      {confirm??<><p>{w.memoryForgetFresh}</p><button type="button" disabled={disabled} onClick={onForget}>{w.forget}</button></>}
    </div>
  </>
}

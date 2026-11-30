import {useEffect,useRef,useState} from "react"
import type * as W from "@clawdline/contract"
import {byteWords} from "../byte-words.js"
import type {SourceClient} from "./client"
import {command,errorCode} from "./client"
import type {Words} from "./words"
import {PRUNE_DAY_CHOICES,PRUNE_MAX_DAYS,pruneDays} from "./library-items"

const fill=(text:string,values:Record<string,string|number>)=>text.replace(/\{(\w+)\}/g,(all,name:string)=>name in values?String(values[name]):all)

type Step =
  | {kind:"idle"}
  | {kind:"checking";days:number}
  | {kind:"preview";days:number;files:number;bytes:number}
  | {kind:"deleting";days:number;files:number;bytes:number}
  | {kind:"done";files:number;bytes:number;failed:number;remaining:number;days:number}
  | {kind:"error";code:string;days:number;confirmed:boolean}

/** The person deletes the files older than a number of days, after seeing how
 * many files and how much space that is. Nothing is deleted on a schedule. */
export function LibraryPrune({source,bot,w,onDeleted}:{source:SourceClient;bot:W.ProjectAssistantBot;w:Words;onDeleted:(usage:W.ProjectAssistantLibraryUsage)=>void}) {
  const [open,setOpen]=useState(false),[choice,setChoice]=useState<string>("30"),[custom,setCustom]=useState(""),[step,setStep]=useState<Step>({kind:"idle"})
  const active=useRef<AbortController|null>(null)
  useEffect(()=>()=>active.current?.abort(),[])
  useEffect(()=>{active.current?.abort();setOpen(false);setStep({kind:"idle"})},[source,bot.key.machine_id,bot.key.bot_id])
  if(!source.pruneLibrary||source.canLibraryPrune?.()===false)return null
  const days=choice==="custom"?pruneDays(custom):Number(choice)
  const run=async(dryRun:boolean,days:number)=>{
    active.current?.abort();const control=new AbortController();active.current=control
    const before=step.kind==="preview"?step:null
    setStep(dryRun?{kind:"checking",days}:{kind:"deleting",days,files:before?.files??0,bytes:before?.bytes??0})
    try {
      const answer=await source.pruneLibrary!({command:command(bot.key,"library-prune"),older_than_days:days,dry_run:dryRun},control.signal)
      if(control.signal.aborted)return
      if(dryRun)setStep({kind:"preview",days,files:answer.files,bytes:answer.bytes})
      else {setStep({kind:"done",days,files:answer.files,bytes:answer.bytes,failed:answer.failed,remaining:answer.remaining??0});onDeleted(answer.usage)}
    }catch(e){if(!control.signal.aborted)setStep({kind:"error",code:errorCode(e),days,confirmed:!dryRun})}
  }
  const close=()=>{active.current?.abort();setOpen(false);setStep({kind:"idle"})}
  if(!open)return <button type="button" className="pa-memory-refresh pa-library-prune-open" onClick={()=>setOpen(true)}>{w.libraryPruneOpen}</button>
  const busy=step.kind==="checking"||step.kind==="deleting"
  return <form className="pa-library-prune" aria-label={w.libraryPruneOpen} onSubmit={e=>{e.preventDefault();if(days&&!busy)void run(true,days)}}>
    <fieldset disabled={busy}>
      <legend>{w.libraryPruneTitle}</legend>
      <div className="pa-library-prune-choices">
        {PRUNE_DAY_CHOICES.map(n=><label key={n}><input type="radio" name="prune-days" value={String(n)} checked={choice===String(n)} onChange={()=>{setChoice(String(n));setStep({kind:"idle"})}}/>{fill(w.libraryPruneDays,{days:n})}</label>)}
        <label><input type="radio" name="prune-days" value="custom" checked={choice==="custom"} onChange={()=>{setChoice("custom");setStep({kind:"idle"})}}/>{w.libraryPruneCustom}</label>
        {choice==="custom"&&<label className="pa-library-prune-custom">{w.libraryPruneCustomDays}<input type="number" inputMode="numeric" min={1} max={PRUNE_MAX_DAYS} step={1} autoFocus value={custom} onChange={e=>{setCustom(e.target.value);setStep({kind:"idle"})}}/></label>}
      </div>
    </fieldset>
    {step.kind==="checking"&&<p role="status">{w.libraryPruneChecking}</p>}
    {step.kind==="deleting"&&<p role="status">{w.libraryPruneDeleting}</p>}
    {step.kind==="preview"&&<p role="status">{step.files?fill(step.files===1?w.libraryPrunePreviewOne:w.libraryPrunePreview,{count:step.files,days:step.days,size:byteWords(step.bytes)}):fill(w.libraryPruneNothing,{days:step.days})}</p>}
    {step.kind==="done"&&<p role="status">{fill(step.files===1?w.libraryPruneDoneOne:w.libraryPruneDone,{count:step.files,size:byteWords(step.bytes)})}</p>}
    {step.kind==="done"&&step.failed>0&&<p role="alert">{fill(w.libraryPruneFailed,{failed:step.failed})}</p>}
    {step.kind==="done"&&step.remaining>0&&<p role="status">{fill(w.libraryPruneRemaining,{count:step.remaining})}</p>}
    {step.kind==="error"&&<p role="alert">{fill(w.libraryPruneError,{code:step.code})}</p>}
    <div className="pa-library-prune-actions">
      {step.kind==="preview"&&step.files>0&&<button type="button" className="pa-library-prune-delete" onClick={()=>void run(false,step.days)}>{step.files===1?w.libraryPruneConfirmOne:fill(w.libraryPruneConfirm,{count:step.files})}</button>}
      {(step.kind==="idle"||step.kind==="checking")&&<button type="submit" disabled={!days||busy}>{w.libraryPruneCount}</button>}
      {step.kind==="done"&&(step.failed>0||step.remaining>0)&&<button type="button" onClick={()=>void run(false,step.days)}>{step.failed>0?w.retry:w.libraryPruneContinue}</button>}
      {step.kind==="error"&&<button type="button" onClick={()=>void run(!step.confirmed,step.days)}>{w.retry}</button>}
      <button type="button" disabled={step.kind==="deleting"} onClick={close}>{step.kind==="done"?w.close:w.cancel}</button>
    </div>
  </form>
}

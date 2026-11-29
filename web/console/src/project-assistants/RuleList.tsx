import { useState } from "react"
import { identityOf, useRead } from "../reads/hooks.js"
import type * as W from "@clawdline/contract"
import type { Words } from "./words"
import { errorCode } from "./client"

/** The standing rules Always allow and Never left for the Bot's Project, each revocable. */
export function RuleList({load,remove,enabled,w,bare=false}:{bare?:boolean;load:(signal:AbortSignal)=>Promise<W.ProjectAssistantPermissionRule[]>;remove:(rule:W.ProjectAssistantPermissionRule)=>Promise<void>;enabled:boolean;w:Words}) {
  const [removeError,setError]=useState(""),[busy,setBusy]=useState(false),read=useRead(identityOf(load),load,{keep:true}),rules=read.data??null
  const error=removeError||(read.status==="failed"&&!read.reading?errorCode(read.error):"")
  return <section className="pa-rules" aria-label={w.rulesTitle}>{!bare&&<h3>{w.rulesTitle}</h3>}<p className="pa-approval-detail pa-settings-note">{w.rulesHint}</p>
    {error&&<p role="alert">{w.unavailable} ({error})</p>}
    {rules&&!rules.length&&<p className="pa-approval-detail">{w.rulesEmpty}</p>}
    {rules&&rules.length>0&&<ul>{rules.map(r=><li key={r.behavior+r.rule}><span className="pa-rule-kind" data-behavior={r.behavior}>{r.behavior==="allow"?w.ruleAllow:w.ruleDeny}</span><code>{r.rule}</code><button type="button" disabled={!enabled||busy} onClick={async()=>{setBusy(true);setError("");try{await remove(r);read.refresh()}catch(e){setError(errorCode(e))}finally{setBusy(false)}}}>{w.ruleRevoke}</button></li>)}</ul>}
  </section>
}

import {useState} from "react"
import type * as W from "@clawdline/contract"
import type {Words} from "./words"
import {botToolIDs,botToolSelection,botToolsSupported,botToolWords} from "./bot-tools"

/** The Tools draft of one Bot's settings. A newer saved selection replaces the
 *  draft, as when the latest settings are loaded after a conflict. */
export function useBotToolsDraft(original:W.ProjectAssistantBot) {
  const savedList=botToolSelection(original),saved=JSON.stringify(savedList)
  const [draft,setDraft]=useState<{saved:string;tools:string[]}>(()=>({saved,tools:savedList}))
  const tools=draft.saved===saved?draft.tools:savedList
  const changed=botToolsSupported(original)&&JSON.stringify(tools)!==saved
  return {supported:botToolsSupported(original),tools,changed,patch:changed?{tools}:{},
    set:(id:string,on:boolean)=>setDraft({saved,tools:botToolIDs.filter(tool=>tool===id?on:tools.includes(tool))})}
}

/** One switch per Bot tool, in the same rows as the other Bot settings. */
export function BotToolsSettings({draft,w}:{draft:ReturnType<typeof useBotToolsDraft>;w:Words}) {
  if(!draft.supported)return null
  return <section className="pa-settings-group" aria-label={w.botTools}>
    <h3>{w.botTools}</h3>
    <div className="pa-settings-card">{botToolIDs.map(id=>{
      const name=w[botToolWords[id].name],hint=w[botToolWords[id].hint],on=draft.tools.includes(id)
      return <div key={id} className="pa-settings-row">
        <div><strong>{name}</strong><small>{hint}</small></div>
        <button type="button" role="switch" className="pa-switch" aria-checked={on} aria-label={name} onClick={()=>draft.set(id,!on)}><span/></button>
      </div>
    })}</div>
    <p className="pa-settings-footer">{w.botToolsHint}</p>
  </section>
}

import {useMemo,useRef,useState} from "react"
import type * as W from "@clawdline/contract"
import {ComputerPanel} from "../computer/ComputerPanel"
import {botComputerFetch} from "../computer/machine"
import {cw} from "../computer/words"
import {parseAppList} from "../computer/settings-model"
import type {SourceClient} from "./client"

/** The Bot edit's computer fields, sent only when they changed: only a person with operate grant may send them. */
export function computerPatch(original:Pick<W.ProjectAssistantBot,"computer_enabled"|"computer_allowed_apps">,enabled:boolean,appsText:string):Pick<W.ProjectAssistantEditSettings,"computer_enabled"|"computer_allowed_apps"> {
  const apps=parseAppList(appsText),before=original.computer_allowed_apps??[]
  return {
    ...(enabled!==(original.computer_enabled??false)?{computer_enabled:enabled}:{}),
    ...(JSON.stringify(apps)!==JSON.stringify(before)?{computer_allowed_apps:apps}:{}),
  }
}

/** The Bot's computer grant on its Settings tab. */
export function BotComputerSettings({bot,enabled,apps,onEnabled,onApps}:{bot:W.ProjectAssistantBot;enabled:boolean;apps:string;onEnabled:(on:boolean)=>void;onApps:(text:string)=>void}) {
  const id=`pa-computer-${bot.key.bot_id}`
  return <>
    <div className="pa-settings-row">
      <div><strong id={id+"-title"}>{cw("botToggle")}</strong><small id={id+"-help"}>{cw("botToggleNote")}</small></div>
      <button type="button" role="switch" className="pa-switch" aria-checked={enabled} aria-labelledby={id+"-title"} aria-describedby={id+"-help"} onClick={()=>onEnabled(!enabled)}><span/></button>
    </div>
    {enabled&&<label className="pa-settings-field">{cw("botApps")}<small>{cw("botAppsNote")}</small>
      <textarea rows={3} value={apps} onChange={e=>onApps(e.target.value)} autoCapitalize="off" autoCorrect="off" spellCheck={false}/></label>}
  </>
}

export function BotComputerPanelEntry({machineID,source}:{machineID:string;source?:SourceClient}) {
  const [open,setOpen]=useState(false)
  const opener=useRef<HTMLButtonElement>(null)
  const fetchFn=useMemo(()=>botComputerFetch(machineID,source),[machineID,source])
  return <>
    <div className="pa-settings-row">
      <div><strong>{cw("panelTitle")}</strong></div>
      <button ref={opener} type="button" aria-expanded={open} onClick={()=>setOpen(true)}>{cw("openPanel")}</button>
    </div>
    <ComputerPanel open={open} opener={opener} fetchFn={fetchFn} onClose={()=>setOpen(false)}/>
  </>
}

/** The Settings form's computer draft: its patch, whether it changed, and the row's props. */
export function useBotComputerDraft(original:W.ProjectAssistantBot) {
  const [enabled,setEnabled]=useState(original.computer_enabled??false),[apps,setApps]=useState((original.computer_allowed_apps??[]).join("\n"))
  const patch=computerPatch(original,enabled,apps)
  return {patch,changed:Object.keys(patch).length>0,props:{bot:original,enabled,apps,onEnabled:setEnabled,onApps:setApps}}
}

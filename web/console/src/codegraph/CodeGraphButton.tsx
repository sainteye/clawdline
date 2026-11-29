import { useEffect, useState } from "react"
import { readIntegrationSettings } from "../pages/settings/api.js"
import { graphWord, openCodeGraph, type CodeGraphTarget } from "./codegraph.js"
import { subscribe } from "../bus/bus.ts"
import { CODEGRAPH_SETTING } from "../bus/channels.ts"

export function CodeGraphButton({ target, shown = true }: { target: CodeGraphTarget; shown?: boolean }) {
 const [enabled, setEnabled] = useState(false)
 useEffect(() => {
  if (!shown) {setEnabled(false);return}
  const controller = new AbortController()
  let generation = 0
  const read = () => { const mine = ++generation; void readIntegrationSettings(controller.signal).then(answer => {
   if (mine === generation && !controller.signal.aborted) setEnabled(answer.codegraph_enabled === true)
  }, () => { if (mine === generation && !controller.signal.aborted) setEnabled(false) }) }
  read(); window.addEventListener("focus", read)
  const offSetting = subscribe(CODEGRAPH_SETTING, (on) => {generation++;setEnabled(on === true)})
  return () => { controller.abort(); window.removeEventListener("focus", read); offSetting() }
 }, [shown, target.id])
 return enabled ? <button className="chip codegraph-open" type="button" onClick={() => openCodeGraph(target)}>{graphWord("open")}</button> : null
}

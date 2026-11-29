import { useEffect, useRef } from "react"
import { readIntegrationSettings } from "../pages/settings/api.js"
import { graphWord, openCodeGraph, type CodeGraphTarget } from "./codegraph.js"
import { subscribe } from "../bus/bus.ts"
import { CODEGRAPH_SETTING } from "../bus/channels.ts"
import { useRead } from "../reads/hooks.js"

const readEnabled = (signal: AbortSignal) => readIntegrationSettings(signal).then(answer => answer.codegraph_enabled === true)

export function CodeGraphButton({ target, shown = true }: { target: CodeGraphTarget; shown?: boolean }) {
 // Read while shown, again on focus; the setting's own broadcast replaces the answer. A failed read hides the button.
 const read = useRead(shown ? "codegraph:" + target.id : null, readEnabled)
 const latest = useRef(read)
 latest.current = read
 useEffect(() => {
  if (!shown) return
  const again = () => latest.current.refresh()
  window.addEventListener("focus", again)
  const offSetting = subscribe(CODEGRAPH_SETTING, (on) => latest.current.replace(on === true))
  return () => { window.removeEventListener("focus", again); offSetting() }
 }, [shown, target.id])
 const enabled = read.status === "ready" && read.data === true
 return enabled ? <button className="chip codegraph-open" type="button" onClick={() => openCodeGraph(target)}>{graphWord("open")}</button> : null
}

import { createRoot } from "react-dom/client"
import { useState } from "react"
import { bootCatalog } from "../catalog"
import { DefaultModelsBlock } from "../pages/settings/DefaultModelsBlock"
import { WorkModelChoice, type LaunchModelChoice } from "../pages/work/WorkModelChoice"
import { BotCreate } from "../project-assistants/BotCreate"
import { CatalogModelSelect } from "../project-assistants/AgentModelPicker"
import type { SourceClient } from "../project-assistants/client"
import { words } from "../project-assistants/words"
import { useModelCatalog } from "./useModelCatalog"
import "../project-assistants/styles.css"
import "../legacy/tokens.css"
import "../legacy/base.css"
import "../pages/work/work.css"
import "../ui-language/choice-menu.css"

// Synthetic: the daemon behind this page is pickers.e2e.mjs's server, which
// answers /v1/model-catalog and /v1/settings/default-models with made-up models.
const source = {machine_id:"fixture",state:"online",fresh:true,readable:true,writable:true,access:"interactive"}
const machine = {
  machineID: source.machine_id,
  canModelCatalog: () => true,
  async modelCatalog() { return (await fetch("/v1/model-catalog")).json() },
  async projects() { return {contract_version:"project-assistants.v1",source,revision:"1",items:[],agents:["claude","codex"],personal_workspace:true,has_more:false,next_cursor:""} },
  async status() { return {sources:[source]} },
  async create(request: {command:{key:unknown};settings:{model?:string}}) {
    return {bot:{key:request.command.key,runtime_settings:{model:request.settings.model}}}
  },
} as unknown as SourceClient
const current = () => [machine]

function BotFixture(){
  const w = words("zh-Hant")
  const [model, setModel] = useState("")
  const models = useModelCatalog(machine)
  return <div className="project-assistants">
    {!model ? <BotCreate sources={current()} machineNames={new Map()} current={current} onClose={()=>{}} onCreated={bot=>setModel(bot.runtime_settings?.model??"")} w={w}/> :
      <section id="edit" data-model={model}><CatalogModelSelect agent="codex" models={models.get("codex")} retry={models.retry} value={model} onChange={setModel} w={w}/></section>}
  </div>
}

function App() {
  const [choice, setChoice] = useState<LaunchModelChoice | null>(null)
  if (location.search === "?router-bot") return <BotFixture/>
  return <div className="fixture-pickers">
    <section id="settings" className="settings-pane"><DefaultModelsBlock shown /></section>
    <section id="board"><WorkModelChoice id="work-models-fixture" assistant="codex" choice={choice} disabled={false} onPick={setChoice} /></section>
  </div>
}

export function mountFixture() {
  void bootCatalog(tag => `/catalog/${tag}.json`).then(() => createRoot(document.getElementById("fixture")!).render(<App />))
}

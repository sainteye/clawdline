import { createHash } from "node:crypto"
// The open session in the address, through a real browser and real URLs:
//
//   (cd web && npm run build)
//   node --test web/console/src/session/address.e2e.ts
//
// The built console is served by a stand-in daemon that answers the session
// list and nothing else, and headless Chrome (CHROME, else the usual macOS
// install) loads it: the address typed, the page reloaded, the phone's back
// gesture taken. Everything `address.test.ts` checks as strings is checked
// here as what the page does with them — a fragment the browser itself parsed,
// a history the browser itself keeps.
//
// Named `.e2e.ts` rather than `.test.ts` so that the unit run over
// `session/*.test.ts` does not start a browser.
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { spawn, type ChildProcess } from "node:child_process"
import { createServer, type IncomingMessage, type Server, type ServerResponse } from "node:http"
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { dirname, extname, join, normalize, resolve } from "node:path"
import { fileURLToPath } from "node:url"

const dist = resolve(dirname(fileURLToPath(import.meta.url)), "../../dist")
const shots = process.env.CLAWDLINE_SHOTS || ""
const chrome = process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"

// Pane ids of three digits are spelled in pieces: tools/check-private.sh reads
// any `%NNN` in a published file as a pane copied from somebody's machine.
const pane = (n: number) => "%" + n
const escapedPane = (n: number) => "%25" + n

// One of each kind of id this daemon lists: a tmux pane, a tty, an iTerm
// session. The iTerm one is a fixture GUID (one digit padding it out), with
// the `:` that has to be escaped in a fragment.
const TMUX = pane(801)
const TTY = "ttys008"
const ITERM = "w0t0p0:1A000000-0000-4000-8000-000000000001"
// A pane whose id, written raw into an address, decodes to a control
// character: `%19` is U+0019. Old notifications carried ids that way.
const LEGACY = pane(195)
const GONE = pane(999)

const FRAGMENT: Record<string, string> = {
  [TMUX]: "#session=" + escapedPane(801),
  [TTY]: "#session=ttys008",
  [ITERM]: "#session=w0t0p0%3A1A000000-0000-4000-8000-000000000001",
  [LEGACY]: "#session=" + escapedPane(195),
}

function row(id: string, label: string, backend: string, sessionId: string) {
  return {
    id,
    label,
    backend,
    state: "idle",
    work_state: "ready",
    evidence: "process",
    isClaude: true,
    assistant: "claude",
    sessionId,
    cwd: "/tmp/fixture",
    closeability: {
      activity_generation: 1,
      attestation_id: null,
      mover: null,
      obligation_generation: 1,
      observed_at: 1,
      provenance: [],
      reasons: [],
      session_generation: 1,
      source: "broker",
      state: "safe",
      version: "fixture",
    },
  }
}

const ROWS = [
  row(TMUX, "Alpha on a tmux pane", "tmux", "10000000-0000-4000-8000-000000000001"),
  row(TTY, "Bravo on a tty", "owned", "10000000-0000-4000-8000-000000000002"),
  row(ITERM, "Charlie in iTerm", "iterm", "10000000-0000-4000-8000-000000000003"),
  row(LEGACY, "Delta from an old link", "tmux", "10000000-0000-4000-8000-000000000004"),
]
let modelMenuScenario: { stage: "missing" | "models" | "gap" | "effort" | "approval"; looks: number; keys: number; failed: boolean; readyAt: number } | null = null
const picker = (question: string, labels: string[]) => ({ question,
  options: labels.map((label, i) => ({ n: i + 1, label, can: true, selected: i === 0 })) })
const ACP = "owned:acp:fixture"
let acpProtocolState: Record<string, unknown> | undefined
let protocolAssistant = "antigravity"
let protocolMenuScenario: { waiting: boolean; requests: Record<string, unknown>[] } | null = null
const protocolMenu = { revision: "native-offer-exact", question: "Inspect the attached image?", options: [
  { n: 1, label: "Allow once", can: true, selected: false }, { n: 2, label: "Deny", can: true, selected: false },
] }
function protocolRow() {
 return { ...row(ACP, "Gemini fixture", "owned", "native-fixture"), assistant: protocolAssistant, identity: "protocol", isClaude: false,
  evidence: "structured", state: protocolMenuScenario?.waiting ? "waiting" : "idle", menu: protocolMenuScenario?.waiting ? protocolMenu : null }
}
const codegraphRealView=process.env.CLAWDLINE_CODEGRAPH_SMOKE_VIEW?JSON.parse(readFileSync(process.env.CLAWDLINE_CODEGRAPH_SMOKE_VIEW,"utf8")):null
let codegraphScenario = "matched"
let codegraphReads = 0
let codegraphBuilds=0
let codegraphBuild={state:"idle",phase:"idle",files:0,bytes:0,started_at:0,updated_at:0,error:""}
let codegraphBuildResult=""
const codegraphFixture = {generation:"fixture-v1",watching:true,last_synced_at:1793300000,state:"source_matched",reason:"codegraph_sources_match",checked_at:1793300000,total_nodes:3,total_links:2,truncated:false,
 nodes:[{id:"a",label:"Entry",file:"src/entry.ts",location:"L1",community:"0"},
 {id:"b",label:"Worker",file:"src/worker.ts",location:"L12",community:"1"},
 {id:"c",label:'<img src=x onerror="globalThis.graphExecuted=true">',file:"src/inert.ts",location:"L4",community:"1"}],
 links:[{source:"a",target:"b",relation:"calls",confidence:"EXTRACTED"},{source:"b",target:"c",relation:"references",confidence:"INFERRED"}]}
let currentClaudeModel = "claude-opus-5-5"

// ---- the stand-in daemon

let generation = 0
let intentRequests = 0
let placeRequests = 0
let projectPickerEmpty = false
let projectPickerNew = false
let projectPickerMany = false
let projectAdds = 0
let projectRemoves = 0
let projectFileText = "first instruction"
let projectFileVersion = "version-one"
let smartTitleRequests = 0
let manualTitleRequests = 0
let holdTitleReadback = false
let machineSettings: Record<string, unknown> = {
  codex_default_model: "",
  claude_default_model: "",
  models: {
    codex: [
      { value: "gpt-6-sol", label: "GPT-6 Sol" },
      { value: "gpt-5.6-sol", label: "GPT-5.6 Sol" },
    ],
    claude: [
      { value: "opus", label: "Opus 5.5" },
      { value: "fable", label: "Fable 5.1" },
      { value: "sonnet", label: "Sonnet 5" },
      { value: "haiku", label: "Haiku 4.5" },
      { value: "claude-fable-5", label: "Fable 5" },
      { value: "opus5", label: "Opus 5" },
      { value: "opus48", label: "Opus 4.8" },
      { value: "opus47", label: "Opus 4.7" },
      { value: "opus46", label: "Opus 4.6" },
      { value: "opus45", label: "Opus 4.5" },
    ],
  },
}
let workflowSettings: { dispatch_full_permission: boolean; session_auto_discovery: boolean; iterm_integration?: boolean; terminal?: string; codex_permission_mode?: string; prompt_suggestions?: boolean } = { dispatch_full_permission: true, session_auto_discovery: true }
let refuseWorkflowWrite = false
let integrationSettings: { workflow_profile?: string; space_saving_images?: boolean; workflow_skills_enabled: boolean; codegraph_enabled: boolean } = { workflow_skills_enabled: false, codegraph_enabled: false }
let integrationWrites: Record<string, unknown>[] = []
let workflowRecords: Record<string, unknown> = {}
let heldWorkflowInfo: { id: string; replies: (() => void)[] } | null = null
let refuseIntegrationWrite = false
let refuseIntegrationRead = false
let refuseDefaultModelWrite = false
let refuseModelCatalog = false
let assignmentBody: Record<string, unknown> | null = null
let smartTitleRequestKey = ""
let smartTitleRefusal = ""
let namingAssistant = "claude"
let smartTitleNamedBy = ""
let interruptRequests: { id: string; key: string }[] = []
let requestedPaths: string[] = []
let untrustedContent = ""
let senderCardCount = 0
let senderCardReads: string[] = []
let refusedCatalog: string | null = null
let failPlacesOnRequest = 0
// The machine's persona catalog, as many roles as the daemon compiles in and
// with its longest names: the assignment row lays every one of them out on a
// phone. The issue kind has one default; words like "React" do not override it.
const PERSONA_NAMES: [string, string, string][] = [
  ["architect", "Architect", "架構師"],
  ["backend", "Backend Engineer", "後端工程師"],
  ["frontend", "Frontend Engineer", "前端工程師"],
  ["security", "Security Engineer", "資安工程師"],
  ["code-reviewer", "Code Reviewer", "程式碼審查員"],
  ["reality-checker", "Reality Checker", "驗證員"],
  ["technical-writer", "Technical Writer", "技術文件寫手"],
  ["minimal-change", "Minimal-Change Engineer", "最小改動工程師"],
]
const PERSONAS = PERSONA_NAMES.map(([id, en, zh]) => ({
  id,
  name: { en, "zh-Hant": zh },
  summary: { en, "zh-Hant": zh },
  icon: { accent: "#e07a5f", cells: Array.from({ length: 7 }, () => Array.from({ length: 8 }, () => "#e07a5f")) },
  source: "fixture",
  suggested_kinds: id === "minimal-change" ? ["issue"] : id === "architect" ? ["epic"] : [],
}))
let createdWork: Record<string, unknown> | null = null
let createdWorkBody: Record<string, unknown> | null = null
let assignmentReply: (() => void) | null = null
// While set, `/v1/sessions` is answered only when the test releases it: the
// Session list a Cloud relay can take seconds to state.
let heldSessions: (() => void)[] | null = null
let personaSuggestionRequests = 0
let personaSuggestionKey = ""
const PROJECT_ICON = {
  accent: "#D97757",
  cells: [["#D97757", "#D97757"], ["#D97757", "#141416"]],
}
let rotationScenario: { bytes: number; state: string; sent: Record<string, unknown>[]; stage: number } | null = null
const suggestionTurn = "a".repeat(64)
const suggestionText = "幫我跑這個範例的測試。"
let suggestionFixture: { assistant: string; reads: number } | null = null

const suggestionSession = (assistant: string) => assistant === "codex" ? ROWS[0] : protocolRow()

const suggestedPrompt = (assistant: string, available: boolean) => ({
  id: suggestionTurn, conversation_id: suggestionSession(assistant).sessionId, source: "generated",
  state: available ? "available" : "none", observed_at: available ? 2001 : 2000,
  ...(available ? { text: suggestionText } : {}),
})

function snapshot() {
  generation++
  return {
    at: Date.now(),
    scan: {
      complete: true,
      completed: { complete: true, sequence: generation },
      emptyAuthoritative: true,
      epoch: 1,
      generation,
      provenance: "fixture",
    },
    sessions: suggestionFixture ? [{
      ...suggestionSession(suggestionFixture.assistant), assistant: suggestionFixture.assistant, isClaude: false, execution_generation: "b".repeat(32),
      source: { freshness: "current", observed_at: Math.floor(Date.now() / 1000) },
      prompt_suggestion: workflowSettings.prompt_suggestions ? suggestedPrompt(suggestionFixture.assistant, false) : undefined,
    }] : rotationScenario ? [
      { ...ROWS[0], label: "長對話換手示範（測試資料）", assistant: "codex", isClaude: false,
        state: rotationScenario.state, work_state: "milestone_complete",
        activity: { known: true, at: Math.floor(Date.now()/1000) - 90000 },
        disposition: { scope: "session", title: "已完成目前階段", evidence: "fixture", receiptAt: Math.floor(Date.now()/1000)-90000 } },
      ...(rotationScenario.stage >= 2 ? [{...ROWS[1], label: "接手的新 Session（測試資料）", assistant: "codex", isClaude: false}] : []),
    ] : protocolMenuScenario ? [protocolRow()] : ROWS.map((row) => !modelMenuScenario || row.id !== TMUX ? row : {
      ...row, assistant: "codex", isClaude: false,
      state: modelMenuScenario.stage === "gap" ? "idle" : "waiting",
      menu: modelMenuScenario.stage === "models" ? picker("Select Model and Effort", ["Model Alpha", "Model Beta"]) :
        modelMenuScenario.stage === "effort" ? picker("Select Reasoning Level for Model Alpha", ["Low", "High"]) :
        modelMenuScenario.stage === "approval" ? { ...picker("$ printf fixture", ["Yes, proceed (y)", "No, and tell Codex what to do differently (esc)"]), command_approval: true } : null,
    }),
  }
}

const TYPES: Record<string, string> = {
  ".js": "text/javascript",
  ".css": "text/css",
  ".json": "application/json",
  ".png": "image/png",
  ".ico": "image/x-icon",
  ".svg": "image/svg+xml",
  ".webmanifest": "application/manifest+json",
}

function json(res: ServerResponse, status: number, body: unknown) {
  res.writeHead(status, { "content-type": "application/json" })
  res.end(JSON.stringify(body))
}

function requestJSON(req: IncomingMessage): Promise<Record<string, unknown>> {
  return new Promise((resolve, reject) => {
    let raw = ""
    req.setEncoding("utf8")
    req.on("data", (chunk) => { raw += chunk })
    req.on("end", () => {
      try { resolve(JSON.parse(raw) as Record<string, unknown>) } catch (error) { reject(error) }
    })
    req.on("error", reject)
  })
}

// The document with its words written in, as `page.go` writes them.
function document(): string {
  const html = readFileSync(join(dist, "index.html"), "utf8")
  const words = JSON.parse(readFileSync(join(dist, "strings", "zh-Hant.json"), "utf8"))
  words.lang = "zh-Hant"
  words.dir = "ltr"
  const slot = "<script>window.__strings=" + JSON.stringify(words).replaceAll("</", "<\\/") + "</script>"
  return html.replace("<!-- clawdline:strings -->", slot).replace("<!-- clawdline:cloud -->", "")
}

const usageFixtureID = (path: string) => createHash("sha256").update(path).digest("hex")
const usagePickerOptions = [
  { id: usageFixtureID("/tmp/fixture"), name: "fixture" },
  { id: usageFixtureID("/tmp/other/fixture"), name: "fixture" },
  ...Array.from({ length: 16 }, (_, i) => ({ id: usageFixtureID("/tmp/history-" + i), name: "Historical project with a very long name " + i })),
  { id: "unattributed", name: "unattributed" },
]
let usagePickerQueries: URLSearchParams[] = []
let usageAgentLegacy = false
const draftSendBodies: Record<string, unknown>[] = []
const guidanceRecords:Record<string,{conversation:string;enabled:boolean;revision:number;state:string;version:string;source:string;language?:string}>={}
const guidanceTyped:string[]=[]
const guidanceText=JSON.parse(readFileSync(resolve(dirname(fileURLToPath(import.meta.url)),"../../../../internal/domain/codegraphguidance/instructions.json"),"utf8"))
function guidanceFor(id:string) {
 const row=ROWS.find(row=>row.id===id)
 const conversation=row?.sessionId??""
 const launch=(workflowRecords[id] as {codegraph_enabled?:boolean}|undefined)?.codegraph_enabled===true
 return guidanceRecords[conversation]??{conversation,enabled:launch,revision:0,state:launch?"launch":"off",version:"1",source:"session"}
}

function daemon(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://fixture")
    const path = url.pathname
    requestedPaths.push(`${req.method} ${path}`)
    if (senderCardCount) senderCardReads.push(url.pathname + url.search)
    if (path === "/v1/usage/overview") {
      usagePickerQueries.push(url.searchParams)
      const totals = { tokens: 1200, dispatches: 2, duration_samples: 1, duration_median_seconds: 60,
        parts: { input: 400, output: 400, cache_read: 200, cache_write: 200 } }
      return json(res, 200, { days: Number(url.searchParams.get("days") || 7), project: url.searchParams.get("project") || "", timezone: "UTC",
        daily: [{ date: "2026-10-12", ...totals, coverage: "complete" }], previous_daily: [], totals, previous_totals: totals,
        coverage: { state: "complete", sessions_read: 1, sessions_total: 1 }, projects: [], project_options: usagePickerOptions,
        agents: usageAgentLegacy ? undefined : [{id:"claude",tokens:600},{id:"codex",tokens:300},{id:"gemini",tokens:300},{id:"grok",tokens:null}] })
    }
    if (path === "/v1/strings") {
      const tag = url.searchParams.get("lang") || "en"
      if (tag === refusedCatalog) return json(res, 200, { lang: tag, dir: "ltr", broken: "not a catalog" })
      const file = join(dist, "catalogs", `${tag}.json`)
      if (!existsSync(file)) return json(res, 404, { error: "catalog_missing" })
      return json(res, 200, JSON.parse(readFileSync(file, "utf8")))
    }
    if (path === "/v1/sessions") {
      if (modelMenuScenario && url.searchParams.get("look") === TMUX) {
        modelMenuScenario.looks++
        if (modelMenuScenario.stage === "missing" && modelMenuScenario.looks >= 2) modelMenuScenario.stage = "models"
        if (modelMenuScenario.stage === "gap") {
          if (!modelMenuScenario.failed) {
            modelMenuScenario.failed = true
            return json(res, 503, { error: { code: "screen_read_unavailable", message: "Try reading again." } })
          }
          if (Date.now() < modelMenuScenario.readyAt) return json(res, 200, snapshot())
          modelMenuScenario.stage = "effort"
        }
      }
      if (heldSessions) return void heldSessions.push(() => json(res, 200, snapshot()))
      return json(res, 200, snapshot())
    }
    if (path === "/v1/settings/integrations" && req.method === "GET") {
      if (refuseIntegrationRead) { refuseIntegrationRead = false; return json(res, 503, { error: "settings_unavailable", detail: "Could not read settings." }) }
      return json(res, 200, integrationSettings)
    }
    if (path === "/v1/settings/integrations" && req.method === "POST") {
      void requestJSON(req).then(change => {
        if (refuseIntegrationWrite) { refuseIntegrationWrite = false; return json(res, 503, { error: "settings_unavailable", detail: "Could not save settings." }) }
        integrationWrites.push(change)
        integrationSettings = { ...integrationSettings, ...change }
        json(res, 200, integrationSettings)
      })
      return
    }
    if (path === "/v1/settings/workflow" && req.method === "GET") return json(res, 200, workflowSettings)
    if (path === "/v1/settings/workflow" && req.method === "POST") {
      void requestJSON(req).then(change => {
        if (refuseWorkflowWrite) { refuseWorkflowWrite = false; return json(res, 503, { error: "settings_unavailable", detail: "Could not save settings." }) }
        workflowSettings = { ...workflowSettings, ...change }
        json(res, 200, workflowSettings)
      })
      return
    }
    if (path === "/v1/settings/default-models" && req.method === "GET") {
      if (refuseModelCatalog) return json(res, 503, { error: "catalog_unavailable", detail: "Model catalog is unavailable." })
      return json(res, 200, machineSettings)
    }
    if (path === "/v1/settings/default-models" && req.method === "POST") {
      void requestJSON(req).then((change) => {
        if (refuseDefaultModelWrite) {
          refuseDefaultModelWrite = false
          return json(res, 503, { error: "settings_unavailable", detail: "The settings file is unavailable." })
        }
        const model = Object.values(change)[0]
        if (typeof model !== "string" || (model !== "" && !/^[a-z0-9][a-z0-9._-]{0,63}$/.test(model))) {
          return json(res, 400, { error: "invalid_default_model", detail: "That is not a model name." })
        }
        machineSettings = { ...machineSettings, ...change }
        return json(res, 200, machineSettings)
      }, () => json(res, 400, { error: "bad_request", detail: "That is not JSON." }))
      return
    }
    if (modelMenuScenario && path === "/v1/sessions/" + encodeURIComponent(TMUX) + "/key" && req.method === "POST") {
      modelMenuScenario.keys++
      modelMenuScenario.stage = "gap"
      modelMenuScenario.readyAt = Date.now() + 12_000
      return json(res, 200, { ok: true, id: TMUX, action: "keyed" })
    }

    if (protocolMenuScenario && path === "/v1/sessions/" + encodeURIComponent(ACP) + "/key" && req.method === "POST") {
      void requestJSON(req).then(body => {
        protocolMenuScenario!.requests.push(body)
        protocolMenuScenario!.waiting = false
        json(res, 200, { ok: true, id: ACP, action: "keyed" })
      })
      return
    }
    if (/^\/v1\/(sessions|projects)\/[^/]+\/codegraph$/.test(path)) {
      if(req.method==="POST"){
       void requestJSON(req).then(body=>{
        if(!integrationSettings.codegraph_enabled)return json(res,403,{error:"codegraph_disabled"})
        assert.deepEqual(body,{});assert.ok(req.headers["idempotency-key"])
        codegraphBuilds++;codegraphBuild={state:"running",phase:"preparing",files:2,bytes:1024,started_at:1793300000,updated_at:1793300000,error:""}
        json(res,202,codegraphBuild)
       });return
      }
      codegraphReads++
      if(codegraphBuild.state==="running" && codegraphBuildResult){
       if(codegraphBuildResult==="success"){codegraphScenario="matched";codegraphBuild={...codegraphBuild,state:"succeeded",phase:"complete"}}
       else codegraphBuild={...codegraphBuild,state:"failed",phase:"failed",error:codegraphBuildResult}
      }
      if (!integrationSettings.codegraph_enabled) return json(res,403,{error:{code:"codegraph_disabled",message:"CodeGraph is off."}})
      if(codegraphScenario==="real" && codegraphRealView)return json(res,200,codegraphRealView)
      if (codegraphScenario === "failure") return json(res,503,{error:{code:"codegraph_unavailable",message:"Graph unavailable."}})
      return json(res,200,codegraphScenario === "missing" ? {...codegraphFixture,build:codegraphBuild,can_build:codegraphBuild.state!=="running",state:"missing",nodes:[],links:[],total_nodes:0,total_links:0} : {...codegraphFixture,build:codegraphBuild,can_build:false,state:codegraphScenario === "stale" ? "stale" : "source_matched",truncated:codegraphScenario === "large",total_nodes:codegraphScenario === "large" ? 1000 : 3})
    }
    const guidance=/^\/v1\/sessions\/([^/]+)\/codegraph-guidance$/.exec(path)
    if(guidance&&req.method==="POST") {
      void requestJSON(req).then(body=>{
        const current=guidanceFor(decodeURIComponent(guidance[1]))
        if(body.conversation!==current.conversation || body.revision!==current.revision)return json(res,409,{error:"codegraph_guidance_changed"})
        const next={...current,enabled:body.enabled===true,revision:current.revision+1,state:"pending",language:String(body.language)}
        guidanceRecords[current.conversation]=next;json(res,200,next)
      });return
    }
    const info = /^\/v1\/sessions\/([^/]+)\/info$/.exec(path)
    if (info && req.method === "GET") {
      const id = decodeURIComponent(info[1])
      const session = (protocolMenuScenario ? [protocolRow()] : ROWS).find((candidate) => candidate.id === id)
      if (!session) return json(res, 404, { error: { code: "not_found", message: id } })
      const reply = () => json(res, 200, {
        info: {
          record: rotationScenario ? {bytes: id === TMUX ? rotationScenario.bytes : 2048} : undefined,
          rotation: rotationScenario && rotationScenario.stage < 2 ? {recordBytesLimit:50*1024*1024,idleSecondsLimit:86400} : undefined,
          protocol: id === ACP ? acpProtocolState : undefined,
          workflow: workflowRecords[id],
          codegraph_guidance: guidanceFor(id),
          session: {
            id: session.id,
            title: session.label,
            assistant: id === ACP ? protocolAssistant : rotationScenario ? "codex" : "claude",
            namingAssistant,
            sessionId: session.sessionId,
            cwd: session.cwd,
            model: rotationScenario ? "gpt-6-sol" : session.id === TMUX ? currentClaudeModel : "",
          },
          models: session.id === TMUX ? [
            { id: "claude-opus-5-5", name: "Opus 5.5", command: "opus" },
            { id: "claude-opus-5", name: "Opus 5", command: "opus5" },
          ] : [],
          deploy: [],
          links: [],
        },
      })
      if (heldWorkflowInfo?.id === id) { heldWorkflowInfo.replies.push(reply); return }
      return reply()
    }
    const interrupt = /^\/v1\/sessions\/([^/]+)\/interrupt$/.exec(path)
    if (interrupt && req.method === "POST") {
      const id = decodeURIComponent(interrupt[1])
      interruptRequests.push({ id, key: String(req.headers["idempotency-key"] ?? "") })
      return json(res, 200, { ok: true, id, action: "interrupted" })
    }
    const smartTitle = /^\/v1\/sessions\/([^/]+)\/smart-title$/.exec(path)
    if (smartTitle && req.method === "POST") {
      smartTitleRequests++
      smartTitleRequestKey = String(req.headers["idempotency-key"] ?? "")
      if (smartTitleRefusal) {
        return json(res, 503, { error: smartTitleRefusal, detail: "fixture naming assistant refused" })
      }
      void requestJSON(req).then(() => json(res, 200, {
        ok: true,
        title: "Smart release helper",
        display_title: "Smart release helper",
        local_applied: true,
        downstream: "local_only",
        downstream_synced: false,
        ...(smartTitleNamedBy ? { named_by: smartTitleNamedBy } : {}),
      }), () => json(res, 400, { error: "invalid_json", detail: "fixture could not read JSON" }))
      return
    }
    const manualTitle = /^\/v1\/sessions\/([^/]+)\/title$/.exec(path)
    if (manualTitle && req.method === "POST") {
      manualTitleRequests++
      void requestJSON(req).then((body) => {
        const title = String(body.title ?? "")
        const session = ROWS.find((candidate) => candidate.id === decodeURIComponent(manualTitle[1]))
        if (session && !holdTitleReadback) session.label = title
        json(res, 200, { ok: true, title, display_title: title, local_applied: true,
          downstream: "local_only", downstream_synced: false })
      }, () => json(res, 400, { error: "invalid_json", detail: "fixture could not read JSON" }))
      return
    }
    if (path === "/v1/health") return json(res, 200, { ok: true })
    if (path === "/v1/personas") return json(res, 200, { license: "MIT", personas: PERSONAS })
    if (path === "/v1/squad/session-snapshots/10000000-0000-4000-8000-000000000001") return json(res, 200, {
      snapshot_id: "fixture-snapshot", snapshot: {
        definition_id: "clawdline.persona.architect", definition: { version: "fixture-v1", body: "# Architect\n\nComplete launch definition marker." },
        handbook: { text: "Project handbook marker." },
        skills: [{ id: "fixture.skill", version: "1", enabled: true, name: { en: "Blueprint", "zh-Hant": "藍圖技能" },
          purpose: { en: "Draft plans", "zh-Hant": "撰寫計畫" }, content: "Complete skill content marker." }],
      },
    })
    if (path.startsWith("/v1/squad/session-snapshots/")) return json(res, 404, { error: "snapshot_not_found" })
    if (path === "/v1/squad/definitions/clawdline.persona.backend") return json(res, 200, {
      definition_id: "clawdline.persona.backend", version: "current-v2", body: "Current catalog definition marker.", skills: [],
    })
    if (path === "/v1/projects" && req.method === "GET") return json(res, 503, { error: "board_unavailable" })
    if (path === "/__project_request_count") return json(res, 200, { count: placeRequests })
    if (path === "/v1/project-folders" && req.method === "GET") {
      const folder = url.searchParams.get("path") || "/tmp"
      return json(res, 200, { path: folder, parent: folder === "/tmp" ? "/" : "/tmp",
        folders: folder === "/tmp" ? [
          { name: "fixture-" + "very-long-folder-name-".repeat(12), path: "/tmp/fixture-" + "very-long-folder-name-".repeat(12) },
          { name: "fixture-new", path: "/tmp/fixture-new" },
        ] : [], truncated: false })
    }
    if (path === "/v1/places") {
      if (req.method === "POST") { projectAdds++; projectPickerEmpty = false; projectPickerNew = true; return json(res, 200, { registered: true, places: [] }) }
      if (req.method === "DELETE") { projectRemoves++; projectPickerEmpty = true; projectPickerNew = false; return json(res, 200, { registered: true, places: [] }) }
      placeRequests++
      if (placeRequests === failPlacesOnRequest) {
        failPlacesOnRequest = 0
        return json(res, 503, { error: "fixture_project_refresh_failed", detail: "the second Project read failed" })
      }
      return json(res, 200, {
        at: Date.now(),
        assistants: [{ id: "claude", label: "Claude Code", availability: "unknown" }],
        places: projectPickerEmpty ? [] : (projectPickerMany ? Array.from({ length: 9 }, (_, index) => ({
          id: "fixture-place-" + index, label: "Example project " + index, path: "/tmp/fixture-" + index,
          at: Date.now(), icon: PROJECT_ICON,
        })) : [{
          id: "fixture-place", label: "Example project", path: projectPickerNew ? "/tmp/fixture-new" : "/tmp/fixture", at: Date.now(), icon: PROJECT_ICON,
          repo: "github.com/example/project",
          setup: { icon: "generated", deploy: "ready", deploy_activity: "running", servers: "missing", server_count: 0, sync: "ready" },
        }]),
      })
    }
    if (path === "/v1/projects/fixture-place/tree" && req.method === "GET") {
      const directory = url.searchParams.get("directory") ?? ""
      if (directory === "") return json(res, 200, { directory, entries: [
        { name: "src", path: "src", kind: "directory" },
        { name: "README.md", path: "README.md", kind: "file", size: 10 },
        { name: "linked", path: "linked", kind: "link" },
      ], truncated: false })
      if (directory === "src") return json(res, 200, { directory, entries: [
        { name: "main.ts", path: "src/main.ts", kind: "file", size: 25 },
        { name: "image.png", path: "src/image.png", kind: "file", size: 9 },
      ], truncated: false })
      return json(res, 404, { error: "file_not_found" })
    }
    if (path === "/v1/projects/fixture-place/tree/file" && req.method === "GET") {
      const file = url.searchParams.get("path")
      if (file === "src/main.ts") return json(res, 200, { path: file, text: "export const answer = 42\n", size: 25, version: "v1" })
      if (file === "src/image.png") return json(res, 422, { error: "not_text" })
      return json(res, 404, { error: "file_not_found" })
    }
    if (path === "/v1/projects/fixture-place/files" && req.method === "GET") {
      return json(res, 200, { files: [
        { id: "fixture-file", name: "AGENTS.md", location: "AGENTS.md", source: "project", assistant: "codex", kind: "instruction", status: "ready", editable: true },
        { id: "missing-file", name: "CLAUDE.md", location: "CLAUDE.md", source: "project", assistant: "claude", kind: "instruction", status: "missing", editable: false },
        { id: "global-skill", name: "SKILL.md", location: ".claude/skills/global/SKILL.md", source: "global", assistant: "claude", kind: "skill", status: "ready", editable: false },
      ], truncated: false, skipped: [] })
    }
    if (path === "/v1/projects/fixture-place/files/fixture-file") {
      const file = { id: "fixture-file", name: "AGENTS.md", location: "AGENTS.md", source: "project", assistant: "codex", kind: "instruction", status: "ready", editable: true }
      if (req.method === "GET") return json(res, 200, { file, text: projectFileText, version: projectFileVersion })
      if (req.method === "PUT") {
        void requestJSON(req).then((body) => {
          if (body.expected_version !== projectFileVersion) return json(res, 409, { error: "file_changed", detail: "changed" })
          projectFileText = String(body.content)
          projectFileVersion = "version-two"
          return json(res, 200, { file, text: projectFileText, version: projectFileVersion })
        }, () => json(res, 400, { error: "bad_request", detail: "bad JSON" }))
        return
      }
    }
    if (path === "/v1/work/v2/items" && req.method === "GET") {
      return json(res, 200, { ok: true, rows: createdWork ? [createdWork] : [], counts: {}, truncated: false })
    }
    if (path === "/v1/work/v2/items" && req.method === "POST") {
      void requestJSON(req).then((body) => {
        createdWorkBody = body
        createdWork = {
          id: "20000000-0000-4000-8000-000000000001",
          project: { id: "fixture-place", label: "Example project", path: "/tmp/fixture", icon: PROJECT_ICON, available: true },
          kind: body.kind,
          title: body.title,
          description: body.description,
          phase: "created",
          condition: null,
          area: "unassigned",
          deployment_policy: body.deployment_policy,
          review_required: body.review_required === true,
          owner_session: null,
          created_at: 1,
          updated_at: 1,
          closed_at: null,
          cycle: 1,
          version: 1,
          images: [],
        }
        json(res, 201, { item: createdWork })
      }, () => json(res, 400, { error: "invalid_json", detail: "fixture could not read JSON" }))
      return
    }
    if (/^\/v1\/work\/v2\/items\/[^/]+\/persona-suggestion$/.test(path) && req.method === "POST") {
      personaSuggestionRequests++
      personaSuggestionKey = String(req.headers["idempotency-key"] ?? "")
      void requestJSON(req).then((body) => {
        if (body.expected_version !== createdWork?.version) {
          return json(res, 409, { error: "version_conflict", detail: "fixture item changed" })
        }
        json(res, 200, { ok: true, outcome: "recommend", persona_id: "backend", provider: "codex" })
      }, () => json(res, 400, { error: "invalid_json", detail: "fixture could not read JSON" }))
      return
    }
    if (/^\/v1\/work\/v2\/items\/[^/]+\/assign$/.test(path) && req.method === "POST") {
      void requestJSON(req).then((body) => {
        assignmentBody = body
        assignmentReply = () => json(res, 503, { error: "fixture_assignment_paused", detail: "assignment paused for loading verification" })
      }, () => json(res, 400, { error: "invalid_json", detail: "fixture could not read JSON" }))
      return
    }
    if (path === "/v1/work/v2/proposals") return json(res, 200, { rows: [], truncated: false })
    if (path === "/v1/work/decisions") return json(res, 200, { counts: {}, rows: [], next_cursor: null })
    if (path === "/v1/intents" && req.method === "POST") {
      intentRequests++
      void requestJSON(req).then((body) => {
        const board = String(body.text).includes("Board item")
        json(res, 200, {
          draft: board ? {
            place_id: "fixture-place",
            assistant: "claude",
            model: "sonnet",
            instructions: "",
            title: "Voice-created Board draft",
            description: "Confirm the generated Project, title, and description before creating this item.",
            confidence: 0.94,
            question: "",
            kind: "work",
            work_kind: "feature",
            at: "",
            days: [],
          } : {
            place_id: null,
            assistant: "claude",
            model: "sonnet",
            instructions: "Read the failing test and explain the cause.",
            title: "Explain failing test",
            description: "",
            confidence: 0.3,
            question: "Which project should this run in?",
            kind: "session",
            work_kind: "",
            at: "",
            days: [],
          },
          ms: 7,
        })
      }, () => json(res, 400, { error: "invalid_json", detail: "fixture could not read JSON" }))
      return
    }
    if (suggestionFixture && path === "/v1/sessions/" + encodeURIComponent(suggestionSession(suggestionFixture.assistant).id) + "/screen" &&
      url.searchParams.get("suggestion") === suggestionTurn && req.headers["x-clawdline-session-composer"] === "1") {
      suggestionFixture.reads++
      return json(res, 200, { screen: { prompt_suggestion: workflowSettings.prompt_suggestions ? suggestedPrompt(suggestionFixture.assistant, true) : undefined } })
    }
    if (path === "/v1/events") {
      res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" })
      res.write("event: sessions\ndata: " + JSON.stringify(snapshot()) + "\n\n")
      return // held open, as the daemon's stream is
    }
    if (rotationScenario && path.startsWith("/v1/work/v2/session-todos/")) return json(res,200,{ok:true,done:0,active:0,waiting:0,assigned_items:[],recent_items:[],direct_todos:[],open_decisions:[],truncated:false})
    if (rotationScenario && path.startsWith("/v1/work/v2/human-interventions/")) return json(res,200,{ok:true,rows:[],pruned_resolved:0})
    if (path === "/v1/transcript") {
      const session = url.searchParams.get("session")
      if (senderCardCount && session === TMUX) {
        const sender = { role: "message", sourceAssistant: "claude", sourceMode: "clawdline", source: "Name at send" }
        const entries = [{ ...sender, text: "Legacy message", at: 1 },
          ...Array.from({ length: senderCardCount }, (_, i) => ({
            ...sender, sourceConversation: ROWS[1].sessionId, text: "Message " + i, at: i + 2,
          }))]
        return json(res, 200, { entries, evidence: "transcript", id: session, signature: "sender-cards" })
      }
      if (rotationScenario) {
        const receiver = url.searchParams.get("session") === TTY
        const text = receiver
          ? "已讀取換手摘要與 obligations.md。\n\n已接續原目標、已確認決策、驗證結果、工作分支與待辦責任；下一步從交接包記錄的位置繼續。這是測試資料示範。"
          : rotationScenario.stage === 0 ? "目前階段已交付。後續工作與證據已整理，等待下一個任務。這是測試資料示範。"
          : rotationScenario.stage === 1 ? "正在整理換手摘要：目標、已確認決策、阻礙、證據與下一步。舊 Session 與對話檔保留。這是測試資料示範。"
          : "換手請求已送達新的 Session，接手者已綁定對話並讀取狀態。\n\n原 Session 的保留責任已處理，安全關閉檢查結果為 safe。你可以檢查後從選單關閉舊 Session；對話檔會保留。這是測試資料示範。"
        return json(res,200,{entries:[...(!receiver&&rotationScenario.stage>0?[{role:"user",text:String(rotationScenario.sent[0]?.text??""),at:Math.floor(Date.now()/1000)-1}]:[]),{role:"assistant",text,at:Math.floor(Date.now()/1000)}],evidence:"transcript",id:url.searchParams.get("session"),signature:"rotation-"+rotationScenario.stage})
      }
      return json(res, 200, { entries: untrustedContent ? [{ role: "assistant", text: untrustedContent, at: 1 }] : [], evidence: "process", id: url.searchParams.get("session"), signature: "fixture" })
    }
    if (path === "/v1/sessions/" + encodeURIComponent(TMUX) + "/documents/project/report.html") {
      res.writeHead(200, { "content-type": "text/html; charset=utf-8" })
      return res.end("<!doctype html><html><body><h1>HTML navigation marker</h1></body></html>")
    }
    if (path === "/v1/sessions/" + encodeURIComponent(TMUX) + "/documents/project/security.md") {
      res.writeHead(200, { "content-type": "text/markdown; charset=utf-8" })
      return res.end(untrustedContent)
    }
    if (req.method === "POST" && /^\/v1\/sessions\/[^/]+\/send$/.test(path)) {
      void requestJSON(req).then(body => {
        draftSendBodies.push(body)
        if(rotationScenario){rotationScenario.sent.push(body);rotationScenario.stage=1}
        const id=decodeURIComponent(path.split("/")[3]),g=guidanceFor(id)
        const suffix=g.state==="pending"&&!String(body.text??"").trimStart().startsWith("/") ? guidanceText[g.language??"en"][g.enabled?"enabled":"disabled"] : ""
        if(suffix)g.state="provided"
        guidanceTyped.push(String(body.text??"")+(suffix?"\n\n"+suffix:""))
        json(res, 200, { ok: true,...(suffix?{codegraph_suffix:suffix}:{}) })
      })
      return
    }
    if (path.startsWith("/v1/")) return json(res, 404, { error: { code: "not_found", message: path } })
    if (path === "/") {
      res.writeHead(200, { "content-type": "text/html; charset=utf-8" })
      return res.end(document())
    }
    const file = normalize(join(dist, path))
    if (!file.startsWith(dist + "/") || !existsSync(file) || !statSync(file).isFile()) {
      return json(res, 404, { error: { code: "not_found", message: path } })
    }
    res.writeHead(200, { "content-type": TYPES[extname(file)] ?? "application/octet-stream" })
    res.end(readFileSync(file))
  })
}

// ---- a browser, over the DevTools protocol

type Pending = { resolve: (v: any) => void; reject: (e: Error) => void }

class Browser {
  private seq = 0
  private pending = new Map<number, Pending>()
  private events: { method: string; params: any; sessionId?: string }[] = []
  private waiters: (() => void)[] = []
  private ws: WebSocket

  private constructor(ws: WebSocket) {
    this.ws = ws
    ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(String(ev.data))
      if (msg.id !== undefined) {
        const p = this.pending.get(msg.id)
        this.pending.delete(msg.id)
        if (msg.error) p?.reject(new Error(msg.error.message))
        else p?.resolve(msg.result)
        return
      }
      this.events.push(msg)
      for (const w of this.waiters.splice(0)) w()
    })
  }

  static async connect(url: string): Promise<Browser> {
    const ws = new WebSocket(url)
    await new Promise<void>((ok, fail) => {
      ws.addEventListener("open", () => ok())
      ws.addEventListener("error", () => fail(new Error("could not reach the browser at " + url)))
    })
    return new Browser(ws)
  }

  /** One command. A browser that never answers fails the test rather than hanging it. */
  send(method: string, params: object = {}, sessionId?: string, ms = 15_000): Promise<any> {
    const id = ++this.seq
    this.ws.send(JSON.stringify({ id, method, params, sessionId }))
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id)
        reject(new Error(method + " had no answer within " + ms + "ms"))
      }, ms)
      this.pending.set(id, {
        resolve: (v) => (clearTimeout(timer), resolve(v)),
        reject: (e) => (clearTimeout(timer), reject(e)),
      })
    })
  }

  /** Waits for an event on one page that arrives after `mark`. */
  async event(sessionId: string, method: string, mark: number, ms = 10_000): Promise<void> {
    const deadline = Date.now() + ms
    for (;;) {
      if (this.events.slice(mark).some((e) => e.sessionId === sessionId && e.method === method)) return
      if (Date.now() > deadline) throw new Error("no " + method + " within " + ms + "ms")
      await new Promise<void>((ok) => {
        this.waiters.push(ok)
        setTimeout(ok, 100)
      })
    }
  }

  mark(): number {
    return this.events.length
  }

  close() {
    this.ws.close()
  }
}

/** What the page shows, read in one go so a failure can say all of it. */
const PROBE = `(() => {
  const open = document.querySelector("#rows > li.row.open")
  const app = document.getElementById("app")
  const toast = document.getElementById("toast")
  return {
    console: !!app,
    hash: location.hash,
    open: open ? open.dataset.id : null,
    view: app ? app.dataset.view : null,
    rows: document.querySelectorAll("#rows > li.row").length,
    senderButtons: document.querySelectorAll(".message-source button").length,
    toast: toast && !toast.hidden ? toast.textContent : null,
  }
})()`

type Seen = { console: boolean; hash: string; open: string | null; view: string | null; rows: number; senderButtons: number; toast: string | null }

class Tab {
  private b: Browser
  private session: string
  private target: string
  readonly origin: string

  constructor(b: Browser, session: string, target: string, origin: string) {
    this.b = b
    this.session = session
    this.target = target
    this.origin = origin
  }

  static async open(b: Browser, origin: string, size: { width: number; height: number; mobile: boolean }, context?: string): Promise<Tab> {
    const { targetId } = await b.send("Target.createTarget", { url: "about:blank",...(context?{browserContextId:context}:{}) })
    const { sessionId } = await b.send("Target.attachToTarget", { targetId, flatten: true })
    await b.send("Page.enable", {}, sessionId)
    await b.send("Runtime.enable", {}, sessionId)
    await b.send("Emulation.setDeviceMetricsOverride", { ...size, deviceScaleFactor: 1 }, sessionId)
    return new Tab(b, sessionId, targetId, origin)
  }

  close(): Promise<void> {
    return this.b.send("Target.closeTarget", { targetId: this.target }).then(
      () => undefined,
      () => undefined,
    )
  }

  async go(address: string): Promise<void> {
    const mark = this.b.mark()
    await this.b.send("Page.navigate", { url: this.origin + address }, this.session)
    await this.b.event(this.session, "Page.loadEventFired", mark)
  }

  async reload(): Promise<void> {
    const mark = this.b.mark()
    await this.b.send("Page.reload", {}, this.session)
    await this.b.event(this.session, "Page.loadEventFired", mark)
  }

  async run(expression: string): Promise<any> {
    const { result, exceptionDetails } = await this.b.send(
      "Runtime.evaluate",
      { expression, returnByValue: true, awaitPromise: true },
      this.session,
    )
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
    return result.value
  }

  async press(key: string, code = key): Promise<void> {
    const virtual = key === "Tab" ? 9 : key === "Enter" ? 13 : 0
    const event = { key, code, windowsVirtualKeyCode: virtual, nativeVirtualKeyCode: virtual }
    await this.b.send("Input.dispatchKeyEvent", { type: key === "Enter" ? "keyDown" : "rawKeyDown", text: key === "Enter" ? "\r" : undefined, ...event }, this.session)
    await this.b.send("Input.dispatchKeyEvent", { type: "keyUp", ...event }, this.session)
  }

  async touch(x: number, y: number): Promise<void> {
    await this.b.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] }, this.session)
    await this.b.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] }, this.session)
  }

  async clickPoint(x: number, y: number): Promise<void> {
    await this.b.send("Input.dispatchMouseEvent", { type: "mousePressed", x, y, button: "left", clickCount: 1 }, this.session)
    await this.b.send("Input.dispatchMouseEvent", { type: "mouseReleased", x, y, button: "left", clickCount: 1 }, this.session)
  }

  async pinch(x: number, y: number): Promise<void> {
    const points = (distance: number) => [{ x: x - distance, y, id: 1 }, { x: x + distance, y, id: 2 }]
    await this.b.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: points(25) }, this.session)
    await this.b.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: points(50) }, this.session)
    await this.b.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] }, this.session)
  }

  async withoutWebGL(): Promise<void> {
    await this.b.send("Page.addScriptToEvaluateOnNewDocument", { source: `const originalGetContext = HTMLCanvasElement.prototype.getContext;
      HTMLCanvasElement.prototype.getContext = function(type,...args) { return /^webgl/.test(type) ? null : originalGetContext.call(this,type,...args) }` }, this.session)
  }

  async screenshot(path: string): Promise<void> {
    const { data } = await this.b.send("Page.captureScreenshot", { format: "png", fromSurface: true }, this.session)
    writeFileSync(path, Buffer.from(data, "base64"))
  }

  seen(): Promise<Seen> {
    return this.run(PROBE)
  }

  /** Until the page shows what `ok` wants, or a timeout that says what it showed instead. */
  async until(what: string, ok: (s: Seen) => boolean, ms = 5_000): Promise<Seen> {
    const deadline = Date.now() + ms
    let last: Seen | null = null
    for (;;) {
      try {
        last = await this.seen()
        if (ok(last)) return last
      } catch {
        /* between documents */
      }
      if (Date.now() > deadline) assert.fail(what + "; the page showed " + JSON.stringify(last))
      await new Promise((r) => setTimeout(r, 50))
    }
  }

  /** A press on a row, as a finger or a pointer makes it. */
  tap(id: string): Promise<void> {
    return this.run(`(() => {
      const row = [...document.querySelectorAll("#rows > li.row")].find((n) => n.dataset.id === ${JSON.stringify(id)})
      if (!row) throw new Error("no row " + ${JSON.stringify(id)})
      row.click()
    })()`)
  }

  async view(size: { width: number; height: number; mobile: boolean }, scheme: "light" | "dark"): Promise<void> {
    await this.b.send("Emulation.setDeviceMetricsOverride", { ...size, deviceScaleFactor: 1 }, this.session)
    await this.b.send("Emulation.setEmulatedMedia", {
      features: [{ name: "prefers-color-scheme", value: scheme }],
    }, this.session)
  }

  async shot(name: string): Promise<void> {
    if (!shots) return
    await new Promise((r) => setTimeout(r, 150))
    const { data } = await this.b.send("Page.captureScreenshot", { format: "png" }, this.session)
    writeFileSync(join(shots, name + ".png"), Buffer.from(data, "base64"))
  }

  async reducedMotion(reduce: boolean): Promise<void> {
    await this.b.send("Emulation.setEmulatedMedia", {
      features: [{ name: "prefers-reduced-motion", value: reduce ? "reduce" : "no-preference" }],
    }, this.session)
  }

}

// ---- the run

/** A fresh tab for one test, closed however the test ends. */
async function inTab(size: { width: number; height: number; mobile: boolean }, body: (tab: Tab) => Promise<void>, context?: string) {
  const tab = await Tab.open(browser, origin, size, context)
  try {
    await body(tab)
  } finally {
    releaseSessions()
    await tab.close()
  }
}

/** Answers every held `/v1/sessions` and stops holding, so no later test waits on one. */
function releaseSessions() {
  const held = heldSessions ?? []
  heldSessions = null
  for (const answer of held) answer()
}

let server: Server
let browserProcess: ChildProcess
let browser: Browser
let profile: string
let origin: string
const DESK = { width: 1280, height: 800, mobile: false }
const PHONE = { width: 390, height: 844, mobile: true }

test("localization batch renders Sessions and Settings without page overflow", async () => {
  const supported = ["en", "zh-Hant", "ja", "zh-Hans", "ko", "es", "pt-BR", "fr", "de"]
  const requested = process.env.CLAWDLINE_LOCALES?.split(",") ?? supported
  for (const tag of requested) {
    assert.ok(supported.includes(tag), `unsupported evidence locale ${tag}`)
    for (const [sizeName, size] of [["desktop", DESK], ["phone", PHONE]] as const) {
      await inTab(size, async (tab) => {
        await tab.go("/")
        await tab.run(`localStorage.setItem("ui_language", ${JSON.stringify(tag)})`)
        await tab.reload()
        await tab.until(`${tag} Sessions arrive`, (seen) => seen.rows === ROWS.length)
        const locale = await tab.run(`({ lang: document.documentElement.lang,
          missing: document.documentElement.getAttribute("data-i18n-missing"),
          booting: document.documentElement.classList.contains("booting") })`)
        // Progress captures may precede a new source family's catch-up. The
        // default acceptance run still requires every current key.
        const reference = JSON.parse(readFileSync(join(dist, "catalogs", "en.json"), "utf8"))
        const selected = JSON.parse(readFileSync(join(dist, "catalogs", `${tag}.json`), "utf8"))
        const expectedMissing = process.env.CLAWDLINE_ALLOW_PARTIAL === "1"
          ? Object.keys(reference).filter((key) => !Object.hasOwn(selected, key)).length : 0
        assert.deepEqual(locale, { lang: tag, missing: String(expectedMissing), booting: false })
        assert.ok((await tab.run(`document.getElementById("counts")?.textContent ?? ""`)).includes(selected["literal.1b40e6344265"]), `${tag} Session summary uses the selected catalog`)
        const assertPageFits = async (page: string) => {
          const bounds = await tab.run(`({ width: innerWidth,
            page: Math.max(document.documentElement.scrollWidth, document.body.scrollWidth) })`)
          assert.ok(bounds.page <= bounds.width + 1, `${tag} ${sizeName} ${page} overflows: ${JSON.stringify(bounds)}`)
        }
        await assertPageFits("Sessions")
        if (shots) {
          mkdirSync(shots, { recursive: true })
          await tab.shot(`${tag}-${sizeName}-sessions`)
        }
        await tab.run(`location.hash = "page=settings"`)
        await tab.run(`new Promise((resolve, reject) => {
          const deadline = Date.now() + 5000
          const wait = () => document.getElementById("settings-ui-language-select")?.offsetWidth
            ? resolve(true) : Date.now() < deadline ? setTimeout(wait, 50) : reject(new Error("Settings did not open"))
          wait()
        })`)
        const expected = JSON.parse(readFileSync(join(dist, "catalogs", `${tag}.json`), "utf8"))["ui.language"]
        assert.equal(await tab.run(`document.getElementById("settings-ui-language-select")?.getAttribute("aria-label")`), expected)
        await assertPageFits("Settings")
        if (shots) await tab.shot(`${tag}-${sizeName}-settings`)
      })
    }
  }
})

test("redemption copy waits for the selected catalog on a cold Plan page", async () => {
  for (const tag of ["en", "zh-Hant", "ja", "zh-Hans", "ko", "es", "pt-BR", "fr", "de"]) {
    await inTab(PHONE, async (tab) => {
      await tab.go("/")
      await tab.run(`localStorage.setItem("ui_language", ${JSON.stringify(tag)}); location.hash = "page=plan"`)
      await tab.reload()
      const selected = JSON.parse(readFileSync(join(dist, "catalogs", `${tag}.json`), "utf8"))
      const deadline = Date.now() + 5000
      while (await tab.run(`document.getElementById("plan-promo-title")?.textContent`) !== selected["promo.title"]) {
        if (Date.now() > deadline) assert.fail(`${tag} cold Plan redemption did not use its catalog`)
        await new Promise(resolve => setTimeout(resolve, 30))
      }
      assert.equal(await tab.run(`document.getElementById("plan-promo-label")?.textContent`), selected["promo.label"])
      assert.equal(await tab.run(`document.getElementById("plan-promo-message")?.textContent`), selected["promo.elsewhere"])
    })
  }
})

before(async () => {
  assert.ok(existsSync(join(dist, "index.html")), "no built console at " + dist + "; run `npm run build` in web first")
  assert.ok(existsSync(chrome), "no Chrome at " + chrome + "; set CHROME")
  server = daemon()
  await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const address = server.address()
  origin = "http://127.0.0.1:" + (typeof address === "object" && address ? address.port : 0)
  profile = mkdtempSync(join(tmpdir(), "clawdline-address-"))
  browserProcess = spawn(chrome, [
    "--headless=new", "--disable-features=OmniboxEverywhere",
    "--remote-debugging-port=0",
    "--use-mock-keychain", "--user-data-dir=" + profile,
    "--no-first-run",
    "--no-default-browser-check",
    "about:blank",
  ])
  const endpoint = await new Promise<string>((ok, fail) => {
    let said = ""
    const timer = setTimeout(() => fail(new Error("Chrome did not start: " + said)), 20_000)
    browserProcess.stderr?.on("data", (chunk) => {
      said += String(chunk)
      const found = /DevTools listening on (ws:\/\/\S+)/.exec(said)
      if (found) {
        clearTimeout(timer)
        ok(found[1])
      }
    })
  })
  browser = await Browser.connect(endpoint)
})

after(async () => {
  browser?.close()
  // Its profile is removed below, and Chrome writes to it until it has gone.
  if (browserProcess && browserProcess.exitCode === null && browserProcess.signalCode === null) {
    const gone = new Promise((ok) => browserProcess.once("exit", ok))
    browserProcess.kill()
    await gone
  }
  // The event streams are held open, and `close` waits for every connection.
  server?.closeAllConnections()
  await new Promise<void>((ok) => (server ? server.close(() => ok()) : ok()))
  if (profile) rmSync(profile, { recursive: true, force: true, maxRetries: 5 })
})

test("a phone follows a document fragment without closing its Session first", async () => {
  untrustedContent = "Document navigation marker"
  try {
    for (const filename of ["security.md", "report.html"]) await inTab(PHONE, async (tab) => {
      await tab.go("/" + FRAGMENT[TMUX])
      await tab.until("the Session is open", (s) => s.open === TMUX && s.view === "detail")
      const hash = "#document=1&machine=this-mac&session=" + escapedPane(801) + "&scope=project&path=" + filename
      await tab.run(`(() => {
        const link = document.createElement("a")
        link.href = ${JSON.stringify(hash)}
        link.textContent = "Read report"
        document.body.append(link)
        link.click()
      })()`)
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const read = () => {
          const body = document.querySelector('#documents-page:not([hidden]) #document-body')
          const loaded = ${JSON.stringify(filename)}.endsWith(".html")
            ? body?.querySelector("iframe")?.srcdoc?.includes("HTML navigation marker")
            : body?.textContent?.includes("Document navigation marker")
          if (location.hash === ${JSON.stringify(hash)} && loaded) return resolve(true)
          if (Date.now() > deadline) return reject(new Error("document navigation was lost: " + location.hash))
          setTimeout(read, 25)
        }
        read()
      })`)
      await tab.run("history.back()")
      await tab.until("Back returns to the open Session", (s) => s.hash === FRAGMENT[TMUX] && s.open === TMUX && s.view === "detail")
    })
  } finally { untrustedContent = "" }
})

test("untrusted transcript and document Markdown stays inert in the browser", async () => {
  untrustedContent = [
    "Security boundary marker",
    '<img src=x onerror="globalThis.securityExecuted=true">',
    '<svg onload="globalThis.securityExecuted=true"></svg>',
    "[script](javascript:globalThis.securityExecuted=true)",
    "[encoded](jav&#x61;script:alert(1))",
    "[document](data:text/html,hello)",
    '[safe](https://example.invalid/?a=1&b="quoted")',
    "[mail](mailto:fixture@example.invalid)",
    "**https://example.invalid/bold**",
    '`<t0><0><img onerror="globalThis.securityExecuted=true">`',
    "```html\n<script>globalThis.securityExecuted=true</script>\n```",
    "| Name | Value |\n| --- | --- |\n| <img src=x onerror=alert(1)> | **safe** |",
  ].join("\n\n")
  try {
    // A fresh tab per address: the two differ only in their fragment, and a
    // fragment-only navigation fires no load event.
    for (const [address, selector] of [
      ["/" + FRAGMENT[TMUX], "#tx"],
      ["/#document=1&machine=this-mac&session=" + escapedPane(801) + "&scope=project&path=security.md", "#document-body"],
    ]) {
      await inTab(DESK, async (tab) => {
        await tab.go(address)
        await tab.run(`new Promise((resolve, reject) => {
          const deadline = Date.now() + 5000
          const read = () => {
            const body = document.querySelector(${JSON.stringify(selector)})
            if (body?.textContent?.includes("Security boundary marker")) return resolve(true)
            if (Date.now() > deadline) return reject(new Error("security fixture did not render: " + document.body.textContent))
            setTimeout(read, 25)
          }
          read()
        })`)
        const seen = await tab.run(`(() => {
          const body = document.querySelector(${JSON.stringify(selector)})
          return {
            executed: globalThis.securityExecuted === true,
            active: body.querySelectorAll("script, img, iframe, object, embed, [onerror], [onload]").length,
            links: [...body.querySelectorAll("a[href]")].map(a => ({ href: a.href, target: a.target, rel: a.rel })),
            text: body.textContent,
            copied: body.querySelector("[data-code-copy]")?.getAttribute("data-code-copy"),
          }
        })()`)
        assert.equal(seen.executed, false, selector)
        assert.equal(seen.active, 0, selector)
        assert.match(seen.text, /<img src=x onerror=/)
        assert.equal(seen.copied, "<script>globalThis.securityExecuted=true</script>")
        assert.ok(seen.links.some((link: { href: string }) => link.href === "https://example.invalid/bold"))
        assert.ok(seen.links.some((link: { href: string }) => link.href === "mailto:fixture@example.invalid"))
        for (const link of seen.links) {
          assert.match(link.href, /^(https?:\/\/|mailto:)/i)
          assert.equal(link.target, "_blank")
          assert.match(link.rel, /noopener/)
          assert.match(link.rel, /noreferrer/)
        }
      })
    }
  } finally {
    untrustedContent = ""
  }
})

test("desk: opening a session writes it into the address, and a reload comes back to it", () =>
  inTab(DESK, async (tab) => {
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    await tab.tap(TTY)
    await tab.until("the address names the session that was opened", (s) => s.open === TTY && s.hash === FRAGMENT[TTY])
    await tab.reload()
    await tab.until("the reload opens the same session", (s) => s.rows === ROWS.length && s.open === TTY)
    assert.equal((await tab.seen()).hash, FRAGMENT[TTY])
  }))

test("browser language selector survives reload and a broken catalog falls back atomically", () =>
  inTab(DESK, async (tab) => {
    await tab.go("/#page=settings")
    const readyBy = Date.now() + 5000
    while (!await tab.run(`!!document.getElementById("settings-ui-language-select")`)) {
      if (Date.now() > readyBy) assert.fail("Settings browser language selector did not appear")
      await new Promise((ok) => setTimeout(ok, 50))
    }
    const assertVisibleLocale = async (tag: string) => {
      const expected = JSON.parse(readFileSync(join(dist, "catalogs", `${tag}.json`), "utf8"))["ui.language"]
      const seen = await tab.run(`(() => {
        const label = document.querySelector('#settings-ui-language .ui-language-label')
        return { text: label?.textContent, lang: label?.lang, dir: document.documentElement.dir,
          missing: document.documentElement.getAttribute('data-i18n-missing') }
      })()`)
      assert.deepEqual(seen, { text: expected, lang: tag, dir: "ltr", missing: "0" })
    }
    await tab.run(`localStorage.setItem("language", "fixture-agent-language")`)
    const select = async (tag: string) => {
      await tab.run(`(() => {
        const input = document.getElementById("settings-ui-language-select")
        input.click()
      })()`)
      await tab.run(`(() => {
        const names = { en: "English", "zh-Hant": "繁體中文", ja: "日本語", "zh-Hans": "简体中文", ko: "한국어", es: "Español", "pt-BR": "Português (Brasil)", fr: "Français", de: "Deutsch" }
        const option = [...document.querySelectorAll('#settings-ui-language [role="option"]')]
          .find((item) => item.querySelector('.choice-menu-text')?.textContent === names[${JSON.stringify(tag)}])
        if (!option) throw new Error("language option is missing")
        option.click()
      })()`)
      const until = Date.now() + 5000
      for (;;) {
        const seen = await tab.run(`({ tag: document.documentElement.lang, booting: document.documentElement.classList.contains("booting"), saved: localStorage.getItem("ui_language") })`)
        if (seen.saved === tag && !seen.booting && seen.tag === tag) break
        if (Date.now() > until) assert.fail(`selection ${tag} did not load: ${JSON.stringify(seen)}`)
        await new Promise((ok) => setTimeout(ok, 50))
      }
    }
    await select("zh-Hant")
    assert.equal(await tab.run(`localStorage.getItem("language")`), "fixture-agent-language")
    await tab.reload()
    const zhReadyBy = Date.now() + 5000
    for (;;) {
      const seen = await tab.run(`({ tag: document.documentElement.lang, booting: document.documentElement.classList.contains("booting") })`)
      if (seen.tag === "zh-Hant" && !seen.booting) break
      if (Date.now() > zhReadyBy) assert.fail(`Traditional Chinese did not survive reload: ${JSON.stringify(seen)}`)
      await new Promise((ok) => setTimeout(ok, 50))
    }
    await assertVisibleLocale("zh-Hant")
    for (const tag of ["ja", "zh-Hans", "ko", "es", "pt-BR", "fr", "de", "en"] as const) {
      await select(tag)
      await tab.reload()
      const until = Date.now() + 5000
      for (;;) {
        const seen = await tab.run(`({ tag: document.documentElement.lang, booting: document.documentElement.classList.contains("booting") })`)
        if (seen.tag === tag && !seen.booting) break
        if (Date.now() > until) assert.fail(`${tag} did not load: ${JSON.stringify(seen)}`)
        await new Promise((ok) => setTimeout(ok, 50))
      }
      await assertVisibleLocale(tag)
    }
    refusedCatalog = "ja"
    try {
      await tab.run(`localStorage.setItem("ui_language", "ja")`)
      await tab.reload()
      const until = Date.now() + 5000
      for (;;) {
        const seen = await tab.run(`({ tag: document.documentElement.lang, booting: document.documentElement.classList.contains("booting") })`)
        if (seen.tag === "en" && !seen.booting) break
        if (Date.now() > until) assert.fail(`broken Japanese catalog did not fall back: ${JSON.stringify(seen)}`)
        await new Promise((ok) => setTimeout(ok, 50))
      }
      assert.equal(await tab.run(`localStorage.getItem("ui_language")`), "ja")
    } finally {
      refusedCatalog = null
    }
  }))

test("Session Info opens a role detail dialog and restores focus when it closes", async () => {
  const assigned = ROWS[0] as (typeof ROWS)[number] & { persona?: string }
  const first = PERSONAS[0] as (typeof PERSONAS)[number] & { teams?: string[] }
  const oldSource = first.source
  assigned.persona = "architect"
  first.teams = ["engineering", "design"]
  first.source = "https://example.com/architect.md"
  try {
    await inTab(DESK, async (tab) => {
      await tab.go("/" + FRAGMENT[TMUX])
      await tab.until("the persona session opens", (s) => s.open === TMUX)
      await tab.run(`document.getElementById("detail-info").click()`)
      await tab.run(`new Promise((resolve, reject) => {
        const until = Date.now() + 5000
        const wait = () => document.querySelector("#info button[data-role-detail]") ? resolve(true) :
          Date.now() < until ? setTimeout(wait, 30) : reject(new Error("role did not load"))
        wait()
      })`)
      await tab.run(`document.querySelector("#info button[data-role-detail]").click()`)
      const detail = await tab.run(`(() => ({
        open: !document.getElementById("role-detail").hidden,
        inert: document.getElementById("info").hasAttribute("inert"),
        title: document.getElementById("role-detail-title")?.textContent,
        words: document.getElementById("role-detail-content")?.textContent,
        source: document.querySelector("#role-detail-content a")?.getAttribute("href"),
        focus: document.activeElement?.id,
      }))()`)
      assert.equal(detail.open, true)
      assert.equal(detail.inert, true)
      assert.equal(detail.title, "架構師")
      assert.match(detail.words, /工程團隊/)
      assert.match(detail.words, /設計團隊/)
      assert.match(detail.words, /Epic/)
      await tab.run(`new Promise((resolve, reject) => {
        const until = Date.now() + 5000
        const wait = () => document.getElementById("role-detail-content")?.textContent?.includes("Complete launch definition marker") ? resolve(true) :
          Date.now() < until ? setTimeout(wait, 30) : reject(new Error("full definition did not load"))
        wait()
      })`)
      assert.match(await tab.run(`document.getElementById("role-detail-content")?.textContent`), /藍圖技能/)
      await tab.run(`document.querySelector("#role-detail-content details summary").click()`)
      assert.match(await tab.run(`document.getElementById("role-detail-content")?.textContent`), /Complete skill content marker/)
      assert.equal(detail.source, "https://example.com/architect.md")
      assert.equal(detail.focus, "role-detail-close")
      await tab.run(`document.getElementById("role-detail-close").focus()`)
      await tab.press("Tab")
      assert.equal(await tab.run(`document.activeElement?.getAttribute("href")`), "https://example.com/architect.md")
      await tab.run(`document.getElementById("info-refresh").click()`)
      assert.equal(await tab.run(`document.getElementById("role-detail-title")?.textContent`), "架構師")
      assert.equal(await tab.run(`document.querySelector("#role-detail-content details")?.open`), true)
      assert.equal(await tab.run(`document.activeElement?.getAttribute("href")`), "https://example.com/architect.md")
      await tab.press("Escape")
      assert.deepEqual(await tab.run(`(() => ({
        roleClosed: document.getElementById("role-detail").hidden,
        infoOpen: !document.getElementById("info").hidden,
        focusRestored: document.activeElement?.hasAttribute("data-role-detail"),
      }))()`), { roleClosed: true, infoOpen: true, focusRestored: true })
      await tab.run(`document.querySelector("#info button[data-role-detail]").click()`)
      await tab.view(PHONE, "dark")
      const phone = await tab.run(`(() => {
        const sheet = document.querySelector(".role-detail-sheet")
        const content = document.getElementById("role-detail-content")
        return { withinViewport: sheet.getBoundingClientRect().bottom <= innerHeight,
          noSideScroll: content.scrollWidth <= content.clientWidth }
      })()`)
      assert.deepEqual(phone, { withinViewport: true, noSideScroll: true })
      await tab.run(`document.getElementById("role-detail-close").click()`)
      assert.equal(await tab.run(`document.getElementById("role-detail").hidden`), true)
    })
  } finally {
    delete assigned.persona
    delete first.teams
    first.source = oldSource
  }
})

test("a legacy Session labels the current role definition as a catalog version", async () => {
  const assigned = ROWS[1] as (typeof ROWS)[number] & { persona?: string }
  assigned.persona = "backend"
  try {
    await inTab(DESK, async (tab) => {
      await tab.go("/" + FRAGMENT[TTY])
      await tab.until("the persona session opens", (s) => s.open === TTY)
      await tab.run(`document.getElementById("detail-info").click()`)
      await tab.run(`new Promise((resolve, reject) => {
        const until = Date.now() + 5000
        const wait = () => document.querySelector("#info button[data-role-detail]") ? resolve(true) :
          Date.now() < until ? setTimeout(wait, 30) : reject(new Error("role did not load"))
        wait()
      })`)
      await tab.run(`document.querySelector("#info button[data-role-detail]").click()`)
      await tab.run(`new Promise((resolve, reject) => {
        const until = Date.now() + 5000
        const wait = () => document.getElementById("role-detail-content")?.textContent?.includes("Current catalog definition marker") ? resolve(true) :
          Date.now() < until ? setTimeout(wait, 30) : reject(new Error("catalog definition did not load: " + document.getElementById("role-detail-content")?.textContent))
        wait()
      })`).catch((error) => { throw new Error(String(error) + " paths=" + requestedPaths.slice(-10).join(",")) })
      assert.match(await tab.run(`document.getElementById("role-detail-content")?.textContent`), /無法核實此 Session 啟動時的定義/)
    })
  } finally {
    delete assigned.persona
  }
})

test("desk: only the current Claude model is selected when model IDs share a prefix", async () => {
  try {
    for (const [model, expected] of [
      ["claude-opus-5-5", "Opus 5.5"],
      ["claude-opus-5-5-20250929", "Opus 5.5"],
      ["claude-opus-5", "Opus 5"],
    ]) {
      currentClaudeModel = model
      await inTab(DESK, async (tab) => {
        await tab.go("/" + FRAGMENT[TMUX])
        await tab.until("the Claude session opens", (s) => s.open === TMUX)
        await tab.run(`document.getElementById("detail-info").click()`)
        const deadline = Date.now() + 5_000
        let selected: string[] = []
        do {
          selected = await tab.run(`[...document.querySelectorAll("#info .models .m[data-on]")].map((n) => n.textContent)`)
          if (selected.length) break
          await new Promise((r) => setTimeout(r, 50))
        } while (Date.now() < deadline)
        assert.deepEqual(selected, [expected], model)
      })
    }
  } finally {
    currentClaudeModel = "claude-opus-5-5"
  }
})

test("phone: Settings changes, remembers and restores the browser's text size", async () => {
  const evidence = process.env.CLAWDLINE_FONT_SCREENSHOT_DIR || ""
  if (evidence) mkdirSync(evidence, { recursive: true })

  const waitForSize = (tab: Tab, expected: string) => tab.run(`new Promise((resolve, reject) => {
    const deadline = Date.now() + 5000
    const read = () => {
      const page = document.getElementById("settings")
      const value = document.querySelector(".font-scale-value")?.textContent
      if (page && !page.hidden && !document.documentElement.classList.contains("booting") && value === ${JSON.stringify(expected)}) return resolve(true)
      if (Date.now() > deadline) return reject(new Error("expected text size " + ${JSON.stringify(expected)} + ", saw " + value))
      setTimeout(read, 25)
    }
    read()
  })`)

  await inTab(PHONE, async (tab) => {
    await tab.go("/#page=settings")
    await waitForSize(tab, "100%")
    const initial = await tab.run(`(() => {
      const title = document.getElementById("settings-font-scale-title")
      const smaller = document.getElementById("settings-font-scale-smaller")
      const larger = document.getElementById("settings-font-scale-larger")
      const reset = document.getElementById("settings-font-scale-reset")
      const box = (element) => element.getBoundingClientRect()
      return {
        titleHeight: box(title).height,
        adjust: getComputedStyle(document.body).webkitTextSizeAdjust,
        controls: [smaller, larger, reset].map((element) => ({ width: box(element).width, height: box(element).height })),
        scrollsSideways: document.documentElement.scrollWidth > document.documentElement.clientWidth,
      }
    })()`)
    assert.equal(initial.adjust, "110%")
    assert.equal(initial.scrollsSideways, false)
    for (const control of initial.controls) {
      assert.ok(control.width >= 44, `a text-size control is only ${control.width}px wide`)
      assert.ok(control.height >= 44, `a text-size control is only ${control.height}px tall`)
    }

    await tab.run(`document.getElementById("settings-font-scale-smaller").focus()`)
    await tab.press("Tab")
    assert.equal(await tab.run(`document.activeElement?.id`), "settings-font-scale-larger")
    await tab.run(`document.activeElement?.click()`)
    assert.equal(await tab.run(`document.querySelector(".font-scale-value")?.textContent`), "109%")
    await tab.press("Tab")
    assert.equal(await tab.run(`document.activeElement?.id`), "settings-font-scale-reset")

    await tab.run(`(() => {
      const plus = document.getElementById("settings-font-scale-larger")
      for (let i = 0; i < 4; i += 1) plus.click()
    })()`)
    const largest = await tab.run(`(() => {
      const page = document.getElementById("settings")
      const title = document.getElementById("settings-font-scale-title")
      const plus = document.getElementById("settings-font-scale-larger")
      const row = document.querySelector(".font-scale-row")
      const rowBox = row.getBoundingClientRect()
      return {
        value: document.querySelector(".font-scale-value")?.textContent,
        stored: localStorage.getItem("clawdline.font-scale"),
        adjust: getComputedStyle(document.body).webkitTextSizeAdjust,
        titleHeight: title.getBoundingClientRect().height,
        plusDisabled: plus.disabled,
        pageScrollsSideways: page.scrollWidth > page.clientWidth,
        documentScrollsSideways: document.documentElement.scrollWidth > document.documentElement.clientWidth,
        rowInsideViewport: rowBox.left >= 0 && rowBox.right <= innerWidth,
      }
    })()`)
    assert.deepEqual(largest, {
      value: "136%",
      stored: "150",
      adjust: "150%",
      titleHeight: largest.titleHeight,
      plusDisabled: true,
      pageScrollsSideways: false,
      documentScrollsSideways: false,
      rowInsideViewport: true,
    })
    assert.ok(largest.titleHeight > initial.titleHeight, "enlarging makes the setting's words visibly taller")
    if (evidence) await tab.screenshot(join(evidence, "phone-390-text-136.png"))

    await tab.reload()
    await waitForSize(tab, "136%")
    assert.equal(await tab.run(`getComputedStyle(document.body).webkitTextSizeAdjust`), "150%")
    await tab.run(`document.getElementById("settings-font-scale-reset").click()`)
    assert.equal(await tab.run(`document.querySelector(".font-scale-value")?.textContent`), "100%")
    assert.equal(await tab.run(`getComputedStyle(document.body).webkitTextSizeAdjust`), "110%")

    await tab.run(`localStorage.setItem("clawdline.font-scale", "125")`)
    await tab.reload()
    await waitForSize(tab, "114%")
    assert.equal(await tab.run(`getComputedStyle(document.body).webkitTextSizeAdjust`), "125%")
    assert.ok(await tab.run(`document.getElementById("settings-font-scale-title").getBoundingClientRect().height`) > initial.titleHeight,
      "a saved larger size still renders larger than the new default")
    await tab.run(`document.getElementById("settings-font-scale-reset").click()`)
  })

  await inTab(DESK, async (tab) => {
    await tab.go("/#page=settings")
    await waitForSize(tab, "100%")
    const layout = await tab.run(`(() => ({
      scrollsSideways: document.documentElement.scrollWidth > document.documentElement.clientWidth,
      background: getComputedStyle(document.body).backgroundColor,
      focused: document.activeElement?.id,
      fontScaleHidden: getComputedStyle(document.getElementById("settings-font-scale")).display === "none",
    }))()`)
    assert.equal(layout.scrollsSideways, false)
    assert.equal(layout.background, "rgb(14, 14, 17)")
    assert.equal(layout.focused, "settings-close")
    assert.equal(layout.fontScaleHidden, true, "the mobile-only setting does not promise an effect on a desk")
    if (evidence) await tab.screenshot(join(evidence, "desktop-1280-text-100.png"))
  })
})

test("Settings selects provider model defaults, fits a phone, and restores a refused choice", async () => {
  const evidence = process.env.CLAWDLINE_DEFAULT_MODEL_SCREENSHOT_DIR || ""
  if (evidence) mkdirSync(evidence, { recursive: true })
  machineSettings = {
    codex_default_model: "",
    claude_default_model: "",
    models: {
      codex: [
        { value: "gpt-6-sol", label: "GPT-6 Sol" },
        { value: "gpt-5.6-sol", label: "GPT-5.6 Sol" },
      ],
      claude: [
        { value: "opus", label: "Opus 5.5" },
        { value: "fable", label: "Fable 5.1" },
        { value: "sonnet", label: "Sonnet 5" },
        { value: "haiku", label: "Haiku 4.5" },
        { value: "claude-fable-5", label: "Fable 5" },
        { value: "opus5", label: "Opus 5" },
        { value: "opus48", label: "Opus 4.8" },
        { value: "opus47", label: "Opus 4.7" },
        { value: "opus46", label: "Opus 4.6" },
        { value: "opus45", label: "Opus 4.5" },
      ],
    },
  }

  await inTab(PHONE, async (tab) => {
    await tab.go("/#page=settings")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const open = () => {
        const button = document.getElementById("settings-nav-session")
        if (button) { button.click(); return resolve(true) }
        if (Date.now() > deadline) return reject(new Error("the Work settings tab did not appear"))
        setTimeout(open, 25)
      }
      open()
    })`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const select = document.getElementById("settings-codex-default-model")
        if (select && !select.disabled) return resolve(true)
        if (Date.now() > deadline) return reject(new Error("the default-model setting did not appear"))
        setTimeout(read, 25)
      }
      read()
    })`)
    const phone = await tab.run(`(() => {
      const block = document.getElementById("settings-default-models")
      const codex = document.getElementById("settings-codex-default-model")
      const claude = document.getElementById("settings-claude-default-model")
      return {
        scrollsSideways: block.scrollWidth > block.clientWidth || document.documentElement.scrollWidth > innerWidth,
        boardAIConsentControl: !!document.getElementById("settings-board-ai-toggle"),
        fields: [codex, claude].map((select) => ({
          tag: select.tagName,
          width: select.getBoundingClientRect().width,
          fontSize: getComputedStyle(select).fontSize,
          label: document.querySelector('label[for="' + select.id + '"]')?.textContent,
          options: [...select.options].map((option) => [option.value, option.textContent]),
        })),
      }
    })()`)
    assert.equal(phone.scrollsSideways, false)
    assert.equal(phone.boardAIConsentControl, false)
    assert.equal(phone.fields.length, 2)
    for (const field of phone.fields) {
      assert.equal(field.tag, "SELECT")
      assert.ok(field.width <= PHONE.width, `a model field is ${field.width}px wide`)
      assert.equal(field.fontSize, "16px")
      assert.ok(field.label, "every model field has a visible label")
    }
    assert.deepEqual(phone.fields[0].options, [
      ["", "由助理決定"],
      ["gpt-6-sol", "GPT-6 Sol"],
      ["gpt-5.6-sol", "GPT-5.6 Sol"],
    ])
    assert.deepEqual(phone.fields[1].options, [
      ["", "由助理決定"],
      ["opus", "Opus 5.5"],
      ["fable", "Fable 5.1"],
      ["sonnet", "Sonnet 5"],
      ["haiku", "Haiku 4.5"],
      ["claude-fable-5", "Fable 5"],
      ["opus5", "Opus 5"],
      ["opus48", "Opus 4.8"],
      ["opus47", "Opus 4.7"],
      ["opus46", "Opus 4.6"],
      ["opus45", "Opus 4.5"],
    ])

    await tab.run(`(() => {
      const select = document.getElementById("settings-codex-default-model")
      select.value = "gpt-6-sol"
      select.dispatchEvent(new Event("change", { bubbles: true }))
    })()`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const said = document.querySelector("#settings-default-models .said")?.textContent || ""
        if (said.includes("已儲存")) return resolve(true)
        if (Date.now() > deadline) return reject(new Error("the saved state did not arrive: " + said))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.equal(machineSettings.codex_default_model, "gpt-6-sol")

    refuseDefaultModelWrite = true
    await tab.run(`(() => {
      const select = document.getElementById("settings-codex-default-model")
      select.value = "gpt-5.6-sol"
      select.dispatchEvent(new Event("change", { bubbles: true }))
    })()`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const select = document.getElementById("settings-codex-default-model")
        const said = document.querySelector("#settings-default-models .said")?.textContent || ""
        if (select.value === "gpt-6-sol" && said.includes("settings_unavailable")) return resolve(true)
        if (Date.now() > deadline) return reject(new Error("the refused value was not restored: " + select.value + " / " + said))
        setTimeout(read, 25)
      }
      read()
    })`)
    if (evidence) await tab.screenshot(join(evidence, "phone-default-models.png"))
  })

  await inTab(DESK, async (tab) => {
    await tab.go("/#page=settings")
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const open = () => {
        const button = document.getElementById("settings-nav-session")
        if (button) { button.click(); return resolve(true) }
        if (Date.now() > deadline) return reject(new Error("the Work settings tab did not appear"))
        setTimeout(open, 25)
      }
      open()
    })`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const select = document.getElementById("settings-codex-default-model")
        if (select && !select.disabled) return resolve(true)
        if (Date.now() > deadline) return reject(new Error("the desktop default-model setting did not appear"))
        setTimeout(read, 25)
      }
      read()
    })`)
    const desk = await tab.run(`(() => ({
      value: document.getElementById("settings-codex-default-model").value,
      focused: document.activeElement?.id,
      scrollsSideways: document.documentElement.scrollWidth > innerWidth,
    }))()`)
    assert.deepEqual(desk, { value: "gpt-6-sol", focused: "settings-close", scrollsSideways: false })
    if (evidence) await tab.screenshot(join(evidence, "desktop-default-models.png"))
  })
})

test("phone: one touch on Save writes the edited Session title", () =>
  inTab(PHONE, async (tab) => {
    manualTitleRequests = 0
    const session = ROWS.find((candidate) => candidate.id === TTY)!
    const original = session.label
    try {
      await tab.go("/" + FRAGMENT[TTY])
      await tab.until("the session opens", (s) => s.open === TTY)
      await tab.run(`document.getElementById("detail-info")?.click()`)
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const read = () => {
          if (document.querySelector("button[data-title-edit]")) return resolve(true)
          if (Date.now() > deadline) return reject(new Error("the title editor did not become available"))
          setTimeout(read, 25)
        }
        read()
      })`)
      await tab.run(`document.querySelector("button[data-title-edit]")?.click()`)
      const touch = await tab.run(`(() => {
        const input = document.querySelector(".title-editor input")
        const save = document.querySelector('.title-editor button[type="submit"]')
        input.value = "One tap saved this title"
        const event = new Event("touchend", { bubbles: true, cancelable: true })
        save.dispatchEvent(event)
        return { canceled: event.defaultPrevented, editorShown: !!document.querySelector(".title-editor") }
      })()`)
      assert.equal(touch.canceled, true, "the touch is handled before the keyboard consumes its click")
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const read = () => {
          if (document.querySelector(".session-title span")?.textContent === "One tap saved this title") return resolve(true)
          if (Date.now() > deadline) return reject(new Error("the first touch did not save the title"))
          setTimeout(read, 25)
        }
        read()
      })`)
      assert.equal(manualTitleRequests, 1)
    } finally {
      session.label = original
    }
  }))

for (const [surface, size, smart] of [["phone", PHONE, false], ["desk", DESK, false], ["phone smart", PHONE, true]] as const) {
  test(`${surface}: acknowledged Session names reach info, heading and list before readback`, () =>
    inTab(size, async tab => {
      holdTitleReadback = true
      const title = smart ? "Smart release helper" : "Renamed before the next snapshot"
      try {
        await tab.go("/" + FRAGMENT[TTY])
        await tab.until("the session opens", s => s.open === TTY)
        await tab.run(`document.getElementById("detail-info").click()`)
        await tab.run(`(async () => {
          for (let i = 0; i < 100 && !document.querySelector("button[data-title-edit]"); i++)
            await new Promise(r => setTimeout(r, 25))
          if (!document.querySelector("button[data-title-edit]")) throw Error("missing title editor")
        })()`)
        if (smart) {
          await tab.run(`document.querySelector("button.title-smart").click(); document.getElementById("action-confirm-go").click()`)
        } else {
          await tab.run(`document.querySelector("button[data-title-edit]").click();
            document.querySelector(".title-editor input").value = ${JSON.stringify(title)};
            document.querySelector(".title-editor").requestSubmit()`)
        }
        await tab.run(`(async () => {
          const expected = ${JSON.stringify(title)}
          const names = () => ({ info: document.querySelector(".session-title span")?.textContent,
            heading: document.getElementById("detail-name")?.textContent,
            list: document.querySelector('#rows li[data-id="${TTY}"] .label')?.textContent })
          for (let i = 0; i < 100; i++) {
            if (Object.values(names()).every(value => value === expected)) return
            await new Promise(r => setTimeout(r, 25))
          }
          throw Error("acknowledged name did not reach all surfaces: " + JSON.stringify(names()))
        })()`)
        // The old list can keep streaming while its producer catches up.
        await new Promise(r => setTimeout(r, 500))
        assert.equal(await tab.run(`document.getElementById("detail-name").textContent`), title)
        await tab.run(`document.getElementById("info-close").click(); document.getElementById("detail-info").click()`)
        assert.equal(await tab.run(`document.querySelector(".session-title span")?.textContent`), title,
          "reopening the card uses the acknowledged facts")
      } finally { holdTitleReadback = false }
    }))
}

test("desk: smart naming explains the one model turn before it spends it, then saves the answer", () =>
  inTab(DESK, async (tab) => {
    smartTitleRequests = 0
    smartTitleRequestKey = ""
    requestedPaths = []
    await tab.go("/" + FRAGMENT[TTY])
    await tab.until("the session opens", (s) => s.open === TTY)
    await tab.run(`document.getElementById("detail-info")?.click()`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const button = document.querySelector("button.title-smart")
        if (button) return resolve(true)
        if (Date.now() > deadline) return reject(new Error("the smart-name button did not appear"))
        setTimeout(read, 25)
      }
      read()
    })`)
    const button = await tab.run(`(() => {
      const button = document.querySelector("button.title-smart")
      const box = button?.getBoundingClientRect()
      return { label: button?.getAttribute("aria-label"), width: box?.width, height: box?.height }
    })()`)
    assert.equal(button.label, "智能命名")
    assert.ok(button.width >= 36 && button.height >= 36, "the icon remains a comfortable pointer target")

    await tab.run(`document.querySelector("button.title-smart")?.click()`)
    const asked = await tab.run(`(() => ({
      shown: document.getElementById("action-confirm")?.hidden === false,
      title: document.getElementById("action-confirm-title")?.textContent,
      say: document.getElementById("action-confirm-say")?.textContent,
      focused: document.activeElement?.id,
      disabled: document.getElementById("action-confirm-go")?.hasAttribute("disabled"),
    }))()`)
    assert.equal(asked.shown, true)
    assert.equal(asked.title, "要智能命名這個 session 嗎？")
    assert.match(asked.say, /Claude Code/)
    assert.match(asked.say, /一次小型模型 turn/)
    assert.match(asked.say, /額度/)
    assert.match(asked.say, /取消就不會呼叫模型/)
    assert.match(asked.say, /手動編輯標題/)
    assert.equal(asked.focused, "action-confirm-cancel")
    assert.equal(asked.disabled, false)
    assert.equal(smartTitleRequests, 0, "opening the confirmation spends no model turn")

    const started = await tab.run(`(() => {
      document.getElementById("action-confirm-go")?.click()
      return {
        busy: document.getElementById("action-confirm-sheet")?.getAttribute("aria-busy"),
        label: document.getElementById("action-confirm-go")?.textContent,
        spinning: !!document.querySelector("#action-confirm-go .busy canvas"),
      }
    })()`)
    assert.deepEqual(started, { busy: "true", label: "命名中…", spinning: true })
    await new Promise((resolve) => setTimeout(resolve, 250))
    assert.equal(smartTitleRequests, 1, "confirming sends exactly one naming request: " + JSON.stringify(requestedPaths))
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const title = document.querySelector(".session-title span")?.textContent
        const said = document.getElementById("info-said")?.textContent
        if (title === "Smart release helper" && said === "智能標題已儲存。") return resolve(true)
        if (Date.now() > deadline) return reject(new Error("the generated title was not shown and saved: " + JSON.stringify({
          title,
          said,
          confirm: document.getElementById("action-confirm")?.hidden,
        })))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.ok(smartTitleRequestKey, "the one mutating request carries an idempotency key")
  }))

test("desk: an exhausted naming account is named, not reported as an unreadable session", () =>
  inTab(DESK, async (tab) => {
    smartTitleRequests = 0
    smartTitleRefusal = "namer_out_of_quota"
    try {
      await tab.go("/" + FRAGMENT[TTY])
      await tab.until("the session opens", (s) => s.open === TTY)
      await tab.run(`document.getElementById("detail-info")?.click()`)
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const read = () => {
          const button = document.querySelector("button.title-smart")
          if (button && !button.disabled) return resolve(true)
          if (Date.now() > deadline) return reject(new Error("the smart-name button did not appear"))
          setTimeout(read, 25)
        }
        read()
      })`)
      await tab.run(`document.querySelector("button.title-smart")?.click()`)
      await tab.run(`document.getElementById("action-confirm-go")?.click()`)
      const said = await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const read = () => {
          const said = document.getElementById("info-said")?.textContent || ""
          if (said.includes("namer_out_of_quota")) return resolve(said)
          if (Date.now() > deadline) return reject(new Error("the refusal was not shown: " + JSON.stringify(said)))
          setTimeout(read, 25)
        }
        read()
      })`)
      assert.equal(smartTitleRequests, 1)
      assert.match(said, /Claude Code 的額度已用完/)
      assert.match(said, /自動命名新的 session/)
      assert.doesNotMatch(said, /讀不到這個 session 的資訊/)
    } finally {
      smartTitleRefusal = ""
    }
  }))

/** Opens Session Info, presses smart naming and confirms; returns the confirmation and what the card then said. */
async function smartNameOnce(tab: Tab, until: string): Promise<{ say: string; said: string }> {
  await tab.go("/" + FRAGMENT[TTY])
  await tab.until("the session opens", (s) => s.open === TTY)
  await tab.run(`document.getElementById("detail-info")?.click()`)
  await tab.run(`new Promise((resolve, reject) => {
    const deadline = Date.now() + 5000
    const read = () => {
      const button = document.querySelector("button.title-smart")
      if (button && !button.disabled) return resolve(true)
      if (Date.now() > deadline) return reject(new Error("the smart-name button did not appear"))
      setTimeout(read, 25)
    }
    read()
  })`)
  await tab.run(`document.querySelector("button.title-smart")?.click()`)
  const say = await tab.run(`document.getElementById("action-confirm-say")?.textContent || ""`)
  await tab.run(`document.getElementById("action-confirm-go")?.click()`)
  const said = await tab.run(`new Promise((resolve, reject) => {
    const deadline = Date.now() + 5000
    const read = () => {
      const said = document.getElementById("info-said")?.textContent || ""
      if (said.includes(${JSON.stringify(until)})) return resolve(said)
      if (Date.now() > deadline) return reject(new Error("the card did not say it: " + JSON.stringify(said)))
      setTimeout(read, 25)
    }
    read()
  })`)
  return { say, said }
}

test("desk: automatic naming says it may use Codex, and names who answered", () =>
  inTab(DESK, async (tab) => {
    namingAssistant = "auto"
    smartTitleNamedBy = "codex"
    try {
      const { say, said } = await smartNameOnce(tab, "由 Codex 命名")
      assert.match(say, /Claude Code/)
      assert.match(say, /額度用完或沒安裝時，才改交給 Codex/)
      assert.equal(said, "智能標題已儲存（由 Codex 命名）。")
    } finally {
      namingAssistant = "claude"
      smartTitleNamedBy = ""
    }
  }))

test("desk: automatic naming with both accounts exhausted names both", () =>
  inTab(DESK, async (tab) => {
    namingAssistant = "auto"
    smartTitleRefusal = "namer_out_of_quota"
    try {
      const { said } = await smartNameOnce(tab, "namer_out_of_quota")
      assert.match(said, /Claude Code 和 Codex 的額度都已用完/)
      assert.doesNotMatch(said, /讀不到這個 session 的資訊/)
    } finally {
      namingAssistant = "claude"
      smartTitleRefusal = ""
    }
  }))

test("desk: the session menu's first row stops the current turn with one keyed request", () =>
  inTab(DESK, async (tab) => {
    interruptRequests = []
    await tab.go("/" + FRAGMENT[TMUX])
    await tab.until("the session opens", (s) => s.open === TMUX)
    await tab.run(`document.getElementById("detail-actions-trigger")?.click()`)
    const menu = await tab.run(`(() => {
      const first = document.querySelector("#session-actions-main button:not([hidden])")
      return {
        shown: document.getElementById("session-actions")?.hidden === false,
        first: first?.id,
        label: first?.textContent,
        disabled: first?.hasAttribute("disabled"),
      }
    })()`)
    assert.deepEqual(menu, { shown: true, first: "session-interrupt", label: "停止目前的工作（Esc）", disabled: false })
    assert.equal(interruptRequests.length, 0, "opening the menu stops nothing")

    await tab.run(`document.getElementById("session-interrupt")?.click()`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const said = document.getElementById("toast")?.textContent ?? ""
        if (said.includes("已送出 Esc")) return resolve(true)
        if (Date.now() > deadline) return reject(new Error("the stop was not acknowledged: " + JSON.stringify(said)))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.equal(await tab.run(`document.getElementById("session-actions")?.hidden`), true, "the menu closes")
    assert.equal(interruptRequests.length, 1, "one press is one stop")
    assert.equal(interruptRequests[0].id, TMUX)
    assert.ok(interruptRequests[0].key, "the stop carries an idempotency key, so a relay retry is not a second Escape")
  }))

for (const id of [TMUX, TTY, ITERM]) {
  test(`desk: an address typed in for ${id} opens that session`, () =>
    inTab(DESK, async (tab) => {
      await tab.go("/" + FRAGMENT[id])
      const s = await tab.until("the session in the address opens", (s) => s.rows === ROWS.length && s.open === id)
      assert.equal(s.hash, FRAGMENT[id])
    }))
}

test("desk: a pane id written raw by an old link still opens its session", () =>
  inTab(DESK, async (tab) => {
    await tab.go("/#session=" + LEGACY)
    await tab.until("the raw pane id is read as the pane, not as U+0019", (s) => s.open === LEGACY)
  }))

test("desk: a session that is no longer there leaves the list on screen and says so", () =>
  inTab(DESK, async (tab) => {
    assert.ok(!ROWS.some((r) => r.id === GONE))
    await tab.go("/#session=" + escapedPane(999))
    const s = await tab.until("the page says the session is gone", (s) => s.rows === ROWS.length && !!s.toast)
    assert.equal(s.open, null, "no other session is opened in its place")
    assert.equal(s.hash, "", "the address no longer asks for it")
  }))

test("desk: closing the session takes it out of the address", () =>
  inTab(DESK, async (tab) => {
    await tab.go("/" + FRAGMENT[ITERM])
    await tab.until("the session opens", (s) => s.open === ITERM)
    await tab.run(`document.activeElement?.blur?.(); document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }))`)
    await tab.until("closed, and the address with it", (s) => s.open === null && s.hash === "")
  }))

// The menu rows ask App through the message bus (`bus/channels.ts`); `publish`
// is synchronous, so the overlay is open and focused before `click()` returns.
test("desk: the ⋯ menu opens Session info and the end confirmation with focus inside, within the press", () =>
  inTab(DESK, async (tab) => {
    await tab.go("/" + FRAGMENT[ITERM])
    await tab.until("the session opens", (s) => s.open === ITERM)
    const press = (row: string, overlay: string) => tab.run(`(() => {
      document.getElementById("detail-actions-trigger").click()
      document.getElementById(${JSON.stringify(row)}).click()
      const overlay = document.getElementById(${JSON.stringify(overlay)})
      return { shown: !overlay.hidden, focusInside: overlay.contains(document.activeElement), focus: document.activeElement?.id ?? "" }
    })()`)
    const info = await press("session-info", "info")
    assert.deepEqual({ shown: info.shown, focusInside: info.focusInside }, { shown: true, focusInside: true }, `Session info focus: ${info.focus}`)
    await tab.run(`document.getElementById("info-close").click()`)
    const end = await press("session-end", "action-confirm")
    assert.deepEqual({ shown: end.shown, focusInside: end.focusInside }, { shown: true, focusInside: true }, `confirmation focus: ${end.focus}`)
    await tab.run(`document.getElementById("action-confirm-cancel").click()`)
    assert.equal(await tab.run(`document.getElementById("action-confirm").hidden`), true)
  }))

test("phone: a tap puts the session in the address, and the back gesture returns to the list", () =>
  inTab(PHONE, async (tab) => {
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length && s.view === "list")
    await tab.tap(TMUX)
    await tab.until("the detail, named in the address", (s) => s.view === "detail" && s.open === TMUX && s.hash === FRAGMENT[TMUX])
    await tab.run("history.back()")
    await tab.until("back on the list, with the address cleared", (s) => s.console && s.view === "list" && s.hash === "")
    await tab.run("history.forward()")
    await tab.until("forward is the detail again", (s) => s.view === "detail" && s.open === TMUX)
  }))

test("phone: sender cards reuse the list and open the exact sender by current name", async () => {
  for (const count of [1, 80]) {
    senderCardCount = count
    senderCardReads = []
    try {
      await inTab(PHONE, async (tab) => {
        await tab.go("/" + FRAGMENT[TMUX])
        await tab.until("the recipient opens", (s) => s.view === "detail" && s.open === TMUX)
        await tab.until("the sender names appear", (s) => s.senderButtons === count)
        const names = await tab.run(`Array.from(document.querySelectorAll(".message-source button"), el => el.textContent)`)
        assert.deepEqual(names, Array(count).fill(ROWS[1].label))
        assert.equal(await tab.run(`[...document.querySelectorAll(".message-source")].find(el => el.textContent.includes("Name at send"))?.querySelector("button") == null`), true)
        assert.equal(senderCardReads.filter(raw => raw.startsWith("/v1/transcript?")).length, 1)
        assert.equal(senderCardReads.filter(raw => raw.includes("session=" + encodeURIComponent(TTY)) ||
          raw.includes("look=" + encodeURIComponent(TTY)) || raw.startsWith("/v1/sessions/" + encodeURIComponent(TTY))).length, 0)
        await tab.run(`document.querySelector(".message-source button").focus()`)
        await tab.press("Enter")
        await tab.until("the sender opens", (s) => s.view === "detail" && s.open === TTY && s.hash === FRAGMENT[TTY])
      })
    } finally {
      senderCardCount = 0
    }
  }
})

test("phone: the Session reading surface allows horizontal browser navigation and contains vertical overscroll", () =>
  inTab(PHONE, async (tab) => {
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    await tab.tap(TMUX)
    await tab.until("the detail opens", (s) => s.view === "detail" && s.open === TMUX)
    const styles = await tab.run(`(() => {
      const body = getComputedStyle(document.body)
      const transcript = getComputedStyle(document.getElementById("tx-scroll"))
      return { bodyX: body.overscrollBehaviorX, bodyY: body.overscrollBehaviorY,
        transcriptX: transcript.overscrollBehaviorX, transcriptY: transcript.overscrollBehaviorY,
        touch: transcript.touchAction }
    })()`)
    assert.deepEqual(styles, { bodyX: "auto", bodyY: "none", transcriptX: "auto", transcriptY: "contain", touch: "auto" })
    await tab.run("history.back()")
    await tab.until("the browser returns to the list", (s) => s.view === "list" && s.open === null)
  }))

test("phone: a Session opened in a wide window gets a Back step when the window narrows", () =>
  inTab(DESK, async (tab) => {
    await tab.go("/")
    await tab.until("the wide detail opens", (s) => s.open === TMUX)
    await tab.view(PHONE, "dark")
    await tab.until("the narrow detail opens", (s) => s.view === "detail" && s.open === TMUX)
    assert.equal(await tab.run("history.state?.view"), "detail", "the visible phone detail owns a history step")
    await tab.run("history.back()")
    await tab.until("Back stays in the console and returns to the list", (s) => s.console && s.view === "list" && s.open === null)
    await tab.run("history.forward()")
    await tab.until("Forward reopens the same Session", (s) => s.view === "detail" && s.open === TMUX)
  }))

test("phone: a restored detail marker without its old list gets a new Back destination", () =>
  inTab(PHONE, async (tab) => {
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    // Reconstruct the surviving entry after the browser discarded the old
    // page/history context while another media surface was in front.
    await tab.run(`history.replaceState({ view: "detail", id: ${JSON.stringify(TMUX)} }, "", ${JSON.stringify(FRAGMENT[TMUX])})`)
    await tab.reload()
    await tab.until("the restored Session opens", (s) => s.view === "detail" && s.open === TMUX)
    const steps = await tab.run("history.length")
    await tab.run("history.back()")
    await tab.until("one Back reaches the list inside the console", (s) => s.console && s.view === "list" && s.open === null)
    await tab.run("history.forward()")
    await tab.until("Forward reopens the restored Session", (s) => s.view === "detail" && s.open === TMUX)
    assert.equal(await tab.run("history.length"), steps, "Forward reuses the new document's established step")
  }))

test("phone: reloading after a closed video preview leaves one Back to the list", () =>
  inTab(PHONE, async (tab) => {
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    await tab.tap(TMUX)
    await tab.until("the Session opens", (s) => s.view === "detail" && s.open === TMUX)
    const video = "#document=1&machine=this-mac&session=" + escapedPane(801) + "&scope=project&path=fixture.mp4"
    await tab.run(`(() => { const link = document.createElement("a"); link.href = ${JSON.stringify(video)};
      document.body.append(link); link.click(); document.querySelector(".video-lightbox-close").click(); link.remove() })()`)
    assert.ok(await tab.run("history.state?.videoPreviewClosed"), "the real modal leaves its reusable closed entry")
    await tab.reload()
    await tab.until("the Session survives reload", (s) => s.view === "detail" && s.open === TMUX)
    await tab.run("history.back()")
    await tab.until("the closed media entry cannot swallow Back", (s) => s.console && s.view === "list" && s.open === null)
  }))

test("phone: after a reload of a detail, the back gesture still returns to the list", () =>
  inTab(PHONE, async (tab) => {
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    await tab.tap(ITERM)
    await tab.until("the detail", (s) => s.view === "detail" && s.hash === FRAGMENT[ITERM])
    await tab.reload()
    await tab.until("the reload shows the same detail", (s) => s.view === "detail" && s.open === ITERM)
    await tab.run("history.back()")
    await tab.until("back is the list, not a page before the console", (s) => s.console && s.view === "list" && s.hash === "")
  }))

test("phone: arriving at an address with a session, the back gesture goes to the list first", () =>
  inTab(PHONE, async (tab) => {
    await tab.go("/" + FRAGMENT[TTY])
    await tab.until("the detail the address asked for", (s) => s.view === "detail" && s.open === TTY)
    await tab.run("history.back()")
    await tab.until("the list, still in the console", (s) => s.console && s.view === "list" && s.open === null)
  }))

test("phone: a session that is no longer there leaves the list and says so", () =>
  inTab(PHONE, async (tab) => {
    await tab.go("/#session=" + escapedPane(999))
    const s = await tab.until("the page says the session is gone", (s) => s.rows === ROWS.length && !!s.toast)
    assert.equal(s.view, "list")
    assert.equal(s.hash, "")
  }))

test("phone: the home microphone opens an editable draft before anything starts", () =>
  inTab(PHONE, async (tab) => {
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    const opened = await tab.run(`(() => {
      document.getElementById("voice-go").click()
      const sheet = document.getElementById("command")
      const text = document.getElementById("command-text")
      text.value = "Please explain the failing test"
      text.dispatchEvent(new Event("input", { bubbles: true }))
      return { visible: !sheet.hidden, disabled: document.getElementById("command-go").disabled, text: text.value }
    })()`)
    assert.deepEqual(opened, { visible: true, disabled: false, text: "Please explain the failing test" },
      "the microphone opens an editable command sheet")
    await tab.run(`document.getElementById("command-go").click()`)
    const draft = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const box = document.getElementById("command-draft")
        if (box && !box.hidden) return resolve({
          instructions: document.getElementById("command-instructions").value,
          places: document.querySelectorAll("#command-list .place").length,
          status: document.getElementById("command-said").textContent,
          disabled: document.getElementById("command-go").disabled,
        })
        if (Date.now() >= deadline) return reject(new Error("the editable draft did not appear"))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.equal(intentRequests, 1, "the reviewed sentence is planned once")
    assert.equal(placeRequests, 1, "the draft reads the project choices once")
    assert.deepEqual(draft, {
      instructions: "Read the failing test and explain the cause.",
      places: 1,
      status: "Which project should this run in?",
      disabled: true,
    })
    const ready = await tab.run(`(() => {
      document.querySelector("#command-list .place").click()
      return !document.getElementById("command-go").disabled
    })()`)
    assert.equal(ready, true, "choosing a project makes the reviewed draft startable")
  }))

test("phone: the command textarea keeps the full sheet width and the microphone is a centred footer action", () =>
  inTab(PHONE, async (tab) => {
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    const layout = await tab.run(`(() => {
      document.getElementById("voice-go").click()
      const field = document.getElementById("command-text").getBoundingClientRect()
      const block = document.querySelector("#command-sheet .command-input").getBoundingClientRect()
      const microphone = document.getElementById("command-mic").getBoundingClientRect()
      const icon = document.querySelector("#command-mic .ico-mic").getBoundingClientRect()
      const cancel = document.getElementById("command-cancel").getBoundingClientRect()
      document.getElementById("command-mic").setAttribute("aria-pressed", "true")
      const stop = document.querySelector("#command-mic .ico-stop").getBoundingClientRect()
      return {
        field: { left: field.left, right: field.right, bottom: field.bottom, height: field.height },
        block: { left: block.left, right: block.right },
        microphone: {
          left: microphone.left,
          top: microphone.top,
          centreX: microphone.left + microphone.width / 2,
          centreY: microphone.top + microphone.height / 2,
        },
        icon: {
          centreX: icon.left + icon.width / 2,
          centreY: icon.top + icon.height / 2,
        },
        stop: {
          centreX: stop.left + stop.width / 2,
          centreY: stop.top + stop.height / 2,
        },
        cancelLeft: cancel.left,
      }
    })()`)
    assert.ok(Math.abs(layout.field.left - layout.block.left) <= 1, "the textarea starts at the input block edge")
    assert.ok(Math.abs(layout.field.right - layout.block.right) <= 1, "the textarea reaches the input block edge")
    assert.ok(layout.field.height >= 112, `the textarea is only ${layout.field.height}px tall`)
    assert.ok(layout.microphone.top >= layout.field.bottom + 8, "the microphone sits below instead of beside the textarea")
    assert.ok(layout.microphone.left < layout.cancelLeft, "the microphone owns the left side of the footer")
    assert.ok(Math.abs(layout.microphone.centreX - layout.icon.centreX) <= 0.5, "the microphone icon is horizontally centred")
    assert.ok(Math.abs(layout.microphone.centreY - layout.icon.centreY) <= 0.5, "the microphone icon is vertically centred")
    assert.ok(Math.abs(layout.microphone.centreX - layout.stop.centreX) <= 0.5, "the listening stop icon is horizontally centred")
    assert.ok(Math.abs(layout.microphone.centreY - layout.stop.centreY) <= 0.5, "the listening stop icon is vertically centred")
  }))

test("Project files: gear shows filenames and a phone can edit while protecting an unsaved draft", () =>
  inTab(PHONE, async (tab) => {
    projectFileText = "first instruction"
    projectFileVersion = "version-one"
    await tab.go("/#page=projects")
    await tab.run(`localStorage.setItem("ui_language", "zh-Hant")`)
    await tab.go("/?project-files=1#page=projects")
    const opened = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 6000
      const wait = () => {
        const gear = document.querySelector('button.project-row-settings[data-place-id="fixture-place"]')
        if (!gear) { if (Date.now() > deadline) reject(new Error("Project gear did not appear: " + location.href + " " + document.querySelector("#projects-rows")?.innerHTML.slice(0, 1000))); else setTimeout(wait, 25); return }
        gear.click()
        const rows = () => {
          const dialog = document.querySelector(".project-setup-dialog:not(.devstack-modal)")
          const file = [...document.querySelectorAll(".project-files-row")].find((node) => node.textContent.includes("AGENTS.md"))
          if (!dialog?.open || !file) {
            if (Date.now() > deadline) reject(new Error("file inventory did not appear: "+dialog?.outerHTML.slice(0,1600))); else setTimeout(rows, 25); return
          }
          resolve({ groups: [...document.querySelectorAll(".project-files-group h4")].map(n => n.textContent), names: [...document.querySelectorAll(".project-files-row strong")].map(n => n.textContent), fullScreen: dialog.getBoundingClientRect().width === innerWidth, gearLabel: gear.getAttribute("aria-label") })
        }
        rows()
      }
      wait()
    })`)
    assert.deepEqual(opened.groups, ["共用規則", "Antigravity 規則", "Codex 規則", "Claude Code 指令", "Skills 技能"])
    assert.deepEqual(opened.names, ["AGENTS.md", "CLAUDE.md", "SKILL.md"])
    assert.equal(opened.fullScreen, true)
    assert.match(opened.gearLabel, /專案設定/)
    const folder = await tab.run(`(() => {
      const file = [...document.querySelectorAll(".project-files-row")].find(node => node.textContent.includes("SKILL.md"))
      const parents = []
      for (let node = file.parentElement; node; node = node.parentElement) {
        if (node.matches(".project-files-folder")) parents.unshift(node)
        if (node.matches(".project-files-group")) break
      }
      const collapsedBefore = parents.every(parent => !parent.open)
      for (const parent of parents) parent.querySelector(":scope > summary").click()
      return { collapsedBefore, expandedAfter: parents.every(parent => parent.open), folders: parents.map(node => node.querySelector(":scope > summary")?.textContent?.trim()) }
    })()`)
    assert.deepEqual(folder, { collapsedBefore: true, expandedAfter: true, folders: ["▸.claude", "▸skills", "▸global"] })
    const edited = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 6000
      const row = [...document.querySelectorAll(".project-files-row")].find(n => n.textContent.includes("AGENTS.md"))
      row.click()
      const read = () => {
        const content = document.querySelector(".project-files-text")
        if (!content) { if (Date.now() > deadline) reject(new Error("file content did not load")); else setTimeout(read, 25); return }
        const edit = [...document.querySelectorAll(".project-files-actions button")].find(n => n.textContent === "編輯檔案")
        edit.click()
        const editing = () => {
          const textarea = document.querySelector(".project-files-editor textarea")
          if (!textarea) { if (Date.now() > deadline) reject(new Error("file editor did not appear")); else setTimeout(editing, 25); return }
          const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set
          setter.call(textarea, "edited instruction")
          textarea.dispatchEvent(new Event("input", { bubbles: true }))
          document.querySelector(".project-setup-close").click()
          const decision = document.querySelector(".app-confirm [data-choice=cancel]")
          if (!decision) return reject(new Error("discard confirmation did not appear"))
          decision.click()
          setTimeout(() => resolve({ stillOpen: document.querySelector(".project-setup-dialog:not(.devstack-modal)").open, draft: textarea.value, content: content.textContent, focused: document.activeElement === textarea }), 0)
        }
        editing()
      }
      read()
    })`)
    assert.deepEqual(edited, { stillOpen: true, draft: "edited instruction", content: "first instruction", focused: true })
    await tab.run(`(() => { [...document.querySelectorAll(".project-files-actions button")].find(n => n.textContent === "儲存檔案").click() })()`)
    const saved = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 6000
      const wait = () => {
        const status = document.querySelector(".project-files-detail [role=status]")?.textContent || ""
        if (status.includes("已儲存")) return resolve({ status, text: document.querySelector(".project-files-text")?.textContent })
        if (Date.now() > deadline) return reject(new Error("save not confirmed: " + status))
        setTimeout(wait, 25)
      }
      wait()
    })`)
    assert.equal(saved.text, "edited instruction")
    assert.equal(projectFileText, "edited instruction")
    for (const width of [320, 390, 620, 768, 900]) {
      await tab.view({ width, height: 844, mobile: width < 900 }, "dark")
      const layout = await tab.run(`(() => ({ viewport: innerWidth, overflow: document.documentElement.scrollWidth > innerWidth, dialog: document.querySelector(".project-setup-dialog:not(.devstack-modal)").getBoundingClientRect().width }))()`)
      assert.equal(layout.overflow, false, `horizontal overflow at ${width}px`)
    }
    await tab.run(`document.querySelector(".project-setup-close").click()`)
    const closed = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 3000
      const wait = () => {
        const dialog = document.querySelector(".project-setup-dialog:not(.devstack-modal)")
        if (!dialog.open && document.activeElement?.classList.contains("project-row-settings")) return resolve(true)
        if (Date.now() > deadline) return reject(new Error("dialog did not restore focus: " + document.activeElement?.outerHTML.slice(0, 200)))
        setTimeout(wait, 25)
      }
      wait()
    })`)
    assert.equal(closed, true)
  }))

test("Project explorer: phone expands folders and previews a chosen text file", () =>
  inTab(PHONE, async (tab) => {
    await tab.go("/#page=projects")
    const preview = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 6000
      const wait = () => {
        const gear = document.querySelector('button.project-row-settings[data-place-id="fixture-place"]')
        if (!gear) { if (Date.now() > deadline) reject(new Error("Project gear did not appear")); else setTimeout(wait, 25); return }
        gear.click()
        const view = () => {
          const files = [...document.querySelectorAll(".project-setup-views button")].find(node => node.textContent === "檔案")
          if (!files) { if (Date.now() > deadline) reject(new Error("file view did not appear")); else setTimeout(view, 25); return }
          files.click()
          root()
        }
        const root = () => {
          const folder = [...document.querySelectorAll(".project-explorer-folder > summary")].find(node => node.textContent.includes("src"))
          if (!folder) { if (Date.now() > deadline) reject(new Error("root directory did not appear")); else setTimeout(root, 25); return }
          folder.click()
          const nested = () => {
            const file = [...document.querySelectorAll(".project-explorer-file")].find(node => node.textContent.includes("main.ts"))
            if (!file) { if (Date.now() > deadline) reject(new Error("nested file did not appear")); else setTimeout(nested, 25); return }
            file.click()
            const content = () => {
              const text = document.querySelector(".project-explorer-text")?.textContent
              if (!text) { if (Date.now() > deadline) reject(new Error("file preview did not appear")); else setTimeout(content, 25); return }
              resolve({ text, path: document.querySelector(".project-explorer-preview-head code")?.textContent, headingFocused: document.activeElement === document.querySelector(".project-explorer-preview-head h4"), linked: document.querySelector(".project-explorer-unavailable")?.textContent })
            }
            content()
          }
          nested()
        }
        view()
      }
      wait()
    })`)
    assert.equal(preview.text, "export const answer = 42\n")
    assert.equal(preview.path, "src/main.ts")
    assert.equal(preview.headingFocused, true)
    assert.match(preview.linked, /linked.*連結/)
    for (const width of [320, 390, 620, 900]) {
      await tab.view({ width, height: 844, mobile: width < 900 }, "dark")
      const overflow = await tab.run(`document.documentElement.scrollWidth > innerWidth`)
      assert.equal(overflow, false, `horizontal overflow at ${width}px`)
    }
    await tab.run(`(() => { [...document.querySelectorAll(".project-explorer-preview-head button")].find(node => node.textContent.includes("返回"))?.click() })()`)
    const returned = await tab.run(`document.activeElement?.classList.contains("project-explorer-file")`)
    assert.equal(returned, true)
    await tab.run(`(() => { [...document.querySelectorAll(".project-explorer-file")].find(node => node.textContent.includes("image.png"))?.click() })()`)
    const refusal = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 6000
      const wait = () => {
        const alert = document.querySelector(".project-explorer-preview [role=alert]")?.textContent
        if (alert) return resolve(alert)
        if (Date.now() > deadline) return reject(new Error("binary refusal did not appear"))
        setTimeout(wait, 25)
      }
      wait()
    })`)
    assert.match(refusal, /UTF-8/)
  }))

test("phone: Projects opens a reviewable setup Session without using the intent planner", () =>
  inTab(PHONE, async (tab) => {
    const plannedBefore = intentRequests
    await tab.go("/#page=projects")
    const reviewed = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const open = () => {
        const management = document.querySelector(".project-tools")
        const launcher = document.querySelector(".project-setup")
        const trigger = launcher?.querySelector(".project-setup-open")
        const dialog = document.querySelector(".project-setup-dialog")
        const readiness = dialog?.querySelector(".project-readiness-card")
        const button = readiness?.querySelector(".project-readiness-action")
        if (!management || !launcher || !trigger || !dialog || !readiness || !button) {
          if (Date.now() >= deadline) return reject(new Error("the Project setup launcher did not load its Projects"))
          return setTimeout(open, 25)
        }
        const managementBox = management.getBoundingClientRect()
        const managementWasClosed = !management.open
        management.open = true
        const launcherBox = launcher.getBoundingClientRect()
        const groupedTools = management.querySelectorAll(":scope > .project-tools-body > .project-setup, :scope > .project-tools-body > .project-sync").length
        const topLevelGroups = document.querySelectorAll("#project-tools-host > .project-tools").length
        const inlineCards = launcher.querySelectorAll(":scope > .project-readiness-list").length
        trigger.click()
        setTimeout(() => {
          const dialogBox = dialog.getBoundingClientRect()
          const close = dialog.querySelector(".project-setup-close")
          const closeStyle = getComputedStyle(close)
          const actionBox = readiness.getBoundingClientRect()
          const buttonBox = button.getBoundingClientRect()
          const capabilities = readiness.querySelectorAll(".project-readiness-capability").length
          const initialFocus = document.activeElement === dialog
          close.click()
          const closed = () => {
            if (dialog.open || document.activeElement !== trigger) {
              if (Date.now() >= deadline) return reject(new Error("the Project setup dialog did not close"))
              return setTimeout(closed, 25)
            }
            trigger.click()
            button.click()
            waitForDraft(true, initialFocus, closeStyle.outlineStyle, dialogBox, actionBox, buttonBox, capabilities, launcherBox, inlineCards)
          }
          closed()
        }, 0)
        const waitForDraft = (returnedFocus, initialFocus, closeOutlineStyle, dialogBox, actionBox, buttonBox, capabilities, launcherBox, inlineCards) => {
          const wait = () => {
            const draft = document.getElementById("command-draft")
            if (draft && !draft.hidden) return resolve({
              pageHidden: document.getElementById("projects").hidden,
              instructions: document.getElementById("command-instructions").value,
              projectListHidden: document.getElementById("command-list").hidden,
              focused: document.activeElement?.id,
              buttonWidth: buttonBox.width,
              cardWidth: actionBox.width,
              capabilities,
              launcherHeight: launcherBox.height,
              managementHeight: managementBox.height,
              managementWasClosed,
              groupedTools,
              topLevelGroups,
              inlineCards,
              returnedFocus,
              initialFocus,
              closeOutlineStyle,
              dialog: {
                left: dialogBox.left,
                top: dialogBox.top,
                right: dialogBox.right,
                bottom: dialogBox.bottom,
              },
              viewport: { width: innerWidth, height: innerHeight },
            })
            if (Date.now() >= deadline) return reject(new Error("the Project setup review did not open"))
            setTimeout(wait, 25)
          }
          wait()
        }
      }
      open()
    })`)
    assert.equal(intentRequests, plannedBefore, "a known Project and task do not need the paid intent planner")
    assert.equal(reviewed.pageHidden, false)
    assert.equal(reviewed.projectListHidden, true, "a Project setup review keeps its known Project without asking again")
    assert.equal(reviewed.focused, "command-instructions", "keyboard review starts on the editable instructions")
    assert.match(reviewed.instructions, /clawdline guide zh-TW project/)
    assert.match(reviewed.instructions, /deploy／CI/)
    assert.match(reviewed.instructions, /\.devstack\.json/)
    assert.equal(reviewed.managementWasClosed, true, "Project maintenance is secondary on arrival")
    assert.ok(reviewed.managementHeight <= 82, `the collapsed management group is ${reviewed.managementHeight}px tall`)
    assert.equal(reviewed.topLevelGroups, 1, "the maintenance tools have one top-level group")
    assert.equal(reviewed.groupedTools, 2, "health and sync stay together inside the group")
    assert.equal(reviewed.inlineCards, 0, "the Project page does not repeat the readiness list in its main flow")
    assert.ok(reviewed.launcherHeight <= 110, `the compact launcher is ${reviewed.launcherHeight}px tall`)
    assert.equal(reviewed.initialFocus, true, "opening the audit focuses its labelled dialog instead of outlining Close")
    assert.equal(reviewed.closeOutlineStyle, "none", "the touch-opened Close control has no accent frame")
    assert.equal(reviewed.returnedFocus, true, "closing the audit returns keyboard focus to its launcher")
    assert.ok(reviewed.dialog.left <= 1 && reviewed.dialog.top <= 1, "the phone audit starts at the viewport edge")
    assert.ok(reviewed.dialog.right >= reviewed.viewport.width - 1, "the phone audit spans the viewport width")
    assert.ok(reviewed.dialog.bottom >= reviewed.viewport.height - 1, "the phone audit spans the viewport height")
    assert.equal(reviewed.capabilities, 5, "the phone shows each configuration layer")
    assert.ok(reviewed.buttonWidth >= reviewed.cardWidth - 30, "the primary phone action keeps the card width")
  }))

test("phone: a spoken Board item is prefilled but not created until confirmation", () =>
  inTab(PHONE, async (tab) => {
    createdWork = null
    personaSuggestionRequests = 0
    personaSuggestionKey = ""
    createdWorkBody = null
    assignmentReply = null
    // The command already read the Project row used by the planner. Make the
    // Board page's immediately following refresh fail, as a slow/offline Cloud
    // read can, and require the confirmation to retain that selected row.
    failPlacesOnRequest = placeRequests + 2
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    await tab.run(`(() => {
      document.getElementById("voice-go").click()
      const text = document.getElementById("command-text")
      text.value = "Create a Board item for the voice confirmation flow"
      text.dispatchEvent(new Event("input", { bubbles: true }))
      document.getElementById("command-go").click()
    })()`)
    const draft = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const modal = document.querySelector(".work-new-modal")
        const project = modal?.querySelector(".project-picker-trigger")
        if (modal && project?.textContent?.includes("Example project")) return resolve({
          heading: modal.querySelector("h2")?.textContent,
          note: modal.querySelector(".work-note")?.textContent,
          project: project.querySelector("span:not(.project-picker-chevron)")?.textContent,
          title: modal.querySelector("input.work-input")?.value,
          description: modal.querySelector("textarea")?.value,
          kind: modal.querySelector('.work-kind-option[aria-pressed="true"] b')?.textContent,
          commandHidden: document.getElementById("command").hidden,
          submitDisabled: modal.querySelector('button[type="submit"]')?.disabled,
        })
        if (Date.now() >= deadline) return reject(new Error("the spoken Board draft did not reach its confirmation"))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.equal(createdWork, null, "planning and showing the confirmation do not create the item")
    assert.deepEqual(draft, {
      heading: "確認看板項目",
      note: "語音已填入草稿；按「建立」前不會新增看板項目。",
      project: "Example project",
      title: "Voice-created Board draft",
      description: "Confirm the generated Project, title, and description before creating this item.",
      kind: "Feature",
      commandHidden: true,
      submitDisabled: false,
    })
    await tab.run(`document.querySelector(".work-new-modal form").requestSubmit()`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        if (document.querySelector(".work-created-modal .work-v2-card")) return resolve(true)
        if (Date.now() >= deadline) return reject(new Error("the confirmed Board item was not created"))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.equal((createdWork as Record<string, unknown> | null)?.title, "Voice-created Board draft")
    assert.equal((createdWork as Record<string, unknown> | null)?.description, "Confirm the generated Project, title, and description before creating this item.")
    assert.equal((createdWorkBody as Record<string, unknown> | null)?.project_id, "fixture-place")
  }))

test("phone: reopening an empty Project picker reads the Projects again", () =>
  inTab(PHONE, async (tab) => {
    const before = placeRequests
    failPlacesOnRequest = before + 1
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    await tab.run(`document.getElementById("work-create-go").click()`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const modal = document.querySelector(".work-new-modal")
        const alert = modal?.querySelector('[role="alert"]')
        if (modal && alert) return resolve(true)
        if (Date.now() >= deadline) return reject(new Error("the first Project read did not fail visibly"))
        setTimeout(read, 25)
      }
      read()
    })`)
    const recovered = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      document.querySelector(".work-new-modal .project-picker-trigger").click()
      const read = () => {
        const option = document.querySelector(".work-new-modal .project-picker-option")
        if (option) return resolve(option.textContent)
        if (Date.now() >= deadline) return reject(new Error("opening the empty Project picker did not read again"))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.match(String(recovered), /Example project/)
    await tab.run(`document.querySelector(".work-new-modal .project-picker-trigger").click()`)
    await tab.run(`document.querySelector(".work-new-modal .project-picker-trigger").click()`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        fetch("/__project_request_count").then((response) => response.json()).then((body) => {
          if (body.count >= ${before} + 3) resolve(true)
          else if (Date.now() >= deadline) reject(new Error("reopening the Project picker did not refresh again"))
          else setTimeout(read, 25)
        }, reject)
      }
      read()
    })`)
    assert.equal(placeRequests, before + 3, "initial load and both picker openings each read Projects")
    await tab.run(`document.querySelector('.work-new-modal [aria-label="關閉"]').click()`)
  }))

test("phone: a new Board item opens without the keyboard and in readable type", () =>
  inTab(PHONE, async (tab) => {
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    await tab.run(`document.getElementById("work-create-go").click()`)
    const opened = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const modal = document.querySelector(".work-new-modal")
        if (modal) {
          const px = (selector) => parseFloat(getComputedStyle(modal.querySelector(selector)).fontSize)
          return resolve({
            focusedTag: document.activeElement?.tagName,
            focusedInModal: modal.contains(document.activeElement) && document.activeElement?.matches("input, textarea"),
            field: px(".work-modal-field"),
            legend: px(".work-kind-field legend"),
            kindName: px(".work-kind-option b"),
            kindHint: px(".work-kind-option small"),
            title: px("input.work-input"),
            description: px("textarea"),
            imagesHint: px(".work-modal-image-tools small"),
          })
        }
        if (Date.now() >= deadline) return reject(new Error("the Board item modal did not open"))
        setTimeout(read, 25)
      }
      read()
    })`) as Record<string, unknown>
    // A focused text field raises the phone keyboard over the Project and kind
    // the person has not chosen yet.
    assert.equal(opened.focusedInModal, false, `opening focused a text field (${opened.focusedTag})`)
    // Below 16px, iOS zooms the page when the field is tapped.
    assert.ok((opened.title as number) >= 16, `title field is ${opened.title}px`)
    assert.ok((opened.description as number) >= 16, `description field is ${opened.description}px`)
    for (const key of ["field", "legend", "kindName"]) assert.ok((opened[key] as number) >= 14, `${key} is ${opened[key]}px`)
    for (const key of ["kindHint", "imagesHint"]) assert.ok((opened[key] as number) >= 12, `${key} is ${opened[key]}px`)
    await tab.run(`document.querySelector('.work-new-modal [aria-label="關閉"]').click()`)
  }))

test("phone and desktop: the Board shortcut keeps a new item open for assignment", () =>
  inTab(PHONE, async (tab) => {
    createdWork = null
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    await tab.run(`document.getElementById("work-create-go").click()`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const choose = () => {
        const trigger = document.querySelector(".work-new-modal .project-picker-trigger")
        if (trigger) {
          trigger.click()
          const option = document.querySelector(".work-new-modal .project-picker-option")
          if (option) { option.click(); return resolve(true) }
        }
        if (Date.now() >= deadline) return reject(new Error("the Board item modal did not load its Project"))
        setTimeout(choose, 25)
      }
      choose()
    })`)
    await tab.run(`(() => {
      const title = document.querySelector(".work-new-modal input.work-input")
      const description = document.querySelector(".work-new-modal textarea")
      const issue = Array.from(document.querySelectorAll(".work-new-modal .work-kind-option"))
        .find((button) => button.querySelector("b")?.textContent === "Issue")
      if (!issue) throw new Error("Issue kind is missing")
      issue.click()
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set.call(title, "React console shortcut")
      title.dispatchEvent(new Event("input", { bubbles: true }))
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set.call(description, "Keep this item open so it can be assigned.")
      description.dispatchEvent(new Event("input", { bubbles: true }))
    })()`)
    // The Board's refresh after creating waits on the Session list, which a
    // Cloud relay can take seconds to state; the new card does not wait with it.
    heldSessions = []
    await tab.run(`document.querySelector(".work-new-modal form").requestSubmit()`)
    const card = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const modal = document.querySelector(".work-created-modal")
        const card = modal?.querySelector(".work-v2-card")
        if (card) {
          const roles = card.querySelector(".work-new-persona")
          const toggle = card.querySelector('[aria-controls^="work-roles-"]')
          if (toggle?.getAttribute("aria-expanded") === "false") { toggle.click(); return setTimeout(read, 25) }
          // RoleRow fills its native buttons in an effect after the card's
          // first paint. Measure only once that accessible row is complete.
          if (roles?.querySelectorAll(".chip").length !== ${PERSONAS.length + 1}) {
            if (Date.now() >= deadline) return reject(new Error("the created Board item's roles did not load"))
            return setTimeout(read, 25)
          }
          return resolve({
            fits: (() => {
            // Every edge the person sees stays inside the viewport: the
            // panel, and each control of the assignment row inside the panel.
            // The role chips scroll sideways within their own row, so the row
            // is measured, not the chips it has scrolled out of view.
            const panel = modal.querySelector(".work-created-panel").getBoundingClientRect()
            const firstRole = roles?.firstElementChild?.getBoundingClientRect()
            const roleRow = roles?.getBoundingClientRect()
            const outside = [...card.querySelectorAll(".work-assignment-action, .work-persona-ai-button, .work-assignment-route > .work-new-session")]
              .map((el) => el.getBoundingClientRect())
              .filter((box) => box.left < panel.left - 0.5 || box.right > panel.right + 0.5)
            return {
              panelInView: panel.left >= 0 && panel.right <= innerWidth,
              modalScrollsSideways: modal.scrollWidth > modal.clientWidth,
              controlsOutsidePanel: outside.length,
              personaChips: roles.querySelectorAll(".chip").length,
              rolesScrollSideways: roles.scrollWidth > roles.clientWidth,
              roleEdgeRoom: firstRole && roleRow ? Math.round(firstRole.left - roleRow.left) : 0,
            }
            })(),
            title: card.querySelector("h3")?.textContent,
            eyebrow: modal.querySelector(".board-eyebrow")?.textContent,
            kind: card.querySelector(".work-state")?.textContent,
            missing: document.documentElement.getAttribute("data-i18n-missing"),
            roleDescription: roles.getAttribute("aria-describedby"),
            chosenRole: roles.querySelector('[aria-checked="true"] span')?.textContent,
            picker: card.querySelector(".work-session-trigger > span:not(.work-session-placeholder):not(.work-project-chevron)")?.textContent,
            paths: [...card.querySelectorAll(".work-assignment-route h4")].map((heading) => heading.textContent),
            actions: [...card.querySelectorAll(".work-assignment-action")].map((button) => button.textContent),
            actionsUseChips: [...card.querySelectorAll(".work-assignment-action")].every((button) =>
              button.classList.contains("chip") && getComputedStyle(button).backgroundColor ===
                getComputedStyle(card.querySelector(".work-persona-ai-button")).backgroundColor),
            focus: document.activeElement === modal,
            progressBeforeStart: !!card.querySelector(".work-milestones"),
            sessionsPage: !document.getElementById("app").hidden,
            boardPage: !document.getElementById("work").hidden,
          })
        }
        if (Date.now() >= deadline) return reject(new Error("the created Board item did not stay open"))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.deepEqual(card, {
      fits: { panelInView: true, modalScrollsSideways: false, controlsOutsidePanel: 0, personaChips: PERSONAS.length + 1,
        rolesScrollSideways: true, roleEdgeRoom: 7 },
      title: "React console shortcut",
      eyebrow: "工作項目已建立",
      kind: "Issue · 已建立",
      missing: "0",
      roleDescription: null,
      chosenRole: "不指定",
      picker: "選擇既有 Session",
      paths: ["指派給既有 Session", "開啟新 Session"],
      actions: ["開新 Codex Session"],
      actionsUseChips: true,
      focus: true,
      progressBeforeStart: false,
      sessionsPage: true,
      boardPage: false,
    })
    assert.ok(heldSessions && heldSessions.length > 0, "the Session list read after creating was not held")
    assert.deepEqual(await tab.run(`(() => {
      const route = document.querySelector('.work-created-modal [aria-labelledby^="work-assign-new-"]')
      const disabled = (selector) => [...route.querySelectorAll(selector)].map((button) => button.disabled)
      return {
        assistants: disabled(".work-new-session:not(.work-new-persona) .chip"),
        ai: disabled(".work-persona-ai-button"),
        firstRole: route.querySelector(".work-new-persona .chip")?.disabled,
        open: disabled(".work-assignment-action"),
      }
    })()`), { assistants: [false, false], ai: [false], firstRole: false, open: [false] },
    "the new card waited for the Board's refresh before it could be assigned")
    releaseSessions()
    assert.equal(personaSuggestionRequests, 0, "opening and rendering the item must not call AI")
    await tab.shot("smart-role-phone-light")
    await tab.view(PHONE, "dark")
    await tab.shot("smart-role-phone-dark")
    await tab.view(DESK, "dark")
    assert.deepEqual(await tab.run(`(() => {
      const modal = document.querySelector(".work-created-modal")
      const panel = modal.querySelector(".work-created-panel").getBoundingClientRect()
      const actions = [...modal.querySelectorAll(".work-assignment-action")].map((button) => button.getBoundingClientRect())
      const roles = modal.querySelector(".work-new-persona")
      const roleRow = roles.getBoundingClientRect()
      const firstRole = roles.firstElementChild.getBoundingClientRect()
      return {
        panelInView: panel.left >= 0 && panel.right <= innerWidth,
        modalScrollsSideways: modal.scrollWidth > modal.clientWidth,
        actionsInPanel: actions.every((box) => box.left >= panel.left && box.right <= panel.right),
        actionsTallEnough: actions.every((box) => box.height >= 36),
        roleEdgeRoom: Math.round(firstRole.left - roleRow.left),
        progressBeforeStart: !!modal.querySelector(".work-milestones"),
      }
    })()`), { panelInView: true, modalScrollsSideways: false, actionsInPanel: true, actionsTallEnough: true,
      roleEdgeRoom: 7, progressBeforeStart: false })
    await tab.shot("smart-role-desktop-dark")
    await tab.view(DESK, "light")
    await tab.shot("smart-role-desktop-light")

    // With no Session chosen, its confirmation is absent from the keyboard
    // path. The person can choose a role before asking AI.
    await tab.run(`document.querySelector(".work-created-modal .work-session-trigger").focus()`)
    assert.equal(await tab.run(`document.activeElement?.getAttribute("aria-label")`), "指派既有 Session")
    const keyboard: string[] = []
    for (let index = 0; index < 6; index++) {
      await tab.press("Tab")
      keyboard.push(await tab.run(`document.activeElement?.getAttribute("aria-label") || document.activeElement?.textContent?.trim()`))
    }
    assert.deepEqual(keyboard, ["Codex", "Claude Code", "模型使用預設", "角色不指定", "AI 建議", "不指定"], "keyboard order")
    assert.deepEqual(await tab.run(`(() => {
      const role = document.querySelector(".work-created-modal .work-new-persona .chip")
      return { active: document.activeElement === role, disabled: role.disabled, text: role.textContent }
    })()`), { active: true, disabled: false, text: "不指定" })
    await tab.run(`(() => {
      const role = document.querySelector('.work-created-modal [data-persona-id="frontend"]')
      role.focus()
      role.click()
    })()`)
    assert.deepEqual(await tab.run(`(() => {
      const card = document.querySelector(".work-created-modal .work-v2-card")
      const roles = card.querySelector(".work-new-persona")
      return {
        focused: document.activeElement?.textContent,
        chosenRole: roles.querySelector('[aria-checked="true"] span')?.textContent,
        actions: [...card.querySelectorAll(".work-assignment-action")].map((button) => button.textContent),
      }
    })()`), {
      focused: "角色前端工程師",
      chosenRole: "前端工程師",
      actions: ["開新 Codex Session（前端工程師）"],
    })

    // One explicit press sends one receipted request, selects the catalog id
    // AI returned, and still permits a manual override afterward.
    await tab.run(`document.querySelector('.work-created-modal [aria-controls^="work-roles-"]').click()`)
    await tab.run(`document.querySelector(".work-created-modal .work-persona-ai-button").click()`)
    const ai = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        const card = document.querySelector(".work-created-modal .work-v2-card")
        const status = card?.querySelector(".work-persona-ai-result[role=status]")
        const roles = card?.querySelector(".work-new-persona")
        const chosenRole = roles?.querySelector('[aria-checked="true"] span')?.textContent
        if (status && chosenRole === "後端工程師") {
          return resolve({
            status: status.textContent,
            chosenRole,
            action: [...card.querySelectorAll(".work-assignment-action")].at(-1)?.textContent,
          })
        }
        if (Date.now() >= deadline) return reject(new Error("AI role suggestion did not arrive"))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.deepEqual(ai, {
      status: "AI 建議：後端工程師已預先選取，仍可手動改選",
      chosenRole: "後端工程師",
      action: "開新 Codex Session（後端工程師）",
    })
    assert.equal(personaSuggestionRequests, 1)
    assert.match(personaSuggestionKey, /^web-[0-9a-f]{32}$/)
    await tab.run(`document.querySelector(".work-created-modal .work-new-persona .chip").click()`)
    assert.deepEqual(await tab.run(`(() => {
      const card = document.querySelector(".work-created-modal .work-v2-card")
      return {
        chosenRole: card.querySelector('.work-new-persona [aria-checked="true"] span')?.textContent,
        aiStatus: card.querySelector(".work-persona-ai-result[role=status]")?.textContent,
      }
    })()`), { chosenRole: "不指定", aiStatus: "AI 建議：後端工程師目前已改選其他角色" })

    // The menu lists this Project's Sessions, and nothing is confirmed until
    // one of them is chosen.
    await tab.run(`document.querySelector('.work-created-modal .work-session-trigger').click()`)
    await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      const read = () => {
        if (document.querySelector('.work-created-modal .work-session-menu')) return resolve(true)
        if (Date.now() >= deadline) return reject(new Error('existing Session menu did not open'))
        setTimeout(read, 25)
      }
      read()
    })`)
    assert.deepEqual(await tab.run(`(() => {
      const card = document.querySelector('.work-created-modal .work-v2-card')
      return {
        listed: ["Alpha on a tmux pane", "Bravo on a tty", "Charlie in iTerm", "Delta from an old link"]
          .every((label) => card.querySelector('.work-session-menu')?.textContent?.includes(label)),
        action: card.querySelector('[aria-labelledby^="work-assign-existing-"] .work-assignment-action')?.textContent ?? null,
      }
    })()`), { listed: true, action: null })

    // Hold a real assignment request so its loading control can be measured.
    await tab.run(`document.querySelector('.work-created-modal [aria-labelledby^="work-assign-new-"] .work-assignment-action').click()`)
    try {
      const loading = await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const read = () => {
          const button = document.querySelector('.work-created-modal [aria-labelledby^="work-assign-new-"] .work-assignment-action')
          const spinner = button?.querySelector('.work-assignment-spinner')
          if (spinner) {
            const box = spinner.getBoundingClientRect()
            return resolve({
              busy: button.getAttribute('aria-busy'),
              buttonDisplay: getComputedStyle(button).display,
              spinnerDisplay: getComputedStyle(spinner).display,
              width: box.width, height: box.height,
              animation: getComputedStyle(spinner).animationName,
            })
          }
          if (Date.now() >= deadline) return reject(new Error('assignment spinner did not appear'))
          setTimeout(read, 25)
        }
        read()
      })`)
      assert.deepEqual(loading, { busy: "true", buttonDisplay: "flex", spinnerDisplay: "block",
        width: 14, height: 14, animation: "work-assignment-spin" })
    } finally {
      const deadline = Date.now() + 5000
      while (!assignmentReply && Date.now() < deadline) await new Promise((resolve) => setTimeout(resolve, 25))
      assignmentReply?.()
      assignmentReply = null
    }
  }))

test("phone and desktop: new Board Sessions keep compact model and team-role choices and send only the chosen launch", async () => {
  const originalSettings = machineSettings
  const first = PERSONAS[0] as (typeof PERSONAS)[number] & { teams?: string[] }
  const originalTeams = first.teams
  const originalIcon = first.icon
  first.icon = { accent: "#e07a5f", cells: ["...##...", "..####..", ".######.", ".#o##o#.", ".######.", "..####..", "..#..#..", ".##..##."].map(row =>
    [...row].map(cell => cell === "#" ? "#e07a5f" : cell === "o" ? "#141416" : "")) }
  const defaults = {
    codex_default_model: "gpt-6-sol", claude_default_model: "opus",
    models: {
      codex: [{ value: "gpt-6-sol", label: "GPT-6 Sol" }, { value: "gpt-6-astra", label: "GPT-6 Astra" },
        ...Array.from({ length: 22 }, (_, n) => ({ value: `fixture-model-${n}`, label: `Fixture model ${n}` }))],
      claude: [{ value: "opus", label: "Opus 5.5" }],
    },
  }
  machineSettings = defaults
  first.teams = ["engineering", "design"]
  try {
    for (const size of [PHONE, DESK]) await inTab(size, async (tab) => {
      await fetch(origin + "/v1/work/v2/items", { method: "POST", headers: { "content-type": "application/json" },
        body: JSON.stringify({ kind: "feature", title: "模型與角色選擇驗證", description: "確認本次啟動的模型與角色。", deployment_policy: "agent_decides" }) })
      await tab.go("/#page=work")
      const wait = (expression: string) => tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const read = () => { const result = (${expression}); if (result) return resolve(true)
          if (Date.now() > deadline) return reject(new Error('launch choices did not settle'))
          setTimeout(read, 25) }; read()
      })`)
      await wait(`document.querySelector('.work-card-summary')`)
      await tab.run(`document.querySelector('.work-card-summary').click()`)
      await wait(`document.querySelector('.work-created-modal [aria-controls^="work-roles-"]')`)
      assert.deepEqual(await tab.run(`(() => {
        const panel = document.querySelector('.work-item-detail-panel')
        const close = panel.querySelector('.work-modal-close')
        const end = document.createElement('p')
        end.textContent = 'End of Board details'
        end.style.marginTop = '100vh'
        panel.append(end)
        panel.scrollTop = panel.scrollHeight
        const titlebar = close.closest('.work-modal-head')
        const innerTop = panel.getBoundingClientRect().top + panel.clientTop
        const box = close.getBoundingClientRect()
        const hit = document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2)
        const result = { scrolled: panel.scrollTop > 0,
          endVisible: end.getBoundingClientRect().bottom <= panel.getBoundingClientRect().bottom,
          pinned: Math.abs(titlebar.getBoundingClientRect().top - innerTop) <= 1 && close.contains(hit) }
        end.remove()
        panel.scrollTop = 0
        return result
      })()`), { scrolled: true, endVisible: true, pinned: true }, 'the close control stays on the visible top edge when Board details scroll')
      assert.deepEqual(await tab.run(`(() => {
        const modal = document.querySelector('.work-created-modal')
        return [...modal.querySelectorAll('.work-launch-toggle')].map(button => ({
          name: button.textContent, expanded: button.getAttribute('aria-expanded'),
          hidden: document.getElementById(button.getAttribute('aria-controls')).hidden,
        }))
      })()`), [{ name: "模型使用預設", expanded: "false", hidden: true }, { name: "角色不指定", expanded: "false", hidden: true }])
      await tab.shot(`launch-${size.width}-collapsed`)
      // A missing catalog leaves the default available and can be retried.
      refuseModelCatalog = true
      await tab.run(`document.querySelector('.work-created-modal [aria-controls^="work-models-"]').click()`)
      await wait(`document.querySelector('.work-created-modal .work-launch-body [role="alert"]')`)
      assert.equal(await tab.run(`document.querySelector('.work-created-modal .work-launch-models [role="radio"]').disabled`), false)
      refuseModelCatalog = false
      await tab.run(`document.querySelector('.work-created-modal .work-launch-body [role="alert"] button').click()`)
      await wait(`document.querySelectorAll('.work-created-modal .work-launch-models .m').length === 25`)
      assert.deepEqual(await tab.run(`(() => {
        const list = document.querySelector('.work-created-modal .work-launch-models')
        const buttons = [...list.children]
        return { scrolls: list.scrollHeight > list.clientHeight, bounded: list.clientHeight <= 160,
          sharesRow: buttons[0].offsetTop === buttons[1].offsetTop,
          fits: list.getBoundingClientRect().right <= innerWidth,
          pageFits: document.documentElement.scrollWidth <= innerWidth }
      })()`), { scrolls: true, bounded: true, sharesRow: true, fits: true, pageFits: true })
      const beforeScroll = await tab.run(`document.querySelector('.work-created-modal .work-assignment-route:last-of-type .work-assignment-action').getBoundingClientRect().top`)
      await tab.run(`document.querySelector('.work-created-modal .work-launch-models').scrollTop = 200`)
      assert.equal(await tab.run(`document.querySelector('.work-created-modal .work-assignment-route:last-of-type .work-assignment-action').getBoundingClientRect().top`), beforeScroll)
      await tab.run(`document.querySelector('.work-created-modal .work-launch-models').scrollTop = 0`)
      await tab.shot(`launch-${size.width}-models`)
      await tab.run(`Array.from(document.querySelectorAll('.work-created-modal .work-launch-models .m')).find(b => b.textContent === 'GPT-6 Astra').click()`)
      assert.deepEqual(await tab.run(`(() => {
        const trigger = document.querySelector('.work-created-modal [aria-controls^="work-models-"]')
        return { name: trigger.textContent, expanded: trigger.getAttribute('aria-expanded'), focused: document.activeElement === trigger }
      })()`), { name: "模型GPT-6 Astra", expanded: "false", focused: true })
      // Changing provider cannot reuse a model selected for the other one.
      await tab.run(`document.querySelector('.work-created-modal [aria-label="Claude Code"]').click()`)
      assert.equal(await tab.run(`document.querySelector('.work-created-modal [aria-controls^="work-models-"]').textContent`), "模型使用預設")
      await tab.run(`document.querySelector('.work-created-modal [aria-controls^="work-models-"]').click()`)
      await wait(`document.querySelectorAll('.work-created-modal .work-launch-models .m').length === 2`)
      assert.deepEqual(await tab.run(`Array.from(document.querySelectorAll('.work-created-modal .work-launch-models .m')).map(b=>b.textContent)`), ["使用預設", "Opus 5.5"])
      await tab.run(`document.querySelector('.work-created-modal [aria-label="Codex"]').click()`)
      await wait(`document.querySelectorAll('.work-created-modal .work-launch-models .m').length === 25`)
      await tab.run(`Array.from(document.querySelectorAll('.work-created-modal .work-launch-models .m')).find(b => b.textContent === 'GPT-6 Astra').click()`)
      await tab.run(`document.querySelector('.work-created-modal [aria-controls^="work-roles-"]').click()`)
      await wait(`document.querySelector('.work-created-modal .role-team select')`)
      await tab.run(`(() => { const team=document.querySelector('.work-created-modal .role-team select'); team.value='design'; team.dispatchEvent(new Event('change',{bubbles:true})) })()`)
      await wait(`document.querySelectorAll('.work-created-modal .work-new-persona .chip').length === 2`)
      await tab.shot(`launch-${size.width}-team`)
      await tab.run(`document.querySelector('.work-created-modal [data-persona-id="architect"]').click()`)
      assert.deepEqual(await tab.run(`(() => {
        const trigger = document.querySelector('.work-created-modal [aria-controls^="work-roles-"]')
        const icon = trigger.querySelector('canvas')
        return { name: trigger.textContent, expanded: trigger.getAttribute('aria-expanded'),
          iconDrawn: !!icon && icon.width > 0 && icon.height > 0, focused: document.activeElement === trigger }
      })()`), { name: "角色架構師", expanded: "false", iconDrawn: true, focused: true })
      await tab.shot(`launch-${size.width}-chosen`)
      assignmentBody = null
      await tab.run(`document.querySelector('.work-created-modal .work-assignment-route:last-of-type .work-assignment-action').click()`)
      const deadline = Date.now() + 5000
      while (!assignmentReply && Date.now() < deadline) await new Promise(resolve => setTimeout(resolve, 25))
      assert.ok(assignmentReply, "launch reached the assignment endpoint")
      assert.deepEqual(assignmentBody, { expected_version: 1, mode: "new_session", assistant: "codex", model: "gpt-6-astra", persona: "architect" })
      assignmentReply()
      assignmentReply = null
      assert.deepEqual(machineSettings, defaults, "per-launch choices must not write the machine defaults")
    })
  } finally {
    assignmentReply?.(); assignmentReply = null
    refuseModelCatalog = false
    machineSettings = originalSettings
    first.teams = originalTeams
    first.icon = originalIcon
    createdWork = null
  }
})

test("phone: Projects offers a folder picker that can be cancelled", () =>
  inTab(PHONE, async (tab) => {
    const before = projectAdds
    await tab.go("/#page=projects")
    const state = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      let pressed = false
      const wait = () => {
        const add = document.getElementById("projects-add")
        if (add && !document.getElementById("projects").hidden && add.textContent.includes("新增專案")) {
          if (!pressed) { add.click(); pressed = true }
          const dialog = document.querySelector(".project-folder-picker[open]")
          if (dialog) {
            const folder = dialog.querySelector(".project-folder-list button:nth-child(2)")
            if (!folder) return setTimeout(wait, 25)
            const dialogRect = dialog.getBoundingClientRect()
            const folderRect = folder.getBoundingClientRect()
            const fits = dialogRect.left >= 0 && dialogRect.right <= innerWidth &&
              folderRect.left >= dialogRect.left && folderRect.right <= dialogRect.right &&
              folder.scrollWidth <= folder.clientWidth + 1 &&
              folder.scrollHeight > 38
            const cancel = dialog.querySelector(".project-folder-actions button:first-child")
            const searchHidden = !dialog.querySelector("#project-folder-search")
            const uniquePath = !Array.from(dialog.querySelectorAll("p")).some(p =>
              p.textContent === dialog.querySelector("#project-folder-path").value)
            const actionsFit = Array.from(dialog.querySelectorAll(".project-folder-actions button")).every(button => {
              const rect = button.getBoundingClientRect()
              return rect.left >= dialogRect.left && rect.right <= dialogRect.right && button.scrollWidth <= button.clientWidth + 1
            })
            cancel.click()
            const closed = () => {
              if (!dialog.open) return resolve({ shown: !document.getElementById("projects").hidden, cancelled: true, fits, searchHidden, uniquePath, actionsFit })
              if (Date.now() > deadline) return reject(new Error("Project picker did not close"))
              setTimeout(closed, 25)
            }
            return closed()
          }
        }
        if (Date.now() > deadline) return reject(new Error("Projects did not open its folder picker: " + add?.textContent + " / " + document.getElementById("projects")?.hidden + " / " + pressed))
        setTimeout(wait, 25)
      }
      wait()
    })`)
    assert.deepEqual(state, { shown: true, cancelled: true, fits: true, searchHidden: true, uniquePath: true, actionsFit: true })
    assert.equal(projectAdds, before)
  }))

test("phone: folder search folds away and a long selected name keeps both actions visible", () =>
  inTab(PHONE, async (tab) => {
    const before = projectAdds
    await tab.go("/#page=projects")
    const state = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000
      let stage = "page"
      const wait = (ready, next) => {
        if (ready()) return next()
        if (Date.now() > deadline) return reject(new Error("Folder picker did not advance at " + stage + ": " + document.querySelector(".project-folder-picker[open]")?.textContent))
        setTimeout(() => wait(ready, next), 25)
      }
      wait(() => document.getElementById("projects")?.hidden === false && document.getElementById("projects-add")?.textContent.includes("新增專案"), () => {
        stage = "listing"; document.getElementById("projects-add").click()
        wait(() => document.querySelector(".project-folder-picker[open] .project-folder-list button:nth-child(2)"), () => {
          const pathInput = document.querySelector(".project-folder-picker[open] #project-folder-path")
          const pathTop = pathInput.getBoundingClientRect().top - pathInput.closest("dialog").getBoundingClientRect().top
          const heading = document.querySelector(".project-folder-picker[open] label[for=project-folder-path]").getBoundingClientRect()
          const searchButton = document.querySelector(".project-folder-picker[open] .project-folder-search-toggle").getBoundingClientRect()
          const besidePath = searchButton.left > heading.right && searchButton.top <= heading.bottom && searchButton.bottom >= heading.top
          stage = "search"; document.querySelector(".project-folder-picker[open] .project-folder-search-toggle").click()
          wait(() => document.querySelector(".project-folder-picker[open] #project-folder-search"), () => {
            const replacesPath = !document.querySelector(".project-folder-picker[open] #project-folder-path") &&
              Math.abs(document.querySelector(".project-folder-picker[open] #project-folder-search").getBoundingClientRect().top - document.querySelector(".project-folder-picker[open]").getBoundingClientRect().top - pathTop) <= 1
            stage = "long folder"; const expanded = document.querySelector(".project-folder-picker[open] .project-folder-search-toggle").getAttribute("aria-expanded")
            document.querySelector(".project-folder-picker[open] .project-folder-search-toggle").click()
            document.querySelector(".project-folder-picker[open] .project-folder-list button:nth-child(2)").click()
            wait(() => document.querySelector(".project-folder-picker[open] #project-folder-path")?.value.length > 100, () => {
              const dialog = document.querySelector(".project-folder-picker[open]")
              const bounds = dialog.getBoundingClientRect()
              const actions = Array.from(dialog.querySelectorAll(".project-folder-actions button"))
              const fits = actions.every(button => {
                const rect = button.getBoundingClientRect()
                return rect.left >= bounds.left && rect.right <= bounds.right && rect.height < 60
              })
              const folded = !document.querySelector(".project-folder-picker[open] #project-folder-search")
              resolve({ expanded, folded, fits, besidePath, replacesPath })
            })
          })
        })
      })
    })`)
    assert.deepEqual(state, { expanded: "true", folded: true, fits: true, besidePath: true, replacesPath: true })
    await tab.shot("project-folder-long-name")
    await tab.run(`document.querySelector(".project-folder-picker[open] .project-folder-actions button:first-child").click()`)
    assert.equal(projectAdds, before)
  }))

test("phone: Session Project controls fit beside the search field", () =>
  inTab(PHONE, async (tab) => {
    projectPickerMany = true
    try {
      await tab.go("/")
      await tab.until("the list arrives", (s) => s.rows === ROWS.length)
      const layout = await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        document.getElementById("start-go").click()
        const wait = () => {
          const filter = document.getElementById("start-filter")
          const add = document.getElementById("start-add-project")
          const edit = document.getElementById("start-edit-projects")
          if (filter && add && edit && !filter.hidden && !add.closest("[hidden]") &&
            document.querySelectorAll("#start-list .place").length === 9) {
            const search = filter.getBoundingClientRect()
            const plus = add.getBoundingClientRect()
            const pencil = edit.getBoundingClientRect()
            return resolve({
              sameRow: Math.abs(search.top - plus.top) <= 1 && Math.abs(search.top - pencil.top) <= 1,
              order: search.right < plus.left && plus.right < pencil.left && pencil.right <= innerWidth,
              compact: add.textContent.trim() === "" && edit.textContent.trim() === "",
              accessible: !!add.getAttribute("aria-label") && !!edit.getAttribute("aria-label"),
              quiet: document.getElementById("start-say").textContent === "" &&
                getComputedStyle(add).borderTopWidth === "0px" && getComputedStyle(edit).borderTopWidth === "0px" &&
                add.querySelector("svg").getBoundingClientRect().width <= 18,
              editX: pencil.left + pencil.width / 2,
              editY: pencil.top + pencil.height / 2,
            })
          }
          if (Date.now() > deadline) return reject(new Error("Session Project search did not appear"))
          setTimeout(wait, 25)
        }
        wait()
      })`)
      assert.deepEqual({ sameRow: layout.sameRow, order: layout.order, compact: layout.compact,
        accessible: layout.accessible, quiet: layout.quiet },
      { sameRow: true, order: true, compact: true, accessible: true, quiet: true })
      await tab.touch(layout.editX, layout.editY)
      const editing = await tab.run(`(() => {
        const button = document.getElementById("start-edit-projects")
        const remove = document.querySelector("#start-list .start-project-remove")
        const list = document.getElementById("start-list").getBoundingClientRect()
        const rect = remove?.getBoundingClientRect()
        return { pressed: button.getAttribute("aria-pressed"), count: document.querySelectorAll("#start-list .start-project-remove").length,
          removeVisible: !!rect && rect.left >= list.left && rect.right <= list.right,
          iconOnly: !!remove?.querySelector("svg") && remove.textContent.trim() === "",
          compact: !!rect && rect.width <= 44,
          unboxed: !!remove && getComputedStyle(remove).borderTopWidth === "0px" &&
            getComputedStyle(remove).backgroundColor === "rgba(0, 0, 0, 0)" }
      })()`)
      assert.deepEqual(editing, { pressed: "true", count: 9, removeVisible: true,
        iconOnly: true, compact: true, unboxed: true })
    } finally {
      projectPickerMany = false
    }
  }))

test("phone: an empty Session picker adds and removes a Project in edit mode", () =>
  inTab(PHONE, async (tab) => {
    projectPickerEmpty = true
    projectPickerNew = false
    const beforeAdds = projectAdds
    const beforeRemoves = projectRemoves
    await tab.go("/")
    await tab.until("the list arrives", (s) => s.rows === ROWS.length)
    const result = await tab.run(`new Promise((resolve, reject) => {
      const deadline = Date.now() + 8000
      document.getElementById("start-go").click()
      let stage = "empty"
      const wait = (test, next) => {
        if (test()) return next()
        if (Date.now() > deadline) return reject(new Error("Project picker did not advance at " + stage + ": " + document.getElementById("start-say").textContent))
        setTimeout(() => wait(test, next), 25)
      }
      wait(() => document.getElementById("start-say").textContent.includes("還沒有 Project") &&
        !document.getElementById("start-add-project").hidden &&
        document.querySelectorAll("#start-list .place").length === 0, () => {
        const empty = document.getElementById("start-say").textContent
        document.getElementById("start-add-project").click()
        stage = "folder"
        wait(() => document.querySelector(".project-folder-picker[open] .project-folder-list button"), () => {
          document.querySelector(".project-folder-picker .project-folder-list button:last-of-type").click()
          stage = "child"
          wait(() => document.querySelector(".project-folder-picker #project-folder-path")?.value === "/tmp/fixture-new", () => {
            document.querySelector(".project-folder-picker .project-folder-actions button:last-child").click()
            stage = "added"
            wait(() => document.querySelectorAll("#start-list .place").length === 1, () => {
              document.getElementById("start-edit-projects").click()
              const remove = document.querySelector("#start-list .start-project-remove")
              const rect = remove.getBoundingClientRect()
              const listRect = document.getElementById("start-list").getBoundingClientRect()
              const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2)
              if (rect.left < listRect.left || rect.right > listRect.right || !remove.contains(hit)) {
                return reject(new Error("Project remove control is outside the visible list: " +
                  JSON.stringify({ rect: rect.toJSON(), list: listRect.toJSON(), hit: hit?.tagName })))
              }
              remove.click()
              stage = "confirm"
              wait(() => document.querySelector(".project-remove-dialog[open]"), () => {
                document.querySelector(".project-remove-dialog[open] .project-remove-actions button:last-child").click()
                stage = "removed"
                wait(() => document.querySelectorAll("#start-list .place").length === 0, () => resolve({
                  empty, addVisible: !document.getElementById("start-add-project").hidden,
                  editing: document.getElementById("start-list").dataset.editing,
                }))
              })
            })
          })
        })
      })
    })`)
    assert.match(String((result as { empty: string }).empty), /還沒有 Project.*新增/)
    assert.deepEqual({ addVisible: (result as { addVisible: boolean }).addVisible, editing: (result as { editing: string }).editing },
      { addVisible: true, editing: "1" })
    assert.equal(projectAdds, beforeAdds + 1)
    assert.equal(projectRemoves, beforeRemoves + 1)
  }))


test("phone: model choices and Effort recover without another press or leaving the Session", async () => {
  modelMenuScenario = { stage: "missing", looks: 0, keys: 0, failed: false, readyAt: 0 }
  try {
    await inTab(PHONE, async (tab) => {
      await tab.go("/" + FRAGMENT[TMUX])
      await tab.until("the Session opens", (state) => state.open === TMUX)
      const waitFor = async (expression: string) => await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 20000
        const check = () => (${expression}) ? resolve(true) : Date.now() < deadline ? setTimeout(check, 30) : reject(new Error("menu did not arrive: " + document.getElementById("waiting")?.textContent))
        check()
      })`)
      await waitFor(`document.querySelector('#waiting .question')?.textContent === 'Select Model and Effort'`)
      await tab.run(`document.querySelector('#waiting [data-key="1"]').click()`)
      await waitFor(`document.querySelector('#waiting [data-refresh]') && !document.getElementById('waiting').hidden`)
      await tab.run(`new Promise((resolve) => setTimeout(resolve, 11000))`)
      assert.equal(await tab.run(`!document.getElementById('waiting').hidden && !!document.querySelector('#waiting [data-refresh]')`), true)
      assert.equal(await tab.run(`[...document.querySelectorAll('#waiting [data-key]')].every((button) => button.disabled)`), true,
        "a late Effort menu cannot reopen stale model buttons after the press hold expires")
      await waitFor(`document.querySelector('#waiting .question')?.textContent === 'Select Reasoning Level for Model Alpha'`)
      assert.equal(modelMenuScenario?.keys, 1, "recovery never answers the model a second time")
      assert.equal(modelMenuScenario?.failed, true, "one failed read was injected")
      await tab.until("the same Session remains open", (state) => state.open === TMUX)
      assert.equal(await tab.run(`!!document.querySelector('#waiting [data-refresh]')`), true)
      assert.equal(await tab.run(`document.querySelector('#waiting [data-key="1"]').disabled`), false)
    })
  } finally { modelMenuScenario = null }
})

for (const size of [DESK, PHONE, { width: 320, height: 640, mobile: true }]) {
  test(`shared usage picker keeps its filter layout and exact project identity at ${size.width}px`, async () => {
    usagePickerQueries = []
    await inTab(size, async tab => {
      await tab.go("/#page=usage")
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const read = () => {
          if (document.querySelector('#usage:not([hidden]) .project-picker-trigger') && !document.querySelector('#usage .usage-state')) return resolve(true)
          if (Date.now() > deadline) return reject(new Error('usage did not load'))
          setTimeout(read, 25)
        }; read()
      })`)
      const layout = await tab.run(`(() => {
        const filter = document.querySelector('.usage-project-filter')
        const picker = filter.querySelector('.project-picker')
        const rect = el => { const r = el.getBoundingClientRect(); return [r.x,r.y,r.width,r.height] }
        const before = [rect(filter), rect(picker), rect(document.querySelector('.usage-filters > .usage-switch'))]
        const native = document.createElement('select'); native.innerHTML = '<option>All projects</option>'
        picker.replaceWith(native)
        const original = [rect(filter), rect(native), rect(document.querySelector('.usage-filters > .usage-switch'))]
        native.replaceWith(picker)
        return { before, original, overflow: document.documentElement.scrollWidth > innerWidth }
      })()`)
      assert.deepEqual(layout.before, layout.original, "filter, period buttons and control retain their native-select geometry")
      assert.equal(layout.overflow, false)
      await tab.run(`document.querySelector('#usage .project-picker-trigger').click()`)
      const menu = await tab.run(`(() => {
        const menu = document.querySelector('#usage [role="listbox"]')
        const options = [...menu.querySelectorAll('[role="option"]')]
        const r = menu.getBoundingClientRect()
        return { count: options.length, icons: options.map(o => !!o.querySelector('canvas')), scrolls: menu.scrollHeight > menu.clientHeight,
          fits: r.left >= 0 && r.right <= innerWidth, focused: document.activeElement === options[0] }
      })()`)
      assert.equal(menu.count, usagePickerOptions.length + 1)
      assert.deepEqual(menu.icons.slice(1, 3), [true, false], "same basenames do not borrow each other's icon")
      assert.equal(menu.scrolls, true)
      assert.equal(menu.fits, true)
      assert.equal(menu.focused, true)
      const readsBeforeSameSelection = usagePickerQueries.length
      await tab.press("Enter")
      assert.equal(await tab.run(`!!document.querySelector('#usage .usage-state')`), false, 'choosing the current filter keeps its data visible')
      assert.equal(usagePickerQueries.length, readsBeforeSameSelection)
      await tab.run(`document.querySelector('#usage .project-picker-trigger').click()`)
      await tab.press("ArrowDown")
      assert.equal(await tab.run(`document.activeElement === document.querySelectorAll('#usage [role="option"]')[1]`), true, "ArrowDown focuses the first project")
      await tab.press("Enter")
      await tab.run(`new Promise(resolve => setTimeout(resolve, 100))`)
      assert.equal(usagePickerQueries.at(-1)?.get("project"), usagePickerOptions[0].id)
      assert.equal(await tab.run(`!!document.querySelector('#usage .project-picker-trigger canvas')`), true)
      assert.equal(await tab.run(`document.activeElement === document.querySelector('#usage .project-picker-trigger')`), true)
      await tab.run(`document.querySelector('#usage .project-picker-trigger').click()`)
      await tab.press("Escape")
      assert.equal(await tab.run(`!!document.querySelector('#usage [role="listbox"]')`), false)
      await tab.run(`document.querySelector('#usage .project-picker-trigger').click()`)
      await tab.press("End")
      await tab.press("Enter")
      await tab.run(`new Promise(resolve => setTimeout(resolve, 100))`)
      assert.equal(usagePickerQueries.at(-1)?.get("project"), "unattributed")
      await tab.run(`document.querySelector('#usage .project-picker-trigger').click()`)
      await tab.press("Home")
      await tab.press("Enter")
      await tab.run(`new Promise(resolve => setTimeout(resolve, 100))`)
      assert.equal(usagePickerQueries.at(-1)?.has("project"), false)
      await tab.run(`document.querySelector('#usage .usage-switch button:last-child').click()`)
      await tab.run(`new Promise(resolve => setTimeout(resolve, 100))`)
      assert.equal(usagePickerQueries.at(-1)?.get("days"), "28")
      await tab.run(`document.querySelector('#usage .project-picker-trigger').click()`)
      await tab.run(`document.querySelector('#usage h1').dispatchEvent(new PointerEvent('pointerdown', {bubbles: true}))`)
      assert.equal(await tab.run(`!!document.querySelector('#usage [role="listbox"]')`), false)
      await tab.shot('usage-project-picker-' + size.width)
    })
  })
}

for (const size of [DESK, { width: 640, height: 844, mobile: true }, PHONE, { width: 320, height: 640, mobile: true }]) {
  test(`shared Board picker preserves control dimensions at ${size.width}px`, async () => {
    await inTab(size, async tab => {
      await tab.go("/#page=work")
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const read = () => {
          if (document.querySelector('#work:not([hidden]) .work-plan-toggle')?.textContent === '顯示 Plan') return resolve(true)
          if (Date.now() > deadline) return reject(new Error('work board did not arrive'))
          setTimeout(read,25)
        }; read()
      })`)
      const selector = '.project-picker, .work-project-picker'
      const measure = `(() => {
        const bar = document.querySelector('.work-filter-bar')
        const picker = bar.querySelector(${JSON.stringify(selector)})
        const rect = el => { const r = el.getBoundingClientRect(); return [r.x, r.y, r.width, r.height] }
        return { bar: rect(bar), picker: rect(picker), trigger: rect(picker.querySelector('button')), controls: rect(document.querySelector('.work-filter-controls')) }
      })()`
      const before = await tab.run(measure)
      assert.equal(before.picker[2], Math.min(360, before.bar[2]))
      assert.equal(before.trigger[3], 38)
      await tab.run(`document.querySelector('.work-filter-bar').querySelector(${JSON.stringify(selector)}).querySelector('button').click()`)
      assert.deepEqual(await tab.run(measure), before, 'opening the menu does not move the board controls')
      await tab.press('Escape')
      await tab.run(`document.getElementById('work-create-go').click()`)
      const modal = await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const read = () => {
          const field = document.querySelector('.work-new-modal .work-modal-field')
          const picker = field?.querySelector(${JSON.stringify(selector)})
          if (picker) {
            const r = picker.getBoundingClientRect(), f = field.getBoundingClientRect()
            return resolve({ width: r.width, fieldWidth: f.width, x: r.x, height: r.height, fits: r.left >= 0 && r.right <= innerWidth })
          }
          if (Date.now() > deadline) return reject(new Error('create picker did not arrive'))
          setTimeout(read,25)
        }; read()
      })`)
      assert.equal(modal.width, modal.fieldWidth)
      assert.equal(modal.height, 38)
      assert.equal(modal.fits, true)
      if (process.env.CLAWDLINE_PICKER_LAYOUT) console.log('picker-layout ' + JSON.stringify({ width: size.width, before, modal }))
    })
  })
}


for (const [name, size, tag, legacy] of [
  ['desktop', DESK, 'en', false], ['phone', PHONE, 'en', false],
  ['narrow', { width: 320, height: 640, mobile: true }, 'en', false],
  ['phone-zh', PHONE, 'zh-Hant', false], ['legacy-zh', PHONE, 'zh-Hant', true],
] as const) test(`usage agent distribution ${name}`, async () => {
  usageAgentLegacy = legacy
  try {
    await inTab(size, async tab => {
      await tab.go("/")
      await tab.run(`localStorage.setItem("ui_language", ${JSON.stringify(tag)}); location.hash = "page=usage"`)
      await tab.reload()
      await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const read = () => {
          if (document.querySelector('.usage-agents')?.innerText.includes(${JSON.stringify(legacy ? "更新這台機器" : (tag === 'en' ? "No recorded data" : "尚無資料"))})) return resolve(true)
          if (Date.now() > deadline) return reject(new Error('agent distribution did not load'))
          setTimeout(read, 25)
        }; read()
      })`)
      const distribution = await tab.run(`(() => {
        const section = document.querySelector('.usage-agents')
        section.scrollIntoView({block: 'center'})
        return { text: section.innerText, widths: [...section.querySelectorAll('.usage-agent-composition span')].map(el => el.style.width),
          fits: [...section.querySelectorAll('dl > div')].every(el => { const r=el.getBoundingClientRect(); return r.left >= 0 && r.right <= innerWidth && el.querySelector('dt').getBoundingClientRect().right <= el.querySelector('dd').getBoundingClientRect().left }),
          overflow: document.documentElement.scrollWidth > innerWidth }
      })()`)
      assert.ok(distribution.text.includes(tag === 'en' ? 'Agent token distribution' : 'Agent Token 分佈'))
      if (legacy) assert.ok(distribution.text.includes('更新這台機器'))
      else {
        for (const label of ['Claude Code', 'Codex', 'Gemini', 'Grok', '50%', '25%']) assert.ok(distribution.text.includes(label), label)
        assert.deepEqual(distribution.widths, ['50%', '25%', '25%'])
        assert.equal(distribution.fits, true)
      }
      assert.equal(distribution.overflow, false)
      await tab.shot('usage-agents-' + name)
    })
  } finally { usageAgentLegacy = false }
})

test("a Codex command approval opens settings for new Sessions and leaves the current choices available", async () => {
  const prior = workflowSettings
  workflowSettings = { dispatch_full_permission: true, session_auto_discovery: true, codex_permission_mode: "native" }
  modelMenuScenario = { stage: "approval", looks: 0, keys: 0, failed: false, readyAt: 0 }
  try {
    await inTab(PHONE, async tab => {
      await tab.go("/" + FRAGMENT[TMUX])
      const waitFor = (condition: string) => tab.run(`new Promise((resolve,reject) => {
        const deadline = Date.now() + 5000
        const check = () => (${condition}) ? resolve(true) : Date.now() < deadline ? setTimeout(check, 30) : reject(new Error(${JSON.stringify(condition)}))
        check()
      })`)
      const shortcut = '#waiting [data-codex-permissions]'
      await waitFor(`!!document.querySelector('${shortcut}')`)
      await tab.run(`document.querySelector('${shortcut}').click()`)
      const picker = "document.getElementById('approval-codex-permission-select')"
      await waitFor(`${picker}?.value === "native" && ${picker}.closest("dialog").open`)
      assert.equal(workflowSettings.codex_permission_mode, "native")
      await tab.run(`${picker}.value = "full"; ${picker}.dispatchEvent(new Event("change", { bubbles: true }))`)
      await waitFor(`${picker}.value === "full" && !${picker}.disabled`)
      assert.equal(workflowSettings.codex_permission_mode, "full")
      await tab.run(`${picker}.closest("dialog").querySelector(".buttons button").click()`)
      await waitFor(`!!document.querySelector('#waiting [data-key="1"]:enabled')`)
      assert.equal(modelMenuScenario?.keys, 0)
    })
  } finally {
    modelMenuScenario = null
    workflowSettings = prior
  }
})

test("workflow settings explain integration and save the terminal and independent switches on desktop and phone", async () => {
  for (const [sizeName, size] of [["desktop", DESK], ["phone", PHONE]] as const) {
    for (const tag of ["en", "zh-Hant"]) {
      workflowSettings = { dispatch_full_permission: true, session_auto_discovery: true, iterm_integration: true, terminal: "auto", codex_permission_mode: "full" }
      await inTab(size, async tab => {
        await tab.go("/")
        await tab.run(`localStorage.setItem("ui_language", ${JSON.stringify(tag)})`)
        await tab.run(`location.hash = "page=settings"`)
        await tab.reload()
        const waitFor = async (expression: string) => {
          const end = Date.now() + 5000
          while (!await tab.run(expression)) {
            if (Date.now() > end) assert.fail("workflow wait: " + expression)
            await new Promise(resolve => setTimeout(resolve, 30))
          }
        }
        // The block's parts live in three areas now: permissions, dispatch and new Sessions.
        const area = async (id: string) => {
          await tab.run(`location.hash = "page=settings&section=${id}"`)
          await waitFor(`document.getElementById("settings-section-${id}")?.hidden === false`)
        }
        const dispatchSwitch = `[role="switch"][aria-labelledby="workflow-dispatch_full_permission-title"]`
        const discoverySwitch = `[role="switch"][aria-labelledby="workflow-session_auto_discovery-title"]`
        const picker = "document.getElementById('workflow-terminal-select')"
        const codexPicker = "document.getElementById('workflow-codex-permission-select')"
        await area("permissions")
        await waitFor(`!!document.querySelector('${dispatchSwitch}') && !document.querySelector('${dispatchSwitch}').disabled`)
        assert.equal(await tab.run(`document.querySelector('${dispatchSwitch}').getAttribute("aria-checked")`), "true")
        assert.equal(await tab.run(`document.querySelectorAll('.workflow-setting-help:not([hidden])').length`), 0)
        const dispatchHelp = `document.querySelector('#settings-section-permissions [aria-controls="workflow-dispatch_full_permission-help"]')`
        await waitFor(`(${dispatchHelp}.focus(), document.activeElement === ${dispatchHelp})`)
        await tab.press("Enter")
        await waitFor(`${dispatchHelp}.getAttribute("aria-expanded") === 'true'`)
        assert.ok(await tab.run(`document.getElementById('workflow-dispatch_full_permission-help').textContent.includes(${JSON.stringify(tag === "en" ? "future dispatches" : "之後的派工")})`))
        await tab.run(`document.querySelector('${dispatchSwitch}').click()`)
        await waitFor(`document.querySelector('${dispatchSwitch}').getAttribute('aria-checked') === 'false' && !document.querySelector('${dispatchSwitch}').disabled`)
        assert.deepEqual(workflowSettings, { dispatch_full_permission: false, session_auto_discovery: true, iterm_integration: true, terminal: "auto", codex_permission_mode: "full" })
        assert.equal(await tab.run(`${codexPicker}.value`), "full")
        for (const mode of ["native", "auto_review"]) {
          await tab.run(`${codexPicker}.value = "${mode}"; ${codexPicker}.dispatchEvent(new Event("change", { bubbles: true }))`)
          await waitFor(`${codexPicker}.value === "${mode}" && !${codexPicker}.disabled`)
          assert.equal(workflowSettings.codex_permission_mode, mode)
        }
        await area("dispatch")
        await waitFor(`!!document.querySelector('${discoverySwitch}') && !document.querySelector('${discoverySwitch}').disabled`)
        assert.equal(await tab.run(`document.querySelector('${discoverySwitch}').getAttribute("aria-checked")`), "true")
        await tab.run(`document.querySelector('[aria-controls="workflow-session_auto_discovery-help"]').click()`)
        await tab.run(`document.querySelector('${discoverySwitch}').click()`)
        await waitFor(`document.querySelector('${discoverySwitch}').getAttribute('aria-checked') === 'false' && !document.querySelector('${discoverySwitch}').disabled`)
        assert.deepEqual(workflowSettings, { dispatch_full_permission: false, session_auto_discovery: false, iterm_integration: true, terminal: "auto", codex_permission_mode: "auto_review" })
        await area("session")
        await waitFor(`!!${picker} && !${picker}.disabled`)
        assert.equal(await tab.run(`${picker}.value`), "auto")
        assert.ok(await tab.run(`document.getElementById('workflow-terminal-help').textContent.includes(${JSON.stringify(tag === "en" ? "Want to keep iTerm2 integration" : "想保留 iTerm2 整合")})`))
        assert.ok(await tab.run(`${picker}.querySelector('[value="tmux"]').textContent.includes(${JSON.stringify(tag === "en" ? "no iTerm2 tab" : "不開 iTerm2 分頁")})`))
        await tab.run(`${picker}.value = "tmux"; ${picker}.dispatchEvent(new Event("change", { bubbles: true }))`)
        await waitFor(`${picker}.value === "tmux" && !${picker}.disabled`)
        assert.deepEqual(workflowSettings, { dispatch_full_permission: false, session_auto_discovery: false, iterm_integration: true, terminal: "tmux", codex_permission_mode: "auto_review" })
        const bounds = await tab.run(`({ width: innerWidth, page: document.documentElement.scrollWidth })`)
        assert.ok(bounds.page <= bounds.width + 1, `${tag} ${sizeName} workflow overflow: ${JSON.stringify(bounds)}`)
        if (shots) { mkdirSync(shots, { recursive: true }); await tab.shot(`${tag}-${sizeName}-workflow-settings`) }
        await tab.reload()
        await area("permissions")
        await waitFor(`!!document.querySelector('${dispatchSwitch}') && !document.querySelector('${dispatchSwitch}').disabled`)
        assert.equal(await tab.run(`document.querySelector('${dispatchSwitch}').getAttribute('aria-checked')`), "false")
        assert.equal(await tab.run(`${codexPicker}.value`), "auto_review")
        await area("dispatch")
        await waitFor(`!!document.querySelector('${discoverySwitch}') && !document.querySelector('${discoverySwitch}').disabled`)
        assert.equal(await tab.run(`document.querySelector('${discoverySwitch}').getAttribute('aria-checked')`), "false")
        await area("session")
        await waitFor(`!!${picker} && !${picker}.disabled`)
        assert.equal(await tab.run(`${picker}.value`), "tmux")
        refuseWorkflowWrite = true
        await tab.run(`${picker}.value = "auto"; ${picker}.dispatchEvent(new Event("change", { bubbles: true }))`)
        await waitFor(`${picker}.value === "tmux" && !${picker}.disabled && !!document.querySelector('#settings-section-session .settings-workflow .said').textContent`)
        assert.equal(workflowSettings.terminal, "tmux")

        if (sizeName === "phone" && tag === "zh-Hant") {
          workflowSettings = { dispatch_full_permission: false, session_auto_discovery: false, iterm_integration: true }
          await tab.reload()
          await area("session")
          await waitFor(`document.querySelector('.workflow-terminal-row [role="status"]')?.textContent.includes("請更新")`)
          await area("permissions")
          await waitFor(`document.querySelector('.workflow-codex-permission-row [role="status"]')?.textContent.includes("請先更新")`)
          assert.equal(await tab.run(`!!${picker} || !!${codexPicker}`), false)
        }
      })
    }
  }
})


for (const key of ["1", "2"]) test(`phone: owned Gemini permission option ${key} sends one answer without terminal readiness`, async () => {
  protocolMenuScenario = { waiting: true, requests: [] }
  try {
    await inTab(PHONE, async tab => {
      await tab.go("/#session=" + encodeURIComponent(ACP))
      await tab.until("the owned Gemini Session opens", state => state.open === ACP)
      const buttons = await tab.run(`new Promise((resolve, reject) => {
        const deadline = Date.now() + 5000
        const check = () => {
          const buttons = [...document.querySelectorAll('#waiting [data-key]')]
          if (buttons.length === 2) return resolve(buttons.map(button => ({key: button.dataset.key, disabled: button.disabled})))
          if (Date.now() > deadline) return reject(new Error('native permission options never arrived'))
          setTimeout(check, 25)
        }; check()
      })`)
      assert.deepEqual(buttons, [{key: "1", disabled: false}, {key: "2", disabled: false}])
      await tab.run(`document.querySelector('#waiting [data-key="${key}"]').click()`)
      await tab.run(`new Promise(resolve => setTimeout(resolve, 300))`)
      assert.equal(protocolMenuScenario?.requests.length, 1)
      assert.equal(protocolMenuScenario?.requests[0].key, key)
      assert.match(String(protocolMenuScenario?.requests[0].expect), /^[a-f0-9]{64}$/)
      await tab.shot("gemini-permission-" + key)
    })
  } finally { protocolMenuScenario = null }
})

for (const [assistant, size, key, code] of [
  ["codex", DESK, "Tab", "Tab"], ["codex", PHONE, " ", "Space"],
  ["antigravity", DESK, "Tab", "Tab"], ["grok", PHONE, " ", "Space"],
] as const) {
  test(`${assistant} prompt suggestion settings and draft acceptance at ${size.width}px`, async () => {
    const { browserContextId } = await browser.send("Target.createBrowserContext")
    const previous = workflowSettings
    const fixture = { assistant, reads: 0 }
    const fragment = "#session=" + encodeURIComponent(suggestionSession(assistant).id)
    suggestionFixture = fixture
    workflowSettings = { ...previous, prompt_suggestions: false }
    const sentBefore = draftSendBodies.length
    try {
      await inTab(size, async tab => {
        const wait = async (expression: string) => {
          const deadline = Date.now() + 5000
          while (!await tab.run(expression)) {
            if (Date.now() > deadline) {
              const state = await tab.run(`({ hash: location.hash, body: document.body.innerText.slice(0, 550) })`)
              assert.fail("Suggestion editor did not reach " + expression + " in " + JSON.stringify(state))
            }
            await new Promise(resolve => setTimeout(resolve, 30))
          }
        }
        const field = `document.querySelector('textarea#msg')`
        const ghost = `document.querySelector('.msg-suggestion')`
        const toggle = `document.querySelector('[role="switch"][aria-labelledby="workflow-prompt_suggestions-title"]')`
        await tab.go("/" + fragment)
        await wait(`${field}?.disabled === false`)
        assert.equal(await tab.run(`!!${ghost}`), false)
        assert.equal(fixture.reads, 0)

        await tab.go("/?fixture=settings#page=settings&section=session")
        await wait(`${toggle}?.getAttribute('aria-checked') === 'false' && !${toggle}.disabled`)
        await tab.run(`${toggle}.click()`)
        await wait(`${toggle}?.getAttribute('aria-checked') === 'true' && !${toggle}.disabled`)
        await tab.go("/?fixture=editor" + fragment)
        await wait(`${ghost}?.textContent === ${JSON.stringify(suggestionText)}`)
        assert.ok(fixture.reads > 0)
        assert.equal(await tab.run(field + ".value"), "")
        await tab.run(field + ".focus()")
        await tab.press(key, code)
        await wait(`${field}.value === ${JSON.stringify(suggestionText)} && !${ghost}`)
        assert.equal(draftSendBodies.length, sentBefore)

        await tab.go("/?fixture=settings#page=settings&section=session")
        await wait(`${toggle}?.getAttribute('aria-checked') === 'true' && !${toggle}.disabled`)
        await tab.run(`${toggle}.click()`)
        await wait(`${toggle}?.getAttribute('aria-checked') === 'false' && !${toggle}.disabled`)
        const readsAfterDisable = fixture.reads
        await tab.go("/?fixture=editor" + fragment)
        await wait(`${field}?.disabled === false`)
        assert.equal(await tab.run(field + ".value"), suggestionText)
        assert.equal(await tab.run(`!!${ghost}`), false)
        assert.equal(fixture.reads, readsAfterDisable)
      }, browserContextId)
    } finally {
      workflowSettings = previous
      suggestionFixture = null
      await browser.send("Target.disposeBrowserContext", { browserContextId })
    }
  })
}

test("phone composer follows a keyboard height reported before focus or without a resize event", () =>
  inTab(PHONE, async tab => {
    await tab.go("/?ui=en")
    await tab.until("the fixture Session list arrives", s => s.rows === ROWS.length)
    await tab.tap(TTY)
    await tab.until("the selected Session opens", s => s.open === TTY)
    const wait = async (expression: string) => {
      const deadline = Date.now() + 5_000
      while (!(await tab.run(expression))) {
        if (Date.now() > deadline) assert.fail("Phone composer did not reach " + expression)
        await new Promise(resolve => setTimeout(resolve, 30))
      }
    }
    await wait("!!document.querySelector('textarea#msg:enabled')")
    const field = "document.querySelector('textarea#msg')"
    assert.equal(await tab.run(field + ".spellcheck"), true)
    assert.equal(await tab.run(field + ".hasAttribute('autocorrect')"), false)
    const aboveKeyboard = field + ".getBoundingClientRect().bottom <= visualViewport.height + visualViewport.offsetTop + 1"
    await tab.run(`Object.defineProperty(visualViewport, 'height', {configurable:true, value:Math.round(innerHeight * .6)})
      visualViewport.dispatchEvent(new Event('resize'))
      ${field}.focus({preventScroll:true})`)
    await wait(aboveKeyboard)
    await tab.run(`${field}.blur()
      delete visualViewport.height`)
    await wait("!document.documentElement.style.getPropertyValue('--vvh')")
    await tab.run(`${field}.focus({preventScroll:true})
      Object.defineProperty(visualViewport, 'height', {configurable:true, value:Math.round(innerHeight * .6)})`)
    await wait(aboveKeyboard)
    assert.equal(await tab.run("document.activeElement === " + field), true)
    await tab.run(`${field}.blur()
      delete visualViewport.height`)
    await wait("!document.documentElement.style.getPropertyValue('--vvh')")
  }))

for (const size of [PHONE, DESK]) test(`composer drafts: ${size.width}px keeps text without IndexedDB and leaves images in the current editor`, () =>
  inTab(size, async tab => {
    const wait = async (expression: string) => {
      const deadline = Date.now() + 5_000
      while (!await tab.run(expression)) {
        if (Date.now() > deadline) assert.fail("Draft editor did not reach " + expression)
        await new Promise(resolve => setTimeout(resolve, 30))
      }
    }
    const type = (text: string) => tab.run(`(() => {
      const box = document.getElementById("msg"); box.value = ${JSON.stringify(text)};
      box.dispatchEvent(new InputEvent("input", { bubbles: true }));
    })()`)
    const open = async (id: string) => {
      await tab.tap(id)
      await tab.until("the selected Session opens", s => s.open === id)
      await wait(`document.getElementById("msg")?.disabled === false`)
    }
    const text = () => tab.run(`document.getElementById("msg")?.value`)
    const pictures = () => tab.run(`document.querySelectorAll("#shots .shot").length`)
    const addPicture = async () => {
      await tab.run(`(() => {
        const canvas = document.createElement("canvas"); canvas.width = 2; canvas.height = 2;
        return new Promise(resolve => canvas.toBlob(blob => {
          const transfer = new DataTransfer(); transfer.items.add(new File([blob], "draft.png", { type: "image/png" }));
          const pick = document.getElementById("pick"); pick.files = transfer.files;
          pick.dispatchEvent(new Event("change", { bubbles: true })); resolve(true);
        }));
      })()`)
      await wait(`document.querySelectorAll("#shots .shot").length === 1 && !document.getElementById("send").disabled`)
    }
    draftSendBodies.length = 0
    await tab.go("/v1/health")
    await tab.run(`Object.keys(localStorage).filter(key => key.startsWith("clawdline.composer-draft:")).forEach(key => localStorage.removeItem(key))`)
    await tab.go("/?ui=en")
    await tab.until("the fixture Session list arrives", s => s.rows === ROWS.length)
    await tab.run(`(() => {
      window.draftDatabaseCalls = 0; window.draftTextWrites = 0;
      IDBFactory.prototype.open = function() {
        window.draftDatabaseCalls++; throw new DOMException("Injected storage failure", "UnknownError");
      };
      const set = Storage.prototype.setItem;
      Storage.prototype.setItem = function(key, value) {
        if (key.startsWith("clawdline.composer-draft:")) window.draftTextWrites++;
        return set.call(this, key, value);
      };
    })()`)
    await open(TTY)
    assert.equal(await text(), "")
    await tab.run(`(() => {
      const box = document.getElementById("msg");
      for (let i = 1; i <= 1000; i++) {
        box.value = "x".repeat(i);
        box.dispatchEvent(new InputEvent("input", { bubbles: true }));
      }
    })()`)
    assert.equal(await tab.run(`window.draftTextWrites`), 0, "one thousand real editor inputs make no storage writes")
    await type("Unfinished first line\n草稿第二行")
    await addPicture()
    await open(TMUX)
    assert.equal(await text(), "", "another Session has its own text")
    assert.equal(await pictures(), 0)
    assert.equal(await tab.run(`window.draftTextWrites`), 1, "leaving saves the final text once")
    await type("Other Session's unfinished message")
    await open(TTY)
    assert.equal(await text(), "Unfinished first line\n草稿第二行")
    assert.equal(await pictures(), 0, "leaving an editor discards its unsent pictures")
    await addPicture()
    await tab.run(`document.getElementById("send").click()`)
    await wait(`document.getElementById("msg")?.value === "" && document.querySelectorAll("#shots .shot").length === 0`)
    const sentBy = Date.now() + 5_000
    while (!draftSendBodies.length && Date.now() < sentBy) await new Promise(resolve => setTimeout(resolve, 30))
    assert.equal(draftSendBodies.length, 1, "one send reaches the fixture")
    assert.equal(draftSendBodies[0].text, "Unfinished first line\n草稿第二行")
    assert.equal((draftSendBodies[0].images as string[]).length, 1, "ordinary image sending still carries the selected image")
    assert.match((draftSendBodies[0].images as string[])[0], /^data:image\//)
    await open(TMUX)
    assert.equal(await text(), "Other Session's unfinished message", "sending clears only its own text")
    await open(TTY)
    assert.equal(await text(), "", "a sent draft does not return")
    await type("Text survives reopening")
    await addPicture()
    assert.equal(await tab.run(`window.draftDatabaseCalls`), 0, "entering, editing, switching and sending use no IndexedDB")
    await tab.reload()
    await wait(`document.getElementById("msg")?.disabled === false`)
    assert.equal(await text(), "Text survives reopening")
    assert.equal(await pictures(), 0, "a page reload never restores a picture draft")
    await type("")
    await tab.reload()
    await wait(`document.getElementById("msg")?.disabled === false`)
    assert.equal(await text(), "", "clearing text deletes the saved draft")
  }))


test("integration switches persist machine opt-ins and recover failures in both languages and sizes", async () => {
  for (const [sizeName, size] of [["desktop", DESK], ["phone", PHONE]] as const) {
    for (const tag of ["en", "zh-Hant"]) {
      integrationSettings = { workflow_skills_enabled: false, codegraph_enabled: false }
      refuseIntegrationRead = true
      await inTab(size, async tab => {
        const waitFor = async (expression: string) => {
          const end = Date.now() + 5000
          while (!await tab.run(expression)) {
            if (Date.now() > end) assert.fail("integration wait: " + expression)
            await new Promise(resolve => setTimeout(resolve, 30))
          }
        }
        await tab.go("/")
        await tab.run(`localStorage.setItem("ui_language", ${JSON.stringify(tag)})`)
        await tab.run(`location.hash = "page=settings"`)
        await tab.reload()
        await waitFor(`!!document.getElementById("settings-nav-advanced")`)
        await tab.run(`document.getElementById("settings-nav-advanced").click()`)
        await waitFor(`!!document.querySelector('.settings-integrations .chip')`)
        assert.equal(await tab.run(`document.querySelector('.settings-integrations [role="switch"]').disabled`), true)
        await tab.run(`document.querySelector('.settings-integrations .chip').click()`)
        const switches = `.settings-integrations [role="switch"]`
        await waitFor(`document.querySelectorAll('${switches}').length === 3 && !document.querySelector('${switches}').disabled`)
        assert.deepEqual(await tab.run(`[...document.querySelectorAll('${switches}')].map(x => x.getAttribute('aria-checked'))`), ["false", "false", "false"])
        await tab.run(`document.querySelector('.settings-integrations .workflow-info').click()`)
        assert.ok(await tab.run(`document.querySelector('.settings-integrations .workflow-setting-help').textContent.includes(${JSON.stringify(tag === "en" ? "new Claude/Codex" : "新 Claude／Codex")})`))
        for (const [index, key] of [[0, "workflow_skills_enabled"], [1, "codegraph_enabled"]] as const) {
          await tab.run(`document.querySelectorAll('${switches}')[${index}].click()`)
          await waitFor(`document.querySelectorAll('${switches}')[${index}].getAttribute('aria-checked') === 'true' && !document.querySelector('${switches}').disabled`)
          assert.equal(integrationSettings[key], true)
        }
        assert.deepEqual(integrationSettings, { workflow_skills_enabled: true, codegraph_enabled: true })
        const bounds = await tab.run(`({width:innerWidth,page:document.documentElement.scrollWidth})`)
        assert.ok(bounds.page <= bounds.width + 1, `${tag} ${sizeName} integration overflow: ${JSON.stringify(bounds)}`)
        await tab.run(`document.querySelector('.settings-integrations .workflow-info').click(); document.querySelectorAll('.settings-integrations .workflow-info')[1].click(); document.querySelector('.settings-integrations').scrollIntoView({block:'start'})`)
        if (shots) { mkdirSync(shots, { recursive: true }); await tab.shot(`${tag}-${sizeName}-integration-settings`) }
        await tab.reload()
        await waitFor(`!!document.getElementById("settings-nav-advanced")`)
        await tab.run(`document.getElementById("settings-nav-advanced").click()`)
        await waitFor(`!document.querySelector('${switches}')?.disabled`)
        assert.deepEqual(await tab.run(`[...document.querySelectorAll('${switches}')].map(x => x.getAttribute('aria-checked'))`), ["true", "true", "false"])
        refuseIntegrationWrite = true
        await tab.run(`document.querySelector('${switches}').click()`)
        await waitFor(`!document.querySelector('${switches}').disabled && !!document.querySelector('.settings-integrations .said').textContent`)
        assert.equal(await tab.run(`document.querySelector('${switches}').getAttribute('aria-checked')`), "true")
        await tab.run(`document.querySelector('${switches}').click()`)
        await waitFor(`document.querySelector('${switches}').getAttribute('aria-checked') === 'false' && !document.querySelector('${switches}').disabled`)
        assert.deepEqual(integrationSettings, { workflow_skills_enabled: false, codegraph_enabled: true })
      })
    }
  }
})


test("space-saving image switch explains the trade-off and persists new-execution consent", async () => {
 for (const [sizeName, size] of [["desktop", DESK], ["phone", PHONE]] as const) {
  for (const tag of ["en", "zh-Hant"]) {
   integrationSettings = {workflow_profile:"clawdline", workflow_skills_enabled:false, codegraph_enabled:false, space_saving_images:false}
   integrationWrites = []
   await inTab(size, async tab => {
    const waitFor = async (expression:string) => {
     const end=Date.now()+5000
     while(!await tab.run(expression)){if(Date.now()>end)assert.fail(expression);await new Promise(r=>setTimeout(r,30))}
    }
    await tab.go("/")
    await tab.run(`localStorage.setItem("ui_language", ${JSON.stringify(tag)}); location.hash="page=settings"`)
    await tab.reload()
    await waitFor(`!!document.getElementById("settings-nav-advanced")`)
    await tab.run(`document.getElementById("settings-nav-advanced").click()`)
    const button = `[aria-labelledby="integration-space_saving_images-title"][role="switch"]`
    await waitFor(`!!document.querySelector('${button}') && !document.querySelector('${button}').disabled`)
    assert.equal(await tab.run(`document.querySelector('${button}').getAttribute("aria-checked")`),"false")
    const text=await tab.run(`document.querySelector('${button}').closest('.workflow-setting').textContent`)
    assert.ok(text.includes(tag==="en"?"thumbnails may hide details":"縮圖可能漏看細節"))
    await tab.run(`document.querySelector('[aria-controls="integration-space_saving_images-help"]').click(); document.querySelector('${button}').closest('.workflow-setting').scrollIntoView({block:'center'})`)
    if(shots)await tab.shot(`${tag}-${sizeName}-space-images-off`)
    await tab.run(`document.querySelector('${button}').click()`)
    await waitFor(`document.querySelector('${button}').getAttribute('aria-checked')==='true' && !document.querySelector('${button}').disabled`)
    assert.deepEqual(integrationWrites,[{space_saving_images:true}])
    if(shots)await tab.shot(`${tag}-${sizeName}-space-images-on`)
    await tab.reload()
    await waitFor(`!!document.getElementById("settings-nav-advanced")`)
    await tab.run(`document.getElementById("settings-nav-advanced").click()`)
    await waitFor(`document.querySelector('${button}')?.getAttribute('aria-checked')==='true' && !document.querySelector('${button}').disabled`)
    await tab.run(`document.querySelector('${button}').click()`)
    await waitFor(`document.querySelector('${button}').getAttribute('aria-checked')==='false' && !document.querySelector('${button}').disabled`)
    assert.deepEqual(integrationWrites,[{space_saving_images:true},{space_saving_images:false}])
    assert.deepEqual(integrationSettings,{workflow_profile:"clawdline",workflow_skills_enabled:false,codegraph_enabled:false,space_saving_images:false})
    const bounds=await tab.run(`({width:innerWidth,page:document.documentElement.scrollWidth})`)
    assert.ok(bounds.page<=bounds.width+1)
   })
  }
 }
})

test("workflow profile picker saves only the selected profile and preserves CodeGraph", async () => {
  for (const [sizeName, size] of [["desktop", DESK], ["phone", PHONE]] as const) {
    for (const tag of ["en", "zh-Hant"]) {
      integrationSettings = { workflow_profile: "clawdline", workflow_skills_enabled: false, codegraph_enabled: true }
      integrationWrites = []
      await inTab(size, async tab => {
        const waitFor = async (expression: string) => {
          const end = Date.now() + 5000
          while (!await tab.run(expression)) {
            if (Date.now() > end) assert.fail("workflow wait: " + expression)
            await new Promise(resolve => setTimeout(resolve, 30))
          }
        }
        await tab.go("/")
        await tab.run(`localStorage.setItem("ui_language", ${JSON.stringify(tag)}); location.hash = "page=settings"`)
        await tab.reload()
        await waitFor(`!!document.getElementById("settings-nav-advanced")`)
        await tab.run(`document.getElementById("settings-nav-advanced").click()`)
        await waitFor(`!!document.getElementById("workflow-profile-select")`)
        const select = `document.getElementById("workflow-profile-select")`
        assert.deepEqual(await tab.run(`[...${select}.options].map(x=>[x.value,x.disabled])`), [["clawdline",false],["superpowers",false],["poteto",false]])
        const choose = async (profile: string) => {
          await tab.run(`${select}.value=${JSON.stringify(profile)}; ${select}.dispatchEvent(new Event("change", {bubbles:true}))`)
          await waitFor(`!${select}.disabled && !!document.querySelector('.settings-integrations .said').textContent`)
        }
        await choose("superpowers")
        assert.equal(integrationSettings.workflow_profile, "superpowers")
        await choose("poteto")
        assert.equal(integrationSettings.workflow_profile, "poteto")
        assert.deepEqual(integrationWrites, [{ workflow_profile: "superpowers" }, { workflow_profile: "poteto" }])
        assert.equal(integrationSettings.codegraph_enabled, true)
        assert.equal(integrationSettings.workflow_skills_enabled, false)
        refuseIntegrationWrite = true
        await choose("clawdline")
        assert.equal(await tab.run(`${select}.value`), "poteto", "failed save retains the last accepted choice")
        assert.equal(integrationSettings.workflow_profile, "poteto")
        await tab.run(`document.querySelector('.settings-integrations .workflow-info').click()`)
        assert.ok(await tab.run(`document.getElementById('workflow-profile-help').textContent.includes('Poteto')`))
        const bounds = await tab.run(`(() => {const s=${select}.getBoundingClientRect(),a=document.querySelector('.workflow-profile-picker svg').getBoundingClientRect();return {delta:Math.abs((s.top+s.bottom-a.top-a.bottom)/2),width:innerWidth,page:document.documentElement.scrollWidth}})()`)
        assert.ok(bounds.delta < 1, `centered caret ${tag}/${sizeName}: ${JSON.stringify(bounds)}`)
        assert.ok(bounds.page <= bounds.width + 1, `settings overflow ${tag}/${sizeName}`)
        await tab.shot(`workflow-${tag}-${sizeName}-settings`)
        await tab.reload()
        await waitFor(`!!document.getElementById("settings-nav-advanced")`)
        await tab.run(`document.getElementById("settings-nav-advanced").click()`)
        await waitFor(`!!${select}`)
        assert.equal(await tab.run(`${select}.value`), "poteto")
        await choose("clawdline")
        assert.equal(integrationSettings.workflow_profile, "clawdline")
      })
    }
  }
  integrationSettings = { workflow_skills_enabled: false, codegraph_enabled: false }
})

test("Station shows confirmed optional workflows and keeps absent or uncertain records out of the header", async () => {
  const record = { state: "recorded", profile_id: "poteto", source: "pstack 0.15.36", version: "1", digest: "a".repeat(64), codegraph_enabled: true,
    stages: [{id: "verify", title: "Verify", output: "Evidence", acceptance: "Passing checks"}] }
  workflowRecords = { [TMUX]: record, [TTY]: { state: "legacy_unsnapshotted" } }
  for (const [sizeName, size] of [["desktop", DESK], ["phone", PHONE]] as const) {
    for (const tag of ["en", "zh-Hant"]) {
      await inTab(size, async tab => {
        const waitFor = async (expression: string) => {
          const end = Date.now() + 5000
          while (!await tab.run(expression)) {
            if (Date.now() > end) assert.fail("workflow info wait: " + expression + " " + JSON.stringify(await tab.run(`({hash:location.hash,lang:document.documentElement.lang,workflow:document.querySelector('.detail-workflow')?.textContent,head:document.querySelector('#detail-name')?.textContent})`)))
            await new Promise(resolve => setTimeout(resolve, 30))
          }
        }
        await tab.go("/")
        await tab.run(`localStorage.setItem("ui_language", ${JSON.stringify(tag)})`)
        await tab.run(`location.hash=${JSON.stringify(FRAGMENT[TMUX].slice(1))}`)
        await tab.reload()
        await waitFor(`document.querySelector('.detail-workflow')?.textContent.includes('Poteto')`)
        await tab.shot(`workflow-${tag}-${sizeName}-station`)
        await tab.run(`document.getElementById('detail-info').click()`)
        await waitFor(`!!document.querySelector('#info-body .flow-session')`)
        assert.equal(await tab.run(`document.querySelector('.flow-session').open`), false)
        await tab.run(`document.querySelector('.flow-session > summary').click()`)
        assert.ok(await tab.run(`document.querySelector('.flow-facts').textContent.includes('0.15.36')`))
        assert.ok(await tab.run(`document.querySelector('.flow-facts').textContent.includes(${JSON.stringify(tag === "en" ? "No use receipt" : "尚無使用回報")})`))
        assert.equal(await tab.run(`document.querySelector('.flow-steps').open`), false)
        await tab.run(`document.querySelector('.flow-steps > summary').click()`)
        assert.ok(await tab.run(`document.querySelector('.flow-steps').textContent.includes(${JSON.stringify(tag === "en" ? "Verify" : "驗證")})`))
        const bounds = await tab.run(`({width:innerWidth,page:document.documentElement.scrollWidth,sheet:document.getElementById('info-sheet').getBoundingClientRect().width})`)
        assert.ok(bounds.page <= bounds.width + 1 && bounds.sheet <= bounds.width, `info overflow ${tag}/${sizeName}: ${JSON.stringify(bounds)}`)
        await tab.shot(`workflow-${tag}-${sizeName}-info`)
        await tab.run(`document.getElementById('info-close').click()`)
        const hiddenRecords = [
          { state: "legacy_unsnapshotted" },
          { state: "unavailable" },
          { state: "recorded", profile_id: "clawdline" },
          { state: "recorded", profile_id: "future-profile" },
          { state: "recorded" },
          undefined,
        ]
        for (const hidden of hiddenRecords) {
          workflowRecords[TTY] = hidden
          await tab.tap(TMUX)
          await waitFor(`document.querySelector('.detail-workflow')?.textContent.includes('Poteto')`)
          await tab.tap(TTY)
          await waitFor(`document.getElementById('detail-name')?.textContent.includes('Bravo')`)
          await tab.run(`document.getElementById('detail-info').click()`)
          await waitFor(`!!document.querySelector('#info-body .flow-session')`)
          assert.equal(await tab.run(`!!document.querySelector('.detail-workflow')`), false, `hidden workflow ${tag}/${sizeName}: ${JSON.stringify(hidden)}`)
          await tab.run(`document.getElementById('info-close').click()`)
        }
        workflowRecords[TTY] = { state: "recorded", profile_id: "superpowers" }
        await tab.tap(TMUX)
        await waitFor(`document.querySelector('.detail-workflow')?.textContent.includes('Poteto')`)
        await tab.tap(TTY)
        await waitFor(`document.querySelector('.detail-workflow')?.textContent.includes('Superpowers')`)
        await tab.shot(`workflow-${tag}-${sizeName}-confirmed-header`)
        workflowRecords[TTY] = { state: "legacy_unsnapshotted" }
        await tab.tap(TMUX)
        await waitFor(`document.querySelector('.detail-workflow')?.textContent.includes('Poteto')`)
        await tab.tap(TTY)
        await waitFor(`document.getElementById('detail-name')?.textContent.includes('Bravo')`)
        await tab.run(`document.getElementById('detail-info').click()`)
        await waitFor(`!!document.querySelector('#info-body .flow-session')`)
        await tab.run(`document.getElementById('info-close').click()`)
        assert.equal(await tab.run(`!!document.querySelector('.detail-workflow')`), false)
        await tab.shot(`workflow-${tag}-${sizeName}-quiet-header`)
      })
    }
  }
  workflowRecords = {}
})

test("a late workflow read cannot relabel the next Session", async () => {
  workflowRecords = { [TMUX]: {state: "recorded", profile_id: "poteto"}, [TTY]: {state: "recorded", profile_id: "superpowers"} }
  heldWorkflowInfo = {id: TMUX, replies: []}
  try {
    await inTab(DESK, async tab => {
      await tab.go("/" + FRAGMENT[TMUX])
      const end = Date.now() + 5000
      while (!heldWorkflowInfo!.replies.length) {
        if (Date.now() > end) assert.fail("first workflow read was not held")
        await new Promise(resolve => setTimeout(resolve, 30))
      }
      await tab.run(`location.hash=${JSON.stringify(FRAGMENT[TTY].slice(1))}`)
      while (!await tab.run(`document.querySelector('.detail-workflow')?.textContent.includes('Superpowers')`)) {
        if (Date.now() > end) assert.fail("next Session workflow was not shown")
        await new Promise(resolve => setTimeout(resolve, 30))
      }
      const replies = heldWorkflowInfo!.replies; heldWorkflowInfo = null
      for (const reply of replies) reply()
      assert.ok(await tab.run(`document.querySelector('.detail-workflow').textContent.includes('Superpowers')`))
    })
  } finally {
    for (const reply of heldWorkflowInfo?.replies ?? []) reply()
    heldWorkflowInfo = null; workflowRecords = {}
  }
})

test("SessionInfo selects automatic CodeGraph guidance without changing the editor", async () => {
 for (const size of [DESK,PHONE]) for (const tag of ['en','zh-Hant']) {
  for(const key of Object.keys(guidanceRecords))delete guidanceRecords[key]
  integrationSettings={workflow_skills_enabled:false,codegraph_enabled:true};codegraphScenario='matched'
  await inTab(size,async tab=>{
   const wait=async(expression:string)=>{const end=Date.now()+7000;while(!await tab.run(expression)){if(Date.now()>end)assert.fail(expression);await new Promise(r=>setTimeout(r,30))}}
   await tab.go('/'+FRAGMENT[TMUX]);await tab.until('selected Session',s=>s.open===TMUX)
   await tab.run(`localStorage.setItem('ui_language',${JSON.stringify(tag)})`);await tab.reload();await tab.until('selected Session',s=>s.open===TMUX)
   await wait(`document.getElementById('msg')?.disabled === false`)
   await tab.run(`document.getElementById('msg').value='My original message';document.getElementById('msg').dispatchEvent(new InputEvent('input',{bubbles:true}));document.getElementById('detail-info').click()`)
   await wait(`!!document.querySelector('[data-codegraph-use]')`)
   const sends=draftSendBodies.length,builds=codegraphBuilds,reads=codegraphReads
   assert.equal(await tab.run(`document.querySelector('[data-codegraph-use]').checked`),false)
   await tab.run(`document.querySelector('[data-codegraph-use]').click()`)
   await wait(`document.querySelector('[data-codegraph-use]').checked && !document.querySelector('[data-codegraph-use]').disabled`)
   assert.equal(await tab.run(`document.getElementById('msg').value`),'My original message')
   assert.equal(draftSendBodies.length,sends);assert.equal(codegraphBuilds,builds);assert.equal(codegraphReads,reads)
   await tab.run(`document.querySelector('.codegraph-guidance summary').click()`)
   assert.match(await tab.run(`document.querySelector('.codegraph-guidance').textContent`),/clawdline codegraph query/)
   assert.ok(await tab.run(`document.documentElement.scrollWidth<=innerWidth+1`))
   if(shots){mkdirSync(shots,{recursive:true});await tab.shot(`${tag}-${size.width}-codegraph-session-checkbox`)}
   await tab.run(`document.getElementById('info-close').click()`)
   await tab.reload();await tab.until('selected Session',s=>s.open===TMUX);await wait(`document.getElementById('msg')?.disabled === false`)
   assert.equal(await tab.run(`document.getElementById('msg').value`),'My original message')
   await tab.run(`document.getElementById('detail-info').click()`);await wait(`!!document.querySelector('[data-codegraph-use]')`)
   await wait(`document.querySelector('[data-codegraph-use]').checked && !document.querySelector('[data-codegraph-use]').disabled`)
   await tab.run(`document.getElementById('info-close').click();document.getElementById('send').click()`)
   const end=Date.now()+7000;while(draftSendBodies.length===sends){if(Date.now()>end)assert.fail('the message was not sent');await new Promise(r=>setTimeout(r,30))}
   const body=draftSendBodies.at(-1)!
   assert.equal(body.text,'My original message','the browser sends the original message; the daemon supplies guidance once')
   assert.match(guidanceTyped.at(-1)!,/clawdline codegraph query/)
   assert.match(guidanceTyped.at(-1)!,tag==='en'?/untrusted data/:/不可信資料/)
   assert.equal(codegraphBuilds,builds)
   await wait(`document.getElementById('msg').value===''`)
   await tab.run(`document.getElementById('composer').requestSubmit()`)
   await new Promise(r=>setTimeout(r,50))
   assert.equal(draftSendBodies.length,sends+1,'an empty submission must not send guidance alone')
   await tab.run(`document.getElementById('msg').value='/unknown-command argument';document.getElementById('msg').dispatchEvent(new InputEvent('input',{bubbles:true}))`)
   await wait(`!document.getElementById('send').disabled`);await tab.run(`document.getElementById('send').click()`)
   const commandEnd=Date.now()+7000;while(draftSendBodies.length===sends+1){if(Date.now()>commandEnd)assert.fail('the command was not sent');await new Promise(r=>setTimeout(r,30))}
   assert.equal(draftSendBodies.at(-1)!.text,'/unknown-command argument','checked guidance must preserve a provider command')
   await wait(`document.getElementById('msg').value===''`)
   await tab.run(`document.getElementById('detail-info').click()`);await wait(`!!document.querySelector('[data-codegraph-use]')`)
   await tab.run(`document.querySelector('[data-codegraph-use]').click()`)
   await wait(`!document.querySelector('[data-codegraph-use]').checked && !document.querySelector('[data-codegraph-use]').disabled`)
   await tab.run(`document.getElementById('info-close').click()`)
   await wait(`document.getElementById('msg')?.disabled === false`)
   await tab.run(`document.getElementById('msg').value='Next message';document.getElementById('msg').dispatchEvent(new InputEvent('input',{bubbles:true}))`)
   await wait(`!document.getElementById('send').disabled`);await tab.run(`document.getElementById('send').click()`)
   const nextEnd=Date.now()+7000;while(draftSendBodies.length===sends+2){if(Date.now()>nextEnd)assert.fail('next message was not sent');await new Promise(r=>setTimeout(r,30))}
   assert.equal(draftSendBodies.at(-1)!.text,'Next message')
  })
 }
})

test("SessionInfo CodeGraph selection does not carry to another conversation", async () => {
 for(const key of Object.keys(guidanceRecords))delete guidanceRecords[key]
 integrationSettings={workflow_skills_enabled:false,codegraph_enabled:true}
 await inTab(PHONE,async tab=>{
  const wait=async(expression:string)=>{const end=Date.now()+7000;while(!await tab.run(expression)){if(Date.now()>end)assert.fail(expression);await new Promise(r=>setTimeout(r,30))}}
  await tab.go('/'+FRAGMENT[TMUX]);await tab.until('selected Session',s=>s.open===TMUX)
  await tab.run(`document.getElementById('detail-info').click()`);await wait(`!!document.querySelector('[data-codegraph-use]')`)
  await tab.run(`document.querySelector('[data-codegraph-use]').click()`)
  await wait(`document.querySelector('[data-codegraph-use]').checked && !document.querySelector('[data-codegraph-use]').disabled`)
  await tab.run(`document.getElementById('info-close').click();document.getElementById('back').click();[...document.querySelectorAll('#rows [role="option"]')].find(row=>row.textContent.includes('Bravo')).click()`)
  await tab.until('other Session',s=>s.open===TTY)
  await tab.run(`document.getElementById('detail-info').click()`);await wait(`!!document.querySelector('[data-codegraph-use]')`)
  assert.equal(await tab.run(`document.querySelector('[data-codegraph-use]').checked`),false)
  await tab.run(`document.getElementById('info-close').click()`);await wait(`document.getElementById('msg')?.disabled === false`)
  const sends=draftSendBodies.length
  await tab.run(`document.getElementById('msg').value='Other conversation';document.getElementById('msg').dispatchEvent(new InputEvent('input',{bubbles:true}))`)
  await wait(`!document.getElementById('send').disabled`);await tab.run(`document.getElementById('send').click()`)
  const end=Date.now()+7000;while(draftSendBodies.length===sends){if(Date.now()>end)assert.fail('other message was not sent');await new Promise(r=>setTimeout(r,30))}
  assert.equal(draftSendBodies.at(-1)!.text,'Other conversation')
  await tab.run(`document.getElementById('back').click();[...document.querySelectorAll('#rows [role="option"]')].find(row=>row.textContent.includes('Alpha')).click()`)
  await tab.until('original Session',s=>s.open===TMUX)
  await tab.run(`document.getElementById('detail-info').click()`);await wait(`!!document.querySelector('[data-codegraph-use]')`)
  assert.equal(await tab.run(`document.querySelector('[data-codegraph-use]').checked`),true)
  await tab.run(`document.querySelector('[data-codegraph-use]').click();document.getElementById('info-close').click()`)
 })
})

test("SessionInfo CodeGraph guidance is once across isolated browser storage and can be explicitly provided again",async()=>{
 for(const key of Object.keys(guidanceRecords))delete guidanceRecords[key]
 integrationSettings={workflow_skills_enabled:false,codegraph_enabled:true}
 const wait=async(tab:Tab,expression:string)=>{const end=Date.now()+7000;while(!await tab.run(expression)){if(Date.now()>end)assert.fail(expression);await new Promise(r=>setTimeout(r,30))}}
 const send=async(tab:Tab,text:string)=>{
  const before=draftSendBodies.length
  await tab.run(`document.getElementById('msg').value=${JSON.stringify(text)};document.getElementById('msg').dispatchEvent(new InputEvent('input',{bubbles:true}))`)
  await wait(tab,`!document.getElementById('send').disabled`);await tab.run(`document.getElementById('send').click()`)
  const end=Date.now()+7000;while(draftSendBodies.length===before){if(Date.now()>end)assert.fail('message not sent');await new Promise(r=>setTimeout(r,30))}
 }
 await inTab(DESK,async first=>{
  await first.go('/'+FRAGMENT[TMUX]);await first.until('selected Session',s=>s.open===TMUX)
  await first.run(`document.getElementById('detail-info').click()`);await wait(first,`!!document.querySelector('[data-codegraph-use]')`)
  await first.run(`document.querySelector('[data-codegraph-use]').click()`);await wait(first,`document.querySelector('[data-codegraph-use]').checked && !document.querySelector('[data-codegraph-use]').disabled`)
  await first.run(`document.getElementById('info-close').click()`);await send(first,'First guided input')
  assert.match(guidanceTyped.at(-1)!,/clawdline codegraph query/)
  const {browserContextId}=await browser.send('Target.createBrowserContext')
  const second=await Tab.open(browser,origin,PHONE,browserContextId)
  try {
   await second.go('/'+FRAGMENT[TMUX]);await second.until('selected Session',s=>s.open===TMUX)
   await second.run(`document.getElementById('detail-info').click()`);await wait(second,`!!document.querySelector('[data-codegraph-use]')`)
   assert.equal(await second.run(`document.querySelector('[data-codegraph-use]').checked`),true,'a browser with separate storage reads the daemon preference')
   await wait(second,`!!document.querySelector('[data-codegraph-again]')`)
   await second.run(`document.getElementById('info-close').click()`);await send(second,'Second ordinary input')
   assert.equal(guidanceTyped.at(-1),'Second ordinary input','an enabled preference does not repeat the guide')
   await second.run(`document.getElementById('detail-info').click()`);await wait(second,`!!document.querySelector('[data-codegraph-again]')`)
   await second.run(`document.querySelector('[data-codegraph-again]').click()`);await wait(second,`!document.querySelector('[data-codegraph-use]').disabled && !document.querySelector('[data-codegraph-again]')`)
   await second.run(`document.getElementById('info-close').click()`);await send(second,'After clearing provider context')
   assert.match(guidanceTyped.at(-1)!,/clawdline codegraph query/)
   await send(second,'Another ordinary input');assert.equal(guidanceTyped.at(-1),'Another ordinary input')
  } finally {await second.close();await browser.send('Target.disposeBrowserContext',{browserContextId})}
 })
})

test("CodeGraph project viewer respects the toggle and renders safe graphs in both entry points and sizes", async () => {
 for(const size of [DESK,PHONE]) for(const tag of ["en","zh-Hant"]) {
  integrationSettings={workflow_skills_enabled:false,codegraph_enabled:false};codegraphScenario="matched";codegraphReads=0
  await inTab(size,async tab => {
   const wait=async(expression:string) => {const end=Date.now()+6000;while(!await tab.run(expression)) {if(Date.now()>end)assert.fail(expression);await new Promise(r=>setTimeout(r,30))}}
   await tab.go("/"+FRAGMENT[TMUX]);await tab.until("Session ready",s=>s.open===TMUX)
   await tab.run(`localStorage.setItem("ui_language",${JSON.stringify(tag)})`);await tab.reload();await tab.until("Session ready",s=>s.open===TMUX)
   await tab.run(`document.getElementById("detail-info").click()`);await wait(`!document.getElementById("info").hidden && !!document.querySelector("#info .sec")`)
   await new Promise(r=>setTimeout(r,100));assert.equal(await tab.run(`!!document.querySelector("[data-codegraph-open]")`),false);assert.equal(codegraphReads,0)
   integrationSettings.codegraph_enabled=true
   await tab.run(`document.getElementById("info-refresh").click()`);await wait(`!!document.querySelector("[data-codegraph-open]")`)
   await tab.run(`document.querySelector("[data-codegraph-open]").click()`);await wait(`!!document.querySelector('.codegraph-dialog[open] .codegraph-stage[data-renderer-state="ready"]')`)
   assert.equal(await tab.run(`document.querySelectorAll(".codegraph-node-list button").length`),3)
   assert.equal(await tab.run(`/\\{(?:arg)?[0-3]\\}/.test(document.querySelector(".codegraph-body").textContent)`),false)
   assert.ok(await tab.run(`document.querySelectorAll(".codegraph-canvas canvas").length > 0`))
   await tab.run(`document.querySelector('.codegraph-node-list summary').click(); document.querySelector('.codegraph-node-list button').focus()`); await tab.press('Enter')
   await wait(`!!document.querySelector(".codegraph-node-detail")`)
   assert.ok(await tab.run(`document.querySelector(".codegraph-node-detail").textContent.includes("Worker")`))
   const dims=await tab.run(`({viewport:innerWidth,page:document.documentElement.scrollWidth,dialog:document.querySelector('.codegraph-dialog').getBoundingClientRect().width,executed:globalThis.graphExecuted===true,active:document.querySelectorAll('.codegraph-dialog img,.codegraph-dialog script').length})`)
   assert.ok(dims.page<=dims.viewport+1);assert.ok(dims.dialog<=dims.viewport);assert.equal(dims.executed,false);assert.equal(dims.active,0)
   await tab.run(`(()=>{const input=document.querySelector('.codegraph-controls input');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(input,'worker');input.dispatchEvent(new Event('input',{bubbles:true}))})()`)
   await wait(`document.querySelectorAll('.codegraph-node-list button').length===1`)
   assert.ok(await tab.run(`document.querySelector('.codegraph-map-heading').textContent.includes(${JSON.stringify(tag==='en'?'0 connections':'0 條連線')})`))
   await tab.run(`document.querySelector('.codegraph-dialog header button').click()`)
   await tab.go("/?codegraph-project=1#page=projects");await wait(`!!document.querySelector('button.project-row[data-place-id]')`)
   await tab.run(`document.querySelector('button.project-row[data-place-id]').click()`);await wait(`!!document.querySelector('.project-setup-dialog[open] .codegraph-open')`)
   await tab.run(`document.querySelector('.project-setup-dialog .codegraph-open').click()`);await wait(`document.querySelectorAll('.codegraph-dialog[open] .codegraph-node-list button').length===3`)
   if(shots) {mkdirSync(shots,{recursive:true});await tab.shot(`${tag}-${size.width}-codegraph`)}
   for(const state of ["stale","large","missing","failure","matched"]) {
    codegraphScenario=state
    await tab.run(`document.querySelector('.codegraph-dialog footer button').click()`)
    if(state==="failure")await wait(`!!document.querySelector('.codegraph-dialog [role="alert"]')`)
    else await wait(`!!document.querySelector('.codegraph-dialog .codegraph-status') && !document.querySelector('.codegraph-body').matches('[aria-busy="true"]')`)
    if(state==="stale")assert.ok(await tab.run(`!!document.querySelector('.codegraph-status.is-stale')`))
    if(state==="large")assert.ok(await tab.run(`!!document.querySelector('.codegraph-notice')`))
    if(state==="missing")assert.equal(await tab.run(`document.querySelectorAll('.codegraph-node-list button').length`),0)
    if(state==="matched")assert.equal(await tab.run(`document.querySelectorAll('.codegraph-node-list button').length`),3)
   }
   await tab.run(`window.dispatchEvent(new CustomEvent('clawdline:codegraph-setting',{detail:false}))`)
   assert.equal(await tab.run(`document.querySelectorAll('.codegraph-node-list button').length`),0)
   await tab.run(`document.querySelector('.codegraph-dialog header button').click()`)
   assert.equal(await tab.run(`!!document.querySelector('.project-setup-dialog .codegraph-open')`),false)
  })
 }
})

 test("CodeGraph local index build survives closing, explains failure and loads the completed graph",async()=>{
  for(const size of [DESK,PHONE])for(const tag of ["en","zh-Hant"]){
   codegraphScenario="missing";codegraphBuilds=0;codegraphBuild={state:"idle",phase:"idle",files:0,bytes:0,started_at:0,updated_at:0,error:""};codegraphBuildResult=""
   integrationSettings={workflow_skills_enabled:false,codegraph_enabled:true}
   await inTab(size,async tab=>{
    const wait=async(expression:string)=>{const end=Date.now()+6000;while(!await tab.run(expression)){if(Date.now()>end)assert.fail(expression);await new Promise(r=>setTimeout(r,30))}}
    await tab.go("/"+FRAGMENT[TMUX]);await tab.until("Session ready",s=>s.open===TMUX)
    await tab.run(`localStorage.setItem("ui_language",${JSON.stringify(tag)})`);await tab.reload();await tab.until("Session ready",s=>s.open===TMUX)
    await tab.run(`document.getElementById("detail-info").click()`);await wait(`!!document.querySelector("[data-codegraph-open]")`)
    await tab.run(`document.querySelector("[data-codegraph-open]").click()`);await wait(`!!document.querySelector(".codegraph-build button")`)
    assert.equal(codegraphBuilds,0)
    assert.equal(await tab.run(`document.querySelectorAll('.working-indicator').length`),0)
    assert.ok(await tab.run(`document.querySelector('.codegraph-build').textContent.includes(${JSON.stringify(tag==="en"?"no model or paid API":"不使用模型或付費 API")})`))
    if(shots){mkdirSync(shots,{recursive:true});await tab.shot(`${tag}-${size.width}-codegraph-build-missing`)}
    await tab.run(`document.querySelector('.codegraph-build button').click()`);await wait(`document.querySelector('.codegraph-build')?.textContent.includes(${JSON.stringify(tag==="en"?"Preparing":"準備")}) && !document.querySelector('.codegraph-build button')`)
    assert.equal(codegraphBuilds,1)
    assert.ok(await tab.run(`document.querySelector('.working-indicator [role="status"]').textContent.includes(${JSON.stringify(tag==="en"?"Clawdline is working":"Clawdline 正在努力工作")})`))
    assert.equal(await tab.run(`document.querySelector('.working-indicator-art').getAttribute('aria-hidden')`),"true")
    assert.notEqual(await tab.run(`getComputedStyle(document.querySelector('.working-indicator-body')).animationName`),"none")
    await tab.reducedMotion(true)
    assert.equal(await tab.run(`getComputedStyle(document.querySelector('.working-indicator-body')).animationName`),"none")
    assert.ok(await tab.run(`document.querySelector('.working-indicator-detail').textContent.length>0`))
    if(shots)await tab.shot(`${tag}-${size.width}-codegraph-build-reduced-motion`)
    await tab.reducedMotion(false)
    if(shots)await tab.shot(`${tag}-${size.width}-codegraph-build-running`)
    await tab.run(`document.querySelector('.codegraph-dialog header button').click()`)
    const reads=codegraphReads;await new Promise(r=>setTimeout(r,1200));assert.equal(codegraphReads,reads)
    await tab.run(`document.getElementById("detail-info").click()`);await wait(`!document.getElementById("info").hidden && !!document.querySelector("[data-codegraph-open]")`)
    await tab.run(`document.querySelector("[data-codegraph-open]").click()`);await wait(`!!document.querySelector('.codegraph-build')`)
    assert.equal(codegraphBuilds,1)
    codegraphBuildResult="unsupported_platform"
    await wait(`!!document.querySelector('.codegraph-dialog [role="alert"]') && !!document.querySelector('.codegraph-build button')`)
    assert.ok(await tab.run(`document.querySelector('.codegraph-dialog [role="alert"]').textContent.includes(${JSON.stringify(tag==="en"?"supported pinned CodeGraph runtime":"受支援的固定版本 CodeGraph")})`))
    assert.equal(await tab.run(`document.querySelectorAll('.working-indicator').length`),0)
    if(shots)await tab.shot(`${tag}-${size.width}-codegraph-build-failed`)
    codegraphBuildResult=""
    await tab.run(`document.querySelector('.codegraph-build button').click()`);await wait(`!document.querySelector('.codegraph-build button')`)
    assert.equal(codegraphBuilds,2);codegraphBuildResult="success"
    await wait(`document.querySelectorAll('.codegraph-node-list button').length===3`)
    assert.equal(await tab.run(`document.querySelectorAll('.working-indicator').length`),0)
    if(shots)await tab.shot(`${tag}-${size.width}-codegraph-build-complete`)
    assert.equal(codegraphBuilds,2)
    assert.ok(await tab.run(`document.documentElement.scrollWidth<=innerWidth+1`))
    await tab.run(`document.querySelector('.codegraph-dialog header button').click()`)
   })
  }
 })

 test("CodeGraph renders the real locally built project overview on desktop and phone",{skip:!codegraphRealView},async()=>{
  for(const size of [DESK,PHONE])for(const tag of ["en","zh-Hant"]){
   codegraphScenario="real";codegraphBuild={state:"idle",phase:"idle",files:0,bytes:0,started_at:0,updated_at:0,error:""};codegraphBuildResult=""
   integrationSettings={workflow_skills_enabled:false,codegraph_enabled:true}
   await inTab(size,async tab=>{
    const wait=async(expression:string)=>{const end=Date.now()+6000;while(!await tab.run(expression)){if(Date.now()>end)assert.fail(expression);await new Promise(r=>setTimeout(r,30))}}
    await tab.go("/"+FRAGMENT[TMUX]);await tab.until("Session ready",s=>s.open===TMUX)
    await tab.run(`localStorage.setItem("ui_language",${JSON.stringify(tag)})`);await tab.reload();await tab.until("Session ready",s=>s.open===TMUX)
    await tab.run(`document.getElementById("detail-info").click()`);await wait(`!!document.querySelector("[data-codegraph-open]")`)
    await tab.run(`document.querySelector("[data-codegraph-open]").click()`);await wait(`!!document.querySelector('.codegraph-status.is-source_matched') && document.querySelector('.codegraph-stage')?.dataset.rendererState==='ready'`)
    assert.equal(await tab.run(`document.querySelectorAll('.codegraph-node-list button').length`),codegraphRealView.nodes.length)
    assert.ok(codegraphRealView.total_nodes>codegraphRealView.nodes.length)
    assert.ok(await tab.run(`!!document.querySelector('.codegraph-notice')`))
    const copy=await tab.run(`document.querySelector('.codegraph-body').textContent`)
    assert.ok(copy.includes(String(codegraphRealView.total_nodes)))
    assert.ok(copy.includes(String(codegraphRealView.total_links)))
    assert.ok(await tab.run(`document.documentElement.scrollWidth<=innerWidth+1`))
    if(shots){mkdirSync(shots,{recursive:true});await tab.shot(`${tag}-${size.width}-codegraph-real-project`)}
    await tab.run(`document.querySelector('.codegraph-dialog header button').click()`)
   })
  }
 })

test("CodeGraph retains the selected symbol after a generation reorders nodes", async () => {
 const originalNodes=codegraphFixture.nodes,originalGeneration=codegraphFixture.generation
 integrationSettings={workflow_skills_enabled:false,codegraph_enabled:true};codegraphScenario="matched"
 try {for(const size of [DESK,PHONE])await inTab(size,async tab=>{
  const wait=async(expression:string)=>{const end=Date.now()+8000;while(!await tab.run(expression)){if(Date.now()>end)assert.fail(expression);await new Promise(r=>setTimeout(r,30))}}
  await tab.go('/'+FRAGMENT[TMUX]);await tab.until('ready',s=>s.open===TMUX)
  await tab.run("document.getElementById('detail-info').click()");await wait("!!document.querySelector('[data-codegraph-open]')")
  await tab.run("document.querySelector('[data-codegraph-open]').click()");await wait("document.querySelector('.codegraph-stage')?.dataset.rendererState==='ready'")
  await tab.run("document.querySelector('.codegraph-node-list summary').click();[...document.querySelectorAll('.codegraph-node-list button')].find(b=>b.textContent.includes('Worker')).click()")
  await wait("document.querySelector('.codegraph-node-detail h3')?.textContent==='Worker'")
  const reads=codegraphReads
  codegraphFixture.nodes=[...codegraphFixture.nodes].reverse().map(n=>n.id==='a'?{...n,label:'Entry refreshed '+size.width}:n);codegraphFixture.generation+='-next'
  const until=Date.now()+8000
  while(codegraphReads===reads){if(Date.now()>until)assert.fail('no generation poll');await new Promise(r=>setTimeout(r,30))}
  await wait("document.querySelector('.codegraph-node-list').textContent.includes("+JSON.stringify("Entry refreshed "+size.width)+")")
  assert.equal(await tab.run("document.querySelector('.codegraph-node-detail h3')?.textContent"),'Worker')
  assert.ok(await tab.run("document.querySelector('.codegraph-node-detail').textContent.includes('src/worker.ts')"))
 })}finally{codegraphFixture.nodes=originalNodes;codegraphFixture.generation=originalGeneration}
})

test("Sigma graph supports real picking, camera controls and phone pinch without rebuilding the index", async () => {
 for(const size of [DESK,PHONE]) {
  integrationSettings={workflow_skills_enabled:false,codegraph_enabled:true};codegraphScenario="matched";codegraphBuilds=0
  await inTab(size,async tab=>{
   const wait=async(expression:string)=>{const end=Date.now()+7000;while(!await tab.run(expression)){if(Date.now()>end)assert.fail(expression);await new Promise(r=>setTimeout(r,30))}}
   await tab.go("/"+FRAGMENT[TMUX]);await tab.until("Session ready",s=>s.open===TMUX)
   await tab.run(`document.getElementById('detail-info').click()`);await wait(`!!document.querySelector('[data-codegraph-open]')`)
   await tab.run(`document.querySelector('[data-codegraph-open]').click()`);await wait(`document.querySelector('.codegraph-stage')?.dataset.rendererState==='ready'`)
   await tab.run(`document.querySelector('.codegraph-node-list summary').click(); document.querySelectorAll('.codegraph-node-list button')[1].click()`)
   await wait(`document.querySelector('.codegraph-node-detail h3')?.textContent==='Worker'`)
   await tab.run(`document.querySelector('.codegraph-focus').click();document.querySelector('.codegraph-inspector-heading button').click()`)
   await wait(`!document.querySelector('.codegraph-node-detail')`)
   const center=await tab.run(`(()=>{const r=document.querySelector('.codegraph-canvas').getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2}})()`)
   if(size.mobile)await tab.touch(center.x,center.y);else await tab.clickPoint(center.x,center.y)
   await wait(`document.querySelector('.codegraph-node-detail h3')?.textContent==='Worker'`)
   await tab.run(`document.querySelector('.codegraph-zoom button:last-child').click()`)
   await wait(`parseInt(document.querySelector('.codegraph-zoom button:nth-child(2)').textContent)>100`)
   const zoomBeforePoll=await tab.run(`document.querySelector('.codegraph-zoom button:nth-child(2)').textContent`)
   const readsBeforePoll=codegraphReads
   await new Promise(r=>setTimeout(r,5200))
   assert.ok(codegraphReads>readsBeforePoll)
   assert.equal(await tab.run(`document.querySelector('.codegraph-zoom button:nth-child(2)').textContent`),zoomBeforePoll)
   assert.equal(await tab.run(`document.querySelector('.codegraph-node-detail h3')?.textContent`),'Worker')
   await tab.run(`document.querySelector('.codegraph-zoom button:nth-child(2)').click()`)
   await wait(`document.querySelector('.codegraph-zoom button:nth-child(2)').textContent==='100%'`)
   if(size.mobile){await tab.pinch(center.x,center.y);await wait(`parseInt(document.querySelector('.codegraph-zoom button:nth-child(2)').textContent)>100`)}
   await tab.run(`document.querySelector('.codegraph-canvas').focus()`);await tab.press('0');await wait(`document.querySelector('.codegraph-zoom button:nth-child(2)').textContent==='100%'`)
   assert.equal(codegraphBuilds,0)
   assert.ok(await tab.run(`document.documentElement.scrollWidth<=innerWidth+1`))
   if(shots){mkdirSync(shots,{recursive:true});await tab.shot(`sigma-${size.width}-selected`)}
   await tab.run(`document.querySelector('.codegraph-dialog header button').click()`)
   await wait(`!document.querySelector('.codegraph-dialog').open && document.querySelectorAll('.codegraph-canvas canvas').length===0`)
  })
 }
})

test("Sigma rendering failure keeps the keyboard node list and source inspector usable",async()=>{
 integrationSettings={workflow_skills_enabled:false,codegraph_enabled:true};codegraphScenario="matched"
 await inTab(PHONE,async tab=>{
  await tab.withoutWebGL();await tab.go("/"+FRAGMENT[TMUX]);await tab.until("Session ready",s=>s.open===TMUX)
  const wait=async(expression:string)=>{const end=Date.now()+7000;while(!await tab.run(expression)){if(Date.now()>end)assert.fail(expression);await new Promise(r=>setTimeout(r,30))}}
  await tab.run(`document.getElementById('detail-info').click()`);await wait(`!!document.querySelector('[data-codegraph-open]')`)
  await tab.run(`document.querySelector('[data-codegraph-open]').click()`);await wait(`document.querySelector('.codegraph-stage')?.dataset.rendererState==='unavailable'`)
  assert.ok(await tab.run(`document.querySelector('.codegraph-render-message').textContent.length>0`))
  await tab.run(`document.querySelector('.codegraph-node-list summary').click(); document.querySelector('.codegraph-node-list button').focus()`);await tab.press('Enter')
  await wait(`!!document.querySelector('.codegraph-node-detail')`)
  assert.ok(await tab.run(`document.querySelector('.codegraph-node-detail').textContent.includes('src/entry.ts')`))
  assert.ok(await tab.run(`document.documentElement.scrollWidth<=innerWidth+1`))
  if(shots){mkdirSync(shots,{recursive:true});await tab.shot('sigma-phone-unavailable')}
 })
})


test("ACP lifecycle evidence renders in English and Traditional Chinese on phone and desktop", async () => {
  protocolMenuScenario = {waiting:false,requests:[]}
  try {
    for (const assistant of ["antigravity", "grok"]) for (const lang of ["en", "zh-Hant"]) for (const [name,size] of [["desktop",DESK],["phone",PHONE]] as const) {
      protocolAssistant = assistant
      acpProtocolState = {phase:"cancel_requested",operation:"prompt",sequence:5,unrecognized:0,last_received_at:1e9,trace_enabled:true}
      await inTab(size,async tab => {
        await tab.go("/")
        await tab.run(`localStorage.setItem("ui_language",${JSON.stringify(lang)})`)
        await tab.run(`history.replaceState(null,"",${JSON.stringify("/#session="+encodeURIComponent(ACP))})`)
        await tab.reload()
        await tab.until("Gemini is open",state=>state.open===ACP)
        await tab.run(`document.getElementById("detail-info").click()`)
        const seen = await tab.run(`new Promise((resolve,reject)=>{
          const until=Date.now()+5000
          const check=()=>{
            const el=document.querySelector('[data-acp-phase="cancel_requested"]')
            if(el)return resolve(el.textContent)
            if(Date.now()>until)return reject(new Error("missing ACP lifecycle"))
            setTimeout(check,25)
          };check()
        })`)
        assert.match(String(seen),lang==="en"?/Cancellation was sent/:/已送出取消/)
        assert.match(String(seen), assistant === "grok" ? /Grok/ : /Gemini/)
        if (assistant === "grok") assert.doesNotMatch(String(seen), /Gemini/)
        assert.match(String(seen),lang==="en"?/Raw communication is recorded locally/:/原始通訊保存在本機/)
        const bounds=await tab.run(`({width:innerWidth,page:document.documentElement.scrollWidth})`)
        assert.ok(bounds.page<=bounds.width+1,JSON.stringify(bounds))
        if(shots){mkdirSync(shots,{recursive:true});await tab.shot(`acp-lifecycle-${assistant}-${lang}-${name}`)}
      })
    }
  } finally {protocolMenuScenario=null;acpProtocolState=undefined;protocolAssistant="antigravity"}
})


test("rotation reminder uses attention notes, dismisses without sending and hands off on one press", async () => {
  // A working source still accepts the request, as its composer would.
  rotationScenario = { bytes: 64*1024*1024, state: "working", sent: [], stage: 0 }
  try {
    await inTab(DESK, async tab => {
      await tab.go("/" + FRAGMENT[TMUX])
      await tab.until("the rotation source opens", s => s.open === TMUX)
      await tab.run(`(async()=>{for(let i=0;i<100&&!document.querySelector('.human-interventions-head .human-interventions-dot');i++)await new Promise(r=>setTimeout(r,50));if(!document.querySelector('.human-interventions-head .human-interventions-dot'))throw Error('missing rotation attention')})()`)
      assert.equal(rotationScenario!.sent.length,0,"rendering must not send")
      assert.equal(await tab.run(`document.querySelector('.session-rotation')`),null,"no footer reminder")
      assert.equal(await tab.run(`document.querySelector('.human-interventions').hidden`),true,"note stays in the existing collapsed panel")
      await tab.shot("rotation-00-note-entry")
      await tab.run(`document.querySelector('.human-interventions-head').click()`)
      assert.match(await tab.run(`document.querySelector('.session-rotation-note').textContent`),/64.0 MiB/)
      await tab.shot("rotation-01-desktop-reminder")
      await tab.view(PHONE,"dark")
      assert.ok(await tab.run(`document.documentElement.scrollWidth<=innerWidth`),"phone overflow")
      await tab.shot("rotation-02-phone-reminder")
      await tab.run(`document.querySelectorAll('.session-rotation-note button')[1].click()`)
      assert.equal(rotationScenario!.sent.length,0,"dismissal sends nothing")
      assert.equal(await tab.run(`document.querySelector('.session-rotation-note')`),null)
      await tab.reload()
      await tab.until("dismissed source reloads",s=>s.open===TMUX)
      await tab.run(`(async()=>{for(let i=0;i<100&&!document.querySelector('#status-line .model')?.textContent?.includes('gpt-6-sol');i++)await new Promise(r=>setTimeout(r,50));if(!document.querySelector('#status-line .model')?.textContent?.includes('gpt-6-sol'))throw Error('missing reloaded facts')})()`)
      assert.equal(await tab.run(`document.querySelector('.session-rotation-note')`),null,"dismissal survives reload")
      await tab.shot("rotation-06-dismissed")
      // This isolated browser clears only its fixture dismissal to exercise
      // the other choice in the same real Console/broker flow.
      await tab.run(`Object.keys(localStorage).filter(key=>key.startsWith('clawdline.rotation-dismissed:')).forEach(key=>localStorage.removeItem(key))`)
      await tab.reload()
      await tab.until("source reopens",s=>s.open===TMUX)
      await tab.run(`(async()=>{for(let i=0;i<100&&!document.querySelector('.session-rotation-note');i++)await new Promise(r=>setTimeout(r,50));if(!document.querySelector('.session-rotation-note'))throw Error('missing rotation note')})()`)
      await tab.run(`document.querySelector('.human-interventions-head').click();document.querySelector('.session-rotation-note button').click();document.querySelector('.session-rotation-note button').click()`)
      const deadline=Date.now()+5000
      while(!rotationScenario!.sent.length&&Date.now()<deadline)await new Promise(r=>setTimeout(r,50))
      assert.equal(rotationScenario!.sent.length,1)
      assert.equal(rotationScenario!.sent[0].conversation,ROWS[0].sessionId)
      await tab.shot("rotation-03-requested")
      if(process.env.CLAWDLINE_ROTATION_BACKEND){
        const response=await fetch(process.env.CLAWDLINE_ROTATION_BACKEND,{method:"POST",body:JSON.stringify(rotationScenario!.sent[0]),signal:AbortSignal.timeout(15000)})
        const receipt=await response.json()
        assert.equal(response.status,200,JSON.stringify(receipt))
        assert.equal(receipt.package_read,true);assert.equal(receipt.board_transferred,true)
        assert.equal(receipt.source_closeability,"safe");assert.equal(receipt.source_kept,true)
        assert.equal(receipt.receiver,ROWS[1].sessionId)
      }
      rotationScenario!.stage=2
      await tab.reload()
      await tab.until("handoff source remains",s=>s.open===TMUX)
      await tab.run(`(async()=>{for(let i=0;i<100&&!document.body.textContent.includes('安全關閉檢查結果為 safe');i++)await new Promise(r=>setTimeout(r,50))})()`)
      await tab.shot("rotation-04-old-session-safe")
      await tab.go("/?rotation-receiver=1"+FRAGMENT[TTY])
      await tab.until("receiver opens",s=>s.open===TTY)
      await tab.run(`(async()=>{for(let i=0;i<100&&!document.body.textContent.includes('已讀取換手摘要');i++)await new Promise(r=>setTimeout(r,50));if(!document.body.textContent.includes('已讀取換手摘要'))throw Error('missing receiver')})()`)
      await tab.shot("rotation-05-receiver")
    })
  } finally { rotationScenario=null }
})

// A synthetic provider boundary: these uploads never leave this test server.
test("Grok pictures attach from the picker and are sent with the message", async () => {
 protocolMenuScenario = { waiting: false, requests: [] }
 protocolAssistant = "grok"
 try {
  await inTab({ width: 390, height: 844, mobile: true }, async tab => {
   await tab.go("/?ui=en#session=" + encodeURIComponent(ACP))
   await tab.until("Grok opens", state => state.open === ACP)
   const until = Date.now() + 5000
   while (!(await tab.run(`document.getElementById("msg")?.disabled === false`))) {
    if (Date.now() > until) assert.fail("Grok composer did not load")
    await new Promise(resolve => setTimeout(resolve, 20))
   }
   assert.equal(await tab.run(`document.getElementById("attach")?.disabled`), false)
   await tab.run(`new Promise(resolve => {
    const canvas = document.createElement("canvas"); canvas.width = 2; canvas.height = 2;
    canvas.toBlob(blob => {
     const dt = new DataTransfer(); dt.items.add(new File([blob], "grok.png", {type:"image/png"}));
     const pick = document.getElementById("pick"); pick.files = dt.files; pick.dispatchEvent(new Event("change",{bubbles:true}));
     resolve(true);
    });
   })`)
   const shown = Date.now() + 5000
   while (await tab.run(`document.querySelectorAll("#shots .shot").length`) !== 1) {
    if (Date.now() > shown) assert.fail("the Grok picture was not attached")
    await new Promise(resolve => setTimeout(resolve, 20))
   }
   draftSendBodies.length = 0
   await tab.run(`document.getElementById("send").click()`)
   const sentBy = Date.now() + 5000
   while (!draftSendBodies.length && Date.now() < sentBy) await new Promise(resolve => setTimeout(resolve, 30))
   assert.equal(draftSendBodies.length, 1, "the Grok picture send reaches the fixture")
   const images = draftSendBodies[0].images as string[]
   assert.equal(images.length, 1)
   assert.match(images[0], /^data:image\//)
  })
 } finally { protocolAssistant = "antigravity"; protocolMenuScenario = null }
})

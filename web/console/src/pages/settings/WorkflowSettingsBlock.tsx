import { useEffect, useRef, useState } from "react"
import type { WorkflowSettingsRequest, WorkflowSettingsSnapshot } from "@clawdline/contract"
import { catalogFormat, catalogWord } from "../../catalog.js"
import * as L from "../../session/fleet-bridge.js"
import { captureMachineFetch } from "../../cloud/install.js"
import { onMachineChanged } from "../../cloud/machine-switch.js"
import { identityOf, useRead, type ReadState } from "../../reads/hooks.js"
import { readWorkflowSettings, writeWorkflowSettings } from "./api.js"
import { Switch } from "./Switch.js"
import "./workflow-settings.css"
import { ToolSuggestionsSetting } from "../../tool-library/ToolSuggestionsSetting.js"
import { ControlIcon } from "../../ui/ControlIcon.js"

type Key = Exclude<keyof WorkflowSettingsSnapshot, "terminal" | "codex_permission_mode">
const codexPermissions = ["full", "auto_review", "native"] as const
const terminals = ["auto", "iterm", "iterm_native", "tmux"] as const
const word = (key: string) => catalogWord("workflowSettings", key)

type MachineFetch = ReturnType<typeof captureMachineFetch>
const unanswered = new Promise<never>(() => {})

/** The settings of `target`; once another machine is shown, no answer at all, as if it had not arrived. */
const readTargetSettings = (target: MachineFetch) => readWorkflowSettings(target.fetch).then(
  value => target.current() ? value : unanswered,
  error => target.current() ? Promise.reject(error) : unanswered,
)

/** A new machine, a retry or another arrival draws nothing until its answer; a hidden block keeps what it drew. */
const drawnSnapshot = (read: ReadState<WorkflowSettingsSnapshot>) =>
  read.status === "ready" || read.status === "idle" ? read.data ?? null : null

const SWITCH_KEYS = ["dispatch_full_permission", "session_auto_discovery", "iterm_integration", "gemini_step_explanations", "prompt_suggestions", "grok_full_permission", "session_todo_auto_take", "warm_shells", "bot_decision_items"] as const
/** One drawn part of this block: the Codex permission picker, one switch, or the tool suggestions row. */
export type WorkflowRow = "codex_permission" | typeof SWITCH_KEYS[number] | "tool_suggestions"
const ALL_ROWS: readonly WorkflowRow[] = ["codex_permission", ...SWITCH_KEYS, "tool_suggestions"]

/**
 * `rows` draws only those parts, under `title`, so Settings can show each part
 * in the area it belongs to. Every part still reads and saves through this one
 * block's request, so a split block behaves as the whole one did.
 */
export function WorkflowSettingsBlock({ shown, codexOnly = false, machine, rows, title }: {
  shown: boolean
  codexOnly?: boolean
  machine?: ReturnType<typeof captureMachineFetch>
  rows?: readonly WorkflowRow[]
  title?: string
}) {
  const [saving, setSaving] = useState(false)
  const [said, setSaid] = useState("")
  const [open, setOpen] = useState<Key | null>(null)
  const [retry, setRetry] = useState(0)
  const generation = useRef(0)
  const [activeMachine, setActiveMachine] = useState(captureMachineFetch)
  const target = machine ?? activeMachine
  useEffect(() => onMachineChanged(() => setActiveMachine(captureMachineFetch())), [])
  // The machine is in the key: an answer, or a save, for one machine is never drawn under another.
  const key = shown ? `workflow-settings:${identityOf(target)}:${retry}` : null
  const keyRef = useRef(key)
  keyRef.current = key
  const read = useRead(key, () => readTargetSettings(target), { keep: true })
  const snapshot = drawnSnapshot(read)
  const busy = read.status === "loading" || saving
  // A failed read says so; nothing can be saved until it is read again.
  const shownSaid = read.status === "failed" ? L.failureSentence(read.error, word("readFailed")) : said
  useEffect(() => {
    setSaving(false)
    if (key !== null) setSaid("")
    return () => { generation.current++ }
  }, [key])

  const save = async (change: Partial<WorkflowSettingsRequest>) => {
    if (!snapshot || busy || !target.current()) return
    const started = generation.current
    const startedKey = keyRef.current
    const fresh = () => started === generation.current && startedKey === keyRef.current && target.current()
    setSaving(true)
    setSaid("")
    try {
      const saved = await writeWorkflowSettings(change, target.fetch)
      if (fresh()) {
        read.replace(saved)
        setSaid(word("saved"))
      }
    } catch (error) {
      if (fresh()) setSaid(L.failureSentence(error, word("saveFailed")))
    } finally {
      if (fresh()) setSaving(false)
    }
  }

  const codexPickerID = codexOnly ? "approval-codex-permission-select" : "workflow-codex-permission-select"
  const drawn = new Set<WorkflowRow>(codexOnly ? ["codex_permission"] : rows ?? ALL_ROWS)
  return <div className="block settings-workflow" aria-busy={busy}>
    {!codexOnly && (rows ? title && <b>{title}</b> : <><b>{word("tab")}</b>
      <p className="say">{word("introWithITerm")}</p></>)}
    {drawn.has("codex_permission") && <div className="workflow-setting">
      <div className="workflow-setting-row workflow-codex-permission-row">
        <label htmlFor={codexPickerID}>{word("codexPermissionTitle")}</label>
        {snapshot?.codex_permission_mode ? <span className="workflow-profile-picker">
          <select id={codexPickerID} aria-describedby={codexPickerID + "-help"} disabled={busy}
            value={snapshot.codex_permission_mode} onChange={event => {
              const choice = codexPermissions.find(value => value === event.target.value)
              if (choice) void save({ codex_permission_mode: choice })
            }}>
            {codexPermissions.map(value => <option key={value} value={value}>{word("codexPermission_" + value)}</option>)}
          </select>
          <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="m4 6 4 4 4-4" /></svg>
        </span> : snapshot && <span className="say" role="status">{word("codexPermissionUpdateRequired")}</span>}
      </div>
      {snapshot?.codex_permission_mode && <p className="say" id={codexPickerID + "-help"}>
        {word("codexPermissionHelp_" + snapshot.codex_permission_mode)}
      </p>}
    </div>}
    {SWITCH_KEYS.filter(key => drawn.has(key)).map(key => {
      const id = "workflow-" + key
      const title = word(key + "Title")
      const expanded = open === key
      // A daemon from before this setting omits it: say so instead of drawing a switch that cannot be read.
      const unsupported = snapshot !== null && (key === "iterm_integration" || key === "session_todo_auto_take" || key === "grok_full_permission" || key === "warm_shells" || key === "bot_decision_items" || key === "prompt_suggestions") && typeof snapshot[key] !== "boolean"
      return <div className="workflow-setting" key={key}>
        <div className="workflow-setting-row">
          <div className="workflow-setting-label">
            <strong id={id + "-title"}>{title}</strong>
            <button type="button" className="workflow-info" aria-label={catalogFormat("workflowSettings", "explain", [title])}
              aria-expanded={expanded} aria-controls={id + "-help"} onClick={() => setOpen(expanded ? null : key)}>
              <span aria-hidden="true"><ControlIcon name="info"/></span>
            </button>
          </div>
          {unsupported ? <span className="say" role="status">{word(key === "iterm_integration" ? "itermUpdateRequired" : key + "UpdateRequired")}</span> : <Switch labelledBy={id + "-title"} describedBy={expanded ? id + "-help" : undefined}
            on={snapshot?.[key] === true} disabled={!snapshot || busy}
            stateText={snapshot ? word(snapshot[key] ? "on" : "off") : word("loading")}
            onToggle={() => void save({ [key]: !snapshot?.[key] })} />}
        </div>
        <div id={id + "-help"} className="workflow-setting-help" hidden={!expanded}>
          <p><strong>{word("whenOn")}</strong> {word(key + "On")}</p>
          <p><strong>{word("whenOff")}</strong> {word(key + "Off")}</p>
          <p>{word(key + "Scope")}</p>
        </div>
        {key === "iterm_integration" && <>
          <p className="say" id="workflow-terminal-help">{word("terminalKeepIntegration")}</p>
          <div className="workflow-setting-row workflow-terminal-row">
            <label htmlFor="workflow-terminal-select">{word("terminalTitle")}</label>
            {snapshot?.terminal ? <span className="workflow-profile-picker">
              <select id="workflow-terminal-select" aria-describedby="workflow-terminal-help" disabled={busy}
                value={snapshot.terminal} onChange={event => {
                  const choice = terminals.find(value => value === event.target.value)
                  if (choice) void save({ terminal: choice })
                }}>
                {terminals.map(value => <option key={value} value={value}>{word("terminalOption_" + value)}</option>)}
              </select>
              <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="m4 6 4 4 4-4" /></svg>
            </span> : snapshot && <span className="say" role="status">{word("terminalUpdateRequired")}</span>}
          </div>
        </>}
      </div>
    })}
    {drawn.has("tool_suggestions") && shown && <ToolSuggestionsSetting />}
    <p className="said" role="status" aria-live="polite">{shownSaid}</p>
    {!snapshot && !busy && <button type="button" className="chip" onClick={() => setRetry(value => value + 1)}>{word("retry")}</button>}
  </div>
}

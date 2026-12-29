import { confirmAction } from "../../confirm-action.js"
import { catalogWord } from "../../catalog.js"
import { useEffect, useState } from "react"
import { useRead, type ReadState } from "../../reads/hooks.js"
import { RefusalError } from "@clawdline/core"
import * as L from "../../session/fleet-bridge.js"
import { nextWord } from "../../next-strings.js"
import { CatalogEffortMenu, CatalogModelMenu, useMachineModelCatalog } from "../../model-catalog/ui.js"
import {
  readDefaultModels,
  writeDefaultModels,
  type DefaultModelAssistant,
  type DefaultModelsSnapshot,
} from "./api.js"
import "./default-models.css"

type ModelKey = "codex_default_model" | "claude_default_model" | "codex_default_effort" | "antigravity_default_model" | "antigravity_default_effort"

function modelOf(snapshot: DefaultModelsSnapshot | null, key: ModelKey): string {
  if (!snapshot) return ""
  return String(snapshot[key] ?? "")
}

/** What the status line says as a read starts (nothing) and when it fails; otherwise what it said. */
function readSaid(read: ReadState<DefaultModelsSnapshot>, before: string): string {
  if (read.reading) return ""
  return read.status === "failed" ? L.failureSentence(read.error, { fallback: nextWord("defaultModelsFailed") }) : before
}

/** Machine-wide defaults for sessions Clawdline opens, on every console. */
export function DefaultModelsBlock({ shown }: { shown: boolean }) {
  // Read on every arrival; the last answer stays drawn while it is read again.
  const defaults = useRead<DefaultModelsSnapshot>(shown ? "default-models" : null, () => readDefaultModels(), { keep: true })
  const snapshot = defaults.data ?? null
  const [writing, setBusy] = useState<ModelKey | "openrouter_key" | null>(null)
  const busy = writing ?? (defaults.reading ? "read" : null)
  const [said, setSaid] = useState("")
  const models = useMachineModelCatalog()
  const accept = defaults.replace

  useEffect(() => {
    setSaid((before) => readSaid(defaults, before))
  }, [defaults.reading, defaults.status, defaults.error])

  const commit = (key: ModelKey, value: string) => {
    const next = value.trim()
    const before = modelOf(snapshot, key)
    if (next === before || busy) return
    setBusy(key)
    setSaid("")
    void writeDefaultModels({ [key]: next }).then(
      (answer) => {
        accept(answer)
        setBusy(null)
        setSaid(nextWord("defaultModelsSaved"))
      },
      (error: unknown) => {
        setBusy(null)
        setSaid(error instanceof RefusalError && error.code === "invalid_default_effort"
          ? (key === "antigravity_default_effort" ? catalogWord("next", "defaultAntigravityEffortInvalid") : nextWord("defaultEffortInvalid"))
          : error instanceof RefusalError && error.code === "invalid_default_model"
          ? nextWord("defaultModelInvalid")
          : L.failureSentence(error, { fallback: nextWord("defaultModelsFailed") }))
      },
    )
  }

  const disabled = !snapshot || busy !== null
  const picker = (assistant: DefaultModelAssistant, key: ModelKey, label: string) => {
    const value = modelOf(snapshot, key)
    return (
      <div className="settings-model-field">
        <div className="settings-model-label">{label}</div>
        <CatalogModelMenu id={`settings-${assistant}-default-model`} agent={assistant} label={label} value={value} disabled={disabled}
          catalog={models} onPick={(selected) => commit(key, selected)} />
      </div>
    )
  }
  return (
    <>
    {shown && typeof snapshot?.openrouter_configured === "boolean" && <OpenRouterKey ready={snapshot.openrouter_configured} disabled={disabled}
      save={async (openrouter_key) => {
        setBusy("openrouter_key")
        try { accept(await writeDefaultModels({ openrouter_key })) }
        finally { setBusy(null) }
      }}/>}
    <div className="block" id="settings-default-models" aria-busy={busy !== null}>
      <b id="settings-default-models-title">{nextWord("defaultModelsTitle")}</b>
      <p className="say">{nextWord("defaultModelsHint")}</p>
      {picker("codex", "codex_default_model", nextWord("defaultCodexModel"))}
      <div className="settings-model-field">
        <div className="settings-model-label">{nextWord("defaultCodexEffort")}</div>
        <CatalogEffortMenu id="settings-codex-default-effort" agent="codex" label={nextWord("defaultCodexEffort")}
          value={modelOf(snapshot, "codex_default_effort")} disabled={disabled} catalog={models}
          defaultLabel={nextWord("defaultModelPlaceholder")}
          onPick={(selected) => commit("codex_default_effort", selected)} />
      </div>
      {picker("claude", "claude_default_model", nextWord("defaultClaudeModel"))}
      {picker("antigravity", "antigravity_default_model", catalogWord("next", "defaultAntigravityModel"))}
      {snapshot ? null : (
        <button className="chip" type="button" disabled={busy === "read"} onClick={defaults.refresh}>
          {nextWord("defaultModelsRetry")}
        </button>
      )}
      <p className="said" role="status" aria-live="polite">{said}</p>
    </div>
    </>
  )
}

function OpenRouterKey({ ready, disabled, save }: { ready: boolean; disabled: boolean; save: (key: string) => Promise<void> }) {
  const [draft, setDraft] = useState("")
  const [failure, setFailure] = useState("")
  const submit = async (key: string) => {
    if (disabled || (!key && !await confirmAction(catalogWord("next", "openRouterConfirm"), {confirmLabel: catalogWord("next", "openRouterClear")}))) return
    setFailure("")
    try {
      await save(key)
      setDraft("")
    } catch (error) { setFailure(L.failureSentence(error, { fallback: catalogWord("next", "openRouterFailed") })) }
  }
  return <div className="block" id="settings-openrouter">
    <b>OpenRouter</b>
    <span role="status" className="settings-key-status">{catalogWord("next", ready ? "openRouterReady" : "openRouterMissing")}</span>
    <p className="say">{catalogWord("next", "openRouterInfo")} <a href="https://openrouter.ai/keys" target="_blank" rel="noreferrer">{catalogWord("next", "openRouterGet")}</a></p>
    <form className="settings-key-form" onSubmit={e => { e.preventDefault(); if (draft.trim()) void submit(draft.trim()) }}>
      <input type="password" autoComplete="off" spellCheck={false} aria-label="OpenRouter API Key" placeholder="OpenRouter API Key"
        disabled={disabled} value={draft} onChange={e => setDraft(e.target.value)} />
      <button className="chip" type="submit" disabled={disabled || !draft.trim()}>{catalogWord("next", ready ? "openRouterReplace" : "openRouterSave")}</button>
      {ready && <button className="chip" type="button" disabled={disabled} onClick={() => void submit("")}>{catalogWord("next", "openRouterClear")}</button>}
    </form>
    {failure && <p role="alert" className="said">{failure}</p>}
  </div>
}

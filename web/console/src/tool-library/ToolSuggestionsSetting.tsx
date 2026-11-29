import { useEffect, useId, useRef, useState } from "react"
import { catalogWord } from "../catalog.js"
import { mayWriteThroughCurrentTransport } from "../client.js"
import { captureMachineFetch } from "../cloud/install.js"
import { Switch } from "../pages/settings/Switch.js"
import { useRead, type ReadState } from "../reads/hooks.js"
import "./tool-suggestions-setting.css"

const word = (key: string) => catalogWord("integrationSettings", key)
const setting = "tool_library_suggestions_enabled"

type MachineFetch = ReturnType<typeof captureMachineFetch>

async function requestSetting(target: MachineFetch, signal: AbortSignal, enabled?: boolean) {
  const response = await target.fetch("/v1/settings/integrations", { signal, cache: "no-store", ...(enabled === undefined ? {} : {
    method: "POST", headers: { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() },
    body: JSON.stringify({ [setting]: enabled }),
  }) })
  const answer = await response.json()
  if (!target.current() || !response.ok) throw new Error("integration_unavailable")
  return typeof answer?.[setting] === "boolean" ? answer[setting] as boolean : null
}

/** What the read says while nothing written has said more: nothing while it is out. */
function readSentence(read: ReadState<boolean | null>): string {
  if (read.status === "loading" || read.reading) return ""
  if (read.status === "failed") return word("readFailed")
  return read.status === "ready" && read.data === null ? word("unavailable") : ""
}

/** Both entry points write the same machine setting through a captured transport. */
export function ToolSuggestionsSetting({ compact = false }: { compact?: boolean } = {}) {
  const id = useId()
  const connection = useRef(captureMachineFetch())
  // Read once on mount; retry reads again, and a toggle's answer replaces it.
  const read = useRead("tool-suggestions-setting", (signal) => requestSetting(connection.current, signal))
  const on = read.data ?? null
  const [writing, setWriting] = useState(false)
  const [wrote, setSaid] = useState("")
  const said = wrote || readSentence(read)
  const busy = writing || read.status === "loading" || read.reading
  const operation = useRef<AbortController | null>(null)
  useEffect(() => () => operation.current?.abort(), [])
  const readOnly = !mayWriteThroughCurrentTransport()

  async function toggle() {
    if (on === null || busy || readOnly || !connection.current.current()) return
    const abort = new AbortController()
    operation.current = abort
    setWriting(true); setSaid("")
    try {
      const value = await requestSetting(connection.current, abort.signal, !on)
      if (!abort.signal.aborted) { read.replace(value); setSaid(word(value === null ? "unavailable" : "saved")) }
    } catch { if (!abort.signal.aborted) setSaid(word("saveFailed")) }
    finally { if (!abort.signal.aborted) setWriting(false) }
  }
  const explanation = <><p id={id + "-description"}>{word("tool_library_suggestions_enabledDescription")}</p>
    <p>{word("tool_library_suggestions_enabledScope")}</p></>
  return <section className={"tool-suggestions-setting" + (compact ? " compact" : "")} aria-busy={busy}>
    <div className="tool-suggestions-row">
      <strong id={id + "-title"}>{word("tool_library_suggestions_enabledTitle")}</strong>
      <Switch labelledBy={id + "-title"} describedBy={id + "-description"} on={on === true}
        disabled={busy || on === null || readOnly} stateText={word(busy ? "loading" : on === null ? "unavailable" : on ? "on" : "off")}
        onToggle={() => void toggle()} />
    </div>
    {compact ? <details><summary>{word("moreAbout")}</summary>{explanation}</details> : explanation}
    {said && <p role="status" aria-live="polite">{said}</p>}
    {!busy && on === null && <button type="button" onClick={() => { setSaid(""); void read.refresh() }}>{word("retry")}</button>}
  </section>
}

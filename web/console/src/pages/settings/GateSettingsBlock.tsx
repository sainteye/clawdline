import { catalogWord } from "../../catalog.js"
import { labelled } from "../../punctuation.js"
import { useEffect, useState } from "react"
import { useRead, type ReadState } from "../../reads/hooks.js"
import type { WorkGateSettingsSnapshot } from "@clawdline/contract"
import * as L from "../../session/fleet-bridge.js"
import { readWorkGateSettings, writeWorkGateSettings } from "./api.js"
import { Switch } from "./Switch.js"
import "./gate-settings.css"

type GateKey = keyof WorkGateSettingsSnapshot

function mode(planning: boolean, verification: boolean): { label: string; description: string } {
  if (planning && verification) {
    return {
      label: "NEXUS",
      description: catalogWord("literal", "09fc8876cbf4"),
    }
  }
  if (planning) {
    return {
      label: catalogWord("literal", "f02322e08ccd"),
      description: catalogWord("literal", "dae4fe00826a"),
    }
  }
  if (verification) {
    return {
      label: catalogWord("literal", "c07c2d8f4a0d"),
      description: catalogWord("literal", "8a6f40cf0be9"),
    }
  }
  return {
    label: catalogWord("literal", "7c1f5f313fa9"),
    description: catalogWord("literal", "d6b66e033d46"),
  }
}

/** What the status line says as a read starts (nothing) and when it fails; otherwise what it said. */
function readSaid(read: ReadState<WorkGateSettingsSnapshot>, before: string): string {
  if (read.reading) return ""
  return read.status === "failed" ? L.failureSentence(read.error, catalogWord("literal", "b505f585baf9")) : before
}

/** The two machine-wide defaults that future successful Board assignments capture. */
export function GateSettingsBlock({ shown }: { shown: boolean }) {
  // Read on every arrival; the last answer stays drawn while it is read again.
  const gates = useRead<WorkGateSettingsSnapshot>(shown ? "work-gate-settings" : null, () => readWorkGateSettings(), { keep: true })
  const snapshot = gates.data ?? null
  const setSnapshot = gates.replace
  const [writing, setBusy] = useState<GateKey | null>(null)
  const busy: GateKey | "read" | null = writing ?? (gates.reading ? "read" : null)
  const [said, setSaid] = useState("")

  useEffect(() => {
    setSaid((before) => readSaid(gates, before))
  }, [gates.reading, gates.status, gates.error])

  const commit = (key: GateKey) => {
    if (!snapshot || busy) return
    setBusy(key)
    setSaid("")
    void writeWorkGateSettings({ [key]: !snapshot[key] }).then(
      (answer) => {
        setSnapshot(answer)
        setBusy(null)
        setSaid(catalogWord("literal", "bc1c88162612"))
      },
      (error: unknown) => {
        setBusy(null)
        setSaid(L.failureSentence(error, catalogWord("literal", "f201e051e1ac")))
      },
    )
  }

  const current = snapshot ? mode(snapshot.planning_gate, snapshot.verify_gate) : null
  const toggle = (key: GateKey, label: string, hint: string) => {
    const on = snapshot?.[key] === true
    const title = "settings-gate-" + key + "-title"
    const say = "settings-gate-" + key + "-say"
    return (
      <div className="settings-gate-row">
        <div>
          <strong id={title}>{label}</strong>
          <p className="say" id={say}>{hint}</p>
        </div>
        <Switch
          labelledBy={title}
          describedBy={say}
          on={on}
          stateText={snapshot ? (on ? catalogWord("literal", "09b410f51b19") : catalogWord("literal", "862364ba6811")) : catalogWord("literal", "af53543a73b6")}
          disabled={!snapshot || busy !== null}
          onToggle={() => commit(key)}
        />
      </div>
    )
  }

  return (
    <div className="block settings-gates" id="settings-work-gates" aria-busy={busy !== null}>
      <b id="settings-work-gates-title">{catalogWord("settingsNav", "gateTitle")}</b>
      <p className="say">
        {catalogWord("literal", "dff03055ebea")}
      </p>
      {toggle(
        "planning_gate",
        catalogWord("settingsNav", "gatePlanning"),
        catalogWord("literal", "3a75f2cb35d9"),
      )}
      {toggle(
        "verify_gate",
        catalogWord("settingsNav", "gateVerify"),
        catalogWord("literal", "c2a3e5a9d8e2"),
      )}
      {current ? (
        <div className="settings-gate-mode" role="status" aria-live="polite">
          <strong>{labelled(catalogWord("literal", "cd9dd176be81"), current.label)}</strong>
          <span>{current.description}</span>
        </div>
      ) : (
        <button className="chip" type="button" disabled={busy === "read"} onClick={gates.refresh}>
          {catalogWord("literal", "a0747c50f20b")}
        </button>
      )}
      <p className="said" role="status" aria-live="polite">{said}</p>
    </div>
  )
}

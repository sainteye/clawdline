import { useEffect, useRef, useState } from "react"
import type { PromptSuggestion, SessionRow } from "@clawdline/contract"
import { mayWriteThroughCurrentTransport, watchLocalScreen } from "../client.js"
import { readScreen, visibleInterval } from "../legacy/screen-bridge.js"
import { composerDraftKey } from "./composer-drafts.js"

import { PromptSuggestionState } from "./prompt-suggestion-state.js"

/** Native reads renew the screen lease. Generated reads name the completed turn. */
export function usePromptSuggestion(row: SessionRow | null, enabled: boolean, active: boolean, empty: boolean) {
  const source = row?.assistant === "claude" ? "claude-terminal" : "generated"
  const generated = source === "generated"
  const declared = row?.prompt_suggestion?.source === source
  const eligible = enabled && !!row?.sessionId && (generated || row.backend === "tmux" && declared)
  const turn = generated && declared && empty && mayWriteThroughCurrentTransport() && row.state === "idle" && !row.menu &&
    row.source?.freshness === "current" ? row.prompt_suggestion?.id : undefined
  const key = eligible ? `${composerDraftKey(row)}:${row.execution_generation ?? ""}:${source}` : ""
  const [held, setHeld] = useState<{ key: string; value: PromptSuggestion | null } | null>(null)
  const owner = useRef<{ key: string; state: PromptSuggestionState } | null>(null)
  const latest = useRef(key); latest.current = key
  const publish = () => {
    const current = owner.current
    if (current && current.key === latest.current) setHeld({ key: current.key, value: current.state.read() })
  }
  const dismiss = () => { owner.current?.state.dismiss(); publish() }
  const take = (id: string): PromptSuggestion | null => {
    const current = owner.current
    const value = current?.state.read()
    if (!current || current.key !== latest.current || !value || value.id !== id) return null
    current.state.dismiss(); publish()
    return value
  }

  // effect-exception(stream): The suggestion read renews the screen lease and follows the local screen stream.
  useEffect(() => {
    if (!key || !row?.sessionId) { owner.current = null; setHeld(null); return }
    if (!active) return
    const state = owner.current?.key === key ? owner.current.state : new PromptSuggestionState(row.sessionId, source)
    owner.current = { key, state }
    publish()
    if (generated && !turn) return
    const stop = watchPromptSuggestion(row.id, turn, value => {
      if (latest.current !== key) return
      if (generated && value?.id !== turn) state.pause()
      else state.observe(value)
      publish()
    }, () => { state.pause(); publish() })
    return () => { stop(); state.pause() }
  }, [key, active, turn])

  useEffect(() => {
    const current = owner.current
    if (!active || !current || current.key !== key || document.visibilityState === "hidden" || navigator.onLine === false) return
    current.state.observe(row?.prompt_suggestion)
    publish()
  }, [key, active, row?.prompt_suggestion])

  // A native capture can postdate the working row. Generated suggestions
  // wait for the idle row that names their exact completed turn.
  const candidate = held?.key === key ? held.value : null
  const stateAdmits = generated ? !!turn && candidate?.id === turn : row?.state === "idle" ||
    row?.state === "working" && !!candidate && candidate.observed_at > Number(row.source?.observed_at ?? Infinity) * 1000
  const available = active && empty && eligible && stateAdmits && !row?.menu && document.visibilityState !== "hidden" && navigator.onLine !== false &&
    row?.source?.freshness !== "unverified" && row?.source?.freshness !== "missing" ? candidate : null
  return { candidate: available, dismiss, take }
}

function watchPromptSuggestion(id: string, turn: string | undefined,
  observe: (value: PromptSuggestion | null | undefined) => void, pause: () => void): () => void {
  let alive = true
  let asking = false
  let wanted = false
  const visible = () => document.visibilityState !== "hidden" && navigator.onLine !== false
  const load = () => {
    if (!alive || !visible()) return
    if (asking) { wanted = true; return }
    asking = true
    void readScreen(id, turn).then(screen => {
      if (alive && visible()) observe(screen?.prompt_suggestion)
    }).catch(() => {
      if (alive) pause()
    }).finally(() => { asking = false; if (wanted) { wanted = false; load() } })
  }
  load()
  const lease = visibleInterval(load, 15000)
  lease.start()
  const stream = watchLocalScreen(data => {
    let moved: { id?: string }
    try { moved = JSON.parse(data) } catch { return }
    if (moved.id === id || turn && moved.id === "") load()
  }, load, pause)
  const visibilityChanged = () => {
    if (visible()) load()
    else pause()
  }
  document.addEventListener("visibilitychange", visibilityChanged)
  window.addEventListener("offline", pause)
  window.addEventListener("online", load)
  return () => {
    alive = false
    lease.stop(); stream?.close()
    document.removeEventListener("visibilitychange", visibilityChanged)
    window.removeEventListener("offline", pause)
    window.removeEventListener("online", load)
  }
}

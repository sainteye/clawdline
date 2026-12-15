import { useEffect, useState } from "react"
import type * as W from "@clawdline/contract"
import { identityOf, useRead } from "../reads/hooks.js"
import type { SourceClient } from "./client"
import { agentName } from "./fallback-settings"
import type { Words } from "./words"
import { assessAgentPrerequisites, type PrereqChecklistItem, type SetupGuidance } from "./bot-setup-guidance"

export function CopyCommand({ command, copyLabel, copiedLabel }: { command: string; copyLabel: string; copiedLabel: string }) {
  // Tracks which command was copied, so switching agents never shows a stale "Copied".
  const [copied, setCopied] = useState("")
  useEffect(() => {
    if (!copied) return
    const timer = setTimeout(() => setCopied(""), 2000)
    return () => clearTimeout(timer)
  }, [copied])
  return <span className="pa-setup-cmd">
    <code>{command}</code>
    {typeof navigator !== "undefined" && navigator.clipboard && <button type="button" className="pa-setup-copy" aria-live="polite" onClick={() => {
      void navigator.clipboard.writeText(command).then(() => setCopied(command)).catch(() => setCopied(""))
    }}>{copied === command ? copiedLabel : copyLabel}</button>}
  </span>
}

export function SetupGuidanceActions({ guidance, w }: { guidance: SetupGuidance; w: Words }) {
  if (!guidance.command && !guidance.docUrl) return null
  return <span className="pa-setup-actions">
    {guidance.command && <CopyCommand command={guidance.command} copyLabel={w.setupCopyCommand} copiedLabel={w.setupCopiedCommand} />}
    {guidance.docUrl && guidance.docLabel && <a className="pa-setup-link" href={guidance.docUrl} target="_blank" rel="noreferrer">{guidance.docLabel}</a>}
  </span>
}

function PrereqRow({ item, w }: { item: PrereqChecklistItem; w: Words }) {
  return <li className="pa-prereq-row" data-tone={item.tone}>
    <span className="pa-prereq-dot" aria-hidden="true" />
    <div className="pa-prereq-content">
      <div className="pa-prereq-line">
        <strong>{item.label}</strong>
        <span>{item.detail}</span>
      </div>
      {item.tone !== "ready" && (item.command || item.docUrl) && <div className="pa-prereq-next">
        {item.command && <CopyCommand command={item.command} copyLabel={w.setupCopyCommand} copiedLabel={w.setupCopiedCommand} />}
        {item.docUrl && item.docLabel && <a className="pa-setup-link" href={item.docUrl} target="_blank" rel="noreferrer">{item.docLabel}</a>}
      </div>}
    </div>
  </li>
}

/**
 * Quiet local prerequisite check inside BotCreate. Renders nothing while the
 * selected agent is ready, checking, or cannot be probed — it appears only when
 * a confirmed local requirement is missing, outdated, or unsigned-in.
 */
export function BotPrerequisites({ source, agent, w }: { source: SourceClient | undefined; agent: W.ProjectAssistantAgent; w: Words }) {
  const active = !!source && source.canFirstRun?.() === true && !!source.firstRun
  const [revision, setRevision] = useState(0)
  const [sawIssueKey, setSawIssueKey] = useState("")
  const probeKey = active ? JSON.stringify([identityOf(source), revision]) : null
  const probe = useRead(probeKey, signal =>
    source!.firstRun!(signal, { includeAll: true }).then((result): W.ProjectAssistantFirstRun | null => result, () => null))
  const checking = active && (probe.status === "loading" || probe.reading)
  const readiness = probe.status === "ready" ? probe.data : null
  const assessment = assessAgentPrerequisites(readiness, agent, w)
  const scopeKey = `${source ? identityOf(source) : ""}:${agent}`
  const recheck = () => {
    setSawIssueKey(scopeKey)
    setRevision(n => n + 1)
  }
  // The person usually fixes a problem in a terminal; check again when they come back.
  const watchReturn = !!readiness && assessment.hasIssue && !assessment.unsupported && !checking
  useEffect(() => {
    if (!watchReturn) return
    const onFocus = () => recheck()
    window.addEventListener("focus", onFocus)
    return () => window.removeEventListener("focus", onFocus)
  })

  if (!active || !readiness) return null
  if (!assessment.hasIssue) {
    if (sawIssueKey !== scopeKey) return null
    return <div className="pa-prereq-panel pa-prereq-resolved" role="status">
      <span className="pa-prereq-dot" data-tone="ready" aria-hidden="true" />
      <span>{w.prereqAllReady.replace("{agent}", agentName(agent))}</span>
    </div>
  }

  if (assessment.unsupported) {
    return <section className="pa-prereq-panel" aria-label={w.prereqHeading.replace("{agent}", agentName(agent))}>
      <p className="pa-prereq-title">{w.setupPlatformUnsupported.replace("{agent}", agentName(agent))}</p>
    </section>
  }

  return <section className="pa-prereq-panel" aria-label={w.prereqHeading.replace("{agent}", agentName(agent))}>
    <p className="pa-prereq-title">{w.prereqHeading.replace("{agent}", agentName(agent))}</p>
    <ul className="pa-prereq-list">
      {assessment.items.map(item => <PrereqRow key={item.id} item={item} w={w} />)}
    </ul>
    <div className="pa-prereq-footer">
      <small>{w.prereqCreateStillAllowed}</small>
      <button type="button" className="pa-prereq-recheck" disabled={checking} aria-busy={checking || undefined} onClick={recheck}>
        {checking ? w.prereqChecking : w.leadCheckAgain}
      </button>
    </div>
  </section>
}

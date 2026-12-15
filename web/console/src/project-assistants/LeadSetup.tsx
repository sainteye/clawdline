import { useState } from "react"
import type { ProjectAssistantAgent, ProjectAssistantFirstRun, ProjectAssistantFirstRunAgent, ProjectAssistantPrerequisiteCheck } from "@clawdline/contract"
import { errorCode, type SourceClient } from "./client"
import { settingsSaveFailure } from "./BotSettings"
import { agentName } from "./fallback-settings"
import type { Words } from "./words"
import { identityOf, useRead } from "../reads/hooks.js"
import { CopyCommand } from "./BotPrerequisites"
import { assessAgentPrerequisites, MINIMUM_NODE_VERSION, SETUP_DOCS } from "./bot-setup-guidance"

type Probe = { source: SourceClient; revision: number; result: ProjectAssistantFirstRun | null }

export function useLeadSetup(source: SourceClient, eligible: boolean, agent?: ProjectAssistantAgent) {
  const active = eligible && source.canFirstRun?.() === true && !!source.firstRun
  const [revision, setRevision] = useState(0)
  const probe = useRead(active ? JSON.stringify([identityOf(source), revision]) : null, signal =>
    source.firstRun!(signal).then((result): ProjectAssistantFirstRun | null => result, () => null))
  const current: Probe | undefined = active && probe.status === "ready" ? { source, revision, result: probe.data ?? null } : undefined
  const rows = current?.result?.agents ?? []
  const selected = rows.find(row => row.agent === agent)
  const checking = active && !current
  // An inconclusive local probe must not hide a working existing account.
  const blocked = checking || (!!selected && selected.state !== "ready" && selected.state !== "unknown")
  return {
    node: current?.result?.node,
    rows, checking, blocked, show: active && (blocked || selected?.state === "unknown" || current?.result === null),
    check: () => setRevision(revision => revision + 1),
  }
}

function NodeNotice({ node, w }: { node?: ProjectAssistantPrerequisiteCheck; w: Words }) {
  const min = node?.minimum_version || MINIMUM_NODE_VERSION
  const detected = node?.detected_version || ""
  const detail = node?.status === "too_old" && detected
    ? w.prereqVersionTooOld.replace("{version}", detected).replace("{min}", min)
    : node?.status === "missing_npm"
      ? (detected ? w.prereqNodeMissingNpmVersion.replace("{version}", detected) : w.prereqNodeMissingNpm)
      : node?.status === "missing"
        ? w.prereqNodeMissingDetail.replace("{min}", min)
        : ""
  return <div className="pa-lead-step">
    {detail && <p><strong>Node.js &amp; npm</strong> — {detail}</p>}
    <a href={SETUP_DOCS.node} target="_blank" rel="noreferrer">{w.leadInstallNode}</a>
  </div>
}

function Step({ row, node, w, choose, choosing }: {
  row: ProjectAssistantFirstRunAgent; node?: ProjectAssistantPrerequisiteCheck; w: Words; choose: () => void; choosing: boolean
}) {
  const name = agentName(row.agent)
  if (row.state === "ready") {
    return <button type="button" onClick={choose} disabled={choosing}>{w.leadUseAgent.replace("{agent}", name)}</button>
  }
  const assessment = assessAgentPrerequisites({ agents: [row], node }, row.agent, w)
  const cli = assessment.items.find(item => item.id === "cli")
  const signIn = assessment.items.find(item => item.id === "sign_in")

  if (row.state === "needs_sign_in" || row.sign_in?.status === "needs_sign_in" && cli?.tone === "ready") {
    const command = signIn?.command ?? (row.agent === "codex" ? "codex login" : "claude auth login")
    return <div className="pa-lead-step">
      <p>{w.leadSignInAgent.replace("{agent}", name)}</p>
      <CopyCommand command={command} copyLabel={w.leadCopySignIn} copiedLabel={w.leadCopiedSignIn} />
    </div>
  }
  if (row.state === "needs_agent" || cli?.tone === "error") {
    return <div className="pa-lead-step">
      {cli && <p><strong>{cli.label}</strong> — {cli.detail}</p>}
      {cli?.command && <CopyCommand command={cli.command} copyLabel={w.setupCopyCommand} copiedLabel={w.setupCopiedCommand} />}
      {cli?.docUrl && <a href={cli.docUrl} target="_blank" rel="noreferrer">{w.leadInstallAgent.replace("{agent}", name)}</a>}
    </div>
  }
  if (row.state === "unknown") return <p>{w.leadUnknownAgent.replace("{agent}", name)}</p>
  return null
}

export function LeadSetup({ setup, w, choose }: {
  setup: ReturnType<typeof useLeadSetup>; w: Words; choose: (agent: ProjectAssistantAgent) => Promise<void>
}) {
  const [choosing, setChoosing] = useState(false)
  const [error, setError] = useState("")
  const chooseAgent = async (agent: ProjectAssistantAgent) => {
    setChoosing(true)
    setError("")
    try {
      await choose(agent)
    } catch (cause) {
      setError(errorCode(cause))
    } finally {
      setChoosing(false)
    }
  }
  const unsupported = setup.rows.length > 0 && setup.rows.every(row => row.state === "unsupported")
  const needsNode = setup.rows.some(row => row.state === "needs_node") ||
    setup.node?.status === "missing" || setup.node?.status === "missing_npm" || setup.node?.status === "too_old"
  return <div className="pa-held-send pa-lead-setup" aria-label={w.leadSetupTitle}>
    {setup.checking ? <p role="status">{w.leadChecking}</p> : unsupported ? <p>{w.leadUnsupported}</p> : <>
      <p>{setup.rows.length ? w.leadSetupTitle : w.leadCheckFailed}</p>
      {needsNode && <NodeNotice node={setup.node} w={w} />}
      {setup.rows.map(row => <Step key={row.agent} row={row} node={setup.node} w={w} choosing={choosing || error === "pa_outcome_unknown" || error === "pa_stale_generation"} choose={() => void chooseAgent(row.agent)}/>)}
      {error && <p role="alert">{settingsSaveFailure({code:error},w,w.leadSetupStale)}</p>}
      <button type="button" onClick={() => { setError(""); setup.check() }} disabled={choosing}>{w.leadCheckAgain}</button>
    </>}
  </div>
}

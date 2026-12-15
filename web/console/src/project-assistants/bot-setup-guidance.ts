import type * as W from "@clawdline/contract"
import { agentName } from "./fallback-settings.ts"

export const MINIMUM_NODE_VERSION = "22.0.0"
export const MINIMUM_CLAUDE_VERSION = "2.1.323"
export const MINIMUM_CODEX_VERSION = "0.166.0"

export const SETUP_DOCS = {
  node: "https://nodejs.org/en/download",
  claude: "https://code.claude.com/docs/en/setup",
  codex: "https://developers.openai.com/codex/cli/",
} as const

export interface SetupGuidance {
  message: string
  command?: string
  docUrl?: string
  docLabel?: string
}

export type PrereqTone = "ready" | "error" | "warn"

export interface PrereqChecklistItem {
  id: "node" | "cli" | "sign_in"
  label: string
  detail: string
  tone: PrereqTone
  command?: string
  docUrl?: string
  docLabel?: string
}

export interface AgentPrereqAssessment {
  hasIssue: boolean
  unsupported: boolean
  items: PrereqChecklistItem[]
}

function fmt(template: string | undefined, vars: Record<string, string>): string {
  if (!template) return ""
  let out = template
  for (const [k, v] of Object.entries(vars)) out = out.replaceAll(`{${k}}`, v)
  return out
}

function cliLabel(agent: W.ProjectAssistantAgent | undefined): string {
  if (agent === "claude") return "Claude Code"
  if (agent === "codex") return "Codex"
  if (agent === "antigravity") return "Antigravity CLI"
  if (agent === "grok") return "Grok Build"
  return agent ? agentName(agent) : "CLI"
}

function cliMinVersion(agent: W.ProjectAssistantAgent | undefined): string {
  if (agent === "claude") return MINIMUM_CLAUDE_VERSION
  if (agent === "codex") return MINIMUM_CODEX_VERSION
  return ""
}

function cliDocUrl(agent: W.ProjectAssistantAgent | undefined): string | undefined {
  if (agent === "claude") return SETUP_DOCS.claude
  if (agent === "codex") return SETUP_DOCS.codex
  return undefined
}

function cliInstallCommand(agent: W.ProjectAssistantAgent | undefined): string | undefined {
  if (agent === "claude") return "curl -fsSL https://claude.ai/install.sh | bash"
  if (agent === "codex") return "npm install -g @openai/codex"
  return undefined
}

function cliUpdateCommand(agent: W.ProjectAssistantAgent | undefined): string | undefined {
  if (agent === "claude") return "claude update"
  if (agent === "codex") return "npm install -g @openai/codex@latest"
  return undefined
}

function signInCommand(agent: W.ProjectAssistantAgent | undefined): string | undefined {
  if (agent === "claude") return "claude auth login"
  if (agent === "codex") return "codex login"
  return undefined
}

/**
 * Turns a runtime setup/version refusal into a concrete, single-cause sentence
 * with the next step (copyable command and/or official guide link).
 */
export function setupFailureGuidance(
  { agent, code, field, w }: { agent?: W.ProjectAssistantAgent; code?: string; field?: string; w: Record<string, string> },
): SetupGuidance | undefined {
  const name = agent ? agentName(agent) : ""
  const cli = cliLabel(agent)
  const minCli = cliMinVersion(agent)
  switch (field) {
    case "gemini_cli":
      if (code === "provider_version_unsupported") return { message: w.setupGeminiTooOld }
      if (!code || code === "adapter_not_found" || code === "cli_not_installed") return { message: w.geminiInstall }
      return undefined
    case "gemini_login":
      return { message: w.geminiLogin }
    case "gemini_settings":
      return { message: w.geminiSettings }
    case "grok_cli":
      if (code === "provider_version_unsupported") return { message: w.setupGrokTooOld }
      if (!code || code === "adapter_not_found" || code === "cli_not_installed") return { message: w.grokInstall }
      return undefined
    case "grok_login":
    case "grok_auth_mode_unsupported":
      return { message: w.grokLogin }
    case "grok_account_restricted":
      return { message: w.grokAccountRestricted }
    case "native_node":
      return {
        message: fmt(w.setupNodeMissing, { min: MINIMUM_NODE_VERSION }),
        docUrl: SETUP_DOCS.node,
        docLabel: w.setupOpenNodeGuide,
      }
    case "native_node_version":
      return {
        message: fmt(w.setupNodeTooOld, { min: MINIMUM_NODE_VERSION }),
        docUrl: SETUP_DOCS.node,
        docLabel: w.setupOpenNodeGuide,
      }
    case "native_cli":
      return {
        message: minCli
          ? fmt(w.setupCliMissingForAgent, { cli, min: minCli })
          : w.setup_cli_not_installed,
        command: cliInstallCommand(agent),
        docUrl: cliDocUrl(agent),
        docLabel: cliDocUrl(agent) ? fmt(w.setupOpenAgentGuide, { cli }) : undefined,
      }
    case "native_cli_version":
      return {
        message: minCli
          ? fmt(w.setupCliTooOldForAgent, { cli, min: minCli })
          : w.setup_version_unsupported,
        command: cliUpdateCommand(agent),
        docUrl: cliDocUrl(agent),
        docLabel: cliDocUrl(agent) ? fmt(w.setupOpenAgentGuide, { cli }) : undefined,
      }
    case "native_adapter_install":
    case "native_adapter_install_timeout":
      return { message: fmt(w.setupAdapterInstallFailed, { agent: name || cli }) }
    case "native_platform":
      return { message: fmt(w.setupPlatformUnsupported, { agent: name || cli }) }
  }
  if (code === "cli_not_installed") {
    if (agent === "claude" || agent === "codex") {
      return {
        message: fmt(w.setupAgentMissingFallback, { cli, min: minCli, nodeMin: MINIMUM_NODE_VERSION }),
        command: cliInstallCommand(agent),
        docUrl: cliDocUrl(agent),
        docLabel: fmt(w.setupOpenAgentGuide, { cli }),
      }
    }
    return { message: w.setup_cli_not_installed }
  }
  if (code === "provider_version_unsupported") {
    if (agent === "claude" || agent === "codex") {
      return {
        message: fmt(w.setupAgentVersionFallback, { cli, min: minCli, nodeMin: MINIMUM_NODE_VERSION }),
        command: cliUpdateCommand(agent),
        docUrl: cliDocUrl(agent),
        docLabel: fmt(w.setupOpenAgentGuide, { cli }),
      }
    }
    return { message: w.setup_version_unsupported }
  }
  return undefined
}

function buildNodeItem(check: W.ProjectAssistantPrerequisiteCheck | undefined, legacyNeedsNode: boolean, w: Record<string, string>): PrereqChecklistItem {
  const min = check?.minimum_version || MINIMUM_NODE_VERSION
  const detected = check?.detected_version || ""
  const status = check?.status ?? (legacyNeedsNode ? "missing" : "ready")
  switch (status) {
    case "ready":
      return {
        id: "node",
        label: "Node.js & npm",
        detail: detected ? fmt(w.prereqVersionReady, { version: detected, min }) : w.prereqReady,
        tone: "ready",
      }
    case "too_old":
      return {
        id: "node",
        label: "Node.js & npm",
        detail: detected ? fmt(w.prereqVersionTooOld, { version: detected, min }) : fmt(w.prereqTooOldNoVersion, { min }),
        tone: "error",
        docUrl: SETUP_DOCS.node,
        docLabel: w.setupOpenNodeGuide,
      }
    case "missing_npm":
      return {
        id: "node",
        label: "Node.js & npm",
        detail: detected ? fmt(w.prereqNodeMissingNpmVersion, { version: detected }) : w.prereqNodeMissingNpm,
        tone: "error",
        docUrl: SETUP_DOCS.node,
        docLabel: w.setupOpenNodeGuide,
      }
    case "missing":
      return {
        id: "node",
        label: "Node.js & npm",
        detail: fmt(w.prereqNodeMissingDetail, { min }),
        tone: "error",
        docUrl: SETUP_DOCS.node,
        docLabel: w.setupOpenNodeGuide,
      }
    case "unsupported":
      return { id: "node", label: "Node.js & npm", detail: w.prereqUnsupported, tone: "error" }
    default:
      return { id: "node", label: "Node.js & npm", detail: w.prereqUnknown, tone: "warn" }
  }
}

function buildCliItem(
  agent: W.ProjectAssistantAgent,
  check: W.ProjectAssistantPrerequisiteCheck | undefined,
  legacyState: W.ProjectAssistantFirstRunState,
  w: Record<string, string>,
): PrereqChecklistItem {
  const label = cliLabel(agent)
  const min = check?.minimum_version || cliMinVersion(agent)
  const detected = check?.detected_version || ""
  const status: W.ProjectAssistantPrerequisiteStatus = check?.status ?? (
    legacyState === "needs_agent" ? "missing"
      : legacyState === "unsupported" ? "unsupported"
        : legacyState === "ready" || legacyState === "needs_sign_in" ? "ready"
          : "unknown"
  )
  const docUrl = cliDocUrl(agent)
  const docLabel = docUrl ? fmt(w.setupOpenAgentGuide, { cli: label }) : undefined
  switch (status) {
    case "ready":
      return {
        id: "cli",
        label,
        detail: detected
          ? (min ? fmt(w.prereqVersionReady, { version: detected, min }) : fmt(w.prereqInstalledVersion, { version: detected }))
          : w.prereqReady,
        tone: "ready",
      }
    case "too_old":
      return {
        id: "cli",
        label,
        detail: detected && min
          ? fmt(w.prereqVersionTooOld, { version: detected, min })
          : detected
            ? fmt(w.prereqIncompatibleVersion, { version: detected })
            : min
              ? fmt(w.prereqTooOldNoVersion, { min })
              : w.prereqIncompatible,
        tone: "error",
        command: cliUpdateCommand(agent),
        docUrl,
        docLabel,
      }
    case "missing":
      return {
        id: "cli",
        label,
        detail: min ? fmt(w.prereqMissingWithMin, { min }) : w.prereqMissing,
        tone: "error",
        command: cliInstallCommand(agent),
        docUrl,
        docLabel,
      }
    case "unsupported":
      return { id: "cli", label, detail: w.prereqUnsupported, tone: "error" }
    default:
      return { id: "cli", label, detail: w.prereqUnknown, tone: "warn" }
  }
}

function buildSignInItem(
  agent: W.ProjectAssistantAgent,
  check: W.ProjectAssistantPrerequisiteCheck | undefined,
  legacyState: W.ProjectAssistantFirstRunState,
  w: Record<string, string>,
): PrereqChecklistItem | undefined {
  const cmd = signInCommand(agent)
  const status = check?.status ?? (
    legacyState === "ready" ? "ready"
      : legacyState === "needs_sign_in" ? "needs_sign_in"
        : undefined
  )
  if (!status || !cmd) return undefined
  const label = w.prereqSignInLabel
  if (status === "ready") return { id: "sign_in", label, detail: w.prereqSignedIn, tone: "ready" }
  if (status === "needs_sign_in") return { id: "sign_in", label, detail: w.prereqNeedsSignIn, tone: "warn", command: cmd }
  return { id: "sign_in", label, detail: w.prereqSignInUnknown, tone: "warn", command: cmd }
}

/**
 * Evaluates local prerequisites for one agent. When everything is ready (or
 * inconclusive without a confirmed problem), `hasIssue` stays false so normal
 * flows remain uncluttered.
 */
export function assessAgentPrerequisites(
  readiness: W.ProjectAssistantFirstRun | null | undefined,
  agent: W.ProjectAssistantAgent,
  w: Record<string, string>,
): AgentPrereqAssessment {
  const row = readiness?.agents.find(item => item.agent === agent)
  if (!row) return { hasIssue: false, unsupported: false, items: [] }
  const requiresNode = row.requires_node ?? (agent === "claude" || agent === "codex")
  const items: PrereqChecklistItem[] = []
  if (requiresNode) {
    items.push(buildNodeItem(readiness?.node, row.state === "needs_node", w))
  }
  items.push(buildCliItem(agent, row.cli, row.state, w))
  const signIn = buildSignInItem(agent, row.sign_in, row.state, w)
  if (signIn) items.push(signIn)

  const unsupported = row.state === "unsupported" || row.cli?.status === "unsupported"
  const confirmedProblem = items.some(item => item.tone === "error") ||
    row.sign_in?.status === "needs_sign_in" ||
    row.state === "needs_node" || row.state === "needs_agent" || row.state === "needs_sign_in" || unsupported
  return { hasIssue: confirmedProblem, unsupported, items }
}

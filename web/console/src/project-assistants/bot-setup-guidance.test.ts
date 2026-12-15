import { test } from "node:test"
import assert from "node:assert/strict"
import type * as W from "@clawdline/contract"
import { assessAgentPrerequisites, setupFailureGuidance } from "./bot-setup-guidance.ts"
import { words } from "./words.ts"

const zh = words("zh-Hant")
const en = words("en")

test("setupFailureGuidance names the exact failing component and gives the next step", () => {
  const nodeOld = setupFailureGuidance({ agent: "claude", code: "provider_version_unsupported", field: "native_node_version", w: zh })
  assert.ok(nodeOld?.message.includes("Node.js"))
  assert.ok(nodeOld?.message.includes("22.0.0"))
  assert.equal(nodeOld?.docUrl, "https://nodejs.org/en/download")

  const claudeOld = setupFailureGuidance({ agent: "claude", code: "provider_version_unsupported", field: "native_cli_version", w: zh })
  assert.ok(claudeOld?.message.includes("Claude Code"))
  assert.ok(!claudeOld?.message.includes("Codex"))
  assert.equal(claudeOld?.command, "claude update")

  const codexMissing = setupFailureGuidance({ agent: "codex", code: "cli_not_installed", field: "native_cli", w: en })
  assert.ok(codexMissing?.message.includes("Codex"))
  assert.ok(!codexMissing?.message.includes("Claude"))
  assert.equal(codexMissing?.command, "npm install -g @openai/codex")

  const codexOld = setupFailureGuidance({ agent: "codex", code: "provider_version_unsupported", field: "native_cli_version", w: en })
  assert.equal(codexOld?.command, "npm install -g @openai/codex@latest")

  const fallbackClaude = setupFailureGuidance({ agent: "claude", code: "provider_version_unsupported", w: zh })
  assert.ok(fallbackClaude?.message.includes("Claude Code"))
  assert.ok(!fallbackClaude?.message.includes("Codex"))
})

test("assessAgentPrerequisites stays quiet when everything is ready and lists exact versions when something fails", () => {
  const allGood: W.ProjectAssistantFirstRun = {
    node: { status: "ready", detected_version: "22.14.0", minimum_version: "22.0.0" },
    agents: [
      {
        agent: "claude",
        state: "ready",
        requires_node: true,
        cli: { status: "ready", detected_version: "2.1.330", minimum_version: "2.1.323" },
        sign_in: { status: "ready" },
      },
    ],
  }
  const clean = assessAgentPrerequisites(allGood, "claude", zh)
  assert.equal(clean.hasIssue, false)

  const mixedFailure: W.ProjectAssistantFirstRun = {
    node: { status: "too_old", detected_version: "20.11.0", minimum_version: "22.0.0" },
    agents: [
      {
        agent: "claude",
        state: "needs_node",
        requires_node: true,
        cli: { status: "ready", detected_version: "2.1.330", minimum_version: "2.1.323" },
        sign_in: { status: "needs_sign_in" },
      },
      {
        agent: "codex",
        state: "needs_node",
        requires_node: true,
        cli: { status: "too_old", detected_version: "0.160.0", minimum_version: "0.166.0" },
      },
      {
        agent: "antigravity",
        state: "ready",
        requires_node: false,
        cli: { status: "ready", detected_version: "1.9.0" },
      },
    ],
  }

  const claude = assessAgentPrerequisites(mixedFailure, "claude", zh)
  assert.equal(claude.hasIssue, true)
  assert.equal(claude.items.length, 3)
  assert.equal(claude.items[0].tone, "error")
  assert.ok(claude.items[0].detail.includes("20.11.0"))
  assert.ok(claude.items[0].detail.includes("22.0.0"))
  assert.equal(claude.items[1].tone, "ready")
  assert.ok(claude.items[1].detail.includes("2.1.330"))
  assert.equal(claude.items[2].tone, "warn")
  assert.equal(claude.items[2].command, "claude auth login")

  const codex = assessAgentPrerequisites(mixedFailure, "codex", zh)
  assert.equal(codex.hasIssue, true)
  assert.equal(codex.items[1].tone, "error")
  assert.ok(codex.items[1].detail.includes("0.160.0"))
  assert.equal(codex.items[1].command, "npm install -g @openai/codex@latest")

  // Antigravity does not require Node, so old Node must not flag it.
  const gemini = assessAgentPrerequisites(mixedFailure, "antigravity", zh)
  assert.equal(gemini.hasIssue, false)
})

test("assessAgentPrerequisites handles older daemons that omit structured check fields", () => {
  const legacy: W.ProjectAssistantFirstRun = {
    agents: [
      { agent: "claude", state: "needs_agent" },
      { agent: "codex", state: "needs_sign_in" },
    ],
  }
  const claude = assessAgentPrerequisites(legacy, "claude", en)
  assert.equal(claude.hasIssue, true)
  assert.equal(claude.items.find(i => i.id === "cli")?.command, "curl -fsSL https://claude.ai/install.sh | bash")

  const codex = assessAgentPrerequisites(legacy, "codex", en)
  assert.equal(codex.hasIssue, true)
  assert.equal(codex.items.find(i => i.id === "sign_in")?.command, "codex login")
})

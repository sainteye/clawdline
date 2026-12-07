// The command sheet's transport seam. The original `input/command.js` binds
// DOM before React has drawn it, so session/Command.tsx follows that module
// while this file keeps the copied request and spinner vocabulary.
import type { AssistantSkill, IntentResult, SessionTitleReply } from "@clawdline/contract"
import catalog from "../legacy/native-commands.json" with { type: "json" }
import { sessionRoutes } from "@clawdline/core"
import { makeJSONFetch } from "@clawdline/core/refusal"
import { T } from "../legacy/js/core/i18n.js"
import {
  commandSpin,
  drawSpinner,
  setCommandSpin as setCommandSpinOriginal,
  spinPhase,
} from "../legacy/js/core/pixels.js"
import { uuid } from "../legacy/js/core/util.js"

const jsonFetch = makeJSONFetch({
  words: {
    offline: (T as Record<string, string>).webOffline,
    requestFailed: (T as Record<string, string>).webRequestFailed,
    notJSON: (T as Record<string, string>).webNotJSON,
  },
  refusalFields: [
    { source: "app", target: "app", type: "string" },
    { source: "reason", target: "reason", type: "string" },
  ],
})

export function planIntent(text: string): Promise<IntentResult> {
  return jsonFetch<IntentResult>("/v1/intents", {
    method: "POST",
    headers: { "Content-Type": "application/json", "Idempotency-Key": uuid() },
    body: JSON.stringify({ text }),
  })
}

/** One confirmed, receipted naming turn. The daemon saves the answer before replying. */
export function smartTitle(id: string, request: string): Promise<SessionTitleReply> {
  return jsonFetch<SessionTitleReply>(sessionRoutes.smartTitle(id), {
    method: "POST",
    headers: { "Content-Type": "application/json", "Idempotency-Key": request },
    body: "{}",
  })
}

export function setCommandSpinner(canvas: HTMLCanvasElement | null): void {
  setCommandSpinOriginal(canvas)
  if (canvas) drawSpinner(commandSpin, spinPhase)
}

/* The command menu's catalog: native commands plus the assistant's own skills. */

type Definition = { name: string; description: string; descriptionZhHant: string; aliases: string[] }
export type MenuCommand = AssistantSkill & { descriptionZhHant?: string; aliases?: string[] }

export function nativeDefinitions(assistant: string | undefined): readonly Definition[] {
  return assistant === "claude" || assistant === "codex" ? catalog[assistant].commands : []
}

/** Explicit invocations distinguish Codex's /commands, /prompts:name and $skills. */
export function commandInvocation(command: AssistantSkill, assistant: string | undefined): string {
  return command.invocation || (assistant === "codex" ? "$" : "/") + command.name
}

/** Custom commands replace a same-named native command; Codex skills stay separate. */
export function commandCatalog(assistant: string | undefined, skills: readonly AssistantSkill[]): MenuCommand[] {
  const effective = new Map<string, MenuCommand>()
  for (const definition of nativeDefinitions(assistant)) {
    effective.set("/" + definition.name, { ...definition, source: "system", invocation: "/" + definition.name })
  }
  for (const skill of skills) effective.set(commandInvocation(skill, assistant), skill)
  return [...effective.values()]
}

export function commandDescription(command: MenuCommand, language: string | undefined): string {
  return language === "zh-Hant" && command.descriptionZhHant ? command.descriptionZhHant : command.description
}

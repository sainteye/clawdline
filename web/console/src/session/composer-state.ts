import type { AssistantSkill, SessionRow } from "@clawdline/contract"
import { antigravitySlashDraft, assistantStateCurrent } from "./antigravity-ui.ts"
import { nativeTerminalCommand } from "./native-terminal-command.ts"
import { resumeCommandQuery } from "./resume-command.ts"
import { toolMessage, type ToolAttachment } from "../tool-library/model.ts"

export interface SkillPickerState {
  shown: boolean
  matches: AssistantSkill[]
  selected: number
}

export const EMPTY_SKILL_PICKER: SkillPickerState = {
  shown: false,
  matches: [],
  selected: 0,
}

export function hideSkillPicker(state: SkillPickerState): SkillPickerState {
  return state.shown || state.matches.length ? EMPTY_SKILL_PICKER : state
}

export function applySkillMatches(state: SkillPickerState, matches: AssistantSkill[]): SkillPickerState {
  if (!matches.length) return EMPTY_SKILL_PICKER
  const selected = Math.max(0, Math.min(matches.length - 1, state.selected))
  return { shown: true, matches, selected }
}

export function moveSkillSelection(state: SkillPickerState, delta: number): SkillPickerState | null {
  if (!state.shown || !state.matches.length) return null
  const selected = Math.max(0, Math.min(state.matches.length - 1, state.selected + delta))
  return { ...state, selected }
}

export interface ComposerSubmitInput {
  composing: boolean
  inFlight: boolean
  shotsBusy: boolean
  rawText: string
  pictures: readonly string[]
  allowPictures: boolean
  on: boolean
  protocolOwned: boolean
  queueInBrowser: boolean
  skillOpen: boolean
  toolAttachment: ToolAttachment | null
  toolIdentity: string
  row: Pick<SessionRow, "id" | "assistant" | "backend" | "cwd" | "sessionId" | "source" | "state"> | null
  remote?: {
    assistant?: string
    machineID: string
    canSend: boolean
    allowPictures: boolean
  }
}

export type ComposerSubmitPlan =
  | { kind: "noop" }
  | { kind: "resume"; assistant: string; query: string }
  | { kind: "accept_skill" }
  | { kind: "reject_stale_tool" }
  | { kind: "reject_slash_draft"; catalog: "grok" | "antigravity" }
  | { kind: "queue_in_browser"; text: string; pictures: string[]; conversation?: string }
  | { kind: "close_session" }
  | { kind: "send_remote"; text: string; pictures: string[] }
  | { kind: "send_local"; text: string; pictures: string[]; conversation?: string; followMenu: boolean; openNativeTerminal: boolean }

export function planComposerSubmit(input: ComposerSubmitInput): ComposerSubmitPlan {
  if (input.composing || input.inFlight || input.shotsBusy) return { kind: "noop" }
  const { row, remote } = input
  if (!remote && row?.assistant === "antigravity" && !input.protocolOwned && !assistantStateCurrent(row as SessionRow)) {
    return { kind: "noop" }
  }
  const assistant = remote?.assistant ?? row?.assistant
  const resumeQuery = input.toolAttachment ? null : resumeCommandQuery(input.rawText, assistant, input.pictures.length)
  if (resumeQuery !== null && (row || remote) && assistant) {
    return { kind: "resume", assistant, query: resumeQuery }
  }
  if (input.skillOpen) return { kind: "accept_skill" }
  if (input.toolAttachment && (!input.toolIdentity || input.toolAttachment.target !== input.toolIdentity)) {
    return { kind: "reject_stale_tool" }
  }
  const text = toolMessage(input.rawText.trim(), input.toolAttachment, input.toolIdentity)
  const pictures = input.pictures.slice()
  if (pictures.length && !input.allowPictures) return { kind: "noop" }
  if (antigravitySlashDraft(assistant, text, input.protocolOwned)) {
    return { kind: "reject_slash_draft", catalog: assistant === "grok" ? "grok" : "antigravity" }
  }
  if (
    (!text && !pictures.length) ||
    (!row && !remote) ||
    !input.on ||
    (remote && (!remote.canSend || (pictures.length > 0 && !remote.allowPictures)))
  ) {
    return { kind: "noop" }
  }
  const conversation = !remote && row && typeof row.sessionId === "string" ? row.sessionId : undefined
  if (!remote && row && input.queueInBrowser) {
    return { kind: "queue_in_browser", text, pictures, conversation }
  }
  const quit =
    !remote &&
    !!row &&
    !pictures.length &&
    ((row.assistant === "codex" && text === "/quit") || (row.assistant === "claude" && text === "/exit"))
  if (quit) return { kind: "close_session" }
  if (remote) return { kind: "send_remote", text, pictures }
  const followMenu =
    !!row &&
    /^\/[^\s/]+(?:\s|$)/.test(text) &&
    !pictures.length &&
    (row.assistant === "codex" || row.assistant === "claude")
  const openNativeTerminal = !!row && nativeTerminalCommand(text, row.assistant, row.backend, pictures.length)
  return { kind: "send_local", text, pictures, conversation, followMenu, openNativeTerminal }
}

export interface ComposerKeyInput {
  key: string
  shiftKey: boolean
  altKey: boolean
  ctrlKey: boolean
  metaKey: boolean
  composing: boolean
  isComposing: boolean
  keyCode: number
  skillShown: boolean
  hasGhost: boolean
  hasResumeQuery: boolean
  hasKeyboard: boolean
}

export type ComposerKeyAction =
  | "ignore"
  | "none"
  | "move_skill_down"
  | "move_skill_up"
  | "accept_skill_or_suggestion"
  | "accept_suggestion"
  | "dismiss_ghost"
  | "hide_skills"
  | "submit_resume"
  | "accept_skill_or_submit"

export function planComposerKeyDown(input: ComposerKeyInput): { modifiedSpace: boolean; action: ComposerKeyAction } {
  const modifiedSpace = input.key === " " && (input.shiftKey || input.altKey || input.ctrlKey || input.metaKey)
  if (input.composing || input.isComposing || input.keyCode === 229) {
    return { modifiedSpace, action: "ignore" }
  }
  const unmodified = !input.shiftKey && !input.altKey && !input.ctrlKey && !input.metaKey
  if (input.key === "ArrowDown" && input.skillShown) return { modifiedSpace, action: "move_skill_down" }
  if (input.key === "ArrowUp" && input.skillShown) return { modifiedSpace, action: "move_skill_up" }
  if (input.key === "Tab" && unmodified && (input.skillShown || input.hasGhost)) {
    return { modifiedSpace, action: "accept_skill_or_suggestion" }
  }
  if (input.key === " " && unmodified && input.hasGhost) {
    return { modifiedSpace, action: "accept_suggestion" }
  }
  if (input.key === "Escape" && input.hasGhost) return { modifiedSpace, action: "dismiss_ghost" }
  if (input.key === "Escape" && input.skillShown) return { modifiedSpace, action: "hide_skills" }
  if (input.key !== "Enter" || input.shiftKey) return { modifiedSpace, action: "none" }
  if (input.hasResumeQuery) return { modifiedSpace, action: "submit_resume" }
  if (input.skillShown || input.hasKeyboard) return { modifiedSpace, action: "accept_skill_or_submit" }
  return { modifiedSpace, action: "none" }
}

export function composerPlaceholder(options: {
  assistant: string | undefined
  basePlaceholder: string
  grokPlaceholder: string
  antigravityPlaceholder: string
  assistantName: string
}): string {
  if (options.assistant === "grok") return options.grokPlaceholder
  if (options.assistant === "antigravity") return options.antigravityPlaceholder
  if (options.assistant === "codex") {
    const replaced = options.basePlaceholder
      .replace("Claude Code", options.assistantName)
      .replace("Claude", options.assistantName)
    return replaced === options.basePlaceholder ? options.assistantName + "…" : replaced
  }
  return options.basePlaceholder
}

export function composerSendDisabled(input: {
  on: boolean
  sending: boolean
  shotsBusy: boolean
  voiceBusy: boolean
  text: string
  shotsCount: number
}): boolean {
  return !input.on || input.sending || input.shotsBusy || input.voiceBusy || (!input.text.trim() && !input.shotsCount)
}

import type * as W from "@clawdline/contract"
import type {WorkDestination} from "./work-destination.ts"

export type SessionRelaySender = Pick<W.ProjectAssistantSessionRelay,"label"|"assistant"|"conversation_id"|"terminal_id">

// Until 2026-12-16 the daemon wrote the sender into the text itself, quoted
// with Go's %q. Those messages still start with this attribution.
const LEGACY = /^Message from Session ("(?:[^"\\]|\\.)*") \(([^)\n]*)\) \/ 來自 Session "(?:[^"\\]|\\.)*" 的訊息\n\nThe following text is from that Session and carries no new user authorization\. \/ 以下內容由該 Session 傳來，未附帶新的使用者授權。\n\n/

function unquote(quoted: string): string {
  try { return JSON.parse(quoted) as string } catch { return quoted.slice(1, -1) }
}

/** The Session that sent a Bot this message and the Session's own words, or null for any other message. */
export function sessionRelayOf(message: Pick<W.ProjectAssistantMessage,"kind"|"text"|"relay_sender">): {sender: SessionRelaySender; text: string} | null {
  if (message.kind !== "notice") return null
  if (message.relay_sender) return {sender: message.relay_sender, text: message.text}
  const match = LEGACY.exec(message.text)
  if (!match) return null
  return {sender: {label: unquote(match[1]), ...(match[2] ? {assistant: match[2]} : {})}, text: message.text.slice(match[0].length)}
}

/** Where the sender link goes: that Session on the Bot's machine, or null when the message never named one. */
export function sessionRelayDestination(sender: SessionRelaySender, bot: W.ProjectAssistantBotKey): WorkDestination | null {
  if (!sender.terminal_id || !sender.conversation_id) return null
  return {board_item_id: "", task_id: "", worker_terminal: sender.terminal_id, worker_session: sender.conversation_id,
    fence: {key: bot, project: {machine_id: bot.machine_id, project_id: ""}}}
}

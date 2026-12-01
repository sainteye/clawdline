import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import type { Words } from "./words"
import { SHELL_WINDOW_BYTES, type ShellAnswer } from "../session/background.ts"

/** How often a Bot's chat reads its commands again while its turn runs. */
export const BOT_COMMANDS_BEAT_MS = 5000

/** A Bot command as the Session's Shell panel reads a shell. */
export function commandShell(c: W.ProjectAssistantBackgroundCommand): W.SessionShell {
  return { id: c.id, at: c.at, command: c.command, what: c.what, doing: c.doing, started_at: c.started_at }
}

/** How an ended command ended: its exit code, or stopped without one. */
export function commandEnding(c: W.ProjectAssistantBackgroundCommand, w: Words): string {
  if (c.stopped) return w.backgroundStopped
  return w.commandExited.replace("{code}", String(c.exit_code ?? 0))
}

/** One read of a command's output, in the Shell panel's shape. A command
 *  the Bot no longer lists is the ordinary end of watching it (not_found). */
export async function readCommand(source: SourceClient, key: W.ProjectAssistantBotKey, id: string, w: Words, signal: AbortSignal): Promise<ShellAnswer> {
  let got: W.ProjectAssistantBackgroundCommandsResponse
  try {
    got = await source.commandOutput!(key, id, SHELL_WINDOW_BYTES, signal)
  } catch (error) {
    const code = (error as { error?: { code?: string } } | null)?.error?.code
    if (code === "pa_not_found") throw Object.assign(new Error(code), { code: "not_found" })
    throw error
  }
  const out = got.output
  if (!out) throw Object.assign(new Error("pa_not_found"), { code: "not_found" })
  return { shell: commandShell(out.command), text: out.text, signature: out.signature, ended: out.ended, truncated: out.truncated,
    endedWord: out.ended ? commandEnding(out.command, w) : undefined }
}

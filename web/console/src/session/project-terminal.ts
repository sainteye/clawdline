import type { SessionRow } from "@clawdline/contract"
import { nextWord } from "../next-strings.js"
import { toast, toastFailure } from "../overlays/toast.js"
import { readProjectPlaces } from "../pages/work/api.js"
import { hostedConsole, openTerminal, TerminalRequestError } from "../pages/terminal/api.js"
import { firstSize } from "../pages/terminal/TerminalProjectList.js"
import { openNewTerminal, openTerminalPage } from "../pages/terminal/navigate.js"
import { terminalRefusalWords } from "../pages/terminal/words.js"

/** A new terminal in the project this Session works in, on this machine or over Cloud. */
export async function openProjectTerminal(row: SessionRow, project: string): Promise<void> {
  const places = (await readProjectPlaces()).places
  const cwd = row.cwd ?? ""
  const resolved = project && places.find((place) => place.id === project || place.path === project)
  const candidates = places.filter((place) => !!cwd && !!place.path &&
    (cwd === place.path || cwd.startsWith(place.path.replace(/\/$/, "") + "/")))
  const chosen = resolved || candidates.sort((a, b) => b.path.length - a.path.length)[0]
  if (!chosen) throw new Error(nextWord("terminalProjectUnknown"))
  if (hostedConsole()) {
    openNewTerminal(chosen.id)
  } else {
    const size = firstSize()
    const made = await openTerminal(chosen.id, size.cols, size.rows)
    openTerminalPage(chosen.id, made.id)
  }
}

export function toastTerminalFailure(error: unknown): void {
  if (error instanceof TerminalRequestError) toastFailure(error, terminalRefusalWords(error.code))
  else toast(nextWord("terminalOpenFailed", { why: error instanceof Error ? error.message : String(error) }), true)
}

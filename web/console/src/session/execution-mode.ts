import type { SessionRow } from "@clawdline/contract"
import { catalogWord } from "../catalog.ts"
import { parseExecutionMode, type ExecutionMode } from "./execution-mode-parse.ts"

export { executionModeBlocksInput, parseExecutionMode, resolveProjectedExecutionMode, type ExecutionMode } from "./execution-mode-parse.ts"

export function executionModeShortLabel(mode: ExecutionMode | string | undefined): string {
  switch (parseExecutionMode(mode)) {
    case "codex_review":
      return catalogWord("session", "executionModeCodexReviewShort")
    case "codex_exec":
      return catalogWord("session", "executionModeCodexExecShort")
    case "claude_print":
      return catalogWord("session", "executionModeClaudePrintShort")
    default:
      return ""
  }
}

export function executionModeDetailLabel(mode: ExecutionMode | string | undefined): string {
  switch (parseExecutionMode(mode)) {
    case "codex_review":
      return catalogWord("session", "executionModeCodexReviewDetail")
    case "codex_exec":
      return catalogWord("session", "executionModeCodexExecDetail")
    case "claude_print":
      return catalogWord("session", "executionModeClaudePrintDetail")
    default:
      return ""
  }
}

export function executionModeReadOnlyNote(
  remote: boolean,
  row: Pick<SessionRow, "execution_mode"> | null | undefined,
  remoteControl: boolean,
  remoteCopy: string,
): string {
  if (!remote && parseExecutionMode(row?.execution_mode)) return catalogWord("session", "executionModeReadOnly")
  return remoteControl ? remoteCopy : ""
}

export function pushDetailExecutionMode(sub: string[], row: Pick<SessionRow, "execution_mode">): boolean {
  const label = executionModeDetailLabel(row.execution_mode)
  if (label) sub.push(label)
  return !!label
}

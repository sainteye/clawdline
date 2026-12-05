import type { SessionExecutionMode, SessionRow } from "@clawdline/contract"

export type ExecutionMode = SessionExecutionMode

export function parseExecutionMode(value: unknown): ExecutionMode | undefined {
  return value === "codex_review" || value === "codex_exec" || value === "claude_print" ? value : undefined
}

export function executionModeBlocksInput(blockedCode: string, row: Pick<SessionRow, "execution_mode"> | null | undefined): boolean {
  return !!blockedCode || !!parseExecutionMode(row?.execution_mode)
}

export function resolveProjectedExecutionMode(
  signedRow: boolean,
  dataMode: unknown,
  projectedMode: ExecutionMode | undefined,
  displayMode: ExecutionMode | undefined,
): ExecutionMode | undefined {
  return parseExecutionMode(signedRow ? dataMode : projectedMode) ?? displayMode
}

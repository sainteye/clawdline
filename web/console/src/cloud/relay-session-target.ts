import type { SessionDestination } from "./all-machine-sessions.ts"
import { SESSION_INVENTORY_ID } from "./client-identity.ts"
import type { CloudReadClient } from "./cloud-client-contract.ts"
import { AbandonedRead, PASS_SETTLE_MS, STATUS_MARKER_FRESH_S, sameExecution,
  statusEnvelope, waitForRelay } from "./relay-read-helpers.ts"
import type { RelayReaderOptions } from "./relay-reader.ts"
import { SESSION_GENERATION } from "./status-client-protocol.ts"

interface SessionTargetHost {
  machine: string
  now(): number
  options: Pick<RelayReaderOptions, "fleetTarget" | "fleetPresentation" | "resolveSession">
  current(): CloudReadClient | null
  connected(): CloudReadClient
  disagrees(condition: string, pass: unknown): void
}

const DISPLAY_FALLBACK = new Set(["no_marker", "no_row", "marker_stale", "row_stale", "observed_stale"])

/** Wait for the signed pass, then recheck the exact execution before a content read. */
export async function coherentRelaySession(ctx: SessionTargetHost, session: string,
  signal: AbortSignal | null | undefined, word: string): Promise<SessionDestination> {
  const { machine, options } = ctx
  const resolve = async (error: unknown) => {
    const resolved = await options.resolveSession?.(machine, session)
    const intended = options.fleetTarget?.()
    if (resolved && !signal?.aborted && (!intended || sameExecution(intended, resolved))) return resolved
    throw error
  }
  try {
    return pinnedSession(ctx, session)
  } catch (error) {
    const condition = (error as { condition?: unknown })?.condition
    if (DISPLAY_FALLBACK.has(String(condition))) {
      const target = options.fleetTarget?.()
      if (target?.machineID === machine && target.sessionID === session && options.fleetPresentation?.(target)) {
        const known = statusEnvelope(ctx.current(), machine, session)?.payload?.execution_generation
        if ((!known || known === target.executionGeneration) && !signal?.aborted) return target
      }
    }
    // Recover a missing retained row under the marker's named pass before resolving an execution.
    if (condition === "no_row" && !signal?.aborted) {
      const client = ctx.connected()
      const pass = statusEnvelope(client, machine, SESSION_INVENTORY_ID)?.payload?.snapshot_generation
      if (typeof pass === "string" && SESSION_GENERATION.test(pass) &&
        await client.recoverStatusRow?.(machine, session, pass).catch(() => false)) return pinnedSession(ctx, session)
    }
    if (condition !== "pass_mismatch") return resolve(error)
  }
  const client = ctx.connected()
  await waitForRelay(PASS_SETTLE_MS, signal, (done) => client.events((event) => {
    if (event.type === "session_status" && event.identity?.machine === machine &&
      event.identity?.session === SESSION_INVENTORY_ID) done()
  }) ?? (() => {}))
  if (signal?.aborted) throw new AbandonedRead(word)
  try { return pinnedSession(ctx, session) }
  catch (error) { return resolve(error) }
}

function pinnedSession(ctx: SessionTargetHost, session: string): SessionDestination {
  const held = ctx.connected()
  const marker = statusEnvelope(held, ctx.machine, SESSION_INVENTORY_ID)
  const row = statusEnvelope(held, ctx.machine, session)
  const meta = marker?.payload
  const data = row?.payload
  const now = ctx.now() / 1000
  const fresh = (value: unknown) => typeof value === "number" && Math.abs(now - value) <= STATUS_MARKER_FRESH_S
  // The first condition that fails names the refusal, so a page's report can
  // say which one it was (`reportReadFailure`). The refusal is unchanged.
  const condition = !marker ? "no_marker"
    : meta?.complete !== true || !Array.isArray(meta.inventory?.sessions) ? "marker_incomplete"
    : !meta.inventory.sessions.includes(session) ? "not_listed"
    : !data ? "no_row"
    : data.snapshot_generation !== meta.snapshot_generation ? "pass_mismatch"
    : typeof data.execution_generation !== "string" || !SESSION_GENERATION.test(data.execution_generation) ? "no_execution"
    : data.source?.freshness !== "current" ? "not_current"
    : !fresh(meta.at) ? "marker_stale"
    : !fresh(data.projected_at) ? "row_stale"
    : !fresh(data.source?.observed_at) ? "observed_stale"
    : null
  if (condition === "not_listed") ctx.disagrees(condition, meta?.snapshot_generation)
  if (condition !== null || !data) throw Object.assign(new Error("The Session execution is no longer current"), {
    code: "execution_generation_changed", status: 409, condition: condition ?? "no_row",
  })
  const target = { machineID: ctx.machine, sessionID: session, executionGeneration: data.execution_generation as string }
  const intended = ctx.options.fleetTarget?.()
  if (intended && !sameExecution(intended, target)) {
    ctx.disagrees("target_changed", meta?.snapshot_generation)
    throw Object.assign(new Error("The opened Session execution has changed"), {
      code: "execution_generation_changed", status: 409, condition: "target_changed",
    })
  }
  return target
}

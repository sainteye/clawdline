import { SESSION_INVENTORY_ID } from "./client-identity.ts"
import type { CloudReadClient } from "./cloud-client-contract.ts"
import { AbandonedRead, NotConnected, connectionState, statusEnvelope, viewerEvents } from "./relay-read-helpers.ts"

/** Publish where a read failed using codes, ages and the Session ID. */
export function reportRelayReadFailure(client: CloudReadClient | null, machine: string, now: () => number,
  read: { word: string; session: string | null; machine?: string }, started: number, error: unknown, answer: Response | null): void {
  try {
    const log = viewerEvents(client)
    if (typeof log?.record !== "function") return
    const failure = (error ?? null) as { code?: unknown; layer?: unknown; status?: unknown; condition?: unknown;
      ref?: { seq?: unknown } | null; name?: unknown } | null
    if (error instanceof AbandonedRead || failure?.code === "cloud_read_abandoned" || failure?.name === "AbortError") return
    const code = typeof failure?.code === "string" ? failure.code : error instanceof NotConnected ? "offline"
      : answer ? "http_" + answer.status : "cloud_failed"
    const layer = typeof failure?.layer === "string" ? failure.layer : null
    const sent = Number.isSafeInteger(failure?.ref?.seq)
    const stage = code === "cloud_read_timeout" ? "timeout"
      : !sent ? "viewer_refused"
      : layer === "relay" ? "relay_refused"
      : "answered"
    const marker = statusEnvelope(client, machine, SESSION_INVENTORY_ID)
    const row = read.session ? statusEnvelope(client, machine, read.session) : undefined
    const nowS = now() / 1000
    const age = (at: unknown) => typeof at === "number" && Number.isFinite(at) ? Math.round(nowS - at) : null
    const offline = (client as { machineOffline?: ReadonlyMap<string, { until?: unknown }> } | null)?.machineOffline?.get(machine)
    const data: Record<string, unknown> = {
      word: read.word, stage, code,
      cond: typeof failure?.condition === "string" ? failure.condition : null,
      status: answer?.status ?? (typeof failure?.status === "number" ? failure.status : null),
      layer, ms: Math.max(0, Math.round(now() - started)),
      connection: connectionState(client),
      marker_age_s: age(marker?.payload?.at), row_age_s: age(row?.payload?.projected_at),
      offline_hold_ms: offline && typeof offline.until === "number" ? Math.max(0, Math.round(offline.until - now())) : null,
      machine: read.machine ?? machine, session: read.session,
    }
    log.record("cloud.read.failed", data, ["cloud.read.failed", read.word, stage, code].join("|"))
  } catch {
    // A recorder cannot fail the read it is recording.
  }
}

/** A viewer event is best effort and cannot change the operation it describes. */
export function tryRelayDiagnostic(client: CloudReadClient | null, event: string,
  fields: Record<string, unknown>, key?: string): boolean {
  try {
    const log = viewerEvents(client)
    if (typeof log?.record !== "function") return false
    log.record(event, fields, key)
    return true
  } catch { return false }
}

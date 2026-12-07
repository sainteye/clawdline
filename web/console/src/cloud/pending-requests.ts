/**
 * How long a machine the relay called `machine_offline` is not asked again:
 * five seconds, doubling while it stays offline, never more than five minutes.
 * A live envelope from it ends the wait.
 */
export const MACHINE_OFFLINE_FIRST_MS = 5 * 1000
export const MACHINE_OFFLINE_MAX_MS = 5 * 60 * 1000
export const MACHINE_OFFLINE_MAX_STRIKES = 16
export const MACHINE_OFFLINE_MAX_ENTRIES = 16

export interface PendingRequestRef {
  sender: string
  seq: number
  request: string | null
}

export interface PendingAckHandle {
  settle(error: unknown): void
}

export interface PendingRequestEntry {
  ref: PendingRequestRef
  machine: string
  key: string | null
  ack: PendingAckHandle | null
  observeBotRead?: (stage: string, receivedAt?: number, seq?: number) => void
}

export interface MachineOfflineRecord {
  strikes: number
  until: number
}

/**
 * Verifies that a relay frame naming channel `frameCh` targets the same
 * machine channel the pending entry was sealed for.
 */
export function pendingMatchesChannel(
  entry: PendingRequestEntry,
  frameCh: unknown,
  encodeChannel: (machine: string) => string = encodeURIComponent,
): boolean {
  if (typeof frameCh !== "string") return true
  return frameCh === "ctl/" + encodeChannel(entry.machine)
}

/** Extracts the machine name from a `ctl/<machine>` channel using `decodeChannel`. */
export function ctlChannelMachine(
  ch: unknown,
  decodeChannel: (segment: string) => string = decodeURIComponent,
): string | null {
  if (typeof ch !== "string" || !ch.startsWith("ctl/")) return null
  try {
    return decodeChannel(ch.slice("ctl/".length)) || null
  } catch {
    return null
  }
}

/** Removes and returns the pending entry for `sequence` if present. */
export function takePendingSequence(
  table: Map<number, PendingRequestEntry>,
  sequence: number,
): PendingRequestEntry | null {
  const entry = table.get(sequence)
  if (!entry) return null
  table.delete(sequence)
  return entry
}

/**
 * Snapshots sequence numbers of all pending ACK-only entries so callers may
 * settle and delete entries without mutating the Map mid-iteration.
 */
export function pendingAckSequences(table: ReadonlyMap<number, PendingRequestEntry>): number[] {
  const out: number[] = []
  for (const [seq, entry] of table.entries()) {
    if (entry.ack) out.push(seq)
  }
  return out
}

/**
 * Copies per-machine offline backoff records into an independent native Map
 * when renewing a CloudClient for the same viewer.
 */
export function cloneMachineOfflineMap(
  prior: ReadonlyMap<string, MachineOfflineRecord> | null | undefined,
): Map<string, MachineOfflineRecord> {
  const out = new Map<string, MachineOfflineRecord>()
  if (!(prior instanceof Map)) return out
  for (const [machine, rec] of prior.entries()) {
    out.set(machine, { strikes: rec.strikes, until: rec.until })
  }
  return out
}

/**
 * Records another `machine_offline` observation for `machine`, doubling the
 * quiet window up to `MACHINE_OFFLINE_MAX_MS` and bounding stored machines to
 * `MACHINE_OFFLINE_MAX_ENTRIES` in LRU order.
 */
export function rememberMachineOffline(
  store: Map<string, MachineOfflineRecord>,
  machine: string,
  at: number,
): MachineOfflineRecord {
  const seen = store.get(machine)
  const strikes = seen && Number.isFinite(seen.strikes)
    ? Math.min(seen.strikes + 1, MACHINE_OFFLINE_MAX_STRIKES) : 1
  const windowMs = Math.min(MACHINE_OFFLINE_MAX_MS, MACHINE_OFFLINE_FIRST_MS * Math.pow(2, strikes - 1))
  const next: MachineOfflineRecord = { strikes, until: at + windowMs }
  // Preserve LRU insertion order matching cloud-client's boundedSet semantics.
  store.delete(machine)
  store.set(machine, next)
  while (store.size > MACHINE_OFFLINE_MAX_ENTRIES) {
    const oldest = store.keys().next()
    if (oldest.done) break
    store.delete(oldest.value)
  }
  return next
}

/** Reports whether `machine` is still within its active offline backoff window. */
export function isMachineOffline(
  store: ReadonlyMap<string, MachineOfflineRecord> | null | undefined,
  machine: unknown,
  at: number,
): boolean {
  if (!store || typeof machine !== "string") return false
  const seen = store.get(machine)
  return !!seen && at < seen.until
}

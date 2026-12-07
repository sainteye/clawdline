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

export type PendingSequenceMapLike = Map<number, PendingRequestEntry> | PendingRequestTable
export type MachineOfflineMapLike = Map<string, MachineOfflineRecord> | MachineOfflineBackoff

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

export function takePendingSequence(
  table: PendingSequenceMapLike,
  sequence: number,
): PendingRequestEntry | null {
  const entry = table.get(sequence)
  if (!entry) return null
  table.delete(sequence)
  return entry
}

export function pendingAckSequences(table: PendingSequenceMapLike): number[] {
  const out: number[] = []
  for (const [seq, entry] of table.entries()) {
    if (entry.ack) out.push(seq)
  }
  return out
}

export function rememberMachineOffline(
  store: MachineOfflineMapLike,
  machine: string,
  at: number,
  options: {
    firstMs?: number
    maxMs?: number
    maxStrikes?: number
    maxEntries?: number
  } = {},
): MachineOfflineRecord {
  const firstMs = options.firstMs ?? MACHINE_OFFLINE_FIRST_MS
  const maxMs = options.maxMs ?? MACHINE_OFFLINE_MAX_MS
  const maxStrikes = options.maxStrikes ?? MACHINE_OFFLINE_MAX_STRIKES
  const maxEntries = options.maxEntries ?? MACHINE_OFFLINE_MAX_ENTRIES
  const seen = store.get(machine)
  const strikes = seen && Number.isFinite(seen.strikes) ? Math.min(seen.strikes + 1, maxStrikes) : 1
  const windowMs = Math.min(maxMs, firstMs * Math.pow(2, strikes - 1))
  const next: MachineOfflineRecord = { strikes, until: at + windowMs }
  // Preserve LRU insertion order matching cloud-client's boundedSet semantics.
  store.delete(machine)
  store.set(machine, next)
  while (store.size > maxEntries) {
    const oldest = store.keys().next()
    if (oldest.done) break
    store.delete(oldest.value)
  }
  return next
}

export function isMachineOffline(
  store: MachineOfflineMapLike | null | undefined,
  machine: unknown,
  at: number,
): boolean {
  if (!store || typeof machine !== "string") return false
  const seen = store.get(machine)
  return !!seen && at < seen.until
}

/**
 * Tracks in-flight outbound Cloud control envelopes keyed by their monotonic
 * viewer sequence number. Exposes a Map-compatible surface so existing
 * direct-carrier and status-client collaborators keep working unchanged.
 */
export class PendingRequestTable {
  private readonly map = new Map<number, PendingRequestEntry>()
  private readonly encodeChannel: (machine: string) => string

  constructor(encodeChannel: (machine: string) => string = encodeURIComponent) {
    this.encodeChannel = encodeChannel
  }

  get size(): number {
    return this.map.size
  }

  register(sequence: number, entry: PendingRequestEntry): void {
    this.map.set(sequence, entry)
  }

  set(sequence: number, entry: PendingRequestEntry): this {
    this.map.set(sequence, entry)
    return this
  }

  get(sequence: number): PendingRequestEntry | undefined {
    return this.map.get(sequence)
  }

  has(sequence: number): boolean {
    return this.map.has(sequence)
  }

  delete(sequence: number): boolean {
    return this.map.delete(sequence)
  }

  clear(): void {
    this.map.clear()
  }

  entries(): IterableIterator<[number, PendingRequestEntry]> {
    return this.map.entries()
  }

  keys(): IterableIterator<number> {
    return this.map.keys()
  }

  values(): IterableIterator<PendingRequestEntry> {
    return this.map.values()
  }

  [Symbol.iterator](): IterableIterator<[number, PendingRequestEntry]> {
    return this.map[Symbol.iterator]()
  }

  take(sequence: number): PendingRequestEntry | null {
    return takePendingSequence(this.map, sequence)
  }

  matchesChannel(entry: PendingRequestEntry, frameCh: unknown): boolean {
    return pendingMatchesChannel(entry, frameCh, this.encodeChannel)
  }

  ackSequences(): number[] {
    return pendingAckSequences(this.map)
  }
}

/**
 * Per-machine exponential backoff window recorded after the relay reports
 * `machine_offline`. Exposes a Map-compatible surface so status readers can
 * inspect active backoff windows without coupling to internal mutation rules.
 */
export class MachineOfflineBackoff {
  private readonly records = new Map<string, MachineOfflineRecord>()
  private readonly now: () => number
  private readonly firstMs: number
  private readonly maxMs: number
  private readonly maxStrikes: number
  private readonly maxEntries: number

  constructor(options: {
    now?: () => number
    firstMs?: number
    maxMs?: number
    maxStrikes?: number
    maxEntries?: number
    initial?: MachineOfflineBackoff | ReadonlyMap<string, MachineOfflineRecord> | null
  } = {}) {
    this.now = options.now ?? (() => Date.now())
    this.firstMs = options.firstMs ?? MACHINE_OFFLINE_FIRST_MS
    this.maxMs = options.maxMs ?? MACHINE_OFFLINE_MAX_MS
    this.maxStrikes = options.maxStrikes ?? MACHINE_OFFLINE_MAX_STRIKES
    this.maxEntries = options.maxEntries ?? MACHINE_OFFLINE_MAX_ENTRIES
    if (options.initial instanceof MachineOfflineBackoff) {
      for (const [k, v] of options.initial.records.entries()) {
        this.records.set(k, { strikes: v.strikes, until: v.until })
      }
    } else if (options.initial instanceof Map) {
      for (const [k, v] of options.initial.entries()) {
        this.records.set(k, { strikes: v.strikes, until: v.until })
      }
    }
  }

  get size(): number {
    return this.records.size
  }

  get(machine: string): MachineOfflineRecord | undefined {
    return this.records.get(machine)
  }

  has(machine: string): boolean {
    return this.records.has(machine)
  }

  set(machine: string, record: MachineOfflineRecord): this {
    this.records.set(machine, record)
    return this
  }

  delete(machine: string): boolean {
    return this.records.delete(machine)
  }

  entries(): IterableIterator<[string, MachineOfflineRecord]> {
    return this.records.entries()
  }

  keys(): IterableIterator<string> {
    return this.records.keys()
  }

  values(): IterableIterator<MachineOfflineRecord> {
    return this.records.values()
  }

  [Symbol.iterator](): IterableIterator<[string, MachineOfflineRecord]> {
    return this.records[Symbol.iterator]()
  }

  remember(machine: string): MachineOfflineRecord {
    return rememberMachineOffline(this.records, machine, this.now(), {
      firstMs: this.firstMs,
      maxMs: this.maxMs,
      maxStrikes: this.maxStrikes,
      maxEntries: this.maxEntries,
    })
  }

  isOffline(machine: unknown): boolean {
    return isMachineOffline(this.records, machine, this.now())
  }

  clear(machine: string): void {
    this.records.delete(machine)
  }

  clone(now?: () => number): MachineOfflineBackoff {
    return new MachineOfflineBackoff({
      now: now ?? this.now,
      firstMs: this.firstMs,
      maxMs: this.maxMs,
      maxStrikes: this.maxStrikes,
      maxEntries: this.maxEntries,
      initial: this,
    })
  }
}

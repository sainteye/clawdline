import { importMasterSecret, importSenderPublicKey } from "./crypto.ts"

export type RawKeyMaterial = CryptoKey | string | ArrayBuffer | ArrayBufferView

export interface MachinePairingRecord {
  machineID: string
  senderID: string
  keyID: string
  masterKey: CryptoKey
  senderKey: CryptoKey
  epoch?: number
  legacy?: boolean
  unsaved?: boolean
  [key: string]: unknown
}

export interface IncompletePairingRecord {
  code: string
  message: string
}

export interface UnpairedMachineRecord {
  sender: string | null
  code: string
  since_ms: number
  last_ms: number
  envelopes: number
}

export interface MachineAccessRecord extends UnpairedMachineRecord {
  state: "not_paired"
}

export interface KeyLookupProbe {
  senderKeySource?: string | null
  senderKeyFound?: boolean
  senderKeyLookupMs?: number
  pairingFoundBefore?: boolean | null
  pairingSource?: string | null
  pairingLookupMs?: number
  pairing?: MachinePairingRecord | null
}

export interface KeyDiagnosticSummary {
  withPairing: string[]
  withoutPairing: string[]
  senderKeysFound: string[]
  senderKeysMissing: string[]
}

export interface MachineKeyRingOptions {
  keyID: () => string
  machineKeyScoping: boolean
  resolverContext?: unknown
  masterKeys?: Record<string, RawKeyMaterial> | null
  masterKey?: RawKeyMaterial | null
  machinePairings?: Record<string, MachinePairingRecord> | null
  senderKeys?: Record<string, RawKeyMaterial> | null
  resolveMachinePairing?: ((machine: string) => Promise<MachinePairingRecord | null | undefined>) | null
  resolveSenderKey?: ((sender: string, envelope: unknown) => Promise<RawKeyMaterial | null | undefined>) | null
  lookupMachinePairing?: (machine: string) => Promise<MachinePairingRecord | null>
  lookupMasterKey?: (keyID: string) => Promise<CryptoKey>
  resumeFrom?: Pick<
    MachineKeyRing,
    "senderKeyLookups" | "pairingLookups" | "unpairedMachines" | "pairingSeen"
  > | null
  now: () => number
  createError: (code: string, message: string) => Error
  createFailure: (code: string, message: string, options?: { detail?: Record<string, unknown> }) => Error
  machinePairingRequiredMessage: string
}

const MAX_STORE_CACHE = 16
const MAX_LOOKUP_HISTORY = 8

function boundedSet<K, V>(map: Map<K, V>, key: K, value: V, limit: number): void {
  map.delete(key)
  map.set(key, value)
  if (map.size > limit) {
    const oldest = map.keys().next().value
    if (oldest !== undefined) map.delete(oldest)
  }
}

function boundedAdd<T>(set: Set<T>, value: T, limit: number): void {
  set.add(value)
  if (set.size > limit) {
    const oldest = set.values().next().value
    if (oldest !== undefined) set.delete(oldest)
  }
}

function isRawKeyBytes(value: unknown): value is string | ArrayBuffer | ArrayBufferView {
  return typeof value === "string" || value instanceof ArrayBuffer || ArrayBuffer.isView(value)
}

function isCryptoKeyObject(value: unknown): value is CryptoKey {
  return Boolean(value) && typeof value === "object" && !isRawKeyBytes(value)
}

/**
 * Owns machine-scoped pairings, account master keys, sender public keys, negative/incomplete
 * key-store caches, and pairing generation invalidation so concurrent key-store lookups
 * cannot repopulate stale state after rekey or browser re-pairing.
 */
export class MachineKeyRing {
  masterKeys = new Map<string, RawKeyMaterial>()
  machinePairings = new Map<string, MachinePairingRecord>()
  senderKeys = new Map<string, RawKeyMaterial>()
  storeSenderKeys = new Map<string, CryptoKey>()
  senderKeyAbsent = new Set<string>()
  senderKeyLookups: Map<string, boolean>
  pairingAbsent = new Set<string>()
  pairingIncomplete = new Map<string, IncompletePairingRecord>()
  pairingSeen: Set<string>
  pairingLookups: Map<string, boolean>
  unpairedMachines: Map<string, UnpairedMachineRecord>
  pairingGeneration: Record<string, never> = {}
  machineKeyScoping: boolean
  resolveMachinePairing: ((machine: string) => Promise<MachinePairingRecord | null | undefined>) | null
  resolveSenderKey: ((sender: string, envelope: unknown) => Promise<RawKeyMaterial | null | undefined>) | null

  private readonly readKeyID: () => string
  private readonly resolverContext: unknown
  private readonly lookupMachinePairing: (machine: string) => Promise<MachinePairingRecord | null>
  private readonly lookupMasterKey: (keyID: string) => Promise<CryptoKey>
  private readonly now: () => number
  private readonly createError: (code: string, message: string) => Error
  private readonly createFailure: (
    code: string,
    message: string,
    options?: { detail?: Record<string, unknown> },
  ) => Error
  private readonly machinePairingRequiredMessage: string

  constructor(options: MachineKeyRingOptions) {
    this.readKeyID = options.keyID
    this.resolverContext = options.resolverContext ?? this
    this.machineKeyScoping = options.machineKeyScoping
    this.resolveMachinePairing = options.resolveMachinePairing ?? null
    this.resolveSenderKey = options.resolveSenderKey ?? null
    this.lookupMachinePairing = options.lookupMachinePairing ?? ((machine) => this.resolveMachinePairingRecord(machine))
    this.lookupMasterKey = options.lookupMasterKey ?? ((keyID) => this.resolveMasterKey(keyID))
    this.now = options.now
    this.createError = options.createError
    this.createFailure = options.createFailure
    this.machinePairingRequiredMessage = options.machinePairingRequiredMessage

    if (options.masterKeys) {
      for (const key of Object.keys(options.masterKeys)) {
        this.masterKeys.set(key, options.masterKeys[key])
      }
    }
    if (options.masterKey) this.masterKeys.set(this.readKeyID(), options.masterKey)
    if (options.machinePairings) {
      for (const machine of Object.keys(options.machinePairings)) {
        this.machinePairings.set(machine, options.machinePairings[machine])
      }
    }
    if (options.senderKeys) {
      for (const sender of Object.keys(options.senderKeys)) {
        this.senderKeys.set(sender, options.senderKeys[sender])
      }
    }

    const prior = options.resumeFrom ?? null
    this.senderKeyLookups = prior ? new Map(prior.senderKeyLookups) : new Map()
    this.pairingLookups = prior ? new Map(prior.pairingLookups) : new Map()
    this.unpairedMachines = prior ? new Map(prior.unpairedMachines) : new Map()
    this.pairingSeen = prior ? new Set(prior.pairingSeen) : new Set()
  }

  async resolveSender(sender: string, envelope: unknown, probe?: KeyLookupProbe): Promise<CryptoKey | null> {
    let value: RawKeyMaterial | null | undefined = this.senderKeys.get(sender)
    let source: string | null = value === undefined ? null : "memory"
    if (value === undefined && this.storeSenderKeys.has(sender)) {
      value = this.storeSenderKeys.get(sender)
      source = "memory"
    } else if (value === undefined && this.senderKeyAbsent.has(sender)) {
      value = null
      source = "memory"
    } else if (value === undefined && this.resolveSenderKey) {
      source = "store"
      if (probe) probe.senderKeySource = source
      const generation = this.pairingGeneration
      const asked = Date.now()
      try {
        value = await this.resolveSenderKey.call(this.resolverContext, sender, envelope)
      } finally {
        if (probe) probe.senderKeyLookupMs = Math.max(0, Date.now() - asked)
      }
      if (typeof sender === "string" && sender && generation === this.pairingGeneration) {
        if (isCryptoKeyObject(value)) boundedSet(this.storeSenderKeys, sender, value, MAX_STORE_CACHE)
        else if (!value) boundedAdd(this.senderKeyAbsent, sender, MAX_STORE_CACHE)
      }
    }
    if (probe) {
      probe.senderKeySource = source
      probe.senderKeyFound = Boolean(value)
    }
    if (typeof sender === "string" && sender) {
      boundedSet(this.senderKeyLookups, sender, Boolean(value), MAX_LOOKUP_HISTORY)
    }
    if (!value) return null
    if (isRawKeyBytes(value)) {
      const imported = await importSenderPublicKey(value)
      this.senderKeys.set(sender, imported)
      return imported
    }
    return value
  }

  async resolveMasterKey(keyID: string): Promise<CryptoKey> {
    let value = this.masterKeys.get(keyID)
    if (!value) throw this.createError("unknown_key", "no account master key for " + keyID)
    if (isRawKeyBytes(value)) {
      value = await importMasterSecret(value)
      this.masterKeys.set(keyID, value)
    }
    if (value.extractable !== false) {
      throw this.createError("extractable_key", "the account master key is extractable")
    }
    return value
  }

  async resolveMachinePairingRecord(
    machine: string,
    probe?: KeyLookupProbe,
  ): Promise<MachinePairingRecord | null> {
    if (probe) {
      probe.pairingFoundBefore = this.pairingLookups.has(machine)
        ? (this.pairingLookups.get(machine) ?? null)
        : null
    }
    let value: MachinePairingRecord | null | undefined = this.machinePairings.get(machine)
    let source: string | null = value === undefined ? null : "memory"
    if (value === undefined && this.pairingAbsent.has(machine)) {
      value = null
      source = "memory"
    } else if (value === undefined && this.pairingIncomplete.has(machine)) {
      if (probe) {
        probe.pairingSource = "memory"
        probe.pairingLookupMs = 0
      }
      const known = this.pairingIncomplete.get(machine)!
      throw Object.assign(new Error(known.message), { code: known.code })
    } else if (value === undefined && this.resolveMachinePairing) {
      source = "store"
      if (probe) probe.pairingSource = source
      const asked = Date.now()
      const generation = this.pairingGeneration
      try {
        value = await this.resolveMachinePairing.call(this.resolverContext, machine)
      } catch (error) {
        if (generation !== this.pairingGeneration) {
          throw this.createError("cloud_reconnecting", "the machine pairing changed during lookup")
        }
        const typed = error as { code?: unknown; message?: unknown } | null
        if (typed && typed.code === "machine_key_incomplete") {
          boundedSet(
            this.pairingIncomplete,
            machine,
            { code: typed.code, message: String(typed.message || typed.code) },
            MAX_STORE_CACHE,
          )
        }
        throw error
      } finally {
        if (probe) probe.pairingLookupMs = Math.max(0, Date.now() - asked)
      }
      if (generation !== this.pairingGeneration) {
        throw this.createError("cloud_reconnecting", "the machine pairing changed during lookup")
      }
      this.applyResolvedPairing(machine, value)
    }
    if (probe) {
      probe.pairingSource = source
      probe.pairing = value || null
    }
    this.notePairingLookup(machine, value)
    if (!value) return null
    return this.validatePairingRecord(machine, value, probe)
  }

  private applyResolvedPairing(machine: string, value: MachinePairingRecord | null | undefined): void {
    if (value) {
      this.machinePairings.set(machine, value)
      this.pairingSeen.add(machine)
      this.unpairedMachines.delete(machine)
    } else if ((value === null || value === undefined) && !this.pairingSeen.has(machine)) {
      this.pairingAbsent.add(machine)
    }
  }

  private validatePairingRecord(
    machine: string,
    value: MachinePairingRecord,
    probe?: KeyLookupProbe,
  ): MachinePairingRecord {
    if (
      value.machineID !== machine ||
      typeof value.senderID !== "string" ||
      !value.senderID ||
      typeof value.keyID !== "string" ||
      !value.keyID ||
      !value.masterKey ||
      !value.senderKey
    ) {
      this.noteUnpairedMachine(machine, value && value.senderID, "machine_key_incomplete")
      if (probe) {
        throw this.createFailure(
          "machine_not_paired",
          "this browser's pairing for the envelope's machine is incomplete",
          { detail: { machine, reason: "machine_key_incomplete" } },
        )
      }
      throw this.createError(
        "machine_key_incomplete",
        "This browser's pairing for the selected machine is incomplete. "
          + "Start the Pair a Browser flow on that machine, then try again.",
      )
    }
    if (value.masterKey.extractable !== false || value.senderKey.extractable !== false) {
      throw this.createError("extractable_key", "the paired machine keys are extractable")
    }
    return value
  }

  async resolveOutboundPairing(machine: string): Promise<MachinePairingRecord> {
    const pairing = await this.lookupMachinePairing(machine)
    if (pairing) return pairing
    if (!this.machineKeyScoping) {
      const keyID = this.readKeyID()
      return {
        machineID: machine,
        senderID: "",
        keyID,
        masterKey: await this.lookupMasterKey(keyID),
        senderKey: {} as CryptoKey,
      }
    }
    throw this.createError("machine_pairing_required", this.machinePairingRequiredMessage)
  }

  forgetMachinePairing(machine: string): void {
    if (typeof machine !== "string" || !machine) return
    this.pairingGeneration = {}
    this.machinePairings.delete(machine)
    this.pairingAbsent.delete(machine)
    this.pairingIncomplete.delete(machine)
    this.unpairedMachines.delete(machine)
    this.senderKeyAbsent.clear()
  }

  recordBoundPairing(machine: string, pairing: MachinePairingRecord): void {
    this.machinePairings.set(machine, pairing)
    this.pairingSeen.add(machine)
    this.unpairedMachines.delete(machine)
  }

  forgetStoreSenderKeyIfMatches(sender: string, key: CryptoKey): void {
    if (this.storeSenderKeys.get(sender) === key) {
      this.storeSenderKeys.delete(sender)
    }
  }

  notePairingLookup(machine: string, value: unknown): void {
    if (typeof machine !== "string" || !machine) return
    boundedSet(this.pairingLookups, machine, Boolean(value), MAX_LOOKUP_HISTORY)
  }

  noteUnpairedMachine(machine: string, sender?: unknown, code?: string): void {
    const seen = this.unpairedMachines.get(machine)
    const now = this.now()
    boundedSet(
      this.unpairedMachines,
      machine,
      {
        sender: typeof sender === "string" ? sender.slice(0, 128) : null,
        code: code || (seen && seen.code) || "machine_not_paired",
        since_ms: seen ? seen.since_ms : now,
        last_ms: now,
        envelopes: seen ? seen.envelopes + 1 : 1,
      },
      MAX_LOOKUP_HISTORY,
    )
  }

  machineAccess(machine: string): MachineAccessRecord | null {
    const seen = this.unpairedMachines.get(machine)
    if (!seen) return null
    return {
      ...seen,
      state: "not_paired",
      code: seen.code || "machine_not_paired",
    }
  }

  diagnosticSummary(): KeyDiagnosticSummary {
    const withPairing: string[] = []
    const withoutPairing: string[] = []
    for (const machine of this.machinePairings.keys()) withPairing.push(machine)
    for (const [machine, had] of this.pairingLookups.entries()) {
      if (withPairing.includes(machine)) continue
      if (had) withPairing.push(machine)
      else if (!withoutPairing.includes(machine)) withoutPairing.push(machine)
    }
    const senderKeysFound: string[] = []
    const senderKeysMissing: string[] = []
    for (const sender of this.senderKeys.keys()) {
      if (!senderKeysFound.includes(sender)) senderKeysFound.push(sender)
    }
    for (const [sender, had] of this.senderKeyLookups.entries()) {
      if (had && !senderKeysFound.includes(sender)) senderKeysFound.push(sender)
      if (!had && !senderKeysMissing.includes(sender)) senderKeysMissing.push(sender)
    }
    return { withPairing, withoutPairing, senderKeysFound, senderKeysMissing }
  }
}

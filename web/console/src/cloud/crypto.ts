import { unpackReadPayload } from "./read-compression.ts"

const ENVELOPE_FIELDS = Object.freeze([
  "v", "ch", "seq", "ts", "class", "key_id", "nonce", "ct", "sender", "sig",
] as const)

const encoder = new TextEncoder()
export const MAX_CONTENT_KEY_ID_BYTES = 128

export type ByteInput = Uint8Array | ArrayBuffer | ArrayBufferView | string

export type EnvelopeClass = "stream" | "ctl" | "dispatch" | "ho"

export interface SigningEnvelope {
  v: number
  ch: string
  seq: number
  ts: number
  class: EnvelopeClass | string
  key_id: string
  nonce: string
  ct: string
}

export interface CloudEnvelope extends SigningEnvelope {
  v: 1
  sender: string
  sig: string
}

export interface SealEnvelopeFields {
  ch: string
  seq: number
  ts: number
  class: EnvelopeClass | string
  key_id: string
  sender: string
}

export type ParsedEnvelopeChannel =
  | { kind: "session" | "transcript"; machine: string; session: string }
  | { kind: "orch" | "ctl"; machine: string }
  | { kind: "handoff"; account: string; handoff: string }

export type KeyMaterial = CryptoKey | ByteInput
export type VerificationKeyResolver =
  | KeyMaterial
  | null
  | undefined
  | ((sender: string, envelope: CloudEnvelope) => KeyMaterial | null | undefined | Promise<KeyMaterial | null | undefined>)

export interface EnvelopeProbe {
  cause?: unknown
  stage?: string
}

export interface PairingBinding {
  v: 1
  legacy: boolean
  machineID: string
  senderID: string
  keyID: string
  epoch?: number
  revision?: string
  lastRekeyOperation?: string
}

export interface PreservedPairingNames {
  masterName: string
  masterKeyIDName: string
  senderName: string
}

export interface StorePairingCryptoKeysInput {
  masterKey: CryptoKey
  senderKey: CryptoKey
  keyID: string
  masterName: string
  masterKeyIDName: string
  senderName: string
  binding?: PairingBinding
  bindingName?: string
  preserve?: PreservedPairingNames | null
}

export interface MachineCryptoStateNames {
  bindingName: string
  masterName: string
  masterKeyIDName: string
  senderName: string
}

export interface MachineCryptoStateSnapshot {
  bindingName?: PairingBinding
  masterName?: CryptoKey
  masterKeyIDName?: string
  senderName?: CryptoKey
}

export interface AdoptMachineRekeyInput {
  masterKey: CryptoKey
  masterName: string
  masterKeyIDName: string
  bindingName: string
  keyID: string
  epoch: number
  operation: string
  expected: {
    machineID: string
    senderID: string
    revision?: string
  }
  valid: () => boolean
}

export interface HealthHandoverRecord {
  hkdfKey: CryptoKey
  masterKey: CryptoKey
  accountID: string
  machineID: string
  contentKeyEpoch: number
  identityEpoch: number
  contentKeyID?: string
  machineSigningKey?: string
}

function subtle(): SubtleCrypto {
  if (!globalThis.crypto || !globalThis.crypto.subtle) {
    throw new Error("WebCrypto is unavailable")
  }
  return globalThis.crypto.subtle
}

export function base64Bytes(text: unknown, field?: string): Uint8Array<ArrayBuffer> {
  if (typeof text !== "string" || text.length % 4 !== 0) {
    throw new TypeError((field || "value") + " is not canonical base64")
  }
  // Native decoding avoids repeated-group regex stack overflows on multi-megabyte
  // ciphertext while the round-trip check below rejects whitespace and bad pad bits.
  let binary: string
  try {
    binary = atob(text)
  } catch {
    throw new TypeError((field || "value") + " is not canonical base64")
  }
  const bytes = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i)
  if (bytesBase64(bytes) !== text) {
    throw new TypeError((field || "value") + " is not canonical base64")
  }
  return bytes
}

export function bytesBase64(value: ByteInput): string {
  const bytes = byteView(value)
  let out = ""
  const step = 0x8000
  for (let i = 0; i < bytes.length; i += step) {
    out += String.fromCharCode.apply(null, bytes.subarray(i, i + step) as unknown as number[])
  }
  return btoa(out)
}

function byteView(value: unknown): Uint8Array<ArrayBuffer> {
  if (value instanceof Uint8Array) return value as Uint8Array<ArrayBuffer>
  if (value instanceof ArrayBuffer) return new Uint8Array(value)
  if (ArrayBuffer.isView(value)) {
    return new Uint8Array(value.buffer as ArrayBuffer, value.byteOffset, value.byteLength)
  }
  if (typeof value === "string") return base64Bytes(value)
  throw new TypeError("expected bytes or canonical base64")
}

function validToken(value: unknown, maximum: number): value is string {
  if (typeof value !== "string" || !value || value.length > maximum) return false
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i)
    if (code < 0x21 || code > 0x7e || code === 0x2f || code === 0x7c) return false
  }
  return true
}

export function parseEnvelopeChannel(value: unknown): ParsedEnvelopeChannel {
  if (typeof value !== "string" || !value || value.length > 300) {
    throw new TypeError("ch is empty or too long")
  }
  const parts = value.split("/")
  if (parts[0] === "wh") throw new TypeError("the wh/ channel is reserved")
  for (let i = 1; i < parts.length; i += 1) {
    if (!validToken(parts[i], 128)) throw new TypeError("ch has an unusable segment")
  }
  if ((parts[0] === "s" || parts[0] === "t") && parts.length === 3) {
    return {
      kind: parts[0] === "s" ? "session" : "transcript",
      machine: parts[1]!,
      session: parts[2]!,
    }
  }
  if ((parts[0] === "orch" || parts[0] === "ctl") && parts.length === 2) {
    return { kind: parts[0], machine: parts[1]! }
  }
  if (parts[0] === "ho" && parts.length === 3) {
    return { kind: "handoff", account: parts[1]!, handoff: parts[2]! }
  }
  throw new TypeError("unknown or malformed channel")
}

export function validateEnvelope(envelope: unknown): ParsedEnvelopeChannel {
  if (!envelope || typeof envelope !== "object" || Array.isArray(envelope)) {
    throw new TypeError("envelope must be an object")
  }
  const env = envelope as Record<string, unknown>
  const keys = Object.keys(env)
  if (
    keys.length !== ENVELOPE_FIELDS.length ||
    keys.some((key) => !(ENVELOPE_FIELDS as readonly string[]).includes(key)) ||
    ENVELOPE_FIELDS.some((key) => !(key in env))
  ) {
    throw new TypeError("envelope fields do not match protocol v1")
  }
  if (env.v !== 1) throw new TypeError("unsupported envelope version")
  if (typeof env.seq !== "number" || !Number.isSafeInteger(env.seq) || env.seq < 0) throw new TypeError("bad seq")
  if (typeof env.ts !== "number" || !Number.isSafeInteger(env.ts) || env.ts < 0) throw new TypeError("bad ts")
  const channel = parseEnvelopeChannel(env.ch)
  const allowed = channel.kind === "ctl"
    ? ["ctl", "dispatch"]
    : channel.kind === "handoff"
      ? ["ho"]
      : ["stream"]
  if (typeof env.class !== "string" || !allowed.includes(env.class)) {
    throw new TypeError("class does not match channel")
  }
  if (!validToken(env.key_id, MAX_CONTENT_KEY_ID_BYTES)) throw new TypeError("bad key_id")
  if (!validToken(env.sender, 128)) throw new TypeError("bad sender")
  if (base64Bytes(env.nonce, "nonce").length !== 12) throw new TypeError("bad nonce length")
  if (base64Bytes(env.ct, "ct").length < 16) throw new TypeError("empty ciphertext")
  if (base64Bytes(env.sig, "sig").length !== 64) throw new TypeError("bad signature length")
  return channel
}

/** The deployed relay intentionally excludes sender: selecting sender chooses the verification key. */
export function envelopeSigningString(envelope: SigningEnvelope): string {
  return [
    String(envelope.v), envelope.ch, String(envelope.seq), String(envelope.ts),
    envelope.class, envelope.key_id, envelope.nonce, envelope.ct,
  ].join("|")
}

export function envelopeSigningBytes(envelope: SigningEnvelope): Uint8Array<ArrayBuffer> {
  return encoder.encode(envelopeSigningString(envelope))
}

export async function importMasterSecret(value: ByteInput, usages?: KeyUsage[]): Promise<CryptoKey> {
  const bytes = byteView(value)
  if (bytes.length !== 32) throw new TypeError("the account master secret must be 32 bytes")
  return subtle().importKey("raw", bytes, { name: "AES-GCM" }, false, usages || ["encrypt", "decrypt"])
}

export async function importSenderPublicKey(value: ByteInput): Promise<CryptoKey> {
  const bytes = byteView(value)
  if (bytes.length !== 32) throw new TypeError("an Ed25519 public key must be 32 bytes")
  return subtle().importKey("raw", bytes, { name: "Ed25519" }, false, ["verify"])
}

async function verificationKey(
  envelope: CloudEnvelope,
  keyOrResolver: VerificationKeyResolver,
): Promise<CryptoKey | null> {
  const key = typeof keyOrResolver === "function"
    ? await keyOrResolver(envelope.sender, envelope)
    : keyOrResolver
  if (!key) return null
  return typeof key === "string" || key instanceof ArrayBuffer || ArrayBuffer.isView(key)
    ? importSenderPublicKey(key)
    : key
}

/**
 * `probe`, when given, is written and never read: `cause` keeps the exception a `false` answer
 * stands for, so a receive-failure row can name it (`cloud-viewer-events.js`).
 */
export async function verifyEnvelope(
  envelope: CloudEnvelope,
  keyOrResolver: VerificationKeyResolver,
  probe?: EnvelopeProbe,
): Promise<boolean> {
  try {
    validateEnvelope(envelope)
    const key = await verificationKey(envelope, keyOrResolver)
    if (!key) return false
    return subtle().verify(
      { name: "Ed25519" },
      key,
      base64Bytes(envelope.sig, "sig"),
      envelopeSigningBytes(envelope),
    )
  } catch (e) {
    if (probe) probe.cause = e
    return false
  }
}

/**
 * `probe`, when given, has `stage` set immediately before each step, so whatever this throws is
 * attributed to the step that threw it rather than guessed from its message.
 */
export async function openEnvelope(
  envelope: CloudEnvelope,
  masterKey: KeyMaterial,
  keyOrResolver: VerificationKeyResolver,
  probe?: EnvelopeProbe,
): Promise<Uint8Array> {
  const mark = (stage: string): void => {
    if (probe) probe.stage = stage
  }
  mark("validate")
  validateEnvelope(envelope)
  mark("signature_verify")
  if (!await verifyEnvelope(envelope, keyOrResolver, probe)) throw new Error("bad envelope signature")
  mark("master_key_lookup")
  const key = typeof masterKey === "string" || masterKey instanceof ArrayBuffer || ArrayBuffer.isView(masterKey)
    ? await importMasterSecret(masterKey)
    : masterKey
  mark("decrypt")
  const clear = await subtle().decrypt(
    { name: "AES-GCM", iv: base64Bytes(envelope.nonce, "nonce"), tagLength: 128 },
    key,
    base64Bytes(envelope.ct, "ct"),
  )
  mark("decompress")
  return unpackReadPayload(new Uint8Array(clear))
}

export async function sealEnvelope(
  fields: SealEnvelopeFields,
  plaintext: ByteInput,
  masterKey: CryptoKey,
  signingKey: CryptoKey | null | undefined,
): Promise<CloudEnvelope> {
  if (!signingKey) throw new Error("a device signing key is required")
  const nonce = crypto.getRandomValues(new Uint8Array(12))
  const clear = typeof plaintext === "string" ? encoder.encode(plaintext) : byteView(plaintext)
  const ct = await subtle().encrypt({ name: "AES-GCM", iv: nonce, tagLength: 128 }, masterKey, clear)
  const envelope: CloudEnvelope = {
    v: 1,
    ch: fields.ch,
    seq: fields.seq,
    ts: fields.ts,
    class: fields.class,
    key_id: fields.key_id,
    nonce: bytesBase64(nonce),
    ct: bytesBase64(ct),
    sender: fields.sender,
    sig: "",
  }
  const signature = await subtle().sign({ name: "Ed25519" }, signingKey, envelopeSigningBytes(envelope))
  envelope.sig = bytesBase64(signature)
  validateEnvelope(envelope)
  return envelope
}

/* CryptoKey is structured-cloned by IndexedDB without becoming extractable. */
function keyDatabase(indexedDBValue?: IDBFactory): Promise<IDBDatabase> {
  const factory = indexedDBValue || globalThis.indexedDB
  if (!factory) return Promise.reject(new Error("IndexedDB is unavailable"))
  return new Promise((resolve, reject) => {
    const request = factory.open("clawdline-cloud-keys", 1)
    request.onupgradeneeded = () => {
      if (!request.result.objectStoreNames.contains("keys")) request.result.createObjectStore("keys")
    }
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => reject(request.error || new Error("could not open key store"))
  })
}

export async function storeCryptoKey(
  name: string,
  key: CryptoKey,
  indexedDBValue?: IDBFactory,
): Promise<CryptoKey> {
  if (!key || key.extractable !== false) throw new TypeError("only non-extractable CryptoKeys are stored")
  const db = await keyDatabase(indexedDBValue)
  return new Promise((resolve, reject) => {
    const tx = db.transaction("keys", "readwrite")
    tx.objectStore("keys").put(key, name)
    tx.oncomplete = () => { db.close(); resolve(key) }
    tx.onerror = () => { db.close(); reject(tx.error) }
    tx.onabort = tx.onerror
  })
}

function validatePairingBinding(value: unknown): PairingBinding {
  const b = value as Partial<PairingBinding> | null
  if (
    !b || typeof b !== "object" || Array.isArray(b) || b.v !== 1 ||
    typeof b.legacy !== "boolean" || !validToken(b.machineID, 128) ||
    !validToken(b.senderID, 128) || !validToken(b.keyID, MAX_CONTENT_KEY_ID_BYTES) ||
    (b.epoch !== undefined && (!Number.isSafeInteger(b.epoch) || b.epoch < 1))
  ) {
    throw new TypeError("bad pairing machine binding")
  }
  return b as PairingBinding
}

function validatePairingKeysInput(value: StorePairingCryptoKeysInput): void {
  if (
    !value || !value.masterKey || value.masterKey.extractable !== false ||
    !value.senderKey || value.senderKey.extractable !== false
  ) {
    throw new TypeError("only non-extractable pairing CryptoKeys are stored")
  }
  if (!validToken(value.keyID, MAX_CONTENT_KEY_ID_BYTES)) throw new TypeError("bad pairing key id")
  for (const field of ["masterName", "masterKeyIDName", "senderName"] as const) {
    if (typeof value[field] !== "string" || !value[field]) {
      throw new TypeError("pairing key storage name is missing")
    }
  }
  if (value.binding !== undefined) {
    validatePairingBinding(value.binding)
    if (value.binding.keyID !== value.keyID) {
      throw new TypeError("pairing binding key id does not match the stored key")
    }
    if (typeof value.bindingName !== "string" || !value.bindingName) {
      throw new TypeError("pairing binding storage name is missing")
    }
  }
  if (value.preserve) {
    for (const field of ["masterName", "masterKeyIDName", "senderName"] as const) {
      if (typeof value.preserve[field] !== "string" || !value.preserve[field]) {
        throw new TypeError("preserved pairing storage name is missing")
      }
    }
  }
}

/**
 * Persist the complete result of one pairing handover in a single IndexedDB
 * transaction so `key_id` and AES key never split across restarts.
 */
export async function storePairingCryptoKeys(
  value: StorePairingCryptoKeysInput,
  indexedDBValue?: IDBFactory,
): Promise<StorePairingCryptoKeysInput> {
  validatePairingKeysInput(value)
  const preserve = value.preserve || null
  const db = await keyDatabase(indexedDBValue)
  return new Promise((resolve, reject) => {
    const tx = db.transaction("keys", "readwrite")
    const keys = tx.objectStore("keys")
    if (value.binding !== undefined && value.bindingName) {
      const binding = value.binding
      const previous = keys.get(value.bindingName)
      previous.onsuccess = () => {
        const old = previous.result as PairingBinding | undefined
        const floor = old && (old.epoch || (old.keyID === "ms-1" ? 1 : 0))
        const next = binding.epoch || (value.keyID === "ms-1" ? 1 : 0)
        if (floor && (next < floor || (next === floor && old.keyID !== value.keyID))) tx.abort()
      }
    }
    keys.put(value.masterKey, value.masterName)
    keys.put(value.keyID, value.masterKeyIDName)
    keys.put(value.senderKey, value.senderName)
    if (value.binding !== undefined && value.bindingName) {
      keys.put(Object.assign({}, value.binding, { revision: crypto.randomUUID() }), value.bindingName)
    }
    if (preserve) {
      const existing = keys.get(preserve.masterName)
      existing.onsuccess = () => {
        if (existing.result !== undefined && existing.result !== null) return
        keys.put(value.masterKey, preserve.masterName)
        keys.put(value.keyID, preserve.masterKeyIDName)
        keys.put(value.senderKey, preserve.senderName)
      }
      existing.onerror = () => {
        try { tx.abort() } catch { /* already failed */ }
      }
    }
    tx.oncomplete = () => { db.close(); resolve(value) }
    tx.onerror = () => { db.close(); reject(tx.error) }
    tx.onabort = tx.onerror
  })
}

/** Persist the non-secret result of an authenticated legacy-key migration. */
export async function storePairingBinding(
  name: string,
  binding: PairingBinding,
  indexedDBValue?: IDBFactory,
): Promise<PairingBinding> {
  if (typeof name !== "string" || !name) throw new TypeError("pairing binding storage name is missing")
  validatePairingBinding(binding)
  const db = await keyDatabase(indexedDBValue)
  return new Promise((resolve, reject) => {
    const tx = db.transaction("keys", "readwrite")
    const keys = tx.objectStore("keys")
    const previous = keys.get(name)
    previous.onsuccess = () => {
      const old = previous.result as PairingBinding | undefined
      const floor = old && (old.epoch || (old.keyID === "ms-1" ? 1 : 0))
      const next = binding.epoch || (binding.keyID === "ms-1" ? 1 : 0)
      if (
        old && (
          (old.legacy === false && binding.legacy) ||
          (floor ?? 0) > next ||
          (floor && floor === next && old.keyID !== binding.keyID)
        )
      ) {
        tx.abort()
        return
      }
      keys.put(binding, name)
    }
    tx.oncomplete = () => { db.close(); resolve(binding) }
    tx.onerror = () => { db.close(); reject(tx.error) }
    tx.onabort = tx.onerror
  })
}

export async function loadPairingBinding(
  name: string,
  indexedDBValue?: IDBFactory,
): Promise<PairingBinding | null> {
  const db = await keyDatabase(indexedDBValue)
  return new Promise((resolve, reject) => {
    const tx = db.transaction("keys", "readonly")
    const request = tx.objectStore("keys").get(name)
    request.onsuccess = () => {
      db.close()
      if (request.result === undefined || request.result === null) {
        resolve(null)
        return
      }
      try {
        resolve(validatePairingBinding(request.result))
      } catch (error) {
        reject(error)
      }
    }
    request.onerror = () => { db.close(); reject(request.error) }
  })
}

/** All machine state is read in one snapshot; a different tab cannot mix key and floor. */
export async function loadMachineCryptoState(
  names: MachineCryptoStateNames,
  indexedDBValue?: IDBFactory,
): Promise<MachineCryptoStateSnapshot> {
  const db = await keyDatabase(indexedDBValue)
  return new Promise((resolve, reject) => {
    const tx = db.transaction("keys", "readonly")
    const keys = tx.objectStore("keys")
    const state: Record<string, unknown> = {}
    for (const name of ["bindingName", "masterName", "masterKeyIDName", "senderName"] as const) {
      const request = keys.get(names[name])
      request.onsuccess = () => { state[name] = request.result }
    }
    tx.oncomplete = () => { db.close(); resolve(state as MachineCryptoStateSnapshot) }
    tx.onerror = () => { db.close(); reject(tx.error) }
    tx.onabort = tx.onerror
  })
}

/** Compare the latest durable floor and consume the operation in the same key transaction. */
export async function adoptMachineRekey(
  value: AdoptMachineRekeyInput,
  indexedDBValue?: IDBFactory,
): Promise<PairingBinding | undefined> {
  if (
    !value.masterKey || value.masterKey.extractable !== false ||
    !validToken(value.keyID, MAX_CONTENT_KEY_ID_BYTES) ||
    !Number.isSafeInteger(value.epoch) || value.epoch < 1 || typeof value.valid !== "function"
  ) {
    throw new TypeError("bad rekey adoption")
  }
  const db = await keyDatabase(indexedDBValue)
  return new Promise((resolve, reject) => {
    const tx = db.transaction("keys", "readwrite")
    const keys = tx.objectStore("keys")
    const refused = Object.assign(new Error("content key exchange rejected"), { code: "unknown_key" })
    let adopted: PairingBinding | undefined
    const request = keys.get(value.bindingName)
    request.onsuccess = () => {
      const b = request.result as PairingBinding | undefined
      const floor = b && (b.epoch === undefined && b.keyID === "ms-1" ? 1 : b.epoch)
      if (
        !b || b.legacy !== false || b.machineID !== value.expected.machineID ||
        b.senderID !== value.expected.senderID || b.revision !== value.expected.revision ||
        typeof floor !== "number" || !Number.isSafeInteger(floor) || floor < 1 || floor > value.epoch ||
        (floor === value.epoch && b.keyID !== value.keyID)
      ) {
        refused.code = "machine_pairing_changed"
        tx.abort()
        return
      }
      if (b.lastRekeyOperation === value.operation || !value.valid()) {
        tx.abort()
        return
      }
      adopted = Object.assign({}, b, {
        keyID: value.keyID,
        epoch: value.epoch,
        lastRekeyOperation: value.operation,
      })
      keys.put(value.masterKey, value.masterName)
      keys.put(value.keyID, value.masterKeyIDName)
      keys.put(adopted, value.bindingName)
    }
    tx.oncomplete = () => { db.close(); resolve(adopted) }
    tx.onerror = () => {
      db.close()
      reject(refused.code === "machine_pairing_changed" ? refused : tx.error || refused)
    }
    tx.onabort = tx.onerror
  })
}

export async function loadCryptoKey(name: string, indexedDBValue?: IDBFactory): Promise<CryptoKey | null> {
  const db = await keyDatabase(indexedDBValue)
  return new Promise((resolve, reject) => {
    const tx = db.transaction("keys", "readonly")
    const request = tx.objectStore("keys").get(name)
    request.onsuccess = () => { db.close(); resolve((request.result as CryptoKey | undefined) || null) }
    request.onerror = () => { db.close(); reject(request.error) }
  })
}

export async function loadCryptoKeyID(name: string, indexedDBValue?: IDBFactory): Promise<string | null> {
  const db = await keyDatabase(indexedDBValue)
  return new Promise((resolve, reject) => {
    const tx = db.transaction("keys", "readonly")
    const request = tx.objectStore("keys").get(name)
    request.onsuccess = () => {
      db.close()
      const value = request.result
      if (value === undefined || value === null) {
        resolve(null)
        return
      }
      if (!validToken(value, MAX_CONTENT_KEY_ID_BYTES)) {
        reject(new TypeError("bad stored pairing key id"))
        return
      }
      resolve(value)
    }
    request.onerror = () => { db.close(); reject(request.error) }
  })
}

export async function storeHealthHandover<T extends HealthHandoverRecord>(
  name: string,
  record: T,
  indexedDBValue?: IDBFactory,
): Promise<T> {
  if (typeof name !== "string" || !name) throw new TypeError("handover storage name is missing")
  if (
    !record || !record.hkdfKey || record.hkdfKey.extractable !== false ||
    !record.masterKey || record.masterKey.extractable !== false
  ) {
    throw new TypeError("only non-extractable handover CryptoKeys are stored")
  }
  const db = await keyDatabase(indexedDBValue)
  return new Promise((resolve, reject) => {
    const tx = db.transaction("keys", "readwrite")
    const keys = tx.objectStore("keys")
    const previous = keys.get(name)
    previous.onsuccess = () => {
      const old = previous.result as HealthHandoverRecord | undefined
      if (
        old && (
          !Number.isSafeInteger(old.contentKeyEpoch) || old.contentKeyEpoch < 1 ||
          !Number.isSafeInteger(old.identityEpoch) || old.identityEpoch < 0 ||
          old.accountID !== record.accountID || old.machineID !== record.machineID ||
          record.contentKeyEpoch < old.contentKeyEpoch || record.identityEpoch < old.identityEpoch ||
          (record.contentKeyEpoch === old.contentKeyEpoch && old.contentKeyID && old.contentKeyID !== record.contentKeyID) ||
          (old.machineSigningKey && old.machineSigningKey !== record.machineSigningKey)
        )
      ) {
        tx.abort()
        return
      }
      keys.put(record, name)
    }
    previous.onerror = () => { tx.abort() }
    tx.oncomplete = () => { db.close(); resolve(record) }
    tx.onerror = () => { db.close(); reject(tx.error) }
    tx.onabort = tx.onerror
  })
}

export async function loadHealthHandover(
  name: string,
  indexedDBValue?: IDBFactory,
): Promise<HealthHandoverRecord | null> {
  const db = await keyDatabase(indexedDBValue)
  return new Promise((resolve, reject) => {
    const tx = db.transaction("keys", "readonly")
    const request = tx.objectStore("keys").get(name)
    request.onsuccess = () => { db.close(); resolve((request.result as HealthHandoverRecord | undefined) || null) }
    request.onerror = () => { db.close(); reject(request.error) }
  })
}

/** Remove every handover record whose name starts with `prefix` (one account's). */
export async function deleteHealthHandovers(prefix: string, indexedDBValue?: IDBFactory): Promise<void> {
  if (typeof prefix !== "string" || !prefix) throw new TypeError("handover storage prefix is missing")
  const db = await keyDatabase(indexedDBValue)
  return new Promise((resolve, reject) => {
    const tx = db.transaction("keys", "readwrite")
    tx.objectStore("keys").delete(IDBKeyRange.bound(prefix, prefix + "\uffff"))
    tx.oncomplete = () => { db.close(); resolve() }
    tx.onerror = () => { db.close(); reject(tx.error) }
    tx.onabort = tx.onerror
  })
}

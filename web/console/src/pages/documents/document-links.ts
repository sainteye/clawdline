import { LOCAL_MACHINE } from "../../cloud/client-identity.ts"
import { base64Bytes } from "../../cloud/crypto.ts"

export const DOCUMENT_MAX_BYTES = 2 * 1024 * 1024
export const CANONICAL_DOCUMENT_ORIGIN = "https://app.clawdline.com"
const DOCUMENT_MAX_PATH = 512
const DOCUMENT_MAX_DEPTH = 6
const DOCUMENT_MAX_LIST = 200
const DOCUMENT_EXTENSIONS = new Set(["md", "markdown", "txt", "html", "mp4"])
export const VIDEO_MAX_BYTES = 33554432
export const VIDEO_CHUNK_BYTES = 524288
const TASK_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i
const utf8 = new TextEncoder()

export interface DocumentIdentity {
  machine: string
  session: string
}

export type DocumentLocator = DocumentIdentity & { path: string } &
  ({ scope: "project"; task?: never } | { scope: "task"; task: string })

export type DocumentListRow = DocumentLocator & { bytes: number; modified: number; title?: string }
type DocumentMediaType = "text/markdown; charset=utf-8" | "text/plain; charset=utf-8" | "text/html; charset=utf-8"
export type TextDocument = DocumentLocator & { media_type: DocumentMediaType; byte_count: number; text: string }

export function documentError(code: string, message: string): Error & { code: string } {
  return Object.assign(new Error(message), { code })
}

export function isVideoPath(path: unknown): boolean {
  return typeof path === "string" && /\.mp4$/i.test(path)
}

function isObject(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value)
}

function exactKeys(value: object, keys: string[]): boolean {
  const found = Object.keys(value)
  return found.length === keys.length && found.every(key => keys.includes(key))
}

function textIdentity(value: unknown, name: string): string {
  if (typeof value !== "string" || !value || utf8.encode(value).length > 128 ||
    /[\u0000-\u001f\u007f-\u009f]/.test(value)) {
    throw new TypeError("document locator has an invalid " + name)
  }
  return value
}

export function normalizeDocumentIdentity(value: unknown): DocumentIdentity {
  if (!isObject(value) || !exactKeys(value, ["machine", "session"])) {
    throw new TypeError("document list needs an explicit machine and session")
  }
  return { machine: textIdentity(value.machine, "machine"), session: textIdentity(value.session, "session") }
}

/** Resolve the shared Session row key, refusing to choose between machines. */
export function documentIdentityForSession(rows: unknown, id: string, transportKind: string): DocumentIdentity {
  if (!Array.isArray(rows) || typeof id !== "string" || !id) {
    throw documentError("not_found", "this session is not in the document inventory")
  }
  let identity: DocumentIdentity | undefined
  let ambiguous = false
  for (const row of rows as unknown[]) {
    if (!isObject(row) || (row.id !== id && row.session !== id)) continue
    const candidate = row.identity || (transportKind !== "cloud" && { machine: LOCAL_MACHINE, session: row.session || row.id })
    if (!candidate) {
      throw documentError("cloud_session_identity_missing", "the Cloud session row carries no explicit machine identity")
    }
    let normalized: DocumentIdentity
    try {
      normalized = normalizeDocumentIdentity(candidate)
    } catch {
      throw documentError("cloud_session_identity_missing", "the Cloud session row carries an invalid machine identity")
    }
    // Validate every matching row before deciding whether the result is ambiguous.
    if (identity && (identity.machine !== normalized.machine || identity.session !== normalized.session)) {
      ambiguous = true
    }
    identity = normalized
  }
  if (ambiguous) throw documentError("cloud_session_ambiguous", "more than one machine published this session id")
  if (identity) return identity
  throw documentError("not_found", "this session is not in the document inventory")
}

function documentPath(value: unknown): string {
  if (typeof value !== "string" || !value || utf8.encode(value).length > DOCUMENT_MAX_PATH ||
    value.startsWith("/") || /[\u0000-\u001f\u007f-\u009f]/.test(value)) {
    throw new TypeError("document locator has an invalid path")
  }
  const parts = value.split("/")
  if (parts.length > DOCUMENT_MAX_DEPTH || parts.some(part => !part || part.startsWith("."))) {
    throw new TypeError("document locator has an invalid path")
  }
  const name = parts[parts.length - 1]
  const dot = name.lastIndexOf(".")
  if (dot <= 0 || !DOCUMENT_EXTENSIONS.has(name.slice(dot + 1).toLowerCase())) {
    throw new TypeError("document locator has an invalid path")
  }
  return value
}

/** Only identity fields may cross the publication-link boundary. */
export function normalizeDocumentLocator(value: unknown): DocumentLocator {
  if (!isObject(value)) throw new TypeError("document locator must be an object")
  const { scope, task } = value
  if (scope !== "project" && scope !== "task") throw new TypeError("document locator has an invalid scope")
  const keys = ["machine", "session", "scope", "path"]
  if (scope === "task") keys.push("task")
  if (!exactKeys(value, keys)) throw new TypeError("document locator carries fields outside its identity")
  const identity = { machine: textIdentity(value.machine, "machine"), session: textIdentity(value.session, "session") }
  if (scope === "project") return { ...identity, scope, path: documentPath(value.path) }
  if (typeof task !== "string" || !TASK_ID.test(task)) throw new TypeError("document locator has an invalid task")
  return { ...identity, scope, task, path: documentPath(value.path) }
}

export function documentHash(value: unknown): string {
  const { machine, session, scope, task, path } = normalizeDocumentLocator(value)
  return "#" + new URLSearchParams({ document: "1", machine, session, scope, ...(scope === "task" ? { task } : {}), path })
}

/** Parse a whole fragment, rejecting both extra and repeated fields. */
export function documentLocatorFromHash(hash: string): DocumentLocator | null {
  const fields = new URLSearchParams(String(hash || "").replace(/^#/, ""))
  const scope = fields.get("scope")
  const wanted = ["document", "machine", "session", "scope", "path"]
  if (scope === "task") wanted.push("task")
  if (fields.get("document") !== "1" || Array.from(fields.keys()).length !== wanted.length ||
    wanted.some(key => fields.getAll(key).length !== 1)) return null
  const { document: _, ...locator } = Object.fromEntries(fields)
  try { return normalizeDocumentLocator(locator) } catch { return null }
}

export function hasDocumentIntent(hash: string): boolean {
  return /(?:^|[#&])document=/.test(String(hash || ""))
}

/** Videos have the same publication address and open above the Session. */
export function hasDocumentPageIntent(hash: string): boolean {
  return hasDocumentIntent(hash) && !isVideoPath(documentLocatorFromHash(hash)?.path)
}

export function documentShareURL(origin: string | null, value: unknown): string {
  let locator: DocumentLocator
  let url: URL
  try {
    locator = normalizeDocumentLocator(value)
    url = new URL(origin ?? "")
  } catch {
    throw documentError("document_share_unavailable", "the canonical Cloud document link could not be constructed")
  }
  if (url.origin !== CANONICAL_DOCUMENT_ORIGIN || locator.machine === LOCAL_MACHINE) {
    throw documentError("document_share_unavailable", "only a Cloud document with an explicit machine identity can be shared across devices")
  }
  return CANONICAL_DOCUMENT_ORIGIN + "/" + documentHash(locator)
}

function listingRow(row: unknown, identity: DocumentIdentity): DocumentListRow {
  if (!isObject(row)) throw new TypeError("document listing metadata is malformed")
  const { scope, path, task, bytes, modified, title } = row
  const keys = ["scope", "path", "bytes", "modified"]
  if (scope === "task") keys.push("task", "title")
  if (!exactKeys(row, keys)) throw new TypeError("document listing metadata carries an unknown field")
  if (typeof bytes !== "number" || !Number.isSafeInteger(bytes) || bytes < 0 ||
    bytes > (isVideoPath(path) ? VIDEO_MAX_BYTES : DOCUMENT_MAX_BYTES) ||
    typeof modified !== "number" || !Number.isFinite(modified)) {
    throw new TypeError("document listing metadata has invalid bounds")
  }
  const locator = normalizeDocumentLocator({ ...identity, scope, path, ...(scope === "task" ? { task } : {}) })
  if (scope !== "task") return { ...locator, bytes, modified }
  if (typeof title !== "string" || title.length > 300) {
    throw new TypeError("document listing metadata has an invalid title")
  }
  return { ...locator, bytes, modified, title }
}

function listingRows(body: unknown, error: string): unknown[] {
  if (!isObject(body) || !exactKeys(body, ["documents"]) ||
    !Array.isArray(body.documents) || body.documents.length > DOCUMENT_MAX_LIST) throw new TypeError(error)
  return body.documents
}

export function documentListing(body: unknown, identity: unknown): { documents: DocumentListRow[] } {
  const rows = listingRows(body, "document listing metadata is malformed")
  const fleet = normalizeDocumentIdentity(identity)
  return { documents: rows.map(row => listingRow(row, fleet)) }
}

/** Translate the local route's richer rows, dropping their private HTTP addresses. */
export function localDocumentListing(body: unknown, identity: unknown): { documents: DocumentListRow[] } {
  const rows = listingRows(body, "local document listing is malformed").map(row => {
    if (!isObject(row) || typeof row.url !== "string" || !row.url.startsWith("/") || row.label !== row.path) {
      throw new TypeError("local document metadata is malformed")
    }
    const keys = ["source", "path", "label", "bytes", "modified", "url"]
    if (row.source === "task") keys.push("task")
    if (!exactKeys(row, keys)) throw new TypeError("local document metadata carries an unknown field")
    const fields = { scope: row.source, path: row.path, bytes: row.bytes, modified: row.modified }
    if (row.source !== "task") return fields
    if (!isObject(row.task) || !exactKeys(row.task, ["id", "title"])) {
      throw new TypeError("local task document metadata is malformed")
    }
    return { ...fields, task: row.task.id, title: row.task.title }
  })
  return documentListing({ documents: rows }, identity)
}

function isDocumentMediaType(value: unknown): value is DocumentMediaType {
  return value === "text/markdown; charset=utf-8" || value === "text/plain; charset=utf-8" ||
    value === "text/html; charset=utf-8"
}

/** Decode an encrypted answer only after its media type, identity and count agree. */
export function documentAnswer(wanted: unknown, body: unknown): TextDocument {
  const locator = normalizeDocumentLocator(wanted)
  if (!isObject(body)) throw new TypeError("document answer is malformed")
  const keys = ["scope", "path", "media_type", "byte_count", "data"]
  if (locator.scope === "task") keys.push("task")
  const { scope, path, task, media_type, byte_count, data } = body
  if (!exactKeys(body, keys) || scope !== locator.scope || path !== locator.path ||
    (locator.scope === "task" && task !== locator.task) || !isDocumentMediaType(media_type) ||
    typeof byte_count !== "number" || !Number.isSafeInteger(byte_count) || byte_count < 0 ||
    byte_count > DOCUMENT_MAX_BYTES || typeof data !== "string") {
    throw new TypeError("document answer does not match the requested document")
  }
  let bytes: Uint8Array
  try { bytes = base64Bytes(data, "document data") }
  catch { throw new TypeError("document answer data is not canonical base64") }
  if (bytes.length !== byte_count) throw new TypeError("document answer does not carry the bytes it counts")
  return documentBytesAnswer(locator, media_type, bytes)
}

/** Validate local HTTP bytes against the same boundary as an encrypted answer. */
export function documentBytesAnswer(wanted: unknown, mediaType: string, bytes: Uint8Array): TextDocument {
  const locator = normalizeDocumentLocator(wanted)
  if (!isDocumentMediaType(mediaType)) throw new TypeError("document answer has an unsupported media type")
  if (bytes.length > DOCUMENT_MAX_BYTES) throw new TypeError("document answer is too large")
  let text: string
  try { text = new TextDecoder("utf-8", { fatal: true }).decode(bytes) }
  catch { throw new TypeError("document answer is not UTF-8 text") }
  return { ...locator, media_type: mediaType, byte_count: bytes.length, text }
}

/** Prefer the native share sheet, with clipboard as the user-gesture fallback. */
export async function shareDocument(locator: DocumentLocator, title: string, origin: string, nav: Navigator): Promise<"shared" | "copied"> {
  const url = documentShareURL(origin, locator)
  if (typeof nav.share === "function") {
    try { await nav.share({ title: title || locator.path, url }); return "shared" }
    catch { /* a cancelled or unavailable share sheet can still copy */ }
  }
  if (typeof nav.clipboard?.writeText !== "function") {
    throw documentError("document_share_unavailable", "This browser cannot share or copy the document link.")
  }
  await nav.clipboard.writeText(url)
  return "copied"
}

import { isRefusal, makeJSONFetch, RefusalError } from "@clawdline/core/refusal"
import { catalogWord } from "../../catalog.ts"
import { LOCAL_MACHINE } from "../../cloud/client-identity.ts"
import {
  documentBytesAnswer, documentError, localDocumentListing, normalizeDocumentLocator,
  type DocumentIdentity, type DocumentListRow, type DocumentLocator, type TextDocument,
} from "./document-links.ts"

export const hostedDocuments = !!import.meta.env.VITE_HOSTED_CONSOLE

function documentSessionPath({ machine, session }: DocumentIdentity): string {
  if (hostedDocuments === (machine === LOCAL_MACHINE)) {
    throw documentError("document_machine_mismatch", "This document belongs to another machine.")
  }
  return "/v1/sessions/" + encodeURIComponent(session) + "/documents"
}

function machineQuery(machine: string): string {
  return hostedDocuments ? "?machine=" + encodeURIComponent(machine) : ""
}

function documentReadPath(locator: DocumentLocator): string {
  const root = documentSessionPath(locator)
  const task = locator.scope === "task" ? encodeURIComponent(locator.task) + "/" : ""
  return `${root}/${locator.scope}/${task}${locator.path.split("/").map(encodeURIComponent).join("/")}${machineQuery(locator.machine)}`
}

const jsonFetch = makeJSONFetch({
  words: {
    offline: catalogWord("legacy", "webOffline"),
    requestFailed: catalogWord("legacy", "webRequestFailed"),
    notJSON: catalogWord("legacy", "webRequestFailed"),
  },
  defaults: { cache: "no-store" },
  invalidJSONCode: "bad_payload",
  allowFalsyJSON: true,
})

export async function listPublishedDocuments(identity: DocumentIdentity): Promise<{ rows: DocumentListRow[]; truncated: string | null }> {
  let truncated: string | null = null
  const body = await jsonFetch<unknown>(documentSessionPath(identity) + machineQuery(identity.machine), undefined, response => {
    truncated = response.headers.get("X-Clawdline-Truncated")
  })
  const { documents: rows } = hostedDocuments ? cloudDocumentListing(body, identity) : localDocumentListing(body, identity)
  return { rows, truncated }
}

// The hosted HTTP route supplies the machine out of band and omits the private local URL.
function cloudDocumentListing(body: unknown, identity: DocumentIdentity): { documents: DocumentListRow[] } {
  const invalid = () => documentError("bad_payload", "The document listing is invalid.")
  if (!body || typeof body !== "object" || Object.keys(body).length !== 1 ||
    !("documents" in body) || !Array.isArray(body.documents)) throw invalid()
  return { documents: body.documents.map((raw: unknown) => {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) throw invalid()
    const { scope, path, task, bytes, modified, title } = raw as Record<string, unknown>
    const locator = normalizeDocumentLocator({ ...identity, scope, path, ...(scope === "task" ? { task } : {}) })
    if (typeof bytes !== "number" || !Number.isSafeInteger(bytes) || bytes < 0 ||
      typeof modified !== "number" || !Number.isFinite(modified)) throw invalid()
    return { ...locator, bytes, modified, ...(typeof title === "string" ? { title } : {}) }
  }) }
}

function responseFailure(response: Response, body: unknown): Error {
  if (isRefusal(body)) {
    const code = typeof body.error === "string" ? body.error : body.error.code
    if (code) {
      const detail = typeof body.error === "string" ? ("detail" in body && body.detail) : body.error.message
      const key = typeof body.error === "string" ? ("detail_key" in body && body.detail_key) : body.error.detail_key
      return typeof detail === "string" || typeof key === "string"
        ? new RefusalError(response.status, body) : documentError(code, code)
    }
  }
  return documentError("http_" + response.status, response.statusText || catalogWord("legacy", "webRequestFailed"))
}

export async function readPublishedDocument(locator: DocumentLocator, signal: AbortSignal): Promise<TextDocument> {
  const path = documentReadPath(locator)
  let response: Response
  try {
    response = await fetch(path, { cache: "no-store", signal })
  } catch {
    throw documentError("offline", catalogWord("legacy", "webOffline"))
  }
  if (!response.ok) throw responseFailure(response, await response.json().catch(() => null))
  const bytes = new Uint8Array(await response.arrayBuffer())
  try {
    return documentBytesAnswer(locator, response.headers.get("content-type") || "", bytes)
  } catch (error) {
    throw Object.assign(error as TypeError, { code: "bad_payload" })
  }
}

/** Bind all reads of a video to one locator, revision-aware request, and cancellation signal. */
export function documentChunkReader(locator: DocumentLocator, signal: AbortSignal): (offset: number, revision: string) => Promise<unknown> {
  const path = documentReadPath(locator)
  const separator = hostedDocuments ? "&" : "?"
  return async (offset, revision) => {
    const query = new URLSearchParams({ offset: String(offset), revision })
    const response = await fetch(path + separator + query, { cache: "no-store", signal })
    const body: unknown = await response.json()
    if (!response.ok) throw responseFailure(response, body)
    return body
  }
}

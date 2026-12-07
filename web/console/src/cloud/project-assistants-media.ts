import type * as W from "@clawdline/contract"
import { base64Bytes } from "./crypto.ts"
import type { ArtifactAssetRequest, ArtifactAssetResult, OutputThumbRequest } from "../project-assistants/client.js"
import { failure, notSent } from "../project-assistants/client.ts"

const ALLOWED_IMAGE_TYPES = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"])

export interface MediaTransportContext {
  readonly accountKey: string
  readonly apiLevel: number | undefined
  readonly minLevel: number
  check: (signal: AbortSignal, write: boolean, fresh: boolean, minimum: number) => void
  recheck: (signal: AbortSignal, write: boolean, fresh: boolean, minimum: number, response: Response) => void
  transport: (input: string, init?: RequestInit) => Promise<Response>
  requestGet: <T>(path: string, signal: AbortSignal, minimum: number) => Promise<T>
  sourceFailure: (value: unknown) => boolean
  transportFailure: (code: "pa_offline" | "pa_unsupported", cause: unknown) => Error
}

async function sha256Hex(bytes: Uint8Array<ArrayBuffer>): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", bytes)
  return Array.from(new Uint8Array(digest)).map(b => b.toString(16).padStart(2, "0")).join("")
}

async function localBinaryResponse(ctx: MediaTransportContext, path: string, signal: AbortSignal, accept?: string): Promise<Response> {
  try { ctx.check(signal, false, true, ctx.minLevel) } catch (error) { throw notSent(error) }
  let response: Response
  try {
    response = await ctx.transport(path, {
      method: "GET",
      signal,
      cache: "no-store",
      ...(accept ? { headers: { Accept: accept } } : {}),
    })
  } catch (error) {
    if (ctx.sourceFailure(error)) throw error
    throw ctx.transportFailure("pa_offline", error)
  }
  ctx.recheck(signal, false, true, ctx.minLevel, response)
  return response
}

async function throwBinaryFailure(ctx: MediaTransportContext, response: Response): Promise<never> {
  let answer: unknown
  try { answer = await response.json() } catch { answer = undefined }
  if (ctx.sourceFailure(answer)) throw answer
  throw ctx.transportFailure(response.status === 501 ? "pa_unsupported" : "pa_offline", answer)
}

function responseContentType(response: Response): string {
  return (response.headers.get("Content-Type") ?? "").split(";")[0].trim().toLowerCase()
}

function cloudBinaryBytes(data: string, count: number, field: string): Uint8Array<ArrayBuffer> {
  if (!Number.isSafeInteger(count) || count <= 0) throw failure("pa_invalid")
  let bytes: Uint8Array
  try { bytes = base64Bytes(data, field) } catch { throw failure("pa_invalid") }
  if (bytes.length !== count) throw failure("pa_invalid")
  return new Uint8Array(bytes)
}

export async function fetchAttachment(
  ctx: MediaTransportContext, path: string, id: string, signal: AbortSignal,
): Promise<Blob> {
  let type: string
  let bytes: Uint8Array<ArrayBuffer>
  if (ctx.accountKey === "local") {
    const response = await localBinaryResponse(ctx, path, signal)
    type = responseContentType(response)
    if (!response.ok || !type.startsWith("image/")) await throwBinaryFailure(ctx, response)
    if (!ALLOWED_IMAGE_TYPES.has(type)) throw failure("pa_invalid")
    bytes = new Uint8Array(await response.arrayBuffer())
    if (!bytes.length) throw failure("pa_invalid")
  } else {
    const answer = await ctx.requestGet<{
      contract_version: string; id: string; media_type: string; byte_count: number; data: string
    }>(path, signal, ctx.minLevel)
    type = answer.media_type
    if (answer.contract_version !== "project-assistants.v1" || answer.id !== id || !ALLOWED_IMAGE_TYPES.has(type))
      throw failure("pa_invalid")
    bytes = cloudBinaryBytes(answer.data, answer.byte_count, "attachment")
  }
  const digest = await sha256Hex(bytes)
  ctx.check(signal, false, false, ctx.minLevel)
  if (digest !== id) throw failure("pa_invalid")
  return new Blob([bytes], { type })
}

export async function fetchOutputRaw(
  ctx: MediaTransportContext,
  path: string,
  r: { artifact_id?: string; id?: string },
  signal: AbortSignal,
): Promise<{ output: W.ProjectAssistantOutput; blob: Blob }> {
  if (ctx.accountKey !== "local" || (ctx.apiLevel ?? 0) < ctx.minLevel) throw notSent(failure("pa_unsupported"))
  const response = await localBinaryResponse(ctx, path, signal)
  if (!response.ok) await throwBinaryFailure(ctx, response)
  const metaHeader = response.headers.get("X-Clawdline-Output-Meta") ?? ""
  if (!metaHeader) throw failure("pa_invalid")
  let out: W.ProjectAssistantOutput
  try {
    const metaBytes = base64Bytes(metaHeader, "output_meta")
    out = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(metaBytes)) as W.ProjectAssistantOutput
  } catch { throw failure("pa_invalid") }
  if (!out || typeof out.sha256 !== "string" || !/^[0-9a-f]{64}$/.test(out.sha256) || !Number.isSafeInteger(out.bytes) || out.bytes < 0) {
    throw failure("pa_invalid")
  }
  if (r.artifact_id ? out.artifact_id !== r.artifact_id : out.id !== r.id) throw failure("pa_scope_denied")
  const bytes = new Uint8Array(await response.arrayBuffer())
  if (bytes.length !== out.bytes) throw failure("pa_invalid")
  const digest = await sha256Hex(bytes)
  ctx.check(signal, false, false, ctx.minLevel)
  if (digest !== out.sha256) throw failure("pa_invalid")
  const type = responseContentType(response) || (out.artifact_id ? "text/html" : "application/octet-stream")
  return { output: out, blob: new Blob([bytes], { type }) }
}

export async function fetchOutputThumb(
  ctx: MediaTransportContext,
  path: string,
  _r: OutputThumbRequest,
  signal: AbortSignal,
): Promise<Blob> {
  if (ctx.accountKey === "local") {
    const response = await localBinaryResponse(ctx, path, signal, "image/jpeg")
    if (!response.ok || responseContentType(response) !== "image/jpeg") await throwBinaryFailure(ctx, response)
    const bytes = new Uint8Array(await response.arrayBuffer())
    ctx.check(signal, false, false, ctx.minLevel)
    if (!bytes.length) throw failure("pa_invalid")
    return new Blob([bytes], { type: "image/jpeg" })
  }
  const answer = await ctx.requestGet<{ contract_version: string; media_type: string; bytes: number; data: string }>(
    path, signal, ctx.minLevel,
  )
  if (answer.contract_version !== "project-assistants.v1" || answer.media_type !== "image/jpeg") throw failure("pa_invalid")
  return new Blob([cloudBinaryBytes(answer.data, answer.bytes, "output_thumb")], { type: "image/jpeg" })
}

export async function fetchArtifactAsset(
  ctx: MediaTransportContext,
  path: string,
  r: ArtifactAssetRequest,
  signal: AbortSignal,
): Promise<ArtifactAssetResult> {
  if (ctx.accountKey === "local") {
    const response = await localBinaryResponse(ctx, path, signal, "application/octet-stream")
    const type = responseContentType(response)
    if (!response.ok || !ALLOWED_IMAGE_TYPES.has(type)) await throwBinaryFailure(ctx, response)
    const variant = response.headers.get("X-Clawdline-Asset-Variant") === "preview" ? "preview" : "full"
    const bytes = new Uint8Array(await response.arrayBuffer())
    if (!bytes.length) throw failure("pa_invalid")
    if (variant === "full" && await sha256Hex(bytes) !== r.asset_sha256) throw failure("pa_invalid")
    ctx.check(signal, false, false, ctx.minLevel)
    return { blob: new Blob([bytes], { type }), mediaType: type, variant }
  }
  const answer = await ctx.requestGet<{
    contract_version: string
    output_sha256: string
    asset_sha256: string
    media_type: string
    variant: "preview" | "full"
    bytes: number
    data: string
  }>(path, signal, ctx.minLevel)
  const invalid = answer.contract_version !== "project-assistants.v1"
    || answer.output_sha256 !== r.output_sha256
    || answer.asset_sha256 !== r.asset_sha256
    || !ALLOWED_IMAGE_TYPES.has(answer.media_type)
    || (answer.variant !== "preview" && answer.variant !== "full")
  if (invalid) throw failure("pa_invalid")
  const bytes = cloudBinaryBytes(answer.data, answer.bytes, "artifact_asset")
  if (answer.variant === "full") {
    const digest = await sha256Hex(bytes)
    ctx.check(signal, false, false, ctx.minLevel)
    if (digest !== r.asset_sha256) throw failure("pa_invalid")
  }
  return { blob: new Blob([bytes], { type: answer.media_type }), mediaType: answer.media_type, variant: answer.variant }
}

import type { CarriedWord } from "./carry.ts"
import type { CloudWriteClient } from "./cloud-client-contract.ts"
import type { RelayWriter } from "./relay-writer.ts"
import { machineCommands } from "./machine-commands.ts"
import type { ComputerRoute, WriteRoute } from "./relay-write-routes.ts"

// One admitted request may wait behind one turn, and each turn may try two
// 30-second CLIs. Ten seconds leaves the relay enough room to deliver either
// the draft or its typed refusal after that worst-case 120-second path.
export const INTENT_TIMEOUT_MS = 130_000

/** Refusals that hand a call pass request on to the next machine (`copilotSession`). */
export const COPILOT_PASSES_ON: ReadonlySet<string> = new Set([
  "copilot_key_missing",
  "unknown_command",
  "cloud_feature_unavailable",
  "cloud_machine_unsupported",
  "offline",
])

export type SessionContentTarget = { machineID: string; sessionID: string; executionGeneration: string }

export type NonComputerWriteRoute = Exclude<WriteRoute, ComputerRoute | { op: "uncarried" }>

export type WriteContext = ReturnType<RelayWriter["writeContext"]>

export type WriteHandler<K extends NonComputerWriteRoute["op"]> = (
  ctx: WriteContext,
  route: Extract<NonComputerWriteRoute, { op: K }>,
) => Promise<unknown>

export type WriteHandlerTable<K extends NonComputerWriteRoute["op"]> = {
  [P in K]: WriteHandler<P>
}

export function declaredCommands(client: CloudWriteClient, machine: string): string[] | null {
  return machineCommands(client, machine).commands
}

export function requireRead(client: CloudWriteClient, word: string): NonNullable<CloudWriteClient["_read"]> {
  if (typeof client._read !== "function") throw failure("cloud_not_carried", word, 501)
  return client._read.bind(client)
}

export function requireMachineRequest(client: CloudWriteClient, word: string): NonNullable<CloudWriteClient["_machineRequest"]> {
  if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", word, 501)
  return client._machineRequest.bind(client)
}

export function requireMachineRequestAs(client: CloudWriteClient, word: string): NonNullable<CloudWriteClient["_machineRequestAs"]> {
  if (typeof client._machineRequestAs !== "function") throw failure("cloud_not_carried", word, 501)
  return client._machineRequestAs.bind(client)
}

export function resolvePlace(client: CloudWriteClient, value: unknown, notCarriedMessage: string): { machine: string; id: string; path: string } {
  if (typeof client._place !== "function") throw failure("cloud_not_carried", notCarriedMessage, 501)
  return client._place(value)
}

export function resolveLocalPlace(
  client: CloudWriteClient,
  value: unknown,
  expectedMachine: string,
  word: string,
  mismatchMessage = "this Project belongs to another machine",
): { machine: string; id: string; path: string } {
  const place = resolvePlace(client, value, word)
  if (place.machine !== expectedMachine) throw failure("cloud_project_machine_mismatch", mismatchMessage, 409)
  return place
}

/** Execute an admitted action with the key held by its caller, if the route accepts one. */
export function machineAction(
  ctx: WriteContext, route: { word: CarriedWord }, body: Record<string, unknown>, machine?: string,
): Promise<unknown> {
  return ctx.machineWorkV2(ctx.client, route.word, body, headerOf(ctx.init, "idempotency-key"), machine)
}

export function rejectAnyQuery(url: URL, suffix = ""): void {
  for (const [key] of url.searchParams) {
    throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud${suffix}.`, 501)
  }
}

export function requireIdempotencyKey(
  init: RequestInit | undefined,
  message = "This action needs an Idempotency-Key.",
  code = "idempotency_key_required",
  trim = false,
): string {
  const request = headerOf(init, "idempotency-key")
  if (trim ? !request.trim() : !request) throw failure(code, message, 400)
  return request
}

export async function admitIndexBuild(ctx: WriteContext): Promise<void> {
  if (ctx.client.allowWrites !== true) throw failure("send_disabled", "Building an index needs send access to this machine.", 403)
  if (ctx.url.searchParams.size || Object.keys(await bodyOf(ctx.init)).length) {
    throw failure("bad_request", "An index build accepts only an empty JSON object.", 400)
  }
}

export async function bodyOf(init?: RequestInit, objectOnly = false): Promise<Record<string, unknown>> {
  const raw = init?.body
  if (raw == null) return {}
  const text = typeof raw === "string" ? raw : await new Response(raw).text()
  if (!text) return {}
  try {
    const parsed = JSON.parse(text) as unknown
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) return parsed as Record<string, unknown>
  } catch {
    throw failure("bad_request", "that body is not JSON", 400)
  }
  if (objectOnly) throw failure("bad_request", "This request needs a JSON object.", 400)
  return {}
}

export function headerOf(init: RequestInit | undefined, name: string): string {
  const headers = init?.headers
  if (!headers) return ""
  if (headers instanceof Headers) return headers.get(name) ?? ""
  if (Array.isArray(headers)) return headers.find(([k]) => k.toLowerCase() === name)?.[1] ?? ""
  for (const [k, v] of Object.entries(headers)) if (k.toLowerCase() === name) return String(v)
  return ""
}

export function failure(code: string, message: string, status: number): Error & { code: string; status: number; layer: string } {
  return Object.assign(new Error(message), { code, status, layer: "browser" })
}

export { json } from "./relay-response.ts"

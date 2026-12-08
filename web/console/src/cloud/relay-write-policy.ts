import type { CarriedWord } from "./carry.ts"
import {
  bodyOf, failure, headerOf, rejectAnyQuery, requireIdempotencyKey, requireMachineRequest,
  requireMachineRequestAs, resolveLocalPlace, type WriteContext,
} from "./relay-write-helpers.ts"
import { unopenedMachine } from "./unopened-read.ts"
import { isVoiceCall } from "./voice-call.ts"

type Fields = Record<string, unknown>
type RouteField = "project" | "file" | "id" | "entry" | "image" | "decision" | "terminal" | "action" | "worktree" | "schedule"
type MachineScope = "page" | "query" | "named" | "call" | "voice-call" | "unopened" | "unopened-call"
type QueryPolicy = "none" | "read-locally" | "change-locally" | ((ctx: WriteContext) => void)
type BodyPolicy = "raw" | "changes" | "item" | "work" | "connection" | ((ctx: WriteContext) => Fields | Promise<Fields>)

export type WritePolicy = {
  scope?: MachineScope
  query?: QueryPolicy
  fields?: readonly RouteField[] | Partial<Record<RouteField, RouteField>>
  body?: BodyPolicy
  idempotency?: string
} & (
  | { kind: "read"; signal?: boolean; queryFields?: (ctx: WriteContext) => Fields }
  | { kind: "action" | "direct-action" | "keyed-action" }
  | { kind: "project"; queryError: string; badQuery?: boolean; idempotency: string }
)

export const machineReadPolicy = { kind: "read", query: "read-locally" } as const
export const machineChanges = { kind: "action", query: "change-locally", body: "changes", scope: "page" } as const
export const machineActionPolicy = { kind: "action", query: "none" } as const
export const machineBodyAction = { ...machineActionPolicy, body: "raw" } as const
export const keyedChanges = { ...machineActionPolicy, body: "changes", idempotency: "This operation needs an Idempotency-Key." } as const
export const workItemPolicy = { kind: "action", body: "item", scope: "query" } as const
export const sessionWorkPolicy = { kind: "action", body: "item" } as const

function scopedMachine(ctx: WriteContext, scope: MachineScope | undefined): string | undefined {
  switch (scope) {
    case "query": return ctx.url.searchParams.get("machine") || undefined
    case "named": return ctx.namedMachine(ctx.url)
    case "call": return ctx.callMachine(ctx.client)
    case "voice-call": return isVoiceCall(ctx.init) ? ctx.callMachine(ctx.client) : ctx.machine
    case "unopened": return unopenedMachine(ctx.init) ?? ctx.machine
    case "unopened-call": return unopenedMachine(ctx.init) ?? ctx.callMachine(ctx.client)
    case "page": return ctx.machine
  }
}

function validateQuery(ctx: WriteContext, query: QueryPolicy | undefined): void {
  if (typeof query === "function") query(ctx)
  else if (query) rejectAnyQuery(ctx.url, query === "none" ? "" :
    query === "read-locally" ? ": read it on the machine" : ": change it on the machine")
}

async function packetBody(ctx: WriteContext, policy: WritePolicy, route: { word: CarriedWord }, defaults: Fields = {}): Promise<Fields> {
  const fields = { ...defaults }
  const captures = route as Partial<Record<RouteField, string>>
  for (const [field, capture] of Array.isArray(policy.fields)
    ? policy.fields.map((key) => [key, key] as const)
    : Object.entries(policy.fields ?? {})) fields[field] = captures[capture as RouteField]
  if (typeof policy.body === "function") return { ...fields, ...await policy.body(ctx) }
  if (!policy.body) return fields
  const body = await bodyOf(ctx.init)
  return policy.body === "raw" ? { ...fields, ...body } : { ...fields, [policy.body]: body }
}

async function projectAction(ctx: WriteContext, route: { word: CarriedWord }, policy: Extract<WritePolicy, { kind: "project" }>) {
  const ask = requireMachineRequestAs(ctx.client, route.word)
  if (typeof ctx.client._place !== "function") throw failure("cloud_not_carried", route.word, 501)
  if (ctx.url.searchParams.size) {
    throw failure(policy.badQuery ? "bad_request" : "cloud_not_carried", policy.queryError, policy.badQuery ? 400 : 501)
  }
  const place = resolveLocalPlace(ctx.client, (route as { project?: string }).project, ctx.machine, route.word)
  const request = requireIdempotencyKey(ctx.init, policy.idempotency)
  return ask(request, place.machine, route.word, await packetBody(ctx, policy, route, { project: place.id }), "action")
}

export async function executeWritePolicy(ctx: WriteContext, route: { word: CarriedWord }, policy: WritePolicy): Promise<unknown> {
  if (policy.kind === "project") return projectAction(ctx, route, policy)
  if (policy.kind === "keyed-action") {
    const request = requireIdempotencyKey(ctx.init, `${route.word} needs an Idempotency-Key`, "bad_request")
    const ask = requireMachineRequestAs(ctx.client, route.word)
    return ask(request, ctx.machine, route.word, await packetBody(ctx, policy, route), "action")
  }
  const queryFields = policy.kind === "read" ? policy.queryFields?.(ctx) : undefined
  if (policy.kind === "action") {
    validateQuery(ctx, policy.query)
    const voiceTarget = policy.scope === "voice-call" ? scopedMachine(ctx, policy.scope) : undefined
    const request = policy.idempotency ? requireIdempotencyKey(ctx.init, policy.idempotency) : undefined
    const body = await packetBody(ctx, policy, route)
    return ctx.machineWorkV2(ctx.client, route.word, body, request ?? headerOf(ctx.init, "idempotency-key"),
      voiceTarget ?? scopedMachine(ctx, policy.scope))
  }
  const ask = requireMachineRequest(ctx.client, route.word)
  validateQuery(ctx, policy.query)
  const body = queryFields ?? await packetBody(ctx, policy, route)
  const machine = scopedMachine(ctx, policy.scope) ?? ctx.machine
  if (policy.kind === "direct-action") return ask(machine, route.word, body, "action")
  const signal = policy.kind === "read" && policy.signal !== false ? ctx.init?.signal : undefined
  return signal
    ? ask(machine, route.word, body, "read", undefined, { signal })
    : ask(machine, route.word, body, "read")
}

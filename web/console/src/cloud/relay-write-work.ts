import {
  bodyOf,
  failure,
  headerOf,
  rejectAnyQuery,
  requireMachineRequest,
  resolvePlace,
  type WriteContext,
  type WriteHandlerTable,
} from "./relay-write-helpers.ts"
import type { WriteRoute } from "./relay-write-routes.ts"

type WorkWriteOp =
  | "work-v2-image"
  | "board-command"
  | "work-v2-create"
  | "work-decision-answer"
  | "work-decision-dismiss"
  | "work-v2-edit"
  | "work-v2-item-action"
  | "work-v2-image-delete"
  | "work-v2-proposal-resolve"
  | "work-v2-todo-create"
  | "work-v2-todo-image-create"
  | "work-v2-todo-action"
  | "work-v2-human-intervention-action"

async function handleWorkV2Image(ctx: WriteContext, route: Extract<WriteRoute, { op: "work-v2-image" }>): Promise<unknown> {
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  // A card asks for the downscaled copy (`?size=thumb`) and only the full-size
  // viewer asks for the original; any unknown field or size is refused rather
  // than dropped so a thumbnail read never falls back to the full picture.
  const body: { id: string; size?: "thumb" } = { id: route.artifact }
  for (const [key, value] of ctx.url.searchParams) {
    if (key !== "size" || value !== "thumb") {
      throw failure("cloud_not_carried", `${ctx.url.pathname}?${key}=${key === "size" ? value : ""} is not carried over Clawdline Cloud: read it on the machine.`, 501)
    }
    body.size = "thumb"
  }
  const answer = await machineRequest(ctx.machine, route.word, body, "read") as {
    media_type?: unknown; data?: unknown
  }
  if (typeof answer.media_type !== "string" || typeof answer.data !== "string") {
    throw failure("malformed_answer", "the reference image answer had no bytes", 502)
  }
  const raw = atob(answer.data)
  return { media_type: answer.media_type, bytes: Uint8Array.from(raw, (c) => c.charCodeAt(0)) }
}

async function handleBoardCommand(ctx: WriteContext, route: Extract<WriteRoute, { op: "board-command" }>): Promise<unknown> {
  rejectAnyQuery(ctx.url, ": change it on the machine")
  const command = await bodyOf(ctx.init)
  const request = typeof command.requestId === "string" ? command.requestId : ""
  if (!request) throw failure("bad_request", "a Board command needs a requestId", 400)
  return ctx.machineWorkV2(ctx.client, route.word, { command }, request)
}

async function handleWorkV2Create(ctx: WriteContext, route: Extract<WriteRoute, { op: "work-v2-create" }>): Promise<unknown> {
  const item = await bodyOf(ctx.init)
  const place = resolvePlace(ctx.client, item.project_id, "the Cloud client cannot resolve this Project")
  const target = ctx.url.searchParams.get("machine") || ctx.machine
  if (place.machine !== target) {
    throw failure("cloud_project_machine_mismatch", "this Project belongs to another machine", 409)
  }
  return ctx.machineWorkV2(ctx.client, route.word, { item: { ...item, project_id: place.id } }, headerOf(ctx.init, "idempotency-key"), target)
}

async function handleWorkDecisionAnswer(ctx: WriteContext, route: Extract<WriteRoute, { op: "work-decision-answer" }>): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  if (Object.keys(body).length !== 1 || typeof body.answer !== "string" || !body.answer.trim() || body.answer.length > 4096) {
    throw failure("invalid_command", "A decision answer is required.", 400)
  }
  return ctx.machineWorkV2(ctx.client, route.word, { id: route.id, answer: body.answer }, headerOf(ctx.init, "idempotency-key"), ctx.url.searchParams.get("machine") || undefined)
}

async function handleWorkDecisionDismiss(ctx: WriteContext, route: Extract<WriteRoute, { op: "work-decision-dismiss" }>): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  if (Object.keys(body).length !== 0) throw failure("invalid_command", "A dismissal carries no answer.", 400)
  return ctx.machineWorkV2(ctx.client, route.word, { id: route.id }, headerOf(ctx.init, "idempotency-key"), ctx.url.searchParams.get("machine") || undefined)
}

export const WORK_WRITE_HANDLERS: WriteHandlerTable<WorkWriteOp> = {
  "work-v2-image": handleWorkV2Image,
  "board-command": handleBoardCommand,
  "work-v2-create": handleWorkV2Create,
  "work-decision-answer": handleWorkDecisionAnswer,
  "work-decision-dismiss": handleWorkDecisionDismiss,
  "work-v2-edit": async (ctx, route) =>
    ctx.machineWorkV2(ctx.client, route.word, { id: route.id, item: await bodyOf(ctx.init) }, headerOf(ctx.init, "idempotency-key"), ctx.url.searchParams.get("machine") || undefined),
  "work-v2-item-action": async (ctx, route) =>
    ctx.machineWorkV2(ctx.client, route.word, { id: route.id, item: await bodyOf(ctx.init) }, headerOf(ctx.init, "idempotency-key"), ctx.url.searchParams.get("machine") || undefined),
  "work-v2-image-delete": async (ctx, route) =>
    ctx.machineWorkV2(ctx.client, route.word, { id: route.id, image: route.image, item: await bodyOf(ctx.init) }, headerOf(ctx.init, "idempotency-key"), ctx.url.searchParams.get("machine") || undefined),
  "work-v2-proposal-resolve": async (ctx, route) =>
    ctx.machineWorkV2(ctx.client, route.word, { id: route.id, decision: route.decision, item: await bodyOf(ctx.init) }, headerOf(ctx.init, "idempotency-key"), ctx.url.searchParams.get("machine") || undefined),
  "work-v2-todo-create": async (ctx, route) =>
    ctx.machineWorkV2(ctx.client, route.word, { terminal: route.terminal, item: await bodyOf(ctx.init) }, headerOf(ctx.init, "idempotency-key")),
  "work-v2-todo-image-create": async (ctx, route) =>
    ctx.machineWorkV2(ctx.client, route.word, { terminal: route.terminal, id: route.id, item: await bodyOf(ctx.init) }, headerOf(ctx.init, "idempotency-key")),
  "work-v2-todo-action": async (ctx, route) =>
    ctx.machineWorkV2(ctx.client, route.word, { terminal: route.terminal, id: route.id, action: route.action, item: await bodyOf(ctx.init) }, headerOf(ctx.init, "idempotency-key")),
  "work-v2-human-intervention-action": async (ctx, route) =>
    ctx.machineWorkV2(ctx.client, route.word, { terminal: route.terminal, id: route.id, action: route.action, item: await bodyOf(ctx.init) }, headerOf(ctx.init, "idempotency-key")),
}

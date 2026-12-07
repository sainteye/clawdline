import {
  bodyOf,
  failure,
  headerOf,
  machineAction,
  rejectAnyQuery,
  requireMachineRequest,
  resolvePlace,
  type WriteContext,
  type NonComputerWriteRoute,
  type WriteHandler,
  type WriteHandlerTable,
} from "./relay-write-helpers.ts"
import type { WriteRoute } from "./relay-write-routes.ts"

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
  return machineAction(ctx, route, { id: route.id, answer: body.answer }, ctx.url.searchParams.get("machine") || undefined)
}

async function handleWorkDecisionDismiss(ctx: WriteContext, route: Extract<WriteRoute, { op: "work-decision-dismiss" }>): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  if (Object.keys(body).length !== 0) throw failure("invalid_command", "A dismissal carries no answer.", 400)
  return machineAction(ctx, route, { id: route.id }, ctx.url.searchParams.get("machine") || undefined)
}

function workItemAction<K extends NonComputerWriteRoute["op"]>(
  fields: (route: Extract<NonComputerWriteRoute, { op: K }>) => Record<string, unknown>,
  namedMachine = false,
): WriteHandler<K> {
  return async (ctx, route) => {
    const body = { ...fields(route), item: await bodyOf(ctx.init) }
    return machineAction(ctx, route, body, namedMachine ? ctx.url.searchParams.get("machine") || undefined : undefined)
  }
}

export const WORK_WRITE_HANDLERS = {
  "work-v2-image": handleWorkV2Image,
  "board-command": handleBoardCommand,
  "work-v2-create": handleWorkV2Create,
  "work-decision-answer": handleWorkDecisionAnswer,
  "work-decision-dismiss": handleWorkDecisionDismiss,
  "work-v2-edit": workItemAction<"work-v2-edit">(({ id }) => ({ id }), true),
  "work-v2-item-action": workItemAction<"work-v2-item-action">(({ id }) => ({ id }), true),
  "work-v2-image-delete": workItemAction<"work-v2-image-delete">(({ id, image }) => ({ id, image }), true),
  "work-v2-proposal-resolve": workItemAction<"work-v2-proposal-resolve">(({ id, decision }) => ({ id, decision }), true),
  "work-v2-todo-create": workItemAction<"work-v2-todo-create">(({ terminal }) => ({ terminal })),
  "work-v2-todo-image-create": workItemAction<"work-v2-todo-image-create">(({ terminal, id }) => ({ terminal, id })),
  "work-v2-todo-action": workItemAction<"work-v2-todo-action">(({ terminal, id, action }) => ({ terminal, id, action })),
  "work-v2-human-intervention-action": workItemAction<"work-v2-human-intervention-action">(({ terminal, id, action }) => ({ terminal, id, action })),
} satisfies Partial<WriteHandlerTable<NonComputerWriteRoute["op"]>>

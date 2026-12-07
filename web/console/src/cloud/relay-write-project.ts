import {
  admitIndexBuild,
  bodyOf,
  failure,
  rejectAnyQuery,
  requireIdempotencyKey,
  requireMachineRequest,
  requireMachineRequestAs,
  resolveLocalPlace,
  resolvePlace,
  type WriteContext,
  type NonComputerWriteRoute,
  type WriteHandlerTable,
} from "./relay-write-helpers.ts"
import type { WriteRoute } from "./relay-write-routes.ts"

async function handleScheduleCreate(ctx: WriteContext): Promise<unknown> {
  const schedule = await bodyOf(ctx.init)
  if (typeof ctx.client.createSchedule !== "function") throw failure("cloud_not_carried", "schedule-create", 501)
  return ctx.client.createSchedule(schedule)
}

async function handleScheduleUpdate(ctx: WriteContext, route: Extract<WriteRoute, { op: "schedule-update" }>): Promise<unknown> {
  const schedule = await bodyOf(ctx.init)
  if (typeof ctx.client._scheduleBody !== "function") throw failure("cloud_not_carried", "schedule-update", 501)
  const machineRequest = requireMachineRequest(ctx.client, "schedule-update")
  const machine = ctx.namedMachine(ctx.url)
  const routed = ctx.client._scheduleBody(schedule)
  // A save stays a save: moving a schedule to another machine is three ordered
  // writes (disable, create, delete in cloud/schedule-move.ts), so saving a
  // schedule under another machine's Project is refused.
  if (routed.machine !== machine) {
    throw failure("cloud_schedule_machine_mismatch", "a schedule cannot be moved to a Project on another machine", 409)
  }
  return machineRequest(machine, "schedule-update", { id: route.schedule, schedule: routed.schedule }, "action")
}

async function handleSnippet(ctx: WriteContext, route: Extract<WriteRoute, { op: "snippet-create" | "snippet-update" | "snippet-delete" }>) {
  const snippet = route.op === "snippet-delete" ? undefined : await bodyOf(ctx.init)
  if (ctx.url.searchParams.has("machine")) {
    const ask = requireMachineRequest(ctx.client, route.word)
    return ask(ctx.namedMachine(ctx.url), route.word, {
      ...("snippet" in route ? { id: route.snippet } : {}), ...(snippet ? { snippet } : {}),
    }, "action")
  }
  const client = ctx.client
  if (route.op === "snippet-create" && typeof client.createSnippet === "function") {
    return client.createSnippet(snippet!, ctx.snippetIdentity(ctx.url))
  }
  if (route.op === "snippet-update" && typeof client.updateSnippet === "function") {
    return client.updateSnippet(route.snippet, snippet!, ctx.snippetIdentity(ctx.url))
  }
  if (route.op === "snippet-delete" && typeof client.deleteSnippet === "function") {
    return client.deleteSnippet(route.snippet, ctx.snippetIdentity(ctx.url))
  }
  throw failure("cloud_not_carried", route.word, 501)
}

async function handleSnippetOrder(ctx: WriteContext): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  if (typeof ctx.client.orderSnippets !== "function") throw failure("cloud_not_carried", "snippet-order", 501)
  const order = Array.isArray(body.order) ? body.order.filter((id): id is string => typeof id === "string") : []
  return ctx.client.orderSnippets(
    typeof body.scope === "string" ? body.scope : "",
    typeof body.project === "string" ? body.project : "",
    order,
    ctx.snippetIdentity(ctx.url),
  )
}

async function handleSquadPackage(ctx: WriteContext, route: Extract<WriteRoute, { op: "squad-package" }>): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  const body = await bodyOf(ctx.init)
  const wrapped = { package: body }
  if (route.word === "squad.packages.adopt") {
    const request = requireIdempotencyKey(ctx.init, "Package adoption needs an Idempotency-Key.")
    return ctx.machineWorkV2(ctx.client, route.word, wrapped, request)
  }
  if (route.word === "squad.packages.export" && Array.isArray(body.private_scopes) && body.private_scopes.length > 0) {
    if (body.confirm_private !== true) throw failure("private_confirmation_required", "Private export needs explicit confirmation.", 400)
    const request = requireIdempotencyKey(ctx.init, "Private export needs an Idempotency-Key.")
    return ctx.machineWorkV2(ctx.client, "squad.packages.export.private", wrapped, request)
  }
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  return machineRequest(ctx.machine, route.word, wrapped, "read")
}

async function handleProjectHide(ctx: WriteContext, route: Extract<WriteRoute, { op: "project-hide" }>): Promise<unknown> {
  if (typeof ctx.client._place !== "function") throw failure("cloud_not_carried", route.word, 501)
  const body = await bodyOf(ctx.init)
  const id = typeof body.place === "string" ? body.place : ""
  if (!id) throw failure("bad_request", "a Project must be selected", 400)
  const place = resolvePlace(ctx.client, id, route.word)
  if (!Array.isArray(body.paths) || body.paths.length !== 1 || body.paths[0] !== place.path) {
    throw failure("bad_request", "the Project path changed", 400)
  }
  const request = requireIdempotencyKey(ctx.init, "Removing a Project needs an Idempotency-Key.")
  return ctx.machineWorkV2(ctx.client, route.word, { path: place.path }, request, place.machine)
}

async function handleProjectRegistration(
  ctx: WriteContext, route: Extract<WriteRoute, { op: "project-folder-create" | "project-add" }>,
) {
  for (const [key] of ctx.url.searchParams) if (key !== "machine") throw failure("bad_request", "Only machine is accepted.", 400)
  const body = await bodyOf(ctx.init)
  const folder = route.op === "project-folder-create"
  const fields = folder ? projectFolder(body) : projectPath(body)
  const request = requireIdempotencyKey(ctx.init, folder ? "Creating a folder needs an Idempotency-Key." : "Adding a Project needs an Idempotency-Key.")
  return ctx.machineWorkV2(ctx.client, route.word, fields, request, ctx.namedMachine(ctx.url))
}

function projectFolder(body: Record<string, unknown>) {
  if (Object.keys(body).some((key) => key !== "parent" && key !== "name") ||
    typeof body.parent !== "string" || !body.parent || typeof body.name !== "string" || !body.name) {
    throw failure("bad_request", "Supply the parent directory and one folder name.", 400)
  }
  return { parent: body.parent, name: body.name }
}

function projectPath(body: Record<string, unknown>) {
  if (!Array.isArray(body.paths) || body.paths.length !== 1 || typeof body.paths[0] !== "string" || !body.paths[0]) {
    throw failure("bad_request", "Choose one absolute directory on the selected machine.", 400)
  }
  return { path: body.paths[0] }
}

async function handleProjectCodegraphBuild(ctx: WriteContext, route: Extract<WriteRoute, { op: "project-codegraph-build" }>): Promise<unknown> {
  await admitIndexBuild(ctx)
  const machineRequestAs = requireMachineRequestAs(ctx.client, route.word)
  const place = resolveLocalPlace(ctx.client, route.project, ctx.machine, route.word, "This Project belongs to another machine.")
  const request = requireIdempotencyKey(ctx.init, "An index build needs an Idempotency-Key.")
  return machineRequestAs(request, place.machine, route.word, { project: place.id }, "action")
}

export const PROJECT_WRITE_HANDLERS = {
  "schedule-create": handleScheduleCreate,
  "schedule-update": handleScheduleUpdate,
  "snippet-create": handleSnippet,
  "snippet-update": handleSnippet,
  "snippet-delete": handleSnippet,
  "snippet-order": handleSnippetOrder,
  "squad-package": handleSquadPackage,
  "project-hide": handleProjectHide,
  "project-folder-create": handleProjectRegistration,
  "project-add": handleProjectRegistration,
  "project-codegraph-build": handleProjectCodegraphBuild,
} satisfies Partial<WriteHandlerTable<NonComputerWriteRoute["op"]>>

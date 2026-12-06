import {
  bodyOf,
  failure,
  headerOf,
  rejectAnyQuery,
  requireIdempotencyKey,
  requireMachineRequest,
  requireMachineRequestAs,
  resolveLocalPlace,
  resolvePlace,
  type WriteContext,
  type WriteHandlerTable,
} from "./relay-write-helpers.ts"
import type { WriteRoute } from "./relay-write-routes.ts"

type ProjectWriteOp =
  | "schedule-create"
  | "schedule-update"
  | "schedule-delete"
  | "schedule-run"
  | "snippet-create"
  | "snippet-update"
  | "snippet-delete"
  | "snippet-order"
  | "worktree-refresh"
  | "worktree-remove"
  | "tool-library-write"
  | "squad-write"
  | "squad-package"
  | "project-hide"
  | "project-folder-create"
  | "project-add"
  | "project-memory-write"
  | "project-file-save"
  | "project-ops-write"
  | "project-codegraph-build"
  | "project-antigravity-consent-change"
  | "project-unify-apply"
  | "project-mirror-apply"
  | "project-mirror-detach"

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

async function handleScheduleDelete(ctx: WriteContext, route: Extract<WriteRoute, { op: "schedule-delete" }>): Promise<unknown> {
  const machineRequest = requireMachineRequest(ctx.client, "schedule-delete")
  return machineRequest(ctx.namedMachine(ctx.url), "schedule-delete", { id: route.schedule }, "action")
}

async function handleScheduleRun(ctx: WriteContext, route: Extract<WriteRoute, { op: "schedule-run" }>): Promise<unknown> {
  const machineRequest = requireMachineRequest(ctx.client, "schedule-run")
  const body = await bodyOf(ctx.init)
  const request = body.force === true ? { id: route.schedule, force: true } : { id: route.schedule }
  return machineRequest(ctx.namedMachine(ctx.url), "schedule-run", request, "action")
}

async function handleSnippetCreate(ctx: WriteContext): Promise<unknown> {
  const snippet = await bodyOf(ctx.init)
  if (ctx.url.searchParams.has("machine")) {
    const machineRequest = requireMachineRequest(ctx.client, "snippet-create")
    return machineRequest(ctx.namedMachine(ctx.url), "snippet-create", { snippet }, "action")
  }
  if (typeof ctx.client.createSnippet !== "function") throw failure("cloud_not_carried", "snippet-create", 501)
  return ctx.client.createSnippet(snippet, ctx.snippetIdentity(ctx.url))
}

async function handleSnippetUpdate(ctx: WriteContext, route: Extract<WriteRoute, { op: "snippet-update" }>): Promise<unknown> {
  const snippet = await bodyOf(ctx.init)
  if (ctx.url.searchParams.has("machine")) {
    const machineRequest = requireMachineRequest(ctx.client, "snippet-update")
    return machineRequest(ctx.namedMachine(ctx.url), "snippet-update", { id: route.snippet, snippet }, "action")
  }
  if (typeof ctx.client.updateSnippet !== "function") throw failure("cloud_not_carried", "snippet-update", 501)
  return ctx.client.updateSnippet(route.snippet, snippet, ctx.snippetIdentity(ctx.url))
}

async function handleSnippetDelete(ctx: WriteContext, route: Extract<WriteRoute, { op: "snippet-delete" }>): Promise<unknown> {
  if (ctx.url.searchParams.has("machine")) {
    const machineRequest = requireMachineRequest(ctx.client, "snippet-delete")
    return machineRequest(ctx.namedMachine(ctx.url), "snippet-delete", { id: route.snippet }, "action")
  }
  if (typeof ctx.client.deleteSnippet !== "function") throw failure("cloud_not_carried", "snippet-delete", 501)
  return ctx.client.deleteSnippet(route.snippet, ctx.snippetIdentity(ctx.url))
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

async function handleWorktreeRefresh(ctx: WriteContext, route: Extract<WriteRoute, { op: "worktree-refresh" }>): Promise<unknown> {
  const machineRequest = requireMachineRequest(ctx.client, "project-worktree-lifecycle-refresh")
  return machineRequest(ctx.machine, "project-worktree-lifecycle-refresh", { project: route.project }, "action")
}

async function handleWorktreeRemove(ctx: WriteContext, route: Extract<WriteRoute, { op: "worktree-remove" }>): Promise<unknown> {
  const machineRequest = requireMachineRequest(ctx.client, "project-worktree-remove")
  return machineRequest(ctx.machine, "project-worktree-remove", { project: route.project, worktree: route.worktree }, "action")
}

async function handleToolLibraryOrSquadWrite(
  ctx: WriteContext,
  route: Extract<WriteRoute, { op: "tool-library-write" | "squad-write" }>,
): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  const request = requireIdempotencyKey(ctx.init, "This operation needs an Idempotency-Key.")
  return ctx.machineWorkV2(ctx.client, route.word, { changes: await bodyOf(ctx.init) }, request)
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

async function handleProjectFolderCreate(ctx: WriteContext, route: Extract<WriteRoute, { op: "project-folder-create" }>): Promise<unknown> {
  for (const [key] of ctx.url.searchParams) if (key !== "machine") throw failure("bad_request", "Only machine is accepted.", 400)
  const body = await bodyOf(ctx.init)
  if (Object.keys(body).some((key) => key !== "parent" && key !== "name") ||
    typeof body.parent !== "string" || !body.parent || typeof body.name !== "string" || !body.name) {
    throw failure("bad_request", "Supply the parent directory and one folder name.", 400)
  }
  const request = requireIdempotencyKey(ctx.init, "Creating a folder needs an Idempotency-Key.")
  return ctx.machineWorkV2(ctx.client, route.word, { parent: body.parent, name: body.name }, request, ctx.url.searchParams.get("machine") || ctx.machine)
}

async function handleProjectAdd(ctx: WriteContext, route: Extract<WriteRoute, { op: "project-add" }>): Promise<unknown> {
  for (const [key] of ctx.url.searchParams) if (key !== "machine") throw failure("bad_request", "Only machine is accepted.", 400)
  const body = await bodyOf(ctx.init)
  if (!Array.isArray(body.paths) || body.paths.length !== 1 || typeof body.paths[0] !== "string" || !body.paths[0]) {
    throw failure("bad_request", "Choose one absolute directory on the selected machine.", 400)
  }
  const request = requireIdempotencyKey(ctx.init, "Adding a Project needs an Idempotency-Key.")
  return ctx.machineWorkV2(ctx.client, route.word, { path: body.paths[0] }, request, ctx.url.searchParams.get("machine") || ctx.machine)
}

async function handleProjectMemoryWrite(ctx: WriteContext, route: Extract<WriteRoute, { op: "project-memory-write" }>): Promise<unknown> {
  const machineRequestAs = requireMachineRequestAs(ctx.client, route.word)
  if (typeof ctx.client._place !== "function") throw failure("cloud_not_carried", route.word, 501)
  if ([...ctx.url.searchParams].length) throw failure("bad_request", "Project memory changes take no query fields.", 400)
  const place = resolveLocalPlace(ctx.client, route.project, ctx.machine, route.word)
  const request = requireIdempotencyKey(ctx.init, "Changing Project memory needs an Idempotency-Key.")
  const item = await bodyOf(ctx.init)
  if (route.word === "project-memory-restore" && Object.keys(item).length) throw failure("bad_request", "Restore takes no fields.", 400)
  return machineRequestAs(request, place.machine, route.word,
    { project: place.id, entry: route.entry, ...(route.word === "project-memory-review" ? { item } : {}) }, "action")
}

async function handleProjectFileSave(ctx: WriteContext, route: Extract<WriteRoute, { op: "project-file-save" }>): Promise<unknown> {
  const machineRequestAs = requireMachineRequestAs(ctx.client, route.word)
  if (typeof ctx.client._place !== "function") throw failure("cloud_not_carried", route.word, 501)
  if ([...ctx.url.searchParams].length) throw failure("cloud_not_carried", "Project file saves take no query fields.", 501)
  const place = resolveLocalPlace(ctx.client, route.project, ctx.machine, route.word)
  const request = requireIdempotencyKey(ctx.init, "Saving a Project file needs an Idempotency-Key.")
  return machineRequestAs(request, place.machine, route.word, { project: place.id, file: route.file, item: await bodyOf(ctx.init) }, "action")
}

async function handleProjectOpsWrite(ctx: WriteContext, route: Extract<WriteRoute, { op: "project-ops-write" }>): Promise<unknown> {
  const machineRequestAs = requireMachineRequestAs(ctx.client, route.word)
  if (typeof ctx.client._place !== "function") throw failure("cloud_not_carried", route.word, 501)
  if ([...ctx.url.searchParams].length) throw failure("cloud_not_carried", "Ops writes take no query fields.", 501)
  const place = resolveLocalPlace(ctx.client, route.project, ctx.machine, route.word)
  const request = requireIdempotencyKey(ctx.init, "An Ops change needs an Idempotency-Key.")
  const fields: Record<string, unknown> =
    route.word === "project-ops-create" ? { project: place.id, item: await bodyOf(ctx.init) }
    : route.word === "project-ops-update" ? { project: place.id, id: route.id, item: await bodyOf(ctx.init) }
    : route.word === "project-ops-delete" ? { project: place.id, id: route.id }
    : { project: place.id, entry: route.id, item: await bodyOf(ctx.init) }
  return machineRequestAs(request, place.machine, route.word, fields, "action")
}

async function handleProjectCodegraphBuild(ctx: WriteContext, route: Extract<WriteRoute, { op: "project-codegraph-build" }>): Promise<unknown> {
  if (ctx.client.allowWrites !== true) throw failure("send_disabled", "Building an index needs send access to this machine.", 403)
  if ([...ctx.url.searchParams].length || Object.keys(await bodyOf(ctx.init)).length) {
    throw failure("bad_request", "An index build accepts only an empty JSON object.", 400)
  }
  const machineRequestAs = requireMachineRequestAs(ctx.client, route.word)
  const place = resolveLocalPlace(ctx.client, route.project, ctx.machine, route.word, "This Project belongs to another machine.")
  const request = requireIdempotencyKey(ctx.init, "An index build needs an Idempotency-Key.")
  return machineRequestAs(request, place.machine, route.word, { project: place.id }, "action")
}

async function handleProjectSettingsWrite(
  ctx: WriteContext,
  route: Extract<WriteRoute, { op: "project-antigravity-consent-change" | "project-unify-apply" }>,
): Promise<unknown> {
  const machineRequestAs = requireMachineRequestAs(ctx.client, route.word)
  if (typeof ctx.client._place !== "function") throw failure("cloud_not_carried", route.word, 501)
  if ([...ctx.url.searchParams].length) throw failure("cloud_not_carried", "Project settings changes take no query fields.", 501)
  const place = resolveLocalPlace(ctx.client, route.project, ctx.machine, route.word)
  const request = requireIdempotencyKey(ctx.init, "Changing Project settings needs an Idempotency-Key.")
  return machineRequestAs(request, place.machine, route.word, { project: place.id, item: await bodyOf(ctx.init) }, "action")
}

export const PROJECT_WRITE_HANDLERS: WriteHandlerTable<ProjectWriteOp> = {
  "schedule-create": handleScheduleCreate,
  "schedule-update": handleScheduleUpdate,
  "schedule-delete": handleScheduleDelete,
  "schedule-run": handleScheduleRun,
  "snippet-create": handleSnippetCreate,
  "snippet-update": handleSnippetUpdate,
  "snippet-delete": handleSnippetDelete,
  "snippet-order": handleSnippetOrder,
  "worktree-refresh": handleWorktreeRefresh,
  "worktree-remove": handleWorktreeRemove,
  "tool-library-write": handleToolLibraryOrSquadWrite,
  "squad-write": handleToolLibraryOrSquadWrite,
  "squad-package": handleSquadPackage,
  "project-hide": handleProjectHide,
  "project-folder-create": handleProjectFolderCreate,
  "project-add": handleProjectAdd,
  "project-memory-write": handleProjectMemoryWrite,
  "project-file-save": handleProjectFileSave,
  "project-ops-write": handleProjectOpsWrite,
  "project-codegraph-build": handleProjectCodegraphBuild,
  "project-antigravity-consent-change": handleProjectSettingsWrite,
  "project-unify-apply": handleProjectSettingsWrite,
  "project-mirror-apply": async (ctx, route) =>
    ctx.machineWorkV2(ctx.client, route.word, { item: await bodyOf(ctx.init) }, headerOf(ctx.init, "idempotency-key")),
  "project-mirror-detach": (ctx, route) =>
    ctx.machineWorkV2(ctx.client, route.word, { repo: ctx.url.searchParams.get("repo") ?? "" }, headerOf(ctx.init, "idempotency-key")),
}

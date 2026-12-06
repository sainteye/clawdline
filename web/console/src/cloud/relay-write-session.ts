import { machineCommands } from "./machine-commands.ts"
import { isUnopenedRead, unopenedMachine } from "./unopened-read.ts"
import {
  bodyOf,
  declaredCommands,
  failure,
  headerOf,
  requireIdempotencyKey,
  requireMachineRequest,
  requireRead,
  type WriteContext,
  type WriteHandlerTable,
} from "./relay-write-helpers.ts"
import type { WriteRoute } from "./relay-write-routes.ts"

type SessionWriteOp =
  | "native-terminal-screen"
  | "native-terminal-input"
  | "send"
  | "answer"
  | "end"
  | "archive"
  | "focus"
  | "smart-title"
  | "interrupt"
  | "codegraph-guidance"
  | "title"
  | "session-receipt"
  | "info"
  | "skills"
  | "outputs"
  | "output-file"
  | "git"
  | "screen"
  | "git-diff"
  | "places"
  | "past"
  | "start"
  | "resume"
  | "image"
  | "video"
  | "documents"
  | "document"
  | "session-codegraph-build"

async function handleNativeTerminalScreen(ctx: WriteContext, route: Extract<WriteRoute, { op: "native-terminal-screen" }>): Promise<unknown> {
  if (ctx.fleetTarget(route.session)) return ctx.pinnedRead(ctx.client, route.session, route.word, {}, ctx.init?.signal)
  const target = await ctx.contentTarget(route.session, ctx.init?.signal, true)
  if (!target) throw failure("execution_target_required", "The terminal needs an exact Session execution.", 409)
  return ctx.contentRead(ctx.client, target, route.word, {}, ctx.init?.signal)
}

async function handleNativeTerminalInput(ctx: WriteContext, route: Extract<WriteRoute, { op: "native-terminal-input" }>): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  const request = requireIdempotencyKey(ctx.init, "This action needs an Idempotency-Key.", "idempotency_key_required", true)
  const { identity, generation, client: current } = await ctx.mutationTarget(ctx.client, route.session, route.word)
  const read = requireRead(current, route.word)
  return read(identity, route.word, {
    request,
    execution_generation: generation,
    expect: body.expect,
    ...(typeof body.key === "string" && body.key ? { key: body.key } : { text: body.text }),
  }, "action:" + request)
}

async function handleSend(ctx: WriteContext, route: Extract<WriteRoute, { op: "send" }>): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  const text = typeof body.text === "string" ? body.text : ""
  const images = Array.isArray(body.images) ? body.images.filter((x): x is string => typeof x === "string") : []
  const { identity, generation, client: current } = await ctx.mutationTarget(
    ctx.client, route.session, route.word, isUnopenedRead(ctx.init), unopenedMachine(ctx.init),
  )
  // F2: use the card's current request, so an unanswered attempt keeps its receipt.
  const request = requireIdempotencyKey(ctx.init, "This action needs an Idempotency-Key.", "idempotency_key_required", true)
  const guidance = declaredCommands(current, identity.machine)?.includes("codegraph-guidance") && typeof body.conversation === "string"
    ? { conversation: body.conversation } : {}
  return current._read!(identity, "send", { request, execution_generation: generation, text, images, ...guidance }, "action:" + request)
}

async function handleAnswer(ctx: WriteContext, route: Extract<WriteRoute, { op: "answer" }>): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  const expect = typeof body.expect === "string" ? body.expect : ""
  const typed = typeof body.typed === "string" ? body.typed : undefined
  const { identity, generation, client: current } = await ctx.mutationTarget(
    ctx.client, route.session, route.word, isUnopenedRead(ctx.init), unopenedMachine(ctx.init),
  )
  return ctx.press(current, identity, String(body.key ?? ""), expect, headerOf(ctx.init, "idempotency-key"), generation, typed)
}

async function handleEnd(ctx: WriteContext, route: Extract<WriteRoute, { op: "end" }>): Promise<unknown> {
  const unopened = isUnopenedRead(ctx.init)
  const pinned = unopened ? undefined : ctx.fleetTarget(route.session)
  const body = await bodyOf(ctx.init)
  const { identity, generation, client: current } = await ctx.mutationTarget(
    ctx.client, route.session, route.word, unopened, unopenedMachine(ctx.init), pinned,
  )
  let version = typeof body.expected_closeability_version === "string" ? body.expected_closeability_version : ""
  if (!version) {
    const row = await ctx.row(current, route.session)
    const closeability = row?.closeability as { version?: unknown } | undefined
    if (typeof closeability?.version === "string") version = closeability.version
  }
  const request = requireIdempotencyKey(ctx.init, "This action needs an Idempotency-Key.", "idempotency_key_required", true)
  const answer = await current._read!(identity, "end", {
    request, execution_generation: generation, accept_loss: body.force === true, expected_closeability_version: version,
  }, "action:" + request)
  ctx.closed(route.session, generation)
  return answer
}

async function handleArchive(ctx: WriteContext, route: Extract<WriteRoute, { op: "archive" }>): Promise<unknown> {
  const request = requireIdempotencyKey(ctx.init, `${route.word} needs an Idempotency-Key`, "bad_request")
  requireRead(ctx.client, route.word)
  const body = await bodyOf(ctx.init)
  const { identity, generation, client: current } = await ctx.mutationTarget(ctx.client, route.session, route.word)
  const row = await ctx.row(current, route.session)
  const closeability = row?.closeability as { version?: unknown } | undefined
  const version = typeof body.expected_closeability_version === "string" && body.expected_closeability_version
    ? body.expected_closeability_version : typeof closeability?.version === "string" ? closeability.version : ""
  const answer = await current._read!(identity, route.word, {
    request, execution_generation: generation, force: body.force === true, expected_closeability_version: version,
  }, "action:" + request)
  ctx.closed(route.session, generation)
  return answer
}

async function handleFocus(ctx: WriteContext, route: Extract<WriteRoute, { op: "focus" }>): Promise<unknown> {
  if (ctx.exactTarget()) {
    const { identity, generation, client: current } = await ctx.mutationTarget(ctx.client, route.session, route.word)
    const request = headerOf(ctx.init, "idempotency-key") || ctx.requestID()
    return current._read!(identity, "focus", { request, execution_generation: generation }, "action:" + request)
  }
  return ctx.client.focus(await ctx.identity(ctx.client, route.session))
}

async function handleSmartTitleOrInterrupt(
  ctx: WriteContext,
  route: Extract<WriteRoute, { op: "smart-title" | "interrupt" }>,
): Promise<unknown> {
  const request = requireIdempotencyKey(ctx.init, `${route.word} needs an Idempotency-Key`, "bad_request")
  requireRead(ctx.client, route.word)
  const named = route.op === "smart-title" && isUnopenedRead(ctx.init)
  const expected = named ? (await bodyOf(ctx.init)).execution_generation : undefined
  if (expected !== undefined && (typeof expected !== "string" || !/^[0-9a-f]{32}$/.test(expected))) {
    throw failure("bad_request", "The named Session execution generation is invalid.", 400)
  }
  const target = route.op === "interrupt" || named || ctx.exactTarget()
    ? await ctx.mutationTarget(ctx.client, route.session, route.word, named, named ? unopenedMachine(ctx.init) : null) : null
  if (expected !== undefined && expected !== target?.generation) {
    throw failure("execution_generation_changed", "The named Session has a different execution from the one selected.", 409)
  }
  return (target?.client ?? ctx.client)._read!(
    target?.identity ?? await ctx.identity(ctx.client, route.session),
    route.word,
    { request, ...(target ? { execution_generation: target.generation } : {}) },
    "action:" + request,
  )
}

async function handleCodegraphGuidance(ctx: WriteContext, route: Extract<WriteRoute, { op: "codegraph-guidance" }>): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  const request = requireIdempotencyKey(ctx.init)
  const target = await ctx.mutationTarget(ctx.client, route.session, route.word)
  return target.client._read!(target.identity, route.word, { ...body, request, execution_generation: target.generation }, "action:" + request)
}

async function handleTitle(ctx: WriteContext, route: Extract<WriteRoute, { op: "title" }>): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  if (typeof body?.title !== "string" || Object.keys(body).length !== 1) {
    throw failure("bad_request", "A title write needs one title string.", 400)
  }
  requireRead(ctx.client, route.word)
  const request = headerOf(ctx.init, "idempotency-key") || ctx.requestID()
  const target = ctx.exactTarget() ? await ctx.mutationTarget(ctx.client, route.session, route.word) : null
  return (target?.client ?? ctx.client)._read!(
    target?.identity ?? await ctx.identity(ctx.client, route.session),
    route.word,
    { request, text: body.title, ...(target ? { execution_generation: target.generation } : {}) },
    "action:" + request,
  )
}

const RECEIPT_ACTIONS = new Set(["send", "answer", "key", "interrupt", "end", "archive-session", "native-terminal-input"])

async function handleSessionReceipt(ctx: WriteContext, route: Extract<WriteRoute, { op: "session-receipt" }>): Promise<unknown> {
  const action = ctx.url.searchParams.get("action") ?? ""
  const generation = ctx.url.searchParams.get("execution_generation") ?? ""
  if (!RECEIPT_ACTIONS.has(action) || !/^[0-9a-f]{32}$/.test(generation)) {
    throw failure("bad_request", "A receipt lookup needs its action and execution generation.", 400)
  }
  await ctx.settledWords("session-receipt", ctx.machine)
  const current = await ctx.connectedFor(ctx.init?.signal, route.word)
  if (!current || machineCommands(current, ctx.machine).incomplete) {
    throw failure("cloud_reconnecting", "The machine's complete command list has not arrived yet.", 503)
  }
  if (!machineCommands(current, ctx.machine).commands?.includes("session-receipt") || typeof current._read !== "function") {
    throw failure("cloud_machine_unsupported", "This machine cannot look up session receipts.", 501)
  }
  const query = ctx.requestID()
  return current._read(
    { machine: ctx.machine, session: route.session },
    "session-receipt",
    { request: query, target_request: route.request, execution_generation: generation, action },
    "read:" + query,
  )
}

async function handleInfo(ctx: WriteContext, route: Extract<WriteRoute, { op: "info" }>): Promise<unknown> {
  const exact = await ctx.panelTarget(route.session, ctx.init?.signal)
  const parts = ctx.url.searchParams.get("parts")
  if (parts === "remote-permission") {
    const fields = { parts: "remote-permission" }
    if (exact) return ctx.contentRead(ctx.client, exact, "info", fields, ctx.init?.signal)
    const read = requireRead(ctx.client, "Pinned Session info is unavailable.")
    return read(await ctx.identity(ctx.client, route.session), "info", fields, "info.remote-permission",
      undefined, { signal: ctx.init?.signal ?? undefined })
  }
  if (exact) {
    const read = parts === "summary" ? ctx.client.infoSummaryForGeneration : ctx.client.infoForGeneration
    if (!read) throw failure("cloud_not_carried", "Pinned Session info is unavailable.", 501)
    return read.call(ctx.client, exact, ctx.init?.signal ?? undefined)
  }
  const identity = await ctx.identity(ctx.client, route.session)
  return parts === "summary" ? ctx.client.infoSummary(identity) : ctx.client.info(identity)
}

async function handleSkills(ctx: WriteContext, route: Extract<WriteRoute, { op: "skills" }>): Promise<unknown> {
  const exact = await ctx.panelTarget(route.session, ctx.init?.signal)
  if (exact) {
    if (!ctx.client.skillsForGeneration) throw failure("cloud_not_carried", "Pinned Session skills are unavailable.", 501)
    return ctx.client.skillsForGeneration(exact, ctx.init?.signal ?? undefined)
  }
  if (!ctx.client.skills) throw failure("cloud_not_carried", "This Cloud client cannot read Session skills.", 501)
  return ctx.client.skills(await ctx.identity(ctx.client, route.session))
}

async function handleOutputs(ctx: WriteContext, route: Extract<WriteRoute, { op: "outputs" | "output-file" }>): Promise<unknown> {
  const fields: Record<string, unknown> = route.op === "outputs" ? {} : {
    id: route.id,
    request: ctx.requestID(),
    offset: ctx.url.searchParams.get("offset") ?? "",
    revision: ctx.url.searchParams.get("revision") ?? "",
    size: ctx.url.searchParams.get("size") ?? "",
  }
  if (route.op === "output-file" && (!/^(0|[1-9][0-9]*)$/.test(String(fields.offset)) || !["", "thumb"].includes(String(fields.size)))) {
    throw failure("malformed_read", "An output read needs an exact offset and size.", 400)
  }
  if (ctx.fleetTarget(route.session)) return ctx.pinnedRead(ctx.client, route.session, route.word, fields, ctx.init?.signal)
  const target = await ctx.contentTarget(route.session, ctx.init?.signal, true)
  if (!target) throw failure("execution_target_required", "An output read needs an exact Session execution.", 409)
  return ctx.contentRead(ctx.client, target, route.word, fields, ctx.init?.signal)
}

async function handleGit(ctx: WriteContext, route: Extract<WriteRoute, { op: "git" }>): Promise<unknown> {
  const target = await ctx.panelTarget(route.session, ctx.init?.signal)
  if (target) return ctx.contentRead(ctx.client, target, "git", {}, ctx.init?.signal)
  return ctx.client.git(await ctx.identity(ctx.client, route.session))
}

async function handleGitDiff(ctx: WriteContext, route: Extract<WriteRoute, { op: "git-diff" }>): Promise<unknown> {
  const path = ctx.url.searchParams.get("path") ?? ""
  if (!path || typeof ctx.client._read !== "function") {
    throw failure("malformed_read", "a Git diff is read with its changed path", 400)
  }
  const request = ctx.requestID()
  const target = await ctx.panelTarget(route.session, ctx.init?.signal)
  if (target) return ctx.contentRead(ctx.client, target, "git-diff", { request, path }, ctx.init?.signal)
  return ctx.client._read(await ctx.identity(ctx.client, route.session), "git-diff", { request, path }, "read:" + request)
}

async function handleStart(ctx: WriteContext, route: Extract<WriteRoute, { op: "start" }>): Promise<unknown> {
  if (route.place === "@machine") {
    if (route.model || route.persona) throw failure("cloud_not_carried", "machine Session start", 501)
    const machineRequest = requireMachineRequest(ctx.client, "machine Session start")
    const request = headerOf(ctx.init, "idempotency-key")
    const body = { place: "@machine", assistant: route.assistant, model: "" }
    if (request && typeof ctx.client._machineRequestAs === "function") {
      return ctx.client._machineRequestAs(request, ctx.machine, "start", body, "action")
    }
    return machineRequest(ctx.machine, "start", body, "action")
  }
  if (route.persona) {
    return ctx.asPersona(ctx.client, "start", route.place, {
      assistant: route.assistant, model: route.model,
    }, route.persona, headerOf(ctx.init, "idempotency-key"))
  }
  return ctx.client.startPlace(route.place, route.assistant, route.model)
}

async function handleResume(ctx: WriteContext, route: Extract<WriteRoute, { op: "resume" }>): Promise<unknown> {
  const key = headerOf(ctx.init, "idempotency-key")
  if (route.persona) {
    return ctx.asPersona(ctx.client, "resume", route.place, {
      past: route.past, assistant: route.assistant,
    }, route.persona, key)
  }
  return ctx.client.resumePlace(route.place, route.past, route.assistant, key || undefined)
}

async function handleImage(ctx: WriteContext, route: Extract<WriteRoute, { op: "image" }>): Promise<unknown> {
  const session = ctx.url.searchParams.get("session") ?? ""
  const size = ctx.url.searchParams.get("size") === "thumb" ? "thumb" : undefined
  const exact = ctx.fleetTarget(session)
  if (exact) {
    if (!ctx.client.imageForGeneration) throw failure("cloud_not_carried", "Pinned Session images are unavailable.", 501)
    const answer = await ctx.client.imageForGeneration(exact, route.artifact, ctx.init?.signal ?? undefined, size) as
      { id?: unknown; media_type?: unknown; byte_count?: unknown; data?: unknown } | null
    if (answer?.id !== route.artifact || typeof answer.media_type !== "string" ||
      typeof answer.data !== "string" || !Number.isSafeInteger(answer.byte_count) ||
      !["image/png", "image/jpeg"].includes(answer.media_type)) {
      throw failure("malformed_reply", "The Session image reply was malformed.", 502)
    }
    const bytes = Uint8Array.from(atob(answer.data), (character) => character.charCodeAt(0))
    if (bytes.length !== answer.byte_count) throw failure("malformed_reply", "The Session image bytes were incomplete.", 502)
    return { media_type: answer.media_type, bytes }
  }
  if (!session || typeof ctx.client.image !== "function") {
    throw failure("malformed_read", "a picture is read with the session it belongs to", 400)
  }
  return ctx.client.image(await ctx.identity(ctx.client, session), route.artifact, size)
}

const DOCUMENT_MEDIA_TYPES = new Set([
  "text/markdown; charset=utf-8",
  "text/plain; charset=utf-8",
  "text/html; charset=utf-8",
])

async function handleDocumentOrList(ctx: WriteContext, route: Extract<WriteRoute, { op: "documents" | "document" }>): Promise<unknown> {
  const named = ctx.url.searchParams.getAll("machine")
  if (named.length !== 1 || named[0] !== ctx.machine || Array.from(ctx.url.searchParams.keys()).some((key) => key !== "machine")) {
    throw failure("document_machine_mismatch", "The document link does not name this machine.", 400)
  }
  if (route.op === "documents") {
    const target = await ctx.contentTarget(route.session, ctx.init?.signal)
    if (target) return ctx.contentRead(ctx.client, target, "documents", {}, ctx.init?.signal)
    const read = requireRead(ctx.client, route.word)
    return read({ machine: ctx.machine, session: route.session }, "documents", {}, "documents")
  }
  const read = requireRead(ctx.client, route.word)
  const request = ctx.requestID()
  const fields = { request, scope: route.scope, task: route.task, path: route.path }
  const target = await ctx.contentTarget(route.session, ctx.init?.signal)
  const answer = await (target
    ? ctx.contentRead(ctx.client, target, "document", fields, ctx.init?.signal)
    : read({ machine: ctx.machine, session: route.session }, "document", fields, "read:" + request)
  ) as { media_type?: unknown; byte_count?: unknown; data?: unknown }
  if (typeof answer.media_type !== "string" || !DOCUMENT_MEDIA_TYPES.has(answer.media_type) ||
    typeof answer.data !== "string" || !Number.isSafeInteger(answer.byte_count) || Number(answer.byte_count) < 0) {
    throw failure("malformed_answer", "The document answer is invalid.", 502)
  }
  let bytes: Uint8Array
  try { bytes = Uint8Array.from(atob(answer.data), (c) => c.charCodeAt(0)) }
  catch { throw failure("malformed_answer", "The document bytes are invalid.", 502) }
  if (bytes.length !== answer.byte_count) throw failure("malformed_answer", "The document byte count does not match.", 502)
  return { media_type: answer.media_type, bytes }
}

async function handleSessionCodegraphBuild(ctx: WriteContext, route: Extract<WriteRoute, { op: "session-codegraph-build" }>): Promise<unknown> {
  if (ctx.client.allowWrites !== true) throw failure("send_disabled", "Building an index needs send access to this machine.", 403)
  if ([...ctx.url.searchParams].length || Object.keys(await bodyOf(ctx.init)).length) {
    throw failure("bad_request", "An index build accepts only an empty JSON object.", 400)
  }
  const request = requireIdempotencyKey(ctx.init, "An index build needs an Idempotency-Key.")
  const { identity, generation, client: current } = await ctx.mutationTarget(ctx.client, route.session, route.word)
  return current._read!(identity, route.word, { request, execution_generation: generation }, "action:" + request)
}

export const SESSION_WRITE_HANDLERS: WriteHandlerTable<SessionWriteOp> = {
  "native-terminal-screen": handleNativeTerminalScreen,
  "native-terminal-input": handleNativeTerminalInput,
  send: handleSend,
  answer: handleAnswer,
  end: handleEnd,
  archive: handleArchive,
  focus: handleFocus,
  "smart-title": handleSmartTitleOrInterrupt,
  interrupt: handleSmartTitleOrInterrupt,
  "codegraph-guidance": handleCodegraphGuidance,
  title: handleTitle,
  "session-receipt": handleSessionReceipt,
  info: handleInfo,
  skills: handleSkills,
  outputs: handleOutputs,
  "output-file": handleOutputs,
  git: handleGit,
  screen: (ctx, route) => ctx.readScreen(ctx.client, route.session, ctx.url, ctx.init),
  "git-diff": handleGitDiff,
  places: (ctx) => ctx.client.places(ctx.namedMachine(ctx.url)),
  past: (ctx, route) => ctx.client.pastSessions(route.place, route.assistant, ctx.url.searchParams.get("cursor") || undefined),
  start: handleStart,
  resume: handleResume,
  image: handleImage,
  video: (ctx, route) => ctx.readVideo(ctx.client, route, ctx.url, ctx.init),
  documents: handleDocumentOrList,
  document: handleDocumentOrList,
  "session-codegraph-build": handleSessionCodegraphBuild,
}

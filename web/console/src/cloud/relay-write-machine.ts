import { usageOverviewQuery } from "./carry.ts"
import { cloudProjectID } from "./cloud-client-contract.ts"
import { machineCommands } from "./machine-commands.ts"
import { machineHistoryCloudFields } from "./refusal-stats-query.ts"
import {
  INTENT_TIMEOUT_MS,
  bodyOf,
  declaredCommands,
  failure,
  headerOf,
  rejectAnyQuery,
  requireMachineRequest,
  type WriteContext,
  type NonComputerWriteRoute,
  type WriteHandlerTable,
} from "./relay-write-helpers.ts"
import type { WriteRoute } from "./relay-write-routes.ts"

async function handleVoicePreview(ctx: WriteContext, route: Extract<WriteRoute, { op: "voice-preview" }>): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  let client = ctx.client
  const host = client.voiceHostFor ? await client.voiceHostFor(ctx.machine) : await client.voiceHost?.()
  const target = host?.machine ?? ctx.machine
  const signal = ctx.init?.signal
  if (machineCommands(client, target).incomplete) {
    await ctx.settledWords(route.word, target, signal)
    const current = await ctx.connectedFor(signal, route.word)
    if (!current || machineCommands(current, target).incomplete) {
      throw failure("cloud_reconnecting", "Waiting for the voice host's command list.", 503)
    }
    client = current
  }
  signal?.throwIfAborted()
  const commands = declaredCommands(client, target)
  if (commands && !commands.includes(route.word)) throw failure("cloud_not_carried", route.word, 501)
  return ctx.machineWorkV2(client, route.word, { audio: body.audio, rate: body.rate },
    headerOf(ctx.init, "idempotency-key"), target, signal ?? undefined)
}

async function handleVoice(ctx: WriteContext): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  return ctx.dictate(ctx.client, String(body.audio ?? ""), Number(body.rate))
}

function voiceHost(ctx: WriteContext) {
  return typeof ctx.client.voiceHostFor === "function" ? ctx.client.voiceHostFor(ctx.machine) : ctx.client.voiceHost!()
}

async function handleVoiceSource(ctx: WriteContext): Promise<unknown> {
  if (typeof ctx.client.voiceHost !== "function") throw failure("cloud_not_carried", "voice source", 501)
  const host = await voiceHost(ctx)
  const descriptor = ctx.client.machineDescriptor?.(host.machine)?.machine
  return {
    machine: host.machine,
    name: typeof descriptor?.name === "string" ? descriptor.name : "",
    platform: typeof descriptor?.platform === "string" ? descriptor.platform : "",
  }
}

async function handleIntents(ctx: WriteContext): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  if (typeof ctx.client.voiceHost !== "function") throw failure("cloud_not_carried", "intents", 501)
  const machineRequest = requireMachineRequest(ctx.client, "intents")
  const host = await voiceHost(ctx)
  const answer = await machineRequest(host.machine, "intents", { text: String(body.text ?? "") }, "action", INTENT_TIMEOUT_MS)
  if (!answer || typeof answer !== "object") return answer
  const draft = (answer as { draft?: unknown }).draft
  if (!draft || typeof draft !== "object") return answer
  const place = (draft as { place_id?: unknown }).place_id
  if (typeof place !== "string" || !place) return answer
  return { ...answer, draft: { ...draft, place_id: cloudProjectID(host.machine, place) } }
}

async function handleUsage(ctx: WriteContext, route: Extract<WriteRoute, { op: "usage" }>): Promise<unknown> {
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  rejectAnyQuery(ctx.url, ": read it on the machine")
  return machineRequest(ctx.machine, route.word, { id: route.id }, "read")
}

function invalidQuery(message: string): never { throw failure("invalid_query", message, 400) }

function* chromeQuery(ctx: WriteContext, keys: readonly string[], message: string) {
  const seen = new Set<string>()
  for (const [key, value] of ctx.url.searchParams) {
    if (!keys.includes(key) || seen.has(key)) invalidQuery(message)
    seen.add(key)
    yield [key, value] as const
  }
}

export function chromeSelector(key: "conversation" | "browser_mode") {
  return (ctx: WriteContext) => {
    const fields = Object.fromEntries(chromeQuery(ctx, [key], "Name one Session or Chrome profile for this reading."))
    const value = fields[key]
    if (value === "") invalidQuery("Name one Session or Chrome profile for this reading.")
    if (key === "browser_mode" && value !== undefined && value !== "isolated" && value !== "user_chrome") {
      invalidQuery("Choose isolated or user_chrome for setup.")
    }
    return fields
  }
}

export function chromeActivity(ctx: WriteContext) {
  const q = ctx.url.searchParams
  for (const [key] of q) if (key !== "conversation") invalidQuery("Recent actions take one conversation.")
  const conversation = q.get("conversation")
  if (!conversation) return invalidQuery("Name the Session's conversation.")
  return { conversation }
}

export function chromeScreenshot(ctx: WriteContext) {
  const fields = Object.fromEntries(chromeQuery(ctx, ["tab", "quality", "browser_mode"], "A tab picture takes one tab and one quality."))
  if (!/^\d{1,10}$/.test(fields.tab)) invalidQuery("Name the tab to look at.")
  return fields
}

export function chromeAudit(ctx: WriteContext) {
  const fields: Record<string, unknown> = { limit: 200 }
  const query = chromeQuery(ctx, ["conversation", "site", "since", "limit"], "The browser audit takes a Session, a site, a time and a page size.")
  for (const [key, value] of query) {
    if (key === "limit" || key === "since") {
      if (!/^\d{1,12}$/.test(value)) invalidQuery(`${key} is a whole number.`)
      fields[key] = Number(value)
    } else if (value !== "") fields[key] = value
  }
  return fields
}

export function archiveBody(mode: "one" | "restorable" | "archived") {
  return async (ctx: WriteContext) => {
    const sent = await bodyOf(ctx.init)
    if (mode === "one") return { conversation: sent.conversation }
    // A dismissal with no list dismisses every row on offer. An empty list names none.
    const conversations = Array.isArray(sent.conversations) ? sent.conversations : undefined
    return mode === "archived" ? { conversations: conversations ?? [] } : conversations ? { conversations } : {}
  }
}

export function usageWindow(until = false) {
  return ({ url }: WriteContext) => {
    const fields: Record<string, string> = {}
    for (const [key, value] of url.searchParams) {
      if ((key !== "since" && (key !== "until" || !until)) || key in fields) {
        throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: read it on the machine.`, 501)
      }
      fields[key] = value
    }
    return fields
  }
}

export function historyStats(word: "api-performance" | "refusal-stats") {
  return ({ url }: WriteContext) => {
    const parsed = machineHistoryCloudFields(word, url.searchParams)
    if ("error" in parsed) return invalidQuery(parsed.error)
    return parsed.fields
  }
}

export function usageOverview({ url }: WriteContext) {
  return usageOverviewQuery(url.searchParams) ?? invalidQuery("Usage overview accepts days=7 or days=28 and one project.")
}

async function handlePushSubscribe(ctx: WriteContext): Promise<unknown> {
  const subscription = await bodyOf(ctx.init)
  if (typeof ctx.client.pushSubscribe !== "function") throw failure("cloud_not_carried", "push-subscribe", 501)
  return ctx.client.pushSubscribe(subscription)
}

async function handlePushUnsubscribe(ctx: WriteContext): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  if (typeof ctx.client.pushUnsubscribe !== "function") throw failure("cloud_not_carried", "push-unsubscribe", 501)
  return ctx.client.pushUnsubscribe(String(body.id ?? ""))
}

async function handlePushTest(ctx: WriteContext): Promise<unknown> {
  const body = await bodyOf(ctx.init)
  if (typeof ctx.client.pushTest !== "function") throw failure("cloud_not_carried", "push-test", 501)
  return ctx.client.pushTest(typeof body.session_id === "string" ? body.session_id : "")
}

async function handleCopilotSession(ctx: WriteContext): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  return ctx.copilotSession(ctx.client, headerOf(ctx.init, "idempotency-key"))
}

async function handleCopilotLive(ctx: WriteContext): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  const sent = await bodyOf(ctx.init)
  return ctx.copilotSession(ctx.client, headerOf(ctx.init, "idempotency-key"), "copilot-live", {
    live: {
      sdp: String(sent.sdp ?? ""),
      instructions: String(sent.instructions ?? ""),
      ...(typeof sent.call === "string" ? { call: sent.call } : {}),
    },
  })
}

export async function copilotDecision(ctx: WriteContext) {
  const sent = await bodyOf(ctx.init)
  const sessions = Array.isArray(sent.sessions) ? sent.sessions : []
  return { decision: { said: String(sent.said ?? ""), ...(sessions.length ? { sessions } : {}) } }
}

export async function copilotQuestion(ctx: WriteContext) {
  const sent = await bodyOf(ctx.init)
  const question = Object.fromEntries(["session", "conversation", "question", "replies", "context", "language"]
    .filter((key) => Object.hasOwn(sent, key)).map((key) => [key, sent[key]]))
  if (typeof sent.allow_source_fallback === "boolean") question.allow_source_fallback = sent.allow_source_fallback
  return { question }
}

export async function copilotRecap(ctx: WriteContext) {
  const sent = await bodyOf(ctx.init)
  return { recap: {
    session: String(sent.session ?? ""),
    ...(typeof sent.conversation === "string" && sent.conversation ? { conversation: sent.conversation } : {}),
    ...(sent.fork === true ? { fork: true } : {}),
    ...(typeof sent.language === "string" && sent.language ? { language: sent.language } : {}),
  } }
}

export async function copilotJournal(ctx: WriteContext) {
  const sent = await bodyOf(ctx.init)
  return { journal: { call: String(sent.call ?? ""), entries: Array.isArray(sent.entries) ? sent.entries : [] } }
}

export function rejectQuery(message: string) {
  return ({ url }: WriteContext) => { if (url.search) invalidQuery(message) }
}

export function emptyBody(message: string) {
  return async (ctx: WriteContext) => {
    if (Object.keys(await bodyOf(ctx.init)).length) throw failure("cloud_not_carried", message, 501)
    return {}
  }
}

export const MACHINE_WRITE_HANDLERS = {
  "voice-preview": handleVoicePreview,
  voice: handleVoice,
  "voice-source": handleVoiceSource,
  intents: handleIntents,
  usage: handleUsage,
  "push-subscribe": handlePushSubscribe,
  "push-unsubscribe": handlePushUnsubscribe,
  "push-test": handlePushTest,
  "copilot-session": handleCopilotSession,
  "copilot-live": handleCopilotLive,
} satisfies Partial<WriteHandlerTable<NonComputerWriteRoute["op"]>>

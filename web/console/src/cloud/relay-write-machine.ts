import { usageOverviewQuery } from "./carry.ts"
import { cloudProjectID } from "./cloud-client-contract.ts"
import { machineCommands } from "./machine-commands.ts"
import { machineHistoryCloudFields } from "./refusal-stats-query.ts"
import { unopenedMachine } from "./unopened-read.ts"
import { isVoiceCall } from "./voice-call.ts"
import {
  INTENT_TIMEOUT_MS,
  bodyOf,
  declaredCommands,
  failure,
  headerOf,
  machineAction,
  rejectAnyQuery,
  requireIdempotencyKey,
  requireMachineRequest,
  requireMachineRequestAs,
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

async function handleVoiceSource(ctx: WriteContext): Promise<unknown> {
  if (typeof ctx.client.voiceHost !== "function") throw failure("cloud_not_carried", "voice source", 501)
  const host = typeof ctx.client.voiceHostFor === "function"
    ? await ctx.client.voiceHostFor(ctx.machine) : await ctx.client.voiceHost()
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
  const host = typeof ctx.client.voiceHostFor === "function"
    ? await ctx.client.voiceHostFor(ctx.machine) : await ctx.client.voiceHost()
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

async function handleChromeTabStatusOrSetup(
  ctx: WriteContext,
  route: Extract<WriteRoute, { op: "chrome-tab-status" | "chrome-setup" }>,
): Promise<unknown> {
  const fields: Record<string, unknown> = {}
  const allowed = route.op === "chrome-tab-status" ? "conversation" : "browser_mode"
  for (const [key, value] of ctx.url.searchParams) {
    if (key !== allowed || key in fields || !value) throw failure("invalid_query", "Name one Session or Chrome profile for this reading.", 400)
    fields[key] = value
  }
  if (allowed === "browser_mode" && fields.browser_mode !== undefined && fields.browser_mode !== "isolated" && fields.browser_mode !== "user_chrome") {
    throw failure("invalid_query", "Choose isolated or user_chrome for setup.", 400)
  }
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  return machineRequest(ctx.machine, route.word, fields, "read", undefined, { signal: ctx.init?.signal ?? undefined })
}

async function handleChromeTabActivity(ctx: WriteContext, route: Extract<WriteRoute, { op: "chrome-tab-activity" }>): Promise<unknown> {
  const conversation = ctx.url.searchParams.get("conversation") ?? ""
  for (const [key] of ctx.url.searchParams) if (key !== "conversation") throw failure("invalid_query", "Recent actions take one conversation.", 400)
  if (!conversation) throw failure("invalid_query", "Name the Session's conversation.", 400)
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  return machineRequest(ctx.machine, route.word, { conversation }, "read", undefined, { signal: ctx.init?.signal ?? undefined })
}

async function handleChromeTabScreenshot(ctx: WriteContext, route: Extract<WriteRoute, { op: "chrome-tab-screenshot" }>): Promise<unknown> {
  const fields: Record<string, unknown> = {}
  for (const [key, value] of ctx.url.searchParams) {
    if (key in fields || (key !== "tab" && key !== "quality" && key !== "browser_mode")) {
      throw failure("invalid_query", "A tab picture takes one tab and one quality.", 400)
    }
    fields[key] = value
  }
  if (typeof fields.tab !== "string" || !/^\d{1,10}$/.test(fields.tab)) throw failure("invalid_query", "Name the tab to look at.", 400)
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  return machineRequest(ctx.machine, route.word, fields, "read", undefined, { signal: ctx.init?.signal ?? undefined })
}

async function handleChromeSettings(ctx: WriteContext, route: Extract<WriteRoute, { op: "chrome-settings" }>): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  return machineRequest(ctx.machine, route.word, {}, "read", undefined, { signal: ctx.init?.signal ?? undefined })
}

async function handleChromeAudit(ctx: WriteContext, route: Extract<WriteRoute, { op: "chrome-audit" }>): Promise<unknown> {
  const fields: Record<string, unknown> = { limit: 200 }
  const seen = new Set<string>()
  for (const [key, value] of ctx.url.searchParams) {
    if (seen.has(key) || !["conversation", "site", "since", "limit"].includes(key)) {
      throw failure("invalid_query", "The browser audit takes a Session, a site, a time and a page size.", 400)
    }
    seen.add(key)
    if (key === "limit" || key === "since") {
      if (!/^\d{1,12}$/.test(value)) throw failure("invalid_query", `${key} is a whole number.`, 400)
      fields[key] = Number(value)
    } else if (value !== "") {
      fields[key] = value
    }
  }
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  return machineRequest(ctx.machine, route.word, fields, "read", undefined, { signal: ctx.init?.signal ?? undefined })
}

async function handleNoQueryMachineRead(
  ctx: WriteContext,
  route: Extract<WriteRoute, {
    op: "doctor" | "provider-quotas" | "provider-quotas-refresh" | "capacity" | "default-models"
      | "voice-settings" | "copilot-settings" | "notification-rules" | "work-gate-settings"
      | "integration-settings" | "issue-tracker-read" | "workflow-settings" | "notification-settings"
      | "machine-read" | "update" | "update-fresh" | "restorable" | "archived"
  }>,
): Promise<unknown> {
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  rejectAnyQuery(ctx.url, ": read it on the machine")
  const target = route.op === "copilot-settings" && isVoiceCall(ctx.init) ? ctx.callMachine(ctx.client) : ctx.machine
  return machineRequest(target, route.word, {}, "read")
}

async function handleArchiveChange(
  ctx: WriteContext, route: Extract<WriteRoute, { op: "forget-archived" | "restore-archived" | "restore" }>,
): Promise<unknown> {
  const request = requireIdempotencyKey(ctx.init, `${route.word} needs an Idempotency-Key`, "bad_request")
  const ask = requireMachineRequestAs(ctx.client, route.word)
  const sent = await bodyOf(ctx.init)
  // A dismissal with no list dismisses every row on offer. An empty list names none.
  const conversations = Array.isArray(sent.conversations) ? sent.conversations : undefined
  const body = route.op === "forget-archived" ? { conversation: sent.conversation }
    : route.op === "restore-archived" ? { conversations: conversations ?? [] }
    : conversations ? { conversations } : {}
  return ask(request, ctx.machine, route.word, body, "action")
}

async function handleUsageWindow(ctx: WriteContext, route: Extract<WriteRoute, { op: "usage-compare" | "usage-work-samples" }>): Promise<unknown> {
  const ask = requireMachineRequest(ctx.client, route.word)
  const body: Record<string, string> = {}
  const allowed = route.op === "usage-compare" ? ["since"] : ["since", "until"]
  for (const [key, value] of ctx.url.searchParams) {
    if (!allowed.includes(key) || key in body) {
      throw failure("cloud_not_carried", `${ctx.url.pathname}?${key}= is not carried over Clawdline Cloud: read it on the machine.`, 501)
    }
    body[key] = value
  }
  return ask(ctx.machine, route.word, body, "read")
}

async function handleMachineHistoryStats(
  ctx: WriteContext,
  route: Extract<WriteRoute, { op: "api-performance" | "refusal-stats" }>,
): Promise<unknown> {
  const parsed = machineHistoryCloudFields(route.op, ctx.url.searchParams)
  if ("error" in parsed) throw failure("invalid_query", parsed.error, 400)
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  return machineRequest(ctx.machine, route.word, parsed.fields, "read", undefined, { signal: ctx.init?.signal ?? undefined })
}

async function handleUsageOverview(ctx: WriteContext, route: Extract<WriteRoute, { op: "usage-overview" }>): Promise<unknown> {
  const body = usageOverviewQuery(ctx.url.searchParams)
  if (!body) throw failure("invalid_query", "Usage overview accepts days=7 or days=28 and one project.", 400)
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  return machineRequest(ctx.machine, route.word, body, "read", undefined, { signal: ctx.init?.signal ?? undefined })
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

async function handleChangesSettingsUpdate(
  ctx: WriteContext,
  route: Extract<WriteRoute, {
    op: "default-models-update" | "copilot-settings-update" | "voice-settings-update"
      | "chrome-settings-update" | "work-gate-settings-update" | "integration-settings-update"
      | "workflow-settings-update" | "notification-settings-update"
  }>,
): Promise<unknown> {
  rejectAnyQuery(ctx.url, ": change it on the machine")
  const target = route.op === "copilot-settings-update" && isVoiceCall(ctx.init) ? ctx.callMachine(ctx.client) : ctx.machine
  return machineAction(ctx, route, { changes: await bodyOf(ctx.init) }, target)
}

async function handleNotificationRulesUpdate(ctx: WriteContext, route: Extract<WriteRoute, { op: "notification-rules-update" }>): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  return machineAction(ctx, route, { changes: await bodyOf(ctx.init) })
}

async function handleEmptyMachineAction(
  ctx: WriteContext,
  route: Extract<WriteRoute, { op: "voice-live-transcription" | "chrome-launch" }>,
): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  return machineAction(ctx, route, {})
}

async function handleCopilotSessionOrBriefing(
  ctx: WriteContext,
  route: Extract<WriteRoute, { op: "copilot-session" | "copilot-briefing" }>,
): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  if (route.op === "copilot-briefing") {
    return machineAction(ctx, route, {}, ctx.callMachine(ctx.client))
  }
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

async function handleCopilotDecide(ctx: WriteContext, route: Extract<WriteRoute, { op: "copilot-decide" }>): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  const sent = await bodyOf(ctx.init)
  const sessions = Array.isArray(sent.sessions) ? sent.sessions : []
  return machineAction(
    ctx, route,
    { decision: { said: String(sent.said ?? ""), ...(sessions.length ? { sessions } : {}) } },
    ctx.callMachine(ctx.client),
  )
}

async function handleCopilotQuestion(ctx: WriteContext, route: Extract<WriteRoute, { op: "copilot-question" }>): Promise<unknown> {
  if (ctx.url.search) throw failure("invalid_query", "Question analysis has no query parameters.", 400)
  const sent = await bodyOf(ctx.init)
  const question: Record<string, unknown> = Object.fromEntries(
    ["session", "conversation", "question", "replies", "context", "language"]
      .filter((key) => Object.hasOwn(sent, key))
      .map((key) => [key, sent[key]]),
  )
  if (typeof sent.allow_source_fallback === "boolean") question.allow_source_fallback = sent.allow_source_fallback
  return machineAction(ctx, route, { question }, unopenedMachine(ctx.init) ?? ctx.machine)
}

async function handleCopilotRecap(ctx: WriteContext, route: Extract<WriteRoute, { op: "copilot-recap" }>): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  const sent = await bodyOf(ctx.init)
  const recap = {
    session: String(sent.session ?? ""),
    ...(typeof sent.conversation === "string" && sent.conversation ? { conversation: sent.conversation } : {}),
    ...(sent.fork === true ? { fork: true } : {}),
    ...(typeof sent.language === "string" && sent.language ? { language: sent.language } : {}),
  }
  return machineAction(ctx, route, { recap }, unopenedMachine(ctx.init) ?? ctx.machine)
}

async function handleCopilotWork(ctx: WriteContext, route: Extract<WriteRoute, { op: "copilot-work" }>): Promise<unknown> {
  if (ctx.url.search) throw failure("invalid_query", "Voice work has no query parameters.", 400)
  const machineRequest = requireMachineRequest(ctx.client, route.word)
  return machineRequest(ctx.callMachine(ctx.client), route.word, {}, "read", undefined, { signal: ctx.init?.signal ?? undefined })
}

async function handleCopilotWorkUpdate(ctx: WriteContext, route: Extract<WriteRoute, { op: "copilot-work-update" }>): Promise<unknown> {
  if (ctx.url.search) throw failure("invalid_query", "Voice work has no query parameters.", 400)
  return machineAction(ctx, route, { work: await bodyOf(ctx.init) }, ctx.callMachine(ctx.client))
}

async function handleCopilotJournal(ctx: WriteContext, route: Extract<WriteRoute, { op: "copilot-journal" }>): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  const sent = await bodyOf(ctx.init)
  return machineAction(
    ctx, route,
    { journal: { call: String(sent.call ?? ""), entries: Array.isArray(sent.entries) ? sent.entries : [] } },
    unopenedMachine(ctx.init) ?? ctx.callMachine(ctx.client),
  )
}

async function handleUpdateApply(ctx: WriteContext, route: Extract<WriteRoute, { op: "update-apply" }>): Promise<unknown> {
  rejectAnyQuery(ctx.url, ": update on the machine")
  const sent = await bodyOf(ctx.init)
  if (Object.keys(sent).length > 0) {
    throw failure("cloud_not_carried", "Choosing a release is not carried over Clawdline Cloud: run clawdline update on the machine.", 501)
  }
  return machineAction(ctx, route, {})
}

async function handleChromeActionBody(
  ctx: WriteContext,
  route: Extract<WriteRoute, { op: "chrome-tab-input" | "chrome-tab-control" | "chrome-tab-mute" | "chrome-tab-open" | "chrome-remind" | "chrome-stop" }>,
): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  return machineAction(ctx, route, await bodyOf(ctx.init))
}

async function handleChromePrepare(ctx: WriteContext, route: Extract<WriteRoute, { op: "chrome-prepare" }>): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  if (Object.keys(await bodyOf(ctx.init)).length > 0) {
    throw failure("cloud_not_carried", "Extension preparation does not accept a folder or other options over Clawdline Cloud.", 501)
  }
  return machineAction(ctx, route, {})
}

async function handleIssueTrackerWrite(ctx: WriteContext, route: Extract<WriteRoute, { op: "issue-tracker-write" }>): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  const fields = route.word === "jira-connect" ? { connection: await bodyOf(ctx.init) } : {}
  return machineAction(ctx, route, fields)
}

async function handleIssueSyncRetry(ctx: WriteContext, route: Extract<WriteRoute, { op: "issue-sync-retry" }>): Promise<unknown> {
  rejectAnyQuery(ctx.url)
  return machineAction(ctx, route, { id: route.id })
}

export const MACHINE_WRITE_HANDLERS = {
  "voice-preview": handleVoicePreview,
  voice: handleVoice,
  "voice-source": handleVoiceSource,
  intents: handleIntents,
  usage: handleUsage,
  "usage-compare": handleUsageWindow,
  "api-performance": handleMachineHistoryStats,
  "refusal-stats": handleMachineHistoryStats,
  "usage-overview": handleUsageOverview,
  "usage-work-samples": handleUsageWindow,
  "chrome-tab-status": handleChromeTabStatusOrSetup,
  "chrome-setup": handleChromeTabStatusOrSetup,
  "chrome-tab-activity": handleChromeTabActivity,
  "chrome-tab-screenshot": handleChromeTabScreenshot,
  "chrome-settings": handleChromeSettings,
  "chrome-audit": handleChromeAudit,
  "chrome-tab-input": handleChromeActionBody,
  "chrome-tab-control": handleChromeActionBody,
  "chrome-tab-mute": handleChromeActionBody,
  "chrome-tab-open": handleChromeActionBody,
  "chrome-remind": handleChromeActionBody,
  "chrome-stop": handleChromeActionBody,
  "chrome-settings-update": handleChangesSettingsUpdate,
  "chrome-prepare": handleChromePrepare,
  "chrome-launch": handleEmptyMachineAction,
  doctor: handleNoQueryMachineRead,
  "provider-quotas": handleNoQueryMachineRead,
  "provider-quotas-refresh": handleNoQueryMachineRead,
  capacity: handleNoQueryMachineRead,
  "default-models": handleNoQueryMachineRead,
  "voice-settings": handleNoQueryMachineRead,
  "copilot-settings": handleNoQueryMachineRead,
  "notification-rules": handleNoQueryMachineRead,
  "work-gate-settings": handleNoQueryMachineRead,
  "integration-settings": handleNoQueryMachineRead,
  "issue-tracker-read": handleNoQueryMachineRead,
  "workflow-settings": handleNoQueryMachineRead,
  "notification-settings": handleNoQueryMachineRead,
  "machine-read": handleNoQueryMachineRead,
  update: handleNoQueryMachineRead,
  "update-fresh": handleNoQueryMachineRead,
  "update-apply": handleUpdateApply,
  restorable: handleNoQueryMachineRead,
  archived: handleNoQueryMachineRead,
  "forget-archived": handleArchiveChange,
  "restore-archived": handleArchiveChange,
  restore: handleArchiveChange,
  "push-subscribe": handlePushSubscribe,
  "push-unsubscribe": handlePushUnsubscribe,
  "push-test": handlePushTest,
  "default-models-update": handleChangesSettingsUpdate,
  "copilot-settings-update": handleChangesSettingsUpdate,
  "voice-settings-update": handleChangesSettingsUpdate,
  "notification-rules-update": handleNotificationRulesUpdate,
  "voice-live-transcription": handleEmptyMachineAction,
  "copilot-session": handleCopilotSessionOrBriefing,
  "copilot-briefing": handleCopilotSessionOrBriefing,
  "copilot-live": handleCopilotLive,
  "copilot-decide": handleCopilotDecide,
  "copilot-question": handleCopilotQuestion,
  "copilot-recap": handleCopilotRecap,
  "copilot-work": handleCopilotWork,
  "copilot-work-update": handleCopilotWorkUpdate,
  "copilot-journal": handleCopilotJournal,
  "work-gate-settings-update": handleChangesSettingsUpdate,
  "integration-settings-update": handleChangesSettingsUpdate,
  "workflow-settings-update": handleChangesSettingsUpdate,
  "issue-tracker-write": handleIssueTrackerWrite,
  "issue-sync-retry": handleIssueSyncRetry,
  "notification-settings-update": handleChangesSettingsUpdate,
} satisfies Partial<WriteHandlerTable<NonComputerWriteRoute["op"]>>

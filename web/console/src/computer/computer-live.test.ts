import { test } from "node:test"
import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { computerApi, ComputerRefusal, type ComputerFetch } from "./api.ts"
import { canSendInput, ComputerLive, pictureClick, RENEW_MS, type LiveTimers } from "./live.ts"
import { computerHeadline, grantState, missingReadiness, parseAppList, withApp, withoutApp } from "./settings-model.ts"

const tick = () => new Promise<void>((resolve) => setImmediate(resolve))
type Call = { method: string; path: string; body?: Record<string, unknown> }

const baseStatus = { ok: true, platform: { supported: true }, driver: { state: "running" }, enabled: true, stopped: false, state_error: false,
  app_policy_mode: "allowlist", allowed_apps: 1, allow_foreground: false, quarantined: false, waiters: 0, audit_write_failed: false }

const screen = { image_base64: "AA==", media_type: "image/png", width: 200, height: 100, snapshot_epoch: 9 }
const human = (panel_id: string, control_epoch = 42) => ({ panel_id, control_epoch })
const deferred = <T>() => {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

/** A fake machine: each route answers from `routes`; a route returning a promise holds the request open. */
function machine(routes: Record<string, (body: Record<string, unknown> | undefined) => unknown>) {
  const calls: Call[] = []
  const fetchFn: ComputerFetch = async (path, init) => {
    const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : undefined
    calls.push({ method: init?.method ?? "GET", path, body })
    const key = path.split("?")[0]
    const answer = await routes[key]?.(body)
    if (answer instanceof ComputerRefusal) return new Response(JSON.stringify({ ok: false, code: answer.code, error: answer.message }), { status: answer.status })
    return new Response(JSON.stringify({ ok: true, ...(answer as object) }), { status: 200 })
  }
  return { calls, api: computerApi(fetchFn) }
}

function manualTimers() {
  const pending: { fn: () => void; ms: number; id: number }[] = []
  let next = 0
  const timers: LiveTimers = {
    set: (fn, ms) => { const id = ++next; pending.push({ fn, ms, id }); return id },
    clear: (h) => { const i = pending.findIndex((p) => p.id === h); if (i >= 0) pending.splice(i, 1) },
  }
  const fire = (ms?: number) => { const i = pending.findIndex((p) => ms === undefined || p.ms === ms); if (i < 0) return false; const [p] = pending.splice(i, 1); p.fn(); return true }
  return { timers, pending, fire }
}

test("reads run one at a time and a picture older than the one shown is dropped", async () => {
  let release!: () => void
  let epoch = 5
  const { calls, api } = machine({
    "/v1/computer/status": () => new Promise((resolve) => { release = () => resolve(baseStatus) }),
    "/v1/computer/person/snapshot": () => ({ image_base64: "AA==", media_type: "image/png", width: 100, height: 50, snapshot_epoch: epoch }),
  })
  const t = manualTimers()
  const live = new ComputerLive(api, "p1", () => {}, { timers: t.timers, intervalMs: 10 })
  live.start(); void live.poll(); void live.poll()
  await tick()
  assert.equal(calls.filter((c) => c.path === "/v1/computer/status").length, 1, "a second read never starts while one is out")
  release(); await tick(); await tick()
  assert.equal(live.state.snapshot?.snapshot_epoch, 5)
  assert.equal(t.pending.length, 1); assert.ok(t.pending[0].ms >= 1000, "the interval is never under a second")
  epoch = 3
  t.fire(); await tick(); release(); await tick(); await tick()
  assert.equal(live.state.snapshot?.snapshot_epoch, 5, "an out-of-order picture is not shown")
  live.setVisible(false)
  assert.equal(t.pending.length, 0, "a hidden panel schedules no read")
})

test("take over carries its epochs into input and hand back, and closing hands back", async () => {
  let holder: ReturnType<typeof human> | undefined
  const { calls, api } = machine({
    "/v1/computer/status": () => ({ ...baseStatus, human: holder }),
    "/v1/computer/person/snapshot": () => screen,
    "/v1/computer/control": (b) => {
      if (b?.action === "handback") { holder = undefined; return {} }
      holder = human("p2")
      return { control: holder }
    },
    "/v1/computer/person/input": () => ({}),
  })
  const t = manualTimers()
  const live = new ComputerLive(api, "p2", () => {}, { timers: t.timers })
  await live.poll()
  assert.equal(await live.input("click", { x: 1, y: 1 }), false, "no input without control")
  assert.equal(await live.takeOver(), true)
  assert.equal(live.state.controlEpoch, 42)
  await tick()
  await live.input("type_text", { text: "hi" })
  const input = calls.find((c) => c.path === "/v1/computer/person/input")
  assert.deepEqual(input?.body, { panel_id: "p2", control_epoch: 42, snapshot_epoch: 9, tool: "type_text", args: { text: "hi" } })
  assert.ok(t.pending.some((p) => p.ms === RENEW_MS), "the lease is renewed")
  t.fire(RENEW_MS); await tick(); await tick()
  assert.ok(calls.some((c) => c.body?.action === "renew" && c.body?.control_epoch === 42))
  await live.handBack()
  assert.deepEqual(calls.filter((c) => c.path === "/v1/computer/control").at(-1)?.body, { action: "handback", panel_id: "p2", control_epoch: 42 })
  assert.equal(live.state.controlEpoch, 0)

  await live.takeOver()
  await live.close()
  assert.deepEqual(calls.filter((c) => c.path === "/v1/computer/control").at(-1)?.body, { action: "handback", panel_id: "p2", control_epoch: 42 }, "closing while in control hands back")
})

test("emergency stop and resume reach their routes; a refusal keeps its code", async () => {
  let stopped = false
  const { calls, api } = machine({
    "/v1/computer/status": () => ({ ...baseStatus, stopped }),
    "/v1/computer/person/snapshot": () => ({ image_base64: "", media_type: "image/png", width: 1, height: 1, snapshot_epoch: 1 }),
    "/v1/computer/stop": () => { stopped = true; return {} },
    "/v1/computer/resume": () => { stopped = false; return {} },
    "/v1/computer/control": () => new ComputerRefusal("computer_person_controlling", 409, "someone else"),
  })
  const live = new ComputerLive(api, "p3", () => {}, { timers: manualTimers().timers })
  await live.stop(); await live.resume()
  await tick()
  assert.ok(calls.some((c) => c.path === "/v1/computer/stop") && calls.some((c) => c.path === "/v1/computer/resume"))
  assert.equal(await live.takeOver(), false)
  assert.equal((live.state.actError as ComputerRefusal).code, "computer_person_controlling")
})

test("an open panel watches a working Agent without asking for control", async () => {
  const holder = { kind: "bot", id: "working" }
  const { calls, api } = machine({
    "/v1/computer/status": () => ({ ...baseStatus, holder }),
    "/v1/computer/person/snapshot": () => screen,
  })
  const live = new ComputerLive(api, "watch", () => {}, { timers: manualTimers().timers })
  await live.poll()
  assert.deepEqual(live.state.status?.holder, holder)
  assert.equal(live.state.snapshot?.snapshot_epoch, screen.snapshot_epoch)
  assert.equal(await live.input("press_key", { key: "Enter" }), false)
  assert.deepEqual(calls.map(({ path }) => path), ["/v1/computer/status", "/v1/computer/person/snapshot"])
})

test("emergency stop sends during an input and later input cannot revive stopped controls", async () => {
  let holder: ReturnType<typeof human> | undefined
  let stopped = false
  const input = deferred<object>(), stop = deferred<object>()
  const { calls, api } = machine({
    "/v1/computer/status": () => ({ ...baseStatus, stopped, human: holder }),
    "/v1/computer/person/snapshot": () => screen,
    "/v1/computer/control": (b) => {
      if (b?.action === "handback") { holder = undefined; return {} }
      holder = human("stop")
      return { control: holder }
    },
    "/v1/computer/person/input": () => input.promise,
    "/v1/computer/stop": () => stop.promise,
  })
  const live = new ComputerLive(api, "stop", () => {}, { timers: manualTimers().timers })
  await live.poll()
  assert.equal(await live.takeOver(), true)
  await tick()
  const sending = live.input("press_key", { key: "Enter" })
  assert.equal(live.state.busy, true)
  const stopping = live.stop()
  assert.equal(live.state.stopping, true)
  assert.equal(calls.at(-1)?.path, "/v1/computer/stop")
  stopped = true
  stop.resolve({})
  await stopping
  assert.equal(live.state.stopped, true)
  assert.equal(live.state.controlEpoch, 0)
  assert.equal(live.state.snapshot, null)
  input.resolve({})
  await sending
  await tick()
  assert.equal(canSendInput(live.state), false)
  assert.equal(live.state.stopped, true)
})

test("an observed stop clears control before another frame is requested", async () => {
  let holder: ReturnType<typeof human> | undefined
  let stopped = false
  const { calls, api } = machine({
    "/v1/computer/status": () => ({ ...baseStatus, stopped, human: holder }),
    "/v1/computer/person/snapshot": () => screen,
    "/v1/computer/control": (b) => {
      if (b?.action === "handback") { holder = undefined; return {} }
      holder = human("observed-stop")
      return { control: holder }
    },
  })
  const live = new ComputerLive(api, "observed-stop", () => {}, { timers: manualTimers().timers })
  await live.poll()
  assert.equal(await live.takeOver(), true)
  await tick()
  assert.equal(canSendInput(live.state), true)
  stopped = true
  const snapshots = calls.filter((c) => c.path.endsWith("/snapshot")).length
  await live.poll()
  assert.equal(live.state.stopped, true)
  assert.equal(live.state.controlEpoch, 0)
  assert.equal(live.state.snapshot, null)
  assert.equal(calls.filter((c) => c.path.endsWith("/snapshot")).length, snapshots)
})

test("a failed snapshot leaves the last frame visible while blocking input until a fresh frame", async () => {
  let holder: ReturnType<typeof human> | undefined
  let broken = false
  const { calls, api } = machine({
    "/v1/computer/status": () => ({ ...baseStatus, human: holder }),
    "/v1/computer/person/snapshot": () => broken ? new ComputerRefusal("computer_timeout", 504, "capture failed") : screen,
    "/v1/computer/control": () => { holder = human("stale"); return { control: holder } },
  })
  const live = new ComputerLive(api, "stale", () => {}, { timers: manualTimers().timers })
  await live.poll()
  assert.equal(await live.takeOver(), true)
  await tick()
  assert.equal(canSendInput(live.state), true)
  const lastFrame = live.state.snapshot
  broken = true
  await live.poll()
  assert.equal(live.state.snapshot, lastFrame)
  assert.equal((live.state.readError as ComputerRefusal).code, "computer_timeout")
  assert.equal(await live.input("press_key", { key: "Enter" }), false)
  assert.equal(calls.some((c) => c.path.endsWith("/input")), false)
  broken = false
  await live.poll()
  assert.equal(live.state.readError, null)
  assert.equal(canSendInput(live.state), true)
})

test("closing during takeover hands back the late epoch and permits retry after failure", async () => {
  const takeover = deferred<object>()
  let refused = true
  const { calls, api } = machine({
    "/v1/computer/status": () => baseStatus,
    "/v1/computer/person/snapshot": () => screen,
    "/v1/computer/control": (b) => b?.action === "takeover" ? takeover.promise
      : refused ? new ComputerRefusal("computer_unreachable", 503, "network down") : {},
  })
  const t = manualTimers()
  const live = new ComputerLive(api, "leaving", () => {}, { timers: t.timers })
  await live.poll()
  const taking = live.takeOver()
  const closing = live.close()
  takeover.resolve({ control: human("leaving", 87) })
  assert.equal(await taking, false)
  assert.equal(await closing, false)
  assert.deepEqual(calls.at(-1)?.body, { action: "handback", panel_id: "leaving", control_epoch: 87 })
  assert.equal((live.state.handbackError as ComputerRefusal).code, "computer_unreachable")
  assert.equal(live.state.controlEpoch, 0)
  assert.equal(t.pending.length, 0)
  refused = false
  assert.equal(await live.close(), true)
  assert.deepEqual(calls.at(-1)?.body, { action: "handback", panel_id: "leaving", control_epoch: 87 })
  assert.equal(live.state.handbackError, null)
})

test("a remote permission request is refused as local-only, with its code", async () => {
  const { api } = machine({ "/v1/computer/setup/request-permission": () => new ComputerRefusal("computer_local_action_required", 403, "at this machine") })
  await assert.rejects(api.requestPermission("accessibility"), (e: unknown) => e instanceof ComputerRefusal && e.code === "computer_local_action_required")
})

test("the allowlist adds once, removes, and a Bot's list parses lines and commas", () => {
  assert.deepEqual(withApp(["a"], "  b "), ["a", "b"])
  const same = ["a"]
  assert.equal(withApp(same, "a"), same); assert.equal(withApp(same, "  "), same)
  assert.deepEqual(withoutApp(["a", "b"], "a"), ["b"])
  assert.deepEqual(parseAppList("com.a, com.b\ncom.a\n\n"), ["com.a", "com.b"])
  const now = Date.parse("2026-12-02T00:00:00Z")
  assert.deepEqual(grantState(undefined, now), { kind: "none" })
  assert.equal(grantState("2026-12-02T01:00:00Z", now).kind, "until")
  assert.equal(grantState("2026-12-01T23:00:00Z", now).kind, "expired")
})

test("the settings headline says what most needs saying, and counts only checked gaps", () => {
  const now = Date.parse("2026-12-02T00:00:00Z")
  const settings = { enabled: true, stopped: false, app_policy_mode: "all_apps" as const, allowed_apps: [], allow_foreground: false }
  const status = (over: Record<string, unknown> = {}) => ({
    ok: true, enabled: true, stopped: false, state_error: false, app_policy_mode: "all_apps" as const, allowed_apps: 0,
    allow_foreground: false, quarantined: false, waiters: 0, audit_write_failed: false,
    platform: { supported: true, permissions: { accessibility: true, screen_recording: true } }, driver: { state: "running" }, ...over,
  }) as Parameters<typeof missingReadiness>[0]
  assert.deepEqual(computerHeadline(settings, status(), now), { kind: "ready" })
  assert.deepEqual(computerHeadline({ ...settings, enabled: false }, status(), now), { kind: "off" })
  assert.deepEqual(computerHeadline({ ...settings, enabled: false, stopped: true }, status(), now), { kind: "stopped" })
  assert.deepEqual(computerHeadline(settings, null, now), { kind: "checking" })
  assert.deepEqual(computerHeadline(settings, status({ platform: { supported: false } }), now), { kind: "unsupported" })
  assert.deepEqual(computerHeadline(settings, status({ quarantined: true }), now), { kind: "quarantined" })
  assert.deepEqual(computerHeadline({ ...settings, grant_expires_at: "2026-12-01T23:00:00Z" }, status(), now), { kind: "expired" })
  const missing = status({ driver: { state: "missing" }, platform: { supported: true, permissions: { accessibility: false } } })
  assert.deepEqual(missingReadiness(missing), ["driver", "accessibility"], "an unchecked screen recording is not counted")
  assert.deepEqual(missingReadiness(status({ driver: { state: "stopped" } })), [], "an idle driver starts on the first command")
  assert.deepEqual(computerHeadline(settings, status({ driver: { state: "stopped" } }), now), { kind: "ready" })
  assert.deepEqual(computerHeadline(settings, missing, now), { kind: "needs", count: 2 })
})

test("only a pointer click maps to the picture's own pixels", () => {
  const rect = { left: 100, top: 50, width: 100, height: 50 }, shot = { width: 1000, height: 500 }
  assert.deepEqual(pictureClick({ detail: 1, clientX: 150, clientY: 75 }, rect, shot), { x: 500, y: 250 })
  assert.deepEqual(pictureClick({ detail: 1, clientX: 100, clientY: 50 }, rect, shot), { x: 0, y: 0 })
  assert.equal(pictureClick({ detail: 0, clientX: 0, clientY: 0 }, rect, shot), null)
  for (const empty of [{ width: 0, height: 0 }, { width: 0, height: 500 }, { width: 1000, height: 0 }]) {
    assert.equal(pictureClick({ detail: 1, clientX: 150, clientY: 75 }, rect, empty), null, `${empty.width}x${empty.height}`)
  }
})

test("every Computer word is served in English and Taiwan Traditional Chinese with the same holes", () => {
  const copy = JSON.parse(readFileSync(new URL("./copy.json", import.meta.url), "utf8")) as Record<string, Record<string, string>>
  const serverRefusals = [
    "disabled", "stopped", "person_controlling", "busy", "queue_full", "tool_not_allowed", "app_not_allowed",
    "foreground_not_allowed", "grant_expired", "target_stale", "target_unverified", "driver_missing",
    "driver_integrity_failed", "driver_quarantined", "driver_unavailable", "platform_unsupported", "timeout",
    "bad_request", "result_too_large", "audit_unavailable", "state_write_failed", "local_action_required", "epoch_mismatch",
    "approval_denied", "approval_timeout", "screen_locked",
  ]
  for (const code of serverRefusals) {
    const key = `why.computer_${code}`
    assert.ok(copy.en[key], key)
    assert.match(copy["zh-Hant"][key], /\p{Script=Han}/u, key)
  }
  const holes = (s: string) => [...s.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort().join(",")
  for (const lang of ["en", "zh-Hant"]) {
    const served = JSON.parse(readFileSync(new URL(`../../public/catalogs/${lang}.json`, import.meta.url), "utf8")) as Record<string, string>
    for (const [key, value] of Object.entries(copy.en)) {
      const shown = served[`computer.${key}`]
      assert.ok(shown, `${lang} lacks computer.${key}`)
      assert.equal(shown, copy[lang][key], `${lang} computer.${key} is the source's`)
      assert.equal(holes(shown), holes(value), `${lang} computer.${key} keeps its holes`)
    }
  }
})

test("a quarantined driver resets through resume with clear_quarantine, from the live panel", async () => {
  let quarantined = true
  const { calls, api } = machine({
    "/v1/computer/status": () => ({ ...baseStatus, quarantined }),
    "/v1/computer/person/snapshot": () => screen,
    "/v1/computer/resume": (body) => { if (body?.clear_quarantine) quarantined = false; return {} },
  })
  const live = new ComputerLive(api, "pq", () => {}, { timers: manualTimers().timers })
  await live.poll()
  assert.equal(live.state.status?.quarantined, true)
  assert.equal(await live.clearQuarantine(), true)
  await tick(); await tick()
  assert.deepEqual(calls.find((c) => c.path === "/v1/computer/resume")?.body, { clear_quarantine: true })
  assert.equal(live.state.status?.quarantined, false)
  assert.equal(await live.clearQuarantine(), false, "nothing to reset once the driver is healthy")
  await api.resume()
  assert.deepEqual(calls.filter((c) => c.path === "/v1/computer/resume").at(-1)?.body, {}, "a plain resume does not clear a quarantine")
})

/** Show a served catalog for `run`, with the little of a document the catalog writes to. */
async function inCatalog(lang: "en" | "zh-Hant", run: () => void | Promise<void>) {
  const { activateCatalog, resetCatalogForTest } = await import("../catalog.ts")
  const previous = Object.getOwnPropertyDescriptor(globalThis, "document")
  Object.defineProperty(globalThis, "document", { configurable: true, value: { documentElement: { lang: "en", dir: "ltr", setAttribute() {} } } })
  try {
    activateCatalog(JSON.parse(readFileSync(new URL(`../../public/catalogs/${lang}.json`, import.meta.url), "utf8")), lang)
    await run()
  } finally {
    resetCatalogForTest()
    if (previous) Object.defineProperty(globalThis, "document", previous)
    else Reflect.deleteProperty(globalThis, "document")
  }
}

test("an action whose outcome is unknown says to check the screen, not that it failed", async () => {
  const { computerFailure } = await import("./words.ts")
  const { outcomeUnknown } = await import("./api.ts")
  const cloudUnknown = new ComputerRefusal("receipt_outcome_unknown", 504, "", "", "unknown")
  const timeout = new ComputerRefusal("computer_timeout", 504, "", "", "", "delivery unknown")
  const driver = new ComputerRefusal("computer_driver_unavailable", 503, "", "", "", "delivery unknown")
  const notDelivered = new ComputerRefusal("computer_timeout", 504, "", "", "", "not delivered")
  const driverFailed = new ComputerRefusal("computer_driver_unavailable", 503, "", "", "", "driver reported an error")
  const bare = new ComputerRefusal("computer_driver_unavailable", 503, "")
  const refused = new ComputerRefusal("computer_app_not_allowed", 403, "")
  for (const error of [cloudUnknown, timeout, driver]) assert.equal(outcomeUnknown(error), true, error.code)
  for (const error of [notDelivered, driverFailed, bare, refused]) assert.equal(outcomeUnknown(error), false, error.code + " " + error.detail)
  const daemon = computerApi(async () => new Response(JSON.stringify({ ok: false, code: "computer_timeout", detail: "not delivered" }), { status: 504 }))
  const notSent = await daemon.input("p", 1, 1, "click", {}).catch((e: unknown) => e)
  assert.equal((notSent as ComputerRefusal).detail, "not delivered", "the daemon's detail is kept on the refusal")
  assert.equal(outcomeUnknown(notSent), false)
  const viaCloud = computerApi(async () => new Response(JSON.stringify({ ok: false, code: "receipt_outcome_unknown", outcome: "unknown" }), { status: 504 }))
  const kept = await viaCloud.stop().catch((e: unknown) => e)
  assert.equal((kept as ComputerRefusal).outcome, "unknown", "the relay's outcome is kept on the refusal")
  for (const [lang, said] of [["en", "Could not confirm whether this action completed. Check the screen before trying again."], ["zh-Hant", "無法確認操作是否已完成，重試前請先查看畫面。"]] as const) {
    await inCatalog(lang, () => {
      assert.equal(computerFailure(timeout, "actFailed"), said)
      assert.equal(computerFailure(cloudUnknown, "saveFailed"), said)
      assert.doesNotMatch(computerFailure(refused, "actFailed"), /confirm|確認/)
      for (const error of [notDelivered, driverFailed]) assert.notEqual(computerFailure(error, "saveFailed"), said, error.detail)
    })
  }
})

test("the record's outcomes and the person's own rows are shown in the person's language", async () => {
  const { auditOutcomeWord, cw } = await import("./words.ts")
  await inCatalog("zh-Hant", () => {
    assert.deepEqual(["ok", "completed", "stopped", "unknown"].map(auditOutcomeWord), ["完成", "完成", "已停止", "無法確認"])
    assert.equal(auditOutcomeWord("something_new"), "something_new")
    assert.equal(cw("auditPerson"), "本人")
  })
})

const pending = (id = "ap-1") => ({ id, actor_kind: "bot" as const, actor_id: "bot-1234567", actor_name: "Fixture Bot", tool: "click",
  app: "fixture-a", created_at: "2026-12-02T00:00:00Z", expires_at: "2099-01-01T00:00:00Z" })
const holder = { kind: "bot" as const, id: "bot-1234567", display_name: "Fixture Bot" }
const view = (seq: number) => ({ seq, captured_at: "2026-12-02T00:00:00Z", width: 4, height: 3, op: "click", app: "fixture-a", actor_name: "Fixture Bot" })

test("the approval dialog's three answers reach the daemon with the request's id, and a failed answer keeps the dialog", async () => {
  const { ComputerOverlay } = await import("./overlay.ts")
  for (const decision of ["once", "15m", "deny"] as const) {
    let status: Record<string, unknown> = { ...baseStatus, holder, pending_approval: pending() }
    const { calls, api } = machine({
      "/v1/computer/status": () => status,
      "/v1/computer/approval": (body) => { status = { ...baseStatus, holder }; return { decision: body?.decision } },
    })
    const t = manualTimers()
    const overlay = new ComputerOverlay(api, () => {}, { timers: t.timers })
    await overlay.poll()
    assert.equal(overlay.state.status?.pending_approval?.id, "ap-1")
    assert.equal(await overlay.decide(decision), true)
    assert.deepEqual(calls.find((c) => c.path === "/v1/computer/approval")?.body, { id: "ap-1", decision })
    assert.equal(overlay.state.status?.pending_approval ?? null, null, decision + " closes the dialog")
    overlay.close()
  }
  const { api } = machine({
    "/v1/computer/status": () => ({ ...baseStatus, holder, pending_approval: pending() }),
    "/v1/computer/approval": () => new ComputerRefusal("computer_approval_timeout", 409, ""),
  })
  const overlay = new ComputerOverlay(api, () => {}, { timers: manualTimers().timers })
  await overlay.poll()
  assert.equal(await overlay.decide("once"), false)
  assert.equal(refusalCodeOf(overlay.state.decideError), "computer_approval_timeout")
  assert.equal(overlay.state.deciding, false)
  assert.equal(overlay.state.status?.pending_approval?.id, "ap-1", "a refused answer leaves the question open")
  overlay.close()
  const { computerRefusalReason, auditOpWord } = await import("./words.ts")
  await inCatalog("en", () => {
    assert.equal(computerRefusalReason("computer_approval_denied"), "the person denied this computer action")
    assert.equal(computerRefusalReason("computer_approval_timeout"), "nobody approved the computer action in time")
    assert.equal(computerRefusalReason("computer_screen_locked"), "the screen is locked; unlock this computer first")
    assert.equal(auditOpWord("approve"), "Approve")
  })
  await inCatalog("zh-Hant", () => {
    assert.equal(computerRefusalReason("computer_approval_denied"), "本人拒絕了這次電腦操作")
    assert.equal(computerRefusalReason("computer_approval_timeout"), "沒有人及時同意這次電腦操作")
    assert.equal(computerRefusalReason("computer_screen_locked"), "螢幕已鎖定，請先解鎖這台電腦")
    assert.equal(auditOpWord("deny"), "拒絕")
  })
})

function refusalCodeOf(error: unknown) { return error instanceof ComputerRefusal ? error.code : "" }

test("the floating picture is fetched once per sequence, cleared when idle or stopped, and a closed machine's late answers are dropped", async () => {
  const { ComputerOverlay, overlayPollDelay, ACTIVE_POLL_MS, IDLE_POLL_MS } = await import("./overlay.ts")
  let status: Record<string, unknown> = { ...baseStatus, holder, last_view: view(3) }
  let previewSeq = 3
  const { calls, api } = machine({
    "/v1/computer/status": () => status,
    "/v1/computer/preview": () => ({ available: true, ...view(previewSeq), media_type: "image/png", image_base64: "AA==" }),
    "/v1/computer/stop": () => ({}),
  })
  const t = manualTimers()
  const overlay = new ComputerOverlay(api, () => {}, { timers: t.timers })
  await overlay.poll(); await tick()
  await overlay.poll(); await tick()
  const previews = () => calls.filter((c) => c.path === "/v1/computer/preview").length
  assert.equal(previews(), 1, "the same sequence is not fetched twice")
  assert.equal(overlay.state.preview?.seq, 3)
  overlay.setCollapsed(true)
  previewSeq = 4; status = { ...status, last_view: view(4) }
  await overlay.poll(); await tick()
  assert.equal(previews(), 1, "a collapsed monitor does not fetch")
  overlay.setCollapsed(false); await tick()
  assert.equal(previews(), 2, "expanding fetches the newer picture")
  assert.equal(overlay.state.preview?.seq, 4)
  status = { ...baseStatus, last_view: view(4) }
  await overlay.poll()
  const shown = () => overlay.state.preview
  assert.equal(shown(), null, "no holder clears the picture")
  status = { ...baseStatus, holder, last_view: view(4) }
  await overlay.poll(); await tick()
  assert.equal(shown()?.seq, 4)
  assert.equal(await overlay.stop(), true)
  assert.equal(calls.filter((c) => c.path === "/v1/computer/stop").length, 1)
  assert.equal(shown(), null, "Emergency stop clears the picture")
  overlay.close()

  let release!: () => void
  const late = machine({
    "/v1/computer/status": () => new Promise((resolve) => { release = () => resolve({ ...baseStatus, holder, pending_approval: pending("old-machine") }) }),
  })
  const changes: unknown[] = []
  const stale = new ComputerOverlay(late.api, (s) => changes.push(s), { timers: manualTimers().timers })
  stale.start(); await tick()
  stale.close()
  release(); await tick(); await tick()
  assert.equal(stale.state.status, null, "a machine switched away from never shows its approval")
  assert.equal(changes.length, 0)

  assert.equal(overlayPollDelay({ ...baseStatus, enabled: false } as never), IDLE_POLL_MS)
  assert.equal(overlayPollDelay({ ...baseStatus, enabled: true } as never), IDLE_POLL_MS)
  assert.equal(overlayPollDelay({ ...baseStatus, enabled: false, holder } as never), ACTIVE_POLL_MS)
  assert.equal(overlayPollDelay({ ...baseStatus, enabled: true, pending_approval: pending("p1") } as never), ACTIVE_POLL_MS)
  assert.equal(overlayPollDelay({ ...baseStatus, enabled: true, human: holder } as never), ACTIVE_POLL_MS)
  assert.equal(overlayPollDelay({ ...baseStatus, enabled: true, waiters: 1 } as never), ACTIVE_POLL_MS)
  const fixedNow = Date.parse("2026-12-30T10:00:00Z")
  assert.equal(overlayPollDelay({ ...baseStatus, enabled: true, approved_until: "2026-12-30T10:05:00Z" } as never, fixedNow), ACTIVE_POLL_MS)
  assert.equal(overlayPollDelay({ ...baseStatus, enabled: true, approved_until: "2026-12-30T09:59:00Z" } as never, fixedNow), IDLE_POLL_MS)
  const { DENIED_POLL_MS } = await import("./overlay.ts")
  for (const status of [401, 403, 404] as const) {
    let fail = true
    const m = machine({
      "/v1/computer/status": () => fail ? new ComputerRefusal("refused", status, "") : { ...baseStatus, holder },
    })
    const t = manualTimers()
    const ov = new ComputerOverlay(m.api, () => {}, { timers: t.timers })
    const currentStatus = () => ov.state.status
    await ov.poll()
    assert.equal(currentStatus(), null, `${status} clears overlay`)
    assert.equal(t.pending.length, 1, `${status} schedules low-frequency recovery backoff`)
    assert.equal(t.pending[0].ms, DENIED_POLL_MS, `${status} backs off to DENIED_POLL_MS`)
    fail = false
    assert.equal(t.fire(DENIED_POLL_MS), true)
    await tick(); await tick()
    assert.equal(currentStatus()?.holder?.id, holder.id, `${status} recovers once daemon answers 200`)
    assert.equal(t.pending[0]?.ms, ACTIVE_POLL_MS, "normal cadence resumes after recovery")
    ov.close()
  }

  // An in-flight preview started before a 403 or holder change must never land after recovery.
  let releaseOldPreview!: () => void
  let phase: "holder1" | "denied" | "holder2" = "holder1"
  const holder2 = { ...holder, id: "s2", title: "Session 2" }
  const race = machine({
    "/v1/computer/status": () => {
      if (phase === "denied") return new ComputerRefusal("refused", 403, "")
      if (phase === "holder2") return { ...baseStatus, holder: holder2, last_view: view(2) }
      return { ...baseStatus, holder, last_view: view(7) }
    },
    "/v1/computer/preview": () => {
      if (phase === "holder1") {
        return new Promise((resolve) => {
          releaseOldPreview = () => resolve({ available: true, ...view(7), media_type: "image/png", image_base64: "OLD" })
        })
      }
      return { available: true, ...view(2), media_type: "image/png", image_base64: "NEW" }
    },
  })
  const raceOverlay = new ComputerOverlay(race.api, () => {}, { timers: manualTimers().timers })
  const racePreview = () => raceOverlay.state.preview
  await raceOverlay.poll(); await tick()
  phase = "denied"
  await raceOverlay.poll(); await tick()
  assert.equal(racePreview(), null, "403 clears overlay immediately")
  releaseOldPreview(); await tick(); await tick()
  assert.equal(racePreview(), null, "late preview from before 403 is discarded")
  phase = "holder2"
  await raceOverlay.poll(); await tick(); await tick()
  assert.equal(racePreview()?.seq, 2, "new holder fetches its own lower-seq preview cleanly")
  assert.equal(racePreview()?.image_base64, "NEW")
  raceOverlay.close()
})

test("the embedded desktop app delegates local overlay to the native panel, but keeps remote machines in the console", async () => {
  const { nativeOverlayHandles } = await import("./overlay.ts")
  assert.equal(nativeOverlayHandles({ remote: false }, { __clawdlineNativeComputerOverlay: true }), true)
  assert.equal(nativeOverlayHandles({ remote: true }, { __clawdlineNativeComputerOverlay: true }), false)
  assert.equal(nativeOverlayHandles({ remote: false }, {}), false)
  assert.equal(nativeOverlayHandles({ remote: true }, {}), false)
})

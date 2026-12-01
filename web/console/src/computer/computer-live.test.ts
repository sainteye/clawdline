import { test } from "node:test"
import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { computerApi, ComputerRefusal, type ComputerFetch } from "./api.ts"
import { ComputerLive, pictureClick, RENEW_MS, type LiveTimers } from "./live.ts"
import { grantState, parseAppList, withApp, withoutApp, GRANT_CHOICES } from "./settings-model.ts"

const tick = () => new Promise<void>((resolve) => setImmediate(resolve))
type Call = { method: string; path: string; body?: Record<string, unknown> }

const baseStatus = { ok: true, platform: { supported: true }, driver: { state: "running" }, enabled: true, stopped: false, state_error: false,
  app_policy_mode: "allowlist", allowed_apps: 1, allow_foreground: false, quarantined: false, waiters: 0, audit_write_failed: false }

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
  const { calls, api } = machine({
    "/v1/computer/status": () => baseStatus,
    "/v1/computer/person/snapshot": () => ({ image_base64: "AA==", media_type: "image/png", width: 200, height: 100, snapshot_epoch: 9 }),
    "/v1/computer/control": (b) => b?.action === "handback" ? {} : { control: { control_epoch: 42 } },
    "/v1/computer/person/input": () => ({}),
  })
  const t = manualTimers()
  const live = new ComputerLive(api, "p2", () => {}, { timers: t.timers })
  await live.poll()
  assert.equal(await live.input("click", { x: 1, y: 1 }), false, "no input without control")
  assert.equal(await live.takeOver(), true)
  assert.equal(live.state.controlEpoch, 42)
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
  const { calls, api } = machine({
    "/v1/computer/status": () => baseStatus,
    "/v1/computer/person/snapshot": () => ({ image_base64: "", media_type: "image/png", width: 1, height: 1, snapshot_epoch: 1 }),
    "/v1/computer/stop": () => ({}),
    "/v1/computer/resume": () => ({}),
    "/v1/computer/control": () => new ComputerRefusal("computer_person_controlling", 409, "someone else"),
  })
  const live = new ComputerLive(api, "p3", () => {}, { timers: manualTimers().timers })
  await live.stop(); await live.resume()
  assert.ok(calls.some((c) => c.path === "/v1/computer/stop") && calls.some((c) => c.path === "/v1/computer/resume"))
  assert.equal(await live.takeOver(), false)
  assert.equal((live.state.actError as ComputerRefusal).code, "computer_person_controlling")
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
  assert.deepEqual(GRANT_CHOICES.map((c) => c.update), [{ clear_grant: true }, { grant_duration_minutes: 15 }, { grant_duration_minutes: 60 }, { grant_duration_minutes: 240 }])
  const now = Date.parse("2026-12-02T00:00:00Z")
  assert.deepEqual(grantState(undefined, now), { kind: "none" })
  assert.equal(grantState("2026-12-02T01:00:00Z", now).kind, "until")
  assert.equal(grantState("2026-12-01T23:00:00Z", now).kind, "expired")
})

test("a click maps to the picture's own pixels", () => {
  assert.deepEqual(pictureClick(150, 75, { left: 100, top: 50, width: 100, height: 50 }, { width: 1000, height: 500 }), { x: 500, y: 250 })
  assert.deepEqual(pictureClick(0, 0, { left: 100, top: 50, width: 100, height: 50 }, { width: 1000, height: 500 }), { x: 0, y: 0 })
})

test("every Computer word is served in English and Taiwan Traditional Chinese with the same holes", () => {
  const copy = JSON.parse(readFileSync(new URL("./copy.json", import.meta.url), "utf8")) as Record<string, Record<string, string>>
  const holes = (s: string) => [...s.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort().join(",")
  for (const lang of ["en", "zh-Hant"]) {
    const served = JSON.parse(readFileSync(new URL(`../../public/catalogs/${lang}.json`, import.meta.url), "utf8")) as Record<string, string>
    for (const [key, value] of Object.entries(copy.en)) {
      const shown = served[`computer.${key}`]
      assert.ok(shown, `${lang} lacks computer.${key}`)
      assert.equal(shown, copy[lang][key], `${lang} computer.${key} is the source's`)
      assert.equal(holes(shown), holes(value), `${lang} computer.${key} keeps its holes`)
      assert.doesNotMatch(shown, /\bMac\b/u, "a shown sentence never calls the machine a Mac")
    }
  }
})

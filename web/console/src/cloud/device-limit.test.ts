// The device-limit card, against a fake control plane:
// `node --test web/console/src/cloud/device-limit.test.ts`.
//
// The test uses the real viewer session, so the requests checked
// here are the ones the hosted console sends; only `fetch`, storage and
// IndexedDB are fakes. The fake answers as `api/src/routes/auth.ts` does: a
// full account refuses `POST /v1/auth/session` with `409 device_limit_reached`,
// the fresh login ticket may then list and revoke, and after one revoke the
// same ticket is given a session.
import { test } from "node:test"
import assert from "node:assert/strict"
import { COPIED_TIER_FALLBACK, DeviceLimitRun, RECENT_USE_MS, byIdle, knownTier, readFailure, type DeviceLimitState } from "./device-limit.ts"
import { CloudViewerSession } from "./cloud-boot.ts"
import { cloudViewerDeviceMetadata } from "./cloud-onboarding.ts"

const API = "https://api.example.test"
const CONFIG = { appOrigin: "https://app.example.test", apiOrigin: API, relayURL: "wss://relay.example.test", build: "test", strings: {} }

const DEVICES = [
  { id: "dev_old", kind: "browser", name: "Browser", created_at: "2026-08-01T10:00:00.000Z", last_seen_at: "2026-08-02T10:00:00.000Z" },
  { id: "dev_phone", kind: "ios", name: "iPhone", created_at: "2026-09-01T10:00:00.000Z", last_seen_at: null },
]

interface Asked {
  method: string
  path: string
}

/** The control plane as a full account sees it, recording each request. */
function plane(options: { listStatus?: number; listCode?: string; revokeStatus?: number; tier?: string } = {}) {
  const asked: Asked[] = []
  let free = false
  const reply = (status: number, body: unknown) =>
    ({ status, json: () => Promise.resolve(body) }) as Response
  const fetch = (url: string, init?: RequestInit) => {
    const method = init?.method ?? "GET"
    const path = url.slice(API.length)
    asked.push({ method, path })
    if (path === "/v1/auth/session" && method === "GET") {
      return Promise.resolve(reply(401, { error: { code: "no_session", message: "Sign in first" } }))
    }
    if (path === "/v1/auth/session" && method === "POST") {
      return Promise.resolve(
        free
          ? reply(201, { account_id: "acct_test", device_id: "dev_new", caps: ["read_sessions"] })
          : reply(409, {
              error: {
                code: "device_limit_reached",
                message: "limit",
                details: options.tier === undefined ? { tier: "pro", limit: 2 } : { limit: 2 },
              },
            }),
      )
    }
    if (path === "/v1/auth/recovery/devices" && method === "GET") {
      if (options.listStatus) {
        return Promise.resolve(
          reply(options.listStatus, { error: { code: options.listCode ?? "boom", message: "no" } }),
        )
      }
      return Promise.resolve(reply(200, { tier: options.tier ?? "pro", limit: 2, active: 2, devices: DEVICES }))
    }
    if (path.startsWith("/v1/auth/recovery/devices/") && method === "DELETE") {
      if (options.revokeStatus) {
        return Promise.resolve(reply(options.revokeStatus, { error: { code: "unknown_device", message: "No such device" } }))
      }
      free = true
      return Promise.resolve(reply(200, { status: "revoked", active: 1, limit: 2 }))
    }
    return Promise.resolve(reply(404, { error: { code: "not_found", message: path } }))
  }
  return { asked, fetch }
}

/** Just enough IndexedDB for `storeCryptoKey` to put a key away. */
function keyStore() {
  const kept = new Map<string, unknown>()
  const db = {
    objectStoreNames: { contains: () => true },
    createObjectStore() {},
    close() {},
    transaction() {
      const tx: { oncomplete?: () => void; onerror?: () => void; onabort?: () => void; objectStore: () => unknown } = {
        objectStore: () => ({
          put(value: unknown, name: string) {
            kept.set(name, value)
            queueMicrotask(() => tx.oncomplete?.())
          },
        }),
      }
      return tx
    },
  }
  return {
    kept,
    open() {
      const request: { result: unknown; onsuccess?: () => void; onupgradeneeded?: () => void } = { result: db }
      queueMicrotask(() => request.onsuccess?.())
      return request
    },
  }
}

function memoryStorage() {
  const held = new Map<string, string>()
  return {
    getItem: (key: string) => held.get(key) ?? null,
    setItem: (key: string, value: string) => void held.set(key, value),
    removeItem: (key: string) => void held.delete(key),
  }
}

function session(control: ReturnType<typeof plane>) {
  return new CloudViewerSession({
    config: CONFIG,
    fetch: control.fetch,
    storage: memoryStorage(),
    indexedDB: keyStore() as unknown as IDBFactory,
    deviceKind: "browser",
    deviceName: "Browser",
  })
}

test("a full account lists its devices, and removing one asks for the session again and gets it", async () => {
  const control = plane()
  const viewer = session(control)
  const refused = await viewer.ensureSession()
  assert.equal(refused.state, "device_limit_reached")

  const states: DeviceLimitState[] = []
  const continued: Promise<unknown>[] = []
  const run = new DeviceLimitRun(viewer, {
    onState: (state: DeviceLimitState) => states.push(state),
    continueSignIn: () => continued.push(viewer.ensureSession()),
    tier: refused.tier,
    limit: refused.limit,
  })
  await run.load()
  const listed = run.current
  assert.equal(listed.phase, "listed")
  assert.ok(listed.phase === "listed")
  assert.deepEqual(
    listed.devices.map((d: { id: string }) => d.id),
    ["dev_phone", "dev_old"],
    "the card lists every active device, the one never used since it was added first",
  )
  assert.equal(listed.tier, "pro")
  assert.equal(listed.limit, 2)
  assert.equal(listed.devices[0]!.last_seen_at, null, "a device never seen since it was added says so, not a made-up time")

  await run.revoke("dev_old")
  assert.equal(control.asked.filter((a) => a.method === "DELETE").length, 0, "nothing is removed before the in-card question is answered")

  run.ask("dev_old")
  assert.equal(run.current.phase === "listed" && run.current.asking, "dev_old")
  await run.revoke("dev_old")
  assert.equal(run.current.phase, "continuing")
  assert.equal(continued.length, 1, "a confirmed revoke asks for the session once")
  const signedIn = (await continued[0]) as { state: string; deviceID: string }
  assert.equal(signedIn.state, "ready", "the freed slot is taken without a reload")
  assert.equal(signedIn.deviceID, "dev_new")

  assert.deepEqual(control.asked, [
    { method: "GET", path: "/v1/auth/session" },
    { method: "POST", path: "/v1/auth/session" },
    { method: "GET", path: "/v1/auth/recovery/devices" },
    { method: "DELETE", path: "/v1/auth/recovery/devices/dev_old" },
    { method: "GET", path: "/v1/auth/session" },
    { method: "POST", path: "/v1/auth/session" },
  ])
  assert.deepEqual(states.map((s) => s.phase), ["loading", "listed", "listed", "listed", "continuing"])
})

test("an expired login ticket is told apart from a list that failed for another reason", async () => {
  const expired = new DeviceLimitRun(session(plane({ listStatus: 401, listCode: "no_login_ticket" })), {
    onState: () => {},
    continueSignIn: () => assert.fail("nothing was revoked"),
  })
  await expired.load()
  assert.deepEqual(expired.current, {
    phase: "list_failed",
    failure: { step: "list", code: "no_login_ticket", expired: true },
  })

  const broken = new DeviceLimitRun(session(plane({ listStatus: 503, listCode: "store_unavailable" })), {
    onState: () => {},
    continueSignIn: () => assert.fail("nothing was revoked"),
  })
  await broken.load()
  assert.deepEqual(broken.current, {
    phase: "list_failed",
    failure: { step: "list", code: "store_unavailable", expired: false },
  })
})

test("a revoke that fails keeps the list on screen with the reason, and does not sign in", async () => {
  const control = plane({ revokeStatus: 404 })
  let asked = 0
  const run = new DeviceLimitRun(session(control), { onState: () => {}, continueSignIn: () => asked++ })
  await run.load()
  run.ask("dev_phone")
  await run.revoke("dev_phone")
  const after = run.current
  assert.equal(after.phase, "listed")
  assert.ok(after.phase === "listed")
  assert.deepEqual(after.failure, { step: "revoke", code: "unknown_device", expired: false })
  assert.equal(after.revoking, null)
  assert.equal(after.devices.length, 2)
  assert.equal(asked, 0)
})

test("the copied session's English stand-in is never shown as a plan's name", async () => {
  assert.equal(knownTier(COPIED_TIER_FALLBACK), null)
  assert.equal(knownTier(""), null)
  assert.equal(knownTier(undefined), null)
  assert.equal(knownTier("pro"), "pro")

  const run = new DeviceLimitRun(session(plane({ tier: COPIED_TIER_FALLBACK })), {
    onState: () => {},
    continueSignIn: () => {},
    tier: COPIED_TIER_FALLBACK,
  })
  await run.load()
  assert.equal(run.current.phase === "listed" && run.current.tier, null)
})

test("a fetch that never reached the control plane says so", () => {
  assert.deepEqual(readFailure("list", new TypeError("Failed to fetch")), {
    step: "list",
    code: "network_unreachable",
    expired: false,
  })
})

test("devices are ordered by how long they have gone unused", () => {
  const row = (id: string, last_seen_at: string | null) => ({ id, kind: "browser", name: id, created_at: null, last_seen_at })
  const ordered = byIdle([
    row("today", "2026-10-19T08:00:00.000Z"),
    row("month", "2026-09-19T08:49:00.000Z"),
    row("never", null),
    row("unreadable", "not a time"),
    row("week", "2026-10-13T13:00:00.000Z"),
    row("also-today", "2026-10-19T08:00:00.000Z"),
  ])
  assert.deepEqual(
    ordered.map((d) => d.id),
    ["never", "unreadable", "month", "week", "today", "also-today"],
    "a device with no readable last use leads, then the oldest use; ties keep the list's order",
  )
})

test("Remove takes a device idle for a day at once, and asks first about one used since", async () => {
  const now = Date.parse("2026-10-19T09:00:00.000Z")
  const recent = new Date(now - RECENT_USE_MS + 60_000).toISOString()
  const stale = new Date(now - RECENT_USE_MS - 60_000).toISOString()
  const devices = [
    { id: "dev_stale", kind: "browser", name: "Safari · macOS", created_at: null, last_seen_at: stale },
    { id: "dev_recent", kind: "ios", name: "iPhone", created_at: null, last_seen_at: recent },
  ]
  const removed: string[] = []
  const viewer = {
    recoveryDevices: () => Promise.resolve({ tier: "pro", limit: 2, active: 2, devices }),
    revokeRecoveryDevice: (id: string) => (removed.push(id), Promise.resolve({})),
  }
  let continued = 0
  const run = new DeviceLimitRun(viewer, { onState: () => {}, continueSignIn: () => continued++ })
  await run.load()

  await run.remove("dev_recent", now)
  assert.deepEqual(removed, [], "a device used in the last day is not removed at a press")
  assert.equal(run.current.phase === "listed" && run.current.asking, "dev_recent")
  run.ask(null)

  await run.remove("dev_stale", now)
  assert.deepEqual(removed, ["dev_stale"], "a device idle for longer is removed without the question")
  assert.equal(run.current.phase, "continuing")
  assert.equal(continued, 1)
})

test("a new browser is named by its browser and its system, never by its user agent", () => {
  const named = (platform: string, userAgent: string) =>
    cloudViewerDeviceMetadata({ navigator: { platform, userAgent, maxTouchPoints: 0 } })
  assert.deepEqual(
    named("MacIntel", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15"),
    { kind: "browser", name: "Safari · macOS" },
  )
  assert.deepEqual(
    named("Win32", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36 Edg/130.0"),
    { kind: "browser", name: "Edge · Windows" },
  )
  assert.deepEqual(
    named("Linux x86_64", "Mozilla/5.0 (X11; Linux x86_64; rv:131.0) Gecko/20100101 Firefox/131.0"),
    { kind: "browser", name: "Firefox · Linux" },
  )
  assert.deepEqual(
    named("MacIntel", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36"),
    { kind: "browser", name: "Chrome · macOS" },
  )
  assert.deepEqual(
    named("MacIntel", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) ClawdlineApp/1"),
    { kind: "browser", name: "Clawdline App · macOS" },
    "the macOS app's Cloud tab is named as the app, not as an unnamed browser",
  )
  assert.deepEqual(named("", ""), { kind: "browser", name: "Web browser" }, "nothing to go on keeps the old name")
})


test("operations discovery requires a fresh explicit session grant and clears before failures", async () => {
  let access: unknown = true
  let unavailable = false
  const seen: boolean[] = []
  const viewer = new CloudViewerSession({ config: CONFIG, storage: memoryStorage(), indexedDB: keyStore() as unknown as IDBFactory,
    onOperationsAccess: (allowed: boolean) => seen.push(allowed),
    fetch: async () => {
      if (unavailable) throw new Error("offline")
      return new Response(JSON.stringify({ account_id: "acct_test", device_id: "dev_test", operations_access: access }))
    },
  })
  viewer.restoreDeviceKey = async () => true
  viewer.readCapabilities = async () => []
  await viewer.ensureSession()
  assert.deepEqual(seen, [false, true])
  access = false
  await viewer.ensureSession()
  assert.deepEqual(seen.slice(-2), [false, false])
  access = "true"
  await viewer.ensureSession()
  assert.deepEqual(seen.slice(-2), [false, false])
  unavailable = true
  await assert.rejects(viewer.ensureSession(), /offline/)
  assert.equal(seen.at(-1), false)
})

test("session startup requires the API's named refusal before registering a device or asking for sign-in", async () => {
  const faults = [
    { status: 401, body: null },
    { status: 403, body: null },
    { status: 403, body: { error: { code: "forbidden" } } },
    { status: 403, body: { error: { code: "no_login_ticket" } } },
    { status: 401, body: { error: { code: "upstream_unavailable" } } },
    { status: 408, body: null },
    { status: 429, body: { error: { code: "rate_limited" } } },
    { status: 503, body: { error: { code: "service_unavailable" } } },
    { status: 200, body: null },
    { status: 200, body: { device_id: "dev_test" } },
    { status: 200, body: { account_id: "acct_test", device_id: 123 } },
  ]
  for (const method of ["GET", "POST"]) {
    for (const fault of faults) {
      const asked: string[] = []
      const viewer = new CloudViewerSession({ config: CONFIG, storage: memoryStorage(), indexedDB: keyStore() as unknown as IDBFactory,
        fetch: async (_url: string, init?: RequestInit) => {
          const current = init?.method ?? "GET"
          asked.push(current)
          if (method === "POST" && current === "GET") {
            return new Response(JSON.stringify({ error: { code: "no_session" } }), { status: 401 })
          }
          return new Response(JSON.stringify(fault.body), { status: fault.status })
        },
      })
      await assert.rejects(viewer.ensureSession(), (error: any) => error.terminal === false,
        `${method} ${fault.status} ${JSON.stringify(fault.body)} must remain retryable`)
      assert.deepEqual(asked, method === "GET" ? ["GET"] : ["GET", "POST"])
      assert.equal(viewer.deviceID, null)
    }
  }
})

test("only no_login_ticket on a 401 session creation asks for GitHub sign-in", async () => {
  const asked: string[] = []
  const viewer = new CloudViewerSession({ config: CONFIG, storage: memoryStorage(), indexedDB: keyStore() as unknown as IDBFactory,
    fetch: async (_url: string, init?: RequestInit) => {
      const method = init?.method ?? "GET"
      asked.push(method)
      return new Response(JSON.stringify({ error: { code: method === "GET" ? "no_session" : "no_login_ticket" } }), { status: 401 })
    },
  })
  assert.deepEqual(await viewer.ensureSession(), { state: "sign_in", url: viewer.signInURL() })
  assert.deepEqual(asked, ["GET", "POST"])
})

test("startup reads the current cookie session instead of a cached signed-out answer", async () => {
  const asked: string[] = []
  const viewer = new CloudViewerSession({ config: CONFIG, storage: memoryStorage(), indexedDB: keyStore() as unknown as IDBFactory,
    fetch: async (_url: string, init?: RequestInit) => {
      const method = init?.method ?? "GET"
      asked.push(method)
      if (method === "GET" && init?.cache === "no-store") {
        return new Response(JSON.stringify({ account_id: "acct_test", device_id: "dev_existing" }))
      }
      return new Response(JSON.stringify({ error: {
        code: method === "GET" ? "no_session" : "no_login_ticket",
      } }), { status: 401 })
    },
  })
  viewer.restoreDeviceKey = async () => true
  viewer.readCapabilities = async () => ["read_sessions"]
  assert.deepEqual(await viewer.ensureSession(), {
    state: "ready", accountID: "acct_test", deviceID: "dev_existing",
  })
  assert.deepEqual(asked, ["GET"], "a stale refusal must not trigger device registration")
})

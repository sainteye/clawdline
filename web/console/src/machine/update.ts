import { client } from "../client.js"
import { onMachineChanged } from "../cloud/machine-switch.js"
import { isDifferentBuild } from "../build-freshness.js"
import { cachedUpdateAfterFreshFailure, classifyApplyAnswer, classifyDevReleaseAnswer, classifyUpdateRead, createUpdateReadStore, type Answer, type ApplyAnswer, type DevReleaseAnswer, type UpdateRead } from "./update-model.js"

/**
 * `/v1/update` and `/v1/update/apply`, asked the way `read.ts` asks
 * `/v1/machine/usage`: through `client.url` and the page's `fetch`, which a
 * console reading a machine through Clawdline Cloud answers from the relay as
 * the `update` and `update-apply` words. Each request is spelled beside its
 * method on one line because `cloud/carry.test.ts` reads it there.
 *
 * Nothing here throws: a refusal, a missing route or a machine that did not
 * answer comes back sorted (`update-model.ts`), and the panel says what that
 * means rather than 「讀取失敗」.
 */
export async function readUpdate(fresh = false): Promise<UpdateRead> {
  const answer = classifyUpdateRead(await call("GET", fresh ? "/v1/update/fresh" : "/v1/update"))
  if (fresh && (answer.kind === "unreachable" || answer.kind === "refused")) {
    return cachedUpdateAfterFreshFailure(classifyUpdateRead(await call("GET", "/v1/update")))
  }
  return answer
}

/**
 * The press of 「立即更新」: the newest release of the machine's channel. The
 * key is the press's own, so a relay that retries the envelope starts one
 * update, not two.
 */
export function applyUpdate(): Promise<ApplyAnswer> {
  return call("POST", "/v1/update/apply", "{}").then(classifyApplyAnswer)
}

/**
 * "Release this version": the daemon fetches main and opens a Root Session,
 * which can take longer than an update's start.
 */
export function requestDevRelease(): Promise<DevReleaseAnswer> {
  return call("POST", "/v1/update/dev-release", "{}", DEV_RELEASE_WAIT_MS).then(classifyDevReleaseAnswer)
}

const DEV_RELEASE_WAIT_MS = 90_000

async function call(method: string, path: string, body?: string, waitMs = 15_000): Promise<Answer> {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), waitMs)
  try {
    const headers: Record<string, string> = {}
    if (body !== undefined) {
      headers["Content-Type"] = "application/json"
      headers["Idempotency-Key"] = pressKey()
    }
    const res = await fetch(client.url(path), { method, credentials: "same-origin", signal: controller.signal, headers, body })
    const text = await res.text()
    let parsed: unknown = null
    try {
      parsed = text ? JSON.parse(text) : null
    } catch {
      parsed = null
    }
    return { transport: "answered", status: res.status, parsed }
  } catch {
    return { transport: "failed" }
  } finally {
    clearTimeout(timer)
  }
}

function pressKey(): string {
  try {
    return crypto.randomUUID()
  } catch {
    return "update-" + Date.now().toString(36) + "-" + Math.random().toString(36).slice(2)
  }
}

/*
 * One reading shared by the Settings panel and the session list's banner, so
 * the two never ask twice for the same answer. It reads while somebody is
 * listening and visible: every ten minutes on its own, and immediately after
 * a hidden page becomes visible or a blurred window regains focus. An online
 * event also checks stale readings or retries a failed one. The panel can ask
 * sooner (`refreshUpdate`) while an update moves.
 */
const store = createUpdateReadStore(readUpdate, {
  now: () => Date.now(),
  visible: () => document.visibilityState !== "hidden",
  onVisibilityChange: (listener) => {
    document.addEventListener("visibilitychange", listener)
    return () => document.removeEventListener("visibilitychange", listener)
  },
  onFocus: (listener) => {
    window.addEventListener("focus", listener)
    return () => window.removeEventListener("focus", listener)
  },
  onPageShow: (listener) => {
    const restored = (event: PageTransitionEvent) => { if (event.persisted) listener() }
    window.addEventListener("pageshow", restored)
    return () => window.removeEventListener("pageshow", restored)
  },
  onBlur: (listener) => {
    window.addEventListener("blur", listener)
    return () => window.removeEventListener("blur", listener)
  },
  onOnline: (listener) => {
    window.addEventListener("online", listener)
    return () => window.removeEventListener("online", listener)
  },
  // effect-exception(timer): The default timer handed to the update model, which is tested with injected timers.
  setInterval: (listener, ms) => setInterval(listener, ms),
  clearInterval: (timer) => clearInterval(timer),
})

// Another machine's status is not this one's: a switch asks the new machine
// at once, and an answer the old one sends late is dropped (recheck).
onMachineChanged(() => { void store.recheck() })

/** Read now while visible; a read already on the wire is shared rather than doubled. */
export function refreshUpdate(): Promise<UpdateRead | null> {
  return store.refresh()
}

/** Revalidate a release before a person presses the install command. */
export function checkUpdateNow(): Promise<UpdateRead> {
  return store.recheck()
}

/** Hand a status the press answered with to every listener, as a read would. */
export function publishUpdateRead(next: UpdateRead): void {
  store.publish(next)
}

export function subscribeUpdate(listener: () => void): () => void {
  return store.subscribe(listener)
}

export function currentUpdateRead(): UpdateRead | null {
  return store.current()
}

/**
 * Whether the machine now serves a console this page is not: the index it
 * names against the files this page loaded (`build-freshness.ts`). An index
 * that could not be read is not an answer, so it is false.
 */
export async function servedConsoleChanged(): Promise<boolean> {
  let served: string
  try {
    const res = await fetch(document.baseURI, { cache: "reload", credentials: "include" })
    if (!res.ok) return false
    served = await res.text()
  } catch {
    return false
  }
  const running = [...document.querySelectorAll("script[src], link[href]")].map(
    (el) => el.getAttribute("src") || el.getAttribute("href") || "",
  )
  return isDifferentBuild(served, running)
}

/* --------------------------------------------------------------------------
 The four billing reads, and one typed answer for each

 This module is the only place in the page that knows the billing routes exist.
 It holds no DOM and reaches no global at module scope, so `view/plan.js` can be
 driven in Node with a fake `fetch` and the same object the browser gets.

 **Every refusal the control plane can give has a name here.** That is the whole
 point of the file: `api/src/routes/billing.ts` answers a failed upgrade with
 `409 not_purchasable`, `409 free_tier`, `409 missing_variant`, `404 unknown_user`
 and `401 no_session`, and it answers a Lemon Squeezy outage with an untyped
 `500 internal` — six different facts that a page which only asks `response.ok`
 would draw as one grey "something went wrong". A person who is trying to give us
 ten dollars a month deserves to be told which of those six it was.

 The origin is injected rather than read from `location`. On the hosted console it
 is `api.clawdline.com` and this page is `app.clawdline.com` — a cross-origin
 request with the session cookie on it, which is why every call carries
 `credentials: "include"` and why `api/src/server.ts` names both origins to CORS.
 -------------------------------------------------------------------------- */

import type { Entitlements } from "./offers.ts"

export interface PlanEntitlements extends Entitlements {
  max_concurrent_sessions?: number | null
  max_viewer_devices?: number | null
  dispatches_per_month?: number | null
  history_days?: number | null
  fleet?: boolean
  team?: boolean
  quotas_provisional?: boolean
  tier?: string
}

export interface SignedInPlan {
  signedIn: true
  accountId: string
  tier: string
  entitlements: PlanEntitlements
  purchasable: string[]
  planSource?: string
  promoExpiresAt?: string
}
export type PlanAnswer = { signedIn: false } | SignedInPlan
export type SimulationMode = "actual" | "free" | "pro"
export interface PlanSimulation {
  schema?: string
  revision?: number
  actual_tier?: string
  effective_tier?: string
  override_tier?: string
  override_source?: string
  actual_evaluated_at?: string
  override_set_at?: string
  override_cleared_at?: string
  effective_evaluated_at?: string
  override_expires_at?: string
}

type BillingBody = PlanSimulation & {
  error?: { code?: string; message?: string; details?: unknown }
  entitlements?: PlanEntitlements
  account_id?: string
  purchasable_tiers?: string[]
  url?: string
  session_id?: string
}
type BillingReply = { status: number; body: BillingBody | null }

function billingError(code: string, message: string, options: { status?: number; details?: unknown } = {}) {
  const error = Object.assign(new Error(message || code), { code });
  return Object.assign(error, Number.isSafeInteger(options.status) ? { status: options.status } : {},
    options.details && typeof options.details === "object" ? { details: options.details } : {});
}

function refused(status: number) { return status === 401 || status === 403; }

/**
* The body, or null. A 502 from something in front of the API is HTML, and a page that
* lets `response.json()` reject here turns a readable outage into an unhandled rejection.
*/
async function read(fetchImpl: typeof fetch, url: string, init?: RequestInit): Promise<BillingReply> {
  const response = await fetchImpl(url, Object.assign({ credentials: "include" }, init || {}));
  let body: BillingBody | null = null;
  try { body = await response.json(); } catch (e) { body = null; }
  return { status: response.status, body: body };
}

function errorFrom(result: BillingReply, fallbackCode: string, fallbackMessage: string) {
  const api = result && result.body && result.body.error;
  return billingError(
    api && typeof api.code === "string" ? api.code : fallbackCode,
    api && typeof api.message === "string" ? api.message : fallbackMessage,
    { status: result && result.status, details: api?.details }
  );
}

const simulationEn = {
  title: "SuperUser plan simulation", actual: "Actual tier", effective: "Effective tier",
  source: "Override source", actualEvaluated: "Actual evaluated at",
  set: "Override set at", cleared: "Override cleared at", evaluated: "Effective evaluated at",
  expires: "Override expires at", actualMode: "Actual", freeMode: "Free",
  proMode: "Pro", failed: "Clawdline could not change this plan simulation."
};
const simulationZh = {
  title: "超級使用者方案模擬", actual: "實際方案", effective: "生效方案",
  source: "覆寫來源", actualEvaluated: "實際方案評估時間",
  set: "覆寫設定時間", cleared: "覆寫清除時間",
  evaluated: "生效評估時間", expires: "覆寫到期時間",
  actualMode: "實際", freeMode: "免費", proMode: "專業版",
  failed: "Clawdline 無法變更此方案模擬。"
};
export const planSimulationSourceWords = { en: simulationEn, "zh-Hant": simulationZh };

/** The console supplies its validated active catalog; pure billing tests use the source copy. */
export function planSimulationWords(language: string, lookup?: (key: string) => string): Record<keyof typeof simulationEn, string> {
  const source = /^zh-(?:hant|tw)(?:-|$)/i.test(String(language || "")) ? simulationZh : simulationEn;
  if (typeof lookup !== "function") return source;
  return Object.fromEntries(Object.keys(simulationEn).map(key => [key, lookup(key)])) as typeof simulationEn;
}

export function createBillingClient(options: { apiOrigin: string; fetch?: typeof fetch; idempotencyKey?: () => string }) {
  const origin = String(options.apiOrigin || "").replace(/\/$/, "");
  const fetchImpl = options.fetch || function (url, init) { return globalThis.fetch(url, init); };
  const intent = options.idempotencyKey || function () {
    return globalThis.crypto && typeof globalThis.crypto.randomUUID === "function"
      ? globalThis.crypto.randomUUID().toLowerCase()
      : "plan-simulation-" + Date.now() + "-" + Math.random().toString(36).slice(2);
  };
  if (!origin) throw new TypeError("createBillingClient needs an apiOrigin");

  function post(path: string, payload: unknown) {
    return read(fetchImpl, origin + path, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(payload || {})
    });
  }

  return {
    origin: origin,

    /**
    * What this account is entitled to, right now.
    *
    * A signed-out browser is not an error and is not drawn as one: `{signedIn: false}` is
    * the answer, and the screen above turns it into a sign-in button rather than a red line.
    */
    async plan(): Promise<PlanAnswer> {
      const result = await read(fetchImpl, origin + "/v1/entitlements");
      if (refused(result.status)) return { signedIn: false };
      if (result.status !== 200 || !result.body || !result.body.entitlements) {
        throw errorFrom(result, "plan_unavailable",
          "Clawdline could not read this account's plan");
      }
      const entitlements = result.body.entitlements;
      return {
        signedIn: true,
        accountId: typeof result.body.account_id === "string" ? result.body.account_id : "",
        tier: typeof entitlements.tier === "string" ? entitlements.tier : "free",
        entitlements: entitlements,
        // The server's own list, never a constant here. Launch sells Pro and nothing
        // else, and the day that changes is a deploy of the API, not of this page.
        purchasable: Array.isArray(result.body.purchasable_tiers)
          ? result.body.purchasable_tiers.slice() : []
      };
    },

    /**
    * Ask for a checkout. Resolves with the URL Lemon Squeezy will take the person to.
    *
    * Nothing here navigates: the caller does that, after it has told the screen what is
    * about to happen. A module that both asks and navigates cannot be tested without a
    * browser and cannot be stopped once it has started.
    */
    async checkout(tier: string) {
      const result = await post("/v1/billing/checkout", { tier: tier });
      if (refused(result.status)) {
        throw billingError("no_session", "Sign in before upgrading", { status: result.status });
      }
      if (result.status === 200 && result.body && typeof result.body.url === "string") {
        return { url: result.body.url, sessionId: result.body.session_id || "" };
      }
      if (result.status >= 500) {
        // The gateway throws a plain `Error` when Lemon Squeezy refuses or is down, and
        // `api/src/server.ts` turns that into an untyped `internal`. Name it here so the
        // screen can say "the checkout could not be opened" rather than "internal".
        throw billingError("checkout_unavailable",
          "Clawdline could not open the checkout", { status: result.status });
      }
      throw errorFrom(result, "checkout_failed", "That upgrade could not be started");
    },

    /** The customer portal, for an account that already has a subscription. */
    async portal() {
      const result = await post("/v1/billing/portal", {});
      if (refused(result.status)) {
        throw billingError("no_session", "Sign in to manage this subscription",
          { status: result.status });
      }
      if (result.status === 200 && result.body && typeof result.body.url === "string") {
        return { url: result.body.url };
      }
      if (result.status >= 500) {
        throw billingError("portal_unavailable",
          "Clawdline could not open the customer portal", { status: result.status });
      }
      throw errorFrom(result, "portal_failed", "That subscription could not be opened");
    },

    /** SuperUser-only. A 404 is the deliberate default-deny answer and leaves ordinary Plan
    *  behavior untouched; callers only reveal controls after this closed response exists. */
    async planSimulation() {
      const result = await read(fetchImpl, origin + "/su/v1/plan-simulation",
        { cache: "no-store" });
      if (result.status === 404) return null;
      if (result.status !== 200 || !result.body ||
        result.body.schema !== "clawdline.plan_simulation.v1") {
        throw errorFrom(result, "plan_simulation_unavailable",
          "Clawdline could not read plan simulation");
      }
      return result.body;
    },

    async setPlanSimulation(mode: SimulationMode, revision: number) {
      if (["actual", "free", "pro"].indexOf(mode) < 0 || !Number.isInteger(revision)) {
        throw billingError("bad_field", "Invalid plan simulation request");
      }
      const result = await read(fetchImpl, origin + "/su/v1/plan-simulation", {
        method: "PUT", cache: "no-store",
        headers: { "content-type": "application/json", "Idempotency-Key": intent() },
        body: JSON.stringify({ mode: mode, expected_revision: revision })
      });
      if (result.status === 404) return null;
      if (result.status !== 200 || !result.body ||
        result.body.schema !== "clawdline.plan_simulation.v1") {
        throw errorFrom(result, "plan_simulation_failed",
          "Clawdline could not change plan simulation");
      }
      return result.body;
    }
  };
}

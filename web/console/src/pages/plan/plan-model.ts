import { catalogStrings as T, catalogWord } from "../../catalog.ts"
import { fillTemplate as fill } from "../../lib/format-helpers.ts"
import { createBillingClient, planSimulationWords, type PlanEntitlements, type PlanSimulation, type SignedInPlan, type SimulationMode } from "./billing.ts"
import { paintOffers } from "./offers.ts"

export interface PlanPage {
  enter(options?: { returning?: boolean }): Promise<void>
  leave(): void
  state(): string
  plan(): SignedInPlan | null
}

export const PLAN_ELEMENT_IDS = [
 "plan",
 "plan-title",
 "plan-lede",
 "plan-close",
 "plan-includes",
 "plan-tier",
 "plan-tier-note",
 "plan-say",
 "plan-alert",
 "plan-limits",
 "plan-fine",
 "plan-upgrade",
 "plan-portal",
 "plan-signin",
 "plan-retry",
 "plan-recheck",
 "plan-elsewhere",
 "plan-console",
 "plan-simulation",
 "plan-simulation-title",
 "plan-simulation-values",
 "plan-simulation-actual",
 "plan-simulation-free",
 "plan-simulation-pro",
] as const

const PLAN_CONSOLE_ORIGIN = "https://app.clawdline.com"
const POLL_ATTEMPTS = 10
const POLL_INTERVAL_MS = 2000
const CONTROL_IDS = ["plan-upgrade", "plan-portal", "plan-signin", "plan-retry", "plan-recheck"]
const SIMULATION_MODES = ["actual", "free", "pro"] as const
const simulationWord = (key: string) => catalogWord("planSimulation", key)

function simulationWords(lookup: (key: string) => string) {
  const language = globalThis.document && globalThis.document.documentElement
    ? globalThis.document.documentElement.lang : "";
  return planSimulationWords(language, lookup);
}

/** How a limit reads when the plan sets none. Not "unlimited": the relay still has ceilings,
*  and a page that promises none is the page that has to be argued with later. */
function limitText(value: unknown) {
  return value === null || value === undefined ? T.webPlanNoLimit : String(value);
}

function yesNo(value: unknown) { return value === true ? T.webPlanIncluded : T.webPlanNotIncluded; }

/** The rows under the plan name, in the pricing page's order so the two agree on sight. */
function planRows(entitlements: PlanEntitlements | undefined) {
  const e = entitlements || {};
  const days = e.history_days;
  return [
    [T.webPlanRowMacs, limitText(e.max_machines)],
    [T.webPlanRowSessions, limitText(e.max_concurrent_sessions)],
    [T.webPlanRowViewers, limitText(e.max_viewer_devices)],
    [T.webPlanRowDispatches, fill(T.webPlanMeter, { n: limitText(e.dispatches_per_month) })],
    [T.webPlanRowHistory, days === 0 || days === null || days === undefined
      ? (days === 0 ? T.webPlanHistoryNone : T.webPlanNoLimit)
      : fill(T.webPlanHistoryDays, { n: days })],
    [T.webPlanRowFleet, yesNo(e.fleet)],
    [T.webPlanRowTeam, yesNo(e.team)]
  ];
}

export function planSimulationRows(value: PlanSimulation | null, lookup: (key: string) => string) {
  if (!value) return [];
  const words = simulationWords(lookup);
  return [
    [words.actual, tierName(value.actual_tier)],
    [words.effective, tierName(value.effective_tier)],
    [words.source, String(value.override_source || "")],
    [words.actualEvaluated, String(value.actual_evaluated_at || "—")],
    [words.set, String(value.override_set_at || "—")],
    [words.cleared, String(value.override_cleared_at || "—")],
    [words.evaluated, String(value.effective_evaluated_at || "")],
    [words.expires, String(value.override_expires_at || "—")]
  ];
}

/** Title case for a tier id, without a table nobody would keep in step with the server. */
function tierName(tier: unknown) {
  const raw = String(tier || "free");
  return raw.charAt(0).toUpperCase() + raw.slice(1);
}

function checkoutSentence(code: unknown, tier: string) {
  const name = tierName(tier);
  // refusal-ok: Billing uses its Plan-specific retry copy for an unrecognized checkout refusal.
  if (code === "no_session") return T.webPlanFailSignedOut;
  if (code === "not_purchasable") return fill(T.webPlanFailNotForSale, { tier: name });
  if (code === "missing_variant") return fill(T.webPlanFailNoPrice, { tier: name });
  if (code === "free_tier") return T.webPlanFailFree;
  if (code === "unknown_user") return T.webPlanFailNoAccount;
  return T.webPlanFailCheckout;
}

function portalSentence(code: unknown) {
  // refusal-ok: Billing uses its Plan-specific retry copy for an unrecognized portal refusal.
  if (code === "no_subscription") return T.webPlanPortalNone;
  if (code === "provider_unavailable") return T.webPlanPortalProvider;
  if (code === "no_session") return T.webPlanFailSignedOut;
  return T.webPlanPortalFailed;
}

/** Paying for something, as against being on Free. `effectiveTier` on the server is the
*  authority; this is only the question this page asks of its answer. */
function isPaidTier(tier: string) {
  return typeof tier === "string" && tier !== "" && tier !== "free";
}

function planBilling(apiOrigin: string) {
  let promo = { planSource: "", promoExpiresAt: "" }
  const billing = createBillingClient({
    apiOrigin,
    async fetch(url, init) {
      const response = await fetch(url, init)
      if (String(url).endsWith("/v1/entitlements")) {
        promo = { planSource: "", promoExpiresAt: "" }
        const body = await response.clone().json().catch(() => null)
        if (body && typeof body === "object") {
          promo = {
            planSource: typeof body.plan_source === "string" ? body.plan_source : "",
            promoExpiresAt: typeof body.promo_expires_at === "string" ? body.promo_expires_at : "",
          }
        }
      }
      return response
    },
  })
  const read = billing.plan.bind(billing)
  billing.plan = async () => ({ ...await read(), ...promo })
  return billing
}

class PlanController implements PlanPage {
  private readonly doc: Document
  private readonly apiOrigin: string | null
  private readonly elements: Record<string, HTMLElement | null>
  private readonly billing: ReturnType<typeof planBilling> | null
  private readonly watched: HTMLElement[]
  private readonly observer: MutationObserver | null
  private status = "idle"
  private answer: SignedInPlan | null = null
  private timer: ReturnType<typeof setTimeout> | null = null
  private polls = 0
  private generation = 0

  constructor(doc: Document, apiOrigin: string | null) {
    this.doc = doc
    this.apiOrigin = apiOrigin
    this.elements = Object.fromEntries(PLAN_ELEMENT_IDS.map(id => [id, doc.getElementById(id)]))
    this.billing = apiOrigin ? planBilling(apiOrigin) : null
    this.watched = ["plan-say", "plan-alert", "plan-tier"].map(id => this.node(id)).filter(node => node !== null)
    this.observer = this.watched.length && typeof MutationObserver !== "undefined"
      ? new MutationObserver(() => this.paint()) : null
    this.connectControls()
  }

  private button(id: string) {
    return this.node(id) as HTMLButtonElement | null
  }

  private paint() {
    paintOffers(this.doc, this.status, this.answer)
    if (this.status !== "paid" || this.answer?.planSource !== "promo") return
    this.show("plan-portal", false)
    const say = this.node("plan-say")
    const date = this.answer.promoExpiresAt?.slice(0, 10) ?? ""
    const message = /^(zh-Hant|zh-TW)/i.test(this.doc.documentElement.lang)
      ? `Pro 已啟用，有效至 ${date}。` : `Pro is active until ${date}.`
    if (say && say.textContent !== message) say.textContent = message
  }

  private schedulePoll() {
    this.timer = setTimeout(() => this.poll(), POLL_INTERVAL_MS)
  }

  private invalidate() {
    this.generation += 1
    if (this.timer) clearTimeout(this.timer)
    this.timer = null
  }

  async enter(options?: { returning?: boolean }) {
    for (const node of this.watched) {
      this.observer?.observe(node, { childList: true, characterData: true, subtree: true, attributes: true, attributeFilter: ["hidden"] })
    }
    this.invalidate()
    this.paintLabels()
    let ready: Promise<void> | undefined
    if (options?.returning) {
      if (this.billing) this.waitForWebhook()
      else this.toElsewhere()
    } else {
      ready = this.load()
    }
    this.paint()
    await ready
    this.paint()
  }

  leave() {
    this.observer?.disconnect()
    this.invalidate()
  }

  state() { return this.status }
  plan() { return this.answer }

  private connectControls() {
    for (const id of CONTROL_IDS) {
      const button = this.button(id)
      if (!button || typeof button.addEventListener !== "function") continue
      button.addEventListener("click", () => {
        if (id === "plan-upgrade") void this.upgrade()
        else if (id === "plan-portal") void this.portal()
        else if (id === "plan-signin") this.signIn()
        else void this.load()
      })
    }
    for (const mode of SIMULATION_MODES) {
      this.button("plan-simulation-" + mode)?.addEventListener("click", () => void this.simulate(mode))
    }
  }

  private node(id: string) { return this.elements[id] || null; }

  private text(id: string, words: string) {
    const element = this.node(id);
    if (element) element.textContent = words || "";
  }

  private show(id: string, on: boolean) {
    const element = this.node(id);
    if (element) element.hidden = !on;
  }

  /** The calm line. Everything going to plan is said here and nowhere else. */
  private say(words: string) {
    this.text("plan-say", words);
    this.show("plan-say", !!words);
  }

  /** The line that is a problem. A separate element with `role="alert"`, so a screen reader is
  *  interrupted by a refused payment and is not interrupted by "reading your plan…". */
  private trouble(words: string) {
    this.text("plan-alert", words);
    this.show("plan-alert", !!words);
  }

  private hideControls() {
    CONTROL_IDS.concat(["plan-elsewhere", "plan-limits", "plan-fine"])
      .forEach((id) => { this.show(id, false); });
    CONTROL_IDS.forEach((id) => { const b = this.button(id); if (b) b.disabled = false; });
  }

  private drawLimits(entitlements: PlanEntitlements | undefined) {
    const list = this.node("plan-limits");
    if (!list || !list.ownerDocument) return;
    const doc = list.ownerDocument;
    while (list.firstChild) list.removeChild(list.firstChild);
    planRows(entitlements).forEach((row) => {
      const term = doc.createElement("dt");
      const value = doc.createElement("dd");
      term.textContent = row[0];
      value.textContent = row[1];
      list.appendChild(term);
      list.appendChild(value);
    });
    this.show("plan-limits", true);
    // The numbers are provisional and the server says so on every answer. A page that
    // quietly drops that flag is promising a quota nobody has committed to.
    const provisional = entitlements && entitlements.quotas_provisional === true;
    this.text("plan-fine", provisional ? T.webPlanProvisional : "");
    this.show("plan-fine", !!provisional);
  }

  private drawSimulation(value: PlanSimulation | null) {
    const panel = this.node("plan-simulation");
    const list = this.node("plan-simulation-values");
    this.show("plan-simulation", !!value);
    if (!value || !panel || !list || !list.ownerDocument) return;
    panel.dataset.revision = String(value.revision);
    while (list.firstChild) list.removeChild(list.firstChild);
    planSimulationRows(value, simulationWord).forEach((row) => {
      const term = list.ownerDocument.createElement("dt");
      const answer = list.ownerDocument.createElement("dd");
      term.textContent = row[0]; answer.textContent = row[1];
      list.appendChild(term); list.appendChild(answer);
    });
    ["actual", "free", "pro"].forEach((mode) => {
      const button = this.button("plan-simulation-" + mode);
      if (button) button.disabled = value.override_tier === mode
        || (mode === "actual" && value.override_source === "actual");
    });
  }

  private drawTier(tier: string, note?: string) {
    this.text("plan-tier", tierName(tier));
    this.text("plan-tier-note", note || (tier === "free" ? T.webPlanFreeNote : T.webPlanPaidNote));
  }

  private paintLabels() {
    this.text("plan-title", T.webPlan);
    this.text("plan-lede", T.webPlanLede);
    this.text("plan-includes", T.webPlanIncludes);
    this.text("plan-close", "\u2039 " + T.webSessions);
    this.text("plan-upgrade", T.webPlanUpgrade);
    this.text("plan-portal", T.webPlanManage);
    this.text("plan-signin", T.webPlanSignIn);
    this.text("plan-retry", T.webPlanRetry);
    this.text("plan-recheck", T.webPlanRecheck);
    const simulation = simulationWords(simulationWord);
    this.text("plan-simulation-title", simulation.title);
    this.text("plan-simulation-actual", simulation.actualMode);
    this.text("plan-simulation-free", simulation.freeMode);
    this.text("plan-simulation-pro", simulation.proMode);
  }

  private toLoading() {
    this.status = "loading";
    this.hideControls();
    this.trouble("");
    this.say(T.webPlanLoading);
  }

  /** The machine-served console has no Cloud account. */
  private toElsewhere() {
    this.status = "not_here";
    this.hideControls();
    this.trouble("");
    this.drawTier("free", T.webPlanElsewhereNote);
    this.say("");
    this.text("plan-elsewhere", T.webPlanElsewhere);
    const link = this.node("plan-console");
    if (link) {
      link.textContent = PLAN_CONSOLE_ORIGIN.replace(/^https:\/\//, "");
      link.setAttribute("href", PLAN_CONSOLE_ORIGIN + "/#page=plan");
    }
    this.show("plan-elsewhere", true);
  }

  private toSignedOut() {
    this.status = "signed_out";
    this.hideControls();
    this.trouble("");
    this.drawTier("free", T.webPlanSignedOutNote);
    this.say(T.webPlanSignedOut);
    this.show("plan-signin", true);
  }

  private toSettled(answer: SignedInPlan) {
    this.answer = answer;
    this.hideControls();
    this.trouble("");
    this.drawTier(answer.tier);
    this.drawLimits(answer.entitlements);
    if (isPaidTier(answer.tier)) {
      this.status = "paid";
      this.say(fill(T.webPlanActive, { tier: tierName(answer.tier) }));
      this.show("plan-portal", true);
      return;
    }
    // Only what the server calls purchasable. Max and Team are deliberately absent from that
    // list at launch, and the button is absent with them rather than failing on the press.
    if (answer.purchasable.indexOf("pro") >= 0) {
      this.status = "free";
      this.text("plan-upgrade", T.webPlanUpgrade);
      this.say(T.webPlanOnFree);
      this.show("plan-upgrade", true);
    } else {
      this.status = "free_not_for_sale";
      this.say(T.webPlanNotForSale);
    }
  }

  private toUnreadable() {
    this.status = "unavailable";
    this.hideControls();
    this.say("");
    this.trouble(T.webPlanUnreadable);
    this.show("plan-retry", true);
  }

  private load() {
    const billing = this.billing;
    if (!billing) { this.toElsewhere(); return Promise.resolve(); }
    const mine = this.generation;
    this.toLoading();
    const simulation = billing.planSimulation().catch(() => null);
    return Promise.all([billing.plan(), simulation]).then((answers) => {
      if (mine !== this.generation) return;
      const answer = answers[0];
      if (!answer.signedIn) { this.toSignedOut(); return; }
      this.toSettled(answer);
      this.drawSimulation(answers[1]);
    }, () => {
      if (mine !== this.generation) return;
      this.toUnreadable();
    });
  }


  private simulate(mode: SimulationMode) {
    const billing = this.billing;
    if (!billing) return Promise.resolve();
    const revision = Number(this.node("plan-simulation")?.dataset.revision || 0);
    return billing.setPlanSimulation(mode, revision).then((answer) => {
      if (!answer) { this.drawSimulation(null); return; }
      const panel = this.node("plan-simulation");
      if (panel) panel.dataset.revision = String(answer.revision);
      this.drawSimulation(answer);
      return this.load();
    }, () => { this.trouble(simulationWords(simulationWord).failed); });
  }

  private toWaiting() {
    this.status = "waiting";
    this.hideControls();
    this.trouble("");
    this.say(T.webPlanWaiting);
  }

  private toNotConfirmed() {
    this.status = "not_confirmed";
    this.hideControls();
    this.say("");
    this.trouble(fill(T.webPlanNotConfirmed, { tier: tierName(this.answer?.tier) }));
    this.show("plan-recheck", true);
    // Whatever the entitlement actually is, drawn under the alert. This page is not allowed
    // to leave the reader guessing which plan they are on while it waits.
    if (this.answer) this.drawLimits(this.answer.entitlements);
  }

  private poll() {
    const billing = this.billing;
    if (!billing) return;
    const mine = this.generation;
    billing.plan().then((answer) => {
      if (mine !== this.generation) return;
      if (!answer.signedIn) { this.toSignedOut(); return; }
      this.answer = answer;
      if (isPaidTier(answer.tier)) {
        this.toSettled(answer);
        this.say(fill(T.webPlanConfirmed, { tier: tierName(answer.tier) }));
        return;
      }
      this.polls += 1;
      if (this.polls >= POLL_ATTEMPTS) { this.toNotConfirmed(); return; }
      this.schedulePoll();
    }, () => {
      if (mine !== this.generation) return;
      this.polls += 1;
      if (this.polls >= POLL_ATTEMPTS) { this.toUnreadable(); return; }
      this.schedulePoll();
    });
  }

  private waitForWebhook() {
    this.polls = 0;
    this.toWaiting();
    this.schedulePoll();
  }

  /**
  * Upgrade.
  *
  * **The plan is read again before the checkout is asked for**, and that re-read is the whole
  * of the fix for the one failure this page can cause rather than merely report: a screen
  * showing Free for an account that has since become Pro sells a second subscription to
  * somebody who already has one, and Lemon Squeezy will take the money for it. Hiding the
  * button in the `paid` state is not enough — this page can sit open on a phone for a day.
  */
  private upgrade() {
    const billing = this.billing;
    if (!billing || this.status === "opening") return Promise.resolve();
    const mine = this.generation;
    const button = this.button("plan-upgrade");
    if (button) button.disabled = true;
    this.status = "opening";
    this.trouble("");
    this.say(T.webPlanOpening);
    return billing.plan().then((answer) => {
      if (mine !== this.generation) return;
      if (!answer.signedIn) { this.toSignedOut(); return; }
      this.answer = answer;
      if (isPaidTier(answer.tier)) {
        this.status = "already_paid";
        this.hideControls();
        this.say("");
        this.trouble(fill(T.webPlanAlready, { tier: tierName(answer.tier) }));
        this.drawTier(answer.tier);
        this.drawLimits(answer.entitlements);
        this.show("plan-portal", true);
        return;
      }
      return billing.checkout("pro").then((session) => {
        if (mine !== this.generation) return;
        this.status = "leaving";
        globalThis.location.assign(session.url);
      });
    }).catch((error) => {
      if (mine !== this.generation) return;
      this.status = "checkout_failed";
      this.hideControls();
      this.say("");
      this.trouble(checkoutSentence(error && error.code, "pro"));
      if (error && error.code === "no_session") this.show("plan-signin", true);
      else this.show("plan-retry", true);
    });
  }

  private portal() {
    const billing = this.billing;
    if (!billing || this.status === "opening_portal") return Promise.resolve();
    const mine = this.generation;
    const button = this.button("plan-portal");
    const wasAlreadyPaid = this.status === "already_paid";
    if (button) button.disabled = true;
    this.status = "opening_portal";
    this.trouble("");
    this.say(T.webPlanPortalOpening);
    return billing.portal().then((session) => {
      if (mine !== this.generation) return;
      this.status = "leaving";
      globalThis.location.assign(session.url);
    }, (error) => {
      if (mine !== this.generation) return;
      this.status = wasAlreadyPaid ? "already_paid" : "portal_failed";
      this.say("");
      this.trouble(portalSentence(error && error.code));
      if (button) button.disabled = false;
      this.show("plan-portal", true);
      this.show("plan-retry", true);
    });
  }

  private signIn() {
    if (this.apiOrigin) globalThis.location.assign(
      `${this.apiOrigin}/v1/auth/oauth/start?return_to=${encodeURIComponent(location.origin + "/#page=plan")}`,
    );
  }

}

export function bindPlan(doc: Document, apiOrigin: string | null = null): PlanPage {
  return new PlanController(doc, apiOrigin)
}

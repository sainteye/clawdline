import { pairingError, type PairingInvitation } from "./pairing.ts";
import { bootError, errorCode } from "./cloud-config.ts";
import { classifyViewerError, viewerHealthBegin } from "./viewer-health-hook.ts";
import type { EnsuredSession, PendingPairing } from "./cloud-viewer-session.ts";

export { bootError, chooseTransport, readCloudConfig } from "./cloud-config.ts";
export { CloudViewerSession, VIEWER_CAPABILITIES, masterKeyConnection, tokenIdentityOf } from "./cloud-viewer-session.ts";
export { durableSequence } from "./viewer-sequence.ts";

interface PairingSession<Opened> {
    now(): number;
    startPairing(): Promise<PendingPairing>;
    claimPairing(pending: PendingPairing): Promise<Opened>;
}

interface PairingHooks {
    onOffer?: (pending: PendingPairing) => void;
    sleep?: (ms: number) => Promise<void>;
    intervalMs?: number;
}

async function pollPairing<Opened>(
    session: PairingSession<Opened>,
    pending: PendingPairing, options: PairingHooks
): Promise<Opened> {
    const sleep = options.sleep || ((ms) => new Promise<void>((resolve) => setTimeout(resolve, ms)));
    for (;;) {
        try {
            return await session.claimPairing(pending);
        } catch (error) {
            if (errorCode(error) !== "pairing_unfinished") throw error;
            if (session.now() >= pending.expiresAt) {
                throw pairingError("offer_expired", "that pairing offer expired unanswered");
            }
            await sleep(options.intervalMs || 2000);
        }
    }
}

/** Publish one offer, then poll for the machine's handover. */
export async function pairViewer<Opened>(
    session: PairingSession<Opened>,
    options: PairingHooks = {}
) {
    const pending = await session.startPairing();
    options?.onOffer?.(pending);
    return pollPairing<Opened>(session, pending, options || {});
}

/** QR-first pairing: the machine displays, and this viewer scans and answers. */
export async function pairViewerFromInvitation<Opened>(
    session: PairingSession<Opened> & {
        acceptPairingInvitation(invitation: PairingInvitation, pending: PendingPairing): Promise<PendingPairing>;
    },
    invitation: PairingInvitation, options: PairingHooks = {}
) {
    const pending = await session.startPairing();
    options?.onOffer?.(pending);
    await session.acceptPairingInvitation(invitation, pending);
    return pollPairing<Opened>(session, pending, options || {});
}

export interface ConnectionClient {
    ready?: boolean;
    continuityUnproven?: boolean;
    lifecycle?: (reason: string) => unknown;
    events(listener: (event: { type: string; state?: string; failure?: unknown }) => void): () => void;
    retire?(): void;
    stop(): void;
}

type Disconnected = Exclude<EnsuredSession, { state: "ready" }> | { state: "pairing_required"; accountID: string };
type Connected<Client> = {
    state: "connected"; client: Client; previous?: Client | null; expiresAt?: number; renewInMs?: number | null;
};
export type ConnectOutcome<Client> = Disconnected | Connected<Client>;
export interface ConnectSession<Client> {
    client?: Client | null;
    connect(): Promise<ConnectOutcome<Client>>;
}

export interface ConnectionFailure {
    code?: string;
    message?: string;
    status?: number | null;
    terminal?: boolean;
}

export type ConnectionUpdate<Client> =
    | Disconnected
    | { state: "connected"; client: Client }
    | { state: "retrying"; error?: ConnectionFailure; afterMs: number }
    | { state: "terminal_error"; error?: ConnectionFailure; reason?: string; attempts?: number }
    | { state: "revoked"; error?: ConnectionFailure }
    | { state: "reconnecting" };

export interface CloudConnection { stop(): void; done: Promise<void> }

type PageTarget = {
    addEventListener(name: string, listener: () => void): void;
    removeEventListener(name: string, listener: () => void): void;
};
type PageScope = {
    document?: (PageTarget & { hidden?: boolean; visibilityState?: string }) | null;
    window?: PageTarget | null;
    navigator?: { onLine?: boolean } | null;
};

export interface ConnectionOptions<Client, Timer = ReturnType<typeof setTimeout>> extends PageScope {
    onState?: (update: ConnectionUpdate<Client>) => void;
    now?: () => number;
    jitter?: () => number;
    sleep?: (ms: number) => Promise<unknown> | void;
    setTimeout?: (callback: () => void, ms: number) => Timer;
    clearTimeout?: (timer: Timer) => void;
    initialBackoffMs?: number;
    maximumBackoffMs?: number;
    renewalLeadMs?: number;
    renewalFloorMs?: number;
    stableMs?: number;
    staleAfterHiddenMs?: number;
    wakeSpacingMs?: number;
    maximumConnectFailures?: number;
}

type Boundary = { reason: "offline"; failure: string | null } | { reason: "renew" | "resume" | "stopped" };
type WakeListener = (reason: string) => void;

const OFFLINE_RECHECK_MS = 60_000;
const MAXIMUM_CONNECT_FAILURES = 16;
const MAXIMUM_FORBIDDEN_REFUSALS = 3;
const MAXIMUM_FORBIDDEN_PARKS = 3;
const MAXIMUM_RATE_REFUSALS = 40;
const PERMANENT_RELAY_REFUSALS = new Set<string | null | undefined>(["bad_request", "too_large"]);
const RATE_REFUSALS = new Set<string | null | undefined>(["rate_limited", "over_capacity"]);
const RESTART_WAKES = new Set(["visible", "pageshow", "online"]);

/** Owns retry state and page listeners for one viewer connection. */
class CloudConnectionLoop<Client extends ConnectionClient, Timer> {
    private readonly now: () => number;
    private readonly jitter: () => number;
    private readonly initial: number;
    private readonly maximum: number;
    private readonly renewalLeadMs: number;
    private readonly renewalFloorMs: number;
    private readonly stableMs: number;
    private readonly staleAfterHiddenMs: number;
    private readonly wakeSpacingMs: number;
    private readonly maximumFailures: number;
    private readonly page: ReturnType<typeof pageLifecycle>;
    private readonly detach: () => void;
    private readonly wakeListeners = new Set<WakeListener>();
    private readonly session: ConnectSession<Client>;
    private readonly options: ConnectionOptions<Client, Timer>;
    private stopped = false;
    private ended = false;
    private backoff: number;
    private active: Client | null = null;
    private healthySince: number | null = null;
    private failures = 0;
    private rateRefusals = 0;
    private forbiddenRefusals = 0;
    private forbiddenParks = 0;
    private parked = false;
    private parkedForGood = false;
    private lastAttemptAt: number | null = null;
    private hiddenSince: number | null;
    private staleResume = false;
    private returnedDuringAttempt = false;

    constructor(session: ConnectSession<Client>, options: ConnectionOptions<Client, Timer>) {
        this.session = session;
        this.options = options;
        this.now = options.now || (() => Date.now());
        this.jitter = options.jitter || Math.random;
        this.initial = options.initialBackoffMs || 250;
        this.maximum = options.maximumBackoffMs || 30_000;
        this.backoff = this.initial;
        this.renewalLeadMs = Math.max(0, Number(options.renewalLeadMs) || 30_000);
        this.renewalFloorMs = positive(options.renewalFloorMs, 60_000);
        this.stableMs = positive(options.stableMs, 60_000);
        this.staleAfterHiddenMs = positive(options.staleAfterHiddenMs, 60_000);
        this.wakeSpacingMs = positive(options.wakeSpacingMs, 2_000);
        this.maximumFailures = positive(options.maximumConnectFailures, MAXIMUM_CONNECT_FAILURES);
        this.page = pageLifecycle(options);
        this.hiddenSince = this.page.hidden() ? this.now() : null;
        this.detach = this.page.listen({
            hidden: () => { if (!this.stopped && this.hiddenSince === null) this.hiddenSince = this.now(); },
            visible: () => this.resume("visible"),
            pageshow: () => this.resume("pageshow"),
            online: () => this.resume("online"),
        });
    }

    start(): CloudConnection {
        const done = this.run();
        const release = () => { this.ended = true; this.detach(); };
        void done.then(release, release);
        return { done, stop: () => this.stop() };
    }

    private stop() {
        this.stopped = true;
        this.detach();
        this.wake("stopped");
        // A loop that ended on its own no longer owns the session's client.
        if (!this.ended) this.session.client?.stop();
    }

    private wake(reason: string) {
        for (const listener of Array.from(this.wakeListeners)) listener(reason);
    }

    private onWake(listener: WakeListener) {
        this.wakeListeners.add(listener);
        return () => { this.wakeListeners.delete(listener); };
    }

    /** Injected sleeps cannot be cancelled. Native timers are cancelled when their wait ends. */
    private delay(ms: number, callback: () => void): () => void {
        const { sleep, setTimeout: setTimer, clearTimeout: clearTimer } = this.options;
        if (sleep) {
            void Promise.resolve(sleep(ms)).then(callback, callback);
            return () => {};
        }
        if (setTimer) {
            const timer = setTimer(callback, ms);
            return () => clearTimer ? clearTimer(timer) : clearTimeout(timer as ReturnType<typeof setTimeout>);
        }
        const timer = setTimeout(callback, ms);
        return () => clearTimeout(timer);
    }

    private waitFor(ms: number, wakes: (reason: string) => boolean): Promise<string> {
        return new Promise((resolve) => {
            let cancel: (() => void) | undefined;
            let done = false;
            const finish = (reason: string) => {
                if (done) return;
                done = true;
                off();
                cancel?.();
                resolve(reason);
            };
            const off = this.onWake((reason) => { if (this.stopped || wakes(reason)) finish(reason); });
            if (this.stopped) finish("stopped");
            else cancel = this.delay(Math.max(0, ms), () => finish("elapsed"));
        });
    }

    private spacingRemaining() {
        if (this.lastAttemptAt === null) return 0;
        return Math.max(0, this.wakeSpacingMs - (this.now() - this.lastAttemptAt));
    }

    private async backoffWait(delay: number) {
        const reason = await this.waitFor(delay, () => true);
        if (reason === "elapsed" || this.stopped) return;
        const wait = this.spacingRemaining();
        if (wait > 0) await this.waitFor(wait, () => false);
    }

    private async gate() {
        while (!this.stopped && this.page.offline()) {
            await this.waitFor(OFFLINE_RECHECK_MS, (reason) => reason === "online");
        }
    }

    /** Relay capacity and ambiguous 4403 closes have their own retry budgets. */
    private countFailure(code: string | null | undefined) {
        if (RATE_REFUSALS.has(code)) return ++this.rateRefusals >= MAXIMUM_RATE_REFUSALS ? this.rateRefusals : 0;
        if (code === "forbidden") return ++this.forbiddenRefusals >= MAXIMUM_FORBIDDEN_REFUSALS ? this.forbiddenRefusals : 0;
        return ++this.failures >= this.maximumFailures ? this.failures : 0;
    }

    private resetBackoff(forbidden = false) {
        this.failures = 0;
        this.rateRefusals = 0;
        this.forbiddenRefusals = forbidden ? MAXIMUM_FORBIDDEN_REFUSALS - 1 : 0;
        this.backoff = this.initial;
    }

    /** A parked loop holds no socket or timer. Repeated 4403 parks can end automatic recovery. */
    private async parkUntilReturn(forbidden: boolean) {
        if (forbidden) this.forbiddenParks += 1;
        this.parked = true;
        this.parkedForGood = forbidden && this.forbiddenParks >= MAXIMUM_FORBIDDEN_PARKS;
        if (this.parkedForGood) this.detach();
        await new Promise<void>((resolve) => {
            const off = this.onWake((reason) => {
                if (this.stopped || (!this.parkedForGood && RESTART_WAKES.has(reason))) { off(); resolve(); }
            });
            if (this.stopped) { off(); resolve(); }
        });
        this.parked = false;
        if (this.stopped) return false;
        this.resetBackoff(forbidden);
        const wait = this.spacingRemaining();
        if (wait > 0) await this.waitFor(wait, () => false);
        return !this.stopped;
    }

    private renewalDelay(outcome: Connected<Client>) {
        const relayRemaining = Number(outcome.renewInMs);
        const expiry = outcome.expiresAt;
        const remaining = outcome.renewInMs != null && Number.isFinite(relayRemaining) ? relayRemaining
            : typeof expiry === "number" && Number.isFinite(expiry) ? expiry - this.now() : null;
        return remaining === null ? null : Math.max(this.renewalFloorMs, remaining - this.renewalLeadMs);
    }

    private nextBoundary(outcome: Connected<Client>): Promise<Boundary> {
        return new Promise((resolve) => {
            let settled = false;
            let cancel: (() => void) | undefined;
            const finish = (result: Boundary) => {
                if (settled) return;
                settled = true;
                off();
                offWake();
                cancel?.();
                resolve(result);
            };
            const off = outcome.client.events((event) => {
                if (event.type === "connection" && event.state === "offline") {
                    finish({ reason: "offline", failure: typeof event.failure === "string" ? event.failure : null });
                }
            });
            const offWake = this.onWake(() => {
                if (this.stopped) finish({ reason: "stopped" });
                else if (this.staleResume) finish({ reason: "resume" });
            });
            const delay = this.renewalDelay(outcome);
            if (delay !== null) cancel = this.delay(delay, () => finish({ reason: "renew" }));
            if (this.stopped) finish({ reason: "stopped" });
        });
    }

    /** A long hidden interval marks continuity unproven, while the old socket still serves. */
    private resume(reason: string) {
        if (this.stopped || this.ended) return false;
        if (this.parked && (this.parkedForGood || !RESTART_WAKES.has(reason))) return false;
        if (!this.page.hidden()) {
            if (RESTART_WAKES.has(reason)) this.returnedDuringAttempt = true;
            const hiddenFor = this.hiddenSince === null ? 0 : this.now() - this.hiddenSince;
            this.hiddenSince = null;
            if (hiddenFor >= this.staleAfterHiddenMs && this.active) {
                this.staleResume = true;
                try { this.active.continuityUnproven = true; } catch { /* immutable test client */ }
            }
        }
        this.wake(reason);
        return true;
    }

    private publish(update: ConnectionUpdate<Client>) {
        const onState = this.options.onState;
        onState?.(update);
    }

    private retryDelay(code: string | null | undefined) {
        if (RATE_REFUSALS.has(code) || code === "forbidden") this.backoff = this.maximum;
        return Math.min(this.maximum, this.backoff) * (0.75 + this.jitter() * 0.5);
    }

    private async retryFailure(error: unknown) {
        const code = errorCode(error);
        const failure: ConnectionFailure | undefined = error && typeof error === "object" ? error : undefined;
        if (code === "revoked") {
            this.publish({ state: "revoked", error: failure });
            return false;
        }
        if (failure?.terminal === true || PERMANENT_RELAY_REFUSALS.has(code)) {
            this.publish({ state: "terminal_error", error: failure });
            return false;
        }
        const serving = this.active?.ready === true;
        const exhausted = serving ? 0 : this.countFailure(code);
        if (exhausted) {
            this.publish({ state: "terminal_error", error: failure, reason: "retries_exhausted", attempts: exhausted });
            return this.parkUntilReturn(code === "forbidden");
        }
        const delay = this.retryDelay(code);
        // A failed proactive replacement leaves the authenticated socket serving.
        if (!serving) this.publish({ state: "retrying", error: failure, afterMs: Math.round(delay) });
        await this.backoffWait(delay);
        this.backoff = Math.min(this.maximum, this.backoff * 2);
        return true;
    }

    private async disconnected(outcome: Disconnected) {
        if (outcome.state === "sign_in" && this.returnedDuringAttempt) {
            // Recheck after a wake that may have changed the cookie while the request was in flight.
            await this.waitFor(this.spacingRemaining(), () => false);
            return true;
        }
        this.publish(outcome);
        return outcome.state === "sign_in" && await this.parkUntilReturn(false);
    }

    private async afterDisconnect(failure: string | null, stable: boolean) {
        this.active = null;
        this.healthySince = null;
        if (failure && PERMANENT_RELAY_REFUSALS.has(failure)) {
            this.publish({ state: "terminal_error",
                error: bootError(failure, "the relay refused this viewer", { terminal: true }) });
            return false;
        }
        const exhausted = stable ? 0 : this.countFailure(failure);
        if (exhausted) {
            this.publish({ state: "terminal_error", reason: "retries_exhausted", attempts: exhausted,
                error: bootError(failure || "offline", "the cloud connection kept dropping") });
            return this.parkUntilReturn(failure === "forbidden");
        }
        const wait = this.retryDelay(failure);
        this.publish({ state: "reconnecting" });
        await this.backoffWait(wait);
        this.backoff = Math.min(this.maximum, this.backoff * 2);
        return true;
    }

    private async serve(outcome: Connected<Client>) {
        if (!this.active?.ready || this.healthySince === null) this.healthySince = this.now();
        this.active = outcome.client;
        this.staleResume = false;
        try { outcome.client.lifecycle = (reason) => this.resume(reason ? String(reason) : "visible"); }
        catch { /* immutable test client */ }
        this.publish({ state: "connected", client: outcome.client });
        if (outcome.previous && outcome.previous !== outcome.client) retireClient(outcome.previous);

        const boundary = await this.nextBoundary(outcome);
        if (this.stopped) return false;
        const stable = this.healthySince !== null && this.now() - this.healthySince >= this.stableMs;
        if (stable) { this.resetBackoff(); this.forbiddenParks = 0; }
        return boundary.reason !== "offline" || await this.afterDisconnect(boundary.failure, stable);
    }

    private async run() {
        while (!this.stopped) {
            await this.gate();
            if (this.stopped) return;
            const stage = this.active?.ready ? "viewer_carrier_replace"
                : this.lastAttemptAt !== null ? "viewer_reconnect" : "viewer_connect";
            this.lastAttemptAt = this.now();
            this.returnedDuringAttempt = false;
            const span = viewerHealthBegin(stage, "transport");
            let outcome: ConnectOutcome<Client>;
            try {
                outcome = await this.session.connect();
            } catch (error) {
                if (this.stopped) { span.complete("aborted"); return; }
                span.fail(classifyViewerError(error, "connect"));
                if (await this.retryFailure(error)) continue;
                return;
            }
            if (this.stopped) {
                span.complete("aborted");
                if (outcome.state === "connected" && outcome.client !== this.active) retireClient(outcome.client);
                return;
            }
            if (outcome.state === "connected") {
                span.complete("ok");
                if (!await this.serve(outcome)) return;
            } else {
                if (outcome.state === "sign_in") span.fail("auth_refused");
                else span.complete("aborted");
                if (!await this.disconnected(outcome)) return;
            }
        }
    }
}

function positive(value: unknown, fallback: number) {
    const number = Number(value);
    return Number.isFinite(number) && number > 0 ? number : fallback;
}

function retireClient(client: ConnectionClient) {
    if (typeof client.retire === "function") client.retire();
    else client.stop?.();
}

function pageLifecycle(options: PageScope) {
    const doc = options.document !== undefined ? options.document : globalThis.document;
    const win = options.window !== undefined ? options.window
        : typeof globalThis.addEventListener === "function" ? globalThis : null;
    const nav = options.navigator !== undefined ? options.navigator : globalThis.navigator;
    const hidden = () => !!doc && (doc.hidden === true || doc.visibilityState === "hidden");
    return {
        hidden,
        offline: () => nav?.onLine === false,
        listen(on: { hidden(): void; visible(): void; pageshow(): void; online(): void }) {
            const removals: (() => void)[] = [];
            function add(target: PageTarget | null, name: string, handler: () => void) {
                if (typeof target?.addEventListener !== "function") return;
                try {
                    target.addEventListener(name, handler);
                    removals.push(() => { try { target.removeEventListener(name, handler); } catch {} });
                } catch { /* a target may refuse listeners */ }
            }
            add(doc, "visibilitychange", () => { if (hidden()) on.hidden(); else on.visible(); });
            add(win, "pagehide", on.hidden);
            add(win, "pageshow", () => { if (!hidden()) on.pageshow(); });
            add(win, "online", on.online);
            return () => { for (const remove of removals) remove(); };
        },
    };
}

/** Keep authorization and the relay connection current across outages and token renewal. */
export function keepConnected<Client extends ConnectionClient, Timer = ReturnType<typeof setTimeout>>(
    session: ConnectSession<Client>, options: ConnectionOptions<Client, Timer> = {}
): CloudConnection {
    return new CloudConnectionLoop(session, options || {}).start();
}

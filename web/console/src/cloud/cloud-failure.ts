import { isFailureCode } from "./failure-code.ts";
import type { CloudFailureLike } from "./cloud-client-contract.ts";
export { isFailureCode };

/** §1's seven layers plus `mac`, which exists only for a Mac too old to say which of its five. */
export const FAILURE_LAYERS = Object.freeze([
    "browser", "relay", "mac_transport", "mac_preflight", "mac_ledger", "mac_route", "mac_reply", "mac"
]);
const MAC_LAYERS = new Set<string>(["mac_transport", "mac_preflight", "mac_ledger", "mac_route", "mac_reply"]);

/**
 * §11.6: which `detail` fields each code may carry. Anything else a server sends is dropped
 * before it reaches a page — no paths, titles or transcript text ride along on a refusal.
 * Keep this table and the Mac's in step; a new field is added to both or to neither.
 */
export const DETAIL_FIELDS: Readonly<Record<string, readonly string[]>> = Object.freeze({
    command_clock_uncertain: ["reason", "clears_in_ms"],
    key_id_mismatch: ["key_id", "expected_key_id"],
    replay: ["highest_seq"],
    cloud_ingress_busy: ["retry_after", "lane", "limit"],
    cloud_read_busy: ["retry_after", "lane", "limit"],
    transcript_busy: ["retry_after"],
    no_whisper: ["reason"],
    terminal_closed: ["app"],
    would_lose_work: ["lost"],
    send_unsubmitted: ["codegraph_suffix"],
    send_failed: ["codegraph_suffix"]
});
/** Any code that arrived in a relay `publish_error` may carry the field it objected to. */
const PUBLISH_ERROR_FIELDS = ["field"];

/**
 * Whether trying again can help, decided here from the code and never taken from the server.
 * The relay's `publishErrorDisposition` rule: **an unknown code is terminal**, so a future
 * server cannot talk an old page into a retry loop. A code whose effect may already have
 * happened (`command_answer_undeliverable`) is not retryable either — that would run it twice.
 */
const RETRYABLE_CODES = new Set([
    "offline", "socket_error", "cloud_reconnecting", "cloud_starting", "token_superseded",
    "machine_offline", "cloud_read_timeout", "command_clock_uncertain", "cloud_ingress_busy",
    "cloud_read_busy", "transcript_busy", "reading_busy", "busy", "rate_limited",
    "over_capacity", "going_away", "handshake_timeout", "internal"
]);

/** The relay's `WS_CLOSE` table read backwards (`relay/src/errors.ts`); 4429 means either. */
const CLOSE_CODES: Readonly<Partial<Record<number, string>>> = Object.freeze({
    4400: "bad_request", 4401: "unauthorized", 4403: "forbidden", 4408: "handshake_timeout",
    4413: "too_large", 4429: "rate_limited", 1001: "going_away", 1011: "internal"
});

// The Cloud transport and diagnostics report limits are independently enforced.
export const RELAY_CTL_MAX_BYTES = 16 * 1024 * 1024;
export const DIAGNOSTIC_REPORT_MAX_BYTES = 2 * 1024 * 1024;

type FailureRefInput = NonNullable<CloudFailureLike["ref"]>;
type FailureRef = { sender: string | null; seq: number | null; request: string | null };
type FailureDetail = Record<string, unknown>;
type FailureFields = { layer?: unknown; ref?: FailureRefInput | null; status?: unknown; detail?: FailureDetail };
type RelayFailureFields = {
    fromPublishError?: boolean; field?: unknown; message?: string; ref?: FailureRefInput | null; status?: unknown;
};

export interface CloudCommandFailure extends Error {
    code: string;
    layer: string;
    ref: FailureRef | null;
    status: number | null;
    retryable: boolean;
    detail: FailureDetail;
    reason?: unknown;
    app?: unknown;
    lost?: unknown;
    lane?: unknown;
    limit?: unknown;
    field?: unknown;
    retry_after?: unknown;
    retryAfter?: unknown;
    acknowledge?: () => void;
}

export function isRetryableCode(code: unknown) { return typeof code === "string" && RETRYABLE_CODES.has(code); }
export function closeCodeName(code: number) { return CLOSE_CODES[code] || null; }

function pick(source: unknown, fields: readonly string[], into: FailureDetail) {
    if (!source || typeof source !== "object" || Array.isArray(source)) return into;
    for (const field of fields) {
        if (!Object.prototype.hasOwnProperty.call(source, field)) continue;
        const value = (source as Record<string, unknown>)[field];
        if (typeof value === "string" || typeof value === "number" || typeof value === "boolean" ||
            (Array.isArray(value) && field === "lost")) into[field] = value;
    }
    return into;
}

function cleanRef(ref?: FailureRefInput | null): FailureRef | null {
    if (!ref || typeof ref !== "object") return null;
    const sender = typeof ref.sender === "string" && ref.sender ? ref.sender : null;
    const seq = typeof ref.seq === "number" && Number.isSafeInteger(ref.seq) && ref.seq >= 0 ? ref.seq : null;
    if (sender === null && seq === null) return null;
    const request = typeof ref.request === "string" && ref.request ? ref.request : null;
    return { sender, seq, request };
}

function isFailureLayer(value: unknown): value is string {
    return typeof value === "string" && FAILURE_LAYERS.includes(value);
}

/** Keep the local transport's top-level detail properties for its existing callers. */
export function cloudFailure(code: unknown, message?: string, fields?: FailureFields | null): CloudCommandFailure {
    const safeCode = isFailureCode(code) ? code : "unexpected_error";
    const detail = fields?.detail && typeof fields.detail === "object" ? fields.detail : {};
    const error: CloudCommandFailure = Object.assign(new Error(message || safeCode), {
        code: safeCode,
        layer: isFailureLayer(fields?.layer) ? fields.layer : "browser",
        ref: cleanRef(fields?.ref),
        status: typeof fields?.status === "number" && Number.isInteger(fields.status) ? fields.status : null,
        retryable: isRetryableCode(safeCode),
        detail,
    });
    for (const field of ["reason", "app", "lost", "lane", "limit", "field"] as const) {
        if (detail[field] !== undefined) error[field] = detail[field];
    }
    if (detail.retry_after !== undefined) error.retry_after = error.retryAfter = detail.retry_after;
    return error;
}

/** A machine's reply. Older machines do not name a specific layer. */
export function failureFromMac(error: unknown, status?: unknown, ref?: FailureRefInput | null): CloudCommandFailure {
    const reply = error && typeof error === "object" && !Array.isArray(error) ? error as Record<string, unknown> : {};
    const code = isFailureCode(reply.code) ? reply.code : "read_failed";
    const layer = typeof reply.layer === "string" && MAC_LAYERS.has(reply.layer) ? reply.layer : "mac";
    const fields = DETAIL_FIELDS[code] || [];
    const detail = pick(reply, fields, {});
    pick(reply.detail, fields, detail);
    const seq = Number.isSafeInteger(reply.seq) ? reply.seq : ref?.seq;
    return cloudFailure(code, typeof reply.message === "string" ? reply.message : code, {
        layer, detail,
        status: typeof status === "number" && Number.isInteger(status) && status >= 400 && status <= 599 ? status : null,
        ref: { ...ref, seq },
    });
}

export function failureFromRelay(code: unknown, fields?: RelayFailureFields | null): CloudCommandFailure {
    const detail = {};
    if (fields?.fromPublishError) pick(fields, PUBLISH_ERROR_FIELDS, detail);
    return cloudFailure(isFailureCode(code) ? code : "relay_error", fields?.message || "the relay refused this request", {
        layer: "relay", ref: fields?.ref, detail, status: fields?.status,
    });
}

/** Preserve a failure already classified by the transport, including its identity. */
export function asCloudFailure(error: unknown, ref?: FailureRefInput | null): CloudCommandFailure {
    const failure = error && typeof error === "object" ? error as CloudFailureLike : undefined;
    if (failure && isFailureCode(failure.code) && isFailureLayer(failure.layer)) {
        if (!failure.ref && ref) failure.ref = cleanRef(ref);
        return failure as CloudCommandFailure;
    }
    const code = isFailureCode(failure?.code) ? failure.code : "unexpected_error";
    return cloudFailure(code, failure?.message ? String(failure.message) : code, {
        ref, status: failure?.status,
    });
}

/** The sender without `web_`, abbreviated, and the sequence the machine can look up. */
export function refText(ref: unknown) {
    if (!ref || typeof ref !== "object" || !("seq" in ref) || !Number.isSafeInteger(ref.seq)) return "";
    const sender = String("sender" in ref && ref.sender || "").replace(/^web_/, "").slice(0, 8);
    return (sender ? sender + "·" : "") + ref.seq;
}

/* ---- the trail --------------------------------------------------------------------------- */

const TRAIL_COMMANDS = 50;
const STEP_NAMES = ["sealed", "relayed", "machine_offline", "observed", "acknowledged"] as const;
type TrailStep = typeof STEP_NAMES[number];
type TrailCommand = {
    sender: string; seq: number; request: string | null; type: string | null; machine: string | null;
    steps: Partial<Record<TrailStep, number>>;
    refusal: { layer: string; code: string } | null;
};

/**
 * What this browser saw of its own recent commands, and of its connection (§2.4, §4.3).
 *
 * Bounded, in memory, and **without contents**: a row is a sender, a sequence, the request id,
 * the command's type and Mac, the time of each step this end can witness, and the refusal's
 * layer and code. Nothing a person typed is in it, so it can ride inside a diagnostics report.
 *
 * One trail outlives the sockets that write into it — a token renewal hands it to the new client
 * — because the question it answers ("what happened to the thing I pressed a minute ago?") does
 * not end when the credential does.
 */
export class CloudTrail {
    private readonly now: () => number;
    private readonly limit: number;
    private readonly commands: TrailCommand[] = [];
    private readonly connection: {
        state: string; since_ms: number; last_relay_error: { code: string; at_ms: number } | null;
        last_close: { code: number | null; name: string | null; at_ms: number } | null;
    };
    private readonly keyDrift = new Map<string, { machine: string; sent: string; received: string; at_ms: number }>();
    private readonly macStatus = new Map<string, unknown>();
    private replay: { machine: string; seq: number; highest_seq: number; at_ms: number } | null = null;
    private readonly otherTabs = new Map<string, number>();
    private readonly listeners = new Set<() => void>();

    constructor(options: { now?: () => number; limit?: number } = {}) {
        this.now = options.now || function () { return Date.now(); };
        this.limit = options.limit || TRAIL_COMMANDS;
        this.connection = { state: "connecting", since_ms: this.now(),
            last_relay_error: null, last_close: null };
    }

    onChange(listener: () => void) {
        this.listeners.add(listener);
        let self = this;
        return function () { self.listeners.delete(listener); };
    }

    _changed() {
        this.listeners.forEach(function (listener) {
            try { listener(); } catch (e) { /* a sheet cannot stop the transport */ }
        });
    }

    find(sender: unknown, seq: unknown) {
        return this.commands.find(function (row) { return row.sender === sender && row.seq === seq; })
            || null;
    }

    sealed(row: { sender: string; seq: number; request?: string; type?: string; machine?: string }) {
        const entry: TrailCommand = { sender: row.sender, seq: row.seq, request: row.request || null,
            type: row.type || null, machine: row.machine || null,
            steps: { sealed: this.now() }, refusal: null };
        this.commands.unshift(entry);
        if (this.commands.length > this.limit) this.commands.length = this.limit;
        this._changed();
        return entry;
    }

    step(ref: FailureRefInput | null, name: TrailStep) {
        let row = ref && this.find(ref.sender, ref.seq);
        if (!row || STEP_NAMES.indexOf(name) < 0 || row.steps[name]) return;
        row.steps[name] = this.now();
        this._changed();
    }

    refused(ref: FailureRefInput | null, failure?: Pick<CloudCommandFailure, "layer" | "code">) {
        let row = ref && this.find(ref.sender, ref.seq);
        if (!row || !failure) return;
        row.refusal = { layer: failure.layer || "browser", code: failure.code };
        this._changed();
    }

    connectionState(state: string) {
        if (this.connection.state === state) return;
        this.connection.state = state;
        this.connection.since_ms = this.now();
        if (state === "live") this.connection.last_relay_error = null;
        this._changed();
    }

    relayError(code: unknown) {
        this.connection.last_relay_error = { code: isFailureCode(code) ? code : "relay_error",
            at_ms: this.now() };
        this._changed();
    }

    closed(code: number) {
        this.connection.last_close = { code: Number.isInteger(code) ? code : null,
            name: closeCodeName(code), at_ms: this.now() };
        this._changed();
    }

    sawKeyID(machine: string, sent: string, received: string) {
        let had = this.keyDrift.get(machine);
        if (sent === received) {
            if (had) { this.keyDrift.delete(machine); this._changed(); }
            return;
        }
        if (had && had.sent === sent && had.received === received) return;
        this.keyDrift.set(machine, { machine: machine, sent: sent, received: received, at_ms: this.now() });
        this._changed();
    }

    macDigest(machine: string, digest: unknown) {
        this.macStatus.set(machine, digest);
        this._changed();
    }

    sawReplay(machine: string, seq: number, highest: number) {
        this.replay = { machine: machine, seq: seq, highest_seq: highest, at_ms: this.now() };
        this._changed();
    }

    sawOtherTab(tab: string) {
        let fresh = !this.otherTabs.has(tab);
        this.otherTabs.set(tab, this.now());
        if (fresh) this._changed();
    }

    /**
     * Other tabs of this device heard from recently. Six minutes, because a tab says hello when
     * its socket becomes ready and the viewer token renews about every five: a tab that is still
     * open has said so again inside that window.
     */
    liveOtherTabs() {
        let cutoff = this.now() - 360000;
        return Array.from(this.otherTabs.values()).filter(function (at) { return at >= cutoff; }).length;
    }

    /** A JSON copy: what the status sheet draws and what a diagnostics report carries. */
    snapshot() {
        function copy<T>(value: T): T { return JSON.parse(JSON.stringify(value)); }
        return {
            commands: copy(this.commands),
            connection: copy(this.connection),
            key_drift: Array.from(this.keyDrift.values()).map(copy),
            replay: this.replay ? copy(this.replay) : null,
            other_tabs: this.liveOtherTabs(),
            mac_status: Array.from(this.macStatus, function (pair) {
                return { machine: pair[0], cloud_status: copy(pair[1]) };
            })
        };
    }
}

import { isFailureCode } from "./failure-code.ts";
import { boundedText, cleanData, isSafeInteger, shrunk, utf8Bytes, type DiagnosticData } from "./viewer-event-fields.ts";

/** The Cloud command that carries a batch, and the only version of its body. */
export const VIEWER_EVENTS_COMMAND = "diagnostics.events";
export const VIEWER_EVENTS_VERSION = 1;

export const VIEWER_EVENT_LIMITS = Object.freeze({
    /** Rows waiting for a batch. Beyond it the middle row goes: the onset and the latest stay. */
    rows: 100,
    /** One row's UTF-8 bytes. Data is shortened before a batch can be refused. */
    rowBytes: 2048,
    /** One batch's UTF-8 bytes, with room under the Mac's 256 KiB cap for re-encoding. */
    batchBytes: 240 * 1024,
    /** At most this many rows per key, and per event overall, in one window. */
    windowMs: 60000,
    perKeyInWindow: 3,
    allInWindow: 30,
    /** Distinct keys the per-key drop table names; the rest are summed under `(other)`. */
    rateTableKeys: 16,
    /** How long after a row the batch waits for the rest of a burst. */
    debounceMs: 5000,
    /** Least time between two sends; doubled per failed attempt of one batch, to `maxBackoffMs`. */
    spacingMs: 60000,
    maxBackoffMs: 30 * 60000,
    /** Sends per rolling day. Each send consumes one command-ledger entry. */
    dailySends: 48,
    /** Between full writes, a short journal preserves counters across page loss. */
    flushMs: 1000,
    /** Without Web Locks, another tab of this device holds delivery this long after claiming it. */
    leaseMs: 90000,
    /** Most recent outcomes. Repeats update the latest entry's count. */
    deliveries: 16
});

const STORAGE_PREFIX = "clawdline.cloud.viewer-events.v1";
const EVENT_NAME = /^[a-z][a-z0-9_]*(\.[a-z0-9_]+){1,4}$/;
const MAX_EVENT = 96;

const DAY_MS = 24 * 60 * 60 * 1000;
/** This page's id: every row it records names it, and so does every batch it seals. */
export const PAGE_TAB_ID = randomID();

type TimerHandle = number | ReturnType<typeof globalThis.setTimeout>;
type LogStorage = Pick<Storage, "getItem" | "setItem" | "removeItem"> & Partial<Pick<Storage, "key" | "length">>;
type LogTimers = { setTimeout(fn: () => void, ms: number): TimerHandle; clearTimeout(timer: TimerHandle): void };
interface ViewerEventOptions {
    storage?: LogStorage | null;
    key?: string;
    now?: () => number;
    limits?: Partial<ViewerEventLimits>;
    tab?: string;
    locks?: LockManager | null;
    timers?: LogTimers;
    accountPrefix?: string | null;
}
type ViewerEventLimits = { -readonly [K in keyof typeof VIEWER_EVENT_LIMITS]: number };
type ViewerEventRow = { n: number; at_ms: number; event: string; tab: string; data: DiagnosticData };
type LogCounts = Record<"rate_limited" | "overflow" | "storage_errors" | "refused" | "unflushed", number>;
type UnflushedSpan = { to: number; count: number };
type RateEntry = { event: string | null; dropped: number; first_at_ms: number; last_at_ms: number; sample_n: number | null };
type BatchMeta = { rows?: number; device?: string; tab?: string; webBuild?: string; machine?: string; why?: string };
type ViewerRefusal = { code?: string; layer?: string; status?: number; message?: string; machine?: string; macBuild?: string; webBuild?: string };
type ViewerEventReceipt = { rows?: number; duplicate?: boolean };
type ViewerEventTarget = { machine: string | null; sender: string | null; capable: boolean };
type ViewerEventFailure = { layer?: string; code?: string };
type ViewerEventDelivery = {
    state?: string; machine?: string; route?: string; why?: string; code?: string;
    failure?: ViewerEventFailure | null; batch_id?: string; rows?: number;
};
type DeliveryFields = Record<"state" | "machine" | "route" | "why" | "code" | "batch_id", string | null> & { rows: number | null };
type SealedBatch = {
    batch_id: string; request: string; body: string; rows: number; created_at_ms: number;
    attempts: number; last_attempt_ms: number | null;
    last_failure: { layer: string; code: string; at_ms: number } | null;
    machine: string | null; why: string | null;
};
interface ViewerEventState {
    v: 1;
    next_n: number;
    cursor: number;
    counting_since_ms: number;
    rows: ViewerEventRow[];
    rate_limited_total: number;
    counts: LogCounts;
    rate: Record<string, RateEntry>;
    outbox: SealedBatch | null;
    sends: number[];
    blocked: { machine: string | null; code?: string; layer: string | null; mac_build: string | null; web_build: string | null; at_ms: number } | null;
    target: (ViewerEventTarget & { at_ms: number }) | null;
    acknowledged: { batch_id: string; rows: number; at_ms: number; attempts: number; appended: number | null; duplicate: boolean } | null;
    refusals: number;
    deliveries: (DeliveryFields & { at_ms: number; last_at_ms: number; times: number })[];
    unflushed_spans: UnflushedSpan[];
}

function freshState(now: number): ViewerEventState {
    return {
        v: 1, next_n: 1, cursor: 1, counting_since_ms: now, rows: [], rate_limited_total: 0,
        counts: { rate_limited: 0, overflow: 0, storage_errors: 0, refused: 0, unflushed: 0 },
        rate: {}, outbox: null, sends: [], blocked: null, target: null, acknowledged: null,
        refusals: 0, deliveries: [], unflushed_spans: []
    };
}

/** Join consecutive lost ranges when no surviving row separates them. */
function joinSpans(state: ViewerEventState) {
    const spans = state.unflushed_spans;
    const joined: UnflushedSpan[] = [];
    let row = 0;
    spans.forEach(function (span) {
        const last = joined[joined.length - 1];
        while (row < state.rows.length && state.rows[row].n <= (last ? last.to : -Infinity)) row += 1;
        if (last && !(row < state.rows.length && state.rows[row].n <= span.to)) {
            last.to = Math.max(last.to, span.to);
            last.count += span.count;
        } else {
            joined.push({ to: span.to, count: span.count });
        }
    });
    state.unflushed_spans = joined;
}

function usableState(parsed: unknown): parsed is ViewerEventState {
    if (!parsed || typeof parsed !== "object") return false;
    // Restore the counters added since the v1 log shipped.
    const value = parsed as Partial<ViewerEventState>;
    if (value.v !== 1 ||
        !isSafeInteger(value.next_n) || !isSafeInteger(value.cursor) ||
        !Array.isArray(value.rows) || !value.counts || typeof value.counts !== "object" ||
        !value.rate || typeof value.rate !== "object" || !Array.isArray(value.sends)) return false;
    const counts = value.counts;
    for (const count of ["rate_limited", "overflow", "storage_errors", "refused", "unflushed"] as const) {
        if (!isSafeInteger(counts[count])) counts[count] = 0;
    }
    if (!isSafeInteger(value.rate_limited_total)) value.rate_limited_total = 0;
    if (!isSafeInteger(value.refusals)) value.refusals = 0;
    if (!Array.isArray(value.deliveries)) value.deliveries = [];
    // A state written before spans were kept has none; its unflushed count is placed as it was then.
    value.unflushed_spans = Array.isArray(value.unflushed_spans) ? value.unflushed_spans.filter(function (span) {
        return span && isSafeInteger(span.to) && isSafeInteger(span.count) && span.count > 0;
    }) : [];
    return true;
}

function randomID() {
    const cryptoValue = globalThis.crypto;
    if (cryptoValue && typeof cryptoValue.randomUUID === "function") return cryptoValue.randomUUID();
    const bytes = new Uint8Array(16);
    if (cryptoValue && typeof cryptoValue.getRandomValues === "function") cryptoValue.getRandomValues(bytes);
    else for (let i = 0; i < 16; i += 1) bytes[i] = Math.floor(Math.random() * 256);
    return Array.from(bytes, function (byte) { return byte.toString(16).padStart(2, "0"); }).join("");
}

const pageLoadedAt = Date.now();
let visibilityChangedAt: number | null = null;
const hiddenListeners = new Set<() => void>();
if (globalThis.document && typeof globalThis.document.addEventListener === "function") {
    try {
        globalThis.document.addEventListener("visibilitychange", function () {
            visibilityChangedAt = Date.now();
            if (globalThis.document.visibilityState === "hidden") {
                hiddenListeners.forEach(function (listener) { try { listener(); } catch { /* keep notifying other logs */ } });
            }
        });
        globalThis.addEventListener("pagehide", function () {
            hiddenListeners.forEach(function (listener) { try { listener(); } catch { /* keep notifying other logs */ } });
        });
    } catch { /* a page without events still records rows */ }
}

/**
 * Whether the page was in front, how long since that changed, and whether the browser thinks it
 * is online. An iOS Home Screen app resumed from the background is the moment a key store is most
 * likely to be unavailable, so "a second after becoming visible" is worth one field.
 */
export function pageContext(now?: number) {
    const at = now !== undefined && Number.isFinite(now) ? now : Date.now();
    const doc = globalThis.document;
    const nav = globalThis.navigator;
    return {
        visibility: doc && typeof doc.visibilityState === "string" ? boundedText(doc.visibilityState, 16) : null,
        ms_since_visibility_change: visibilityChangedAt === null ? null : Math.max(0, at - visibilityChangedAt),
        ms_since_page_load: Math.max(0, at - pageLoadedAt),
        online: nav && typeof nav.onLine === "boolean" ? nav.onLine : null
    };
}

/** Codes that refuse the batch's bytes themselves: no resend of those bytes can succeed. */
const CONTENT_REFUSALS = new Set(["viewer_events_malformed", "viewer_events_too_large",
    "viewer_events_empty", "malformed_command"]);
const REFUSAL_PATH = /^That batch is not viewer events v1 at ([a-z_]{1,32}(?:\[\d{1,3}\])?(?:\.[a-z][a-z0-9_]{0,63}(?:\[\d{1,3}\])?){0,3})\.$/;

/** Content refusals drop the batch. Machine or device refusals hold it. */
function refusalDisposition(record: ViewerRefusal) {
    return (record.code !== undefined && CONTENT_REFUSALS.has(record.code)) || record.layer === "mac_route" ? "drop" : "hold";
}

/**
 * One account/device's diagnostic journal. The tab with the Web Lock owns
 * persistence and delivery. Waiting tabs buffer in memory and renumber their
 * rows once they acquire the lock. Without Web Locks, tabs write directly.
 *
 * Between flushes, the short journal preserves the sequence and rate-limit
 * counters so a later page can account for rows lost before a flush.
 */
export class ViewerEventLog {
    readonly storage: LogStorage | null;
    readonly key: string;
    readonly now: () => number;
    readonly limits: ViewerEventLimits;
    readonly tab: string;
    readonly locks: LockManager | null;
    writer: boolean;
    private readonly timers: LogTimers;
    private readonly accountPrefix: string | null;
    private readonly onHidden = () => { this.flush(); };
    private state: ViewerEventState;
    private flushTimer: TimerHandle | null = null;
    private storageErrors = 0;
    private readonly listeners = new Set<() => void>();
    private windowStartedAt: number | null = null;
    private windowAll = 0;
    private windowKeys = new Map<string, { count: number; lastN: number | null }>();
    private release: (() => void) | null = null;

    constructor(options?: ViewerEventOptions | null) {
        options = options || {};
        this.storage = options.storage || null;
        this.key = options.key || STORAGE_PREFIX;
        this.now = typeof options.now === "function" ? options.now : function () { return Date.now(); };
        this.limits = Object.assign({}, VIEWER_EVENT_LIMITS, options.limits || {});
        this.tab = boundedText(options.tab, 64) || PAGE_TAB_ID;
        this.locks = options.locks && typeof options.locks.request === "function" ? options.locks : null;
        this.timers = options.timers || { setTimeout: function (fn, ms) {
            const timer = globalThis.setTimeout(fn, ms);
            if (timer && typeof timer === "object" && typeof timer.unref === "function") timer.unref();
            return timer;
        }, clearTimeout: function (timer) { globalThis.clearTimeout(timer); } };
        // Other devices' logs for the same account, which a writer may remove (`_pruneOthers`).
        this.accountPrefix = typeof options.accountPrefix === "string" ? options.accountPrefix : null;
        // Memory-only logs and pages without Web Locks write at once; a page with them waits.
        this.writer = !this.storage || !this.locks;
        this.state = (this.storage && this.writer ? this._readStored(this.storage) : null) || freshState(this.now());
        if (this.storage && !this.writer) this._requestLock();
        if (this.storage) hiddenListeners.add(this.onHidden);
    }

    onRecord(listener: () => void) {
        this.listeners.add(listener);
        return () => { this.listeners.delete(listener); };
    }

    private _requestLock() {
        const locks = this.locks;
        if (!locks) return;
        try {
            const held = locks.request(this.key, () => {
                this._becomeWriter();
                return new Promise<void>((resolve) => { this.release = resolve; });
            });
            if (held && typeof held.catch === "function") void held.catch(() => this._becomeWriter());
        } catch {
            // A lock manager that refuses the request answers nothing about other tabs: write as
            // a single tab would, which is what this page did before Web Locks.
            this._becomeWriter();
        }
    }

    /** This tab now owns the stored state: read it once, add what memory holds, write it. */
    private _becomeWriter() {
        if (this.writer || !this.storage) return;
        const memory = this.state;
        const stored = this._readStored(this.storage) || freshState(this.now());
        this.writer = true;
        this.state = stored;
        this._merge(memory);
        this.flush();
        this._pruneOthers();
        this._notify();
    }

    /** The stored state, with anything the journal proves was never flushed counted. */
    private _readStored(storage: LogStorage) {
        let state: ViewerEventState | null = null;
        try {
            const raw = storage.getItem(this.key);
            const parsed: unknown = raw ? JSON.parse(raw) : null;
            if (usableState(parsed)) state = parsed;
        } catch {
            this.storageErrors += 1;
        }
        let journal: { n?: number; rl?: number } | null = null;
        try { journal = JSON.parse(storage.getItem(this.key + ":journal") || "null"); }
        catch { journal = null; }
        if (!state || !journal || typeof journal !== "object") return state;
        if (isSafeInteger(journal.n) && journal.n > state.next_n) {
            state.counts.unflushed += journal.n - state.next_n;
            state.unflushed_spans.push({ to: journal.n - 1, count: journal.n - state.next_n });
            joinSpans(state);
            state.next_n = journal.n;
        }
        if (isSafeInteger(journal.rl) && journal.rl > state.rate_limited_total) {
            const lost = journal.rl - state.rate_limited_total;
            const at = this.now();
            state.counts.rate_limited += lost;
            state.rate_limited_total = journal.rl;
            const entry = state.rate["(unflushed)"] || { event: null, dropped: 0, first_at_ms: at,
                last_at_ms: at, sample_n: null };
            entry.dropped += lost;
            state.rate["(unflushed)"] = entry;
        }
        return state;
    }

    /** Renumber memory rows and their internal row references to the stored sequence. */
    private _merge(memory: ViewerEventState) {
        if (!memory || memory === this.state) return;
        const state = this.state;
        const offset = state.next_n - memory.cursor;
        memory.rows.forEach(function (row) {
            const data: DiagnosticData = {};
            Object.keys(row.data || {}).forEach(function (field) {
                const value = row.data[field];
                data[field] = /_n$/.test(field) && isSafeInteger(value) && value >= memory.cursor &&
                    value < memory.next_n ? value + offset : value;
            });
            state.rows.push({ n: row.n + offset, at_ms: row.at_ms, event: row.event, tab: row.tab, data: data });
        });
        state.next_n += memory.next_n - memory.cursor;
        while (state.rows.length > this.limits.rows) {
            state.rows.splice(Math.floor(this.limits.rows / 2), 1);
            state.counts.overflow += 1;
        }
        joinSpans(state);
        for (const count of ["rate_limited", "overflow", "storage_errors"] as const) {
            state.counts[count] += memory.counts[count];
        }
        state.rate_limited_total += memory.rate_limited_total;
        for (const [key, mine] of Object.entries(memory.rate)) {
            const tableKey = !state.rate[key] && Object.keys(state.rate).length >= this.limits.rateTableKeys
                ? "(other)" : key;
            const entry = state.rate[tableKey] || { event: mine.event, dropped: 0, first_at_ms: mine.first_at_ms,
                last_at_ms: mine.last_at_ms, sample_n: null };
            entry.dropped += mine.dropped;
            entry.last_at_ms = Math.max(entry.last_at_ms, mine.last_at_ms);
            state.rate[tableKey] = entry;
        }
        if (!state.target && memory.target) state.target = memory.target;
    }

    /** Remove other devices' logs for this account that no live tab holds, and say so in a row. */
    private _pruneOthers() {
        const { storage, locks, accountPrefix: prefix } = this;
        if (!locks || !prefix || !storage || typeof storage.key !== "function") return;
        const bases = new Set<string>();
        try {
            for (let i = 0; i < (storage.length ?? 0); i += 1) {
                const name = storage.key(i);
                if (typeof name !== "string" || name.indexOf(prefix) !== 0) continue;
                const device = name.slice(prefix.length).split(":")[0];
                const base = prefix + device;
                if (base !== this.key) bases.add(base);
            }
        } catch { return; }
        bases.forEach((base) => {
            try {
                void locks.request(base, { ifAvailable: true }, (lock) => {
                    // `null` is the browser saying a live tab holds that log: not ours to remove.
                    if (!lock) return;
                    let bytes = 0;
                    let rows: number | null = null;
                    let outboxRows: number | null = null;
                    let rateLimited: number | null = null;
                    [base, base + ":journal", base + ":lease"].forEach(function (name) {
                        const raw = storage.getItem(name);
                        if (typeof raw !== "string") return;
                        bytes += utf8Bytes(name) + utf8Bytes(raw);
                        if (name !== base) return;
                        try {
                            const old = JSON.parse(raw) as Partial<ViewerEventState>;
                            rows = Array.isArray(old.rows) ? old.rows.length : null;
                            outboxRows = old.outbox && isSafeInteger(old.outbox.rows) ? old.outbox.rows : 0;
                            rateLimited = old.counts && isSafeInteger(old.counts.rate_limited)
                                ? old.counts.rate_limited : null;
                        } catch { /* counted by its bytes alone */ }
                    });
                    [base, base + ":journal", base + ":lease"].forEach(function (name) { storage.removeItem(name); });
                    this.record("viewer_events.log.pruned", { device: base.slice(prefix.length),
                        rows: rows, outbox_rows: outboxRows, rate_limited: rateLimited, bytes: bytes });
                });
            } catch { /* unknown never authorises a removal */ }
        });
    }

    /** Release the lock, as a closing page does; for tests and for a log being replaced. */
    close() {
        this.flush();
        hiddenListeners.delete(this.onHidden);
        if (this.release) { this.release(); this.release = null; }
    }

    /** A change: memory now, storage soon, or at once for what delivery depends on. */
    private _save(immediate = false) {
        if (!this.storage || !this.writer) return true;
        if (immediate) return this.flush();
        if (this.flushTimer === null) {
            try {
                this.flushTimer = this.timers.setTimeout(() => {
                    this.flushTimer = null;
                    this.flush();
                }, this.limits.flushMs);
            } catch { return this.flush(); }
        }
        return true;
    }

    /** A few bytes for every row: the next `n` and the rate-limited total a crash could lose. */
    private _journal(state: ViewerEventState) {
        if (!this.storage || !this.writer) return;
        try {
            this.storage.setItem(this.key + ":journal",
                "{\"n\":" + state.next_n + ",\"rl\":" + state.rate_limited_total + "}");
        } catch {
            this.storageErrors += 1;
        }
    }

    /** Write the whole state now. Answers whether it reached the store. */
    flush() {
        if (this.flushTimer !== null) {
            try { this.timers.clearTimeout(this.flushTimer); } catch { }
            this.flushTimer = null;
        }
        if (!this.storage || !this.writer) return true;
        const state = this.state;
        const pending = this.storageErrors;
        state.counts.storage_errors += pending;
        try {
            this.storage.setItem(this.key, JSON.stringify(state));
            this.storageErrors = 0;
            return true;
        } catch {
            state.counts.storage_errors -= pending;
            this.storageErrors = pending + 1;
            return false;
        }
    }

    private _admit(key: string, now: number, immediate: boolean) {
        if (this.windowStartedAt === null || now - this.windowStartedAt >= this.limits.windowMs) {
            this.windowStartedAt = now;
            this.windowAll = 0;
            this.windowKeys = new Map();
        }
        const seen = this.windowKeys.get(key) || { count: 0, lastN: null };
        this.windowKeys.set(key, seen);
        // Keep one of the existing slots for a failure the page actually displayed.
        const budget = immediate ? this.limits.allInWindow : Math.max(1, this.limits.allInWindow - 1);
        if (seen.count >= this.limits.perKeyInWindow || this.windowAll >= budget) {
            return null;
        }
        seen.count += 1;
        this.windowAll += 1;
        return seen;
    }

    /** Save a displayed failure before the person can close or reload the page. */
    recordImmediately(event: string, data?: unknown) {
        return this.record(event, data, event, true);
    }

    /**
     * Keep one row, or count it as refused by the rate limit. Answers `{ n, rateLimited, key }`;
     * `n` is what a later row (the door's) can name as the row that caused it.
     */
    record(event: string, data?: unknown, dedupeKey?: string, immediate = false) {
        const now = this.now();
        if (typeof event !== "string" || event.length > MAX_EVENT || !EVENT_NAME.test(event)) {
            return { n: null, rateLimited: false, key: null, refused: "bad_event" };
        }
        const key = typeof dedupeKey === "string" && dedupeKey ? boundedText(dedupeKey, 256) : event;
        const state = this.state;
        const admitted = this._admit(key, now, immediate);
        if (!admitted) {
            state.counts.rate_limited += 1;
            state.rate_limited_total += 1;
            const tableKey = (state.rate[key] || Object.keys(state.rate).length < this.limits.rateTableKeys)
                ? key : "(other)";
            const entry = state.rate[tableKey] || { event: tableKey === key ? event : null, dropped: 0,
                first_at_ms: now, last_at_ms: now, sample_n: null };
            entry.dropped += 1;
            entry.last_at_ms = now;
            if (entry.sample_n === null && tableKey === key) {
                const kept = this.windowKeys.get(key);
                entry.sample_n = kept ? kept.lastN : null;
            }
            state.rate[tableKey] = entry;
            this._journal(state);
            this._save();
            this._notify();
            return { n: null, rateLimited: true, key: key };
        }
        const row: ViewerEventRow = { n: state.next_n, at_ms: now, event: event, tab: this.tab, data: cleanData(data) };
        if (utf8Bytes(JSON.stringify(row)) > this.limits.rowBytes) row.data = shrunk(row.data);
        if (utf8Bytes(JSON.stringify(row)) > this.limits.rowBytes) row.data = { row_truncated: true };
        state.next_n += 1;
        admitted.lastN = row.n;
        state.rows.push(row);
        if (state.rows.length > this.limits.rows) {
            state.rows.splice(Math.floor(this.limits.rows / 2), 1);
            state.counts.overflow += 1;
            if (state.unflushed_spans.length > 1) joinSpans(state);
        }
        this._journal(state);
        this._save(immediate);
        this._notify();
        return { n: row.n, rateLimited: false, key: key };
    }

    private _notify() {
        this.listeners.forEach(function (listener) {
            try { listener(); } catch { /* a scheduler cannot stop a recorder */ }
        });
    }

    /** Storage errors ride the next batch instead of triggering delivery on their own. */
    pending() {
        const state = this.state;
        return !!state.outbox || state.rows.length > 0 || state.counts.rate_limited > 0 ||
            state.counts.overflow > 0 || state.counts.refused > 0 || state.counts.unflushed > 0;
    }

    /** The rows waiting for a batch, oldest first, for a caller deciding where they go. */
    rows() {
        return this.state.rows.slice();
    }

    /** The sealed batch waiting for its receipt, or null. */
    sealedBatch() {
        return this.state.outbox || null;
    }

    /**
     * Seal the oldest rows into the outbox until the Mac acknowledges the batch.
     * A partial batch ends just before the first row left behind and includes
     * its share of overflowed and unflushed rows.
     */
    takeBatch(meta?: BatchMeta | null) {
        meta = meta || {};
        if (!this.writer) return null;
        const state = this.state;
        if (state.outbox) return state.outbox;
        const storageErrors = state.counts.storage_errors + this.storageErrors;
        if (!this.pending()) return null;
        const now = this.now();
        const take = isSafeInteger(meta.rows) && meta.rows >= 1 && meta.rows < state.rows.length
            ? meta.rows : state.rows.length;
        const rows = state.rows.slice(0, take);
        let nTo = state.next_n - 1;
        let overflow = state.counts.overflow;
        let unflushed = state.counts.unflushed;
        const spans: UnflushedSpan[] = [];
        if (take < state.rows.length) {
            nTo = state.rows[take].n - 1;
            // The unflushed numbers below the end are the spans there (`joinSpans`); the rest of
            // the gap was cut from the middle by the row bound. Unflushed numbers no span places,
            // from a state written before spans, are counted first, as they were then.
            const missing = Math.max(0, nTo - state.cursor + 1 - take);
            let placed = 0;
            let below = 0;
            state.unflushed_spans.forEach(function (span) {
                placed += span.count;
                if (span.to <= nTo) below += span.count;
                else spans.push(span);
            });
            unflushed = Math.min(state.counts.unflushed, missing,
                below + Math.max(0, state.counts.unflushed - placed));
            overflow = Math.min(state.counts.overflow, missing - unflushed);
        }
        const batch = {
            v: VIEWER_EVENTS_VERSION,
            batch_id: randomID(),
            created_at_ms: now,
            device: boundedText(meta.device, 128),
            tab: boundedText(meta.tab, 64),
            web_build: boundedText(meta.webBuild, 64),
            rows: rows,
            completeness: {
                n_from: state.cursor,
                n_to: nTo,
                rows: rows.length,
                dropped_rate_limited: state.counts.rate_limited,
                dropped_overflow: overflow,
                dropped_refused: state.counts.refused,
                dropped_unflushed: unflushed,
                storage_errors: storageErrors,
                counting_since_ms: isSafeInteger(state.counting_since_ms) ? state.counting_since_ms : null,
                rate_limited: Object.keys(state.rate).sort().map(function (key) {
                    const entry = state.rate[key];
                    return { key: key, event: entry.event, dropped: entry.dropped,
                        first_at_ms: entry.first_at_ms, last_at_ms: entry.last_at_ms,
                        sample_n: entry.sample_n };
                }),
                limits: { rows: this.limits.rows, per_key_per_window: this.limits.perKeyInWindow,
                    all_per_window: this.limits.allInWindow, window_ms: this.limits.windowMs }
            }
        };
        let body = JSON.stringify(batch);
        // Rows and the table are each bounded so this cannot happen; if it ever does, the largest
        // rows lose their data rather than the Mac refusing the batch (every `n` stays).
        const bySize = batch.rows.map(function (row, index) { return index; }).sort(function (a, b) {
            return utf8Bytes(JSON.stringify(batch.rows[b])) - utf8Bytes(JSON.stringify(batch.rows[a]));
        });
        for (let i = 0; utf8Bytes(body) > this.limits.batchBytes && i < bySize.length; i += 1) {
            const row = batch.rows[bySize[i]];
            batch.rows[bySize[i]] = { n: row.n, at_ms: row.at_ms, event: row.event, tab: row.tab,
                data: { row_truncated: true } };
            body = JSON.stringify(batch);
        }
        state.outbox = { batch_id: batch.batch_id, request: randomID(), body: body,
            rows: batch.rows.length, created_at_ms: now, attempts: 0, last_attempt_ms: null,
            last_failure: null, machine: boundedText(meta.machine, 128), why: boundedText(meta.why, 32) };
        state.rows = state.rows.slice(take);
        state.unflushed_spans = spans;
        state.cursor = nTo + 1;
        state.counts = { rate_limited: 0, overflow: state.counts.overflow - overflow, storage_errors: 0,
            refused: 0, unflushed: state.counts.unflushed - unflushed };
        state.rate = {};
        state.counting_since_ms = now;
        this.storageErrors = 0;
        this._save(true);
        return state.outbox;
    }

    /** The Mac's receipt named this batch: only now do its rows leave the phone. */
    acknowledge(batchID: string, receipt?: ViewerEventReceipt | null) {
        const state = this.state;
        if (!state.outbox || state.outbox.batch_id !== batchID) return false;
        state.acknowledged = { batch_id: batchID, rows: state.outbox.rows, at_ms: this.now(),
            attempts: state.outbox.attempts,
            appended: receipt && isSafeInteger(receipt.rows) ? receipt.rows : null,
            duplicate: !!(receipt && receipt.duplicate === true) };
        state.outbox = null;
        state.blocked = null;
        state.refusals = 0;
        this._save(true);
        return true;
    }

    noteAttempt() {
        const state = this.state;
        const now = this.now();
        state.sends = state.sends.filter(function (at) { return now - at < DAY_MS; });
        state.sends.push(now);
        if (state.outbox) {
            state.outbox.attempts += 1;
            state.outbox.last_attempt_ms = now;
        }
        this._save(true);
    }

    noteFailure(failure?: ViewerEventFailure | null) {
        const state = this.state;
        if (!state.outbox) return;
        state.outbox.last_failure = { layer: failure && failure.layer || "browser",
            code: failure && isFailureCode(failure.code) ? failure.code : "unexpected_error",
            at_ms: this.now() };
        this._save(true);
    }

    /** Apply spacing, backoff and the rolling daily budget before another send. */
    nextSendAt() {
        const state = this.state;
        const now = this.now();
        const sends = state.sends.filter(function (at) { return now - at < DAY_MS; });
        let at = now;
        if (sends.length) {
            let failures = state.outbox && state.outbox.last_failure ? Math.max(1, state.outbox.attempts) : 1;
            failures = Math.max(failures, state.refusals + 1);
            const spacing = Math.min(this.limits.maxBackoffMs,
                this.limits.spacingMs * Math.pow(2, Math.min(failures - 1, 16)));
            at = Math.max(at, sends[sends.length - 1] + spacing);
        }
        if (sends.length >= this.limits.dailySends) {
            at = Math.max(at, sends[sends.length - this.limits.dailySends] + DAY_MS);
        }
        return at;
    }

    /**
     * Hold a batch until either build changes or a day passes. For a content
     * refusal, count and remove the batch, then record the refusal's details.
     */
    block(record?: ViewerRefusal | null) {
        record = record || {};
        const state = this.state;
        const disposition = refusalDisposition(record);
        // The batch that was refused is already gone (acknowledged or dropped): nothing to hold.
        if (disposition === "drop") {
            const outbox = state.outbox;
            if (!outbox) return "drop";
            let sealed: Record<string, unknown> = {};
            try {
                sealed = (JSON.parse(outbox.body) as { completeness?: Record<string, unknown> }).completeness || {};
            } catch { /* The refusal still records the batch ID and row count. */ }
            const path = typeof record.message === "string" ? REFUSAL_PATH.exec(record.message) : null;
            state.outbox = null;
            state.blocked = null;
            state.counts.refused += outbox.rows;
            state.refusals += 1;
            this._save(true);
            this.record("viewer_events.batch.refused", {
                code: isFailureCode(record.code) ? record.code : null,
                layer: boundedText(record.layer, 32), status: Number.isInteger(record.status) ? record.status : null,
                refusal_path: path ? path[1] : null, machine: boundedText(record.machine, 128),
                mac_build: boundedText(record.macBuild, 64), web_build: boundedText(record.webBuild, 64),
                batch_id: outbox.batch_id, rows: outbox.rows, attempts: outbox.attempts,
                created_at_ms: outbox.created_at_ms, n_from: sealed.n_from, n_to: sealed.n_to,
                dropped_rate_limited: sealed.dropped_rate_limited, dropped_overflow: sealed.dropped_overflow,
                dropped_refused: sealed.dropped_refused, dropped_unflushed: sealed.dropped_unflushed,
                storage_errors: sealed.storage_errors
            }, "viewer_events.batch.refused|" + record.code);
            this.flush();
            return "drop";
        }
        state.blocked = { machine: boundedText(record.machine, 128), code: record.code,
            layer: record.layer || null, mac_build: record.macBuild || null,
            web_build: record.webBuild || null, at_ms: this.now() };
        this._save(true);
        return "hold";
    }

    blockedFor(machine: string, macBuild?: string | null, webBuild?: string | null) {
        const blocked = this.state.blocked;
        if (!blocked || blocked.machine !== machine) return null;
        if (!Number.isFinite(blocked.at_ms) || this.now() - blocked.at_ms >= DAY_MS) return null;
        if ((blocked.mac_build || null) !== (macBuild || null)) return null;
        if ((blocked.web_build || null) !== (webBuild || null)) return null;
        return blocked;
    }

    /** Coalesce repeated outcomes and keep a bounded history of deliveries. */
    noteDelivery(outcome: ViewerEventDelivery | null | undefined) {
        if (!outcome || typeof outcome.state !== "string" || outcome.state === "empty") return;
        const state = this.state;
        const failure = outcome.failure || null;
        const entry = {
            state: boundedText(outcome.state, 16),
            machine: boundedText(outcome.machine, 128),
            route: boundedText(outcome.route, 32),
            why: boundedText(outcome.why, 64),
            code: boundedText(outcome.code || (failure && failure.code), 64),
            batch_id: boundedText(outcome.batch_id, 128),
            rows: isSafeInteger(outcome.rows) ? outcome.rows : null
        };
        const now = this.now();
        const last = state.deliveries[state.deliveries.length - 1];
        if (last && (["state", "machine", "route", "why", "code", "batch_id", "rows"] as const).every(function (field) {
            return last[field] === entry[field];
        })) {
            last.times += 1;
            last.last_at_ms = now;
        } else {
            state.deliveries.push({ ...entry, at_ms: now, last_at_ms: now, times: 1 });
            while (state.deliveries.length > this.limits.deliveries) state.deliveries.shift();
        }
        this._save();
    }

    /** The Mac last chosen, kept so a page that cannot open anything yet still knows where to send. */
    rememberTarget(target: ViewerEventTarget) {
        const state = this.state;
        const previous = state.target;
        if (previous && previous.machine === target.machine && previous.sender === target.sender &&
            previous.capable === target.capable) return;
        state.target = { machine: boundedText(target.machine, 128), sender: boundedText(target.sender, 128),
            capable: target.capable === true, at_ms: this.now() };
        this._save();
    }

    target() { return this.state.target; }

    /**
     * One tab of a device delivers at a time; the others leave their rows to it. With Web Locks
     * that tab is the writer. Without them it is whoever last claimed the lease in the store.
     */
    claimLease(tab: string, ms?: number) {
        if (!this.writer) return false;
        if (!this.storage || this.locks) return true;
        const name = this.key + ":lease";
        const now = this.now();
        try {
            const held = JSON.parse(this.storage.getItem(name) || "null") as { tab?: string; until?: number } | null;
            if (held && held.tab !== tab && typeof held.until === "number" && Number.isFinite(held.until) && held.until > now) return false;
            this.storage.setItem(name, JSON.stringify({ tab: tab, until: now + (ms || this.limits.leaseMs) }));
        } catch {
            this.storageErrors += 1;
        }
        return true;
    }

    /** A copy of this tab's state, for the status sheet and for tests. */
    snapshot(): ViewerEventState {
        return JSON.parse(JSON.stringify(this.state));
    }
}

const logs = new Map<string, ViewerEventLog>();

/**
 * The log for one account and viewer device, shared by every client this page makes for them —
 * a token renewal replaces the client, not the rows. `options.locks` is the page's
 * `navigator.locks`, handed in by the composition root.
 */
export function viewerEventLogFor(
    storage: LogStorage | null, account: string, device: string, options?: ViewerEventOptions
) {
    const accountPrefix = [STORAGE_PREFIX, account || ""].join(":") + ":";
    const key = accountPrefix + (device || "");
    const existing = logs.get(key);
    if (existing && existing.storage === (storage || null)) return existing;
    const log = new ViewerEventLog(Object.assign({}, options || {}, { storage: storage || null, key: key,
        accountPrefix: account ? accountPrefix : null }));
    logs.set(key, log);
    return log;
}

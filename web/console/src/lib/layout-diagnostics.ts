/* A black screen that disappears on reload leaves no DOM to inspect afterwards. This recorder
   keeps only layout and state-machine facts — never transcript text, titles, paths or ids — and
   persists recent stable anomalies so the next load can explain the one that just vanished. */

import { refText } from "../cloud/cloud-failure.ts";
import type { CloudFailureLike } from "../cloud/cloud-client-contract.ts";

const TRACE_LIMIT = 80;
const INCIDENT_LIMIT = 5;
const STORAGE_KEY = "clawdline.layout-debug.last";
const DETAIL_KEY = "clawdline.layout-debug.detail";

type TraceEntry = { t: number; event: string; data: unknown };
type LayoutSample = NonNullable<ReturnType<typeof stateSnapshot>>;
type SavedIncident = { kind: string; event: unknown; sample: LayoutSample | null; trace: TraceEntry[] };
type LayoutRect = { width: number; height: number; visibleArea: number;
    left?: number; top?: number; right?: number; bottom?: number; position?: string; zIndex?: string; overflow?: string; background?: string;
    display?: string; visibility?: string; opacity?: string; transform?: string; pointerEvents?: string };
type Viewport = { left: number; top: number; width: number; height: number };
type ReportReceipt = { path?: string; bytes?: number; previous?: string; completeness_stated?: boolean;
    error?: { code?: string; message?: string } };
type DiagnosticContext = {
    elements: { app: HTMLElement } & Partial<Record<"tx" | "tx-scroll" | "detail-head" | "composer" | "conn", HTMLElement>>;
    state: {
        agent?: unknown; openId?: unknown; selectedId?: unknown; sessions: readonly unknown[];
        arrived?: unknown; conn?: unknown; version?: string;
        tx: { id?: unknown; entries?: readonly unknown[]; loading?: unknown; error?: unknown };
    };
    transport?: () => { trail?: unknown; diagnosticsReport?: (payload: ReturnType<typeof report>) => Promise<ReportReceipt> } | null;
};

const trace: TraceEntry[] = [];
let context: DiagnosticContext | null = null;
let ready = false;
let installed = false;
let probeFrame = false;
let probeTimer: ReturnType<typeof setTimeout> | null = null;
let probeReason = "";
let lastProbeAt = -Infinity;
let pending: { kind: string; at: number } | null = null;
let activeAnomaly: string | null = null;
let incidents: SavedIncident[] = [];
let lastDetail: unknown = null;
let lastDetailSignature = "";
let debugPanel: { toggle: HTMLButtonElement; panel: HTMLElement; pre: HTMLPreElement } | null = null;
let dropped = 0;
let droppedThrough: number | null = null;

function clock() {
    return typeof performance !== "undefined" && performance.now
        ? Math.round(performance.now()) : Date.now();
}

function plain(value: unknown): unknown {
    if (value == null || typeof value === "string" || typeof value === "number" ||
        typeof value === "boolean") return value;
    if (Array.isArray(value)) return value.slice(0, 12).map(plain);
    const out: Record<string, unknown> = {};
    for (const key of Object.keys(value).slice(0, 20)) {
        try { out[key] = plain((value as Record<string, unknown>)[key]); }
        catch { out[key] = "<unreadable>"; }
    }
    return out;
}

function append(event: string, data?: unknown) {
    trace.push({ t: clock(), event: event, data: plain(data || {}) });
    if (trace.length > TRACE_LIMIT) {
        let over = trace.length - TRACE_LIMIT;
        droppedThrough = trace[over - 1].t;
        dropped += over;
        trace.splice(0, over);
    }
}

/** What this report knows it is missing, stated rather than left to be noticed. */
function completeness() {
    return {
        trace: {
            kept: trace.length, limit: TRACE_LIMIT, dropped: dropped,
            droppedThrough: droppedThrough,
            from: trace.length ? trace[0].t : null,
            to: trace.length ? trace[trace.length - 1].t : null
        },
        incidents: { kept: incidents.length, limit: INCIDENT_LIMIT },
        whole: dropped === 0
    };
}

function rectOf(el: Element | null | undefined, viewport: Viewport): LayoutRect {
    if (!el || typeof el.getBoundingClientRect !== "function") {
        return { width: 0, height: 0, visibleArea: 0 };
    }
    let r = el.getBoundingClientRect();
    let left = Math.max(r.left, viewport.left);
    let top = Math.max(r.top, viewport.top);
    let right = Math.min(r.right, viewport.left + viewport.width);
    let bottom = Math.min(r.bottom, viewport.top + viewport.height);
    let style = typeof getComputedStyle === "function" ? getComputedStyle(el) : undefined;
    return {
        left: Math.round(r.left), top: Math.round(r.top), right: Math.round(r.right),
        bottom: Math.round(r.bottom), width: Math.round(r.width), height: Math.round(r.height),
        visibleArea: Math.max(0, Math.round(right - left)) * Math.max(0, Math.round(bottom - top)),
        display: style?.display || "", visibility: style?.visibility || "",
        opacity: style?.opacity || "", transform: style?.transform || "",
        position: style?.position || "", zIndex: style?.zIndex || "",
        pointerEvents: style?.pointerEvents || "", overflow: style?.overflow || "",
        background: style?.backgroundColor || ""
    };
}

function hitStack(x: number, y: number) {
    let nodes = document.elementsFromPoint ? document.elementsFromPoint(x, y) :
        (document.elementFromPoint ? [document.elementFromPoint(x, y)] : []);
    return nodes.filter((el) => el !== null).slice(0, 6).map(function (el) {
        let classes = typeof el.className === "string" ? el.className : "";
        return { tag: el.tagName || "", id: el.id || "", className: classes.slice(0, 160) };
    });
}

function visibleCount(nodes: NodeListOf<Element>, viewport: Viewport) {
    let count = 0;
    for (const el of nodes) {
        let r = el.getBoundingClientRect();
        let style = typeof getComputedStyle === "function" ? getComputedStyle(el) : undefined;
        if (style?.display !== "none" && style?.visibility !== "hidden" &&
            r.right > viewport.left && r.left < viewport.left + viewport.width &&
            r.bottom > viewport.top && r.top < viewport.top + viewport.height) count++;
    }
    return count;
}

function activeElement() {
    let el = document.activeElement;
    if (!el) return null;
    return {
        tag: el.tagName || "", id: el.id || "", type: "type" in el ? el.type || "" : "",
        editable: ("isContentEditable" in el && !!el.isContentEditable) || el.matches("textarea:read-write, input:read-write"),
        inList: !!(el.closest && el.closest(".pane-list")),
        inDetail: !!(el.closest && el.closest(".pane-detail"))
    };
}

function stateSnapshot(reason: string) {
    if (!context) return null;
    let vv = window.visualViewport;
    let viewport = {
        left: Math.round(vv ? (vv.offsetLeft || 0) : 0),
        top: Math.round(vv ? (vv.offsetTop || 0) : 0),
        width: Math.round(vv ? vv.width : window.innerWidth),
        height: Math.round(vv ? vv.height : window.innerHeight),
        scale: vv ? vv.scale : 1,
        innerWidth: window.innerWidth, innerHeight: window.innerHeight
    };
    let els = context.elements;
    let state = context.state;
    let root = document.documentElement;
    let header = document.querySelector(".top");
    let list = document.querySelector(".pane-list");
    const detail = document.querySelector<HTMLElement>(".pane-detail");
    let tx = els.tx;
    let txScroll = els["tx-scroll"];
    let detailHead = els["detail-head"];
    let composer = els.composer;
    let rows = document.querySelectorAll(".pane-list .row");
    let centerX = Math.max(0, Math.round(viewport.width / 2));
    let centerY = Math.max(0, Math.round(viewport.height / 2));
    let centerNode = document.elementFromPoint ? document.elementFromPoint(centerX, centerY) : null;
    let connRect = els.conn && els.conn.getBoundingClientRect();
    let connX = connRect ? Math.round(connRect.left + connRect.width / 2) : viewport.width - 30;
    let connY = connRect ? Math.round(connRect.top + connRect.height / 2) : 26;
    let rootStyle = typeof getComputedStyle === "function" ? getComputedStyle(root) : null;
    return {
        format: 1,
        at: new Date().toISOString(), reason: reason,
        ready: ready, phone: window.matchMedia("(max-width: 899px)").matches,
        hidden: document.hidden,
        standalone: window.matchMedia("(display-mode: standalone)").matches,
        viewport: viewport,
        vvh: {
            inlineHeight: root.style.getPropertyValue("--vvh"),
            inlineTop: root.style.getPropertyValue("--vvt"),
            computedHeight: rootStyle ? rootStyle.getPropertyValue("--vvh").trim() : "",
            computedTop: rootStyle ? rootStyle.getPropertyValue("--vvt").trim() : ""
        },
        header: rectOf(header, viewport), body: rectOf(document.body, viewport),
        app: rectOf(els.app, viewport), list: rectOf(list, viewport),
        detail: rectOf(detail, viewport), detailHead: rectOf(detailHead, viewport),
        transcriptScroller: rectOf(txScroll, viewport), transcript: rectOf(tx, viewport),
        composer: rectOf(composer, viewport),
        view: els.app.dataset.view || "", pane: els.app.dataset.pane || "",
        panel: detail ? (detail.dataset.panel || "") : "", agent: !!state.agent,
        active: activeElement(),
        hasOpen: !!state.openId, selected: !!state.selectedId,
        sessions: state.sessions.length, arrived: !!state.arrived, conn: state.conn,
        rows: { dom: rows.length, visible: visibleCount(rows, viewport) },
        scroll: {
            pageX: Math.round(window.scrollX || 0), pageY: Math.round(window.scrollY || 0),
            transcriptTop: txScroll ? Math.round(txScroll.scrollTop) : 0,
            transcriptHeight: txScroll ? Math.round(txScroll.scrollHeight) : 0,
            transcriptClient: txScroll ? Math.round(txScroll.clientHeight) : 0
        },
        hit: {
            centerInDetail: !!(centerNode && centerNode.closest && centerNode.closest(".pane-detail")),
            center: hitStack(centerX, centerY), conn: hitStack(connX, connY)
        },
        tx: {
            belongsToOpen: !!state.openId && state.tx.id === state.openId,
            entries: (state.tx.entries || []).length,
            loading: !!state.tx.loading, error: !!state.tx.error
        },
        version: state.version || "",
        userAgent: navigator.userAgent
    };
}

/**
 * Where a report goes when somebody presses "Send to machine".
 *
 * The daemon's side is `diagnosticReportRoute` in
 * `internal/transport/http/diagnostics_report.go`.
 */
export const REPORT_ROUTE = "/v1/diagnostics/report";

type AnomalySample = Pick<LayoutSample, "ready" | "phone" | "hidden"> &
    Partial<Pick<LayoutSample, "header" | "app" | "hasOpen" | "view" | "detail" | "hit" |
        "panel" | "transcriptScroller" | "sessions" | "rows" | "list">>;

export function layoutAnomaly(sample: AnomalySample | null) {
    if (!sample || !sample.ready || !sample.phone || sample.hidden) return null;
    if (sample.header && sample.header.height >= 30 && sample.header.visibleArea > 0 &&
        sample.app && sample.app.height < 80) return "app_collapsed_below_header";
    if (sample.hasOpen && sample.view === "detail") {
        const detail = sample.detail;
        if (detail?.display === "none" || detail?.visibility === "hidden" || detail?.opacity === "0") {
            return "detail_hidden";
        }
        if (detail && detail.height < 100) return "detail_collapsed";
        if (!detail?.visibleArea) return "detail_offscreen";
        if (sample.hit && sample.hit.centerInDetail === false) return "detail_not_hit_testable";
        if (!sample.panel) {
            const scroller = sample.transcriptScroller;
            if (scroller?.display === "none" || scroller?.visibility === "hidden" ||
                scroller?.opacity === "0") return "transcript_scroller_hidden";
            if (scroller && scroller.height < 80) return "transcript_scroller_collapsed";
            if (!scroller?.visibleArea) return "transcript_scroller_offscreen";
        }
    }
    if (!sample.hasOpen && sample.view === "list" && (sample.sessions ?? 0) > 0 &&
        sample.rows && sample.rows.dom === 0) return "list_rows_missing";
    if (sample.app && sample.app.height >= 80 && !sample.list?.visibleArea && !sample.detail?.visibleArea) {
        return "both_panes_offscreen";
    }
    return null;
}

function readSaved(): SavedIncident[] {
    try {
        let value = localStorage.getItem(STORAGE_KEY);
        if (!value) return [];
        let parsed = JSON.parse(value);
        return Array.isArray(parsed) ? parsed.slice(0, INCIDENT_LIMIT) : [parsed];
    } catch (e) { return []; }
}

function readLastDetail(): unknown {
    try {
        let value = localStorage.getItem(DETAIL_KEY);
        return value ? JSON.parse(value) : null;
    } catch (e) { return null; }
}

function rememberDetail(sample: LayoutSample | null) {
    if (!sample || !sample.hasOpen || sample.view !== "detail") return;
    let signature = JSON.stringify({
        loading: sample.tx.loading, entries: sample.tx.entries,
        detail: sample.detail.visibleArea,
        scroller: sample.transcriptScroller.visibleArea,
        transcript: sample.transcript.visibleArea,
        head: sample.detailHead.visibleArea, composer: sample.composer.visibleArea,
        hit: sample.hit.centerInDetail,
        transform: sample.detail.transform, visibility: sample.detail.visibility
    });
    if (signature === lastDetailSignature) return;
    lastDetailSignature = signature;
    lastDetail = { sample: sample, trace: trace.slice() };
    try { localStorage.setItem(DETAIL_KEY, JSON.stringify(lastDetail)); } catch (e) { }
}

function save(kind: string, sample: LayoutSample | null, event?: unknown) {
    incidents.unshift({ kind, event: event || null, sample, trace: trace.slice() });
    incidents = incidents.slice(0, INCIDENT_LIMIT);
    try { localStorage.setItem(STORAGE_KEY, JSON.stringify(incidents)); } catch (e) { }
    drawDebug();
}

function shortLayout(sample: LayoutSample | null) {
    if (!sample) return {};
    return {
        reason: sample.reason, view: sample.view, open: sample.hasOpen,
        bodyH: sample.body.height, appH: sample.app.height,
        listArea: sample.list.visibleArea, detailArea: sample.detail.visibleArea,
        detailHeadArea: sample.detailHead.visibleArea,
        scrollerArea: sample.transcriptScroller.visibleArea,
        transcriptArea: sample.transcript.visibleArea, composerArea: sample.composer.visibleArea,
        detailVisibility: sample.detail.visibility, detailTransform: sample.detail.transform,
        detailPointerEvents: sample.detail.pointerEvents,
        vvh: sample.vvh.inlineHeight, vvt: sample.vvh.inlineTop,
        innerH: sample.viewport.innerHeight, visualH: sample.viewport.height,
        active: sample.active && (sample.active.id || sample.active.tag),
        rows: sample.rows, centerInDetail: sample.hit.centerInDetail,
        centerHit: sample.hit.center[0] || null, connHit: sample.hit.conn[0] || null
    };
}

function probe(reason: string) {
    if (!ready || document.hidden) return;
    let sample = stateSnapshot(reason);
    if (!sample) return;
    append("layout", shortLayout(sample));
    rememberDetail(sample);
    let kind = layoutAnomaly(sample);
    let now = clock();
    if (!kind) { pending = null; activeAnomaly = null; drawDebug(); return; }
    if (kind === activeAnomaly) return;
    if (!pending || pending.kind !== kind) {
        pending = { kind: kind, at: now };
        return;
    }
    if (now - pending.at >= 300) {
        save(kind, sample);
        activeAnomaly = kind;
        pending = null;
    }
}

/** Coalesce notes into one probe per interval, including a trailing probe after bursts. */
export const LAYOUT_PROBE_INTERVAL_MS = 1000;

/**
 * Whether any reader wants live probes. An incident is only ever phone-shaped — `layoutAnomaly`
 * answers null off a phone — and the panel is the one other place a live probe is read, so a
 * desk browser without the panel open measures nothing. The trace of notes is kept either way.
 */
function probesWanted() {
    if (debugPanel) return true;
    try {
        return !(window.matchMedia && !window.matchMedia("(max-width: 899px)").matches);
    } catch (e) { return true; }
}

function runProbe() {
    lastProbeAt = clock();
    probe(probeReason);
    // An anomaly has to be seen twice, 300 ms apart, before it is saved. With no further note to
    // bring a probe, the one that saw it asks for its own confirmation, still one interval later.
    if (pending && !probeFrame && probeTimer === null) {
        probeTimer = setTimeout(function () { probeTimer = null; runProbe(); },
            LAYOUT_PROBE_INTERVAL_MS);
    }
}

function schedule(reason: string) {
    if (!ready) return;
    probeReason = reason;
    // A hidden page is not diagnosed (see `probe`); coming back is itself a note and probes then.
    if (document.hidden || !probesWanted()) return;
    // One probe is already owed, and it runs after this note: it covers it.
    if (probeFrame || probeTimer !== null) return;
    let wait = lastProbeAt + LAYOUT_PROBE_INTERVAL_MS - clock();
    if (wait <= 0) {
        probeFrame = true;
        requestAnimationFrame(function () { probeFrame = false; runProbe(); });
        return;
    }
    probeTimer = setTimeout(function () { probeTimer = null; runProbe(); }, wait);
}

function errorText(value: unknown) {
    if (!value) return "unknown";
    if (typeof value === "string") return value.slice(0, 1000);
    const error = typeof value === "object" ? value as { stack?: unknown; message?: unknown } : null;
    return String(error?.stack || error?.message || value).slice(0, 4000);
}

function captureError(kind: string, value: unknown) {
    let event = { message: errorText(value) };
    append(kind, event);
    let sample = ready ? stateSnapshot(kind) : null;
    save(kind, sample, event);
}

function report() {
    return {
        completeness: completeness(),
        current: ready ? stateSnapshot("debug_report") : null,
        savedIncidents: incidents.slice(),
        lastDetail: lastDetail,
        currentTrace: trace.slice()
    };
}

function drawDebug() {
    if (!debugPanel) return;
    const { toggle, pre } = debugPanel;
    const saved = incidents[0];
    toggle.textContent =
        "LAYOUT DEBUG" + (saved ? " · " + saved.kind : "");
    if (!pre.hidden) pre.textContent = JSON.stringify(report(), null, 2);
}

function debugUI(force = false, reveal = false) {
    let params = new URLSearchParams(location.search);
    if (!force && params.get("debug") !== "layout") return;
    if (debugPanel) {
        if (reveal) {
            debugPanel.panel.hidden = false;
            debugPanel.pre.hidden = false;
            drawDebug();
        }
        return;
    }
    let box = document.createElement("aside");
    box.id = "layout-debug";
    box.style.cssText = "position:fixed;left:8px;bottom:8px;z-index:2147483647;" +
        "max-width:calc(100vw - 16px);font:11px/1.35 ui-monospace,monospace;color:#f3eee9;";
    let toggle = document.createElement("button");
    toggle.type = "button"; toggle.className = "layout-debug-toggle";
    toggle.style.cssText = "padding:7px 9px;border:1px solid #8d695b;border-radius:7px;" +
        "background:#211b1a;color:#f2b49e;font:inherit";
    let panel = document.createElement("section");
    panel.hidden = true;
    panel.style.cssText = "margin-top:6px;width:min(720px,calc(100vw - 16px));padding:8px;" +
        "border:1px solid #5a4b46;border-radius:8px;background:rgba(14,14,17,.97)";
    let actions = document.createElement("div");
    actions.style.cssText = "display:flex;gap:6px;margin-bottom:6px";
    function button(label: string, fn: () => void) {
        let b = document.createElement("button");
        b.type = "button"; b.textContent = label;
        b.style.cssText = "padding:6px;border:1px solid #4b4b54;border-radius:6px;" +
            "background:#202027;color:#ddd;font:inherit";
        b.addEventListener("click", fn); actions.appendChild(b); return b;
    }
    // **The answer, in words, on the screen.** A button that only changes colour tells somebody
    // holding a phone that *something* happened; what they need is the path, so they can read it
    // to whoever asked for it — and, when it failed, which refusal it was. Selectable, wrapping,
    // and never cleared by the next render.
    let said = document.createElement("div");
    said.className = "layout-debug-said";
    said.hidden = true;
    said.style.cssText = "margin-bottom:6px;white-space:pre-wrap;word-break:break-all;" +
        "-webkit-user-select:text;user-select:text;color:#e8ded6";
    function say(text: string) { said.hidden = false; said.textContent = text; }
    let pre = document.createElement("pre");
    pre.hidden = false;
    pre.style.cssText = "max-height:55vh;margin:0;overflow:auto;white-space:pre-wrap;word-break:break-word";
    toggle.addEventListener("click", function () {
        panel.hidden = !panel.hidden; pre.hidden = panel.hidden; drawDebug();
    });
    button("Capture now", function () {
        let sample = stateSnapshot("manual"); save("manual_capture", sample);
    });
    let copy = button("Copy report", function () {
        let text = JSON.stringify(report(), null, 2);
        if (!navigator.clipboard || !navigator.clipboard.writeText) {
            copy.textContent = "Clipboard unavailable"; return;
        }
        navigator.clipboard.writeText(text).then(function () {
            copy.textContent = "Copied";
        // refusal-ok: clipboard permission is decided by the browser and carries no machine refusal code.
        }, function () { copy.textContent = "Copy failed"; });
    });
    const send = button("Send to machine", () => {
        send.disabled = true;
        void sendReport(say).finally(() => { send.disabled = false; });
    });
    button("Clear saved", function () {
        incidents = []; lastDetail = null; lastDetailSignature = "";
        try {
            localStorage.removeItem(STORAGE_KEY); localStorage.removeItem(DETAIL_KEY);
        } catch (e) { }
        drawDebug();
    });
    panel.appendChild(actions); panel.appendChild(said); panel.appendChild(pre);
    box.appendChild(toggle); box.appendChild(panel);
    document.documentElement.appendChild(box);
    debugPanel = { toggle, panel, pre };
    if (reveal) { panel.hidden = false; pre.hidden = false; }
    drawDebug();
}

function receiptText(data: ReportReceipt) {
    return "Written to " + data.path + "\n" + data.bytes + " bytes on disk" +
        (data.previous ? "\nthe press before it: " + data.previous : "") +
        (data.completeness_stated ? "" : "\nthis build sent no completeness block");
}

async function sendReport(say: (text: string) => void) {
    const transport = typeof context?.transport === "function" ? context.transport() : null;
    if (transport?.trail && typeof transport.diagnosticsReport === "function") {
        say("Sending to the machine over Cloud…");
        try {
            const data = await transport.diagnosticsReport(report());
            say(data?.path ? receiptText(data) : "Refused: mac · bad_payload — the machine answered without a path");
        } catch (error) { // refusal-ok: the panel shows the wire refusal's layer, code, and command reference.
            const failure = error as CloudFailureLike | null;
            const named = refText(failure?.ref);
            say("Refused: " + (failure?.layer || "browser") + " · " +
                (failure?.code || "unexpected_error") + (named ? " · " + named : ""));
        }
        return;
    }
    say("Sending to this machine…");
    if (typeof fetch !== "function") {
        say("This browser has no fetch, so the report cannot be sent.");
        return;
    }
    try {
        const res = await fetch(REPORT_ROUTE, {
            method: "POST", credentials: "same-origin",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify(report())
        });
        const text = await res.text();
        let data: ReportReceipt | null = null;
        try { data = text ? JSON.parse(text) : null; } catch { /* a gateway may return HTML */ }
        if (res.ok && data?.path) { say(receiptText(data)); return; }
        say(data?.error ? "Refused: " + data.error.code + " — " + data.error.message
            : "Refused: http_" + res.status + " — " + (text || "no answer"));
    } catch (error) { // refusal-ok: HTTP refusals are shown above with their codes; fetch rejections carry a browser message.
        say("Could not reach this machine: " + ((error as Error | null)?.message || "no answer"));
    }
}

function observe(value: DiagnosticContext) {
    ["resize", "orientationchange", "pageshow", "popstate", "hashchange"].forEach(function (name) {
        window.addEventListener(name, function () { Diagnostics.note("window." + name); });
    });
    ["visibilitychange", "focusin", "focusout"].forEach(function (name) {
        document.addEventListener(name, function () { Diagnostics.note("document." + name); }, true);
    });
    document.addEventListener("click", function (event) {
        const target = event.target instanceof Element ? event.target : null;
        Diagnostics.note("document.click", {
            tag: target && target.tagName, id: target && target.id,
            row: !!(target && target.closest && target.closest(".row"))
        });
    }, true);
    if (typeof ResizeObserver === "function") {
        let ro = new ResizeObserver(function () { Diagnostics.note("resizeObserver"); });
        [document.body, value.elements.app, document.querySelector(".pane-list"),
         document.querySelector(".pane-detail")].forEach(function (el) { if (el) ro.observe(el); });
    }
    if (typeof MutationObserver === "function") {
        let mo = new MutationObserver(function (records) {
            Diagnostics.note("layoutMutation", { count: records.length });
        });
        [document.documentElement, document.body, value.elements.app,
         document.querySelector(".pane-list"), document.querySelector(".pane-detail")]
            .forEach(function (el) {
                if (el) mo.observe(el, { attributes: true,
                    attributeFilter: ["class", "style", "hidden", "data-view", "data-pane"] });
            });
    }
}

export const Diagnostics = {
    bind(value: DiagnosticContext) {
        if (installed) return;
        installed = true; context = value; incidents = readSaved();
        lastDetail = readLastDetail();
        window.addEventListener("error", function (event) {
            captureError("javascript_error", event.error || event.message);
        });
        window.addEventListener("unhandledrejection", function (event) {
            captureError("unhandled_rejection", event.reason);
        });
        observe(value); debugUI();
    },
    ready: function () { ready = true; append("boot.ready"); schedule("boot.ready"); },
    note(event: string, data?: unknown) { append(event, data); schedule(event); },
    completeness: completeness,
    capture(reason?: string) {
        let sample = stateSnapshot(reason || "manual"); save("manual_capture", sample); return sample;
    },
    /** Open the panel from Settings, including in stand-alone browsers with no address bar. */
    reveal: function () { debugUI(true, true); },
    report: report
};

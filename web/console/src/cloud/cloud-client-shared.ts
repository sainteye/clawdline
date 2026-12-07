// Promoted from web/console/src/legacy/js/net/cloud-client.js.
import { SESSION_INVENTORY_ID, SESSION_INVENTORY_LIMIT, boardReportSelection, channelSegment, decodedChannelSegment, sessionIdentity, sessionIdentityKey } from "../legacy/js/net/client.js"
import { base64Bytes, openEnvelope, parseEnvelopeChannel, sealEnvelope } from "../legacy/js/net/cloud-crypto.js"
import { T } from "../legacy/js/core/i18n.js"
import { placeInventory } from "../legacy/js/net/cloud-places.js"
import { ViewerRekey, validRekeyControl } from "./viewer-rekey.ts"
import { MachineKeyRing } from "./machine-key-ring.ts"
import { cloneMachineOfflineMap, ctlChannelMachine, isMachineOffline, pendingAckSequences, pendingMatchesChannel, rememberMachineOffline, takePendingSequence } from "./pending-requests.ts"
import { RELAY_SUBSCRIPTION_LIMIT, RESUBSCRIBE_LIMIT, SUBSCRIPTION_IDLE_MS, SubscriptionLeaseManager } from "./subscription-leases.ts"
import { classifyViewerError, viewerHealthBegin, viewerHealthFailed } from "../legacy/js/net/viewer-health-hook.js"
import { machinePresentation, machinePresentationForFleet } from "../legacy/js/session/selection.js"
import { CloudTrail, DIAGNOSTIC_REPORT_MAX_BYTES, RELAY_CTL_MAX_BYTES, asCloudFailure, cloudFailure, failureFromMac, failureFromRelay, closeCodeName, isFailureCode } from "../legacy/js/net/cloud-failure.js"
import { documentAnswer, documentListing, normalizeDocumentIdentity, normalizeDocumentLocator } from "../pages/documents/document-links.ts"
import { PAGE_TAB_ID, VIEWER_EVENTS_COMMAND, ViewerEventLog, pageContext } from "./viewer-events.ts"
import { envelopeMetadata, errorFields } from "./viewer-event-fields.ts"
export { SESSION_INVENTORY_ID, SESSION_INVENTORY_LIMIT, boardReportSelection, channelSegment, decodedChannelSegment, sessionIdentity, sessionIdentityKey, base64Bytes, openEnvelope, parseEnvelopeChannel, sealEnvelope, T, placeInventory, ViewerRekey, validRekeyControl, MachineKeyRing, cloneMachineOfflineMap, ctlChannelMachine, isMachineOffline, pendingAckSequences, pendingMatchesChannel, rememberMachineOffline, takePendingSequence, RELAY_SUBSCRIPTION_LIMIT, RESUBSCRIBE_LIMIT, SUBSCRIPTION_IDLE_MS, SubscriptionLeaseManager, classifyViewerError, viewerHealthBegin, viewerHealthFailed, machinePresentation, machinePresentationForFleet, CloudTrail, DIAGNOSTIC_REPORT_MAX_BYTES, RELAY_CTL_MAX_BYTES, asCloudFailure, cloudFailure, failureFromMac, failureFromRelay, closeCodeName, isFailureCode, documentAnswer, documentListing, normalizeDocumentIdentity, normalizeDocumentLocator, PAGE_TAB_ID, VIEWER_EVENTS_COMMAND, ViewerEventLog, pageContext, envelopeMetadata, errorFields }


export const textDecoder = new TextDecoder();
export const textEncoder = new TextEncoder();

/**
 * The one spelling of a pending read's key. Both ends of a read compute it — the caller that
 * registers a waiter and the envelope that settles it — and a key computed twice is a key that
 * can be computed differently twice: the first draft of this used a space on one side and a NUL
 * on the other, and every read hung with its answer already decrypted and in hand.
 *
 * `sessionIdentityKey` already ends in a NUL-joined identity, so a second NUL cannot collide with
 * a machine or session name, both of which may contain anything else.
 */
export function readKey(identity?: any, read?: any) {
    return sessionIdentityKey(identity) + "\u0000" + read;
}

/** How long a read may go unanswered before it is an answer of its own. */
export const READ_TIMEOUT_MS = 60000;
export const VOICE_TIMEOUT_MS = 6 * 60 * 1000;
export const MACHINE_INVENTORY_FRESH_MS = 5 * 60 * 1000;
// Relay realignment is channel-by-channel and has no end marker. Keep the fleet surface honest
// for one bounded window after authentication: rows already recovered are usable, while the UI
// still says that other machines may be arriving.
export const MACHINE_INVENTORY_SYNC_MS = 60 * 1000;
export const MACHINE_DESCRIPTOR_CACHE = "clawdline.machine-descriptors.v1:";
// Which Mac this browser chose to transcribe its dictation (`voiceHost`). A preference kept per
// browser and per account, never a routing authority of its own.
export const VOICE_HOST_CHOICE = "clawdline.voice-host.v1:";

/**
 * The browser commands an enrolled Linux executor answers, and it answers nothing else:
 * `LinuxDurableCloudRuntime.swift` adapts exactly these five. A newer executor refuses any other
 * word as `unknown_command`; one already deployed drops it without a reply, which is why this list
 * decides before anything is sent rather than after a timeout. A descriptor that advertises its
 * own `commands` is taken at its word instead.
 */
export const LINUX_BROWSER_COMMANDS = Object.freeze(["places", "screen", "send", "start", "transcript"]);

/** Commands a Mac takes only once it has shown `cloud_status.v >= 1` (§11.4). */
export const STATUS_GATED_COMMANDS = Object.freeze(["cloud.status", "diagnostics.report", VIEWER_EVENTS_COMMAND]);

/**
 * Commands every platform this page knows implements: a Mac answers every browser command, and a
 * Linux executor answers `LINUX_BROWSER_COMMANDS`. A machine whose descriptor has not arrived is
 * one of the two, so for these words it is not unknown — it answers. Today that is `places` and
 * `start`.
 */
export const UNIVERSAL_COMMANDS = Object.freeze(["places", "start"]);

/** The refusal for a machine this browser is not paired with, said the same wherever it is raised. */
export const MACHINE_PAIRING_REQUIRED_MESSAGE = "This browser is not paired with the selected machine. "
    + "Start the Pair a Browser flow on that machine, then try again.";

/** Refusals that mean "this machine cannot have the feature", which a fan-out read drops. */
export const UNSUPPORTED_CODES = Object.freeze(["unknown_command", "cloud_machine_unsupported"]);

/** The agent or shell a read is about, as the string the Mac will echo back inside `read`. */
export function readSubject(value?: any) {
    return value === undefined || value === null ? "" : String(value);
}

/**
 * The refusal for an agent or shell read with no id, raised here rather than at the Mac.
 *
 * It is the Mac's own word because it is the Mac's own rule — an empty id is `malformed_read`
 * in `serveRead` — but the Mac cannot be the one to say it: a read refused before it is parsed
 * publishes nothing, having neither an answer nor a name to publish it under, so a request this
 * client already knows is malformed would leave, be dropped in silence, and end sixty seconds
 * later as `cloud_read_timeout`. Refusing it here spends no envelope sequence and gives a page
 * branching on that word no reason to care which end noticed.
 */
export function missingSubject(what?: any) {
    return cloudError("malformed_read", "this read names no " + what);
}

/** The transcript window the direct path asks for, so both transports show the same tail. */
export const TRANSCRIPT_LIMIT = 200;

/**
 * Asking a machine for its current Session rows (`docs/cloud.md`, *A page that reconnects asks for
 * the rows*). The relay replays each channel's last envelope from memory, that memory dies with its
 * object, and a Mac publishes a row only when something in it changed — so a page that connects
 * without an unbroken socket before it asks every machine that lists this word in its `features`,
 * once per client, and shows that machine as waiting rather than empty until the rows are in.
 */
export const SESSION_SNAPSHOT_COMMAND = "sessions.snapshot";
/** A first recovery may bypass one restatement window, only on a machine that advertises it. */
export const SESSION_SNAPSHOT_INITIAL_COMMAND = "sessions.snapshot.initial";
/** The word a Mac lists when it can answer for one audience of one Project, paged. */
export const BOARD_ITEMS_READ = "board.items";
/**
 * The relay replays what it still holds right after `ready`. A client lets that replay land before
 * deciding: a machine whose inventory and every listed row arrived on this socket, and whose `orch/`
 * snapshot this page holds, is current and is not asked. `orchestrator` is added only when the page
 * holds no `orch/` snapshot of that machine at all — a page back from the background keeps the one it
 * had — because the relay fans that snapshot, often hundreds of kilobytes, out to every viewer on the
 * account, and the Mac re-sends it at most once a minute (`orchestratorResendFloorMilliseconds`).
 */
export const SESSION_SNAPSHOT_SETTLE_MS = 750;
export const SESSION_SNAPSHOT_TIMEOUT_MS = 20000;
/** A retryable failure is asked once more after this long; after that the page says what failed. */
export const SESSION_SNAPSHOT_RETRY_MS = 5000;
export const SESSION_SNAPSHOT_ATTEMPTS = 2;
/** The rows an answer names are sent before it, but may still be behind it on this socket. */
export const SESSION_SNAPSHOT_ROWS_GRACE_MS = 3000;
/** Rows an answer named that have not arrived by the grace: the attempt failed, and says so. */
export const SESSION_ROWS_MISSING = "cloud_sessions_incomplete";
/**
 * A device that may not publish on `ctl/` cannot ask. A Mac that lists `sessions.snapshot` also sends
 * every row and its inventory again once per three minutes (`CloudAppBridge`'s refresh pass), so such
 * a device waits for that pass instead: the machine is shown as sending until this socket has heard
 * its inventory and every row it lists, and past this bound — the interval, a scan, and slack — the
 * wait has failed as `cloud_sessions_incomplete`.
 */
export const SESSION_REFRESH_WAIT_MS = 4 * 60 * 1000;

/** An agent's window: the same number for the same reason — `live.js` asks for `?limit=200`. */
export const AGENT_LIMIT = 200;

/**
 * How much of a background command's tail to take.
 *
 * The direct path sends no `bytes` at all and lets the route's own default stand. That is not
 * something this path can copy by omission: the Mac checks a read's key set exactly, so a field
 * left out is a malformed read rather than a default. The default is therefore written down here
 * — 64 KiB, which is what the shell panel already renders on the tunnel, and three orders of
 * magnitude inside a single envelope.
 */
export const SHELL_BYTES = 64 * 1024;

/**
 * How many pictures may be in the air at once.
 *
 * A transcript holds up to six images per message across a two-hundred-message window, and the
 * renderer connects every fresh tile in one pass — so without a cap, opening a session with forty
 * screenshots in it asks for forty envelopes at once. Each one is the PNG plus a third for base64
 * plus the frame around it, so forty one-megabyte pictures is something like a hundred and sixty
 * megabytes of strings alive together in a phone browser, for a screenful of pictures of which
 * two are on screen.
 *
 * Three is the number a browser would have chosen for us on the direct path: same-origin `<img>`
 * requests queue behind a per-host connection limit of six, and half of that is the right side of
 * it to be on when each request is a megabyte rather than a header. Nothing is refused here and
 * nothing needs saying in the interface — the fourth picture waits, it does not fail.
 */
export const IMAGE_READS_IN_FLIGHT = 3;
export const MACHINE_REPLY_SESSION = "__clawdline_machine__";

/**
 * How many pictures stay in memory once read, and how big they may be together. A transcript is
 * drawn again for many reasons — a new message, a reopened session — and each draw used to read
 * every picture in it again: 137 KB, five and six times a day for the same id, on a phone.
 */
export const IMAGE_CACHE_MAX_ENTRIES = 64;
export const IMAGE_CACHE_MAX_BYTES = 32 * 1024 * 1024;
export const IMAGE_CACHE_MAX_ENTRY_BYTES = 8 * 1024 * 1024;

/**
 * The relay's per-connection subscription ceiling (`MAX_SUBSCRIPTIONS` in the relay's
 * `lib/routing.ts`). A subscribe that would pass it is refused whole, so the channels a page no
 * longer reads have to be let go before it is reached; and a `t/` channel held with nobody reading
 * it still receives every other device's answers on it.
 */
// Subscription bounds live in cloud/subscription-leases.ts.

/**
 * How long a command that waits only for the relay's word waits for it. The relay answers every
 * publish with `ack` or `publish_error` in the same turn (`account-do.ts`), so this is a bound on
 * a socket that has stopped talking, not a guess at latency; at the bound the command resolves as
 * it always did, having been written to the socket.
 */
export const ACK_TIMEOUT_MS = 10000;

/** How long a timed-out read waits for the Mac's `cloud.status` before it says only "no answer". */
export const STATUS_PROBE_TIMEOUT_MS = 10000;

/**
 * This page's name among other tabs of the same device (§6.3). One per page load, not per
 * client: a token renewal replaces the client inside the same tab, and that is not a second tab.
 */
export const TAB_ID = PAGE_TAB_ID;

export function requestID() {
    if (globalThis.crypto && typeof globalThis.crypto.randomUUID === "function") {
        return globalThis.crypto.randomUUID();
    }
    // Only old browsers reach this branch. Random bytes, not a counter: two tabs share one Mac
    // answer channel and a reload must not make one tab accept the other's answer.
    var bytes = new Uint8Array(16);
    globalThis.crypto.getRandomValues(bytes);
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    var hex = Array.from(bytes, function (byte) { return byte.toString(16).padStart(2, "0"); }).join("");
    return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16),
        hex.slice(16, 20), hex.slice(20)].join("-");
}

export function cloudPlaceID(machine?: any, place?: any) {
    return "cloud." + bytesToBase64(textEncoder.encode(JSON.stringify([machine, place])))
        .replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

/**
 * The bytes of one picture, checked before anything renders them.
 *
 * `media_type` is pinned to the store's two output formats rather than trusted: screenshots
 * stay PNG and opaque photographs stay JPEG. A blob URL built from any payload claim would be
 * a second, quieter place to decide what a document is. `byte_count` is checked against the
 * bytes it counts because a truncated answer renders as the broken-image icon this path removes.
 */
export function imageAnswerBytes(id?: any, body?: any) {
    if (!body || typeof body !== "object" || Array.isArray(body) || body.id !== id ||
        (body.media_type !== "image/png" && body.media_type !== "image/jpeg") ||
        typeof body.data !== "string" || !body.data) {
        throw cloudError("bad_payload", "the image answer is not this image");
    }
    var bytes;
    try { bytes = base64Bytes(body.data, "image data"); }
    catch (e: any) { throw cloudError("bad_payload", "the image answer is not base64"); }
    if (!bytes.length ||
        (Number.isSafeInteger(body.byte_count) && body.byte_count !== bytes.length)) {
        throw cloudError("bad_payload", "the image answer does not carry the bytes it counts");
    }
    return { id: id, media_type: body.media_type, bytes: bytes };
}

/** A refusal this page makes itself: `layer: "browser"`, and a code a page can name. */
export function cloudError(code?: any, message?: any) {
    return cloudFailure(code, message);
}

/** Attach proof for this attempt without marking a shared connection failure. */
export function actionNotSent(error?: any) {
    var failure = asCloudFailure(error);
    var attempt = Object.create(Object.getPrototypeOf(failure), Object.getOwnPropertyDescriptors(failure));
    return Object.defineProperty(attempt, "clawdline_delivery", { value: "not_sent", configurable: true });
}

/**
 * The shape a read's answer takes on `t/<machine>/<session>`, or null if this is not one.
 *
 * `read` names which of the two it answers, because both ride one channel: the channel prefix is
 * the only part of an envelope the relay reads, so a second prefix would need a relay change and
 * a payload field needs nothing. `body` on success, `error` on a refusal — and a refusal really
 * does come back, which is the difference between a phone that can say "no session named that"
 * and one that shows a skeleton until somebody closes the tab.
 */
export function readAnswer(payload?: any) {
    if (!payload || typeof payload !== "object" || Array.isArray(payload)) return null;
    if (typeof payload.read !== "string" || !payload.read) return null;
    var error = payload.error;
    if (error && typeof error === "object" && !Array.isArray(error)) {
        // Preserve the authenticated Mac's typed refusal: its layer, the sequence it answers,
        // the status a caller branches on before releasing a retry intent, and the `detail`
        // fields §11.6 allows for that code — which used to be dropped here, so Cloud could not
        // tell `no_model` from `no_binary` or put `{app}` into a sentence (B6).
        return { read: payload.read, body: null, error: failureFromMac(error, payload.status, null) };
    }
    return { read: payload.read, body: payload.body === undefined ? null : payload.body,
        error: null };
}

/** The command words a descriptor advertises, bounded, or null when it advertises none. */
export function descriptorCommands(value?: any) {
    if (!Array.isArray(value)) return null;
    return value.slice(0, 64).filter(function (word) {
        return typeof word === "string" && word.length > 0 && word.length <= 64;
    });
}

/** A descriptor's advertised command set as one comparable value — sorted, without repeats — or null. */
export function descriptorCommandsKey(descriptor?: any) {
    var commands = descriptor && descriptorCommands(descriptor.commands);
    if (!commands) return null;
    return JSON.stringify(Array.from(new Set(commands)).sort());
}

/**
 * Whether an `orch/` payload is a `cloud_status` notice rather than a snapshot: an object holding
 * that key and nothing else. A Mac sends one only before it has handed over any snapshot
 * (docs/cloud.md); once it has one, every notice is that snapshot with the digest in it. A
 * status-only payload never carries the task list, the schedules or the descriptor, so it is no
 * evidence that any of them is gone. Every snapshot carries at least `at` beside it.
 */
export function statusOnlyOrchestrator(payload?: any) {
    if (!payload || typeof payload !== "object" || Array.isArray(payload)) return false;
    var keys = Object.keys(payload);
    return keys.length === 1 && keys[0] === "cloud_status";
}

/** Whether an `orch/` snapshot carries a machine descriptor of its own (not a remembered one). */
export function liveDescriptor(snapshot?: any) {
    return !!(snapshot && snapshot.machine && typeof snapshot.machine === "object" && !Array.isArray(snapshot.machine));
}

/** A descriptor's platform as the fleet presentation spells it: trimmed, lowercase, or "". */
export function descriptorPlatform(descriptor?: any) {
    return descriptor && typeof descriptor.platform === "string" ? descriptor.platform.trim().toLowerCase() : "";
}

/** `read:<id>` for `action:<id>` and the reverse, on the machine reply channel only; else null. */
export function siblingRequestName(session?: any, read?: any) {
    if (session !== MACHINE_REPLY_SESSION) return null;
    var match = /^(read|action):(.+)$/.exec(read);
    return match ? (match[1] === "read" ? "action:" : "read:") + match[2] : null;
}

export function socketURL(input?: any) {
    var base = typeof location !== "undefined" ? location.href : undefined;
    var url = new URL(input, base);
    if (!/\/v1\/connect\/?$/.test(url.pathname)) {
        url.pathname = url.pathname.replace(/\/$/, "") + "/v1/connect";
    }
    url.searchParams.set("role", "viewer");
    if (url.protocol === "https:") url.protocol = "wss:";
    if (url.protocol === "http:") url.protocol = "ws:";
    if (url.protocol !== "wss:" && url.protocol !== "ws:") {
        throw new TypeError("the relay URL must be http(s) or ws(s)");
    }
    return url.toString();
}

/**
 * The browser viewer transport.  Reads are on by construction; writes require
 * `allowWrites: true` as well as both device and master keys.
 *
 * **A method a page awaits answers every failure as a rejected promise, never as a throw.** The
 * page writes `api.x(…).then(ok).catch(say)` and puts its in-flight flag down in that settle; a
 * synchronous throw skips both. On the start sheet it left "Starting…" on a row, every other row
 * shut and Close dead until the page was reloaded. `Tests/web-start-sheet-failures.mjs` finds
 * these methods by enumeration and calls each one with inputs that fail.
 */
/**
 * The machines whose `orch/` envelope a client opened; a client built before
 * that set existed has only its snapshot map, every entry of which was one.
 */
export function receivedOrchestrators(client?: any) {
    if (client.orchestratorReceived instanceof Set) return Array.from(client.orchestratorReceived);
    return Array.from(client.orchestratorSnapshots ? client.orchestratorSnapshots.keys() : []);
}

/** A notice row this client can act on: a sender, a sequence, a code (§11.2). */
export function isNotice(entry?: any) {
    return !!entry && typeof entry === "object" && typeof entry.sender === "string" &&
        Number.isSafeInteger(entry.seq) && isFailureCode(entry.code);
}

/** The fields of a notice row the status sheet may show; nothing else crosses. */
export function noticeRow(entry?: any) {
    return {
        at_ms: Number.isFinite(entry.at_ms) ? entry.at_ms : null,
        sender: entry.sender.slice(0, 128), seq: entry.seq,
        request: typeof entry.request === "string" ? entry.request.slice(0, 64) : null,
        layer: isFailureCode(entry.layer) ? entry.layer : null,
        code: entry.code,
        key_id: typeof entry.key_id === "string" ? entry.key_id.slice(0, 64) : null,
        expected_key_id: typeof entry.expected_key_id === "string" ? entry.expected_key_id.slice(0, 64) : null,
        highest_seq: Number.isSafeInteger(entry.highest_seq) ? entry.highest_seq : null
    };
}

/** `map[key] = value` as the newest entry, dropping the oldest past `limit`. */
export function boundedSet(map?: any, key?: any, value?: any, limit?: any) {
    map.delete(key);
    map.set(key, value);
    while (map.size > limit) map.delete(map.keys().next().value);
}

export function countTable(value?: any) {
    var counts: any = {};
    if (!value || typeof value !== "object" || Array.isArray(value)) return counts;
    Object.keys(value).slice(0, 32).forEach(function (code) {
        if (isFailureCode(code) && Number.isSafeInteger(value[code]) && value[code] >= 0) {
            counts[code] = value[code];
        }
    });
    return counts;
}

export function bytesToBase64(value?: any) {
    var bytes = value instanceof Uint8Array ? value : new Uint8Array(value);
    var binary = "";
    for (var i = 0; i < bytes.length; i += 1) binary += String.fromCharCode(bytes[i]);
    return btoa(binary);
}

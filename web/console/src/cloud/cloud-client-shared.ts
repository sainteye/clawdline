import { SESSION_INVENTORY_ID, SESSION_INVENTORY_LIMIT, boardReportSelection, channelSegment, decodedChannelSegment, sessionIdentity, sessionIdentityKey } from "./client-identity.ts"
import { base64Bytes, bytesBase64, openEnvelope, parseEnvelopeChannel, sealEnvelope } from "./crypto.ts"
import { T } from "../legacy/js/core/i18n.js"
import { placeInventory } from "./cloud-places.ts"
import { ViewerRekey, validRekeyControl } from "./viewer-rekey.ts"
import { MachineKeyRing } from "./machine-key-ring.ts"
import { cloneMachineOfflineMap, ctlChannelMachine, isMachineOffline, pendingAckSequences, pendingMatchesChannel, rememberMachineOffline, takePendingSequence } from "./pending-requests.ts"
import { RELAY_SUBSCRIPTION_LIMIT, RESUBSCRIBE_LIMIT, SUBSCRIPTION_IDLE_MS, SubscriptionLeaseManager } from "./subscription-leases.ts"
import { classifyViewerError, viewerHealthBegin, viewerHealthFailed } from "./viewer-health-hook.ts"
import { machinePresentation, machinePresentationForFleet } from "../legacy/js/session/selection.js"
import { CloudTrail, DIAGNOSTIC_REPORT_MAX_BYTES, RELAY_CTL_MAX_BYTES, asCloudFailure, cloudFailure, failureFromMac, failureFromRelay, closeCodeName, isFailureCode } from "./cloud-failure.ts"
import { documentAnswer, documentListing, normalizeDocumentIdentity, normalizeDocumentLocator } from "../pages/documents/document-links.ts"
import { PAGE_TAB_ID, VIEWER_EVENTS_COMMAND, ViewerEventLog, pageContext } from "./viewer-events.ts"
import { envelopeMetadata, errorFields } from "./viewer-event-fields.ts"
export { SESSION_INVENTORY_ID, SESSION_INVENTORY_LIMIT, boardReportSelection, channelSegment, decodedChannelSegment, sessionIdentity, sessionIdentityKey, base64Bytes, openEnvelope, parseEnvelopeChannel, sealEnvelope, T, placeInventory, ViewerRekey, validRekeyControl, MachineKeyRing, cloneMachineOfflineMap, ctlChannelMachine, isMachineOffline, pendingAckSequences, pendingMatchesChannel, rememberMachineOffline, takePendingSequence, RELAY_SUBSCRIPTION_LIMIT, RESUBSCRIBE_LIMIT, SUBSCRIPTION_IDLE_MS, SubscriptionLeaseManager, classifyViewerError, viewerHealthBegin, viewerHealthFailed, machinePresentation, machinePresentationForFleet, CloudTrail, DIAGNOSTIC_REPORT_MAX_BYTES, RELAY_CTL_MAX_BYTES, asCloudFailure, cloudFailure, failureFromMac, failureFromRelay, closeCodeName, isFailureCode, documentAnswer, documentListing, normalizeDocumentIdentity, normalizeDocumentLocator, PAGE_TAB_ID, VIEWER_EVENTS_COMMAND, ViewerEventLog, pageContext, envelopeMetadata, errorFields }

export const textDecoder = new TextDecoder();
export const textEncoder = new TextEncoder();

// Use the same identity and reply-name key for waiter registration and settlement.
export function readKey(identity?: any, read?: any) {
    return sessionIdentityKey(identity) + "\u0000" + read;
}

export const READ_TIMEOUT_MS = 60000;
export const VOICE_TIMEOUT_MS = 6 * 60 * 1000;
export const MACHINE_INVENTORY_FRESH_MS = 5 * 60 * 1000;
// Give the relay a bounded window to realign before showing a complete fleet.
export const MACHINE_INVENTORY_SYNC_MS = 60 * 1000;
export const MACHINE_DESCRIPTOR_CACHE = "clawdline.machine-descriptors.v1:";
export const VOICE_HOST_CHOICE = "clawdline.voice-host.v1:";

// Legacy executor capability floor, used until an authenticated descriptor advertises more.
export const LINUX_BROWSER_COMMANDS = Object.freeze(["places", "screen", "send", "start", "transcript"]);

/** Commands a Mac takes only once it has shown `cloud_status.v >= 1` (§11.4). */
export const STATUS_GATED_COMMANDS = Object.freeze(["cloud.status", "diagnostics.report", VIEWER_EVENTS_COMMAND]);

// Older Macs without a command list support the common viewer commands.
export const UNIVERSAL_COMMANDS = Object.freeze(["places", "start"]);

export const MACHINE_PAIRING_REQUIRED_MESSAGE = "This browser is not paired with the selected machine. "
    + "Start the Pair a Browser flow on that machine, then try again.";

export const UNSUPPORTED_CODES = Object.freeze(["unknown_command", "cloud_machine_unsupported"]);

export function readSubject(value?: any) {
    return value === undefined || value === null ? "" : String(value);
}

export function missingSubject(what?: any) {
    return cloudError("malformed_read", "this read names no " + what);
}

export const TRANSCRIPT_LIMIT = 200;

// Session recovery is bounded and only asks machines that advertise sessions.snapshot.
export const SESSION_SNAPSHOT_COMMAND = "sessions.snapshot";
/** A first recovery may bypass one restatement window, only on a machine that advertises it. */
export const SESSION_SNAPSHOT_INITIAL_COMMAND = "sessions.snapshot.initial";
export const BOARD_ITEMS_READ = "board.items";
// Give retained rows time to realign before asking for a machine's inventory.
export const SESSION_SNAPSHOT_SETTLE_MS = 750;
export const SESSION_SNAPSHOT_TIMEOUT_MS = 20000;
/** A retryable failure is asked once more after this long; after that the page says what failed. */
export const SESSION_SNAPSHOT_RETRY_MS = 5000;
export const SESSION_SNAPSHOT_ATTEMPTS = 2;
/** The rows an answer names are sent before it, but may still be behind it on this socket. */
export const SESSION_SNAPSHOT_ROWS_GRACE_MS = 3000;
export const SESSION_ROWS_MISSING = "cloud_sessions_incomplete";
export const SESSION_REFRESH_WAIT_MS = 4 * 60 * 1000;

export const AGENT_LIMIT = 200;

export const SHELL_BYTES = 64 * 1024;

// Limit concurrent image decrypts so large artifacts cannot starve foreground replies.
export const IMAGE_READS_IN_FLIGHT = 3;
export const MACHINE_REPLY_SESSION = "__clawdline_machine__";

// The image cache is bounded by entries, total bytes and bytes per artifact.
export const IMAGE_CACHE_MAX_ENTRIES = 64;
export const IMAGE_CACHE_MAX_BYTES = 32 * 1024 * 1024;
export const IMAGE_CACHE_MAX_ENTRY_BYTES = 8 * 1024 * 1024;

// An ACK-only write without a receipt resolves with pending delivery after this window.
export const ACK_TIMEOUT_MS = 10000;

/** How long a timed-out read waits for the Mac's `cloud.status` before it says only "no answer". */
export const STATUS_PROBE_TIMEOUT_MS = 10000;

// Tab identity is per page load and survives token renewal.
export const TAB_ID = PAGE_TAB_ID;

export function requestID() {
    if (globalThis.crypto && typeof globalThis.crypto.randomUUID === "function") {
        return globalThis.crypto.randomUUID();
    }
    // Generate random request IDs even on browsers without randomUUID.
    const bytes = new Uint8Array(16);
    globalThis.crypto.getRandomValues(bytes);
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, "0")).join("");
    return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16),
        hex.slice(16, 20), hex.slice(20)].join("-");
}

export function cloudPlaceID(machine?: any, place?: any) {
    return "cloud." + bytesToBase64(textEncoder.encode(JSON.stringify([machine, place])))
        .replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

// Validate image identity, media type and declared length before rendering.
export function imageAnswerBytes(id?: any, body?: any) {
    if (!body || typeof body !== "object" || Array.isArray(body) || body.id !== id ||
        (body.media_type !== "image/png" && body.media_type !== "image/jpeg") ||
        typeof body.data !== "string" || !body.data) {
        throw cloudError("bad_payload", "the image answer is not this image");
    }
    let bytes;
    try { bytes = base64Bytes(body.data, "image data"); }
    catch (e: any) { throw cloudError("bad_payload", "the image answer is not base64"); }
    if (!bytes.length ||
        (Number.isSafeInteger(body.byte_count) && body.byte_count !== bytes.length)) {
        throw cloudError("bad_payload", "the image answer does not carry the bytes it counts");
    }
    return { id, media_type: body.media_type, bytes };
}

/** A refusal this page makes itself: `layer: "browser"`, and a code a page can name. */
export function cloudError(code?: any, message?: any) {
    return cloudFailure(code, message);
}

/** Attach proof for this attempt without marking a shared connection failure. */
export function actionNotSent(error?: any) {
    const failure = asCloudFailure(error);
    const attempt = Object.create(Object.getPrototypeOf(failure), Object.getOwnPropertyDescriptors(failure));
    return Object.defineProperty(attempt, "clawdline_delivery", { value: "not_sent", configurable: true });
}

// Only named read replies may settle a waiter; preserve authenticated daemon refusals.
export function readAnswer(payload?: any) {
    if (!payload || typeof payload !== "object" || Array.isArray(payload)) return null;
    if (typeof payload.read !== "string" || !payload.read) return null;
    const error = payload.error;
    if (error && typeof error === "object" && !Array.isArray(error)) {
        return { read: payload.read, body: null, error: failureFromMac(error, payload.status, null) };
    }
    return { read: payload.read, body: payload.body === undefined ? null : payload.body,
        error: null };
}

export function descriptorCommands(value?: any) {
    if (!Array.isArray(value)) return null;
    return value.slice(0, 64).filter(word => typeof word === "string" && word.length > 0 && word.length <= 64);
}

export function descriptorCommandsKey(descriptor?: any) {
    const commands = descriptor && descriptorCommands(descriptor.commands);
    if (!commands) return null;
    return JSON.stringify(Array.from(new Set(commands)).sort());
}

// A digest-only orch/ envelope must leave held fields intact.
export function statusOnlyOrchestrator(payload?: any) {
    if (!payload || typeof payload !== "object" || Array.isArray(payload)) return false;
    const keys = Object.keys(payload);
    return keys.length === 1 && keys[0] === "cloud_status";
}

export function liveDescriptor(snapshot?: any) {
    return !!(snapshot && snapshot.machine && typeof snapshot.machine === "object" && !Array.isArray(snapshot.machine));
}

export function descriptorPlatform(descriptor?: any) {
    return descriptor && typeof descriptor.platform === "string" ? descriptor.platform.trim().toLowerCase() : "";
}

/** `read:<id>` for `action:<id>` and the reverse, on the machine reply channel only; else null. */
export function siblingRequestName(session?: any, read?: any) {
    if (session !== MACHINE_REPLY_SESSION) return null;
    const match = /^(read|action):(.+)$/.exec(read);
    return match ? (match[1] === "read" ? "action:" : "read:") + match[2] : null;
}

export function socketURL(input?: any) {
    const base = typeof location !== "undefined" ? location.href : undefined;
    const url = new URL(input, base);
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

// Older clients without orchestratorReceived held only authenticated orch/ snapshots in the map.
export function receivedOrchestrators(client?: any) {
    if (client.orchestratorReceived instanceof Set) return Array.from(client.orchestratorReceived);
    return Array.from(client.orchestratorSnapshots ? client.orchestratorSnapshots.keys() : []);
}

/** A notice row this client can act on: a sender, a sequence, a code (§11.2). */
export function isNotice(entry?: any) {
    return !!entry && typeof entry === "object" && typeof entry.sender === "string" &&
        Number.isSafeInteger(entry.seq) && isFailureCode(entry.code);
}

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
    const counts: any = {};
    if (!value || typeof value !== "object" || Array.isArray(value)) return counts;
    Object.keys(value).slice(0, 32).forEach(code => {
        if (isFailureCode(code) && Number.isSafeInteger(value[code]) && value[code] >= 0) {
            counts[code] = value[code];
        }
    });
    return counts;
}

export function bytesToBase64(value?: any) {
    return bytesBase64(value instanceof Uint8Array ? value : new Uint8Array(value));
}

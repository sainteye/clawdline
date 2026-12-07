import { parseEnvelopeChannel } from "./crypto.ts";
import { isFailureCode } from "./failure-code.ts";

const MAX_FIELDS = 48;
const MAX_STRING = 512;
const MAX_LIST = 16;
const MAX_LIST_STRING = 128;
const FORBIDDEN_FIELDS = new Set([
    "nonce", "ct", "sig", "plaintext", "clear", "token", "device_token", "cookie", "cookies",
    "secret", "master_secret", "key_bytes", "private_key", "title", "text", "transcript"
]);
const textEncoder = new TextEncoder();

type DiagnosticValue = string | number | boolean | null | (string | number)[];
export type DiagnosticData = Record<string, DiagnosticValue>;

export function isSafeInteger(value: unknown): value is number {
    return Number.isSafeInteger(value);
}

/** UTF-8 bytes, which is what the Mac counts; `String.length` is UTF-16 code units. */
export function utf8Bytes(text: unknown) {
    return textEncoder.encode(String(text)).length;
}

/**
 * At most `limit` code units, never ending inside a surrogate pair, with any lone surrogate
 * replaced by U+FFFD. `JSON.stringify` writes a lone surrogate as an escape the Mac's
 * `JSONSerialization` refuses to parse, which would make a whole batch malformed.
 */
export function boundedText(value: string, limit: number): string;
export function boundedText(value: unknown, limit: number): string | null;
export function boundedText(value: unknown, limit: number): string | null {
    if (typeof value !== "string") return null;
    let text = value.length > limit ? value.slice(0, limit) : value;
    const last = text.charCodeAt(text.length - 1);
    if (text.length && last >= 0xd800 && last <= 0xdbff) text = text.slice(0, -1);
    let out = "";
    let start = 0;
    for (let i = 0; i < text.length; i += 1) {
        const unit = text.charCodeAt(i);
        if (unit < 0xd800 || unit > 0xdfff) continue;
        const next = i + 1 < text.length ? text.charCodeAt(i + 1) : 0;
        if (unit <= 0xdbff && next >= 0xdc00 && next <= 0xdfff) { i += 1; continue; }
        out += text.slice(start, i) + "\uFFFD";
        start = i + 1;
    }
    return start === 0 ? text : out + text.slice(start);
}

/**
 * The only exception words a row may carry: sentences this code base writes with fixed wording on
 * the receive, frame and door paths. An engine fills its own messages from the values involved —
 * V8's "Cannot create property 'x' on string 'Fix login bug'", WebKit's "JSON Parse error:
 * Unexpected identifier "Fix"" — and a Mac or relay refusal carries a server's words, so matching
 * is exact and anything else keeps only its name and a class. A sentence added to the code and
 * not here is withheld, which loses a clue and never leaks one.
 */
const OWN_ERROR_MESSAGES = Object.freeze([
    // crypto.ts
    "WebCrypto is unavailable", "IndexedDB is unavailable", "could not open key store",
    "nonce is not canonical base64", "ct is not canonical base64", "sig is not canonical base64",
    "value is not canonical base64", "expected bytes or canonical base64",
    "ch is empty or too long", "the wh/ channel is reserved", "ch has an unusable segment",
    "unknown or malformed channel", "envelope must be an object",
    "envelope fields do not match protocol v1", "unsupported envelope version", "bad seq", "bad ts",
    "class does not match channel", "bad key_id", "bad sender", "bad nonce length",
    "empty ciphertext", "bad signature length", "the account master secret must be 32 bytes",
    "an Ed25519 public key must be 32 bytes", "bad envelope signature",
    "only non-extractable CryptoKeys are stored", "bad pairing key id", "bad pairing machine binding",
    "pairing binding storage name is missing", "bad stored pairing key id",
    // cloud-client.js: frames
    "the relay sent a binary frame", "the relay sent non-JSON", "the relay frame is not an object",
    "the relay refused a frame", "unknown relay frame type", "the relay challenge is malformed",
    "the relay named another account", "the relay named another device",
    "the relay ready frame does not match the challenge", "the cloud connection failed",
    "the cloud connection dropped",
    // cloud-client.js: envelopes
    "the account master key is extractable",
    "This browser's pairing for the selected machine is incomplete. Start the Pair a Browser flow on that machine, then try again.",
    "the paired machine keys are extractable",
    "the envelope does not match the selected machine's pairing", "the envelope sender is not paired",
    "this browser holds no pairing for the envelope's machine",
    "this browser cannot decrypt the paired machine's Session data",
    "the authenticated machine channel does not match its paired sender",
    "the legacy machine pairing could not be persisted",
    "the retained channel sequence did not advance", "the envelope sequence did not advance",
    "the decrypted stream payload is not JSON", "the session inventory is malformed",
    "a session snapshot must be an object", "the read answer names no read",
    // cloud-boot.js
    "this machine has no complete pairing"
]);
const OWN_MESSAGES = new Set(OWN_ERROR_MESSAGES);
const ERROR_NAME = /^[A-Z][A-Za-z0-9]{0,62}(Error|Exception)$/;
const JAVASCRIPT_ERRORS = new Set(["Error", "TypeError", "RangeError", "SyntaxError", "ReferenceError",
    "EvalError", "URIError", "AggregateError"]);

/**
 * `{name, message, code, class}` of anything thrown. `message` is non-null only for a sentence in
 * `OWN_ERROR_MESSAGES`; `name` only when it is shaped like an error type's name. `class` says
 * what was withheld and why, in a fixed vocabulary: `own` (words kept), `typed` (a failure code
 * whose words are not this code's), `javascript` (a built-in error type), `platform` (a
 * DOMException or other named web-platform error), `other`, or `not_an_error`.
 */
export function errorFields(error: unknown) {
    if (!error || typeof error !== "object") {
        return { name: error === undefined ? "undefined" : typeof error, message: null, code: null,
            class: "not_an_error" };
    }
    const fields = error as Record<string, unknown>;
    const raw = typeof fields.name === "string" ? fields.name : "";
    const named = raw === "Error" || ERROR_NAME.test(raw);
    const message = typeof fields.message === "string" && OWN_MESSAGES.has(fields.message) ? fields.message : null;
    const code = isFailureCode(fields.code) ? fields.code : null;
    const platform = (typeof DOMException === "function" && error instanceof DOMException) ||
        (named && !JAVASCRIPT_ERRORS.has(raw));
    return {
        name: named ? raw : raw ? "(unlisted)" : "object",
        message: message,
        code: code,
        class: message !== null ? "own" : code !== null ? "typed"
            : JAVASCRIPT_ERRORS.has(raw) ? "javascript" : platform ? "platform" : "other"
    };
}

function base64Length(text: unknown) {
    if (typeof text !== "string" || text.length % 4 !== 0 || !/^[A-Za-z0-9+/]*={0,2}$/.test(text)) {
        return null;
    }
    const padding = text.endsWith("==") ? 2 : text.endsWith("=") ? 1 : 0;
    return text.length / 4 * 3 - padding;
}

/**
 * What may be said about an envelope: where it was going, who signed it, under which key id, its
 * sequence, time and class, and how long its ciphertext is. Never the nonce, the ciphertext or
 * the signature — they are not read here at all, apart from `ct`'s length.
 */
export function envelopeMetadata(envelope: unknown, realign?: boolean) {
    const object = envelope && typeof envelope === "object" && !Array.isArray(envelope) ? envelope as Record<string, unknown> : null;
    const meta: {
        envelope_shape: string; field_names: string[] | null;
        channel_kind: string | null; channel_prefix: string | null; machine: string | null; session: string | null;
        sender: string | null; key_id: string | null; seq: number | null; ts: number | null;
        class: string | null; realign: boolean; ct_bytes: number | null;
    } = {
        envelope_shape: object ? "object" : envelope === null ? "null"
            : Array.isArray(envelope) ? "array" : typeof envelope,
        field_names: object ? Object.keys(object).slice(0, MAX_LIST)
            .map(function (key) { return boundedText(key, 32); }).sort() : null,
        channel_kind: null, channel_prefix: null, machine: null, session: null,
        sender: null, key_id: null, seq: null, ts: null, class: null,
        realign: realign === true, ct_bytes: null
    };
    if (!object) return meta;
    if (typeof object.ch === "string") {
        meta.channel_prefix = boundedText(object.ch.split("/")[0], 16);
        try {
            const channel = parseEnvelopeChannel(object.ch);
            meta.channel_kind = channel.kind;
            meta.machine = "machine" in channel ? boundedText(channel.machine, 128) : null;
            meta.session = "session" in channel ? boundedText(channel.session, 128) : null;
        } catch {
            meta.channel_kind = "unparsed";
        }
    }
    meta.sender = boundedText(object.sender, 128);
    meta.key_id = boundedText(object.key_id, 64);
    meta.seq = isSafeInteger(object.seq) ? object.seq : null;
    meta.ts = isSafeInteger(object.ts) ? object.ts : null;
    meta.class = boundedText(object.class, 16);
    meta.ct_bytes = base64Length(object.ct);
    return meta;
}

/** One flat object of scalars and short lists, without the names that carry secrets. */
export function cleanData(data: unknown): DiagnosticData {
    const out: DiagnosticData = {};
    if (!data || typeof data !== "object" || Array.isArray(data)) return out;
    let kept = 0;
    Object.keys(data).forEach(function (field) {
        if (kept >= MAX_FIELDS || !isFailureCode(field) || FORBIDDEN_FIELDS.has(field)) return;
        const value = (data as Record<string, unknown>)[field];
        let clean: DiagnosticValue;
        if (value === null || value === undefined) clean = null;
        else if (typeof value === "boolean") clean = value;
        else if (typeof value === "number") clean = Number.isFinite(value) ? value : null;
        else if (typeof value === "string") clean = boundedText(value, MAX_STRING);
        else if (Array.isArray(value)) {
            clean = value.slice(0, MAX_LIST).filter(function (item: unknown): item is string | number {
                return typeof item === "string" || (typeof item === "number" && Number.isFinite(item));
            }).map(function (item) {
                return typeof item === "string" ? boundedText(item, MAX_LIST_STRING) : item;
            });
        } else return;
        out[field] = clean;
        kept += 1;
    });
    return out;
}

/** A row's data cut to fit: one field fewer than the Mac's 48, so `row_truncated` is the 48th. */
export function shrunk(data: DiagnosticData): DiagnosticData {
    const out: DiagnosticData = {};
    Object.keys(data).slice(0, MAX_FIELDS - 1).forEach(function (field) {
        const value = data[field];
        out[field] = typeof value === "string" ? boundedText(value, 48)
            : Array.isArray(value) ? value.slice(0, 4) : value;
    });
    out.row_truncated = true;
    return out;
}

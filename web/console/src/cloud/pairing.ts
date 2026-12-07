// Browser half of key handover, with the canonical JSON, phase keys and AAD
// used by internal/domain/cloud/pairing.go and health_pairing.go.

import { base64Bytes, bytesBase64, importMasterSecret } from "./crypto.ts";

type PairingBytes = Uint8Array | ArrayBuffer | ArrayLike<number>;

export interface PairingInvitation {
    v: 1;
    type: "pairing_invitation";
    invitation_id: string;
    secret: unknown;
    expires_at: number;
    secretBytes: Uint8Array<ArrayBuffer>;
}

export interface WrappedPairingKey {
    key: CryptoKey;
    iv: Uint8Array;
    ciphertext: ArrayBuffer;
}

export interface IdentityPairingQR {
    v: 1;
    type: "pairing_qr";
    pairing_id: string;
    claim_nonce: string;
    expires_at: number;
    account_id: string;
    machine_id: string;
    machine_signing_key: string;
    machine_fingerprint: string;
    machine_ephemeral_key: string;
    pairing_nonce: string;
}

interface PhaseWrapper {
    v: 1;
    phase: string;
    pairing_id: string;
    sender_device_id: string;
    ephemeral_key: string;
    nonce: string;
    ct: string;
}

const encoder = new TextEncoder();
const decoder = new TextDecoder();

/** The same 600 s window `CloudHandover.offerLifetimeMilliseconds` gives an offer. */
export const OFFER_LIFETIME_MS = 600000;

const SALT_DOMAIN = "clawdline-pair-salt-v1";
const INFO_DOMAIN = "clawdline-pair-v1";
const GRANT_PHASE = "grant";
const INVITATION_AAD = "clawdline-pairing-invitation-v1\0";

const OFFER_MEMBERS = [
    "v", "type", "pairing_id", "claim_nonce", "pairing_nonce", "account_id",
    "viewer_device_id", "viewer_signing_key", "viewer_ephemeral_key",
    "viewer_fingerprint", "expires_at"
] as const;
const HANDOVER_MEMBERS = [
    "v", "type", "account_id", "machine_id", "machine_signing_key",
    "machine_fingerprint", "key_id", "master_secret"
] as const;
const WRAPPER_MEMBERS = [
    "v", "phase", "pairing_id", "sender_device_id", "ephemeral_key", "nonce", "ct"
] as const;
const INVITATION_MEMBERS = ["v", "type", "invitation_id", "secret", "expires_at"] as const;

export function pairingError(code: string, message?: string) {
    return Object.assign(new Error(message || code), { code });
}

function subtle() {
    if (!globalThis.crypto || !globalThis.crypto.subtle) {
        throw pairingError("no_webcrypto", "WebCrypto is unavailable");
    }
    return globalThis.crypto.subtle;
}

/**
 * Written out rather than reached for through `JSON.stringify`, because the two agree today
 * and the contract is with `CloudCanonicalJSON.appendEscaped`, not with whichever engine is
 * running the page. Sorting is by UTF-16 code unit, which is what both sides do.
 */
export function canonicalJSON(value: unknown): string {
    if (value === null) return "null";
    if (typeof value === "boolean") return value ? "true" : "false";
    if (typeof value === "number") {
        if (!Number.isSafeInteger(value)) {
            throw pairingError("bad_number", "canonical JSON here carries safe integers only");
        }
        return String(value);
    }
    if (typeof value === "string") return canonicalString(value);
    if (Array.isArray(value)) return "[" + value.map(canonicalJSON).join(",") + "]";
    if (typeof value === "object") {
        const keys = Object.keys(value).sort(compareUTF16);
        return "{" + keys.map(function (key) {
            return canonicalString(key) + ":" + canonicalJSON((value as Record<string, unknown>)[key]);
        }).join(",") + "}";
    }
    throw pairingError("bad_value", "canonical JSON cannot carry that value");
}

function compareUTF16(a: string, b: string) {
    // `<` on strings is already a UTF-16 code-unit comparison in JavaScript; naming it keeps
    // the agreement with `lexicographicallyPrecedes` on `String.utf16` visible.
    return a < b ? -1 : a > b ? 1 : 0;
}

function canonicalString(text: string) {
    let out = '"';
    for (let i = 0; i < text.length; i += 1) {
        const unit = text.charCodeAt(i);
        const ch = text.charAt(i);
        if (ch === '"') out += '\\"';
        else if (ch === "\\") out += "\\\\";
        else if (unit === 0x08) out += "\\b";
        else if (unit === 0x09) out += "\\t";
        else if (unit === 0x0a) out += "\\n";
        else if (unit === 0x0c) out += "\\f";
        else if (unit === 0x0d) out += "\\r";
        else if (unit < 0x20) out += "\\u00" + unit.toString(16).padStart(2, "0");
        else out += ch;
    }
    return out + '"';
}

export function canonicalBytes(value: unknown) {
    return encoder.encode(canonicalJSON(value));
}

export function base64URL(bytes: Uint8Array) {
    return bytesBase64(bytes).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function base64URLBytes(text: unknown) {
    if (typeof text !== "string" || !text || /[=+/]/.test(text) ||
        !/^[A-Za-z0-9_-]+$/.test(text) || text.length % 4 === 1) {
        throw pairingError("bad_fragment", "the pairing fragment is not canonical base64url");
    }
    let standard = text.replace(/-/g, "+").replace(/_/g, "/");
    standard += "=".repeat((4 - (standard.length % 4)) % 4);
    const bytes = base64Bytes(standard, "fragment");
    if (base64URL(bytes) !== text) {
        throw pairingError("bad_fragment", "the pairing fragment is not canonical base64url");
    }
    return bytes;
}

export function decodePairingInvitation(fragment: string, nowMilliseconds: number): PairingInvitation {
    const text = decoder.decode(base64URLBytes(fragment));
    let invitation: unknown;
    try { invitation = JSON.parse(text); } catch {
        throw pairingError("bad_invitation", "the QR invitation is not JSON");
    }
    if (!invitation || typeof invitation !== "object" || Array.isArray(invitation)) {
        throw pairingError("bad_invitation", "the QR invitation is not an object");
    }
    exactMembers(invitation, INVITATION_MEMBERS, "bad_invitation");
    if (invitation.v !== 1 || invitation.type !== "pairing_invitation" ||
        canonicalJSON(invitation) !== text || typeof invitation.invitation_id !== "string" ||
        !invitation.invitation_id || invitation.invitation_id.length > 128) {
        throw pairingError("bad_invitation", "the QR invitation is not canonical version 1");
    }
    const secretBytes = requireLength(
        base64Bytes(invitation.secret, "invitation_secret"), 32, "invitation_secret");
    if (typeof invitation.expires_at !== "number" || !Number.isSafeInteger(invitation.expires_at) || invitation.expires_at < nowMilliseconds) {
        throw pairingError("invitation_expired", "that QR invitation has expired");
    }
    return Object.assign(invitation, { secretBytes }) as PairingInvitation;
}

/** Encrypt the viewer's ordinary offer for the QR-scanning Mac. */
export async function encryptPairingOfferForInvitation(invitation: PairingInvitation, offerFragment: string, nonce?: Uint8Array) {
    if (!invitation || !(invitation.secretBytes instanceof Uint8Array)) {
        throw pairingError("bad_invitation", "the QR invitation has no secret");
    }
    const iv = nonce ? requireLength(nonce, 12, "invitation_nonce")
        : crypto.getRandomValues(new Uint8Array(12));
    const key = await subtle().importKey(
        "raw", invitation.secretBytes, { name: "AES-GCM" }, false, ["encrypt"]);
    const ciphertext = new Uint8Array(await subtle().encrypt({
        name: "AES-GCM", iv: iv,
        additionalData: encoder.encode(INVITATION_AAD + invitation.invitation_id),
        tagLength: 128
    }, key, encoder.encode(offerFragment)));
    return {
        encryptedOffer: bytesBase64(concat([iv, ciphertext])),
        secretHash: bytesBase64(await sha256(invitation.secretBytes))
    };
}

function l16(bytes: Uint8Array) {
    if (bytes.length > 0xffff) throw pairingError("too_long", "L16 takes at most 65535 bytes");
    const out = new Uint8Array(bytes.length + 2);
    out[0] = (bytes.length >> 8) & 0xff;
    out[1] = bytes.length & 0xff;
    out.set(bytes, 2);
    return out;
}

function concat(parts: readonly Uint8Array[]) {
    const total = parts.reduce(function (sum, part) { return sum + part.length; }, 0);
    const out = new Uint8Array(total);
    let offset = 0;
    parts.forEach(function (part) { out.set(part, offset); offset += part.length; });
    return out;
}

async function sha256(bytes: BufferSource) {
    return new Uint8Array(await subtle().digest("SHA-256", bytes));
}

async function hmacSHA256(keyBytes: BufferSource, dataBytes: BufferSource) {
    const key = await subtle().importKey("raw", keyBytes,
        { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
    return new Uint8Array(await subtle().sign("HMAC", key, dataBytes));
}

/** The `ed25519Fingerprint` of `CloudPairing`: 10 digest bytes, base32, groups of four. */
export async function ed25519Fingerprint(publicKeyRaw: PairingBytes) {
    const bytes = requireLength(publicKeyRaw, 32, "signing_key");
    const digest = (await sha256(bytes)).subarray(0, 10);
    const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
    let accumulator = 0;
    let bits = 0;
    let out = "";
    for (let i = 0; i < digest.length; i += 1) {
        accumulator = ((accumulator << 8) | digest[i]) >>> 0;
        bits += 8;
        while (bits >= 5) {
            bits -= 5;
            out += alphabet[(accumulator >>> bits) & 0x1f];
        }
    }
    if (bits > 0) out += alphabet[(accumulator << (5 - bits)) & 0x1f];
    const groups = [];
    for (let start = 0; start < out.length; start += 4) groups.push(out.slice(start, start + 4));
    return groups.join("-");
}

function requireLength(value: PairingBytes, length: number, field: string): Uint8Array<ArrayBuffer> {
    const bytes = value instanceof Uint8Array ? value : new Uint8Array(value);
    if (bytes.length !== length) {
        throw pairingError("bad_length", field + " must be " + length + " bytes");
    }
    return bytes as Uint8Array<ArrayBuffer>;
}

async function sharedSecret(privateKey: CryptoKey, peerPublicRaw: PairingBytes) {
    const peer = await subtle().importKey("raw", requireLength(peerPublicRaw, 32, "peer_public_key"),
        { name: "X25519" }, false, []);
    const bits = new Uint8Array(await subtle().deriveBits({ name: "X25519", public: peer },
        privateKey, 256));
    if (bits.length !== 32 || bits.every(function (byte) { return byte === 0; })) {
        throw pairingError("zero_shared_secret", "the X25519 agreement produced an all-zero secret");
    }
    return bits;
}

/**
 * `CloudPairing.derive`, exactly. The salt commits to the pairing nonce, the pairing id and the
 * claim nonce, so a phase key belongs to one handover and to no other.
 */
export async function derivePhaseKey(options: {
    shared: BufferSource; pairingNonce: PairingBytes; pairingID: string; claimNonce: PairingBytes; phase?: string;
}) {
    const salt = await sha256(concat([
        l16(encoder.encode(SALT_DOMAIN)),
        l16(requireLength(options.pairingNonce, 32, "pairing_nonce")),
        l16(encoder.encode(options.pairingID)),
        l16(requireLength(options.claimNonce, 32, "claim_nonce"))
    ]));
    const prk = await hmacSHA256(salt, options.shared);
    const info = concat([
        l16(encoder.encode(INFO_DOMAIN)),
        l16(encoder.encode(options.phase || GRANT_PHASE))
    ]);
    return hmacSHA256(prk, concat([info, new Uint8Array([0x01])]));
}

function exactMembers<K extends string>(object: object, members: readonly K[], code: string): asserts object is Record<K, unknown> {
    const keys = Object.keys(object);
    if (keys.length !== members.length ||
        keys.some(function (key) { return !(members as readonly string[]).includes(key); })) {
        throw pairingError(code, "the pairing document does not have its exact members");
    }
}

function pairingOfferKeyCipher(iv: Uint8Array, offer: unknown): AesGcmParams {
    return { name: "AES-GCM", iv: iv as Uint8Array<ArrayBuffer>, additionalData: canonicalBytes(offer) };
}

/** Restore the offer's X25519 key as non-extractable, bound to this exact offer. */
export async function unwrapPairingOfferKey(wrapped: WrappedPairingKey, offer: unknown) {
    return subtle().unwrapKey("pkcs8", wrapped.ciphertext, wrapped.key,
        pairingOfferKeyCipher(wrapped.iv, offer), { name: "X25519" }, false, ["deriveBits"]);
}

/**
 * Build the offer, its fragment, and the ephemeral private key that opens what comes back.
 *
 * `pairingID` and `claimNonce` are what `POST /v1/pairing/start` just returned; the ephemeral
 * key and the pairing nonce are made here. For reload recovery the private key is wrapped
 * locally with a per-offer, non-extractable AES key. Only public bytes enter the offer.
 */
export async function createPairingOffer(input: {
    pairingID: string; claimNonce: string; accountID: string; deviceID: string;
    signingPublicKey: PairingBytes; expiresAt: number; durable?: boolean;
}) {
    const signingPublic = requireLength(input.signingPublicKey, 32, "viewer_signing_key");
    const claimNonce = base64Bytes(input.claimNonce, "claim_nonce");
    requireLength(claimNonce, 32, "claim_nonce");
    let pairingNonce = crypto.getRandomValues(new Uint8Array(32));
    // `CloudPairing.generateIndependentNonces` refuses a collision rather than assuming one
    // cannot happen; a 32-byte repeat here would make the salt say less than it looks like.
    while (bytesBase64(pairingNonce) === input.claimNonce) {
        pairingNonce = crypto.getRandomValues(new Uint8Array(32));
    }
    const pair = await subtle().generateKey({ name: "X25519" }, input.durable === true, ["deriveBits"]) as CryptoKeyPair;
    const ephemeralPublic = new Uint8Array(await subtle().exportKey("raw", pair.publicKey));
    const offer = {
        v: 1,
        type: "pairing_offer",
        pairing_id: input.pairingID,
        claim_nonce: input.claimNonce,
        pairing_nonce: bytesBase64(pairingNonce),
        account_id: input.accountID,
        viewer_device_id: input.deviceID,
        viewer_signing_key: bytesBase64(signingPublic),
        viewer_ephemeral_key: bytesBase64(ephemeralPublic),
        viewer_fingerprint: await ed25519Fingerprint(signingPublic),
        expires_at: input.expiresAt
    };
    exactMembers(offer, OFFER_MEMBERS, "bad_offer");
    const fragment = base64URL(canonicalBytes(offer));
    if (!input.durable) return { offer: offer, fragment: fragment, ephemeralPrivateKey: pair.privateKey };

    // Some WebKit versions cannot read an X25519 CryptoKey back from IndexedDB.
    // AES-GCM CryptoKeys and byte arrays round-trip on those versions.
    const key = await subtle().generateKey({ name: "AES-GCM", length: 256 }, false, ["wrapKey", "unwrapKey"]);
    const iv = crypto.getRandomValues(new Uint8Array(12));
    const ciphertext = await subtle().wrapKey("pkcs8", pair.privateKey, key, pairingOfferKeyCipher(iv, offer));
    const wrappedPrivateKey = { key: key, iv: iv, ciphertext: ciphertext };
    return {
        offer: offer,
        fragment: fragment,
        ephemeralPrivateKey: await unwrapPairingOfferKey(wrappedPrivateKey, offer),
        wrappedPrivateKey: wrappedPrivateKey
    };
}

function validateOfferWindow(offer: { expires_at: number }, nowMilliseconds: number) {
    if (!Number.isSafeInteger(offer.expires_at) || offer.expires_at < 0) {
        throw pairingError("bad_offer", "the pairing offer has an unusable expiry");
    }
    if (!Number.isSafeInteger(nowMilliseconds) || nowMilliseconds < 0) {
        throw pairingError("bad_clock", "the pairing clock is unusable");
    }
    if (offer.expires_at < nowMilliseconds) {
        throw pairingError("offer_expired", "that pairing offer has expired");
    }
    if (offer.expires_at - nowMilliseconds > OFFER_LIFETIME_MS) {
        throw pairingError("offer_lifetime", "that pairing offer claims an unusable lifetime");
    }
}

/**
 * Open the sealed handover and return the account material, with the machine's signing key
 * already checked against the fingerprint it travels with.
 *
 * `senderDeviceID` is what `POST /v1/pairing/claim` reported wrote the slot. Comparing it to
 * the wrapper closes the one thing the AEAD cannot say by itself.
 */
export async function openPairingHandover(input: {
    wrapper: unknown; offer: Awaited<ReturnType<typeof createPairingOffer>>["offer"];
    nowMilliseconds: number; senderDeviceID?: string; ephemeralPrivateKey: CryptoKey;
}) {
    const wrapper = input.wrapper;
    if (!wrapper || typeof wrapper !== "object" || Array.isArray(wrapper)) {
        throw pairingError("bad_wrapper", "the handover wrapper is not an object");
    }
    exactMembers(wrapper, WRAPPER_MEMBERS, "bad_wrapper");
    if (wrapper.v !== 1 || wrapper.phase !== GRANT_PHASE) {
        throw pairingError("bad_wrapper", "the handover wrapper is not a version 1 grant");
    }
    const offer = input.offer;
    validateOfferWindow(offer, input.nowMilliseconds);
    if (wrapper.pairing_id !== offer.pairing_id) {
        throw pairingError("wrong_pairing", "the handover names another pairing");
    }
    if (input.senderDeviceID && input.senderDeviceID !== wrapper.sender_device_id) {
        throw pairingError("wrong_sender", "the handover was sealed by a different device");
    }

    const machineEphemeral = base64Bytes(wrapper.ephemeral_key, "ephemeral_key");
    const phaseKey = await derivePhaseKey({
        shared: await sharedSecret(input.ephemeralPrivateKey, machineEphemeral),
        pairingNonce: base64Bytes(offer.pairing_nonce, "pairing_nonce"),
        pairingID: offer.pairing_id,
        claimNonce: base64Bytes(offer.claim_nonce, "claim_nonce"),
        phase: GRANT_PHASE
    });

    // The AAD is the five authenticated wrapper members, canonically. `nonce` and `ct` are
    // deliberately outside it, exactly as `CloudPairing.aad` builds it.
    const aad = wrapperAAD(wrapper);
    const key = await subtle().importKey("raw", phaseKey, { name: "AES-GCM" }, false, ["decrypt"]);
    let clear;
    try {
        clear = new Uint8Array(await subtle().decrypt({
            name: "AES-GCM",
            iv: requireLength(base64Bytes(wrapper.nonce, "nonce"), 12, "nonce"),
            tagLength: 128,
            additionalData: aad
        }, key, base64Bytes(wrapper.ct, "ct")));
    } catch {
        throw pairingError("bad_handover", "the sealed handover did not authenticate");
    }

    const text = decoder.decode(clear);
    let handover: unknown;
    try { handover = JSON.parse(text); } catch {
        throw pairingError("bad_handover", "the handover payload is not JSON");
    }
    if (!handover || typeof handover !== "object" || Array.isArray(handover)) {
        throw pairingError("bad_handover", "the handover payload is not an object");
    }
    exactMembers(handover, HANDOVER_MEMBERS, "bad_handover");
    if (handover.v !== 1 || handover.type !== "pairing_handover") {
        throw pairingError("bad_handover", "the handover payload is not version 1");
    }
    if (canonicalJSON(handover) !== text) {
        throw pairingError("bad_handover", "the handover payload is not canonical JSON");
    }
    if (handover.account_id !== offer.account_id) {
        throw pairingError("wrong_account", "the handover names another account");
    }
    const machineSigningKey = base64Bytes(handover.machine_signing_key, "machine_signing_key");
    requireLength(machineSigningKey, 32, "machine_signing_key");
    if (handover.machine_fingerprint !== await ed25519Fingerprint(machineSigningKey)) {
        throw pairingError("bad_fingerprint", "the machine fingerprint does not match its key");
    }
    const masterSecret = base64Bytes(handover.master_secret, "master_secret");
    requireLength(masterSecret, 32, "master_secret");

    return {
        accountID: handover.account_id,
        // The authenticated grant carries these IDs as strings in the wire schema.
        machineID: handover.machine_id as string,
        machineDeviceID: wrapper.sender_device_id as string,
        machineSigningKey: machineSigningKey,
        machineFingerprint: handover.machine_fingerprint,
        keyID: handover.key_id as string,
        // Imported before it is returned so no caller ever holds the raw bytes for longer than
        // this function does, and so what leaves here cannot be read back out.
        masterKey: await importMasterSecret(masterSecret)
    };
}

/* ---- identity pairing: the four strict phases ----------------------------

   The mirror of `internal/domain/cloud/health_pairing.go`. The Mac starts the
   pairing and shows a QR (`#pairid=`); this viewer writes `offer`, opens the
   Mac's `grant`, proves in `activate` that it holds the master secret it just
   opened (a key confirmation the Mac verifies before it signs Cloud's
   handover statement), and keeps the keys only after the Mac's `confirm`
   names that exact activate. The master secret is imported twice — AES-GCM
   for the relay, HKDF for sealed diagnostics — both non-extractable, and the
   raw bytes are zeroed before this returns. */

const IDENTITY_QR_MEMBERS = [
    "v", "type", "pairing_id", "claim_nonce", "expires_at", "account_id", "machine_id",
    "machine_signing_key", "machine_fingerprint", "machine_ephemeral_key", "pairing_nonce"
] as const;
const IDENTITY_GRANT_MEMBERS = [
    "v", "type", "pairing_id", "account_id", "machine_id", "machine_signing_key",
    "machine_fingerprint", "viewer_device_id", "offer_sha256", "content_key_epoch",
    "identity_epoch", "master_secret"
] as const;
const IDENTITY_CONFIRM_MEMBERS = [
    "v", "type", "pairing_id", "account_id", "machine_id", "viewer_device_id",
    "content_key_epoch", "activate_sha256"
] as const;
export const KEY_CONFIRMATION_INFO = "clawdline/content-key-confirm/v1";
const KEY_CONFIRMATION_CONTEXT = "clawdline-content-key-confirm-v1\n";
const SHORT_CODE_CONTEXT = "clawdline-identity-pairing-code-v1\n";

function hexOf(bytes: Uint8Array) {
    return Array.from(bytes, function (b) { return b.toString(16).padStart(2, "0"); }).join("");
}

/** Cloud's `phase_sha256`: hex SHA-256 of the canonical wrapper. */
export async function identityPhaseDigest(wrapper: unknown) {
    return hexOf(await sha256(canonicalBytes(wrapper)));
}

export function decodeIdentityPairingQR(fragment: string, nowMilliseconds: number): IdentityPairingQR {
    const text = decoder.decode(base64URLBytes(fragment));
    let qr: unknown;
    try { qr = JSON.parse(text); } catch {
        throw pairingError("bad_qr", "the pairing QR is not JSON");
    }
    if (!qr || typeof qr !== "object" || Array.isArray(qr)) throw pairingError("bad_qr", "the pairing QR is not an object");
    exactMembers(qr, IDENTITY_QR_MEMBERS, "bad_qr");
    if (qr.v !== 1 || qr.type !== "pairing_qr" || canonicalJSON(qr) !== text) {
        throw pairingError("bad_qr", "the pairing QR is not canonical version 1");
    }
    requireLength(base64Bytes(qr.claim_nonce, "claim_nonce"), 32, "claim_nonce");
    requireLength(base64Bytes(qr.pairing_nonce, "pairing_nonce"), 32, "pairing_nonce");
    requireLength(base64Bytes(qr.machine_ephemeral_key, "machine_ephemeral_key"), 32, "machine_ephemeral_key");
    if (qr.claim_nonce === qr.pairing_nonce) throw pairingError("bad_qr", "the pairing nonces repeat");
    if (typeof qr.expires_at !== "number" || !Number.isSafeInteger(qr.expires_at) || qr.expires_at < nowMilliseconds) {
        throw pairingError("pairing_expired", "that pairing QR has expired");
    }
    return qr as IdentityPairingQR;
}

/** Verifies the QR's machine fingerprint; a separate async step because hashing is async. */
export async function checkIdentityPairingQR(qr: IdentityPairingQR) {
    const key = requireLength(base64Bytes(qr.machine_signing_key, "machine_signing_key"), 32, "machine_signing_key");
    if (qr.machine_fingerprint !== await ed25519Fingerprint(key)) {
        throw pairingError("bad_fingerprint", "the machine fingerprint does not match its key");
    }
    return qr;
}

/** The six digits both screens show. A comparison, not a secret. */
export async function identityShortCode(qr: IdentityPairingQR, viewerSigningKey: string, viewerEphemeralKey: string) {
    const parts = [qr.pairing_id, qr.machine_signing_key, qr.machine_ephemeral_key, viewerSigningKey, viewerEphemeralKey]
        .map(function (field) { return l16(encoder.encode(field)); });
    const digest = await sha256(concat([encoder.encode(SHORT_CODE_CONTEXT)].concat(parts)));
    const n = ((digest[0] << 24) >>> 0) + (digest[1] << 16) + (digest[2] << 8) + digest[3];
    return String(n % 1000000).padStart(6, "0");
}

async function identityPhaseAEAD(qr: IdentityPairingQR, phase: string, privateKey: CryptoKey, peerEphemeral: string) {
    const phaseKey = await derivePhaseKey({
        shared: await sharedSecret(privateKey, base64Bytes(peerEphemeral, "ephemeral_key")),
        pairingNonce: base64Bytes(qr.pairing_nonce, "pairing_nonce"),
        pairingID: qr.pairing_id,
        claimNonce: base64Bytes(qr.claim_nonce, "claim_nonce"),
        phase: phase
    });
    const key = await subtle().importKey("raw", phaseKey, { name: "AES-GCM" }, false, ["encrypt", "decrypt"]);
    phaseKey.fill(0);
    return key;
}

function wrapperAAD(wrapper: Record<"phase" | "pairing_id" | "sender_device_id" | "ephemeral_key", unknown>) {
    return canonicalBytes({
        v: 1, phase: wrapper.phase, pairing_id: wrapper.pairing_id,
        sender_device_id: wrapper.sender_device_id, ephemeral_key: wrapper.ephemeral_key
    });
}

async function sealIdentityPhase(
    qr: IdentityPairingQR, phase: "offer" | "activate", senderDeviceID: string, privateKey: CryptoKey,
    ownEphemeral: string, peerEphemeral: string, plaintext: BufferSource
) {
    const nonce = crypto.getRandomValues(new Uint8Array(12));
    const wrapper: PhaseWrapper = { v: 1, phase: phase, pairing_id: qr.pairing_id, sender_device_id: senderDeviceID,
        ephemeral_key: ownEphemeral, nonce: bytesBase64(nonce), ct: "" };
    const key = await identityPhaseAEAD(qr, phase, privateKey, peerEphemeral);
    wrapper.ct = bytesBase64(new Uint8Array(await subtle().encrypt(
        { name: "AES-GCM", iv: nonce, tagLength: 128, additionalData: wrapperAAD(wrapper) }, key, plaintext)));
    return wrapper;
}

async function openIdentityPhase<K extends string>(
    qr: IdentityPairingQR, wrapper: unknown, phase: "grant" | "confirm", wantSender: string,
    wantPeer: string, privateKey: CryptoKey, members: readonly (K | "v" | "type")[], type: string
) {
    if (!wrapper || typeof wrapper !== "object" || Array.isArray(wrapper)) throw pairingError("bad_wrapper", "the phase is not an object");
    exactMembers(wrapper, WRAPPER_MEMBERS, "bad_wrapper");
    if (wrapper.v !== 1 || wrapper.phase !== phase || wrapper.pairing_id !== qr.pairing_id) {
        throw pairingError("bad_wrapper", "the phase is not this pairing's " + phase);
    }
    if (wrapper.sender_device_id !== wantSender) throw pairingError("wrong_sender", "the phase was sealed by a different device");
    if (wrapper.ephemeral_key !== wantPeer) throw pairingError("wrong_key", "the phase is bound to another ephemeral key");
    const key = await identityPhaseAEAD(qr, phase, privateKey, wantPeer);
    let clear;
    try {
        clear = new Uint8Array(await subtle().decrypt({
            name: "AES-GCM", iv: requireLength(base64Bytes(wrapper.nonce, "nonce"), 12, "nonce"),
            tagLength: 128, additionalData: wrapperAAD(wrapper)
        }, key, base64Bytes(wrapper.ct, "ct")));
    } catch {
        throw pairingError("bad_phase", "the sealed " + phase + " did not authenticate");
    }
    const text = decoder.decode(clear);
    clear.fill(0);
    let doc: unknown;
    try { doc = JSON.parse(text); } catch { throw pairingError("bad_phase", "the " + phase + " is not JSON"); }
    if (!doc || typeof doc !== "object" || Array.isArray(doc)) throw pairingError("bad_phase", "the " + phase + " is not an object");
    exactMembers(doc, members, "bad_phase");
    if (doc.v !== 1 || doc.type !== type || canonicalJSON(doc) !== text) {
        throw pairingError("bad_phase", "the " + phase + " is not canonical version 1");
    }
    return doc;
}

/**
 * The offer this viewer writes. `signingPublicKey` is its registered Ed25519 key (32 bytes).
 * The returned private ephemeral key is non-extractable and lives only for this pairing.
 */
export async function createIdentityOffer(input: { qr: IdentityPairingQR; deviceID: string; signingPublicKey: PairingBytes }) {
    let qr = input.qr;
    const signing = requireLength(input.signingPublicKey, 32, "viewer_signing_key");
    const pair = await subtle().generateKey({ name: "X25519" }, false, ["deriveBits"]) as CryptoKeyPair;
    const ephemeralPublic = bytesBase64(new Uint8Array(await subtle().exportKey("raw", pair.publicKey)));
    const signingB64 = bytesBase64(signing);
    const offer = {
        v: 1, type: "identity_offer", pairing_id: qr.pairing_id, account_id: qr.account_id,
        machine_id: qr.machine_id, viewer_device_id: input.deviceID, viewer_signing_key: signingB64,
        viewer_fingerprint: await ed25519Fingerprint(signing), viewer_ephemeral_key: ephemeralPublic
    };
    const wrapper = await sealIdentityPhase(qr, "offer", input.deviceID, pair.privateKey, ephemeralPublic,
        qr.machine_ephemeral_key, canonicalBytes(offer));
    return {
        wrapper: wrapper,
        offerSHA256: await identityPhaseDigest(wrapper),
        ephemeralPrivateKey: pair.privateKey,
        ephemeralPublicKey: ephemeralPublic,
        signingKey: signingB64,
        fingerprint: offer.viewer_fingerprint,
        shortCode: await identityShortCode(qr, signingB64, ephemeralPublic)
    };
}

/**
 * Opens the Mac's grant, imports the master secret as two non-extractable keys, and seals the
 * activate with the key confirmation. Nothing is persisted here; see `openIdentityConfirm`.
 */
export async function openIdentityGrant(input: {
    qr: IdentityPairingQR; offered: Awaited<ReturnType<typeof createIdentityOffer>>; wrapper: unknown; deviceID: string;
}) {
    let qr = input.qr;
    const offered = input.offered;
    const grant = await openIdentityPhase(qr, input.wrapper, "grant", qr.machine_id, qr.machine_ephemeral_key,
        offered.ephemeralPrivateKey, IDENTITY_GRANT_MEMBERS, "identity_grant");
    if (grant.pairing_id !== qr.pairing_id || grant.account_id !== qr.account_id || grant.machine_id !== qr.machine_id ||
        grant.machine_signing_key !== qr.machine_signing_key || grant.machine_fingerprint !== qr.machine_fingerprint ||
        grant.viewer_device_id !== input.deviceID || grant.offer_sha256 !== offered.offerSHA256) {
        throw pairingError("wrong_transcript", "the grant does not answer this offer");
    }
    if (typeof grant.content_key_epoch !== "number" || !Number.isSafeInteger(grant.content_key_epoch) || grant.content_key_epoch < 1 ||
        typeof grant.identity_epoch !== "number" || !Number.isSafeInteger(grant.identity_epoch) || grant.identity_epoch < 0) {
        throw pairingError("bad_epoch", "the grant names no usable content-key epoch");
    }
    const raw = requireLength(base64Bytes(grant.master_secret, "master_secret"), 32, "master_secret");
    grant.master_secret = "";
    let masterKey: CryptoKey, hkdfKey: CryptoKey, contentKeyID: string;
    try {
        contentKeyID = grant.content_key_epoch === 1 ? "ms-1" :
            "mk-" + grant.content_key_epoch + "-" + hexOf(await sha256(raw));
        masterKey = await importMasterSecret(raw);
        hkdfKey = await subtle().importKey("raw", raw, { name: "HKDF" }, false, ["deriveKey", "deriveBits"]);
    } finally {
        raw.fill(0);
    }
    const grantSHA256 = await identityPhaseDigest(input.wrapper);
    const confirmKey = await subtle().deriveKey(
        { name: "HKDF", hash: "SHA-256", salt: new Uint8Array(32), info: encoder.encode(KEY_CONFIRMATION_INFO) },
        hkdfKey, { name: "HMAC", hash: "SHA-256", length: 256 }, false, ["sign"]);
    const transcript = concat([encoder.encode(KEY_CONFIRMATION_CONTEXT), canonicalBytes({
        schema: "clawdline.content-key-confirm/1", account_id: qr.account_id, pairing_id: qr.pairing_id,
        machine_id: qr.machine_id, viewer_device_id: input.deviceID, viewer_signing_key: offered.signingKey,
        content_key_epoch: grant.content_key_epoch, identity_epoch: grant.identity_epoch, grant_sha256: grantSHA256
    })]);
    const confirmation = bytesBase64(new Uint8Array(await subtle().sign("HMAC", confirmKey, transcript)));
    const activate = {
        v: 1, type: "identity_activate", pairing_id: qr.pairing_id, account_id: qr.account_id,
        machine_id: qr.machine_id, viewer_device_id: input.deviceID, content_key_epoch: grant.content_key_epoch,
        grant_sha256: grantSHA256, key_confirmation: confirmation
    };
    const wrapper = await sealIdentityPhase(qr, "activate", input.deviceID, offered.ephemeralPrivateKey,
        offered.ephemeralPublicKey, qr.machine_ephemeral_key, canonicalBytes(activate));
    return {
        wrapper: wrapper,
        activateSHA256: await identityPhaseDigest(wrapper),
        contentKeyEpoch: grant.content_key_epoch,
        identityEpoch: grant.identity_epoch,
        contentKeyID: contentKeyID,
        machineID: qr.machine_id,
        machineSigningKey: base64Bytes(qr.machine_signing_key, "machine_signing_key"),
        machineFingerprint: qr.machine_fingerprint,
        masterKey: masterKey,
        hkdfKey: hkdfKey
    };
}

/** Accepts the Mac's confirm only if it names this exact activate. */
export async function openIdentityConfirm(input: {
    qr: IdentityPairingQR; wrapper: unknown; deviceID: string;
    offered: Awaited<ReturnType<typeof createIdentityOffer>>;
    activated: Awaited<ReturnType<typeof openIdentityGrant>>;
}) {
    let qr = input.qr;
    let doc = await openIdentityPhase(qr, input.wrapper, "confirm", qr.machine_id, qr.machine_ephemeral_key,
        input.offered.ephemeralPrivateKey, IDENTITY_CONFIRM_MEMBERS, "identity_confirm");
    if (doc.pairing_id !== qr.pairing_id || doc.account_id !== qr.account_id || doc.machine_id !== qr.machine_id ||
        doc.viewer_device_id !== input.deviceID || doc.content_key_epoch !== input.activated.contentKeyEpoch ||
        doc.activate_sha256 !== input.activated.activateSHA256) {
        throw pairingError("wrong_transcript", "the confirm does not name this activate");
    }
    return true;
}

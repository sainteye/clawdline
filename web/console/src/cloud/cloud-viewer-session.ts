import { CloudClient } from "../legacy/js/net/cloud-client.js";
import { viewerEventLogFor } from "./viewer-events.ts";
import {
    importSenderPublicKey, loadCryptoKey, loadCryptoKeyID, loadPairingBinding,
    storeCryptoKey, storePairingBinding, storePairingCryptoKeys, loadMachineCryptoState,
    adoptMachineRekey, importMasterSecret, type PairingBinding
} from "./crypto.ts";
import {
    createPairingOffer, ed25519Fingerprint, encryptPairingOfferForInvitation,
    openPairingHandover, pairingError, type PairingInvitation
} from "./pairing.ts";
import { bootError, type CloudConfig } from "./cloud-config.ts";
import { durableSequence, SEQUENCE_KEY } from "./viewer-sequence.ts";
import type { JoinResult } from "./browser-invite.ts";
import type { RekeyPairing } from "./viewer-rekey.ts";
import type { ConnectOutcome, ConnectionClient } from "./cloud-boot.ts";
import type { PendingOffer } from "./pair.ts";
import type { WrappedPairingKey } from "./pairing.ts";

type Fetcher = (url: string, options?: RequestInit) => Promise<Response>;
type ViewerStorage = Pick<Storage, "getItem" | "setItem" | "removeItem">;
type ViewerConfig = Pick<CloudConfig, "appOrigin" | "apiOrigin"> & Partial<CloudConfig>;
type ViewerCrypto = { subtle: {
    generateKey(algorithm: { name: "Ed25519" }, extractable: boolean, usages: readonly ("sign" | "verify")[]): Promise<CryptoKeyPair>;
    exportKey(format: "raw", key: CryptoKey): Promise<ArrayBuffer>;
} };
type RekeyState = { epoch: number; key_id: string; key: Uint8Array };

export interface PendingPairing extends PendingOffer {
    claimNonce: string;
    offer: Record<string, unknown>;
    ephemeralPrivateKey: CryptoKey;
    wrappedPrivateKey?: WrappedPairingKey;
}

export interface InvitedBrowser { machineID: string; machineName: string; expiresAt: string | null }

export type EnsuredSession =
    | { state: "ready"; accountID: string; deviceID: string; invited?: InvitedBrowser }
    | { state: "sign_in"; url: string }
    | { state: "device_limit_reached"; tier: string; limit: number | null; message: string };

export interface ViewerClient extends ConnectionClient {
    start(options: { quiet: boolean }): Promise<void>;
    whenReady(): Promise<unknown>;
    forgetMachinePairingAnswer?(machine: string): void;
    _tokenRemainingMs?(): number | null;
}

type ViewerClientOptions<Client> = {
    relayURL: string | undefined;
    deviceToken: string;
    devicePrivateKey: CryptoKey | null;
    devicePublicKey: Uint8Array | null;
    enableViewerRekey: boolean;
    persistMachineRekey(pairing: RekeyPairing, state: RekeyState, operation: string, valid: () => boolean): Promise<RekeyPairing>;
    deviceID: string;
    account: string;
    keyID: string;
    masterKeys: Record<string, CryptoKey>;
    resolveMachinePairing(machine: string): Promise<RekeyPairing | null>;
    resolveSenderKey(sender: string): Promise<CryptoKey | null>;
    bindLegacyMachine(machine: string, sender: string, observedKeyID: string): Promise<RekeyPairing>;
    allowWrites: boolean;
    nextSequence(): Promise<number>;
    descriptorStorage: ViewerStorage;
    voiceHostStorage: ViewerStorage;
    viewerEvents: ReturnType<typeof viewerEventLogFor>;
    webBuild: string;
    WebSocket: typeof WebSocket;
    handlers: unknown;
    resumeFrom: Client | null;
};

interface SessionOptions<Client> {
    config: ViewerConfig;
    fetch?: Fetcher;
    storage?: ViewerStorage;
    indexedDB?: IDBFactory;
    crypto?: ViewerCrypto;
    now?: () => number;
    WebSocket?: typeof WebSocket;
    Client?: new (options: ViewerClientOptions<Client>) => Client;
    handlers?: unknown;
    deviceName?: string;
    deviceKind?: string;
    returnTo?: string;
    onOperationsAccess?: (allowed: boolean) => void;
    enableViewerRekey?: boolean;
}


/** Capabilities this console asks for. The four-way split is PROTOCOL §12's, unmerged. */
export const VIEWER_CAPABILITIES = [
    "read_sessions", "read_transcript", "send_prompt", "start_session"
];

const DEVICE_KEY = "clawdline.viewer.device";
const DEVICE_PUBLIC_KEY = "clawdline.viewer.public";
const INVITED_DEVICE = "clawdline.invited-device";
const CURRENT_MASTER_KEY_ID = "master-v1";
const PRE_METADATA_MASTER_KEY_IDS = Object.freeze(["ms-1", CURRENT_MASTER_KEY_ID]);

/**
 * Pairing releases before key-id persistence stored the right AES CryptoKey but
 * CloudClient indexed it under its old `ms-1` default. Keep that already-paired
 * browser usable with the two IDs Clawdline has actually shipped. Once pairing
 * has stored an exact ID, use only that ID so future rotation stays fail-closed.
 */
export function masterKeyConnection<Key extends CryptoKey | null>(masterKey: Key, storedKeyID?: string | null) {
    const keyID = storedKeyID || CURRENT_MASTER_KEY_ID;
    const masterKeys: Record<string, Key> = {};
    (storedKeyID ? [storedKeyID] : PRE_METADATA_MASTER_KEY_IDS).forEach(function (candidate) {
        masterKeys[candidate] = masterKey;
    });
    return { keyID: keyID, masterKeys: masterKeys };
}

type ResponseBody = Record<string, unknown>;
type APIResponse = { status: number; body: ResponseBody | null };

function record(value: unknown): ResponseBody | null {
    return value && typeof value === "object" ? value as ResponseBody : null;
}

async function json(fetchImpl: Fetcher, url: string, options?: RequestInit): Promise<APIResponse> {
    // Do not reuse a cached cookie identity or revocable grant.
    const response = await fetchImpl(url, { credentials: "include", cache: "no-store", ...options });
    let body: ResponseBody | null = null;
    try { body = record(await response.json()); } catch { /* a gateway may return HTML */ }
    return { status: response.status, body };
}

function refused(status: number) { return status === 401 || status === 403; }

// A gateway can return its own 401/403. Only a named API refusal establishes missing credentials.
function sessionRefused(result: APIResponse, code: string) {
    return result.status === 401 && record(result.body?.error)?.code === code;
}

function sessionFailureIsTerminal(result: APIResponse) {
    return result.status >= 400 && result.status < 500 && ![401, 403, 408, 429].includes(result.status);
}

function hasSessionIdentity(body: ResponseBody | null): body is ResponseBody & { account_id: string; device_id: string } {
    return !!body && typeof body.account_id === "string" && !!body.account_id &&
        typeof body.device_id === "string" && !!body.device_id;
}

function responseError(result: APIResponse, fallbackCode: string, fallbackMessage: string, terminal: boolean) {
    const api = record(result.body?.error);
    return bootError(typeof api?.code === "string" ? api.code : fallbackCode,
        typeof api?.message === "string" ? api.message : fallbackMessage,
        { terminal, status: result.status, details: api?.details });
}

/** The epochs from a token mint, or null when either is missing or malformed. */
export function tokenIdentityOf(value: unknown) {
    const identity = record(value)?.identity_epoch;
    const key = record(value)?.key_epoch;
    if (typeof identity !== "number" || !Number.isSafeInteger(identity) || identity < 0 ||
        typeof key !== "number" || !Number.isSafeInteger(key) || key < 1) return null;
    return { identityEpoch: identity, deviceKeyEpoch: key };
}

function wholeNumber(value: unknown): number | null {
    return typeof value === "number" && Number.isSafeInteger(value) ? value : null;
}

function pairingKeyEpoch(keyID: string): number | undefined {
    return keyID === "ms-1" ? 1 : Number(/^mk-([1-9][0-9]*)-[a-f0-9]{64}$/.exec(keyID)?.[1]) || undefined;
}

/** The viewer's identity, pairing, and relay handshake. Browser facilities can be injected. */
export class CloudViewerSession<Client extends ViewerClient = ViewerClient> {
    readonly config: ViewerConfig;
    readonly fetch: Fetcher;
    readonly storage: ViewerStorage;
    readonly indexedDB: IDBFactory;
    crypto: ViewerCrypto;
    readonly now: () => number;
    readonly WebSocket: typeof WebSocket;
    readonly Client: new (options: ViewerClientOptions<Client>) => Client;
    readonly handlers: unknown;
    readonly deviceName: string;
    readonly deviceKind: string;
    readonly returnTo: string;
    readonly operationsAccessChanged: (allowed: boolean) => void;
    readonly enableViewerRekey: boolean;
    account: string | null = null;
    deviceID: string | null = null;
    caps: unknown[] = [];
    devicePrivateKey: CryptoKey | null = null;
    devicePublicKey: Uint8Array | null = null;
    tokenIdentity: ReturnType<typeof tokenIdentityOf> = null;
    invited: InvitedBrowser | null = null;
    client: Client | null = null;

    constructor(options: SessionOptions<Client>) {
        if (!options?.config) throw new TypeError("CloudViewerSession needs a cloud config");
        this.config = options.config;
        this.fetch = options.fetch || ((url, init) => globalThis.fetch(url, init));
        this.storage = options.storage || globalThis.localStorage;
        this.indexedDB = options.indexedDB || globalThis.indexedDB;
        this.crypto = options.crypto || globalThis.crypto;
        this.now = options.now || (() => Date.now());
        this.WebSocket = options.WebSocket || globalThis.WebSocket;
        // The browser composition supplies its client subclass. Direct callers use the relay client.
        this.Client = (options.Client || CloudClient) as new (options: ViewerClientOptions<Client>) => Client;
        this.handlers = options.handlers || null;
        this.deviceName = options.deviceName || "Browser";
        const kind = options.deviceKind;
        this.deviceKind = kind === "browser" || kind === "ios" || kind === "android" ? kind : "browser";
        this.returnTo = options.returnTo || this.config.appOrigin + "/";
        this.operationsAccessChanged = typeof options.onOperationsAccess === "function" ? options.onOperationsAccess : () => {};
        this.enableViewerRekey = options.enableViewerRekey === true;
    }

    /** Where a signed-out browser is sent. A top-level navigation, so the cookie comes back. */
    signInURL() {
        return this.config.apiOrigin + "/v1/auth/oauth/start?return_to="
            + encodeURIComponent(this.returnTo);
    }

    /** Session registration mints the cookie and binds it to the viewer signing key. */
    async ensureSession(): Promise<EnsuredSession> {
        this.operationsAccessChanged(false);
        const existing = await json(this.fetch, this.config.apiOrigin + "/v1/auth/session");
        if (existing.status === 200 && hasSessionIdentity(existing.body)) {
            const restored = await this.restoreDeviceKey(existing.body.device_id);
            if (restored) {
                this.operationsAccessChanged(existing.body.operations_access === true);
                this.account = existing.body.account_id;
                this.deviceID = existing.body.device_id;
                this.caps = await this.readCapabilities();
                return { state: "ready", accountID: this.account, deviceID: this.deviceID };
            }
            // A cookie without its signing key cannot open a relay connection.
        } else if (!sessionRefused(existing, "no_session")) {
            throw responseError(existing, "session_unavailable",
                "Clawdline could not check this browser's session", sessionFailureIsTerminal(existing));
        }
        // The invitation cookie uses its own route and never registers an account device.
        if (this.adoptedInvitation() && await this.invitedSession()) {
            return { state: "ready", accountID: this.account!, deviceID: this.deviceID!, invited: this.invited! };
        }

        const pair = await this.crypto.subtle.generateKey(
            { name: "Ed25519" }, false, ["sign", "verify"]);
        const publicKey = new Uint8Array(await this.crypto.subtle.exportKey("raw", pair.publicKey));
        const created = await json(this.fetch, this.config.apiOrigin + "/v1/auth/session", {
            method: "POST",
            headers: { "content-type": "application/json" },
            body: JSON.stringify({
                kind: this.deviceKind, name: this.deviceName,
                public_key: bytesToBase64(publicKey), caps: VIEWER_CAPABILITIES
            })
        });
        const createdError = record(created.body?.error);
        if (created.status === 409 && createdError && createdError.code === "device_limit_reached") {
            const details = record(createdError.details);
            const limit = wholeNumber(details?.limit);
            const tier = typeof details?.tier === "string" ? details.tier : "current plan";
            return {
                state: "device_limit_reached",
                tier: tier,
                limit: limit !== null && limit >= 0 ? limit : null,
                message: typeof createdError.message === "string"
                    ? createdError.message : "The viewer-device limit has been reached"
            };
        }
        if (sessionRefused(created, "no_login_ticket")) return { state: "sign_in", url: this.signInURL() };
        if ((created.status !== 200 && created.status !== 201) || !hasSessionIdentity(created.body)) {
            throw responseError(created,
                created.status >= 500 ? "session_unavailable" : "session_failed",
                "Clawdline could not create this browser's session", sessionFailureIsTerminal(created));
        }
        this.operationsAccessChanged(created.body.operations_access === true);
        this.account = created.body.account_id;
        this.deviceID = created.body.device_id;
        this.caps = Array.isArray(created.body.caps) ? created.body.caps : VIEWER_CAPABILITIES;
        this.devicePrivateKey = pair.privateKey;
        this.devicePublicKey = publicKey;
        await storeCryptoKey(DEVICE_KEY + ":" + this.deviceID, pair.privateKey, this.indexedDB);
        // The public half is recorded beside it because an Ed25519 CryptoKey that cannot be
        // exported cannot be asked for its public key either, and pairing has to state it.
        this.storage.setItem(DEVICE_PUBLIC_KEY + ":" + this.deviceID, bytesToBase64(publicKey));
        return { state: "ready", accountID: this.account, deviceID: this.deviceID };
    }

    /** Whether this browser ever adopted an invitation. Storage that cannot be read says no. */
    adoptedInvitation() {
        try { return Boolean(this.storage && this.storage.getItem(INVITED_DEVICE)); } catch (e) { return false; }
    }

    /** Whether this browser holds an invited session it can use; sets account, device and machine. */
    async invitedSession() {
        const got = await json(this.fetch, this.config.apiOrigin + "/v1/pairing/browser-invites/session");
        if (got.status !== 200 || !hasSessionIdentity(got.body) || typeof got.body.machine_id !== "string"
            || !got.body.machine_id) return false;
        if (!(await this.restoreDeviceKey(got.body.device_id))) return false;
        this.account = got.body.account_id;
        this.deviceID = got.body.device_id;
        this.invited = {
            machineID: got.body.machine_id,
            machineName: typeof got.body.machine_name === "string" ? got.body.machine_name : "",
            expiresAt: typeof got.body.expires_at === "string" ? got.body.expires_at : null
        };
        this.caps = await this.readCapabilities();
        return true;
    }

    /** Store the invited device and verified machine binding under the ordinary pairing keys. */
    async adoptInvitedBrowser(result: JoinResult) {
        const handover = result.handover;
        const signing = base64ToBytes(handover.machineSigningKey);
        if (handover.machineFingerprint && (await ed25519Fingerprint(signing)) !== handover.machineFingerprint) {
            throw pairingError("fingerprint_mismatch", "the machine's signing key does not match its fingerprint");
        }
        this.account = result.accountID;
        this.deviceID = result.deviceID;
        this.devicePrivateKey = result.devicePrivateKey;
        this.devicePublicKey = result.devicePublicKey;
        await storeCryptoKey(DEVICE_KEY + ":" + this.deviceID, result.devicePrivateKey, this.indexedDB);
        this.storage.setItem(DEVICE_PUBLIC_KEY + ":" + this.deviceID, bytesToBase64(result.devicePublicKey));
        const machineID = result.machineID;
        await storePairingCryptoKeys({
            masterName: this.machineMasterKeyName(machineID),
            masterKeyIDName: this.machineMasterKeyIDName(machineID),
            masterKey: await importMasterSecret(base64ToBytes(handover.masterSecret)),
            keyID: handover.keyID,
            senderName: this.machineSenderKeyName(machineID, machineID),
            senderKey: await importSenderPublicKey(signing),
            bindingName: this.machineBindingName(machineID),
            binding: { v: 1, machineID: machineID, senderID: machineID, keyID: handover.keyID, legacy: false,
                epoch: pairingKeyEpoch(handover.keyID) },
            preserve: { masterName: this.masterKeyName(),
                masterKeyIDName: this.masterKeyIDName(),
                senderName: this.senderKeyName(machineID) }
        }, this.indexedDB);
        this.invited = { machineID: machineID, machineName: result.machineName || "", expiresAt: result.expiresAt || null };
        this.storage.setItem(INVITED_DEVICE, this.deviceID);
    }

    /** Safe metadata available only under the still-live, fresh OAuth login ticket. */
    async recoveryDevices() {
        const listed = await json(this.fetch,
            this.config.apiOrigin + "/v1/auth/recovery/devices");
        if (listed.status !== 200 || !listed.body || !Array.isArray(listed.body.devices)) {
            throw responseError(listed, "device_recovery_failed",
                "Clawdline could not read the viewer devices using your slots", listed.status < 500);
        }
        const devices = listed.body.devices.map(function (value: unknown) {
            const device = record(value);
            if (!device || typeof device.id !== "string" || typeof device.name !== "string") {
                throw bootError("bad_recovery_response", "Clawdline returned an unusable device list", {
                    terminal: true
                });
            }
            return {
                id: device.id,
                name: device.name,
                kind: typeof device.kind === "string" ? device.kind : "browser",
                created_at: typeof device.created_at === "string" ? device.created_at : null,
                last_seen_at: typeof device.last_seen_at === "string" ? device.last_seen_at : null
            };
        });
        return {
            tier: typeof listed.body.tier === "string" ? listed.body.tier : "current plan",
            limit: wholeNumber(listed.body.limit),
            active: wholeNumber(listed.body.active) ?? devices.length,
            devices: devices
        };
    }

    async revokeRecoveryDevice(deviceID: string) {
        if (typeof deviceID !== "string" || !deviceID) {
            throw bootError("bad_recovery_device", "Choose a viewer device to revoke", { terminal: true });
        }
        const revoked = await json(this.fetch,
            this.config.apiOrigin + "/v1/auth/recovery/devices/" + encodeURIComponent(deviceID),
            { method: "DELETE" });
        if (revoked.status !== 200 || !revoked.body || revoked.body.status !== "revoked") {
            throw responseError(revoked, "device_recovery_failed",
                "Clawdline could not revoke that viewer device", revoked.status < 500);
        }
        return revoked.body;
    }

    async restoreDeviceKey(deviceID: string) {
        const key = await loadCryptoKey(DEVICE_KEY + ":" + deviceID, this.indexedDB);
        if (!key) return false;
        const stored = this.storage.getItem(DEVICE_PUBLIC_KEY + ":" + deviceID);
        if (!stored) return false;
        this.devicePrivateKey = key;
        this.devicePublicKey = base64ToBytes(stored);
        return true;
    }

    /** Read current grants and detect revocation on every boot. */
    async readCapabilities(): Promise<unknown[]> {
        const listed = await json(this.fetch, this.config.apiOrigin + "/v1/devices");
        if (refused(listed.status)) throw bootError("revoked", "this viewer device is not authorized");
        if (listed.status !== 200 || !listed.body || !Array.isArray(listed.body.devices)) {
            throw bootError("devices_failed", "the device list could not be read");
        }
        const row = (listed.body.devices as unknown[]).map(record).find((device) => device?.id === this.deviceID);
        if (!row) throw bootError("revoked", "this viewer device is no longer registered");
        if (row.revoked_at) throw bootError("revoked", "this viewer device has been revoked");
        return Array.isArray(row.caps) ? row.caps : [];
    }

    async deviceToken() {
        const minted = await json(this.fetch, this.config.apiOrigin + "/v1/tokens/device",
            { method: "POST" });
        if (refused(minted.status)) {
            throw bootError("revoked", "the control plane refused this device's token");
        }
        if (minted.status !== 200 || !minted.body || typeof minted.body.token !== "string") {
            throw bootError("token_failed", "the device token could not be minted");
        }
        // The epochs the token was minted under: the owner-diagnostics read proof names them
        // (`cloud/health-owner/proof.ts`). Absent or malformed reads as unknown, never as 0.
        this.tokenIdentity = tokenIdentityOf(minted.body.identity);
        return {
            token: minted.body.token,
            expiresAt: typeof minted.body.expires_at === "string" ? Date.parse(minted.body.expires_at) : NaN,
            relayURL: typeof minted.body.relay_url === "string"
                ? minted.body.relay_url : this.config.relayURL
        };
    }

    masterKeyName() { return "clawdline.master:" + this.account; }
    masterKeyIDName() { return "clawdline.master-key-id:" + this.account; }
    senderKeyName(sender: string) { return "clawdline.sender:" + this.account + ":" + sender; }
    machineMasterKeyName(machine: string) {
        return "clawdline.machine-master:" + this.account + ":" + encodeURIComponent(machine);
    }
    machineMasterKeyIDName(machine: string) {
        return "clawdline.machine-master-key-id:" + this.account + ":" + encodeURIComponent(machine);
    }
    machineSenderKeyName(machine: string, sender: string) {
        return "clawdline.machine-sender:" + this.account + ":" + encodeURIComponent(machine)
            + ":" + encodeURIComponent(sender);
    }
    machineBindingName(machine: string) {
        return "clawdline.machine-binding:" + this.account + ":" + encodeURIComponent(machine);
    }

    async accountKey() {
        return (await loadCryptoKey(this.masterKeyName(), this.indexedDB)) || null;
    }

    async accountKeyID() {
        return await loadCryptoKeyID(this.masterKeyIDName(), this.indexedDB);
    }

    /** One exact machine/content/sender tuple, or null for a pre-scoping browser. */
    async machinePairing(machine: string) {
        let binding = await loadPairingBinding(this.machineBindingName(machine), this.indexedDB);
        if (!binding) return null;
        const senderName = binding.legacy
            ? this.senderKeyName(binding.senderID)
            : this.machineSenderKeyName(machine, binding.senderID);
        let senderKey: CryptoKey | null | undefined = await loadCryptoKey(senderName, this.indexedDB);
        let masterKey: CryptoKey | null | undefined;
        if (binding.legacy) {
            const legacy = masterKeyConnection(await this.accountKey(), await this.accountKeyID());
            masterKey = legacy.masterKeys[binding.keyID];
        } else {
            const snapshot = await loadMachineCryptoState({
                bindingName: this.machineBindingName(machine),
                masterName: this.machineMasterKeyName(machine),
                masterKeyIDName: this.machineMasterKeyIDName(machine), senderName: senderName
            }, this.indexedDB);
            // A concurrent explicit pairing may have changed the pin's storage name. Ask again
            // on the next operation, rather than mixing two pairing generations.
            if (!snapshot.bindingName || snapshot.bindingName.senderID !== binding.senderID) {
                throw bootError("machine_key_incomplete", "machine pairing changed during lookup");
            }
            binding = snapshot.bindingName;
            senderKey = snapshot.senderName;
            if (snapshot.masterKeyIDName === binding.keyID) masterKey = snapshot.masterName;
        }
        if (!masterKey || !senderKey) {
            throw bootError("machine_key_incomplete",
                "This browser's pairing for the selected machine is incomplete. "
                + "Start the Pair a Browser flow on that machine, then try again.");
        }
        return { machineID: binding.machineID, senderID: binding.senderID,
            keyID: binding.keyID, masterKey: masterKey, senderKey: senderKey,
            legacy: binding.legacy, epoch: binding.epoch === undefined && binding.keyID === "ms-1"
                ? 1 : binding.epoch, revision: binding.revision };
    }

    async persistMachineRekey(pairing: RekeyPairing, state: RekeyState, operation: string, valid: () => boolean) {
        let masterKey = await importMasterSecret(state.key);
        const binding = await adoptMachineRekey({
            bindingName: this.machineBindingName(pairing.machineID),
            masterName: this.machineMasterKeyName(pairing.machineID),
            masterKeyIDName: this.machineMasterKeyIDName(pairing.machineID),
            expected: pairing, masterKey: masterKey, keyID: state.key_id, epoch: state.epoch,
            operation: operation, valid: valid
        }, this.indexedDB);
        if (!binding) throw bootError("machine_key_incomplete", "machine rekey did not return a binding");
        return Object.assign({}, pairing, { keyID: binding.keyID, epoch: binding.epoch, masterKey: masterKey });
    }

    /** Pin a legacy pairing only after the client verified a signed machine envelope. */
    async bindLegacyMachine(machine: string, sender: string, observedKeyID: string) {
        const connection = masterKeyConnection(await this.accountKey(), await this.accountKeyID());
        const senderKey = await loadCryptoKey(this.senderKeyName(sender), this.indexedDB);
        if (!connection.masterKeys[observedKeyID] || !senderKey) {
            throw bootError("machine_pairing_required", "this machine has no complete pairing");
        }
        const binding: PairingBinding = { v: 1, machineID: machine, senderID: sender,
            keyID: observedKeyID, legacy: true };
        await storePairingBinding(this.machineBindingName(machine), binding, this.indexedDB);
        return { machineID: machine, senderID: sender, keyID: observedKeyID,
            masterKey: connection.masterKeys[observedKeyID], senderKey: senderKey, legacy: true };
    }

    /** Request a routing handle and claim nonce, then build the local offer. */
    async startPairing(durable = false): Promise<PendingPairing> {
        if (!this.devicePublicKey) throw bootError("no_device_key", "no viewer device key yet");
        const fingerprint = await ed25519Fingerprint(this.devicePublicKey);
        const started = await json(this.fetch, this.config.apiOrigin + "/v1/pairing/start", {
            method: "POST",
            headers: { "content-type": "application/json" },
            body: JSON.stringify({ fingerprint: fingerprint })
        });
        if (refused(started.status)) throw bootError("revoked", "pairing was refused");
        if (started.status !== 200 || typeof started.body?.pairing_id !== "string" ||
            !started.body.pairing_id || typeof started.body.claim_nonce !== "string" || typeof started.body.expires_at !== "string") {
            throw bootError("pairing_failed", "the control plane would not start a pairing");
        }
        const expiresAt = Date.parse(started.body.expires_at);
        const made = await createPairingOffer({
            pairingID: started.body.pairing_id,
            claimNonce: started.body.claim_nonce,
            accountID: this.account!,
            deviceID: this.deviceID!,
            signingPublicKey: this.devicePublicKey,
            expiresAt: expiresAt,
            durable: durable
        });
        return {
            pairingID: started.body.pairing_id,
            claimNonce: started.body.claim_nonce,
            expiresAt: expiresAt,
            fingerprint: fingerprint,
            offer: made.offer,
            fragment: made.fragment,
            ephemeralPrivateKey: made.ephemeralPrivateKey,
            wrappedPrivateKey: made.wrappedPrivateKey
        };
    }

    /** Relay the offer sealed with the machine QR secret, which stays on this device. */
    async acceptPairingInvitation(invitation: PairingInvitation, pending: PendingPairing) {
        const sealed = await encryptPairingOfferForInvitation(invitation, pending.fragment);
        const accepted = await json(
            this.fetch, this.config.apiOrigin + "/v1/pairing/invitations/accept", {
                method: "POST",
                headers: { "content-type": "application/json" },
                body: JSON.stringify({
                    invitation_id: invitation.invitation_id,
                    secret_hash: sealed.secretHash,
                    encrypted_offer: sealed.encryptedOffer
                })
            });
        if (accepted.status === 403) {
            throw pairingError("wrong_invitation", "that QR does not belong to this account or machine");
        }
        if (accepted.status === 409) {
            throw pairingError("invitation_expired", "that QR has expired or was already scanned");
        }
        if (accepted.status !== 200 || !accepted.body || accepted.body.status !== "delivered") {
            throw pairingError("invitation_failed", "the encrypted pairing offer could not be delivered");
        }
        return pending;
    }

    /** Claim the handover and pin its keys locally without exporting them. */
    async claimPairing(pending: PendingPairing) {
        let claimed: APIResponse;
        try {
            claimed = await json(this.fetch, this.config.apiOrigin + "/v1/pairing/claim", {
                method: "POST",
                headers: { "content-type": "application/json" },
                body: JSON.stringify({
                    pairing_id: pending.pairingID, claim_nonce: pending.claimNonce
                })
            });
        } catch (error) {
            if (!(error instanceof TypeError)) throw error;
            throw pairingError("pairing_claim_unavailable", "the pairing claim connection was interrupted");
        }
        if (claimed.status === 502 || claimed.status === 503 || claimed.status === 504) {
            throw pairingError("pairing_claim_unavailable", "the pairing claim gateway is temporarily unavailable");
        }
        if (claimed.status !== 200 || !claimed.body || typeof claimed.body.ciphertext !== "string") {
            // A 202 means the machine has not delivered the handover yet.
            const code = record(claimed.body?.error)?.code;
            if (claimed.status === 202 || code === "pairing_pending") {
                throw pairingError("pairing_unfinished", "the machine has not answered that offer yet");
            }
            if (code === "pairing_expired") {
                throw pairingError("pairing_expired", "that pairing offer has expired");
            }
            if (code === "wrong_claimant") {
                throw pairingError("wrong_claimant", "that pairing is not this device's to claim");
            }
            if (code === "unknown_pairing") {
                throw pairingError("pairing_gone", "that pairing has already been claimed");
            }
            throw pairingError("pairing_failed", "that pairing could not be claimed");
        }
        let wrapper: unknown;
        try {
            wrapper = JSON.parse(new TextDecoder().decode(base64ToBytes(claimed.body.ciphertext)));
        } catch (e) {
            throw pairingError("bad_wrapper", "the handover blob is not a pairing wrapper");
        }
        const opened = await openPairingHandover({
            wrapper: wrapper,
            offer: pending.offer as Parameters<typeof openPairingHandover>[0]["offer"],
            ephemeralPrivateKey: pending.ephemeralPrivateKey,
            senderDeviceID: claimed.body.sender_device_id as string | undefined,
            nowMilliseconds: this.now()
        });
        if (opened.accountID !== this.account) {
            throw pairingError("wrong_account", "that handover is for another account");
        }
        const senderKey = await importSenderPublicKey(opened.machineSigningKey);
        await storePairingCryptoKeys({
            masterName: this.machineMasterKeyName(opened.machineID),
            masterKeyIDName: this.machineMasterKeyIDName(opened.machineID),
            masterKey: opened.masterKey,
            keyID: opened.keyID,
            senderName: this.machineSenderKeyName(opened.machineID, opened.machineDeviceID),
            senderKey: senderKey,
            bindingName: this.machineBindingName(opened.machineID),
            binding: { v: 1, machineID: opened.machineID, senderID: opened.machineDeviceID,
                keyID: opened.keyID, legacy: false,
                epoch: pairingKeyEpoch(opened.keyID) },
            // Compatibility aliases are written only if no old account key exists. `put` is
            // deliberately forbidden for an existing alias: pairing AWS must not evict the Mac.
            preserve: { masterName: this.masterKeyName(),
                masterKeyIDName: this.masterKeyIDName(),
                senderName: this.senderKeyName(opened.machineDeviceID) }
        }, this.indexedDB);
        // A client still running may have been told "no pairing" for this machine a moment ago.
        if (this.client && typeof this.client.forgetMachinePairingAnswer === "function") {
            this.client.forgetMachinePairingAnswer(opened.machineID);
        }
        return opened;
    }

    /** Everything above, in the one order that works, ending in a started CloudClient. */
    async connect(): Promise<ConnectOutcome<Client>> {
        const session = await this.ensureSession();
        if (session.state !== "ready") return session;
        const master = await this.accountKey();
        if (!master) return { state: "pairing_required", accountID: this.account! };
        const keyConnection = masterKeyConnection(master, await this.accountKeyID());
        const token = await this.deviceToken();
        const previous = this.client;
        const client = new this.Client({
            relayURL: token.relayURL,
            deviceToken: token.token,
            devicePrivateKey: this.devicePrivateKey,
            devicePublicKey: this.devicePublicKey,
            enableViewerRekey: this.enableViewerRekey,
            persistMachineRekey: (pairing, state, operation, valid) => this.persistMachineRekey(pairing, state, operation, valid),
            deviceID: this.deviceID!,
            account: this.account!,
            keyID: keyConnection.keyID,
            masterKeys: keyConnection.masterKeys,
            resolveMachinePairing: (machine) => this.machinePairing(machine),
            resolveSenderKey: (sender) => loadCryptoKey(this.senderKeyName(sender), this.indexedDB),
            bindLegacyMachine: (machine, sender, keyID) => this.bindLegacyMachine(machine, sender, keyID),
            // Use the granted capability from the current device record.
            allowWrites: this.caps.indexOf("send_prompt") >= 0,
            nextSequence: durableSequence(this.storage, SEQUENCE_KEY + ":" + this.deviceID, this.indexedDB),
            descriptorStorage: this.storage,
            // The Mac chosen under Devices to transcribe dictation, remembered per browser.
            voiceHostStorage: this.storage,
            // Web Locks let one tab of a device write the stored event rows.
            viewerEvents: viewerEventLogFor(this.storage, this.account!, this.deviceID!, {
                locks: globalThis.navigator && globalThis.navigator.locks || null }),
            webBuild: this.config && typeof this.config.build === "string" ? this.config.build : "",
            WebSocket: this.WebSocket,
            handlers: this.handlers,
            // Keep the selected conversation until its own retained channel is replayed.
            resumeFrom: previous
        });
        // During token renewal the previous authenticated socket remains usable. Do not replace
        // the header's live state with "connecting" merely because its successor is warming up.
        await client.start({ quiet: !!(previous && previous.ready && previous.continuityUnproven !== true) });
        try {
            await client.whenReady();
        } catch (error) {
            client.stop();
            throw error;
        }
        this.client = client;
        return {
            state: "connected", client: client, previous: previous,
            expiresAt: token.expiresAt,
            // Prefer the relay's remaining duration to the device wall clock.
            renewInMs: typeof client._tokenRemainingMs === "function" ? client._tokenRemainingMs() : null
        };
    }
}

function bytesToBase64(bytes: Uint8Array) {
    let binary = "";
    for (let i = 0; i < bytes.length; i += 1) binary += String.fromCharCode(bytes[i]);
    return btoa(binary);
}

function base64ToBytes(text: string) {
    const binary = atob(text);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
    return bytes;
}

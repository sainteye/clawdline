import { cloudClientPart1 } from "./cloud-client-lifecycle.ts"
import { cloudClientPart2 } from "./cloud-client-snapshots.ts"
import { cloudClientPart3 } from "./cloud-client-requests.ts"
import { cloudClientPart4 } from "./cloud-client-reads.ts"
import { cloudClientPart5 } from "./cloud-client-commands.ts"
import { ViewerRekey, cloneMachineOfflineMap, RELAY_SUBSCRIPTION_LIMIT, SUBSCRIPTION_IDLE_MS, CloudTrail, ViewerEventLog, READ_TIMEOUT_MS, SESSION_SNAPSHOT_SETTLE_MS, SESSION_SNAPSHOT_TIMEOUT_MS, SESSION_SNAPSHOT_RETRY_MS, SESSION_SNAPSHOT_ROWS_GRACE_MS, SESSION_REFRESH_WAIT_MS, IMAGE_READS_IN_FLIGHT, ACK_TIMEOUT_MS, STATUS_PROBE_TIMEOUT_MS, TAB_ID, cloudError, socketURL } from "./cloud-client-shared.ts"
export { MACHINE_REPLY_SESSION, imageAnswerBytes, readKey } from "./cloud-client-shared.ts"

const keyRingFields = [
    "masterKeys", "machinePairings", "senderKeys", "storeSenderKeys", "senderKeyAbsent",
    "senderKeyLookups", "pairingAbsent", "pairingIncomplete", "pairingSeen", "pairingLookups",
    "unpairedMachines", "pairingGeneration", "machineKeyScoping", "resolveMachinePairing", "resolveSenderKey",
] as const
const subscriptionFields = ["pendingSubscriptions", "socketSubscriptions", "subscriptionHolds", "subscriptionFrames", "resubscribes"] as const

type CloudClientFields = Record<typeof keyRingFields[number] | typeof subscriptionFields[number], any>

type CloudClientParts = typeof cloudClientPart1 & typeof cloudClientPart2 & typeof cloudClientPart3
    & typeof cloudClientPart4 & typeof cloudClientPart5

export interface CloudClient extends CloudClientParts, CloudClientFields {}

export class CloudClient {
    url: string
    deviceToken: any
    devicePrivateKey: any
    deviceID: any
    account: any
    descriptorStorage: any
    voiceHostStorage: any
    selectionTransportIdentity: string
    keyID: any
    bindLegacyMachine: any
    allowWrites: boolean
    nextSequence: any
    WebSocket: any
    handlers: any
    now: () => number
    socket: any = null
    ready = false
    connectionAnnounced = false
    listeners: Set<any> = new Set()
    subscriptionLimit: number
    subscriptionIdleMs: number
    subscriptionLeases: any
    lifecycle: any = null
    retired = false
    continuityUnproven = false
    successor: any = null
    successorWaiters: any[] = []
    tokenLifetimeMs: any = null
    socketOpenedAt: any = null
    resumedFrom: any
    sessionSnapshots: Map<any, any>
    sessionSequenceByKey: Map<any, any>
    sessionInventoryByMachine: Map<any, any>
    transcriptSnapshots: Map<any, any> = new Map()
    orchestratorSnapshots: Map<any, any> = new Map()
    // Schedule and snippet reads can populate orchestratorSnapshots before an orch/ envelope.
    orchestratorReceived: Set<any> = new Set()
    orchestratorHeld: Set<any>
    machineObservedAt: Map<any, any>
    placeRoutes: Map<any, any>
    voiceHostChoice: string | null
    readWaiters: Map<any, any> = new Map()
    imageCache!: any
    machineOffline!: Map<any, any>
    imageReadsInFlight!: number
    imageReadQueue: any[] = []
    imageReadsRunning = 0
    readTimeoutMs!: number
    setTimeout!: any
    clearTimeout!: any
    readyWaiters: any[] = []
    sequenceBySender: Map<any, any> = new Map()
    realignSequenceByChannel: Map<any, any> = new Map()
    messageChain: Promise<any> = Promise.resolve()
    trail!: any
    macCapabilities!: Set<any>
    machineFeatures!: Map<any, any>
    machineFeatureSequence!: Map<any, any>
    sessionRecovery: Map<any, any> = new Map()
    sessionRecoveryAsked: Set<any> = new Set()
    sessionSnapshotTimeoutMs!: number
    sessionSnapshotRetryMs!: number
    sessionRowsGraceMs!: number
    sessionSnapshotSettleMs!: number
    sessionRefreshWaitMs!: number
    // A frame after renewalProbe proves a predecessor still hears the relay.
    framesHeard = 0
    renewalProbe: any = null
    // Only this socket's rows and inventories prove that its recovery is complete.
    sessionKeysHeard: Set<any> = new Set()
    inventoriesHeard: Set<any> = new Set()
    sessionsAtMs!: number
    envelopeOpened!: boolean
    // Learned unknown_command refusals expire on renewal or an authenticated capability change.
    machineLacks: Map<any, any> = new Map()
    viewerEvents!: any
    viewerEventDelivery!: boolean
    viewerEventTimers!: any
    viewerEventTimer: any = null
    viewerEventsOff: any = null
    lastViewerDelivery: any = null
    webBuild!: string
    readyAt: any = null
    opensSinceReady: Map<any, any> = new Map()
    keyRing!: any
    viewerVerified!: Map<any, any>
    machineDescriptors!: Map<any, any>
    pendingBySequence: Map<any, any> = new Map()
    lastRelayError: any = null
    closedFailure: any = null
    ackTimeoutMs!: number
    statusProbeTimeoutMs!: number
    tabID!: any
    BroadcastChannel!: any
    tabChannel: any = null
    viewerRekey!: any
    healthResume: any = null
    classicSessionMachine?: any

    constructor(options?: any) {
        options = options || {};
        if (!options.relayURL) throw new TypeError("CloudClient needs relayURL");
        if (!options.deviceToken) throw new TypeError("CloudClient needs a device token");
        this.url = socketURL(options.relayURL);
        this.deviceToken = options.deviceToken;
        this.devicePrivateKey = options.devicePrivateKey || null;
        if (this.devicePrivateKey && this.devicePrivateKey.extractable !== false) {
            throw new TypeError("the device private key must be non-extractable");
        }
        this.deviceID = options.deviceID || null;
        this.account = options.account || null;
        // Display metadata is cached independently of authenticated routing.
        this.descriptorStorage = options.descriptorStorage || null;
        this.voiceHostStorage = options.voiceHostStorage || null;
        // Credential rotation preserves the viewer identity.
        this.selectionTransportIdentity = ["cloud", this.url, this.account || "",
            this.deviceID || ""].join("\u0000");
        this.keyID = options.keyID || "ms-1";
        this.bindLegacyMachine = options.bindLegacyMachine || null;
        const initialMachineKeyScoping = !!(options.resolveMachinePairing || this.bindLegacyMachine ||
            options.machinePairings);
        this.allowWrites = options.allowWrites === true;
        this.nextSequence = options.nextSequence || null;
        if (this.allowWrites && typeof this.nextSequence !== "function") {
            throw new TypeError("write-enabled CloudClient needs a durable nextSequence() provider");
        }
        this.WebSocket = options.WebSocket || globalThis.WebSocket;
        this.handlers = options.handlers || null;
        this.now = typeof options.now === "function" ? options.now : Date.now;
        this.subscriptionLimit = options.subscriptionLimit || RELAY_SUBSCRIPTION_LIMIT;
        this.subscriptionIdleMs = options.subscriptionIdleMs || SUBSCRIPTION_IDLE_MS;
        this.subscriptionLeases = this._createSubscriptionLeases();
        // Compare elapsed time with the relay's token lifetime, without comparing clocks.
        // The same account and device may carry retained rows across renewal. Waiters and replay floors stay
        // on their socket.
        const prior = options.resumeFrom;
        const sameViewer = prior instanceof CloudClient && !!this.account && !!this.deviceID
            && prior.account === this.account && prior.deviceID === this.deviceID;
        this.resumedFrom = sameViewer ? prior : null;
        this.sessionSnapshots = new Map(this.resumedFrom?.sessionSnapshots);
        this.sessionSequenceByKey = new Map(this.resumedFrom?.sessionSequenceByKey);
        this.sessionInventoryByMachine = new Map();
        if (sameViewer) prior.sessionInventoryByMachine.forEach((inventory?: any, machine?: any) => {
            this.sessionInventoryByMachine.set(machine,
                { sequence: inventory.sequence, ids: new Set(inventory.ids) });
        });
        this.orchestratorHeld = new Set(this.resumedFrom?.orchestratorHeld);
        if (sameViewer) this._carryOrchestrators(prior);
        // Authenticated observations can guide selection; they are not presence leases.
        this.machineObservedAt = new Map(this.resumedFrom?.machineObservedAt);
        // Open Project sheets can still reference routes read before token renewal.
        this.placeRoutes = new Map(this.resumedFrom?.placeRoutes);
        // A page's voice choice survives denied storage writes.
        this.voiceHostChoice = sameViewer && typeof prior.voiceHostChoice === "string"
            ? prior.voiceHostChoice : null;
        this._initReadState(options, prior, sameViewer, initialMachineKeyScoping);
    }

    _initReadState(options: any, prior: any, sameViewer: boolean, initialMachineKeyScoping: boolean) {
        // Immutable image bytes and their cache are shared across the same viewer's renewal.
        this.imageCache = sameViewer && prior.imageCache && prior.imageCache.entries instanceof Map
            ? prior.imageCache : { entries: new Map(), bytes: 0 };
        this.machineOffline = cloneMachineOfflineMap(sameViewer ? prior.machineOffline : null);
        this.imageReadsInFlight = options.imageReadsInFlight || IMAGE_READS_IN_FLIGHT;
        this.readTimeoutMs = options.readTimeoutMs || READ_TIMEOUT_MS;
        this.setTimeout = options.setTimeout || globalThis.setTimeout.bind(globalThis);
        this.clearTimeout = options.clearTimeout || globalThis.clearTimeout.bind(globalThis);
        // Renew the viewer's diagnostic trail, leaving pending sequences on their socket.
        this.trail = options.trail
            || (sameViewer && prior.trail instanceof CloudTrail ? prior.trail : new CloudTrail());
        this.macCapabilities = new Set(this.resumedFrom?.macCapabilities);
        this.machineFeatures = new Map(this.resumedFrom?.machineFeatures);
        this.machineFeatureSequence = new Map(this.resumedFrom?.machineFeatureSequence);
        this.sessionSnapshotTimeoutMs = options.sessionSnapshotTimeoutMs || SESSION_SNAPSHOT_TIMEOUT_MS;
        this.sessionSnapshotRetryMs = options.sessionSnapshotRetryMs || SESSION_SNAPSHOT_RETRY_MS;
        this.sessionRowsGraceMs = options.sessionRowsGraceMs || SESSION_SNAPSHOT_ROWS_GRACE_MS;
        this.sessionSnapshotSettleMs = options.sessionSnapshotSettleMs || SESSION_SNAPSHOT_SETTLE_MS;
        this.sessionRefreshWaitMs = options.sessionRefreshWaitMs || SESSION_REFRESH_WAIT_MS;
        this.sessionsAtMs = sameViewer && Number.isFinite(prior.sessionsAtMs) ? prior.sessionsAtMs : 0;
        // A read request alone cannot prove the viewer can open a machine's envelopes.
        this.envelopeOpened = sameViewer && prior.envelopeOpened === true;
        // Only a log handed in by the composition root enables delivery timers.
        const handedLog = options.viewerEvents instanceof ViewerEventLog;
        this.viewerEvents = handedLog ? options.viewerEvents
            : sameViewer && prior.viewerEvents instanceof ViewerEventLog ? prior.viewerEvents
                : new ViewerEventLog();
        this.viewerEventDelivery = handedLog || (sameViewer && prior.viewerEventDelivery === true);
        this.viewerEventTimers = options.viewerEventTimers
            || (sameViewer && prior.viewerEventTimers)
            || { setTimeout: (fn?: any, ms?: any) => {
                const timer = globalThis.setTimeout(fn, ms);
                // Under node a pending delivery must not hold a finished suite open.
                if (timer && typeof timer.unref === "function") timer.unref();
                return timer;
            }, clearTimeout: globalThis.clearTimeout.bind(globalThis) };
        this.webBuild = typeof options.webBuild === "string" ? options.webBuild.slice(0, 64)
            : sameViewer && typeof prior.webBuild === "string" ? prior.webBuild : "";
        this.keyRing = this._createKeyRing(options, initialMachineKeyScoping, sameViewer ? prior._keys() : null);
        this.viewerVerified = new Map(this.resumedFrom?.viewerVerified);
        this.machineDescriptors = sameViewer
            ? new Map(prior.machineDescriptors) : this._loadMachineDescriptors();
        this.ackTimeoutMs = options.ackTimeoutMs || ACK_TIMEOUT_MS;
        this.statusProbeTimeoutMs = options.statusProbeTimeoutMs || STATUS_PROBE_TIMEOUT_MS;
        this.tabID = options.tabID || TAB_ID;
        this.BroadcastChannel = options.BroadcastChannel !== undefined
            ? options.BroadcastChannel : globalThis.BroadcastChannel;
        this.viewerRekey = options.enableViewerRekey === true && options.persistMachineRekey
            ? new ViewerRekey({ account: this.account, viewer: this.deviceID,
                signing: this.devicePrivateKey, viewerKey: options.devicePublicKey,
                now: this.now, setTimeout: this.setTimeout, clearTimeout: this.clearTimeout,
                send: (raw?: any) => {
                    if (!this.ready || !this.socket || this.socket.readyState !== 1) {
                        throw cloudError("offline", "the cloud connection is not ready");
                    }
                    this.socket.send(raw);
                },
                persist: options.persistMachineRekey,
                changed: (machine?: any) => this._forgetPairingAnswer(machine),
                adopted: (pairing?: any) => this._resumeMachineAfterRekey(pairing)
            }) : null;
    }
}

for (const part of [cloudClientPart1, cloudClientPart2, cloudClientPart3, cloudClientPart4, cloudClientPart5]) {
    for (const [name, value] of Object.entries(part)) {
        Object.defineProperty(CloudClient.prototype, name, { value, writable: true, configurable: true, enumerable: false })
    }
}

function forwardFields(fields: readonly string[], store: "_keys" | "_leases"): void {
    for (const field of fields) {
        Object.defineProperty(CloudClient.prototype, field, {
            configurable: true,
            get(this: CloudClient) { return this[store]()[field] },
            set(this: CloudClient, value: unknown) { this[store]()[field] = value },
        })
    }
}
forwardFields(keyRingFields, "_keys")
forwardFields(subscriptionFields, "_leases")

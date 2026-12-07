// Promoted from web/console/src/legacy/js/net/cloud-client.js.
import { cloudClientPart1 } from "./cloud-client-lifecycle.ts"
import { cloudClientPart2 } from "./cloud-client-snapshots.ts"
import { cloudClientPart3 } from "./cloud-client-requests.ts"
import { cloudClientPart4 } from "./cloud-client-reads.ts"
import { cloudClientPart5 } from "./cloud-client-commands.ts"
import { ViewerRekey, cloneMachineOfflineMap, RELAY_SUBSCRIPTION_LIMIT, SUBSCRIPTION_IDLE_MS, CloudTrail, ViewerEventLog, READ_TIMEOUT_MS, SESSION_SNAPSHOT_SETTLE_MS, SESSION_SNAPSHOT_TIMEOUT_MS, SESSION_SNAPSHOT_RETRY_MS, SESSION_SNAPSHOT_ROWS_GRACE_MS, SESSION_REFRESH_WAIT_MS, IMAGE_READS_IN_FLIGHT, ACK_TIMEOUT_MS, STATUS_PROBE_TIMEOUT_MS, TAB_ID, cloudError, socketURL } from "./cloud-client-shared.ts"
export { MACHINE_REPLY_SESSION, imageAnswerBytes, readKey } from "./cloud-client-shared.ts"

export interface CloudClient
    extends CloudClientPart1, CloudClientPart2, CloudClientPart3, CloudClientPart4, CloudClientPart5 {}

type CloudClientPart1 = typeof cloudClientPart1
type CloudClientPart2 = typeof cloudClientPart2
type CloudClientPart3 = typeof cloudClientPart3
type CloudClientPart4 = typeof cloudClientPart4
type CloudClientPart5 = typeof cloudClientPart5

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
    socket: any
    ready: boolean
    connectionAnnounced: boolean
    listeners: Set<any>
    subscriptionLimit: number
    subscriptionIdleMs: number
    subscriptionLeases: any
    lifecycle: any
    retired: boolean
    continuityUnproven: boolean
    successor: any
    successorWaiters: any[]
    tokenLifetimeMs: any
    socketOpenedAt: any
    resumedFrom: any
    sessionSnapshots: Map<any, any>
    sessionSequenceByKey: Map<any, any>
    sessionInventoryByMachine: Map<any, any>
    transcriptSnapshots: Map<any, any>
    orchestratorSnapshots: Map<any, any>
    orchestratorReceived: Set<any>
    orchestratorHeld: Set<any>
    machineObservedAt: Map<any, any>
    placeRoutes: Map<any, any>
    voiceHostChoice: string | null
    readWaiters!: Map<any, any>
    imageCache!: any
    machineOffline!: Map<any, any>
    imageReadsInFlight!: number
    imageReadQueue!: any[]
    imageReadsRunning!: number
    readTimeoutMs!: number
    setTimeout!: any
    clearTimeout!: any
    readyWaiters!: any[]
    sequenceBySender!: Map<any, any>
    realignSequenceByChannel!: Map<any, any>
    messageChain!: Promise<any>
    trail!: any
    macCapabilities!: Set<any>
    machineFeatures!: Map<any, any>
    machineFeatureSequence!: Map<any, any>
    sessionRecovery!: Map<any, any>
    sessionRecoveryAsked!: Set<any>
    sessionSnapshotTimeoutMs!: number
    sessionSnapshotRetryMs!: number
    sessionRowsGraceMs!: number
    sessionSnapshotSettleMs!: number
    sessionRefreshWaitMs!: number
    framesHeard!: number
    renewalProbe!: any
    sessionKeysHeard!: Set<any>
    inventoriesHeard!: Set<any>
    sessionsAtMs!: number
    envelopeOpened!: boolean
    machineLacks!: Map<any, any>
    viewerEvents!: any
    viewerEventDelivery!: boolean
    viewerEventTimers!: any
    viewerEventTimer!: any
    viewerEventsOff!: any
    lastViewerDelivery!: any
    webBuild!: string
    readyAt!: any
    opensSinceReady!: Map<any, any>
    keyRing!: any
    viewerVerified!: Map<any, any>
    machineDescriptors!: Map<any, any>
    pendingBySequence!: Map<any, any>
    lastRelayError!: any
    closedFailure!: any
    ackTimeoutMs!: number
    statusProbeTimeoutMs!: number
    tabID!: any
    BroadcastChannel!: any
    tabChannel!: any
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
        // Display metadata only. The route remains the opaque authenticated channel id. A full
        // PWA process restart used to forget names until the next `orch/` envelope happened to
        // realign, even though Session rows (and therefore opaque ids) had already arrived.
        this.descriptorStorage = options.descriptorStorage || null;
        this.voiceHostStorage = options.voiceHostStorage || null;
        // Deliberately excludes the short-lived viewer token. `useClient` uses this value to
        // distinguish credential rotation from a real relay/account/device replacement.
        this.selectionTransportIdentity = ["cloud", this.url, this.account || "",
            this.deviceID || ""].join("\u0000");
        this.keyID = options.keyID || "ms-1";
        this.bindLegacyMachine = options.bindLegacyMachine || null;
        var initialMachineKeyScoping = !!(options.resolveMachinePairing || this.bindLegacyMachine ||
            options.machinePairings);
        this.allowWrites = options.allowWrites === true;
        this.nextSequence = options.nextSequence || null;
        if (this.allowWrites && typeof this.nextSequence !== "function") {
            throw new TypeError("write-enabled CloudClient needs a durable nextSequence() provider");
        }
        this.WebSocket = options.WebSocket || globalThis.WebSocket;
        this.handlers = options.handlers || null;
        this.now = typeof options.now === "function" ? options.now : function () { return Date.now(); };
        this.socket = null;
        this.ready = false;
        this.connectionAnnounced = false;
        this.listeners = new Set();
        this.subscriptionLimit = options.subscriptionLimit || RELAY_SUBSCRIPTION_LIMIT;
        this.subscriptionIdleMs = options.subscriptionIdleMs || SUBSCRIPTION_IDLE_MS;
        this.subscriptionLeases = this._createSubscriptionLeases();
        // Set by `keepConnected`: where `revalidate` goes, because the socket's lifecycle lives there.
        // It answers whether a connection is on its way, which a retired client needs to know.
        this.lifecycle = null;
        // A retired client is still what the page holds until `main.js` installs its replacement, and
        // after a hidden page's socket was retired that gap is the whole reconnect. What the page asks
        // of it then — a notification tap opening its Session — runs on the client that resumed from
        // it (`_viaSuccessor`) rather than failing as `cloud_reconnecting`.
        this.retired = false;
        // Set by `keepConnected` on a socket that still says `ready` after the page was frozen past
        // the hidden grace: its replacement may not take it as a renewal (`_becameReady`).
        this.continuityUnproven = false;
        this.successor = null;
        this.successorWaiters = [];
        // The relay's own `token_expires_at - connected_at`, and when this client opened the socket
        // that number is counted from (`_tokenRemainingMs`). Durations only: no clock is compared.
        this.tokenLifetimeMs = null;
        this.socketOpenedAt = null;
        // A short-lived viewer token creates a new socket and a new CloudClient. The relay then
        // realigns one retained `s/<machine>/<session>` channel at a time, in no inventory order.
        // Starting that reconstruction from an empty Map made the first envelope look like the
        // whole account: if the phone was reading another session, `handlers.sessions` closed it
        // before that session's envelope arrived. Carry only the last-known-good session rows
        // from the same account and viewer device. Real tombstones still remove copied rows; no
        // read waiter or inbound sequence is inherited across sockets.
        var prior = options.resumeFrom;
        var sameViewer = prior instanceof CloudClient && !!this.account && !!this.deviceID
            && prior.account === this.account && prior.deviceID === this.deviceID;
        // Held only until this client is ready, when the prior one is handed this one (`_handOff`).
        this.resumedFrom = sameViewer ? prior : null;
        this.sessionSnapshots = sameViewer
            ? new Map(prior.sessionSnapshots) : new Map();
        this.sessionSequenceByKey = sameViewer
            ? new Map(prior.sessionSequenceByKey) : new Map();
        this.sessionInventoryByMachine = new Map();
        if (sameViewer) prior.sessionInventoryByMachine.forEach(function (this: any, inventory?: any, machine?: any) {
            this.sessionInventoryByMachine.set(machine,
                { sequence: inventory.sequence, ids: new Set(inventory.ids) });
        }, this);
        this.transcriptSnapshots = new Map();
        this.orchestratorSnapshots = new Map();
        // Machines whose `orch/` envelope this client has opened. orchestratorSnapshots is not that
        // list: a schedules or snippets read keeps its rows in the same map, before any `orch/`
        // envelope has come, and a page that read schedules first took the entry for the snapshot
        // and never asked for it — so it had no `app`, and a Linux machine on v1.0.9 read as
        // "version not provided" until another machine was chosen and this one chosen again
        // (2026-10-16).
        this.orchestratorReceived = new Set();
        // Machines whose `orch/` snapshot this page holds, whichever client of the same viewer heard
        // it: what `sessions.snapshot` needs to know before it adds `orchestrator` (`_holdsOrchestrator`).
        this.orchestratorHeld = new Set(sameViewer ? prior.orchestratorHeld : []);
        if (sameViewer) this._carryOrchestrators(prior);
        // This is evidence of the last authenticated envelope seen from a machine, not a
        // presence lease.  Carry it across a viewer-token renewal just like the retained
        // Session rows: it decides whether the picker may take the one-machine fast path, while
        // an older route remains available for an explicit bounded probe.
        this.machineObservedAt = sameViewer ? new Map(prior.machineObservedAt) : new Map();
        // The rows a page was handed by `places()` outlive the socket that read them: the start
        // sheet keeps its list on screen across a renewal, and a press on one of those rows used
        // to find this Map empty and die before reaching any Mac.
        this.placeRoutes = sameViewer ? new Map(prior.placeRoutes) : new Map();
        // The voice host chosen on this page. It wins over `voiceHostStorage`, so a press still
        // counts in a browser whose storage refuses to keep it.
        this.voiceHostChoice = sameViewer && typeof prior.voiceHostChoice === "string"
            ? prior.voiceHostChoice : null;
        this._initReadState(options, prior, sameViewer, initialMachineKeyScoping);
    }

    // The second half of construction: reads, recovery, keys and viewer events.
    _initReadState(options: any, prior: any, sameViewer: boolean, initialMachineKeyScoping: boolean) {
        this.readWaiters = new Map();
        // Pictures already read, by machine and artifact id. An id names one set of bytes for as long
        // as it exists (`SessionImageArtifactStore` mints a fresh UUID per import and never writes
        // another picture under it), so a transcript drawn again draws from here. Shared, not copied,
        // across a renewal: the same viewer's pictures do not change with its credential.
        this.imageCache = sameViewer && prior.imageCache && prior.imageCache.entries instanceof Map
            ? prior.imageCache : { entries: new Map(), bytes: 0 };
        // Machines the relay just said are not connected (`machine_offline`), with a window that
        // doubles while they stay so. Any live envelope from the machine ends it.
        this.machineOffline = cloneMachineOfflineMap(sameViewer ? prior.machineOffline : null);
        this.imageReadsInFlight = options.imageReadsInFlight || IMAGE_READS_IN_FLIGHT;
        this.imageReadQueue = [];
        this.imageReadsRunning = 0;
        this.readTimeoutMs = options.readTimeoutMs || READ_TIMEOUT_MS;
        this.setTimeout = options.setTimeout || globalThis.setTimeout.bind(globalThis);
        this.clearTimeout = options.clearTimeout || globalThis.clearTimeout.bind(globalThis);
        this.readyWaiters = [];
        this.sequenceBySender = new Map();
        this.realignSequenceByChannel = new Map();
        this.messageChain = Promise.resolve();
        // The failure contract (`docs/cloud-error-transparency.md` §2, §11). The trail and the
        // Macs that have shown `cloud_status.v >= 1` belong to the viewer, so a renewal carries
        // them like the session rows; pending sequences belong to one socket and never do.
        this.trail = options.trail
            || (sameViewer && prior.trail instanceof CloudTrail ? prior.trail : new CloudTrail());
        this.macCapabilities = sameViewer ? new Set(prior.macCapabilities) : new Set();
        // What each machine said it answers beyond the words every Mac knows — `features` in its
        // `cloud_status` and beside its Session inventory — with the sender sequence it was said
        // at, so a replayed older envelope cannot take a word back. The viewer's, like the
        // capabilities; the descriptor cache keeps it across a relaunch (`_machineHasFeature`).
        this.machineFeatures = sameViewer ? new Map(prior.machineFeatures) : new Map();
        this.machineFeatureSequence = sameViewer ? new Map(prior.machineFeatureSequence) : new Map();
        // One machine's Session-row recovery on this client (`_askSessionSnapshot`): `pending` while
        // its answer or rows are on the way, `failed` with a code once the bounded attempt gave up.
        // `sessionRecoveryAsked` is the machines this client has asked: each is asked once.
        this.sessionRecovery = new Map();
        this.sessionRecoveryAsked = new Set();
        this.sessionSnapshotTimeoutMs = options.sessionSnapshotTimeoutMs || SESSION_SNAPSHOT_TIMEOUT_MS;
        this.sessionSnapshotRetryMs = options.sessionSnapshotRetryMs || SESSION_SNAPSHOT_RETRY_MS;
        this.sessionRowsGraceMs = options.sessionRowsGraceMs || SESSION_SNAPSHOT_ROWS_GRACE_MS;
        this.sessionSnapshotSettleMs = options.sessionSnapshotSettleMs || SESSION_SNAPSHOT_SETTLE_MS;
        this.sessionRefreshWaitMs = options.sessionRefreshWaitMs || SESSION_REFRESH_WAIT_MS;
        // Frames this socket has received, of any kind. A renewal's successor pings the socket it is
        // replacing and notes this count (`renewalProbe`): only a frame after it — the relay's `pong`,
        // or anything else — proves that socket still hears, where a `ready` flag proves nothing.
        this.framesHeard = 0;
        this.renewalProbe = null;
        // What this socket itself has been sent — replayed or live — as opposed to what was carried
        // over from the client it resumed from: Session keys (rows and tombstones) and the machines
        // whose inventory arrived. Never inherited.
        this.sessionKeysHeard = new Set();
        this.inventoriesHeard = new Set();
        this.sessionsAtMs = sameViewer && Number.isFinite(prior.sessionsAtMs) ? prior.sessionsAtMs : 0;
        // Whether this viewer has opened any machine envelope. Until it has, a recovery state is not
        // announced: a list handed to the page is taken as proof this browser can read (`handlers`,
        // `main.js`'s door), and a request this page sent proves nothing of the kind.
        this.envelopeOpened = sameViewer && prior.envelopeOpened === true;
        // Words a machine answered `unknown_command` to, per machine. One client's memory: a renewal
        // asks again, and so does a machine publishing a different app build, a descriptor for the
        // first time, or a different descriptor `commands` list (the `orch/` branch of `_applySnapshot`).
        this.machineLacks = new Map();
        // What this browser saw fail, kept until the paired Mac's receipt names it
        // (`cloud/viewer-events.ts`). The log outlives a renewal like the trail. Delivery runs only
        // for a log the composition root handed in, so a client a test builds never sends on its
        // own and never adds a timer to the read timers a test counts.
        var handedLog = options.viewerEvents instanceof ViewerEventLog;
        this.viewerEvents = handedLog ? options.viewerEvents
            : sameViewer && prior.viewerEvents instanceof ViewerEventLog ? prior.viewerEvents
                : new ViewerEventLog();
        this.viewerEventDelivery = handedLog || (sameViewer && prior.viewerEventDelivery === true);
        this.viewerEventTimers = options.viewerEventTimers
            || (sameViewer && prior.viewerEventTimers)
            || { setTimeout: function (fn?: any, ms?: any) {
                var timer = globalThis.setTimeout(fn, ms);
                // Under node a pending delivery must not hold a finished suite open.
                if (timer && typeof timer.unref === "function") timer.unref();
                return timer;
            }, clearTimeout: globalThis.clearTimeout.bind(globalThis) };
        this.viewerEventTimer = null;
        this.viewerEventsOff = null;
        this.lastViewerDelivery = null;
        this.webBuild = typeof options.webBuild === "string" ? options.webBuild.slice(0, 64)
            : sameViewer && typeof prior.webBuild === "string" ? prior.webBuild : "";
        // Receive-failure context. `readyAt` and the open counts belong to one socket; the sender
        // and machine-pairing lookups and the machines seen signing an `orch/` snapshot belong to
        // the viewer.
        this.readyAt = null;
        this.opensSinceReady = new Map();
        this.keyRing = this._createKeyRing(options, initialMachineKeyScoping, sameViewer ? prior._keys() : null);
        this.viewerVerified = sameViewer ? new Map(prior.viewerVerified) : new Map();
        // What each authenticated `orch/<machine>` snapshot said the machine is — its descriptor
        // and app build — kept apart from the snapshot, which a renewal starts empty, so the
        // renewed client still knows a Linux executor from a Mac before any snapshot is realigned.
        this.machineDescriptors = sameViewer
            ? new Map(prior.machineDescriptors) : this._loadMachineDescriptors();
        this.pendingBySequence = new Map();
        this.lastRelayError = null;
        this.closedFailure = null;
        this.ackTimeoutMs = options.ackTimeoutMs || ACK_TIMEOUT_MS;
        this.statusProbeTimeoutMs = options.statusProbeTimeoutMs || STATUS_PROBE_TIMEOUT_MS;
        this.tabID = options.tabID || TAB_ID;
        this.BroadcastChannel = options.BroadcastChannel !== undefined
            ? options.BroadcastChannel : globalThis.BroadcastChannel;
        this.tabChannel = null;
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

    get masterKeys() { return this._keys().masterKeys; }
    set masterKeys(v: any) { this._keys().masterKeys = v; }
    get machinePairings() { return this._keys().machinePairings; }
    set machinePairings(v: any) { this._keys().machinePairings = v; }
    get senderKeys() { return this._keys().senderKeys; }
    set senderKeys(v: any) { this._keys().senderKeys = v; }
    get storeSenderKeys() { return this._keys().storeSenderKeys; }
    set storeSenderKeys(v: any) { this._keys().storeSenderKeys = v; }
    get senderKeyAbsent() { return this._keys().senderKeyAbsent; }
    set senderKeyAbsent(v: any) { this._keys().senderKeyAbsent = v; }
    get senderKeyLookups() { return this._keys().senderKeyLookups; }
    set senderKeyLookups(v: any) { this._keys().senderKeyLookups = v; }
    get pairingAbsent() { return this._keys().pairingAbsent; }
    set pairingAbsent(v: any) { this._keys().pairingAbsent = v; }
    get pairingIncomplete() { return this._keys().pairingIncomplete; }
    set pairingIncomplete(v: any) { this._keys().pairingIncomplete = v; }
    get pairingSeen() { return this._keys().pairingSeen; }
    set pairingSeen(v: any) { this._keys().pairingSeen = v; }
    get pairingLookups() { return this._keys().pairingLookups; }
    set pairingLookups(v: any) { this._keys().pairingLookups = v; }
    get unpairedMachines() { return this._keys().unpairedMachines; }
    set unpairedMachines(v: any) { this._keys().unpairedMachines = v; }
    get pairingGeneration() { return this._keys().pairingGeneration; }
    set pairingGeneration(v: any) { this._keys().pairingGeneration = v; }
    get machineKeyScoping() { return this._keys().machineKeyScoping; }
    set machineKeyScoping(v: any) { this._keys().machineKeyScoping = v; }
    get resolveMachinePairing() { return this._keys().resolveMachinePairing; }
    set resolveMachinePairing(v: any) { this._keys().resolveMachinePairing = v; }
    get resolveSenderKey() { return this._keys().resolveSenderKey; }
    set resolveSenderKey(v: any) { this._keys().resolveSenderKey = v; }

    get pendingSubscriptions() { return this._leases().pendingSubscriptions; }
    set pendingSubscriptions(v: any) { this._leases().pendingSubscriptions = v; }
    get socketSubscriptions() { return this._leases().socketSubscriptions; }
    set socketSubscriptions(v: any) { this._leases().socketSubscriptions = v; }
    get subscriptionHolds() { return this._leases().subscriptionHolds; }
    set subscriptionHolds(v: any) { this._leases().subscriptionHolds = v; }
    get subscriptionFrames() { return this._leases().subscriptionFrames; }
    set subscriptionFrames(v: any) { this._leases().subscriptionFrames = v; }
    get resubscribes() { return this._leases().resubscribes; }
    set resubscribes(v: any) { this._leases().resubscribes = v; }
}

for (const part of [cloudClientPart1, cloudClientPart2, cloudClientPart3, cloudClientPart4, cloudClientPart5]) {
    for (const [name, value] of Object.entries(part)) {
        Object.defineProperty(CloudClient.prototype, name, { value, writable: true, configurable: true, enumerable: false })
    }
}

import type { CloudClient } from "./cloud-runtime.ts"
import { channelSegment, decodedChannelSegment, parseEnvelopeChannel, ctlChannelMachine, isMachineOffline, pendingAckSequences, pendingMatchesChannel, rememberMachineOffline, takePendingSequence, RELAY_SUBSCRIPTION_LIMIT, RESUBSCRIBE_LIMIT, SUBSCRIPTION_IDLE_MS, SubscriptionLeaseManager, classifyViewerError, asCloudFailure, cloudFailure, failureFromMac, failureFromRelay, isFailureCode, documentAnswer, documentListing, normalizeDocumentIdentity, normalizeDocumentLocator, readKey, TRANSCRIPT_LIMIT, IMAGE_CACHE_MAX_ENTRIES, IMAGE_CACHE_MAX_BYTES, IMAGE_CACHE_MAX_ENTRY_BYTES, requestID, cloudError, actionNotSent, isNotice, noticeRow, countTable } from "./cloud-client-shared.ts"

import type { PendingRequestEntry } from "./pending-requests.ts"
import { holdReadSubscription, joinWireRead, publishWireRead, readCachedImage, type WireReadGroup } from "./cloud-wire-shared.ts"

function documentValue<T>(read: () => T, code: string): T {
    try { return read(); }
    catch (error: any) { throw cloudError(code, error.message); }
}

export const cloudClientPart4 = {
  _scheduleBody(this: CloudClient, schedule?: any) {
      const body = schedule && typeof schedule === "object" && !Array.isArray(schedule)
          ? Object.assign({}, schedule) : {};
      // The daemon validates the flat HTTP request, including the owning Project's place_id.
      const place = this._place(body.place_id);
      body.place_id = place.id;
      return { machine: place.machine, schedule: body };
  },

  async createSchedule(this: CloudClient, schedule?: any) {
      const routed = this._scheduleBody(schedule);
      return this._machineRequest(routed.machine, "schedule-create",
          { schedule: routed.schedule }, "action");
  },

  async updateSchedule(this: CloudClient, id?: any, schedule?: any) {
      const scheduleID = String(id || "");
      const machine = this._scheduleMachine(scheduleID);
      const routed = this._scheduleBody(schedule);
      if (routed.machine !== machine) {
          throw cloudError("cloud_schedule_machine_mismatch", "a schedule cannot be moved to a Project on another machine");
      }
      return this._machineRequest(machine, "schedule-update",
          { id: scheduleID, schedule: routed.schedule }, "action");
  },

  async _scheduleAction(this: CloudClient, word: "schedule-delete" | "schedule-run", id?: any) {
      const schedule = String(id || "")
      return this._machineRequest(this._scheduleMachine(schedule), word, { id: schedule }, "action")
  },

  deleteSchedule(this: CloudClient, id?: any) { return this._scheduleAction("schedule-delete", id) },
  runSchedule(this: CloudClient, id?: any) { return this._scheduleAction("schedule-run", id) },

  // Cloud carries demand priority and abort, while phases is reserved for HTTP instrumentation.
  async transcript(this: CloudClient, value?: any, phases?: any, demand?: any) {
      const identity = this._sessionIdentity(value);
      const priority = demand && demand.foreground ? "foreground" : "background";
      return this._read(identity, "transcript",
          { limit: TRANSCRIPT_LIMIT, priority }, "transcript", undefined, { signal: demand?.signal })
          .then((body?: any) => Object.assign({}, body, { optimisticIdentity: identity }));
  },

  // A document link requires its explicit machine and Session, independent of inventory.
  async documents(this: CloudClient, value?: any) {
      const identity = documentValue(() => normalizeDocumentIdentity(value), "document_identity_required");
      const body = await this._read(identity, "documents", {}, "documents");
      return documentValue(() => documentListing(body, identity), "bad_payload");
  },

  async document(this: CloudClient, value?: any) {
      const locator = documentValue(() => normalizeDocumentLocator(value), "malformed_document_locator");
      const request = requestID();
      const { machine, session, scope, path } = locator;
      const body = await this._read({ machine, session }, "document",
          { request, scope, task: scope === "task" ? locator.task : "", path }, "read:" + request);
      return documentValue(() => documentAnswer(locator, body), "bad_payload");
  },

  _readInfo(this: CloudClient, value: unknown, parts: "full" | "summary") {
      return this._read(value, "info", { parts }, "info." + parts);
  },

  info(this: CloudClient, value?: any) { return this._readInfo(value, "full"); },
  infoSummary(this: CloudClient, value?: any) { return this._readInfo(value, "summary"); },

  // Cloud supplies on-demand reads because the direct transport's SSE screen revisions never arrive here.
  screen(this: CloudClient, value?: any) {
      return this._read(value, "screen", {}, "screen").then((body?: any) => {
          const screen = body && body.screen;
          if (!screen || screen.channel !== "signalled") return body;
          return Object.assign({}, body, { screen: Object.assign({}, screen, {
              channel: "on-demand", askAgainAfterMs: 1000
          }) });
      });
  },

  // The hosted viewer gets encrypted image bytes. Each artifact has its own reply name.
  async image(this: CloudClient, value?: any, id?: any) {
      const identity = this._sessionIdentity(value);
      const artifact = String(id == null ? "" : id);
      if (!artifact) throw cloudError("malformed_read", "image() needs an artifact id");
      const cacheKey = identity.machine + "\u0000" + artifact;
      return readCachedImage(this, cacheKey, artifact, () =>
          this._read(identity, "image", { id: artifact }, "image." + artifact));
  },

  _cachedImage(this: CloudClient, key?: any) {
      const { entries } = this.imageCache;
      const answer = entries.get(key);
      if (answer) {
          entries.delete(key);
          entries.set(key, answer);
      }
      return answer || null;
  },

  _rememberImage(this: CloudClient, key?: any, answer?: any) {
      const cache = this.imageCache;
      const size = answer && answer.bytes ? answer.bytes.length : 0;
      if (!size || size > IMAGE_CACHE_MAX_ENTRY_BYTES || cache.entries.has(key)) return;
      cache.entries.set(key, answer);
      cache.bytes += size;
      while (cache.entries.size > IMAGE_CACHE_MAX_ENTRIES || cache.bytes > IMAGE_CACHE_MAX_BYTES) {
          const oldest = cache.entries.keys().next().value;
          cache.bytes -= cache.entries.get(oldest).bytes.length;
          cache.entries.delete(oldest);
      }
  },

  // Queue excess image reads and share the cache across a viewer's renewal.
  _whenImageSlotFree<T>(this: CloudClient, start: () => T | Promise<T>): Promise<T> {
      return new Promise<T>((resolve, reject) => {
          this.imageReadQueue.push(async () => {
              try { resolve(await start()); }
              catch (error) { reject(error); }
          });
          this._startQueuedImageReads();
      });
  },

  _startQueuedImageReads(this: CloudClient) {
      while (this.imageReadsRunning < this.imageReadsInFlight && this.imageReadQueue.length) {
          const next = this.imageReadQueue.shift();
          this.imageReadsRunning += 1;
          next().then(() => {
              this.imageReadsRunning -= 1;
              this._startQueuedImageReads();
          });
      }
  },

  // One flight per reply name, with independently abortable callers.
  _read(this: CloudClient, value?: any, type?: any, extra?: any, answer?: any, timeoutMs?: any, readOptions?: any) {
      // The cursor, revision and negotiated view together identify the pending older-page read.
      if (type === "transcript" && extra && extra.before && extra.revision) {
          answer = "transcript.before." + extra.before + ".revision." + extra.revision +
              (extra.view ? ".view." + extra.view : "");
      }
      if (this.retired) {
          return this._viaSuccessor((next?: any) => next._read(value, type, extra, answer, timeoutMs, readOptions));
      }
      const action = /^action:/.test(answer);
      const notPublished = (error?: any) => action ? actionNotSent(error) : error;
      let identity: any;
      try { identity = this._sessionIdentity(value); }
      catch (error: any) { return Promise.reject(notPublished(error)); }
      // Relay ctl/ reads require send_prompt. Pinned r/ reads have separate authorization.
      if (!this.allowWrites) {
          return Promise.reject(notPublished(cloudError("cloud_read_needs_send_prompt",
              "this device may not ask the machine for reads")));
      }
      const unsupported = this._unsupportedRefusal(identity.machine, type);
      if (unsupported) return Promise.reject(notPublished(unsupported));
      const key = readKey(identity, answer);
      return joinWireRead(this, {
          key, identity, type, extra, timeoutMs, options: readOptions, action,
          beforeStart: () => {
              const offline = this._offlineRefusal(identity.machine);
              return offline ? notPublished(offline) : null;
          },
          start: (waiters) => this._startRelayRead(key, identity, type, extra, waiters),
      });
  },

  _startRelayRead(this: CloudClient, key: string, identity: { machine: string; session: string },
      type: string, extra: Record<string, unknown> | undefined, waiters: WireReadGroup) {
      let full: Error | null;
      try {
          full = holdReadSubscription(this, identity, waiters, (channel) => this._leases().hold(channel));
      } catch (error: any) {
          this._settleRead(key, null, cloudError("malformed_read", error.message));
          return;
      }
      if (full) { this._settleRead(key, null, full); return; }
      const publish = () => publishWireRead(this, identity, type, extra, { key, waiters });
      const settle = (error: unknown) => {
          if (this.readWaiters.get(key) === waiters) this._settleRead(key, null, error);
      };
      waiters.rekeyRetry = () => {
          if (this.readWaiters.get(key) !== waiters) return;
          if (waiters.ref) this.pendingBySequence.delete(waiters.ref.seq);
          return publish().catch(settle);
      };
      void Promise.resolve().then(publish).catch((error) => {
          if (!waiters.action && this.viewerRekey?.isPending(identity.machine) &&
              error.code === "cloud_reconnecting") return;
          settle(error);
      });
  },

  _abortedRead(this: CloudClient) {
      const error = cloudError("cloud_read_abandoned", "this page stopped waiting for the read");
      error.name = "AbortError";
      return error;
  },

  _watchReadAbort(this: CloudClient, key?: any, waiters?: any, waiter?: any) {
      if (!waiter.signal) return;
      waiter.aborted = () => {
          if (this.readWaiters.get(key) !== waiters) return;
          const index = waiters.waiting.indexOf(waiter);
          if (index < 0) return;
          waiters.waiting.splice(index, 1);
          waiter.signal.removeEventListener("abort", waiter.aborted);
          waiter.reject(this._abortedRead());
          if (!waiters.waiting.length) this._settleRead(key, null, this._abortedRead());
      };
      waiter.signal.addEventListener("abort", waiter.aborted, { once: true });
      if (waiter.signal.aborted) waiter.aborted();
  },

  // Leave the waiter active while an optional cloud.status probe diagnoses a missing reply.
  _readTimedOut(this: CloudClient, key?: any, waiters?: any, probe?: any) {
      const ref = waiters.ref;
      const timeout = cloudError("cloud_read_timeout", "the machine did not answer this read");
      if (!probe || !ref || !this.macCapabilities.has(waiters.machine)) {
          this._settleRead(key, null, timeout);
          return;
      }
      this._readCloudStatus(waiters.machine, this.statusProbeTimeoutMs).then((status?: any) => {
          const rows = Array.isArray(status.commands) ? status.commands : [];
          const row = rows.find((candidate?: any) => candidate && candidate.sender === ref.sender && candidate.seq === ref.seq);
          if (!row) return timeout;
          if (row.refusal && isFailureCode(row.refusal.code)) {
              return failureFromMac({ code: row.refusal.code, layer: row.refusal.layer }, null, ref);
          }
          if (isFailureCode(row.undeliverable) || Number.isFinite(row.executed_at_ms)) {
              return cloudFailure(isFailureCode(row.undeliverable)
                  ? row.undeliverable : "reply_not_received",
                  "the machine executed this command and its reply did not arrive",
                  { layer: "mac_reply", ref });
          }
          return timeout;
      }, () => timeout).then((failure?: any) => {
          // The original read may settle while its status probe is in flight, and a new read
          // can legitimately reuse the same key. Never apply the old probe to that waiter.
          if (this.readWaiters.get(key) === waiters) this._settleRead(key, null, failure);
      });
  },

  _settleRead(this: CloudClient, key?: any, body?: any, error?: any) {
      const waiters = this.readWaiters.get(key);
      if (!waiters) return;
      this.readWaiters.delete(key);
      if (waiters.timer !== null) this.clearTimeout(waiters.timer);
      if (waiters.channel) this._releaseSubscription(waiters.channel);
      // Remember authenticated unknown_command refusals for this viewer.
      if (error && error.code === "unknown_command" && waiters.machine && waiters.type) {
          const lacks = this.machineLacks.get(waiters.machine) || new Set();
          lacks.add(waiters.type);
          this.machineLacks.set(waiters.machine, lacks);
      }
      const ref = waiters.ref;
      if (ref) this.pendingBySequence.delete(ref.seq);
      if (waiters.health) {
          if (!error) {
              // An answer reaches here only opened and applied, so both stages completed.
              waiters.health.mark("viewer_response_received", "viewer_stage_completed", { outcome: "ok" });
              waiters.health.mark("viewer_decrypt_apply", "viewer_stage_completed", { outcome: "ok" });
          } else if (error.code === "cloud_read_abandoned") {
              waiters.health.mark("viewer_response_received", "viewer_stage_failed",
                  { error: "unclassified", outcome: "aborted" });
          } else {
              const healthError = classifyViewerError(error, "read");
              waiters.health.mark("viewer_response_received", "viewer_stage_failed",
                  { error: healthError, outcome: healthError === "timeout" ? "timeout" : "error" });
          }
      }
      if (error) {
          // A settled action with no registered sequence never made it onto the socket.
          // The publisher checks for this same waiter before registering and writing.
          if (waiters.action && !ref) error = actionNotSent(error);
          error = this._withRef(error, ref);
          this.trail.refused(error.ref, error);
      } else if (ref) {
          this.trail.step(ref, "observed");
      }
      waiters.waiting.forEach((waiter?: any) => {
          if (waiter.signal && waiter.aborted) waiter.signal.removeEventListener("abort", waiter.aborted);
          if (error) waiter.reject(error); else waiter.resolve(body);
      });
  },

  _withRef(this: CloudClient, error?: any, ref?: any) {
      const failure = asCloudFailure(error, ref);
      if (ref && failure.ref && !failure.ref.sender) {
          failure.ref = { sender: ref.sender, seq: failure.ref.seq === null ? ref.seq : failure.ref.seq,
              request: failure.ref.request || ref.request || null };
      }
      if (failure.ref && typeof failure.acknowledge !== "function") {
          const trail = this.trail;
          const named = failure.ref;
          Object.defineProperty(failure, "acknowledge", {
              configurable: true, enumerable: false,
              value: () => { trail.step(named, "acknowledged"); }
          });
      }
      return failure;
  },

  _failAllReads(this: CloudClient, error?: any, acknowledgementError?: any) {
      const keys = Array.from(this.readWaiters.keys());
      keys.forEach(key => {
          const waiters = this.readWaiters.get(key);
          this._settleRead(key, null,
              acknowledgementError && waiters && waiters.retireUncertain
                  ? acknowledgementError : error);
      });
      pendingAckSequences(this.pendingBySequence).forEach(seq => {
          this._failPending(seq, acknowledgementError || error);
      });
  },

  // Apply an ACK or refusal only to the publish it names.
  _relayAnswered(this: CloudClient, frame?: any, refusal?: any, receivedAt?: any) {
      const seq = frame && frame.seq;
      if (!Number.isSafeInteger(seq)) return;
      const pending = this.pendingBySequence.get(seq);
      if (pending && !this._matchesRelayPublish(pending, frame.ch, seq)) return;
      const ref = pending?.ref ?? { sender: this.deviceID, seq };
      const target = pending?.machine ?? ctlChannelMachine(frame.ch, decodedChannelSegment);
      const before = target ? this.machineOffline?.get(target) : undefined;
      if (!refusal && frame.status === "machine_offline") {
          refusal = failureFromRelay("machine_offline", { message: "the machine is not connected to the relay" });
          if (target) this._rememberMachineOffline(target);
      } else if (!refusal && frame.status === "delivered" && target) {
          this.machineOffline.delete(target);
      }
      pending?.observeBotRead?.(refusal ? "relay_refused" : "relay_ack", receivedAt);
      if (refusal) {
          if (frame.status === "machine_offline") this.trail.step(ref, "machine_offline");
          refusal.ref = ref;
          if (pending) this._failPending(seq, refusal); else this.trail.refused(ref, refusal);
      } else {
          this.trail.step(ref, "relayed");
          if (pending?.ack) {
              this.pendingBySequence.delete(seq);
              pending.ack.settle(null);
          }
      }
      if (target && (frame.status === "machine_offline" || frame.status === "delivered") &&
          this.machineOffline?.get(target) !== before) {
          this._relayMachineChanged(target, frame.ch, !!pending);
      }
  },

  _matchesRelayPublish(this: CloudClient, pending: PendingRequestEntry, channel: unknown, _seq: number): boolean {
      return pendingMatchesChannel(pending, channel, channelSegment);
  },

  _relayMachineChanged(this: CloudClient, _machine: string, _channel: unknown, _pending: boolean): void {},

  _rememberMachineOffline(this: CloudClient, machine?: any) {
      rememberMachineOffline(this.machineOffline, machine, this.now());
  },

  // Reuse the relay's offline refusal while its backoff is active, before spending a sequence.
  _offlineRefusal(this: CloudClient, machine?: any) {
      if (!isMachineOffline(this.machineOffline, machine, this.now())) return null;
      return failureFromRelay("machine_offline", {
          message: "the machine was not connected to the relay a moment ago" });
  },

  _failPending(this: CloudClient, seq?: any, failure?: any) {
      const pending = takePendingSequence(this.pendingBySequence, seq);
      if (!pending) return;
      if (pending.key) {
          this._settleRead(pending.key, null, failure);
          return;
      }
      const named = this._withRef(failure, pending.ref);
      this.trail.refused(named.ref, named);
      if (pending.ack) pending.ack.settle(named);
  },

  // Compare key IDs before opening, so key drift remains diagnosable even if opening fails.
  _compareKeyID(this: CloudClient, envelope?: any, routedMachine?: any, expectedKeyID?: any) {
      if (!envelope || typeof envelope.key_id !== "string" || !envelope.key_id) return;
      let machine = routedMachine;
      if (!machine) {
          try { machine = decodedChannelSegment((parseEnvelopeChannel(envelope.ch) as any).machine); }
          catch (e: any) { return; }
      }
      if (!machine) return;
      this.trail.sawKeyID(machine, expectedKeyID || this.keyID, envelope.key_id);
  },

  // An authenticated notice naming this viewer and sequence can settle a command before its normal reply.
  _consumeCloudStatus(this: CloudClient, machine?: any, status?: any, envelope?: any) {
      if (!status || typeof status !== "object" || Array.isArray(status)) return;
      if (!Number.isInteger(status.v) || status.v < 1) return;
      this.macCapabilities.add(machine);
      this._learnFeatures(machine, status.features, envelope && envelope.seq);
      const entries = (value?: any) => Array.isArray(value) ? value.slice(0, 10) : [];
      const drops = entries(status.recent_drops);
      const notices = entries(status.recent_notices);
      this.trail.macDigest(machine, {
          v: status.v,
          generated_at_ms: Number.isFinite(status.generated_at_ms) ? status.generated_at_ms : null,
          counting_since_ms: Number.isFinite(status.counting_since_ms) ? status.counting_since_ms : null,
          clock_guard: status.clock_guard && typeof status.clock_guard === "object" ? {
              state: isFailureCode(status.clock_guard.state) ? status.clock_guard.state : null,
              reason: isFailureCode(status.clock_guard.reason) ? status.clock_guard.reason : null,
              clears_at_ms: Number.isFinite(status.clock_guard.clears_at_ms)
                  ? status.clock_guard.clears_at_ms : null
          } : null,
          token_expires_at_ms: Number.isFinite(status.token_expires_at_ms) ? status.token_expires_at_ms : null,
          key_id: typeof status.key_id === "string" ? status.key_id.slice(0, 64) : null,
          roster_readable: typeof status.roster_readable === "boolean" ? status.roster_readable : null,
          dropped: countTable(status.dropped),
          recent_drops: drops.filter(isNotice).map(noticeRow),
          recent_notices: notices.filter(isNotice).map(noticeRow)
      });
      drops.concat(notices).forEach((entry, index) => {
          if (!isNotice(entry) || entry.sender !== this.deviceID) return;
          const ref = { sender: entry.sender, seq: entry.seq,
              request: typeof entry.request === "string" ? entry.request : null };
          const failure: any = failureFromMac(Object.assign({}, entry,
              { layer: index < drops.length ? "mac_transport" : entry.layer }), null, ref);
          if (failure.code === "replay" && this.trail.find(ref.sender, ref.seq)) {
              this.trail.sawReplay(machine, ref.seq,
                  Number.isSafeInteger(entry.highest_seq) ? entry.highest_seq : null);
          }
          if (this.pendingBySequence.has(ref.seq)) this._failPending(ref.seq, failure);
          else this.trail.refused(ref, failure);
      });
  },

  _openTabChannel(this: CloudClient) {
      if (this.tabChannel || typeof this.BroadcastChannel !== "function" || !this.deviceID) return;
      let channel: any;
      try { channel = new this.BroadcastChannel("clawdline.cloud.tabs." + this.deviceID); }
      catch (e: any) { return; }
      this.tabChannel = channel;
      channel.onmessage = (event?: any) => {
          const message = event && event.data;
          if (!message || typeof message.tab !== "string" || message.tab === this.tabID) return;
          this.trail.sawOtherTab(message.tab);
          if (message.type === "hello") {
              try { channel.postMessage({ type: "here", tab: this.tabID }); } catch (e: any) { }
          }
          // Another tab stored a pairing: this tab's "no key" and "no pairing" answers are stale.
          if (message.type === "paired" && typeof message.machine === "string" && message.machine) {
              this._forgetPairingAnswer(message.machine);
          }
      };
      try { channel.postMessage({ type: "hello", tab: this.tabID }); } catch (e: any) { }
  },

  _closeTabChannel(this: CloudClient) {
      if (!this.tabChannel) return;
      try { this.tabChannel.close(); } catch (e: any) { }
      this.tabChannel = null;
  },

  _createSubscriptionLeases(this: CloudClient) {
      return new SubscriptionLeaseManager({
          limit: () => this.subscriptionLimit || RELAY_SUBSCRIPTION_LIMIT,
          idleMs: () => this.subscriptionIdleMs || SUBSCRIPTION_IDLE_MS,
          resubscribeLimit: RESUBSCRIBE_LIMIT,
          now: () => (typeof this.now === "function" ? this.now() : Date.now()),
          sendFrame: (type?: any, channels?: any) => this._send({ type, channels }),
          dispatchFrame: (type?: any, channels?: any) => this._sendSubscriptionFrame(type, channels),
          onTrim: (incoming?: any, keep?: any) => this._trimSubscriptions(incoming, keep),
          onResubscribe: (channels?: any) => this.subscribe(channels)
      });
  },

  _leases(this: CloudClient) {
      if (!this.subscriptionLeases) this.subscriptionLeases = this._createSubscriptionLeases();
      return this.subscriptionLeases;
  },

  subscribe(this: CloudClient, channels?: any) {
      this._leases().subscribe(channels, this.ready);
      return this;
  },

  _sendSubscriptionFrame(this: CloudClient, type?: any, channels?: any) { this._leases().send(type, channels); },
  _forgetSocketSubscriptions(this: CloudClient) { this._leases().forgetSocket(); },
  _subscribesInFlight(this: CloudClient) { return this._leases().subscribesInFlight(); },
  _reconcileSubscriptions(this: CloudClient, frame?: any) { this._leases().reconcile(frame.channels, this.ready); },

  _subscriptionRefused(this: CloudClient, code?: any) {
      const retracted = this._leases().recordRefusal();
      if (!retracted.length) return [];
      const failure = failureFromRelay(code, { message: "the relay refused this subscription" });
      Array.from(this.readWaiters.entries()).forEach((entry: any) => {
          if (entry[1].channel && retracted.indexOf(entry[1].channel) >= 0) {
              this._settleRead(entry[0], null, failure);
          }
      });
      return retracted;
  },

  _releaseSubscription(this: CloudClient, channel?: any) { this._leases().release(channel); },

  _subscriptionRoom(this: CloudClient, channel?: any) {
      const leases = this._leases();
      if (leases.hasRoom(channel)) return null;
      return cloudFailure("cloud_read_busy", "every channel this connection may hold has a read waiting on it",
          { detail: { lane: "subscriptions", limit: leases.limit } });
  },

  _trimSubscriptions(this: CloudClient, incoming?: any, keep?: any) { this._leases().trim(incoming, keep); },

  // orch/ carries the app stamp; viewer write permission comes from authentication.
  _sawAppStamp(this: CloudClient, payload?: any) {
      const app = payload && payload.app;
      if (!app || typeof app !== "object" || Array.isArray(app)) return;
      if (!this.handlers || !this.handlers.hello) return;
      this.handlers.hello({ build: app.build, version: app.version, protocol: app.protocol,
          write: this.allowWrites });
  },

  // Retained rows survive unknown_command. Distinguish a missing snapshot field from a proven empty inventory.
  _orchestratorRows(this: CloudClient, name?: any, type?: any) {
      const rows: any = [];
      let published = false;
      let at = 0;
      this.orchestratorSnapshots.forEach((snapshot?: any, machine?: any) => {
          if (!snapshot || !Array.isArray(snapshot[name])) return;
          if (type && this._machineImplements(machine, type, { learned: false }) === "no") return;
          published = true;
          if (typeof snapshot.at === "number" && snapshot.at > at) at = snapshot.at;
          snapshot[name].forEach(row => {
              rows.push(Object.assign({}, row, { machine }));
          });
      });
      const known = type ? this._knownMachines() : [];
      const incapableOnly = !!type && known.length > 0 && known.every((machine?: any) => this._machineImplements(machine, type, { learned: false }) === "no");
      return { published, rows, at, incapableOnly };
  },

  _allOrchestratorRows(this: CloudClient, name?: any) { return this._orchestratorRows(name).rows; },

  tasks(this: CloudClient) { return Promise.resolve({ tasks: this._allOrchestratorRows("tasks") }); },

  // An unpublished schedule field and an unread inventory have different refusal codes.
  schedules(this: CloudClient, options?: any) {
      if (this.retired && options && options.fresh === true) {
          return this._viaSuccessor((next?: any) => next.schedules(options));
      }
      if (options && options.fresh === true) return this._freshSchedules(options.signal);
      return this._publishedAnswer("schedules", "schedules", this._orchestratorRows("schedules", "schedules"));
  },

  _publishedAnswer(this: CloudClient, name?: any, type?: any, answer?: any) {
      if (answer.published || answer.incapableOnly) {
          const out: any = { at: answer.at };
          out[name] = answer.rows;
          return Promise.resolve(out);
      }
      return Promise.reject(this.orchestratorSnapshots.size
          ? cloudError("cloud_" + name + "_unpublished", "this machine does not publish its " + name + " over the relay")
          : cloudError("cloud_read_unavailable", "no orchestrator snapshot has arrived from this account yet"));
  },
}

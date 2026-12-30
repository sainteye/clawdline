import type { CloudClient } from "./cloud-runtime.ts"
import { decodedChannelSegment, sessionIdentity, sessionIdentityKey, base64Bytes, openEnvelope, parseEnvelopeChannel, validRekeyControl, MachineKeyRing, viewerHealthBegin, viewerHealthFailed, cloudFailure, failureFromRelay, closeCodeName, isFailureCode, pageContext, envelopeMetadata, errorFields, textDecoder, textEncoder, MACHINE_PAIRING_REQUIRED_MESSAGE, cloudError, bytesToBase64 } from "./cloud-client-shared.ts"

import { advanceRelaySequence, envelopeProbe } from "./cloud-wire-shared.ts"

function settleDisconnected(client: CloudClient, failure: unknown, settleRecovery: boolean, acknowledgementFailure?: unknown): void {
  client._disarmViewerEvents()
  client._closeTabChannel()
  client._settleReady(failure)
  if (settleRecovery) client._endSessionRecovery()
  client._failAllReads(failure, acknowledgementFailure)
}

function receiveContext(client: CloudClient, at: number) {
  return {
    socket_ready: client.ready,
    ms_since_ready: client.readyAt === null ? null : Math.max(0, at - client.readyAt),
    web_build: client.webBuild || null,
    ...pageContext(at),
  }
}

export const cloudClientPart1 = {
  events(this: CloudClient, listener?: any) {
      if (typeof listener !== "function") throw new TypeError("events() needs a listener");
      this.listeners.add(listener);
      return () => { this.listeners.delete(listener) };
  },

  _emit(this: CloudClient, event?: any) {
      this.listeners.forEach((listener?: any) => {
          try { listener(event); } catch (e: any) { /* one view cannot stop the transport */ }
      });
  },

  async start(this: CloudClient, options?: any) {
      if (this.socket) return;
      if (!this.WebSocket) throw cloudError("websocket_unavailable", "WebSocket is unavailable");
      if (!this.devicePrivateKey) throw cloudError("missing_device_key", "the viewer device key is unavailable");
      this.connectionAnnounced = !(options && options.quiet === true);
      if (this.connectionAnnounced && this.handlers && this.handlers.conn) {
          this.handlers.conn("connecting");
      }
      const ws = new this.WebSocket(this.url,
          ["clawdline.v1", "clawdline.token." + this.deviceToken]);
      this.socket = ws;
      if (this.resumedFrom) this.renewalProbe = this.resumedFrom._probeLiveness();
      this.healthResume = this.resumedFrom ? viewerHealthBegin("viewer_sse_resume", "transport") : null;
      this.socketOpenedAt = this.now();
      this._forgetSocketSubscriptions();
      ws.onmessage = (event?: any) => {
          const receivedAt = performance.now();
          this.messageChain = this.messageChain.then(() => this._receive(event.data, receivedAt)).catch((error?: any) => {
              this._recordFrameFailure(error, event.data);
              this._emit({ type: "error", error });
          });
      };
      ws.onerror = () => {
          this._emit({ type: "error", error: cloudError("socket_error", "the cloud connection failed") });
      };
      ws.onclose = (event?: any) => {
          // A closed predecessor no longer owns the UI or the shared trail.
          const ours = this.socket === ws;
          if (ours) {
              this.socket = null;
              if (this.viewerRekey) this.viewerRekey.cancel();
              this._forgetSocketSubscriptions();
          }
          this.ready = false;
          const closeCode = event && Number.isInteger(event.code) ? event.code : null;
          // Only token_superseded names a later 4401 close; other frame errors are scoped to the frame.
          const framedCode = this.lastRelayError && this.lastRelayError.code;
          const relayCode = framedCode === "token_superseded" && closeCode === 4401
              ? framedCode : closeCodeName(closeCode);
          const dropped = relayCode
              ? failureFromRelay(relayCode, { message: "the relay closed the connection" })
              : cloudError("offline", "the cloud connection dropped");
          if (ours && this.healthResume) {
              this.healthResume.fail("carrier_closed");
              this.healthResume = null;
          }
          if (ours) {
              this.closedFailure = dropped;
              this.trail.closed(closeCode);
              this.trail.connectionState("offline");
          }
          settleDisconnected(this, dropped, ours);
          if (this.connectionAnnounced && this.handlers && this.handlers.conn) {
              this.handlers.conn("offline");
          }
          this._emit({ type: "connection", state: "offline", code: closeCode,
              failure: relayCode || null });
      };
  },

  stop(this: CloudClient) { this._shutdown(cloudError("offline", "the cloud connection was stopped")); },

  // A retired socket settles its reads without overwriting its successor's connection indicator.
  retire(this: CloudClient) {
      this.retired = true;
      this.connectionAnnounced = false;
      this.handlers = null;
      this._shutdown(cloudError("cloud_reconnecting", "the cloud connection is being renewed"),
          cloudError("delivery_unconfirmed",
              "the key was written before the cloud connection renewed; delivery is unknown"));
  },

  _shutdown(this: CloudClient, failure?: any, acknowledgementFailure?: any) {
      if (this.viewerRekey) this.viewerRekey.cancel();
      if (this.healthResume) {
          this.healthResume.complete("aborted");
          this.healthResume = null;
      }
      const ws = this.socket;
      this.socket = null;
      this._forgetSocketSubscriptions();
      this.ready = false;
      this.closedFailure = failure;
      settleDisconnected(this, failure, true, acknowledgementFailure);
      if (ws) ws.close(1000, "viewer stopped");
  },

  // A signed challenge and matching ready frame must complete before the hosted viewer is installed.
  whenReady(this: CloudClient) {
      if (this.ready) return Promise.resolve(this);
      if (!this.socket) return Promise.reject(cloudError("offline", "the cloud socket is not open"));
      return new Promise((resolve, reject) => this.readyWaiters.push({ resolve, reject }));
  },

  _settleReady(this: CloudClient, error?: any) {
      for (const waiter of this.readyWaiters.splice(0)) {
          if (error) waiter.reject(error);
          else waiter.resolve(this);
      }
  },

  refresh(this: CloudClient) {
      this.stop();
      return this.start();
  },

  async _receive(this: CloudClient, raw?: any, receivedAt?: any) {
      if (typeof raw !== "string") throw cloudError("bad_frame", "the relay sent a binary frame");
      let frame;
      try { frame = JSON.parse(raw); } catch (e: any) { throw cloudError("bad_frame", "the relay sent non-JSON"); }
      if (!frame || typeof frame !== "object" || Array.isArray(frame)) {
          throw cloudError("bad_frame", "the relay frame is not an object");
      }
      this.framesHeard += 1;
      if (frame.type === "content_key_routed" || frame.type === "content_key_error") {
          if (!validRekeyControl(frame)) throw cloudError("bad_frame", "content key exchange rejected");
          if (this.viewerRekey) return this.viewerRekey.control(frame);
          return;
      }
      if (frame.type === "content_key_answer" && this.viewerRekey) return this.viewerRekey.answer(raw);
      if (frame.type === "challenge") return this._answerChallenge(frame);
      if (frame.type === "ready") return this._becameReady(frame);
      if (frame.type === "envelope") return this._receiveEnvelope(frame.envelope, frame.realign === true, receivedAt);
      if (frame.type === "ping") {
          this._send({ type: "pong" });
          return;
      }
      if (frame.type === "ack" || frame.type === "publish_error") {
          const refusal = frame.type === "ack" ? null : failureFromRelay(frame.code, {
              field: frame.field, fromPublishError: true, message: "the relay refused this publish",
          });
          this._relayAnswered(frame, refusal, receivedAt);
      } else if (frame.type === "subscriptions") {
          this._reconcileSubscriptions(frame);
      } else if (frame.type === "error") {
          const relayCode = isFailureCode(frame.code) ? frame.code : "relay_error";
          this.lastRelayError = { code: relayCode };
          this.trail.relayError(relayCode);
          // `malformed_envelope` is only ever a publish's; every other refusal on an open socket
          // answers the oldest subscription frame still waiting, if there is one.
          const refusedChannels = relayCode !== "malformed_envelope" ? this._subscriptionRefused(relayCode) : [];
          const refusal: any = failureFromRelay(relayCode, { message: "the relay refused a frame" });
          refusal.subscriptionChannels = refusedChannels;
          throw refusal;
      } else if (!["terminal_connections_result", "terminal_connection_gone", "pong"].includes(frame.type)) {
          throw cloudError("bad_frame", "unknown relay frame type");
      }
      this._emit(frame);
  },

  _resumeMachineAfterRekey(this: CloudClient, pairing?: any) {
      const machine = pairing.machineID;
      this.machinePairings.set(machine, pairing);
      if (!this.ready || this.retired) return;
      // Re-request retained state, including on read-only sockets. No claim that the discarded
      // first envelope was delivered: only the newly verified copy can advance replay state.
      const channels = this._leases().channelsForMachine(machine, decodedChannelSegment);
      if (channels.length) {
          this._sendSubscriptionFrame("unsubscribe", channels);
          this._sendSubscriptionFrame("subscribe", channels);
      }
      // Only idempotent reads are replayed. Actions retain their original delivery uncertainty.
      this.readWaiters.forEach((waiters?: any) => {
          if (waiters.machine === machine && !waiters.action && waiters.rekeyRetry) waiters.rekeyRetry();
      });
      this.sessionRecoveryAsked.delete(machine);
      this._recoverSessions(machine);
      this._emit({ type: "content_key_updated", machine });
  },

  async _answerChallenge(this: CloudClient, frame?: any) {
      let challengeBytes;
      try { challengeBytes = base64Bytes(frame.challenge, "challenge"); }
      catch (e: any) { challengeBytes = null; }
      if (frame.v !== 1 || frame.context !== "clawdline-challenge-v1" ||
          typeof frame.account !== "string" || !frame.account ||
          typeof frame.device !== "string" || !frame.device ||
          !Number.isSafeInteger(frame.expires_in_ms) || frame.expires_in_ms <= 0 ||
          !challengeBytes || challengeBytes.length !== 32) {
          throw cloudError("bad_challenge", "the relay challenge is malformed");
      }
      if (this.account && this.account !== frame.account) throw cloudError("wrong_account", "the relay named another account");
      if (this.deviceID && this.deviceID !== frame.device) throw cloudError("wrong_device", "the relay named another device");
      this.account = frame.account;
      this.deviceID = frame.device;
      const base = [frame.context, frame.account, frame.device, frame.challenge].join("|");
      const signature = await crypto.subtle.sign({ name: "Ed25519" }, this.devicePrivateKey,
          textEncoder.encode(base));
      this._send({ type: "hello", sig: bytesToBase64(signature) });
  },

  _becameReady(this: CloudClient, frame?: any) {
      if (frame.v !== 1 || frame.role !== "viewer" || frame.account !== this.account ||
          frame.device !== this.deviceID) {
          throw cloudError("bad_ready", "the relay ready frame does not match the challenge");
      }
      this.ready = true;
      this.readyAt = this.viewerEvents.now();
      this.opensSinceReady = new Map();
      this.connectionAnnounced = true;
      this.lastRelayError = null;
      this.closedFailure = null;
      this.tokenLifetimeMs = Number.isFinite(frame.token_expires_at) && Number.isFinite(frame.connected_at) &&
          frame.token_expires_at > frame.connected_at ? frame.token_expires_at - frame.connected_at : null;
      this.trail.connectionState("live");
      this._armViewerEvents();
      this._openTabChannel();
      this._settleReady(null);
      if (this.resumedFrom) {
          const prior = this.resumedFrom;
          this.resumedFrom = null;
          this._carryOrchestrators(prior);
          // Renewal continuity requires a frame heard after the retiring socket's liveness probe.
          const continued = prior.ready && !prior.retired && prior.continuityUnproven !== true
              && this.renewalProbe !== null && prior.framesHeard > this.renewalProbe;
          if (continued) {
              this._continueFrom(prior);
          }
          if (this.healthResume) {
              if (continued) this.healthResume.complete("ok");
              else this.healthResume.fail("sse_resume_refused");
              this.healthResume = null;
          }
          prior._handOff(this);
      }
      if (this.handlers && this.handlers.hello) this.handlers.hello({ write: this.allowWrites });
      if (this.handlers && this.handlers.conn) this.handlers.conn("live");
      this._emit({ type: "connection", state: "live", account: this.account, device: this.deviceID });
      this._leases().replayOnReady();
      // Without continuity, refresh each machine's Session inventory.
      this._knownMachines().forEach((machine?: any) => { this._recoverSessions(machine); });
  },

  // Use the relay's token duration and the local elapsed time, without comparing clocks.
  _tokenRemainingMs(this: CloudClient) {
      if (this.tokenLifetimeMs === null || this.socketOpenedAt === null) return null;
      return this.tokenLifetimeMs - Math.max(0, this.now() - this.socketOpenedAt);
  },

  revalidate(this: CloudClient, reason?: any) {
      if (typeof this.lifecycle !== "function") return;
      try { this.lifecycle(reason); } catch (e: any) { /* the page's hook must never throw into it */ }
  },

  // A frame after the probe proves the predecessor still hears.
  _probeLiveness(this: CloudClient) {
      if (!this.ready || this.retired || !this.socket) return null;
      const mark = this.framesHeard;
      try { this._send({ type: "ping" }); } catch (e: any) { return null; }
      return mark;
  },

  _handOff(this: CloudClient, next?: any) {
      this.successor = next;
      this.successorWaiters.splice(0).forEach((waiter?: any) => { waiter(next); });
  },

  // A retired client hands work to the ready successor while a reconnect is still expected.
  _viaSuccessor(this: CloudClient, run?: any) {
      const runOn = (client: CloudClient) => Promise.resolve().then(() => run(client))
      let next = this.successor
      while (next && next.retired && next.successor) next = next.successor
      if (next?.ready) return runOn(next)
      let coming = false
      if (typeof this.lifecycle === "function") {
          try { coming = this.lifecycle("demand") } catch { coming = false }
      }
      const refusal = this.closedFailure || cloudError("cloud_reconnecting", "the cloud connection is being renewed")
      if (coming !== true) return Promise.reject(refusal)
      return new Promise((resolve, reject) => {
          let timer: ReturnType<typeof setTimeout> | null = null
          const waiter = (client: CloudClient) => {
              if (timer === null) return
              this.clearTimeout(timer)
              timer = null
              runOn(client).then(resolve, reject)
          }
          timer = this.setTimeout(() => {
              timer = null
              const index = this.successorWaiters.indexOf(waiter)
              if (index >= 0) this.successorWaiters.splice(index, 1)
              reject(refusal)
          }, this.readTimeoutMs)
          this.successorWaiters.push(waiter)
      })
  },

  _createKeyRing(this: CloudClient, options?: any, scoping?: any, resumeFrom?: any) {
      const opts = options || {};
      return new MachineKeyRing({
          keyID: () => this.keyID || "ms-1",
          machineKeyScoping: scoping,
          resolverContext: this,
          masterKeys: opts.masterKeys || null,
          masterKey: opts.masterKey || null,
          machinePairings: opts.machinePairings || null,
          senderKeys: opts.senderKeys || null,
          resolveMachinePairing: opts.resolveMachinePairing || null,
          resolveSenderKey: opts.resolveSenderKey || null,
          lookupMachinePairing: (machine?: any) => this._machinePairing(machine),
          lookupMasterKey: (keyID?: any) => this._masterKey(keyID),
          resumeFrom: resumeFrom || null,
          now: () => (this.viewerEvents ? this.viewerEvents.now() : Date.now()),
          createError: cloudError,
          createFailure: cloudFailure,
          machinePairingRequiredMessage: MACHINE_PAIRING_REQUIRED_MESSAGE
      });
  },

  _keys(this: CloudClient) {
      if (!this.keyRing) this.keyRing = this._createKeyRing(null, false, null);
      return this.keyRing;
  },

  async _senderKey(this: CloudClient, sender?: any, envelope?: any, probe?: any) {
      return this._keys().resolveSender(sender, envelope, probe);
  },

  async _masterKey(this: CloudClient, keyID?: any) { return this._keys().resolveMasterKey(keyID); },

  async _machinePairing(this: CloudClient, machine?: any, probe?: any) {
      return this._keys().resolveMachinePairingRecord(machine, probe);
  },

  forgetMachinePairingAnswer(this: CloudClient, machine?: any) {
      this._forgetPairingAnswer(machine);
      // Invalidate cached absence in other tabs of this device.
      if (typeof machine !== "string" || !machine) return;
      const message = { type: "paired", tab: this.tabID, machine };
      if (this.tabChannel) {
          try { this.tabChannel.postMessage(message); } catch (e: any) { }
          return;
      }
      if (typeof this.BroadcastChannel !== "function" || !this.deviceID) return;
      try {
          const channel = new this.BroadcastChannel("clawdline.cloud.tabs." + this.deviceID);
          channel.postMessage(message);
          channel.close();
      } catch (e: any) { /* a tab that cannot say it still reads again at its next renewal */ }
  },

  _forgetPairingAnswer(this: CloudClient, machine?: any) {
      if (typeof machine !== "string" || !machine) return;
      this._keys().forgetMachinePairing(machine);
      if (this.viewerRekey && this.viewerRekey.isPending(machine)) this.viewerRekey.cancel();
      (this as { _clearCarrierPairingRefusal?: (m: string) => void })._clearCarrierPairingRefusal?.(machine);
  },

  machineAccess(this: CloudClient, machine?: any) { return this._keys().machineAccess(machine); },

  /** The descriptor and app build the last authenticated `orch/` snapshot of `machine` named. */
  machineDescriptor(this: CloudClient, machine?: any) {
      const known = this.machineDescriptors.get(machine);
      return known ? Object.assign({}, known) : null;
  },

  /** Which machines this viewer's store answered with a pairing and which with none; ids only. */
  _notePairingLookup(this: CloudClient, machine?: any, value?: any) { this._keys().notePairingLookup(machine, value); },
  async _outboundMachinePairing(this: CloudClient, machine?: any) { return this._keys().resolveOutboundPairing(machine); },

  // Receive diagnostics contain stage and wire metadata only.
  async _receiveEnvelope(this: CloudClient, envelope?: any, realign?: any, receivedAt?: any) {
      const probe = envelopeProbe("other");
      try {
          return await this._openEnvelopeFrame(envelope, realign, probe, receivedAt);
      } catch (error: any) {
          this._recordReceiveFailure(error, envelope, realign, probe);
          viewerHealthFailed("viewer_decrypt_apply", error && error.code === "replay" ? "replay_rejected"
              : probe.stage === "apply" ? "apply_failed" : "decrypt_failed", { class: "read" });
          throw error;
      }
  },

  async _openEnvelopeFrame(this: CloudClient, envelope?: any, realign?: any, probe?: any, receivedAt?: any) {
      const openingAt = performance.now();
      probe.stage = "channel_parse";
      const channel = parseEnvelopeChannel(envelope && envelope.ch);
      const routedMachine = channel.kind === "session" || channel.kind === "transcript" ||
          channel.kind === "orch" || channel.kind === "ctl"
          ? decodedChannelSegment(channel.machine) : null;
      probe.routedMachine = routedMachine;
      probe.stage = "machine_pairing_lookup";
      const pairing = routedMachine ? await this._machinePairing(routedMachine, probe) : null;
      probe.stage = "pairing_key_id";
      this._compareKeyID(envelope, routedMachine, pairing && pairing.keyID);
      if (pairing && pairing.keyID !== envelope.key_id) {
          if (this.viewerRekey && pairing.legacy === false && envelope.sender === pairing.senderID) {
              // Do not await a reply on messageChain, which must read that reply; claim no sequence yet.
              await this.viewerRekey.request(pairing);
              if (this.viewerRekey.isPending(routedMachine)) {
                  throw cloudError("cloud_reconnecting", "the machine content key is being refreshed");
              }
          }
          throw cloudError("unknown_key",
              "the envelope does not match the selected machine's pairing");
      }
      probe.stage = "sender_key_lookup";
      if (pairing) {
          probe.senderKeySource = "pairing";
          probe.senderKeyFound = true;
      }
      const key = pairing ? pairing.senderKey
          : await this._senderKey(envelope && envelope.sender, envelope, probe);
      if (!key && routedMachine && this.machineKeyScoping && probe.pairing === null) {
          // A missing machine binding and sender pin means this route is unpaired.
          this._noteUnpairedMachine(routedMachine, envelope.sender);
          throw cloudFailure("machine_not_paired", "this browser holds no pairing for the envelope's machine",
              { detail: { machine: routedMachine } });
      }
      if (!key) throw cloudError("unknown_sender", "the envelope sender is not paired");
      let clear, master;
      try {
          probe.stage = "master_key_lookup";
          master = pairing ? pairing.masterKey : await this._masterKey(envelope.key_id);
          clear = await openEnvelope(envelope, master, key, probe);
      } catch (error: any) {
          // A remembered store key that no longer verifies is forgotten, so the next envelope
          // reads the store again: another tab of this browser may have paired since.
          if (!pairing) this._keys().forgetStoreSenderKeyIfMatches(envelope.sender, key);
          // Keep typed key-store refusals; normalize cryptographic failures for pairing repair.
          if (error && (error.code === "unknown_key" || error.code === "extractable_key")) throw error;
          probe.original = error;
          throw cloudError("unreadable_envelope",
              "this browser cannot decrypt the paired machine's Session data");
      }
      // The clear sender is outside the signature; trust the binding only after authenticating the channel.
      probe.stage = "paired_sender";
      if (pairing && pairing.senderID !== envelope.sender) {
          throw cloudError("unknown_sender",
              "the authenticated machine channel does not match its paired sender");
      }
      // Persist a legacy machine binding only after both signature verification and decryption.
      if (routedMachine && !pairing) {
          probe.stage = "legacy_binding";
          let migrated;
          try {
              migrated = this.bindLegacyMachine
                  ? await this.bindLegacyMachine(routedMachine, envelope.sender, envelope.key_id)
                  : { machineID: routedMachine, senderID: envelope.sender, keyID: this.keyID,
                      masterKey: await this._masterKey(this.keyID), senderKey: key, legacy: true };
          } catch (error: any) {
              // Keep a proved binding in memory if the store fails. Propagate typed binding refusals.
              if (!error || typeof error !== "object" || isFailureCode(error.code)) throw error;
              migrated = { machineID: routedMachine, senderID: envelope.sender, keyID: envelope.key_id,
                  masterKey: master, senderKey: key, legacy: true, unsaved: true };
              this._recordBindingUnsaved(error, envelope, routedMachine);
          }
          if (!migrated || migrated.machineID !== routedMachine ||
              migrated.senderID !== envelope.sender || !migrated.masterKey || !migrated.senderKey) {
              throw cloudError("machine_key_incomplete",
                  "the legacy machine pairing could not be persisted");
          }
          this._keys().recordBoundPairing(routedMachine, migrated);
      }
      if (routedMachine) this.unpairedMachines.delete(routedMachine);
      // A live envelope is the machine talking now; a realigned one is only what it said last.
      if (routedMachine && !realign) this.machineOffline.delete(routedMachine);
      this._sawAuthenticatedEnvelope(envelope, channel, routedMachine);
      probe.stage = "sequence";
      advanceRelaySequence(this, envelope, realign, () => cloudError("replay",
          realign ? "the retained channel sequence did not advance" : "the envelope sequence did not advance"));
      probe.stage = "payload";
      let payload;
      try { payload = clear.length ? JSON.parse(textDecoder.decode(clear)) : null; }
      catch (e: any) { throw cloudError("bad_payload", "the decrypted stream payload is not JSON"); }
      probe.stage = "apply";
      this._applySnapshot(channel, payload, envelope, realign, receivedAt ?? openingAt, openingAt);
  },

  // Count authenticated envelopes per sender and record orch/ as a proved diagnostic route.
  _sawAuthenticatedEnvelope(this: CloudClient, envelope?: any, channel?: any, routedMachine?: any) {
      try {
          const sender = envelope.sender;
          this.opensSinceReady.set(sender, (this.opensSinceReady.get(sender) || 0) + 1);
          if (channel.kind !== "orch" || !routedMachine) return;
          const seen = this.viewerVerified.get(routedMachine);
          this.viewerVerified.set(routedMachine, { sender, at_ms: this.viewerEvents.now() });
          // A Mac to deliver to may only just have become known.
          if (!seen || seen.sender !== sender) this._scheduleViewerEvents();
      } catch (e: any) { /* observing a success must never become a failure */ }
  },

  _noteUnpairedMachine(this: CloudClient, machine?: any, sender?: any, code?: any) {
      this._keys().noteUnpairedMachine(machine, sender, code);
  },

  _recordBindingUnsaved(this: CloudClient, error?: any, envelope?: any, machine?: any) {
      try {
          const thrown = errorFields(error);
          this.viewerEvents.record("cloud.receive.binding_unsaved", {
              machine, sender: envelope.sender, key_id: envelope.key_id,
              error_name: thrown.name, error_class: thrown.class, error_message: thrown.message,
              web_build: this.webBuild || null
          }, ["cloud.receive.binding_unsaved", machine, thrown.name].join("|"));
      } catch (e: any) { /* observing a failure must never become a second one */ }
  },

  _targetMachineHint(this: CloudClient) {
      try { return this._viewerEventTarget(); } catch (e: any) { return null; }
  },

  // Report the failure stage and original exception without retaining decrypted content.
  _recordReceiveFailure(this: CloudClient, error?: any, envelope?: any, realign?: any, probe?: any) {
      try {
          const now = this.viewerEvents.now();
          const thrown = errorFields(error);
          // The code is what was thrown; the name and words are the exception it replaced.
          const original = probe.original ? errorFields(probe.original) : thrown;
          const cause = probe.cause ? errorFields(probe.cause) : null;
          const meta = envelopeMetadata(envelope, realign);
          const target = this._targetMachineHint();
          const pairing = probe.pairing && typeof probe.pairing === "object" ? probe.pairing : null;
          const keySummary = this._keys().diagnosticSummary();
          const opens = [...this.opensSinceReady.values()].reduce((total, count) => total + count, 0);
          const data = { ...meta,
              code: thrown.code,
              stage: probe.stage,
              error_name: original.name,
              error_class: original.class,
              error_message: original.message,
              cause_name: cause ? cause.name : null,
              cause_message: cause ? cause.message : null,
              browser_key_id: typeof this.keyID === "string" ? this.keyID.slice(0, 64) : null,
              opens_since_ready_sender: meta.sender ? this.opensSinceReady.get(meta.sender) || 0 : 0,
              opens_since_ready_total: opens,
              sender_key_found: probe.senderKeyFound,
              sender_key_source: probe.senderKeySource,
              sender_key_lookup_ms: probe.senderKeyLookupMs,
              senders_with_keys: keySummary.senderKeysFound.slice(0, 8),
              senders_without_keys: keySummary.senderKeysMissing.slice(0, 8),
              routed_machine: typeof probe.routedMachine === "string"
                  ? probe.routedMachine.slice(0, 128) : null,
              // `undefined` is "never looked up" (the channel did not parse, or names no machine).
              pairing_found: probe.pairing === undefined ? null : !!pairing,
              pairing_found_before: probe.pairingFoundBefore,
              pairing_legacy: pairing ? pairing.legacy === true : null,
              pairing_key_id: pairing && typeof pairing.keyID === "string" ? pairing.keyID.slice(0, 64) : null,
              pairing_sender: pairing && typeof pairing.senderID === "string"
                  ? pairing.senderID.slice(0, 128) : null,
              pairing_source: probe.pairingSource,
              pairing_lookup_ms: probe.pairingLookupMs,
              machines_with_pairing: keySummary.withPairing.slice(0, 8),
              machines_without_pairing: keySummary.withoutPairing.slice(0, 8),
              target_machine: target ? target.machine : null,
              target_sender: target ? target.sender : null,
              sender_is_target: target && target.sender && meta.sender
                  ? target.sender === meta.sender : null,
              ...receiveContext(this, now),
          };
          const outcome = this.viewerEvents.record("cloud.receive.failed", data, [
              "cloud.receive.failed", thrown.code, probe.stage, meta.channel_kind, meta.machine,
              meta.sender, meta.key_id, original.name, meta.realign
          ].join("|"));
          if (error && typeof error === "object") {
              Object.defineProperty(error, "viewerEvent", { configurable: true, enumerable: false,
                  value: outcome });
          }
      } catch (e: any) { /* observing a failure must never become a second one */ }
  },

  // Frame diagnostics skip errors already attributed to an envelope.
  _recordFrameFailure(this: CloudClient, error?: any, raw?: any) {
      try {
          if (error && typeof error === "object" && error.viewerEvent) return;
          const thrown = errorFields(error);
          const type = typeof raw === "string"
              ? ((/"type"\s*:\s*"([a-z_]{1,32})"/.exec(raw.slice(0, 256)) || [])[1] || null) : "binary";
          const now = this.viewerEvents.now();
          this.viewerEvents.record("cloud.frame.failed", {
              frame_type: type, code: thrown.code, layer: error && typeof error.layer === "string"
                  ? error.layer.slice(0, 32) : null,
              error_name: thrown.name, error_class: thrown.class, error_message: thrown.message,
              ...receiveContext(this, now),
          }, ["cloud.frame.failed", type, thrown.code, thrown.name].join("|"));
      } catch (e: any) { /* observing a failure must never become a second one */ }
  },

  // Capture the row sequence and inventory before requesting its replacement.
  _sessionRowMark(this: CloudClient, machine?: any, session?: any) {
      try {
          return this.sessionSequenceByKey.get(sessionIdentityKey({ machine, session })) || 0;
      } catch (e: any) { return 0; }
  },

  // Apply the authenticated response only if a newer row or inventory has not superseded the request.
  _applyAnsweredSessionRow(this: CloudClient, machine?: any, session?: any, payload?: any, mark?: any) {
      const row = payload && typeof payload === "object" && !Array.isArray(payload) ? payload.session : null;
      if (!row || typeof row !== "object" || Array.isArray(row) || row.id !== session) return false;
      let identity;
      try { identity = sessionIdentity({ machine, session }); } catch (e: any) { return false; }
      const key = sessionIdentityKey(identity);
      if ((this.sessionSequenceByKey.get(key) || 0) !== (mark || 0)) return false;
      const knownInventory = this.sessionInventoryByMachine.get(identity.machine);
      if (knownInventory && !knownInventory.ids.has(key)) return false;
      this._holdSessionRow(key, row, identity);
      this.sessionKeysHeard.add(key);
      const sessions = this._publishSessions(this.sessionsAtMs);
      this._emit({ type: "sessions", data: sessions, identity, answered: true });
      return true;
  },
}

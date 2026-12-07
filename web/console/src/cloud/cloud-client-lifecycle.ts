// Promoted from web/console/src/legacy/js/net/cloud-client.js.
import type { CloudClient } from "./cloud-runtime.ts"
import { decodedChannelSegment, sessionIdentity, sessionIdentityKey, base64Bytes, openEnvelope, parseEnvelopeChannel, validRekeyControl, MachineKeyRing, viewerHealthBegin, viewerHealthFailed, cloudFailure, failureFromRelay, closeCodeName, isFailureCode, pageContext, envelopeMetadata, errorFields, textDecoder, textEncoder, MACHINE_PAIRING_REQUIRED_MESSAGE, cloudError, bytesToBase64 } from "./cloud-client-shared.ts"

export const cloudClientPart1 = {

  events(this: CloudClient, listener?: any) {
      if (typeof listener !== "function") throw new TypeError("events() needs a listener");
      this.listeners.add(listener);
      var self = this;
      return function () { self.listeners.delete(listener); };
  },


  _emit(this: CloudClient, event?: any) {
      this.listeners.forEach(function (listener?: any) {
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
      var ws = new this.WebSocket(this.url,
          ["clawdline.v1", "clawdline.token." + this.deviceToken]);
      this.socket = ws;
      if (this.resumedFrom) this.renewalProbe = this.resumedFrom._probeLiveness();
      // A client that takes over from another tries to resume its stream: `_becameReady` says
      // whether the relay's delivery continued or the rows have to be asked for again.
      this.healthResume = this.resumedFrom ? viewerHealthBegin("viewer_sse_resume", "transport") : null;
      this.socketOpenedAt = this.now();
      this._forgetSocketSubscriptions();
      var self = this;
      ws.onmessage = function (event?: any) {
          var receivedAt = performance.now();
          self.messageChain = self.messageChain.then(function () {
              return self._receive(event.data, receivedAt);
          }).catch(function (error?: any) {
              self._recordFrameFailure(error, event.data);
              self._emit({ type: "error", error: error });
          });
      };
      ws.onerror = function () {
          self._emit({ type: "error", error: cloudError("socket_error", "the cloud connection failed") });
      };
      ws.onclose = function (event?: any) {
          // A socket this client closed itself (`stop`, `retire`) has already failed what it
          // held, and its trail may belong to the replacement by now: nothing below is its to say.
          var ours = self.socket === ws;
          if (ours) {
              self.socket = null;
              if (self.viewerRekey) self.viewerRekey.cancel();
              self._forgetSocketSubscriptions();
          }
          self.ready = false;
          // B3: the relay's own word for why, which used to be thrown away with the event. The
          // last `error` frame names it best; the close code is the fallback (§11.7).
          var closeCode = event && Number.isInteger(event.code) ? event.code : null;
          // Most relay `error` frames refuse one frame and deliberately keep the socket open.
          // A later network close must not inherit that old refusal. `token_superseded` is the
          // only closing reason that is more specific than its 4401 close code.
          var framedCode = self.lastRelayError && self.lastRelayError.code;
          var relayCode = framedCode === "token_superseded" && closeCode === 4401
              ? framedCode : closeCodeName(closeCode);
          var dropped = relayCode
              ? failureFromRelay(relayCode, { message: "the relay closed the connection" })
              : cloudError("offline", "the cloud connection dropped");
          if (ours && self.healthResume) {
              self.healthResume.fail("carrier_closed");
              self.healthResume = null;
          }
          if (ours) {
              self.closedFailure = dropped;
              self.trail.closed(closeCode);
              self.trail.connectionState("offline");
          }
          self._disarmViewerEvents();
          self._closeTabChannel();
          self._settleReady(dropped);
          if (ours) self._endSessionRecovery();
          // Every read still waiting was waiting on this socket. Left alone they would sit out
          // their whole timeout behind a skeleton for a connection that is already gone.
          self._failAllReads(dropped);
          if (self.connectionAnnounced && self.handlers && self.handlers.conn) {
              self.handlers.conn("offline");
          }
          self._emit({ type: "connection", state: "offline", code: closeCode,
              failure: relayCode || null });
      };
  },


  stop(this: CloudClient) {
      this._shutdown(cloudError("offline", "the cloud connection was stopped"));
  },


  /** Hand an authenticated replacement client the UI before closing this socket. A retired
   *  socket may still fail its own in-flight reads, but it must not overwrite the replacement's
   *  connection indicator with an `offline` callback.
   *
   *  What it fails them with is `cloud_reconnecting` (B7): a renewal is this page's own
   *  credential maintenance, the person can press again at once, and "the cloud connection
   *  dropped" said the opposite of both. */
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
      var ws = this.socket;
      this.socket = null;
      this._forgetSocketSubscriptions();
      this.ready = false;
      this.closedFailure = failure;
      this._disarmViewerEvents();
      this._closeTabChannel();
      this._settleReady(failure);
      this._endSessionRecovery();
      this._failAllReads(failure, acknowledgementFailure);
      if (ws) ws.close(1000, "viewer stopped");
  },


  /** Opening a WebSocket is not authentication. The hosted boot must not install this client
   *  until the signed challenge has produced the relay's `ready` frame; otherwise the first
   *  transcript request races the handshake and visibly fails with "connection is not ready". */
  whenReady(this: CloudClient) {
      if (this.ready) return Promise.resolve(this);
      if (!this.socket) {
          return Promise.reject(cloudError("offline", "the cloud socket is not open"));
      }
      var self = this;
      return new Promise(function (resolve?: any, reject?: any) {
          self.readyWaiters.push({ resolve: resolve, reject: reject });
      });
  },


  _settleReady(this: CloudClient, error?: any) {
      var waiters = this.readyWaiters.splice(0);
      var self = this;
      waiters.forEach(function (waiter?: any) {
          if (error) waiter.reject(error); else waiter.resolve(self);
      });
  },


  refresh(this: CloudClient) {
      this.stop();
      return this.start();
  },


  async _receive(this: CloudClient, raw?: any, receivedAt?: any) {
      if (typeof raw !== "string") throw cloudError("bad_frame", "the relay sent a binary frame");
      var frame;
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
      if (frame.type === "ack") {
          this._relayAnswered(frame, null, receivedAt);
          this._emit(frame);
          return;
      }
      if (frame.type === "publish_error") {
          this._relayAnswered(frame, failureFromRelay(frame.code, {
              field: frame.field, fromPublishError: true,
              message: "the relay refused this publish"
          }), receivedAt);
          this._emit(frame);
          return;
      }
      if (frame.type === "subscriptions") {
          this._reconcileSubscriptions(frame);
          this._emit(frame);
          return;
      }
      if (frame.type === "terminal_connections_result" || frame.type === "terminal_connection_gone") {
          this._emit(frame);
          return;
      }
      if (frame.type === "pong") {
          this._emit(frame);
          return;
      }
      if (frame.type === "error") {
          var relayCode = isFailureCode(frame.code) ? frame.code : "relay_error";
          this.lastRelayError = { code: relayCode };
          this.trail.relayError(relayCode);
          // `malformed_envelope` is only ever a publish's; every other refusal on an open socket
          // answers the oldest subscription frame still waiting, if there is one.
          var refusedChannels = relayCode !== "malformed_envelope" ? this._subscriptionRefused(relayCode) : [];
          var refusal: any = failureFromRelay(relayCode, { message: "the relay refused a frame" });
          refusal.subscriptionChannels = refusedChannels;
          throw refusal;
      }
      throw cloudError("bad_frame", "unknown relay frame type");
  },


  _resumeMachineAfterRekey(this: CloudClient, pairing?: any) {
      var machine = pairing.machineID;
      this.machinePairings.set(machine, pairing);
      if (!this.ready || this.retired) return;
      // Re-request retained state, including on read-only sockets. No claim that the discarded
      // first envelope was delivered: only the newly verified copy can advance replay state.
      var channels = this._leases().channelsForMachine(machine, decodedChannelSegment);
      if (channels.length) {
          this._sendSubscriptionFrame("unsubscribe", channels);
          this._sendSubscriptionFrame("subscribe", channels);
      }
      // Only idempotent reads are replayed. Actions retain their original delivery uncertainty.
      this.readWaiters.forEach(function (waiters?: any) {
          if (waiters.machine === machine && !waiters.action && waiters.rekeyRetry) waiters.rekeyRetry();
      });
      this.sessionRecoveryAsked.delete(machine);
      this._recoverSessions(machine);
      this._emit({ type: "content_key_updated", machine: machine });
  },


  async _answerChallenge(this: CloudClient, frame?: any) {
      var challengeBytes;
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
      var base = [frame.context, frame.account, frame.device, frame.challenge].join("|");
      var signature = await crypto.subtle.sign({ name: "Ed25519" }, this.devicePrivateKey,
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
          var prior = this.resumedFrom;
          this.resumedFrom = null;
          this._carryOrchestrators(prior);
          // A renewal: the socket this one replaces is still up — it heard a frame after the ping
          // sent when this client began connecting — so nothing published since then was lost; it
          // went to that socket. Take what it heard meanwhile. A socket left half-open by a network
          // change still reads `ready` and hears nothing, so its successor is not a renewal and
          // recovers the rows like any reconnection.
          var continued = prior.ready && !prior.retired && prior.continuityUnproven !== true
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
      // Any connection that did not take over from a live socket — a first one, a return from a
      // page the browser froze, a reconnect after a drop — may follow a relay eviction, whose replay holds
      // no rows. Every machine that says it can answer is asked for its rows; a renewal already
      // carries which ones this viewer asked (`_continueFrom`), so it asks none of them again.
      this._knownMachines().forEach(function (this: any, machine?: any) { this._recoverSessions(machine); }, this);
  },


  /**
   * How long this socket's device token has left by the relay's own count, or null when the relay
   * did not say. `keepConnected` renews from this rather than from the API's `expires_at` read
   * against this device's clock.
   */
  _tokenRemainingMs(this: CloudClient) {
      if (this.tokenLifetimeMs === null || this.socketOpenedAt === null) return null;
      return this.tokenLifetimeMs - Math.max(0, this.now() - this.socketOpenedAt);
  },


  /**
   * The page asking whether what it shows is still true (`main.js`, on `visibilitychange`). For
   * this transport that is a question about the socket, and the socket's lifecycle belongs to
   * `keepConnected`, which set `lifecycle`: a page back from a long hide gets a fresh socket and
   * the relay's realignment. Called for its effect; a client with no lifecycle does nothing.
   */
  revalidate(this: CloudClient, reason?: any) {
      if (typeof this.lifecycle !== "function") return;
      try { this.lifecycle(reason); } catch (e: any) { /* the page's hook must never throw into it */ }
  },


  /**
   * Ask the relay to answer this socket (`{"type":"ping"}`, which the relay's hibernating object
   * answers without waking) and return how many frames it had heard before asking, or null when it
   * cannot be asked. A renewal's successor calls this as it starts connecting (`_becameReady`).
   */
  _probeLiveness(this: CloudClient) {
      if (!this.ready || this.retired || !this.socket) return null;
      var mark = this.framesHeard;
      try { this._send({ type: "ping" }); } catch (e: any) { return null; }
      return mark;
  },


  /** The client that resumed from this one is ready: it runs what was waiting here, and what comes later. */
  _handOff(this: CloudClient, next?: any) {
      this.successor = next;
      this.successorWaiters.splice(0).forEach(function (waiter?: any) { waiter(next); });
  },


  /**
   * `run(client)` on the ready client that replaced this retired one: at once if there is one;
   * otherwise once it is ready, if `keepConnected` says a connection is on its way, and within this
   * client's read bound. With nothing on its way — the loop has ended — the refusal is the one a
   * retired client has always given. A hidden page is no different: its connection is kept.
   */
  _viaSuccessor(this: CloudClient, run?: any) {
      var next = this.successor;
      while (next && next.retired && next.successor) next = next.successor;
      if (next && next.ready) return Promise.resolve().then(function () { return run(next); });
      var self = this;
      var coming = false;
      if (typeof self.lifecycle === "function") {
          try { coming = self.lifecycle("demand"); } catch (e: any) { coming = false; }
      }
      var refusal = this.closedFailure || cloudError("cloud_reconnecting", "the cloud connection is being renewed");
      if (coming !== true) return Promise.reject(refusal);
      return new Promise(function (resolve?: any, reject?: any) {
          var timer: any = null;
          var waiter = function (client?: any) {
              if (timer === null) return;
              self.clearTimeout(timer);
              timer = null;
              Promise.resolve().then(function () { return run(client); }).then(resolve, reject);
          };
          var giveUp = function () {
              timer = null;
              var index = self.successorWaiters.indexOf(waiter);
              if (index >= 0) self.successorWaiters.splice(index, 1);
              reject(refusal);
          };
          timer = self.setTimeout(giveUp, self.readTimeoutMs);
          self.successorWaiters.push(waiter);
      });
  },


  _createKeyRing(this: CloudClient, options?: any, scoping?: any, resumeFrom?: any) {
      var opts = options || {};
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


  async _masterKey(this: CloudClient, keyID?: any) {
      return this._keys().resolveMasterKey(keyID);
  },


  async _machinePairing(this: CloudClient, machine?: any, probe?: any) {
      return this._keys().resolveMachinePairingRecord(machine, probe);
  },


  /**
   * A pairing for `machine` was just stored: all earlier answers may be superseded.
   * The composition root calls this when a Pair a Browser flow completes.
   */
  forgetMachinePairingAnswer(this: CloudClient, machine?: any) {
      this._forgetPairingAnswer(machine);
      // Every other tab of this browser reads the same key store and remembers its own "none" for
      // this machine and its sender until its next renewal, about four and a half minutes: one
      // message on the tabs' channel tells them now (`_openTabChannel`). Sent on a channel opened
      // for it when this client's own is closed — a pairing is often completed with the socket down.
      if (typeof machine !== "string" || !machine) return;
      var message = { type: "paired", tab: this.tabID, machine: machine };
      if (this.tabChannel) {
          try { this.tabChannel.postMessage(message); } catch (e: any) { }
          return;
      }
      if (typeof this.BroadcastChannel !== "function" || !this.deviceID) return;
      try {
          var channel = new this.BroadcastChannel("clawdline.cloud.tabs." + this.deviceID);
          channel.postMessage(message);
          channel.close();
      } catch (e: any) { /* a tab that cannot say it still reads again at its next renewal */ }
  },


  _forgetPairingAnswer(this: CloudClient, machine?: any) {
      if (typeof machine !== "string" || !machine) return;
      this._keys().forgetMachinePairing(machine);
      if (this.viewerRekey && this.viewerRekey.isPending(machine)) this.viewerRekey.cancel();
  },


  /**
   * What this browser knows about reading `machine`: `not_paired` when its envelopes arrived and
   * nothing here — no pairing, no legacy binding, no sender key — could be applied to them, with
   * the sender they named. A surface that offers Pair a Browser for a selected machine reads
   * this; the account's door does not.
   */
  machineAccess(this: CloudClient, machine?: any) {
      return this._keys().machineAccess(machine);
  },


  /** The descriptor and app build the last authenticated `orch/` snapshot of `machine` named. */
  machineDescriptor(this: CloudClient, machine?: any) {
      var known = this.machineDescriptors.get(machine);
      return known ? Object.assign({}, known) : null;
  },


  /** Which machines this viewer's store answered with a pairing and which with none; ids only. */
  _notePairingLookup(this: CloudClient, machine?: any, value?: any) {
      this._keys().notePairingLookup(machine, value);
  },


  async _outboundMachinePairing(this: CloudClient, machine?: any) {
      return this._keys().resolveOutboundPairing(machine);
  },


  /**
   * One envelope, and — when it fails — one row saying where and why (`cloud/viewer-events.ts`).
   *
   * The row is written here, at the failure, rather than by whoever listens to the `error`
   * event: by then `unreadable_envelope` has already replaced the exception that meant
   * something. `probe.stage` is set before each step, so the stage is where it threw.
   */
  async _receiveEnvelope(this: CloudClient, envelope?: any, realign?: any, receivedAt?: any) {
      var probe = { stage: "other", original: null, cause: null, senderKeyFound: null,
          senderKeySource: null, senderKeyLookupMs: null, routedMachine: null,
          pairing: undefined, pairingSource: null, pairingLookupMs: null, pairingFoundBefore: null };
      try {
          return await this._openEnvelopeFrame(envelope, realign, probe, receivedAt);
      } catch (error: any) {
          this._recordReceiveFailure(error, envelope, realign, probe);
          // The answer this envelope may have carried never reached its read: replay, the apply
          // step, or anything before the payload opened (lookup, signature, decryption).
          viewerHealthFailed("viewer_decrypt_apply", error && error.code === "replay" ? "replay_rejected"
              : probe.stage === "apply" ? "apply_failed" : "decrypt_failed", { class: "read" });
          throw error;
      }
  },


  async _openEnvelopeFrame(this: CloudClient, envelope?: any, realign?: any, probe?: any, receivedAt?: any) {
      var openingAt = performance.now();
      probe.stage = "channel_parse";
      var channel = parseEnvelopeChannel(envelope && envelope.ch);
      var routedMachine = channel.kind === "session" || channel.kind === "transcript" ||
          channel.kind === "orch" || channel.kind === "ctl"
          ? decodedChannelSegment(channel.machine) : null;
      probe.routedMachine = routedMachine;
      probe.stage = "machine_pairing_lookup";
      var pairing = routedMachine ? await this._machinePairing(routedMachine, probe) : null;
      probe.stage = "pairing_key_id";
      this._compareKeyID(envelope, routedMachine, pairing && pairing.keyID);
      if (pairing && pairing.keyID !== envelope.key_id) {
          if (this.viewerRekey && pairing.legacy === false && envelope.sender === pairing.senderID) {
              // Reserve no replay claim and retain no payload. Do not wait for an answer on
              // messageChain: that very chain is how the raw answer reaches the operation.
              await this.viewerRekey.request(pairing);
              if (this.viewerRekey.isPending(routedMachine)) {
                  // The existing transient code keeps automatic refresh out of the explicit
                  // Pair a Browser repair door. This envelope still was not applied.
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
      var key = pairing ? pairing.senderKey
          : await this._senderKey(envelope && envelope.sender, envelope, probe);
      if (!key && routedMachine && this.machineKeyScoping && probe.pairing === null) {
          // A machine this browser holds no pairing for, from a sender it holds no key for: a
          // second machine on the account (an enrolled executor) that the relay also delivers
          // here. Nothing about this browser's keys is wrong, so this is that machine's state and
          // never the account's decrypt door. A pairing, a legacy binding or a sender pin keeps
          // `unknown_sender` and whatever follows it, key drift included.
          this._noteUnpairedMachine(routedMachine, envelope.sender);
          throw cloudFailure("machine_not_paired", "this browser holds no pairing for the envelope's machine",
              { detail: { machine: routedMachine } });
      }
      if (!key) throw cloudError("unknown_sender", "the envelope sender is not paired");
      var clear;
      try {
          probe.stage = "master_key_lookup";
          var master = pairing ? pairing.masterKey : await this._masterKey(envelope.key_id);
          clear = await openEnvelope(envelope, master, key, probe);
      } catch (error: any) {
          // A remembered store key that no longer verifies is forgotten, so the next envelope
          // reads the store again: another tab of this browser may have paired since.
          if (!pairing) this._keys().forgetStoreSenderKeyIfMatches(envelope.sender, key);
          // Relay readiness proves the viewer's signing identity, not that the account content
          // key in this browser still matches the Mac. WebCrypto otherwise reports a bare
          // OperationError, which left the page claiming "live" over an empty Session list.
          // Preserve our own typed key-store failures; normalize signature/decryption failures
          // so the composition root can offer the existing same-device repair flow.
          if (error && (error.code === "unknown_key" || error.code === "extractable_key")) throw error;
          // The row keeps what this sentence replaces.
          probe.original = error;
          throw cloudError("unreadable_envelope",
              "this browser cannot decrypt the paired machine's Session data");
      }
      // `sender` is the one clear envelope field excluded from the signature. Select the key
      // from the persisted machine binding, verify/decrypt the channel, and only then accept
      // that clear sender spelling as the owner of the authenticated route.
      probe.stage = "paired_sender";
      if (pairing && pairing.senderID !== envelope.sender) {
          throw cloudError("unknown_sender",
              "the authenticated machine channel does not match its paired sender");
      }
      // Pre-scoping browsers know the sender pin and account key but not which machine owns
      // them. The signed channel and successful decrypt are the only safe migration witness:
      // never persist a route from the clear sender/header before both checks have passed.
      if (routedMachine && !pairing) {
          probe.stage = "legacy_binding";
          var migrated;
          try {
              migrated = this.bindLegacyMachine
                  ? await this.bindLegacyMachine(routedMachine, envelope.sender, envelope.key_id)
                  : { machineID: routedMachine, senderID: envelope.sender, keyID: this.keyID,
                      masterKey: await this._masterKey(this.keyID), senderKey: key, legacy: true };
          } catch (error: any) {
              // A typed refusal (`machine_pairing_required`) says the binding is wrong. Anything
              // else is the key store failing to read or write it — a full quota — after the
              // signature and the decrypt above already proved this sender and content key for
              // the machine. Holding that proof in memory applies this envelope and the next ones
              // instead of dropping each of them on the same write; a later page binds again.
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
      var previous = this.sequenceBySender.get(envelope.sender);
      if (realign) {
          var realignKey = envelope.sender + "\n" + envelope.ch;
          var channelPrevious = this.realignSequenceByChannel.get(realignKey);
          if (channelPrevious !== undefined && envelope.seq <= channelPrevious) {
              throw cloudError("replay", "the retained channel sequence did not advance");
          }
          this.realignSequenceByChannel.set(realignKey, envelope.seq);
      } else if (previous !== undefined && envelope.seq <= previous) {
          throw cloudError("replay", "the envelope sequence did not advance");
      }
      if (previous === undefined || envelope.seq > previous) {
          this.sequenceBySender.set(envelope.sender, envelope.seq);
      }
      probe.stage = "payload";
      var payload;
      try { payload = clear.length ? JSON.parse(textDecoder.decode(clear)) : null; }
      catch (e: any) { throw cloudError("bad_payload", "the decrypted stream payload is not JSON"); }
      probe.stage = "apply";
      this._applySnapshot(channel, payload, envelope, realign, receivedAt ?? openingAt, openingAt);
  },


  /**
   * An envelope this browser's pairing for its machine accepted — signature, decrypt, paired
   * sender and any legacy binding all passed: counted per sender, and an `orch/` one names its
   * machine as one delivery may go to. Never throws: the receive path does not wait on it.
   */
  _sawAuthenticatedEnvelope(this: CloudClient, envelope?: any, channel?: any, routedMachine?: any) {
      try {
          var sender = envelope.sender;
          this.opensSinceReady.set(sender, (this.opensSinceReady.get(sender) || 0) + 1);
          if (channel.kind !== "orch" || !routedMachine) return;
          var seen = this.viewerVerified.get(routedMachine);
          this.viewerVerified.set(routedMachine, { sender: sender, at_ms: this.viewerEvents.now() });
          // A Mac to deliver to may only just have become known.
          if (!seen || seen.sender !== sender) this._scheduleViewerEvents();
      } catch (e: any) { /* observing a success must never become a failure */ }
  },


  /** One machine's "not paired in this browser" state, bounded to the last eight machines. */
  _noteUnpairedMachine(this: CloudClient, machine?: any, sender?: any, code?: any) {
      this._keys().noteUnpairedMachine(machine, sender, code);
  },


  /** A legacy binding proven but not stored: one row, rate limited like the rest. Never throws. */
  _recordBindingUnsaved(this: CloudClient, error?: any, envelope?: any, machine?: any) {
      try {
          var thrown = errorFields(error);
          this.viewerEvents.record("cloud.receive.binding_unsaved", {
              machine: machine, sender: envelope.sender, key_id: envelope.key_id,
              error_name: thrown.name, error_class: thrown.class, error_message: thrown.message,
              web_build: this.webBuild || null
          }, ["cloud.receive.binding_unsaved", machine, thrown.name].join("|"));
      } catch (e: any) { /* observing a failure must never become a second one */ }
  },


  /** The Mac rows go to if one can be named without refusing, and the sender that signs for it. */
  _targetMachineHint(this: CloudClient) {
      try { return this._viewerEventTarget(); } catch (e: any) { return null; }
  },


  /**
   * One `cloud.receive.failed` row: the code that is about to be thrown, the stage it was thrown
   * from and the exception underneath it, the envelope's metadata, and the context that tells a
   * machine this browser is not paired with (H1a) from a paired one whose pairing is incomplete
   * or under another key id (H1b), a realigned old snapshot (H2), a key store failing on resume
   * (H3) and an envelope that was never valid (H4). Never throws; never holds nonce, ct, sig or
   * any key — of a pairing only its kind, key id and sender id.
   */
  _recordReceiveFailure(this: CloudClient, error?: any, envelope?: any, realign?: any, probe?: any) {
      try {
          var now = this.viewerEvents.now();
          var thrown = errorFields(error);
          // The code is what was thrown; the name and words are the exception it replaced.
          var original = probe.original ? errorFields(probe.original) : thrown;
          var cause = probe.cause ? errorFields(probe.cause) : null;
          var meta = envelopeMetadata(envelope, realign);
          var target = this._targetMachineHint();
          var pairing = probe.pairing && typeof probe.pairing === "object" ? probe.pairing : null;
          var keySummary = this._keys().diagnosticSummary();
          var withPairing = keySummary.withPairing;
          var withoutPairing = keySummary.withoutPairing;
          var found = keySummary.senderKeysFound;
          var missing = keySummary.senderKeysMissing;
          var opensTotal = 0;
          this.opensSinceReady.forEach(function (count?: any) { opensTotal += count; });
          var data = Object.assign(meta, {
              code: thrown.code,
              stage: probe.stage,
              error_name: original.name,
              error_class: original.class,
              error_message: original.message,
              cause_name: cause ? cause.name : null,
              cause_message: cause ? cause.message : null,
              browser_key_id: typeof this.keyID === "string" ? this.keyID.slice(0, 64) : null,
              socket_ready: this.ready,
              ms_since_ready: this.readyAt === null ? null : Math.max(0, now - this.readyAt),
              opens_since_ready_sender: meta.sender ? this.opensSinceReady.get(meta.sender) || 0 : 0,
              opens_since_ready_total: opensTotal,
              sender_key_found: probe.senderKeyFound,
              sender_key_source: probe.senderKeySource,
              sender_key_lookup_ms: probe.senderKeyLookupMs,
              senders_with_keys: found.slice(0, 8),
              senders_without_keys: missing.slice(0, 8),
              routed_machine: typeof probe.routedMachine === "string"
                  ? probe.routedMachine.slice(0, 128) : null,
              // `undefined` is "never looked up" (the channel did not parse, or names no machine).
              pairing_found: probe.pairing === undefined ? null : !!pairing,
              // What this viewer's previous lookup for the same machine answered: a store that
              // said yes and now says no is not a machine that was never paired.
              pairing_found_before: probe.pairingFoundBefore,
              pairing_legacy: pairing ? pairing.legacy === true : null,
              pairing_key_id: pairing && typeof pairing.keyID === "string" ? pairing.keyID.slice(0, 64) : null,
              pairing_sender: pairing && typeof pairing.senderID === "string"
                  ? pairing.senderID.slice(0, 128) : null,
              pairing_source: probe.pairingSource,
              pairing_lookup_ms: probe.pairingLookupMs,
              machines_with_pairing: withPairing.slice(0, 8),
              machines_without_pairing: withoutPairing.slice(0, 8),
              target_machine: target ? target.machine : null,
              target_sender: target ? target.sender : null,
              sender_is_target: target && target.sender && meta.sender
                  ? target.sender === meta.sender : null,
              web_build: this.webBuild || null
          }, pageContext(now));
          var outcome = this.viewerEvents.record("cloud.receive.failed", data, [
              "cloud.receive.failed", thrown.code, probe.stage, meta.channel_kind, meta.machine,
              meta.sender, meta.key_id, original.name, meta.realign
          ].join("|"));
          if (error && typeof error === "object") {
              Object.defineProperty(error, "viewerEvent", { configurable: true, enumerable: false,
                  value: outcome });
          }
      } catch (e: any) { /* observing a failure must never become a second one */ }
  },


  /** A frame that failed before or outside an envelope: one generic row, rate limited like the rest. */
  _recordFrameFailure(this: CloudClient, error?: any, raw?: any) {
      try {
          if (error && typeof error === "object" && error.viewerEvent) return;
          var thrown = errorFields(error);
          var type = typeof raw === "string"
              ? ((/"type"\s*:\s*"([a-z_]{1,32})"/.exec(raw.slice(0, 256)) || [])[1] || null) : "binary";
          var now = this.viewerEvents.now();
          this.viewerEvents.record("cloud.frame.failed", Object.assign({
              frame_type: type, code: thrown.code, layer: error && typeof error.layer === "string"
                  ? error.layer.slice(0, 32) : null,
              error_name: thrown.name, error_class: thrown.class, error_message: thrown.message,
              socket_ready: this.ready,
              ms_since_ready: this.readyAt === null ? null : Math.max(0, now - this.readyAt),
              web_build: this.webBuild || null
          }, pageContext(now)), ["cloud.frame.failed", type, thrown.code, thrown.name].join("|"));
      } catch (e: any) { /* observing a failure must never become a second one */ }
  },


  /**
   * Where one Session's row stands before a `sessions.row` ask: the sequence of the last s/
   * envelope this page took for it, or 0. `_applyAnsweredSessionRow` takes the answer's row only
   * if no envelope moved that since, so an answer can never put back a row older than one the
   * channel delivered while the ask was out.
   */
  _sessionRowMark(this: CloudClient, machine?: any, session?: any) {
      try {
          return this.sessionSequenceByKey.get(sessionIdentityKey({ machine: machine, session: session })) || 0;
      } catch (e: any) { return 0; }
  },


  /**
   * The row a `sessions.row` answer carried (the machine's `stateRow`), taken as if its s/
   * envelope had arrived. On 2026-10-16 a phone pressed "read again" on a waiting Session, the
   * machine read the menu whole and published it on s/ with `fanout=0`: this page held no
   * subscription to that channel at that moment, and the answer that did reach it said only that
   * the row had been asked for. The card said the choices were on their way until a later ask
   * happened to land while the channel was held. The answer is sealed by the machine like any
   * read; it carries the same payload s/ was given. Answers whether the row was taken.
   */
  _applyAnsweredSessionRow(this: CloudClient, machine?: any, session?: any, payload?: any, mark?: any) {
      var row = payload && typeof payload === "object" && !Array.isArray(payload) ? payload.session : null;
      if (!row || typeof row !== "object" || Array.isArray(row) || row.id !== session) return false;
      var identity;
      try { identity = sessionIdentity({ machine: machine, session: session }); } catch (e: any) { return false; }
      var key = sessionIdentityKey(identity);
      if ((this.sessionSequenceByKey.get(key) || 0) !== (mark || 0)) return false;
      var knownInventory = this.sessionInventoryByMachine.get(identity.machine);
      if (knownInventory && !knownInventory.ids.has(key)) return false;
      this.sessionSnapshots.set(key, Object.assign({}, row, typeof row.identity === "string" ? { sessionBinding: row.identity } : {}, {
          id: row.id, machine: identity.machine, session: identity.session, identity: identity
      }));
      this.sessionKeysHeard.add(key);
      var sessions = this._sessionResponse(this.sessionsAtMs);
      if (this.handlers && this.handlers.sessions) this.handlers.sessions(sessions.sessions, sessions.at, sessions.scan);
      this._emit({ type: "sessions", data: sessions, identity: identity, answered: true });
      return true;
  },
}

// Promoted from web/console/src/legacy/js/net/cloud-client.js.
import type { CloudClient } from "./cloud-runtime.ts"
import { channelSegment, decodedChannelSegment, parseEnvelopeChannel, ctlChannelMachine, isMachineOffline, pendingAckSequences, pendingMatchesChannel, rememberMachineOffline, takePendingSequence, RELAY_SUBSCRIPTION_LIMIT, RESUBSCRIBE_LIMIT, SUBSCRIPTION_IDLE_MS, SubscriptionLeaseManager, classifyViewerError, viewerHealthBegin, asCloudFailure, cloudFailure, failureFromMac, failureFromRelay, isFailureCode, documentAnswer, documentListing, normalizeDocumentIdentity, normalizeDocumentLocator, readKey, TRANSCRIPT_LIMIT, IMAGE_CACHE_MAX_ENTRIES, IMAGE_CACHE_MAX_BYTES, IMAGE_CACHE_MAX_ENTRY_BYTES, requestID, imageAnswerBytes, cloudError, actionNotSent, isNotice, noticeRow, countTable } from "./cloud-client-shared.ts"

export const cloudClientPart4 = {

  _scheduleBody(this: CloudClient, schedule?: any) {
      var body = schedule && typeof schedule === "object" && !Array.isArray(schedule)
          ? Object.assign({}, schedule) : {};
      // `input/schedule.js` deliberately gives both transports the local HTTP route's flat
      // request body (`at`, `days`, `place_id`, ...). The Mac is the one that validates it and
      // turns it into the stored `when`/`task` record. Looking under `task.place_id` here was
      // therefore looking at the *response* shape while handling the *request* shape: every
      // real Cloud Create/Save tried to route `undefined` and failed before reaching the Mac.
      var place = this._place(body.place_id);
      body.place_id = place.id;
      return { machine: place.machine, schedule: body };
  },


  createSchedule(this: CloudClient, schedule?: any) {
      try {
          var routed = this._scheduleBody(schedule);
          return this._machineRequest(routed.machine, "schedule-create",
              { schedule: routed.schedule }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  updateSchedule(this: CloudClient, id?: any, schedule?: any) {
      try {
          var scheduleID = String(id || "");
          var machine = this._scheduleMachine(scheduleID);
          var routed = this._scheduleBody(schedule);
          if (routed.machine !== machine) {
              return Promise.reject(cloudError("cloud_schedule_machine_mismatch",
                  "a schedule cannot be moved to a Project on another machine"));
          }
          return this._machineRequest(machine, "schedule-update",
              { id: scheduleID, schedule: routed.schedule }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  deleteSchedule(this: CloudClient, id?: any) {
      try {
          var scheduleID = String(id || "");
          return this._machineRequest(this._scheduleMachine(scheduleID), "schedule-delete",
              { id: scheduleID }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },



  runSchedule(this: CloudClient, id?: any) {
      try {
          var scheduleID = String(id || "");
          return this._machineRequest(this._scheduleMachine(scheduleID), "schedule-run",
              { id: scheduleID }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  /**
   * This session's messages.
   *
   * **Not a cache read.** The channel and the subscription were here before this method could
   * do anything with them — `t/<machine>/<session>` is in the relay and in `cloud-crypto.js`,
   * and this client already subscribed to it when a session was opened — but no Mac had ever
   * published a transcript envelope, so the promise this returned was never settled by anything
   * and the phone sat behind a skeleton for as long as somebody was willing to look at it. What
   * is new is the asking: the read goes up the command channel and its answer comes back down
   * the channel that was already there.
   *
   * `phases` is the direct path's request/parse instrumentation and has no counterpart here —
   * there is no HTTP response to report the status of — so it is accepted and ignored rather
   * than made a different signature. `demand.foreground` does cross: opening a conversation is
   * interactive, while revision refreshes and agent reads remain background work.
   */
  transcript(this: CloudClient, value?: any, phases?: any, demand?: any) {
      var identity: any;
      try { identity = this._sessionIdentity(value); }
      catch (error: any) { return Promise.reject(error); }
      var priority = demand && demand.foreground ? "foreground" : "background";
      return this._read(identity, "transcript",
          { limit: TRANSCRIPT_LIMIT, priority: priority }, "transcript", undefined, { signal: demand?.signal })
          .then(function (body?: any) {
              return Object.assign({}, body, { optimisticIdentity: identity });
          });
  },


  /**
   * The documents published by one explicit machine/session pair. A bare session is never
   * resolved through the current inventory here: a pasted direct link has already named its
   * Mac, and changing that into "whichever row currently looks unique" makes the same URL mean
   * something else after a second Mac reconnects.
   */
  documents(this: CloudClient, value?: any) {
      var identity: any;
      try { identity = normalizeDocumentIdentity(value); }
      catch (error: any) {
          return Promise.reject(cloudError("document_identity_required", error.message));
      }
      return this._read(identity, "documents", {}, "documents").then(function (body?: any) {
          try { return documentListing(body, identity); }
          catch (error: any) { throw cloudError("bad_payload", error.message); }
      });
  },


  /** One inert text document, correlated by a random request id rather than its relative path. */
  document(this: CloudClient, value?: any) {
      var locator: any;
      try { locator = normalizeDocumentLocator(value); }
      catch (error: any) { return Promise.reject(cloudError("malformed_document_locator", error.message)); }
      var request = requestID();
      var extra = { request: request, scope: locator.scope,
          task: locator.scope === "task" ? locator.task : "", path: locator.path };
      return this._read({ machine: locator.machine, session: locator.session }, "document",
          extra, "read:" + request).then(function (body?: any) {
              try { return documentAnswer(locator, body); }
              catch (error: any) { throw cloudError("bad_payload", error.message); }
          });
  },


  /**
   * The facts behind the status line and the Session info card.
   *
   * The expensive read on this Mac — it opens a transcript that can be fifty megabytes and runs
   * `git status` — so it goes down the same bounded lane a phone on the tunnel queues in, and
   * can come back refused with `reading_busy` rather than late. It was absent here entirely,
   * and absent in the quietest possible way: `status-line.js` asks `typeof api.info ===
   * "function"` and resolves `null` when it is not, so a console on the cloud path drew a status
   * line with nothing in it and no reason given.
   */
  info(this: CloudClient, value?: any) {
      return this._read(value, "info", { parts: "full" }, "info.full");
  },


  /** Transcript-derived facts only, the same subset the direct path asks for by query. */
  infoSummary(this: CloudClient, value?: any) {
      return this._read(value, "info", { parts: "summary" }, "info.summary");
  },


  /**
   * What the terminal on the owning Mac is showing now.
   *
   * The direct transport receives a separate SSE revision event when a tmux pipe moves. Cloud
   * has no equivalent event channel: `t/<machine>/<session>` carries named request answers,
   * not ambient revisions. Preserve the Mac's backend fact but expose the transport's real
   * delivery mode as on-demand, so the existing panel polls at the same one-second floor it
   * already uses for iTerm2. That both collects an initial pending capture and keeps a visible
   * screen live instead of waiting forever for an SSE event this origin cannot receive.
   */
  screen(this: CloudClient, value?: any) {
      return this._read(value, "screen", {}, "screen").then(function (body?: any) {
          var screen = body && body.screen;
          if (!screen || screen.channel !== "signalled") return body;
          return Object.assign({}, body, { screen: Object.assign({}, screen, {
              channel: "on-demand", askAgainAfterMs: 1000
          }) });
      });
  },


  /**
   * One picture out of a transcript, as bytes.
   *
   * **Why the bytes and not a URL.** On the direct path a tile is `<img
   * src="/v1/artifacts/images/:id">` — relative and same-origin, which was the right decision
   * and is still the right decision there. Here the origin is the hosted console, which serves
   * no such route and never will: the Mac is not reachable from it, and a console that could
   * fetch the picture would be a console that had it in the clear. So there is no shorter thing
   * to send than the picture, and no ticket to redeem it with that would not itself be an
   * envelope. What is left to decide is only how big a picture may be, and the Mac decides that
   * from the relay's per-envelope cap: over it, the answer is `image_too_large_for_cloud` with
   * both numbers in it, and the tile says the size rather than drawing a broken image.
   *
   * The answer arrives named `image.<id>`, not `image`: a transcript's pictures are asked for
   * together and come back on one channel in whatever order the disk gives them.
   */
  image(this: CloudClient, value?: any, id?: any) {
      var identity: any;
      try { identity = this._sessionIdentity(value); }
      catch (error: any) { return Promise.reject(error); }
      var artifact = String(id == null ? "" : id);
      if (!artifact) return Promise.reject(cloudError("malformed_read", "image() needs an artifact id"));
      var cacheKey = identity.machine + "\u0000" + artifact;
      var cached = this._cachedImage(cacheKey);
      if (cached) return Promise.resolve(cached);
      var self = this;
      return this._whenImageSlotFree(function () {
          // A twin of this read queued behind the same slot may have filled the cache meanwhile.
          var filled = self._cachedImage(cacheKey);
          if (filled) return filled;
          return self._read(identity, "image", { id: artifact }, "image." + artifact)
              .then(function (body?: any) {
                  var answer = imageAnswerBytes(artifact, body);
                  self._rememberImage(cacheKey, answer);
                  return answer;
              });
      });
  },


  /** A picture already read, moved to the newest end; or null. Only answers are kept, never refusals. */
  _cachedImage(this: CloudClient, key?: any) {
      var entries = this.imageCache.entries;
      var answer = entries.get(key);
      if (!answer) return null;
      entries.delete(key);
      entries.set(key, answer);
      return answer;
  },


  _rememberImage(this: CloudClient, key?: any, answer?: any) {
      var cache = this.imageCache;
      var size = answer && answer.bytes ? answer.bytes.length : 0;
      if (!size || size > IMAGE_CACHE_MAX_ENTRY_BYTES || cache.entries.has(key)) return;
      cache.entries.set(key, answer);
      cache.bytes += size;
      while (cache.entries.size > IMAGE_CACHE_MAX_ENTRIES || cache.bytes > IMAGE_CACHE_MAX_BYTES) {
          var oldest = cache.entries.keys().next().value;
          cache.bytes -= cache.entries.get(oldest).bytes.length;
          cache.entries.delete(oldest);
      }
  },


  /**
   * Pace the picture reads without refusing any of them.
   *
   * A queued read has not been published, so it holds no envelope sequence and no waiter; when
   * the socket drops, the reads in flight are failed by `_failAllReads` and the ones still here
   * fail the moment they try to publish. Either way each caller is rejected with a code rather
   * than left holding a promise.
   */
  _whenImageSlotFree(this: CloudClient, start?: any) {
      var self = this;
      return new Promise(function (resolve?: any, reject?: any) {
          self.imageReadQueue.push(function () {
              var settled;
              try { settled = Promise.resolve(start()); }
              catch (error: any) { settled = Promise.reject(error); }
              settled.then(resolve, reject);
              return settled.catch(function () { });
          });
          self._startQueuedImageReads();
      });
  },


  _startQueuedImageReads(this: CloudClient) {
      var self = this;
      while (this.imageReadsRunning < this.imageReadsInFlight && this.imageReadQueue.length) {
          var next = this.imageReadQueue.shift();
          this.imageReadsRunning += 1;
          next().then(function () {
              self.imageReadsRunning -= 1;
              self._startQueuedImageReads();
          });
      }
  },


  /**
   * One read, asked on the command channel and answered on the session's own.
   *
   * At most one request per (session, read) is in flight: a second caller joins the first
   * rather than spending another envelope sequence, which is what the direct path's own
   * transcript coalescing does for the same reason.
   */
  _read(this: CloudClient, value?: any, type?: any, extra?: any, answer?: any, timeoutMs?: any, readOptions?: any) {
      // Native byte cursors are meaningful only with their held generation.
      // Different revisions must never join one pending older-page read.
      // The negotiated view is also part of the machine's reply name and
      // the pinned proof. Keep it when rebuilding the revision-bound name.
      if (type === "transcript" && extra && extra.before && extra.revision) {
          answer = "transcript.before." + extra.before + ".revision." + extra.revision +
              (extra.view ? ".view." + extra.view : "");
      }
      if (this.retired) {
          return this._viaSuccessor(function (next?: any) {
              return next._read(value, type, extra, answer, timeoutMs, readOptions);
          });
      }
      var action = /^action:/.test(answer);
      var notPublished = function (error?: any) { return action ? actionNotSent(error) : error; };
      var identity: any;
      try { identity = this._sessionIdentity(value); }
      catch (error: any) { return Promise.reject(notPublished(error)); }
      var probe = !(readOptions && readOptions.probe === false);
      // The refusal that is deliberate, and it is the relay's rather than this page's: PROTOCOL
      // §12 says publishing to `ctl/` needs `send_prompt`, in either class, and a read has to
      // ask on `ctl/` because that is the only channel a viewer may publish on at all. So a
      // device downgraded to read-only cannot ask for a transcript however much it may read
      // one, and it is told that in a code of its own rather than by a socket error or a
      // skeleton. Widening it is a relay decision, not one this file may take.
      if (!this.allowWrites) {
          return Promise.reject(notPublished(cloudError("cloud_read_needs_send_prompt",
              "this device may not ask the machine for reads")));
      }
      // Before the waiter, the subscription and the sequence: a machine known not to implement
      // this word is sent nothing, and the page hears so now instead of at the read timeout.
      var unsupported = this._unsupportedRefusal(identity.machine, type);
      if (unsupported) return Promise.reject(notPublished(unsupported));
      var key = readKey(identity, answer);
      var self = this;
      return new Promise(function (resolve?: any, reject?: any) {
          var signal = readOptions && readOptions.signal;
          if (signal && signal.aborted) {
              reject(self._abortedRead());
              return;
          }
          var waiter = { resolve: resolve, reject: reject, signal: signal, aborted: null };
          var waiters = self.readWaiters.get(key);
          if (waiters) {
              waiters.waiting.push(waiter);
              self._watchReadAbort(key, waiters, waiter);
              return;
          }
          // Before a waiter, a subscription or a sequence: the relay said a moment ago that this
          // machine is not connected, and asking again now would only hear that again.
          var offline = self._offlineRefusal(identity.machine);
          if (offline) { reject(notPublished(offline)); return; }
          waiters = { waiting: [waiter], timer: null, ref: null,
              machine: identity.machine, type: type, request: extra && typeof extra.request === "string"
                  ? extra.request : null,
              action: action, channel: null,
              retireUncertain: !!(readOptions && readOptions.retireUncertain),
              observeBotRead: readOptions && readOptions.observeBotRead,
              // The read's connection-health trace: issued now, its response and decrypt-apply
              // recorded under the same correlation when it settles (`_settleRead`).
              health: viewerHealthBegin("viewer_request_issued", "read") };
          self.readWaiters.set(key, waiters);
          self._watchReadAbort(key, waiters, waiter);
          if (self.readWaiters.get(key) !== waiters) return;
          waiters.timer = self.setTimeout(function () {
              if (self.readWaiters.get(key) !== waiters) return;
              waiters.timer = null;
              self._readTimedOut(key, waiters, probe);
          }, timeoutMs || self.readTimeoutMs);
          var full = null;
          try {
              var channel = "t/" + channelSegment(identity.machine) + "/" + channelSegment(identity.session);
              full = self._subscriptionRoom(channel);
              if (!full) {
                  self.subscribe([channel]);
                  waiters.channel = channel;
                  self._leases().hold(channel);
              }
          } catch (error: any) {
              self._settleRead(key, null, cloudError("malformed_read", error.message));
              return;
          }
          if (full) { self._settleRead(key, null, full); return; }
          waiters.rekeyRetry = function () {
              if (self.readWaiters.get(key) !== waiters) return;
              if (waiters.ref) self.pendingBySequence.delete(waiters.ref.seq);
              return self._publishCommand(identity.machine, type,
                  Object.assign({ session: identity.session }, extra), "ctl", { key: key, waiters: waiters })
                  .catch(function (error?: any) {
                      if (self.readWaiters.get(key) === waiters) self._settleRead(key, null, error);
                  });
          };
          Promise.resolve()
              .then(function () {
                  return self._publishCommand(identity.machine, type,
                      Object.assign({ session: identity.session }, extra), "ctl",
                      { key: key, waiters: waiters });
              })
              .catch(function (error) {
                  if (!waiters.action && self.viewerRekey && self.viewerRekey.isPending(identity.machine)
                      && error.code === "cloud_reconnecting") return;
                  if (self.readWaiters.get(key) === waiters) self._settleRead(key, null, error);
              });
      });
  },


  _abortedRead(this: CloudClient) {
      var error = cloudError("cloud_read_abandoned", "this page stopped waiting for the read");
      error.name = "AbortError";
      return error;
  },


  _watchReadAbort(this: CloudClient, key?: any, waiters?: any, waiter?: any) {
      if (!waiter.signal) return;
      var self = this;
      waiter.aborted = function () {
          if (self.readWaiters.get(key) !== waiters) return;
          var index = waiters.waiting.indexOf(waiter);
          if (index < 0) return;
          waiters.waiting.splice(index, 1);
          waiter.signal.removeEventListener("abort", waiter.aborted);
          waiter.reject(self._abortedRead());
          if (!waiters.waiting.length) self._settleRead(key, null, self._abortedRead());
      };
      waiter.signal.addEventListener("abort", waiter.aborted, { once: true });
      if (waiter.signal.aborted) waiter.aborted();
  },


  /**
   * Sixty seconds without an answer. `relayed` proves only that the relay wrote the envelope to
   * the Mac's socket (§2.4), so before saying "the Mac did not answer" this asks a Mac that can
   * say — one that has shown `cloud_status.v >= 1` — what became of this very `ref`. A Mac that
   * executed it and could not deliver the reply is a different sentence (G1), and so is one that
   * refused it and had nowhere to send the refusal. The waiter stays registered while it asks,
   * so a late answer still wins.
   */
  _readTimedOut(this: CloudClient, key?: any, waiters?: any, probe?: any) {
      var ref = waiters.ref;
      var timeout = cloudError("cloud_read_timeout", "the machine did not answer this read");
      if (!probe || !ref || !this.macCapabilities.has(waiters.machine)) {
          this._settleRead(key, null, timeout);
          return;
      }
      var self = this;
      this._readCloudStatus(waiters.machine, this.statusProbeTimeoutMs).then(function (status?: any) {
          var rows = Array.isArray(status.commands) ? status.commands : [];
          var row = rows.find(function (candidate?: any) {
              return candidate && candidate.sender === ref.sender && candidate.seq === ref.seq;
          });
          if (!row) return timeout;
          if (row.refusal && isFailureCode(row.refusal.code)) {
              return failureFromMac({ code: row.refusal.code, layer: row.refusal.layer }, null, ref);
          }
          if (isFailureCode(row.undeliverable) || Number.isFinite(row.executed_at_ms)) {
              return cloudFailure(isFailureCode(row.undeliverable)
                  ? row.undeliverable : "reply_not_received",
                  "the machine executed this command and its reply did not arrive",
                  { layer: "mac_reply", ref: ref });
          }
          return timeout;
      }, function () { return timeout; }).then(function (failure?: any) {
          // The original read may settle while its status probe is in flight, and a new read
          // can legitimately reuse the same key. Never apply the old probe to that waiter.
          if (self.readWaiters.get(key) === waiters) self._settleRead(key, null, failure);
      });
  },


  /**
   * Every settle of a read goes through here, success or refusal, so the trail sees each one
   * and every rejection leaves as a `CloudFailure` carrying the `ref` it was sent under.
   */
  _settleRead(this: CloudClient, key?: any, body?: any, error?: any) {
      var waiters = this.readWaiters.get(key);
      if (!waiters) return;
      this.readWaiters.delete(key);
      if (waiters.timer !== null) this.clearTimeout(waiters.timer);
      if (waiters.channel) this._releaseSubscription(waiters.channel);
      // The machine's own word that it does not know this command: later requests for the word
      // are refused here (`_unsupportedRefusal`) and the fan-out reads leave the machine out.
      if (error && error.code === "unknown_command" && waiters.machine && waiters.type) {
          var lacks = this.machineLacks.get(waiters.machine) || new Set();
          lacks.add(waiters.type);
          this.machineLacks.set(waiters.machine, lacks);
      }
      var ref = waiters.ref;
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
              var healthError = classifyViewerError(error, "read");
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
      waiters.waiting.forEach(function (waiter?: any) {
          if (waiter.signal && waiter.aborted) waiter.signal.removeEventListener("abort", waiter.aborted);
          if (error) waiter.reject(error); else waiter.resolve(body);
      });
  },


  /** A rejection named: its `ref`, and a way for the page that draws it to mark `acknowledged`. */
  _withRef(this: CloudClient, error?: any, ref?: any) {
      var failure = asCloudFailure(error, ref);
      if (ref && failure.ref && !failure.ref.sender) {
          failure.ref = { sender: ref.sender, seq: failure.ref.seq === null ? ref.seq : failure.ref.seq,
              request: failure.ref.request || ref.request || null };
      }
      if (failure.ref && typeof failure.acknowledge !== "function") {
          var trail = this.trail;
          var named = failure.ref;
          Object.defineProperty(failure, "acknowledge", {
              configurable: true, enumerable: false,
              value: function () { trail.step(named, "acknowledged"); }
          });
      }
      return failure;
  },


  _failAllReads(this: CloudClient, error?: any, acknowledgementError?: any) {
      var keys = Array.from(this.readWaiters.keys());
      var self = this;
      keys.forEach(function (key) {
          var waiters = self.readWaiters.get(key);
          self._settleRead(key, null,
              acknowledgementError && waiters && waiters.retireUncertain
                  ? acknowledgementError : error);
      });
      pendingAckSequences(this.pendingBySequence).forEach(function (seq) {
          self._failPending(seq, acknowledgementError || error);
      });
  },


  /**
   * The relay's answer to one publish (B1, B2): `ack` with `delivered` or `machine_offline`, or
   * `publish_error`. Both name `(ch, seq)`, so the request they are about is found by sequence
   * and settled now — not sixty seconds later by a timer that has lost the code.
   */
  _relayAnswered(this: CloudClient, frame?: any, refusal?: any, receivedAt?: any) {
      var seq = frame && frame.seq;
      if (!Number.isSafeInteger(seq)) return;
      var pending = this.pendingBySequence.get(seq);
      var ref = pending ? pending.ref : { sender: this.deviceID, seq: seq };
      if (pending && !pendingMatchesChannel(pending, frame.ch, channelSegment)) {
          return;
      }
      var target = pending ? pending.machine : ctlChannelMachine(frame.ch, decodedChannelSegment);
      if (!refusal && frame.status === "machine_offline") {
          refusal = failureFromRelay("machine_offline", { message: "the machine is not connected to the relay" });
          if (target) this._rememberMachineOffline(target);
      } else if (!refusal && frame.status === "delivered" && target) {
          this.machineOffline.delete(target);
      }
      pending?.observeBotRead?.(refusal ? "relay_refused" : "relay_ack", receivedAt);
      if (!refusal) {
          this.trail.step(ref, "relayed");
          if (pending && pending.ack) {
              this.pendingBySequence.delete(seq);
              pending.ack.settle(null);
          }
          return;
      }
      if (frame.status === "machine_offline") this.trail.step(ref, "machine_offline");
      refusal.ref = ref;
      if (pending) this._failPending(seq, refusal);
      else this.trail.refused(ref, refusal);
  },


  /** One more `machine_offline` from the relay for `machine`: the next window is twice the last. */
  _rememberMachineOffline(this: CloudClient, machine?: any) {
      rememberMachineOffline(this.machineOffline, machine, this.now());
  },


  /**
   * The relay's `machine_offline`, said again here while its window lasts: the same code, layer
   * and retryability a page already branches on, with no sequence spent and nothing sent.
   */
  _offlineRefusal(this: CloudClient, machine?: any) {
      if (!isMachineOffline(this.machineOffline, machine, this.now())) return null;
      return failureFromRelay("machine_offline", {
          message: "the machine was not connected to the relay a moment ago" });
  },


  _failPending(this: CloudClient, seq?: any, failure?: any) {
      var pending = takePendingSequence(this.pendingBySequence, seq);
      if (!pending) return;
      if (pending.key) {
          this._settleRead(pending.key, null, failure);
          return;
      }
      var named = this._withRef(failure, pending.ref);
      this.trail.refused(named.ref, named);
      if (pending.ack) pending.ack.settle(named);
  },


  /**
   * B9: the key this browser seals with, against the key each Mac envelope arrives under.
   * Checked before anything tries to open the envelope, because a mismatch is exactly the case
   * where opening it fails and nothing else gets to say why.
   */
  _compareKeyID(this: CloudClient, envelope?: any, routedMachine?: any, expectedKeyID?: any) {
      if (!envelope || typeof envelope.key_id !== "string" || !envelope.key_id) return;
      var machine = routedMachine;
      if (!machine) {
          try { machine = decodedChannelSegment((parseEnvelopeChannel(envelope.ch) as any).machine); }
          catch (e: any) { return; }
      }
      if (!machine) return;
      this.trail.sawKeyID(machine, expectedKeyID || this.keyID, envelope.key_id);
  },


  /**
   * §11.2: the Mac's notice digest, riding its `orch/<machine>` snapshot. It is the only way a
   * Mac can speak about a command it could not answer — one it dropped before decrypting, or
   * refused with no reply address — so an entry naming this device and a sequence still waiting
   * settles that request now, in the Mac's own layer and code. `v >= 1` is also this Mac's
   * capability signal (§11.4).
   */
  _consumeCloudStatus(this: CloudClient, machine?: any, status?: any, envelope?: any) {
      if (!status || typeof status !== "object" || Array.isArray(status)) return;
      if (!Number.isInteger(status.v) || status.v < 1) return;
      this.macCapabilities.add(machine);
      this._learnFeatures(machine, status.features, envelope && envelope.seq);
      var entries = function (value?: any) { return Array.isArray(value) ? value.slice(0, 10) : []; };
      var drops = entries(status.recent_drops);
      var notices = entries(status.recent_notices);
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
      var self = this;
      drops.concat(notices).forEach(function (entry, index) {
          if (!isNotice(entry) || entry.sender !== self.deviceID) return;
          var ref = { sender: entry.sender, seq: entry.seq,
              request: typeof entry.request === "string" ? entry.request : null };
          var failure: any = failureFromMac(Object.assign({}, entry,
              { layer: index < drops.length ? "mac_transport" : entry.layer }), null, ref);
          if (failure.code === "replay" && self.trail.find(ref.sender, ref.seq)) {
              self.trail.sawReplay(machine, ref.seq,
                  Number.isSafeInteger(entry.highest_seq) ? entry.highest_seq : null);
          }
          if (self.pendingBySequence.has(ref.seq)) self._failPending(ref.seq, failure);
          else self.trail.refused(ref, failure);
      });
  },


  /** §6.3: other tabs of this device, found by asking on a channel only this origin can hear. */
  _openTabChannel(this: CloudClient) {
      if (this.tabChannel || typeof this.BroadcastChannel !== "function" || !this.deviceID) return;
      var channel: any;
      try { channel = new this.BroadcastChannel("clawdline.cloud.tabs." + this.deviceID); }
      catch (e: any) { return; }
      this.tabChannel = channel;
      var self = this;
      channel.onmessage = function (event?: any) {
          var message = event && event.data;
          if (!message || typeof message.tab !== "string" || message.tab === self.tabID) return;
          self.trail.sawOtherTab(message.tab);
          if (message.type === "hello") {
              try { channel.postMessage({ type: "here", tab: self.tabID }); } catch (e: any) { }
          }
          // Another tab stored a pairing: this tab's "no key" and "no pairing" answers are stale.
          if (message.type === "paired" && typeof message.machine === "string" && message.machine) {
              self._forgetPairingAnswer(message.machine);
          }
      };
      try { channel.postMessage({ type: "hello", tab: this.tabID }); } catch (e: any) { }
  },


  _closeTabChannel(this: CloudClient) {
      if (!this.tabChannel) return;
      try { this.tabChannel.close(); } catch (e: any) { }
      this.tabChannel = null;
  },


  /**
   * Hold `channels` on this socket. A channel already held is only marked as used: every read
   * used to send its `subscribe` again, and the relay answers each one with a `subscriptions`
   * frame. Room is made first by letting go of channels nobody is reading (`_trimSubscriptions`).
   */
  _createSubscriptionLeases(this: CloudClient) {
      return new SubscriptionLeaseManager({
          limit: () => this.subscriptionLimit || RELAY_SUBSCRIPTION_LIMIT,
          idleMs: () => this.subscriptionIdleMs || SUBSCRIPTION_IDLE_MS,
          resubscribeLimit: RESUBSCRIBE_LIMIT,
          now: () => (typeof this.now === "function" ? this.now() : Date.now()),
          sendFrame: (type?: any, channels?: any) => this._send({ type: type, channels: channels }),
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


  _sendSubscriptionFrame(this: CloudClient, type?: any, channels?: any) {
      this._leases().send(type, channels);
  },


  _forgetSocketSubscriptions(this: CloudClient) {
      this._leases().forgetSocket();
  },


  _subscribesInFlight(this: CloudClient) {
      return this._leases().subscribesInFlight();
  },


  _reconcileSubscriptions(this: CloudClient, frame?: any) {
      this._leases().reconcile(frame.channels, this.ready);
  },


  _subscriptionRefused(this: CloudClient, code?: any) {
      var retracted = this._leases().recordRefusal();
      if (!retracted.length) return [];
      var failure = failureFromRelay(code, { message: "the relay refused this subscription" });
      Array.from(this.readWaiters.entries()).forEach((entry: any) => {
          if (entry[1].channel && retracted.indexOf(entry[1].channel) >= 0) {
              this._settleRead(entry[0], null, failure);
          }
      });
      return retracted;
  },


  _releaseSubscription(this: CloudClient, channel?: any) {
      this._leases().release(channel);
  },


  _subscriptionRoom(this: CloudClient, channel?: any) {
      var leases = this._leases();
      if (leases.hasRoom(channel)) return null;
      return cloudFailure("cloud_read_busy", "every channel this connection may hold has a read waiting on it",
          { detail: { lane: "subscriptions", limit: leases.limit } });
  },


  _trimSubscriptions(this: CloudClient, incoming?: any, keep?: any) {
      this._leases().trim(incoming, keep);
  },


  /**
   * The Mac's build, version and protocol, carried on the machine's own snapshot.
   *
   * On the direct path `/v1/health` answers these on every connect and every reconnect, and
   * `Build.saw` compares one answer against the last to raise "Clawdline has been rebuilt on
   * the Mac. This page is the older one." The relay's `ready` frame is the *relay's*: it knows
   * an account and a device and has never heard of a build, which is why `_becameReady` could
   * only ever hand `handlers.hello` a write flag and the banner could not fire on this path at
   * all. The stamp therefore rides `orch/<machine>`, which the Mac republishes on every
   * transport-ready — the same moment health would have been asked again.
   *
   * **`write` is not read from the snapshot.** That field on the Mac is its own network's
   * switch; a viewer's write state is the capability its device was granted, which is what
   * `_becameReady` already passes. Taking one for the other would let a switch on the Mac
   * silently regrant or revoke a paired phone.
   */
  _sawAppStamp(this: CloudClient, payload?: any) {
      var app = payload && payload.app;
      if (!app || typeof app !== "object" || Array.isArray(app)) return;
      if (!this.handlers || !this.handlers.hello) return;
      this.handlers.hello({ build: app.build, version: app.version, protocol: app.protocol,
          write: this.allowWrites });
  },


  /**
   * Rows for one snapshot field, and — separately — whether any machine published the field.
   *
   * The two are not the same answer and used to be the same value. `[]` because this Mac has no
   * schedules and `[]` because nothing has ever said are opposite facts, and a viewer that
   * cannot tell them apart draws the empty screen for both. That is the whole defect here: a
   * person with six schedules saw none, and was told nothing.
   *
   * Given the command `type` that reads the field, a machine that cannot have it is left out, and
   * `incapableOnly` says every machine this account has is such a machine — a Linux-only account
   * has no schedules, which is a fact and not a silence.
   *
   * "Cannot have it" is platform and descriptor evidence only (`learned: false`). A Mac that
   * answered `unknown_command` to the read is a Mac older than this page, not a machine without
   * schedules: the rows it published stay, and a snapshot without the field is still
   * `cloud_*_unpublished` rather than an empty list.
   */
  _orchestratorRows(this: CloudClient, name?: any, type?: any) {
      var rows: any = [];
      var published = false;
      var at = 0;
      this.orchestratorSnapshots.forEach(function (this: any, snapshot?: any, machine?: any) {
          if (!snapshot || !Array.isArray(snapshot[name])) return;
          if (type && this._machineImplements(machine, type, { learned: false }) === "no") return;
          published = true;
          if (typeof snapshot.at === "number" && snapshot.at > at) at = snapshot.at;
          snapshot[name].forEach(function (row) {
              rows.push(Object.assign({}, row, { machine: machine }));
          });
      }, this);
      var known = type ? this._knownMachines() : [];
      var incapableOnly = !!type && known.length > 0 && known.every(function (this: any, machine?: any) {
          return this._machineImplements(machine, type, { learned: false }) === "no";
      }, this);
      return { published: published, rows: rows, at: at, incapableOnly: incapableOnly };
  },


  _allOrchestratorRows(this: CloudClient, name?: any) { return this._orchestratorRows(name).rows; },


  tasks(this: CloudClient) { return Promise.resolve({ tasks: this._allOrchestratorRows("tasks") }); },


  /**
   * The schedules every machine on this account published, or a refusal saying why there are
   * none to give.
   *
   * Two codes rather than one, because they are two different things to be waiting for:
   * `cloud_read_unavailable` is "no `orch/` snapshot has arrived yet", which a second of
   * patience fixes, and `cloud_schedules_unpublished` is "a snapshot arrived and carried no
   * such field", which means the Mac is running a build older than this one and no amount of
   * waiting will help. Neither resolves to an empty list: `net/schedules.js` renders whatever
   * it is handed, so resolving `[]` here is the page positively asserting an inventory nobody
   * has read. The one empty list it does resolve is an account whose every machine cannot have
   * schedules at all.
   */
  schedules(this: CloudClient, options?: any) {
      if (this.retired && options && options.fresh === true) {
          return this._viaSuccessor(function (next?: any) { return next.schedules(options); });
      }
      if (options && options.fresh === true) return this._freshSchedules(options.signal);
      return this._publishedAnswer("schedules", "schedules", this._orchestratorRows("schedules", "schedules"));
  },


  /** A `_orchestratorRows` answer as `schedules()`/`snippets()` resolve it, or the refusal for none. */
  _publishedAnswer(this: CloudClient, name?: any, type?: any, answer?: any) {
      if (answer.published || answer.incapableOnly) {
          var out: any = { at: answer.at };
          out[name] = answer.rows;
          return Promise.resolve(out);
      }
      return Promise.reject(this.orchestratorSnapshots.size
          ? cloudError("cloud_" + name + "_unpublished", "this machine does not publish its " + name + " over the relay")
          : cloudError("cloud_read_unavailable", "no orchestrator snapshot has arrived from this account yet"));
  },
}

// Promoted from web/console/src/legacy/js/net/cloud-client.js.
import type { CloudClient } from "./cloud-runtime.ts"
import { boardReportSelection, placeInventory, DIAGNOSTIC_REPORT_MAX_BYTES, RELAY_CTL_MAX_BYTES, asCloudFailure, cloudFailure, VIEWER_EVENTS_COMMAND, ViewerEventLog, textEncoder, MACHINE_DESCRIPTOR_CACHE, VOICE_HOST_CHOICE, UNIVERSAL_COMMANDS, readSubject, missingSubject, BOARD_ITEMS_READ, MACHINE_REPLY_SESSION, requestID, cloudPlaceID, cloudError, actionNotSent, descriptorCommands } from "./cloud-client-shared.ts"

export const cloudClientPart3 = {

  /** Stores the voice host for this browser. Only a current candidate can be chosen. */
  setVoiceHost(this: CloudClient, machine?: any) {
      try {
          var id = typeof machine === "string" ? machine : "";
          if (!id || this._voiceHost().candidates.indexOf(id) < 0) {
              throw cloudError("cloud_voice_host_unavailable",
                  "this machine cannot transcribe voice input for this browser");
          }
          this.voiceHostChoice = id;
          var key = this._voiceHostStorageKey();
          if (key && this.voiceHostStorage && typeof this.voiceHostStorage.setItem === "function") {
              try { this.voiceHostStorage.setItem(key, id); }
              catch (e: any) { /* private mode or quota: the choice holds for this page */ }
          }
          return this.voiceHost();
      } catch (error: any) { return Promise.reject(error); }
  },


  _voiceHostStorageKey(this: CloudClient) {
      return this.account ? VOICE_HOST_CHOICE + encodeURIComponent(this.account) : null;
  },


  /** A press on this page first, even one storage refused to keep; then what this browser stored. */
  _voiceHostChoice(this: CloudClient) {
      if (this.voiceHostChoice) return this.voiceHostChoice;
      var key = this._voiceHostStorageKey();
      if (!key || !this.voiceHostStorage || typeof this.voiceHostStorage.getItem !== "function") return null;
      try {
          var stored = this.voiceHostStorage.getItem(key);
          return typeof stored === "string" && stored ? stored.slice(0, 256) : null;
      } catch (e: any) { return null; /* unreadable storage: the automatic choice */ }
  },


  _scheduleMachine(this: CloudClient, value?: any) {
      var id = String(value || "");
      var found: any = [];
      this.orchestratorSnapshots.forEach(function (snapshot?: any, machine?: any) {
          var schedules = snapshot && Array.isArray(snapshot.schedules) ? snapshot.schedules : [];
          if (schedules.some(function (row?: any) { return row && row.id === id; })) found.push(machine);
      });
      if (found.length === 1) return found[0];
      if (found.length > 1) {
          throw cloudError("cloud_schedule_ambiguous",
              "more than one machine published this schedule id");
      }
      throw cloudError("not_found", "this schedule is not in the Cloud inventory");
  },


  _machineRequest(this: CloudClient, machine?: any, type?: any, extra?: any, kind?: any, timeoutMs?: any, readOptions?: any) {
      return this._machineRequestAs(requestID(), machine, type, extra, kind, timeoutMs, readOptions);
  },


  /** `_machineRequest` under a request id the caller keeps, so a resend is the same request. */
  _machineRequestAs(this: CloudClient, request?: any, machine?: any, type?: any, extra?: any, kind?: any, timeoutMs?: any, readOptions?: any) {
      if (typeof machine !== "string" || !machine) {
          var error = cloudError("cloud_read_unavailable", "no machine has published an inventory to this account yet");
          return Promise.reject(kind === "action" ? actionNotSent(error) : error);
      }
      return this._read({ machine: machine, session: MACHINE_REPLY_SESSION }, type,
          Object.assign({ request: request }, extra || {}), (kind || "read") + ":" + request,
          timeoutMs, readOptions);
  },


  /**
   * The Mac's Cloud status snapshot (§4.1, §11.3), asked of one Mac or of every Mac this
   * account has published. The fleet form never rejects for one Mac: each row carries its own
   * `status` or its own typed `error`, because the sheet that asks has to show both.
   */
  cloudStatus(this: CloudClient, machine?: any) {
      if (machine !== undefined && machine !== null) {
          if (typeof machine !== "string" || !machine) {
              return Promise.reject(cloudError("cloud_machine_unavailable",
                  "this machine has not published a current Cloud inventory"));
          }
          return this._readCloudStatus(machine, undefined)
              .then(function (status?: any) { return { machine: machine, status: status }; });
      }
      var machines = this._knownMachines();
      if (!machines.length) {
          return Promise.reject(cloudError("cloud_read_unavailable",
              "no machine has published an inventory to this account yet"));
      }
      var self = this;
      return Promise.all(machines.map(function (name?: any) {
          // A Mac that has never published `cloud_status` does not know the read either, and an
          // older one answers an unknown command with silence: asking it would hold the sheet on
          // "reading" for a minute to learn what the missing digest already said. A Linux
          // executor publishes no digest and has no status read at all.
          if (self._machineImplements(name, "cloud.status", { learned: false }) !== "yes") {
              return { machine: name, status: null, error: null, capable: false };
          }
          return self._readCloudStatus(name, undefined).then(function (status?: any) {
              return { machine: name, status: status, error: null,
                  capable: self.macCapabilities.has(name) };
          }, function (error?: any) {
              return { machine: name, status: null, error: asCloudFailure(error),
                  capable: self.macCapabilities.has(name) };
          });
      })).then(function (rows) { return { machines: rows }; });
  },


  _readCloudStatus(this: CloudClient, machine?: any, timeoutMs?: any) {
      return this._machineRequest(machine, "cloud.status", {}, "read", timeoutMs, { probe: false })
          .then(function (body?: any) {
              if (!body || typeof body !== "object" || Array.isArray(body)) {
                  throw cloudError("bad_payload", "the Cloud status answer is not an object");
              }
              return body;
          });
  },


  /**
   * The diagnostics report, sent to the Mac as a Cloud command (B8, §11.5) — the hosted
   * console has no `/v1/diagnostics/report` of its own, so the old `fetch` reached the page's
   * own origin and nothing else.
   *
   * The size is checked here first, against the smaller of the relay's `ctl` ceiling and
   * `DiagnosticReport.maxBytes`: a report over it is refused as `browser · report_too_large`
   * without spending a sequence, rather than being dropped at one end and timing out at the
   * other. The browser's recent-command trail rides along — sequences, steps and codes only.
   */
  diagnosticsReport(this: CloudClient, report?: any, machine?: any) {
      try {
          if (!report || typeof report !== "object" || Array.isArray(report)) {
              throw cloudError("report_not_json", "a diagnostics report must be a JSON object");
          }
          var body = Object.assign({}, report, { cloud_trail: this.trail.snapshot() });
          var bytes = textEncoder.encode(JSON.stringify(body)).length;
          var limit = Math.min(DIAGNOSTIC_REPORT_MAX_BYTES, RELAY_CTL_MAX_BYTES);
          if (bytes > limit) {
              throw cloudFailure("report_too_large", "the report is " + bytes +
                  " bytes and the limit is " + limit, { detail: {} });
          }
          if (machine !== undefined && (!machine || !this._knownMachines().includes(machine))) {
              throw cloudError("cloud_machine_unavailable",
                  "this machine has not published a current Cloud inventory");
          }
          var target = machine || this._accountMachine("diagnostics.report", { feature: "diagnostics" });
          if (!this.macCapabilities.has(target)) {
              throw cloudError("cloud_feature_unavailable",
                  "this machine build does not support Cloud diagnostics reports");
          }
          return this._machineRequest(target,
              "diagnostics.report", { report: body }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  /* ---- viewer events: automatic delivery to the paired Mac ------------------------------- */

  /**
   * The Mac these rows belong to, named explicitly rather than by an account picker: an account
   * with a second machine — an enrolled Linux executor — is exactly the case being diagnosed,
   * and "more than one machine" must not become "nowhere to report it".
   *
   * A candidate is a machine this browser is paired with, is a Mac, and has said it takes the
   * command:
   *
   * - **paired**: its `orch/<machine>` snapshot was accepted by `_receiveEnvelope`, which happens
   *   only through this browser's pairing for that machine — an exact one from the store, or a
   *   legacy pin bound to it after the signature and decrypt proved it. A machine this browser
   *   is not paired with never opens and so is never here. The send itself is sealed by
   *   `_outboundMachinePairing`, so a pairing gone since is refused there, before the wire;
   * - **a Mac**: its descriptor does not name another platform (a Linux executor says `linux`);
   * - **capable**: it published `cloud_status.v >= 1`, which only the Mac does. A Linux executor
   *   publishes none and does not implement `diagnostics.events` — it drops the command without
   *   a reply — so it is excluded by two independent facts, not one.
   *
   * One candidate is the answer. With none, the Mac chosen on an earlier page is used unless
   * this page has since authenticated that machine and found it no longer qualifies, so a page
   * that cannot open any envelope yet can still report that it cannot. Two Macs are refused as
   * ambiguous; a Mac that has not shown the capability is `cloud_feature_unavailable`.
   */
  _viewerEventTarget(this: CloudClient, remember?: any) {
      var candidates: any = [];
      var incapable = false;
      this.viewerVerified.forEach(function (this: any, seen?: any, machine?: any) {
          // The one capability predicate (`_machineImplements`): a machine whose descriptor names
          // another platform is out, and a machine that may be a Mac but has not shown
          // `cloud_status` cannot take the command yet. Not what it refused before: a refused batch
          // is held by the log's own durable block for that Mac and build (`blockedFor` below),
          // which outlives this client and is what the delivery outcome reports.
          var answer = this._machineImplements(machine, VIEWER_EVENTS_COMMAND, { learned: false });
          if (answer === "yes") candidates.push({ machine: machine, sender: seen.sender, capable: true });
          else if (answer === "unknown" || this._evidentMac(machine)) incapable = true;
      }, this);
      if (candidates.length > 1) {
          throw cloudError("cloud_machine_ambiguous",
              "viewer events need one paired machine, and this browser has authenticated more than one");
      }
      if (candidates.length === 1) {
          if (remember) this.viewerEvents.rememberTarget(candidates[0]);
          return candidates[0];
      }
      var remembered = this.viewerEvents.target();
      if (remembered && remembered.machine && !this.viewerVerified.has(remembered.machine)) {
          return { machine: remembered.machine, sender: remembered.sender,
              capable: remembered.capable === true, remembered: true };
      }
      if (incapable) {
          throw cloudError("cloud_feature_unavailable",
              "no paired host machine has published cloud_status, so none takes viewer events");
      }
      throw cloudError("cloud_machine_unavailable",
          "no paired machine has published an authenticated snapshot to this browser yet");
  },


  /** Every paired machine that takes viewer events now: `{ machine, sender, capable: true }`. */
  _viewerEventCandidates(this: CloudClient) {
      var candidates: any = [];
      this.viewerVerified.forEach(function (this: any, seen?: any, machine?: any) {
          if (this._machineImplements(machine, VIEWER_EVENTS_COMMAND, { learned: false }) === "yes") {
              candidates.push({ machine: machine, sender: seen.sender, capable: true });
          }
      }, this);
      candidates.sort(function (a?: any, b?: any) { return a.machine < b.machine ? -1 : a.machine > b.machine ? 1 : 0; });
      return candidates;
  },


  /**
   * The machine a row is about: the one its `machine` field names (a missing Whisper's row names
   * the machine asked as `target_machine`), or null for a page-level row. A receive failure's
   * `target_machine` is where delivery would have gone, not what the row is about.
   */
  _viewerEventAbout(this: CloudClient, row?: any) {
      var data = row && row.data;
      var machine = data && (row.event === "cloud.voice.whisper_missing" ? data.target_machine : data.machine);
      return typeof machine === "string" && machine ? machine : null;
  },


  /** The machine this page is showing, which takes the rows about no machine in particular. */
  _viewerEventPageMachine(this: CloudClient) {
      return typeof this.classicSessionMachine === "string" && this.classicSessionMachine
          ? this.classicSessionMachine : null;
  },


  /**
   * Where a row about `about` goes, and why (`route`): the machine it is about when that machine
   * takes viewer events (`row_machine`) — a direct attempt to the machine of that attempt, a read
   * failure to the machine read; else the machine the page is showing (`page_machine`); else the
   * account's one target (`_viewerEventTarget`: `account`, or `remembered` from an earlier page).
   * An account with two Macs used to send every row to whichever one sorted first. Throws what
   * `_viewerEventTarget` throws when nothing can take the row.
   */
  _viewerEventRoute(this: CloudClient, about?: any, candidates?: any, remember?: any) {
      var named = function (machine?: any) {
          return machine ? candidates.find(function (candidate?: any) { return candidate.machine === machine; }) : null;
      };
      var found = named(about);
      var route = "row_machine";
      if (!found) {
          found = named(this._viewerEventPageMachine());
          route = "page_machine";
      }
      if (found) {
          if (remember) this.viewerEvents.rememberTarget(found);
          return Object.assign({ route: route }, found);
      }
      var target = this._viewerEventTarget(remember);
      return Object.assign({ route: target.remembered ? "remembered" : "account" }, target);
  },


  _macBuild(this: CloudClient, machine?: any) {
      var snapshot = this.orchestratorSnapshots.get(machine);
      var app = snapshot && snapshot.app;
      if (!snapshot) {
          var known = this.machineDescriptors.get(machine);
          return known ? known.build : null;
      }
      return app && typeof app.build === "string" ? app.build.slice(0, 64)
          : app && Number.isFinite(app.build) ? String(app.build) : null;
  },


  /** Kept from an authenticated `orch/` snapshot: the scalar descriptor fields and the app build. */
  _rememberDescriptor(this: CloudClient, machine?: any, payload?: any) {
      try {
          var descriptor = payload && payload.machine && typeof payload.machine === "object" ? payload.machine : {};
          var kept: any = {};
          Object.keys(descriptor).slice(0, 16).forEach(function (field) {
              var value = descriptor[field];
              if (typeof value === "string") kept[field] = value.slice(0, 128);
              else if (typeof value === "number" || typeof value === "boolean") kept[field] = value;
          });
          var commands = descriptorCommands(descriptor.commands);
          if (commands) kept.commands = commands;
          var app = payload && payload.app;
          var build = app && typeof app.build === "string" ? app.build.slice(0, 64)
              : app && Number.isFinite(app.build) ? String(app.build) : null;
          var previous = this.machineDescriptors.get(machine);
          if (!Object.keys(kept).length && previous && previous.machine) kept = previous.machine;
          if (!build && previous) build = previous.build;
          if (!Object.keys(kept).length && !build) return;
          // Every `orch/` envelope carries the descriptor, and it almost never changes. Writing the
          // whole table to `localStorage` for each one was synchronous storage work per envelope.
          var unchanged = !!previous && previous.build === build &&
              JSON.stringify(previous.machine) === JSON.stringify(kept);
          this.machineDescriptors.delete(machine);
          this.machineDescriptors.set(machine, { machine: kept, build: build, at_ms: this.viewerEvents.now(),
              features: previous && Array.isArray(previous.features) ? previous.features : null });
          if (unchanged) return;
          if (this.machineDescriptors.size > 16) {
              this.machineDescriptors.delete(this.machineDescriptors.keys().next().value);
          }
          this._persistMachineDescriptors();
      } catch (e: any) { /* remembering a descriptor must never refuse the snapshot */ }
  },


  /** Keep what a machine said it answers with its descriptor, written only when it changed. */
  _rememberFeatures(this: CloudClient, machine?: any, words?: any) {
      try {
          var previous = this.machineDescriptors.get(machine);
          if (previous && Array.isArray(previous.features) && previous.features.join(",") === words.join(",")) return;
          if (!previous && !words.length) return;
          this.machineDescriptors.delete(machine);
          this.machineDescriptors.set(machine, { machine: previous ? previous.machine : {},
              build: previous ? previous.build : null,
              at_ms: previous ? previous.at_ms : this.viewerEvents.now(), features: words.slice() });
          if (this.machineDescriptors.size > 16) {
              this.machineDescriptors.delete(this.machineDescriptors.keys().next().value);
          }
          this._persistMachineDescriptors();
      } catch (e: any) { /* remembering what a machine answers must never refuse its envelope */ }
  },


  _descriptorStorageKey(this: CloudClient) {
      return this.account ? MACHINE_DESCRIPTOR_CACHE + encodeURIComponent(this.account) : null;
  },


  _loadMachineDescriptors(this: CloudClient) {
      var out = new Map();
      var key = this._descriptorStorageKey();
      if (!key || !this.descriptorStorage || typeof this.descriptorStorage.getItem !== "function") return out;
      try {
          var parsed = JSON.parse(this.descriptorStorage.getItem(key) || "null");
          var rows = parsed && parsed.v === 1 && Array.isArray(parsed.machines) ? parsed.machines : [];
          rows.slice(-16).forEach(function (row?: any) {
              if (!row || typeof row.id !== "string" || !row.id || !row.machine ||
                  typeof row.machine !== "object" || Array.isArray(row.machine)) return;
              var kept: any = {};
              Object.keys(row.machine).slice(0, 16).forEach(function (field) {
                  var value = row.machine[field];
                  if (typeof value === "string") kept[field] = value.slice(0, 128);
                  else if (typeof value === "number" || typeof value === "boolean") kept[field] = value;
              });
              var commands = descriptorCommands(row.machine.commands);
              if (commands) kept.commands = commands;
              var features = Array.isArray(row.features) ? row.features.filter(function (word?: any) {
                  return typeof word === "string" && /^[a-z0-9._-]{1,64}$/.test(word);
              }).slice(0, 16) : null;
              if (!Object.keys(kept).length && !features) return;
              var build = typeof row.build === "string" ? row.build.slice(0, 64)
                  : Number.isFinite(row.build) ? String(row.build) : null;
              out.set(row.id, { machine: kept, build: build,
                  at_ms: Number.isFinite(row.at_ms) ? row.at_ms : 0, features: features });
          });
      } catch (e: any) { /* a display cache is optional and never blocks Cloud */ }
      return out;
  },


  _persistMachineDescriptors(this: CloudClient) {
      var key = this._descriptorStorageKey();
      if (!key || !this.descriptorStorage || typeof this.descriptorStorage.setItem !== "function") return;
      try {
          var rows = Array.from(this.machineDescriptors.entries()).slice(-16).map(function (entry: any) {
              var row: any = { id: entry[0], machine: entry[1].machine, build: entry[1].build,
                  at_ms: entry[1].at_ms };
              if (Array.isArray(entry[1].features)) row.features = entry[1].features;
              return row;
          });
          this.descriptorStorage.setItem(key, JSON.stringify({ v: 1, machines: rows }));
      } catch (e: any) { /* quota/private mode may refuse optional display metadata */ }
  },


  /**
   * A refusal sending again cannot change: the Mac answered and said no (a 4xx other than
   * timeout and rate), or this device may not publish at all. Anything else — offline, a
   * renewal, a read timeout, a 5xx — is tried again later under the backoff.
   */
  _viewerEventsRefusalIsFinal(this: CloudClient, failure?: any) {
      if (failure.code === "cloud_read_needs_send_prompt" || failure.code === "cloud_read_only") return true;
      if (failure.layer === "browser" || failure.layer === "relay") return false;
      return Number.isInteger(failure.status) && failure.status >= 400 && failure.status < 500 &&
          failure.status !== 408 && failure.status !== 429;
  },


  /** A person's diagnostic press is one explicit request, independent of background quotas
   * and the lifetime writer lock of another tab. Only the machine's matching receipt
   * establishes delivery; a timeout leaves the button available for another press. */
  async sendDiagnostic(this: CloudClient, machine?: any, data?: any) {
      if (!this.ready) throw cloudError("cloud_reconnecting", "Cloud is not ready to deliver diagnostics");
      if (this._machineImplements(machine, VIEWER_EVENTS_COMMAND, { learned: false }) !== "yes") {
          throw cloudError("cloud_feature_unavailable", "This machine has not advertised viewer diagnostics");
      }
      const log = new ViewerEventLog();
      log.record("cloud.send.diagnostic_requested", Object.assign({}, data, { machine: machine }));
      const outbox: any = log.takeBatch({ device: this.deviceID, tab: this.tabID,
          webBuild: this.webBuild, machine: machine, why: "explicit" });
      const receipt = await this._machineRequestAs(outbox.request, machine, VIEWER_EVENTS_COMMAND,
          { batch: JSON.parse(outbox.body) }, "action", undefined, { probe: false });
      if (!receipt || receipt.batch_id !== outbox.batch_id || receipt.rows !== outbox.rows) {
          throw cloudError("bad_payload", "The machine's receipt does not name this diagnostic batch");
      }
      return receipt;
  },


  _armViewerEvents(this: CloudClient) {
      if (!this.viewerEventDelivery) return;
      if (!this.viewerEventsOff) {
          var self = this;
          this.viewerEventsOff = this.viewerEvents.onRecord(function () { self._scheduleViewerEvents(); });
      }
      this._scheduleViewerEvents();
  },


  _disarmViewerEvents(this: CloudClient) {
      if (this.viewerEventsOff) { this.viewerEventsOff(); this.viewerEventsOff = null; }
      if (this.viewerEventTimer !== null) {
          try { this.viewerEventTimers.clearTimeout(this.viewerEventTimer); } catch (e: any) { }
          this.viewerEventTimer = null;
      }
  },


  /**
   * One timer at a time: after a row, the burst's debounce; never before the log's spacing,
   * backoff and daily budget allow. A delivery that could not reach a Mac waits for the next
   * row, the next `ready`, or a Mac becoming known — it does not poll.
   */
  _scheduleViewerEvents(this: CloudClient) {
      if (!this.viewerEventDelivery || !this.ready || this.viewerEventTimer !== null) return;
      var log = this.viewerEvents;
      try {
          if (!log.pending()) return;
          var wait = Math.max(log.limits.debounceMs, log.nextSendAt() - log.now());
          var self = this;
          this.viewerEventTimer = this.viewerEventTimers.setTimeout(function () {
              self.viewerEventTimer = null;
              self._deliverViewerEvents().then(function (outcome?: any) {
                  // Also in the log's own state, with every earlier outcome (`noteDelivery`).
                  self.lastViewerDelivery = outcome;
                  // With Web Locks another tab's log says nothing until this one is its writer, and
                  // becoming it notifies; without them the lease is polled.
                  var again = outcome.state === "delivered" || outcome.state === "failed" ||
                      outcome.state === "refused" || (outcome.state === "deferred" &&
                          (outcome.why === "spacing" || (outcome.why === "other_tab" && !log.locks)));
                  if (again) self._scheduleViewerEvents();
              });
          }, wait);
      } catch (e: any) { this.viewerEventTimer = null; }
  },


  /**
   * Send the waiting batch to the machine its rows are about as `diagnostics.events` and remove
   * it only on a receipt that names it. Resolves with what happened — `delivered`, `empty`,
   * `deferred`, `blocked` or `failed` — and never rejects: the rows are the record, and they stay.
   * Every outcome but `empty` names the machine and route it was for when one was chosen, and is
   * kept in the log's state (`noteDelivery`), so a page can say where its batches went and why one
   * did not go.
   *
   * **One machine per batch.** The oldest waiting row decides where the batch goes
   * (`_viewerEventRoute`), and the batch takes the rows behind it that go to the same machine; the
   * first row bound elsewhere starts the next batch. A sealed batch keeps the machine it was sealed
   * for while that machine still takes viewer events, so a resend reaches the Mac that recognises
   * its `batch_id`.
   *
   * Accepted, delivered and acknowledged stay three facts: the relay's `ack` is the trail's
   * `relayed` step; the Mac's receipt, written after it appended the line, is `observed`; and
   * `acknowledge` removing the outbox is the last thing, not the first.
   */
  _deliverViewerEvents(this: CloudClient) {
      var self = this;
      var log = this.viewerEvents;
      return Promise.resolve().then(function () {
          if (!log.pending()) return { state: "empty" };
          if (!self.ready) return { state: "deferred", why: "not_ready" };
          var sealed = log.sealedBatch();
          var rows = sealed ? [] : log.rows();
          var candidates = self._viewerEventCandidates();
          var target: any;
          try {
              target = self._viewerEventRoute(sealed ? sealed.machine : rows.length ? self._viewerEventAbout(rows[0]) : null,
                  candidates, true);
          }
          catch (failure: any) { return { state: "deferred", why: failure.code, failure: failure }; }
          if (sealed) target.route = sealed.machine === target.machine ? "sealed" : "rerouted";
          var route: any = { machine: target.machine, route: target.route };
          if (!target.capable) {
              return Object.assign({ state: "deferred", why: "cloud_feature_unavailable" }, route);
          }
          var macBuild = self._macBuild(target.machine);
          var blocked = log.blockedFor(target.machine, macBuild, self.webBuild || null);
          if (blocked) return Object.assign({ state: "blocked", code: blocked.code }, route);
          var at = log.nextSendAt();
          if (at > log.now()) return Object.assign({ state: "deferred", why: "spacing", at: at }, route);
          if (!log.claimLease(self.tabID)) return Object.assign({ state: "deferred", why: "other_tab" }, route);
          var take = 0;
          while (take < rows.length) {
              var next;
              try { next = self._viewerEventRoute(self._viewerEventAbout(rows[take]), candidates, false); }
              catch (e: any) { next = null; }
              if (take > 0 && (!next || next.machine !== target.machine)) break;
              take += 1;
          }
          var outbox = log.takeBatch({ device: self.deviceID, tab: self.tabID, webBuild: self.webBuild,
              rows: take, machine: target.machine, why: target.route });
          if (!outbox) return { state: "empty" };
          route.batch_id = outbox.batch_id;
          route.rows = outbox.rows;
          var batch = JSON.parse(outbox.body);
          log.noteAttempt();
          return self._machineRequestAs(outbox.request, target.machine, VIEWER_EVENTS_COMMAND,
              { batch: batch }, "action", undefined, { probe: false }).then(function (receipt?: any) {
              if (!receipt || receipt.batch_id !== outbox.batch_id || receipt.rows !== outbox.rows) {
                  var wrong = cloudError("bad_payload", "the machine's receipt does not name this batch");
                  log.noteFailure(wrong);
                  return Object.assign({ state: "failed", failure: wrong }, route);
              }
              log.acknowledge(outbox.batch_id, receipt);
              return Object.assign({ state: "delivered", receipt: receipt }, route);
          }, function (error?: any) {
              var failure = asCloudFailure(error);
              log.noteFailure(failure);
              if (self._viewerEventsRefusalIsFinal(failure)) {
                  // A refusal of the batch's own bytes drops it, counted, so the rows behind it go
                  // next; a refusal of this Mac or device holds it (`refusalDisposition`).
                  var disposition = log.block({ machine: target.machine, code: failure.code,
                      layer: failure.layer, status: failure.status, message: failure.message,
                      macBuild: macBuild, webBuild: self.webBuild || null });
                  return Object.assign({ state: disposition === "drop" ? "refused" : "blocked", code: failure.code,
                      failure: failure }, route);
              }
              return Object.assign({ state: "failed", failure: failure }, route);
          });
      }).catch(function (error) {
          return { state: "failed", failure: asCloudFailure(error) };
      }).then(function (outcome) {
          try { log.noteDelivery(outcome); } catch (e: any) { /* the record cannot change the outcome */ }
          return outcome;
      });
  },


  /**
   * Projects and the start sheet are account views, so each machine answers its own inventory.
   *
   * **One machine never takes the others' Projects with it.** Every machine that implements
   * `places` is asked on its own (`_askEach`), so one that refuses, fails or stays silent until its
   * read timeout becomes a row of `unanswered` beside the other machines' Projects instead of the
   * whole answer. It rejects only when every machine asked failed, with the first failure. A
   * machine whose descriptor has not arrived is asked too: every platform implements `places`
   * (`UNIVERSAL_COMMANDS`), so a Mac known so far only from its Session rows is not left out.
   *
   * **An answer can be partial, and says so.** `unanswered` names each machine that could have
   * answered and did not; a caller that shows or keeps the list must not treat it as complete —
   * say so, do not cache it, and do not read a project's absence from it.
   *
   * **The route table is replaced only by answers.** It used to be cleared before the first Mac
   * was asked, and it stayed empty until every Mac had answered — for ever, if one of them failed
   * or timed out. Meanwhile the pages that called this keep the list they already have on screen,
   * so a press on one of its rows found no route. Now a machine's routes are replaced when that
   * machine answers, and kept when it could have answered and did not.
   *
   * A retained route can name a project that has since gone from its Mac. That is not a
   * guess this page makes: the route only says which Mac to ask, and that Mac answers a place
   * it no longer has with `not_found`, which the start sheet already answers by reading the
   * list again. What the table no longer does is refuse, on the Mac's behalf, a project
   * nobody has said is gone.
   */
  places(this: CloudClient, selectedMachine?: any) {
      // Whole, on the replacement: the route table this read rewrites is that client's.
      if (this.retired) return this._viaSuccessor(function (next?: any) { return next.places(selectedMachine); });
      var known = this._knownMachines();
      var self = this;
      if (selectedMachine !== undefined && selectedMachine !== null) {
          var named = String(selectedMachine);
          if (!selectedMachine || !known.includes(named)) {
              return Promise.reject(cloudError("cloud_machine_unavailable",
                  "this machine has not published a current Cloud inventory"));
          }
          return this._placesFrom(named).then(function (answer?: any) {
              return self._placesAnswer([answer], function (machine?: any) { return machine !== named; });
          });
      }
      if (!known.length) {
          return Promise.reject(cloudError("cloud_read_unavailable",
              "no machine has published an inventory to this account yet"));
      }
      var found = this._machinesFor("places");
      return this._askEach(found.capable.map(function (row?: any) { return row.id; }), function (machine?: any) {
          return self._placesFrom(machine);
      }).then(function (settled?: any) {
          var report = self._fanOutReport(settled, found);
          if (!report.answered.length && report.unanswered.length) throw report.unanswered[0].error;
          var silent = new Set(report.unanswered.map(function (row?: any) { return row.machine; })
              .concat(report.unconfirmed));
          var answer = self._placesAnswer(report.answered.map(function (row?: any) { return row.value; }),
              function (machine?: any) { return silent.has(machine); });
          return Object.assign(answer, { unanswered: report.unanswered, unconfirmed: report.unconfirmed });
      });
  },


  _placesFrom(this: CloudClient, machine?: any) {
      return this._machineRequest(machine, "places", {}, "read").then(function (answer?: any) {
          var places = answer && Array.isArray(answer.places) ? answer.places : [];
          var assistants = answer && Array.isArray(answer.assistants) ? answer.assistants : [];
          return { machine: machine, places: places, assistants: assistants, projectCatalog: answer?.project_catalog };
      });
  },


  /** The joined list. The route table becomes these answers' routes plus the old routes of every
   *  machine `keep` names — the ones that could have answered and did not. */
  _placesAnswer(this: CloudClient, answers?: any, keep?: any) {
      const { routes, result } = placeInventory(answers, keep, this.placeRoutes, cloudPlaceID);
      this.placeRoutes = routes;
      return result;
  },


  /** Throws; every public caller turns that into a rejection. */
  _place(this: CloudClient, value?: any) {
      var id = value && typeof value === "object" ? value.id : value;
      var route = this.placeRoutes.get(String(id || ""));
      if (!route) throw cloudError("not_found", "this Project has not been read from a machine");
      return route;
  },


  projectWorktrees(this: CloudClient, project?: any) {
      try {
          var route = this._place(project);
          return this._machineRequest(route.machine, "project-worktrees",
              { project: (project && typeof project === "object" && project.path) || route.path },
              "read");
      } catch (error: any) { return Promise.reject(error); }
  },


  /** The Project worktree lifecycle read model from one Mac, named by its Board Project id.
   * The service knows nothing about Cloud identity, so this client attaches the authenticated
   * route machine to the answer: a row is located by (machine, owner.sessionId), never a title.
   * Refresh is command-classified because it runs processes and mutates the Mac cache; Cloud
   * therefore requires the Mac's remote-write authority. No cleanup method exists here. */
  projectWorktreeLifecycle(this: CloudClient, project?: any, machine?: any) {
      return this._worktreeLifecycle("project-worktree-lifecycle", project, machine);
  },


  projectWorktreeLifecycleRefresh(this: CloudClient, project?: any, machine?: any) {
      return this._worktreeLifecycle("project-worktree-lifecycle-refresh", project, machine);
  },


  _worktreeLifecycle(this: CloudClient, type?: any, project?: any, machine?: any) {
      project = String(project || "");
      if (!project || project.length > 200) {
          return Promise.reject(cloudError("malformed_read",
              "a Project worktree read needs a bounded Project id"));
      }
      try {
          if (machine !== undefined && (!machine || !this._knownMachines().includes(machine))) {
              throw cloudError("cloud_machine_unavailable",
                  "this machine has not published a current Cloud inventory");
          }
          var route = machine || this._accountMachine(type, { feature: "Project worktrees" });
          var timeout = type === "project-worktree-lifecycle-refresh" ? 130000 : undefined;
          return this._machineRequest(route, type, { project: project }, "read", timeout)
              .then(function (answer?: any) { return Object.assign({}, answer, { machine: route }); });
      } catch (error: any) { return Promise.reject(error); }
  },


  board(this: CloudClient, project?: any, item?: any, report?: any, machine?: any) {
      try {
          if (report) item = boardReportSelection(item, report);
          if (machine !== undefined && (!machine || !this._knownMachines().includes(machine))) {
              throw cloudError("cloud_machine_unavailable",
                  "this machine has not published a current Cloud inventory");
          }
          var route = machine || this._accountMachine("board", { feature: "Project Board" });
          // The answer names the machine it came from, so a Project read here without a machine —
          // the Projects page, Settings — can route what it opens next to that same machine.
          return Promise.resolve(this._machineRequest(route, "board", { project: project || "", item: item || "" }, "read"))
              .then(function (answer) {
                  return answer && typeof answer === "object" && !Array.isArray(answer)
                      ? Object.assign({}, answer, { machine: route }) : answer;
              });
      } catch (error: any) { return Promise.reject(error); }
  },


  /**
   * One audience of one Project's cards, paged, when the Mac says it answers that word.
   *
   * `board.items` is a separate read type rather than three more fields on `board` because each
   * read's decoder on the Mac compares the body's key set for exact equality: an added field
   * would make an older Mac refuse this and a newer Mac refuse an older page. So this asks only
   * a machine that listed the word, exactly as `sessions.snapshot` does, and otherwise falls
   * back to the read every Mac has always answered. A page that works against one Mac and
   * silently fails against another is the failure this gate exists to prevent.
   */
  boardItems(this: CloudClient, project?: any, audience?: any, cursor?: any, limit?: any, machine?: any) {
      try {
          if (machine !== undefined && (!machine || !this._knownMachines().includes(machine))) {
              throw cloudError("cloud_machine_unavailable",
                  "this machine has not published a current Cloud inventory");
          }
          var route = machine || this._accountMachine("board", { feature: "Project Board" });
          if (!this._machineHasFeature(route, BOARD_ITEMS_READ)) {
              return this.board(project, null, null, machine);
          }
          var body = {
              project: project || "",
              audience: audience || "human",
              cursor: Number.isSafeInteger(cursor) && cursor > 0 ? cursor : 0,
              limit: Number.isSafeInteger(limit) && limit > 0 ? Math.min(limit, 200) : 200
          };
          return Promise.resolve(this._machineRequest(route, BOARD_ITEMS_READ, body, "read"))
              .then(function (answer) {
                  return answer && typeof answer === "object" && !Array.isArray(answer)
                      ? Object.assign({}, answer, { machine: route }) : answer;
              });
      } catch (error: any) { return Promise.reject(error); }
  },


  boardCommand(this: CloudClient, body?: any, machine?: any) {
      try {
          if (machine !== undefined && (!machine || !this._knownMachines().includes(machine))) {
              throw cloudError("cloud_machine_unavailable",
                  "this machine has not published a current Cloud inventory");
          }
          return this._machineRequest(machine || this._accountMachine("board-command", { feature: "Project Board" }),
              "board-command", { command: body }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  timeline(this: CloudClient, project?: any, entry?: any, cursor?: any, environment?: any, category?: any, includeUpcoming?: any, machine?: any) {
      try {
          if (machine !== undefined && (!machine || !this._knownMachines().includes(machine))) {
              throw cloudError("cloud_machine_unavailable",
                  "this machine has not published a current Cloud inventory");
          }
          return this._machineRequest(machine || this._accountMachine("timeline", { feature: "Project Timeline" }), "timeline", {
              project: project || "", entry: entry || "", cursor: cursor ? String(cursor) : "",
              environment: environment || "production", category: category || "",
              upcoming: !!includeUpcoming
          }, "read");
      } catch (error: any) { return Promise.reject(error); }
  },


  timelineCommand(this: CloudClient, body?: any, machine?: any) {
      try {
          if (machine !== undefined && (!machine || !this._knownMachines().includes(machine))) {
              throw cloudError("cloud_machine_unavailable",
                  "this machine has not published a current Cloud inventory");
          }
          return this._machineRequest(machine || this._accountMachine("timeline-command", { feature: "Project Timeline" }),
              "timeline-command", { command: body }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  pastSessions(this: CloudClient, place?: any, assistant?: any, cursor?: any) {
      try {
          var route = this._place(place);
          var body: any = { place: route.id, assistant: assistant || "" };
          if (cursor) body.cursor = cursor;
          return this._machineRequest(route.machine, "past-sessions", body, "read");
      } catch (error: any) { return Promise.reject(error); }
  },


  startPlace(this: CloudClient, place?: any, assistant?: any, model?: any) {
      try {
          var route = this._place(place);
          return this._machineRequest(route.machine, "start", {
              place: route.id, assistant: assistant || "", model: model || ""
          }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  resumePlace(this: CloudClient, place?: any, past?: any, assistant?: any, actionRequestId?: any) {
      try {
          var route = this._place(place);
          if (actionRequestId) {
              return this._read({ machine: route.machine, session: MACHINE_REPLY_SESSION }, "resume", {
                  request: actionRequestId, place: route.id, past: String(past || ""), assistant: assistant || ""
              }, "action:" + actionRequestId);
          }
          return this._machineRequest(route.machine, "resume", {
              place: route.id, past: String(past || ""), assistant: assistant || ""
          }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  /** End the session on the Mac that published it, with the same two close gates as HTTP. */
  end(this: CloudClient, value?: any, acceptLoss?: any, closeabilityVersion?: any) {
      var identity;
      try { identity = this._sessionIdentity(value); }
      catch (error: any) { return Promise.reject(error); }
      var request = requestID();
      return this._read(identity, "end", {
          request: request,
          accept_loss: acceptLoss === true,
          expected_closeability_version: String(closeabilityVersion || "")
      }, "action:" + request);
  },


  /**
   * Bring the session's terminal forward on the Mac that published it — Show on Mac.
   *
   * Two menus call `api.focus` without asking whether this transport has one, so its absence
   * was not a refusal but a `TypeError` inside the click handler: nothing sent, nothing said.
   * It resolves on the Mac's own answer, like `end`, so a terminal that could not be raised
   * comes back as that Mac's typed refusal rather than as a toast claiming it was asked.
   */
  focus(this: CloudClient, value?: any) {
      var identity;
      try { identity = this._sessionIdentity(value); }
      catch (error: any) { return Promise.reject(error); }
      var request = requestID();
      return this._read(identity, "focus", { request: request }, "action:" + request);
  },


  /**
   * Stop one of that session's background commands on the Mac that published it.
   *
   * The shell panel's confirmation calls `api.killShell` unguarded, like Show on Mac, so its
   * absence was the same silent `TypeError`. This one destroys something, so it resolves only on
   * the owning Mac's answer: `unidentified` — nothing was signalled — reaches the panel as that
   * word rather than as "stopped". An empty id is refused here, as the shell read refuses one.
   */
  killShell(this: CloudClient, value?: any, shellId?: any) {
      var shell = readSubject(shellId);
      if (!shell) return Promise.reject(missingSubject("shell"));
      var identity;
      try { identity = this._sessionIdentity(value); }
      catch (error: any) { return Promise.reject(error); }
      var request = requestID();
      return this._read(identity, "shell-kill", { request: request, shell: shell },
                        "action:" + request);
  },


  schedule(this: CloudClient, id?: any) {
      try {
          var schedule = String(id || "");
          var machine = this._scheduleMachine(schedule);
          return this._machineRequest(machine, "schedule", { id: schedule }, "read");
      } catch (error: any) { return Promise.reject(error); }
  },
}

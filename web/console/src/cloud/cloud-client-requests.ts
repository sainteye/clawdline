import type { CloudClient } from "./cloud-runtime.ts"
import { boardReportSelection, placeInventory, DIAGNOSTIC_REPORT_MAX_BYTES, RELAY_CTL_MAX_BYTES, asCloudFailure, cloudFailure, VIEWER_EVENTS_COMMAND, ViewerEventLog, textEncoder, MACHINE_DESCRIPTOR_CACHE, VOICE_HOST_CHOICE, UNIVERSAL_COMMANDS, readSubject, missingSubject, BOARD_ITEMS_READ, MACHINE_REPLY_SESSION, requestID, cloudPlaceID, cloudError, actionNotSent, descriptorCommands } from "./cloud-client-shared.ts"

function descriptorScalars(descriptor: Record<string, unknown>): Record<string, unknown> {
  const kept: Record<string, unknown> = {}
  for (const field of Object.keys(descriptor).slice(0, 16)) {
    const value = descriptor[field]
    if (typeof value === "string") kept[field] = value.slice(0, 128)
    else if (typeof value === "number" || typeof value === "boolean") kept[field] = value
  }
  return kept
}

function appBuild(build: unknown): string | null {
  return typeof build === "string" ? build.slice(0, 64) : Number.isFinite(build) ? String(build) : null
}

function requestMachine(client: CloudClient, machine: string | undefined, word: string, feature: string): string {
  if (machine !== undefined && (!machine || !client._knownMachines().includes(machine))) {
    throw cloudError("cloud_machine_unavailable", "this machine has not published a current Cloud inventory")
  }
  return machine || client._accountMachine(word, { feature })
}

function withReadMachine(answer: unknown, machine: string): unknown {
  return answer && typeof answer === "object" && !Array.isArray(answer) ? { ...answer, machine } : answer
}

export const cloudClientPart3 = {
  async setVoiceHost(this: CloudClient, machine?: any) {
      const id = typeof machine === "string" ? machine : "";
      if (!id || this._voiceHost().candidates.indexOf(id) < 0) {
          throw cloudError("cloud_voice_host_unavailable",
              "this machine cannot transcribe voice input for this browser");
      }
      this.voiceHostChoice = id;
      const key = this._voiceHostStorageKey();
      if (key && this.voiceHostStorage && typeof this.voiceHostStorage.setItem === "function") {
          try { this.voiceHostStorage.setItem(key, id); }
          catch (e: any) { /* private mode or quota: the choice holds for this page */ }
      }
      return this.voiceHost();
  },

  _voiceHostStorageKey(this: CloudClient) {
      return this.account ? VOICE_HOST_CHOICE + encodeURIComponent(this.account) : null;
  },

  // The current page keeps its choice when storage refuses to save it.
  _voiceHostChoice(this: CloudClient) {
      if (this.voiceHostChoice) return this.voiceHostChoice;
      const key = this._voiceHostStorageKey();
      if (!key || !this.voiceHostStorage || typeof this.voiceHostStorage.getItem !== "function") return null;
      try {
          const stored = this.voiceHostStorage.getItem(key);
          return typeof stored === "string" && stored ? stored.slice(0, 256) : null;
      } catch (e: any) { return null; /* unreadable storage: the automatic choice */ }
  },

  _scheduleMachine(this: CloudClient, value?: any) {
      const id = String(value || "");
      const found: any = [];
      this.orchestratorSnapshots.forEach((snapshot?: any, machine?: any) => {
          const schedules = snapshot && Array.isArray(snapshot.schedules) ? snapshot.schedules : [];
          if (schedules.some((row?: any) => row && row.id === id)) found.push(machine);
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
          const error = cloudError("cloud_read_unavailable", "no machine has published an inventory to this account yet");
          return Promise.reject(kind === "action" ? actionNotSent(error) : error);
      }
      return this._read({ machine, session: MACHINE_REPLY_SESSION }, type,
          Object.assign({ request }, extra || {}), (kind || "read") + ":" + request,
          timeoutMs, readOptions);
  },

  // A fleet status read places each refusal on its machine row.
  async cloudStatus(this: CloudClient, machine?: any) {
      if (machine != null) {
          if (typeof machine !== "string" || !machine) throw cloudError("cloud_machine_unavailable",
              "this machine has not published a current Cloud inventory");
          return { machine, status: await this._readCloudStatus(machine) };
      }
      const machines = this._knownMachines();
      if (!machines.length) throw cloudError("cloud_read_unavailable", "no machine has published an inventory to this account yet");
      return { machines: await Promise.all(machines.map(async (name: string) => {
          // Older machines can silently drop unadvertised status reads.
          if (this._machineImplements(name, "cloud.status", { learned: false }) !== "yes") {
              return { machine: name, status: null, error: null, capable: false };
          }
          const result = await this._readCloudStatus(name).then(
              (status) => ({ status, error: null }),
              (error) => ({ status: null, error: asCloudFailure(error) }));
          return { machine: name, ...result, capable: this.macCapabilities.has(name) };
      })) };
  },

  async _readCloudStatus(this: CloudClient, machine?: any, timeoutMs?: any) {
      const body: any = await this._machineRequest(machine, "cloud.status", {}, "read", timeoutMs, { probe: false });
      if (!body || typeof body !== "object" || Array.isArray(body)) throw cloudError("bad_payload", "the Cloud status answer is not an object");
      return body;
  },

  // Check both diagnostics and relay size budgets before allocating a sequence.
  async diagnosticsReport(this: CloudClient, report?: any, machine?: any) {
      if (!report || typeof report !== "object" || Array.isArray(report)) {
          throw cloudError("report_not_json", "a diagnostics report must be a JSON object");
      }
      const body = Object.assign({}, report, { cloud_trail: this.trail.snapshot() });
      const bytes = textEncoder.encode(JSON.stringify(body)).length;
      const limit = Math.min(DIAGNOSTIC_REPORT_MAX_BYTES, RELAY_CTL_MAX_BYTES);
      if (bytes > limit) {
          throw cloudFailure("report_too_large", "the report is " + bytes +
              " bytes and the limit is " + limit, { detail: {} });
      }
      if (machine !== undefined && (!machine || !this._knownMachines().includes(machine))) {
          throw cloudError("cloud_machine_unavailable",
              "this machine has not published a current Cloud inventory");
      }
      const target = machine || this._accountMachine("diagnostics.report", { feature: "diagnostics" });
      if (!this.macCapabilities.has(target)) {
          throw cloudError("cloud_feature_unavailable",
              "this machine build does not support Cloud diagnostics reports");
      }
      return this._machineRequest(target,
          "diagnostics.report", { report: body }, "action");
  },

  /* ---- viewer events: automatic delivery to the paired Mac ------------------------------- */

  // Route diagnostics only to a paired capable host. A remembered target can bootstrap diagnosis before the
  // first authenticated snapshot.
  _viewerEventTarget(this: CloudClient, remember?: any) {
      const candidates = this._viewerEventCandidates();
      if (candidates.length > 1) {
          throw cloudError("cloud_machine_ambiguous",
              "viewer events need one paired machine, and this browser has authenticated more than one");
      }
      if (candidates.length === 1) {
          if (remember) this.viewerEvents.rememberTarget(candidates[0]);
          return candidates[0];
      }
      const remembered = this.viewerEvents.target();
      if (remembered && remembered.machine && !this.viewerVerified.has(remembered.machine)) {
          return { machine: remembered.machine, sender: remembered.sender,
              capable: remembered.capable === true, remembered: true };
      }
      const incapable = [...this.viewerVerified.keys()].some((machine) =>
          this._machineImplements(machine, VIEWER_EVENTS_COMMAND, { learned: false }) === "unknown" || this._evidentMac(machine));
      if (incapable) {
          throw cloudError("cloud_feature_unavailable",
              "no paired host machine has published cloud_status, so none takes viewer events");
      }
      throw cloudError("cloud_machine_unavailable",
          "no paired machine has published an authenticated snapshot to this browser yet");
  },

  _viewerEventCandidates(this: CloudClient) {
      const candidates: any = [];
      this.viewerVerified.forEach((seen?: any, machine?: any) => {
          if (this._machineImplements(machine, VIEWER_EVENTS_COMMAND, { learned: false }) === "yes") {
              candidates.push({ machine, sender: seen.sender, capable: true });
          }
      });
      candidates.sort((a?: any, b?: any) => a.machine < b.machine ? -1 : a.machine > b.machine ? 1 : 0);
      return candidates;
  },

  // An envelope failure's target_machine is the diagnostic sink; only a Whisper refusal uses it as the
  // subject.
  _viewerEventAbout(this: CloudClient, row?: any) {
      const data = row && row.data;
      const machine = data && (row.event === "cloud.voice.whisper_missing" ? data.target_machine : data.machine);
      return typeof machine === "string" && machine ? machine : null;
  },

  _viewerEventPageMachine(this: CloudClient) {
      return typeof this.classicSessionMachine === "string" && this.classicSessionMachine
          ? this.classicSessionMachine : null;
  },

  // Use a capable row machine, then the viewed machine, then the account's diagnostic target.
  _viewerEventRoute(this: CloudClient, about?: any, candidates?: any, remember?: any) {
      const named = (machine?: any) => {
          return machine ? candidates.find((candidate?: any) => candidate.machine === machine) : null;
      };
      let found = named(about);
      let route = "row_machine";
      if (!found) {
          found = named(this._viewerEventPageMachine());
          route = "page_machine";
      }
      if (found) {
          if (remember) this.viewerEvents.rememberTarget(found);
          return Object.assign({ route }, found);
      }
      const target = this._viewerEventTarget(remember);
      return Object.assign({ route: target.remembered ? "remembered" : "account" }, target);
  },

  _macBuild(this: CloudClient, machine?: any) {
      const snapshot = this.orchestratorSnapshots.get(machine);
      const app = snapshot && snapshot.app;
      if (!snapshot) {
          const known = this.machineDescriptors.get(machine);
          return known ? known.build : null;
      }
      return appBuild(app?.build);
  },

  _rememberDescriptor(this: CloudClient, machine?: any, payload?: any) {
      try {
          const descriptor = payload && payload.machine && typeof payload.machine === "object" ? payload.machine : {};
          let kept = descriptorScalars(descriptor);
          const commands = this._descriptorCommands(descriptor.commands);
          if (commands) kept.commands = commands;
          let build = appBuild(payload?.app?.build);
          const previous = this.machineDescriptors.get(machine);
          if (!Object.keys(kept).length && previous && previous.machine) kept = previous.machine;
          if (!build && previous) build = previous.build;
          if (!Object.keys(kept).length && !build) return;
          // Skip synchronous storage when the descriptor is unchanged.
          const unchanged = !!previous && previous.build === build &&
              JSON.stringify(previous.machine) === JSON.stringify(kept);
          this._cacheDescriptor(machine, { machine: kept, build, at_ms: this.viewerEvents.now(),
              features: Array.isArray(previous?.features) ? previous.features : null }, !unchanged);
      } catch (e: any) { /* remembering a descriptor must never refuse the snapshot */ }
  },

  _rememberFeatures(this: CloudClient, machine?: any, words?: any) {
      try {
          const previous = this.machineDescriptors.get(machine);
          if (previous && Array.isArray(previous.features) && previous.features.join(",") === words.join(",")) return;
          if (!previous && !words.length) return;
          this._cacheDescriptor(machine, { machine: previous?.machine ?? {}, build: previous?.build ?? null,
              at_ms: previous ? previous.at_ms : this.viewerEvents.now(), features: words.slice() }, true);
      } catch (e: any) { /* remembering what a machine answers must never refuse its envelope */ }
  },

  _cacheDescriptor(this: CloudClient, machine: string, row: Record<string, unknown>, persist: boolean) {
      this.machineDescriptors.delete(machine);
      this.machineDescriptors.set(machine, row);
      if (!persist) return;
      if (this.machineDescriptors.size > 16) this.machineDescriptors.delete(this.machineDescriptors.keys().next().value);
      this._persistMachineDescriptors();
  },

  _descriptorCommands(this: CloudClient, value: unknown): string[] | null { return descriptorCommands(value); },

  _descriptorStorageKey(this: CloudClient) {
      return this.account ? MACHINE_DESCRIPTOR_CACHE + encodeURIComponent(this.account) : null;
  },

  _loadMachineDescriptors(this: CloudClient) {
      const out = new Map();
      const key = this._descriptorStorageKey();
      if (!key || !this.descriptorStorage || typeof this.descriptorStorage.getItem !== "function") return out;
      try {
          const parsed = JSON.parse(this.descriptorStorage.getItem(key) || "null");
          const rows = parsed && parsed.v === 1 && Array.isArray(parsed.machines) ? parsed.machines : [];
          rows.slice(-16).forEach((row?: any) => {
              if (!row || typeof row.id !== "string" || !row.id || !row.machine ||
                  typeof row.machine !== "object" || Array.isArray(row.machine)) return;
              const kept = descriptorScalars(row.machine);
              const commands = this._descriptorCommands(row.machine.commands);
              if (commands) kept.commands = commands;
              const features = Array.isArray(row.features) ? row.features.filter((word?: any) => typeof word === "string" && /^[a-z0-9._-]{1,64}$/.test(word)).slice(0, 16) : null;
              if (!Object.keys(kept).length && !features) return;
              const build = appBuild(row.build);
              out.set(row.id, { machine: kept, build,
                  at_ms: Number.isFinite(row.at_ms) ? row.at_ms : 0, features });
          });
      } catch (e: any) { /* a display cache is optional and never blocks Cloud */ }
      return out;
  },

  _persistMachineDescriptors(this: CloudClient) {
      const key = this._descriptorStorageKey();
      if (!key || !this.descriptorStorage || typeof this.descriptorStorage.setItem !== "function") return;
      try {
          const rows = Array.from(this.machineDescriptors.entries()).slice(-16).map((entry: any) => {
              const row: any = { id: entry[0], machine: entry[1].machine, build: entry[1].build,
                  at_ms: entry[1].at_ms };
              if (Array.isArray(entry[1].features)) row.features = entry[1].features;
              return row;
          });
          this.descriptorStorage.setItem(key, JSON.stringify({ v: 1, machines: rows }));
      } catch (e: any) { /* quota/private mode may refuse optional display metadata */ }
  },

  // Only stable daemon 4xx and viewer permission refusals stop retries.
  _viewerEventsRefusalIsFinal(this: CloudClient, failure?: any) {
      if (failure.code === "cloud_read_needs_send_prompt" || failure.code === "cloud_read_only") return true;
      if (failure.layer === "browser" || failure.layer === "relay") return false;
      return Number.isInteger(failure.status) && failure.status >= 400 && failure.status < 500 &&
          failure.status !== 408 && failure.status !== 429;
  },

  // Only the daemon receipt establishes explicit diagnostic delivery.
  async sendDiagnostic(this: CloudClient, machine?: any, data?: any) {
      if (!this.ready) throw cloudError("cloud_reconnecting", "Cloud is not ready to deliver diagnostics");
      if (this._machineImplements(machine, VIEWER_EVENTS_COMMAND, { learned: false }) !== "yes") {
          throw cloudError("cloud_feature_unavailable", "This machine has not advertised viewer diagnostics");
      }
      const log = new ViewerEventLog();
      log.record("cloud.send.diagnostic_requested", Object.assign({}, data, { machine }));
      const outbox: any = log.takeBatch({ device: this.deviceID, tab: this.tabID,
          webBuild: this.webBuild, machine, why: "explicit" });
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
          this.viewerEventsOff = this.viewerEvents.onRecord(() => { this._scheduleViewerEvents(); });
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

  // Keep one delivery timer combining debounce, spacing and backoff.
  _scheduleViewerEvents(this: CloudClient) {
      if (!this.viewerEventDelivery || !this.ready || this.viewerEventTimer !== null) return;
      const log = this.viewerEvents;
      try {
          if (!log.pending()) return;
          const wait = Math.max(log.limits.debounceMs, log.nextSendAt() - log.now());
          this.viewerEventTimer = this.viewerEventTimers.setTimeout(() => {
              this.viewerEventTimer = null;
              this._deliverViewerEvents().then((outcome?: any) => {
                  // Also in the log's own state, with every earlier outcome (`noteDelivery`).
                  this.lastViewerDelivery = outcome;
                  // With Web Locks another tab's log says nothing until this one is its writer, and
                  // becoming it notifies; without them the lease is polled.
                  const again = outcome.state === "delivered" || outcome.state === "failed" ||
                      outcome.state === "refused" || (outcome.state === "deferred" &&
                          (outcome.why === "spacing" || (outcome.why === "other_tab" && !log.locks)));
                  if (again) this._scheduleViewerEvents();
              });
          }, wait);
      } catch (e: any) { this.viewerEventTimer = null; }
  },

  // Seal diagnostics for their authenticated target. Remove only receipt-confirmed rows or a permanently
  // refused batch.
  _deliverViewerEvents(this: CloudClient) {
      const log = this.viewerEvents;
      return Promise.resolve().then(() => {
          if (!log.pending()) return { state: "empty" };
          if (!this.ready) return { state: "deferred", why: "not_ready" };
          const sealed = log.sealedBatch();
          const rows = sealed ? [] : log.rows();
          const candidates = this._viewerEventCandidates();
          let target: any;
          try {
              target = this._viewerEventRoute(sealed ? sealed.machine : rows.length ? this._viewerEventAbout(rows[0]) : null,
                  candidates, true);
          }
          catch (failure: any) { return { state: "deferred", why: failure.code, failure }; }
          if (sealed) target.route = sealed.machine === target.machine ? "sealed" : "rerouted";
          const route: any = { machine: target.machine, route: target.route };
          if (!target.capable) {
              return Object.assign({ state: "deferred", why: "cloud_feature_unavailable" }, route);
          }
          const macBuild = this._macBuild(target.machine);
          const blocked = log.blockedFor(target.machine, macBuild, this.webBuild || null);
          if (blocked) return Object.assign({ state: "blocked", code: blocked.code }, route);
          const at = log.nextSendAt();
          if (at > log.now()) return Object.assign({ state: "deferred", why: "spacing", at }, route);
          if (!log.claimLease(this.tabID)) return Object.assign({ state: "deferred", why: "other_tab" }, route);
          let take = 0;
          while (take < rows.length) {
              let next;
              try { next = this._viewerEventRoute(this._viewerEventAbout(rows[take]), candidates, false); }
              catch (e: any) { next = null; }
              if (take > 0 && (!next || next.machine !== target.machine)) break;
              take += 1;
          }
          const outbox = log.takeBatch({ device: this.deviceID, tab: this.tabID, webBuild: this.webBuild,
              rows: take, machine: target.machine, why: target.route });
          if (!outbox) return { state: "empty" };
          route.batch_id = outbox.batch_id;
          route.rows = outbox.rows;
          const batch = JSON.parse(outbox.body);
          log.noteAttempt();
          return this._machineRequestAs(outbox.request, target.machine, VIEWER_EVENTS_COMMAND,
              { batch }, "action", undefined, { probe: false }).then((receipt?: any) => {
              if (!receipt || receipt.batch_id !== outbox.batch_id || receipt.rows !== outbox.rows) {
                  const wrong = cloudError("bad_payload", "the machine's receipt does not name this batch");
                  log.noteFailure(wrong);
                  return Object.assign({ state: "failed", failure: wrong }, route);
              }
              log.acknowledge(outbox.batch_id, receipt);
              return Object.assign({ state: "delivered", receipt }, route);
          }, (error?: any) => {
              const failure = asCloudFailure(error);
              log.noteFailure(failure);
              if (this._viewerEventsRefusalIsFinal(failure)) {
                  // A refusal of the batch's own bytes drops it, counted, so the rows behind it go
                  // next; a refusal of this Mac or device holds it (`refusalDisposition`).
                  const disposition = log.block({ machine: target.machine, code: failure.code,
                      layer: failure.layer, status: failure.status, message: failure.message,
                      macBuild, webBuild: this.webBuild || null });
                  return Object.assign({ state: disposition === "drop" ? "refused" : "blocked", code: failure.code,
                      failure }, route);
              }
              return Object.assign({ state: "failed", failure }, route);
          });
      }).catch(error => ({ state: "failed", failure: asCloudFailure(error) })).then(outcome => {
          try { log.noteDelivery(outcome); } catch (e: any) { /* the record cannot change the outcome */ }
          return outcome;
      });
  },

  // Fan out to each capable machine and retain routing for machines that did not answer.
  async places(this: CloudClient, selectedMachine?: any) {
      if (this.retired) return this._viaSuccessor((next?: any) => next.places(selectedMachine));
      const known = this._knownMachines();
      if (selectedMachine != null) {
          const named = String(selectedMachine);
          if (!selectedMachine || !known.includes(named)) throw cloudError("cloud_machine_unavailable",
              "this machine has not published a current Cloud inventory");
          return this._placesAnswer([await this._placesFrom(named)], (machine: string) => machine !== named);
      }
      if (!known.length) throw cloudError("cloud_read_unavailable", "no machine has published an inventory to this account yet");
      const found = this._machinesFor("places");
      const settled = await this._askEach(found.capable.map((row: { id: string }) => row.id), (id: string) => this._placesFrom(id));
      const { answered, unanswered, unconfirmed } = this._fanOutReport(settled, found);
      if (!answered.length && unanswered.length) throw unanswered[0].error;
      const silent = new Set(unanswered.map((row: { machine: string }) => row.machine).concat(unconfirmed));
      const answer = this._placesAnswer(answered.map((row: { value: unknown }) => row.value), (id: string) => silent.has(id));
      return Object.assign(answer, { unanswered, unconfirmed });
  },

  async _placesFrom(this: CloudClient, machine?: any) {
      const answer: any = await this._machineRequest(machine, "places", {}, "read");
      const places = Array.isArray(answer?.places) ? answer.places : [];
      const assistants = Array.isArray(answer?.assistants) ? answer.assistants : [];
      return { machine, places, assistants, projectCatalog: answer?.project_catalog };
  },

  // Keep cached routes for machines that did not answer.
  _placesAnswer(this: CloudClient, answers?: any, keep?: any) {
      const { routes, result } = placeInventory(answers, keep, this.placeRoutes, cloudPlaceID);
      this.placeRoutes = routes;
      return result;
  },

  _place(this: CloudClient, value?: any) {
      const id = value && typeof value === "object" ? value.id : value;
      const route = this.placeRoutes.get(String(id || ""));
      if (!route) throw cloudError("not_found", "this Project has not been read from a machine");
      return route;
  },

  async projectWorktrees(this: CloudClient, project?: any) {
      const route = this._place(project);
      return this._machineRequest(route.machine, "project-worktrees", { project: (typeof project === "object" && project?.path) || route.path }, "read");
  },

  // Tag the answer with its authenticated route; refresh is command-authorized because it updates the daemon
  // cache.
  projectWorktreeLifecycle(this: CloudClient, project?: any, machine?: any) {
      return this._worktreeLifecycle("project-worktree-lifecycle", project, machine);
  },

  projectWorktreeLifecycleRefresh(this: CloudClient, project?: any, machine?: any) {
      return this._worktreeLifecycle("project-worktree-lifecycle-refresh", project, machine);
  },

  async _worktreeLifecycle(this: CloudClient, type?: any, project?: any, machine?: any) {
      project = String(project || "");
      if (!project || project.length > 200) throw cloudError("malformed_read", "a Project worktree read needs a bounded Project id");
      const route = requestMachine(this, machine, type, "Project worktrees");
      const timeout = type === "project-worktree-lifecycle-refresh" ? 130000 : undefined;
      const answer = await this._machineRequest(route, type, { project }, "read", timeout);
      return Object.assign({}, answer, { machine: route });
  },

  async board(this: CloudClient, project?: any, item?: any, report?: any, machine?: any) {
      if (report) item = boardReportSelection(item, report);
      const route = requestMachine(this, machine, "board", "Project Board");
      return Promise.resolve(this._machineRequest(route, "board", { project: project || "", item: item || "" }, "read"))
          .then((answer) => withReadMachine(answer, route));
  },

  // Paged Board reads use a distinct word because older decoders enforce exact request fields.
  async boardItems(this: CloudClient, project?: any, audience?: any, cursor?: any, limit?: any, machine?: any) {
      const route = requestMachine(this, machine, "board", "Project Board");
      if (!this._machineHasFeature(route, BOARD_ITEMS_READ)) return this.board(project, null, null, machine);
      const body = {
          project: project || "",
          audience: audience || "human",
          cursor: Number.isSafeInteger(cursor) && cursor > 0 ? cursor : 0,
          limit: Number.isSafeInteger(limit) && limit > 0 ? Math.min(limit, 200) : 200
      };
      return Promise.resolve(this._machineRequest(route, BOARD_ITEMS_READ, body, "read"))
          .then((answer) => withReadMachine(answer, route));
  },

  async boardCommand(this: CloudClient, body?: any, machine?: any) {
      return this._machineRequest(requestMachine(this, machine, "board-command", "Project Board"),
          "board-command", { command: body }, "action");
  },

  async timeline(this: CloudClient, project?: any, entry?: any, cursor?: any, environment?: any, category?: any, includeUpcoming?: any, machine?: any) {
      return this._machineRequest(requestMachine(this, machine, "timeline", "Project Timeline"), "timeline", {
          project: project || "", entry: entry || "", cursor: cursor ? String(cursor) : "",
          environment: environment || "production", category: category || "",
          upcoming: !!includeUpcoming
      }, "read");
  },

  async timelineCommand(this: CloudClient, body?: any, machine?: any) {
      return this._machineRequest(requestMachine(this, machine, "timeline-command", "Project Timeline"),
          "timeline-command", { command: body }, "action");
  },

  async pastSessions(this: CloudClient, place?: any, assistant?: any, cursor?: any) {
      const route = this._place(place);
      const body: any = { place: route.id, assistant: assistant || "" };
      if (cursor) body.cursor = cursor;
      return this._machineRequest(route.machine, "past-sessions", body, "read");
  },

  async startPlace(this: CloudClient, place?: any, assistant?: any, model?: any) {
      const route = this._place(place);
      return this._machineRequest(route.machine, "start", {
          place: route.id, assistant: assistant || "", model: model || ""
      }, "action");
  },

  async resumePlace(this: CloudClient, place?: any, past?: any, assistant?: any, actionRequestId?: any) {
      const route = this._place(place)
      const fields = { place: route.id, past: String(past || ""), assistant: assistant || "" }
      return actionRequestId
          ? this._read({ machine: route.machine, session: MACHINE_REPLY_SESSION }, "resume", { request: actionRequestId, ...fields }, "action:" + actionRequestId)
          : this._machineRequest(route.machine, "resume", fields, "action")
  },

  async _sessionAction(this: CloudClient, value: unknown, type: "end" | "focus" | "shell-kill", fields: () => Record<string, unknown>) {
      const identity = this._sessionIdentity(value);
      const request = requestID();
      return this._read(identity, type, { request, ...fields() }, "action:" + request);
  },

  end(this: CloudClient, value?: any, acceptLoss?: any, closeabilityVersion?: any) {
      return this._sessionAction(value, "end", () => ({
          accept_loss: acceptLoss === true, expected_closeability_version: String(closeabilityVersion || ""),
      }));
  },

  focus(this: CloudClient, value?: any) { return this._sessionAction(value, "focus", () => ({})); },

  async killShell(this: CloudClient, value?: any, shellId?: any) {
      const shell = readSubject(shellId);
      if (!shell) throw missingSubject("shell");
      return this._sessionAction(value, "shell-kill", () => ({ shell }));
  },

  async schedule(this: CloudClient, id?: any) {
      const schedule = String(id || "");
      const machine = this._scheduleMachine(schedule);
      return this._machineRequest(machine, "schedule", { id: schedule }, "read");
  },
}

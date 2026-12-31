import type { CloudClient } from "./cloud-runtime.ts"
import { SESSION_INVENTORY_ID, SESSION_INVENTORY_LIMIT, decodedChannelSegment, sessionIdentity, sessionIdentityKey, T, machinePresentation, machinePresentationForFleet, asCloudFailure, readKey, VOICE_TIMEOUT_MS, MACHINE_INVENTORY_FRESH_MS, MACHINE_INVENTORY_SYNC_MS, LINUX_BROWSER_COMMANDS, STATUS_GATED_COMMANDS, UNIVERSAL_COMMANDS, MACHINE_PAIRING_REQUIRED_MESSAGE, UNSUPPORTED_CODES, SESSION_SNAPSHOT_COMMAND, SESSION_SNAPSHOT_INITIAL_COMMAND, SESSION_SNAPSHOT_ATTEMPTS, SESSION_ROWS_MISSING, SESSION_REFRESH_WAIT_MS, cloudError, readAnswer, descriptorCommandsKey, statusOnlyOrchestrator, liveDescriptor, descriptorPlatform, siblingRequestName, receivedOrchestrators } from "./cloud-client-shared.ts"

function failedRecovery(code: string, attempt: number) {
  return { state: "failed", code, attempt, expected: null, timer: null };
}

export const cloudClientPart2 = {
  _applySnapshot(this: CloudClient, channel?: any, payload?: any, envelope?: any, realign?: any, receivedAt?: any, openingAt?: any) {
      this.envelopeOpened = true;
      if (channel.kind === "session") {
          this._applySessionSnapshot(channel, payload, envelope, realign, receivedAt, openingAt);
          return;
      }
      if (channel.kind === "transcript") {
          const transcriptIdentity = sessionIdentity({ machine: decodedChannelSegment(channel.machine),
              session: decodedChannelSegment(channel.session) });
          const transcriptKey = sessionIdentityKey(transcriptIdentity);
          const answer: any = readAnswer(payload);
          // Correlate notice replies by their exact request before letting them settle a waiter.
          if (!answer) throw cloudError("bad_payload", "the read answer names no read");
          let settles = readKey(transcriptIdentity, answer.read);
          // An older machine may echo a refusal under the sibling read/action name.
          if (answer.error && !this.readWaiters.has(settles)) {
              const sibling = siblingRequestName(transcriptIdentity.session, answer.read);
              if (sibling && this.readWaiters.has(readKey(transcriptIdentity, sibling))) {
                  settles = readKey(transcriptIdentity, sibling);
              }
          }
          if (answer.read === "transcript" && !answer.error) {
              this.transcriptSnapshots.set(transcriptKey, answer.body);
          }
          if (answer.read === "transcript" && answer.error && answer.error.status === 404 &&
              (answer.error.code === "not_found" || answer.error.code === "session_not_found")) {
              // Pin a sessions.row response against later retained replay until an authenticated row advances.
              const previousSessionSequence = this.sessionSequenceByKey.get(transcriptKey);
              if (previousSessionSequence === undefined || envelope.seq >= previousSessionSequence) {
                  this.sessionSnapshots.delete(transcriptKey);
                  this.sessionSequenceByKey.set(transcriptKey, envelope.seq);
                  const healed = this._publishSessions(envelope.ts);
                  this._emit({ type: "sessions", data: healed, identity: transcriptIdentity,
                      envelope, realign, selfHealed: true });
              }
          }
          const waiters = this.readWaiters.get(settles);
          // Retained replies can satisfy only a correlated request, never a new bare read.
          if (!realign || /^(read|action):/.test(answer.read) || /^image\./.test(answer.read)) {
              const observeBotRead = waiters?.observeBotRead;
              observeBotRead?.("response_frame", receivedAt, envelope.seq,
                  typeof envelope.ct === "string" ? envelope.ct.length : undefined);
              observeBotRead?.("response_open_started", openingAt);
              observeBotRead?.("response_open");
              this._settleRead(settles, answer.body, answer.error);
          }
          this._emit({ type: "read", read: answer.read, requestWord: waiters?.type, data: answer.body,
              error: answer.error, identity: transcriptIdentity, envelope,
              realign });
          return;
      }
      if (channel.kind === "orch") {
          const machine = decodedChannelSegment(channel.machine);
          this._observeMachine(machine, envelope.ts);
          const statusOnly = statusOnlyOrchestrator(payload);
          if (!statusOnly) this._applyOrchestratorSnapshot(machine, payload);
          // A digest alone carries no task, schedule, or descriptor replacement.
          this._consumeCloudStatus(machine, payload?.cloud_status, envelope);
          if (!statusOnly) {
              if (this.sessionSnapshots.size && this.handlers?.sessions) this._publishSessions(envelope.ts);
              const tasks = this._allOrchestratorRows("tasks");
              if (this.handlers?.tasks) this.handlers.tasks(tasks);
              this._sawAppStamp(payload);
          }
          this._emit({ type: "orchestrator", data: payload, machine, envelope, realign, ...(statusOnly ? { statusOnly } : {}) });
          return;
      }
      this._emit({ type: channel.kind, data: payload, envelope, realign });
  },

  _applyOrchestratorSnapshot(this: CloudClient, machine: string, payload: any) {
      const buildBefore = this._macBuild(machine);
      const previousSnapshot = this.orchestratorSnapshots.get(machine);
      const commandsBefore = descriptorCommandsKey(this._descriptorFor(machine));
      this.orchestratorSnapshots.set(machine, payload || {});
      (this.orchestratorReceived ||= new Set()).add(machine);
      this._rememberDescriptor(machine, payload);
      const arrived = !liveDescriptor(previousSnapshot) && liveDescriptor(payload);
      if (this._macBuild(machine) !== buildBefore || arrived || descriptorCommandsKey(this._descriptorFor(machine)) !== commandsBefore) {
          this.machineLacks.delete(machine);
          this._scheduleViewerEvents();
      }
  },

  _holdSessionRow(this: CloudClient, key: string, row: any, identity: { machine: string; session: string }) {
      const { machine, session } = identity;
      this.sessionSnapshots.set(key, Object.assign({}, row, typeof row.identity === "string" ? { sessionBinding: row.identity } : {},
          { id: row.id || session, machine, session, identity }));
  },

  _applySessionSnapshot(this: CloudClient, channel: any, payload: any, envelope: any, realign: any, receivedAt: any, openingAt: any) {
      const identity = sessionIdentity({ machine: decodedChannelSegment(channel.machine),
          session: decodedChannelSegment(channel.session) });
      this._observeMachine(identity.machine, envelope.ts);
      const key = sessionIdentityKey(identity);
      if (identity.session === SESSION_INVENTORY_ID) {
          const inventory = payload && payload.inventory;
          const inventoryKeys = inventory && typeof inventory === "object" &&
              !Array.isArray(inventory) ? Object.keys(inventory).sort() : [];
          const ids = inventory && inventory.sessions;
          if (inventoryKeys.join(",") !== "sessions,version" || inventory.version !== 1 ||
              !Array.isArray(ids) || ids.length > SESSION_INVENTORY_LIMIT ||
              ids.some((id, index) => {
                  return typeof id !== "string" || !id || id === SESSION_INVENTORY_ID ||
                      ids.indexOf(id) !== index;
              })) throw cloudError("bad_payload", "the session inventory is malformed");
          const earlierInventory = this.sessionInventoryByMachine.get(identity.machine);
          if (earlierInventory && envelope.seq < earlierInventory.sequence) return;
          const kept = new Set(ids.map(id => sessionIdentityKey({ machine: identity.machine, session: id })));
          this.sessionSnapshots.forEach((row?: any, storedKey?: any) => {
              const rowIdentity = row && row.identity;
              if (rowIdentity && rowIdentity.machine === identity.machine &&
                  !kept.has(storedKey) &&
                  (this.sessionSequenceByKey.get(storedKey) || 0) <= envelope.seq) {
                  this.sessionSnapshots.delete(storedKey);
              }
          });
          this.sessionInventoryByMachine.set(identity.machine,
              { sequence: envelope.seq, ids: kept });
          this.inventoriesHeard.add(identity.machine);
          this._learnFeatures(identity.machine, payload.features, envelope.seq);
          this._settleSessionRecovery(identity.machine);
          const inventorySessions = this._publishSessions(envelope.ts);
          this._emit({ type: "sessions", data: inventorySessions, identity,
              envelope, realign, authoritative: true });
          return;
      }
      const row = payload && Object.prototype.hasOwnProperty.call(payload, "session")
          ? payload.session : payload;
      const previousRowSequence = this.sessionSequenceByKey.get(key);
      if (previousRowSequence !== undefined && envelope.seq < previousRowSequence) return;
      const knownInventory = this.sessionInventoryByMachine.get(identity.machine);
      if (row === null || (payload && payload.deleted === true) ||
          (knownInventory && envelope.seq <= knownInventory.sequence &&
              !knownInventory.ids.has(key))) {
          this.sessionSnapshots.delete(key);
          this.sessionSequenceByKey.set(key, envelope.seq);
      } else if (row && typeof row === "object" && !Array.isArray(row)) {
          this._holdSessionRow(key, row, identity);
          this.sessionSequenceByKey.set(key, envelope.seq);
      } else throw cloudError("bad_payload", "a session snapshot must be an object");
      this.sessionKeysHeard.add(key);
      this._settleSessionRecovery(identity.machine);
      const sessions = this._publishSessions(envelope.ts);
      this._emit({ type: "sessions", data: sessions, identity,
          envelope, realign });
      return;
  },

  _sessionResponse(this: CloudClient, timestamp?: any) {
      const sessions = Array.from(this.sessionSnapshots.values()).map((row: any) => {
          const snapshot = this.orchestratorSnapshots.get(row.machine) || {};
          const descriptor = snapshot.machine && typeof snapshot.machine === "object"
              ? snapshot.machine : this.machineDescriptors.get(row.machine)?.machine || null;
          return descriptor ? Object.assign({}, row, { machineInfo: descriptor }) : row;
      });
      if (Number.isFinite(timestamp) && timestamp > 0) this.sessionsAtMs = timestamp;
      const recovering: any = [];
      const failures: any = [];
      this.sessionRecovery.forEach((entry?: any, machine?: any) => {
          if (entry.state === "failed") failures.push({ machine, code: entry.code });
          else recovering.push(machine);
      });
      // An empty list is authoritative only when no machine is recovering.
      return { sessions,
          at: timestamp ? Math.floor(timestamp / 1000) : 0,
          scan: { emptyAuthoritative: recovering.length === 0, cloud: true,
              recovering: recovering.sort(), failures } };
  },

  _publishSessions(this: CloudClient, timestamp: number) {
      const result = this._sessionResponse(timestamp)
      if (this.handlers?.sessions) this.handlers.sessions(result.sessions, result.at, result.scan)
      return result
  },

  sessions(this: CloudClient) { return Promise.resolve(this._sessionResponse(0)); },

  // Publish recovery changes after the viewer has authenticated at least one machine envelope.
  _announceSessions(this: CloudClient) {
      if (!this.envelopeOpened || !this.handlers || !this.handlers.sessions) return;
      this._publishSessions(this.sessionsAtMs);
  },

  /* ---- Session rows after a (re)connection ------------------------------------------------ */

  // Only an authenticated, newer feature advertisement can replace the remembered list.
  _learnFeatures(this: CloudClient, machine?: any, value?: any, sequence?: any) {
      if (typeof machine !== "string" || !machine) return;
      const seen = this.machineFeatureSequence.get(machine);
      if (Number.isSafeInteger(sequence)) {
          if (Number.isSafeInteger(seen) && sequence < seen) return;
          this.machineFeatureSequence.set(machine, sequence);
      }
      const words = Array.isArray(value) ? value.filter((word, index, all) => typeof word === "string" && /^[a-z0-9._-]{1,64}$/.test(word) && all.indexOf(word) === index).slice(0, 16) : [];
      this.machineFeatures.set(machine, words);
      this._rememberFeatures(machine, words);
      this._recoverSessions(machine);
  },

  _machineHasFeature(this: CloudClient, machine?: any, word?: any) {
      const lacks = this.machineLacks.get(machine);
      if (lacks && lacks.has(word)) return false;
      const live = this.machineFeatures.get(machine);
      if (live) return live.indexOf(word) >= 0;
      const remembered = this.machineDescriptors.get(machine);
      return !!(remembered && Array.isArray(remembered.features) && remembered.features.indexOf(word) >= 0);
  },

  _scheduleSessionRecovery(this: CloudClient, machine: string, entry: { timer: any }, delay: number, recover: () => void) {
      entry.timer = this.setTimeout(() => {
          entry.timer = null;
          if (this.sessionRecovery.get(machine) === entry) recover();
      }, delay);
  },

  // Ask for recovery only once per machine and only with advertised support.
  _recoverSessions(this: CloudClient, machine?: any) {
      if (!this.ready || this.retired || this.sessionRecoveryAsked.has(machine)
          || this.unpairedMachines.has(machine) || !this._machineHasFeature(machine, SESSION_SNAPSHOT_COMMAND)) {
          return;
      }
      this.sessionRecoveryAsked.add(machine);
      if (!this.allowWrites) {
          this._awaitSessionRefresh(machine, this.now() + this.sessionRefreshWaitMs);
          return;
      }
      const entry = { state: "pending", code: null, attempt: 0, expected: null, timer: null };
      this._setSessionRecovery(machine, entry);
      this._scheduleSessionRecovery(machine, entry, this.sessionSnapshotSettleMs, () => {
          if (!this.ready || this.retired) return;
          const orchestrator = !this._holdsOrchestrator(machine);
          if (!orchestrator && this._sessionsHeardWhole(machine)) {
              this._setSessionRecovery(machine, null);
              return;
          }
          this._askSessionSnapshot(machine, 1);
      });
  },

  // Wait for a recovery pass within the caller's deadline.
  _awaitSessionRefresh(this: CloudClient, machine?: any, deadline?: any) {
      const entry = { state: "pending", code: null, attempt: 0, expected: null, timer: null,
          passive: true, deadline };
      this._setSessionRecovery(machine, entry);
      if (this._sessionsHeardWhole(machine)) {
          this._setSessionRecovery(machine, null);
          return;
      }
      this._scheduleSessionRecovery(machine, entry, Math.max(0, deadline - this.now()), () => {
          this._setSessionRecovery(machine, failedRecovery(SESSION_ROWS_MISSING, 0));
      });
  },

  // Start with the predecessor's held descriptors; prefer any authenticated state already received.
  _carryOrchestrators(this: CloudClient, prior?: any) {
      receivedOrchestrators(prior).forEach(machine => {
          this.orchestratorHeld.add(machine);
          if (this.orchestratorReceived.has(machine)) return;
          const snapshot = prior.orchestratorSnapshots && prior.orchestratorSnapshots.get(machine);
          if (!snapshot) return;
          this.orchestratorSnapshots.set(machine, snapshot);
          this.orchestratorReceived.add(machine);
      });
  },

  _holdsOrchestrator(this: CloudClient, machine?: any) {
      const received = this.orchestratorReceived instanceof Set ? this.orchestratorReceived.has(machine)
          : this.orchestratorSnapshots.has(machine); // a client made without the constructor
      return received || this.orchestratorHeld.has(machine);
  },

  _sessionsHeardWhole(this: CloudClient, machine?: any) {
      const inventory = this.sessionInventoryByMachine.get(machine);
      if (!inventory || !this.inventoriesHeard.has(machine)) return false;
      return Array.from(inventory.ids).every(key => this.sessionKeysHeard.has(key));
  },

  // A recovery settles only after the rows named in the reply arrive or the bounded retry fails.
  _askSessionSnapshot(this: CloudClient, machine?: any, attempt?: any) {
      const entry = { state: "pending", code: null, attempt, expected: null, timer: null };
      this._setSessionRecovery(machine, entry);
      const initial = attempt === 1 &&
          this._machineImplements(machine, SESSION_SNAPSHOT_INITIAL_COMMAND) === "yes";
      const command = initial ? SESSION_SNAPSHOT_INITIAL_COMMAND : SESSION_SNAPSHOT_COMMAND;
      const extra = this._holdsOrchestrator(machine) ? {} : { orchestrator: true };
      this._machineRequest(machine, command, extra, "read", this.sessionSnapshotTimeoutMs,
          { probe: false }).then((body?: any) => {
          if (this.sessionRecovery.get(machine) !== entry) return;
          const ids = body && Array.isArray(body.sessions) ? body.sessions : [];
          entry.expected = ids.filter((id?: any) => typeof id === "string" && id && id !== SESSION_INVENTORY_ID).slice(0, SESSION_INVENTORY_LIMIT).map((id?: any) => sessionIdentityKey({ machine, session: id }));
          if (!this._missingSessionKeys(entry.expected).length) {
              // An authenticated empty result still needs sequence checks against rows observed while waiting.
              const emptyReceipt = body && body.complete === true &&
                  Array.isArray(body.sessions) && body.sessions.length === 0 &&
                  !this.sessionInventoryByMachine.has(machine) &&
                  !Array.from(this.sessionSnapshots.values()).some((row: any) => row && row.machine === machine);
              if (emptyReceipt) {
                  this.sessionInventoryByMachine.set(machine, { sequence: 0, ids: new Set() });
                  this.inventoriesHeard.add(machine);
              }
              this._setSessionRecovery(machine, null);
              if (emptyReceipt) this._emit({ type: "sessions", data: this._sessionResponse(0),
                  identity: { machine, session: SESSION_INVENTORY_ID }, authoritative: true });
              return;
          }
          this._scheduleSessionRecovery(machine, entry, this.sessionRowsGraceMs, () => {
              this._setSessionRecovery(machine, this._missingSessionKeys(entry.expected).length
                  ? failedRecovery(SESSION_ROWS_MISSING, attempt)
                  : null);
          });
      }, (error?: any) => {
          if (this.sessionRecovery.get(machine) !== entry) return;
          const failure = asCloudFailure(error);
          // The waiter already recorded an authenticated unknown_command.
          if (failure.code === "unknown_command") {
              this._setSessionRecovery(machine, null);
              return;
          }
          if (failure.retryable && attempt < SESSION_SNAPSHOT_ATTEMPTS) {
              this._scheduleSessionRecovery(machine, entry, this.sessionSnapshotRetryMs, () => {
                  if (this.ready && !this.retired) this._askSessionSnapshot(machine, attempt + 1);
              });
              return;
          }
          this._setSessionRecovery(machine, failedRecovery(failure.code, attempt));
      });
  },

  _setSessionRecovery(this: CloudClient, machine?: any, entry?: any) {
      const previous = this.sessionRecovery.get(machine);
      if (previous === entry) return;
      if (previous && previous.timer !== null) this.clearTimeout(previous.timer);
      if (entry) this.sessionRecovery.set(machine, entry);
      else this.sessionRecovery.delete(machine);
      this._announceSessions();
  },

  _missingSessionKeys(this: CloudClient, keys?: any) {
      return (keys || []).filter((key?: any) => !this.sessionSnapshots.has(key) && !this.sessionSequenceByKey.has(key));
  },

  // Finish pending recovery once all of the reply's rows are held.
  _settleSessionRecovery(this: CloudClient, machine?: any) {
      const entry = this.sessionRecovery.get(machine)
      if (!entry) return
      const inventory = entry.state === "failed" ? this.sessionInventoryByMachine.get(machine) : null
      const keys = inventory ? Array.from(inventory.ids) : entry.state === "failed" ? null : entry.expected
      const settled = entry.passive && entry.state === "pending"
          ? this._sessionsHeardWhole(machine)
          : keys && this._missingSessionKeys(keys).length === 0
      if (!settled) return
      if (entry.timer !== null) this.clearTimeout(entry.timer)
      this.sessionRecovery.delete(machine)
  },

  _continueFrom(this: CloudClient, prior?: any) {
      prior.sessionSequenceByKey.forEach((sequence?: any, key?: any) => {
          const mine = this.sessionSequenceByKey.get(key);
          if (mine !== undefined && sequence <= mine) return;
          const row = prior.sessionSnapshots.get(key);
          if (row) this.sessionSnapshots.set(key, row);
          else this.sessionSnapshots.delete(key);
          this.sessionSequenceByKey.set(key, sequence);
      });
      prior.sessionInventoryByMachine.forEach((inventory?: any, machine?: any) => {
          const mine = this.sessionInventoryByMachine.get(machine);
          if (mine && mine.sequence >= inventory.sequence) return;
          this.sessionInventoryByMachine.set(machine, { sequence: inventory.sequence, ids: new Set(inventory.ids) });
      });
      prior.machineFeatureSequence.forEach((sequence?: any, machine?: any) => {
          const mine = this.machineFeatureSequence.get(machine);
          if (Number.isSafeInteger(mine) && mine >= sequence) return;
          this.machineFeatureSequence.set(machine, sequence);
          this.machineFeatures.set(machine, (prior.machineFeatures.get(machine) || []).slice());
      });
      prior.sessionKeysHeard.forEach((key?: any) => { this.sessionKeysHeard.add(key); });
      prior.inventoriesHeard.forEach((machine?: any) => { this.inventoriesHeard.add(machine); });
      // Carry failed recovery and passive deadlines. Reissue active reads on the new socket.
      prior.sessionRecoveryAsked.forEach((machine?: any) => {
          const entry = prior.sessionRecovery.get(machine);
          if (entry && entry.state === "pending" && !entry.passive) return;
          this.sessionRecoveryAsked.add(machine);
          if (entry && entry.passive && entry.state === "pending") {
              this._awaitSessionRefresh(machine, entry.deadline);
              return;
          }
          if (entry) this.sessionRecovery.set(machine, { state: entry.state, code: entry.code,
              attempt: entry.attempt, expected: null, timer: null });
      });
  },

  _endSessionRecovery(this: CloudClient) {
      this.sessionRecovery.forEach((entry?: any) => {
          if (entry.timer !== null) this.clearTimeout(entry.timer);
      });
      this.sessionRecovery.clear();
  },

  // Honor explicit route identities and refuse ambiguous bare Session ids.
  _sessionIdentity(this: CloudClient, value?: any) {
      if (!value || (typeof value !== "object" && typeof value !== "string")) {
          throw cloudError("malformed_read", "this request names no session");
      }
      if (typeof value === "object") {
          try { return sessionIdentity(value); }
          catch (error: any) { throw cloudError("malformed_read", error.message); }
      }
      const found: any = [];
      this.sessionSnapshots.forEach((row?: any) => {
          if (!row || (row.id !== value && row.session !== value)) return;
          const identity = row.identity || { machine: row.machine, session: row.session };
          if (!identity || typeof identity.machine !== "string" ||
              typeof identity.session !== "string") return;
          if (!found.some((seen?: any) => seen.machine === identity.machine && seen.session === identity.session)) found.push(identity);
      });
      if (found.length === 1) return sessionIdentity(found[0]);
      if (found.length > 1) {
          throw cloudError("cloud_session_ambiguous",
              "more than one machine published this session id");
      }
      throw cloudError("not_found", "this session is not in the Cloud inventory");
  },

  _knownMachines(this: CloudClient) {
      // Include authenticated routes whose content is still unpaired.
      const found = new Set([
          ...this.orchestratorSnapshots.keys(), ...this.machineDescriptors.keys(),
          ...this.machineObservedAt.keys(), ...this.unpairedMachines.keys(),
      ]);
      this.sessionSnapshots.forEach((row?: any) => {
          if (row && typeof row.machine === "string" && row.machine) found.add(row.machine);
      });
      return Array.from(found).sort();
  },

  _observeMachine(this: CloudClient, machine?: any, timestamp?: any) {
      if (typeof machine !== "string" || !machine || !Number.isFinite(timestamp) || timestamp <= 0) return;
      const previous = this.machineObservedAt.get(machine);
      if (!Number.isFinite(previous) || timestamp > previous) this.machineObservedAt.set(machine, timestamp);
  },

  // Cached display metadata cannot authorize a route.
  machines(this: CloudClient) {
      const retryAfterMs = this.descriptorStorage && Number.isFinite(this.readyAt)
          ? Math.max(0, this.readyAt + MACHINE_INVENTORY_SYNC_MS - this.viewerEvents.now()) : 0;
      const rows = this._machineRows();
      if (!rows.length && retryAfterMs <= 0) return Promise.reject(cloudError("cloud_read_unavailable",
          "no machine has published an inventory to this account yet"));
      return Promise.resolve({ machines: rows, syncing: retryAfterMs > 0,
          retryAfterMs });
  },

  _machineRows(this: CloudClient) {
      const now = Date.now();
      const counts = new Map<string, number>();
      for (const row of this.sessionSnapshots.values()) {
          if (row) counts.set(row.machine, (counts.get(row.machine) ?? 0) + 1);
      }
      const rows = this._knownMachines().map((id?: any) => {
          const snapshot = this.orchestratorSnapshots.get(id) || {};
          const remembered = this.machineDescriptors.get(id);
          const descriptor = snapshot.machine && typeof snapshot.machine === "object"
              ? snapshot.machine : remembered && remembered.machine || {};
          const presentation = machinePresentation({ id, machineName: descriptor.name,
              machinePlatform: descriptor.platform, cloudProvider: descriptor.provider }, T);
          const snapshotAt = Number.isFinite(snapshot.at) && snapshot.at > 0
              ? snapshot.at * 1000 : null;
          const envelopeAt = this.machineObservedAt.get(id);
          const observedAt = [snapshotAt, envelopeAt].filter(Number.isFinite).reduce((latest, at) => latest === null || at > latest ? at : latest, null);
          const autoSelectable = observedAt !== null &&
              Math.abs(now - observedAt) <= MACHINE_INVENTORY_FRESH_MS;
          const pairing = this.unpairedMachines.has(id) ? "not_paired"
              : this.viewerVerified.has(id) || this.pairingSeen.has(id) ? "paired"
                  : this.pairingLookups.get(id) === false ? "not_paired" : "unknown";
          return Object.freeze(Object.assign({}, presentation, { observedAt,
              freshness: autoSelectable ? "current" : observedAt ? "stale" : "unknown",
              pairing, sessions: counts.get(id) ?? 0,
              // An authenticated route can be probed manually even when stale.
              selectable: pairing !== "not_paired", autoSelectable }));
      });
      return rows.map((row?: any) => {
          const fleet = machinePresentationForFleet(row, rows, T);
          return Object.freeze(Object.assign({}, row, { label: fleet.label }));
      });
  },

  // Prefer advertised commands and typed refusals; use legacy platform capabilities only when needed.
  _machineImplements(this: CloudClient, machine?: any, type?: any, options?: any) {
      const lacks = !(options && options.learned === false) && this.machineLacks.get(machine);
      if (lacks && lacks.has(type)) return "no";
      const descriptor = this._descriptorFor(machine);
      if (Array.isArray(descriptor.commands)) return descriptor.commands.indexOf(type) >= 0 ? "yes" : "no";
      const platform = descriptorPlatform(descriptor);
      if (platform && platform !== "macos" && platform !== "darwin") {
          return platform === "linux" && LINUX_BROWSER_COMMANDS.indexOf(type) >= 0 ? "yes" : "no";
      }
      if (platform || this.macCapabilities.has(machine)) {
          const gated = !(options && options.statusGate === false) && STATUS_GATED_COMMANDS.indexOf(type) >= 0;
          return gated && !this.macCapabilities.has(machine) ? "no" : "yes";
      }
      return UNIVERSAL_COMMANDS.indexOf(type) >= 0 ? "yes" : "unknown";
  },

  _evidentMac(this: CloudClient, machine?: any) {
      const platform = descriptorPlatform(this._descriptorFor(machine));
      return platform === "macos" || platform === "darwin" || (!platform && this.macCapabilities.has(machine));
  },

  _descriptorFor(this: CloudClient, machine?: any) {
      const snapshot = this.orchestratorSnapshots.get(machine);
      if (snapshot && snapshot.machine && typeof snapshot.machine === "object" && !Array.isArray(snapshot.machine)) {
          return snapshot.machine;
      }
      const remembered = this.machineDescriptors.get(machine);
      return remembered && remembered.machine || {};
  },

  // For a known unsupported word, refuse locally before spending a sequence.
  _unsupportedRefusal(this: CloudClient, machine?: any, type?: any) {
      if (typeof machine !== "string" || !machine) return null;
      if (this._machineImplements(machine, type, { statusGate: false }) !== "no") return null;
      return this._evidentMac(machine)
          ? cloudError("cloud_feature_unavailable", "this machine answered that it does not know " + type)
          : cloudError("cloud_machine_unsupported", "this machine does not implement " + type);
  },

  // Classify candidates by known capability, pending capability, and pairing state.
  _machinesFor(this: CloudClient, type?: any) {
      const rows = this._machineRows();
      const found: any = { rows, capable: [], unconfirmed: [], unpaired: [], pairable: [], evidentMac: false };
      const unknown: any = [];
      const unpairedUnknown: any = [];
      let evidentUnpaired = false;
      rows.forEach((row?: any) => {
          const answer = this._machineImplements(row.id, type);
          const evident = this._evidentMac(row.id);
          if (row.pairing === "not_paired") {
              found.unpaired.push(row);
              evidentUnpaired = evidentUnpaired || evident;
              if (answer === "yes") found.pairable.push(row);
              else if (answer === "unknown") unpairedUnknown.push(row);
              return;
          }
          if (evident) found.evidentMac = true;
          if (answer === "yes") found.capable.push(row);
          else if (answer === "unknown") unknown.push(row);
      });
      if (!found.capable.length && !found.evidentMac) found.capable = unknown;
      else found.unconfirmed = unknown;
      if (!found.capable.length && !found.pairable.length && !found.evidentMac && !evidentUnpaired) {
          found.pairable = unpairedUnknown;
      }
      return found;
  },

  // Explicit and strict routes require authority independent of freshness; automatic routes use current
  // capable machines.
  _resolveMachine(this: CloudClient, type?: any, options?: any) {
      options = options || {};
      const found = this._machinesFor(type);
      const feature = options.feature || type;
      const candidates = Object.freeze(found.capable.map((row?: any) => row.id));
      const answer = (machine?: any, chosen?: any) => ({ machine, chosen, candidates, error: null });
      const refusal = (code?: any, message?: any) => {
          const error: any = cloudError(code, message);
          error.candidates = candidates;
          return { machine: null, chosen: false, candidates, error };
      };
      const choice = options.choice || null;
      if (choice && candidates.indexOf(choice) >= 0) return answer(choice, true);
      if (candidates.length === 1) return answer(candidates[0], false);
      if (!found.rows.length) {
          return refusal("cloud_read_unavailable", "no machine has published an inventory to this account yet");
      }
      if (!candidates.length) {
          const paired = found.rows.length > found.unpaired.length;
          if (!options.unavailable && (!paired || found.pairable.length)) {
              return refusal("machine_pairing_required", MACHINE_PAIRING_REQUIRED_MESSAGE);
          }
          return refusal(options.unavailable || (found.evidentMac ? "cloud_feature_unavailable" : "cloud_machine_unsupported"),
          "no machine on this account that this browser is paired with can answer " + feature);
      }
      if (!options.strict) {
          const current = found.capable.filter((row?: any) => row.freshness === "current");
          if (current.length === 1) return answer(current[0].id, false);
      }
      return refusal(options.ambiguous || "cloud_machine_ambiguous",
          feature + " needs one machine, and more than one on this account can answer it");
  },

  _accountMachine(this: CloudClient, type?: any, options?: any) {
      const resolved = this._resolveMachine(type, options);
      if (!resolved.machine) throw resolved.error;
      return resolved.machine;
  },

  // Collect per-machine outcomes so a silent peer cannot discard another's answer.
  _askEach(this: CloudClient, machines?: any, ask?: any) {
      return Promise.all(machines.map((machine?: any) => {
          return Promise.resolve().then(() => ask(machine)).then(value => ({ machine, value, error: null }), error => ({ machine, value: null, error: asCloudFailure(error) }));
      }));
  },

  // Retain error and capability evidence beside the answering rows.
  _fanOutReport(this: CloudClient, settled?: any, found?: any) {
      const labels = new Map(found.rows.map((row?: any) => [row.id, row.label]));
      const report: any = { answered: [], unanswered: [], unconfirmed: found.unconfirmed.map((row?: any) => row.id) };
      settled.forEach((row?: any) => {
          if (!row.error) report.answered.push(row);
          else if (UNSUPPORTED_CODES.indexOf(row.error.code) < 0) {
              report.unanswered.push({ machine: row.machine, label: labels.get(row.machine) || row.machine, error: row.error });
          }
      });
      found.pairable.forEach((row?: any) => {
          report.unanswered.push({ machine: row.id, label: row.label || row.id, error: cloudError("machine_pairing_required",
              "this browser is not paired with this machine") });
      });
      return report;
  },

  // Use the saved voice host only while it remains an eligible candidate.
  async voiceHost(this: CloudClient) {
      const { machine, chosen, candidates, error } = this._voiceHost();
      if (!machine) throw error;
      return { machine, chosen, candidates };
  },

  _voiceHost(this: CloudClient) {
      return this._resolveMachine("voice", { choice: this._voiceHostChoice(), feature: "voice input",
          unavailable: "cloud_voice_host_unavailable", ambiguous: "cloud_voice_host_ambiguous" });
  },
}

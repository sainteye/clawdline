// Promoted from web/console/src/legacy/js/net/cloud-client.js.
import type { CloudClient } from "./cloud-runtime.ts"
import { SESSION_INVENTORY_ID, SESSION_INVENTORY_LIMIT, decodedChannelSegment, sessionIdentity, sessionIdentityKey, T, machinePresentation, machinePresentationForFleet, asCloudFailure, readKey, VOICE_TIMEOUT_MS, MACHINE_INVENTORY_FRESH_MS, MACHINE_INVENTORY_SYNC_MS, LINUX_BROWSER_COMMANDS, STATUS_GATED_COMMANDS, UNIVERSAL_COMMANDS, MACHINE_PAIRING_REQUIRED_MESSAGE, UNSUPPORTED_CODES, SESSION_SNAPSHOT_COMMAND, SESSION_SNAPSHOT_INITIAL_COMMAND, SESSION_SNAPSHOT_ATTEMPTS, SESSION_ROWS_MISSING, SESSION_REFRESH_WAIT_MS, cloudError, readAnswer, descriptorCommandsKey, statusOnlyOrchestrator, liveDescriptor, descriptorPlatform, siblingRequestName, receivedOrchestrators } from "./cloud-client-shared.ts"

export const cloudClientPart2 = {

  _applySnapshot(this: CloudClient, channel?: any, payload?: any, envelope?: any, realign?: any, receivedAt?: any, openingAt?: any) {
      this.envelopeOpened = true;
      if (channel.kind === "session") {
          this._applySessionSnapshot(channel, payload, envelope, realign, receivedAt, openingAt);
          return;
      }
      if (channel.kind === "transcript") {
          var transcriptIdentity = sessionIdentity({ machine: decodedChannelSegment(channel.machine),
              session: decodedChannelSegment(channel.session) });
          var transcriptKey = sessionIdentityKey(transcriptIdentity);
          var answer: any = readAnswer(payload);
          // Nothing has ever published on this channel, so its payload is pinned here rather
          // than inherited: an envelope that names no read at all is a protocol error and says
          // so, instead of being stored as a transcript nobody can read. Which read it names is
          // not checked against a list — a viewer only ever waits on names it asked for, and an
          // answer to a read nobody asked for settles nothing.
          if (!answer) throw cloudError("bad_payload", "the read answer names no read");
          var settles = readKey(transcriptIdentity, answer.read);
          // A machine refusing a word it does not implement cannot know whether this page waits
          // on `read:<request>` or `action:<request>`, so the Mac (`commandRefusalReply`) and the
          // Linux executor both answer `action:`. The request id is this page's random UUID and
          // the channel is that machine's own, so a refusal — never a body — may settle the
          // other spelling of the same request.
          if (answer.error && !this.readWaiters.has(settles)) {
              var sibling = siblingRequestName(transcriptIdentity.session, answer.read);
              if (sibling && this.readWaiters.has(readKey(transcriptIdentity, sibling))) {
                  settles = readKey(transcriptIdentity, sibling);
              }
          }
          if (answer.read === "transcript" && !answer.error) {
              this.transcriptSnapshots.set(transcriptKey, answer.body);
          }
          if (answer.read === "transcript" && answer.error && answer.error.status === 404 &&
              (answer.error.code === "not_found" || answer.error.code === "session_not_found")) {
              // A retained Session channel can realign after this answer even though its
              // snapshot predates the process lookup that returned not_found. Remember the
              // answer's sender sequence as an identity-scoped deletion barrier so that replay
              // cannot resurrect the exact row. The inverse reorder is equally important: an
              // older retained answer cannot delete a Session row already seen at a later
              // sequence. The read itself still settles below in either case.
              var previousSessionSequence = this.sessionSequenceByKey.get(transcriptKey);
              if (previousSessionSequence === undefined || envelope.seq >= previousSessionSequence) {
                  this.sessionSnapshots.delete(transcriptKey);
                  this.sessionSequenceByKey.set(transcriptKey, envelope.seq);
                  var healed = this._sessionResponse(envelope.ts);
                  if (this.handlers && this.handlers.sessions) {
                      this.handlers.sessions(healed.sessions, healed.at, healed.scan);
                  }
                  this._emit({ type: "sessions", data: healed, identity: transcriptIdentity,
                      envelope: envelope, realign: realign, selfHealed: true });
              }
          }
          // **A retained answer answers only a request it names.** Subscribing to `t/` makes the
          // relay send that channel's last envelope at once (`#changeSubscriptions`), and the
          // subscribe goes out just before the read it is for. So a `transcript`, `info.full` or
          // `git` waiter was settled by whatever that channel last carried — minutes old, and
          // possibly another device's — and the command it had registered was then withdrawn as
          // `cloud_read_settled` before the Mac was asked. The page drew the old answer and asked
          // again. A name carrying this page's request id (`read:`/`action:`) cannot be someone
          // else's answer, and `image.<id>` names bytes that never change, so those still settle.
          if (!realign || /^(read|action):/.test(answer.read) || /^image\./.test(answer.read)) {
              var observeBotRead = this.readWaiters.get(settles)?.observeBotRead;
              observeBotRead?.("response_frame", receivedAt, envelope.seq,
                  typeof envelope.ct === "string" ? envelope.ct.length : undefined);
              observeBotRead?.("response_open_started", openingAt);
              observeBotRead?.("response_open");
              this._settleRead(settles, answer.body, answer.error);
          }
          this._emit({ type: "read", read: answer.read, data: answer.body,
              error: answer.error, identity: transcriptIdentity, envelope: envelope,
              realign: realign });
          return;
      }
      if (channel.kind === "orch") {
          var machine = decodedChannelSegment(channel.machine);
          this._observeMachine(machine, envelope.ts);
          if (statusOnlyOrchestrator(payload)) {
              // A status-only notice is read beside the snapshot this page holds, never instead of
              // it: it carries no task record, so it is no word that the tasks are gone. Nothing
              // reads `cloud_status` back out of the stored snapshot, so the snapshot is left as
              // it is. Nor is such a notice a snapshot: a page holding none still asks for one
              // (`_holdsOrchestrator`), and the task list, which it cannot change, is not redrawn.
              this._consumeCloudStatus(machine, payload.cloud_status, envelope);
              this._emit({ type: "orchestrator", data: payload, machine: machine,
                  envelope: envelope, realign: realign, statusOnly: true });
              return;
          }
          var buildBefore = this._macBuild(machine);
          var previousSnapshot = this.orchestratorSnapshots.get(machine);
          var commandsBefore = descriptorCommandsKey(this._descriptorFor(machine));
          this.orchestratorSnapshots.set(machine, payload || {});
          (this.orchestratorReceived || (this.orchestratorReceived = new Set())).add(machine);
          this._rememberDescriptor(machine, payload);
          // A new build may know a word the old one refused, so what it refused is asked again.
          // So may a machine whose descriptor has just arrived, or now advertises a different
          // command list: a Linux executor publishes no app build, and an upgraded one says
          // what changed only through `commands`.
          var arrived = !liveDescriptor(previousSnapshot) && liveDescriptor(payload);
          if (this._macBuild(machine) !== buildBefore || arrived
              || descriptorCommandsKey(this._descriptorFor(machine)) !== commandsBefore) {
              this.machineLacks.delete(machine);
              this._scheduleViewerEvents();
          }
          this._consumeCloudStatus(machine, payload && payload.cloud_status, envelope);
          // A retained Session envelope may arrive before its machine descriptor. Re-project
          // the same authenticated rows when the descriptor arrives so the visible label does
          // not wait for unrelated terminal activity.
          if (this.sessionSnapshots.size && this.handlers && this.handlers.sessions) {
              var sessions = this._sessionResponse(envelope.ts);
              this.handlers.sessions(sessions.sessions, sessions.at, sessions.scan);
          }
          var tasks = this._allOrchestratorRows("tasks");
          if (this.handlers && this.handlers.tasks) this.handlers.tasks(tasks);
          this._sawAppStamp(payload);
          this._emit({ type: "orchestrator", data: payload, machine: machine,
              envelope: envelope, realign: realign });
          return;
      }
      this._emit({ type: channel.kind, data: payload, envelope: envelope, realign: realign });
  },

  // A `session` channel snapshot: one Session row, or a machine's inventory.
  _applySessionSnapshot(this: CloudClient, channel: any, payload: any, envelope: any, realign: any, receivedAt: any, openingAt: any) {
      var identity = sessionIdentity({ machine: decodedChannelSegment(channel.machine),
          session: decodedChannelSegment(channel.session) });
      this._observeMachine(identity.machine, envelope.ts);
      var key = sessionIdentityKey(identity);
      if (identity.session === SESSION_INVENTORY_ID) {
          var inventory = payload && payload.inventory;
          var inventoryKeys = inventory && typeof inventory === "object" &&
              !Array.isArray(inventory) ? Object.keys(inventory).sort() : [];
          var ids = inventory && inventory.sessions;
          if (inventoryKeys.join(",") !== "sessions,version" || inventory.version !== 1 ||
              !Array.isArray(ids) || ids.length > SESSION_INVENTORY_LIMIT ||
              ids.some(function (id, index) {
                  return typeof id !== "string" || !id || id === SESSION_INVENTORY_ID ||
                      ids.indexOf(id) !== index;
              })) throw cloudError("bad_payload", "the session inventory is malformed");
          var earlierInventory = this.sessionInventoryByMachine.get(identity.machine);
          if (earlierInventory && envelope.seq < earlierInventory.sequence) return;
          var kept = new Set(ids.map(function (id) {
              return sessionIdentityKey({ machine: identity.machine, session: id });
          }));
          this.sessionSnapshots.forEach(function (this: any, row?: any, storedKey?: any) {
              var rowIdentity = row && row.identity;
              if (rowIdentity && rowIdentity.machine === identity.machine &&
                  !kept.has(storedKey) &&
                  (this.sessionSequenceByKey.get(storedKey) || 0) <= envelope.seq) {
                  this.sessionSnapshots.delete(storedKey);
              }
          }, this);
          this.sessionInventoryByMachine.set(identity.machine,
              { sequence: envelope.seq, ids: kept });
          this.inventoriesHeard.add(identity.machine);
          this._learnFeatures(identity.machine, payload.features, envelope.seq);
          this._settleSessionRecovery(identity.machine);
          var inventorySessions = this._sessionResponse(envelope.ts);
          if (this.handlers && this.handlers.sessions) {
              this.handlers.sessions(inventorySessions.sessions, inventorySessions.at,
                  inventorySessions.scan);
          }
          this._emit({ type: "sessions", data: inventorySessions, identity: identity,
              envelope: envelope, realign: realign, authoritative: true });
          return;
      }
      var row = payload && Object.prototype.hasOwnProperty.call(payload, "session")
          ? payload.session : payload;
      var previousRowSequence = this.sessionSequenceByKey.get(key);
      if (previousRowSequence !== undefined && envelope.seq < previousRowSequence) return;
      var knownInventory = this.sessionInventoryByMachine.get(identity.machine);
      if (row === null || (payload && payload.deleted === true) ||
          (knownInventory && envelope.seq <= knownInventory.sequence &&
              !knownInventory.ids.has(key))) {
          this.sessionSnapshots.delete(key);
          this.sessionSequenceByKey.set(key, envelope.seq);
      } else if (row && typeof row === "object" && !Array.isArray(row)) {
          this.sessionSnapshots.set(key, Object.assign({}, row, typeof row.identity === "string" ? { sessionBinding: row.identity } : {}, {
              id: row.id || identity.session,
              machine: identity.machine,
              session: identity.session,
              identity: identity
          }));
          this.sessionSequenceByKey.set(key, envelope.seq);
      } else throw cloudError("bad_payload", "a session snapshot must be an object");
      this.sessionKeysHeard.add(key);
      this._settleSessionRecovery(identity.machine);
      var sessions = this._sessionResponse(envelope.ts);
      if (this.handlers && this.handlers.sessions) this.handlers.sessions(sessions.sessions, sessions.at, sessions.scan);
      this._emit({ type: "sessions", data: sessions, identity: identity,
          envelope: envelope, realign: realign });
      return;
  },


  _sessionResponse(this: CloudClient, timestamp?: any) {
      var sessions = Array.from(this.sessionSnapshots.values()).map(function (this: any, row: any) {
          var snapshot = this.orchestratorSnapshots.get(row.machine) || {};
          var descriptor = snapshot.machine && typeof snapshot.machine === "object"
              ? snapshot.machine : this.machineDescriptors.get(row.machine)?.machine || null;
          return descriptor ? Object.assign({}, row, { machineInfo: descriptor }) : row;
      }, this);
      if (Number.isFinite(timestamp) && timestamp > 0) this.sessionsAtMs = timestamp;
      var recovering: any = [];
      var failures: any = [];
      this.sessionRecovery.forEach(function (entry?: any, machine?: any) {
          if (entry.state === "failed") failures.push({ machine: machine, code: entry.code });
          else recovering.push(machine);
      });
      // Empty is an answer only when no machine is still sending its rows: a list waiting on one
      // is not "this account has no Sessions", and must not close the conversation on screen.
      return { sessions: sessions,
          at: timestamp ? Math.floor(timestamp / 1000) : 0,
          scan: { emptyAuthoritative: recovering.length === 0, cloud: true,
              recovering: recovering.sort(), failures: failures } };
  },


  sessions(this: CloudClient) { return Promise.resolve(this._sessionResponse(0)); },


  /**
   * Tell the page what the rows are now, after a recovery state changed with no envelope. Only the
   * list handler hears it, and only once an envelope has been opened: a `sessions` event is what
   * `main.js` takes as a decryptable inventory, which a state this page made up is not.
   */
  _announceSessions(this: CloudClient) {
      if (!this.envelopeOpened || !this.handlers || !this.handlers.sessions) return;
      var sessions = this._sessionResponse(this.sessionsAtMs);
      this.handlers.sessions(sessions.sessions, sessions.at, sessions.scan);
  },


  /* ---- Session rows after a (re)connection ------------------------------------------------ */

  /**
   * `features` from an authenticated `cloud_status` or Session inventory. A list replaces what the
   * machine said before — a downgraded build stops listing a word — unless an older envelope of
   * the same sender is replayed after a newer one. Remembered with the descriptor.
   */
  _learnFeatures(this: CloudClient, machine?: any, value?: any, sequence?: any) {
      if (typeof machine !== "string" || !machine) return;
      var seen = this.machineFeatureSequence.get(machine);
      if (Number.isSafeInteger(sequence)) {
          if (Number.isSafeInteger(seen) && sequence < seen) return;
          this.machineFeatureSequence.set(machine, sequence);
      }
      var words = Array.isArray(value) ? value.filter(function (word, index, all) {
          return typeof word === "string" && /^[a-z0-9._-]{1,64}$/.test(word) && all.indexOf(word) === index;
      }).slice(0, 16) : [];
      this.machineFeatures.set(machine, words);
      this._rememberFeatures(machine, words);
      this._recoverSessions(machine);
  },


  /** What `machine` said it answers, from this viewer's memory or, before it has said, the cache. */
  _machineHasFeature(this: CloudClient, machine?: any, word?: any) {
      var lacks = this.machineLacks.get(machine);
      if (lacks && lacks.has(word)) return false;
      var live = this.machineFeatures.get(machine);
      if (live) return live.indexOf(word) >= 0;
      var remembered = this.machineDescriptors.get(machine);
      return !!(remembered && Array.isArray(remembered.features) && remembered.features.indexOf(word) >= 0);
  },


  /**
   * Ask `machine` for its rows unless this client already has. Not for a machine that never said
   * it answers (an older Mac, a Linux executor: the page behaves as it always has), a device that
   * may not publish on `ctl/` at all, or a machine this browser is not paired with.
   */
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
      var self = this;
      var entry = { state: "pending", code: null, attempt: 0, expected: null, timer: null };
      this._setSessionRecovery(machine, entry);
      entry.timer = this.setTimeout(function () {
          entry.timer = null;
          if (self.sessionRecovery.get(machine) !== entry || !self.ready || self.retired) return;
          var orchestrator = !self._holdsOrchestrator(machine);
          if (!orchestrator && self._sessionsHeardWhole(machine)) {
              self._setSessionRecovery(machine, null);
              return;
          }
          self._askSessionSnapshot(machine, 1);
      }, this.sessionSnapshotSettleMs);
  },


  /**
   * Wait, without asking, for `machine`'s refresh pass (`SESSION_REFRESH_WAIT_MS`): pending until
   * this socket has heard the machine's inventory and every row it lists, then over; at `deadline`
   * still pending, failed as `cloud_sessions_incomplete`. A renewal carries the deadline over.
   */
  _awaitSessionRefresh(this: CloudClient, machine?: any, deadline?: any) {
      var self = this;
      var entry = { state: "pending", code: null, attempt: 0, expected: null, timer: null,
          passive: true, deadline: deadline };
      this._setSessionRecovery(machine, entry);
      if (this._sessionsHeardWhole(machine)) {
          this._setSessionRecovery(machine, null);
          return;
      }
      entry.timer = this.setTimeout(function () {
          entry.timer = null;
          if (self.sessionRecovery.get(machine) !== entry) return;
          self._setSessionRecovery(machine, { state: "failed", code: SESSION_ROWS_MISSING, attempt: 0,
              expected: null, timer: null });
      }, Math.max(0, deadline - this.now()));
  },


  /**
   * Takes over the `orch/` descriptors `prior` opened that this client has not. Being held, they
   * are not asked for again (`_holdsOrchestrator`), so the descriptor itself must come too: a
   * renewed client that kept only the mark had no `app`, and the sidebar read "正在讀取機器版本……"
   * from the first viewer-token renewal on (2026-10-16). A newer envelope still replaces it.
   */
  _carryOrchestrators(this: CloudClient, prior?: any) {
      receivedOrchestrators(prior).forEach(function (this: any, machine) {
          this.orchestratorHeld.add(machine);
          if (this.orchestratorReceived.has(machine)) return;
          var snapshot = prior.orchestratorSnapshots && prior.orchestratorSnapshots.get(machine);
          if (!snapshot) return;
          this.orchestratorSnapshots.set(machine, snapshot);
          this.orchestratorReceived.add(machine);
      }, this);
  },


  /** Whether this page holds `machine`'s `orch/` snapshot, from this client or one it resumed from. */
  _holdsOrchestrator(this: CloudClient, machine?: any) {
      var received = this.orchestratorReceived instanceof Set ? this.orchestratorReceived.has(machine)
          : this.orchestratorSnapshots.has(machine); // a client made without the constructor
      return received || this.orchestratorHeld.has(machine);
  },


  /** This socket was sent the machine's inventory and a row or tombstone for every id in it. */
  _sessionsHeardWhole(this: CloudClient, machine?: any) {
      var inventory = this.sessionInventoryByMachine.get(machine);
      if (!inventory || !this.inventoriesHeard.has(machine)) return false;
      return Array.from(inventory.ids).every(function (this: any, key) { return this.sessionKeysHeard.has(key); }, this);
  },


  /**
   * One bounded attempt: the machine sends every row on its own `s/` channel and then answers with
   * the ids it sent. Pending until those rows are all here; a retryable refusal is asked once more;
   * then `failed` with the code, which the list says in words (`view/list.js`).
   */
  _askSessionSnapshot(this: CloudClient, machine?: any, attempt?: any) {
      var self = this;
      var entry = { state: "pending", code: null, attempt: attempt, expected: null, timer: null };
      this._setSessionRecovery(machine, entry);
      var initial = attempt === 1 &&
          this._machineImplements(machine, SESSION_SNAPSHOT_INITIAL_COMMAND) === "yes";
      var command = initial ? SESSION_SNAPSHOT_INITIAL_COMMAND : SESSION_SNAPSHOT_COMMAND;
      var extra = this._holdsOrchestrator(machine) ? {} : { orchestrator: true };
      this._machineRequest(machine, command, extra, "read", this.sessionSnapshotTimeoutMs,
          { probe: false }).then(function (body?: any) {
          if (self.sessionRecovery.get(machine) !== entry) return;
          var ids = body && Array.isArray(body.sessions) ? body.sessions : [];
          entry.expected = ids.filter(function (id?: any) {
              return typeof id === "string" && id && id !== SESSION_INVENTORY_ID;
          }).slice(0, SESSION_INVENTORY_LIMIT).map(function (id?: any) {
              return sessionIdentityKey({ machine: machine, session: id });
          });
          if (!self._missingSessionKeys(entry.expected).length) {
              // A complete empty snapshot is the machine's authenticated
              // receipt that it published no rows. If the relay lost its
              // inventory channel, this answer is enough to finish a new
              // viewer's first list. Do not use it over held rows: without
              // the marker's sequence it cannot order a deletion against
              // a newer row that may already have arrived.
              var emptyReceipt = body && body.complete === true &&
                  Array.isArray(body.sessions) && body.sessions.length === 0 &&
                  !self.sessionInventoryByMachine.has(machine) &&
                  !Array.from(self.sessionSnapshots.values()).some(function (row: any) {
                      return row && row.machine === machine;
                  });
              if (emptyReceipt) {
                  self.sessionInventoryByMachine.set(machine, { sequence: 0, ids: new Set() });
                  self.inventoriesHeard.add(machine);
              }
              self._setSessionRecovery(machine, null);
              if (emptyReceipt) self._emit({ type: "sessions", data: self._sessionResponse(0),
                  identity: { machine: machine, session: SESSION_INVENTORY_ID }, authoritative: true });
              return;
          }
          entry.timer = self.setTimeout(function () {
              entry.timer = null;
              if (self.sessionRecovery.get(machine) !== entry) return;
              self._setSessionRecovery(machine, self._missingSessionKeys(entry.expected).length
                  ? { state: "failed", code: SESSION_ROWS_MISSING, attempt: attempt, expected: null, timer: null }
                  : null);
          }, self.sessionRowsGraceMs);
      }, function (error?: any) {
          if (self.sessionRecovery.get(machine) !== entry) return;
          var failure = asCloudFailure(error);
          // The machine's own word that it does not know this: an older build answering from a
          // cache that said otherwise. `_settleRead` has noted it; the page is as it always was.
          if (failure.code === "unknown_command") {
              self._setSessionRecovery(machine, null);
              return;
          }
          if (failure.retryable && attempt < SESSION_SNAPSHOT_ATTEMPTS) {
              entry.timer = self.setTimeout(function () {
                  entry.timer = null;
                  if (self.sessionRecovery.get(machine) !== entry || !self.ready || self.retired) return;
                  self._askSessionSnapshot(machine, attempt + 1);
              }, self.sessionSnapshotRetryMs);
              return;
          }
          self._setSessionRecovery(machine, { state: "failed", code: failure.code, attempt: attempt,
              expected: null, timer: null });
      });
  },


  _setSessionRecovery(this: CloudClient, machine?: any, entry?: any) {
      var previous = this.sessionRecovery.get(machine);
      if (previous === entry) return;
      if (previous && previous.timer !== null) this.clearTimeout(previous.timer);
      if (entry) this.sessionRecovery.set(machine, entry);
      else this.sessionRecovery.delete(machine);
      this._announceSessions();
  },


  /** Keys neither held as a row nor ended by a tombstone this client has seen. */
  _missingSessionKeys(this: CloudClient, keys?: any) {
      return (keys || []).filter(function (this: any, key?: any) {
          return !this.sessionSnapshots.has(key) && !this.sessionSequenceByKey.has(key);
      }, this);
  },


  /**
   * After a Session envelope: a pending recovery whose answer's rows are all here is over, and so
   * is a failed one once the machine's inventory has every row. Quiet — the caller announces.
   */
  _settleSessionRecovery(this: CloudClient, machine?: any) {
      var entry = this.sessionRecovery.get(machine);
      if (!entry) return;
      if (entry.passive && entry.state === "pending") {
          if (!this._sessionsHeardWhole(machine)) return;
          if (entry.timer !== null) this.clearTimeout(entry.timer);
          this.sessionRecovery.delete(machine);
          return;
      }
      var keys = entry.expected;
      if (entry.state === "failed") {
          var inventory = this.sessionInventoryByMachine.get(machine);
          keys = inventory ? Array.from(inventory.ids) : null;
      }
      if (!keys || this._missingSessionKeys(keys).length) return;
      if (entry.timer !== null) this.clearTimeout(entry.timer);
      this.sessionRecovery.delete(machine);
  },


  /** A renewal's successor takes over what its still-live predecessor knew and heard. */
  _continueFrom(this: CloudClient, prior?: any) {
      prior.sessionSequenceByKey.forEach(function (this: any, sequence?: any, key?: any) {
          var mine = this.sessionSequenceByKey.get(key);
          if (mine !== undefined && sequence <= mine) return;
          var row = prior.sessionSnapshots.get(key);
          if (row) this.sessionSnapshots.set(key, row);
          else this.sessionSnapshots.delete(key);
          this.sessionSequenceByKey.set(key, sequence);
      }, this);
      prior.sessionInventoryByMachine.forEach(function (this: any, inventory?: any, machine?: any) {
          var mine = this.sessionInventoryByMachine.get(machine);
          if (mine && mine.sequence >= inventory.sequence) return;
          this.sessionInventoryByMachine.set(machine, { sequence: inventory.sequence, ids: new Set(inventory.ids) });
      }, this);
      prior.machineFeatureSequence.forEach(function (this: any, sequence?: any, machine?: any) {
          var mine = this.machineFeatureSequence.get(machine);
          if (Number.isSafeInteger(mine) && mine >= sequence) return;
          this.machineFeatureSequence.set(machine, sequence);
          this.machineFeatures.set(machine, (prior.machineFeatures.get(machine) || []).slice());
      }, this);
      // Continuity is proven, so what that socket heard counts as heard here too.
      prior.sessionKeysHeard.forEach(function (this: any, key?: any) { this.sessionKeysHeard.add(key); }, this);
      prior.inventoriesHeard.forEach(function (this: any, machine?: any) { this.inventoriesHeard.add(machine); }, this);
      // What it asked stays asked. An answer still in flight dies with that socket, so that one
      // machine is asked again here; a failure stays said until that machine's rows are whole. A
      // wait for the refresh pass goes on here, with the deadline it had.
      prior.sessionRecoveryAsked.forEach(function (this: any, machine?: any) {
          var entry = prior.sessionRecovery.get(machine);
          if (entry && entry.state === "pending" && !entry.passive) return;
          this.sessionRecoveryAsked.add(machine);
          if (entry && entry.passive && entry.state === "pending") {
              this._awaitSessionRefresh(machine, entry.deadline);
              return;
          }
          if (entry) this.sessionRecovery.set(machine, { state: entry.state, code: entry.code,
              attempt: entry.attempt, expected: null, timer: null });
      }, this);
  },


  /** A client that closed or retired asks nothing more and holds no timer. */
  _endSessionRecovery(this: CloudClient) {
      this.sessionRecovery.forEach(function (this: any, entry?: any) {
          if (entry.timer !== null) this.clearTimeout(entry.timer);
      }, this);
      this.sessionRecovery.clear();
  },


  /**
   * Recover the fleet identity behind the shared UI's row key.
   *
   * The local client quite deliberately accepts a bare session id, and the shared view has
   * always handed that same `s.id` back for transcript, Info, composer and panels.  A Cloud
   * snapshot carries the missing Mac beside the row, so this transport must join the key back
   * to that snapshot before it publishes.  Letting the generic helper supply its local
   * fallback turns a press on `mac-01/session-01` into `ctl/this-mac`; the request is valid,
   * encrypted and addressed to a machine that does not exist on the relay, which is why the
   * visible symptom is an endless skeleton instead of an error.
   *
   * An explicit identity remains the protocol-level escape hatch used by tests and callers
   * that already have the pair.  A duplicate bare id is refused rather than guessed: two Macs
   * with the same terminal id are two sessions, not permission to pick whichever Map visits
   * first.
   */
  _sessionIdentity(this: CloudClient, value?: any) {
      if (!value || (typeof value !== "object" && typeof value !== "string")) {
          throw cloudError("malformed_read", "this request names no session");
      }
      if (typeof value === "object") {
          try { return sessionIdentity(value); }
          catch (error: any) { throw cloudError("malformed_read", error.message); }
      }
      var found: any = [];
      this.sessionSnapshots.forEach(function (row?: any) {
          if (!row || (row.id !== value && row.session !== value)) return;
          var identity = row.identity || { machine: row.machine, session: row.session };
          if (!identity || typeof identity.machine !== "string" ||
              typeof identity.session !== "string") return;
          if (!found.some(function (seen?: any) {
              return seen.machine === identity.machine && seen.session === identity.session;
          })) found.push(identity);
      });
      if (found.length === 1) return sessionIdentity(found[0]);
      if (found.length > 1) {
          throw cloudError("cloud_session_ambiguous",
              "more than one machine published this session id");
      }
      throw cloudError("not_found", "this session is not in the Cloud inventory");
  },


  _knownMachines(this: CloudClient) {
      var found = new Set(this.orchestratorSnapshots.keys());
      this.machineDescriptors.forEach(function (_?: any, machine?: any) { found.add(machine); });
      this.machineObservedAt.forEach(function (_?: any, machine?: any) { found.add(machine); });
      // A viewer may see a machine-scoped route before it can open that machine's descriptor.
      // Devices must keep that opaque route visible as "not paired" instead of making a healthy
      // executor look absent.
      this.unpairedMachines.forEach(function (_?: any, machine?: any) { found.add(machine); });
      this.sessionSnapshots.forEach(function (row?: any) {
          if (row && typeof row.machine === "string" && row.machine) found.add(row.machine);
      });
      return Array.from(found).sort();
  },


  _observeMachine(this: CloudClient, machine?: any, timestamp?: any) {
      if (typeof machine !== "string" || !machine || !Number.isFinite(timestamp) || timestamp <= 0) {
          return;
      }
      var previous = this.machineObservedAt.get(machine);
      if (!Number.isFinite(previous) || timestamp > previous) {
          this.machineObservedAt.set(machine, timestamp);
      }
  },


  /** Display-only descriptors from authenticated encrypted snapshots. Command authority stays
   * the opaque id encoded in the envelope channel. */
  machines(this: CloudClient) {
      var retryAfterMs = this.descriptorStorage && Number.isFinite(this.readyAt)
          ? Math.max(0, this.readyAt + MACHINE_INVENTORY_SYNC_MS - this.viewerEvents.now()) : 0;
      var rows = this._machineRows();
      if (!rows.length && retryAfterMs <= 0) return Promise.reject(cloudError("cloud_read_unavailable",
          "no machine has published an inventory to this account yet"));
      return Promise.resolve({ machines: rows, syncing: retryAfterMs > 0,
          retryAfterMs: retryAfterMs });
  },


  /** The rows `machines()` answers, synchronously, so `voiceHost` reads the same facts Devices draws. */
  _machineRows(this: CloudClient) {
      var now = Date.now();
      var rows = this._knownMachines().map(function (this: any, id?: any) {
          var snapshot = this.orchestratorSnapshots.get(id) || {};
          var remembered = this.machineDescriptors.get(id);
          var descriptor = snapshot.machine && typeof snapshot.machine === "object"
              ? snapshot.machine : remembered && remembered.machine || {};
          var presentation = machinePresentation({ id: id, machineName: descriptor.name,
              machinePlatform: descriptor.platform, cloudProvider: descriptor.provider }, T);
          var snapshotAt = Number.isFinite(snapshot.at) && snapshot.at > 0
              ? snapshot.at * 1000 : null;
          var envelopeAt = this.machineObservedAt.get(id);
          var observedAt = [snapshotAt, envelopeAt].filter(Number.isFinite).reduce(function (latest, at) {
              return latest === null || at > latest ? at : latest;
          }, null);
          var autoSelectable = observedAt !== null &&
              Math.abs(now - observedAt) <= MACHINE_INVENTORY_FRESH_MS;
          var pairing = this.unpairedMachines.has(id) ? "not_paired"
              : this.viewerVerified.has(id) || this.pairingSeen.has(id) ? "paired"
                  : this.pairingLookups.get(id) === false ? "not_paired" : "unknown";
          var sessions = 0;
          this.sessionSnapshots.forEach(function (session?: any) {
              if (session && session.machine === id) sessions += 1;
          });
          return Object.freeze(Object.assign({}, presentation, { observedAt: observedAt,
              freshness: autoSelectable ? "current" : observedAt ? "stale" : "unknown",
              pairing: pairing, sessions: sessions,
              // Being named by an authenticated channel is enough to issue a manual bounded
              // places probe.  It is not enough to silently choose this route for the user.
              selectable: pairing !== "not_paired", autoSelectable: autoSelectable }));
      }, this);
      return rows.map(function (row?: any) {
          var fleet = machinePresentationForFleet(row, rows, T);
          return Object.freeze(Object.assign({}, row, { label: fleet.label }));
      });
  },


  /**
   * Whether `machine` implements the browser command `type`: `"yes"`, `"no"` or `"unknown"`.
   *
   * **The one capability predicate.** Every route in this file that sends a command asks it —
   * the gate in `_read` and `_publishCommand`, the account pickers, the fan-out reads — so
   * "which machine can answer this" has a single answer (`docs/cloud.md`, *Which machine a
   * request goes to*). The evidence, strongest first:
   *
   * - the machine answered `unknown_command` to this word (`machineLacks`): no;
   * - its descriptor advertises `commands`: exactly those, and never required, because the
   *   executors already deployed do not send the list;
   * - its descriptor names a platform that is not a Mac: `linux` implements
   *   `LINUX_BROWSER_COMMANDS`, anything else nothing;
   * - it is evidently a Mac — a `macos`/`darwin` descriptor, or `cloud_status`, which only the Mac
   *   publishes: yes, except a status-gated command before that Mac has shown `cloud_status`;
   * - no descriptor yet: yes for a word every known platform implements (`UNIVERSAL_COMMANDS`),
   *   because whichever platform the machine turns out to be answers it; otherwise unknown.
   *   What unknown may do is the caller's rule. A request that names this machine still goes to
   *   it; a choice among machines takes it only when no machine is evidently a Mac and none is
   *   known to answer (`_machinesFor`).
   *
   * The descriptor stays display metadata, never routing authority: here it is evidence about
   * what a route can answer, and the route is still the authenticated channel.
   */
  _machineImplements(this: CloudClient, machine?: any, type?: any, options?: any) {
      var lacks = !(options && options.learned === false) && this.machineLacks.get(machine);
      if (lacks && lacks.has(type)) return "no";
      var descriptor = this._descriptorFor(machine);
      if (Array.isArray(descriptor.commands)) return descriptor.commands.indexOf(type) >= 0 ? "yes" : "no";
      var platform = descriptorPlatform(descriptor);
      if (platform && platform !== "macos" && platform !== "darwin") {
          return platform === "linux" && LINUX_BROWSER_COMMANDS.indexOf(type) >= 0 ? "yes" : "no";
      }
      if (platform || this.macCapabilities.has(machine)) {
          var gated = !(options && options.statusGate === false) && STATUS_GATED_COMMANDS.indexOf(type) >= 0;
          return gated && !this.macCapabilities.has(machine) ? "no" : "yes";
      }
      return UNIVERSAL_COMMANDS.indexOf(type) >= 0 ? "yes" : "unknown";
  },


  /** A `macos`/`darwin` descriptor, or `cloud_status` from a machine whose descriptor names no other platform. */
  _evidentMac(this: CloudClient, machine?: any) {
      var platform = descriptorPlatform(this._descriptorFor(machine));
      return platform === "macos" || platform === "darwin" || (!platform && this.macCapabilities.has(machine));
  },


  /** The descriptor the live `orch/` snapshot of `machine` carries, else the one remembered. */
  _descriptorFor(this: CloudClient, machine?: any) {
      var snapshot = this.orchestratorSnapshots.get(machine);
      if (snapshot && snapshot.machine && typeof snapshot.machine === "object" && !Array.isArray(snapshot.machine)) {
          return snapshot.machine;
      }
      var remembered = this.machineDescriptors.get(machine);
      return remembered && remembered.machine || {};
  },


  /**
   * The refusal for sending `type` to a machine known not to implement it, or null.
   *
   * Asked before a request that names its machine leaves, so a machine that cannot answer is told
   * nothing and the page is told now rather than after the read timeout. Unknown is not refused
   * here: the request named that machine and no other can serve it. Status gating stays with the
   * callers that already require `cloud_status` (`diagnosticsReport`, `_viewerEventTarget`),
   * because a remembered descriptor can arrive before this page has seen the Mac's digest.
   */
  _unsupportedRefusal(this: CloudClient, machine?: any, type?: any) {
      if (typeof machine !== "string" || !machine) return null;
      if (this._machineImplements(machine, type, { statusGate: false }) !== "no") return null;
      return this._evidentMac(machine)
          ? cloudError("cloud_feature_unavailable", "this machine answered that it does not know " + type)
          : cloudError("cloud_machine_unsupported", "this machine does not implement " + type);
  },


  /**
   * Who a request with no machine may go to for `type`, as `_machineRows` rows.
   *
   * `capable` is every machine this browser is not known to be unpaired with that implements
   * `type`; when there is none and no machine is evidently a Mac, it is the machines whose
   * descriptor has not arrived, which is how a one-Mac account works before its first snapshot.
   * `unconfirmed` is the unknown ones left out because such a machine exists — unknown never
   * authorises sending to a machine that may not answer while one that can does. `unpaired`
   * cannot be sent to from this browser at all; `pairable` is those of them that could provide
   * `type` once paired, by the same rule — so a feature only an unpaired machine could provide is
   * a pairing to make, and an unpaired machine that cannot have it is nothing to report.
   */
  _machinesFor(this: CloudClient, type?: any) {
      var rows = this._machineRows();
      var found: any = { rows: rows, capable: [], unconfirmed: [], unpaired: [], pairable: [], evidentMac: false };
      var unknown: any = [];
      var unpairedUnknown: any = [];
      var evidentUnpaired = false;
      rows.forEach(function (this: any, row?: any) {
          var answer = this._machineImplements(row.id, type);
          var evident = this._evidentMac(row.id);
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
      }, this);
      if (!found.capable.length && !found.evidentMac) found.capable = unknown;
      else found.unconfirmed = unknown;
      if (!found.capable.length && !found.pairable.length && !found.evidentMac && !evidentUnpaired) {
          found.pairable = unpairedUnknown;
      }
      return found;
  },


  /**
   * The one machine an account-level request for `type` goes to: `{ machine, chosen, candidates,
   * error }`, where a refusal still carries `candidates`.
   *
   * The rules `voiceHost` was written with, for every feature: a choice this browser made
   * (`options.choice`) wins while it is still a candidate, however stale — the person picked it;
   * otherwise one candidate is the answer, then — unless `options.strict` — the one candidate with
   * a current inventory. None is `cloud_read_unavailable` before any machine is known,
   * `machine_pairing_required` when this browser is paired with none of them or when the only
   * machines that could provide the feature are ones it is not paired with (`pairable`),
   * `cloud_feature_unavailable` when a Mac is there and has not got the feature, and
   * `cloud_machine_unsupported` when no machine on the account implements it. Two left is
   * `cloud_machine_ambiguous`. `options.unavailable` and `options.ambiguous` rename the last three
   * for a feature with words of its own.
   */
  _resolveMachine(this: CloudClient, type?: any, options?: any) {
      options = options || {};
      var found = this._machinesFor(type);
      var feature = options.feature || type;
      var candidates = Object.freeze(found.capable.map(function (row?: any) { return row.id; }));
      var answer = function (machine?: any, chosen?: any) {
          return { machine: machine, chosen: chosen, candidates: candidates, error: null };
      };
      var refusal = function (code?: any, message?: any) {
          var error: any = cloudError(code, message);
          error.candidates = candidates;
          return { machine: null, chosen: false, candidates: candidates, error: error };
      };
      var choice = options.choice || null;
      if (choice && candidates.indexOf(choice) >= 0) return answer(choice, true);
      if (candidates.length === 1) return answer(candidates[0], false);
      if (!found.rows.length) {
          return refusal("cloud_read_unavailable", "no machine has published an inventory to this account yet");
      }
      if (!candidates.length) {
          var paired = found.rows.length > found.unpaired.length;
          if (!options.unavailable && (!paired || found.pairable.length)) {
              return refusal("machine_pairing_required", MACHINE_PAIRING_REQUIRED_MESSAGE);
          }
          return refusal(options.unavailable || (found.evidentMac ? "cloud_feature_unavailable" : "cloud_machine_unsupported"),
          "no machine on this account that this browser is paired with can answer " + feature);
      }
      if (!options.strict) {
          var current = found.capable.filter(function (row?: any) { return row.freshness === "current"; });
          if (current.length === 1) return answer(current[0].id, false);
      }
      return refusal(options.ambiguous || "cloud_machine_ambiguous",
          feature + " needs one machine, and more than one on this account can answer it");
  },


  /** `_resolveMachine`'s machine, or its refusal thrown; every public caller turns that into a rejection. */
  _accountMachine(this: CloudClient, type?: any, options?: any) {
      var resolved = this._resolveMachine(type, options);
      if (!resolved.machine) throw resolved.error;
      return resolved.machine;
  },


  /**
   * Ask each of `machines` on its own and settle with every outcome, never rejecting. One
   * machine's silence, refusal or failure is its own row: it never discards another machine's
   * answer, and because each ask is bounded by its own read timeout it never delays the others
   * past that bound.
   */
  _askEach(this: CloudClient, machines?: any, ask?: any) {
      return Promise.all(machines.map(function (machine?: any) {
          return Promise.resolve().then(function () { return ask(machine); }).then(function (value) {
              return { machine: machine, value: value, error: null };
          }, function (error) {
              return { machine: machine, value: null, error: asCloudFailure(error) };
          });
      }));
  },


  /**
   * A fan-out read's outcomes, as a page can say them: the answers; `unanswered`, each machine
   * that could have answered and did not, with its typed failure; and `unconfirmed`, the
   * machines not asked because their descriptor has not arrived. A machine that cannot have the
   * feature — known in advance, or answering `unknown_command` — contributes nothing at all.
   */
  _fanOutReport(this: CloudClient, settled?: any, found?: any) {
      var labels = new Map(found.rows.map(function (row?: any) { return [row.id, row.label]; }));
      var report: any = { answered: [], unanswered: [], unconfirmed: found.unconfirmed.map(function (row?: any) { return row.id; }) };
      settled.forEach(function (row?: any) {
          if (!row.error) report.answered.push(row);
          else if (UNSUPPORTED_CODES.indexOf(row.error.code) < 0) {
              report.unanswered.push({ machine: row.machine, label: labels.get(row.machine) || row.machine, error: row.error });
          }
      });
      found.pairable.forEach(function (row?: any) {
          report.unanswered.push({ machine: row.id, label: row.label || row.id, error: cloudError("machine_pairing_required",
              "this browser is not paired with this machine") });
      });
      return report;
  },


  /**
   * Which machine transcribes this browser's dictation. `voice()` sends to it and the Devices
   * page marks it, from this one decision, so the card that says "Voice input" is the machine
   * the recording goes to.
   *
   * Only a Mac runs Whisper: a Linux executor has no `voice` handler, so a recording sent there
   * would wait out `VOICE_TIMEOUT_MS` for nothing. This is `_resolveMachine` for `voice` with the
   * browser's own choice and the two refusals Devices has sentences for. It answers
   * `{ machine, chosen, candidates }`; two left, or none, is a typed refusal that still carries
   * `candidates`, because an ambiguous fleet is exactly when Devices has to offer the choice.
   */
  voiceHost(this: CloudClient) {
      try {
          var host = this._voiceHost();
          if (!host.machine) throw host.error;
          return Promise.resolve({ machine: host.machine, chosen: host.chosen,
              candidates: host.candidates });
      } catch (error: any) { return Promise.reject(error); }
  },


  _voiceHost(this: CloudClient) {
      return this._resolveMachine("voice", { choice: this._voiceHostChoice(), feature: "voice input",
          unavailable: "cloud_voice_host_unavailable", ambiguous: "cloud_voice_host_ambiguous" });
  },
}

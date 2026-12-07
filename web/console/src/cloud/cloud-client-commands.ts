// Promoted from web/console/src/legacy/js/net/cloud-client.js.
import type { CloudClient } from "./cloud-runtime.ts"
import { channelSegment, sealEnvelope, T, classifyViewerError, viewerHealthBegin, VOICE_TIMEOUT_MS, readSubject, missingSubject, AGENT_LIMIT, SHELL_BYTES, requestID, cloudError } from "./cloud-client-shared.ts"

export const cloudClientPart5 = {

  /**
   * A retained `orch/` envelope is a fast first paint, not evidence that the list is current.
   * The visible refresh asks every machine that can have schedules — never a Linux executor —
   * each on its own, and replaces only an answering machine's schedule field, so a reconnect
   * cannot leave a truthful local list hidden behind an old empty relay snapshot and one silent
   * machine cannot hide the others' rows. A machine that could have answered and did not keeps
   * its retained rows and is named in `unanswered`.
   */
  _freshSchedules(this: CloudClient, signal?: any) {
      if (signal?.aborted) return Promise.reject(this._abortedRead());
      if (!this._knownMachines().length) {
          return Promise.reject(cloudError("cloud_read_unavailable",
              "no machine has published an inventory to this account yet"));
      }
      var self = this;
      var found = this._machinesFor("schedules");
      return this._askEach(found.capable.map(function (row?: any) { return row.id; }), function (machine?: any) {
          return self._machineRequest(machine, "schedules", {}, "read", undefined, { signal: signal }).then(function (answer?: any) {
              if (signal?.aborted) throw self._abortedRead();
              var rows = answer && Array.isArray(answer.schedules) ? answer.schedules : [];
              var at = answer && typeof answer.at === "number" ? answer.at : 0;
              var previous = self.orchestratorSnapshots.get(machine) || {};
              self.orchestratorSnapshots.set(machine,
                  Object.assign({}, previous, { schedules: rows, at: at || previous.at || 0 }));
          });
      }).then(function (settled?: any) {
          if (signal?.aborted) throw self._abortedRead();
          var report = self._fanOutReport(settled, found);
          if (!report.answered.length && report.unanswered.length) throw report.unanswered[0].error;
          return self._publishedAnswer("schedules", "schedules", self._orchestratorRows("schedules", "schedules"))
              .then(function (answer?: any) {
                  return Object.assign(answer, { unanswered: report.unanswered, unconfirmed: report.unconfirmed });
              });
      });
  },


  /**
   * The snippets every machine on this account published. A retained snapshot is first paint;
   * `fresh` asks the Mac that owns the open Session, which is what a write completion needs in
   * order not to repaint the row from the snapshot that existed before the write.
   *
   * Same two codes as `schedules()` above, and the same reason for there being two: waiting
   * helps for one of them and cannot help for the other. Neither resolves to an empty list,
   * because "this Mac has no snippets" and "nothing has told us" are opposite facts and the
   * sheet draws a different thing for each.
   *
   * **The sheet's question names one machine.** Given a Session it is that Session's machine
   * that matters — `snippetGroups` keeps only its rows — so only that machine is asked when its
   * retained snapshot lacks the field, and only its snapshot decides "nothing has told us". On
   * 2026-09-15 this asked every machine whose snapshot lacked the field, the enrolled Linux
   * executor among them, which has no snippets and no reply for the word; the sheet waited on it
   * until the read timeout. A Session on a machine that cannot have snippets is refused at once
   * as `cloud_machine_unsupported`. With no Session it is an account-level read over every machine
   * that can have snippets, each on its own, naming the ones that did not answer.
   *
   * **Whole records, unfiltered, tagged with the machine that published them.** There is no
   * `?session=` here: the list rides `orch/<machine>`, which is a machine's inventory rather
   * than an answer to one session's question, so `view/snippets-data.js:snippetGroups` matches
   * `row.project` against the open session's own `cwd` by equality and by nothing else. The
   * resolution rule — registry prefix, worktree folding — stays on the Mac where the registry
   * and the git directory are, so a relay reader sees a smaller list rather than a guessed one.
   *
   * The writing half below uses the same closed command channel as schedules. Every operation
   * is routed by the open Session's machine identity: a snippet UUID or the first machine in a
   * snapshot is not authority to choose which Mac's settings should change.
   */
  snippets(this: CloudClient, value?: any, options?: any) {
      if (this.retired) return this._viaSuccessor(function (next?: any) { return next.snippets(value, options); });
      var fresh = !!(options && options.fresh === true);
      var self = this;
      var retained = function (machine?: any) {
          var snapshot = self.orchestratorSnapshots.get(machine);
          return !!snapshot && Array.isArray(snapshot.snippets);
      };
      if (value !== undefined && value !== null) {
          var machine: any;
          try { machine = this._sessionIdentity(value).machine; }
          catch (error: any) { return Promise.reject(error); }
          var refusal = this._unsupportedRefusal(machine, "snippets");
          if (refusal) return Promise.reject(refusal);
          // A reconnect first receives the relay's retained snapshot. That snapshot can predate
          // the snippets field even when the live Mac supports it, so it is a fast first paint
          // but not proof that the feature is absent: ask this Session's machine.
          var ask = fresh || (!retained(machine) && this.allowWrites);
          return (ask ? this._freshSnippets([machine]) : Promise.resolve([])).then(function (settled?: any) {
              if (settled.length && settled[0].error) throw settled[0].error;
              if (!retained(machine)) {
                  throw self.orchestratorSnapshots.has(machine)
                      ? cloudError("cloud_snippets_unpublished", "this machine does not publish its snippets over the relay")
                      : cloudError("cloud_read_unavailable", "no orchestrator snapshot has arrived from this machine yet");
              }
              var answer = self._orchestratorRows("snippets", "snippets");
              return { snippets: answer.rows, at: answer.at };
          });
      }
      var found = this._machinesFor("snippets");
      var asking = found.capable.map(function (row?: any) { return row.id; }).filter(function (id?: any) {
          return fresh || !retained(id);
      });
      var asked = asking.length && this.allowWrites ? this._freshSnippets(asking) : Promise.resolve([]);
      return asked.then(function (settled?: any) {
          var report = self._fanOutReport(settled, found);
          var answer = self._orchestratorRows("snippets", "snippets");
          if (!answer.published && !answer.incapableOnly && report.unanswered.length) throw report.unanswered[0].error;
          return self._publishedAnswer("snippets", "snippets", answer).then(function (out?: any) {
              return Object.assign(out, { unanswered: report.unanswered, unconfirmed: report.unconfirmed });
          });
      });
  },


  /** Each machine's snippets on its own, stored into its snapshot; settles with every outcome. */
  _freshSnippets(this: CloudClient, machines?: any) {
      var self = this;
      return this._askEach(machines, function (machine?: any) {
          return self._machineRequest(machine, "snippets", {}, "read").then(function (answer?: any) {
              var rows = answer && Array.isArray(answer.snippets) ? answer.snippets : [];
              var at = answer && typeof answer.at === "number" ? answer.at : 0;
              var previous = self.orchestratorSnapshots.get(machine) || {};
              self.orchestratorSnapshots.set(machine,
                  Object.assign({}, previous, { snippets: rows, at: at || previous.at || 0 }));
          });
      });
  },


  /** One closed snippet mutation, addressed to the Mac that published the open Session. */
  _snippetRequest(this: CloudClient, value?: any, type?: any, extra?: any) {
      try {
          return this._machineRequest(this._sessionIdentity(value).machine, type, extra, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  createSnippet(this: CloudClient, snippet?: any, value?: any) {
      return this._snippetRequest(value, "snippet-create", { snippet: snippet });
  },


  updateSnippet(this: CloudClient, id?: any, snippet?: any, value?: any) {
      return this._snippetRequest(value, "snippet-update",
          { id: String(id || ""), snippet: snippet });
  },


  deleteSnippet(this: CloudClient, id?: any, value?: any) {
      return this._snippetRequest(value, "snippet-delete", { id: String(id || "") });
  },


  orderSnippets(this: CloudClient, scope?: any, project?: any, order?: any, value?: any) {
      var ordering: any = { scope: scope, order: order };
      if (project) ordering.project = project;
      return this._snippetRequest(value, "snippet-order", { ordering: ordering });
  },


  send(this: CloudClient, value?: any, text?: any, images?: any) {
      var identity: any;
      try { identity = this._sessionIdentity(value); }
      catch (error: any) { return Promise.reject(error); }
      if (!this.allowWrites) {
          return Promise.reject(cloudError("cloud_read_only", "cloud writes are disabled"));
      }
      var request = requestID();
      return this._read(identity, "send", {
          request: request, text: text || "", images: images || []
      }, "action:" + request).then(function (body?: any) {
          return Object.assign({}, body, {
              optimisticIdentity: identity, optimisticRequest: request
          });
      });
  },


  /**
   * A keypress or menu answer. It has no reply of its own to wait for, so it waits for the
   * relay's word on it instead: `machine_offline` or a `publish_error` rejects at once (B1, B2)
   * rather than resolving as if the key had landed.
   *
   * `request` is added only for a Mac that has shown `cloud_status.v >= 1` (§11.4). An older
   * Mac checks this command's key set exactly and would refuse the extra key, which would make
   * every menu on a new console unpressable against an old app.
   */
  answer(this: CloudClient, value?: any, answer?: any) {
      var identity;
      try { identity = this._sessionIdentity(value); }
      catch (error: any) { return Promise.reject(error); }
      var body = { session: identity.session, answer: String(answer) };
      if (!this.macCapabilities.has(identity.machine)) {
          return this._publishAcknowledged(identity.machine, "answer", body, "ctl");
      }
      var request = requestID();
      // A capable Mac promises an action:<request> result. Keep the relay ack as immediate
      // machine_offline/publish_error evidence, but resolve only from the Mac's result so a
      // preflight refusal can never look like a successfully delivered keypress.
      return this._read(identity, "answer", { request: request, answer: body.answer },
          "action:" + request, undefined, { retireUncertain: true });
  },


  _publishAcknowledged(this: CloudClient, machine?: any, type?: any, body?: any, envelopeClass?: any) {
      if (this.retired) {
          return this._viaSuccessor(function (next?: any) {
              return next._publishAcknowledged(machine, type, body, envelopeClass);
          });
      }
      var self = this;
      // The write's connection-health trace (`viewer-health-hook.js`): issued now, and its
      // relay answer recorded under the same correlation. A write that resolves because the
      // ack timer ran out heard nothing, so it is recorded `pending`, never `ok`.
      var health = viewerHealthBegin("viewer_request_issued", "control");
      var healthSettled = false;
      function healthAnswer(failure?: any, heard?: any) {
          if (healthSettled) return;
          healthSettled = true;
          if (!failure) {
              health.mark("viewer_response_received", "viewer_stage_completed", { outcome: heard ? "ok" : "pending" });
              return;
          }
          var word = classifyViewerError(failure, "read");
          health.mark("viewer_response_received", "viewer_stage_failed",
              { error: word, outcome: word === "timeout" ? "timeout" : "error" });
      }
      return new Promise(function (resolve?: any, reject?: any) {
          var pending: any = { ack: null };
          var envelope: any = null;
          var relayed = false;
          var timer: any = null;
          pending.ack = {
              settle: function (failure?: any) {
                  if (timer !== null) { self.clearTimeout(timer); timer = null; }
                  if (failure) { healthAnswer(failure, false); reject(failure); return; }
                  // The relay can answer inside the same turn the frame was written, before
                  // `_publishCommand` has handed the envelope back; resolve with it once it has.
                  relayed = true;
                  if (envelope) { healthAnswer(null, true); resolve(envelope); }
              }
          };
          self._publishCommand(machine, type, body, envelopeClass, pending).then(function (sealed?: any) {
              envelope = sealed;
              if (relayed) { healthAnswer(null, true); resolve(sealed); return; }
              if (self.pendingBySequence.get(sealed.seq) !== pending.registered) return;   // refused already
              timer = self.setTimeout(function () {
                  timer = null;
                  if (self.pendingBySequence.get(sealed.seq) !== pending.registered) return;
                  self.pendingBySequence.delete(sealed.seq);
                  healthAnswer(null, false);
                  resolve(sealed);
              }, self.ackTimeoutMs);
          }, function (error?: any) { healthAnswer(error, false); reject(error); });
      });
  },


  key(this: CloudClient, value?: any, answer?: any) { return this.answer(value, answer); },


  /**
   * A push subscription belongs to one Mac's keys, so every push call picks that Mac strictly:
   * the one machine on the account that takes push commands — a Linux executor does not — or a
   * typed refusal. Not the freshest of two: the key, the subscription and its removal must all
   * reach the same Mac, and freshness can change between them. A test for a Session goes to the
   * machine that published that Session.
   */
  _pushMachine(this: CloudClient, type?: any) {
      return this._accountMachine(type, { strict: true, feature: "notifications" });
  },


  pushKey(this: CloudClient) {
      try {
          return this._machineRequest(this._pushMachine("push-key"), "push-key", {}, "read");
      } catch (error: any) { return Promise.reject(error); }
  },


  pushSubscribe(this: CloudClient, subscription?: any) {
      try {
          return this._machineRequest(this._pushMachine("push-subscribe"), "push-subscribe",
              { subscription: subscription }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  pushUnsubscribe(this: CloudClient, id?: any) {
      try {
          return this._machineRequest(this._pushMachine("push-unsubscribe"), "push-unsubscribe",
              { id: String(id || "") }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  pushTest(this: CloudClient, value?: any) {
      try {
          var identity = value ? this._sessionIdentity(value) : null;
          // Settings passes whatever Session the list points at. One on a machine that has no
          // push at all — a Linux executor's — cannot be a notification's destination, so the test
          // is the account's: the push Mac, with no Session to tap back to.
          if (identity && this._machineImplements(identity.machine, "push-test") === "no") identity = null;
          var machine = identity ? identity.machine : this._pushMachine("push-test");
          return this._machineRequest(machine, "push-test",
              { target: identity ? identity.session : "" }, "action");
      } catch (error: any) { return Promise.reject(error); }
  },


  /** Dictation goes to the one Mac `voiceHost` names, never to a Linux executor. */
  voice(this: CloudClient, audio?: any, rate?: any) {
      try {
          var host = this._voiceHost();
          if (!host.machine) throw host.error;
          return this._machineRequest(host.machine, "voice",
              { audio: audio, rate: rate }, "action", VOICE_TIMEOUT_MS);
      } catch (error: any) { return Promise.reject(error); }
  },


  /**
   * Naming a session is a local operation on the Mac that owns it, and the cloud protocol has
   * no envelope class for it — a session title is written into that Mac's config and read back
   * by its own panel, which is not something a relay can carry today.
   *
   * The sentence comes from the string table rather than being written here, because it is
   * shown to a person: `info.js` puts `error.message` straight on the card, so an English
   * literal at this line is an English sentence on a page in thirteen other languages, and it
   * is exactly the kind of literal `tools/check-web-strings.py` exists to keep out.
   */
  title(this: CloudClient, value?: any) {
      try { this._sessionIdentity(value); }
      catch (error: any) { return Promise.reject(error); }
      return Promise.reject(cloudError("unsupported", T.webInfoTitleCloud));
  },


  /**
   * One background agent's conversation.
   *
   * The first of the four that used to be a crash — `session/agent.js` calls `api.agent(…)`
   * unguarded, so on this path it threw `api.agent is not a function` at whoever pressed the
   * button — then a typed `cloud_read_unavailable`, and now a read like the rest. It answers
   * the same `{agent, entries, signature}` the direct route answers, so nothing above this line
   * needs a cloud branch: the panel's signature bargain, which is what stops a refetch from
   * throwing a reader's scroll position away, works here because it is the Mac's own signature.
   *
   * **The id travels into the answer's name.** A session has many agents and one answer
   * channel, so `agent:<id>` is what a waiter waits on; see `CloudHeadlessRead.name`.
   */
  agent(this: CloudClient, value?: any, agentId?: any, signal?: any) {
      var agent = readSubject(agentId);
      if (!agent) return Promise.reject(missingSubject("agent"));
      return this._read(value, "agent", { agent: agent, limit: AGENT_LIMIT },
                        "agent:" + agent, undefined, { signal: signal });
  },


  /** One background command's output — text and `ended`, because a command has no turns. */
  shell(this: CloudClient, value?: any, shellId?: any) {
      var shell = readSubject(shellId);
      if (!shell) return Promise.reject(missingSubject("shell"));
      return this._read(value, "shell", { shell: shell, bytes: SHELL_BYTES },
                        "shell:" + shell);
  },


  /** The commands this session's assistant can be offered in the composer. Metadata only. */
  skills(this: CloudClient, value?: any) { return this._read(value, "skills", {}, "skills"); },


  /**
   * The Git panel.
   *
   * The one of the four the person uses most, and the one whose call site already branches on
   * a typed code: `git-panel.js` shows a different sentence for `not_a_repo` than for anything
   * else. That code arrives here as the Mac's own word, forwarded by the bridge rather than
   * translated, which is the whole reason a refusal crosses as `error` and not as an empty
   * body — so the panel that could say "this session is not inside a Git repository" over the
   * tunnel can say it over the relay too, in the same branch.
   */
  git(this: CloudClient, value?: any) { return this._read(value, "git", {}, "git"); },


  dispatch(this: CloudClient, machine?: any, task?: any) {
      if (machine && typeof machine === "object") {
          task = task || machine.task;
          machine = machine.machine;
      }
      if (typeof machine !== "string" || !machine) {
          return Promise.reject(cloudError("malformed_command", "dispatch needs a machine"));
      }
      if (this.retired) return this._viaSuccessor(function (next?: any) { return next.dispatch(machine, task); });
      return this._publishCommand(machine, "dispatch", { task: task }, "dispatch");
  },


  /**
   * Seal and write one command. `pending`, when given, is registered under the sequence before
   * the frame is written, so the relay's `ack` or `publish_error` — and a Mac notice — can find
   * the request it is about however soon it arrives.
   */
  async _publishCommand(this: CloudClient, machine?: any, type?: any, body?: any, envelopeClass?: any, pending?: any) {
      if (!this.allowWrites) throw cloudError("cloud_read_only", "cloud writes are disabled");
      var unsupported = this._unsupportedRefusal(machine, type);
      if (unsupported) throw unsupported;
      var offline = this._offlineRefusal(machine);
      if (offline) throw offline;
      if (!this.ready) throw this.closedFailure || cloudError("offline", "the cloud connection is not ready");
      if (!this.devicePrivateKey || !this.deviceID) throw cloudError("missing_device_key", "the viewer device key is unavailable");
      if (this.viewerRekey && this.viewerRekey.isPending(machine)) {
          throw cloudError("cloud_reconnecting", "the machine content key is being refreshed");
      }
      var sequence = await this.nextSequence(this.deviceID);
      if (!Number.isSafeInteger(sequence) || sequence < 0) {
          throw cloudError("bad_sequence", "nextSequence() did not return a non-negative safe integer");
      }
      var machinePairing = await this._outboundMachinePairing(machine);
      if (this.viewerRekey && this.viewerRekey.isPending(machine)) {
          throw cloudError("cloud_reconnecting", "the machine content key is being refreshed");
      }
      var envelope = await sealEnvelope({
          ch: "ctl/" + channelSegment(machine),
          seq: sequence,
          ts: Date.now(),
          class: envelopeClass,
          key_id: machinePairing.keyID,
          sender: this.deviceID
      }, JSON.stringify(Object.assign({ type: type }, body)),
      machinePairing.masterKey, this.devicePrivateKey);
      var ref = { sender: this.deviceID, seq: sequence,
          request: body && typeof body.request === "string" ? body.request : null };
      if (pending) {
          if (pending.waiters) {
              if (this.readWaiters.get(pending.key) !== pending.waiters) {
                  throw cloudError("cloud_read_settled", "the read settled before it was sent");
              }
              pending.waiters.ref = ref;
          }
          pending.registered = { ref: ref, machine: machine,
              key: pending.key || null, ack: pending.ack || null, observeBotRead: pending.waiters?.observeBotRead };
          this.pendingBySequence.set(sequence, pending.registered);
      }
      pending?.waiters?.observeBotRead?.("sealed", undefined, sequence);
      this.trail.sealed({ sender: ref.sender, seq: sequence, request: ref.request, type: type,
          machine: machine });
      try {
          this._send({ type: "publish", envelope: envelope });
          pending?.waiters?.observeBotRead?.("sent");
      } catch (error: any) {
          this.pendingBySequence.delete(sequence);
          if (pending && pending.waiters) pending.waiters.ref = null;
          throw this.closedFailure || error;
      }
      return envelope;
  },


  _send(this: CloudClient, frame?: any) {
      if (!this.socket || this.socket.readyState !== 1) {
          throw this.closedFailure || cloudError("offline", "the cloud socket is not open");
      }
      this.socket.send(JSON.stringify(frame));
  },
}

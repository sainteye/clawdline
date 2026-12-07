import type { CloudClient } from "./cloud-runtime.ts"
import { channelSegment, sealEnvelope, T, classifyViewerError, viewerHealthBegin, VOICE_TIMEOUT_MS, readSubject, missingSubject, AGENT_LIMIT, SHELL_BYTES, requestID, cloudError } from "./cloud-client-shared.ts"

import type { CloudEnvelope } from "./crypto.ts"
import type { PublishPendingContext } from "./refusal-client.d.ts"
import { sendWirePublish } from "./cloud-wire-shared.ts"

function readOrchestratorField(client: CloudClient, field: "schedules" | "snippets", machines: string[], signal?: AbortSignal) {
    return client._askEach(machines, (machine: string) => {
        const pending = field === "schedules"
            ? client._machineRequest(machine, field, {}, "read", undefined, { signal })
            : client._machineRequest(machine, field, {}, "read")
        return pending.then((answer: any) => {
            if (signal?.aborted) throw client._abortedRead()
            const previous = client.orchestratorSnapshots.get(machine) || {}
            const rows = Array.isArray(answer?.[field]) ? answer[field] : []
            const at = typeof answer?.at === "number" ? answer.at : 0
            client.orchestratorSnapshots.set(machine, { ...previous, [field]: rows, at: at || previous.at || 0 })
        })
    })
}

export const cloudClientPart5 = {
  // Silent machines keep their retained rows and appear in unanswered.
  async _freshSchedules(this: CloudClient, signal?: any) {
      if (signal?.aborted) throw this._abortedRead();
      if (!this._knownMachines().length) throw cloudError("cloud_read_unavailable",
          "no machine has published an inventory to this account yet");
      const found = this._machinesFor("schedules");
      const settled = await readOrchestratorField(this, "schedules", found.capable.map((row: { id: string }) => row.id), signal);
      if (signal?.aborted) throw this._abortedRead();
      const { answered, unanswered, unconfirmed } = this._fanOutReport(settled, found);
      if (!answered.length && unanswered.length) throw unanswered[0].error;
      const answer = await this._publishedAnswer("schedules", "schedules", this._orchestratorRows("schedules", "schedules"));
      return Object.assign(answer, { unanswered, unconfirmed });
  },

  // Read from the Session's machine when named; otherwise refresh account inventory.
  async snippets(this: CloudClient, value?: any, options?: any) {
      if (this.retired) return this._viaSuccessor((next?: any) => next.snippets(value, options));
      const fresh = options?.fresh === true;
      const retained = (machine: string) => Array.isArray(this.orchestratorSnapshots.get(machine)?.snippets);
      if (value != null) {
          const { machine } = this._sessionIdentity(value);
          const refusal = this._unsupportedRefusal(machine, "snippets");
          if (refusal) throw refusal;
          if (fresh || (!retained(machine) && this.allowWrites)) {
              const [result] = await this._freshSnippets([machine]);
              if (result?.error) throw result.error;
          }
          if (!retained(machine)) {
              throw this.orchestratorSnapshots.has(machine)
                  ? cloudError("cloud_snippets_unpublished", "this machine does not publish its snippets over the relay")
                  : cloudError("cloud_read_unavailable", "no orchestrator snapshot has arrived from this machine yet");
          }
          const { rows, at } = this._orchestratorRows("snippets", "snippets");
          return { snippets: rows, at };
      }
      const found = this._machinesFor("snippets");
      const asking = found.capable.map((row: { id: string }) => row.id).filter((id: string) => fresh || !retained(id));
      const settled = asking.length && this.allowWrites ? await this._freshSnippets(asking) : [];
      const { unanswered, unconfirmed } = this._fanOutReport(settled, found);
      const answer = this._orchestratorRows("snippets", "snippets");
      if (!answer.published && !answer.incapableOnly && unanswered.length) throw unanswered[0].error;
      const out = await this._publishedAnswer("snippets", "snippets", answer);
      return Object.assign(out, { unanswered, unconfirmed });
  },

  _freshSnippets(this: CloudClient, machines?: any) { return readOrchestratorField(this, "snippets", machines) },

  async _snippetRequest(this: CloudClient, value?: any, type?: any, extra?: any) {
      return this._machineRequest(this._sessionIdentity(value).machine, type, extra, "action");
  },

  createSnippet(this: CloudClient, snippet?: any, value?: any) {
      return this._snippetRequest(value, "snippet-create", { snippet });
  },
  updateSnippet(this: CloudClient, id?: any, snippet?: any, value?: any) {
      return this._snippetRequest(value, "snippet-update",
          { id: String(id || ""), snippet });
  },
  deleteSnippet(this: CloudClient, id?: any, value?: any) {
      return this._snippetRequest(value, "snippet-delete", { id: String(id || "") });
  },
  orderSnippets(this: CloudClient, scope?: any, project?: any, order?: any, value?: any) {
      const ordering: any = { scope, order };
      if (project) ordering.project = project;
      return this._snippetRequest(value, "snippet-order", { ordering });
  },

  async send(this: CloudClient, value?: any, text?: any, images?: any) {
      const identity = this._sessionIdentity(value);
      if (!this.allowWrites) throw cloudError("cloud_read_only", "cloud writes are disabled");
      const request = requestID();
      const body = await this._read(identity, "send", { request, text: text || "", images: images || [] }, "action:" + request);
      return Object.assign({}, body, { optimisticIdentity: identity, optimisticRequest: request });
  },

  // Legacy machines accept only session and answer, so completion uses the relay ACK; capable machines return
  // an action receipt.
  async answer(this: CloudClient, value?: any, answer?: any) {
      const identity = this._sessionIdentity(value);
      const body = { session: identity.session, answer: String(answer) };
      if (!this.macCapabilities.has(identity.machine)) {
          return this._publishAcknowledged(identity.machine, "answer", body, "ctl");
      }
      const request = requestID();
      return this._read(identity, "answer", { request, answer: body.answer },
          "action:" + request, undefined, { retireUncertain: true });
  },

  _publishAcknowledged(this: CloudClient, machine?: any, type?: any, body?: any, envelopeClass?: any) {
      if (this.retired) {
          return this._viaSuccessor((next?: any) => next._publishAcknowledged(machine, type, body, envelopeClass));
      }
      const health = viewerHealthBegin("viewer_request_issued", "control");
      return new Promise((resolve, reject) => {
          let envelope: CloudEnvelope | null = null;
          let relayed = false;
          let finished = false;
          let timer: ReturnType<typeof setTimeout> | null = null;
          const finish = (outcome: "ok" | "pending" | "refused", error?: unknown) => {
              if (finished) return;
              finished = true;
              if (timer !== null) this.clearTimeout(timer);
              if (error) {
                  const word = classifyViewerError(error, "read");
                  health.mark("viewer_response_received", "viewer_stage_failed", {
                      error: word, outcome: word === "timeout" ? "timeout" : "error",
                  });
              } else health.mark("viewer_response_received", "viewer_stage_completed", {
                  outcome: outcome === "ok" ? "ok" : "pending",
              });
              if (outcome === "refused") reject(error); else resolve(envelope);
          };
          const pending: PublishPendingContext = { ack: { settle(error: unknown) {
              if (error) { finish("refused", error); return; }
              // The relay can acknowledge synchronously during send.
              relayed = true;
              if (envelope) finish("ok");
          } } };
          void this._publishCommand(machine, type, body, envelopeClass, pending).then((sealed) => {
              envelope = sealed;
              if (relayed) { finish("ok"); return; }
              if (this.pendingBySequence.get(sealed.seq) !== pending.registered) return;
              timer = this.setTimeout(() => {
                  if (this.pendingBySequence.get(sealed.seq) !== pending.registered) return;
                  this.pendingBySequence.delete(sealed.seq);
                  timer = null;
                  finish("pending");
              }, this.ackTimeoutMs);
          }, (error) => finish("refused", error));
      });
  },

  key(this: CloudClient, value?: any, answer?: any) { return this.answer(value, answer); },

  // The key, subscribe and unsubscribe commands must resolve to the same unique capable machine.
  _pushMachine(this: CloudClient, type?: any) {
      return this._accountMachine(type, { strict: true, feature: "notifications" });
  },

  async _pushRequest(this: CloudClient, word: "push-key" | "push-subscribe" | "push-unsubscribe", fields: Record<string, unknown>) {
      return this._machineRequest(this._pushMachine(word), word, fields, word === "push-key" ? "read" : "action")
  },

  pushKey(this: CloudClient) { return this._pushRequest("push-key", {}) },
  pushSubscribe(this: CloudClient, subscription?: any) { return this._pushRequest("push-subscribe", { subscription }) },
  async pushUnsubscribe(this: CloudClient, id?: any) {
      return this._pushRequest("push-unsubscribe", { id: String(id || "") })
  },

  async pushTest(this: CloudClient, value?: any) {
      let identity = value ? this._sessionIdentity(value) : null;
      // A Session on a host without push falls back to an account test without a Session destination.
      if (identity && this._machineImplements(identity.machine, "push-test") === "no") identity = null;
      const machine = identity ? identity.machine : this._pushMachine("push-test");
      return this._machineRequest(machine, "push-test",
          { target: identity ? identity.session : "" }, "action");
  },

  /** Dictation goes to the one Mac `voiceHost` names, never to a Linux executor. */
  async voice(this: CloudClient, audio?: any, rate?: any) {
      const host = this._voiceHost();
      if (!host.machine) throw host.error;
      return this._machineRequest(host.machine, "voice",
          { audio, rate }, "action", VOICE_TIMEOUT_MS);
  },

  async title(this: CloudClient, value?: any) {
      this._sessionIdentity(value);
      throw cloudError("unsupported", T.webInfoTitleCloud);
  },

  // The shared reply channel correlates an agent read by its id.
  async agent(this: CloudClient, value?: any, agentId?: any, signal?: any) {
      const agent = readSubject(agentId);
      if (!agent) throw missingSubject("agent");
      return this._read(value, "agent", { agent, limit: AGENT_LIMIT },
                        "agent:" + agent, undefined, { signal });
  },

  /** One background command's output — text and `ended`, because a command has no turns. */
  async shell(this: CloudClient, value?: any, shellId?: any) {
      const shell = readSubject(shellId);
      if (!shell) throw missingSubject("shell");
      return this._read(value, "shell", { shell, bytes: SHELL_BYTES },
                        "shell:" + shell);
  },

  /** The commands this session's assistant can be offered in the composer. Metadata only. */
  skills(this: CloudClient, value?: any) { return this._read(value, "skills", {}, "skills"); },
  git(this: CloudClient, value?: any) { return this._read(value, "git", {}, "git"); },

  async dispatch(this: CloudClient, machine?: any, task?: any) {
      if (machine && typeof machine === "object") {
          task = task || machine.task;
          machine = machine.machine;
      }
      if (typeof machine !== "string" || !machine) {
          throw cloudError("malformed_command", "dispatch needs a machine");
      }
      if (this.retired) return this._viaSuccessor((next?: any) => next.dispatch(machine, task));
      return this._publishCommand(machine, "dispatch", { task }, "dispatch");
  },

  // A rekey blocks command sealing until the machine's new pairing is available.
  async _publishCommand(this: CloudClient, machine?: any, type?: any, body?: any, envelopeClass?: any, pending?: any) {
      if (!this.allowWrites) throw cloudError("cloud_read_only", "cloud writes are disabled");
      const unsupported = this._unsupportedRefusal(machine, type);
      if (unsupported) throw unsupported;
      const offline = this._offlineRefusal(machine);
      if (offline) throw offline;
      if (!this.ready) throw this.closedFailure || cloudError("offline", "the cloud connection is not ready");
      if (!this.devicePrivateKey || !this.deviceID) throw cloudError("missing_device_key", "the viewer device key is unavailable");
      if (this.viewerRekey && this.viewerRekey.isPending(machine)) {
          throw cloudError("cloud_reconnecting", "the machine content key is being refreshed");
      }
      const sequence = await this.nextSequence(this.deviceID);
      if (!Number.isSafeInteger(sequence) || sequence < 0) {
          throw cloudError("bad_sequence", "nextSequence() did not return a non-negative safe integer");
      }
      const machinePairing = await this._outboundMachinePairing(machine);
      if (this.viewerRekey && this.viewerRekey.isPending(machine)) {
          throw cloudError("cloud_reconnecting", "the machine content key is being refreshed");
      }
      const envelope = await sealEnvelope({
          ch: "ctl/" + channelSegment(machine),
          seq: sequence,
          ts: Date.now(),
          class: envelopeClass,
          key_id: machinePairing.keyID,
          sender: this.deviceID
      }, JSON.stringify(Object.assign({ type }, body)),
      machinePairing.masterKey, this.devicePrivateKey);
      return sendWirePublish(this, {
          envelope, machine, request: body?.request, pending, refuse: cloudError,
          onSealed: (ref) => this.trail.sealed({ ...ref, type, machine }),
      });
  },

  _send(this: CloudClient, frame?: any) {
      if (!this.socket || this.socket.readyState !== 1) {
          throw this.closedFailure || cloudError("offline", "the cloud socket is not open");
      }
      this.socket.send(JSON.stringify(frame));
  },
}

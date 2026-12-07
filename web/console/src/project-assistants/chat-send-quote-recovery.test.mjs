// Regression tests for restoring an unsent draft's quote after a provably-not-sent refusal.
import assert from "node:assert/strict"
import { createRequire } from "node:module"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"

const { outputFiles } = await build({
  stdin: {
    contents: [
      'export { sendMessage } from "./chat-send"',
      'export { ChatSendStore, ChatSessionStore } from "./chat-session-store"',
      'export { createViewState } from "./view-state"',
      'export { ChatObservation } from "./chat-observation"',
      'export { failure, notSent } from "./client"',
    ].join("\n"),
    resolveDir: fileURLToPath(new URL(".", import.meta.url)),
    loader: "ts",
  },
  bundle: true,
  platform: "node",
  format: "cjs",
  packages: "external",
  write: false,
  jsx: "automatic",
  loader: { ".css": "empty" },
  plugins: [{
    name: "stub-ui-hooks",
    setup(b) {
      b.onResolve({ filter: /^\.\/(LeadSetup|useHandoffCard|BotCall|ArtifactWorkspace|chat-permission-answer|chat-outcome|chat-reader|send-attachments|inputs)$/ }, (args) => ({
        path: args.path,
        namespace: "stub",
      }))
      b.onLoad({ filter: /.*/, namespace: "stub" }, () => ({
        contents: [
          "export const useLeadSetup = () => ({ blocked: false })",
          "export const useHandoffCard = () => ({})",
          "export const useBotCall = () => ({ call: { active: false } })",
          "export const withPermissionRecovery = (x) => x",
          "export const chatPreflightPageRows = 10",
          "export const uploadInputs = async () => []",
          "export const clearSendAttachments = async () => {}",
          "export const loadSendAttachments = async () => null",
          "export const saveSendAttachments = async () => {}",
        ].join("\n"),
        loader: "js",
      }))
    },
  }],
})

globalThis.document ??= { visibilityState: "visible", addEventListener() {}, removeEventListener() {}, getElementById: () => null, querySelector: () => null, querySelectorAll: () => [] }
globalThis.location ??= { href: "http://localhost/", search: "", origin: "http://localhost", pathname: "/", protocol: "http:" }
globalThis.window ??= { addEventListener() {}, removeEventListener() {}, matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }), location: globalThis.location }
const compiled = { exports: {} }
new Function("require", "module", "exports", outputFiles[0].text)(
  createRequire(import.meta.url),
  compiled,
  compiled.exports,
)
const { sendMessage, ChatSendStore, ChatSessionStore, createViewState, ChatObservation, failure, notSent } = compiled.exports

function makeHarness(sendImpl) {
  const key = { machine_id: "m1", bot_id: "b1" }
  const project = { kind: "personal", canonical_id: "p1", machine_id: "m1", project_id: "p1" }
  const scope = { key, project, conversation_id: "c1" }
  const fence = { ...scope, binding_id: "bind-1", generation: 1 }
  const draftKey = "acct:m1:b1"
  const recoveryKey = "rec:m1:b1"
  const pausedKey = "paused:m1:b1"
  const view = createViewState()
  view.stage(draftKey, "follow up")
  view.quotes.set(draftKey, "msg-1")

  const session = new ChatSessionStore(false)
  session.headRef.current = {
    key,
    project,
    current_fence: fence,
    bot_version: 1,
    memory_revision: 1,
    event_frontier: 5,
    pending_permission_count: 0,
    queued_turn_count: 0,
    unknown_turn_count: 0,
    trace_category_count: 0,
    conversation: { key, id: "c1", binding_id: "bind-1", generation: 1, version: 1, memory_revision: 1, active_turn_id: "", last_message_seq: 5 },
  }
  const sendState = new ChatSendStore({
    text: "follow up",
    quote: "msg-1",
    busy: false,
    sending: null,
    receipt: null,
    unknown: false,
    recoveringID: "",
    paused: false,
  })

  const source = {
    machineID: "m1",
    authorizationRevision: 1,
    send: sendImpl,
  }
  const attachments = {
    files: [],
    filesLost: false,
    imageReads: { current: 0 },
    images: [],
    missingFiles: 0,
    missingPictures: 0,
    recovering: undefined,
    rememberFiles: () => {},
    setFiles: () => {},
    setImages: () => {},
    setRecovery: () => {},
    setUploading: () => {},
    skipMissing: false,
    uploadControl: { current: null },
  }
  const ctx = {
    assetKey: (id) => `asset:${id}`,
    attachments,
    attachmentsFor: (held) => `asset:${held.intent.command.idempotency_key}`,
    call: { active: false },
    canTryText: true,
    changeText: (value) => { view.stage(draftKey, value); sendState.setText(value) },
    current: () => [source],
    draftKey,
    editingHandoff: false,
    enabled: true,
    fail: () => {},
    fence: () => fence,
    flush: () => {},
    followingRef: { current: true },
    handoff: { card: undefined, error: "", mutating: () => false, conflict: () => {} },
    key,
    leadSetup: { blocked: false },
    legacyBlocked: () => false,
    messages: [],
    mutate: async () => {},
    observation: new ChatObservation(),
    pausedKey,
    pendingRows: [],
    read: async () => { throw new Error("unexpected read") },
    reads: { current: new Set() },
    recoveryKey,
    refresh: async () => {},
    request: () => ({}),
    scope,
    scroll: { current: null },
    sendAuthorityLost: false,
    sendState,
    session,
    setFollowing: () => {},
    source,
    thread: undefined,
    uncertain: () => false,
    valid: () => true,
    view,
    w: {},
  }
  return { ctx, sendState, view, draftKey }
}

test("sendMessage restores the original quote when a send is provably not sent", async () => {
  let sentQuote = ""
  const { ctx, sendState, view, draftKey } = makeHarness(async (intent) => {
    sentQuote = intent.quote_message_id
    throw notSent(failure("pa_offline"))
  })

  const result = await sendMessage(ctx)
  assert.equal(result.state, "refused")
  assert.equal(sentQuote, "msg-1")
  assert.equal(sendState.get().text, "follow up")
  assert.equal(sendState.get().quote, "msg-1")
  assert.equal(view.quotes.get(draftKey), "msg-1")
})

test("sendMessage keeps a newly chosen quote if the user picked one while send was in flight", async () => {
  const { ctx, sendState, view, draftKey } = makeHarness(async () => {
    view.quotes.set(draftKey, "msg-2")
    sendState.setQuote("msg-2")
    throw notSent(failure("pa_offline"))
  })

  const result = await sendMessage(ctx)
  assert.equal(result.state, "refused")
  assert.equal(sendState.get().text, "follow up")
  assert.equal(sendState.get().quote, "msg-2")
  assert.equal(view.quotes.get(draftKey), "msg-2")
})

test("sendMessage clears selected files on submission and restores them on provably not sent", async () => {
  const sampleFile = { id: "up-1", file: { name: "spec.pdf", size: 12, type: "application/pdf" } }
  let currentFiles = [sampleFile]
  const applyFiles = (update) => {
    currentFiles = typeof update === "function" ? update(currentFiles) : update
  }

  // 1. Successful submission clears composer files so the next message does not re-attach them.
  const ok = makeHarness(async (intent) => ({
    contract_version: "project-assistants.v1",
    receipt: {
      id: "rcpt-1",
      event_seq: 1,
      resource_id: "turn-1",
      state: "accepted",
      command: { ...intent.command, content_hash: "h1" },
    },
  }))
  ok.ctx.attachments.files = currentFiles
  ok.ctx.attachments.setFiles = applyFiles
  ok.ctx.canTryText = true
  const okResult = await sendMessage(ok.ctx)
  assert.equal(okResult.state, "accepted")
  assert.deepEqual(currentFiles, [])

  // 2. Provably not_sent failure restores the selected files back into the composer.
  currentFiles = [sampleFile]
  const fail = makeHarness(async () => {
    throw notSent(failure("pa_offline"))
  })
  fail.ctx.attachments.files = currentFiles
  fail.ctx.attachments.setFiles = applyFiles
  fail.ctx.canTryText = true
  const failResult = await sendMessage(fail.ctx)
  assert.equal(failResult.state, "refused")
  assert.deepEqual(currentFiles, [sampleFile])
})

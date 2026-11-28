// The console's same-origin daemon, answered from the relay instead.
//
// Everything in this console reads one daemon on its own origin: `client.ts`
// is a `ClawdlineClient` with no base URL, and the fleet list follows
// `/v1/events`. `@clawdline/core` already says what a host must supply for that
// to work — `fetch`, and a stream transport — so that is the whole seam: this
// file is a `fetch` that answers the console's reads out of the copied
// `CloudClient` (`legacy/js/net/cloud-client.js`), and a `StreamTransport` that
// turns its events into the `sessions` frames `FleetStore` already takes.
// Nothing above it knows which one it is talking to.
//
// It reads one machine. The console's list is one machine's by construction
// (`legacy/bridge.ts` `publish`), and the relay carries every machine on the
// account, so the machine is chosen before the console is drawn and this
// answers for that one only.
//
// The writes — sending, answering, starting, ending, dictating — are
// `relay-writer.ts`, handed in with `carryWrites`; this file routes the
// console's requests to it and keeps what a write means for the reads after it
// (`wrote`).
//
// It does not import the copied modules: the client is handed in, typed by the
// little of it this file reads, so the rules here run under `node --test`
// without a page (`relay-reader.test.ts`).
import type { CarriedWord, CarryTable } from "./carry.js"
// @ts-expect-error -- Node loads the source extension in focused behavior tests.
import { readPersonaDisplay } from "./persona-cache.ts"
// @ts-expect-error -- Node loads the source extension in focused behavior tests.
import { usageOverviewQuery } from "./carry.ts"
// @ts-expect-error -- Node loads the source extension in focused behavior tests.
import { isUnopenedRead, unopenedMachine } from "./unopened-read.ts"
import type { Health, SessionRow, SessionsSnapshot, TaskList, TaskRow, TranscriptPage } from "@clawdline/contract"
import type { StreamHandle, StreamHandlers, StreamTransport } from "@clawdline/core"
import type { CloudWriteClient, WriteHost, WriteRoute } from "./relay-writer.js"
import type { MachineListPresentation, MachineSessionProjection, SessionDestination, SessionListPresentation } from "./all-machine-sessions.js"
import { authenticatedRefusalKey } from "./refusal-client.js"
// @ts-expect-error -- Node loads the source extension in focused behavior tests.
import { MAX_SQUAD_EVENT_CONVERSATIONS, MAX_SQUAD_SNAPSHOT_CONVERSATIONS, squadEventIDValid } from "../session/skill-event-bounds.ts"
import { SESSION_INVENTORY_ID, channelSegment } from "../legacy/js/net/client.js"

/** One machine and one of its sessions, as the relay's channels name them. */
export interface CloudIdentity {
  machine: string
  session: string
}

/** A row as `CloudClient` holds it: the machine's own row, plus where it came from. */
export type CloudRow = Record<string, unknown> & {
  id?: string
  machine?: string
  session?: string
  identity?: CloudIdentity
  /** Native conversation binding, separate from the relay routing pair. */
  sessionBinding?: SessionRow["identity"]
}

/** `CloudClient.sessions()`'s answer (`_sessionResponse`). */
export interface CloudSessions {
  sessions: CloudRow[]
  at: number
  scan: {
    emptyAuthoritative?: boolean
    recovering?: string[]
    failures?: { machine: string; code: string }[]
  }
}

/**
 * One task as the machine published it, plus the machine it came from.
 *
 * It is not a `TaskRow`: the machine cuts the record to the paths a viewer
 * reads before it goes out (`internal/transport/cloud/tasklist.go`
 * `cloudTaskFields`), so most of the contract's fields are simply not there.
 * Typed as what it is — an object with a machine on it — so nothing here reads
 * a field that was never sent.
 */
export type CloudTask = Record<string, unknown> & { machine?: string }

/** `CloudClient.tasks()`'s answer: every machine's rows, merged. */
export interface CloudTasks {
  tasks?: CloudTask[]
}

/** One schedule row as the machine's list answers it, plus the machine it came from. */
export type CloudSchedule = Record<string, unknown> & { machine?: string }

/**
 * `CloudClient.schedules()`'s answer: every machine's rows, merged, and — for
 * the `fresh` reading this seam makes — what the fan-out could not settle.
 *
 * `unanswered` is a machine that could have answered and did not, with its own
 * typed failure; `unconfirmed` is one that was never asked because its
 * descriptor has not arrived. Both matter here for one reason: the copied
 * client resolves as long as *some* machine answered, and a resolved answer
 * that is missing this machine's rows would be read as "this machine has none".
 */
export interface CloudSchedules {
  schedules?: CloudSchedule[]
  at?: number
  unanswered?: { machine?: string; label?: string; error?: unknown }[]
  unconfirmed?: string[]
}

/** One snippet as the machine's list answers it, plus the machine it came from. */
export type CloudSnippet = Record<string, unknown> & { machine?: string }

/**
 * `CloudClient.snippets()`'s answer for one machine: its rows, and when they
 * were read.
 *
 * There is no `unanswered` here and there does not need to be. The account-wide
 * form of that read fans out and settles on the first reply, which is why the
 * schedule list has to check who did not answer; the form this seam makes names
 * one machine, asks that one, and throws its own failure — `cloud_read_
 * unavailable` for a machine nothing has told us about, `cloud_snippets_
 * unpublished` for one whose inventory carries no such field. Neither ever
 * resolves as an empty list, because "this machine has none" and "nobody answered"
 * are opposite facts and the sheet draws a different thing for each.
 */
export interface CloudSnippets {
  snippets?: CloudSnippet[]
  at?: number
}

/** What `CloudClient.events()` hands a listener; only these fields are read. */
export interface CloudEvent {
  realign?: boolean
  type: string
  state?: string
  machine?: string
  identity?: Partial<CloudIdentity>
  error?: unknown
}

/**
 * The part of the copied `CloudClient` this seam reads. Reads only: the writes
 * are `CloudWriteClient`, reached only through `relay-writer.ts`.
 */
export interface CloudReadClient {
  readonly account?: string | null
  readonly deviceID?: string | null
  sendDiagnostic?(machine: string, data: Record<string, unknown>): Promise<unknown>
  readonly ready?: boolean
  readonly allowWrites?: boolean
  /**
   * `keepConnected`'s hook on every client it made (`cloud-boot.js`,
   * `attach`): asked `"demand"`, it answers whether a connection is live or on
   * its way — `true`; `false` when none will. A hidden page answers the same
   * way: it keeps its connection. A retired client keeps it, which is what lets a
   * read asked through one wake the loop instead of failing at once.
   */
  lifecycle?(reason: string): boolean
  /** machine → the last inventory marker it published; present once one arrived. */
  readonly sessionInventoryByMachine?: Map<string, unknown>
  /** Content-free ss/ envelopes; the hosted Session list reads only these. */
  readonly statusSnapshots?: ReadonlyMap<string, unknown>
  /**
   * Asks the relay to replay one retained ss/ row, the recovery the list uses
   * for an event gap (`status-source.ts`). A read uses it for the one row it
   * is pinned to (`coherentSession`); it resolves false when the row did not
   * come, and never asks for a rich s/ row.
   */
  recoverStatusRow?(machineID: string, sessionID: string, snapshotGeneration: string): Promise<boolean>
  /**
   * machine → its last decrypted `orch/` snapshot. Read here only for
   * `snapshot.app`'s `version` and `api_level` (`publishDescriptor`,
   * internal/transport/cloud/publish.go), duck-typed: a machine from before
   * those fields, or a copied client that keeps no such map, is unknown and
   * says nothing, never zero.
   */
  readonly orchestratorSnapshots?: Map<string, unknown>
  /** The machines whose own `orch/` envelope this client has opened (`cloud-client.js`). */
  readonly orchestratorReceived?: ReadonlySet<string>
  /**
   * machine → the descriptor this browser remembered from an earlier
   * connection, as `{ machine: { …, commands } }`
   * (`machineDescriptors`/`_loadMachineDescriptors`, legacy/js/net/cloud-client.js).
   * It is what decides a word before any snapshot has arrived, and its
   * `commands` list was cut to the first 64 words on the way into storage, so
   * it is read here for one thing only: to tell a word the machine does not
   * answer from a word the cut never reached (`machineWordPending`).
   *
   * Duck-typed like `orchestratorSnapshots`: a copied client that keeps no
   * such map says nothing, and nothing waits.
   */
  readonly machineDescriptors?: Map<string, unknown>
  /**
   * machine → the words it answered `unknown_command` to (`machineLacks`).
   * One client's own memory, emptied when a descriptor arrives; a word in it
   * is a machine that has itself said no, which is never waited for.
   */
  readonly machineLacks?: Map<string, unknown>
  /**
   * machine + NUL + session → the rich s/ row received while that detail is
   * open (`status-client.js` `openDetail`), the only row here that carries a
   * waiting question's options (`withOpenedMenu`).
   */
  readonly detailSnapshots?: ReadonlyMap<string, unknown>
  /**
   * The row a `sessions.row` answer carried, taken as its s/ envelope would
   * be (`_applyAnsweredSessionRow`, legacy/js/net/cloud-client.js), unless an
   * envelope for that row arrived after `_sessionRowMark` was read. Optional:
   * a copied client older than the method waits for the s/ row as before.
   */
  _sessionRowMark?(machine: string, session: string): number
  _applyAnsweredSessionRow?(machine: string, session: string, payload: unknown, mark: number): boolean
  events(listener: (event: CloudEvent) => void): () => void
  /** The current account rows, used here only to answer health for the chosen machine. */
  machines?(): Promise<{
    machines: { id: string; freshness: "current" | "stale" | "unknown" }[]
    syncing: boolean
    retryAfterMs: number
  }>
  sessions(): Promise<CloudSessions>
  /**
   * The dispatched work every machine on this account published, out of the
   * `orch/` snapshots this client has already decrypted
   * (`_allOrchestratorRows("tasks")`). Nothing is asked of any machine for it: the
   * list rides on the machine descriptor, which arrives whether or not a page
   * reads it.
   *
   * Optional for the same reason `pushKey` is: a copied client older than the
   * method must be refused by name rather than throw where nobody is catching.
   */
  tasks?(): Promise<CloudTasks>
  /**
   * This account's schedules. `{ fresh: true }` is the only reading this seam
   * makes, and not for freshness' sake: the retained `orch/` snapshot is where
   * `schedules()` answers from otherwise, and this daemon does not put its
   * schedules on it (`internal/transport/cloud/publish.go` carries `tasks` and
   * not these), so the retained reading refuses `cloud_schedules_unpublished`
   * forever. `fresh` asks each machine the word instead, which is the read the
   * machine has always answered.
   *
   * It is also what makes the four writes reachable: the copied client finds
   * which machine a schedule id belongs to by looking it up in the snapshot
   * (`_scheduleMachine`), and `fresh` is what puts the rows there.
   *
   * Optional for the same reason `pushKey` and `tasks` are: a copied client
   * older than the word must be refused by name rather than throw where
   * nobody is catching.
   */
  schedules?(options?: { fresh?: boolean; machine?: string; signal?: AbortSignal }): Promise<CloudSchedules>
  /**
   * One machine's snippets. The identity names which — only its `machine` is
   * read (`_snippetRequest`), and the session travels so that what is asked
   * for is the machine the open session is on and not the first one in a
   * snapshot.
   *
   * `{ fresh: true }` for the reason the schedule list asks it: the retained
   * `orch/` snapshot is a first paint and not evidence, and a reconnect can
   * hand back one older than the feature. Optional for the reason `pushKey`
   * and `tasks` are: a copied client older than the word must be refused by
   * name rather than throw where nobody is catching.
   */
  snippets?(identity?: CloudIdentity, options?: { fresh?: boolean }): Promise<CloudSnippets>
  transcript(identity: CloudIdentity, phases?: unknown, demand?: { foreground?: boolean; signal?: AbortSignal }): Promise<unknown>
  transcriptForGeneration?(destination: { machineID: string; sessionID: string; executionGeneration: string }, signal?: AbortSignal, held?: TranscriptPage): Promise<unknown>
  transcriptPageForGeneration?(destination: { machineID: string; sessionID: string; executionGeneration: string }, before: number, signal?: AbortSignal, revision?: string): Promise<unknown>
  readForGeneration?(destination: { machineID: string; sessionID: string; executionGeneration: string },
    word: string, fields: Record<string, unknown>, signal?: AbortSignal): Promise<unknown>
  /**
   * One provider subagent's conversation, and one background command's
   * output: the session reads whose subject is a second id.
   *
   * These two are session reads, not machine reads. The machine decodes each
   * body against an exact key set — `{type, session, agent, limit}`,
   * `{type, session, shell, bytes}` (`internal/app/cloudops/ops.go`) — and
   * answers on the session's own channel under `agent:<id>` / `shell:<id>`.
   * `_machineRequest` adds a `request` and waits on the machine's reply
   * channel, so the same words sent through it are a malformed read the
   * machine can answer to nobody: the subagent pane sat on its skeleton for
   * the whole read timeout, every time.
   *
   * The copied client asks each for a fixed window (`AGENT_LIMIT`,
   * `SHELL_BYTES`); `CLOUD_AGENT_LIMIT` and `CLOUD_SHELL_BYTES` below are the
   * same numbers, and a page asking for another window is refused by name.
   *
   * Optional for the reason `pushKey` is.
   */
  agent?(identity: CloudIdentity, agent: string, signal?: AbortSignal): Promise<unknown>
  shell?(identity: CloudIdentity, shell: string): Promise<unknown>
  /** The copied client's session reader, used for cursor pages without changing the client. */
  _read?(identity: CloudIdentity, word: string, body: Record<string, unknown>, answer: string,
    timeoutMs?: number, readOptions?: { signal?: AbortSignal }): Promise<unknown>
  /**
   * The application server key, as the machine's `push-key` read answers it.
   *
   * Optional because a copied client older than the word does not have it, and
   * a page that reached that build must be refused by name rather than throw
   * where nobody is catching. It is a read and not a write — asking is what
   * mints the key, and nothing about a session changes — so it is answered
   * here beside the transcript rather than in `relay-writer.ts`, where the
   * three requests that follow it live.
   */
  pushKey?(): Promise<unknown>
  /**
   * One read of one machine, by the word the machine lists.
   *
   * The copied client has a method per word of the Swift console's vocabulary
   * and none for a word that console never had — the whole work system and
   * this daemon's Project catalog are such words.
   * Rather than a method per word added to it, this is the generic underneath
   * all of them (`_machineRequest`), and the reads carried through it get
   * exactly what the named methods get: the machine's own capability gate
   * before anything is sealed, the `unknown_command` a machine that lacks the
   * word answers, and the `machineLacks` memory that stops the page asking it
   * twice.
   *
   * It is called for every word this file carries, including the four the
   * copied client does name, because those four pick their own machine —
   * `board` asks the account for one — and this seam is reading one machine
   * that was chosen before the console was drawn. One path, one gate, one
   * machine.
   *
   * Optional for the reason `pushKey` is: a client without it is refused by
   * name rather than throwing where nobody is catching.
   */
  _machineRequest?(machine: string, word: string, body: Record<string, unknown>, kind: "read" | "action", timeoutMs?: number, readOptions?: { signal?: AbortSignal }): Promise<unknown>
  /** Resolve a Cloud-safe Project picker id to the machine-local Project id it names. */
  _place?(value: unknown): { machine: string; id: string; path: string }
}

/**
 * How long a transcript answer is reused while its row shows only its status
 * line moving. The line is the assistant's own timer, and it moves on every
 * scan whether or not an entry was written: the Swift console measured 472
 * transcript reads in fourteen hours on one phone, 223 of them identical to the
 * read before (`session/transcript-requests.js`, `TRANSCRIPT_LINE_REREAD_MS`,
 * the same fifteen seconds).
 */
export const TRANSCRIPT_LINE_REREAD_MS = 15_000

/**
 * The copied client's words for "this machine does not have that word"
 * (`UNSUPPORTED_CODES` and `_unsupportedRefusal`, legacy/js/net/cloud-client.js).
 * The same three `machineNeedsUpdate` (core/src/refusal.ts) reads as "needs an
 * update"; this file only uses them to attach the machine's version.
 */
const MACHINE_LACKS_WORD: ReadonlySet<string> = new Set(["unknown_command", "cloud_feature_unavailable", "cloud_machine_unsupported"])

/**
 * The `conversation` filter of `/v1/squad/events` as the daemon reads it
 * (`squadEventConversations`, internal/transport/http/squad_events.go):
 * repeatable, each value comma-separated, duplicates once, at most
 * `MAX_SQUAD_EVENT_CONVERSATIONS` (`limit`; the batched snapshot read takes
 * `MAX_SQUAD_SNAPSHOT_CONVERSATIONS`). Null refuses the whole read.
 */
export function squadEventConversations(values: readonly string[], limit = MAX_SQUAD_EVENT_CONVERSATIONS): string[] | null {
  const out: string[] = []
  for (const value of values) {
    for (const id of value.split(",")) {
      if (!squadEventIDValid(id)) return null
      if (out.includes(id)) continue
      out.push(id)
      if (out.length > limit) return null
    }
  }
  return out
}

/** The row form of one full launch snapshot (`squadRowSnapshot`, internal/transport/http/squad.go). */
function rowSnapshot(conversation: string, answer: unknown): Record<string, unknown> | null {
  const body = answer as { snapshot_id?: unknown; snapshot?: { definition_id?: unknown; scope_id?: unknown; skills?: unknown } } | null
  if (!body || typeof body.snapshot_id !== "string" || !body.snapshot) return null
  const skills = Array.isArray(body.snapshot.skills) ? body.snapshot.skills as { id?: unknown; version?: unknown; enabled?: unknown; name?: unknown; purpose?: unknown; icon?: unknown }[] : []
  return { conversation_id: conversation, snapshot_id: body.snapshot_id, definition_id: body.snapshot.definition_id, scope_id: body.snapshot.scope_id,
    skills: skills.filter((skill) => skill?.enabled === true).map(({ id, version, name, purpose, icon }) => ({ id, version, name, purpose, icon })) }
}

/**
 * The chosen machine's Clawdline version and route level, out of the
 * `app` object of its live `orch/` snapshot. Each is present only when the
 * machine said it: absent is unknown, never zero.
 */
export function machineApp(client: CloudReadClient, machine: string): { version?: string; api_level?: number } {
  const snapshot = client.orchestratorSnapshots?.get?.(machine)
  const app = typeof snapshot === "object" && snapshot !== null ? (snapshot as { app?: unknown }).app : undefined
  if (typeof app !== "object" || app === null) return {}
  const { version, api_level } = app as { version?: unknown; api_level?: unknown }
  return {
    ...(typeof version === "string" && version ? { version: version.slice(0, 64) } : {}),
    ...(typeof api_level === "number" && Number.isInteger(api_level) && api_level >= 0 ? { api_level } : {}),
  }
}

/**
 * Whether this page has opened `machine`'s own `orch/` envelope. A copied
 * client that does not say is taken to have: it never claims a version is
 * still coming.
 */
export function machineDescribed(client: CloudReadClient, machine: string): boolean {
  const received = client.orchestratorReceived
  return !(received instanceof Set) || received.has(machine)
}

/**
 * How long a read waits for the chosen machine's own list of words before it
 * is asked or refused (`machineWordPending`). Registered as
 * `console.relay_feature_wait_seconds`.
 *
 * A page that has just opened holds the descriptor it remembered from last
 * time, and older clients cut that list to its first 64 words on the way
 * into storage while this daemon publishes 151 (`cloudops.Implemented()`). So
 * for the moment between the socket coming up and the first `orch/` envelope
 * being opened, a read of a word past the cut was refused by the page itself,
 * before anything was sent: measured from this machine's daemon log on
 * 2026-10-10, 11 of 21 read failures between 11:30 and 14:22 were
 * `cloud_feature_unavailable` with `stage=viewer_refused`, in bursts at 12:08,
 * 12:41 and 13:29, every one of them for `transcript` or
 * `work.v2.session-todos` — the two words the page reads first and the cut
 * does not reach.
 *
 * Five seconds gives the live descriptor a chance to arrive. If it does not,
 * a cut remembered list is still inconclusive: StatusCloudClient asks the
 * named machine and lets its signed answer decide.
 */
export const FEATURE_WAIT_MS = 5_000

/**
 * The words a remembered descriptor can hold: `descriptorCommands` in the
 * copied client keeps `value.slice(0, 64)`. A remembered list this long is one
 * that was cut, so it says nothing about the words past it — and a shorter one
 * is the whole truth, which is why a machine that really lacks a word is still
 * refused at once.
 */
export const REMEMBERED_COMMANDS_CUT = 64

/** An object that is not an array, which is what a descriptor is. */
function descriptorObject(value: unknown): Record<string, unknown> | null {
  return typeof value === "object" && value !== null && !Array.isArray(value) ? value as Record<string, unknown> : null
}

/**
 * Whether this page is about to refuse itself a word on evidence that was cut
 * short, and the machine's own word list could still arrive.
 *
 * It mirrors the copied client's `_descriptorFor` and `_machineImplements`,
 * because what it has to answer is what that pair is about to answer and why:
 *
 * - a live `orch/` snapshot's descriptor is the machine's current word list,
 *   whole, so there is nothing to wait for — including when it carries no
 *   `commands` at all, which is a machine the client judges by platform;
 * - a word the machine itself answered `unknown_command` to is a fact, not a
 *   cut, so it is refused now as it is today;
 * - with nothing remembered the client answers "unknown", which it does not
 *   refuse, so again nothing waits;
 * - a remembered list that names the word answers "yes" — nothing waits;
 * - what is left is a remembered list that does not name the word. If the
 *   list is at the cut it is not evidence of anything and the live descriptor
 *   is worth waiting for; shorter than the cut, it is the whole list and the
 *   machine really does not answer the word.
 */
export function machineWordPending(client: CloudReadClient, machine: string, word: string): boolean {
  if (!machine || !word) return false
  const snapshot = descriptorObject(client.orchestratorSnapshots?.get?.(machine))
  if (snapshot && descriptorObject(snapshot.machine)) return false
  const lacks = client.machineLacks?.get?.(machine) as { has?(word: string): unknown } | undefined
  if (typeof lacks?.has === "function" && lacks.has(word)) return false
  const remembered = descriptorObject(descriptorObject(client.machineDescriptors?.get?.(machine))?.machine)
  const commands = remembered?.commands
  if (!Array.isArray(commands) || commands.includes(word)) return false
  return commands.length === REMEMBERED_COMMANDS_CUT
}

/** The copied client's `AGENT_LIMIT`: the entries one subagent read carries. */
export const CLOUD_AGENT_LIMIT = 200
/** The copied client's `TRANSCRIPT_LIMIT`: the entries one session read carries. */
export const CLOUD_TRANSCRIPT_LIMIT = 200
/** The copied client's `SHELL_BYTES`: the tail one background-command read carries. */
export const CLOUD_SHELL_BYTES = 64 * 1024

/**
 * The longest an answer is reused with nothing on its row moving at all. A
 * Swift Mac puts `transcript_signature` on the row and the page re-reads when
 * it changes; the Go daemon does not compute one (docs/records/cloud-wire-implementation-2026-09.md
 * §16.6). It puts `activity.reply_at` on the row instead, which moves when a
 * message or an answer lands and is sent without the activity clock's
 * coalescing, so an answer moves the row. Tool rows alone can still leave the
 * row still while the transcript grows; this is the bound on how stale that
 * can make the page.
 */
export const TRANSCRIPT_MAX_REUSE_MS = 30_000

/**
 * How long a pinned read waits for the rest of a pass when the page holds a
 * Session row newer than its marker (`coherentSession`). A pass is ten-odd
 * envelopes sent back to back, so its marker follows within milliseconds; a
 * pass the machine stopped sending is still refused after this.
 */
export const PASS_SETTLE_MS = 2_000

/**
 * How often, at most, a reader asks the machine to restate its rows because the
 * Session a person has open is not among them.
 *
 * A row is published when the machine has something to say about that Session
 * and restated on its Cloud status cadence; an idle Session's row is therefore
 * minutes old and arrives again only when that cadence comes round. A page that
 * does not hold it has nothing to draw the opened Session with, and used to
 * wait: measured on 2026-10-11, re-reading one from the relay's retained
 * channel took 19.6 seconds, with the pane saying "Reading this Session's
 * conversation" for all of it, while the conversation itself answered in 131 ms.
 * Asking the machine for its list instead put the row back in one second.
 */
export const ROW_RESTATE_MS = 5_000

/** How old a rich row's question may be and still be drawn: the status freshness window (`status-projection.ts`). */
const RICH_MENU_FRESH_MS = 300_000
/** How old an ss/ marker may be and still speak for the set (`status-projection.ts`, `STATUS_FRESH_MS`). */
const STATUS_MARKER_FRESH_S = 300

/**
 * How often an opened waiting Session with no question in hand asks the machine
 * to restate its rows: a little over the machine's own pass (five seconds), so
 * a restatement that arrived before the detail was open is asked for again
 * at the next one rather than half a minute later.
 */
const QUESTION_RESTATE_MS = 6_000

/**
 * How long, after this page did something to a session, every poll asks the
 * machine again until the transcript it answers has changed. A message just
 * typed is the turn the page is waiting to see (`session/pending.ts`); reusing
 * the answer from before it would hold the card at "the machine has it" for up to
 * `TRANSCRIPT_MAX_REUSE_MS` with the turn already written.
 */
export const TRANSCRIPT_EXPECT_MS = 45_000

/**
 * Inside `TRANSCRIPT_EXPECT_MS`, the machine is asked again when the row moved,
 * and otherwise at most this often. The page asks every two seconds while a
 * card is on its way (`session/transcript-follow.ts`); every one of those used
 * to be an envelope to the machine for 45 seconds after any write, whether or
 * not anything had been written. This is the page's old pace, so the card is
 * replaced no later than it was.
 */
export const TRANSCRIPT_EXPECT_REREAD_MS = 4_000

/**
 * How long a machine read waits for this page's own Cloud connection when it
 * is asked while that connection is renewing or reconnecting and `keepConnected`
 * says one is on its way; a press in that second used to fail at once as
 * `offline`.
 */
export const RECONNECT_WAIT_MS = 10_000

/**
 * Failures that mean nobody answered, rather than that somebody said no. They
 * reject the `fetch` the way a network failure does, so `ClawdlineClient`
 * reports a `TransportError`, which the console already draws as "away" and
 * not as a refusal (`core/src/refusal.ts`).
 */
const UNANSWERED = new Set([
  "offline",
  "socket_error",
  "cloud_starting",
  "cloud_reconnecting",
  "cloud_read_timeout",
  "cloud_read_settled",
])

/** Row paths that move on every reading without making the transcript newer (`publish.go`), plus the line. */
const FRESHNESS_ONLY: readonly (readonly string[])[] = [
  ["line"],
  ["source", "observed_at"],
  ["closeability", "observed_at"],
  ["closeability", "session_generation"],
  ["closeability", "source", "observed_at"],
]

/** One thing this seam was asked, and how it answered. */
export interface SeamRow {
  at: number
  method: string
  path: string
  /** `relay`: asked of the machine; `cache`: the last answer reused; `local`: answered here. */
  answer: "relay" | "cache" | "local" | "refused" | "unanswered"
  code?: string
  /** The Cloud command a write was carried as. */
  word?: string
  /** From the request to its answer, for a write. */
  ms?: number
  /** The envelope a refusal names, `sender·seq`. */
  ref?: string
}

/** Content-free stages of the two Session header reads, retained for one hour. */
export interface HeaderReadDiagnostic {
  at: number
  operation: "todos" | "attention"
  stage: "connection_unavailable" | "ask_started" | "answer_observed" | "caller_canceled" | "read_failed"
  code: string
  elapsed: "<1s" | "1-5s" | "5-15s" | ">15s"
}

const HEADER_DIAGNOSTIC_KEY = "clawdline.header-read-diagnostics.v1"
const HEADER_DIAGNOSTIC_LIMIT = 24
const HEADER_DIAGNOSTIC_AGE_MS = 60 * 60 * 1000
const HEADER_CODES = new Set(["cloud_reconnecting", "cloud_not_carried", "cloud_read_abandoned", "offline", "cloud_failed", "cloud_read_unavailable", "cloud_read_timeout", "cloud_read_settled", "socket_error", "cloud_starting"])

/** Revalidate stored data on every read, so malformed or older records cannot be copied. */
export function headerReadDiagnostics(now = Date.now()): HeaderReadDiagnostic[] {
  try {
    const raw = JSON.parse(sessionStorage.getItem(HEADER_DIAGNOSTIC_KEY) || "[]") as unknown
    if (!Array.isArray(raw)) return []
    return raw.filter((row): row is HeaderReadDiagnostic => {
      if (!row || typeof row !== "object") return false
      const r = row as Record<string, unknown>
      return Number.isFinite(r.at) && typeof r.at === "number" && r.at <= now && r.at > now - HEADER_DIAGNOSTIC_AGE_MS
        && (r.operation === "todos" || r.operation === "attention")
        && ["connection_unavailable", "ask_started", "answer_observed", "caller_canceled", "read_failed"].includes(String(r.stage))
        && typeof r.code === "string" && (r.code === "none" || r.code === "other" || HEADER_CODES.has(r.code))
        && ["<1s", "1-5s", "5-15s", ">15s"].includes(String(r.elapsed))
    }).slice(-HEADER_DIAGNOSTIC_LIMIT).map((r) => ({ at: r.at, operation: r.operation, stage: r.stage, code: r.code, elapsed: r.elapsed }))
  } catch { return [] }
}

function recordHeaderRead(row: HeaderReadDiagnostic): void {
  try { sessionStorage.setItem(HEADER_DIAGNOSTIC_KEY, JSON.stringify([...headerReadDiagnostics(row.at), row].slice(-HEADER_DIAGNOSTIC_LIMIT))) }
  catch { /* storage can be disabled without changing a read */ }
}

export interface RelayReaderOptions {
  onExecutionChanged?: (machineID: string, sessionID: string) => void
  now?: () => number
  /** The interface's words for `GET /v1/strings`; the build's static catalog. */
  strings?: () => Promise<Record<string, string>>
  /** Called with a row each time something is answered, for the diagnostics log. */
  onAnswer?: (row: SeamRow) => void
  /**
   * What this bundle carries, and what it says about what it does not
   * (`carry.ts`, whose word lists `carry-generated.ts` generates from the
   * vocabulary table, handed in by `CloudGate`).
   *
   * It is handed in rather than imported because nothing in this file is
   * imported at run time — that is what lets `node --test` load it as it is —
   * and because there is exactly one table and it is the one the drift guard
   * reads (internal/app/cloudops/carry_test.go). Without it a refusal still
   * says the route and `drift` says it does not know.
   */
  carry?: CarryTable
  /** `RECONNECT_WAIT_MS`, for a test. */
  reconnectWaitMs?: number
  /** `FEATURE_WAIT_MS`, for a test. */
  featureWaitMs?: number
  /** Hosted ss/ compatibility clock; no rich s/ snapshot is read when supplied. */
  statusList?: () => { at: number; complete: boolean }
  /** The original one-machine page reads exact rich rows named by ss/. */
  classicStatus?: boolean
  /** The fleet detail currently admitted for this reader; absent in single-machine mode. */
  fleetTarget?: () => SessionDestination | null
  /** Display facts from the already authorized per-machine list read. */
  fleetPresentation?: (target: SessionDestination) => SessionListPresentation | null
  /** A newer, authenticated fleet batch keeps an older ss/ replay from shrinking the list. */
  fleetPresentations?: (machineID: string) => MachineListPresentation[]
  /** The same bounded, pinned machine list used by the fleet when rich rows are missing. */
  listPresentations?: (machineID: string, expectedCount: number | null,
    expected?: readonly PresentationWant[] | null) => Promise<MachineListPresentation[] | null>
  /** The fleet's verified per-machine Session set; the classic list reads this first. */
  machineProjection?: (machineID: string, fresh?: boolean) => Promise<MachineSessionProjection>
  /** Share a successful terminal close with the fleet list of the same execution. */
  onClosed?: (destination: SessionDestination) => void
  /** Resolve an exact execution through the verified status source if ss/ replay is missing. */
  resolveSession?: (machineID: string, sessionID: string) => Promise<SessionDestination | null>
  /** Recheck one visible fleet mutation against the latest ss/ pass. */
  admitFleetMutation?: (target: SessionDestination) => Promise<void>
}

interface TranscriptFlight {
  control: AbortController
  promise: Promise<TranscriptPage>
  callers: number
}

interface HeldTranscript {
  answer: TranscriptPage | null
  at: number
  rowKey: string
  line: string
  inflight: TranscriptFlight | null
  /** Ask the machine on the next read, whatever the row says: something was done to this session. */
  stale: boolean
  /** Until when a write's effect is awaited (`TRANSCRIPT_EXPECT_MS`), and the signature it is awaited against. */
  expectUntil: number
  expectFrom: string | null
}

/** The writer `carryWrites` hands in: `RelayWriter`, typed by what this file calls. */
export interface WriteSeam {
  route(method: string, path: string): WriteRoute | null
  answer(route: WriteRoute, method: string, url: URL, init?: RequestInit): Promise<Response>
}

interface OpenStream {
  handlers: StreamHandlers
  off: (() => void) | null
  queued: boolean
}

function inventoryRowKeys(value: unknown): ReadonlySet<string> | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null
  const ids = (value as { ids?: unknown }).ids
  if (ids instanceof Set && [...ids].every((id) => typeof id === "string")) return ids as Set<string>
  if (Array.isArray(ids) && ids.every((id) => typeof id === "string")) return new Set(ids)
  return null
}

export class RelayReader {
  private client: CloudReadClient | null = null
  private readonly now: () => number
  /** Identifies this page's sequence of snapshots, as a daemon's epoch identifies its process. */
  private readonly epoch: number
  private generation = 0
  private readonly streams = new Set<OpenStream>()
  /** The last disagreement `listDisagrees` read the list again for. */
  private listDisagreement = ""
  /** The first fleet read waits for the inventory receipt before it paints. */
  private initialSnapshotDelivered = false
  private initialSnapshotFlight: Promise<SessionsSnapshot> | null = null
  private readonly transcripts = new Map<string, HeldTranscript>()
  /** Successful terminal closes waiting for a newer terminal enumeration. */
  private readonly closedAt = new Map<string, number>()
  private readonly rows: SeamRow[] = []
  private readonly options: RelayReaderOptions
  private writer: WriteSeam | null = null
  /** Machine reads waiting for a connected client (`connectedFor`). */
  private readonly awaitingClient = new Set<() => void>()
  /** Descriptor waits that must follow a replacement Cloud client. */
  private readonly awaitingWords = new Set<() => void>()
  /** Whether this page has already said what it and the machine disagree about (`drift`). */
  private saidDrift = false
  /** The opened destination this reader last asked the machine to restate, and when. */
  private rowAsked: { key: string; at: number } | null = null
  /** The opened waiting Session whose question was last asked for (`withOpenedMenu`). */
  private questionAsked: { key: string; at: number } | null = null
  private presentationRead: { pass: string; until: number; promise: Promise<MachineListPresentation[] | null> } | null = null
  private listRetryTimer: ReturnType<typeof setTimeout> | null = null
  private listRetryMs = 5_000
  /** The one machine this reads. */
  readonly machine: string

  constructor(machine: string, options: RelayReaderOptions = {}) {
    this.machine = machine
    this.options = options
    this.now = options.now ?? (() => Date.now())
    this.epoch = this.now()
  }

  /** The paired device's current write capability, for disabling controls. */
  mayWrite(): boolean {
    return this.client?.allowWrites === true
  }

  /** What was asked of this seam, newest last, at most 400 rows. */
  get log(): readonly SeamRow[] {
    return this.rows
  }

  /**
   * The client to read through, first or after a renewal. `keepConnected`
   * replaces the client every few minutes when the device token is renewed
   * and after every reconnect; an open list follows the new one and is told
   * the line is up.
   */
  attach(client: CloudReadClient): void {
    this.client = client
    this.presentationRead = null
    for (const wake of [...this.awaitingWords]) wake()
    for (const stream of this.streams) {
      this.bind(stream)
      if (client.ready !== false) stream.handlers.onOpen?.()
      this.queueFrame(stream)
    }
    if (client.ready !== false) for (const wake of [...this.awaitingClient]) wake()
  }

  /** A deliberate phone-side sample, confirmed by the selected machine's receipt. */
  async recordSendDiagnostic(code: string): Promise<void> {
    const client = this.client
    if (!client?.sendDiagnostic) throw Object.assign(new Error("Diagnostic delivery is unavailable"), { code: "cloud_not_carried" })
    await client.sendDiagnostic(this.machine, {
      code,
      connection: client.ready === false ? "not_ready" : "ready",
      online: typeof navigator === "undefined" ? null : navigator.onLine,
      visible: typeof document === "undefined" ? null : document.visibilityState,
    })
  }

  /** Deliver typed voice-stage metadata through the existing paired viewer log. */
  reportVoiceDiagnostic(row: { stage: string; code: string; bytes: number; complete: boolean; elapsedMs?: number }): void {
    try {
      const log = (this.client as { viewerEvents?: { record?(event: string, data: Record<string, unknown>, key?: string): unknown } } | null)?.viewerEvents
      log?.record?.("voice.recording.recovery", {
        machine: this.machine, stage: row.stage, code: row.code, bytes: row.bytes, complete: row.complete,
        ...(row.elapsedMs === undefined ? {} : { elapsed_ms: row.elapsedMs }),
      }, ["voice.recording.recovery", this.machine, row.stage, row.code].join("|"))
    } catch { /* recording recovery cannot depend on diagnostics */ }
  }

  /**
   * The Board's Session list read failed (`SessionListReader`, pages/work).
   * Its word, this machine, the failure's code and how long it took go to the
   * machine's log as `cloud: viewer reported:`, so the next failure on a
   * phone is read there and not from a screenshot.
   */
  reportSessionListFailure(failure: { code: string; elapsedMs: number }): boolean {
    try {
      const log = (this.client as { viewerEvents?: { record?(event: string, data: Record<string, unknown>, key?: string): unknown } } | null)?.viewerEvents
      if (typeof log?.record !== "function") return false
      log.record("work.sessions.read_failed", {
        word: "sessions.snapshot", machine: this.machine, code: failure.code, elapsed_ms: Math.round(failure.elapsedMs),
        connection: !this.client ? "none" : this.client.ready === false ? "not_ready" : "ready",
      }, ["work.sessions.read_failed", this.machine, failure.code].join("|"))
      return true
    } catch { return false }
  }

  /**
   * What `relay-writer.ts` is given of this seam: the machine, the client, the
   * log, and `wrote`, which is how a write reaches the reads after it.
   */
  get writeHost(): WriteHost {
    return {
      machine: this.machine,
      exactTarget: this.options.fleetTarget,
      admitExactTarget: this.options.admitFleetMutation,
      resolveSession: this.options.resolveSession,
      connected: () => this.connected() as CloudWriteClient,
      connectedFor: async (signal, word) => {
        const client = await this.connectedFor(signal)
        if (!client && signal?.aborted) throw new AbandonedRead(word)
        return client as CloudWriteClient | null
      },
      settledWords: (word, machine, signal) => this.settledWords(word, signal, machine),
      wrote: (session, outcome) => this.wrote(session, outcome),
      closed: (session, generation) => this.closed(session, generation),
      note: (row) => this.note(row.method, row.path, row.answer, row.code, row),
      reportWriteFailure: (row) => {
        try {
          const log = (this.client as { viewerEvents?: { record?(event: string, data: Record<string, unknown>, key?: string): unknown } } | null)?.viewerEvents
          log?.record?.("cloud.write.failed", { ...row, machine: this.machine,
            connection: !this.client ? "none" : this.client.ready === false ? "not_ready" : "ready" },
          ["cloud.write.failed", row.word, row.stage, row.code].join("|"))
        } catch { /* diagnostics cannot fail the person's action */ }
      },
    }
  }

  /** Carry the console's writes through `writer` (`RelayWriter`); without one, every write is refused by name. */
  carryWrites(writer: WriteSeam): void {
    this.writer = writer
  }

  /**
   * Something was done to `session`. The next read asks the machine whatever
   * the row says, and — unless the machine refused, which changes nothing — every
   * read for the next `TRANSCRIPT_EXPECT_MS` does too, until the transcript it
   * answers is not the one from before.
   */
  wrote(session: string, outcome: "done" | "unknown" | "refused"): void {
    const held = this.transcripts.get(session) ?? this.hold(session)
    held.stale = true
    if (outcome === "refused") return
    held.expectUntil = this.now() + TRANSCRIPT_EXPECT_MS
    held.expectFrom = held.answer?.signature ?? null
  }

  /**
   * A successful `end` is the daemon's terminal backend answering that the tab
   * or pane is gone. Hide a row observed before that answer immediately, and
   * tell every open list. This is deliberately not permanent client state: a
   * newer current terminal observation can show the same id again, while an
   * authoritative inventory without it confirms the deletion and clears it.
   */
  closed(session: string, generation?: string): void {
    this.closedAt.set(session, Math.floor(this.now() / 1000))
    if (generation) this.options.onClosed?.({ machineID: this.machine, sessionID: session, executionGeneration: generation })
    for (const stream of this.streams) this.queueFrame(stream)
  }

  /**
   * What this bundle and this machine disagree about, right now, on the page.
   *
   * The build-time half of this is the generated `carry-generated.ts`, held
   * to the vocabulary table by `go run ./tools/contract-gen -check`, and it can
   * only compare this bundle with the checkout it was built from. A hosted console is an *older* bundle
   * reading a machine that has been updated since, which no test in either repo can
   * see. The machine says what it can do in its own descriptor —
   * `cloudops.Implemented()`, carried as `machine.commands` — so the same
   * question is asked here of the machine actually being read.
   *
   * `notCarried` is what this machine answers and this bundle never asks for;
   * `notOnThisMachine` is what this bundle would ask for and this machine does not
   * list. Empty when the descriptor has not arrived: unknown is not agreement,
   * and `null` says which of the two this is.
   */
  drift(): { notCarried: string[]; notOnThisMachine: string[] } | null {
    const carried = this.options.carry?.carried
    if (!carried) return null
    const client = this.client as { machineDescriptor?: (machine: string) => { machine?: { commands?: unknown } } | null } | null
    const commands = client?.machineDescriptor?.(this.machine)?.machine?.commands
    if (!Array.isArray(commands)) return null
    const listed = new Set(commands.filter((word): word is string => typeof word === "string"))
    return {
      notCarried: [...listed].filter((word) => !carried.includes(word)).sort(),
      notOnThisMachine: carried.filter((word) => !listed.has(word)).sort(),
    }
  }

  /**
   * Put `drift` in this page's own log, once, as soon as the machine's
   * descriptor has arrived. It is a row and not a refusal because nothing is
   * broken: the page carries what it carries. It is recorded because the
   * alternative is what happened with `info` — a machine answering a word for
   * months, a page never asking for it, and nothing anywhere saying so.
   */
  private sayDrift(): void {
    if (this.saidDrift) return
    const found = this.drift()
    if (!found) return
    this.saidDrift = true
    if (!found.notCarried.length && !found.notOnThisMachine.length) return
    this.note("GET", "/v1/sessions", "local", "cloud_vocabulary_drift", {
      word: [...found.notCarried, ...found.notOnThisMachine.map((w) => "-" + w)].join(" "),
    })
  }

  /** The line went away (`reconnecting`, a terminal refusal). */
  lost(): void {
    for (const stream of this.streams) stream.handlers.onError?.(new Error("the relay connection is down"))
  }

  /**
   * `fetch`, for the console's own-origin `/v1/…` requests.
   *
   * A Session read that fails — the conversation, an older page of it, its
   * to-dos, its info, the Session list — is also recorded in the copied
   * client's own failure log (`cloud.read.failed`), which that client delivers
   * to the paired machine's log by itself (`diagnostics.events`). On
   * 2026-10-10 the hosted page said "could not read the conversation" several
   * times an hour while the machine's log held no refused or slow read: the
   * row says where it failed, so the machine's log can say which side it was.
   */
  readonly fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const started = this.now()
    const seen: { error?: unknown } = {}
    const read = readFailureWord(input, init)
    try {
      const answer = await this.answerFetch(input, init, seen)
      if (read && answer.status >= 400) this.reportReadFailure(read, started, seen.error, answer)
      return answer
    } catch (error) {
      if (read) this.reportReadFailure(read, started, seen.error ?? error, null)
      throw error
    }
  }

  private readonly answerFetch = async (input: RequestInfo | URL, init: RequestInit | undefined, seen: { error?: unknown }): Promise<Response> => {
    const method = (init?.method ?? (typeof input === "object" && "method" in input ? input.method : "GET")).toUpperCase()
    const href = typeof input === "string" ? input : input instanceof URL ? input.href : input.url
    const url = new URL(href, "http://relay.invalid/")
    const path = url.pathname
    try {
      const write = this.writer?.route(method, path) ?? null
      if (write) return await this.writer!.answer(write, method, url, init)
      if (method !== "GET") {
        return this.refuse(method, path, 501, "cloud_not_carried", this.notCarried(method, path))
      }
      const devStackProject = projectUnifyRoute(path, "devstack")
      if (devStackProject) {
        this.only(url, path)
        const client = this.connected()
        if (typeof client._place !== "function") throw Object.assign(new Error("the Cloud client cannot resolve this Project"), { code: "cloud_not_carried", status: 501 })
        const place = client._place(devStackProject)
        if (place.machine !== this.machine) throw Object.assign(new Error("this Project belongs to another machine"), { code: "cloud_project_machine_mismatch", status: 409 })
        return await this.machineRead(init?.signal, method, path, "project-devstack", { project: place.id })
      }
      const graphProject = projectUnifyRoute(path, "codegraph")
      if (graphProject) {
        this.only(url, path)
        const client = this.connected()
        if (!client._place) throw Object.assign(new Error("This console cannot resolve this Project."), { code: "cloud_not_carried", status: 501 })
        const place = client._place(graphProject)
        if (place.machine !== this.machine) throw Object.assign(new Error("This Project belongs to another machine."), { code: "cloud_project_machine_mismatch", status: 409 })
        return await this.machineRead(init?.signal, method, path, "project-codegraph", { project: place.id })
      }
      const graphSession = /^\/v1\/sessions\/([^/]+)\/codegraph$/u.exec(path)
      if (graphSession) {
        this.only(url, path)
        const id = decodeURIComponent(graphSession[1]!)
        return await this.sessionRead(init?.signal, method, path, "session-codegraph", client =>
          this.options.fleetTarget?.() ? this.coherentSession(id, init?.signal, "session-codegraph").then(target =>
            client.readForGeneration?.(target, "session-codegraph", {}, init?.signal ?? undefined)) :
            client._read?.({ machine: this.machine, session: id }, "session-codegraph", {}, "session-codegraph"))
      }
      const projectMemory = /^\/v1\/projects\/([^/]+)\/(memory-dream|memory-search|memory)(?:\/([a-z0-9-]{1,64}))?$/u.exec(path)
      if (projectMemory && !(projectMemory[2] !== "memory" && projectMemory[3])) {
        const search = projectMemory[2] === "memory-search"
        const query = this.only(url, path, ...(search ? ["query"] : []))
        const client = this.connected()
        if (typeof client._place !== "function") throw Object.assign(new Error("the Cloud client cannot resolve this Project"), { code: "cloud_not_carried", status: 501 })
        const place = client._place(decodeURIComponent(projectMemory[1]!))
        if (place.machine !== this.machine) throw Object.assign(new Error("this Project belongs to another machine"), { code: "cloud_project_machine_mismatch", status: 409 })
        const entry = projectMemory[3]
        const word = search ? "project-memory-search" : projectMemory[2] === "memory-dream" ? "project-memory-dream" : entry ? "project-memory-read" : "project-memory-list"
        return await this.machineRead(init?.signal, method, path, word, { project: place.id, ...(entry ? { entry } : {}), ...(search ? { query: query.query ?? "" } : {}) })
      }
      const projectFile = projectFileRoute(path)
      if (projectFile) {
        this.only(url, path)
        const client = this.connected()
        if (typeof client._place !== "function") throw Object.assign(new Error("the Cloud client cannot resolve this Project"), { code: "cloud_not_carried", status: 501 })
        const place = client._place(projectFile.project)
        if (place.machine !== this.machine) throw Object.assign(new Error("this Project belongs to another machine"), { code: "cloud_project_machine_mismatch", status: 409 })
        return await this.machineRead(init?.signal, method, path,
          projectFile.file ? "project-file-read" : "project-file-list",
          { project: place.id, ...(projectFile.file ? { file: projectFile.file } : {}) })
      }
      const consentProject = projectUnifyRoute(path, "antigravity-consent")
      if (consentProject) {
        this.only(url, path)
        const client = this.connected()
        if (typeof client._place !== "function") throw Object.assign(new Error("the Cloud client cannot resolve this Project"), { code: "cloud_not_carried", status: 501 })
        const place = client._place(consentProject)
        if (place.machine !== this.machine) throw Object.assign(new Error("this Project belongs to another machine"), { code: "cloud_project_machine_mismatch", status: 409 })
        return await this.machineRead(init?.signal, method, path, "project-antigravity-consent-status", { project: place.id })
      }
      const unifyProject = projectUnifyRoute(path)
      if (unifyProject) {
        this.only(url, path)
        const client = this.connected()
        if (typeof client._place !== "function") throw Object.assign(new Error("the Cloud client cannot resolve this Project"), { code: "cloud_not_carried", status: 501 })
        const place = client._place(unifyProject)
        if (place.machine !== this.machine) throw Object.assign(new Error("this Project belongs to another machine"), { code: "cloud_project_machine_mismatch", status: 409 })
        return await this.machineRead(init?.signal, method, path, "project-unify-plan", { project: place.id })
      }
      const ops = projectOpsRoute(path)
      if (ops) {
        const query = this.only(url, path, ...(ops.entry === "setup" ? ["probe"] : []))
        const client = this.connected()
        if (typeof client._place !== "function") throw Object.assign(new Error("the Cloud client cannot resolve this Project"), { code: "cloud_not_carried", status: 501 })
        const place = client._place(ops.project)
        if (place.machine !== this.machine) throw Object.assign(new Error("this Project belongs to another machine"), { code: "cloud_project_machine_mismatch", status: 409 })
        if (!ops.entry) return await this.machineRead(init?.signal, method, path, "project-ops-list", { project: place.id })
        if (ops.entry === "setup") return await this.machineRead(init?.signal, method, path, "project-ops-setup",
          { project: place.id, ...(query.probe !== undefined ? { probe: query.probe } : {}) })
        return await this.machineRead(init?.signal, method, path, "project-ops-read", { project: place.id, entry: ops.entry })
      }
      const projectTree = projectTreeRoute(path)
      if (projectTree) {
        const query = this.only(url, path, projectTree.file ? "path" : "directory")
        const client = this.connected()
        if (typeof client._place !== "function") throw Object.assign(new Error("the Cloud client cannot resolve this Project"), { code: "cloud_not_carried", status: 501 })
        const place = client._place(projectTree.project)
        if (place.machine !== this.machine) throw Object.assign(new Error("this Project belongs to another machine"), { code: "cloud_project_machine_mismatch", status: 409 })
        return await this.machineRead(init?.signal, method, path,
          projectTree.file ? "project-tree-read" : "project-tree-list",
          { project: place.id, ...(projectTree.file ? { path: query.path ?? "" } : { directory: query.directory ?? "" }) })
      }
      // The one carried read whose parameter is a path segment rather than a
      // query field, so it cannot be a case below.
      const project = worktreeLifecycleProject(path)
      if (project) {
        this.only(url, path)
        return await this.machineRead(init?.signal, method, path, "project-worktree-lifecycle", { project })
      }
      const brokerRecord = this.brokerRecordRead(url, method, path, init?.signal)
      if (brokerRecord) return await brokerRecord
      const agent = sessionAgent(path)
      if (agent) {
        const q = this.only(url, path, "limit", "before")
        this.window(path, "limit", q.limit, CLOUD_AGENT_LIMIT)
        const before = historyCursor(q.before)
        if (q.before !== undefined && !before) return this.refuse(method, path, 400, "invalid_cursor", "Invalid transcript cursor.")
        return await this.sessionRead(init?.signal, method, path, "agent", (client) =>
          this.options.fleetTarget?.() ? this.coherentSession(agent.session, init?.signal, "agent").then((target) => client.readForGeneration?.(target, "agent",
            { agent: agent.agent, limit: CLOUD_AGENT_LIMIT, ...(before ? { before } : {}) }, init?.signal ?? undefined))
            : before ? client._read?.({ machine: this.machine, session: agent.session }, "agent",
            { agent: agent.agent, limit: CLOUD_AGENT_LIMIT, before }, `agent:${agent.agent}.before.${before}`, undefined, { signal: init?.signal ?? undefined })
            : client.agent?.({ machine: this.machine, session: agent.session }, agent.agent, init?.signal ?? undefined))
      }
      const shell = sessionShell(path)
      if (shell) {
        const q = this.only(url, path, "bytes")
        this.window(path, "bytes", q.bytes, CLOUD_SHELL_BYTES)
        return await this.sessionRead(init?.signal, method, path, "shell", (client) =>
          this.options.fleetTarget?.() ? this.coherentSession(shell.session, init?.signal, "shell").then((target) => client.readForGeneration?.(target, "shell",
            { shell: shell.shell, bytes: CLOUD_SHELL_BYTES }, init?.signal ?? undefined))
            : client.shell?.({ machine: this.machine, session: shell.session }, shell.shell))
      }
      const workTerminal = workV2SessionTodosTerminal(path)
      if (workTerminal) {
        const q = this.only(url, path, "summary")
        if (q.summary && q.summary !== "1") return this.refuse(method, path, 400, "invalid_summary", "Summary must be 1.")
        return await this.machineRead(init?.signal, method, path, "work.v2.session-todos",
          { terminal: workTerminal, ...(q.summary ? { summary: true } : {}) })
      }
      const humanConversation = workV2HumanInterventionConversation(path)
      if (humanConversation) {
        this.only(url, path)
        return await this.machineRead(init?.signal, method, path, "work.v2.human-interventions", { terminal: humanConversation })
      }
      const workItem = workV2ItemID(path)
      if (path.startsWith("/v1/work/decisions/")) {
        this.only(url, path)
        const id = path.slice("/v1/work/decisions/".length)
        if (!/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(id)) {
          return this.refuse(method, path, 404, "not_found", "No such decision route.")
        }
        return await this.machineRead(init?.signal, method, path, "work.decision", { id })
      }
      if (path.startsWith("/v1/squad/definitions/")) {
        const q = this.only(url, path, "version")
        const id = decodeURIComponent(path.slice("/v1/squad/definitions/".length))
        if (!id || id.includes("/")) return this.refuse(method, path, 404, "unknown_definition", "No definition has that ID.")
        return await this.machineRead(init?.signal, method, path, "squad.definition", { definition_id: id, ...(q.version ? { version: q.version } : {}) })
      }
      // The squad reads below take `?machine=`, as `/v1/personas` does: a
      // row of the all-machines list reads its own machine's Skill use
      // (session/skill-feed.ts), one feed per machine.
      if (path.startsWith("/v1/squad/session-snapshots/")) {
        const machine = this.only(url, path, "machine").machine || this.machine
        const conversation = decodeURIComponent(path.slice("/v1/squad/session-snapshots/".length))
        if (!conversation || conversation.includes("/")) return this.refuse(method, path, 404, "snapshot_not_found", "No role snapshot belongs to that conversation.")
        return await this.machineRead(init?.signal, method, path, "squad-session-snapshot", { conversation }, machine)
      }
      const gateExport = workV2ItemActionID(path, "gate-export")
      if (gateExport) {
        this.only(url, path)
        return await this.machineRead(init?.signal, method, path, "work.v2.gate-export", { id: gateExport })
      }
      if (workItem) {
        this.only(url, path)
        return await this.machineRead(init?.signal, method, path, "work.v2.item", { id: workItem })
      }
      switch (path) {
        case "/v1/voice/copilot-github-changes": {
          const q = this.only(url, path, "session", "conversation", "range", "since", "until")
          return await this.machineRead(init?.signal, method, path, "copilot-github-changes", {
            target: q.session ?? "", conversation: q.conversation ?? "", range: q.range ?? "",
            ...(q.since === undefined ? {} : { since: q.since }),
            ...(q.until === undefined ? {} : { until: q.until }),
          }, unopenedMachine(init) ?? undefined)
        }
        case "/v1/usage/overview": {
          const body = usageOverviewQuery(url.searchParams)
          if (!body) return this.refuse(method, path, 400, "invalid_query", "Usage overview accepts days=7 or days=28 and one project.")
          return await this.machineRead(init?.signal, method, path, "usage.overview", body)
        }
        case "/v1/tool-library":
          this.only(url,path)
          return await this.machineRead(init?.signal,method,path,"tools.catalog",{})
        case "/v1/squad/catalog":
          this.only(url, path)
          return await this.machineRead(init?.signal, method, path, "squad.catalog", {})
        case "/v1/squad/scopes":
          this.only(url, path)
          return await this.machineRead(init?.signal, method, path, "squad.scopes", {})
        case "/v1/squad/skill-sources": {
          const q = this.only(url, path, "provider", "place_id", "id", "folder")
          if (!q.provider || !["project", "claude-code", "codex"].includes(q.provider) ||
            (!!q.id !== !!q.folder) || (q.folder && q.folder !== "true" && q.folder !== "false")) {
            return this.refuse(method, path, 400, "invalid_source", "Choose a listed skill source.")
          }
          return await this.machineRead(init?.signal, method, path, "squad.skill-sources", q)
        }
        case "/v1/squad/settings": {
          const q = this.only(url, path, "place_id", "scope_id", "machine")
          if (q.place_id && q.scope_id) return this.refuse(method, path, 400, "scope_mismatch", "Name one Project scope.")
          return await this.machineRead(init?.signal, method, path, "squad.settings", q.place_id ? { place_id: q.place_id } : q.scope_id ? { scope_id: q.scope_id } : {}, q.machine || this.machine)
        }
        case "/v1/squad/session-snapshots": {
          const q = this.only(url, path, "conversation", "machine")
          const machine = q.machine || this.machine
          const conversations = squadEventConversations(url.searchParams.getAll("conversation"), MAX_SQUAD_SNAPSHOT_CONVERSATIONS)
          if (!conversations?.length) return this.refuse(method, path, 400, "bad_request", "Name 1 to " + MAX_SQUAD_SNAPSHOT_CONVERSATIONS + " conversations, each non-empty and printable.")
          if (this.machineImplements("squad-session-snapshots", machine)) {
            return await this.machineRead(init?.signal, method, path, "squad-session-snapshots", { conversations: conversations.join(",") }, machine)
          }
          // A machine from before the batch: one read per row, as before,
          // answered in the batch's form so the console has one path.
          const snapshots: Record<string, unknown>[] = []
          for (const conversation of conversations) {
            let reply: Response
            try { reply = await this.machineRead(init?.signal, method, path, "squad-session-snapshot", { conversation }, machine) }
            catch (error) {
              // An older Session has no snapshot; any other failure fails the batch, to be read again.
              if ((error as { status?: unknown } | null)?.status === 404) continue
              throw error
            }
            if (reply.status === 404) continue
            if (!reply.ok) return reply
            const row = rowSnapshot(conversation, await reply.json())
            if (row) snapshots.push(row)
          }
          return json(200, { snapshots })
        }
        case "/v1/squad/session-bindings":
          this.only(url, path)
          return await this.machineRead(init?.signal, method, path, "squad-session-bindings", {})
        case "/v1/squad/events/head": {
          const machine = this.only(url, path, "machine").machine || this.machine
          return await this.machineRead(init?.signal, method, path, "squad-event-head", {}, machine)
        }
        case "/v1/squad/events": {
          const q = this.only(url, path, "after", "limit", "conversation", "machine")
          const machine = q.machine || this.machine
          const after = q.after ?? "0", limit = q.limit ?? "50"
          if (!/^(0|[1-9][0-9]*)$/.test(after) || !/^[1-9][0-9]*$/.test(limit) || !Number.isSafeInteger(Number(after)) || !Number.isSafeInteger(Number(limit))) {
            return this.refuse(method, path, 400, "invalid_cursor", "The squad event cursor or limit is invalid.")
          }
          if (url.searchParams.has("conversation")) {
            const conversations = squadEventConversations(url.searchParams.getAll("conversation"))
            if (!conversations) return this.refuse(method, path, 400, "bad_request", "Name at most " + MAX_SQUAD_EVENT_CONVERSATIONS + " conversations, each non-empty and printable.")
            if (this.machineImplements("squad-events.conversations", machine)) {
              return await this.machineRead(init?.signal, method, path, "squad-events.conversations",
                { after: Number(after), limit: Number(limit), conversations: conversations.join(",") }, machine)
            }
            // A machine from before the filter answers the whole log. Saying
            // so lets the feed hold it for every Session and not ask again
            // (`unfiltered`, session/skill-feed-core.ts).
            const reply = await this.machineRead(init?.signal, method, path, "squad-events", { after: Number(after), limit: Number(limit) }, machine)
            if (!reply.ok) return reply
            const page = await reply.json() as Record<string, unknown> | null
            return json(200, page && typeof page === "object" ? { ...page, unfiltered: true } : page)
          }
          return await this.machineRead(init?.signal, method, path, "squad-events", { after: Number(after), limit: Number(limit) }, machine)
        }
        case "/v1/sessions":
          if (url.searchParams.has("look")) {
            // "Read again" on a waiting card: this one row, with its screen
            // captured now (publish.go StateRow, Publisher.Look). The row
            // comes back on its own channel; the answer only says it was asked.
            const look = this.only(url, path, "look").look ?? ""
            if (!look) return this.refuse(method, path, 400, "invalid_session", "No Session was named to read again.")
            this.questionAsked = null
            return await this.askRow(init?.signal, method, path, look, unopenedMachine(init) ?? this.machine)
          }
          this.note(method, path, "local")
          return json(200, await this.initialSnapshot(init?.signal,
            new Headers(init?.headers).get("X-Clawdline-Initial-Read") === "1"))
        case "/v1/orchestrator/tasks": {
          // The list the session list's indent is computed from. Without it
          // `groupUnderRoots` has nothing to group by and returns the rows as
          // they stand, which is what a phone showed: a flat list of sessions
          // where the console on the machine itself puts each child under the
          // session that dispatched it.
          //
          // It is answered here and not asked of the machine. The machine publishes
          // the list on its machine descriptor (`tasklist.go`), the copied
          // client holds every descriptor it has opened, and `tasks()` reads
          // it back out of that. So this costs the relay nothing at all — it
          // is the same bytes the page was already holding and throwing away.
          const client = this.connected()
          if (typeof client.tasks !== "function") {
            return this.refuse(method, path, 501, "cloud_not_carried",
              "This console cannot read this machine's dispatched work.")
          }
          const list = taskList(await client.tasks(), this.machine, Math.floor(this.now() / 1000))
          this.note(method, path, "local")
          return json(200, list)
        }
        case "/v1/orchestrator/leases":
          this.only(url, path)
          return await this.machineRead(init?.signal, method, path, "coordination.leases", {})
        case "/v1/orchestrator/waits":
          this.only(url, path)
          return await this.machineRead(init?.signal, method, path, "coordination.waits", {})
        case "/v1/orchestrator/pauses":
          this.only(url, path)
          return await this.machineRead(init?.signal, method, path, "coordination.pauses", {})
        case "/v1/orchestrator/schedules":
          return await this.scheduleList(method, path, url, init?.signal ?? undefined)
        case "/v1/playbook-project": {
          const selectedSession = url.searchParams.get("session")
          if (!selectedSession) return this.refuse(method, path, 400, "bad_request", "No session was named.")
          return await this.machineRead(init?.signal, method, path, "session-snippets", { row: selectedSession })
        }
        case "/v1/snippets": {
          // The Playbook page reads reusable text for the selected machine
          // without needing an open Session. The Project still comes from
          // that machine's registered places, never from a browser path.
          if (url.searchParams.has("machine") && !url.searchParams.has("session")) {
            const machine = url.searchParams.get("machine") || this.machine
            const client = this.connected()
            if (typeof client.snippets !== "function") {
              return this.refuse(method, path, 501, "cloud_not_carried", "This console cannot read Playbooks.")
            }
            const answer = await client.snippets(undefined, { fresh: true })
            const snippets = (answer.snippets ?? []).filter((row) => row?.machine === machine)
            this.note(method, path, "relay", undefined, { word: "snippets" })
            return json(200, { snippets })
          }
          // 常用句 — the sheet a phone could not open. Both halves were true
          // at once: this machine's catalog knew the word and had no route behind
          // it, so the seam listed it in `NO_MACHINE_ROUTE` and refused the read
          // to itself rather than asking a machine that would have said
          // `unknown_command`. The sentence was honest; what it described is
          // gone.
          //
          // **The whole machine's list, and the grouping stays on the page.**
          // The wire carries no session (`cloudops`' `snippets` op), so the
          // machine cannot resolve this session's project the way the local route
          // does and the answer names none: `view/snippets-data.js`'s
          // `snippetGroups` matches each row's `project` against the session's
          // own `cwd` instead. The rows are cut to this machine's for the
          // reason the schedule list's are — the copied client merges every
          // machine's rows into one, and another machine's snippet is text this
          // session cannot even be about.
          const session = url.searchParams.get("session")
          if (!session) return this.refuse(method, path, 400, "bad_request", "No session was named.")
          const client = this.connected()
          if (typeof client.snippets !== "function") {
            return this.refuse(method, path, 501, "cloud_not_carried",
              "This console cannot read this machine's snippets.")
          }
          const answer = await client.snippets({ machine: this.machine, session }, { fresh: true })
          const snippets = (answer.snippets ?? []).filter((row) => row?.machine === this.machine)
          const word: CarriedWord = "snippets"
          this.note(method, path, "relay", undefined, { word })
          return json(200, { snippets })
        }
        case "/v1/transcript": {
          const session = url.searchParams.get("session")
          if (!session) return this.refuse(method, path, 400, "bad_request", "No session was named.")
          if (isUnopenedRead(init) && !url.searchParams.has("after") && !url.searchParams.has("view")) {
            // The voice copilot, asking about a Session other than the opened
            // one (`unopened-read.ts`): its current execution, verified, read
            // as that execution's own — never the opened Session's held page.
            // On a page showing every machine the Session's own machine is named.
            const machine = unopenedMachine(init) ?? this.machine
            const target = await this.options.resolveSession?.(machine, session)
            const client = this.connected()
            if (!target || target.machineID !== machine || target.sessionID !== session || !client.readForGeneration) {
              return this.refuse(method, path, 409, "execution_target_required", "This Session's current execution cannot be verified.")
            }
            // An earlier page (`before=`) is read the same way: the copilot's
            // recap pages back through the Session's whole conversation.
            const beforeRaw = url.searchParams.get("before")
            const before = historyCursor(beforeRaw)
            if (beforeRaw !== null && !before) return this.refuse(method, path, 400, "invalid_cursor", "Invalid transcript cursor.")
            const body = await client.readForGeneration(target, "transcript",
              { limit: CLOUD_TRANSCRIPT_LIMIT, ...(before ? { before } : {}) }, init?.signal ?? undefined)
            this.note(method, path, "relay", undefined, { word: "transcript" })
            return json(200, transcriptPage(body, session))
          }
          const view = url.searchParams.get("view")
          if (view?.startsWith("tool-v1:") || view?.startsWith("tool-v1z:") || view?.startsWith("entry-v1:") || view?.startsWith("entry-v1z:")) {
            const body = await this.connected().readForGeneration!(await this.coherentSession(session, init?.signal),
              "transcript", { limit: CLOUD_TRANSCRIPT_LIMIT, view }, init?.signal ?? undefined)
            this.note(method, path, "relay", undefined, { word: "transcript" })
            return json(200, body)
          }
          // An appended read (`after=`) is the daemon's own: this seam answers
          // from its held page, which is not "only what was appended", so it
          // says no and the page reads whole. Pages from here never carry
          // `nextAfter`, so a page only asks this of a daemon it reaches itself.
          if (url.searchParams.has("after")) {
            return this.refuse(method, path, 501, "cloud_not_carried", "Appended transcript reads are not carried over Clawdline Cloud.")
          }
          const beforeRaw = url.searchParams.get("before")
          const before = historyCursor(beforeRaw)
          if (beforeRaw !== null && !before) return this.refuse(method, path, 400, "invalid_cursor", "Invalid transcript cursor.")
          if (before) {
            const revision = url.searchParams.get("revision") || undefined
            const client = this.connected()
            if (this.options.classicStatus ? !client.transcriptPageForGeneration : !client._read) {
              return this.refuse(method, path, 501, "cloud_not_carried", "This console cannot read earlier messages.")
            }
            const body = this.options.classicStatus
              ? await client.transcriptPageForGeneration!(await this.coherentSession(session, init?.signal), before, init?.signal ?? undefined, revision)
              : await client._read?.({ machine: this.machine, session }, "transcript",
                { limit: CLOUD_TRANSCRIPT_LIMIT, before, ...(revision ? { revision } : {}), priority: "foreground" },
                `transcript.before.${before}${revision ? `.revision.${revision}` : ""}`, undefined, { signal: init?.signal ?? undefined })
            const page = transcriptPage(body, session)
            this.note(method, path, "relay", undefined, { word: "transcript" })
            return json(200, page)
          }
          // `cache: "no-store"` is a caller that must see the machine's answer
          // now: a failed send's "try again" checks the words did not arrive
          // after all before it types them a second time (`session/send.ts`).
          const fresh = init?.cache === "no-store" || init?.cache === "reload" || init?.cache === "no-cache"
          const { page, reused } = await this.transcript(session, fresh, init?.signal)
          // One of the three words this file carries itself — the others are
          // the schedule list and the snippet list above; the rest are the
          // writer's. Typed against the table so that dropping it from
          // `CARRIED` is a compile error here rather than a silent
          // disagreement.
          const word: CarriedWord = "transcript"
          this.note(method, path, reused ? "cache" : "relay", undefined, { word })
          return json(200, page)
        }
        case "/v1/health": {
          // The console's light asks this every fifteen seconds. The relay
          // socket and the chosen machine are two subjects: a live socket can
          // hold only a stale retained row for a machine that is gone. Health
          // is therefore successful only when the account list currently
          // measures this machine as current. A non-current row is a typed
          // refusal, so the header cannot call the relay's own line "live" on
          // behalf of a machine whose Session list is still waiting.
          const client = this.connected()
          if (typeof client.machines !== "function") {
            return this.refuse(method, path, 503, "machine_freshness_unavailable",
              "This console cannot measure whether the chosen machine is current.")
          }
          const answer = await client.machines()
          const machine = answer.machines.find((row) => row.id === this.machine)
          if (!machine) {
            return this.refuse(method, path, 503, "machine_not_reported",
              "The chosen machine has not reported to this account.")
          }
          if (machine.freshness !== "current") {
            const code = machine.freshness === "stale" ? "machine_stale" : "machine_freshness_unknown"
            return this.refuse(method, path, 503, code,
              "The chosen machine is not currently reporting through Clawdline Cloud.")
          }
          const app = machineApp(client, this.machine)
          const health: Health = {
            at: Math.floor(this.now() / 1000),
            authed: true,
            ok: true,
            password: false,
            served_by: "cloud-machine-via-relay",
            ...app,
            // The version rides on the machine's own orch/ descriptor. Until
            // that has arrived the version is not known yet, which is not the
            // same as a machine that publishes none.
            ...(app.version === undefined && !machineDescribed(client, this.machine) ? { version_pending: true } : {}),
          }
          this.note(method, path, "local")
          return json(200, health)
        }
        case "/v1/update":
          this.only(url, path)
          return await this.machineRead(init?.signal, method, path, "update", {})
        case "/v1/push/key": {
          // The first request of a registration, and the one the whole
          // feature stopped on: a phone that pressed "notify me" got as far
          // as the iOS permission dialog and then asked for this, which was
          // refused here as a route this console does not carry. The three
          // requests that follow it are writes and are `relay-writer.ts`'s.
          const client = this.connected()
          if (typeof client.pushKey !== "function") {
            return this.refuse(method, path, 501, "cloud_not_carried",
              "This console cannot ask this machine for a notification key.")
          }
          const key = await client.pushKey()
          this.note(method, path, "relay", undefined, { word: "push-key" })
          return json(200, key)
        }
        case "/v1/board": {
          const q = this.only(url, path, "project", "item")
          return await this.machineRead(init?.signal, method, path, "board", {
            project: q.project ?? "", item: q.item ?? "",
          })
        }
        case "/v1/work/proposals": {
          const q = this.only(url, path, "project")
          return await this.machineRead(init?.signal, method, path, "work.proposals", { project: q.project ?? "" })
        }
        case "/v1/work/decisions": {
          this.only(url, path)
          return await this.machineRead(init?.signal, method, path, "work.decisions", {})
        }
        case "/v1/work/digests": {
          const q = this.only(url, path, "kind")
          return await this.machineRead(init?.signal, method, path, "work.digests", { kind: q.kind ?? "" })
        }
        case "/v1/work/v2/items": {
          const q = this.only(url, path, "project", "status", "q", "cursor", "view")
          if (q.view && q.view !== "cards-v1") return this.refuse(method, path, 400, "bad_request", "Unknown board query field.")
          let project = q.project ?? ""
          if (project) {
            const client = this.connected()
            if (typeof client._place !== "function") {
              throw Object.assign(new Error("the Cloud client cannot resolve this Project"), {
                code: "cloud_not_carried", status: 501,
              })
            }
            const place = client._place(project)
            if (place.machine !== this.machine) {
              throw Object.assign(new Error("this Project belongs to another machine"), {
                code: "cloud_project_machine_mismatch", status: 409,
              })
            }
            project = place.id
          }
          // A new word keeps the old exact-key decoders untouched. Unknown
          // capability uses the legacy read; a later live descriptor can opt in.
          if (q.view === "cards-v1" && this.machineImplements("work.v2.cards")) {
            return await this.machineRead(init?.signal, method, path, "work.v2.cards", {
              project, status: q.status ?? "open", query: q.q ?? "", ...(q.cursor ? { cursor: q.cursor } : {}),
            })
          }
          // Keep the first page's older body exact: daemons from before Board
          // pagination reject an extra empty cursor instead of ignoring it.
          if (q.status !== undefined || q.q !== undefined) {
            return await this.machineRead(init?.signal, method, path, "work.v2.search", {
              project, status: q.status ?? "open", query: q.q ?? "",
              ...(q.cursor ? { cursor: q.cursor } : {}),
            })
          }
          return await this.machineRead(init?.signal, method, path, "work.v2.items", {
            project, ...(q.cursor ? { cursor: q.cursor } : {}),
          })
        }
        case "/v1/work/v2/proposals": {
          const q = this.only(url, path, "state")
          return await this.machineRead(init?.signal, method, path, "work.v2.proposals", { state: q.state ?? "" })
        }
        case "/v1/projects": {
          // This daemon's Project catalog, which the Projects page reads as
          // its `board` (`legacy/projects-bridge.ts`); the Swift app's
          // `board` is the different, older reading above.
          this.only(url, path)
          return await this.machineRead(init?.signal, method, path, "projects", {})
        }
        case "/v1/project-folders": {
          const q = this.only(url, path, "path", "machine")
          return await this.machineRead(init?.signal, method, path, "project-folders", { path: q.path ?? "" }, q.machine || undefined)
        }
        case "/v1/personas": {
          // The built-in personas a start may name (docs/personas.md). A
          // machine whose descriptor does not list the word is a daemon from
          // before them, and the copied client refuses the read before it
          // leaves (`_unsupportedRefusal`: `cloud_machine_unsupported`, or
          // `cloud_feature_unavailable` from a Mac), so the start sheet hears
          // "none" now rather than at the read timeout.
          //
          // `?machine=` is the start sheet's, for a Session being started on a
          // machine other than the one this page reads: the roles offered have
          // to be the roles the machine that will run it knows. It is the same
          // naming `/v1/places` takes for that sheet's Projects.
          const q = this.only(url, path, "machine", "view")
          const machine = q.machine || this.machine
          if (q.view && q.view !== "display-v1") return this.refuse(method, path, 400, "invalid_persona_view", "Use display-v1 and a SHA-256 catalog version.", "http.f5873bd0885dfca2")
          const client = await this.connectedFor(init?.signal)
          const descriptor = descriptorObject(descriptorObject(client?.orchestratorSnapshots?.get(machine))?.machine)
          if (q.view !== "display-v1" || descriptor?.persona_display_v1 !== true) {
            return await this.machineRead(init?.signal, method, path, "personas", {}, machine)
          }
          const scope = client?.account && client.deviceID ? JSON.stringify([client.account, client.deviceID, machine]) : null
          const ask = (fields: Record<string, unknown>) => this.machineRead(init?.signal, method, path, "personas", fields, machine)
          let response: Response
          try { response = await readPersonaDisplay(ask, scope, init?.signal) }
          catch (error) {
            if (!init?.signal?.aborted && ["malformed_read", "unknown_command"].includes(failureCode(error)))
              return await this.machineRead(init?.signal, method, path, "personas", {}, machine)
            throw error
          }
          if (!response.ok && !init?.signal?.aborted) {
            const body = await response.clone().json().catch(() => null) as { error?: string; code?: string } | null
            if (["malformed_read", "unknown_command"].includes(body?.error ?? body?.code ?? ""))
              return await this.machineRead(init?.signal, method, path, "personas", {}, machine)
          }
          return response
        }
        // Project settings sync (docs/project-sync.md): this machine's offer,
        // one offered project in full, and what this machine mirrors.
        case "/v1/project-sync/manifest":
          this.only(url, path)
          return await this.machineRead(init?.signal, method, path, "project-manifest", {})
        case "/v1/project-sync/entry": {
          const q = this.only(url, path, "repo")
          return await this.machineRead(init?.signal, method, path, "project-entry", { repo: q.repo ?? "" })
        }
        case "/v1/project-sync/mirror":
          this.only(url, path)
          return await this.machineRead(init?.signal, method, path, "project-mirror", {})
        case "/v1/strings": {
          // The words are the bundle's own file, not the machine's (`cloud/strings.ts`):
          // they belong to the screen and the screen is here. An empty answer
          // is not a failure — the console has built-in English and uses it —
          // but it is a degradation, and the seam log says so by name rather
          // than looking like a catalog that happened to be empty.
          const words = this.options.strings ? await this.options.strings() : {}
          this.note(method, path, "local", Object.keys(words).length ? undefined : "no_catalog")
          return json(200, words)
        }
        default:
          return this.refuse(method, path, 501, "cloud_not_carried", this.notCarried(method, path))
      }
    } catch (error) {
      seen.error = error
      if (error instanceof AbandonedRead) {
        // A fetch whose signal fired rejects; it does not answer.
        this.note(method, path, "unanswered", error.code, { word: error.word })
        throw error
      }
      const failure = error as { code?: unknown; status?: unknown; message?: unknown }
      const code = typeof failure?.code === "string" ? failure.code : "cloud_failed"
      const message = typeof failure?.message === "string" ? failure.message : String(error)
      if (UNANSWERED.has(code) || error instanceof NotConnected) {
        this.note(method, path, "unanswered", code)
        throw new TypeError(`${code}: ${message}`)
      }
      const status = typeof failure?.status === "number" && failure.status >= 400 && failure.status < 600 ? failure.status : 502
      const version = MACHINE_LACKS_WORD.has(code) && this.client ? machineApp(this.client, this.machine).version : undefined
      return this.refuse(method, path, status, code, message, authenticatedRefusalKey(error), version)
    }
  }

  private async scheduleList(method: string, path: string, url: URL, signal?: AbortSignal): Promise<Response> {
    // The list under the session list, which on a phone drew nothing at
    // all: the word was in `DEFERRED` with a sentence saying schedules
    // were not read over Cloud yet, and the machine had been answering it
    // the whole time. The sentence was what had stopped being true.
    //
    // Unlike the task list this is asked of the machines (`schedules` is
    // a word, and this daemon publishes no schedules on its descriptor).
    //
    // **Every machine's rows, each with its machine.** This answer used
    // to be cut to this machine's rows, because a row from another
    // machine was a schedule this page could not open, edit or run. It
    // can now: each action names the row's machine (`?machine=`, below
    // and in `relay-writer.ts`), and a schedule is chosen onto a machine
    // and moved between them from this list (docs/schedules.md). A
    // person with a Mac and a Linux machine sees both machines'
    // schedules without switching the whole console.
    const query = this.only(url, path, "machine")
    // A paused or renewing line waits for its successor, as one
    // schedule's read does (`machineRead`). This list threw
    // `NotConnected` instead, which `jsonFetch` spells `offline`: a
    // phone that came back to the page before its line did drew every
    // machine on the account as offline or unreadable, the online Mac
    // included, and asked again only a minute later.
    const client = await this.connectedFor(signal)
    if (signal?.aborted) throw new AbandonedRead("schedules")
    if (!client) {
      return this.refuse(method, path, 503, "cloud_reconnecting",
        "This page's Cloud connection is renewing or reconnecting; the machine was not asked.")
    }
    if (typeof client.schedules !== "function") {
      return this.refuse(method, path, 501, "cloud_not_carried",
        "This console cannot read this machine's schedules.")
    }
    const options = { fresh: true, ...(query.machine ? { machine: query.machine } : {}), ...(signal ? { signal } : {}) }
    const answer = await abandonable(client.schedules(options), signal, "schedules")
    // **A resolved answer is not every machine's answer.** The read fans
    // out and settles as long as one machine replied, so a machine that
    // refused, timed out or was never asked would otherwise come back as
    // a machine with no schedules. Each is named instead, with its code,
    // and the page draws it as a machine it could not read — never as an
    // empty list (`pages/schedules.tsx`). Only the typed code goes out:
    // the failure object is the copied client's and is not JSON.
    const unanswered = [
      ...(answer.unanswered ?? []).flatMap((row) => typeof row?.machine === "string" && row.machine
        ? [{ machine: row.machine, label: row.label ?? row.machine, code: failureCode(row.error) }]
        : []),
      ...(answer.unconfirmed ?? []).map((machine) => ({ machine, label: machine, code: "cloud_read_unavailable" })),
    ]
    const schedules = (answer.schedules ?? []).filter((row) => typeof row?.machine === "string" && row.machine &&
      (!query.machine || row.machine === query.machine))
    // Typed against the table, as `transcript` below is: dropping it
    // from `CARRIED` is a compile error here rather than a silent
    // disagreement.
    const word: CarriedWord = "schedules"
    this.note(method, path, "relay", undefined, { word })
    return json(200, { schedules, at: answer.at || Math.floor(this.now() / 1000), unanswered })
  }

  /** The stream `FleetStore` follows: a `sessions` frame whenever this machine's rows change. */
  stream(): StreamTransport {
    return {
      open: (_url: string, handlers: StreamHandlers): StreamHandle => {
        const stream: OpenStream = { handlers, off: null, queued: false }
        this.streams.add(stream)
        this.bind(stream)
        if (this.client && this.client.ready !== false) handlers.onOpen?.()
        return {
          close: () => {
            stream.off?.()
            stream.off = null
            this.streams.delete(stream)
          },
        }
      },
    }
  }

  /**
   * This machine's rows as `/v1/sessions` would answer them.
   *
   * Empty is believed only once the machine has published its inventory
   * marker and is not still sending its rows: before that, an empty list is
   * "not arrived yet", and the scan says so, as a daemon's incomplete scan
   * does. `CloudClient` keeps that distinction in `recovering` and in the
   * marker; this is where it becomes the console's `emptyAuthoritative`.
   */
  async snapshot(): Promise<SessionsSnapshot> {
    return (await this.snapshotReading()).snapshot
  }

  /**
   * The first list is one level snapshot, not every retained row as it arrives.
   *
   * A Cloud machine publishes each Session on its own channel and publishes an
   * inventory marker after the pass. On a new browser connection the retained
   * channels arrive separately, so handing every intermediate answer to React
   * makes an existing fleet appear one row at a time. The marker already says
   * how many rows make up the pass; wait until all of them are held, then hand
   * the first answer over once. Later stream frames remain incremental.
   *
   * `ClawdlineClient` supplies the request's existing AbortSignal. If an older
   * machine never publishes a marker, that signal ends the wait at the normal
   * request deadline and the best partial reading is returned. No second clock
   * or retry policy is introduced here.
   */
  private async initialSnapshot(signal?: AbortSignal | null, initial = false): Promise<SessionsSnapshot> {
    if (this.initialSnapshotDelivered) {
      if (this.options.statusList) return this.snapshot()
      // Remounting the list is another view of the same relay reading. Only a
      // person's refresh asks the machine again, unless the held pass is
      // incomplete and a restatement could recover missing rows.
      if (initial) {
        const held = await this.snapshot()
        if (held.scan.complete) return held
      }
      // A person's refresh is a new question about the machine, not a read of
      // the relay's retained rows. Those rows may omit a quiet Session after
      // relay eviction. The connection's recovery asks once; ask again here.
      const previousGeneration = this.statusSnapshotGeneration()
      const response = await this.machineRead(signal, "GET", "/v1/sessions", "sessions.snapshot", {})
      const stated = await response.json().catch(() => null) as
        { sessions?: unknown; complete?: unknown; snapshot_generation?: unknown } | null
      if (this.options.classicStatus && signal && stated?.complete === true &&
        Array.isArray(stated.sessions) && stated.sessions.every((id) => typeof id === "string")) {
        // A machine that names the pass it stated is confirmed by a marker
        // naming that pass, even the one already held: the pass id hashes the
        // set, so an unchanged set never produces a new one. An older machine
        // names none, and only a pass newer than the held one can confirm it.
        const confirmed = typeof stated.snapshot_generation === "string" && /^[0-9a-f]{32}$/u.test(stated.snapshot_generation)
          ? { pass: stated.snapshot_generation } : { after: previousGeneration }
        return this.waitForStatedSessions(new Set(stated.sessions as string[]), signal, confirmed)
      }
      return this.snapshot()
    }
    if (!signal) return this.snapshot()
    if (!this.initialSnapshotFlight) {
      this.initialSnapshotFlight = this.waitForInitialSnapshot(signal).finally(() => {
        this.initialSnapshotDelivered = true
        this.initialSnapshotFlight = null
      })
    }
    return this.initialSnapshotFlight
  }

  private statusSnapshotGeneration(): string | null {
    const marker = this.client?.statusSnapshots?.get(JSON.stringify([this.machine, SESSION_INVENTORY_ID])) as
      { payload?: { snapshot_generation?: unknown } } | undefined
    return typeof marker?.payload?.snapshot_generation === "string" ? marker.payload.snapshot_generation : null
  }

  /** A snapshot command can answer before its ss/ envelopes reach this browser. */
  private waitForStatedSessions(ids: Set<string>, signal: AbortSignal,
    confirmed: { pass: string } | { after: string | null }): Promise<SessionsSnapshot> {
    return new Promise((resolve, reject) => {
      let finished = false
      let checking = false
      let again = false
      const stream = this.stream().open("/v1/events", {
        onFrame: (event) => { if (event === "sessions" || event === "message") void check() },
      })
      const finish = (answer: SessionsSnapshot) => {
        if (finished) return
        finished = true
        signal.removeEventListener("abort", aborted)
        stream.close()
        resolve(answer)
      }
      const fail = (error: unknown) => {
        if (finished) return
        finished = true
        signal.removeEventListener("abort", aborted)
        stream.close()
        reject(error)
      }
      const check = async () => {
        if (finished) return
        if (checking) { again = true; return }
        checking = true
        try {
          do {
            again = false
            const reading = await this.snapshotReading(true)
            if (reading.snapshot.scan.complete &&
              ("pass" in confirmed ? this.statusSnapshotGeneration() === confirmed.pass
                : confirmed.after === null || this.statusSnapshotGeneration() !== confirmed.after) &&
              reading.snapshot.sessions.length === ids.size &&
              reading.snapshot.sessions.every((row) => ids.has(row.id))) {
              finish(reading.snapshot)
              return
            }
          } while (again && !finished)
        } catch (error) { fail(error) }
        finally { checking = false }
      }
      const aborted = () => { void this.snapshot().then(finish, fail) }
      signal.addEventListener("abort", aborted, { once: true })
      void check()
    })
  }

  private waitForInitialSnapshot(signal: AbortSignal): Promise<SessionsSnapshot> {
    if (signal.aborted) return this.snapshot()
    return new Promise<SessionsSnapshot>((resolve, reject) => {
      let latest: SessionsSnapshot | null = null
      let checking = false
      let checkAgain = false
      let finished = false
      let handle: StreamHandle | null = null

      const clean = () => {
        signal.removeEventListener("abort", aborted)
        handle?.close()
      }
      const finish = (snapshot: SessionsSnapshot) => {
        if (finished) return
        finished = true
        clean()
        resolve(snapshot)
      }
      const fail = (cause: unknown) => {
        if (finished) return
        finished = true
        clean()
        reject(cause)
      }
      const check = async () => {
        if (finished) return
        if (checking) {
          checkAgain = true
          return
        }
        checking = true
        try {
          do {
            checkAgain = false
            const reading = await this.snapshotReading()
            latest = reading.snapshot
            if (reading.settled) {
              finish(reading.snapshot)
              return
            }
          } while (checkAgain && !finished)
        } catch (cause) {
          fail(cause)
        } finally {
          checking = false
        }
      }
      const aborted = () => {
        if (latest) finish(latest)
        else void this.snapshot().then(finish, fail)
      }

      signal.addEventListener("abort", aborted, { once: true })
      handle = this.stream().open("/v1/events", {
        onFrame: (event) => {
          if (event === "sessions" || event === "message") void check()
        },
      })
      void check()
    })
  }

  private presentationsForPass(pass: string, expectedCount: number | null,
    expected: readonly PresentationWant[] | null = null): Promise<MachineListPresentation[] | null> {
    const now = this.now()
    const held = this.presentationRead
    if (held?.pass === pass && held.until > now) return held.promise
    const promise = Promise.resolve().then(() => this.options.listPresentations?.(this.machine, expectedCount, expected) ?? null)
      .catch(() => null)
    const reading = { pass, until: now + 60_000, promise }
    this.presentationRead = reading
    void promise.then((rows) => {
      // Without a signed marker there is no count to certify a partial read.
      // Keep checking while the person is on this machine; one row is not the
      // whole list merely because it was the first row to arrive.
      // A count is not the set: rows held for a Session that has since closed
      // made up the number while a newly opened one had no title at all.
      if (this.presentationRead === reading && (!rows || expectedCount === null || rows.length < expectedCount ||
        !presentsEvery(rows, expected)))
        reading.until = this.now() + 5_000
    })
    return promise
  }

  private async projectedReading(client: CloudReadClient, fresh = false): Promise<{ snapshot: SessionsSnapshot; settled: boolean } | null> {
    if (!this.options.classicStatus || !this.options.machineProjection) return null
    let projection: MachineSessionProjection
    try { projection = await this.options.machineProjection(this.machine, fresh) } catch { return null }
    if (projection.kind !== "ready" && !projection.rows?.length) return null
    const projectedRows = projection.rows ?? []
    const pass = String(projection.snapshotGeneration ?? "") + ":" +
      String(projection.kind === "ready" ? projection.presentationGeneration ?? "" : "")
    const presentations = projectedRows.length && this.options.listPresentations
      ? await this.presentationsForPass(pass, projectedRows.length,
        projectedRows.map((row) => ({ sessionID: row.destination.sessionID, executionGeneration: row.destination.executionGeneration })))
      : null
    const byExecution = new Map((presentations ?? []).map((row) =>
      [this.machine + "\u0000" + row.destination.sessionID + "\u0000" + row.destination.executionGeneration, row]))
    const missingTitles = projectedRows.some((row) => !byExecution.has(this.machine + "\u0000" +
      row.destination.sessionID + "\u0000" + row.destination.executionGeneration))
    const machineRows: CloudRow[] = projectedRows.map((row) => {
      const presentation = byExecution.get(this.machine + "\u0000" + row.destination.sessionID + "\u0000" +
        row.destination.executionGeneration)
      const status = presentation?.status?.state === row.state ? presentation.status : undefined
      const { identity: _displayIdentity, ...displayStatus } = status ?? {}
      return { ...displayStatus, sessionBinding: presentation?.status?.identity,
        id: row.destination.sessionID, session: row.destination.sessionID,
        // The signed projection and this presentation name the same execution.
        // Its conversation id stays valid while their activity states cross in
        // flight; dropping it here makes the Session work fold say no message
        // was sent and suppresses the Board read until a later list pass.
        ...(presentation?.status?.sessionId ? { sessionId: presentation.status.sessionId } : {}),
        machine: this.machine, identity: { machine: this.machine, session: row.destination.sessionID }, execution_generation: row.destination.executionGeneration,
        running_agent_count: row.runningAgentCount, agent_count_unknown: row.agentCountUnknown,
        context_percent: row.contextPercent ?? displayStatus.context_percent,
        parent_session_id: row.parentSessionID,
        machine_scope: row.machineScope === true, coordinator_bound: row.coordinatorBound === true,
        label: presentation?.title ?? row.destination.sessionID, cwd: presentation?.cwd, project_key: presentation?.projectKey,
        bot_dispatch: presentation?.botDispatch,
        icon: presentation?.icon, assistant: row.assistant ?? presentation?.assistant, backend: row.backend ?? (presentation?.status?.identity === "protocol" && (presentation.assistant === "antigravity" || presentation.assistant === "grok") ? "owned" : undefined), state: row.state,
        source: { freshness: row.freshness === "current" ? "current" : "unverified",
          observed_at: row.observedAt / 1000 } }
    })
    const whole = projection.kind === "ready" && projection.complete && !missingTitles
    const absence = this.absence(client)
    const sessions = machineRows.filter((row) => {
      const id = String(row.session ?? row.id ?? "")
      const source = row.source as { freshness: string; observed_at: number }
      // The held fleet pass can be up to `STATUS_FRESH_MS` older than the
      // marker this page holds, and a Session closed since is still in it.
      if (absence.leftOut(id, source.observed_at)) return false
      const closedAt = this.closedAt.get(id)
      if (closedAt === undefined) return true
      if (source.freshness === "current" && source.observed_at > closedAt) {
        this.closedAt.delete(id)
        return true
      }
      absence.closed.push(id)
      return false
    }).map((row) => consoleRow(this.withOpenedMenu(client, this.withProviderWork(client, row))))
    if (whole) {
      const present = new Set(machineRows.map((row) => String(row.session ?? row.id ?? "")))
      for (const id of this.closedAt.keys()) if (!present.has(id)) this.closedAt.delete(id)
    }
    this.generation += 1
    const snapshot: SessionsSnapshot = {
      at: Math.floor((projection.observedAt ?? this.now()) / 1000),
      scan: { complete: whole, completed: { complete: whole, sequence: this.generation },
        emptyAuthoritative: whole, epoch: this.epoch, generation: this.generation, provenance: "cloud" },
      sessions,
      ...absence.claims(),
    }
    if (whole) {
      if (this.listRetryTimer) clearTimeout(this.listRetryTimer)
      this.listRetryTimer = null
      this.listRetryMs = 5_000
    } else if (!this.listRetryTimer && this.streams.size) {
      this.listRetryTimer = setTimeout(() => {
        this.listRetryTimer = null
        this.listRetryMs = Math.min(this.listRetryMs * 2, 60_000)
        for (const stream of this.streams) this.queueFrame(stream)
      }, this.listRetryMs)
    }
    return { snapshot, settled: sessions.length > 0 || whole }
  }

  /**
   * What this page can say about absence beside a reading's rows
   * (`AbsenceClaims`, `core/src/fleet-accept.ts`): the fresh, complete ss/
   * marker's Session set and when the machine took it, and the Sessions this
   * page closed. A list keeps a row a partial or older reading leaves out;
   * these are what take a closed Session off it anyway.
   */
  private absence(client: CloudReadClient): {
    leftOut(id: string, observedAt: unknown): boolean
    closed: string[]
    claims(): { inventory?: { at: number; sessions: string[] }; closed?: string[] }
  } {
    const marker = client.statusSnapshots?.get(JSON.stringify([this.machine, SESSION_INVENTORY_ID])) as
      | { payload?: { at?: unknown; complete?: unknown; inventory?: { version?: unknown; sessions?: unknown } } } | undefined
    const meta = marker?.payload
    const ids = meta?.inventory?.sessions
    const at = Number(meta?.at)
    const inventory = meta?.complete === true && meta.inventory?.version === 1 && Array.isArray(ids) &&
      ids.every((id) => typeof id === "string" && !!id) && Number.isFinite(at) &&
      Math.abs(this.now() / 1000 - at) <= STATUS_MARKER_FRESH_S
      ? { at, sessions: ids as string[] } : undefined
    const closed: string[] = []
    return {
      closed,
      leftOut: (id, observedAt) => !!inventory && !inventory.sessions.includes(id) &&
        !(typeof observedAt === "number" && observedAt > inventory.at),
      claims: () => ({ ...(inventory ? { inventory } : {}), ...(closed.length ? { closed } : {}) }),
    }
  }

  private async snapshotReading(fresh = false): Promise<{ snapshot: SessionsSnapshot; settled: boolean }> {
    if (this.options.statusList) {
      const status = this.options.statusList()
      this.generation += 1
      return {
        snapshot: {
          at: Math.floor(status.at / 1000),
          scan: {
            complete: status.complete,
            completed: { complete: status.complete, sequence: this.generation },
            emptyAuthoritative: false,
            epoch: this.epoch,
            generation: this.generation,
            provenance: "cloud",
          },
          sessions: [],
        },
        settled: true,
      }
    }
    const client = this.connected()
    const projected = await this.projectedReading(client, fresh)
    if (projected) return projected
    const all = await client.sessions()
    this.sayDrift()
    const recovering = (all.scan.recovering ?? []).includes(this.machine)
    const failed = (all.scan.failures ?? []).some((f) => f.machine === this.machine)
    const statusMarker = client.statusSnapshots?.get(JSON.stringify([this.machine, SESSION_INVENTORY_ID])) as
      | { payload?: { at?: unknown; complete?: unknown; snapshot_generation?: unknown;
        inventory?: { version?: unknown; sessions?: unknown } } } | undefined
    const statusIDs = statusMarker?.payload?.complete === true && statusMarker.payload.inventory?.version === 1 &&
      Array.isArray(statusMarker.payload.inventory.sessions)
      ? statusMarker.payload.inventory.sessions.filter((id): id is string => typeof id === "string" && !!id) : null
    const inventory = client.sessionInventoryByMachine?.get(this.machine)
    const inventoryKeys = inventoryRowKeys(inventory)
    let expected: Set<string> | null = this.options.classicStatus
      ? statusIDs === null ? null : new Set(statusIDs.map((id) => this.machine + "\u0000" + id))
      : inventoryKeys ? new Set(inventoryKeys) : null
    const hasInventory = this.options.classicStatus ? expected !== null : inventory !== undefined
    let newerFleetRows = false
    const newerFleetExecutions = new Map<string, string>()
    if (this.options.classicStatus && expected && typeof statusMarker?.payload?.at === "number" &&
      Number.isFinite(statusMarker.payload.at)) {
      const markerAt = Number(statusMarker!.payload!.at) * 1000
      for (const row of this.options.fleetPresentations?.(this.machine) ?? []) {
        const projection = row.projection
        if (projection?.freshness !== "current" || projection.observedAt <= markerAt ||
          projection.destination.machineID !== this.machine ||
          projection.destination.sessionID !== row.destination.sessionID ||
          projection.destination.executionGeneration !== row.destination.executionGeneration) continue
        const key = this.machine + "\u0000" + row.destination.sessionID
        newerFleetExecutions.set(row.destination.sessionID, row.destination.executionGeneration)
        if (!expected.has(key)) {
          expected.add(key)
          newerFleetRows = true
        }
      }
    }
    const machineRows = all.sessions.filter((row) => {
      if (row.machine !== this.machine) return false
      if (!this.options.classicStatus) return true
      const id = typeof row.session === "string" ? row.session : row.id
      if (typeof id !== "string" || !expected?.has(this.machine + "\u0000" + id)) return false
      const status = client.statusSnapshots?.get(JSON.stringify([this.machine, id])) as
        | { payload?: { execution_generation?: unknown } } | undefined
      return typeof status?.payload?.execution_generation === "string" &&
        row.execution_generation === status.payload.execution_generation
    })
    for (let index = machineRows.length - 1; index >= 0; index--) {
      const row = machineRows[index]
      const id = typeof row.session === "string" ? row.session : row.id
      const newer = typeof id === "string" ? newerFleetExecutions.get(id) : undefined
      if (newer && row.execution_generation !== newer) {
        machineRows.splice(index, 1)
        newerFleetRows = true
      }
    }
    let recoveredFromList = false
    if (this.options.classicStatus && this.options.listPresentations &&
      (!expected || machineRows.length < expected.size)) {
      const pass = String(statusMarker?.payload?.snapshot_generation ?? "") + ":" +
        String((statusMarker?.payload as { presentation_generation?: unknown } | undefined)?.presentation_generation ?? "")
      const presentations = await this.presentationsForPass(pass, expected?.size ?? null,
        expected ? [...expected].map((key) => ({ sessionID: key.slice(this.machine.length + 1) })) : null)
      if (!expected && presentations?.length) {
        expected = new Set(presentations.map((row) => this.machine + "\u0000" + row.destination.sessionID))
      }
      recoveredFromList = !!presentations?.length
      const held = new Set(machineRows.map((row) => this.machine + "\u0000" + (row.session ?? row.id)))
      for (const presentation of presentations ?? []) {
        const target = presentation.destination
        const key = this.machine + "\u0000" + target.sessionID
        if (target.machineID !== this.machine || !expected?.has(key) || held.has(key)) continue
        const status = client.statusSnapshots?.get(JSON.stringify([this.machine, target.sessionID])) as
          | { payload?: { snapshot_generation?: unknown; execution_generation?: unknown;
            machine_id?: unknown; session_id?: unknown; state?: unknown; assistant?: unknown; backend?: unknown;
            parent_session_id?: unknown; last_movement_at?: unknown; last_reply_at?: unknown;
            source?: { freshness?: unknown; observed_at?: unknown } } } | undefined
        const data = status?.payload
        const signedRow = data?.machine_id === this.machine && data.session_id === target.sessionID &&
          data.execution_generation === target.executionGeneration &&
          data.snapshot_generation === statusMarker?.payload?.snapshot_generation &&
          ["current", "unverified", "missing"].includes(String(data.source?.freshness))
        const pinnedRow = presentation.projection?.freshness === "current" &&
          presentation.projection.destination.machineID === this.machine &&
          presentation.projection.destination.sessionID === target.sessionID &&
          presentation.projection.destination.executionGeneration === target.executionGeneration &&
          presentation.projection.state === presentation.status?.state &&
          (presentation.projection.snapshotGeneration?.startsWith("direct:") &&
            (typeof statusMarker?.payload?.at !== "number" ||
              presentation.projection.observedAt >= statusMarker.payload.at * 1000) ||
            presentation.projection.snapshotGeneration === statusMarker?.payload?.snapshot_generation)
        if (hasInventory && !signedRow && !pinnedRow) continue
        const { identity: _displayIdentity, ...displayStatus } = presentation.status ?? {}
        machineRows.push({ ...displayStatus, sessionBinding: presentation.status?.identity, id: target.sessionID, session: target.sessionID,
          machine: this.machine, identity: { machine: this.machine, session: target.sessionID }, execution_generation: target.executionGeneration, label: presentation.title,
          parent_session_id: signedRow && typeof data?.parent_session_id === "string"
            ? data.parent_session_id : presentation.projection?.parentSessionID,
          cwd: presentation.cwd, project_key: presentation.projectKey, icon: presentation.icon, bot_dispatch: presentation.botDispatch,
          assistant: signedRow ? data?.assistant ?? presentation.assistant : presentation.projection?.assistant ?? presentation.assistant,
          backend: (signedRow ? data?.backend : presentation.projection?.backend) ??
            (presentation.status?.identity === "protocol" && (presentation.assistant === "antigravity" || presentation.assistant === "grok") ? "owned" : undefined),
          state: signedRow ? data?.state : presentation.status?.state ?? "unknown",
          ...(signedRow ? statusActivity(data) : {}),
          source: signedRow ? data?.source : { freshness: presentation.projection?.freshness === "current" ? "current" : "unverified",
            observed_at: (presentation.projection?.observedAt ?? this.now()) / 1000 } })
        held.add(key)
      }
    }
    const target = this.options.classicStatus ? this.options.fleetTarget?.() : null
    if (target?.machineID === this.machine && expected?.has(this.machine + "\u0000" + target.sessionID) &&
      !machineRows.some((row) => (row.session ?? row.id) === target.sessionID &&
        row.execution_generation === target.executionGeneration)) {
      const presentation = this.options.fleetPresentation?.(target)
      const status = client.statusSnapshots?.get(JSON.stringify([this.machine, target.sessionID])) as
        | { payload?: { snapshot_generation?: unknown; execution_generation?: unknown;
          machine_id?: unknown; session_id?: unknown; state?: unknown; assistant?: unknown; backend?: unknown;
          parent_session_id?: unknown; last_movement_at?: unknown; last_reply_at?: unknown;
          source?: { freshness?: unknown; observed_at?: unknown } } } | undefined
      const data = status?.payload
      if (presentation?.title && data?.machine_id === this.machine && data.session_id === target.sessionID &&
        data.execution_generation === target.executionGeneration &&
        data.snapshot_generation === statusMarker?.payload?.snapshot_generation &&
        data.source?.freshness === "current") {
        // The fleet has already paid for an authorized display read and a
        // signed ss/ pass. The old Session pane still needs a row to open its
        // transcript; a missing rich s/ replay must not hide that answer.
        const { identity: _displayIdentity, ...displayStatus } = presentation.status ?? {}
        machineRows.push({ ...displayStatus, sessionBinding: presentation.status?.identity, id: target.sessionID, session: target.sessionID,
          machine: this.machine, identity: { machine: this.machine, session: target.sessionID }, execution_generation: target.executionGeneration,
          parent_session_id: typeof data.parent_session_id === "string" ? data.parent_session_id : undefined,
          label: presentation.title, cwd: presentation.cwd, project_key: presentation.projectKey, icon: presentation.icon, bot_dispatch: presentation.botDispatch,
          assistant: data.assistant ?? presentation.assistant, backend: data.backend ??
            (presentation.status?.identity === "protocol" && (presentation.assistant === "antigravity" || presentation.assistant === "grok") ? "owned" : undefined), state: data.state, source: data.source,
          ...statusActivity(data) })
      }
    }
    this.askForOpenedRow(client, machineRows)
    // The marker can arrive before another retained channel. Its id set is the
    // receipt: a marker alone is not yet the whole list it describes.
    const heldKeys = new Set(machineRows.map((row) => {
      const id = typeof row.session === "string" ? row.session : typeof row.id === "string" ? row.id : ""
      return this.machine + "\u0000" + id
    }))
    const hasEveryRow = expected === null ? !this.options.classicStatus : [...expected].every((key) => heldKeys.has(key))
    const whole = hasInventory && hasEveryRow && !newerFleetRows && !recovering && !failed
    const absence = this.absence(client)
    const sessions = machineRows.filter((row) => {
      const id = typeof row.session === "string" ? row.session : typeof row.id === "string" ? row.id : ""
      const closedAt = this.closedAt.get(id)
      if (closedAt === undefined) return true
      const source = row.source && typeof row.source === "object" && !Array.isArray(row.source)
        ? row.source as { freshness?: unknown; observed_at?: unknown }
        : null
      // Only the terminal source may reverse the earlier terminal answer. A
      // carried/unverified row is display history, never existence evidence.
      if (source?.freshness === "current" && typeof source.observed_at === "number" && source.observed_at > closedAt) {
        this.closedAt.delete(id)
        return true
      }
      absence.closed.push(id)
      return false
    }).map((row) => consoleRow(this.withOpenedMenu(client, this.withProviderWork(client, row))))
    if (whole) {
      const present = new Set(machineRows.map((row) => typeof row.session === "string" ? row.session : row.id))
      for (const id of this.closedAt.keys()) {
        if (!present.has(id)) this.closedAt.delete(id)
      }
    }
    this.generation += 1
    const snapshot: SessionsSnapshot = {
      at: all.at || Math.floor(this.now() / 1000),
      scan: {
        complete: whole,
        completed: { complete: whole, sequence: this.generation },
        emptyAuthoritative: whole,
        epoch: this.epoch,
        generation: this.generation,
        provenance: "cloud",
      },
      sessions,
      ...absence.claims(),
    }
    // The original page can show verified rich rows as they arrive. The ss/
    // marker remains the deletion barrier; a gap never claims an empty list.
    const settled = whole || failed || (this.options.classicStatus === true &&
      (hasInventory || recoveredFromList) && machineRows.length > 0)
    if (whole) {
      if (this.listRetryTimer) clearTimeout(this.listRetryTimer)
      this.listRetryTimer = null
      this.listRetryMs = 5_000
    } else if (this.options.classicStatus && !this.listRetryTimer && this.streams.size) {
      // A missing ss/ marker emits no event. Retry the still-open page with
      // backoff so a failed carrier does not leave it waiting forever.
      this.listRetryTimer = setTimeout(() => {
        this.listRetryTimer = null
        this.listRetryMs = Math.min(this.listRetryMs * 2, 60_000)
        for (const stream of this.streams) this.queueFrame(stream)
      }, this.listRetryMs)
    }
    return { snapshot, settled }
  }

  /**
   * One session's transcript, asked of the machine only when it could have
   * changed.
   *
   * The console asks every four seconds (`session/Transcript.tsx`), which is
   * right against a daemon on the same machine and wrong across the relay:
   * every ask is an envelope out and a transcript back, billed both ways. So an
   * answer is reused until the row says something moved — at once for any
   * change but the status line, after fifteen seconds for the line alone, and
   * after thirty seconds regardless. Two asks while one is in flight share it.
   *
   * A write changes that (`wrote`): the page is waiting to see what it did, so
   * the machine is asked on every poll until the answer is a different one, and
   * a `fresh` caller is never handed an answer asked before it.
   */
  async transcript(session: string, fresh = false, signal?: AbortSignal | null): Promise<{ page: TranscriptPage; reused: boolean }> {
    const started = Date.now()
    if (signal?.aborted) throw new AbandonedRead("transcript")
    const client = this.connected()
    const all = await abandonable(client.sessions(), signal, "transcript")
    if (signal?.aborted) throw new AbandonedRead("transcript")
    const sessionsMs = Date.now() - started
    const row = all.sessions.find((r) => r.machine === this.machine && (r.session ?? r.id) === session)
    const rowKey = row ? keyOf(row) : ""
    const line = row && typeof row.line === "string" ? row.line : ""
    const now = this.now()
    let held = this.transcripts.get(session)
    const before = held?.inflight
    if (held && before?.control.signal.aborted) held.stale = true
    // A read already on its way is shared — unless the caller must see an
    // answer asked after it asked (`fresh`), which that one may predate. That
    // caller waits it out and then asks anew: asking beside it is not a new
    // read, because the copied client hands a second ask for the same session
    // the answer of the first one on its way (`readKey`), and "try again"
    // would be checking the words against a transcript from before they were
    // sent (F2).
    if (before && !before.control.signal.aborted) {
      if (!fresh) return { page: await waitForTranscript(before, signal), reused: true }
      await abandonable(before.promise.catch(() => undefined), signal, "transcript")
      held = this.transcripts.get(session)
      // One asked after this caller asked may be shared: it cannot predate it.
      const newer = held?.inflight
      if (newer && newer !== before && !newer.control.signal.aborted) {
        return { page: await waitForTranscript(newer, signal), reused: true }
      }
    }
    const expecting = !!held && held.expectUntil > now && (held.answer?.signature ?? null) === held.expectFrom
    if (expecting && held?.answer && !fresh && !held.stale && rowKey === held.rowKey &&
      now - held.at < TRANSCRIPT_EXPECT_REREAD_MS) {
      return { page: held.answer, reused: true }
    }
    if (held?.answer && !fresh && !held.stale && !expecting) {
      const age = now - held.at
      const moved = rowKey !== held.rowKey
      const lineMoved = line !== held.line
      // A native user echo is delivery, not the completed model reply. Native
      // pages have no terminal line whose movement invalidates this cache.
      const native = held.answer.evidence === "structured" && held.answer.signature?.startsWith("acp:")
      if (native ? !moved && age < TRANSCRIPT_EXPECT_REREAD_MS
        : !moved && age < TRANSCRIPT_MAX_REUSE_MS && !(lineMoved && age >= TRANSCRIPT_LINE_REREAD_MS)) {
        return { page: held.answer, reused: true }
      }
    }
    if (signal?.aborted) throw new AbandonedRead("transcript")
    const entry: HeldTranscript = held ?? this.hold(session)
    const control = new AbortController()
    const promise = this.readTranscript(client, session, entry.answer, control.signal, started, sessionsMs).then((page) => {
      if (control.signal.aborted) throw new AbandonedRead("transcript")
      entry.answer = page
      entry.at = this.now()
      entry.rowKey = rowKey
      entry.line = line
      entry.stale = false
      if (entry.expectUntil && page.signature !== entry.expectFrom) entry.expectUntil = 0
      return page
    }).finally(() => {
      if (entry.inflight?.promise !== promise) return
      entry.inflight = null
      if (control.signal.aborted) entry.stale = true
    })
    const flight = { control, promise, callers: 0 }
    entry.inflight = flight
    return { page: await waitForTranscript(flight, signal), reused: false }
  }

  private async readTranscript(client: CloudReadClient, session: string, held: TranscriptPage | null,
    signal: AbortSignal, started: number, sessionsMs: number): Promise<TranscriptPage> {
    let wordsMs: number | null = null
    let pinMs: number | null = null
    let wireMs: number | null = null
    let outcome = "unknown"
    const report = () => {
      if (held) return
      try {
        const log = (client as { viewerEvents?: { record?(event: string, data: Record<string, unknown>, key?: string): unknown } }).viewerEvents
        log?.record?.("cloud.transcript.first_read", {
          machine: this.machine, session, outcome, total_ms: Date.now() - started,
          sessions_ms: sessionsMs, words_ms: wordsMs, pin_ms: pinMs, wire_ms: wireMs,
        }, "cloud.transcript.first_read|" + this.machine + "|" + session)
      } catch { /* diagnostics cannot fail a read */ }
    }
    const read = async () => {
      // A generation-pinned read names its machine. The copied client's
      // truncated remembered word list is not a refusal; its current client
      // sends the named read and the machine answers authoritatively. Waiting
      // five seconds for orch/ here only delays a cold conversation.
      const wordsStarted = Date.now()
      if (!this.options.classicStatus) await this.settledWords("transcript", signal)
      wordsMs = Date.now() - wordsStarted
      if (signal.aborted) throw new AbandonedRead("transcript")
      let body: unknown
      if (this.options.classicStatus) {
        if (!client.transcriptForGeneration) {
          throw Object.assign(new Error("Pinned Session reading is unavailable"), { code: "cloud_not_carried" })
        }
        const pinStarted = Date.now()
        const target = await this.coherentSession(session, signal)
        pinMs = Date.now() - pinStarted
        if (signal.aborted) throw new AbandonedRead("transcript")
        const wireStarted = Date.now()
        body = await client.transcriptForGeneration(target, signal, held ?? undefined)
        wireMs = Date.now() - wireStarted
      } else {
        const wireStarted = Date.now()
        body = await client.transcript({ machine: this.machine, session }, undefined, { foreground: true, signal })
        wireMs = Date.now() - wireStarted
      }
      return transcriptPage(body, session)
    }
    try {
      const page = await abandonable(read(), signal, "transcript")
      outcome = "ready"
      return page
    } catch (error) {
      outcome = failureCode(error)
      throw error
    } finally {
      report()
    }
  }

  private brokerRecordRead(url: URL, method: string, path: string, signal?: AbortSignal | null): Promise<Response> | null {
    const child = /^\/v1\/orchestrator\/tasks\/([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\/record$/u.exec(path)
    const id = child?.[1] ?? scheduleDetailID(path)
    if (!id) return null
    // The record belongs to the machine named by the list that supplied it.
    const { machine } = this.only(url, path, "machine")
    return this.machineRead(signal, method, path, child ? "child-task-record" : "schedule", { id }, machine || undefined)
  }

  /**
   * One carried read, asked of the machine this page is reading.
   *
   * Every word goes out the same way, and the answer is the route's own body:
   * a refusal from the machine's route arrives as a typed failure and is turned
   * into the same refusal a daemon on this machine's own network would have
   * sent, by the `catch` in `fetch` above. Nothing here reads the body, so a
   * page's own shape is never a thing this seam has to keep right.
   */
  private async machineRead(
    signal: AbortSignal | null | undefined,
    method: string,
    path: string,
    word: CarriedWord,
    body: Record<string, unknown>,
    machine: string = this.machine,
  ): Promise<Response> {
    const operation = word === "work.v2.session-todos" ? "todos" : word === "work.v2.human-interventions" ? "attention" : null
    const started = this.now()
    const mark = (stage: HeaderReadDiagnostic["stage"], code = "none") => {
      if (!operation) return
      const ms = Math.max(0, this.now() - started)
      recordHeaderRead({ at: this.now(), operation, stage, code: HEADER_CODES.has(code) || code === "none" ? code : "other",
        elapsed: ms < 1000 ? "<1s" : ms < 5000 ? "1-5s" : ms < 15000 ? "5-15s" : ">15s" })
    }
    const client = await this.connectedFor(signal)
    if (!client) {
      mark(signal?.aborted ? "caller_canceled" : "connection_unavailable", signal?.aborted ? "cloud_read_abandoned" : "cloud_reconnecting")
      if (signal?.aborted) throw new NotConnected()
      // Not `offline`: that is `jsonFetch`'s word for a network that failed,
      // and it put "is it still running on the machine?" under a machine that
      // was online. What is down is this page's own line, which is renewing
      // or reconnecting, and the machine was not asked.
      return this.refuse(method, path, 503, "cloud_reconnecting",
        "This page's Cloud connection is renewing or reconnecting; the machine was not asked.")
    }
    if (typeof client._machineRequest !== "function") {
      mark("read_failed", "cloud_not_carried")
      // A copied client older than the generic. Named rather than thrown:
      // this is the page refusing itself, and it says which word it is about.
      return this.refuse(method, path, 501, "cloud_not_carried",
        `This console cannot ask this machine for ${word}.`)
    }
    // The caller's own deadline holds here as it does on the machine's own
    // network. This seam used to ignore `init.signal`, so the work pages'
    // fifteen-second bound (`pages/work/api.ts`) silently became the copied
    // client's sixty-second read timeout plus its ten-second status probe:
    // a Session's to-do fold said "loading" for over a minute per try.
    if (signal?.aborted) {
      mark("caller_canceled", "cloud_read_abandoned")
      throw new AbandonedRead(word)
    }
    // The reads a page fires the moment it opens are the ones that used to be
    // refused here for a word the remembered descriptor's cut list did not
    // reach. Nothing else waits, and a caller that gave up is not kept.
    await this.settledWords(word, signal, machine)
    if (signal?.aborted) {
      mark("caller_canceled", "cloud_read_abandoned")
      throw new AbandonedRead(word)
    }
    let asked: Promise<unknown>
    try {
      asked = client._machineRequest(machine, word, body, "read", undefined, signal ? { signal } : undefined)
      // This proves the browser invoked its Cloud client, not that the
      // relay or machine accepted the request.
      mark("ask_started")
      const answer = await abandonable(asked, signal, word)
      mark("answer_observed")
      if (word === "personas" || word === "places") {
        try {
          const log = (client as { viewerEvents?: { record?(event: string, data: Record<string, unknown>): unknown } }).viewerEvents
          const personas = (answer as { personas?: unknown } | null)?.personas
          log?.record?.(word === "personas" ? "cloud.personas.read" : "cloud.places.read", { machine,
            count: word === "personas" ? (Array.isArray(personas) ? personas.length : null) : undefined,
            ms: Math.max(0, Math.round(this.now() - started)) })
        } catch { /* diagnostics cannot fail the catalog read */ }
      }
      this.note(method, path, "relay", undefined, { word })
      return json(200, answer)
    } catch (error) {
      if (error instanceof AbandonedRead || signal?.aborted) mark("caller_canceled", "cloud_read_abandoned")
      else mark("read_failed", failureCode(error))
      throw error
    }
  }

  /**
   * A session read through the copied client's own method for it (`agent`,
   * `shell`), with the caller's deadline and the log line `machineRead` gives.
   * `ask` answers undefined when the client has no such method.
   */
  private async sessionRead(
    signal: AbortSignal | null | undefined,
    method: string,
    path: string,
    word: CarriedWord,
    ask: (client: CloudReadClient) => Promise<unknown> | undefined,
  ): Promise<Response> {
    const pending = ask(this.connected())
    if (!pending) {
      return this.refuse(method, path, 501, "cloud_not_carried",
        `This console cannot ask this machine for ${word}.`)
    }
    const answer = await abandonable(pending, signal, word)
    this.note(method, path, "relay", undefined, { word })
    return json(200, answer)
  }

  /**
   * A window the copied client asks for on its own (`CLOUD_AGENT_LIMIT`,
   * `CLOUD_SHELL_BYTES`). Absent, or the same number, is that window; any other
   * number is a question this path would answer with a different one, so it
   * is refused by name as `only` refuses a field.
   */
  private window(path: string, field: string, asked: string | undefined, fixed: number): void {
    if (asked === undefined || Number(asked) === fixed) return
    throw Object.assign(new Error(`${path}?${field}=${asked} is not carried over Clawdline Cloud: it reads ${fixed}.`), {
      code: "cloud_not_carried", status: 501,
    })
  }

  /**
   * The query fields a carried read may carry, or a refusal naming one it may
   * not.
   *
   * A field this seam drops silently is the failure this whole table exists to
   * stop: the page asks a narrower question, the machine answers a wider one, and
   * the screen draws the answer to a question nobody asked. A word's body is a
   * fixed key set on this wire, so a field with nowhere to go is not carried —
   * and says so by its own name.
   */
  private only(url: URL, path: string, ...carried: string[]): Record<string, string | undefined> {
    const out: Record<string, string | undefined> = {}
    for (const [key, value] of url.searchParams) {
      if (!carried.includes(key)) {
        throw Object.assign(new Error(`${path}?${key}= is not carried over Clawdline Cloud: read it on the machine.`), {
          code: "cloud_not_carried", status: 501,
        })
      }
      out[key] = value
    }
    return out
  }

  private hold(session: string): HeldTranscript {
    const entry: HeldTranscript = { answer: null, at: 0, rowKey: "", line: "", inflight: null, stale: false, expectUntil: 0, expectFrom: null }
    this.transcripts.set(session, entry)
    return entry
  }

  /**
   * The connected client, or — while the attached one is retired or not yet
   * ready — the next one `keepConnected` attaches, if it says one is coming
   * and it arrives within the wait. Null when none does.
   */
  private async connectedFor(signal: AbortSignal | null | undefined): Promise<CloudReadClient | null> {
    const current = this.client
    if (current && current.ready !== false) return current
    let coming = false
    try {
      coming = current?.lifecycle?.("demand") ?? false
    } catch {
      coming = false
    }
    if (coming !== true) return null
    const bound = this.options.reconnectWaitMs ?? RECONNECT_WAIT_MS
    await new Promise<void>((resolve) => {
      const done = () => {
        clearTimeout(timer)
        this.awaitingClient.delete(done)
        signal?.removeEventListener("abort", done)
        resolve()
      }
      const timer = setTimeout(done, bound)
      this.awaitingClient.add(done)
      signal?.addEventListener("abort", done)
    })
    const next = this.client
    return next && next.ready !== false && !signal?.aborted ? next : null
  }

  private connected(): CloudReadClient {
    if (!this.client || this.client.ready === false) throw new NotConnected()
    return this.client
  }

  /**
   * `pinnedSession`, after the pass it is reading has finished arriving.
   *
   * The machine sends a pass as every Session's ss/ row and then the marker,
   * all with one new pass id (`internal/transport/cloud/session_status.go`).
   * A page opens them one at a time, so for the few milliseconds the rest of
   * a pass is on its way it holds a row from the new pass beside the marker
   * of the old one, and a read asked then was refused here as
   * `pass_mismatch` — on the page, before anything was sent, so the machine
   * never saw it. A replay of an hour of 15-second passes refused 2 to 7
   * polls of the open Session this way (`read-replay.test.ts`).
   *
   * Only that condition waits, and only for the marker: the next envelope of
   * this machine's marker, or `PASS_SETTLE_MS`, whichever comes first. Then
   * the same checks decide, so a pass that never completes is still refused.
   */
  private async coherentSession(session: string, signal?: AbortSignal | null, word = "transcript"): Promise<{ machineID: string; sessionID: string; executionGeneration: string }> {
    try {
      return this.pinnedSession(session)
    } catch (error) {
      const condition = (error as { condition?: unknown })?.condition
      // The fleet already read this exact display row through the paired
      // machine. If the retained status marker is late, its separate recovery
      // can take many seconds. Ask the pinned machine now; it rechecks the
      // generation and permission before returning any content. A newer
      // status row naming another execution is an explicit contradiction.
      if (["no_marker", "no_row", "marker_stale", "row_stale", "observed_stale"].includes(String(condition))) {
        const target = this.options.fleetTarget?.()
        const displayed = target?.machineID === this.machine && target.sessionID === session
          ? this.options.fleetPresentation?.(target) : null
        const status = this.client?.statusSnapshots?.get(JSON.stringify([this.machine, session])) as
          | { payload?: { execution_generation?: unknown } } | undefined
        const known = status?.payload?.execution_generation
        if (displayed && (!known || known === target!.executionGeneration) && !signal?.aborted) return target!
      }
      // The marker lists this Session and its row is not here. That is a row
      // to ask for, not an execution that changed: the relay retains it, the
      // list already recovers it this way for a gap in its own pass, and
      // saying "this execution is no longer current" of a page that simply
      // has not been sent the row names the wrong thing to a person. Measured
      // on this machine's log for 2026-10-11, it was the commonest read
      // refusal of the day: 23 of them, every one `no_row`.
      if (condition === "no_row") {
        if (await this.askForStatusRow(session, signal)) return this.pinnedSession(session)
      }
      if (condition !== "pass_mismatch") {
        {
          // A verified machine list can repair an older retained status set.
          // It must still name the exact execution the person is reading.
          const resolved = await this.options.resolveSession?.(this.machine, session)
          if (resolved && !signal?.aborted) {
            const intended = this.options.fleetTarget?.()
            if (!intended || intended.machineID === resolved.machineID && intended.sessionID === resolved.sessionID &&
              intended.executionGeneration === resolved.executionGeneration) return resolved
          }
        }
        throw error
      }
    }
    const client = this.connected()
    await new Promise<void>((resolve) => {
      let off: (() => void) | null = null
      const done = () => {
        clearTimeout(timer)
        off?.()
        signal?.removeEventListener("abort", done)
        resolve()
      }
      const timer = setTimeout(done, PASS_SETTLE_MS)
      signal?.addEventListener("abort", done)
      off = client.events((event) => {
        if (event.type === "session_status" && event.identity?.machine === this.machine &&
          event.identity?.session === SESSION_INVENTORY_ID) done()
      }) as (() => void) | null
    })
    if (signal?.aborted) throw new AbandonedRead(word)
    try { return this.pinnedSession(session) }
    catch (error) {
      const resolved = await this.options.resolveSession?.(this.machine, session)
      const intended = this.options.fleetTarget?.()
      if (resolved && !signal?.aborted && (!intended || intended.machineID === resolved.machineID &&
        intended.sessionID === resolved.sessionID && intended.executionGeneration === resolved.executionGeneration)) return resolved
      throw error
    }
  }

  /**
   * Hold a read until the chosen machine's own word list has arrived, when the
   * page would otherwise refuse it on a word list that was cut short
   * (`machineWordPending`). A cut remembered list alone cannot refuse the
   * read when this wait ends; the named machine answers it instead.
   *
   * Only that condition waits, and only for the descriptor: the next `orch/`
   * envelope of this machine that carries one, or `FEATURE_WAIT_MS`, whichever
   * comes first. A live descriptor or a machine's signed refusal remains
   * authoritative. The stored 64-word prefix is not.
   */
  private async settledWords(word: string, signal?: AbortSignal | null, machine: string = this.machine): Promise<void> {
    if (!this.client || signal?.aborted || !machineWordPending(this.client, machine, word)) return
    const bound = this.options.featureWaitMs ?? FEATURE_WAIT_MS
    await new Promise<void>((resolve) => {
      let off: (() => void) | null = null
      let listening: CloudReadClient | null = null
      const done = () => {
        clearTimeout(timer)
        off?.()
        this.awaitingWords.delete(check)
        signal?.removeEventListener("abort", done)
        resolve()
      }
      const timer = setTimeout(done, bound)
      signal?.addEventListener("abort", done)
      const check = () => {
        const current = this.client
        if (!current || !machineWordPending(current, machine, word)) { done(); return }
        if (current === listening) return
        off?.()
        listening = current
        // A status-only notice has no descriptor. A replacement client must
        // get its own listener, so the retired one's five-second wait cannot
        // hold a read or send after the new descriptor has arrived.
        off = current.events((event) => {
          if (event.type === "orchestrator" && event.machine === machine) check()
        }) as (() => void) | null
      }
      this.awaitingWords.add(check)
      check()
    })
  }

  /**
   * One retained ss/ row, asked for because the read is pinned to it.
   *
   * Answers whether the row this read needs is here now. It asks only when
   * the marker names the pass it belongs to, so the recovery can tell the row
   * it wants from an older one, and it asks once: a row that does not come is
   * a refusal the caller still makes.
   */
  private async askForStatusRow(session: string, signal?: AbortSignal | null): Promise<boolean> {
    if (signal?.aborted) return false
    const client = this.connected()
    if (typeof client.recoverStatusRow !== "function") return false
    const marker = client.statusSnapshots?.get(JSON.stringify([this.machine, SESSION_INVENTORY_ID])) as
      | { payload?: { snapshot_generation?: unknown } } | undefined
    const pass = marker?.payload?.snapshot_generation
    if (typeof pass !== "string" || !/^[0-9a-f]{32}$/u.test(pass)) return false
    return await client.recoverStatusRow(this.machine, session, pass).catch(() => false)
  }

  private pinnedSession(session: string): { machineID: string; sessionID: string; executionGeneration: string } {
    const held = this.connected().statusSnapshots
    const marker = held?.get(JSON.stringify([this.machine, SESSION_INVENTORY_ID])) as
      | { payload?: { complete?: unknown; inventory?: { sessions?: unknown }; snapshot_generation?: unknown; at?: unknown } } | undefined
    const row = held?.get(JSON.stringify([this.machine, session])) as
      | { payload?: { snapshot_generation?: unknown; execution_generation?: unknown; projected_at?: unknown;
        source?: { freshness?: unknown; observed_at?: unknown } } } | undefined
    const meta = marker?.payload
    const data = row?.payload
    const now = this.now() / 1000
    const fresh = (value: unknown) => typeof value === "number" && Math.abs(now - value) <= 300
    // The first condition that fails names the refusal, so a page's report can
    // say which one it was (`reportReadFailure`). The refusal is unchanged.
    const condition = !marker ? "no_marker"
      : meta?.complete !== true || !Array.isArray(meta.inventory?.sessions) ? "marker_incomplete"
      : !meta.inventory.sessions.includes(session) ? "not_listed"
      : !data ? "no_row"
      : data.snapshot_generation !== meta.snapshot_generation ? "pass_mismatch"
      : typeof data.execution_generation !== "string" || !/^[0-9a-f]{32}$/u.test(data.execution_generation) ? "no_execution"
      : data.source?.freshness !== "current" ? "not_current"
      : !fresh(meta.at) ? "marker_stale"
      : !fresh(data.projected_at) ? "row_stale"
      : !fresh(data.source?.observed_at) ? "observed_stale"
      : null
    if (condition === "not_listed") this.listDisagrees(session, condition, meta?.snapshot_generation)
    if (condition !== null || !data) throw Object.assign(new Error("The Session execution is no longer current"), {
      code: "execution_generation_changed", status: 409, condition: condition ?? "no_row",
    })
    const target = { machineID: this.machine, sessionID: session, executionGeneration: data.execution_generation as string }
    const intended = this.options.fleetTarget?.()
    if (intended && (intended.machineID !== target.machineID || intended.sessionID !== target.sessionID ||
      intended.executionGeneration !== target.executionGeneration)) {
      this.listDisagrees(session, "target_changed", meta?.snapshot_generation)
      throw Object.assign(new Error("The opened Session execution has changed"), {
        code: "execution_generation_changed", status: 409, condition: "target_changed",
      })
    }
    return target
  }

  /**
   * The opened Session's read found the machine's set disagreeing with the row
   * the list drew it from: the marker no longer lists it, or names another
   * execution of it. Read the list again now rather than leave a closed
   * Session on it until some later pass — on 2026-10-15 the page said "could
   * not read the transcript" under a Session the machine had already ended.
   * Once per Session, reason and marker pass, since every transcript poll
   * would otherwise ask again.
   */
  private listDisagrees(session: string, condition: string, pass: unknown): void {
    const key = session + "\u0000" + condition + "\u0000" + String(pass ?? "")
    if (this.listDisagreement === key) return
    this.listDisagreement = key
    for (const stream of this.streams) this.queueFrame(stream)
  }

  /** Reuse the exact signed status already held by both list reconstruction paths. */
  private withProviderCount(client: CloudReadClient, row: CloudRow): CloudRow {
    const id = typeof row.session === "string" ? row.session : row.id
    const status = client.statusSnapshots?.get(JSON.stringify([this.machine, id])) as
      | { payload?: Record<string, unknown> } | undefined
    const marker = client.statusSnapshots?.get(JSON.stringify([this.machine, SESSION_INVENTORY_ID])) as
      | { payload?: { snapshot_generation?: unknown; at?: unknown; complete?: unknown } } | undefined
    const data = status?.payload
    const source = data?.source as { freshness?: unknown; observed_at?: unknown } | undefined
    if (!data || data.machine_id !== this.machine || data.session_id !== id ||
      !row.execution_generation || data.execution_generation !== row.execution_generation ||
      marker?.payload?.complete !== true || data.snapshot_generation !== marker.payload.snapshot_generation ||
      source?.freshness !== "current" || !Number.isFinite(source.observed_at) ||
      Math.abs(this.now() - Number(source.observed_at) * 1000) > RICH_MENU_FRESH_MS ||
      !Number.isFinite(marker.payload.at) || Math.abs(this.now() - Number(marker.payload.at) * 1000) > RICH_MENU_FRESH_MS) return row
    return { ...row,
      running_agent_count: Number.isSafeInteger(data.running_agent_count) && Number(data.running_agent_count) >= 0
        ? Number(data.running_agent_count) : undefined,
      agent_count_unknown: data.agent_count_unknown === true }
  }

  /** Native prompt text belongs only to this opened, authorized execution. */
  private withPromptSuggestion(client: CloudReadClient, row: CloudRow): CloudRow {
    if (row.assistant !== "claude" || row.state !== "idle" && row.state !== "working") return row
    const id = typeof row.session === "string" ? row.session : row.id
    const target = this.options.fleetTarget?.()
    if (target && (target.machineID !== this.machine || target.sessionID !== id || target.executionGeneration !== row.execution_generation)) return row
    const key = this.machine + "\u0000" + id
    const rich = (client.detailSnapshots?.get(key) ??
      (client as { sessionSnapshots?: ReadonlyMap<string, unknown> }).sessionSnapshots?.get(key)) as
      | { machine?: unknown; session?: unknown; execution_generation?: unknown; state?: unknown;
        prompt_suggestion?: unknown; source?: { freshness?: unknown; observed_at?: unknown } } | undefined
    if (!rich || rich.machine !== this.machine || rich.session !== id || rich.execution_generation !== row.execution_generation ||
      (rich.state !== row.state && !(row.state === "working" && rich.state === "idle")) || rich.source?.freshness !== "current" ||
      !Number.isFinite(rich.source.observed_at) || Math.abs(this.now() - Number(rich.source.observed_at) * 1000) > RICH_MENU_FRESH_MS) return row
    return { ...row, prompt_suggestion: rich.prompt_suggestion }
  }

  /**
   * The compact display list carries no provider work. Restore it from the
   * authenticated s/ row for this exact execution, including complete zero
   * and unknown readings. Parent activity can change while its agents run.
   * Opening a detail before its rich row arrives asks for that one row using
   * the existing bounded restatement path; list rows never initiate reads.
   */
  private withProviderWork(client: CloudReadClient, row: CloudRow): CloudRow {
    row = this.withPromptSuggestion(client, row)
    row = this.withProviderCount(client, row)
    if (row.assistant !== "claude" && row.assistant !== "codex") return row
    const id = typeof row.session === "string" ? row.session : row.id
    const source = row.source as { freshness?: unknown } | undefined
    if (typeof id !== "string" || !id || typeof row.execution_generation !== "string" ||
      source?.freshness !== "current") return row
    const target = this.options.fleetTarget?.()
    const opened = target?.machineID === this.machine && target.sessionID === id &&
      target.executionGeneration === row.execution_generation ? target : null
    const key = this.machine + "\u0000" + id
    const rich = ((opened ? client.detailSnapshots?.get(key) : undefined) ??
      (client as { sessionSnapshots?: ReadonlyMap<string, unknown> }).sessionSnapshots?.get(key)) as
      | { machine?: unknown; session?: unknown; execution_generation?: unknown; agents?: unknown;
        agents_reading?: { state?: unknown }; source?: { freshness?: unknown; observed_at?: unknown } } | undefined
    const observedAt = Number(rich?.source?.observed_at) * 1000
    if (!rich || rich.machine !== this.machine || rich.session !== id ||
      rich.execution_generation !== row.execution_generation || rich.source?.freshness !== "current" ||
      !Number.isFinite(observedAt) || Math.abs(this.now() - observedAt) > RICH_MENU_FRESH_MS ||
      !["complete", "unknown"].includes(String(rich.agents_reading?.state))) {
      // A waiting row already requests its missing question below. Share that
      // request and its throttle rather than issue a second read for work.
      if (opened && row.state !== "waiting" && this.machineImplements("sessions.row")) this.askForOpenedQuestion(opened)
      return row
    }
    return { ...row, agents: Array.isArray(rich.agents) ? rich.agents : [], agents_reading: rich.agents_reading }
  }

  /**
   * The opened Session's row, with the question its rich row carries.
   *
   * Every row here is put together from the content-free status and the
   * authorized display list, and neither carries a question's words. On
   * 2026-10-12 a Session stopped on a menu its machine had read whole was open
   * on app.clawdline.com, its rich s/ row arriving (`ch=s/<machine>/<session>
   * fanout=1`), and the waiting card said Clawdline "could not read its
   * choices from the screen": the row it drew had no `menu`, because the rich
   * row went only to `detailSnapshots`. Only that open, exact execution's
   * row, and only while its rich row is current and names the same state.
   */
  private withOpenedMenu(client: CloudReadClient, row: CloudRow): CloudRow {
    const id = typeof row.session === "string" ? row.session : row.id
    if (typeof id !== "string" || !id || row.state !== "waiting" ||
      typeof row.execution_generation !== "string") return row
    // Every waiting row takes the question its held rich row carries, not only
    // the opened one: the one-machine page has no fleet target at all, and on
    // 2026-10-12 a phone on it drew "could not read its choices" for a Session
    // whose rich row it held. Asking the machine, and reporting a question that
    // did not come, stay with the opened Session.
    const target = this.options.fleetTarget?.()
    const opened = !!target && target.machineID === this.machine && id === target.sessionID &&
      row.execution_generation === target.executionGeneration ? target : null
    // The detail's own copy is emptied each time the detail is opened and
    // filled only by a row that arrives afterwards; a Session stopped on a
    // question sends none, so the row this client already holds stands in.
    // On 2026-10-12 the page's report read `rich=false snapshot=true
    // snapshot_options=5` while the options came and went with the moment the
    // detail was opened. Either way the machine checks the question's
    // fingerprint before a press is typed (`menuFingerprint`).
    const key = this.machine + "\u0000" + id
    const rich = ((opened ? client.detailSnapshots?.get(key) : undefined) ??
      (client as { sessionSnapshots?: ReadonlyMap<string, unknown> }).sessionSnapshots?.get(key)) as
      | { machine?: unknown; session?: unknown; execution_generation?: unknown; state?: unknown;
        menu?: { options?: unknown }; screen_reading?: unknown; activity?: { at?: unknown };
        source?: { freshness?: unknown; observed_at?: unknown } } | undefined
    const observedAt = Number(rich?.source?.observed_at) * 1000
    if (!rich || rich.machine !== this.machine || rich.session !== id ||
      rich.execution_generation !== row.execution_generation || rich.state !== "waiting" ||
      rich.source?.freshness !== "current" || !Number.isFinite(observedAt) ||
      Math.abs(this.now() - observedAt) > RICH_MENU_FRESH_MS ||
      this.movedSince(client, id, row.execution_generation, rich.activity?.at) ||
      !Array.isArray(rich.menu?.options) || !rich.menu.options.length) {
      if (!opened) return row
      if (this.askForOpenedQuestion(opened)) this.reportMissingQuestion(client, opened, rich, observedAt)
      // Asked for and on its way: the card says so rather than that the
      // machine could not read a question it has not been asked to send yet.
      return { ...row, menu_arriving: true }
    }
    return { ...row, menu: rich.menu, ...(typeof rich.screen_reading === "string" ? { screen_reading: rich.screen_reading } : {}) }
  }

  /**
   * Whether this Session's status row says its conversation moved after the
   * rich row held for it was read (`last_movement_at` against the rich row's
   * own `activity.at`, both the machine's transcript clock, in seconds).
   *
   * A rich row stays "current" for `RICH_MENU_FRESH_MS`. On 2026-10-16 a
   * Session answered one question and stopped on the next while the page
   * missed the s/ row that carried it: the ss/ row said waiting again, and
   * the card drew the previous question's four options under it until "read
   * again" brought the new one. A moved Session's held question is not its
   * question; the card asks for the row instead (`askForOpenedQuestion`).
   */
  private movedSince(client: CloudReadClient, id: string, execution: unknown, richAt: unknown): boolean {
    const status = client.statusSnapshots?.get(JSON.stringify([this.machine, id])) as
      | { payload?: { execution_generation?: unknown; last_movement_at?: unknown } } | undefined
    const moved = Number(status?.payload?.last_movement_at)
    const read = Number(richAt)
    return status?.payload?.execution_generation === execution &&
      Number.isFinite(moved) && Number.isFinite(read) && moved > read
  }

  /**
   * Ask the machine to state its rows again when the opened Session is
   * waiting and no current question has come with it.
   *
   * The machine sends a rich row when the row changes, and a Session stopped
   * on a question does not change: a page that opened it afterwards waited for
   * a row that was never coming (the 2026-10-12 log for that Session shows one
   * rich row in twenty minutes, delivered to nobody). `sessions.snapshot`
   * restates every row on its own channel, which the opened detail holds
   * (`status-client.js` `openDetail`). Once per execution per
   * `QUESTION_RESTATE_MS`, so a machine that answers with no question is not
   * asked in a loop.
   */
  /** Whether this page's machine, or `machine`, lists `word` among the reads it answers. */
  private machineImplements(word: string, machine: string = this.machine): boolean {
    return (this.client as { _machineImplements?(machine: string, word: string): string } | null)
      ?._machineImplements?.(machine, word) === "yes"
  }

  private askForOpenedQuestion(target: SessionDestination): boolean {
    const key = target.sessionID + "\u0000" + target.executionGeneration
    const now = this.now()
    if (this.questionAsked?.key === key && now - this.questionAsked.at < QUESTION_RESTATE_MS) return false
    this.questionAsked = { key, at: now }
    // `.initial` is stated at once rather than at the machine's next pass, once
    // per viewer per pass (publish.go SnapshotFrom); a machine that does not
    // list the word is asked the plain way.
    const implements_ = (word: string) => this.machineImplements(word)
    // `sessions.row` states just this row, now (publish.go StateRow); the
    // whole restatement is for a machine from before that word.
    const ask = implements_("sessions.row")
      ? this.askRow(null, "GET", "/v1/sessions", target.sessionID)
      : this.machineRead(null, "GET", "/v1/sessions",
        implements_("sessions.snapshot.initial") ? "sessions.snapshot.initial" : "sessions.snapshot", {})
    void ask.catch(() => undefined)
    return true
  }

  /**
   * `sessions.row` for one Session, whose answer carries the row the machine
   * just put on s/ (publish.go `stateRow`), and the row taken from it.
   *
   * The s/ envelope reaches this page only while it holds that channel. On
   * 2026-10-16 the machine's log showed the opened waiting Session's row going
   * out with `fanout=0` and `fanout=1` by turns, and the card kept saying its
   * choices were on their way after "read again" — the machine had read them,
   * and the answer that did reach the page said only that it had. A machine
   * older than the carried row, or a client without the method, leaves the row
   * to its channel as before.
   */
  private async askRow(signal: AbortSignal | null | undefined, method: string, path: string,
    session: string, machine = this.machine): Promise<Response> {
    if (!this.machineImplements("sessions.row", machine)) {
      return await this.machineRead(signal, method, path, "sessions.snapshot", {}, machine)
    }
    const client = this.client
    const mark = client?._sessionRowMark?.(machine, session) ?? 0
    const res = await this.machineRead(signal, method, path, "sessions.row", { row: session }, machine)
    // The mark belongs to the client it was read from; a page that connected
    // or reconnected while the ask was out leaves the row to its channel.
    if (!res.ok || !client || this.client !== client || typeof client._applyAnsweredSessionRow !== "function") return res
    try {
      const answer = await res.clone().json() as { row?: unknown } | null
      if (answer && typeof answer === "object" && answer.row !== undefined) {
        client._applyAnsweredSessionRow(machine, session, answer.row, mark)
      }
    } catch { /* an answer without a readable row leaves the row to its channel */ }
    return res
  }

  /**
   * What this page held when it drew the opened waiting Session without its
   * question, sent to the machine's log as `cloud.opened_question.missing`.
   *
   * On 2026-10-12 the same deploy drew the question in a desktop browser and
   * not on a phone, and the machine's log could not say which step the phone
   * stopped at: the rich row may reach a page on the direct carrier, which the
   * relay's fanout does not count. Each field is one step of the way: the
   * detail opened and its channel subscribed and held, a rich row in hand, and
   * whether that row names this execution, is waiting, is current and carries
   * options. No question words are sent. Once per ask (`askForOpenedQuestion`).
   */
  private reportMissingQuestion(client: CloudReadClient, target: SessionDestination,
    rich: { execution_generation?: unknown; state?: unknown; menu?: { options?: unknown };
      source?: { freshness?: unknown } } | undefined, observedAt: number): void {
    try {
      const log = (client as { viewerEvents?: { record?(event: string, data: Record<string, unknown>, key?: string): unknown } }).viewerEvents
      if (typeof log?.record !== "function") return
      const inner = client as unknown as { openedDetails?: Set<string>; socketSubscriptions?: Map<string, unknown>;
        subscriptionHolds?: Map<string, unknown>; sessionSnapshots?: Map<string, unknown>; carrierMachines?: Set<string> }
      const channel = "s/" + channelSegment(this.machine) + "/" + channelSegment(target.sessionID)
      const held = inner.sessionSnapshots?.get(this.machine + "\u0000" + target.sessionID) as
        | { execution_generation?: unknown; state?: unknown; menu?: { options?: unknown } } | undefined
      log.record("cloud.opened_question.missing", {
        machine: this.machine, session: target.sessionID,
        opened: inner.openedDetails ? inner.openedDetails.has(channel) : null,
        subscribed: inner.socketSubscriptions ? inner.socketSubscriptions.has(channel) : null,
        held: inner.subscriptionHolds ? inner.subscriptionHolds.has(channel) : null,
        carrier: inner.carrierMachines ? inner.carrierMachines.has(this.machine) : null,
        rich: !!rich,
        rich_same_execution: rich ? rich.execution_generation === target.executionGeneration : null,
        rich_state: rich && typeof rich.state === "string" ? rich.state : null,
        rich_freshness: rich && typeof rich.source?.freshness === "string" ? rich.source.freshness : null,
        rich_age_s: rich && Number.isFinite(observedAt) ? Math.round((this.now() - observedAt) / 1000) : null,
        rich_options: rich ? Array.isArray(rich.menu?.options) ? rich.menu.options.length : 0 : null,
        snapshot: !!held,
        snapshot_same_execution: held ? held.execution_generation === target.executionGeneration : null,
        snapshot_state: held && typeof held.state === "string" ? held.state : null,
        snapshot_options: held ? Array.isArray(held.menu?.options) ? held.menu.options.length : 0 : null,
      }, "cloud.opened_question.missing|" + target.sessionID + "|" + target.executionGeneration)
    } catch { /* diagnostics cannot fail a Session read */ }
  }

  /**
   * The row under the Session a person has open, asked for rather than waited for.
   *
   * The machine's ss/ pass says this execution is the one running, and the page
   * has no rich row for it: that is the one case where asking the machine for
   * its list answers a question nobody else will. The reply arrives on the
   * direct carrier when there is one, so the row is back within a second
   * instead of on the next status pass (`ROW_RESTATE_MS`).
   *
   * Only when the two agree about the execution. A ss/ row naming a different
   * one is a replaced execution, which `readDetail` already refuses as
   * `changed` and offers the running Session for; asking again would not
   * produce the row a person is looking at.
   */
  private askForOpenedRow(client: CloudReadClient, rows: readonly CloudRow[]): void {
    const target = this.options.fleetTarget?.()
    if (!this.options.classicStatus || !target || target.machineID !== this.machine) return
    const held = rows.some((row) => {
      const id = typeof row.session === "string" ? row.session : row.id
      return id === target.sessionID && row.execution_generation === target.executionGeneration
    })
    if (held) {
      this.rowAsked = null
      return
    }
    const status = client.statusSnapshots?.get(JSON.stringify([this.machine, target.sessionID])) as
      | { payload?: { execution_generation?: unknown } } | undefined
    if (status?.payload?.execution_generation !== target.executionGeneration) return
    const key = target.sessionID + "\u0000" + target.executionGeneration
    const now = this.now()
    if (this.rowAsked?.key === key && now - this.rowAsked.at < ROW_RESTATE_MS) return
    this.rowAsked = { key, at: now }
    void this.machineRead(null, "GET", "/v1/sessions", "sessions.snapshot", {}).catch(() => undefined)
  }

  private bind(stream: OpenStream): void {
    stream.off?.()
    stream.off = this.client
      ? this.client.events((event) => {
          if (event.type === "connection") {
            if (event.state === "live") stream.handlers.onOpen?.()
            else if (event.state === "offline") stream.handlers.onError?.(new Error("the relay connection dropped"))
            return
          }
          const machine = event.type === "orchestrator" ? event.machine : event.identity?.machine
          if (((event.type === "session_status" || event.type === "sessions") ||
            event.type === "orchestrator") && machine === this.machine) {
            this.queueFrame(stream)
          }
        })
      : null
  }

  /**
   * One frame per turn of the event loop, however many envelopes arrived in
   * it. A reconnect replays every retained row at once, and a list redrawn
   * once per row would redraw forty times for one change.
   */
  private queueFrame(stream: OpenStream): void {
    if (stream.queued) return
    stream.queued = true
    setTimeout(() => {
      stream.queued = false
      if (!this.streams.has(stream)) return
      this.snapshot().then(
        (snapshot) => stream.handlers.onFrame("sessions", JSON.stringify(snapshot)),
        () => {
          /* not connected: the connection event says so */
        },
      )
    }, 0)
  }

  /**
   * What a refusal says about a route this bundle does not carry.
   *
   * Nothing reads it for its wording — the code is `cloud_not_carried` and each
   * screen chooses its own sentence by that (`legacy/js/core/failure-text.js`)
   * — but it is what a person looking at this page's own log or at devtools
   * gets, and "snippets are not carried" is a different fact from "something is
   * not carried". The table says which; without one this says the route.
   */
  private notCarried(method: string, path: string): string {
    return (
      this.options.carry?.detail(method, path) ??
      `${method} ${path} is not carried over Clawdline Cloud: do it on the machine itself.`
    )
  }

  private refuse(method: string, path: string, status: number, code: string, detail: string, detailKey: string | null = null, version?: string): Response {
    this.note(method, path, "refused", code)
    return json(status, { error: code, detail, route: path, ...(detailKey ? { detail_key: detailKey } : {}), ...(version ? { version } : {}) })
  }

  /**
   * One `cloud.read.failed` row in the copied client's failure log: which read,
   * where it stopped, and what this page held when it did. Content-free: no
   * message text, no title, no line — the terminal id is the only id.
   *
   * `stage` is the side of the wire it stopped on, read from the failure the
   * copied client settled it with: a failure carrying no envelope sequence was
   * never sent (`viewer_refused`), `cloud_read_timeout` is `timeout`, the
   * relay's own layer is `relay_refused`, and a machine's is `answered`. A read
   * the page itself stopped waiting for is not a failure and is not recorded.
   */
  private reportReadFailure(read: { word: string; session: string | null; machine?: string }, started: number, error: unknown, answer: Response | null): void {
    if ((error as { code?: unknown } | null)?.code === "execution_generation_changed" && read.session) {
      this.options.onExecutionChanged?.(read.machine ?? this.machine, read.session)
    }
    try {
      const log = (this.client as { viewerEvents?: { record?(event: string, data: Record<string, unknown>, key?: string): unknown } } | null)?.viewerEvents
      if (typeof log?.record !== "function") return
      const failure = (error ?? null) as { code?: unknown; layer?: unknown; status?: unknown; condition?: unknown;
        ref?: { seq?: unknown } | null; name?: unknown } | null
      if (error instanceof AbandonedRead || failure?.code === "cloud_read_abandoned" || failure?.name === "AbortError") return
      const code = typeof failure?.code === "string" ? failure.code : error instanceof NotConnected ? "offline"
        : answer ? "http_" + answer.status : "cloud_failed"
      const layer = typeof failure?.layer === "string" ? failure.layer : null
      const sent = Number.isSafeInteger(failure?.ref?.seq)
      const stage = code === "cloud_read_timeout" ? "timeout"
        : !sent ? "viewer_refused"
        : layer === "relay" ? "relay_refused"
        : "answered"
      const client = this.client
      const held = client?.statusSnapshots
      const marker = held?.get(JSON.stringify([this.machine, SESSION_INVENTORY_ID])) as { payload?: { at?: unknown } } | undefined
      const row = read.session ? held?.get(JSON.stringify([this.machine, read.session])) as { payload?: { projected_at?: unknown } } | undefined : undefined
      const nowS = this.now() / 1000
      const age = (at: unknown) => typeof at === "number" && Number.isFinite(at) ? Math.round(nowS - at) : null
      const offline = (client as { machineOffline?: ReadonlyMap<string, { until?: unknown }> } | null)?.machineOffline?.get(this.machine)
      const data: Record<string, unknown> = {
        word: read.word, stage, code,
        cond: typeof failure?.condition === "string" ? failure.condition : null,
        status: answer?.status ?? (typeof failure?.status === "number" ? failure.status : null),
        layer, ms: Math.max(0, Math.round(this.now() - started)),
        connection: !client ? "none" : client.ready === false ? "not_ready" : "ready",
        marker_age_s: age(marker?.payload?.at), row_age_s: age(row?.payload?.projected_at),
        offline_hold_ms: offline && typeof offline.until === "number" ? Math.max(0, Math.round(offline.until - this.now())) : null,
        machine: read.machine ?? this.machine, session: read.session,
      }
      log.record("cloud.read.failed", data, ["cloud.read.failed", read.word, stage, code].join("|"))
    } catch {
      // A recorder cannot fail the read it is recording.
    }
  }

  private note(method: string, path: string, answer: SeamRow["answer"], code?: string, extra?: Partial<SeamRow>): void {
    const row: SeamRow = {
      at: this.now(),
      method,
      path,
      answer,
      ...(code ? { code } : {}),
      ...(extra?.word ? { word: extra.word } : {}),
      ...(typeof extra?.ms === "number" ? { ms: extra.ms } : {}),
      ...(extra?.ref ? { ref: extra.ref } : {}),
    }
    this.rows.push(row)
    if (this.rows.length > 400) this.rows.shift()
    this.options.onAnswer?.(row)
  }
}

/**
 * A carried read whose caller stopped waiting (its `AbortSignal` fired). Named
 * `AbortError`, as `fetch` names the same rejection; the machine may still
 * answer, and that late answer settles nothing on this page.
 */
export class AbandonedRead extends Error {
  readonly code = "cloud_read_abandoned"
  readonly word: string
  constructor(word: string) {
    super(`cloud_read_abandoned: this page stopped waiting for the machine's ${word} answer`)
    this.name = "AbortError"
    this.word = word
  }
}

function waitForTranscript(flight: TranscriptFlight, signal?: AbortSignal | null): Promise<TranscriptPage> {
  flight.callers++
  return abandonable(flight.promise, signal, "transcript", () => {
    if (--flight.callers === 0) flight.control.abort()
  })
}

function abandonable<T>(asked: Promise<T>, signal: AbortSignal | null | undefined, word: string,
  onAbort?: () => void): Promise<T> {
  if (!signal) return asked
  if (signal.aborted) {
    onAbort?.()
    asked.catch(() => {})
    return Promise.reject(new AbandonedRead(word))
  }
  return new Promise<T>((resolve, reject) => {
    const aborted = () => {
      onAbort?.()
      asked.catch(() => {})
      reject(new AbandonedRead(word))
    }
    signal.addEventListener("abort", aborted, { once: true })
    asked.then(
      (value) => { signal.removeEventListener("abort", aborted); resolve(value) },
      (error: unknown) => { signal.removeEventListener("abort", aborted); reject(error) },
    )
  })
}

class NotConnected extends Error {
  readonly code = "offline"
  constructor() {
    super("the relay connection is not up")
  }
}

/** The two ids in `/v1/sessions/{session}/shells/{shell}`, decoded after splitting. */
function sessionShell(path: string): { session: string; shell: string } | null {
  const parts = path.split("/")
  if (parts.length !== 6 || parts[1] !== "v1" || parts[2] !== "sessions" || parts[4] !== "shells") return null
  try {
    const session = decodeURIComponent(parts[3])
    const shell = decodeURIComponent(parts[5])
    return session && shell ? { session, shell } : null
  } catch {
    return null
  }
}

/** The two ids in `/v1/sessions/{session}/agents/{agent}`, decoded after splitting. */
function sessionAgent(path: string): { session: string; agent: string } | null {
  const parts = path.split("/")
  if (parts.length !== 6 || parts[1] !== "v1" || parts[2] !== "sessions" || parts[4] !== "agents") return null
  try {
    const session = decodeURIComponent(parts[3])
    const agent = decodeURIComponent(parts[5])
    return session && agent ? { session, agent } : null
  } catch {
    return null
  }
}

/** A typed failure's code, as a machine that did not answer the list is named by. */
/**
 * The Session reads a failure of which is reported to the machine
 * (`reportReadFailure`), by the route the page asked for, or null.
 */
function readFailureWord(input: RequestInfo | URL, init?: RequestInit): { word: string; session: string | null; machine?: string } | null {
  try {
    const method = (init?.method ?? (typeof input === "object" && "method" in input ? input.method : "GET")).toUpperCase()
    if (method !== "GET") return null
    const href = typeof input === "string" ? input : input instanceof URL ? input.href : input.url
    const url = new URL(href, "http://relay.invalid/")
    const path = url.pathname
    if (path === "/v1/transcript") {
      return { word: url.searchParams.has("before") ? "transcript_page" : "transcript", session: url.searchParams.get("session") }
    }
    if (path === "/v1/sessions") return { word: "session_list", session: null }
    if (path === "/v1/orchestrator/schedules") return { word: "schedules", session: null,
      machine: url.searchParams.get("machine") || undefined }
    if (path === "/v1/personas") return { word: "personas", session: null,
      machine: url.searchParams.get("machine") || undefined }
    const todos = workV2SessionTodosTerminal(path)
    if (todos) return { word: "session_todos", session: todos }
    const info = /^\/v1\/sessions\/([^/]+)\/info$/u.exec(path)
    if (info) return { word: "info", session: decodeURIComponent(info[1]!) }
    return null
  } catch {
    return null
  }
}

function failureCode(error: unknown): string {
  const code = error && typeof error === "object" ? (error as { code?: unknown }).code : undefined
  return typeof code === "string" && code ? code : "unanswered"
}

/** The id in `GET /v1/orchestrator/schedules/{id}`, decoded after splitting. */
function scheduleDetailID(path: string): string {
  const parts = path.split("/")
  if (parts.length !== 5 || parts[1] !== "v1" || parts[2] !== "orchestrator" || parts[3] !== "schedules") return ""
  try {
    return decodeURIComponent(parts[4])
  } catch {
    return ""
  }
}

/**
 * The Project id in `/v1/projects/{project}/worktrees`, or "" for any other
 * path. The refresh beside it (`/worktrees/refresh`) is a POST that runs
 * processes on the machine, so it is not this read and not this round.
 */
function worktreeLifecycleProject(path: string): string {
  const parts = path.split("/")
  if (parts.length !== 5 || parts[1] !== "v1" || parts[2] !== "projects" || parts[4] !== "worktrees") return ""
  try {
    return decodeURIComponent(parts[3])
  } catch {
    return ""
  }
}

/** One inventoried file under a Project, or the Project's inventory itself. */
function projectFileRoute(path: string): { project: string; file?: string } | null {
  const parts = path.split("/")
  if ((parts.length !== 5 && parts.length !== 6) || parts[1] !== "v1" || parts[2] !== "projects" || parts[4] !== "files") return null
  try {
    const project = decodeURIComponent(parts[3])
    const file = parts[5] ? decodeURIComponent(parts[5]) : undefined
    if (!project || parts.length === 6 && !/^[0-9a-f]{32}$/.test(file ?? "")) return null
    return { project, ...(file ? { file } : {}) }
  } catch { return null }
}

/** The Project a unify plan read names, or "" for any other path. */
function projectUnifyRoute(path: string, suffix = "unify"): string {
  const parts = path.split("/")
  if (parts.length !== 5 || parts[1] !== "v1" || parts[2] !== "projects" || parts[4] !== suffix) return ""
  try { return decodeURIComponent(parts[3]) } catch { return "" }
}

/** `/v1/projects/{p}/ops`, `/ops/setup` or `/ops/{entry}`: the Ops reads (docs/ops-documents.md). */
function projectOpsRoute(path: string): { project: string; entry: string } | null {
  const parts = path.split("/")
  if ((parts.length !== 5 && parts.length !== 6) || parts[1] !== "v1" || parts[2] !== "projects" || parts[4] !== "ops") return null
  try {
    const project = decodeURIComponent(parts[3])
    const entry = parts.length === 6 ? decodeURIComponent(parts[5]) : ""
    return project && (parts.length === 5 || entry) ? { project, entry } : null
  } catch { return null }
}

function projectTreeRoute(path: string): { project: string; file: boolean } | null {
  const parts = path.split("/")
  if ((parts.length !== 5 && parts.length !== 6) || parts[1] !== "v1" || parts[2] !== "projects" || parts[4] !== "tree" ||
    parts.length === 6 && parts[5] !== "file") return null
  try {
    const project = decodeURIComponent(parts[3])
    return project ? { project, file: parts.length === 6 } : null
  } catch { return null }
}

/** The terminal in the exact Work v2 Session to-do list route. */
function workV2SessionTodosTerminal(path: string): string {
  const parts = path.split("/")
  if (parts.length !== 6 || parts[1] !== "v1" || parts[2] !== "work" || parts[3] !== "v2" || parts[4] !== "session-todos") return ""
  try {
    return decodeURIComponent(parts[5])
  } catch {
    return ""
  }
}

function workV2HumanInterventionConversation(path: string): string {
  const parts = path.split("/")
  if (parts.length !== 6 || parts[1] !== "v1" || parts[2] !== "work" || parts[3] !== "v2" || parts[4] !== "human-interventions") return ""
  try {
    const conversation = decodeURIComponent(parts[5])
    return /^conversation:[0-9a-f-]{36}$/.test(conversation) ? conversation : ""
  } catch {
    return ""
  }
}

/** The item id in the exact Work v2 single-item read route. */
function workV2ItemID(path: string): string {
  const parts = path.split("/")
  if (parts.length !== 6 || parts[1] !== "v1" || parts[2] !== "work" || parts[3] !== "v2" || parts[4] !== "items") return ""
  try {
    return decodeURIComponent(parts[5])
  } catch {
    return ""
  }
}

function workV2ItemActionID(path: string, action: string): string {
  const parts = path.split("/")
  if (parts.length !== 7 || parts[1] !== "v1" || parts[2] !== "work" || parts[3] !== "v2" || parts[4] !== "items" || parts[6] !== action) return ""
  try { return decodeURIComponent(parts[5]) } catch { return "" }
}

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } })
}

/**
 * A relay row as the console's list takes it. The machine's own row is kept whole;
 * the relay's routing key stays as an explicit identity for actions such as
 * opening documents. `machine` also stays so the list can name the machine.
 */
function consoleRow(row: CloudRow): SessionRow {
  const { optimisticIdentity: _optimistic, ...rest } = row as CloudRow & { optimisticIdentity?: unknown }
  return { ...rest, id: typeof row.id === "string" && row.id ? row.id : String(row.session ?? "") } as unknown as SessionRow
}

/**
 * The machine's published task list, as `/v1/orchestrator/tasks` would answer it.
 *
 * **This machine's rows only.** The copied client merges every machine's
 * `orch/` snapshot into one list, and a terminal id is a tmux pane name — two
 * machines both have a `%1`. A row from another machine would sit under whichever
 * session here happened to share its name, so the machine is the filter, as it
 * is for the session list (`snapshot`). The rows keep the `machine` the client
 * tagged them with, for the reason a session row does: a row read across the
 * relay is not on this machine and says so.
 *
 * `page`, `store` and `source` are answered rather than left out. The type says
 * they are there, and a field that is declared and absent is the kind of thing
 * that is discovered by something breaking. So: `store` is `unknown`, because
 * this page has not read the machine's task store and cannot say how fresh it
 * is; `source` is `stale`, which is the honest word for what this is — the
 * machine's published projection of each row,
 * with no reading of the other store behind it. It is not `current`, because
 * this console did not read the machine, and it is not `missing`, because the
 * rows are real. A page drawing this number now knows not to call it the whole
 * answer; and this is not a page — the machine publishes
 * the whole list a viewer can reach on its descriptor, bounded there, and this
 * hands that over whole, so there is no cursor to follow and no limit was
 * asked for. `fields` says `cloud` rather than `list` because the rows are the
 * machine's Cloud projection — nine paths (`internal/transport/cloud/tasklist.go`)
 * — and a reader that finds a field missing can see from the answer why.
 */
function taskList(answer: CloudTasks, machine: string, at: number): TaskList {
  const rows = (answer.tasks ?? []).filter((row) => row.machine === machine)
  // Over, or still going, by the field the wire already decides it with rather
  // than by a third copy of the state rule: a finished task carries
  // `finishedAt`, and that is what holds its child's row in place while the
  // tab is open (`legacy/js/view/derive.js` `taskShaping`).
  const finished = rows.filter((row) => typeof row.finishedAt === "number" && row.finishedAt > 0).length
  return {
    at,
    page: { cursor: 0, fields: "cloud", limit: 0, finished, unfinished: rows.length - finished },
    store: "unknown",
    source: { observed_at: at, provenance: "relay", freshness: "stale" },
    tasks: rows as unknown as TaskRow[],
  }
}

/** One Session a presentation read must title; an execution, when the reader knows it. */
export interface PresentationWant { sessionID: string; executionGeneration?: string }

/** Whether `rows` title every wanted Session (always, when nothing is named). */
export function presentsEvery(rows: readonly { destination: SessionDestination }[],
  expected: readonly PresentationWant[] | null | undefined): boolean {
  if (!expected) return true
  return expected.every((want) => rows.some((row) => row.destination.sessionID === want.sessionID &&
    (want.executionGeneration === undefined || row.destination.executionGeneration === want.executionGeneration)))
}

/** A transcript answer as `/v1/transcript` would give it. */
function transcriptPage(body: unknown, session: string): TranscriptPage {
  if (!body || typeof body !== "object" || Array.isArray(body)) {
    throw Object.assign(new Error("the machine's transcript answer is not an object"), { code: "bad_payload" })
  }
  // `nextAfter` is a byte cursor into the machine's own record, for a page that
  // reads the daemon directly; over the relay the transcript is this seam's
  // held answer, so the cursor is not passed on (see the `after=` refusal).
  const { optimisticIdentity: _identity, nextAfter: _after, ...page } = body as Record<string, unknown>
  if (page.id !== undefined && page.id !== session) {
    throw Object.assign(new Error("the transcript answer names another Session"), { code: "bad_payload" })
  }
  return {
    ...page,
    id: typeof page.id === "string" && page.id ? page.id : session,
    entries: Array.isArray(page.entries) ? page.entries : [],
    signature: typeof page.signature === "string" ? page.signature : "",
    evidence: typeof page.evidence === "string" ? page.evidence : "transcript",
  } as TranscriptPage
}

function historyCursor(value: string | null | undefined): number {
  if (!value || !/^[1-9][0-9]*$/.test(value)) return 0
  const cursor = Number(value)
  return Number.isSafeInteger(cursor) ? cursor : 0
}

/** A row with the fields that move on every reading taken out, as one comparable string. */
/**
 * The activity a row drawn from its signed ss/ status carries: the status's
 * `last_movement_at` and `last_reply_at` (machine seconds) as the row's
 * `activity`, or nothing when the status has no movement time. Without it a
 * row recovered from the pinned list never moved when an answer landed, so an
 * open conversation waited for the held transcript's 30-second reuse bound.
 */
export function statusActivity(data: { last_movement_at?: unknown; last_reply_at?: unknown } | undefined): { activity?: { known: true; at: number; reply_at?: number } } {
  const at = Number(data?.last_movement_at)
  if (!Number.isSafeInteger(at) || at <= 0) return {}
  const reply = Number(data?.last_reply_at)
  return { activity: { known: true, at, ...(Number.isSafeInteger(reply) && reply > 0 ? { reply_at: reply } : {}) } }
}

function keyOf(row: CloudRow): string {
  const copy = structuredClone(row) as Record<string, unknown>
  for (const path of FRESHNESS_ONLY) remove(copy, path)
  return JSON.stringify(copy)
}

function remove(object: Record<string, unknown>, path: readonly string[]): void {
  if (path.length === 1) {
    delete object[path[0]]
    return
  }
  const child = object[path[0]]
  if (child && typeof child === "object" && !Array.isArray(child)) remove(child as Record<string, unknown>, path.slice(1))
}

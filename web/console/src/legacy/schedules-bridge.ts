// The schedules' part of the bridge.
//
// Four files under `js/` began as the Swift app's: `view/schedules.js`
// (the list's rows and a schedule's retained runs), `net/schedules.js` (the
// project labels and the places cache), `net/schedule-webhooks.js`
// (the Cloud webhook panel's words and helpers), `input/schedule-run.js`
// (Run now's words).
//
// React owns the schedule form and run-history sheet in `pages/schedules.tsx`.
// Their retired Swift copies were text references during the port and have
// since been removed.
//
// What is imported touches no DOM when it is called: the run rows'
// renderer and the place lookup (`view/schedules.js` — its three
// `getElementById` calls run at import, find nothing yet, and are read by
// nothing), the project labels and the places
// cache (`net/schedules.js`), and the words and helpers of the other two.
//
// The transport is `net/live.js`'s `schedules`, `schedule`, `createSchedule`,
// `updateSchedule`, `deleteSchedule`, `runSchedule` and `places`, spelled
// against this daemon, which answers them in the Swift app's shapes.
import { T, fill as fillOriginal } from "./js/core/i18n.js"
import { adaptedWords, machineWording } from "./machine-copy.js"
import { makeJSONFetch } from "@clawdline/core/refusal"
import { esc as escOriginal } from "./js/core/esc.js"
import { drawIcon as drawIconOriginal } from "./js/core/pixels.js"
import { shortPath as shortPathOriginal, tint as tintOriginal, uuid as uuidOriginal } from "./js/core/util.js"
import {
  failureSentence as failureSentenceOriginal,
  unansweredSentence as unansweredSentenceOriginal,
} from "./js/core/failure-text.js"
import {
  scheduleRunPlace as scheduleRunPlaceOriginal,
  scheduleRunsHTML as scheduleRunsHTMLOriginal,
} from "./js/view/schedules.js"
import {
  createPlacesCache as createPlacesCacheOriginal,
  loadScheduleProjects as loadScheduleProjectsOriginal,
} from "./js/net/schedules.js"
import {
  scheduleRunCopy as scheduleRunCopyOriginal,
  scheduleRunMessage as scheduleRunMessageOriginal,
} from "./js/input/schedule-run.js"
import {
  ScheduleWebhookClient as ScheduleWebhookClientOriginal,
  generateAndBindScheduleWebhook as generateAndBindScheduleWebhookOriginal,
  scheduleWebhookCanGenerate as scheduleWebhookCanGenerateOriginal,
  scheduleWebhookCopy as scheduleWebhookCopyOriginal,
  scheduleWebhookCurlExample as scheduleWebhookCurlExampleOriginal,
  scheduleWebhookHelpHTML as scheduleWebhookHelpHTMLOriginal,
  scheduleWebhookReceiptHeads as scheduleWebhookReceiptHeadsOriginal,
  scheduleWebhookManagementWarning as scheduleWebhookManagementWarningOriginal,
  scheduleWebhookTimelineHTML as scheduleWebhookTimelineHTMLOriginal,
  shouldObserveScheduleWebhook as shouldObserveScheduleWebhookOriginal,
} from "./js/net/schedule-webhooks.js"

/* ---- the wire: the Swift app's shapes, which this daemon answers in ---------
   Declared here rather than taken from the generated contract: these are the
   original's JSON objects, read the way its page reads them, and the page is
   the only reader. */

export type ScheduleIcon = { cells?: unknown[]; accent?: string; svg?: string } | null | undefined

/** `last_run` on a row and on a record. */
export interface ScheduleLastRun {
  task_id: string
  state: string
  at: number
}

/** One row of `GET /v1/orchestrator/schedules`: a valid schedule, or a file that is not one. */
export interface ScheduleListRow {
  id?: string
  title?: string
  /** IANA zone whose wall clock `when.at` names; absent on legacy schedules. */
  time_zone?: string
  enabled?: boolean
  when?: { at?: string; every_days?: number; start?: string }
  next_fire?: number
  once?: boolean
  /** A schedule with no time, run only by Run now or its webhook: never a `next_fire`. */
  trigger_only?: boolean
  fired_at?: number
  project_dir?: string
  last_run?: ScheduleLastRun
  last_missed_at?: number
  // An invalid row.
  file?: string
  state?: string
  error?: string
  error_kind?: string
  // Added on this side from the Projects list, as `loadScheduleProjects` adds it.
  project?: { path: string; label: string; icon: ScheduleIcon }
  /** The machine the row is on. Only a Cloud list names one (`cloud/relay-reader.ts`). */
  machine?: string
}

export interface ScheduleList {
  schedules?: ScheduleListRow[]
  at?: number
  /** Over Cloud: each machine that could have answered and did not, with its code. */
  unanswered?: { machine?: string; label?: string; code?: string }[]
}

/** One retained run in a record's `runs`. */
export interface ScheduleRun {
  task_id: string
  state: string
  assistant?: string
  project_dir?: string
  created?: number
  finished_at?: number
  terminal_id?: string
  session_id?: string
  summary?: string
  attached?: boolean
  attach_session?: string
}

/** `GET /v1/orchestrator/schedules/:id`'s `schedule`. */
export interface ScheduleRecord {
  id: string
  title?: string
  /** IANA zone whose wall clock `when.at` names; absent on legacy schedules. */
  time_zone?: string
  enabled?: boolean
  file?: string
  cloud_clock?: boolean
  cloud_clock_supported?: boolean
  /** `{ trigger_only: true }` alone for a schedule with no time. */
  when?: { every_days?: number; start?: string; at?: string; days?: string | string[]; on?: string; trigger_only?: boolean }
  task?: {
    assistant?: string
    model?: string
    reasoning_effort?: string
    project_dir?: string
    title?: string
    instructions?: string
    timeout_minutes?: number
    [key: string]: unknown
  }
  close_tab?: string
  catch_up_hours?: number
  notify_on_failure?: boolean
  /** A Codex run's conversation is archived in Codex once its tab is closed. Absent from an older daemon. */
  archive_codex_conversation?: boolean
  once?: boolean
  /** True for a schedule with no time, whose `when` is `{ trigger_only: true }`. */
  trigger_only?: boolean
  fired_at?: number
  next_fire?: number
  last_run?: ScheduleLastRun
  runs?: ScheduleRun[]
  runs_may_be_truncated?: boolean
  last_missed_at?: number
  webhook_binding_availability?: string
  webhook_hook_id?: string
}

/** What create and save answer. */
export interface ScheduleWriteAnswer {
  ok?: boolean
  schedule?: Pick<ScheduleRecord, "id" | "title" | "enabled" | "next_fire" | "time_zone" | "cloud_clock_supported">
  dispatch_enabled?: boolean
}

/** The body create and save send: `input/schedule.js`'s `payload`, field for field, and `trigger_only`, which it never had. */
export interface ScheduleBody {
  title: string
  /** IANA zone whose wall clock `at` names. */
  time_zone?: string
  /** `at` and `days`, or `trigger_only` alone: never both (`schedule-when.ts`). */
  at?: string
  on?: string
  every_days?: number
  start?: string
  days?: string | string[]
  trigger_only?: true
  cloud_clock?: true
  place_id: string | null
  assistant: string | null
  model: string
  /** Codex high or xhigh; empty clears the saved choice. */
  reasoning_effort?: string
  instructions: string
  enabled: boolean
  close_tab: string
  catch_up_hours: number
  notify_on_failure: boolean
  timeout_minutes: number
  /** ask, edits or full; "" takes a stored one off; absent keeps what the file says. */
  permission_mode?: string
  /** Absent on a create is on for Codex; absent on a save keeps what the file says. */
  archive_codex_conversation?: boolean
}

export interface SchedulePlace {
  id: string
  label?: string
  path: string
  at?: number
  icon?: ScheduleIcon
  machine?: string
  /** host/owner/name of the origin, "" for none; absent from a daemon older than it. */
  repo?: string
}
export interface ScheduleAssistant {
  id: string
  label?: string
  /** This daemon takes `archive_codex_conversation` for this assistant; absent on an older one. */
  scheduleArchive?: boolean
}
export interface SchedulePlaces {
  places?: SchedulePlace[]
  assistants?: ScheduleAssistant[]
  unanswered?: unknown[]
}

/** A refusal as `net/fetch.js` hands it on: the code, and `app` or `reason` when there is one. */
export type ScheduleFailure = Error & { code?: string; app?: string; reason?: string }

/** `net/fetch.js`'s `jsonFetch`, with credentials and refusal metadata retained. */
const jsonFetch = makeJSONFetch({
  words: {
    offline: (T as Record<string, string>).webOffline,
    requestFailed: (T as Record<string, string>).webRequestFailed,
    notJSON: (T as Record<string, string>).webNotJSON,
  },
  defaults: { credentials: "same-origin" },
  refusalFields: [
    { source: "app", target: "app", type: "string" },
    { source: "reason", target: "reason", type: "string" },
  ],
})

/** `net/fetch.js`'s `post`. */
function post(body: unknown, extra: Record<string, string>): RequestInit {
  return {
    method: "POST",
    headers: { "Content-Type": "application/json", ...extra },
    body: JSON.stringify(body || {}),
  }
}

/**
 * `?machine=<id>`, or nothing. Over Cloud a schedule lives on the machine that
 * runs it, and the list names that machine on each row
 * (`cloud/schedule-machines.ts`); the relay seam routes a request that names
 * one there. On a daemon's own network nothing names one, so every URL is
 * exactly what it was.
 */
function on(machine?: string): string {
  return machine ? "?machine=" + encodeURIComponent(machine) : ""
}

type ScheduleDetail = { schedule?: ScheduleRecord }

/**
 * The detail answers the list's project lookup has already had, by machine and
 * id (`scheduleApi.knownSchedule`). The list is read every minute and a row
 * whose list entry names no project used to be read whole again each time; a
 * schedule's project only changes when the schedule is written, and every write
 * from this page goes through `scheduleApi`, which forgets the row it wrote. A
 * failed read is not remembered.
 */
const knownDetails = new Map<string, Promise<ScheduleDetail>>()
const detailKey = (id: string, machine?: string) => (machine || "") + "\u0000" + id

function readSchedule(id: string, machine?: string): Promise<ScheduleDetail> {
  return jsonFetch<ScheduleDetail>("/v1/orchestrator/schedules/" + encodeURIComponent(id) + on(machine))
}

/** The transport, as `net/live.js` spells it. Each write mints its own key, once per press. */
export const scheduleApi = {
  schedules: (machine?: string, signal?: AbortSignal) =>
    jsonFetch<ScheduleList>("/v1/orchestrator/schedules" + on(machine), { signal }),
  /** Always asks: the editor and the history read what is there now. */
  schedule: (id: string, machine?: string) => readSchedule(id, machine),
  /** The list's project lookup: a row already answered is not asked again. */
  knownSchedule: (id: string, machine?: string): Promise<ScheduleDetail> => {
    const key = detailKey(id, machine)
    const held = knownDetails.get(key)
    if (held) return held
    const asked = readSchedule(id, machine)
    knownDetails.set(key, asked)
    asked.catch(() => {
      if (knownDetails.get(key) === asked) knownDetails.delete(key)
    })
    return asked
  },
  createSchedule: (schedule: ScheduleBody | Record<string, unknown>, key = uuid()) =>
    jsonFetch<ScheduleWriteAnswer>("/v1/orchestrator/schedules", post(schedule, { "Idempotency-Key": key })),
  updateSchedule: (id: string, schedule: ScheduleBody | Record<string, unknown>, machine?: string) => {
    knownDetails.delete(detailKey(id, machine))
    const opts = post(schedule, { "Idempotency-Key": uuid() })
    opts.method = "PATCH"
    return jsonFetch<ScheduleWriteAnswer>("/v1/orchestrator/schedules/" + encodeURIComponent(id) + on(machine), opts)
  },
  deleteSchedule: (id: string, machine?: string) => {
    knownDetails.delete(detailKey(id, machine))
    return jsonFetch<{ ok?: boolean; deleted?: string }>("/v1/orchestrator/schedules/" + encodeURIComponent(id) + on(machine), {
      method: "DELETE",
      headers: { "Idempotency-Key": uuid() },
    })
  },
  runSchedule: (id: string, machine?: string, force = false) =>
    jsonFetch<Record<string, unknown>>(
      "/v1/orchestrator/schedules/" + encodeURIComponent(id) + "/run" + on(machine),
      post(force ? { force: true } : {}, { "Idempotency-Key": uuid() }),
    ),
  places: (machine?: string) => jsonFetch<SchedulePlaces>("/v1/places" + on(machine)),
  /** `net/live.js`'s `resumePlace`, as `start-bridge.ts` spells it. */
  resumePlace: (id: string, session: string, assistant?: string | null) => {
    let path = "/v1/places/" + encodeURIComponent(id) + "/resume/"
    if (assistant) path += encodeURIComponent(assistant) + "/"
    path += encodeURIComponent(session)
    return jsonFetch<{ id?: string; attach?: string }>(path, post({}, { "Idempotency-Key": uuid() }))
  },
}

/* ---- the copied functions, typed ------------------------------------------- */

export const strings = T as Record<string, string>
export const fill = fillOriginal as (s: string, holes: Record<string, unknown>) => string
export const esc = escOriginal as (s: unknown) => string
export const drawIcon = drawIconOriginal as (canvas: HTMLCanvasElement, icon: ScheduleIcon, cellPx: number) => boolean
export const tint = tintOriginal as (hex: string | undefined) => string
export const shortPath = shortPathOriginal as (path: string | undefined) => string
export const uuid = uuidOriginal as () => string
export const failureSentence = failureSentenceOriginal as (
  error: unknown,
  options: { sentence?: string; fallback: string } | string,
) => string
export const unansweredSentence = unansweredSentenceOriginal as (answer: unknown) => string

export const scheduleRunsHTML = scheduleRunsHTMLOriginal as (
  runs: ScheduleRun[] | undefined,
  at: number,
  terminalIsOpen: (id: string) => boolean,
) => string
export const scheduleRunPlace = scheduleRunPlaceOriginal as (
  run: ScheduleRun | null,
  places: SchedulePlace[],
) => SchedulePlace | null

export const loadScheduleProjects = loadScheduleProjectsOriginal as (
  schedules: ScheduleListRow[],
  readSchedule: ((id: string) => Promise<{ schedule?: ScheduleRecord }>) | null,
  readPlaces: (() => Promise<SchedulePlaces>) | null,
) => Promise<ScheduleListRow[]>
export const createPlacesCache = createPlacesCacheOriginal as (options: {
  places: (machine?: string) => Promise<SchedulePlaces>
}) => { read: () => Promise<SchedulePlaces>; forget: () => void }

export type ScheduleRunWords = Record<
  "button" | "running" | "confirm" | "accepted" | "active" | "spent" | "dispatchOff" | "writeOff" | "gone" | "failed",
  string
>
export const scheduleRunCopy = (language: string): ScheduleRunWords =>
  adaptedWords(scheduleRunCopyOriginal(language), language)
export const scheduleRunMessage = (error: unknown, language: string): string =>
  machineWording(scheduleRunMessageOriginal(error, language), language)
export const scheduleRunConfirmation = (title: string, language: string): string =>
  scheduleRunCopy(language).confirm.replace("{title}", title || "Schedule")

// Every word is a string except `states`, a table of the timeline's words, which this page reads
// only through `scheduleWebhookTimelineHTML`.
export const scheduleWebhookCopy = (language: string): Record<string, string> =>
  adaptedWords(scheduleWebhookCopyOriginal(language), language) as unknown as Record<string, string>
export const scheduleWebhookHelpHTML = (language: string): string =>
  machineWording(scheduleWebhookHelpHTMLOriginal(language), language)
export const scheduleWebhookCurlExample = scheduleWebhookCurlExampleOriginal as () => string
export const scheduleWebhookManagementWarning = (hook: unknown, context: Record<string, unknown>): string =>
  machineWording(scheduleWebhookManagementWarningOriginal(hook, context), String(context.language || "en"))
export const scheduleWebhookCanGenerate = scheduleWebhookCanGenerateOriginal as (
  hook: unknown,
  context: Record<string, unknown>,
) => boolean
export const scheduleWebhookTimelineHTML = (
  deliveries: unknown[],
  observed: Record<string, unknown>,
  language: string,
): string => machineWording(scheduleWebhookTimelineHTMLOriginal(deliveries, observed, language), language)

export interface ScheduleWebhookHook {
  clock_only?: boolean
  hook_id: string
  state: string
  revision: number
  availability?: string
}
export interface ScheduleWebhookSecretResult {
  hook: ScheduleWebhookHook | null
  publicURL: string | null
  secretAvailable: boolean
  duplicate: boolean
}
export interface ScheduleWebhookClientAPI {
  read(hookID: string): Promise<{ hook?: ScheduleWebhookHook } | ScheduleWebhookHook>
  deliveries(hookID: string): Promise<{ deliveries?: unknown[] }>
  entitlements(): Promise<string | null>
  create(machineID: string): Promise<ScheduleWebhookSecretResult>
  rotate(hookID: string, revision: number): Promise<ScheduleWebhookSecretResult>
  disable(hookID: string, revision: number): Promise<{ hook?: ScheduleWebhookHook } | ScheduleWebhookHook>
  /** The copied client's own request seam: session cookie, JSON, an `Idempotency-Key` when `mutate`. */
  send(method: string, path: string, body: unknown, mutate: boolean, exactIdempotencyKey?: string): Promise<{ hook?: ScheduleWebhookHook } | ScheduleWebhookHook>
  observe(hookID: string, deliveryID: string, receiptVersion: number): Promise<Record<string, unknown>>
}
export const ScheduleWebhookClient = ScheduleWebhookClientOriginal as unknown as new (options: {
  origin: string
  fetch?: typeof globalThis.fetch
  idempotencyKey?: () => string
}) => ScheduleWebhookClientAPI
export const scheduleWebhookReceiptHeads = scheduleWebhookReceiptHeadsOriginal as (
  deliveries: unknown[],
) => { deliveryID: string; receiptVersion: number }[]
export const shouldObserveScheduleWebhook = shouldObserveScheduleWebhookOriginal as (context: {
  open: boolean
  visibilityState: string
  renderedVersion: number
}) => boolean
export const generateAndBindScheduleWebhook = generateAndBindScheduleWebhookOriginal as (
  client: ScheduleWebhookClientAPI,
  bind: (scheduleID: string, hookID: string, replaceHookID: string | null) => Promise<ScheduleWebhookHook>,
  machineID: string,
  scheduleID: string,
  currentHook: ScheduleWebhookHook | null,
) => Promise<ScheduleWebhookSecretResult>

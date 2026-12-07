import { makeJSONFetch } from "@clawdline/core/refusal"
import { catalogStrings as T } from "../../catalog.ts"
import { escapeHTML as esc, uuid } from "../../lib/format-helpers.ts"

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
  unanswered?: SchedulePlacesGap[]
  unconfirmed?: unknown[]
}

/** A refusal as `net/fetch.js` hands it on: the code, and `app` or `reason` when there is one. */
export type ScheduleFailure = Error & { code?: string; app?: string; reason?: string }

/** `net/fetch.js`'s `jsonFetch`, with credentials and refusal metadata retained. */
const jsonFetch = makeJSONFetch({
  words: {
    offline: T.webOffline,
    requestFailed: T.webRequestFailed,
    notJSON: T.webNotJSON,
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

function relativeTime(unix: number, at: number) {
  if (!unix) return "";
  let seconds = unix - (at || Date.now() / 1000);
  let absolute = Math.abs(seconds);
  const unit = absolute < 90 * 60 ? "minute" : (absolute < 36 * 3600 ? "hour" : "day");
  let size = unit === "minute" ? 60 : (unit === "hour" ? 3600 : 86400);
  let value = Math.round(seconds / size);
  if (!value) value = seconds < 0 ? -1 : 1;
  try {
    return new Intl.RelativeTimeFormat(document.documentElement.lang || undefined,
      { numeric: "auto" }).format(value, unit);
  } catch { // refusal-ok: This is a formatting fallback for a locale Intl cannot use.
    const amount = Math.abs(value) + unit.charAt(0);
    return value < 0 ? amount + " ago" : "in " + amount;
  }
}

function result(value: unknown) {
  let state = String(value || "").toLowerCase();
  if (state === "success") return { state: state, label: T.webTaskDone };
  if (state === "failure" || state === "timeout" || state === "cancelled"
    || state === "spawn_failed") return { state: state, label: T.webTaskFailed };
  if (state === "queued" || state === "spawning" || state === "briefed") {
    return { state: state, label: T.webTaskRunning };
  }
  return { state: "none", label: "—" };
}

/** Resolve a retained occurrence against the bounded opaque-place listing.
*
* The run owns this path, not the schedule's current task template: editing a schedule must not
* move an older conversation to a directory it never ran in. */
export function scheduleRunPlace(run: ScheduleRun | null, places: SchedulePlace[]) {
  let path = run && run.project_dir;
  return (places || []).filter(function (place) {
    return place && place.path === path;
  })[0] || null;
}

/** One schedule's retained task records, newest first as the server supplied them.
*
* A run can do one of three honest things: open the terminal that is still on the Session list,
* resume a proven conversation after that tab has gone, or remain a readable result with no
* action. `terminalIsOpen` is injected so the small renderer stays testable without importing the
* live Session store. */
export function scheduleRunsHTML(runs: ScheduleRun[] | undefined, at: number, terminalIsOpen: (id: string) => boolean) {
  return (runs || []).map(function (value) {
    const run: Partial<ScheduleRun> = value || {};
    let outcome = result(run.state);
    let open = !!(run.terminal_id && typeof terminalIsOpen === "function"
      && terminalIsOpen(run.terminal_id));
    let action = open ? "open" : (run.session_id ? "resume" : "none");
    let actionLabel = open ? T.webResumeLive
      : (action === "resume" ? T.webResumeWith : outcome.label);
    let created = run.created ? new Date(run.created * 1000) : null;
    let when = created ? created.toLocaleString() : "";
    let relative = run.created ? relativeTime(run.created, at) : "";
    let assistant = String(run.assistant || "");
    let project = String(run.project_dir || "");
    let projectParts = project.split("/").filter(Boolean);
    let projectLabel = project === "/" ? "/" : (projectParts.pop() || "");
    // The timestamp already owns the first row. Repeating the same relative time under the
    // summary made the compact phone layout look like two different timestamps.
    let meta = [assistant, projectLabel].filter(Boolean).join(" · ");
    let summary = run.summary || "";
    return '<li class="schedule-run">' +
      '<button type="button" class="schedule-run-button" data-task-id="' +
        esc(run.task_id || "") + '" data-action="' + action + '"' +
        (action === "none" ? " disabled" : "") + '>' +
        '<span class="schedule-run-state" data-state="' + esc(outcome.state) + '">' +
          esc(outcome.label) + '</span>' +
        '<time class="schedule-run-time"' + (when ? ' title="' + esc(when) + '"' : '') +
          '>' + esc(relative || when) + '</time>' +
        // The summary is clamped to two lines in schedules.css. The title keeps the
        // whole sentence reachable where a pointer exists, without letting one verbose
        // run bury the ones under it.
        (summary ? '<span class="schedule-run-summary" title="' + esc(summary) + '">' +
          esc(summary) + '</span>' : '') +
        '<span class="schedule-run-meta"' +
          (project ? ' title="' + esc(project) + '"' : '') + '>' + esc(meta) + '</span>' +
        '<span class="schedule-run-action">' + esc(actionLabel) + '</span>' +
      '</button></li>';
  }).join("");
}

function projectLabel(path: string) {
  let parts = String(path || "").replace(/\/+$/, "").split("/");
  return parts[parts.length - 1] || path || "";
}

/** Where each row will run, taken from the list when the list says, and read per row only when it
*  does not.
*
*  **A read that is skipped is the only read that is reliably fast.** The list route used to carry
*  no task-template field on the principle that the ambient response stays narrow, and this
*  function paid for that with one detail read per valid row — on a refresh that runs every
*  minute. Measured on the Cloud path: eight machine-scoped reads a minute from one open tab,
*  6,358 in a day, 74 MB, and the answers byte-identical hundreds of times over. They are not free
*  merely because they are small: they enter the Mac's single background read lane, and a
*  transcript somebody has just opened queues behind all of them.
*
*  So `project_dir` now comes down with the row. The per-row read stays for a Mac that does not
*  send it yet, which is the only case that still costs anything. A missing or vanished detail
*  remains local to its row: the summary is still truthful and must not disappear because one
*  follow-up read lost a race with an edit or delete. */
export function loadScheduleProjects(
  schedules: ScheduleListRow[],
  readSchedule: ((id: string) => Promise<ScheduleDetail>) | null,
  readPlaces: (() => Promise<SchedulePlaces>) | null,
): Promise<ScheduleListRow[]> {
  let list = schedules || [];
  let details = Promise.all(list.map(function (schedule) {
    let carried = schedule && schedule.project_dir;
    if (typeof carried === "string" && carried) return Promise.resolve(schedule);
    if (typeof readSchedule !== "function") return Promise.resolve(schedule);
    if (!schedule || !schedule.id || schedule.state === "invalid") {
      return Promise.resolve(schedule);
    }
    const { id } = schedule;
    return Promise.resolve().then(() => readSchedule(id)).then(function (data) {
      let task = data && data.schedule && data.schedule.task;
      let project = task && task.project_dir;
      return typeof project === "string" && project
        ? Object.assign({}, schedule, { project_dir: project }) : schedule;
    }).catch(function () { return schedule; });
  }));
  return details.then(function (withDetails) {
    // The Projects list only names paths these rows hold. A list with none — no schedules, or
    // none that names a Project — has nothing to label, and is not a reason to ask.
    let named = withDetails.some(function (schedule) {
      return schedule && typeof schedule.project_dir === "string" && schedule.project_dir;
    });
    let places = named && typeof readPlaces === "function"
      ? Promise.resolve().then(readPlaces).then(function (data) {
        return (data && data.places) || [];
      }).catch(function () { return []; })
      : Promise.resolve([]);
    return places.then(function (list) { return [withDetails, list] as const; });
  }).then(function (answer) {
    return answer[0].map(function (schedule) {
      let path = schedule && schedule.project_dir;
      if (!path) return schedule;
      let place = answer[1].filter(function (candidate) {
        return candidate && candidate.path === path;
      })[0];
      return Object.assign({}, schedule, { project: {
        path: path,
        label: (place && place.label) || projectLabel(path),
        icon: (place && place.icon) || null
      } });
    });
  });
}

/* The Projects list, read at most once every few minutes rather than once a minute.
*
* It answers one question here — the label and icon for a path this list already holds — and that
* answer changes when somebody adds or renames a Project, which is not a per-minute event. On the
* Cloud path it was one machine-scoped read every refresh, byte-identical hundreds of times a day,
* queued in the same single lane as the transcript somebody had just opened.
*
* The cache lives here rather than inside `loadScheduleProjects` so that function stays a pure
* one, and its tests keep passing their own reader without one run's answer reaching the next.
* A refused read is not cached.
*
* **A partial answer is kept, and only its gap is asked again.** An answer naming a machine that
* could have answered and did not (`unanswered`) used to be thrown away whole, so an account with
* one Mac offline — or one machine this browser is not paired with, which `places()` always names —
* asked every machine again every minute. Now what answered is kept for the TTL; each machine that
* did not is asked on its own, at most once per `PLACES_RETRY_MS`, and its answer is merged in. A
* `machine_pairing_required` row is this browser's own fact, which asking cannot change, so it is
* never re-asked here. An answer with `unconfirmed` machines — never asked at all — is not kept. */
let PLACES_CACHE_TTL_MS = 5 * 60 * 1000;
let PLACES_RETRY_MS = 2 * 60 * 1000;

/** The `unanswered` rows asking again could change. */
function retryablePlacesGap(data: SchedulePlaces) {
  let rows = data && Array.isArray(data.unanswered) ? data.unanswered : [];
  return rows.filter(function (row): row is SchedulePlacesGap & { machine: string } {
    return !!row && typeof row.machine === "string" && !!row.machine
      && (row.error as { code?: string } | null)?.code !== "machine_pairing_required";
  });
}

/**
* `value` with each machine that answered on its own merged in: its Projects replace any it had,
* its assistants join the list, and it leaves `unanswered`. A machine that failed again keeps its
* row with the newer failure.
*/
function mergePlacesGap(value: SchedulePlaces, results: PlacesRead[]) {
  let answered = new Map<string, SchedulePlaces>();
  let failed = new Map<string, unknown>();
  (results || []).forEach(function (result) {
    if (!result || typeof result.machine !== "string") return;
    if ("error" in result && result.error) failed.set(result.machine, result.error);
    else answered.set(result.machine, "answer" in result ? result.answer || {} : {});
  });
  let places = ((value && value.places) || []).filter(function (place) {
    return !(place && place.machine !== undefined && answered.has(place.machine));
  });
  let assistants = ((value && value.assistants) || []).slice();
  let assistantIDs = new Set(assistants.map(function (assistant) { return assistant && assistant.id; }));
  answered.forEach(function (answer) {
    (answer.places || []).forEach(function (place) { places.push(place); });
    (answer.assistants || []).forEach(function (assistant) {
      if (!assistant || assistantIDs.has(assistant.id)) return;
      assistantIDs.add(assistant.id);
      assistants.push(assistant);
    });
  });
  let unanswered = ((value && value.unanswered) || []).filter(function (row) {
    return !(row && row.machine !== undefined && answered.has(row.machine));
  }).map(function (row) {
    return row && row.machine !== undefined && failed.has(row.machine) ? Object.assign({}, row, { error: failed.get(row.machine) }) : row;
  });
  return Object.assign({}, value, { places: places, assistants: assistants, unanswered: unanswered });
}

/**
* One Projects cache: `read()` answers from it while it is fresh, and asks `places(machine)` for
* each machine in its gap once per `retryMs`. `places()` with no machine is the whole list.
*/
type SchedulePlacesGap = { machine?: string; label?: string; error?: unknown }
type PlacesRead = { machine: string; answer: SchedulePlaces } | { machine: string; error: unknown }
type PlacesCacheEntry = { at: number; retryAt: number | null; value: SchedulePlaces }

export function createPlacesCache(options: {
  places(machine?: string): Promise<SchedulePlaces>
  now?: () => number
  ttlMs?: number
  retryMs?: number
}) {
  let places = options.places;
  let now = typeof options.now === "function" ? options.now : function () { return Date.now(); };
  let ttlMs = options.ttlMs || PLACES_CACHE_TTL_MS;
  let retryMs = options.retryMs || PLACES_RETRY_MS;
  let entry: PlacesCacheEntry | null = null;

  function askGap(held: PlacesCacheEntry) {
    let gap = retryablePlacesGap(held.value);
    held.retryAt = now() + retryMs;
    return Promise.all(gap.map(function (row) {
      return Promise.resolve().then(function () { return places(row.machine); })
        .then(function (answer) { return { machine: row.machine, answer: answer }; },
          function (error) { return { machine: row.machine, error: error }; });
    })).then(function (results) {
      if (entry !== held) return held.value;
      held.value = mergePlacesGap(held.value, results);
      if (!retryablePlacesGap(held.value).length) held.retryAt = null;
      return held.value;
    });
  }

  return {
    read: function () {
      let held = entry;
      if (held && now() - held.at < ttlMs) {
        if (held.retryAt !== null && now() >= held.retryAt) return askGap(held);
        return Promise.resolve(held.value);
      }
      return Promise.resolve().then(function () { return places(); }).then(function (data) {
        // Machines never asked (`unconfirmed`) are a gap this cache cannot fill one by one.
        if (!(data && Array.isArray(data.unconfirmed) && data.unconfirmed.length)) {
          entry = { at: now(), value: data,
            retryAt: retryablePlacesGap(data).length ? now() + retryMs : null };
        }
        return data;
      });
    },
    forget: function () { entry = null; }
  };
}

const english = {
  button: "Run now",
  running: "Starting…",
  confirm: "Run {title} now? This starts real work on your machine. If a scheduled occurrence is currently due, this run counts as that occurrence.",
  accepted: "Run accepted. Refreshing its execution history…",
  active: "This schedule already has a run in progress.",
  spent: "This one-time schedule has already run. Create a new schedule to run it again.",
  dispatchOff: "Task dispatch is switched off. Turn on Settings → Remote → Agent tasks on the machine.",
  writeOff: "Remote writes are switched off. Turn on Settings → Remote on the machine.",
  gone: "This schedule is no longer on the machine.",
  failed: "The schedule could not be started."
};

const traditional = {
  button: "立即執行",
  running: "正在啟動…",
  confirm: "要立即執行「{title}」嗎？這會在你的機器啟動真實工作。若目前已有到期的排程時段，這次執行會算作該次排程。",
  accepted: "已接受立即執行；正在重新讀取執行紀錄…",
  active: "此排程已有一個執行中的工作。",
  spent: "這個單次排程已經執行過；若要再次執行，請建立新排程。",
  dispatchOff: "工作派送已關閉；請在機器的「設定 → 遠端 → Agent 工作」開啟。",
  writeOff: "遠端寫入已關閉；請在機器的「設定 → 遠端」開啟。",
  gone: "機器上已經沒有這個排程。",
  failed: "無法啟動這個排程。"
};

export function scheduleRunCopy(language: string) {
  let normalized = String(language || "").toLowerCase();
  return normalized === "zh-hant" || normalized.indexOf("zh-tw") === 0
    || normalized.indexOf("zh-hk") === 0 ? traditional : english;
}

export function scheduleRunMessage(error: unknown, language: string): string {
  const copy = scheduleRunCopy(language);
  switch ((error as { code?: unknown } | null)?.code) {
    case "schedule_active": return copy.active;
    case "schedule_spent": return copy.spent;
    case "orchestrator_disabled": return copy.dispatchOff;
    case "write_disabled": return copy.writeOff;
    case "not_found": return copy.gone;
    default: return copy.failed;
  }
}

export function scheduleRunConfirmation(title: string, language: string): string {
  return scheduleRunCopy(language).confirm.replace("{title}", title || "Schedule");
}

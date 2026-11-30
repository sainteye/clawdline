import { confirmAction } from "../confirm-action.js"
import { paintActionProgress } from "../ui/ActionProgress.js"
import { catalogWord, currentCatalogTag } from "../catalog.js"
import { assistantAdmits, assistantLabel, isAssistant, type AssistantFacts } from "../session/antigravity-ui.js"
import { STATUS_FRESH_MS } from "../cloud/status-projection.js"
import { loadingSkeletonHTML } from "../loading-skeleton.js"
import { useEffect, useLayoutEffect, useRef } from "react"
import * as L from "../legacy/bridge.js"
import { nextWord, type NextWord } from "../next-strings.js"
import { focusModalContainer } from "../modal-focus.js"
import { toast } from "../overlays/index.js"
import { readAnswer, readFailure, readReady, type ReadState } from "../read-state.js"
import { invalidScheduleErrorHTML } from "../schedule-errors.js"
import { isTriggerOnly, scheduleNextLine, scheduleTimeZone, scheduleWhenFields } from "../schedule-when.js"
import { historyRecordFor, shouldOpenHistory } from "../schedule-history-open.js"
import { CHECK_ICON, COPY_ICON, maskedWebhookURL } from "../schedule-webhook-url.js"
import { runScheduleWithForce } from "../schedule-force-run.js"
import { laneOnScreen, laneOwesRead, scheduleRetryDelayMs, SCHEDULE_READ_DEADLINE_MS } from "./schedules-lane.js"
import { HeldReads } from "../poll.js"
import { client, followsRelay, readWithConnectionRetry } from "../client.js"
import { ModelCatalogReader } from "../model-catalog/reader.js"
import { machineCatalogSource } from "../model-catalog/machine.js"
import { catalogPicker } from "../model-catalog/picker.js"
import { appendCatalogStatus, catalogEffortOptions, pickerWords } from "../model-catalog/ui.js"
import { agentName } from "../project-assistants/fallback-settings.js"
import { ScheduleRecovery, retainScheduleRows } from "./schedules-recovery.js"
import "../schedule-errors.css"
import {
  createPlacesCache,
  drawIcon,
  esc,
  failureSentence,
  fill,
  generateAndBindScheduleWebhook,
  loadScheduleProjects,
  scheduleApi,
  scheduleRunConfirmation,
  scheduleRunCopy,
  scheduleRunMessage,
  scheduleRunPlace,
  scheduleRunsHTML,
  scheduleWebhookCanGenerate,
  scheduleWebhookCopy,
  scheduleWebhookCurlExample,
  scheduleWebhookHelpHTML,
  scheduleWebhookManagementWarning,
  scheduleWebhookReceiptHeads,
  scheduleWebhookTimelineHTML,
  shouldObserveScheduleWebhook,
  shortPath,
  strings,
  tint,
  unansweredSentence,
  uuid,
  type ScheduleAssistant,
  type ScheduleBody,
  type ScheduleFailure,
  type ScheduleList,
  type ScheduleListRow,
  type SchedulePlace,
  type SchedulePlaces,
  type ScheduleRecord,
  type ScheduleRun,
} from "../legacy/schedules-bridge.js"
import { clockExecutor, clockRule, clockScheduleRecord, type ScheduleClock } from "../cloud/schedule-clock.js"
import { scheduleWebhookManagement } from "../cloud/schedule-webhooks.js"
import {
  choosesMachine,
  groupSchedules,
  machineNamed,
  machineWords,
  noteScheduleMachineAnswered,
  onScheduleFleet,
  recheckSchedulePresence,
  rememberScheduleOwners,
  scheduleFleet,
  scheduleOwner,
  silentMachineWord,
  type ScheduleMachine,
} from "../cloud/schedule-machines.js"
import {
  askAgainBeforeRefusing,
  moveSchedule,
  planScheduleMove,
  refusedAsStaleRevision,
  refusedByOlderBinder,
  refusedByOlderTarget,
  targetBody,
  type MoveHook,
  type MoveReadings,
  type MoveRefusal,
  type MoveWrites,
} from "../cloud/schedule-move.js"
import "./schedules/machines.css"
import "./schedules/history.css"
import overlaysMarkup from "./schedules/overlays.html?raw"

/**
 * Schedules: `details#schedules` under the session list, and the three sheets
 * it opens — `#schedule-history` (a schedule's retained runs), `#schedule-form`
 * (making, changing and removing one) and `#schedule-delete-confirm`.
 *
 * Not a drawer page, so this module exports no `page`; `Sessions.tsx` draws the
 * section where the original's `index.html` has it, inside `#list-scroll`.
 *
 * The section's element and its summary are React's, drawn once with the
 * markup's own props; everything that changes — `hidden`, the count, the rows —
 * is written by `renderSchedules` below, as `view/schedules.js` writes it. The
 * three sheets are the original's markup between their own tags
 * (`index.html` 1183–1336, comments included), put into the body right after
 * `#root` the first time the section is drawn, which is where the original
 * has them: at body level, after the app. React owns none of them.
 *
 * React fills the form and run-history sheets here. Their retired Swift source
 * copies have been removed. `net/schedules.js`'s lane is here too: it
 * reads `api` and `S.arrived` and draws through `renderSchedules`, which looks
 * its elements up at import. The pure parts of those files — the rows of a
 * schedule's runs, the project labels, the places cache, Run now's words and
 * the webhook panel's words — are imported from the copies.
 *
 * Differences from the original, each a fact about this console rather than a
 * choice about the screen:
 *
 * - **`write` is assumed until refused** (`S.write`), as `session/Start.tsx`
 *   assumes it: this daemon's health carries no `write` flag.
 * - **The webhook panel is Cloud-only.** The hosted gate installs the same
 *   account-authenticated management client and encrypted Mac binding command
 *   as the original. The daemon-served page installs nothing, so the panel
 *   remains hidden there rather than pretending a local browser has a Cloud
 *   account session.
 * - **A resumed run opens its session when it arrives** rather than through
 *   `Start.began`'s "starting" band, which `session/Start.tsx` does not export.
 * - **Escape and the list keys.** `input/keys.js` closes the form from its own
 *   chain and ignores the list keys while it is open; `App`'s chain does not
 *   know this sheet, so the form answers them itself before they reach it.
 */

/* ---- shared ------------------------------------------------------------- */

const T = () => strings
function el<E extends HTMLElement = HTMLElement>(id: string): E {
  return document.getElementById(id) as E
}
function lang(): string {
  return document.documentElement.lang
}

// `S.write`: true until a write is refused with `write_disabled`.
let write = true
// `S.arrived`: set from the page's `arrived`.
let arrivedFlag = false

/** How this page opens a session by row id, handed in by `Sessions.tsx`. */
const host: { open: (id: string, machineID?: string) => void;
  canOpen: (id: string, machineID?: string) => boolean } = {
  open: () => {}, canOpen: (id) => !!L.byId(id),
}

/* ---- view/schedules.js: the rows ------------------------------------------ */

function relativeTime(unix: number | undefined, at?: number): string {
  if (!unix) return ""
  const seconds = unix - (at || Date.now() / 1000)
  const absolute = Math.abs(seconds)
  const unit: Intl.RelativeTimeFormatUnit = absolute < 90 * 60 ? "minute" : absolute < 36 * 3600 ? "hour" : "day"
  const size = unit === "minute" ? 60 : unit === "hour" ? 3600 : 86400
  let value = Math.round(seconds / size)
  if (!value) value = seconds < 0 ? -1 : 1
  try {
    return new Intl.RelativeTimeFormat(document.documentElement.lang || undefined, { numeric: "auto" }).format(value, unit)
  } catch {
    // refusal-ok: Intl.RelativeTimeFormat refusing a locale is not a machine refusal and carries no code
    const amount = Math.abs(value) + unit.charAt(0)
    return value < 0 ? amount + " ago" : "in " + amount
  }
}

function result(value: unknown): { state: string; label: string } {
  const state = String(value || "").toLowerCase()
  if (state === "success") return { state, label: T().webTaskDone }
  if (state === "failure" || state === "timeout" || state === "cancelled" || state === "spawn_failed")
    return { state, label: T().webTaskFailed }
  if (state === "queued" || state === "spawning" || state === "briefed") {
    return { state, label: T().webTaskRunning }
  }
  return { state: "none", label: "—" }
}

const clocksByMachine = new Map<string, Map<string, ScheduleClock>>()

function linuxClockTarget(machine?: string): boolean {
  return !!machine && /^linux(?:_aws)?$/i.test(machineNamed(machine)?.platform || "")
}

async function loadClockRows(machine: string | undefined) {
  const management = scheduleWebhookManagement()
  if (!management || !machine || !linuxClockTarget(machine)) return
  try {
    const clocks = await management.clocks(machine)
    clocksByMachine.set(machine, new Map(clocks.map(clock => [clock.schedule_id, clock])))
  } catch {
    // The cloud-only metadata is optional to the machine's schedule inventory.
  }
}

function validRow(schedule: ScheduleListRow, at?: number): string {
  const clock = clocksByMachine.get(schedule.machine ?? scheduleFleet()?.current ?? "")?.get(schedule.id ?? "")
  if (clock) schedule = clockScheduleRecord({ ...schedule, id: clock.schedule_id }, clock)
  const outcome = result(schedule.last_run && schedule.last_run.state)
  const next = schedule.next_fire ? relativeTime(schedule.next_fire, at) : ""
  const nextTitle = schedule.next_fire ? new Date(schedule.next_fire * 1000).toLocaleString() : ""
  const enabled = schedule.enabled ? T().webScheduleEnabled : T().webScheduleDisabled
  let nextLine = scheduleNextLine(schedule, next, {
    next: T().webScheduleNext,
    disabled: T().webScheduleDisabled,
    noNext: T().webScheduleNoNext,
    triggerOnly: nextWord("scheduleTriggerOnlyNext"),
  })
  if (clock) nextLine = nextWord("scheduleClockHosted") + " · " + nextLine
  if (schedule.when?.every_days) nextLine = nextWord("scheduleIntervalSummary", { days: schedule.when.every_days, at: schedule.when.at || "" }) + " · " + nextLine
  const missed = schedule.last_missed_at
    ? '<time class="schedule-missed" title="' +
      esc(new Date(schedule.last_missed_at * 1000).toLocaleString()) +
      '">' +
      esc(T().webScheduleMissed + " " + relativeTime(schedule.last_missed_at, at)) +
      "</time>"
    : ""
  const projectData = schedule.project && typeof schedule.project === "object" ? schedule.project : null
  const project = projectData
    ? '<span class="schedule-project"><canvas class="schedule-project-mark" aria-hidden="true"></canvas>' +
      '<span class="schedule-project-name" title="' +
      esc(projectData.path || "") +
      '">' +
      esc(projectData.label || "") +
      "</span></span>"
    : ""
  const projectSeparator = project && nextLine ? '<span class="schedule-meta-sep" aria-hidden="true"> · </span>' : ""
  return (
    '<li class="schedule-row" data-id="' +
    esc(schedule.id) +
    '" role="button" tabindex="0" ' +
    'style="cursor:pointer">' +
    '<div class="schedule-name"><span class="enabled-dot" data-enabled="' +
    (schedule.enabled ? "1" : "0") +
    '" role="img" aria-label="' +
    enabled +
    '"></span>' +
    '<span class="schedule-title">' +
    esc(schedule.title || nextWord("scheduleUntitled")) +
    "</span></div>" +
    '<span class="schedule-result" data-state="' +
    esc(outcome.state) +
    '">' +
    esc(outcome.label) +
    "</span>" +
    '<div class="schedule-meta">' +
    project +
    projectSeparator +
    '<time class="schedule-next"' +
    (nextTitle ? ' title="' + esc(nextTitle) + '"' : "") +
    ">" +
    esc(nextLine) +
    "</time></div>" +
    missed +
    "</li>"
  )
}

function invalidRow(schedule: ScheduleListRow): string {
  return (
    '<li class="schedule-row invalid">' +
    '<div class="schedule-name"><span class="enabled-dot" data-enabled="invalid" role="img" aria-label="' +
    esc(nextWord("scheduleInvalidStatus")) +
    '"></span>' +
    '<span class="schedule-title">' +
    esc(schedule.file || nextWord("scheduleInvalid")) +
    "</span></div>" +
    '<span class="schedule-result" data-state="invalid">' +
    esc(nextWord("scheduleInvalidStatus")) +
    "</span>" +
    invalidScheduleErrorHTML(schedule, nextWord) +
    "</li>"
  )
}

/** `renderSchedules`, with its three elements looked up when it is called rather than at import. */
function renderSchedules(
  schedules: ScheduleListRow[] | undefined,
  at?: number,
  unanswered: NonNullable<ScheduleList["unanswered"]> = [],
): void {
  const section = document.getElementById("schedules")
  const count = document.getElementById("schedules-count")
  const rows = document.getElementById("schedule-rows")
  const list = schedules || []
  if (!section || !rows || !count) return
  const row = (schedule: ScheduleListRow) =>
    schedule && schedule.state === "invalid" ? invalidRow(schedule) : validRow(schedule || {}, at)
  // An account with more than one machine: one group per machine, each headed
  // by its name, and a machine that did not answer as a named line rather than
  // as a machine with no schedules. Everywhere else the list is drawn as it
  // always was.
  const fleet = scheduleFleet()
  const groups = choosesMachine(fleet) ? groupSchedules(list, unanswered, fleet) : null
  const drawn = groups ? groups.reduce((n, group) => n + group.rows.length, 0) : list.length
  section.hidden = false
  // First-run guidance hides an empty section (session/first-run.css); a machine
  // with schedules always shows them.
  section.dataset.scheduleCount = String(drawn || groups?.length || 0)
  if (!drawn && !groups?.length) {
    rows.innerHTML = ""
    count.textContent = ""
    return
  }
  count.textContent = drawn ? String(drawn) : ""
  rows.innerHTML = groups
    ? groups
        .map(
          (group) =>
            '<li class="schedule-machine" role="presentation"' +
            (group.unanswered ? ' data-state="' + (group.unanswered === "loading" ? "loading" : "unanswered") + '"' : "") +
            ">" +
            esc(group.unanswered === "loading" ? machineWords(group.machine) + " · " + nextWord("schedulesLoading") :
              group.unanswered ? silentMachine(group.machine, group.unanswered) : machineWords(group.machine)) +
            "</li>" +
            (group.unanswered === "loading" && group.rows.length === 0
              ? '<li role="presentation">' + loadingSkeletonHTML(nextWord("schedulesLoading"), "SK-11") + '</li>'
              : group.rows.map(row).join("")),
        )
        .join("")
    : list.map(row).join("")
  const projects: Record<string, NonNullable<ScheduleListRow["project"]>> = {}
  list.forEach((schedule) => {
    if (schedule && schedule.id && schedule.project) projects[schedule.id] = schedule.project
  })
  const rendered = rows.querySelectorAll<HTMLElement>(".schedule-row[data-id]")
  for (let i = 0; i < rendered.length; i++) {
    const projectData = projects[rendered[i].dataset.id || ""]
    if (!projectData) continue
    const mark = rendered[i].querySelector<HTMLCanvasElement>(".schedule-project-mark")
    if (mark && !drawIcon(mark, projectData.icon, 3)) mark.classList.add("none")
    const name = rendered[i].querySelector<HTMLElement>(".schedule-project-name")
    if (name) name.style.color = projectData.icon ? tint(projectData.icon.accent) : ""
  }
}

/** When a machine was last heard from, as a clock time; with the date when it was not today. */
function seenClock(at: number): string {
  const when = new Date(at)
  const today = new Date().toDateString() === when.toDateString()
  const options: Intl.DateTimeFormatOptions = today
    ? { hour: "2-digit", minute: "2-digit" }
    : { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }
  return when.toLocaleString(lang() || undefined, options)
}

/** A machine that did not answer, in the words `silentMachineWord` chooses. */
function silentMachine(machine: ScheduleMachine, code: string | null): string {
  const name = machineWords(machine)
  const word = silentMachineWord(machine, code)
  return nextWord(word, word === "scheduleMachineOffline"
    ? { machine: name, time: seenClock(machine.seenAt ?? 0) } : { machine: name })
}

/* ---- net/schedules.js: the one-minute lane -------------------------------- */

/**
 * Whether this section is on somebody's screen, from the layout the
 * stylesheet decided (`schedules-lane.ts` says why it is asked this way).
 */
function sectionOnScreen(): boolean {
  if (typeof document === "undefined") return true
  const host = document.getElementById("schedules")?.parentElement
  if (!host) return true
  return laneOnScreen({
    laidOut: host.getClientRects().length > 0,
    visibility: typeof getComputedStyle === "function" ? getComputedStyle(host).visibility : "visible",
    booting: document.documentElement.classList.contains("booting"),
  })
}

// The direct lane can still draw a late answer. Cloud drops its relay
// waiter at the deadline so the next round can ask the machine again.
const scheduleReads = new HeldReads<ScheduleList>({ deadlineMs: SCHEDULE_READ_DEADLINE_MS })

function schedulesVisible(): boolean {
  const section = document.querySelector<HTMLDetailsElement>("#schedules")
  return !!section?.open && !section.hidden && sectionOnScreen()
}

function readSchedules(machine: string | undefined, key: string, late: (data: ScheduleList) => void): Promise<ScheduleList> {
  if (!followsRelay()) return scheduleReads.read(key, () => scheduleApi.schedules(machine), late)
  return readWithConnectionRetry((signal) => scheduleApi.schedules(machine, signal), schedulesVisible,
    { deadlineMs: SCHEDULE_READ_DEADLINE_MS })
}

const Schedules = (() => {
  let started = false
  let inFlight = false
  let lastAnswer: { schedules: ScheduleListRow[]; at?: number;
    unanswered: NonNullable<ScheduleList["unanswered"]> } | null = null
  let lastAnswerMachines = ""
  let readState: "loading" | "ready" | "failed" = "loading"
  let answerVersion = 0
  const recovery = new ScheduleRecovery()
  const machineKey = () => scheduleFleet()?.machines.map((machine) => machine.id).join(" ") ?? ""
  const paintReadState = () => {
    const state = document.getElementById("schedules-state")
    if (!state) return
    if (readState === "loading" && !lastAnswer) {
      state.innerHTML = loadingSkeletonHTML(nextWord("schedulesLoading"), "SK-11")
      state.hidden = false
      return
    }
    state.textContent = readState === "loading" ? nextWord("schedulesLoading") :
      readState === "failed" ? nextWord(lastAnswer ? "schedulesRefreshFailed" : "schedulesReadFailed") :
        lastAnswer?.schedules.length === 0 && lastAnswer.unanswered.length === 0 ? nextWord("schedulesEmpty") : ""
    state.hidden = !state.textContent
  }
  const projectBySchedule: Record<string, NonNullable<ScheduleListRow["project"]>> = {}
  // The Projects list, read at most once every few minutes (`createPlacesCache`),
  // one per machine: a place id is that machine's.
  const placesCaches = new Map<string, ReturnType<typeof createPlacesCache>>()
  function placesCache(machine: string | undefined) {
    const key = machine || ""
    let cache = placesCaches.get(key)
    if (!cache) {
      cache = createPlacesCache({ places: () => scheduleApi.places(machine) })
      placesCaches.set(key, cache)
    }
    return cache
  }

  /** Each row's project, read from the row's own machine. */
  function loadProjects(schedules: ScheduleListRow[]): Promise<ScheduleListRow[]> {
    const byMachine = new Map<string, ScheduleListRow[]>()
    for (const schedule of schedules) {
      const key = (schedule && schedule.machine) || ""
      byMachine.set(key, [...(byMachine.get(key) || []), schedule])
    }
    return Promise.all(
      [...byMachine].map(([key, rows]) => {
        const machine = key || undefined
        return loadScheduleProjects(rows, (id) => scheduleApi.knownSchedule(id, machine), placesCache(machine).read)
      }),
    ).then((parts) => {
      const loaded = new Map<string, ScheduleListRow>()
      for (const part of parts) for (const row of part) if (row && row.id) loaded.set(row.id, row)
      return schedules.map((schedule) => (schedule && schedule.id && loaded.get(schedule.id)) || schedule)
    })
  }
  let lastRefreshAt: number | null = null
  let lane: ReturnType<typeof setInterval> | null = null
  const LANE_MS = 60000

  const pageHidden = () => document.hidden === true

  /**
   * The lane's tick, and every other reason to look again: the section may have
   * come on screen — the phone's other pane, a window widened past the
   * breakpoint, the page seen again — or it may have been off it all along.
   * Read when what the section holds is older than the lane's own pace and
   * somebody can see it, and nothing otherwise, so a tick a moment after a
   * read of its own waits for the next one instead of asking twice.
   */
  // Reads that failed in a row, and the one retry waiting on them.
  let failedReads = 0
  let retryTimer: ReturnType<typeof setTimeout> | null = null

  /**
   * A read has settled. One that failed — wholly, or for one machine — is made
   * again soon, without a reload; an answer ends the run. Nothing is kept from
   * the failure: the retry is an ordinary read.
   */
  function settled(): void {
    if (retryTimer !== null) { clearTimeout(retryTimer); retryTimer = null }
    if (readState !== "failed") { failedReads = 0; return }
    failedReads++
    retryTimer = setTimeout(() => {
      retryTimer = null
      // Hidden or off screen: coming back reads at once (`watchVisibility`).
      if (readState !== "failed" || pageHidden() || !sectionOnScreen()) { lastRefreshAt = null; return }
      recovery.begin()
      refresh()
    }, scheduleRetryDelayMs(failedReads, LANE_MS))
  }

  function look(): void {
    if (!laneOwesRead({ pageHidden: pageHidden(), lastRefreshAt, now: Date.now(), everyMs: LANE_MS, onScreen: sectionOnScreen })) return
    recovery.begin()
    refresh()
  }

  function refresh(): void {
    if (inFlight || !arrivedFlag) return
    const fleet = scheduleFleet()
    if (choosesMachine(fleet)) { refreshFleet(fleet); return }
    inFlight = true
    answerVersion++
    lastRefreshAt = Date.now()
    const requestedMachines = machineKey()
    if (!lastAnswer) { readState = "loading"; paintReadState() }
    // One machine on screen asks that machine only. Asked of nobody in
    // particular, the read fans out to every machine on the account, and one
    // offline machine elsewhere made this machine's list "could not be read".
    const target = scheduleFleet()?.current || ""
    // Unaddressed, the read goes to whichever machine the page is on, so it is
    // the same read only while that has not changed.
    const sameRead = target || "@" + requestedMachines
    const answered = (data: ScheduleList): void => {
        if (requestedMachines !== machineKey()) return
        const schedules = (data && data.schedules) || []
        const at = data && data.at
        const unanswered = (data && data.unanswered) || []
        // With one machine to show, a machine that did not answer is the whole
        // inventory unknown: the same as a refusal, below. With several, it is
        // one named group and the rest still draw.
        if (unanswered.length && !choosesMachine(scheduleFleet())) throw new Error("schedule inventory unanswered")
        recovery.answered(scheduleFleet()?.current || "")
        rememberScheduleOwners(schedules)
        lastAnswer = { schedules: schedules.map((schedule) => {
            const project = schedule && schedule.id ? projectBySchedule[schedule.id] : undefined
            return project ? { ...schedule, project } : schedule
          }), at, unanswered }
        lastAnswerMachines = requestedMachines
        readState = "ready"
        renderSchedules(lastAnswer.schedules, at, unanswered)
        paintReadState()
        const version = ++answerVersion
        void loadClockRows(scheduleFleet()?.current).then(() => {
          if (requestedMachines === machineKey() && version === answerVersion && lastAnswer) {
            renderSchedules(lastAnswer.schedules, at, unanswered)
          }
        })
        // Labels are optional. A slow project read must not hold the inventory
        // lane open when another machine becomes readable.
        void loadProjects(schedules).then((withProjects) => {
          if (requestedMachines !== machineKey() || version !== answerVersion) return
          withProjects.forEach((schedule) => {
            if (schedule && schedule.id && schedule.project) projectBySchedule[schedule.id] = schedule.project
          })
          lastAnswer = { schedules: withProjects.map((schedule) => {
              const project = schedule && schedule.id ? projectBySchedule[schedule.id] : undefined
              return project && !schedule.project ? { ...schedule, project } : schedule
            }), at, unanswered }
          renderSchedules(lastAnswer.schedules, at, unanswered)
        }).catch(() => { /* Optional project labels do not invalidate the schedule inventory. */ })
    }
    // The answer came after its wait had failed and before any later read of
    // this machine: it is drawn like any other, and ends the run of retries.
    const late = (data: ScheduleList): void => {
      if (inFlight || requestedMachines !== machineKey()) return
      try { answered(data) } catch { return }
      settled()
      retryReadyMissing()
    }
    readSchedules(target || undefined, sameRead, late)
      .then(answered)
      .catch(() => {
        recovery.missed(scheduleFleet()?.current || "")
        // **Nothing is drawn from here, and that is the point.** A refusal —
        // the relay seam's `cloud_read_unavailable` and
        // `cloud_schedules_unpublished`, a machine that did not answer the
        // fan-out, or a dropped request on the direct path — means the
        // inventory is unknown, and `renderSchedules([])` would be this page
        // saying "there are none" on the Mac's behalf. Not drawing keeps the
        // section as it was: absent before any answer, and holding the last
        // truthful list after one. An inventory that really is empty still
        // arrives as an answer and still draws, which is the difference a
        // person can see (`net/schedules.js`, the same rule).
        readState = "failed"
        paintReadState()
      })
      .then(() => {
        inFlight = false
        if (requestedMachines !== machineKey()) { refresh(); return }
        settled()
        retryReadyMissing()
      })
  }

  /** Each machine paints when it answers; a slow peer does not hold the other groups. */
  function refreshFleet(fleet: NonNullable<ReturnType<typeof scheduleFleet>>): void {
    inFlight = true
    answerVersion++
    lastRefreshAt = Date.now()
    const requestedMachines = machineKey()
    const previous = lastAnswer?.schedules ?? []
    const pending = new Set(fleet.machines.map((machine) => machine.id))
    const answers = new Map<string, ScheduleListRow[]>()
    const failures = new Map<string, NonNullable<ScheduleList["unanswered"]>[number]>()
    let at = 0
    const paint = () => {
      if (requestedMachines !== machineKey()) return
      const schedules = retainScheduleRows(previous, answers)
      const unanswered = [
        ...fleet.machines.filter((machine) => pending.has(machine.id)).map((machine) =>
          ({ machine: machine.id, code: "loading" })),
        ...failures.values(),
      ]
      if (answers.size) {
        rememberScheduleOwners(schedules)
        lastAnswer = { schedules: schedules.map((schedule) => {
          const project = schedule.id ? projectBySchedule[schedule.id] : undefined
          return project ? { ...schedule, project } : schedule
        }), at, unanswered }
        lastAnswerMachines = requestedMachines
        readState = pending.size ? "loading" : failures.size ? "failed" : "ready"
        renderSchedules(lastAnswer.schedules, at, unanswered)
      } else if (!lastAnswer) {
        readState = pending.size ? "loading" : "failed"
        renderSchedules([], undefined, unanswered)
      } else {
        readState = pending.size ? "ready" : "failed"
        renderSchedules(lastAnswer.schedules, lastAnswer.at, unanswered)
      }
      paintReadState()
    }
    paint()
    const answered = (machine: string, data: ScheduleList): void => {
      const missing = data.unanswered?.find((row) => row.machine === machine)
      if (missing) throw { code: missing.code || "cloud_read_unavailable" }
      answers.set(machine, (data.schedules ?? []).filter((row) => row.machine === machine))
      recovery.answered(machine)
      at = Math.max(at, data.at ?? 0)
      // An answer is proof the machine is reachable now; without this, a Mac
      // that was offline when the page opened and came back would still be
      // called offline the next time a read times out.
      noteScheduleMachineAnswered(machine)
    }
    // A machine answered after its wait had failed and before any later read
    // of it: its group is drawn from the answer, and when that was the last
    // group unread, the run of retries ends.
    const late = (machine: string, data: ScheduleList): void => {
      if (inFlight || requestedMachines !== machineKey()) return
      try { answered(machine, data) } catch { return }
      failures.delete(machine)
      paint()
      if (readState !== "failed") settled()
    }
    void Promise.all(fleet.machines.map(async (machine) => {
      try {
        void loadClockRows(machine.id).then(paint)
        const data = await readSchedules(machine.id, machine.id, (value) => late(machine.id, value))
        if (requestedMachines !== machineKey()) return
        answered(machine.id, data)
      } catch (error) {
        recovery.missed(machine.id)
        failures.set(machine.id, { machine: machine.id,
          code: typeof error === "object" && error !== null && "code" in error && typeof error.code === "string"
            ? error.code : "cloud_read_unavailable" })
      } finally {
        pending.delete(machine.id)
        paint()
      }
    })).then(() => {
      inFlight = false
      if (requestedMachines !== machineKey()) { refresh(); return }
      if (lastAnswer && answers.size) {
        const version = ++answerVersion
        const rows = lastAnswer.schedules
        void loadProjects(rows).then((withProjects) => {
          if (requestedMachines !== machineKey() || version !== answerVersion || !lastAnswer) return
          withProjects.forEach((schedule) => {
            if (schedule.id && schedule.project) projectBySchedule[schedule.id] = schedule.project
          })
          lastAnswer.schedules = withProjects
          renderSchedules(withProjects, lastAnswer.at, lastAnswer.unanswered)
        }).catch(() => {})
      }
      settled()
      retryReadyMissing()
    })
  }

  function retryReadyMissing(): void {
    if (inFlight || !arrivedFlag || pageHidden() || !sectionOnScreen()) return
    if (!recovery.takeRetry()) return
    refresh()
  }

  function beginWhenAuthed(attempt: number): void {
    if (!arrivedFlag) {
      if (attempt >= 40) return
      setTimeout(() => beginWhenAuthed(attempt + 1), 250)
      return
    }
    look()
  }

  function watchVisibility(): void {
    document.addEventListener("visibilitychange", () => {
      if (pageHidden()) {
        if (lane !== null) {
          clearInterval(lane)
          lane = null
        }
        return
      }
      // effect-exception(timer): The schedules page's module-level lane restarts its poll when the page is seen again; it pauses itself while hidden.
      if (lane === null) lane = setInterval(look, LANE_MS)
      if (readState === "failed") lastRefreshAt = null
      look()
    })
    // The phone's one screen at a time is in the address and in the history
    // entry, and the desk's second column appears when the window is wide
    // enough: each of those can put this section back on screen without the
    // page ever being hidden.
    window.addEventListener("hashchange", look)
    window.addEventListener("popstate", look)
    window.addEventListener("resize", look)
  }

  return {
    machineReady(machine: string): void {
      recovery.machineReady(machine)
      retryReadyMissing()
    },
    /** Read again now: a read already in the air cannot contain the row just made, so it lands first. */
    refresh(tries?: number): void {
      const n = tries || 0
      if (inFlight && n < 10) {
        setTimeout(() => Schedules.refresh(n + 1), 300)
        return
      }
      refresh()
    },
    start(): void {
      if (lastAnswer && lastAnswerMachines !== machineKey()) {
        lastAnswer = null
        readState = "loading"
        lastRefreshAt = null
      }
      if (lastAnswer && lastAnswerMachines === machineKey())
        renderSchedules(lastAnswer.schedules, lastAnswer.at, lastAnswer.unanswered)
      paintReadState()
      if (started) { look(); return }
      started = true
      beginWhenAuthed(0)
      // effect-exception(timer): The schedules page's module-level lane starts its poll on first show unless the page is hidden.
      if (!pageHidden()) lane = setInterval(look, LANE_MS)
      watchVisibility()
      // The hosted gate learns the account's machines after this lane may have
      // drawn; the list is drawn again in groups once it knows them.
      // Only a change in which machines there are reads again; a last-seen time
      // moving does not.
      let machines = machineKey()
      onScheduleFleet(() => {
        const next = machineKey()
        if (next === machines) return
        machines = next
        recovery.reset()
        answerVersion++
        lastAnswer = null
        readState = "loading"
        const rows = document.getElementById("schedule-rows")
        if (rows) rows.innerHTML = ""
        paintReadState()
        Schedules.refresh()
      })
    },
  }
})()

/** A Session answer can make a previously unanswered schedule machine worth one fresh read. */
export function scheduleMachineReady(machine: string): void {
  Schedules.machineReady(machine)
}

/* ---- input/schedule.js: making, changing and removing a schedule ------------ */

type ScheduleFailureLike = ScheduleFailure | null | undefined
export interface SpokenScheduleDraft {
  title?: string
  at?: string
  days?: string[] | string
  confidence?: number
  place_id?: string | null
  assistant?: string
  model?: string
  reasoning_effort?: string
  question?: string
}

/** The schedule form's model or effort chips, one per choice, the chosen one pressed. */
function appendChoiceChips(row: HTMLElement, values: readonly { value: string; label: string; hint?: string }[], selected: string, field: "model" | "effort", fieldLabel: string, pick: (value: string) => void): void {
  for (const m of values) {
    const chip = document.createElement("button")
    chip.type = "button"
    chip.className = "chip" + (m.value === selected ? " on" : "")
    chip.textContent = m.label
    if (m.hint) chip.title = m.hint
    chip.setAttribute("aria-label", fieldLabel + ": " + m.label)
    chip.setAttribute("aria-pressed", m.value === selected ? "true" : "false")
    chip.dataset.field = field
    chip.dataset.value = m.value
    chip.onclick = () => pick(m.value)
    row.appendChild(chip)
  }
}

const Schedule = (() => {
  const DAY_CODES = ["sun", "mon", "tue", "wed", "thu", "fri", "sat"]
  const DAY_KEYS = [
    "webScheduleSun",
    "webScheduleMon",
    "webScheduleTue",
    "webScheduleWed",
    "webScheduleThu",
    "webScheduleFri",
    "webScheduleSat",
  ]
  const CLOSE_VALUES = ["on_success", "always", "never"]
  const CLOSE_KEYS = ["webScheduleCloseSuccess", "webScheduleCloseAlways", "webScheduleCloseNever"]
  const CATCH_DEFAULT = 6
  const TIMEOUT_DEFAULT = 30
  // `task.permission_mode` as the parser reads it; "" is no key, the machine's default.
  const PERMISSIONS: [string, NextWord][] = [
    ["", "schedulePermissionDefault"],
    ["ask", "schedulePermissionAsk"],
    ["edits", "schedulePermissionEdits"],
    ["full", "schedulePermissionFull"],
  ]

  let places: SchedulePlace[] | null = null
  let placesReading: ReadState<SchedulePlaces> = { phase: "loading" }
  let placesNote = ""
  let assistants: ScheduleAssistant[] = []
  let chosenPlace: string | null = null
  let chosenPlacePath: string | null = null
  let chosenAssistant: string | null = null
  let chosenModel = ""
  let chosenEffort = ""
  const providerValues = new Map<string, { model: string; effort: string }>()
  let inventoryAt = 0
  let chosenPermission = ""
  // What the schedule being edited has, so a save to "not set" sends "" to take it off.
  let storedPermission = ""
  let intervalOn = false
  let days: string | string[] = "daily"
  let daysGuessed = false
  // No time: the clock never fires it; Run now and its webhook do.
  let triggerOnly = false
  // The schedule being edited runs once; it stays once, so the no-time switch is not offered.
  let editingOnce = false
  // Its date. A save sends it back in place of days: the daemon refuses a save
  // that would turn a one-shot into a repeating schedule.
  let editingOn = ""
  let closeTab = "on_success"
  let enabled = true
  let notify = true
  // archive_codex_conversation: on for a new schedule; an edited one shows
  // what its file says, and a file without the key is off — also one moved
  // from a machine that never had the field, so a move does not turn it on.
  let archiveCodex = true
  let creating = false
  let editingId: string | null = null
  let loadingEdit = false
  let deleteBusy = false
  // The machine the form writes to, and — when editing — the one the schedule
  // is on now. Both undefined on a console with one machine, which then sends
  // exactly what it always sent. They differ only when Save is a move.
  let machine: string | undefined
  let ownerMachine: string | undefined
  let editRecord: ScheduleRecord | null = null
  let savedClock: ScheduleClock | null = null
  let clockEligible = false
  let clockProbe = 0
  let clockDraftKey: string | undefined

  const clockMachine = () => machine ?? scheduleFleet()?.current
  function describeClock(): void {
    const note = el("schedule-clock-note")
    note.hidden = triggerOnly || (!clockEligible && !savedClock)
    note.textContent = nextWord("scheduleClockExplanation")
  }

  function loadClockEligibility(): void {
    const management = scheduleWebhookManagement()
    const target = clockMachine()
    const version = ++clockProbe
    clockEligible = false
    describeClock()
    if (!management || !target || !linuxClockTarget(target)) return
    void management.clockReady(target).then(ready => {
      if (version !== clockProbe) return
      clockEligible = ready
      describeClock()
    }, () => {})
  }
  // The owner's places, kept when the form turns to another machine: the move
  // disables the source by its own place id.
  let ownerPlaces: SchedulePlace[] | null = null
  let placesTicket = 0

  const busy = () => creating || loadingEdit
  const moving = () => !!editingId && machine !== ownerMachine

  function said(words: string): void {
    el("schedule-said").textContent = words || ""
  }

  function hint(): string {
    const reading = placeReadProblem()
    if (reading) return reading
    const native = nativeReadinessProblem()
    if (native) return native
    if (!triggerOnly && !el<HTMLInputElement>("schedule-at").value) return T().webScheduleNeedsTime
    if (!chosenPlace) return T().webScheduleNeedsPlace
    return ""
  }

  function paint(): void {
    const b = busy()
    if (!moving()) paintActionProgress(el<HTMLButtonElement>("schedule-go"), creating, creating ? catalogWord("literal", editingId ? "21aa64dd7446" : "aca2a4fc28ff") : editingId ? T().webScheduleSave : T().webScheduleCreate)
    el("schedule-sheet").setAttribute("aria-busy", b ? "true" : "false")
    ;[
      "schedule-every-days",
      "schedule-start",
      "schedule-title",
      "schedule-at",
      "schedule-instructions",
      "schedule-catch",
      "schedule-timeout",
      "schedule-cancel",
      "schedule-go",
      "schedule-delete",
    ].forEach((id) => {
      const placesReady = readReady(placesReading) && (places?.length ?? 0) > 0
      // A move says why it cannot go (`move`), so an unreadable target does not grey Save out.
      el<HTMLInputElement>(id).disabled = b || (id === "schedule-go" && (!placesReady || !!nativeReadinessProblem()) && !moving())
    })
    ;[
      "schedule-machine",
      "schedule-with",
      "schedule-model",
      "schedule-permission",
      "schedule-trigger",
      "schedule-days",
      "schedule-close",
      "schedule-flags",
    ].forEach((id) => {
      const chips = el(id).querySelectorAll<HTMLButtonElement>(".chip")
      for (let i = 0; i < chips.length; i++) chips[i].disabled = b
    })
    const rows = el("schedule-places").querySelectorAll<HTMLButtonElement>(".place")
    for (let j = 0; j < rows.length; j++) rows[j].disabled = b
  }

  /** The machine chips: hidden unless the account has more than one machine to choose. */
  function drawMachines(): void {
    const block = el("schedule-machine-block")
    const row = el("schedule-machine")
    row.innerHTML = ""
    const fleet = scheduleFleet()
    block.hidden = !choosesMachine(fleet)
    loadClockEligibility()
    if (!choosesMachine(fleet)) return
    fleet.machines.forEach((m) => {
      const chip = document.createElement("button")
      chip.type = "button"
      chip.className = "chip" + (m.id === machine ? " on" : "")
      chip.textContent = machineWords(m)
      if (!m.online) chip.title = silentMachine(m, null)
      chip.setAttribute("aria-pressed", m.id === machine ? "true" : "false")
      chip.onclick = () => chooseMachine(m.id)
      row.appendChild(chip)
    })
    paint()
  }

  /**
   * Turn the form to another machine. Its project list is that machine's; the
   * project already chosen stays chosen when the machine has a clone of the
   * same repository, which is how a move finds it (`cloud/schedule-move.ts`).
   */
  function chooseMachine(id: string): void {
    if (busy() || id === machine) return
    const picked = (places || []).find((p) => p.id === chosenPlace)
    const repo = picked?.repo || ""
    const path = picked?.path || chosenPlacePath
    machine = id
    places = null
    inventoryAt = 0
    placesTicket += 1
    assistants = []
    placesReading = { phase: "loading" }
    placesNote = ""
    chosenPlace = null
    chosenPlacePath = null
    said("")
    drawMachines()
    drawPlaces()
    const target = id
    ensurePlaces().then(() => {
      if (machine !== target) return
      const again =
        (machine === ownerMachine && path ? (places || []).find((p) => p.path === path) : undefined) ||
        (repo ? (places || []).find((p) => p.repo === repo) : undefined)
      chosenPlace = again ? again.id : null
      // Keep an explicitly selected provider when the target cannot report it.
      // Saving then names the unavailable readiness instead of changing providers.
      if (!chosenAssistant) defaultAssistant(null)
      drawWith()
      drawModel()
      drawPlaces()
    })
  }

  function drawWith(): void {
    // The archive switch follows the assistant and what its machine takes.
    drawFlags()
    const row = el("schedule-with")
    row.innerHTML = ""
    const choices = assistants.slice()
    if (chosenAssistant && !choices.some((a) => a.id === chosenAssistant)) {
      choices.push({ id: chosenAssistant, label: chosenAssistant })
    }
    row.hidden = choices.length < 2
    el("schedule-with-label").hidden = row.hidden
    if (row.hidden) return
    choices.forEach((a) => {
      const chip = document.createElement("button")
      chip.type = "button"
      chip.className = "chip" + (a.id === chosenAssistant ? " on" : "")
      chip.textContent = a.label || a.id
      chip.setAttribute("aria-pressed", a.id === chosenAssistant ? "true" : "false")
      chip.onclick = () => {
        if (chosenAssistant) providerValues.set(chosenAssistant, { model: chosenModel, effort: chosenEffort })
        chosenAssistant = a.id
        const kept = providerValues.get(a.id)
        chosenModel = kept?.model || ""
        chosenEffort = kept?.effort || ""
        drawWith()
        drawModel()
      }
      row.appendChild(chip)
    })
    paint()
  }

  // The machine's one model catalog (model-catalog/), read afresh each time
  // the form opens; its answers redraw the model row.
  let catalog: ModelCatalogReader | null = null
  function readCatalog(): void {
    catalog?.stop()
    catalog = new ModelCatalogReader(machineCatalogSource(undefined, undefined, path => client.url(path)), () => {
      if (!el("schedule-form").hidden) drawModel()
    })
    catalog.start()
  }

  function drawModel(): void {
    const row = el("schedule-model")
    row.innerHTML = ""
    const native = chosenAssistant === "antigravity"
    const withEffort = chosenAssistant === "codex" || native
    const show = chosenAssistant === "claude" || withEffort
    const effortField = native ? catalogWord("next", "scheduleAntigravityEffortField") : nextWord("scheduleEffortField")
    el("schedule-model-label").hidden = !show
    el("schedule-model-label").textContent = withEffort ? T().webScheduleModel + " / " + effortField : T().webScheduleModel
    row.hidden = !show
    row.setAttribute("data-kind", chosenAssistant || "")
    if (!show || !chosenAssistant) return
    if (!catalog) readCatalog()
    const picker = catalogPicker(catalog!.get(chosenAssistant), chosenModel, agentName(chosenAssistant), pickerWords())
    appendChoiceChips(row, picker.options, chosenModel, "model", T().webScheduleModel, value => {
      chosenModel = !native && chosenModel === value ? "" : value
      drawModel()
    })
    appendCatalogStatus(row, picker.status, () => catalog?.retry())
    if (withEffort) appendChoiceChips(row, catalogEffortOptions(picker.efforts, chosenEffort, nextWord("defaultModelPlaceholder")), chosenEffort, "effort", effortField, value => {
      chosenEffort = !native && chosenEffort === value ? "" : value
      drawModel()
    })
    paint()
  }

  function nativeReadinessProblem(): string {
    if (chosenAssistant !== "antigravity") return ""
    const facts = assistants.find(a => a.id === chosenAssistant) as AssistantFacts | undefined
    return readReady(placesReading) && Number.isFinite(inventoryAt) && inventoryAt > 0 && Math.abs(Date.now() - inventoryAt * 1000) <= STATUS_FRESH_MS && assistantAdmits(facts, "start")
      ? "" : catalogWord("next", "scheduleAntigravityUnavailable")
  }

  function drawPermission(): void {
    const row = el("schedule-permission")
    row.innerHTML = ""
    PERMISSIONS.forEach(([value, word]) => {
      const chip = document.createElement("button")
      chip.type = "button"
      chip.className = "chip" + (value === chosenPermission ? " on" : "")
      chip.textContent = nextWord(word)
      chip.setAttribute("aria-pressed", value === chosenPermission ? "true" : "false")
      chip.onclick = () => {
        chosenPermission = value
        drawPermission()
      }
      row.appendChild(chip)
    })
    el("schedule-permission-warn").textContent =
      chosenPermission === "full" ? nextWord("schedulePermissionFullWarning") : ""
    paint()
  }

  function drawDays(): void {
    const row = el("schedule-days")
    row.innerHTML = ""
    // A one-shot has a date, not days; chips here would show "Daily" for it.
    if (editingOn) {
      const once = document.createElement("span")
      once.className = "note"
      once.textContent = nextWord("scheduleOnceOn", { date: editingOn })
      row.appendChild(once)
      paint()
      return
    }
    const daily = document.createElement("button")
    daily.type = "button"
    const dailyOn = !intervalOn && days === "daily" && !daysGuessed
    daily.className = "chip" + (dailyOn ? " on" : "")
    daily.textContent = T().webScheduleDaily
    daily.setAttribute("aria-pressed", dailyOn ? "true" : "false")
    daily.onclick = () => {
      intervalOn = false
      days = "daily"
      daysGuessed = false
      drawDays()
    }
    row.appendChild(daily)
    const interval = document.createElement("button")
    interval.type = "button"
    interval.className = "chip" + (intervalOn ? " on" : "")
    interval.textContent = nextWord("scheduleInterval")
    interval.setAttribute("aria-pressed", String(intervalOn))
    interval.onclick = () => { intervalOn = true; daysGuessed = false; drawDays() }
    row.appendChild(interval)
    el("schedule-interval-fields").hidden = !intervalOn || triggerOnly
    DAY_CODES.forEach((code, i) => {
      const on = !intervalOn && Array.isArray(days) && days.indexOf(code) >= 0
      const chip = document.createElement("button")
      chip.type = "button"
      chip.className = "chip" + (on ? " on" : "")
      chip.textContent = T()[DAY_KEYS[i]]
      chip.setAttribute("aria-pressed", on ? "true" : "false")
      chip.onclick = () => toggleDay(code)
      row.appendChild(chip)
    })
    paint()
  }

  function toggleDay(code: string): void {
    intervalOn = false
    const picked = Array.isArray(days) ? days.slice() : []
    const at = picked.indexOf(code)
    if (at >= 0) picked.splice(at, 1)
    else picked.push(code)
    days = picked.length ? DAY_CODES.filter((c) => picked.indexOf(c) >= 0) : "daily"
    daysGuessed = false
    drawDays()
  }

  /** The no-time switch, and the time and days it hides while on. */
  function drawTrigger(): void {
    const row = el("schedule-trigger")
    row.innerHTML = ""
    el("schedule-trigger-block").hidden = editingOnce
    const chip = checkChip(triggerOnly, nextWord("scheduleTriggerOnly"))
    chip.onclick = () => {
      triggerOnly = !triggerOnly
      said("")
      drawTrigger()
    }
    row.appendChild(chip)
    el("schedule-at-block").hidden = triggerOnly
    el("schedule-days-block").hidden = triggerOnly
    el("schedule-interval-fields").hidden = triggerOnly || !intervalOn
    describeClock()
    paint()
  }

  function drawClose(): void {
    const row = el("schedule-close")
    row.innerHTML = ""
    CLOSE_VALUES.forEach((value, i) => {
      const chip = document.createElement("button")
      chip.type = "button"
      chip.className = "chip" + (value === closeTab ? " on" : "")
      chip.textContent = T()[CLOSE_KEYS[i]]
      chip.setAttribute("aria-pressed", value === closeTab ? "true" : "false")
      chip.onclick = () => {
        closeTab = value
        drawClose()
      }
      row.appendChild(chip)
    })
    paint()
  }

  /** Whether the machine the form writes to takes archive_codex_conversation (its `/v1/places` says). */
  function archiveSupported(): boolean {
    return assistants.some((a) => a.id === "codex" && a.scheduleArchive === true)
  }

  function checkChip(on: boolean, label: string): HTMLButtonElement {
    const chip = document.createElement("button")
    chip.type = "button"
    chip.className = "chip check" + (on ? " on" : "")
    chip.innerHTML =
      '<svg class="tick" viewBox="0 0 14 14" aria-hidden="true"' +
      ' focusable="false">' +
      '<rect class="box" x="0.5" y="0.5" width="13" height="13" rx="3.5"></rect>' +
      '<path class="mark" d="M3.6 7.1 5.9 9.4 10.4 4.6"' +
      ' stroke-linecap="round" stroke-linejoin="round"></path></svg>' +
      '<span class="label"></span>'
    chip.querySelector(".label")!.textContent = label
    chip.setAttribute("aria-pressed", on ? "true" : "false")
    return chip
  }

  function drawFlags(): void {
    const row = el("schedule-flags")
    row.innerHTML = ""
    const enabledChip = checkChip(enabled, T().webScheduleEnabled)
    enabledChip.onclick = () => {
      enabled = !enabled
      drawFlags()
    }
    row.appendChild(enabledChip)
    const notifyChip = checkChip(notify, T().webScheduleNotify)
    notifyChip.onclick = () => {
      notify = !notify
      drawFlags()
    }
    row.appendChild(notifyChip)
    if (chosenAssistant === "codex" && archiveSupported()) {
      const archiveChip = checkChip(archiveCodex, nextWord("scheduleArchiveCodex"))
      archiveChip.title = nextWord("scheduleArchiveCodexHint")
      archiveChip.onclick = () => {
        archiveCodex = !archiveCodex
        drawFlags()
      }
      row.appendChild(archiveChip)
    }
    paint()
  }

  function markPicked(row: HTMLElement, on: boolean): void {
    row.setAttribute("aria-pressed", on ? "true" : "false")
    row.style.borderColor = on ? "var(--accent-ed)" : ""
    row.style.opacity = on ? "1" : ""
    row.querySelector<HTMLElement>(".where")!.style.color = on ? "var(--accent)" : ""
  }

  function drawPlaces(): void {
    const list = el("schedule-places")
    list.innerHTML = ""
    list.dataset.readState = placesReading.phase
    const why = placeReadProblem()
    if (why) {
      const none = document.createElement("li")
      none.className = "note"
      none.textContent = why
      list.appendChild(none)
    }
    if (placesNote && placesReading.phase === "ready") {
      const partial = document.createElement("li")
      partial.className = "note"
      partial.setAttribute("role", "status")
      partial.textContent = placesNote
      list.appendChild(partial)
    }
    ;(places || []).forEach((p) => {
      const li = document.createElement("li")
      const row = document.createElement("button")
      row.type = "button"
      row.className = "place"
      row.dataset.id = p.id
      row.innerHTML = '<canvas></canvas><span class="name"></span><span class="where"></span>'
      const mark = row.querySelector("canvas")!
      if (!drawIcon(mark, p.icon, 4)) mark.classList.add("none")
      const name = row.querySelector<HTMLElement>(".name")!
      name.textContent = p.label || p.path
      name.style.color = p.icon ? tint(p.icon.accent) : ""
      row.querySelector(".where")!.textContent = shortPath(p.path)
      markPicked(row, p.id === chosenPlace)
      li.appendChild(row)
      list.appendChild(li)
    })
    drawPicked()
    paint()
  }

  function drawPicked(): void {
    const box = el("schedule-picked")
    const open = box.getAttribute("aria-expanded") === "true"
    const p = (places || []).filter((x) => x.id === chosenPlace)[0]
    box.innerHTML = '<canvas></canvas><span class="name"></span>' + '<span class="where"></span><span class="chev"></span>'
    const mark = box.querySelector("canvas")!
    if (!drawIcon(mark, p && p.icon, 4)) mark.classList.add("none")
    box.classList.toggle("none", !p && !chosenPlacePath)
    const name = box.querySelector<HTMLElement>(".name")!
    if (p) {
      name.textContent = p.label || p.path
    } else if (chosenPlacePath) {
      name.textContent = shortPath(chosenPlacePath)
    } else {
      name.textContent = T().webStartPick
    }
    name.style.color = p && p.icon ? tint(p.icon.accent) : ""
    box.querySelector(".where")!.textContent = p ? shortPath(p.path) : ""
    box.querySelector(".chev")!.textContent = open ? "⌄" : "›"
  }

  function togglePlaces(): void {
    if (busy()) return
    const box = el("schedule-picked")
    const open = box.getAttribute("aria-expanded") === "true"
    box.setAttribute("aria-expanded", open ? "false" : "true")
    el("schedule-places").hidden = open
    drawPicked()
  }

  function pickPlace(id: string): void {
    if (busy()) return
    chosenPlace = id
    chosenPlacePath = null
    const rows = el("schedule-places").querySelectorAll<HTMLElement>(".place")
    for (let i = 0; i < rows.length; i++) markPicked(rows[i], rows[i].dataset.id === id)
    el("schedule-picked").setAttribute("aria-expanded", "false")
    el("schedule-places").hidden = true
    drawPicked()
    said("")
  }

  function ensurePlaces(): Promise<void> {
    if (places && places.length && !placesNote) return Promise.resolve()
    placesReading = { phase: "loading" }
    const mine = ++placesTicket
    const from = machine
    return scheduleApi
      .places(from)
      .then((d: SchedulePlaces) => {
        // A list read for a machine the form has since left is not this one's.
        if (mine !== placesTicket) return
        places = (d && d.places) || []
        if (from === ownerMachine && editingId) ownerPlaces = places
        assistants = (d && d.assistants) || []
        inventoryAt = Number((d as SchedulePlaces & { at?: number })?.at)
        placesNote = unansweredSentence(d)
        placesReading = readAnswer(d, places.length === 0 && placesNote === "")
      })
      .catch((error) => {
        if (mine !== placesTicket) return
        placesReading = readFailure(error)
      })
  }

  function placeReadProblem(): string {
    if (placesReading.phase === "loading") return T().webLoading
    if (placesReading.phase === "empty_authoritative") return T().webStartEmpty
    if (placesReading.phase === "unanswered") {
      return failureSentence(placesReading.error, {
        sentence: nextWord("schedulePlacesUnanswered"),
        fallback: T().webRequestFailed,
      })
    }
    if (placesReading.phase === "refused") {
      return failureSentence(placesReading.error, { fallback: T().webRequestFailed })
    }
    return ""
  }

  function defaultAssistant(preferred: string | null | undefined): void {
    chosenAssistant = preferred || (assistants.length ? assistants[0].id : null)
  }

  let edited = false

  function reset(): void {
    edited = false
    creating = false
    editingId = null
    loadingEdit = false
    const fleet = scheduleFleet()
    machine = choosesMachine(fleet) ? fleet.current : undefined
    ownerMachine = undefined
    editRecord = null
    savedClock = null
    clockDraftKey = undefined
    ownerPlaces = null
    placesTicket += 1
    places = null
    placesReading = { phase: "loading" }
    placesNote = ""
    assistants = []
    chosenPlace = null
    chosenPlacePath = null
    chosenAssistant = null
    chosenModel = ""
    chosenEffort = ""
    providerValues.clear()
    inventoryAt = 0
    chosenPermission = ""
    storedPermission = ""
    intervalOn = false
    el<HTMLInputElement>("schedule-every-days").value = "3"
    const today = new Date()
    el<HTMLInputElement>("schedule-start").value = `${today.getFullYear()}-${String(today.getMonth()+1).padStart(2,"0")}-${String(today.getDate()).padStart(2,"0")}`
    days = "daily"
    daysGuessed = false
    triggerOnly = false
    editingOnce = false
    editingOn = ""
    closeTab = "on_success"
    enabled = true
    notify = true
    archiveCodex = true
    el<HTMLInputElement>("schedule-title").value = ""
    el<HTMLInputElement>("schedule-at").value = ""
    el<HTMLTextAreaElement>("schedule-instructions").value = ""
    el<HTMLInputElement>("schedule-catch").value = String(CATCH_DEFAULT)
    el<HTMLInputElement>("schedule-timeout").value = String(TIMEOUT_DEFAULT)
    el<HTMLDetailsElement>("schedule-more").open = false
    el("schedule-picked").setAttribute("aria-expanded", "false")
    el("schedule-places").hidden = true
    el("schedule-form-title").textContent = T().webScheduleNew
    el("schedule-go").textContent = T().webScheduleCreate
    el("schedule-delete").hidden = true
    el("schedule-form-say").textContent = T().webScheduleNewSay
    said("")
    readCatalog()
    drawWith()
    drawModel()
    drawPermission()
    drawTrigger()
    drawDays()
    drawClose()
    drawFlags()
    drawMachines()
    drawPlaces()
  }

  /** The `+` beside the Schedules list. Every field blank, "Daily" the one thing already on. */
  function open(): void {
    if (!el("schedule-form").hidden) return
    reset()
    el("schedule-form").hidden = false
    focusModalContainer(el("schedule-form"))
    ensurePlaces().then(() => {
      defaultAssistant(null)
      drawWith()
      drawModel()
      drawPlaces()
    })
  }

  /** A spoken schedule is always a filled form, never an automatic create. */
  function openFrom(draft: SpokenScheduleDraft, instructions: string): void {
    reset()
    el("schedule-form").hidden = false
    el<HTMLInputElement>("schedule-title").value = draft.title || ""
    el<HTMLInputElement>("schedule-at").value = draft.at || ""
    const heard = Array.isArray(draft.days) ? DAY_CODES.filter((code) => draft.days?.includes(code)) : []
    // A low-confidence daily/empty answer is only the form's valid fallback,
    // not a choice the person made; leave its chip dark until they touch it.
    daysGuessed = !(Number(draft.confidence) >= 0.5) && !heard.length
    days = heard.length ? heard : "daily"
    chosenPlace = draft.place_id || null
    el<HTMLTextAreaElement>("schedule-instructions").value = instructions
    edited = true || ""
    drawDays()
    drawPlaces()
    said(draft.question || hint())
    focusModalContainer(el("schedule-form"))
    ensurePlaces().then(() => {
      defaultAssistant(draft.assistant)
      chosenModel = draft.model || ""
      chosenEffort = draft.reasoning_effort || ""
      drawWith()
      drawModel()
      drawPlaces()
    })
  }

  function placeIdForPath(path: string | undefined): string | null {
    const match = (places || []).filter((p) => p.path === path)[0]
    return match ? match.id : null
  }

  /** Edit in a schedule's run-history sheet. */
  function openEdit(id: string): void {
    if (!el("schedule-form").hidden || !el("schedule-delete-confirm").hidden) return
    reset()
    editingId = id
    // An edit opens on the machine the schedule is on, which need not be the header's.
    if (machine !== undefined) machine = scheduleOwner(id) ?? machine
    ownerMachine = machine
    drawMachines()
    loadingEdit = true
    el("schedule-form-title").textContent = T().webScheduleEdit
    el("schedule-go").textContent = T().webScheduleSave
    el("schedule-form-say").textContent = ""
    el("schedule-delete").hidden = false
    el("schedule-form").hidden = false
    paint()
    scheduleApi
      .schedule(id, ownerMachine)
      .then(async (d) => {
        const record = d.schedule
        if (!record) throw new Error("schedule_not_found")
        const management = scheduleWebhookManagement()
        const clock = record.webhook_hook_id && management
          ? await management.clock(record.webhook_hook_id) : null
        if (editingId !== id) return
        savedClock = clock
        editRecord = clockScheduleRecord(record, clock)
        fillFromRecord(editRecord)
      })
      .catch((e: ScheduleFailureLike) => {
        loadingEdit = false
        said(why(e, T().webRequestFailed))
        paint()
      })
  }

  function fillFromRecord(record: ScheduleRecord): void {
    const when = record.when || {}
    const task = record.task || {}
    el<HTMLInputElement>("schedule-title").value = record.title || ""
    el<HTMLInputElement>("schedule-at").value = when.at || ""
    intervalOn = !!when.every_days
    if (intervalOn) {
      el<HTMLInputElement>("schedule-every-days").value = String(when.every_days)
      el<HTMLInputElement>("schedule-start").value = when.start || ""
    }
    const whenDays = when.days
    const heard = Array.isArray(whenDays) ? DAY_CODES.filter((c) => whenDays.indexOf(c) >= 0) : null
    days = heard && heard.length ? heard : "daily"
    daysGuessed = false
    triggerOnly = isTriggerOnly(record)
    editingOnce = !triggerOnly && (record.once === true || !!when.on)
    editingOn = editingOnce && typeof when.on === "string" ? when.on : ""
    el<HTMLTextAreaElement>("schedule-instructions").value = task.instructions || ""
    enabled = record.enabled !== false
    closeTab = record.close_tab && CLOSE_VALUES.indexOf(record.close_tab) >= 0 ? record.close_tab : "on_success"
    notify = record.notify_on_failure !== false
    archiveCodex = record.archive_codex_conversation === true
    storedPermission = typeof task.permission_mode === "string" ? task.permission_mode : ""
    chosenPermission = PERMISSIONS.some(([value]) => value === storedPermission) ? storedPermission : ""
    // A schedule that has a permission shows it, rather than keeping it folded away.
    if (storedPermission || ((task.assistant === "codex" || task.assistant === "antigravity") && typeof task.reasoning_effort === "string" && task.reasoning_effort !== "")) el<HTMLDetailsElement>("schedule-more").open = true
    el<HTMLInputElement>("schedule-catch").value = String(record.catch_up_hours != null ? record.catch_up_hours : CATCH_DEFAULT)
    el<HTMLInputElement>("schedule-timeout").value = String(
      task.timeout_minutes != null ? task.timeout_minutes : TIMEOUT_DEFAULT,
    )
    drawTrigger()
    drawDays()
    drawClose()
    drawFlags()
    drawPermission()
    said("")
    ensurePlaces().then(() => {
      chosenPlace = placeIdForPath(task.project_dir)
      chosenPlacePath = chosenPlace ? null : task.project_dir || null
      defaultAssistant(task.assistant)
      chosenModel = typeof task.model === "string" ? task.model : ""
      chosenEffort = (chosenAssistant === "codex" || chosenAssistant === "antigravity") && typeof task.reasoning_effort === "string" ? task.reasoning_effort : ""
      loadingEdit = false
      drawWith()
      drawModel()
      drawPlaces()
      paint()
    })
  }

  function close(): void {
    if (busy()) return
    el("schedule-form").hidden = true
  }

  function askDelete(): void {
    if (busy() || !editingId) return
    if (!write) {
      said(T().webStartOff)
      return
    }
    el("schedule-form").hidden = true
    deleteBusy = false
    el("schedule-delete-confirm-title").textContent = T().webScheduleDelete
    el("schedule-delete-confirm-say").textContent = fill(T().webScheduleDeleteAsk, {
      title: el<HTMLInputElement>("schedule-title").value,
    })
    el("schedule-delete-confirm-go").textContent = T().webScheduleDelete
    el("schedule-delete-confirm").hidden = false
    paintDeleteConfirm()
    focusModalContainer(el("schedule-delete-confirm"))
  }

  function closeDeleteConfirm(restore: boolean): void {
    if (deleteBusy) return
    el("schedule-delete-confirm").hidden = true
    if (restore) {
      el("schedule-form").hidden = false
      el("schedule-delete").focus({ preventScroll: true })
    }
  }

  function paintDeleteConfirm(): void {
    el("schedule-delete-confirm-sheet").setAttribute("aria-busy", deleteBusy ? "true" : "false")
    el<HTMLButtonElement>("schedule-delete-confirm-cancel").disabled = deleteBusy
    el<HTMLButtonElement>("schedule-delete-confirm-go").disabled = deleteBusy
    paintActionProgress(el<HTMLButtonElement>("schedule-delete-confirm-go"), deleteBusy, deleteBusy ? catalogWord("literal", "a5df1fce3ed1") : T().webScheduleDelete)
  }

  function confirmDelete(): void {
    if (deleteBusy || !editingId) return
    const id = editingId
    deleteBusy = true
    paintDeleteConfirm()
    const management = scheduleWebhookManagement()
    const stopClock = savedClock && management
      ? management.saveClock({ ...savedClock, state: "active" }, id, null, false)
      : Promise.resolve()
    stopClock.then(() => scheduleApi.deleteSchedule(id, ownerMachine))
      .then(() => {
        deleteBusy = false
        el("schedule-delete-confirm").hidden = true
        editingId = null
        Schedules.refresh()
        toast(T().webScheduleDeleted)
      })
      .catch((e: ScheduleFailureLike) => {
        deleteBusy = false
        closeDeleteConfirm(true)
        said(why(e, T().webRequestFailed))
      })
  }

  function why(e: ScheduleFailureLike, fallback: string): string {
    const code = e && e.code
    return failureSentence(e, {
      sentence:
        // Reading one schedule in full has no route on the Mac's Cloud bridge
        // (`carry.ts`, `NO_MAC_ROUTE.schedule`), so this is what Edit meets
        // on a phone. Said the way `Start.tsx` and `Snippets.tsx` say it —
        // the copied catalog has no sentence for a code the Swift app never
        // sent — rather than as "The request failed", which is what a person
        // can only report.
        code === "cloud_not_carried"
          ? nextWord("cloudNotCarried")
          : code === "write_disabled"
            ? T().webStartOff
            : code === "rate_limited" || code === "busy"
              ? T().webFailRateLimited
              : "",
      fallback,
    })
  }

  /** Create and Save both land here; `editingId` says which of the two this press is. */
  function create(): void {
    if (busy()) return
    if (!write) {
      said(T().webStartOff)
      return
    }
    // A move names its own refusals — an offline machine, no clone of the
    // project there — which are more use than "pick a project".
    const needsTime = !triggerOnly && !el<HTMLInputElement>("schedule-at").value
    const readiness = nativeReadinessProblem()
    if (readiness) { said(readiness); return }
    const problem = moving() ? (needsTime ? T().webScheduleNeedsTime : "") : hint()
    if (problem) {
      said(problem)
      if (needsTime) el("schedule-at").focus({ preventScroll: true })
      return
    }
    const interval = intervalOn && !triggerOnly && !editingOn ? {
      every_days: Number(el<HTMLInputElement>("schedule-every-days").value),
      start: el<HTMLInputElement>("schedule-start").value,
    } : undefined
    if (interval && (!Number.isSafeInteger(interval.every_days) || interval.every_days < 1 || !el<HTMLInputElement>("schedule-start").validity.valid || !interval.start)) {
      said(nextWord("scheduleIntervalInvalid"))
      return
    }
    const editing = !!editingId

    let catchUp = parseInt(el<HTMLInputElement>("schedule-catch").value, 10)
    if (!(catchUp >= 0)) catchUp = CATCH_DEFAULT
    let timeout = parseInt(el<HTMLInputElement>("schedule-timeout").value, 10)
    if (!(timeout >= 1)) timeout = TIMEOUT_DEFAULT

    const payload: ScheduleBody = {
      title: el<HTMLInputElement>("schedule-title").value.trim(),
      time_zone: scheduleTimeZone(editRecord?.time_zone, Intl.DateTimeFormat().resolvedOptions().timeZone),
      // A time and its days, or `trigger_only` with neither.
      ...scheduleWhenFields(triggerOnly, el<HTMLInputElement>("schedule-at").value, days, editingOn, interval),
      place_id: chosenPlace,
      assistant: chosenAssistant,
      model: chosenModel,
      ...((chosenAssistant === "codex" || chosenAssistant === "antigravity") ? { reasoning_effort: chosenEffort } : {}),
      instructions: el<HTMLTextAreaElement>("schedule-instructions").value,
      enabled,
      close_tab: closeTab,
      catch_up_hours: catchUp,
      notify_on_failure: notify,
      timeout_minutes: timeout,
    }
    // Sent only when it says something: a chosen permission, or "" to take a
    // stored one off. No key keeps what the file has, and a daemon older than
    // the field still takes a schedule that never had one.
    if (chosenPermission || (editing && storedPermission)) payload.permission_mode = chosenPermission
    // Named whenever the machine the form writes to takes it, and never to
    // one that would refuse it as an unknown field and would not archive.
    if (chosenAssistant === "codex" && archiveSupported()) {
      payload.archive_codex_conversation = archiveCodex
    }

    if (moving()) {
      if (savedClock) {
        said(nextWord("scheduleClockMove"))
        return
      }
      move(payload)
      return
    }

    creating = true
    said("")
    paint()
    saveSchedule(payload)
      .then((d) => {
        creating = false
        close()
        Schedules.refresh()
        if (!editing && d && d.dispatch_enabled === false) {
          toast(T().webScheduleDispatchOff)
        } else {
          toast(editing ? T().webScheduleSaved : T().webScheduleCreated)
        }
      })
      .catch((e: ScheduleFailureLike) => {
        creating = false
        const code = e?.code || (e instanceof Error ? e.message : "")
        said(code.startsWith("instabox_clock") || code === "invalid_schedule_clock"
          ? nextWord("scheduleClockSaveFailed") : why(e, editing ? T().webRequestFailed : T().webScheduleFailed))
        paint()
      })
  }

  async function saveSchedule(payload: ScheduleBody) {
    const management = scheduleWebhookManagement()
    const target = clockMachine()
    const id = editingId
    // One-shot schedules written by an older daemon keep their own clock.
    if (savedClock && (!management || !target)) throw new Error("instabox_clock_unavailable")
    const useClock = management && target && !payload.trigger_only &&
      (savedClock || (!editingOnce && linuxClockTarget(target) && await management.clockReady(target)))
    if (!management || !target || !useClock) {
      const answer = id
        ? await scheduleApi.updateSchedule(id, payload, ownerMachine)
        : await scheduleApi.createSchedule(payload)
      if (savedClock && management && id) {
        await management.saveClock({ ...savedClock, state: "active" }, id, null, false)
      }
      return answer
    }

    const rule = clockRule(payload)
    const local = clockExecutor(payload)
    if (id) {
      const hook = await management.clockBinding(target, id, savedClock?.hook_id ?? editRecord?.webhook_hook_id)
      const answer = await scheduleApi.updateSchedule(id, local, ownerMachine)
      await management.saveClock(hook, id, rule, payload.enabled)
      return answer
    }

    // Keep the same local idempotency key if the machine's answer was lost.
    // Once the executor exists, Save resumes from that id instead of creating another.
    const answer = await scheduleApi.createSchedule(local, clockDraftKey ??= uuid())
    if (!answer.schedule?.id) throw new Error("instabox_clock_schedule_missing")
    editingId = answer.schedule.id
    ownerMachine = machine
    const hook = await management.clockBinding(target, editingId)
    await management.saveClock(hook, editingId, rule, payload.enabled)
    return answer
  }

  /** A refusal of a move, before anything was written, as the sentence to act on. */
  function refusalSentence(refusal: MoveRefusal): string {
    switch (refusal.code) {
      case "schedule_move_target_offline":
        return nextWord("scheduleMoveTargetOffline", { machine: refusal.machine })
      case "schedule_move_target_outdated":
        return nextWord("scheduleMoveTargetOutdated", { machine: refusal.machine })
      case "schedule_move_source_outdated":
        return nextWord("scheduleMoveSourceOutdated", { machine: refusal.machine })
      case "schedule_move_no_origin":
        return nextWord("scheduleMoveNoOrigin", { project: refusal.project })
      case "schedule_move_source_unlisted":
        return nextWord("scheduleMoveSourceUnlisted", { project: refusal.project, machine: refusal.machine })
      case "schedule_move_no_project":
        return nextWord("scheduleMoveNoProject", { machine: refusal.machine, repo: refusal.repo })
      case "schedule_move_webhook_unknown":
        return nextWord("scheduleMoveWebhookUnknown", { title: refusal.title, machine: refusal.machine })
      case "schedule_move_spent":
        return nextWord("scheduleMoveSpent", { title: refusal.title })
    }
  }

  /**
   * The bound hook as Cloud answers it, read before a move plans; null when it
   * cannot be read, which the plan refuses rather than calling "unbound".
   */
  async function boundHook(record: ScheduleRecord): Promise<MoveHook | null> {
    const management = scheduleWebhookManagement()
    if (record.webhook_binding_availability !== "active" || !record.webhook_hook_id || !management) return null
    try {
      const answer = await management.client.read(record.webhook_hook_id)
      const hook = "hook" in answer && answer.hook ? answer.hook : (answer as MoveHook)
      return { hook_id: hook.hook_id, state: hook.state, revision: hook.revision }
    } catch {
      // refusal-ok: an unreadable hook is the plan's schedule_move_webhook_unknown, said by name
      return null
    }
  }

  /**
   * Save with another machine chosen: disable here, create there, move and
   * bind the webhook when one is bound, delete here (`cloud/schedule-move.ts`).
   * Everything that can refuse is asked first.
   */
  function move(form: ScheduleBody): void {
    if (editRecord && editRecord.webhook_binding_availability === "active") {
      creating = true
      paint()
      const record = editRecord
      void boundHook(record).then((hook) => {
        creating = false
        if (editRecord === record) moveWith(form, hook)
      })
      return
    }
    moveWith(form, null)
  }

  /**
   * The form's readings of both machines, with every "offline" in them asked
   * again (`askAgainBeforeRefusing`): the fleet row and the places are
   * snapshots from when the page and the machine were picked, and a refusal
   * from them can tell the person to wait for what already happened. What the
   * fresh reads say becomes the form's own state; Save shows busy meanwhile.
   */
  function moveWith(form: ScheduleBody, hook: MoveHook | null): void {
    const from = machineNamed(ownerMachine || "")
    const to = machineNamed(machine || "")
    if (!editRecord || !from || !to) {
      said(T().webRequestFailed)
      return
    }
    const record = editRecord
    const source = from.id
    const target = to.id
    const listed = placesReading.phase === "ready" || placesReading.phase === "empty_authoritative"
    const answers = new Map<string, SchedulePlaces>()
    const ticket = placesTicket
    creating = true
    said("")
    paint()
    void askAgainBeforeRefusing(
      { targetOnline: to.online, targetPlaces: listed ? places || [] : null, sourcePlaces: ownerPlaces },
      { source, target },
      {
        presence: recheckSchedulePresence,
        places: (on) =>
          scheduleApi.places(on).then((d: SchedulePlaces) => {
            // A machine named as not answering did not answer.
            if (unansweredSentence(d)) return null
            answers.set(on, d)
            return (d && d.places) || []
          }),
      },
    ).then((fresh) => {
      creating = false
      // The form was closed or turned elsewhere while asking: this is not its answer.
      if (editRecord !== record || machine !== target || ownerMachine !== source) {
        paint()
        return
      }
      const sourceAnswer = answers.get(source)
      if (sourceAnswer) {
        ownerPlaces = sourceAnswer.places || []
        noteScheduleMachineAnswered(source)
      }
      const targetAnswer = answers.get(target)
      if (targetAnswer && placesTicket === ticket) {
        placesTicket += 1
        places = targetAnswer.places || []
        assistants = targetAnswer.assistants || []
        inventoryAt = Number((targetAnswer as SchedulePlaces & { at?: number })?.at)
        placesNote = ""
        placesReading = readAnswer(targetAnswer, places.length === 0)
        noteScheduleMachineAnswered(target)
        drawWith()
        drawModel()
        drawPlaces()
      }
      if (fresh.asked) drawMachines()
      else paint()
      planAndMove(form, hook, record, fresh)
    })
  }

  function planAndMove(form: ScheduleBody, hook: MoveHook | null, record: ScheduleRecord, fresh: MoveReadings): void {
    const from = machineNamed(ownerMachine || "")
    const to = machineNamed(machine || "")
    if (!from || !to) {
      said(T().webRequestFailed)
      return
    }
    const sourceName = machineWords(from)
    const targetName = machineWords(to)
    if (!fresh.sourcePlaces) {
      said(nextWord("scheduleMoveTargetOffline", { machine: sourceName }))
      return
    }
    const answer = planScheduleMove({
      record,
      source: { id: from.id, name: sourceName },
      target: { id: to.id, name: targetName, online: fresh.targetOnline },
      sourcePlaces: fresh.sourcePlaces,
      targetPlaces: fresh.targetPlaces,
      hook,
    })
    if ("refusal" in answer) {
      said(refusalSentence(answer.refusal))
      return
    }
    // The project the form shows, when it is one of the target's clones of the
    // repository; otherwise the first clone.
    const place = answer.plan.targets.find((p) => p.id === chosenPlace) || answer.plan.targets[0]
    const management = scheduleWebhookManagement()
    const writes: MoveWrites = {
      update: (scheduleID, body, on) => scheduleApi.updateSchedule(scheduleID, body, on),
      create: (body) => scheduleApi.createSchedule(body),
      remove: (scheduleID, on) => scheduleApi.deleteSchedule(scheduleID, on),
      ...(management && {
        moveHook: (hookID: string, on: string, revision: number | null) => management.move(hookID, on, revision),
        bindHook: (hookID: string, scheduleID: string, on: string, revision: number | null) =>
          management.bindOn(on, scheduleID, hookID, null, revision),
      }),
    }
    creating = true
    said(nextWord("scheduleMoving", { machine: targetName }))
    paint()
    const copy = targetBody({ ...form } as Record<string, unknown>, record, place)
    // The success sentence says so when the first message's path was changed.
    const retargeted = copy.instructions !== form.instructions
    const plan = answer.plan
    moveSchedule(writes, {
      record,
      source: from.id,
      target: to.id,
      plan,
      copy,
    }).then((outcome) => {
      creating = false
      const reason = (error: unknown) =>
        // A target older than `template` or `permission_mode` refuses the key;
        // the fields are not sent again without it, and updating that machine
        // is what to do.
        refusedByOlderTarget(error)
          ? nextWord("scheduleMoveTargetTooOld", { machine: targetName })
          : why(error as ScheduleFailureLike, T().webRequestFailed)
      // The bind's refusal: a target older than `hook_revision`, or Cloud
      // finding the hook at another revision than the move answered.
      const bindReason = (error: unknown) =>
        refusedByOlderBinder(error)
          ? nextWord("scheduleMoveTargetTooOld", { machine: targetName })
          : refusedAsStaleRevision(error)
            ? nextWord("scheduleMoveHookStale", {})
            : reason(error)
      if (outcome.state === "moved" || outcome.state === "delete_failed") {
        close()
        Schedules.refresh()
        const words = [
          outcome.state === "delete_failed"
            ? nextWord("scheduleMoveDeleteFailed", { machine: targetName, source: sourceName, why: reason(outcome.error) })
            : nextWord("scheduleMoved", { machine: targetName }),
        ]
        if (plan.hook) words.push(nextWord("scheduleMoveWebhookMoved", { machine: targetName }))
        if (plan.hookLeftDisabled) words.push(nextWord("scheduleMoveWebhookLeftDisabled", { machine: targetName }))
        if (retargeted) words.push(nextWord("scheduleMovePathRewritten", { path: place.path }))
        toast(words.join(" "))
        return
      }
      if (outcome.state === "hook_move_failed" || outcome.state === "hook_bind_failed") {
        // Every step of the undo that did not happen is said by name: which
        // machine the hook is on and that it is paused, where each copy is.
        const title = record.title || ""
        const words = [
          outcome.state === "hook_move_failed"
            ? nextWord("scheduleMoveHookMoveFailed", { source: sourceName, why: reason(outcome.error) })
            : nextWord("scheduleMoveHookBindFailed", { machine: targetName, source: sourceName, why: bindReason(outcome.error) }),
        ]
        const undo =
          outcome.state === "hook_move_failed"
            ? { copyRemoved: outcome.copyRemoved, restored: outcome.restored }
            : outcome.rollback
        if (outcome.state === "hook_bind_failed" && !outcome.rollback.rebound) {
          words.push(nextWord("scheduleMoveHookStranded", {
            title,
            machine: outcome.rollback.hookBack ? sourceName : targetName,
          }))
        }
        if (!undo.copyRemoved) words.push(nextWord("scheduleMoveCopyLeft", { machine: targetName }))
        if (!undo.restored) words.push(nextWord("scheduleMoveSourceLeftDisabled", { source: sourceName }))
        said(words.join(" "))
        Schedules.refresh()
        paint()
        return
      }
      if (outcome.state === "not_started") {
        said(nextWord("scheduleMoveNotStarted", { source: sourceName, why: reason(outcome.error) }))
      } else {
        said(
          nextWord(outcome.restored ? "scheduleMoveCreateFailed" : "scheduleMoveCreateFailedDisabled", {
            machine: targetName,
            source: sourceName,
            why: reason(outcome.error),
          }),
        )
        if (!outcome.restored) Schedules.refresh()
      }
      paint()
    })
  }

  return {
    open,
    openFrom,
    openEdit,
    close,
    closeFromBackdrop: () => { if (!edited) close() },
    markEdited: () => { edited = true },
    create,
    pick: pickPlace,
    toggle: togglePlaces,
    askDelete,
    closeDeleteConfirm,
    confirmDelete,
  }
})()

/** The command sheet's hand-off into the schedule form. */
export function openScheduleFrom(draft: SpokenScheduleDraft, instructions: string): void {
  Schedule.openFrom(draft, instructions)
}

/* ---- input/schedule-history.js: one schedule as work that happened ----------- */

type WebhookHook = { hook_id: string; state: string; revision: number; availability?: string; clock_only?: boolean } | null

const ScheduleHistory = (() => {
  const historyPageRows = 10
  let visibleRuns = historyPageRows
  let scheduleId: string | null = null
  let record: ScheduleRecord | null = null
  let places: SchedulePlace[] = []
  let placesNote = ""
  let loading = false
  let pressing: string | null = null
  let ticket = 0
  // The Cloud management client. Null on this transport, as on the original's
  // local page, and so is everything it would have read; they are `let`, as
  // there, so each reads as the value it holds rather than as a constant null.
  let webhook = scheduleWebhookManagement()
  let hook: WebhookHook = null
  let historyClock: ScheduleClock | null = null
  const deliveries: unknown[] = []
  let ephemeralURL: string | null = null
  let effectiveTier: string | null = null
  const observedReceipts: Record<string, unknown> = {}
  const observingReceipts: Record<string, boolean> = {}
  let helpOpen = false
  let webhookOpen = false
  let runningNow = false
  // Whether the last press of Copy URL wrote the clipboard: "yes" for a moment
  // after it did, then back to "", so the button says so where it was pressed.
  let urlCopied: "" | "yes" | "no" = ""
  // After Run now was accepted: the sheet says so in green, says closing it
  // does not stop the run, and once the run shows up offers to open it.
  // `startedTask` is that run's task id; "" while it has not appeared yet.
  let started = false
  let startedTask = ""
  let startedTicket = 0
  let urlCopiedTimer: ReturnType<typeof setTimeout> | null = null

  const scheduleRunWords = () => scheduleRunCopy(lang())

  function ensureRunNowButton(): void {
    const edit = el("schedule-history-edit")
    if (!edit || document.getElementById("schedule-history-run-now")) return
    const button = document.createElement("button")
    button.id = "schedule-history-run-now"
    button.type = "button"
    button.className = "chip confirm-go"
    button.addEventListener("click", runNow)
    edit.parentNode!.insertBefore(button, edit)
  }

  const webhookWords = () => scheduleWebhookCopy(lang())
  const webhookNode = (id: string) => document.getElementById(id)

  /**
   * The URL row above the buttons: the one-time URL as far as it can be shown,
   * and Copy URL beside it with an icon. The whole URL stays in `ephemeralURL`
   * only — `scheduleWebhookSecretIsEphemeral` holds the page to that — so the row
   * draws the host and path and the token's last four characters.
   */
  function ensureWebhookURL(): void {
    const panel = webhookNode("schedule-webhook")
    const copy = webhookNode("schedule-webhook-copy")
    if (!panel || !copy || webhookNode("schedule-webhook-url")) return
    const actions = panel.querySelector(".buttons")
    if (!actions) return
    const row = document.createElement("div")
    row.id = "schedule-webhook-url"
    row.className = "schedule-webhook-url"
    row.hidden = true
    const text = document.createElement("code")
    text.id = "schedule-webhook-url-text"
    row.appendChild(text)
    copy.classList.add("schedule-webhook-copy")
    copy.removeAttribute("hidden")
    copy.innerHTML = '<span class="schedule-webhook-copy-icon" aria-hidden="true"></span>' +
      '<span class="schedule-webhook-copy-label"></span>'
    row.appendChild(copy)
    panel.insertBefore(row, actions)
  }

  function drawWebhookURL(): void {
    const row = webhookNode("schedule-webhook-url")
    const copy = webhookNode("schedule-webhook-copy")
    if (!row || !copy) return
    row.hidden = !ephemeralURL
    const text = webhookNode("schedule-webhook-url-text")!
    text.textContent = ephemeralURL ? maskedWebhookURL(ephemeralURL) : ""
    text.setAttribute("aria-label", nextWord("scheduleWebhookUrlLabel"))
    text.title = nextWord("scheduleWebhookUrlLabel")
    copy.dataset.copied = urlCopied
    copy.querySelector(".schedule-webhook-copy-icon")!.innerHTML = urlCopied === "yes" ? CHECK_ICON : COPY_ICON
    copy.querySelector(".schedule-webhook-copy-label")!.textContent =
      urlCopied === "yes" ? nextWord("scheduleWebhookCopied") : webhookWords().copy
  }

  function copyWebhookURL(url: string): Promise<void> {
    if (!webhook) return Promise.resolve()
    if (urlCopiedTimer) clearTimeout(urlCopiedTimer)
    return Promise.resolve(webhook.copy(url)).then(
      () => {
        urlCopied = "yes"
        webhookNode("schedule-webhook-status")!.textContent = nextWord("scheduleWebhookCopiedSaid")
        urlCopiedTimer = setTimeout(() => {
          urlCopied = ""
          urlCopiedTimer = null
          drawWebhook()
        }, 2000)
        drawWebhook()
      },
      () => {
        // refusal-ok: a browser refusing the clipboard is not a machine refusal and carries no code
        urlCopied = "no"
        webhookNode("schedule-webhook-status")!.textContent = nextWord("scheduleWebhookCopyFailed")
        drawWebhook()
      },
    )
  }

  function ensureWebhookToggle(): void {
    const panel = webhookNode("schedule-webhook")
    const title = webhookNode("schedule-webhook-title")
    if (!panel || !title || webhookNode("schedule-webhook-panel-toggle")) return
    const toggle = document.createElement("button")
    toggle.id = "schedule-webhook-panel-toggle"
    toggle.type = "button"
    toggle.className = "chip schedule-webhook-panel-toggle"
    toggle.setAttribute(
      "aria-controls",
      "schedule-webhook-note schedule-webhook-warning " +
        "schedule-webhook-help schedule-webhook-status schedule-webhook-timeline",
    )
    toggle.addEventListener("click", () => {
      webhookOpen = !webhookOpen
      drawWebhook()
    })
    ;(title.closest("h3") || title).insertAdjacentElement("afterend", toggle)
    panel.dataset.collapsed = "true"
  }

  function ensureWebhookHelp(): void {
    const panel = webhookNode("schedule-webhook")
    if (!panel || webhookNode("schedule-webhook-help-toggle")) return
    const actions = panel.querySelector(".buttons")
    const status = webhookNode("schedule-webhook-status")
    if (!actions || !status) return

    const toggle = document.createElement("button")
    toggle.id = "schedule-webhook-help-toggle"
    toggle.type = "button"
    toggle.className = "chip schedule-webhook-help-toggle"
    toggle.setAttribute("aria-controls", "schedule-webhook-help")
    toggle.setAttribute("aria-expanded", "false")
    toggle.addEventListener("click", () => {
      helpOpen = !helpOpen
      drawWebhook()
    })
    actions.appendChild(toggle)

    const region = document.createElement("section")
    region.id = "schedule-webhook-help"
    region.className = "schedule-webhook-help"
    region.hidden = true
    region.setAttribute("role", "region")
    region.setAttribute("aria-labelledby", toggle.id)

    const content = document.createElement("div")
    content.id = "schedule-webhook-help-content"
    region.appendChild(content)

    const copy = document.createElement("button")
    copy.id = "schedule-webhook-help-copy-example"
    copy.type = "button"
    copy.className = "chip"
    copy.addEventListener("click", () => {
      if (!webhook || typeof webhook.copy !== "function") return
      Promise.resolve(webhook.copy(scheduleWebhookCurlExample())).then(() => {
        webhookNode("schedule-webhook-status")!.textContent = webhookWords().exampleCopied
      }, webhookFailed)
    })
    region.appendChild(copy)
    panel.insertBefore(region, status)
  }

  function drawWebhook(): void {
    const panel = webhookNode("schedule-webhook")
    if (!panel) return
    ensureWebhookToggle()
    ensureWebhookHelp()
    ensureWebhookURL()
    const words = webhookWords()
    panel.hidden = !webhook || !record
    panel.dataset.collapsed = webhookOpen ? "false" : "true"
    const panelToggle = webhookNode("schedule-webhook-panel-toggle")
    if (panelToggle) {
      // The row already names the webhook, so the button says only Details or
      // Hide; the full phrase stays its accessible name.
      panelToggle.textContent = nextWord(webhookOpen ? "scheduleWebhookDetailsHide" : "scheduleWebhookDetailsShow")
      panelToggle.setAttribute("aria-label", webhookOpen ? words.hideDetails : words.showDetails)
      panelToggle.setAttribute("aria-expanded", webhookOpen ? "true" : "false")
    }
    webhookNode("schedule-webhook-title")!.textContent = words.title
    const state = webhookNode("schedule-webhook-state")
    if (state) {
      state.hidden = !hook
      const publicHook = hook?.state === "active" && !hook.clock_only
      state.dataset.state = publicHook ? "on" : "off"
      state.textContent = hook ? nextWord(publicHook ? "scheduleWebhookStateOn" : "scheduleWebhookStateOff") : ""
    }
    webhookNode("schedule-webhook-note")!.textContent = ephemeralURL ? words.once : words.idempotency
    const managementContext = {
      bindingAvailability: record && record.webhook_binding_availability,
      effectiveTier,
      language: lang(),
    }
    webhookNode("schedule-webhook-warning")!.textContent = scheduleWebhookManagementWarning(hook, managementContext)
    webhookNode("schedule-webhook-generate")!.textContent = words.generate
    webhookNode("schedule-webhook-rotate")!.textContent = words.rotate
    webhookNode("schedule-webhook-disable")!.textContent = words.disable
    const helpToggle = webhookNode("schedule-webhook-help-toggle")
    const help = webhookNode("schedule-webhook-help")
    if (helpToggle && help) {
      helpToggle.textContent = helpOpen ? words.hideHelp : words.howToUse
      helpToggle.setAttribute("aria-expanded", helpOpen ? "true" : "false")
      help.hidden = !helpOpen
      webhookNode("schedule-webhook-help-content")!.innerHTML = scheduleWebhookHelpHTML(lang())
      webhookNode("schedule-webhook-help-copy-example")!.textContent = words.copyExample
    }
    const current = hook
    webhookNode("schedule-webhook-generate")!.hidden = !!current && current.state !== "disabled" && !current.clock_only
    ;(webhookNode("schedule-webhook-generate") as HTMLButtonElement).disabled = !scheduleWebhookCanGenerate(
      hook?.clock_only ? null : hook,
      managementContext,
    )
    drawWebhookURL()
    webhookNode("schedule-webhook-rotate")!.hidden = !current || current.state !== "active" || !!current.clock_only
    ;(webhookNode("schedule-webhook-rotate") as HTMLButtonElement).disabled =
      effectiveTier === null || effectiveTier === "free"
    webhookNode("schedule-webhook-disable")!.hidden = !current || current.state === "disabled" || !!current.clock_only
    webhookNode("schedule-webhook-timeline")!.innerHTML = scheduleWebhookTimelineHTML(deliveries, observedReceipts, lang())
    observeVisibleTimeline()
  }

  function observeVisibleTimeline(): void {
    if (!webhook || !hook || !deliveries.length) return
    for (const latest of scheduleWebhookReceiptHeads(deliveries)) {
      const key = latest.deliveryID + ":" + latest.receiptVersion
      if (observedReceipts[key] || observingReceipts[key]) continue
      if (!shouldObserveScheduleWebhook({
        open: !el("schedule-history").hidden && webhookOpen,
        visibilityState: document.visibilityState,
        renderedVersion: latest.receiptVersion,
      })) continue
      observingReceipts[key] = true
      webhook.client.observe(hook.hook_id, latest.deliveryID, latest.receiptVersion).then(
        (answer) => {
          observedReceipts[key] = answer.last_observed_at || answer.observed_at || new Date().toISOString()
          delete observingReceipts[key]
          drawWebhook()
        },
        () => { delete observingReceipts[key] },
      )
    }
  }

  function loadWebhook(): Promise<void> {
    if (!webhook || !record) {
      drawWebhook()
      return Promise.resolve()
    }
    const hookID = record.webhook_hook_id
    const hookRead = hookID ? webhook.client.read(hookID) : Promise.resolve(null)
    const deliveryRead = hookID ? webhook.client.deliveries(hookID) : Promise.resolve({ deliveries: [] })
    const entitlementRead = webhook.client.entitlements().catch(() => null)
    const requested = ticket
    const clockRead = hookID ? webhook.clock(hookID).catch(() => null) : Promise.resolve(null)
    return Promise.all([hookRead, deliveryRead, entitlementRead, clockRead]).then(
      (answers) => {
        if (ticket !== requested) return
        historyClock = answers[3]
        if (record) record = clockScheduleRecord(record, historyClock)
        const read = answers[0]
        hook = read && "hook" in read && read.hook ? read.hook : (read as WebhookHook)
        deliveries.splice(0, deliveries.length, ...((answers[1] && answers[1].deliveries) || []))
        effectiveTier = answers[2]
        draw()
      },
      () => { if (ticket === requested) webhookFailed() },
    )
  }

  function webhookAction(action: string): Promise<void> {
    if (!webhook || !record) return Promise.resolve()
    webhookNode("schedule-webhook-status")!.textContent = ""
    if (action === "copy" && ephemeralURL) return copyWebhookURL(ephemeralURL)
    urlCopied = ""
    if (action === "generate" && hook?.clock_only) action = "rotate"
    if (action === "generate") {
      return generateAndBindScheduleWebhook(
        webhook.client,
        webhook.bind,
        webhook.machine(scheduleId),
        scheduleId!,
        hook,
      ).then((made) => {
        hook = made.hook
        ephemeralURL = made.publicURL
        record!.webhook_hook_id = hook!.hook_id
        record!.webhook_binding_availability = "active"
        deliveries.length = 0
        drawWebhook()
      }).catch(webhookFailed)
    }
    if (!hook) return Promise.resolve()
    if (action === "rotate") {
      return webhook.client.rotate(hook.hook_id, hook.revision).then((made) => {
        hook = made.hook
        ephemeralURL = made.publicURL
        drawWebhook()
      }).catch(webhookFailed)
    }
    if (action === "disable") {
      return webhook.client.disable(hook.hook_id, hook.revision).then((answer) => {
        hook = "hook_id" in answer ? answer : answer.hook || null
        ephemeralURL = null
        drawWebhook()
      }).catch(webhookFailed)
    }
    return Promise.resolve()
  }

  function webhookFailed(): void {
    webhookNode("schedule-webhook-status")!.textContent = webhookWords().unavailable
    drawWebhook()
  }

  const terminalIsOpen = (id: string) => host.canOpen(id, scheduleOwner(scheduleId || ""))

  function run(taskId: string | undefined): ScheduleRun | null {
    return ((record && record.runs) || []).filter((candidate) => candidate && candidate.task_id === taskId)[0] || null
  }

  const projectPlace = (selected: ScheduleRun | null) => scheduleRunPlace(selected, places)

  /**
   * What the history sheet says about a refusal.
   *
   * It used to end `return T().webRequestFailed`, so the five codes below were
   * named and every other one — `machine_offline`, `rate_limited`, `busy`,
   * `forbidden`, `store_unavailable`, `cloud_read_timeout` — arrived as "請求
   * 失敗" with no code after it. A person reading that could neither act on it
   * nor report it. The five stay, because this sheet has better words for them
   * than the general catalog; everything else now goes where every other
   * refusal in this console goes (`core/failure-text.js`), which has a sentence
   * per code and puts `code · ref` after it.
   */
  function why(e: ScheduleFailureLike): string {
    return failureSentence(e, { sentence: ownWhy(e), fallback: T().webRequestFailed })
  }

  /** The five codes `scheduleRunMessage` names; everything else is the catalog's. */
  const RUN_NAMED = ["schedule_active", "schedule_spent", "orchestrator_disabled", "write_disabled", "not_found"]

  /** "Run now" refused: the copied words where they exist, the catalog's otherwise. */
  function runSentence(error: ScheduleFailureLike): string {
    const code = (error && error.code) || ""
    const own = RUN_NAMED.includes(code) ? scheduleRunMessage(error, lang()) : ""
    return failureSentence(error, { sentence: own, fallback: scheduleRunMessage(error, lang()) })
  }

  /** This sheet's own words, where it has better ones; "" to let the catalog answer. */
  function ownWhy(e: ScheduleFailureLike): string {
    // As in the form above: the sheet is opened by reading one schedule in
    // full, which this Mac has no Cloud route for.
    if (e && e.code === "cloud_not_carried") return nextWord("cloudNotCarried")
    if (e && e.code === "write_disabled") return T().webStartOff
    if (e && e.code === "not_found") return T().webResumeGone
    if (e && e.app && e.code === "terminal_closed") {
      return fill(T().webStartTerminalClosed, { app: e.app })
    }
    if (e && e.code === "terminal_unsupported") {
      return T().webStartTerminalUnsupported
    }
    return ""
  }

  function draw(): void {
    ensureRunNowButton()
    const runs = (record && record.runs) || []
    let more = document.getElementById("schedule-history-more") as HTMLButtonElement | null
    if (!more) {
      more = document.createElement("button")
      more.id = "schedule-history-more"
      more.type = "button"
      more.className = "chip"
      el("schedule-run-rows").after(more)
      more.addEventListener("click", () => {
        visibleRuns += historyPageRows
        draw()
        const rows = el("schedule-run-rows").querySelectorAll<HTMLButtonElement>(".schedule-run-button")
        rows[Math.max(0, visibleRuns - historyPageRows)]?.focus()
        if (more?.hidden && document.activeElement === more) el("schedule-history-close").focus()
      })
    }
    more.textContent = catalogWord("literal", "70ee17f5b118")
    more.hidden = loading || visibleRuns >= runs.length
    more.disabled = !!pressing || runningNow
    el("schedule-history-sheet").setAttribute("aria-busy", loading || pressing || runningNow ? "true" : "false")
    el("schedule-history-title").textContent = (record && record.title) || T().webScheduleEdit
    const path = record && record.task && record.task.project_dir
    const next = isTriggerOnly(record)
      ? nextWord("scheduleTriggerOnlyNext")
      : record && record.next_fire
        ? new Date(record.next_fire * 1000).toLocaleString()
        : ""
    el("schedule-history-meta").textContent = [path, historyClock && nextWord("scheduleClockHosted"), next].filter(Boolean).join(" · ")
    const clockStatus = el("schedule-history-clock")
    const state = historyClock?.delivery_state || historyClock?.last_state
    const word = state === "expired" ? "scheduleClockExpired" :
      state === "blocked" || state === "canceled" || state === "dispatch_refused" ? "scheduleClockBlocked" :
      state === "terminal" ? (historyClock?.outcome === "success" ? "scheduleClockComplete" : "scheduleClockBlocked") :
      state === "dispatch_accepted" ? "scheduleClockRunning" :
      state ? "scheduleClockWaiting" : null
    clockStatus.textContent = word ? nextWord(word) : ""
    clockStatus.hidden = !word
    const assistant = record?.task?.assistant
    const agent = el("schedule-history-agent")
    agent.hidden = !record
    agent.textContent = record
      ? fill(nextWord("scheduleExecutionAgent"), {
          agent: isAssistant(assistant) ? assistantLabel(assistant) : assistant || nextWord("scheduleAgentUnspecified"),
        })
      : ""
    el("schedule-history-runs-label").textContent = nextWord("scheduleRunsHeading")
    el("schedule-run-rows").innerHTML = loading && !record
      ? '<li role="presentation">' + loadingSkeletonHTML(T().webLoading, "SK-12") + "</li>"
      : scheduleRunsHTML(runs.slice(0, visibleRuns), Date.now() / 1000, terminalIsOpen)
    el("schedule-history-empty").textContent = nextWord("scheduleRunsEmpty")
    el("schedule-history-empty").hidden = loading || started || runs.length > 0 || !!el("schedule-history-said").textContent
    el("schedule-history-capped").textContent = T().webResumeCapped
    el("schedule-history-capped").hidden = !(record && record.runs_may_be_truncated)
    el("schedule-history-edit").textContent = T().webScheduleEdit
    el<HTMLButtonElement>("schedule-history-edit").disabled = loading || !!pressing || runningNow || !record
    const runNowButton = document.getElementById("schedule-history-run-now") as HTMLButtonElement | null
    if (runNowButton) {
      runNowButton.textContent = runningNow ? scheduleRunWords().running : scheduleRunWords().button
      runNowButton.toggleAttribute("data-loading", runningNow)
      runNowButton.disabled = loading || !!pressing || runningNow || !record
    }
    el("schedule-history-close").textContent = T().webClose
    drawStarted()
    drawWebhook()
    el<HTMLButtonElement>("schedule-history-close").disabled = !!pressing || runningNow

    const buttons = el("schedule-run-rows").querySelectorAll<HTMLButtonElement>(".schedule-run-button")
    for (let i = 0; i < buttons.length; i++) {
      buttons[i].disabled =
        buttons[i].disabled ||
        !!pressing ||
        runningNow ||
        (buttons[i].dataset.action === "resume" && !projectPlace(run(buttons[i].dataset.taskId)))
      if (pressing && buttons[i].dataset.taskId === pressing) {
        buttons[i].querySelector(".schedule-run-action")!.textContent = T().webResuming
      }
    }
  }

  function open(id: string | undefined): void {
    const sheet = { shown: !el("schedule-history").hidden, scheduleId, busy: !!pressing || runningNow }
    if (!id || !shouldOpenHistory(sheet, id)) return
    // Another schedule's sheet is replaced whole — its hook, its deliveries,
    // its one-time URL — before anything of this one is drawn.
    if (sheet.shown) close(true)
    webhook = scheduleWebhookManagement()
    scheduleId = id
    visibleRuns = historyPageRows
    record = null
    places = []
    placesNote = ""
    pressing = null
    runningNow = false
    webhookOpen = false
    loading = true
    el("schedule-history-said").textContent = ""
    el("schedule-history").hidden = false
    draw()
    focusModalContainer(el("schedule-history"))
    const mine = ++ticket
    const detail = scheduleApi.schedule(id, scheduleOwner(id))
    const availablePlaces = scheduleApi.places(scheduleOwner(id)).catch(() => ({ places: [] }) as SchedulePlaces)
    Promise.all([detail, availablePlaces])
      .then((answers) => {
        if (mine !== ticket || scheduleId !== id) return
        record = historyRecordFor(answers[0], id)
        if (!record) {
          // An answer that is not this schedule is a failed read, and is
          // said as one: the sheet stays empty and Run now stays off.
          loading = false
          el("schedule-history-said").textContent = T().webRequestFailed
          draw()
          return
        }
        places = (answers[1] && answers[1].places) || []
        placesNote = unansweredSentence(answers[1])
        if (placesNote && ((record && record.runs) || []).some((candidate) => candidate && candidate.session_id)) {
          el("schedule-history-said").textContent = placesNote
        }
        loading = false
        draw()
        loadWebhook()
      })
      .catch((e: ScheduleFailureLike) => {
        if (mine !== ticket || scheduleId !== id) return
        loading = false
        el("schedule-history-said").textContent = why(e)
        draw()
      })
  }

  function close(force?: boolean): void {
    if ((pressing || runningNow) && !force) return
    ticket += 1
    scheduleId = null
    record = null
    places = []
    placesNote = ""
    loading = false
    pressing = null
    runningNow = false
    hook = null
    historyClock = null
    deliveries.length = 0
    ephemeralURL = null
    started = false
    startedTask = ""
    startedTicket++
    urlCopied = ""
    if (urlCopiedTimer) clearTimeout(urlCopiedTimer)
    urlCopiedTimer = null
    effectiveTier = null
    for (const key of Object.keys(observedReceipts)) delete observedReceipts[key]
    for (const key of Object.keys(observingReceipts)) delete observingReceipts[key]
    helpOpen = false
    webhookOpen = false
    el("schedule-history").hidden = true
  }

  function edit(): void {
    if (loading || pressing || runningNow || !record) return
    const id = scheduleId!
    close(true)
    Schedule.openEdit(id)
  }

  function ensureStarted(): HTMLElement | null {
    const said = el("schedule-history-said")
    let notice = document.getElementById("schedule-history-started")
    if (notice || !said) return notice
    notice = document.createElement("div")
    notice.id = "schedule-history-started"
    notice.className = "schedule-history-started"
    notice.setAttribute("role", "status")
    notice.hidden = true
    notice.innerHTML =
      '<span class="schedule-history-started-icon" aria-hidden="true">' + CHECK_ICON + "</span>" +
      '<div class="schedule-history-started-words"><strong></strong><p></p></div>' +
      '<button class="chip confirm-go" type="button" hidden></button>'
    notice.querySelector("button")!.addEventListener("click", () => {
      if (startedTask) pick(startedTask, "open")
    })
    said.insertAdjacentElement("afterend", notice)
    return notice
  }

  function drawStarted(): void {
    const notice = ensureStarted()
    if (!notice) return
    notice.hidden = !started
    if (!started) return
    notice.querySelector("strong")!.textContent = nextWord("scheduleRunStartedTitle")
    notice.querySelector("p")!.textContent = nextWord(startedTask ? "scheduleRunStartedOpen" : "scheduleRunStartedWaiting")
    const button = notice.querySelector("button")!
    const selected = startedTask ? run(startedTask) : null
    const openable = !!(selected && selected.terminal_id && terminalIsOpen(selected.terminal_id))
    button.hidden = !openable
    button.textContent = nextWord("scheduleRunOpenThis")
    button.disabled = loading || !!pressing || runningNow
  }

  /**
   * Read the schedule again until the run Run now started is among its runs —
   * dispatch is asynchronous, so the first read often has not got it yet.
   */
  function findStartedRun(id: string, before: Set<string>, ticket: number, tries = 0): void {
    scheduleApi.schedule(id, scheduleOwner(id)).then(
      (answer) => {
        if (scheduleId !== id || ticket !== startedTicket) return
        if (answer?.schedule) record = clockScheduleRecord(answer.schedule, historyClock)
        const fresh = ((record && record.runs) || [])
          .filter((candidate) => candidate && candidate.task_id && !before.has(candidate.task_id))
          .sort((a, b) => (b.created || 0) - (a.created || 0))[0]
        if (fresh) startedTask = fresh.task_id
        draw()
        const openable = fresh && fresh.terminal_id && terminalIsOpen(fresh.terminal_id)
        if (!openable && tries < 10) setTimeout(() => findStartedRun(id, before, ticket, tries + 1), 1500)
      },
      () => {
        if (scheduleId !== id || ticket !== startedTicket) return
        if (tries < 10) setTimeout(() => findStartedRun(id, before, ticket, tries + 1), 1500)
      },
    )
  }

  async function runNow(): Promise<void> {
    if (loading || pressing || runningNow || !record) return
    if (!write) {
      el("schedule-history-said").textContent = scheduleRunWords().writeOff
      return
    }
    const id = scheduleId!
    runningNow = true
    if (!await confirmAction(scheduleRunConfirmation(record.title || id, lang()))) {
      runningNow = false
      draw()
      return
    }
    const before = new Set(((record && record.runs) || []).map((candidate) => candidate && candidate.task_id))
    started = false
    startedTask = ""
    el("schedule-history-said").textContent = ""
    draw()
    runScheduleWithForce(
      (force) => scheduleApi.runSchedule(id, scheduleOwner(id), force),
      () => confirmAction(nextWord("scheduleForceRunConfirmation", { title: record?.title || id })),
    )
      .then(() => {
        if (scheduleId !== id) return
        runningNow = false
        started = true
        startedTask = ""
        draw()
        Schedules.refresh()
        findStartedRun(id, before, ++startedTicket)
      })
      .catch((error: ScheduleFailureLike) => {
        if (scheduleId !== id) return
        runningNow = false
        if (error && error.code === "write_disabled") write = false
        // `scheduleRunMessage` is the Swift app's (`js/input/schedule-run.js`,
        // copied from it): it names five
        // codes and answers every other one with "無法啟動這個排程。" That was
        // the sentence a `machine_offline` or a `rate_limited` press got. The
        // five keep their words — they are better than the catalog's — and the
        // rest now reach the catalog, which names them and tags them.
        el("schedule-history-said").textContent = runSentence(error)
        draw()
      })
  }

  /** `Start.began`'s last step: open the resumed session once its row has arrived. */
  function openWhenArrived(id: string, tries = 0): void {
    if (host.canOpen(id, scheduleOwner(scheduleId || ""))) {
      host.open(id, scheduleOwner(scheduleId || ""))
      return
    }
    if (tries >= 60) return
    setTimeout(() => openWhenArrived(id, tries + 1), 500)
  }

  function pick(taskId: string | undefined, action: string | undefined): void {
    if (loading || pressing || runningNow) return
    const selected = run(taskId)
    if (!selected) return

    if (action === "open") {
      const live = selected.terminal_id && host.canOpen(selected.terminal_id, scheduleOwner(scheduleId || ""))
      if (!live) {
        draw()
        return
      }
      close(true)
      host.open(selected.terminal_id!, scheduleOwner(scheduleId || ""))
      return
    }

    if (action !== "resume" || !selected.session_id) return
    if (!write) {
      el("schedule-history-said").textContent = T().webStartOff
      return
    }
    const place = projectPlace(selected)
    if (!place) {
      el("schedule-history-said").textContent = !place && placesNote ? placesNote : T().webRequestFailed
      return
    }
    pressing = taskId!
    el("schedule-history-said").textContent = ""
    draw()
    scheduleApi
      .resumePlace(place.id, selected.session_id, selected.assistant)
      .then((answer) => {
        pressing = null
        close(true)
        if (answer && answer.id) openWhenArrived(answer.id)
      })
      .catch((e: ScheduleFailureLike) => {
        pressing = null
        if (e && e.code === "write_disabled") write = false
        el("schedule-history-said").textContent = why(e)
        draw()
      })
  }

  return { open, close, closeFromBackdrop: () => { if (!ephemeralURL) close() }, edit, pick, runNow, webhookAction }
})()

/* ---- view/static.js: the form's words that never change while it is open ---- */

let paintedCatalog = ""

function paintStatic(): void {
  const t = T()
  const signature = [t.webScheduleNew, t.webScheduleTitle, t.webScheduleModel, nextWord("scheduleEffortField"), t.webScheduleDelete, t.webCancel].join("")
  if (signature === paintedCatalog) return
  paintedCatalog = signature
  const text = (node: Element | null, value: string | undefined) => {
    if (node && typeof value === "string") node.textContent = value
  }
  const attr = (node: Element | null, name: string, value: string | undefined) => {
    if (node && typeof value === "string") node.setAttribute(name, value)
  }
  const node = (id: string) => document.getElementById(id)
  attr(node("schedule-new"), "title", t.webScheduleNew)
  attr(node("schedule-new"), "aria-label", t.webScheduleNew)
  // What `reset` and `openEdit` rewrite on every open is only painted under a closed sheet.
  if (node("schedule-form")?.hidden !== false) {
    text(node("schedule-form-title"), t.webScheduleNew)
    text(node("schedule-form-say"), t.webScheduleNewSay)
    text(node("schedule-go"), t.webScheduleCreate)
  }
  text(node("schedule-title-label"), t.webScheduleTitle)
  attr(node("schedule-title"), "aria-label", t.webScheduleTitle)
  text(node("schedule-at-label"), t.webScheduleAt)
  attr(node("schedule-at"), "aria-label", t.webScheduleAt)
  text(node("schedule-every-days-label"), nextWord("scheduleEveryDays"))
  text(node("schedule-start-label"), nextWord("scheduleStart"))
  text(node("schedule-interval-help"), nextWord("scheduleIntervalHelp"))
  text(node("schedule-days-label"), t.webScheduleOn)
  attr(node("schedule-days"), "aria-label", t.webScheduleOn)
  text(node("schedule-where-label"), t.webScheduleWhere)
  text(node("schedule-machine-label"), nextWord("scheduleMachineField"))
  text(node("schedule-with-label"), t.webScheduleWith)
  attr(node("schedule-places"), "aria-label", t.webScheduleWhere)
  text(node("schedule-first-label"), t.webScheduleFirst)
  attr(node("schedule-instructions"), "aria-label", t.webScheduleFirst)
  text(node("schedule-more-label"), t.webScheduleMore)
  text(node("schedule-close-label"), t.webScheduleWhenDone)
  attr(node("schedule-close"), "aria-label", t.webScheduleWhenDone)
  text(node("schedule-catch-label") && node("schedule-catch-label")!.querySelector(".field-label"), t.webScheduleCatchUp)
  text(
    node("schedule-timeout-label") && node("schedule-timeout-label")!.querySelector(".field-label"),
    t.webScheduleTimeout,
  )
  text(node("schedule-model-label"), node("schedule-model")?.getAttribute("data-kind") === "codex" ? nextWord("scheduleEffortField") : t.webScheduleModel)
  text(node("schedule-permission-label"), nextWord("schedulePermissionField"))
  attr(node("schedule-permission"), "aria-label", nextWord("schedulePermissionField"))
  text(node("schedule-delete"), t.webScheduleDelete)
  text(node("schedule-cancel"), t.webCancel)
  text(node("schedule-delete-confirm-cancel"), t.webCancel)
}

/* ---- the three sheets, put in once, and their wiring ---------------------- */

let overlaysBound = false

/** Tab from the last of `items` wraps to the first, and back (`input/action-confirm.js`'s trap). */
function trap(ev: KeyboardEvent, items: (HTMLElement | null)[]): void {
  const at = items.indexOf(document.activeElement as HTMLElement)
  if (at < 0) return
  if ((!ev.shiftKey && at === items.length - 1) || (ev.shiftKey && at <= 0)) {
    ev.preventDefault()
    items[ev.shiftKey ? items.length - 1 : 0]!.focus()
  }
}

function ensureOverlays(): void {
  if (overlaysBound) return
  if (!document.getElementById("schedule-form")) {
    const root = document.getElementById("root")
    if (root) root.insertAdjacentHTML("afterend", overlaysMarkup)
    else document.body.insertAdjacentHTML("beforeend", overlaysMarkup)
  }
  if (!document.getElementById("schedule-form")) return
  overlaysBound = true

  // input/schedule.js's wiring.
  el("schedule-form").addEventListener("click", () => Schedule.closeFromBackdrop())
  el("schedule-sheet").addEventListener("input", () => Schedule.markEdited())
  el("schedule-sheet").addEventListener("click", (event) => {
    if (event.target instanceof Element && event.target.closest("button[aria-pressed], #schedule-places button")) Schedule.markEdited()
  }, true)
  el("schedule-sheet").addEventListener("click", (ev) => ev.stopPropagation())
  el("schedule-cancel").addEventListener("click", () => Schedule.close())
  el("schedule-go").addEventListener("click", () => Schedule.create())
  el("schedule-picked").addEventListener("click", () => Schedule.toggle())
  el("schedule-places").addEventListener("click", (ev) => {
    const row = (ev.target as Element).closest ? ((ev.target as Element).closest(".place") as HTMLButtonElement | null) : null
    if (!row || row.disabled) return
    Schedule.pick(row.dataset.id || "")
  })
  el("schedule-title").addEventListener("input", () => {
    el("schedule-said").textContent = ""
  })
  el("schedule-at").addEventListener("input", () => {
    el("schedule-said").textContent = ""
  })
  el("schedule-form").addEventListener("keydown", (ev) => {
    if (ev.key !== "Tab") return
    trap(ev, [el("schedule-cancel"), el("schedule-go")])
  })
  // `input/keys.js`'s answer while this sheet is open, given here because `App`'s
  // chain does not know it: Escape closes it (refused while a request is in
  // flight, by `close` itself), and no list key reaches the page behind it. ⌘
  // shortcuts are answered before the sheet check there and still go on.
  el("schedule-form").addEventListener("keydown", (ev) => {
    if (ev.metaKey || ev.ctrlKey || ev.altKey) return
    if (ev.key === "Escape") { ev.preventDefault(); Schedule.close() }
    ev.stopPropagation()
  })
  el("schedule-delete").addEventListener("click", () => Schedule.askDelete())
  el("schedule-delete-confirm").addEventListener("click", () => Schedule.closeDeleteConfirm(true))
  el("schedule-delete-confirm-sheet").addEventListener("click", (ev) => ev.stopPropagation())
  el("schedule-delete-confirm-cancel").addEventListener("click", () => Schedule.closeDeleteConfirm(true))
  el("schedule-delete-confirm-go").addEventListener("click", () => Schedule.confirmDelete())
  el("schedule-delete-confirm").addEventListener("keydown", (ev) => {
    if (ev.key !== "Tab") return
    trap(ev, [el("schedule-delete-confirm-cancel"), el("schedule-delete-confirm-go")])
  })
  document.addEventListener(
    "keydown",
    (ev) => {
      if (ev.key !== "Escape" || el("schedule-delete-confirm").hidden) return
      ev.preventDefault()
      ev.stopPropagation()
      Schedule.closeDeleteConfirm(true)
    },
    true,
  )

  // input/schedule-history.js's wiring, the sheet half.
  el("schedule-history").addEventListener("click", () => ScheduleHistory.closeFromBackdrop())
  el("schedule-history-sheet").addEventListener("click", (ev) => ev.stopPropagation())
  el("schedule-history-close").addEventListener("click", () => ScheduleHistory.close())
  el("schedule-history-edit").addEventListener("click", () => ScheduleHistory.edit())
  ;["generate", "copy", "rotate", "disable"].forEach((action) => {
    const button = document.getElementById("schedule-webhook-" + action)
    if (button) button.addEventListener("click", () => ScheduleHistory.webhookAction(action))
  })
  el("schedule-run-rows").addEventListener("click", (ev) => {
    const button = (ev.target as Element).closest
      ? ((ev.target as Element).closest(".schedule-run-button") as HTMLButtonElement | null)
      : null
    if (!button || button.disabled) return
    ScheduleHistory.pick(button.dataset.taskId, button.dataset.action)
  })
  el("schedule-history").addEventListener("keydown", (ev) => {
    if (ev.key !== "Tab") return
    const items = [el("schedule-history-close"), document.getElementById("schedule-history-run-now"), el("schedule-history-edit")]
      .concat(
        Array.from(
          el("schedule-history-sheet").querySelectorAll<HTMLElement>("#schedule-webhook button:not([hidden]):not([disabled])"),
        ),
      )
      .concat(Array.from(el("schedule-run-rows").querySelectorAll<HTMLElement>(".schedule-run-button:not([disabled])")))
      .concat(Array.from(el("schedule-history-sheet").querySelectorAll<HTMLElement>("#schedule-history-more:not([hidden])")))
      .filter((item): item is HTMLElement => !!item && !(item as HTMLButtonElement).disabled)
    const at = items.indexOf(document.activeElement as HTMLElement)
    if (at < 0 || !items.length) return
    if ((!ev.shiftKey && at === items.length - 1) || (ev.shiftKey && at === 0)) {
      ev.preventDefault()
      items[ev.shiftKey ? items.length - 1 : 0].focus()
    }
  })
  document.addEventListener(
    "keydown",
    (ev) => {
      if (ev.key !== "Escape" || el("schedule-history").hidden) return
      ev.preventDefault()
      ev.stopPropagation()
      ScheduleHistory.close()
    },
    true,
  )
}

/** The section's own two listeners: `#schedule-new`, and a row opening its runs. */
function bindSection(): () => void {
  const add = document.getElementById("schedule-new")
  const rows = document.getElementById("schedule-rows")
  if (!add || !rows) return () => {}
  const onAdd = (ev: Event) => {
    // Inside the <summary>: its click must not reach the disclosure.
    ev.stopPropagation()
    Schedule.open()
  }
  const onRowClick = (ev: Event) => {
    const target = ev.target as Element
    const row = target.closest ? (target.closest(".schedule-row[data-id]") as HTMLElement | null) : null
    if (row) ScheduleHistory.open(row.dataset.id)
  }
  const onRowKey = (ev: KeyboardEvent) => {
    if (ev.key !== "Enter" && ev.key !== " ") return
    const target = ev.target as Element
    const row = target.closest ? (target.closest(".schedule-row[data-id]") as HTMLElement | null) : null
    if (!row) return
    ev.preventDefault()
    ScheduleHistory.open(row.dataset.id)
  }
  add.addEventListener("click", onAdd)
  rows.addEventListener("click", onRowClick)
  rows.addEventListener("keydown", onRowKey)
  return () => {
    add.removeEventListener("click", onAdd)
    rows.removeEventListener("click", onRowClick)
    rows.removeEventListener("keydown", onRowKey)
  }
}

/**
 * `details#schedules`, `index.html` 292–312. Hidden until the first answer;
 * then `renderSchedules` decides. "Schedules" and the list's name are English
 * in the original's markup and nothing paints them; `#schedule-new`'s title
 * and label are `static.js`'s.
 */
export function ScheduleSection({ arrived, waitForFleet = false, onOpen, canOpen, firstRun = false }: { arrived: boolean; waitForFleet?: boolean;
  /** No Project yet, or no Session ever started: an empty schedule list is not shown. */
  firstRun?: boolean;
  onOpen?: (id: string, machineID?: string) => void;
  canOpen?: (id: string, machineID?: string) => boolean }) {
  arrivedFlag = arrived
  const openRef = useRef(onOpen)
  openRef.current = onOpen
  const canOpenRef = useRef(canOpen)
  canOpenRef.current = canOpen

  useLayoutEffect(() => {
    ensureOverlays()
    host.open = (id, machineID) => openRef.current?.(id, machineID)
    host.canOpen = (id, machineID) => canOpenRef.current?.(id, machineID) ?? !!L.byId(id)
    paintStatic()
    const unbind = bindSection()
    return () => { unbind(); host.open = () => {}; host.canOpen = (id) => !!L.byId(id) }
  }, [])

  // The section can start while the page is still booting, before the
  // selected catalog has arrived; what it drew then is drawn again in the
  // catalog's words (`Schedules.start` repaints and only reads when owed).
  const drawnIn = useRef(currentCatalogTag())
  // `static.js` again whenever the catalog has changed.
  useEffect(() => {
    paintStatic()
    const tag = currentCatalogTag()
    if (tag === drawnIn.current) return
    drawnIn.current = tag
    if (arrived && (!waitForFleet || scheduleFleet())) Schedules.start()
  })

  useEffect(() => {
    if (!arrived) return
    if (!waitForFleet || scheduleFleet()) { Schedules.start(); return }
    const stop = onScheduleFleet(() => { if (scheduleFleet()) { stop(); Schedules.start() } })
    return stop
  }, [arrived, waitForFleet])

  return (
    <details className="schedules" id="schedules" open hidden={!arrived} data-first-run={firstRun ? "" : undefined}>
      <summary>
        <span>{nextWord("schedulesHeading")}</span>
        <span className="count" id="schedules-count"></span>
        <button className="add" id="schedule-new" type="button" title={T().webScheduleNew} aria-label={T().webScheduleNew}>
          <svg viewBox="0 0 14 14" aria-hidden="true" focusable="false">
            <path d="M7 2.6v8.8M2.6 7h8.8" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round"></path>
          </svg>
        </button>
      </summary>
      <div id="schedules-state" role="status" />
      <ul className="schedule-rows" id="schedule-rows" aria-label={nextWord("schedulesListLabel")}></ul>
    </details>
  )
}

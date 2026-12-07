import { makeJSONFetch } from "@clawdline/core/refusal"
import { catalogStrings as T } from "../../catalog.ts"
import { failureSentence, unansweredSentence } from "../../lib/failure-text.ts"
import { accentTint, fillTemplate as fill } from "../../lib/format-helpers.ts"
import { machineWording } from "../../lib/machine-copy.ts"
import { drawIcon } from "../../lib/project-icon.ts"
import { LOCAL_SESSION_MACHINE } from "../../session/session-identity.ts"
import { startProjectCatalog } from "../../session/start-project-catalog.ts"
import {
  bindWorktreeLifecycle, lifecyclePlace, renderWorktreeRows,
  type LifecycleElements, type WorktreeLifecycleReply, type WorktreeSnapshot, type WorktreeSourceRow,
} from "./worktrees.ts"

type StartPlaces = Parameters<typeof startProjectCatalog>[0]
export type ProjectPlace = NonNullable<StartPlaces["places"]>[number] & {
  boardProjectId?: string
  activeItemCount?: number
  summaryCoverage?: string | { status?: string }
  activitySourcePartial?: boolean
  activityReadStatus?: string
  itemCount?: number
}
type ProjectPlaces = StartPlaces & {
  places?: ProjectPlace[]
  boardMode?: boolean
  readState?: { status?: string }
  boardUnavailable?: { code?: string }
}

export interface ProjectsAddress {
  enter(id: string): void
  leave(): boolean
}
export interface ProjectsPage {
  enter(wanted?: string): Promise<void>
  leave(): void
  escape(): void
  follow(id: string): Promise<void>
  openLifecycle(place: ProjectPlace): Promise<void>
  state: { view: "list" | "detail"; places: ProjectPlace[] | null; place: ProjectPlace | null }
}

const PROJECT_ELEMENT_IDS = [
  "projects", "projects-list-view", "projects-detail-view", "projects-title",
  "projects-count", "projects-status", "projects-rows", "projects-back",
  "project-mark", "project-name", "project-path", "project-status", "project-truncated",
  "project-delivered", "project-delivered-list", "project-delivered-none",
  "project-none", "project-groups", "project-excluded", "project-unattributed", "project-read",
  "project-worktree-lifecycle", "project-worktree-status", "project-worktree-summary",
  "project-worktree-rows", "project-worktree-refresh",
] as const
type ProjectElements = Record<typeof PROJECT_ELEMENT_IDS[number], HTMLElement> &
  LifecycleElements & { "project-mark": HTMLCanvasElement }

const jsonFetch = makeJSONFetch({
  words: { offline: machineWording(T.webOffline, "en"), requestFailed: T.webRequestFailed, notJSON: T.webNotJSON },
})

let projectReadRefusal: unknown = null
let projectReadAttempt = 0
let worktreeReadRefusal: unknown = null
let worktreeReadAttempt = 0
let latestWorktreeRows = new Map<string, WorktreeSourceRow>()
let worktreeProgressGeneration = 0

export const latestProjectReadRefusal = (): unknown => projectReadRefusal
export const latestWorktreeReadRefusal = (): unknown => worktreeReadRefusal

export function worktreeSourceRow(id: string): WorktreeSourceRow | undefined {
  return latestWorktreeRows.get(id)
}

export async function removeWorktree(project: string, worktree: string): Promise<void> {
  await jsonFetch(worktreeEndpoint(project) + "/" + encodeURIComponent(worktree), { method: "DELETE" })
}

function worktreeEndpoint(project: string) {
  return "/v1/projects/" + encodeURIComponent(project) + "/worktrees"
}

async function observeWorktrees(project: string, refresh = false): Promise<WorktreeLifecycleReply> {
  const request: RequestInit | undefined = refresh
    ? { method: "POST", headers: { "Content-Type": "application/json" }, body: "{}" } : undefined
  const answer = await jsonFetch<{ projectWorktreeLifecycle?: WorktreeSnapshot }>(
    worktreeEndpoint(project) + (refresh ? "/refresh" : ""), request,
  )
  const rows = answer.projectWorktreeLifecycle?.rows
  latestWorktreeRows = new Map(Array.isArray(rows) ? rows.flatMap(row => row?.worktreeId ? [[row.worktreeId, row]] : []) : [])
  return { ...answer, machine: LOCAL_SESSION_MACHINE }
}

async function rememberWorktreeRead(read: () => Promise<WorktreeLifecycleReply>): Promise<WorktreeLifecycleReply> {
  const attempt = ++worktreeReadAttempt
  worktreeReadRefusal = null
  try { return await read() }
  catch (error) {
    if (attempt === worktreeReadAttempt) worktreeReadRefusal = error
    throw error
  }
}

async function readProjects() {
  const attempt = ++projectReadAttempt
  projectReadRefusal = null
  try {
    const answer = await jsonFetch<ProjectPlaces>("/v1/places")
    const catalog = startProjectCatalog(answer)
    return { ...answer, places: (catalog.unavailable ? catalog.recent : catalog.projects).map(lifecyclePlace) }
  } catch (error) {
    if (attempt === projectReadAttempt) projectReadRefusal = error
    throw error
  }
}

function number(value: number | null | undefined) {
  if (value === null || value === undefined) return "—";
  return new Intl.NumberFormat().format(value);
}

function clear(node: HTMLElement) {
  while (node && node.firstChild) node.removeChild(node.firstChild);
}

function appendText(doc: Document, parent: HTMLElement, tag: keyof HTMLElementTagNameMap, value: string, className: string) {
  const node = doc.createElement(tag);
  if (className) node.className = className;
  node.textContent = value;
  parent.appendChild(node);
  return node;
}

function appendWorktreeIcon(doc: Document, parent: HTMLElement) {
  const make = typeof doc.createElementNS === "function"
    ? function (name: string) { return doc.createElementNS("http://www.w3.org/2000/svg", name); }
    : function (name: string) { return doc.createElement(name); };
  const svg = make("svg");
  svg.setAttribute("class", "project-row-worktree-icon");
  svg.setAttribute("viewBox", "0 0 16 16");
  svg.setAttribute("aria-hidden", "true");
  svg.setAttribute("focusable", "false");
  const path = make("path");
  // GitHub Octicons' `git-branch` silhouette: familiar repository vocabulary, rendered from
  // local vector data so the console does not depend on a font, CDN or GitHub at runtime.
  path.setAttribute("d", "M5.75 2.5a2.5 2.5 0 1 1-3.5 2.291v6.418a2.5 2.5 0 1 1-1.5 0V4.791A2.5 2.5 0 0 1 5.75 2.5Zm-2.5 1.5a1 1 0 1 0 0-2 1 1 0 0 0 0 2Zm0 10a1 1 0 1 0 0-2 1 1 0 0 0 0 2ZM14 13a2.5 2.5 0 1 1-3.5-2.291V8.5A1.5 1.5 0 0 0 9 7H6.75a.75.75 0 0 1 0-1.5H9A3 3 0 0 1 12 8.5v2.209A2.5 2.5 0 0 1 14 13Zm-1.5 1a1 1 0 1 0 0-2 1 1 0 0 0 0 2Z");
  svg.appendChild(path);
  parent.appendChild(svg);
}

function refusalText(error: unknown) {
  const code = (error as { code?: string } | null)?.code;
  return failureSentence(error, {
    sentence: code === "project_not_found" ? T.webProjectNotFound
      : code === "ambiguous_project" ? T.webProjectAmbiguous
      : code === "usage_analytics_busy" ? T.webProjectBusy : "",
    fallback: T.webProjectFailed
  });
}

function projectActivity(place: ProjectPlace, chinese: boolean) {
  const count = place.activeItemCount;
  if (count === undefined || !Number.isSafeInteger(count) || count < 0) return {
    text: chinese ? "進度尚未確認" : "Activity unknown", tone: "unknown"
  };
  const coverage = place.summaryCoverage;
  const complete = !place.activitySourcePartial
    && (coverage === "complete" || (typeof coverage === "object" && coverage?.status === "complete"));
  const current = place.activityReadStatus === "ready";
  const text = number(count) + (chinese ? " 項進行中" : " in progress");
  if (!current) return { text: (chinese ? "上次紀錄：" : "Last known: ") + text, tone: "unknown" };
  if (!complete) return { text: (chinese ? "部分紀錄：" : "Partial: ") + text, tone: "unknown" };
  return { text: count ? text : (chinese ? "目前無進行中項目" : "None in progress"),
    tone: count ? "active" : "idle" };
}

function renderPlaces(doc: Document, elements: ProjectElements, places: ProjectPlace[],
  open: (place: ProjectPlace) => void, openLifecycle: (place: ProjectPlace) => void) {
  const rows = elements["projects-rows"];
  clear(rows);
  elements["projects-count"].textContent = places.length ? number(places.length) : "";
  if (!places.length) {
    elements["projects-status"].textContent = T.webProjectsEmpty;
    return;
  }
  elements["projects-status"].textContent = "";
  places.forEach(function (place) {
    const item = doc.createElement("li");
    item.className = "project-row-wrap";
    const button = doc.createElement("button");
    button.type = "button";
    button.className = "project-row";
    button.dataset.placeId = place.id;
    const mark = doc.createElement("canvas");
    mark.setAttribute("aria-hidden", "true");
    mark.className = "project-row-mark" + (drawIcon(mark, place.icon, 4) ? "" : " none");
    button.appendChild(mark);
    const text = doc.createElement("span");
    text.className = "project-row-text";
    const heading = appendText(doc, text, "span", "", "project-row-heading");
    const name = appendText(doc, heading, "strong", place.label || place.path || "", "project-row-name");
    name.style.color = place.icon ? accentTint(place.icon.accent) : "";
    const activity = place.boardProjectId ? projectActivity(place,
      /^zh/i.test(doc.documentElement && doc.documentElement.lang || "")) : null;
    // Zero is visual silence, not removal of the Project or proof of complete coverage.
    // Keep its qualified accessible description below; unknown is never coerced to zero.
    if (activity && place.activeItemCount !== 0) appendText(doc, heading, "span", activity.text,
      "project-row-activity is-" + activity.tone);
    // The path is here for the one job `/v1/places` says it is for: telling two projects with
    // the same name apart. Nothing on this page is built out of it except the query below.
    appendText(doc, text, "span", place.path || "", "project-row-path");
    if (place.boardProjectId && place.itemCount !== undefined && Number.isInteger(place.itemCount) && place.itemCount >= 0) appendText(doc, text, "span", place.itemCount +
      (/^zh/i.test(doc.documentElement && doc.documentElement.lang || "") ? " 個工作項目 · 查看進度 →" : " work items · View progress →"), "project-row-path");
    button.appendChild(text);
    button.setAttribute("aria-label", fill(T.webProjectOpenLabel, { name: place.label || place.path })
      + (activity ? ", " + activity.text : ""));
    button.addEventListener("click", function () { open(place); });
    item.appendChild(button);
    if (place.boardProjectId) {
      const worktrees = doc.createElement("button");
      worktrees.type = "button";
      worktrees.className = "project-row-worktrees";
      const worktreeLabel = /^zh/i.test(doc.documentElement && doc.documentElement.lang || "")
        ? "工作樹" : "Worktrees";
      worktrees.title = worktreeLabel;
      worktrees.setAttribute("aria-label", (worktreeLabel + ": "
        + (place.label || place.path)));
      appendWorktreeIcon(doc, worktrees);
      worktrees.addEventListener("click", function () { openLifecycle(place); });
      item.appendChild(worktrees);
    }
    rows.appendChild(item);
  });
}

class ProjectsController implements ProjectsPage {
  readonly state: ProjectsPage["state"] = { view: "list", places: null, place: null }
  private readonly doc: Document
  private readonly elements: ProjectElements
  private readonly navigate: (name: string) => void
  private readonly address?: ProjectsAddress
  private readonly lifecycle: ReturnType<typeof bindWorktreeLifecycle>
  private wanted: string | null = null
  private loading = 0
  private active = false
  private catalogTimer: ReturnType<typeof setTimeout> | null = null
  private listScroll = 0

  constructor(doc: Document, navigate: (name: string) => void, address?: ProjectsAddress) {
    this.doc = doc
    this.elements = Object.fromEntries(PROJECT_ELEMENT_IDS.map(id => [id, doc.getElementById(id)])) as ProjectElements
    this.navigate = navigate
    this.address = address
    this.lifecycle = bindWorktreeLifecycle(this.elements, {
      document: doc,
      read: (place) => {
        ++worktreeProgressGeneration
        return rememberWorktreeRead(() => observeWorktrees(place.projectId || place.id))
      },
      refresh: (place) => this.refreshWithProgress(place.projectId || place.id),
    })
    this.elements["projects-back"].addEventListener("click", () => this.backToList())
    this.showView("list")
  }

  private async refreshWithProgress(project: string) {
    const generation = ++worktreeProgressGeneration
    let reading = false
    let finished = false
    // effect-exception(timer): Poll worktree progress until the explicit observation finishes, outside React.
    const timer = setInterval(async () => {
      if (reading || finished || generation !== worktreeProgressGeneration ||
          this.elements["project-worktree-lifecycle"]?.hidden) return
      reading = true
      try {
        const answer = await observeWorktrees(project)
        const snapshot = answer.projectWorktreeLifecycle
        if (finished || generation !== worktreeProgressGeneration ||
            this.elements["project-worktree-lifecycle"]?.hidden || snapshot?.schemaVersion !== 1 ||
            snapshot.project?.id !== project || snapshot.error?.code !== "observation_in_progress" ||
            !Array.isArray(snapshot.rows)) return
        const rows = this.elements["project-worktree-rows"]
        if (rows) renderWorktreeRows(rows, snapshot.rows, { document: this.doc, language: this.doc.documentElement.lang })
        const status = this.elements["project-worktree-status"]
        if (status) status.textContent = this.chinese()
          ? "正在逐一觀測工作樹…" : "Observing worktrees one by one…"
      } catch { /* The final refresh reports failures. */ }
      finally { reading = false }
    }, 1500)
    try {
      return await rememberWorktreeRead(() => observeWorktrees(project, true))
    } finally {
      finished = true
      clearInterval(timer)
    }
  }

  private chinese() { return /^zh/i.test(this.doc.documentElement?.lang || "") }

  private stopCatalogTimer() {
    if (this.catalogTimer !== null) clearTimeout(this.catalogTimer)
    this.catalogTimer = null
  }

  private laterCatalog(delay: number) {
    this.stopCatalogTimer()
    if (!this.active || this.state.view !== "list") return
    this.catalogTimer = setTimeout(() => {
      this.catalogTimer = null
      if (!this.active || this.state.view !== "list") return
      if (this.doc.hidden) this.laterCatalog(delay)
      else void this.loadPlaces(true)
    }, delay)
    this.catalogTimer?.unref?.()
  }

  private showView(view: ProjectsPage["state"]["view"]) {
    this.state.view = view
    this.elements["projects-list-view"].hidden = view !== "list"
    this.elements["projects-detail-view"].hidden = view !== "detail"
  }

  private paintPlaces(places: ProjectPlace[]) {
    this.state.places = places
    renderPlaces(this.doc, this.elements, places, (place) => this.openProject(place),
      (place) => { void this.openLifecycle(place) })
  }

  private paintCatalogStatus(data: ProjectPlaces, places: ProjectPlace[]) {
    const status = this.elements["projects-status"]
    const freshness = data.readState?.status
    const chinese = this.chinese()
    if (data.boardMode && freshness === "ready") this.laterCatalog(15000)
    if (freshness === "loading" || freshness === "stale" || freshness === "error") {
      status.textContent = freshness === "loading"
        ? (chinese ? "正在背景準備專案目錄…" : "Preparing the project directory in the background…")
        : freshness === "error" && !places.length
          ? (chinese ? "專案目錄暫時無法取得，稍後自動重試。" : "The project directory is temporarily unavailable; retrying shortly.")
          : (chinese ? "顯示上次可用的專案目錄，背景正在更新。" : "Showing the last available directory while it updates.")
      this.laterCatalog(freshness === "loading" ? 2000 : 15000)
    }
    if (data.boardUnavailable) {
      status.textContent = (chinese
        ? "看板暫時無法讀取，目前顯示一般專案。設定未變更。"
        : "Board unavailable; showing standard Projects. Your setting has not changed.")
        + " (" + data.boardUnavailable.code + ")"
    }
    const partial = unansweredSentence(data)
    if (partial) status.textContent = status.textContent ? status.textContent + " " + partial : partial
  }

  private failedCatalog(error: unknown, background: boolean) {
    const reason = error as { status?: number; code?: string }
    const places = this.state.places
    const status = this.elements["projects-status"]
    if (background && places?.length && reason.status !== 401 && reason.status !== 403 &&
        !/unauthorized|forbidden|permission/.test(reason.code || "")) {
      this.paintPlaces(places.map(place => ({ ...place, activityReadStatus: "stale" })))
      status.textContent = (this.chinese() ? "更新失敗，目前保留上次的專案目錄。"
        : "Update failed; showing the last available project directory. ") + refusalText(error)
      this.laterCatalog(15000)
      return
    }
    clear(this.elements["projects-rows"])
    this.elements["projects-count"].textContent = ""
    status.textContent = refusalText(error)
  }

  private async loadPlaces(background = false) {
    this.stopCatalogTimer()
    if (!background) {
      clear(this.elements["projects-rows"])
      this.elements["projects-count"].textContent = ""
      this.state.places = null
    }
    const ticket = ++this.loading
    this.elements["projects-status"].textContent = T.webProjectsLoading
    try {
      const data = await readProjects()
      if (ticket !== this.loading) return
      this.paintPlaces(data.places)
      this.paintCatalogStatus(data, data.places)
    } catch (error) {
      if (ticket === this.loading) this.failedCatalog(error, background)
    }
  }

  private drawProject(place: ProjectPlace) {
    const elements = this.elements
    elements["project-name"].textContent = place.label || place.path || ""
    elements["project-path"].textContent = place.path || ""
    const mark = elements["project-mark"]
    mark.className = "project-mark" + (drawIcon(mark, place.icon, 5) ? "" : " none")
    clear(elements["project-delivered-list"])
    clear(elements["project-groups"])
    for (const id of ["project-delivered", "project-delivered-none", "project-none",
      "project-excluded", "project-unattributed", "project-truncated"] as const) {
      elements[id].hidden = true
    }
    elements["project-read"].textContent = ""
  }

  private openProject(place: ProjectPlace) {
    this.lifecycle.leave()
    this.state.place = place
    this.showView("detail")
    this.drawProject(place)
    this.elements["project-status"].textContent = T.webProjectsUnavailable
  }

  openLifecycle(place: ProjectPlace, fromAddress = false) {
    this.stopCatalogTimer()
    const scroller = this.elements.projects
    if (this.state.view === "list" && scroller) this.listScroll = scroller.scrollTop
    this.state.place = place
    this.wanted = null
    this.showView("detail")
    if (scroller) scroller.scrollTop = 0
    if (!fromAddress) this.address?.enter(place.id)
    this.drawProject(place)
    this.elements["project-status"].textContent = ""
    return this.lifecycle.enter(place)
  }

  private async openNamed(id: string) {
    const place = this.state.places?.find(candidate => candidate.id === id)
    if (!place) { this.wanted = id; return }
    if (this.state.view === "detail" && this.state.place?.id === id) return
    await this.openLifecycle(place, true)
  }

  async follow(id: string) {
    if (!id) {
      this.wanted = null
      if (this.state.view === "detail") this.closeDetail()
      return
    }
    await this.openNamed(id)
  }

  async enter(wanted?: string) {
    this.active = true
    this.lifecycle.leave()
    this.showView("list")
    this.state.place = null
    this.wanted = wanted || null
    await this.loadPlaces()
    if (this.active && this.wanted) await this.openNamed(this.wanted)
  }

  leave() {
    this.active = false
    ++this.loading
    this.stopCatalogTimer()
    this.lifecycle.leave()
  }

  private backToList() {
    if (!this.address?.leave()) this.closeDetail()
  }

  private closeDetail() {
    this.lifecycle.leave()
    this.showView("list")
    this.state.place = null
    if (this.elements.projects) this.elements.projects.scrollTop = this.listScroll
    this.elements["projects-title"]?.focus?.({ preventScroll: true })
  }

  escape() {
    if (this.state.view === "detail") this.backToList()
    else this.navigate("sessions")
  }
}

export function bindProjects(doc: Document, navigate: (name: string) => void, address?: ProjectsAddress): ProjectsPage {
  return new ProjectsController(doc, navigate, address)
}

import { catalogWord, catalogWordLanguage } from "../../catalog.ts"
import type { WorktreeCounts, WorktreeRow } from "@clawdline/contract"
import { failureSentence } from "../../lib/failure-text.ts"
import { loadingSkeletonHTML } from "../../loading-skeleton.js"

type Observation = { state?: string; observedAt?: string | null } | null
type SessionLocator = { machine: string; session: string }

export interface WorktreeSourceRow extends Partial<Pick<WorktreeRow,
  "worktreeId" | "path" | "branch" | "target" | "head" | "active">> {
  classifications?: string[]
  status?: Partial<WorktreeRow["status"]> | null
  owner?: Partial<WorktreeRow["owner"]> | null
  context?: Partial<Omit<WorktreeRow["context"], "originSession">> & {
    originSession?: Partial<WorktreeRow["context"]["originSession"]> | null
  } | null
  cleanup?: {
    eligible?: boolean
    blockers?: Array<{ code?: string } | null>
    nextOwner?: string | null
  } | null
  storage?: Partial<WorktreeRow["storage"]> | null
  localObservation?: Observation
  canonicalTargetObservation?: Observation
}

export interface WorktreeSnapshot {
  schemaVersion?: number
  project?: { id?: string }
  error?: { code?: string } | null
  rows?: WorktreeSourceRow[]
  complete?: boolean
  truncated?: boolean
  observedAt?: string | null
  counts?: Partial<WorktreeCounts>
}

export interface WorktreeLifecycleReply {
  machine: string
  projectWorktreeLifecycle?: WorktreeSnapshot
}

type LifecyclePlace = { id: string; boardProjectId?: string; projectId?: string }
type WorktreeRendering = {
  document?: Document
  language?: string
  machine?: string
  onOwner?: (locator: SessionLocator) => void
}
type LifecycleEnvironment = {
  document?: Document
  read?: (place: LifecyclePlace) => Promise<WorktreeLifecycleReply>
  refresh?: (place: LifecyclePlace) => Promise<WorktreeLifecycleReply>
  openOwner?: (locator: SessionLocator, place: LifecyclePlace | null) => void
}
export type LifecycleElements = {
  "project-worktree-lifecycle": HTMLElement
  "project-worktree-status": HTMLElement
  "project-worktree-summary": HTMLElement
  "project-worktree-rows": HTMLElement
  "project-worktree-refresh": HTMLButtonElement
}

export function lifecyclePlace<T extends { projectId?: string }>(place: T): T & { boardProjectId?: string } {
  return place.projectId ? { ...place, boardProjectId: place.projectId } : place
}

const CLASSES = new Set([
  "active_in_use", "landed_identical_residue", "genuinely_unlanded",
  "mixed_conflicted", "task_owned_temporary", "prunable_stale_metadata",
  "unknown_incomplete_evidence"
]);
const CONVERSATION = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;
const WORKTREE_ID = /^wt-[0-9a-f]{24}$/i;

function zh(language: string) { return /^zh/i.test(language || ""); }
function words(language: string, en: string, chinese: string) { return zh(language) ? chinese : en; }
function clear(node: HTMLElement | null) { while (node && node.firstChild) node.removeChild(node.firstChild); }
function node<K extends keyof HTMLElementTagNameMap>(doc: Document, parent: HTMLElement, tag: K, text: string | null, className: string) {
  const value = doc.createElement(tag);
  if (className) value.className = className;
  if (text !== null && text !== undefined) value.textContent = text;
  parent.appendChild(value);
  return value;
}
function count(value: number | null | undefined, complete = true) {
  return complete && value != null && Number.isSafeInteger(value) && value >= 0
    ? new Intl.NumberFormat().format(value) : "—";
}
function narrative(value: unknown, limit: number) {
  if (typeof value !== "string") return null;
  const compact = value.trim().replace(/\s+/g, " ");
  if (!compact) return null;
  return compact.length <= limit ? compact : compact.slice(0, limit - 1) + "…";
}
function bytes(value: number | null | undefined, complete: boolean, language: string) {
  if (!complete || value == null || !Number.isSafeInteger(value) || value < 0) {
    return words(language, "not observed", "尚未觀測");
  }
  if (value === 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const unit = Math.min(Math.floor(Math.log(value) / Math.log(1024)), units.length - 1);
  const amount = value / (1024 ** unit);
  return new Intl.NumberFormat(language || undefined, {
    maximumFractionDigits: amount >= 10 || unit === 0 ? 0 : 1
  }).format(amount) + " " + units[unit];
}
function date(value: string | null | undefined, language: string) {
  if (!value) return words(language, "not observed", "尚未觀測");
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return words(language, "invalid time", "時間格式無效");
  return parsed.toLocaleString(language || undefined);
}
function observation(value: Observation | undefined, language: string) {
  const state = value?.state && ["current", "stale", "unknown", "failed"].includes(value.state)
    ? value.state : "unknown";
  const labels: Record<string, string> = {
    current: words(language, "current", "最新"),
    stale: words(language, "stale", "已過期"),
    unknown: words(language, "unknown", "未知"),
    failed: words(language, "failed", "讀取失敗")
  };
  return { state, text: labels[state] + " · " + date(value && value.observedAt, language) };
}
function classWords(value: string, language: string) {
  const labels: Record<string, [string, string]> = {
    active_in_use: ["In use", "使用中"],
    landed_identical_residue: ["Landed; identical residue", "已落地、內容相同的殘留工作樹"],
    genuinely_unlanded: ["Unlanded work", "尚未落地的工作"],
    mixed_conflicted: ["Mixed or conflicted", "內容混合或衝突"],
    task_owned_temporary: ["Task-owned temporary", "任務擁有的暫存工作樹"],
    prunable_stale_metadata: ["Stale metadata", "可修剪的過期 metadata"],
    unknown_incomplete_evidence: ["Evidence incomplete", "證據不完整"]
  };
  const pair = labels[value] || labels.unknown_incomplete_evidence;
  return words(language, pair[0], pair[1]);
}

export function worktreeRowPresentation(row: WorktreeSourceRow | null, environment: WorktreeRendering = {}) {
  row = row && typeof row === "object" ? row : {};
  const language = environment.language || "en";
  const known = Array.isArray(row.classifications)
    ? row.classifications.filter(value => CLASSES.has(value)) : [];
  const unknownClass = !Array.isArray(row.classifications)
    || row.classifications.some(value => !CLASSES.has(value));
  const classes = [...new Set(known)];
  if (row.active === true && !classes.includes("active_in_use")) classes.push("active_in_use");
  const statusComplete = row.status?.complete === true;
  const local = observation(row.localObservation, language);
  const canonical = observation(row.canonicalTargetObservation, language);
  if ((unknownClass || classes.length === 0 || !statusComplete
    || local.state === "unknown" || local.state === "failed"
    || canonical.state === "unknown" || canonical.state === "failed")
    && !classes.includes("unknown_incomplete_evidence")) {
    classes.push("unknown_incomplete_evidence");
  }
  const owner = row.owner && typeof row.owner === "object" ? row.owner : null;
  const title = owner && typeof owner.title === "string" && owner.title.trim()
    ? owner.title.trim() : words(language, "Owner not identified", "尚未確認負責者");
  const machine = typeof environment.machine === "string" && environment.machine
    ? environment.machine : null;
  const session = owner && typeof owner.sessionId === "string"
    && CONVERSATION.test(owner.sessionId) ? owner.sessionId.toLowerCase() : null;
  const actionable = classes.some(value => ["active_in_use", "genuinely_unlanded",
    "mixed_conflicted"].includes(value));
  const group = actionable ? "needs" : classes.includes("unknown_incomplete_evidence")
    ? "unknown" : "after";
  const context = row.context && typeof row.context === "object" ? row.context : {};
  const origin = context.originSession && typeof context.originSession === "object"
    ? context.originSession : {};
  const originSession = typeof origin.sessionId === "string" && CONVERSATION.test(origin.sessionId)
    ? origin.sessionId.toLowerCase() : null;
  const storage = row.storage && typeof row.storage === "object" ? row.storage : {};
  const blockers = row.cleanup?.blockers;
  return {
    id: typeof row.worktreeId === "string" ? row.worktreeId : "",
    path: typeof row.path === "string" ? row.path : "",
    branch: typeof row.branch === "string" && row.branch ? row.branch
      : words(language, "No branch", "沒有分支"),
    target: typeof row.target === "string" && row.target ? row.target
      : words(language, "Target unknown", "目標未知"),
    head: typeof row.head === "string" ? row.head : null,
    owner: title,
    ownerLocator: machine && session ? { machine, session } : null,
    active: typeof row.active === "boolean" ? row.active : null,
    purpose: narrative(context.purpose, 240)
      || words(language, "Purpose not recorded", "尚未記錄用途"),
    note: narrative(context.note, 600),
    currentStatus: narrative(context.currentStatus, 300),
    taskState: narrative(context.state, 80) || words(language, "unknown", "未知"),
    createdAt: context.createdAt || null,
    startedAt: context.startedAt || null,
    finishedAt: context.finishedAt || null,
    origin: {
      title: narrative(origin.title, 120)
        || words(language, "Origin Session not identified", "尚未確認原始 Session"),
      locator: machine && originSession ? { machine, session: originSession } : null
    },
    storage: bytes(storage.bytes, storage.complete === true, language),
    storageComplete: storage.complete === true,
    storageError: storage.error && storage.error.code || null,
    counts: {
      staged: count(row.status && row.status.staged, statusComplete),
      modified: count(row.status && row.status.modified, statusComplete),
      untracked: count(row.status && row.status.untracked, statusComplete)
    },
    classifications: classes,
    labels: classes.map(value => classWords(value, language)),
    local, canonical, group,
    cleanupEligible: !!(row.cleanup && row.cleanup.eligible === true),
    blockers: Array.isArray(blockers)
      ? blockers.map(value => value && value.code).filter(Boolean)
      : [],
    nextOwner: row.cleanup && typeof row.cleanup.nextOwner === "string"
      ? row.cleanup.nextOwner : null,
    canClean: false
  };
}

function fact(doc: Document, parent: HTMLElement, key: string, value: string) {
  const line = node(doc, parent, "div", null, "worktree-fact");
  node(doc, line, "span", key, "worktree-fact-key");
  node(doc, line, "span", value, "worktree-fact-value");
}

function renderCard(doc: Document, parent: HTMLElement, view: ReturnType<typeof worktreeRowPresentation>, environment: WorktreeRendering) {
  const language = environment.language || "en";
  const card = node(doc, parent, "article", null, "worktree-card is-" + view.group);
  card.dataset.worktreeId = view.id;
  const head = node(doc, card, "div", null, "worktree-card-head");
  const identity = node(doc, head, "div", null, "worktree-identity");
  node(doc, identity, "strong", view.branch, "worktree-branch");
  node(doc, identity, "span", view.path || view.id, "worktree-path");
  const { ownerLocator } = view;
  if (ownerLocator && typeof environment.onOwner === "function") {
    const owner = node(doc, head, "button", view.owner, "worktree-owner-link");
    owner.type = "button";
    owner.addEventListener("click", () => environment.onOwner?.(ownerLocator));
  } else node(doc, head, "span", view.owner, "worktree-owner");
  const story = node(doc, card, "div", null, "worktree-story");
  node(doc, story, "p", view.purpose, "worktree-purpose");
  if (view.note) node(doc, story, "p", view.note, "worktree-note");
  if (view.currentStatus) node(doc, story, "p",
    words(language, "Now: ", "目前：") + view.currentStatus, "worktree-current-status");
  const tags = node(doc, card, "div", null, "worktree-tags");
  view.labels.forEach(label => node(doc, tags, "span", label, "worktree-tag"));
  const counts = node(doc, card, "div", null, "worktree-counts");
  fact(doc, counts, words(language, "Staged", "已暫存"), view.counts.staged);
  fact(doc, counts, words(language, "Modified", "已修改"), view.counts.modified);
  fact(doc, counts, words(language, "Untracked", "未追蹤"), view.counts.untracked);
  fact(doc, counts, words(language, "Disk used", "磁碟占用"), view.storage);
  const lifecycle = node(doc, card, "div", null, "worktree-lifecycle-facts");
  fact(doc, lifecycle, words(language, "Created", "建立時間"), date(view.createdAt, language));
  fact(doc, lifecycle, words(language, "Development started", "開始開發"), date(view.startedAt, language));
  fact(doc, lifecycle, words(language, "Development ended", "結束開發"), date(view.finishedAt, language));
  fact(doc, lifecycle, words(language, "Task state", "任務狀態"), view.taskState);
  const originLine = node(doc, lifecycle, "div", null, "worktree-fact");
  node(doc, originLine, "span", words(language, "Origin Session", "原始 Session"), "worktree-fact-key");
  const { locator } = view.origin;
  if (locator && typeof environment.onOwner === "function") {
    const origin = node(doc, originLine, "button", view.origin.title, "worktree-origin-link");
    origin.type = "button";
    origin.addEventListener("click", () => environment.onOwner?.(locator));
  } else node(doc, originLine, "span", view.origin.title, "worktree-fact-value");
  const observations = node(doc, card, "div", null, "worktree-observations");
  fact(doc, observations, words(language, "Local observation", "本機觀測"), view.local.text);
  fact(doc, observations, words(language, "Canonical target", "正式目標"), view.canonical.text);
  fact(doc, observations, words(language, "Target", "目標分支"), view.target);
  if (!view.storageComplete && view.storageError) fact(doc, observations,
    words(language, "Storage observation", "磁碟觀測"), view.storageError);
  const assessment = node(doc, card, "p", null, "worktree-cleanup-assessment");
  if (view.blockers.length) assessment.textContent = view.blockers.join(" · ");
  else {
    const key = view.cleanupEligible ? "cleanupEligible" : "cleanupUnavailable";
    assessment.textContent = catalogWord("worktree", key);
    if (catalogWordLanguage("worktree", key) === "en") assessment.lang = "en";
  }
  if (view.nextOwner) node(doc, card, "p",
    words(language, "Next owner: ", "下一位負責者：") + view.nextOwner,
    "worktree-next-owner");
  return card;
}

export function renderWorktreeRows(container: HTMLElement, rows: WorktreeSourceRow[], environment: WorktreeRendering = {}) {
  clear(container);
  const doc = environment.document || document;
  const language = environment.language || (doc.documentElement && doc.documentElement.lang) || "en";
  const groups = [
    ["needs", words(language, "Needs attention", "需要處理")],
    ["after", words(language, "After delivery", "交付之後")],
    ["unknown", words(language, "Evidence incomplete", "證據不完整")]
  ];
  const projected = (Array.isArray(rows) ? rows : []).map(row => worktreeRowPresentation(row, { ...environment, language }));
  groups.forEach(([group, title]) => {
    const selected = projected.filter(value => value.group === group);
    if (!selected.length) return;
    const section = node(doc, container, "section", null, "worktree-group is-" + group);
    const heading = node(doc, section, "h3", title, "worktree-group-title");
    heading.dataset.count = String(selected.length);
    const list = node(doc, section, "div", null, "worktree-list");
    selected.forEach(value => renderCard(doc, list, value, { ...environment, language }));
  });
}

/** A lifecycle refusal said by its code (`core/failure-text.js`); the Mac's English never shows. */
function refusal(error: unknown, language: string) {
  const failure = error as { code?: string; status?: number } | null;
  const code = failure?.code;
  return failureSentence(error, {
    sentence: code === "worktree_lifecycle_busy"
      ? words(language, "Refresh is busy; try again shortly.", "重新觀測忙碌中，請稍後再試。")
      : code === "not_observed"
        ? words(language, "Active inventory was not observed.", "尚未觀測到使用中的工作樹清單。")
        : "",
    fallback: words(language, "Worktree status could not be read.", "無法讀取工作樹狀態。")
  }) + (failure?.status ? " · " + failure.status : "");
}

export function bindWorktreeLifecycle(elements: LifecycleElements, environment: LifecycleEnvironment = {}) {
  const doc = environment.document || document;
  const language = () => (doc.documentElement && doc.documentElement.lang) || "en";
  const state = { place: null as LifecyclePlace | null, answer: null as WorktreeLifecycleReply | null, loading: 0, active: false,
    autoRefreshAttempted: false };

  function needsFirstObservation(answer: WorktreeLifecycleReply | null) {
    const snapshot = answer && answer.projectWorktreeLifecycle;
    return !!(snapshot && snapshot.complete !== true && snapshot.error
      && snapshot.error.code === "not_observed");
  }

  function draw(answer: WorktreeLifecycleReply, note: string | null) {
    const snapshot = answer && answer.projectWorktreeLifecycle;
    if (!snapshot || snapshot.schemaVersion !== 1 || !Array.isArray(snapshot.rows)
      || typeof answer.machine !== "string" || !answer.machine) {
      throw Object.assign(new Error("Unsupported worktree snapshot"), {
        code: "worktree_schema_unsupported"
      });
    }
    const requestedProject = state.place && (state.place.boardProjectId || state.place.id);
    if (!snapshot.project || snapshot.project.id !== requestedProject) {
      throw Object.assign(new Error("Worktree snapshot belongs to another Project"), {
        code: "worktree_project_mismatch"
      });
    }
    const rowIDs = new Set();
    if (snapshot.rows.some(row => !row || typeof row !== "object"
      || typeof row.worktreeId !== "string" || !WORKTREE_ID.test(row.worktreeId)
      || rowIDs.has(row.worktreeId)
      || !rowIDs.add(row.worktreeId))) {
      throw Object.assign(new Error("Worktree snapshot has an invalid row identity"), {
        code: "worktree_row_identity_invalid"
      });
    }
    state.answer = answer;
    const complete = snapshot.complete === true;
    const counts = snapshot.counts || {};
    elements["project-worktree-summary"].textContent = [
      count(counts.rows) + " " + words(language(), "worktrees", "個工作樹"),
      count(counts.active) + " " + words(language(), "active", "使用中"),
      count(counts.staged) + " " + words(language(), "staged", "已暫存"),
      count(counts.modified) + " " + words(language(), "modified", "已修改"),
      count(counts.untracked) + " " + words(language(), "untracked", "未追蹤"),
      count(counts.unknown) + " " + words(language(), "unknown", "未知")
    ].join(" · ");
    renderWorktreeRows(elements["project-worktree-rows"], snapshot.rows, {
      document: doc, language: language(), machine: answer.machine,
      onOwner: locator => environment.openOwner && environment.openOwner(locator, state.place)
    });
    const priorCondition = !complete || snapshot.error
      ? refusal(snapshot.error, language()) : null;
    if (note) elements["project-worktree-status"].textContent = note
      + (priorCondition ? " " + words(language(), "Previous observation: ", "上一次觀測：")
        + priorCondition : "");
    else if (priorCondition) elements["project-worktree-status"].textContent = priorCondition;
    else if (!snapshot.rows.length) elements["project-worktree-status"].textContent = words(language(),
      "Observation complete; no worktrees were found.", "觀測完成；沒有找到工作樹。");
    else elements["project-worktree-status"].textContent = words(language(),
      "Last observed: ", "最近觀測：") + date(snapshot.observedAt, language());
    elements["project-worktree-lifecycle"].dataset.complete = complete ? "true" : "false";
    elements["project-worktree-lifecycle"].dataset.truncated = snapshot.truncated === true ? "true" : "false";
  }

  async function load(refreshing: boolean) {
    if (!state.active || !state.place) return;
    const read = refreshing ? environment.refresh : environment.read;
    if (typeof read !== "function") {
      elements["project-worktree-status"].textContent = words(language(),
        "Worktree lifecycle is unavailable on this connection.",
        "這個連線無法讀取工作樹生命週期。");
      return;
    }
    const ticket = ++state.loading;
    if (!state.answer) elements["project-worktree-rows"].innerHTML =
      loadingSkeletonHTML(words(language(), "Reading the last worktree observation…", "正在讀取最近一次工作樹觀測…"), "SK-17", "cards");
    elements["project-worktree-refresh"].disabled = true;
    elements["project-worktree-status"].textContent = refreshing
      ? catalogWord("worktree", "refreshing")
      : words(language(), "Reading the last worktree observation…", "正在讀取最近一次工作樹觀測…");
    try {
      const answer = await read(state.place);
      if (!state.active || ticket !== state.loading) return;
      draw(answer, refreshing ? words(language(),
        "Observation refreshed. This browser remains read-only.",
        "觀測已更新；瀏覽器仍為唯讀。") : null);
    } catch (error) {
      if (!state.active || ticket !== state.loading) return;
      if (state.answer) {
        draw(state.answer, words(language(), "Showing the previous observation. ",
          "保留上一次觀測。") + refusal(error, language()));
      } else {
        clear(elements["project-worktree-rows"]);
        elements["project-worktree-summary"].textContent = "";
        elements["project-worktree-status"].textContent = refusal(error, language());
      }
    } finally {
      if (state.active && ticket === state.loading)
        elements["project-worktree-refresh"].disabled = false;
    }
  }

  async function enter(place: LifecyclePlace) {
    state.active = true; state.place = place; state.answer = null;
    state.autoRefreshAttempted = false;
    elements["project-worktree-lifecycle"].hidden = false;
    clear(elements["project-worktree-rows"]);
    elements["project-worktree-summary"].textContent = "";
    const initialTicket = state.loading + 1;
    await load(false);
    // A cached `not_observed` result means the backend has not looked yet, not that the
    // repository has no worktrees. Perform one bounded observation on first entry so the
    // person does not land on an apparently empty page. This deliberately does not retry:
    // typed refusal stays visible and the explicit Refresh button remains the next action.
    if (!state.active || state.place !== place || state.loading !== initialTicket
      || state.autoRefreshAttempted || !needsFirstObservation(state.answer)
      || typeof environment.refresh !== "function") return;
    state.autoRefreshAttempted = true;
    return load(true);
  }
  function leave() {
    state.active = false; state.place = null; state.answer = null; ++state.loading;
    elements["project-worktree-lifecycle"].hidden = true;
    elements["project-worktree-refresh"].disabled = false;
  }
  function refresh() { return load(true); }
  elements["project-worktree-refresh"].addEventListener("click", refresh);
  return { enter, leave, refresh, state };
}

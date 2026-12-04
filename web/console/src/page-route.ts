/** One fragment field, decoded without letting one malformed address break routing. */
function valueInHash(hash: string, name: string): string | null {
  const escaped = name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")
  const found = new RegExp(`(?:^|[#&])${escaped}=([^&]*)`).exec(String(hash || ""))
  if (!found || !found[1]) return null
  try {
    return decodeURIComponent(found[1])
  } catch {
    return found[1]
  }
}

/** `pageInHash` (`core/pages.js`): the page a fragment names, or null when it names none. */
function pageInHash(hash: string): string | null {
  return valueInHash(hash, "page")
}

export interface WorkRoute {
  project: string
  fromProjects: boolean
}

export interface WorkRouteProject {
  id: string
  path: string
}

/** The durable scope carried by a work-page address. */
export function workRouteFromHash(hash: string): WorkRoute {
  if (pageInHash(hash) !== "work") return { project: "", fromProjects: false }
  return {
    project: valueInHash(hash, "project")?.trim() ?? "",
    fromProjects: valueInHash(hash, "from") === "projects",
  }
}

/** A bookmarkable work-page address, including the page that should receive Back. */
export function workPageHash(project = "", from?: "projects"): string {
  let hash = "#page=work"
  if (project.trim()) hash += "&project=" + encodeURIComponent(project.trim())
  if (from === "projects") hash += "&from=projects"
  return hash
}

/** Resolve the Project path carried by a Project-page link to the Board's durable id. */
export function workProjectID(routeProject: string, projects: readonly WorkRouteProject[]): string {
  const wanted = routeProject.trim()
  if (!wanted) return ""
  return projects.find((project) => project.id === wanted || project.path === wanted)?.id ?? ""
}

/** Who may reach a page by any route — sidebar, fragment or link. The reach page belongs to the
 *  administrator section, so a typed `#page=transparency` is no way in for anyone else. */
export function pageAdmitted(
  name: string,
  { knows, peerAccess, operationsAccess, localOwner = false }: { knows: (name: string) => boolean; peerAccess: boolean; operationsAccess: boolean; localOwner?: boolean },
): boolean {
  // Bots is admitted only by its enabled Session entry and owns nested history there.
  if (name === "project-assistants") return false
  if (name === "peer-access") return peerAccess
  if (name === "transparency") return operationsAccess && knows(name)
  if (name === "refusal-stats" || name === "slow-requests") return (operationsAccess || localOwner) && knows(name)
  return knows(name)
}

/** An absent or retired page address (including Dashboard and Board) lands on Sessions. */
export function pageFromHash<Page extends string>(
  hash: string,
  knows: (name: string) => name is Page,
): Page | "sessions" {
  const wanted = pageInHash(hash)
  return wanted && knows(wanted) ? wanted : "sessions"
}

/**
 * The Session list's terminal mode, and the terminal open beside it.
 *
 * `#page=sessions&mode=terminal` is the list; `&project=<id>&terminal=<id>`
 * names the terminal in the second column (a whole screen on a phone). The
 * retired terminal page's addresses (`#page=terminal&project=…&terminal=…`)
 * still arrive from bookmarks and old links; they read as this mode, so a
 * terminal they name opens beside the list instead of on a page of its own.
 */
export function sessionsTerminalMode(hash: string): boolean {
  const page = pageInHash(hash)
  return (page === "sessions" && valueInHash(hash, "mode") === "terminal") || page === "terminal"
}

export interface TerminalRoute {
  project: string
  terminal: string
}

/** The terminal a terminal-mode address opens beside the list; empty when it names none. */
export function sessionsTerminalRoute(hash: string): TerminalRoute {
  if (!sessionsTerminalMode(hash)) return { project: "", terminal: "" }
  const project = valueInHash(hash, "project")?.trim() ?? ""
  const terminal = valueInHash(hash, "terminal")?.trim() ?? ""
  return project && terminal ? { project, terminal } : { project: "", terminal: "" }
}

export function sessionsPageHash(terminal = false, open?: TerminalRoute): string {
  if (!terminal) return "#page=sessions"
  let hash = "#page=sessions&mode=terminal"
  if (open?.project.trim() && open.terminal.trim()) {
    hash += "&project=" + encodeURIComponent(open.project.trim()) + "&terminal=" + encodeURIComponent(open.terminal.trim())
  }
  return hash
}

/** Bots can keep the roster, a group, and its member chat above the Session origin. */
export function assistantHistoryBackSteps(state: unknown, expectedView: string): number {
  if (!expectedView || !state || typeof state !== "object" || !("paView" in state) || state.paView !== expectedView) return 0
  if ("paDepth" in state && typeof state.paDepth === "number" && Number.isSafeInteger(state.paDepth) && state.paDepth > 0) return state.paDepth
  return "paBot" in state && state.paBot ? 2 : 1
}

/** A work result is routed by its source, never by a terminal or the currently selected machine. */
export function assistantWorkTarget(work: {fence:{key:{machine_id:string};project:{machine_id:string;project_id:string}};board_item_id:string;task_id:string}) {
  if (!work.fence.key.machine_id || work.fence.project.machine_id !== work.fence.key.machine_id) return null
  const kind = work.board_item_id ? "board" : work.task_id ? "task" : null
  return kind ? {kind,machineID:work.fence.key.machine_id,projectID:work.fence.project.project_id,
    id:work.board_item_id || work.task_id} : null
}

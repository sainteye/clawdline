import type * as W from "@clawdline/contract"
import {authorized,errorCode,errorField,failure,projectChoices,type SourceClient} from "./client.ts"

// Registry capacity (places.registered) plus the daemon's recent-place window.
const projectCatalogLimit = 512 + 40

export interface ProjectCatalogOptions {
  /** Include recent unregistered directories (used by the create-Bot picker; the roster only needs registered Projects). */
  includeKnown?: boolean
}

async function readProjectCatalog(source: SourceClient, current: () => readonly SourceClient[], signal: AbortSignal, options: ProjectCatalogOptions = {}) {
  const includeKnown = options.includeKnown !== false
  const items = new Map<string, W.ProjectAssistantProjectOption>()
  const cursors = new Set<string>()
  let cursor = "", snapshot: W.ProjectAssistantProjectsResponse | undefined
  do {
    const request: W.ProjectAssistantProjectsRequest = includeKnown
      ? { machine_id: source.machineID, cursor, page_size: 100, include_known: true }
      : { machine_id: source.machineID, cursor, page_size: 100 }
    const page = await authorized(source, current, async s => projectChoices(await source.projects(request, s), request), signal)
    if (snapshot && (page.revision !== snapshot.revision || page.personal_workspace !== snapshot.personal_workspace ||
      JSON.stringify(page.agents) !== JSON.stringify(snapshot.agents))) throw failure("pa_cursor_expired")
    snapshot = page
    for (const item of page.items) {
      if (items.has(item.target.project_id)) throw failure("pa_invalid")
      items.set(item.target.project_id, item)
    }
    cursor = page.next_cursor
    if (items.size > projectCatalogLimit || (cursor && items.size === projectCatalogLimit)) throw failure("pa_capacity_full")
    if (cursors.has(cursor)) throw failure("pa_invalid")
    cursors.add(cursor)
  } while (cursor)
  return { ...snapshot, items }
}

export async function projectCatalog(source: SourceClient, current: () => readonly SourceClient[], signal: AbortSignal, options: ProjectCatalogOptions = {}) {
  try {
    return await readProjectCatalog(source, current, signal, options)
  } catch (error) {
    // A changed registry invalidates the whole snapshot, including page one.
    if (errorCode(error) !== "pa_cursor_expired" && errorField(error) !== "project_registry_changed") throw error
    return readProjectCatalog(source, current, signal, options)
  }
}

export type ProjectCatalogEntry = {revision:string;items:ReadonlyMap<string,W.ProjectAssistantProjectOption>}
export type ProjectCatalogCache = Map<string,ProjectCatalogEntry>

/** Stable signature of the non-personal summary labels present in the current roster rows. */
export function summaryProjectLabelsKey(items: readonly W.ProjectAssistantBotSummary[]): string {
  const entries: string[] = []
  const seen = new Set<string>()
  for (const item of items) {
    const scope = item.bot.project
    if (scope.kind === "personal" || !scope.project_id || !item.project_label) continue
    const key = JSON.stringify([item.bot.key.machine_id, scope.project_id, item.project_label])
    if (!seen.has(key)) {seen.add(key); entries.push(key)}
  }
  entries.sort()
  return entries.join("|")
}

/**
 * Resolves Project display labels and icons with precedence:
 * 1. Fresh catalog read from the current session cycle (authoritative latest name + icon).
 * 2. Roster summary `project_label` (newer than a cross-open cached catalog after a rename).
 * 3. Cross-open cached catalog entry (keeps icons and immediate names for older daemons).
 */
export function resolveProjectCatalogDisplay(
  sources: readonly SourceClient[],
  projectCatalogs: ReadonlyMap<string, ProjectCatalogEntry>,
  items: readonly W.ProjectAssistantBotSummary[] = [],
  freshMachines?: ReadonlySet<string>,
) {
  const projectNames = new Map<string, string>(), projectIcons = new Map<string, W.Icon>()
  for (const source of sources) {
    const catalog = projectCatalogs.get(source.machineID)
    if (!catalog) continue
    const fresh = !freshMachines || freshMachines.has(source.machineID)
    for (const [id, project] of catalog.items) {
      const key = JSON.stringify([source.machineID, id])
      if (fresh) projectNames.set(key, project.label)
      if (project.icon) projectIcons.set(key, project.icon)
    }
  }
  for (const item of items) {
    const scope = item.bot.project
    if (scope.kind === "personal" || !scope.project_id || !item.project_label) continue
    const key = JSON.stringify([item.bot.key.machine_id, scope.project_id])
    if (!projectNames.has(key)) projectNames.set(key, item.project_label)
  }
  if (freshMachines) {
    for (const source of sources) {
      if (freshMachines.has(source.machineID)) continue
      const catalog = projectCatalogs.get(source.machineID)
      if (!catalog) continue
      for (const [id, project] of catalog.items) {
        const key = JSON.stringify([source.machineID, id])
        if (!projectNames.has(key)) projectNames.set(key, project.label)
      }
    }
  }
  return { projectNames, projectIcons }
}

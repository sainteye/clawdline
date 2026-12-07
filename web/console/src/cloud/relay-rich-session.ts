import type { SessionDestination } from "./all-machine-sessions.ts"
import { channelSegment, SESSION_INVENTORY_ID } from "./client-identity.ts"
import { wireCount } from "./cloud-wire-shared.ts"
import type { CloudReadClient, CloudRow } from "./cloud-client-contract.ts"
import { RICH_MENU_FRESH_MS, statusEnvelope, viewerEvents } from "./relay-read-helpers.ts"

type RichSession = {
  machine?: unknown; session?: unknown; execution_generation?: unknown; state?: unknown
  agents?: unknown; agents_reading?: { state?: unknown }
  source?: { freshness?: unknown; observed_at?: unknown }
  menu?: { options?: unknown }; screen_reading?: unknown; activity?: { at?: unknown }
  prompt_suggestion?: { source?: unknown }
}

function heldRich(client: CloudReadClient, key: string, preferDetail: boolean): RichSession | undefined {
  return ((preferDetail ? client.detailSnapshots?.get(key) : undefined) ?? client.sessionSnapshots?.get(key)) as RichSession | undefined
}

function currentRich(rich: RichSession | undefined, row: CloudRow, machine: string, id: unknown,
  observedAt: number, now: number): rich is RichSession {
  return !!rich && rich.machine === machine && rich.session === id &&
    rich.execution_generation === row.execution_generation && rich.source?.freshness === "current" &&
    Number.isFinite(observedAt) && Math.abs(now - observedAt) <= RICH_MENU_FRESH_MS
}

export function enrichRelaySession(client: CloudReadClient, row: CloudRow, machine: string,
  now: number, target: SessionDestination | null | undefined, canRestateRow: () => boolean,
  restate: (target: SessionDestination) => boolean): CloudRow {
  const id = typeof row.session === "string" ? row.session : row.id
  const key = machine + "\u0000" + id
  const opened = target?.machineID === machine && target.sessionID === id &&
    target.executionGeneration === row.execution_generation ? target : null
  const rich = heldRich(client, key, opened !== null)
  row = withPromptSuggestion(client, row, machine, id, now, target, opened, rich)
  row = withProviderCount(client, row, machine, now)
  if (typeof id !== "string" || !id || typeof row.execution_generation !== "string") return row
  const observedAt = Number(rich?.source?.observed_at) * 1000
  const current = currentRich(rich, row, machine, id, observedAt, now) ? rich : undefined
  const source = row.source as { freshness?: unknown } | undefined

  if ((row.assistant === "claude" || row.assistant === "codex") && source?.freshness === "current") {
    if (current && ["complete", "unknown"].includes(String(current.agents_reading?.state))) {
      row = { ...row, agents: Array.isArray(current.agents) ? current.agents : [], agents_reading: current.agents_reading }
    } else if (opened && row.state !== "waiting" && canRestateRow()) {
      // The waiting branch below owns the restatement for both work and questions.
      restate(opened)
    }
  }
  if (row.state !== "waiting") return row
  if (current?.state === "waiting" && !movedSince(client, machine, id, row.execution_generation, current.activity?.at) &&
    Array.isArray(current.menu?.options) && current.menu.options.length) {
    return { ...row, menu: current.menu,
      ...(typeof current.screen_reading === "string" ? { screen_reading: current.screen_reading } : {}) }
  }
  if (!opened) return row
  if (restate(opened)) reportMissingQuestion(client, opened, now, rich, observedAt)
  return { ...row, menu_arriving: true }
}

function withPromptSuggestion(client: CloudReadClient, row: CloudRow, machine: string, id: unknown, now: number,
  target: SessionDestination | null | undefined, opened: SessionDestination | null, held: RichSession | undefined): CloudRow {
  const native = row.assistant === "claude"
  if (row.state !== "idle" && !(native && row.state === "working") || target && !opened) return row
  const rich = target ? held : heldRich(client, machine + "\u0000" + id, true)
  const observedAt = rich?.source?.observed_at
  if (typeof observedAt !== "number" || !currentRich(rich, row, machine, id, observedAt * 1000, now) ||
    (rich.state !== row.state && !(row.state === "working" && rich.state === "idle"))) return row
  const activity = row.activity as { at?: unknown } | undefined
  const suggestion = rich.prompt_suggestion
  if (suggestion?.source !== (native ? "claude-terminal" : "generated") ||
    !native && activity?.at !== rich.activity?.at) return row
  return { ...row, prompt_suggestion: suggestion }
}

/** Reuse the exact signed status already held by both list reconstruction paths. */
function withProviderCount(client: CloudReadClient, row: CloudRow, machine: string, now: number): CloudRow {
  const id = typeof row.session === "string" ? row.session : row.id
  const data = statusEnvelope(client, machine, id)?.payload
  const marker = statusEnvelope(client, machine, SESSION_INVENTORY_ID)?.payload
  const source = data?.source
  if (!data || data.machine_id !== machine || data.session_id !== id ||
    !row.execution_generation || data.execution_generation !== row.execution_generation ||
    marker?.complete !== true || data.snapshot_generation !== marker.snapshot_generation ||
    source?.freshness !== "current" || !Number.isFinite(source.observed_at) ||
    Math.abs(now - Number(source.observed_at) * 1000) > RICH_MENU_FRESH_MS ||
    !Number.isFinite(marker.at) || Math.abs(now - Number(marker.at) * 1000) > RICH_MENU_FRESH_MS) return row
  return { ...row,
    running_agent_count: wireCount(data.running_agent_count),
    agent_count_unknown: data.agent_count_unknown === true }
}

/** Activity after the rich row may mean the displayed question has already changed. */
function movedSince(client: CloudReadClient, machine: string, id: string, execution: unknown, richAt: unknown): boolean {
  const status = statusEnvelope(client, machine, id)
  const moved = Number(status?.payload?.last_movement_at)
  const read = Number(richAt)
  return status?.payload?.execution_generation === execution &&
    Number.isFinite(moved) && Number.isFinite(read) && moved > read
}

/** Report channel state, execution and counts without sending question content. */
function reportMissingQuestion(client: CloudReadClient, target: SessionDestination, now: number,
  rich: { execution_generation?: unknown; state?: unknown; menu?: { options?: unknown };
    source?: { freshness?: unknown } } | undefined, observedAt: number): void {
  try {
    const log = viewerEvents(client)
    if (typeof log?.record !== "function") return
    const inner = client as unknown as { openedDetails?: Set<string>; socketSubscriptions?: Map<string, unknown>;
      subscriptionHolds?: Map<string, unknown>; sessionSnapshots?: Map<string, unknown>; carrierMachines?: Set<string> }
    const channel = "s/" + channelSegment(target.machineID) + "/" + channelSegment(target.sessionID)
    const held = inner.sessionSnapshots?.get(target.machineID + "\u0000" + target.sessionID) as
      | { execution_generation?: unknown; state?: unknown; menu?: { options?: unknown } } | undefined
    log.record("cloud.opened_question.missing", {
      machine: target.machineID, session: target.sessionID,
      opened: inner.openedDetails ? inner.openedDetails.has(channel) : null,
      subscribed: inner.socketSubscriptions ? inner.socketSubscriptions.has(channel) : null,
      held: inner.subscriptionHolds ? inner.subscriptionHolds.has(channel) : null,
      carrier: inner.carrierMachines ? inner.carrierMachines.has(target.machineID) : null,
      rich: !!rich,
      rich_same_execution: rich ? rich.execution_generation === target.executionGeneration : null,
      rich_state: rich && typeof rich.state === "string" ? rich.state : null,
      rich_freshness: rich && typeof rich.source?.freshness === "string" ? rich.source.freshness : null,
      rich_age_s: rich && Number.isFinite(observedAt) ? Math.round((now - observedAt) / 1000) : null,
      rich_options: rich ? Array.isArray(rich.menu?.options) ? rich.menu.options.length : 0 : null,
      snapshot: !!held,
      snapshot_same_execution: held ? held.execution_generation === target.executionGeneration : null,
      snapshot_state: held && typeof held.state === "string" ? held.state : null,
      snapshot_options: held ? Array.isArray(held.menu?.options) ? held.menu.options.length : 0 : null,
    }, "cloud.opened_question.missing|" + target.sessionID + "|" + target.executionGeneration)
  } catch { /* diagnostics cannot fail a Session read */ }
}

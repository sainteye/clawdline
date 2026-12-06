import type * as W from "@clawdline/contract"
import { subscribe } from "../bus/bus.ts"
import { NOTIFICATION_NAVIGATE } from "../bus/channels.ts"
import { botFromFragment } from "./client.ts"
import { botIdentity } from "./view-state.ts"

export interface BotDestination {
  bot: string
  conversation: string
  machine: string
  decision: string
  message: string
}

export interface PendingBotDestination extends BotDestination {
  seq: number
}

export interface SelectedBotGrant {
  id: string
  machineID: string
  botID: string
  revision: string
}

export interface BotDecisionTarget {
  bot: string
  id: string
  message: string
  seq: number
}

/** Whether a hash fragment targets the Bots overlay rather than an underlying shell page. */
export function isBotFragment(hash: string): boolean {
  return hash === "#call-bot" || botFromFragment(hash) !== null
}

/**
 * Full Bot notification destination captured immediately when the tap arrives,
 * so later shell or history writes cannot drop its decision or message target.
 */
export function botDestinationFromFragment(hash: string): BotDestination | null {
  const base = botFromFragment(hash)
  if (!base) return null
  const fields = new URLSearchParams(hash.replace(/^#/, ""))
  const decisions = fields.getAll("decision")
  const messages = fields.getAll("message")
  return {
    ...base,
    decision: decisions.length === 1 ? decisions[0] : "",
    message: messages.length === 1 ? messages[0] : "",
  }
}

/** Find the unambiguous authorized Bot summary for a pending destination. */
export function matchBotDestination(
  items: readonly W.ProjectAssistantBotSummary[],
  cachedSources: ReadonlySet<string>,
  destination: BotDestination,
): W.ProjectAssistantBotSummary | null {
  const matches = items.filter(
    (item) =>
      !cachedSources.has(item.bot.key.machine_id) &&
      item.bot.key.bot_id === destination.bot &&
      (!destination.machine || item.bot.key.machine_id === destination.machine),
  )
  return matches.length === 1 ? matches[0] : null
}

/** Capture the source authorization revision that admitted the selected Bot. */
export function grantForBot(
  sources: readonly { machineID: string; authorizationRevision: string }[],
  key: W.ProjectAssistantBotKey,
): SelectedBotGrant | null {
  const source = sources.find((entry) => entry.machineID === key.machine_id)
  if (!source) return null
  return {
    id: botIdentity(key),
    machineID: key.machine_id,
    botID: key.bot_id,
    revision: source.authorizationRevision,
  }
}

/**
 * Restore the pre-Bots address when closing the overlay, clearing any consumed
 * Bot notification fragment so reloads and repeated taps behave cleanly.
 */
export function restoreAddressAfterBotsClose(
  saved: { hash: string; href: string; state: unknown } | null,
  scope: { location: Pick<Location, "hash" | "pathname" | "search">; history: Pick<History, "replaceState"> } = window,
): void {
  if (!saved) return
  if (isBotFragment(saved.hash)) {
    if (isBotFragment(scope.location.hash)) {
      scope.history.replaceState(saved.state, "", scope.location.pathname + scope.location.search)
    }
    return
  }
  if (scope.location.hash !== saved.hash) {
    scope.history.replaceState(saved.state, "", saved.href)
  }
}

/** Listen to both hash changes and in-place service-worker notification taps. */
export function bindBotNoticeListener(
  onNotice: (hash: string, force: boolean) => void,
  runInitial = false,
): () => void {
  const onHash = () => onNotice(location.hash, false)
  const onInPlace = (hash: string) => onNotice(hash, true)
  if (runInitial) onHash()
  window.addEventListener("hashchange", onHash)
  const stopNotice = subscribe(NOTIFICATION_NAVIGATE, onInPlace)
  return () => {
    window.removeEventListener("hashchange", onHash)
    stopNotice()
  }
}

/**
 * Reconcile the open Bot conversation when the sources list or its revisions change.
 *
 * - An unrelated machine changing authorization leaves the current chat untouched.
 * - The open Bot's own machine moving to a new revision (e.g. Cloud descriptor
 *   arrival upgrading `operationAllowed` during boot) unmounts the old revision's
 *   chat and queues a destination so the chat reopens only if the new revision's
 *   authorized roster still includes that Bot.
 * - A removed source closes the chat without reopening.
 */
export function reconcileSelectionOnAuthorization(params: {
  selected: string | null
  selectedGrant: SelectedBotGrant | null
  sources: readonly { machineID: string; authorizationRevision: string }[]
  destination: PendingBotDestination | null
  decisionTarget: BotDecisionTarget | null
}): { clearSelected: boolean; restoreDestination: BotDestination | null } {
  const { selected, selectedGrant, sources, destination, decisionTarget } = params
  if (!selected) return { clearSelected: false, restoreDestination: null }
  if (!selectedGrant || selectedGrant.id !== selected) {
    return { clearSelected: true, restoreDestination: null }
  }
  const source = sources.find((entry) => entry.machineID === selectedGrant.machineID)
  if (!source) return { clearSelected: true, restoreDestination: null }
  if (source.authorizationRevision === selectedGrant.revision) {
    return { clearSelected: false, restoreDestination: null }
  }
  if (destination) return { clearSelected: true, restoreDestination: null }
  const heldDecision = decisionTarget?.bot === selected ? decisionTarget : null
  return {
    clearSelected: true,
    restoreDestination: {
      bot: selectedGrant.botID,
      conversation: heldDecision ? "current" : "",
      machine: selectedGrant.machineID,
      decision: heldDecision?.id ?? "",
      message: heldDecision?.message ?? "",
    },
  }
}

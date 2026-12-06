import { useCallback, useEffect, useRef, useState } from "react"
import type * as W from "@clawdline/contract"
import { botIdentity } from "./view-state"
import {
  bindBotNoticeListener,
  botDestinationFromFragment,
  grantForBot,
  matchBotDestination,
  reconcileSelectionOnAuthorization,
  type BotDecisionTarget,
  type BotDestination,
  type PendingBotDestination,
  type SelectedBotGrant,
} from "./bot-destination"

export interface UseBotDestinationOptions {
  openBot?: W.ProjectAssistantBotKey
  allItems: readonly W.ProjectAssistantBotSummary[]
  cachedSources: ReadonlySet<string>
  pages: unknown
  authorization: string
  selected: string | null
  onSelect: (item: W.ProjectAssistantBotSummary) => void
  setQuery: (value: string) => void
  setMachine: (updater: (was: string) => string) => void
  setCreating: (value: boolean) => void
  setBotsSettings: (value: boolean) => void
  setRosterPrompt: (value: null) => void
  setGroupOpen: (value: boolean) => void
  setGroupRoute: (value: null) => void
}

/** Owns Bot notification/deep-link destination resolution and authorization-change continuity. */
export function useBotDestination(options: UseBotDestinationOptions) {
  const { openBot, allItems, cachedSources, pages, authorization, selected } = options
  const seq = useRef(0)
  const queue = useCallback(
    (next: BotDestination | null): PendingBotDestination | null => (next ? { ...next, seq: ++seq.current } : null),
    [],
  )
  const [destination, setDestination] = useState<PendingBotDestination | null>(() =>
    queue(
      openBot
        ? { bot: openBot.bot_id, conversation: "", machine: openBot.machine_id, decision: "", message: "" }
        : botDestinationFromFragment(location.hash),
    ),
  )
  const [decisionTarget, setDecisionTarget] = useState<BotDecisionTarget | null>(null)
  const stateRef = useRef({
    grant: null as SelectedBotGrant | null,
    destination: null as PendingBotDestination | null,
    decisionTarget: null as BotDecisionTarget | null,
  })
  stateRef.current.destination = destination
  stateRef.current.decisionTarget = decisionTarget

  const callbacks = useRef(options)
  callbacks.current = options

  useEffect(
    () =>
      bindBotNoticeListener((hash) => {
        const next = botDestinationFromFragment(hash)
        if (!next) return
        const c = callbacks.current
        c.setQuery("")
        c.setMachine((was) => (!next.machine || was === next.machine ? was : ""))
        c.setCreating(false)
        c.setBotsSettings(false)
        c.setRosterPrompt(null)
        setDestination(queue(next))
      }),
    [queue],
  )

  useEffect(() => {
    const match = destination && matchBotDestination(allItems, cachedSources, destination)
    if (!match) return
    const id = botIdentity(match.bot.key)
    const c = callbacks.current
    c.setCreating(false)
    c.setBotsSettings(false)
    c.setRosterPrompt(null)
    c.setGroupOpen(false)
    c.setGroupRoute(null)
    if (id !== selected) c.onSelect(match)
    setDecisionTarget(
      destination.decision || destination.message
        ? { bot: id, id: destination.decision, message: destination.message, seq: destination.seq }
        : null,
    )
    setDestination(null)
  }, [destination, pages, authorization, selected])

  const noteSelected = useCallback(
    (sources: readonly { machineID: string; authorizationRevision: string }[], key: W.ProjectAssistantBotKey | null) => {
      stateRef.current.grant = key ? grantForBot(sources, key) : null
    },
    [],
  )
  const clearDestination = useCallback(() => setDestination(null), [])
  const clearDecisionTarget = useCallback(() => setDecisionTarget(null), [])
  const queueDestination = useCallback((next: BotDestination) => setDestination(queue(next)), [queue])

  const reconcileAuthorization = useCallback(
    (currentSelected: string | null, sources: readonly { machineID: string; authorizationRevision: string }[]) => {
      const { clearSelected, restoreDestination } = reconcileSelectionOnAuthorization({
        selected: currentSelected,
        selectedGrant: stateRef.current.grant,
        sources,
        destination: stateRef.current.destination,
        decisionTarget: stateRef.current.decisionTarget,
      })
      if (clearSelected) stateRef.current.grant = null
      if (restoreDestination) setDestination(queue(restoreDestination))
      return clearSelected
    },
    [queue],
  )

  return {
    decisionTarget,
    clearDecisionTarget,
    clearDestination,
    queueDestination,
    noteSelected,
    reconcileAuthorization,
  }
}

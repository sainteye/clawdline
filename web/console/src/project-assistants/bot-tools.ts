import type * as W from "@clawdline/contract"
import type {Words} from "./words"

/** Every Bot tool the console knows, in the order settings and menus list them.
 *  The daemon's registry (internal/domain/projectassistant.BotTools) decides
 *  which ids a source accepts. */
export const botToolIDs=["discovery"] as const
export type BotToolID=typeof botToolIDs[number]

export const botToolWords:Record<BotToolID,{name:keyof Words;hint:keyof Words}>={
  discovery:{name:"botToolDiscovery",hint:"botToolDiscoveryHint"},
}

/** A source older than Bot tools sends no list; it offers Discovery as before. */
export function botToolsSupported(bot:Pick<W.ProjectAssistantBot,"tools">):boolean {
  return Array.isArray(bot.tools)
}

export function botToolEnabled(bot:Pick<W.ProjectAssistantBot,"tools">,id:BotToolID):boolean {
  return botToolsSupported(bot)?bot.tools!.includes(id):id==="discovery"
}

/** The saved selection in registry order, as the daemon stores it. */
export function botToolSelection(bot:Pick<W.ProjectAssistantBot,"tools">):string[] {
  return botToolIDs.filter(id=>bot.tools?.includes(id))
}

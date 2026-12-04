import { catalogWord } from "../../catalog.js"
import { nextWord } from "../../next-strings.js"

export function sidebarPageTitle(
  p: { id: string; key?: string; text?: string },
  strings: Record<string, string>,
): string {
  switch (p.id) {
    case "voice-assistant": return nextWord("voiceWorkTitle")
    case "usage": return nextWord("usageOverview")
    case "notifications": return nextWord("notificationNav")
    case "playbook": return catalogWord("playbook", "playbook")
    case "ops": return catalogWord("ops", "nav")
    case "refusal-stats": return catalogWord("refusalStats", "nav")
    case "slow-requests": return catalogWord("slowRequests", "nav")
    default: return p.key ? strings[p.key] : (p.text ?? "")
  }
}

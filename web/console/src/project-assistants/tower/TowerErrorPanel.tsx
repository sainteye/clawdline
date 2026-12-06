import type * as W from "@clawdline/contract"
import type { Words } from "../words"
import { floorOfBot, type TowerBot } from "./tower-state"
import { ProjectMark } from "../ProjectMark"
import { ControlIcon } from "../../ui/ControlIcon.js"

export function TowerErrorPanel({ errors, shownBots, floorOf, floors, floor, building, now, language, w, projectName, projectIcon, ago, onOpenChat, onRide, onShow, onClose }: {
  errors: readonly TowerBot[]
  shownBots: readonly TowerBot[]
  floorOf: ReadonlyMap<string, number>
  floors: readonly { label: string }[]
  floor: number
  building: boolean
  now: number
  language: string
  w: Words
  projectName: (item: W.ProjectAssistantBotSummary) => string | undefined
  projectIcon?: (item: W.ProjectAssistantBotSummary) => W.Icon | undefined
  ago: (at: string, now: number, language: string) => string
  onOpenChat: (item: W.ProjectAssistantBotSummary) => void
  onRide: (floor: number, botKey: string) => void
  onShow: (botKey: string) => void
  onClose: () => void
}) {
  return <div id="pa-tower-errorlist" className="pa-tower-waitlist pa-tower-errorlist" role="region" aria-label={w.towerErrorList}
    onKeyDown={e => { if (e.key === "Escape") onClose() }}>
    <header><b>{w.towerErrorList}</b><button type="button" aria-label={w.towerErrorListClose} onClick={onClose}><ControlIcon name="close"/></button></header>
    <ol>{errors.map(b => {
      const at = floorOfBot(b, floorOf), floorLabel = floors[at].label
      const project = projectName(b.item) || w.unnamedProject, when = ago(b.item.activity_at, now, language)
      const elsewhere = building && at !== floor, onFloor = shownBots.some(shown => shown.key === b.key)
      return <li key={b.key} data-bot-key={b.key}>
        <p><strong>{b.item.bot.name}</strong><span className="pa-tower-project"><ProjectMark icon={projectIcon?.(b.item)} size={12}/>{building ? `${floorLabel} · ${project}` : project}</span></p>
        <p>{b.caption && <small>{b.caption}</small>}{when && <time dateTime={b.item.activity_at}>{when}</time>}</p>
        <div>
          <button type="button" onClick={() => onOpenChat(b.item)}>{w.towerOpenChat}</button>
          {elsewhere
            ? <button type="button" aria-label={w.towerRideTo.replace("{floor}", floorLabel)} onClick={() => onRide(at, b.key)}>{w.towerRide}</button>
            : onFloor && <button type="button" onClick={() => onShow(b.key)}>{w.towerHelpersShow}</button>}
        </div>
      </li>
    })}</ol>
  </div>
}

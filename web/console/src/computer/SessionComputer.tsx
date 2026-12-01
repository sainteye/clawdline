import { useRef, useState, type RefObject } from "react"
import { publish } from "../bus/bus.ts"
import { useChannel } from "../bus/use-channel.ts"
import { COMPUTER_TAKEOVER } from "./channel.ts"
import { ComputerPanel } from "./ComputerPanel.js"
import { cw } from "./words.js"

/** A Session's Computer panel: opened by its menu item or a computer Note, closed when the Session changes. */
export function SessionComputerPanel({ conversation, menuTrigger }: { conversation?: string; menuTrigger: RefObject<HTMLButtonElement | null> }) {
  const [open, setOpen] = useState(false)
  const opener = useRef<HTMLElement | null>(null)
  useChannel(COMPUTER_TAKEOVER, (target) => {
    const requested = typeof target === "string" ? target : target?.conversation
    if (!requested || requested !== conversation || open) return
    const focused = document.activeElement
    opener.current = typeof target === "string" && focused instanceof HTMLButtonElement ? focused : menuTrigger.current
    setOpen(true)
  })
  return <ComputerPanel open={open} onClose={() => setOpen(false)} opener={opener} />
}

/** The Session menu's Computer item. */
export function SessionComputerMenuItem({ conversation, onPick }: { conversation?: string; onPick: () => void }) {
  return <button id="session-computer" hidden={!conversation} type="button" role="menuitem"
    onClick={() => { if (!conversation) return; onPick(); publish(COMPUTER_TAKEOVER, { conversation, fromMenu: true }) }}>{cw("openPanel")}</button>
}

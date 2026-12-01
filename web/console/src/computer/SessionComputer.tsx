import { useEffect, useState } from "react"
import { publish } from "../bus/bus.ts"
import { useChannel } from "../bus/use-channel.ts"
import { COMPUTER_TAKEOVER } from "./channel.ts"
import { ComputerPanel } from "./ComputerPanel.js"
import { cw } from "./words.js"

/** A Session's Computer panel: opened by its menu item or a computer Note, closed when the Session changes. */
export function SessionComputerPanel({ conversation }: { conversation?: string }) {
  const [open, setOpen] = useState(false)
  useChannel(COMPUTER_TAKEOVER, (target) => { if (target && target === conversation) setOpen(true) })
  useEffect(() => setOpen(false), [conversation])
  return <ComputerPanel open={open} onClose={() => setOpen(false)} />
}

/** The Session menu's Computer item. */
export function SessionComputerMenuItem({ conversation, onPick }: { conversation?: string; onPick: () => void }) {
  return <button id="session-computer" hidden={!conversation} type="button" role="menuitem"
    onClick={() => { if (!conversation) return; onPick(); publish(COMPUTER_TAKEOVER, conversation) }}>{cw("openPanel")}</button>
}

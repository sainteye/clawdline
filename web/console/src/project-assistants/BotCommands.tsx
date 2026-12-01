import { useEffect, useRef, useState } from "react"
import { createPortal } from "react-dom"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import type { Words } from "./words"
import { ShellPanel } from "../session/ShellPanel.js"
import { elapsedWords } from "../session/working-clock.js"
import * as L from "../legacy/bridge.js"
import { useNow } from "../reads/hooks.js"
import "../session/background.css"
import { BOT_COMMANDS_BEAT_MS, commandEnding, commandShell, readCommand } from "./bot-commands"

/**
 * The Bot's background commands at the end of its chat: one line for each,
 * with its command line and how long it has run, or how it ended. A line
 * opens the Session's Shell panel over the chat, where its browser panel
 * sits, read-only. `running` is the roster's count; a change in it reads the
 * list again.
 */
export function BotCommands({ source, bot, running, w }: {
  source: SourceClient
  bot: W.ProjectAssistantBot
  running: number
  w: Words
}) {
  const [opened, setOpened] = useState<W.SessionShell | null>(null)
  const strip = useRef<HTMLDivElement>(null)
  const supported = bot.agent === "claude" && source.canCommands?.() === true && !!source.commands && !!source.commandOutput
  const [commands, setCommands] = useState<W.ProjectAssistantBackgroundCommand[]>([])
  const live = commands.some(c => !c.ended)
  const now = useNow(1000, live) / 1000
  const subject = JSON.stringify([source.authorizationRevision, bot.key.machine_id, bot.key.bot_id])
  // effect-exception(stream): A command printing into its file moves nothing on the event stream, so the list is read again while one runs.
  useEffect(() => {
    if (!supported) return
    const control = new AbortController()
    let timer: number | undefined
    const read = () => {
      if (document.visibilityState === "hidden") return
      source.commands!(bot.key, control.signal).then(got => {
        if (control.signal.aborted) return
        setCommands(got.commands)
        if (timer === undefined && got.commands.some(c => !c.ended)) timer = window.setInterval(read, BOT_COMMANDS_BEAT_MS)
        if (timer !== undefined && !got.commands.some(c => !c.ended)) { window.clearInterval(timer); timer = undefined }
      }, () => { /* an unreadable list shows nothing new */ })
    }
    read()
    return () => { control.abort(); if (timer !== undefined) window.clearInterval(timer) }
    // The subject and the roster's count are what change the list.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [supported, subject, running])
  if (!supported || !commands.length && !opened) return null
  const chat = strip.current?.closest("section.pa-chat-layout")
  return <div className="pa-commands" aria-label={L.strings.webShells} ref={strip}>
      {commands.map(c => {
        const started = c.started_at || c.at
        return <div className="bg-strip" key={c.id} data-open="off">
          <button className="bg-strip-line" type="button" data-command={c.id} title={L.strings.webShellOpen}
            onClick={() => setOpened(commandShell(c))}>
            <span className="dot" data-live={c.ended ? "off" : "on"} />
            <span className="said">{c.command || c.what || c.id}</span>
          <span className="at">{c.ended ? commandEnding(c, w) : elapsedWords(now - started)}</span>
            <span className="chev" aria-hidden="true">›</span>
          </button>
        </div>
      })}
      {opened && chat && createPortal(<BotCommandPanel source={source} bot={bot} shell={opened} onClose={() => setOpened(null)} w={w}/>, chat)}
  </div>
}

/** One opened command's output over the Bot's chat, where its browser panel sits. */
export function BotCommandPanel({ source, bot, shell, onClose, w }: {
  source: SourceClient
  bot: W.ProjectAssistantBot
  shell: W.SessionShell
  onClose: () => void
  w: Words
}) {
  const subject = JSON.stringify([source.authorizationRevision, bot.key.machine_id, bot.key.bot_id])
  return <div className="pa-browser pa-command-panel">
    <ShellPanel row={{ id: subject }} shell={shell} onClose={onClose}
      read={id => readCommand(source, bot.key, id, w, new AbortController().signal)} />
  </div>
}

import { useRef, useState } from "react"
import { createPortal } from "react-dom"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import type { Words } from "./words"
import { ShellPanel } from "../session/ShellPanel.js"
import { elapsedWords } from "../session/working-clock.js"
import * as L from "../session/fleet-bridge.js"
import { useNow, useRead } from "../reads/hooks.js"
import "../session/background.css"
import { commandShell, commandsBeat, readCommand, shownCommands } from "./bot-commands"

/**
 * The Bot's background commands at the end of its chat: one line for each,
 * with its command line and how long it has run, or how it ended. A line
 * opens the Session's Shell panel over the chat, where its browser panel
 * sits, read-only. Commands run only within the Bot's turn, so the list is
 * read again every few seconds while `active` (its chat has a turn running)
 * or a listed command still runs. An ended command leaves the list.
 */
export function BotCommands({ source, bot, active, w }: {
  source: SourceClient
  bot: W.ProjectAssistantBot
  active: boolean
  w: Words
}) {
  const [opened, setOpened] = useState<W.SessionShell | null>(null)
  const strip = useRef<HTMLDivElement>(null)
  const supported = bot.agent === "claude" && source.canCommands?.() === true && !!source.commands && !!source.commandOutput
  const subject = JSON.stringify([source.authorizationRevision, bot.key.machine_id, bot.key.bot_id, active])
  // Whether the last read listed a running command; it keeps the reads
  // going after the turn ends until that command has ended.
  const [running, setRunning] = useState(false)
  const list = useRead(supported ? subject : null, signal => source.commands!(bot.key, signal).then(got => got.commands),
    { keep: true, everyMs: commandsBeat(active, running) })
  const commands = shownCommands(list.data ?? [])
  if (running !== commands.length > 0) setRunning(commands.length > 0)
  const now = useNow(1000, commands.length > 0) / 1000
  if (!supported || !commands.length && !opened) return null
  const chat = strip.current?.closest("section.pa-chat-layout")
  return <div className="pa-commands" aria-label={L.strings.webShells} ref={strip}>
      {commands.map(c => {
        const started = c.started_at || c.at
        return <div className="bg-strip" key={c.id} data-open="off">
          <button className="bg-strip-line" type="button" data-command={c.id} title={L.strings.webShellOpen}
            onClick={() => setOpened(commandShell(c))}>
            <span className="dot" data-live="on" />
            <span className="said">{c.command || c.what || c.id}</span>
            <span className="at">{elapsedWords(now - started)}</span>
            <span className="chev" aria-hidden="true">›</span>
          </button>
        </div>
      })}
      {opened && chat && createPortal(<BotCommandPanel source={source} botKey={bot.key} shell={opened} onClose={() => setOpened(null)} w={w}/>, chat)}
  </div>
}

/** One opened command's output over the Bot's chat, where its browser panel sits. */
export function BotCommandPanel({ source, botKey, shell, onClose, w }: {
  source: SourceClient
  botKey: W.ProjectAssistantBotKey
  shell: W.SessionShell
  onClose: (restore: boolean) => void
  w: Words
}) {
  const subject = JSON.stringify([source.authorizationRevision, botKey.machine_id, botKey.bot_id])
  return <div className="pa-browser pa-command-panel">
    <ShellPanel row={{ id: subject }} shell={shell} onClose={onClose}
      read={id => readCommand(source, botKey, id, w, new AbortController().signal)} />
  </div>
}

/** The log of a stopped command is opened on demand from its owned notice. */
export function BotCommandNoticeLog({ hidden, source, botKey, message, w }: {
  hidden: boolean
  source: SourceClient
  botKey: W.ProjectAssistantBotKey
  message: W.ProjectAssistantMessage
  w: Words
}) {
  const [open, setOpen] = useState(false)
  const opener = useRef<HTMLButtonElement>(null)
  if (hidden || source.canCommands?.() !== true || !source.commandOutput) return null
  const chat = opener.current?.closest("section.pa-chat-layout")
  return <>
    <button ref={opener} type="button" className="pa-pill" onClick={() => setOpen(true)}>{w.commandLog}</button>
    {open && chat && createPortal(<BotCommandPanel source={source} botKey={botKey}
      shell={{id: message.id, at: Date.parse(message.at) / 1000, what: message.notice?.command_id}}
      onClose={restore => {
        setOpen(false)
        if (restore) opener.current?.focus({preventScroll: true})
      }} w={w}/>, chat)}
  </>
}

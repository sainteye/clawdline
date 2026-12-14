import { useEffect, useId, useRef, useState } from "react"
import type { SessionRow } from "@clawdline/contract"
import { catalogFormat, catalogWord } from "../catalog.js"
import { showModalWithoutChoice } from "../modal-focus.js"
import { paintGrid } from "./screen-runtime.ts"
import { hardware, useNativeTerminal } from "./NativeTerminalPanel.js"
import { assistantLabel } from "./antigravity-ui.js"
import { deliverUntilSeen, pendingSends } from "./send.js"
import { sharedTranscripts } from "./transcript-share.js"
import { SignInEpisodes, asksForCode, continuesAfterSignIn, guideTypesLogin, promptHasDraft, lastUserText, promptIsEmpty, shellLoginCommand, signInAddress, signInStage } from "./sign-in-guide.js"
import "./native-terminal.css"
import "./sign-in-guide.css"

const word = (key: string) => catalogWord("signInGuide", key)
const say = (key: string, ...args: string[]) => catalogFormat("signInGuide", key, args)

/** This browser's memory of each sign-in failure (`sign-in-guide.ts`). */
export const signInEpisodes = new SignInEpisodes((() => {
  try {
    return globalThis.localStorage ? { read: () => localStorage.getItem("clawdline.sign-in-guide"), write: (v: string) => localStorage.setItem("clawdline.sign-in-guide", v) } : null
  } catch {
    return null
  }
})())

export function signInKey(row: SessionRow): string {
  return SignInEpisodes.key(row.id, row.execution_generation)
}

/**
 * A guide over the Session when its assistant lost its sign-in. Where the CLI
 * has `/login`, the Session's own terminal is embedded: `/login` is typed for
 * the person into an empty prompt, once per failure, the sign-in address the
 * CLI draws becomes a button, a code the sign-in page shows can be pasted
 * back, and the guide closes when the CLI says it signed in. Where it does
 * not (Codex), it opens a terminal in the project and gives the one command.
 * Both work from a phone over Clawdline Cloud: the native terminal and the
 * project terminal have Cloud routes, and both sign-ins finish in a browser on
 * any device.
 */
export function SignInGuide({ row, onClose, onSignedIn, onOpenTerminal }: {
  row: SessionRow
  onClose: () => void
  onSignedIn: () => void
  onOpenTerminal: () => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const title = useId()
  const key = signInKey(row)
  const types = guideTypesLogin(row.assistant, row.backend)
  // "Login successful" counts only in the dialog the CLI is drawing now (see
  // signInStage) and after this guide watched the sign-in's earlier steps.
  const sawFlow = useRef(false)
  const finished = useRef(false)
  const latest = useRef("")
  // Typed only into a prompt read as empty a moment ago; each input is bound to
  // the frame it was typed against, so a screen that moved refuses it.
  const typeLogin = async () => {
    signInEpisodes.mark(key, { typed: true })
    const typed = await terminal.input({ text: "/login" })
    // Nothing was written: the next empty prompt may take it by itself again.
    if (typed === "refused") signInEpisodes.mark(key, { typed: false })
    if (typed === "took") await terminal.input({ key: "enter" })
  }
  // Each screen the CLI draws decides the next automatic step: /login typed by
  // itself once per failure into an empty prompt, and the CLI's own success
  // closes the guide. A /login that may have been written is typed again only
  // by the person's press, against a prompt read as empty.
  const seen = (next: { text: string; styled?: string }) => {
    latest.current = next.text
    const stage = signInStage(next.text)
    if (stage === "choose" || stage === "link") sawFlow.current = true
    if (stage === "done" && sawFlow.current && !finished.current) {
      finished.current = true
      signInEpisodes.mark(key, { signedIn: true })
      const pressed = /Press Enter/i.test(next.text) ? terminal.input({ key: "enter" }) : Promise.resolve(true)
      void pressed.then(() => onSignedIn())
      return
    }
    if (stage !== "other" || row.state === "working" || signInEpisodes.get(key)?.typed || !promptIsEmpty(next.text, next.styled)) return
    void typeLogin()
  }
  const terminal = useNativeTerminal(row, types, undefined, (next) => { latest.current = next.text; queueMicrotask(() => seen(next)) })
  const text = terminal.frame?.text ?? ""
  const stage = signInStage(text)
  const link = signInAddress(text)
  const codeWanted = asksForCode(text)
  const empty = types && !!terminal.frame && stage === "other" && promptIsEmpty(text, terminal.frame?.styled)
  const [code, setCode] = useState("")
  const [copied, setCopied] = useState(false)
  const draftInPrompt = types && !!terminal.frame && stage === "other" && promptHasDraft(text, terminal.frame?.styled)
  const name = assistantLabel(row.assistant)
  const screenRef = useRef<HTMLPreElement>(null)
  // The CLI draws its current step at the bottom; keep that in view.
  useEffect(() => {
    const screen = screenRef.current
    if (screen) screen.scrollTop = screen.scrollHeight
  }, [text])

  useEffect(() => {
    const opener = document.activeElement as HTMLElement | null
    showModalWithoutChoice(dialog.current)
    return () => {
      dialog.current?.close()
      if (opener?.isConnected) opener.focus({ preventScroll: true })
    }
  }, [])

  const sendCode = async () => {
    const value = code.trim()
    if (!value) return
    if (!asksForCode(latest.current)) return
    if (await terminal.input({ text: value }) !== "took") return
    setCode("")
    // Enter only while the CLI still asks for the code it was typed into.
    if (asksForCode(latest.current)) await terminal.input({ key: "enter" })
  }

  const command = shellLoginCommand(row.assistant)
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(command)
      setCopied(true)
    } catch { /* the command stays on screen to type */ }
  }
  const current = !types ? 0 : stage === "choose" ? 2 : stage === "link" ? 3 : stage === "done" ? 4 : 1
  const steps = types
    ? [word("stepTypeLogin"), word("stepChoose"), word("stepOpen"), word("stepCode")]
    : [word("stepOpenTerminal"), say("stepRunCommand", command), word("stepDevice"), word("stepBack")]

  return (
    <dialog ref={dialog} className="menu-handoff sign-in-guide" aria-labelledby={title}
      onCancel={(event) => { event.preventDefault(); onClose() }}>
      <header className="sign-in-guide-head">
        <h2 id={title}>{say("title", name)}</h2>
        <button className="sign-in-guide-close" type="button" aria-label={word("close")} title={word("close")} onClick={onClose}>
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18" /></svg>
        </button>
      </header>
      <p>{say(types ? "bodyTerminal" : "bodyShell", name)}</p>
      <ol className="sign-in-guide-steps">
        {steps.map((step, i) => <li key={i} aria-current={i + 1 === current ? "step" : undefined}>{step}</li>)}
      </ol>
      {types ? <>
        <div className="sign-in-guide-actions">
          {link && <a className="chip primary" href={link} target="_blank" rel="noopener noreferrer">{word("openPage")}</a>}
          {draftInPrompt && <span className="sign-in-guide-note">{word("draftInPrompt")}</span>}
          {empty && signInEpisodes.get(key)?.typed && <button className="chip" type="button" disabled={terminal.busy || terminal.blocked} onClick={() => void typeLogin()}>{word("typeLogin")}</button>}
        </div>
        <pre ref={screenRef} className="native-terminal-grid sign-in-guide-screen" tabIndex={0} aria-label={catalogWord("nativeTerminal", "screen")}
          onKeyDown={(event) => {
            if (event.nativeEvent.isComposing || event.altKey || event.ctrlKey || event.metaKey) return
            const pressed = event.key === "Tab" && event.shiftKey ? "shift+tab" : hardware[event.key]
            if (!pressed) return
            event.preventDefault(); event.stopPropagation(); void terminal.input({ key: pressed })
          }}
          {...(terminal.frame?.styled ? { dangerouslySetInnerHTML: { __html: paintGrid(terminal.frame.styled) } } : { children: terminal.frame?.text || catalogWord("nativeTerminal", "loading") })} />
        <div className="native-terminal-keys" aria-label={catalogWord("nativeTerminal", "keys")}>
          {([["up", "↑"], ["down", "↓"], ["enter", "Enter"], ["escape", "Esc"]] as const).map(([k, label]) =>
            <button key={k} type="button" className="chip" disabled={!terminal.frame || terminal.busy || terminal.blocked} onClick={() => void terminal.input({ key: k })}>{label}</button>)}
        </div>
        <form className="sign-in-guide-code" onSubmit={(event) => { event.preventDefault(); void sendCode() }}>
          <input aria-label={word("codeLabel")} placeholder={word("codeLabel")} value={code} autoComplete="off" onChange={(event) => setCode(event.target.value)} disabled={!codeWanted || terminal.busy || terminal.blocked} />
          <button type="submit" className="chip" disabled={!codeWanted || !code.trim() || terminal.busy || terminal.blocked}>{word("sendCode")}</button>
        </form>
        {terminal.failure && <p role="alert">{terminal.failure} <button type="button" className="chip" onClick={() => void terminal.read(true)}>{catalogWord("nativeTerminal", "refresh")}</button></p>}
      </> : <div className="sign-in-guide-actions">
        <button className="chip primary" type="button" onClick={onOpenTerminal}>{word("openTerminal")}</button>
        <code className="sign-in-guide-command">{command}</code>
        <button className="chip" type="button" onClick={() => void copy()}>{copied ? word("copied") : word("copy")}</button>
      </div>}
      <p className="sign-in-guide-note">{word("phone")}</p>
      <div className="menu-handoff-actions">
        <button className="chip" type="button" onClick={() => { signInEpisodes.mark(key, { signedIn: true }); onSignedIn() }}>{word("done")}</button>
      </div>
    </dialog>
  )
}

/**
 * The small line the Session keeps after the guide is closed: it reopens the
 * guide while the sign-in is still failing, and after signing in offers to
 * send the person's last message again, once, as a new message.
 */
export function SignInHint({ row, signedIn, onOpen, onSent }: { row: SessionRow; signedIn: boolean; onOpen: () => void; onSent: () => void }) {
  const name = assistantLabel(row.assistant)
  const key = signInKey(row)
  // Remembered before the message goes, across reloads: the message becomes an
  // ordinary pending card with its own retry, so this line never sends it twice.
  const resend = () => {
    const text = lastUserText(sharedTranscripts.get(row.id)?.entries)
    if (!text || signInEpisodes.get(key)?.resent) return
    signInEpisodes.mark(key, { resent: true })
    onSent()
    const conversation = typeof row.sessionId === "string" ? row.sessionId : undefined
    void deliverUntilSeen(pendingSends.add(row.id, text, [], Date.now(), false, conversation))
  }
  const continues = continuesAfterSignIn(row.assistant)
  const canResend = signedIn && !continues && !!lastUserText(sharedTranscripts.get(row.id)?.entries)
  return (
    <div className="sign-in-hint" role="status">
      <span>{!signedIn ? say("hintNeeded", name) : continues ? say("hintSignedInContinues", name) : word("hintSignedIn")}</span>
      {canResend && <button className="chip primary" type="button" onClick={resend}>{word("resend")}</button>}
      {!signedIn && <button className="chip" type="button" onClick={onOpen}>{word("reopen")}</button>}
    </div>
  )
}

/**
 * The guide and its line for one Session: the guide opens by itself once per
 * failure while the Session is on screen, a closed guide leaves the line, and
 * the record is forgotten when the row stops carrying the block.
 */
export function SessionSignIn({ row, active, onOpenTerminal }: { row: SessionRow; active: boolean; onOpenTerminal: () => void }) {
  const blocked = row.provider_block === "sign_in_required"
  const key = signInKey(row)
  const [open, setOpen] = useState("")
  const [, setVersion] = useState(0)
  // The failure's start is read from the row and remembered by this browser.
  useEffect(() => {
    if (!blocked) { signInEpisodes.end(key); setOpen(""); return }
    if (active && signInEpisodes.begin(key)) setOpen(key)
  }, [key, blocked, active])
  if (!blocked) return null
  if (open === key) return <SignInGuide row={row} onClose={() => setOpen("")}
    onSignedIn={() => { setOpen(""); setVersion(v => v + 1) }}
    onOpenTerminal={() => { setOpen(""); onOpenTerminal() }} />
  if (signInEpisodes.get(key)?.resent) return null
  return <SignInHint row={row} signedIn={!!signInEpisodes.get(key)?.signedIn} onOpen={() => setOpen(key)} onSent={() => setVersion(v => v + 1)} />
}

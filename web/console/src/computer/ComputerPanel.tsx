import { useEffect, useMemo, useRef, useState } from "react"
import { captureMachineFetch } from "../cloud/install.js"
import { computerApi, type ComputerFetch } from "./api.js"
import { ComputerLive, pictureClick, type LiveState } from "./live.js"
import { cw, computerWhy } from "./words.js"
import "./computer.css"

/**
 * The live Computer panel shared by Sessions and Bots: who holds the
 * computer, its picture, and the person's take over, input, hand back and
 * emergency stop. Opening it claims nothing; only Take over does. Closing it
 * while in control hands the computer back.
 */
export function ComputerPanel({ open, onClose, fetchFn }: { open: boolean; onClose: () => void; fetchFn?: ComputerFetch }) {
  const [state, setState] = useState<LiveState | null>(null)
  const [text, setText] = useState("")
  const live = useRef<ComputerLive | null>(null)
  const panelID = useMemo(() => "panel-" + Math.random().toString(36).slice(2, 12), [])

  useEffect(() => {
    if (!open) return
    const api = computerApi(fetchFn ?? captureMachineFetch().fetch)
    const session = new ComputerLive(api, panelID, setState)
    live.current = session
    const visibility = () => session.setVisible(document.visibilityState !== "hidden")
    document.addEventListener("visibilitychange", visibility)
    session.start()
    return () => {
      document.removeEventListener("visibilitychange", visibility)
      live.current = null
      void session.close()
    }
  }, [open, fetchFn, panelID])

  if (!open) return null
  const s = state
  const status = s?.status ?? null
  const controlling = (s?.controlEpoch ?? 0) > 0
  const holder = controlling ? cw("holderYou") : status?.human ? cw("holderPerson")
    : status?.holder ? cw("holderAgent", { name: status.holder.display_name || `${status.holder.kind} ${status.holder.id.slice(0, 8)}` }) : cw("holderIdle")
  const shot = s?.snapshot ?? null
  const busy = s?.busy ?? false
  const send = (tool: string, args: Record<string, unknown>) => { void live.current?.input(tool, args) }

  return <section className="computer-panel" aria-labelledby={panelID + "-title"}>
    <header>
      <h2 id={panelID + "-title"}>{cw("panelTitle")}</h2>
      <button type="button" className="chip" onClick={onClose}>{cw("close")}</button>
    </header>
    {!status && !s?.readError && <p className="computer-holder" role="status">{cw("loading")}</p>}
    {!status && s?.readError ? <p className="said bad" role="alert">{cw("readFailed", { reason: computerWhy(s.readError) })}</p> : null}
    {status && <>
      <p className="computer-holder" role="status" aria-live="polite">{holder}</p>
      {status.stopped && <div className="browser-stopped" role="alert"><p>{cw("stoppedBanner")}</p>
        <button type="button" className="chip" disabled={busy} onClick={() => void live.current?.resume()}>{cw("resume")}</button></div>}
      {status.quarantined && <p className="said bad" role="alert">{cw("driverQuarantined")}</p>}
      {!status.enabled && <p className="say">{cw("disabledPanel")}</p>}
      <div className="computer-actions">
        {controlling
          ? <button type="button" className="chip" disabled={busy} onClick={() => void live.current?.handBack()}>{cw("handBack")}</button>
          : <button type="button" className="chip" disabled={busy || !status.enabled || status.stopped} onClick={() => void live.current?.takeOver()}>{cw("takeOver")}</button>}
        {!status.stopped && <button type="button" className="browser-stop" disabled={busy} onClick={() => void live.current?.stop()}>{cw("stop")}</button>}
      </div>
      <div className="computer-picture" style={shot ? { ["--computer-ratio" as string]: `${shot.width} / ${shot.height}` } : undefined}>
        {shot ? <img src={`data:${shot.media_type || "image/png"};base64,${shot.image_base64}`} alt={cw("picture")} width={shot.width} height={shot.height} />
          : <p>{s?.readError ? cw("readFailed", { reason: computerWhy(s.readError) }) : cw("noPicture")}</p>}
        {shot && controlling && <button type="button" className="computer-hit" aria-label={cw("picture")}
          onClick={(e) => { const r = (e.currentTarget as HTMLElement).getBoundingClientRect(); send("click", pictureClick(e.clientX, e.clientY, r, shot)) }} />}
      </div>
      {controlling && shot && <>
        <form className="computer-input" onSubmit={(e) => { e.preventDefault(); const value = text; setText(""); if (value) send("type_text", { text: value }) }}>
          <input type="text" aria-label={cw("typeLabel")} value={text} autoComplete="off" autoCapitalize="off" autoCorrect="off" spellCheck={false}
            onChange={(e) => setText(e.target.value)} />
          <button type="submit" className="chip" disabled={busy}>{cw("send")}</button>
        </form>
        <div className="computer-input">
          <button type="button" className="chip" disabled={busy} onClick={() => send("press_key", { key: "Enter" })}>{cw("enter")}</button>
          <button type="button" className="chip" disabled={busy} onClick={() => send("press_key", { key: "Tab" })}>{cw("tab")}</button>
          <button type="button" className="chip" disabled={busy} onClick={() => send("press_key", { key: "Backspace" })}>{cw("backspace")}</button>
          <button type="button" className="chip" disabled={busy} onClick={() => send("scroll", { dx: 0, dy: -5 })}>{cw("scrollUp")}</button>
          <button type="button" className="chip" disabled={busy} onClick={() => send("scroll", { dx: 0, dy: 5 })}>{cw("scrollDown")}</button>
        </div>
      </>}
      {s?.actError ? <p className="said bad" role="alert">{cw("actFailed", { reason: computerWhy(s.actError) })}</p> : null}
    </>}
  </section>
}

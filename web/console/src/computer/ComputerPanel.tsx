import { useLayoutEffect, useRef, useState, type RefObject } from "react"
import { captureMachineFetch } from "../cloud/install.js"
import { computerApi, type ComputerFetch } from "./api.js"
import { canSendInput, ComputerLive, hasSize, pictureClick, type LiveState } from "./live.js"
import { cw, computerFailure, computerWhy, notifyHandbackFailure } from "./words.js"
import { COMPUTER_SETTINGS_HASH } from "../pages/settings/navigation.js"
import "./computer.css"

/** The same live Computer panel in Sessions and Bots. Only Take over asks for a lease. */
export function ComputerPanel({ open, onClose, fetchFn, opener }: {
  open: boolean; onClose: () => void; fetchFn?: ComputerFetch; opener?: RefObject<HTMLElement | null>
}) {
  const [state, setState] = useState<LiveState | null>(null)
  const [text, setText] = useState("")
  const live = useRef<ComputerLive | null>(null)
  const panel = useRef<HTMLElement>(null)

  useLayoutEffect(() => {
    if (!open) return
    const host = panel.current
    const focused = document.activeElement
    const trigger = opener?.current ?? (focused instanceof HTMLElement ? focused : null)
    let reported: unknown = null
    const session = new ComputerLive(computerApi(fetchFn ?? captureMachineFetch().fetch), "panel-" + crypto.randomUUID(), (next) => {
      if (live.current === session) setState(next)
      else if (next.handbackError && next.handbackError !== reported) {
        reported = next.handbackError
        notifyHandbackFailure(reported)
      }
    })
    live.current = session
    setState(session.state)
    setText("")
    host?.focus()

    const visibility = () => session.setVisible(document.visibilityState !== "hidden")
    document.addEventListener("visibilitychange", visibility)
    visibility()
    session.start()
    return () => {
      document.removeEventListener("visibilitychange", visibility)
      live.current = null
      void session.close()
      if (trigger?.isConnected && (host?.contains(document.activeElement) || document.activeElement === document.body)) {
        trigger.focus({ preventScroll: true })
      }
    }
  }, [open, fetchFn, opener])

  if (!open) return null
  const s = state
  const status = s?.status ?? null
  const controlling = !!s?.controlEpoch
  const holder = controlling ? cw("holderYou") : status?.human ? cw("holderPerson")
    : status?.holder ? cw("holderAgent", { name: status.holder.display_name || `${status.holder.kind} ${status.holder.id.slice(0, 8)}` }) : cw("holderIdle")
  const shot = s?.snapshot ?? null
  const sized = hasSize(shot)
  const acceptingInput = !!s && canSendInput(s)
  const close = async () => {
    const session = live.current
    if (session && await session.close() && live.current === session) onClose()
  }
  // The driver defaults to a window target; the panel's picture is the whole desktop.
  const send = (tool: string, args: Record<string, unknown>) => { void live.current?.input(tool, { scope: "desktop", ...args }) }
  const scroll = (direction: "up" | "down") => {
    if (!shot || !sized) return
    send("scroll", { direction, amount: 5, x: Math.round(shot.width / 2), y: Math.round(shot.height / 2) })
  }
  const sendText = async () => {
    const value = text
    const session = live.current
    if (value && session && await session.input("type_text", { scope: "desktop", text: value }) && live.current === session) {
      setText((draft) => draft === value ? "" : draft)
    }
  }
  const handbackError = s?.handbackError
  const stop = <button type="button" className="browser-stop" aria-busy={s?.stopping || undefined} disabled={s?.stopping}
    onClick={() => void live.current?.stop()}>{cw("stop")}</button>
  const stopFeedback = <>
    {s?.stopping && <p className="said" role="status">{cw("stopping")}</p>}
    {s?.stopError ? <p className="said bad" role="alert">{cw("stopFailed", { reason: computerWhy(s.stopError) })}</p> : null}
  </>

  return <section ref={panel} className="computer-panel" aria-label={cw("panelTitle")} tabIndex={-1} onKeyDown={(event) => {
    if (event.key !== "Escape" || event.nativeEvent.isComposing || event.defaultPrevented) return
    event.preventDefault()
    event.stopPropagation()
    void close()
  }}>
    <header>
      <h2>{cw("panelTitle")}</h2>
      <button type="button" className="chip" onClick={() => void close()}>{cw("close")}</button>
    </header>
    {s?.closing ? <>
      {handbackError ? <div role="alert" className="said bad">{cw("handbackFailed", { reason: computerWhy(handbackError) })}
        <button type="button" className="chip" onClick={() => void close()}>{cw("retryHandback")}</button></div>
        : <p role="status">{cw("handingBack")}</p>}
      {!s.stopped && <>{stop}{stopFeedback}</>}
    </> : s?.stopped ? <>
      <div className="browser-stopped" role="alert"><p>{cw("stoppedBanner")}</p>
        <button type="button" className="chip" disabled={s.busy} onClick={() => void live.current?.resume()}>{cw("resume")}</button></div>
      {stopFeedback}
      {s.actError ? <p className="said bad" role="alert">{computerFailure(s.actError, "actFailed")}</p> : null}
    </> : <>
      {!status && !s?.readError && <p className="computer-holder" role="status">{cw("loading")}</p>}
      {status && <p className="computer-holder" role="status">{holder}</p>}
      {status?.quarantined && <div className="browser-stopped computer-quarantine" role="alert"><p>{cw("quarantinedBanner")}</p>
        <button type="button" className="chip" disabled={s?.busy || s?.stopping} aria-busy={s?.busy || undefined}
          onClick={() => void live.current?.clearQuarantine()}>{cw("clearQuarantine")}</button></div>}
      {status?.platform?.screen_locked && <div className="browser-stopped computer-screen-locked" role="alert"><p>{cw("screenLockedBanner")}</p></div>}
      {status?.enabled === false && <p className="say">{cw("disabledPanel")} <a href={COMPUTER_SETTINGS_HASH}>{cw("openSettings")}</a></p>}
      <div className="computer-actions">
        {controlling
          ? <button type="button" className="chip" onClick={() => void live.current?.handBack()}>{cw("handBack")}</button>
          : handbackError
            ? <button type="button" className="chip" onClick={() => void live.current?.handBack()}>{cw("retryHandback")}</button>
            : <button type="button" className="chip" disabled={!status?.enabled || status.quarantined || s?.busy || s?.stopping || s?.handingBack}
                onClick={() => void live.current?.takeOver()}>{cw(s?.handingBack ? "handingBack" : "takeOver")}</button>}
        {stop}
      </div>
      {stopFeedback}
      {s?.readError ? <p className="computer-read-error said bad" role="alert">
        {cw(shot ? "stalePicture" : "readFailed", { reason: computerWhy(s.readError) })}</p> : null}
      {status?.enabled && <div className="computer-picture" style={shot && sized ? { ["--computer-ratio" as string]: `${shot.width} / ${shot.height}` } : undefined}>
        {shot ? <img src={`data:${shot.media_type || "image/png"};base64,${shot.image_base64}`} alt={cw("picture")} width={sized ? shot.width : undefined} height={sized ? shot.height : undefined} />
          : <p>{cw("noPicture")}</p>}
        {shot && acceptingInput && <button type="button" className="computer-hit" tabIndex={-1} aria-label={cw("pictureClick")}
          onClick={(event) => {
            const point = pictureClick(event, event.currentTarget.getBoundingClientRect(), shot)
            if (point) send("click", point)
          }} />}
      </div>}
      {controlling && shot && <>
        <form className="computer-input" onSubmit={(event) => { event.preventDefault(); void sendText() }}>
          <input type="text" aria-label={cw("typeLabel")} value={text} autoComplete="off" autoCapitalize="off" autoCorrect="off" spellCheck={false}
            onChange={(e) => setText(e.target.value)} />
          <button type="submit" className="chip" disabled={!acceptingInput || !text}>{cw("send")}</button>
        </form>
        <div className="computer-input">
          <button type="button" className="chip" disabled={!acceptingInput} onClick={() => send("press_key", { key: "return" })}>{cw("enter")}</button>
          <button type="button" className="chip" disabled={!acceptingInput} onClick={() => send("press_key", { key: "tab" })}>{cw("tab")}</button>
          <button type="button" className="chip" disabled={!acceptingInput} onClick={() => send("press_key", { key: "delete" })}>{cw("backspace")}</button>
          <button type="button" className="chip" disabled={!acceptingInput || !sized} onClick={() => scroll("up")}>{cw("scrollUp")}</button>
          <button type="button" className="chip" disabled={!acceptingInput || !sized} onClick={() => scroll("down")}>{cw("scrollDown")}</button>
        </div>
      </>}
      {s?.actError ? <p className="said bad" role="alert">{computerFailure(s.actError, "actFailed")}</p> : null}
      {handbackError ? <p className="said bad" role="alert">{cw("handbackFailed", { reason: computerWhy(handbackError) })}</p> : null}
    </>}
  </section>
}

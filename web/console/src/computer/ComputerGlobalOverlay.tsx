import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from "react"
import { useNow } from "../reads/hooks.js"
import { computerApi, type ComputerApprovalDecision, type ComputerApprovalRequest } from "./api.js"
import { ComputerPanel } from "./ComputerPanel.js"
import { useComputerMachine } from "./machine.js"
import { ComputerOverlay, type OverlayState } from "./overlay.js"
import { auditOpWord, cw, computerWhy } from "./words.js"
import "./computer.css"

/** The approval dialog and the floating picture, on every page, for the machine this console shows. */
export function ComputerGlobalOverlay() {
  const machine = useComputerMachine()
  const [state, setState] = useState<OverlayState | null>(null)
  const overlay = useRef<ComputerOverlay | null>(null)
  const [panelOpen, setPanelOpen] = useState(false)

  useEffect(() => {
    const model = new ComputerOverlay(computerApi(machine.fetch), (next) => { if (overlay.current === model) setState(next) })
    overlay.current = model
    setState(model.state)
    setPanelOpen(false)
    const visibility = () => model.setVisible(document.visibilityState !== "hidden")
    document.addEventListener("visibilitychange", visibility)
    visibility()
    model.start()
    return () => {
      document.removeEventListener("visibilitychange", visibility)
      overlay.current = null
      model.close()
      setState(null)
    }
  }, [machine])

  const status = state?.status ?? null
  const pending = status?.pending_approval ?? null
  return <>
    {pending && state && <ComputerApprovalModal key={pending.id} pending={pending} busy={state.deciding} error={state.decideError}
      onDecide={(decision) => void overlay.current?.decide(decision)} />}
    {!pending && status?.holder && !status.stopped && state && <ComputerFloatingMonitor state={state}
      onCollapse={(collapsed) => overlay.current?.setCollapsed(collapsed)}
      onStop={() => void overlay.current?.stop()} onTakeOver={() => setPanelOpen(true)} />}
    {panelOpen && <div className="computer-float-panel" role="dialog" aria-label={cw("floatPanelLabel")}>
      <ComputerPanel open fetchFn={machine.fetch} onClose={() => setPanelOpen(false)} />
    </div>}
  </>
}

function secondsLeft(expiresAt: string, now: number): number {
  const at = Date.parse(expiresAt)
  return Number.isFinite(at) ? Math.max(0, Math.ceil((at - now) / 1000)) : 0
}

export function ComputerApprovalModal({ pending, busy, error, onDecide }: {
  pending: ComputerApprovalRequest; busy: boolean; error: unknown; onDecide: (decision: ComputerApprovalDecision) => void
}) {
  const seconds = secondsLeft(pending.expires_at, useNow(1000))
  const primary = useRef<HTMLButtonElement>(null)
  useEffect(() => { primary.current?.focus() }, [])
  const kind = cw(pending.actor_kind === "bot" ? "approvalKindBot" : "approvalKindSession")
  const name = pending.actor_name || pending.actor_id.slice(0, 8)
  const target = [pending.app, pending.window_id].filter(Boolean).join(" · ")
  return <div className="computer-approval-backdrop">
    <div className="computer-approval" role="dialog" aria-modal="true" aria-labelledby="computer-approval-title" aria-busy={busy || undefined}>
      <h2 id="computer-approval-title">{cw("approvalTitle")}</h2>
      <p>{cw("approvalWho", { name, kind })}</p>
      <p>{cw("approvalAction", { action: auditOpWord(pending.tool) })}</p>
      {target && <p className="computer-approval-target">{cw("approvalTarget", { target })}</p>}
      <p className="computer-approval-countdown" role="timer" aria-live="off">{cw("approvalCountdown", { seconds })}</p>
      {error ? <p className="said bad" role="alert">{cw("approvalFailed", { reason: computerWhy(error) })}</p> : null}
      <div className="computer-approval-actions">
        <button ref={primary} type="button" className="chip primary" disabled={busy} onClick={() => onDecide("once")}>{cw("approvalOnce")}</button>
        <button type="button" className="chip" disabled={busy} onClick={() => onDecide("15m")}>{cw("approval15")}</button>
        <button type="button" className="chip" disabled={busy} onClick={() => onDecide("deny")}>{cw("approvalDeny")}</button>
      </div>
    </div>
  </div>
}

type Drag = { id: number; dx: number; dy: number }

export function ComputerFloatingMonitor({ state, onCollapse, onStop, onTakeOver }: {
  state: OverlayState; onCollapse: (collapsed: boolean) => void; onStop: () => void; onTakeOver: () => void
}) {
  const card = useRef<HTMLElement>(null)
  const drag = useRef<Drag | null>(null)
  const [at, setAt] = useState<{ x: number; y: number } | null>(null)
  const holder = state.status?.holder
  const name = holder?.display_name || (holder ? `${holder.kind} ${holder.id.slice(0, 8)}` : "")
  const preview = state.preview
  const screenLocked = !!state.status?.platform?.screen_locked

  const down = (event: ReactPointerEvent<HTMLElement>) => {
    if (window.innerWidth < 768 || event.button !== 0 || (event.target as HTMLElement).closest("button")) return
    const rect = card.current?.getBoundingClientRect()
    if (!rect) return
    drag.current = { id: event.pointerId, dx: event.clientX - rect.left, dy: event.clientY - rect.top }
    event.currentTarget.setPointerCapture(event.pointerId)
  }
  const move = (event: ReactPointerEvent<HTMLElement>) => {
    const d = drag.current
    const rect = card.current?.getBoundingClientRect()
    if (!d || d.id !== event.pointerId || !rect) return
    const x = Math.min(Math.max(0, event.clientX - d.dx), Math.max(0, window.innerWidth - rect.width))
    const y = Math.min(Math.max(0, event.clientY - d.dy), Math.max(0, window.innerHeight - rect.height))
    setAt({ x, y })
  }
  const up = (event: ReactPointerEvent<HTMLElement>) => {
    if (drag.current?.id !== event.pointerId) return
    drag.current = null
    if (event.currentTarget.hasPointerCapture(event.pointerId)) event.currentTarget.releasePointerCapture(event.pointerId)
  }
  const placed = at ? { left: at.x, top: at.y, right: "auto", bottom: "auto" } : undefined
  const stop = <button type="button" className="browser-stop computer-float-stop" disabled={state.stopping} aria-busy={state.stopping || undefined}
    onClick={onStop}>{cw("stop")}</button>
  const stopError = state.stopError ? <p className="said bad" role="alert">{cw("stopFailed", { reason: computerWhy(state.stopError) })}</p> : null

  return <aside ref={card} className={"computer-float" + (state.collapsed ? " collapsed" : "")} style={placed} aria-label={cw("floatUsing", { name })}>
    <header onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up}>
      <span className="computer-float-dot" aria-hidden="true" />
      <span className="computer-float-name">{cw("floatUsing", { name })}</span>
      {state.collapsed && stop}
      <button type="button" className="chip computer-float-toggle" aria-expanded={!state.collapsed}
        onClick={() => onCollapse(!state.collapsed)}>{cw(state.collapsed ? "floatExpand" : "floatCollapse")}</button>
    </header>
    {!state.collapsed && <>
      <div className="computer-float-frame">
        {screenLocked ? <p role="alert">{cw("screenLockedBanner")}</p>
          : preview ? <img src={`data:${preview.media_type || "image/png"};base64,${preview.image_base64}`} alt={cw("floatPicture")} />
            : <p>{cw("floatWaiting")}</p>}
      </div>
      {preview && <p className="computer-float-caption">{[auditOpWord(preview.op), preview.app].filter(Boolean).join(" · ")}</p>}
      <footer>
        {stop}
        <button type="button" className="chip" onClick={onTakeOver}>{cw("floatTakeOver")}</button>
      </footer>
    </>}
    {stopError}
  </aside>
}

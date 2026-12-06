import type * as W from "@clawdline/contract"
import { useLayoutEffect, useRef, useState } from "react"
import { bindNativeModalBackdrop } from "../modal-backdrop.js"
import { ControlIcon } from "../ui/ControlIcon.js"
import { afterSurfaceExit } from "./surface-motion"
import { BotMessageMarkdown } from "./BotMessageMarkdown"
import { exchangeWords } from "./exchange-words"
import { WorkIcon } from "./WorkIcon"
import { WorkResultCard } from "./WorkResultCard"
import { workLinkTone, type WorkEventView } from "./work-event"
import type { PeerDispatch } from "./chat-items"
import type { SourceClient } from "./client"
import type { Words } from "./words"
import "./ExchangePanel.css"
import "./work-event.css"

export type WorkPanelEvent = { message: W.ProjectAssistantMessage; view: WorkEventView }

/** Everything recorded about one dispatched task: live state and verification, the latest report, and each event in order. */
export function WorkPanel({ title, work, events, review, dispatch, source, language, timeFormat, onOpenWork, onClose, w }: {
  title: string; work?: W.ProjectAssistantWorkLink; events: readonly WorkPanelEvent[]
  review?: { text?: string; details?: string }; dispatch?: PeerDispatch; source?: SourceClient; language: string
  timeFormat: Intl.DateTimeFormat; onOpenWork?: (work: W.ProjectAssistantWorkLink, view?: "session") => void; onClose: () => void; w: Words
}) {
  const dialog = useRef<HTMLDialogElement>(null), close = useRef<HTMLButtonElement>(null)
  const [closing, setClosing] = useState(false)
  useLayoutEffect(() => {
    const previous = document.activeElement, node = dialog.current
    if (node) { bindNativeModalBackdrop(node); node.showModal() }
    close.current?.focus()
    return () => { node?.close(); if (previous instanceof HTMLElement && previous.isConnected) previous.focus({ preventScroll: true }) }
  }, [])
  useLayoutEffect(() => { if (closing && dialog.current) return afterSurfaceExit(dialog.current, onClose) }, [closing, onClose])
  const latest = [...events].reverse().find(event => event.view.kind === "report" || event.view.kind === "result")
  const at = (value: string | undefined) => {
    const time = value ? Date.parse(value) : NaN
    return Number.isFinite(time) ? <time dateTime={value}>{timeFormat.format(time)}</time> : <time/>
  }
  const dismiss = () => setClosing(true)
  const sep = exchangeWords(language).speakerSeparator
  return <dialog data-modal-dismiss="true" ref={dialog} className="pa-exchange-panel pa-work-panel" data-closing={closing || undefined} inert={closing}
    aria-label={title} onCancel={event => { event.preventDefault(); dismiss() }}>
    <header><h3><WorkIcon tone={work ? workLinkTone(work) : latest?.view.tone ?? "neutral"} size={18}/><span className="pa-work-panel-title">{title}</span></h3>
      <button className="pa-circle" ref={close} type="button" onClick={dismiss} aria-label={w.close}><ControlIcon name="close"/></button></header>
    <div className="pa-exchange-scroll pa-work-panel-scroll">
      {work && <WorkResultCard work={work} review={review} dispatch={dispatch} language={language} w={w} source={source} onOpen={onOpenWork}/>}
      <section className="pa-work-panel-section">
        <h4>{w.workPanelLatest}{latest?.view.label ? ` · ${latest.view.label}` : ""}</h4>
        {latest?.view.summary ? <BotMessageMarkdown text={latest.view.summary} w={w}/> : <p className="pa-work-panel-empty">{w.workPanelNoReport}</p>}
        {!!latest?.view.files.length && <p className="pa-work-panel-files">{w.workPanelReportFiles}{sep}{latest.view.files.join(" · ")}</p>}
        {latest?.view.keep && <p className="pa-work-panel-files">{w.workKeepSession}{sep}{latest.view.keep}</p>}
      </section>
      <section className="pa-work-panel-section">
        <h4>{w.workPanelTimeline}</h4>
        <ol className="pa-work-timeline">
          {work?.started_at && <li>{at(work.started_at)}<WorkIcon tone="queued"/><span>{w.workPanelDispatched}</span></li>}
          {events.map(({ message, view }) => <li key={message.id}>{at(message.at)}<WorkIcon tone={view.tone}/><span>{view.label || view.title}</span></li>)}
        </ol>
      </section>
    </div>
  </dialog>
}

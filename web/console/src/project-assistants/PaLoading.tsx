import { useEffect, useState } from "react"
import "../loading-skeleton.css"
import { showAfter, SkeletonDelayMs } from "./loading"

/** True once `waiting` has lasted `delay`; false again as soon as it stops. */
export function useShowAfter(waiting: boolean, delay = SkeletonDelayMs): boolean {
  const [shown, setShown] = useState(false)
  useEffect(() => {
    const gate = showAfter(delay, setShown)
    gate.set(waiting)
    return gate.stop
  }, [waiting, delay])
  return waiting && shown
}

/** Alternating reply and own-message shapes; only the label is readable, to assistive technology. */
const chatShapes: readonly { mine: boolean; widths: readonly number[] }[] = [
  { mine: false, widths: [82, 64, 46] },
  { mine: true, widths: [100, 58] },
  { mine: false, widths: [74, 52] },
  { mine: true, widths: [100] },
]

export function ChatSkeleton({ label }: { label: string }) {
  return <div className="pa-skeleton pa-chat-skeleton" role="status" data-loading-id="bots-chat">
    <span className="loading-skeleton-label">{label}</span>
    <div aria-hidden="true">{chatShapes.map((shape, index) => <div className={`pa-skeleton-bubble${shape.mine ? " pa-skeleton-mine" : ""}`} key={index}>
      {shape.widths.map((width, line) => <i className="page-skeleton-line" key={line} style={{ width: `${width}%` }} />)}
    </div>)}</div>
  </div>
}

/** A page sheet: a heading, paragraphs and one picture block. Widths are fixed so the shape never jumps. */
const documentShape: readonly (number | "media" | "gap")[] = [
  92, 100, 96, 61, "gap", "media", "gap", 100, 94, 98, 72, "gap", 88, 100, 54,
]

/**
 * What an opening document looks like before its bytes arrive. Only the
 * status line is readable: what is opening, how far, and how to stop it.
 */
export function DocumentSkeleton(props: DocumentSkeletonProps) {
  return useShowAfter(true) ? <DocumentSkeletonView {...props} /> : null
}

type DocumentSkeletonProps = { label: string; progress: number; cancel?: string; onCancel?: () => void }

export function DocumentSkeletonView({ label, progress, cancel, onCancel }: DocumentSkeletonProps) {
  return <div className="pa-skeleton pa-document-skeleton" data-loading-id="bots-document">
    <div className="pa-document-sheet" aria-hidden="true">
      <i className="pa-document-progress" style={{ transform: `scaleX(${Math.min(progress, 100) / 100})` }} />
      <i className="page-skeleton-line pa-document-title" />
      <i className="page-skeleton-line pa-document-subtitle" />
      {documentShape.map((part, index) => part === "gap" ? <span className="pa-document-gap" key={index} />
        : part === "media" ? <i className="page-skeleton-line pa-document-media" key={index} />
        : <i className="page-skeleton-line" key={index} style={{ width: `${part}%` }} />)}
    </div>
    <div className="pa-document-status">
      <span role="status">{label}{progress > 0 && <span className="pa-document-percent"> {progress}%</span>}</span>
      {onCancel && cancel && <button type="button" onClick={onCancel}>{cancel}</button>}
    </div>
  </div>
}

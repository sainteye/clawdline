import { useLayoutEffect, useRef, useState } from "react"
import { bindNativeModalBackdrop } from "../modal-backdrop.js"
import { BotMessageMarkdown } from "./BotMessageMarkdown"
import type { Words } from "./words"

// The phone breakpoint shared with background-tasks.css: there a long brief
// opens in a sheet; a wider panel expands it in place.
const PHONE = "(max-width: 700px)"

/** The task a background thread was given, shown as the first entry of its
 * timeline: rendered Markdown, clipped to a few lines until asked for. */
export function ThreadBrief({ text, w }: { text: string; w: Words }) {
  const body = useRef<HTMLDivElement>(null)
  const more = useRef<HTMLButtonElement>(null)
  const dialog = useRef<HTMLDialogElement>(null)
  const [clipped, setClipped] = useState(false)
  const [expanded, setExpanded] = useState(false)
  const [sheet, setSheet] = useState(false)

  useLayoutEffect(() => {
    const node = body.current
    if (!node || expanded) return
    const measure = () => setClipped(node.scrollHeight - node.clientHeight > 1)
    measure()
    if (typeof ResizeObserver === "undefined") return
    const observer = new ResizeObserver(measure)
    observer.observe(node)
    return () => observer.disconnect()
  }, [text, expanded])

  useLayoutEffect(() => {
    const node = dialog.current
    if (!sheet || !node) return
    const opener = more.current
    bindNativeModalBackdrop(node)
    node.showModal()
    return () => {
      node.close()
      opener?.focus({ preventScroll: true })
    }
  }, [sheet])

  const open = () => {
    if (window.matchMedia?.(PHONE).matches) setSheet(true)
    else setExpanded(true)
  }
  return <article className="pa-thread-brief" data-expanded={expanded || undefined} data-clipped={(clipped && !expanded) || undefined}>
    <h3 className="pa-thread-brief-label">{w.backgroundBrief}</h3>
    <div ref={body} className="pa-thread-brief-body"><BotMessageMarkdown text={text} w={w}/></div>
    {(clipped || expanded) && <button ref={more} type="button" className="pa-thread-brief-more" aria-expanded={expanded}
      onClick={expanded ? () => setExpanded(false) : open}>{expanded ? w.backgroundBriefLess : w.backgroundBriefMore}</button>}
    {sheet && <dialog ref={dialog} className="pa-thread-brief-sheet" aria-label={w.backgroundBrief} data-modal-dismiss="true"
      onCancel={event => { event.preventDefault(); setSheet(false) }}>
      <header>
        <h2>{w.backgroundBrief}</h2>
        <button type="button" className="pa-circle" aria-label={w.close} title={w.close} onClick={() => setSheet(false)}>
          <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true"><path d="M4 4l8 8M12 4l-8 8"/></svg>
        </button>
      </header>
      <div className="pa-thread-brief-sheet-body"><BotMessageMarkdown text={text} w={w}/></div>
    </dialog>}
  </article>
}

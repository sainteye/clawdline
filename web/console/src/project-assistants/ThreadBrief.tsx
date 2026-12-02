import { useId, useLayoutEffect, useRef, useState } from "react"
import { bindNativeModalBackdrop } from "../modal-backdrop.js"
import { BotMessageMarkdown } from "./BotMessageMarkdown"
import { plainPreview } from "./session-report"
import type { Words } from "./words"

// The card only ever shows two clamped lines; this keeps its spoken description short too.
const previewChars = 240

/** The task a background thread was given, shown as the first entry of its
 * timeline: a small card with a plain preview that opens the full Markdown in
 * a dialog at every width, so the card itself never scrolls or expands. */
export function ThreadBrief({ text, w }: { text: string; w: Words }) {
  const opener = useRef<HTMLButtonElement>(null)
  const dialog = useRef<HTMLDialogElement>(null)
  const [open, setOpen] = useState(false)
  const id = useId()

  useLayoutEffect(() => {
    const node = dialog.current
    if (!open || !node) return
    const back = opener.current
    bindNativeModalBackdrop(node)
    node.showModal()
    return () => {
      node.close()
      back?.focus({ preventScroll: true })
    }
  }, [open])

  const chars = Array.from(plainPreview(text))
  const preview = chars.length > previewChars ? chars.slice(0, previewChars).join("") + "…" : chars.join("")
  return <div className="pa-thread-brief-slot">
    <button ref={opener} type="button" className="pa-thread-brief" aria-haspopup="dialog" title={w.backgroundBriefMore}
      // Named by its label alone; the long preview is read as its description, not as the button name.
      aria-labelledby={`${id}-label`} aria-describedby={`${id}-preview`} onClick={() => setOpen(true)}>
      <span className="pa-thread-brief-text">
        <span id={`${id}-label`} className="pa-thread-brief-label">{w.backgroundBrief}</span>
        <span id={`${id}-preview`} className="pa-thread-brief-preview">{preview}</span>
      </span>
      <svg className="pa-thread-brief-chevron" viewBox="0 0 12 12" width="12" height="12" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="m4.5 2.5 3.5 3.5-3.5 3.5"/></svg>
    </button>
    {open && <dialog ref={dialog} className="pa-thread-brief-sheet" aria-label={w.backgroundBrief} data-modal-dismiss="true"
      onCancel={event => { event.preventDefault(); setOpen(false) }}
      // Esc closes only the dialog: the thread panel around it treats Esc as "back to the chat".
      onKeyDown={event => { if (event.key === "Escape") event.stopPropagation() }}>
      <header>
        <h2>{w.backgroundBrief}</h2>
        <button type="button" className="pa-circle" aria-label={w.close} title={w.close} onClick={() => setOpen(false)}>
          <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true"><path d="M4 4l8 8M12 4l-8 8"/></svg>
        </button>
      </header>
      <div className="pa-thread-brief-sheet-body"><BotMessageMarkdown text={text} w={w}/></div>
    </dialog>}
  </div>
}

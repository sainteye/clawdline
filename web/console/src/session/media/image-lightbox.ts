// The picture preview's modal behavior, kept independent of layout so it runs without a browser.
//
// It also owns the zoom, because a picture the reader cannot enlarge is a picture they cannot
// read: `index.html` turns the browser's own pinch off for the whole page, so the gesture has to
// be answered here or nowhere. `image-zoom.ts` holds the arithmetic; this file only translates
// four kinds of input into it — two fingers, one finger twice, one finger dragged, and a wheel —
// plus the one existing behavior that translation can break: the press on the backdrop that
// closes the preview.
//
// Every write to a presentational property asks whether the node has one. The suite drives this
// with stand-in nodes carrying only what the behavior under test needs, and a stand-in with no
// `style` should be a lightbox that cannot be zoomed rather than a TypeError.
import { createImageZoom, usableLength, type ImageZoom, type ZoomGeometry } from "./image-zoom.ts"

// A finger may wander this far and still have been a tap; two taps may be this far apart in space
// and time and still have been one double tap. A thumb on a phone is generous, so these are too.
const TAP_SLOP = 12
const DOUBLE_TAP_SLOP = 40
const TAP_MILLISECONDS = 320
// A wheel that reports in lines rather than pixels (Firefox), read as pixels, zooms by a factor of
// sixteen per notch.
const WHEEL_LINE_PIXELS = 16
// A mouse notch is 100 or so; a trackpad pinch step is single digits with `ctrlKey` set.
const WHEEL_ZOOM_RATE = 0.0025
const PINCH_ZOOM_RATE = 0.012

interface Point { x: number; y: number }
interface Tap extends Point { at: number; on?: EventTarget | null }

/** What `open` and `close` do to the preview; `open` takes the trigger to return focus to. */
export interface ImagePreview {
  open(trigger: Element, src: string, failed?: (() => void) | null): void
  close(): void
}

function stopGesture(event: Event | undefined): void {
  if (event && event.cancelable !== false && typeof event.preventDefault === "function") event.preventDefault()
}

function touchPoints(list: TouchList | undefined): Point[] {
  const points: Point[] = []
  for (let i = 0; list && i < list.length; i += 1) points.push({ x: list[i].clientX, y: list[i].clientY })
  return points
}

const apart = (a: Point, b: Point) => Math.hypot(b.x - a.x, b.y - a.y)
const between = (a: Point, b: Point): Point => ({ x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 })

class Lightbox {
  readonly dialog: HTMLElement
  readonly image: HTMLImageElement
  readonly closeButton: HTMLElement
  readonly zoom: ImageZoom = createImageZoom()
  readonly clock: () => number
  // The window the picture moves inside, which is also what the pan bounds are measured against.
  // A stand-in dialog with no frame inside it falls back to itself and simply never measures.
  readonly frame: HTMLElement
  previous: Element | null = null
  onImageError: (() => void) | null = null
  measured: ZoomGeometry | null = null
  pinch: { span: number; scale: number; middle: Point } | null = null // two fingers
  finger: Point | null = null // one finger: where it last was
  drag: Point | null = null // one held pointer button
  tap: Tap | null = null // a tap in progress
  lastTap: Tap | null = null // the last completed tap, waiting to be half of a double one
  // Where the press underway began, and whether it has travelled far enough to stop being a press.
  // The question is travel, not effect: a picture with no vertical travel moves nothing on a
  // vertical drag, and that release on the backdrop must still not close the preview.
  press: Point | null = null
  moved = false
  controlsTap: ReturnType<typeof setTimeout> | null = null
  controlsBeforeClick = true

  constructor(dialog: HTMLElement, image: HTMLImageElement, closeButton: HTMLElement, now?: () => number) {
    this.dialog = dialog
    this.image = image
    this.closeButton = closeButton
    this.clock = now ?? (() => Date.now())
    this.frame = dialog.querySelector?.<HTMLElement>(".image-lightbox-frame") || dialog
    dialog.setAttribute("tabindex", "-1")
  }

  cancelControlsTap(): void {
    if (this.controlsTap !== null) clearTimeout(this.controlsTap)
    this.controlsTap = null
  }

  controlsHidden(): boolean {
    return !!this.dialog.dataset && this.dialog.dataset.controlsHidden === "true"
  }

  showControls(visible: boolean): void {
    if (this.dialog.dataset) this.dialog.dataset.controlsHidden = visible ? "false" : "true"
    // Do not leave keyboard focus on a control that has just become invisible.
    if (!visible && this.dialog.focus) this.dialog.focus({ preventScroll: true })
  }

  toggleControlsAfterTap(): void {
    this.cancelControlsTap()
    // Wait for a possible second tap: zooming must not toggle the controls as well.
    this.controlsTap = setTimeout(() => {
      this.controlsTap = null
      if (!this.dialog.hidden) this.showControls(this.controlsHidden())
    }, TAP_MILLISECONDS)
  }

  pressBegan(x: number, y: number): void {
    this.press = { x, y }
    this.moved = false
  }

  pressReached(x: number, y: number): void {
    if (this.press && apart({ x, y }, this.press) > TAP_SLOP) this.moved = true
  }

  setFlag(name: string, value: boolean): void {
    if (this.image.dataset) this.image.dataset[name] = value ? "true" : "false"
  }

  draw(): void {
    const view = this.zoom.state()
    if (this.image.style) this.image.style.transform = `translate(${view.x}px, ${view.y}px) scale(${view.scale})`
    this.setFlag("zoomed", this.zoom.zoomed())
    this.setFlag("pannable", this.zoom.canPan())
  }

  // A very tall screenshot is unreadable when `contain` shrinks all of it into the frame. Give
  // those images their intrinsic, width-bounded height so one finger can read downward.
  chooseReadingLayout(): boolean {
    const box = this.frame.getBoundingClientRect ? this.frame.getBoundingClientRect() : null
    const sourceWidth = Number(this.image.naturalWidth) || 0
    const sourceHeight = Number(this.image.naturalHeight) || 0
    const width = box && usableLength(box.width) && usableLength(sourceWidth) ? Math.min(sourceWidth, box.width) : 0
    const height = width && usableLength(sourceHeight) ? (width * sourceHeight) / sourceWidth : 0
    const longPreview = !!(box && usableLength(box.height) && height > box.height + 1)
    this.setFlag("longPreview", longPreview)
    return longPreview
  }

  // Only the double tap animates: it is a jump the reader did not choose the path of. A pinch and
  // a wheel are followed continuously, and a transition there arrives where the fingers were.
  animate(wanted: boolean): void {
    this.setFlag("zoomAnimate", wanted)
  }

  // Measured at the start of a gesture, when the layout read is certainly free, rather than on a
  // resize: no window is needed, and an orientation change is picked up by the next gesture.
  relayout(): void {
    const box = this.frame.getBoundingClientRect ? this.frame.getBoundingClientRect() : null
    this.measured = box ? {
      frame: { left: box.left, top: box.top, width: box.width, height: box.height },
      // `offsetWidth` ignores the transform: the picture's size at scale 1 while it is enlarged.
      content: { width: this.image.offsetWidth, height: this.image.offsetHeight },
      natural: { width: this.image.naturalWidth, height: this.image.naturalHeight },
    } : null
    this.zoom.layout(this.measured)
  }

  forgetGesture(): void {
    this.pinch = null
    this.finger = null
    this.drag = null
    this.tap = null
    this.lastTap = null
    this.press = null
  }

  close = (): void => {
    if (this.dialog.hidden) return
    this.cancelControlsTap()
    this.dialog.hidden = true
    this.image.removeAttribute("src")
    this.zoom.reset()
    this.measured = null
    this.forgetGesture()
    this.moved = false
    this.animate(false)
    this.draw()
    const restore = this.previous as HTMLElement | null
    this.previous = null
    this.onImageError = null
    if (restore && restore.focus) restore.focus({ preventScroll: true })
  }

  open = (trigger: Element, src: string, failed?: (() => void) | null): void => {
    this.cancelControlsTap()
    this.showControls(true)
    this.previous = trigger
    this.onImageError = failed || null
    // Before the source: the reader must not be handed the last picture's magnification for
    // however long it takes the new bytes to arrive.
    this.zoom.reset()
    this.measured = null
    this.setFlag("longPreview", false)
    this.setFlag("pannable", false)
    this.animate(false)
    this.draw()
    this.image.src = src
    this.dialog.hidden = false
    this.closeButton.focus()
  }

  /* ---- two fingers, one finger, and a finger twice ---------------------- */

  onTouchStart = (event: TouchEvent): void => {
    if (this.dialog.hidden) return
    this.cancelControlsTap()
    this.animate(false)
    this.relayout()
    const touches = touchPoints(event.touches)
    if (touches.length >= 2) {
      // Two fingers are never a press, whatever they go on to do to the picture.
      this.press = null
      this.moved = true
      this.pinch = { span: apart(touches[0], touches[1]), scale: this.zoom.state().scale, middle: between(touches[0], touches[1]) }
      this.finger = null
      this.tap = null
      stopGesture(event)
      return
    }
    this.pinch = null
    this.finger = touches.length === 1 ? { x: touches[0].x, y: touches[0].y } : null
    this.tap = this.finger ? { x: this.finger.x, y: this.finger.y, at: this.clock(), on: event.target } : null
    if (this.finger) this.pressBegan(this.finger.x, this.finger.y)
  }

  pinchMove(event: TouchEvent, touches: Point[], pinch: NonNullable<Lightbox["pinch"]>): void {
    const middle = between(touches[0], touches[1])
    const span = apart(touches[0], touches[1])
    // Anchored on where the middle *was*: this step's scale keeps the held point still and the pan
    // that follows carries it to where the fingers moved. Anchoring on the new middle makes the
    // two corrections cancel, and a pinch dragged across the screen zooms without moving.
    let changed = pinch.span > 0 && this.zoom.scaleTo(pinch.scale * (span / pinch.span), pinch.middle.x, pinch.middle.y)
    if (this.zoom.panBy(middle.x - pinch.middle.x, middle.y - pinch.middle.y)) changed = true
    pinch.middle = middle
    this.tap = null
    if (changed) this.draw()
    stopGesture(event)
  }

  onTouchMove = (event: TouchEvent): void => {
    if (this.dialog.hidden) return
    const touches = touchPoints(event.touches)
    if (this.pinch && touches.length >= 2) { this.pinchMove(event, touches, this.pinch); return }
    const finger = this.finger
    if (!finger || touches.length !== 1) return
    const dx = touches[0].x - finger.x
    const dy = touches[0].y - finger.y
    this.pressReached(touches[0].x, touches[0].y)
    if (this.tap && apart(touches[0], this.tap) > TAP_SLOP) this.tap = null
    finger.x = touches[0].x
    finger.y = touches[0].y
    // A fitted picture has nowhere to go; taking the event anyway would take it from the page.
    if (!this.zoom.canPan()) return
    if (this.zoom.panBy(dx, dy)) this.draw()
    stopGesture(event)
  }

  /** Whether a finished touch was a tap on the picture or its frame. */
  tapOnPicture(ended: Point | null, candidate: Tap | null): ended is Point {
    if (!ended || !candidate || this.clock() - candidate.at > TAP_MILLISECONDS) return false
    if (apart(ended, candidate) > TAP_SLOP || candidate.on === this.closeButton) return false
    return candidate.on === this.image || candidate.on === this.frame
  }

  onTouchEnd = (event: TouchEvent): void => {
    if (this.dialog.hidden) return
    const remaining = touchPoints(event.touches)
    if (remaining.length >= 2) return
    if (remaining.length === 1) {
      // A pinch that has lost a finger becomes a drag from where the remaining finger is.
      this.pinch = null
      this.finger = { x: remaining[0].x, y: remaining[0].y }
      this.tap = null
      return
    }
    this.pinch = null
    this.finger = null
    this.press = null
    const ended = touchPoints(event.changedTouches)[0] || null
    const candidate = this.tap
    this.tap = null
    if (!this.tapOnPicture(ended, candidate)) { this.lastTap = null; return }
    const last = this.lastTap
    if (last && this.clock() - last.at <= TAP_MILLISECONDS && apart(ended, last) <= DOUBLE_TAP_SLOP) {
      this.lastTap = null
      this.cancelControlsTap()
      this.moved = true
      this.relayout()
      this.animate(true)
      this.zoom.toggle(ended.x, ended.y)
      this.draw()
      // The second tap is the gesture: without this the browser synthesises a click on the
      // backdrop and closes the preview the reader has just enlarged.
      stopGesture(event)
      return
    }
    this.lastTap = { x: ended.x, y: ended.y, at: this.clock() }
    this.toggleControlsAfterTap()
    // Touch taps own the double-tap clock; suppress the synthetic mouse click/dblclick.
    stopGesture(event)
  }

  onTouchCancel = (): void => {
    this.cancelControlsTap()
    this.pinch = null
    this.finger = null
    this.press = null
    this.tap = null
    this.lastTap = null
  }

  /* ---- a wheel, a trackpad, and a held mouse button --------------------- */

  onWheel = (event: WheelEvent): void => {
    if (this.dialog.hidden) return
    this.cancelControlsTap()
    // Before anything is decided: a wheel that reaches the page scrolls the transcript behind.
    stopGesture(event)
    this.animate(false)
    this.relayout()
    const page = this.measured?.frame?.height || 1
    const step = event.deltaMode === 1 ? WHEEL_LINE_PIXELS : event.deltaMode === 2 ? page : 1
    const rate = event.ctrlKey ? PINCH_ZOOM_RATE : WHEEL_ZOOM_RATE
    // Exponential, so a notch in and a notch out are the same size wherever the reader is.
    const factor = Math.exp(-(Number(event.deltaY) || 0) * step * rate)
    if (this.zoom.scaleBy(factor, event.clientX, event.clientY)) this.draw()
  }

  onPointerDown = (event: PointerEvent): void => {
    // A finger also arrives through the touch handlers; answering both drags twice as far.
    if (this.dialog.hidden || event.pointerType === "touch") return
    // Before the picture is asked whether it can move: a sweep across a fitted picture is still
    // not a press on what is behind it.
    this.cancelControlsTap()
    this.pressBegan(event.clientX, event.clientY)
    this.animate(false)
    this.relayout()
    if (!this.zoom.canPan()) return
    this.drag = { x: event.clientX, y: event.clientY }
    this.setFlag("panning", true)
  }

  onPointerMove = (event: PointerEvent): void => {
    if (this.dialog.hidden) return
    this.pressReached(event.clientX, event.clientY)
    const drag = this.drag
    if (!drag) return
    const dx = event.clientX - drag.x
    const dy = event.clientY - drag.y
    drag.x = event.clientX
    drag.y = event.clientY
    if (this.zoom.panBy(dx, dy)) this.draw()
  }

  onPointerUp = (): void => {
    // The press ends here rather than at the click, so a pointer wandering between two presses
    // cannot arm the guard against the second one.
    this.press = null
    if (!this.drag) return
    this.drag = null
    this.setFlag("panning", false)
  }

  onDoubleClick = (event: MouseEvent): void => {
    if (this.dialog.hidden) return
    this.cancelControlsTap()
    // A native double-click interval can exceed ours; undo a toggle the first click made.
    this.showControls(this.controlsBeforeClick)
    stopGesture(event)
    this.moved = true
    this.animate(true)
    this.relayout()
    this.zoom.toggle(event.clientX, event.clientY)
    this.draw()
  }

  onClick = (event: MouseEvent): void => {
    // A press that travelled is not a press on the backdrop, whatever the browser decides the
    // click's target was: dragging an enlarged picture onto its padding must not close it.
    if (this.moved) { this.moved = false; return }
    if (event.target === this.dialog) { this.close(); return }
    if (event.target !== this.image && event.target !== this.frame) return
    if (event.detail > 1) { this.cancelControlsTap(); return }
    this.controlsBeforeClick = !this.controlsHidden()
    this.toggleControlsAfterTap()
  }

  // The size of the picture is not known until the bytes are, and every bound depends on it.
  onLoad = (): void => {
    const longPreview = this.chooseReadingLayout()
    this.relayout()
    if (longPreview) this.zoom.alignTop()
    this.draw()
  }

  onError = (): void => {
    if (this.onImageError) this.onImageError()
    this.close()
  }

  onKeyDown = (event: KeyboardEvent): void => {
    if (this.dialog.hidden) return
    if (event.key === "Tab") {
      this.cancelControlsTap()
      this.showControls(true)
    }
    if (event.key !== "Escape") return
    event.preventDefault()
    event.stopPropagation()
    this.close()
  }

  bind(doc: Document): void {
    this.closeButton.addEventListener("click", this.close)
    this.dialog.addEventListener("click", this.onClick)
    // Not passive: these must be able to refuse the browser's own handling of the gesture.
    this.dialog.addEventListener("wheel", this.onWheel, { passive: false })
    this.dialog.addEventListener("touchstart", this.onTouchStart, { passive: false })
    this.dialog.addEventListener("touchmove", this.onTouchMove, { passive: false })
    this.dialog.addEventListener("touchend", this.onTouchEnd, { passive: false })
    this.dialog.addEventListener("touchcancel", this.onTouchCancel)
    this.dialog.addEventListener("pointerdown", this.onPointerDown)
    // On the document: a drag that leaves the picture, or ends over browser chrome, is still it.
    doc.addEventListener("pointermove", this.onPointerMove)
    doc.addEventListener("pointerup", this.onPointerUp)
    doc.addEventListener("pointercancel", this.onPointerUp)
    this.image.addEventListener("dblclick", this.onDoubleClick)
    this.image.addEventListener("load", this.onLoad)
    this.image.addEventListener("error", this.onError)
    doc.addEventListener("keydown", this.onKeyDown, true)
  }
}

export function createImageLightbox(
  dialog: HTMLElement,
  image: HTMLImageElement,
  closeButton: HTMLElement,
  doc: Document = document,
  options: { now?: () => number } = {},
): ImagePreview {
  const box = new Lightbox(dialog, image, closeButton, typeof options.now === "function" ? options.now : undefined)
  box.bind(doc)
  return { open: box.open, close: box.close }
}

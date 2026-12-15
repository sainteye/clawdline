import { useEffect, useRef, useState, type ReactNode } from "react"
import "./image-zoom-stage.css"

/** How big the picture is drawn relative to its fit size, and how far its center is from the box's center. */
export type ZoomState = { scale: number; x: number; y: number }
type Point = { x: number; y: number }
const FIT: ZoomState = { scale: 1, x: 0, y: 0 }
// Codync's viewer: up to 8× the fit size, and a double tap goes to 2.5× (apps/desktop/src/renderer/lib/image-zoom.ts:16-18).
// A wide picture fit to a phone is far below its own size, so it may also reach twice its own pixels.
const MAX_FIT_SCALE = 8, OWN_SIZE_SCALE = 2, DOUBLE_TAP_SCALE = 2.5, KEY_STEP = 1.25
// A pinch past either end gives way a little and springs back on release.
const STRETCH = 0.3
const TAP_SLOP = 10, DOUBLE_TAP_MS = 300, DOUBLE_TAP_SLOP = 40

const limit = (value: number, low: number, high: number) => Math.min(Math.max(value, low), high)

interface StageMetrics {
  box: { width: number; height: number }
  picture: { width: number; height: number }
  max: number
  center: (x: number, y: number) => Point
}

function measureStage(box: HTMLElement, img: HTMLImageElement | null): StageMetrics {
  const rect = box.getBoundingClientRect()
  const size = { width: img?.offsetWidth ?? 0, height: img?.offsetHeight ?? 0 }
  const own = img && size.width > 0 ? img.naturalWidth / size.width : 1
  return {
    box: { width: box.clientWidth, height: box.clientHeight },
    picture: size,
    max: Math.max(MAX_FIT_SCALE, own * OWN_SIZE_SCALE),
    center: (x: number, y: number): Point => ({ x: x - rect.left - rect.width / 2, y: y - rect.top - rect.height / 2 }),
  }
}

function clampZoom(z: ZoomState, m: StageMetrics, stretch = false): ZoomState {
  let scale = z.scale
  if (stretch) {
    if (scale < 1) scale = 1 - (1 - scale) * STRETCH
    else if (scale > m.max) scale = m.max + (scale - m.max) * STRETCH
  } else {
    scale = limit(scale, 1, m.max)
  }
  const reach = (boxSide: number, side: number) => Math.max(0, (side * scale - boxSide) / 2)
  const rx = reach(m.box.width, m.picture.width), ry = reach(m.box.height, m.picture.height)
  return { scale, x: limit(z.x, -rx, rx) || 0, y: limit(z.y, -ry, ry) || 0 }
}

function zoomByPoint(z: ZoomState, factor: number, at: Point, m: StageMetrics, stretch = false): ZoomState {
  const scale = stretch ? z.scale * factor : limit(z.scale * factor, 1, m.max)
  const ratio = scale / z.scale
  return clampZoom({ scale, x: at.x - (at.x - z.x) * ratio, y: at.y - (at.y - z.y) * ratio }, m, stretch)
}

interface ZoomController {
  picture: () => HTMLImageElement | null
  measure: () => StageMetrics
  shown: () => ZoomState
  wanted: () => ZoomState
  setWanted: (next: ZoomState) => void
  draw: (next: ZoomState, animate?: boolean) => void
  set: (next: ZoomState, animate?: boolean) => void
  settle: () => void
  reset: () => void
  toggle: (at: Point) => void
  close: () => void
}

function createZoomController(box: HTMLElement, onClose: () => void): ZoomController {
  // What the finger has asked for (may be past the limits mid-pinch) and what is drawn.
  let wanted: ZoomState = FIT, shown: ZoomState = FIT
  const picture = () => box.querySelector("img")
  const measure = () => measureStage(box, picture())
  const draw = (next: ZoomState, animate = false) => {
    const img = picture()
    shown = next
    box.toggleAttribute("data-zoomed", next.scale > 1.001)
    if (!img) return
    img.toggleAttribute("data-animate", animate)
    img.style.transform = next.scale === 1 && next.x === 0 && next.y === 0 ? "" : `translate(${next.x}px,${next.y}px) scale(${next.scale})`
    img.dataset.scale = next.scale.toFixed(3)
  }
  const set = (next: ZoomState, animate = false) => { wanted = next; draw(next, animate) }
  // Released: whatever stretched past a limit springs back inside it.
  const settle = () => {
    const m = measure(), back = clampZoom(shown, m)
    if (back.scale !== shown.scale || back.x !== shown.x || back.y !== shown.y) set(back, true)
    else wanted = shown
  }
  const reset = () => { wanted = FIT; draw(FIT) }
  const toggle = (at: Point) => {
    const m = measure()
    set(shown.scale > 1.001 ? FIT : zoomByPoint(shown, DOUBLE_TAP_SCALE, m.center(at.x, at.y), m), true)
  }
  return {
    picture, measure,
    shown: () => shown,
    wanted: () => wanted,
    setWanted: (next: ZoomState) => { wanted = next },
    draw, set, settle, reset, toggle,
    close: onClose,
  }
}

function isImageTarget(target: EventTarget | null): boolean {
  if (!target) return false
  if (typeof HTMLImageElement !== "undefined" && target instanceof HTMLImageElement) return true
  return (target as { tagName?: string }).tagName === "IMG"
}

function bindPointerGestures(box: HTMLElement, ctrl: ZoomController, pointers: Map<number, Point>): () => void {
  let press: { x: number; y: number; target: EventTarget | null } | null = null
  let multi = false
  let lastTap: { x: number; y: number; at: number } | null = null

  const down = (e: PointerEvent) => {
    if (e.pointerType === "mouse" && e.button !== 0) return
    if (!ctrl.picture()) return
    try { box.setPointerCapture(e.pointerId) } catch { /* a synthetic pointer cannot be captured */ }
    pointers.set(e.pointerId, { x: e.clientX, y: e.clientY })
    if (pointers.size === 1) {
      press = { x: e.clientX, y: e.clientY, target: e.target }
      multi = false
      const current = ctrl.shown()
      ctrl.setWanted(current)
      ctrl.draw(current)
    } else {
      multi = true
    }
  }
  const move = (e: PointerEvent) => {
    if (!pointers.has(e.pointerId)) return
    if (e.pointerType === "mouse" && e.buttons === 0) { pointers.delete(e.pointerId); return }
    const before = [...pointers.values()]
    pointers.set(e.pointerId, { x: e.clientX, y: e.clientY })
    const after = [...pointers.values()], m = ctrl.measure()
    if (press && Math.hypot(e.clientX - press.x, e.clientY - press.y) > TAP_SLOP) press = null
    if (after.length >= 2) {
      const [a0, b0] = before, [a1, b1] = after
      const from = Math.hypot(a0.x - b0.x, a0.y - b0.y), to = Math.hypot(a1.x - b1.x, a1.y - b1.y)
      const o0 = { x: (a0.x + b0.x) / 2, y: (a0.y + b0.y) / 2 }, o1 = { x: (a1.x + b1.x) / 2, y: (a1.y + b1.y) / 2 }
      const zoomed = zoomByPoint(ctrl.wanted(), from > 0 ? to / from : 1, m.center(o0.x, o0.y), m, true)
      const nextWanted = { ...zoomed, x: zoomed.x + o1.x - o0.x, y: zoomed.y + o1.y - o0.y }
      ctrl.setWanted(nextWanted)
      ctrl.draw(clampZoom(nextWanted, m, true))
    } else if (after.length === 1 && !multi && ctrl.shown().scale > 1.001) {
      const current = ctrl.shown()
      ctrl.set(clampZoom({ ...current, x: current.x + after[0].x - before[0].x, y: current.y + after[0].y - before[0].y }, m))
    }
  }
  const up = (e: PointerEvent) => {
    if (!pointers.delete(e.pointerId)) return
    if (pointers.size > 0) return
    ctrl.settle()
    const tap = e.type === "pointerup" && press && !multi ? press : null
    press = null
    if (!tap) return
    const now = performance.now()
    if (lastTap && now - lastTap.at < DOUBLE_TAP_MS && Math.hypot(tap.x - lastTap.x, tap.y - lastTap.y) < DOUBLE_TAP_SLOP) {
      lastTap = null
      if (isImageTarget(tap.target) || ctrl.shown().scale > 1.001) ctrl.toggle(tap)
      return
    }
    lastTap = { x: tap.x, y: tap.y, at: now }
    // Only a tap on the empty stage at fit size closes; zoomed in, a stray tap never does.
    if (!isImageTarget(tap.target) && ctrl.shown().scale <= 1.001) ctrl.close()
  }

  box.addEventListener("pointerdown", down)
  box.addEventListener("pointermove", move)
  box.addEventListener("pointerup", up)
  box.addEventListener("pointercancel", up)
  return () => {
    box.removeEventListener("pointerdown", down)
    box.removeEventListener("pointermove", move)
    box.removeEventListener("pointerup", up)
    box.removeEventListener("pointercancel", up)
  }
}

const activeStages: HTMLElement[] = []

/**
 * Attach pinch, pan, double-tap, wheel, Safari gesture and keyboard zoom (+, -, 0)
 * directly to a stage element containing an <img>.
 */
export function attachImageZoom(box: HTMLElement, onClose: () => void, doc: Pick<Document, "addEventListener" | "removeEventListener"> = document): () => void {
  activeStages.push(box)
  const ctrl = createZoomController(box, onClose)
  const pointers = new Map<number, Point>()
  const unbindPointers = bindPointerGestures(box, ctrl, pointers)

  // Not a React handler: a trackpad pinch arrives as ctrl + wheel, and the page must not zoom with it.
  const wheel = (e: WheelEvent) => {
    if (!ctrl.picture()) return
    e.preventDefault()
    const m = ctrl.measure(), current = ctrl.shown()
    if (e.ctrlKey || e.metaKey) {
      const pixels = e.deltaMode === 1 ? e.deltaY * 16 : e.deltaMode === 2 ? e.deltaY * box.clientHeight : e.deltaY
      ctrl.set(zoomByPoint(current, Math.exp(-limit(pixels, -50, 50) * 0.01), m.center(e.clientX, e.clientY), m))
    } else if (current.scale > 1.001) {
      ctrl.set(clampZoom({ ...current, x: current.x - e.deltaX, y: current.y - e.deltaY }, m))
    }
  }
  // Safari's own pinch events: a trackpad sends only these. On a phone the pointers already handle two fingers.
  let gestureStart: ZoomState | null = null
  type Gesture = Event & { scale: number; clientX: number; clientY: number }
  const gesture = (e: Event) => {
    e.preventDefault()
    if (pointers.size > 0 || !ctrl.picture()) return
    const g = e as Gesture, m = ctrl.measure()
    if (e.type === "gesturestart") gestureStart = ctrl.shown()
    else if (e.type === "gesturechange" && gestureStart) ctrl.set(zoomByPoint(gestureStart, g.scale, m.center(g.clientX, g.clientY), m))
    else gestureStart = null
  }
  const key = (e: KeyboardEvent) => {
    if (activeStages.at(-1) !== box || e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || !ctrl.picture()) return
    const target = e.target as { isContentEditable?: boolean; tagName?: string } | null
    if (target && (target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(target.tagName ?? ""))) return
    const factor = e.key === "+" || e.key === "=" ? KEY_STEP : e.key === "-" ? 1 / KEY_STEP : null
    if (factor === null && e.key !== "0") return
    e.preventDefault()
    ctrl.set(factor === null ? FIT : zoomByPoint(ctrl.shown(), factor, { x: 0, y: 0 }, ctrl.measure()), true)
  }
  const loaded = (e: Event) => { if (isImageTarget(e.target)) ctrl.reset() }
  const done = (e: TransitionEvent) => { if (isImageTarget(e.target)) (e.target as HTMLImageElement).removeAttribute("data-animate") }
  const resized = typeof ResizeObserver !== "undefined" ? new ResizeObserver(() => {
    const current = ctrl.shown()
    if (current !== FIT) ctrl.set(clampZoom(current, ctrl.measure()))
  }) : null
  resized?.observe(box)
  box.addEventListener("wheel", wheel, { passive: false })
  for (const type of ["gesturestart", "gesturechange", "gestureend"]) box.addEventListener(type, gesture)
  box.addEventListener("load", loaded, true)
  box.addEventListener("transitionend", done)
  doc.addEventListener("keydown", key)
  return () => {
    const index = activeStages.lastIndexOf(box)
    if (index >= 0) activeStages.splice(index, 1)
    resized?.disconnect()
    unbindPointers()
    box.removeEventListener("wheel", wheel)
    for (const type of ["gesturestart", "gesturechange", "gestureend"]) box.removeEventListener(type, gesture)
    box.removeEventListener("load", loaded, true)
    box.removeEventListener("transitionend", done)
    doc.removeEventListener("keydown", key)
  }
}

/**
 * Pinch, pan and double tap for the stage's picture. The zoom lives outside React
 * state and writes straight to the picture's transform, so following a finger never
 * re-renders React. A tap on the stage outside the picture, at fit size, closes.
 */
export function useImageZoom(onClose: () => void) {
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  const [box, setBox] = useState<HTMLDivElement | null>(null)
  useEffect(() => {
    if (!box) return
    return attachImageZoom(box, () => closeRef.current())
  }, [box])
  return setBox
}

export interface ImageZoomStageProps {
  url: string
  alt: string
  onClose: () => void
  imgClassName?: string
  onError?: () => void
  children?: ReactNode
}

/** Shared zoomable image stage for chat images, OutputViewer, Library, and Support previews. */
export function ImageZoomStage({ url, alt, onClose, imgClassName, onError, children }: ImageZoomStageProps) {
  const stage = useImageZoom(onClose)
  return <div className="pa-image-viewer-stage" ref={stage}>
    {url ? <img className={imgClassName} src={url} alt={alt} draggable={false} onError={onError} /> : children}
  </div>
}

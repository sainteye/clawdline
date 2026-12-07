// The picture preview's zoom arithmetic, with no node in it.
//
// Everything is in client coordinates, which is what a touch and a wheel both arrive in, and the
// offset it produces is a CSS `translate` in the same units. Two facts hold the whole thing
// together and both come from the stylesheet rather than from here: the picture is centred in its
// frame, so its untransformed middle is the frame's middle; and its `transform-origin` is that
// middle, so a scale grows it about the same point every anchor below is measured from. A point
// `u` away from that middle is therefore drawn at `middle + offset + scale * u`, and every function
// here is that one line rearranged.
//
// It is separate from the handlers because its mistakes are the ones a screenshot cannot show. A
// picture that drifts under the fingers still looks like a picture; a bound computed from an
// unmeasured frame still looks like a picture, right up until it is dragged off the screen.

// Scale 1 is the initial reading size chosen by the stylesheet. Allow a little more
// space around it so the reader can uncover image edges beneath the preview controls.
// These scales are gesture parameters, not storage or concurrency capacities.
const ZOOM_FIT = 1
const ZOOM_MIN = 0.75
const ZOOM_CEILING_MIN = 4
const ZOOM_CEILING_MAX = 8
// Where a double tap goes. Deliberately short of the ceiling: a double tap means "let me read
// this", not "take me as far in as this picture goes".
const ZOOM_DOUBLE_TAP = 2.5
// Below this a scale is the fit for every purpose the reader has. Comparing against 1 exactly
// would leave a picture 1.0000001 across "zoomed", which means pannable, which means the tap that
// closes the preview is being read as a drag.
const ZOOM_EPSILON = 0.0001

export function usableLength(value: unknown): value is number {
  return typeof value === "number" && isFinite(value) && value > 0
}

interface Size { width?: number; height?: number }
interface Rect extends Size { left?: number; top?: number }

/** What a gesture is measured against: the frame, the fitted picture and its own pixels. */
export interface ZoomGeometry { frame?: Rect | null; content?: Size | null; natural?: Size | null }

export interface ImageZoom {
  layout(geometry: ZoomGeometry | null | undefined): void
  state(): { scale: number; x: number; y: number }
  limits(): { min: number; max: number }
  zoomed(): boolean
  canPan(): boolean
  scaleTo(next: number, anchorX?: number, anchorY?: number): boolean
  scaleBy(factor: number, anchorX?: number, anchorY?: number): boolean
  panBy(dx: number, dy: number): boolean
  alignTop(): boolean
  toggle(anchorX?: number, anchorY?: number): boolean
  reset(): void
}

export function createImageZoom(): ImageZoom {
  let scale = ZOOM_FIT
  let x = 0
  let y = 0
  let ceiling = ZOOM_CEILING_MIN
  let topAligned = false
  let frame: { left: number; top: number; width: number; height: number } | null = null
  let content: { width: number; height: number } | null = null

  const zoomed = () => scale > ZOOM_FIT + ZOOM_EPSILON
  const acrossX = () => (frame && content ? Math.max(0, (scale * content.width - frame.width) / 2) : 0)
  const acrossY = () => (frame && content ? Math.max(0, (scale * content.height - frame.height) / 2) : 0)
  const canPan = () => !!frame && !!content && (acrossX() > 0 || acrossY() > 0)

  // No edge of the picture ever comes inside the frame while the picture is larger than it, and
  // there is no travel at all in a direction where it is still smaller than the frame.
  function settle(): void {
    if (!frame || !content) { x = 0; y = 0; return }
    const limitX = acrossX()
    const limitY = acrossY()
    x = Math.min(limitX, Math.max(-limitX, x))
    y = Math.min(limitY, Math.max(-limitY, y))
  }

  function layout(geometry: ZoomGeometry | null | undefined): void {
    const f = geometry?.frame ?? {}
    const c = geometry?.content ?? {}
    const n = geometry?.natural ?? {}
    frame = usableLength(f.width) && usableLength(f.height)
      ? { left: Number(f.left) || 0, top: Number(f.top) || 0, width: f.width, height: f.height }
      : null
    content = usableLength(c.width) && usableLength(c.height) ? { width: c.width, height: c.height } : null
    const perfect = content && usableLength(n.width) ? n.width / content.width : 0
    ceiling = Math.min(ZOOM_CEILING_MAX, Math.max(ZOOM_CEILING_MIN, perfect))
    scale = Math.min(ceiling, Math.max(ZOOM_MIN, scale))
    settle()
  }

  /** Zoom to an absolute scale, keeping whatever is under the anchor under the anchor. */
  function scaleTo(next: number, anchorX?: number, anchorY?: number): boolean {
    const target = Math.min(ceiling, Math.max(ZOOM_MIN, usableLength(next) ? next : ZOOM_FIT))
    const ratio = target / scale
    if (frame && ratio !== 1 && typeof anchorX === "number" && typeof anchorY === "number") {
      // The anchor sits at `centre + offset + scale * u` before and after; eliminating `u`
      // leaves an offset that needs neither the picture's size nor which part is on screen.
      x = (anchorX - (frame.left + frame.width / 2)) * (1 - ratio) + x * ratio
      y = (anchorY - (frame.top + frame.height / 2)) * (1 - ratio) + y * ratio
    }
    // Arriving back at the fit recentres: zooming out must never end holding a corner.
    const moved = target !== scale
    scale = target
    if (target <= ZOOM_FIT) {
      x = 0
      y = topAligned ? acrossY() : 0
    }
    settle()
    return moved
  }

  // A fitted picture does not move, and that refusal is what tells a drag from a press.
  function panBy(dx: number, dy: number): boolean {
    if (!canPan()) return false
    const wasX = x
    const wasY = y
    x += Number(dx) || 0
    y += Number(dy) || 0
    settle()
    return x !== wasX || y !== wasY
  }

  /** Put an overflowing reading layout at its first row rather than its middle. */
  function alignTop(): boolean {
    if (!frame || !content) return false
    topAligned = true
    const wasY = y
    x = 0
    y = acrossY()
    settle()
    return y !== wasY
  }

  /** Forget everything, including the geometry: the next picture is a different size. */
  function reset(): void {
    scale = ZOOM_FIT
    x = 0
    y = 0
    ceiling = ZOOM_CEILING_MIN
    topAligned = false
    frame = null
    content = null
  }

  return {
    layout,
    state: () => ({ scale, x, y }),
    limits: () => ({ min: ZOOM_MIN, max: ceiling }),
    zoomed,
    canPan,
    scaleTo,
    scaleBy: (factor, anchorX, anchorY) => usableLength(factor) && scaleTo(scale * factor, anchorX, anchorY),
    panBy,
    alignTop,
    toggle: (anchorX, anchorY) =>
      scaleTo(zoomed() ? ZOOM_FIT : Math.min(ceiling, ZOOM_DOUBLE_TAP), anchorX, anchorY),
    reset,
  }
}

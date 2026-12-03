// An attached SVG, drawn to a PNG before it joins a message.
//
// Measured on 2026-12-03 in Chromium and WebKit: `createImageBitmap` rejects an
// SVG file in both, the composer then sent the SVG's own bytes, and the daemon
// only reads raster formats, so the picture was left out of the send. An
// assistant reads pixels, so the browser, which already renders SVG, draws it.
//
// The SVG is drawn through an `<img>`, which runs no script and fetches nothing
// the file points at.

/** A vector picture has no pixels of its own, so a small one is drawn large enough to read. */
export const SVG_MIN_EDGE = 1024
/** The composer's long edge for every picture (`LONG_EDGE` in shots-bridge.ts). */
export const SVG_MAX_EDGE = 1600
const MAX_LENGTH = 5 << 20
const JPEG_QUALITY = 0.82

/** CSS pixels per unit, for the absolute units an SVG's width and height may use. */
const UNIT: Record<string, number> = { "": 1, px: 1, pt: 4 / 3, pc: 16, in: 96, cm: 96 / 2.54, mm: 96 / 25.4 }

/** An SVG sometimes arrives with an empty type, so the extension gets a say. */
export function isSVG(file: { type?: string; name?: string }): boolean {
  return /^image\/svg\+xml\b/i.test(file.type || "") || (!file.type && /\.svg$/i.test(file.name || ""))
}

/** A positive absolute length in CSS pixels; 0 for a percentage, a relative unit or nothing. */
function pixels(value: string | null | undefined): number {
  const match = /^\s*\+?(\d*\.?\d+(?:e[+-]?\d+)?)\s*([a-z]*)\s*$/i.exec(value ?? "")
  if (!match) return 0
  const size = Number(match[1]) * (UNIT[match[2].toLowerCase()] ?? 0)
  return Number.isFinite(size) && size > 0 ? size : 0
}

function box(value: string | null | undefined): { w: number; h: number } | null {
  const parts = (value ?? "").trim().split(/[\s,]+/).map(Number)
  if (parts.length !== 4 || parts.some((part) => !Number.isFinite(part)) || parts[2] <= 0 || parts[3] <= 0) return null
  return { w: parts[2], h: parts[3] }
}

export interface SVGRasterSize {
  /** The canvas, in pixels. */
  width: number
  height: number
  /** The viewBox the root must carry so its drawing fills that canvas. */
  viewBox: string
}

/**
 * The pixel size an SVG is drawn at, from its root's `width`, `height` and
 * `viewBox`. Its own size comes first, then its viewBox, then the 300×150 a
 * browser gives a picture that states neither. The long edge is then brought
 * between SVG_MIN_EDGE and SVG_MAX_EDGE, keeping the shape.
 */
export function svgRasterSize(root: { width?: string | null; height?: string | null; viewBox?: string | null }): SVGRasterSize {
  let w = pixels(root.width)
  let h = pixels(root.height)
  const view = box(root.viewBox)
  if (view) {
    if (w && !h) h = (w * view.h) / view.w
    else if (h && !w) w = (h * view.w) / view.h
    else if (!w && !h) { w = view.w; h = view.h }
  } else {
    w ||= 300
    h ||= 150
  }
  const long = Math.max(w, h)
  const scale = Math.min(SVG_MAX_EDGE, Math.max(SVG_MIN_EDGE, long)) / long
  return {
    width: Math.max(1, Math.round(w * scale)),
    height: Math.max(1, Math.round(h * scale)),
    viewBox: view ? String(root.viewBox).trim() : `0 0 ${w} ${h}`,
  }
}

function load(url: string): Promise<HTMLImageElement> {
  return new Promise((done, fail) => {
    const img = new Image()
    img.onload = () => done(img)
    img.onerror = () => fail(new Error("the SVG could not be drawn"))
    img.src = url
  })
}

/**
 * The SVG as a PNG `data:` URL, transparency kept. A drawing whose PNG is over
 * `maxLength` is written as a JPEG on white instead. Rejects when the file is
 * not an SVG a browser can draw; the bytes are never passed on undrawn.
 */
export async function rasterizeSVG(file: Blob, maxLength = MAX_LENGTH): Promise<{ url: string; w: number; h: number }> {
  const doc = new DOMParser().parseFromString(await file.text(), "image/svg+xml")
  const root = doc.documentElement
  if (!root || root.localName !== "svg" || doc.getElementsByTagName("parsererror").length) {
    throw new Error("not an SVG picture")
  }
  const size = svgRasterSize({
    width: root.getAttribute("width"),
    height: root.getAttribute("height"),
    viewBox: root.getAttribute("viewBox"),
  })
  // The size is written into the root, so every engine draws the vectors at
  // the canvas's resolution instead of stretching a smaller bitmap.
  root.setAttribute("width", String(size.width))
  root.setAttribute("height", String(size.height))
  root.setAttribute("viewBox", size.viewBox)
  const source = URL.createObjectURL(new Blob([new XMLSerializer().serializeToString(doc)], { type: "image/svg+xml" }))
  try {
    const img = await load(source)
    // WebKit can fire `load` before an embedded bitmap is ready to be drawn.
    if (typeof img.decode === "function") await img.decode().catch(() => {})
    const canvas = document.createElement("canvas")
    canvas.width = size.width
    canvas.height = size.height
    const context = canvas.getContext("2d")
    if (!context) throw new Error("no canvas to draw the SVG on")
    context.drawImage(img, 0, 0, size.width, size.height)
    let url = canvas.toDataURL("image/png")
    if (url.length > maxLength) {
      // A JPEG has no transparency; unpainted pixels would come out black.
      context.globalCompositeOperation = "destination-over"
      context.fillStyle = "#fff"
      context.fillRect(0, 0, size.width, size.height)
      url = canvas.toDataURL("image/jpeg", JPEG_QUALITY)
    }
    if (!url.startsWith("data:image/")) throw new Error("the SVG could not be encoded")
    return { url, w: size.width, h: size.height }
  } finally {
    URL.revokeObjectURL(source)
  }
}

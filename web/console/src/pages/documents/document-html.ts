import createDOMPurify from "dompurify"
import { base64Bytes } from "../../cloud/crypto.ts"
import { DOCUMENT_MAX_BYTES, type TextDocument } from "./document-links.ts"

// Registered with the daemon's decoded-image limits. The browser also
// verifies these when it receives HTML from an older daemon.
const MAXIMUM_IMAGE_SIDE = 8192
const MAXIMUM_IMAGE_PIXELS = 16 * 1024 * 1024
const MAXIMUM_REPORT_IMAGE_PIXELS = 64 * 1024 * 1024
const PNG_HEADER = [137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 13, 73, 72, 68, 82]

type ImageDimensions = { width: number; height: number }

function boundedDimensions(width: number, height: number): ImageDimensions | null {
  return width > 0 && height > 0 && width <= MAXIMUM_IMAGE_SIDE &&
    height <= MAXIMUM_IMAGE_SIDE && width * height <= MAXIMUM_IMAGE_PIXELS ? { width, height } : null
}

function pngDimensions(bytes: Uint8Array): ImageDimensions | null {
  if (bytes.length < 33 || !PNG_HEADER.every((value, i) => bytes[i] === value)) return null
  const header = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
  let offset = 8
  while (offset + 12 <= bytes.length) {
    const length = header.getUint32(offset)
    const end = offset + 12 + length
    if (end > bytes.length) return null
    const kind = String.fromCharCode(...bytes.subarray(offset + 4, offset + 8))
    if (["acTL", "fcTL", "fdAT"].includes(kind)) return null
    if (kind === "IEND") {
      return length === 0 && end === bytes.length ? boundedDimensions(header.getUint32(16), header.getUint32(20)) : null
    }
    offset = end
  }
  return null
}

function jpegDimensions(bytes: Uint8Array): ImageDimensions | null {
  if (bytes.length < 4 || bytes[0] !== 255 || bytes[1] !== 216 ||
    bytes[bytes.length - 2] !== 255 || bytes[bytes.length - 1] !== 217) return null
  let offset = 2
  while (offset < bytes.length) {
    if (bytes[offset++] !== 255) return null
    while (offset < bytes.length && bytes[offset] === 255) offset++
    if (offset >= bytes.length) return null
    const marker = bytes[offset++]
    // SOF must precede the scan. Restart markers have no segment length.
    if (marker === 218 || marker === 217 || marker === 0 || marker === 216) return null
    if (marker === 1 || (marker >= 208 && marker <= 215)) continue
    if (offset + 2 > bytes.length) return null
    const length = bytes[offset] * 256 + bytes[offset + 1]
    if (length < 2 || offset + length > bytes.length) return null
    if (marker >= 192 && marker <= 207 && marker !== 196 && marker !== 200 && marker !== 204) {
      if (length < 8) return null
      const width = bytes[offset + 5] * 256 + bytes[offset + 6]
      const height = bytes[offset + 3] * 256 + bytes[offset + 4]
      return boundedDimensions(width, height)
    }
    offset += length
  }
  return null
}

/** Only canonical base64 PNG/JPEG screenshots can supply inline dimensions. */
export function inlineImageDimensions(value: unknown): ImageDimensions | null {
  if (typeof value !== "string" || value.length > DOCUMENT_MAX_BYTES) return null
  const match = /^data:image\/(png|jpeg);base64,([A-Za-z0-9+/]+={0,2})$/.exec(value)
  if (!match || match[0] !== value) return null
  let bytes: Uint8Array
  try { bytes = base64Bytes(match[2]) } catch { return null }
  return match[1] === "png" ? pngDimensions(bytes) : jpegDimensions(bytes)
}

export function validInlineImage(value: unknown): boolean {
  return inlineImageDimensions(value) !== null
}

// The sandbox owns the origin boundary. CSP also stops resource-bearing CSS.
const policy = "default-src 'none'; script-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src 'none'; connect-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'"

/** The preview source belongs in a sandboxed frame with an opaque origin. */
export function htmlPreviewSource(text: string, view: Window & typeof globalThis): string {
  const purifier = createDOMPurify(view)
  let retainedImagePixels = 0
  purifier.addHook("uponSanitizeAttribute", (node, data) => {
    if (data.attrName === "style" && /\\|url\s*\(|image-set\s*\(/i.test(data.attrValue)) data.keepAttr = false
    if (data.attrName === "src") data.keepAttr = node.localName === "img" && validInlineImage(data.attrValue)
    if (data.attrName === "href" || data.attrName === "xlink:href") {
      data.keepAttr = node.localName === "use" && /^#[a-zA-Z0-9_-]+$/.test(data.attrValue)
    }
  })
  purifier.addHook("afterSanitizeAttributes", node => {
    if (node.localName !== "img") return
    const dimensions = inlineImageDimensions(node.getAttribute("src"))
    const pixels = dimensions ? dimensions.width * dimensions.height : 0
    if (!pixels || retainedImagePixels + pixels > MAXIMUM_REPORT_IMAGE_PIXELS) node.remove()
    else retainedImagePixels += pixels
  })
  purifier.addHook("afterSanitizeElements", node => {
    if (node instanceof view.Element && node.localName === "style" &&
      /\\|url\s*\(|image-set\s*\(|@import|@font-face/i.test(node.textContent ?? "")) node.textContent = ""
  })
  const clean = purifier.sanitize(text, {
    USE_PROFILES: { html: true, svg: true },
    ADD_TAGS: ["use"],
    WHOLE_DOCUMENT: true,
    FORBID_TAGS: ["script", "iframe", "object", "embed", "form", "input", "button", "select", "textarea", "base", "meta", "link", "picture", "source", "video", "audio", "foreignObject", "animate", "animateTransform", "set"],
    FORBID_ATTR: ["srcset", "action", "formaction", "target", "download", "ping", "poster", "background", "data", "srcdoc"],
    ALLOW_DATA_ATTR: false,
  })
  return '<!doctype html><html><head><meta http-equiv="Content-Security-Policy" content="' + policy + '">' +
    '<meta name="viewport" content="width=device-width, initial-scale=1">' +
    '<style>html{color-scheme:dark light}body{margin:16px;font:16px/1.5 system-ui;overflow-wrap:anywhere}svg,img{max-width:100%;height:auto}table{max-width:100%}</style>' +
    '</head><body>' + clean + '</body></html>'
}

export function mountHTMLPreview(element: HTMLElement, answer: TextDocument): void {
  const doc = element.ownerDocument
  const frame = doc.createElement("iframe")
  frame.className = "document-html-preview"
  frame.title = answer.path
  frame.setAttribute("sandbox", "")
  frame.setAttribute("referrerpolicy", "no-referrer")
  frame.srcdoc = htmlPreviewSource(answer.text, doc.defaultView ?? window)
  element.replaceChildren(frame)
}

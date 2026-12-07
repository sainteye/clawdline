// The transcript's pictures: tile markup, tiles kept across redraws, and the shared preview.
//
// No `source` is given to a tile on the machine's own page: the bytes are asked of this origin at
// `/v1/artifacts/images/:id`. A console reading a machine across Clawdline Cloud cannot do that —
// its origin is a static host, and an `<img>` does not go through `fetch` — so it hands in one
// (`carryPictures`).
import { T, fill } from "../../legacy/js/core/i18n.js"
import { escapeHTML as esc } from "../../lib/format-helpers.ts"
import { failureSentence } from "../../lib/failure-text.js"
import { nextWord } from "../../next-strings.js"
import { attachLightboxSteps } from "../lightbox-steps.js"
import {
  connectArtifactTile, newestImageTiles, reconcileArtifactTiles, releaseArtifactTile, type ArtifactRef,
} from "./artifact-tile.js"
import { createImageLightbox } from "./image-lightbox.js"

export type { ArtifactRef } from "./artifact-tile.js"

type Lightbox = { open: (trigger: Element, src: string, failed?: () => void, name?: string) => void; close: () => void }

/**
 * Static markup only. The artifacts stay in the caller's queue and reach each tile as DOM
 * properties after parsing, so a reference can never add HTML, an action or a URL. `firstSlot` is
 * where this entry's pictures start in that queue.
 */
export function artifactTilesHTML(artifacts: readonly unknown[] | undefined, firstSlot: number): string {
  if (!Array.isArray(artifacts) || !artifacts.length) return ""
  const tiles = artifacts.map((_, i) =>
    `<button class="message-image-tile" type="button" disabled data-artifact-slot="${firstSlot + i}" ` +
    `aria-label="${esc(T.webImagePreview)}"><img class="message-image" alt="" hidden>` +
    '<span class="message-image-state"></span></button>').join("")
  return '<div class="message-images">' + tiles + "</div>"
}

/**
 * The words a tile shows when the picture did not come. An expired or missing artifact is the
 * tile's ordinary end and says nothing; the rest go through the failure catalog, which names the
 * code and puts `code · ref` after it.
 */
function describeArtifactFailure(code: string, artifact: ArtifactRef | undefined): string {
  if (code === "artifact_expired" || code === "artifact_not_found") return ""
  if (code === "image_too_large_for_cloud") {
    const bytes = artifact && artifact.byte_count ? artifact.byte_count : 0
    return fill(T.webImageTooLarge, { mb: (bytes / 1048576).toFixed(1) })
  }
  return failureSentence({ code }, T.webImageUnavailable)
}

let lightbox: Lightbox | null = null
let lightboxRevision = 0

/** A picture's bytes as a URL the tile can show, and the way to let them go. */
export type PictureSource = (artifact: ArtifactRef, session: string, size?: "thumb" | "full") => Promise<{ url: string; release?: () => void }>

let carried: PictureSource | null = null

/**
 * Hand every tile drawn from now on its bytes through `source`, rather than pointing its `<img>`
 * at this origin. Set once, before the console is drawn, by a console that reads its machine
 * across Clawdline Cloud (`cloud/install.ts`).
 */
export function carryPictures(source: PictureSource): void {
  carried = source
}

const lightboxMarkup =
  '<div class="image-lightbox-frame">' +
  '<span id="image-lightbox-title" class="sr-only">Image preview</span>' +
  '<div class="image-lightbox-actions">' +
  '<button id="image-lightbox-close" class="image-lightbox-close" type="button">Close preview</button>' +
  "</div>" +
  '<img id="image-lightbox-image" alt="" draggable="false">' +
  "</div>"

function lightboxDialog(): HTMLElement {
  const existing = document.getElementById("image-lightbox")
  if (existing) return existing
  const dialog = document.createElement("div")
  dialog.className = "image-lightbox"
  dialog.id = "image-lightbox"
  dialog.setAttribute("role", "dialog")
  dialog.setAttribute("aria-modal", "true")
  dialog.setAttribute("aria-labelledby", "image-lightbox-title")
  dialog.hidden = true
  dialog.innerHTML = lightboxMarkup
  document.body.appendChild(dialog)
  return dialog
}

/** A Board detail has its own focus trap below this viewer; keep Tab inside the image controls. */
function trapTab(dialog: HTMLElement, event: KeyboardEvent): void {
  if (event.key !== "Tab") return
  event.stopPropagation()
  const controls = [...dialog.querySelectorAll<HTMLButtonElement>("button:not([disabled])")]
    .filter((button) => button.getClientRects().length > 0)
  const first = controls[0], last = controls.at(-1)
  if (event.shiftKey ? document.activeElement === first : document.activeElement === last) {
    event.preventDefault()
    ;(event.shiftKey ? last : first)?.focus()
  }
}

/** The lightbox, drawn once as the body's last child and bound once. */
function imageLightbox(): Lightbox {
  if (lightbox) return lightbox
  const dialog = lightboxDialog()
  const close = dialog.querySelector<HTMLElement>("#image-lightbox-close")!
  const image = dialog.querySelector<HTMLImageElement>("#image-lightbox-image")!
  dialog.querySelector<HTMLElement>("#image-lightbox-title")!.textContent = T.webImagePreview
  close.textContent = T.webImageClose
  const preview = createImageLightbox(dialog, image, close, document)
  dialog.addEventListener("keydown", (event) => trapTab(dialog, event))
  const steps = attachLightboxSteps(dialog, image, {
    previous: nextWord("imagePreviewPrevious"),
    next: nextWord("imagePreviewNext"),
    download: nextWord("imagePreviewDownload"),
    share: nextWord("imagePreviewShare"),
    position: (index, count) => nextWord("imagePreviewPosition", { index, count }),
  })
  lightbox = {
    open: (trigger, src, failed, name = "clawdline-image.png") => {
      lightboxRevision++
      preview.open(trigger, src, failed)
      steps.opened(trigger, name)
    },
    close: preview.close,
  }
  return lightbox
}

/** Share the transcript's zoom, touch controls, download and native sharing. */
export function openImagePreview(trigger: Element, src: string, name: string, onClose: () => void): () => void {
  const preview = imageLightbox()
  const dialog = document.getElementById("image-lightbox")!
  preview.open(trigger, src, undefined, name)
  const revision = lightboxRevision
  const observer = new MutationObserver(() => {
    if (dialog.hidden) { observer.disconnect(); onClose() }
  })
  observer.observe(dialog, { attributes: true, attributeFilter: ["hidden"] })
  return () => {
    observer.disconnect()
    if (revision === lightboxRevision) preview.close()
  }
}

const downloadName = (artifact: ArtifactRef | undefined) =>
  `clawdline-image-${artifact?.id ?? "unknown"}.${artifact?.media_type === "image/jpeg" ? "jpg" : "png"}`

/** Give each fresh tile its state, its listeners and its source. */
function hydrate(tiles: HTMLElement[], queue: (ArtifactRef | undefined)[], session: string | undefined,
  selected?: PictureSource): void {
  const source = selected ?? carried
  // Start with the newest pictures, at the bottom in the usual layout, so the three Cloud image
  // slots first serve what the reader is likely looking at now.
  for (const tile of newestImageTiles(tiles)) {
    const artifact = queue[Number(tile.dataset.artifactSlot)]
    connectArtifactTile(tile, artifact, {
      ...(source && session ? {
        source: (a: ArtifactRef | undefined) => source(a!, session, "thumb"),
        fullSource: (a: ArtifactRef | undefined) => source(a!, session, "full"),
      } : {}),
      thumbnails: true,
      lazy: true,
      loadingLabel: T.webLoading,
      retryLabel: T.webPlanRetry,
      expiredLabel: T.webImageExpired,
      unknownLabel: T.webImageUnknown,
      describeFailure: describeArtifactFailure,
      open: (trigger, src, expire) => imageLightbox().open(trigger, src, expire, downloadName(artifact)),
    })
  }
}

/**
 * The tiles of one transcript, across its redraws.
 *
 * React leaves an entry's markup alone when it has not changed, so only the markup it replaced
 * needs carrying: after each draw, the tiles not yet connected are fresh placeholders, connected
 * ones no longer in the page are what the draw replaced, and `reconcileArtifactTiles` moves the
 * second into the first where their keys agree. Whatever is left fresh is hydrated.
 */
export class ArtifactTiles {
  private connected = new Set<HTMLElement>()
  private readonly source?: PictureSource

  constructor(source?: PictureSource) {
    this.source = source
  }

  settle(box: HTMLElement | null, queue: (ArtifactRef | undefined)[], session?: string): void {
    if (!box) return
    const now = Array.from(box.querySelectorAll<HTMLElement>("[data-artifact-slot]"))
    const fresh = now.filter((tile) => !this.connected.has(tile))
    const gone = Array.from(this.connected).filter((tile) => !tile.isConnected)
    for (const tile of gone) this.connected.delete(tile)
    if (!fresh.length) {
      for (const tile of gone) releaseArtifactTile(tile)
      return
    }
    const result = reconcileArtifactTiles(gone, fresh, queue, { activeElement: document.activeElement })
    for (const tile of result.reused) this.connected.add(tile)
    hydrate(result.fresh, queue, session, this.source)
    for (const tile of result.fresh) this.connected.add(tile)
    result.restoreFocus()
  }

  release(): void {
    for (const tile of this.connected) releaseArtifactTile(tile)
    this.connected.clear()
  }
}

/** What decides whether an entry's tiles can be kept: each picture's identity and state. */
export function artifactsKey(artifacts: readonly ArtifactRef[] | undefined, now = Math.floor(Date.now() / 1000)): string {
  if (!artifacts || !artifacts.length) return ""
  return artifacts
    .map((a) => [a.id, a.state ?? "", a.byte_count, a.width, a.height, a.expires_at, a.expires_at <= now ? "x" : ""].join(":"))
    .join("|")
}

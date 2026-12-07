// Expiring image artifacts in a transcript. Data decides state; markup never comes from it.

const artifactID = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/

/** One picture as a transcript entry carries it (`ImageArtifact`). */
export interface ArtifactRef {
  id: string
  media_type: string
  byte_count: number
  width: number
  height: number
  expires_at: number
  state?: string
}

/** Bytes handed over by a transport, and the way to let them go. */
export interface PictureDelivery { url: string; release?: () => void }

export interface ArtifactTileOptions {
  now?: number
  source?: (artifact: ArtifactRef | undefined) => Promise<PictureDelivery> | PictureDelivery
  fullSource?: (artifact: ArtifactRef | undefined) => Promise<PictureDelivery> | PictureDelivery
  thumbnails?: boolean
  lazy?: boolean
  loadingLabel?: string
  retryLabel?: string
  expiredLabel?: string
  unknownLabel?: string
  describeFailure?: (code: string, artifact: ArtifactRef | undefined) => string
  open?: (trigger: Element, src: string, expire: () => void) => void
}

export type ArtifactPresentation =
  | { state: "expired" | "unknown" }
  | { state: "loading"; url: string; width: number; height: number }

interface Binding {
  key: string | null
  release: (() => void) | null
  fullRelease: (() => void) | null
  active: boolean
  cancelVisibility: (() => void) | null
}

const artifactTileBindings = new WeakMap<Element, Binding>()

type Loose = Partial<Record<keyof ArtifactRef, unknown>>

function validArtifact(a: Loose): a is ArtifactRef {
  const positive = (n: unknown) => Number.isSafeInteger(n) && (n as number) > 0
  return typeof a.id === "string" && artifactID.test(a.id) &&
    (a.media_type === "image/png" || a.media_type === "image/jpeg") &&
    positive(a.byte_count) && positive(a.width) && positive(a.height) && positive(a.expires_at)
}

/** A reference that says for itself why it has no bytes: `"expired"` or `"unknown"`. */
function declaredAbsence(a: Loose): "expired" | "unknown" | null {
  return a.state === "expired" || a.state === "unknown" ? a.state : null
}

const nowSeconds = () => Math.floor(Date.now() / 1000)

/** The initial client state for one closed artifact reference. */
export function artifactPresentation(artifact: unknown, now = nowSeconds()): ArtifactPresentation {
  const a = (artifact || {}) as Loose
  // A reference the machine could not resolve carries no bytes, fails `validArtifact` on purpose
  // and never reaches the request below; it carries why instead. A reader that has never heard of
  // the field draws the expired tile these references have always drawn.
  const absence = declaredAbsence(a)
  if (absence) return { state: absence }
  if (!validArtifact(a) || a.expires_at <= now) return { state: "expired" }
  // Relative and same-origin, and only where the origin is the machine. A transport that cannot be
  // asked over HTTP (Clawdline Cloud) supplies its own `source` and this URL is never requested.
  return { state: "loading", url: "/v1/artifacts/images/" + encodeURIComponent(a.id), width: a.width, height: a.height }
}

/** The identity of DOM state which is safe to carry across a transcript redraw. */
function artifactReconciliationKey(artifact: unknown, now: number): string | null {
  const a = (artifact || {}) as Loose
  // A reference with no bytes still has an identity worth carrying: its id and its sentence.
  const absence = declaredAbsence(a)
  if (absence) return [a.id, absence].join("\u001f")
  if (!validArtifact(a)) return null
  return [a.id, a.media_type, a.byte_count, a.width, a.height, a.expires_at,
    a.expires_at <= now ? "expired" : "available"].join("\u001f")
}

/** Artifact slots follow transcript time even when the reader reverses the visual order. */
export function newestImageTiles<T extends { dataset: { artifactSlot?: string } }>(tiles: readonly T[]): T[] {
  return [...tiles].sort((a, b) => Number(b.dataset.artifactSlot) - Number(a.dataset.artifactSlot))
}

export interface Reconciled {
  fresh: HTMLElement[]
  reused: HTMLElement[]
  tiles: HTMLElement[]
  dropped: HTMLElement[]
  restoreFocus: () => void
}

/**
 * Move unchanged, already-connected tiles into freshly parsed transcript markup.
 *
 * Bindings live in a WeakMap: artifact data never enters markup, and removing a message leaves no
 * registry holding its detached image alive. The caller hydrates only `fresh`, then calls
 * `restoreFocus` after installation.
 */
export function reconcileArtifactTiles(
  currentTiles: ArrayLike<HTMLElement> | null | undefined,
  nextTiles: ArrayLike<HTMLElement> | null | undefined,
  artifacts: readonly (ArtifactRef | undefined)[],
  options: { now?: number; activeElement?: Element | null } = {},
): Reconciled {
  const now = options.now ?? nowSeconds()
  const active = options.activeElement || null
  const available = new Map<string, HTMLElement[]>()
  const offered: HTMLElement[] = []
  for (const tile of Array.from(currentTiles || [])) {
    const key = artifactTileBindings.get(tile)?.key
    if (!key) continue
    available.set(key, [...(available.get(key) || []), tile])
  }
  for (const matches of available.values()) offered.push(...matches)
  const result: Reconciled = { fresh: [], reused: [], tiles: [], dropped: [], restoreFocus: () => {} }
  let focus: HTMLElement | null = null
  for (const placeholder of Array.from(nextTiles || [])) {
    const slot = Number(placeholder.dataset.artifactSlot)
    const key = artifactReconciliationKey(Number.isSafeInteger(slot) ? artifacts[slot] : null, now)
    const tile = key ? available.get(key)?.shift() : undefined
    if (!tile) { result.fresh.push(placeholder); result.tiles.push(placeholder); continue }
    tile.dataset.artifactSlot = String(slot)
    placeholder.replaceWith(tile)
    result.reused.push(tile)
    result.tiles.push(tile)
    if (active && (active === tile || tile.contains?.(active))) focus = active as HTMLElement
  }
  // A carried picture is bytes this page holds, not a URL the browser will forget: tiles offered
  // and not taken hand their object URLs back here, where "not reused" is known.
  result.dropped = offered.filter((tile) => !result.reused.includes(tile))
  result.dropped.forEach(releaseArtifactTile)
  result.restoreFocus = () => { if (focus?.focus) focus.focus({ preventScroll: true }) }
  return result
}

/** Hand back whatever bytes a tile was holding. Safe to call twice and on a tile that held none. */
export function releaseArtifactTile(tile: Element): void {
  const binding = artifactTileBindings.get(tile)
  if (!binding) return
  binding.active = false
  if (binding.cancelVisibility) { binding.cancelVisibility(); binding.cancelVisibility = null }
  for (const key of ["release", "fullRelease"] as const) {
    const release = binding[key]
    binding[key] = null
    if (release) release()
  }
}

const noImageURL = () => Object.assign(new Error("no image url"), { code: "bad_payload" })

/** One tile's life: its placeholder words, its source, its preview and its failures. */
class TileConnection {
  readonly tile: HTMLButtonElement
  readonly artifact: ArtifactRef | undefined
  readonly options: ArtifactTileOptions
  readonly image: HTMLImageElement
  readonly status: HTMLElement
  readonly presentation: ArtifactPresentation
  readonly binding: Binding
  fullURL: string | null = null
  opening = false

  constructor(tile: HTMLButtonElement, artifact: ArtifactRef | undefined, options: ArtifactTileOptions) {
    this.tile = tile
    this.artifact = artifact
    this.options = options
    this.image = tile.querySelector<HTMLImageElement>(".message-image")!
    this.status = tile.querySelector<HTMLElement>(".message-image-state")!
    const now = options.now ?? nowSeconds()
    this.presentation = artifactPresentation(artifact, now)
    this.binding = { key: artifactReconciliationKey(artifact, now), release: null, fullRelease: null, active: true, cancelVisibility: null }
    artifactTileBindings.set(tile, this.binding)
  }

  current(): boolean {
    return this.binding.active && artifactTileBindings.get(this.tile) === this.binding
  }

  say(state: string, words: string): void {
    releaseArtifactTile(this.tile)
    this.fullURL = null
    this.tile.dataset.imageState = state
    this.tile.disabled = true
    this.image.hidden = true
    this.image.removeAttribute("src")
    this.status.hidden = false
    this.status.setAttribute("role", "status")
    this.status.textContent = words
  }

  expire = (): void => { this.say("expired", this.options.expiredLabel || "Image expired") }

  /** An id this machine has no record of. The same tile, and not the same sentence. */
  unknown(): void { this.say("unknown", this.options.unknownLabel || "Unknown image") }

  /**
   * The other end of a picture that did not arrive. `describeFailure` gets the transport's own
   * code and answers in the reader's language; a code with no sentence falls back to the expired
   * wording rather than printing an English identifier.
   */
  refuse = (error: unknown): void => {
    const code = (error as { code?: unknown } | null)?.code ? String((error as { code: unknown }).code) : ""
    const words = this.options.describeFailure ? this.options.describeFailure(code, this.artifact) : ""
    if (!words) { this.expire(); return }
    this.say("unavailable", words + (this.options.retryLabel ? " · " + this.options.retryLabel : ""))
    // A failed transfer is a finished attempt and a press can start a new one; permanent absence
    // stays disabled above and is never retried.
    if (typeof this.options.source === "function") this.tile.disabled = false
  }

  loading(): void {
    this.status.hidden = false
    this.status.textContent = this.options.loadingLabel || "Loading…"
  }

  showLive = (): void => {
    this.tile.dataset.imageState = "live"
    this.tile.disabled = false
    this.image.hidden = false
    this.status.hidden = true
  }

  onClick = (): void => {
    const { tile, options } = this
    const state = tile.dataset.imageState
    if (state === "unavailable") { void this.start(); return }
    const openable = state === "live" || (options.thumbnails && state === "loading")
    if (!openable || !options.open || this.opening) return
    if (typeof options.fullSource !== "function") {
      const url = options.thumbnails && this.presentation.state === "loading" ? this.presentation.url : this.image.src
      options.open(tile, url, this.expire)
      return
    }
    if (this.fullURL) { options.open(tile, this.fullURL, this.expire); return }
    void this.openFull(options.fullSource, options.open)
  }

  async openFull(fullSource: NonNullable<ArtifactTileOptions["fullSource"]>, open: NonNullable<ArtifactTileOptions["open"]>): Promise<void> {
    this.opening = true
    this.tile.setAttribute("aria-busy", "true")
    this.loading()
    try {
      const delivery = await Promise.resolve().then(() => fullSource(this.artifact))
      if (!this.current()) { delivery?.release?.(); return }
      if (!delivery || !delivery.url) throw noImageURL()
      this.binding.fullRelease = delivery.release || null
      this.fullURL = delivery.url
      this.status.hidden = true
      open(this.tile, this.fullURL, this.expire)
    } catch (error) {
      if (!this.binding.active) return
      // Keep the usable thumbnail; another press retries the original.
      const code = String((error as { code?: unknown } | null)?.code || "")
      this.status.textContent = this.options.describeFailure ? this.options.describeFailure(code, this.artifact) : ""
      if (!this.status.textContent) this.status.textContent = this.options.expiredLabel || "Image expired"
    } finally {
      this.opening = false
      this.tile.removeAttribute("aria-busy")
    }
  }

  async start(): Promise<void> {
    const { options } = this
    this.binding.active = true
    this.tile.dataset.imageState = "loading"
    this.tile.disabled = !options.thumbnails
    this.loading()
    if (typeof options.source !== "function") {
      this.image.loading = "eager"
      if (this.presentation.state === "loading") this.image.src = this.presentation.url + (options.thumbnails ? "?size=thumb" : "")
      return
    }
    try {
      const source = options.source
      const delivery = await Promise.resolve().then(() => source(this.artifact))
      if (!delivery || typeof delivery.url !== "string" || !delivery.url) throw noImageURL()
      if (!this.current()) { delivery.release?.(); return }
      this.binding.release = delivery.release || null
      this.image.src = delivery.url
    } catch (error) {
      if (this.current()) this.refuse(error)
    }
  }

  /** Start now, or when the tile first scrolls into view. */
  begin(): Promise<void> {
    if (!this.options.lazy || typeof IntersectionObserver !== "function") return this.start()
    return new Promise((resolve) => {
      const observer = new IntersectionObserver((entries) => {
        if (!entries.some((entry) => entry.isIntersecting)) return
        observer.disconnect()
        this.binding.cancelVisibility = null
        resolve(this.start())
      })
      this.binding.cancelVisibility = () => { observer.disconnect(); resolve() }
      observer.observe(this.tile)
    })
  }

  connect(): Promise<void> {
    const { tile, image } = this
    tile.dataset.imageState = "loading"
    tile.disabled = true
    image.hidden = true
    this.status.setAttribute("role", "status")
    this.loading()
    image.addEventListener("load", this.showLive)
    // `<img>` does not expose the endpoint's 404/410, so every request failure takes the same
    // conservative, unmistakable visible branch.
    image.addEventListener("error", this.expire)
    tile.addEventListener("click", this.onClick)
    if (this.options.thumbnails) { tile.dataset.imageOpenable = "true"; tile.disabled = false }
    return this.begin()
  }
}

export interface ConnectedTile {
  presentation: ArtifactPresentation
  expire: () => void
  refuse: (error: unknown) => void
  carried?: Promise<void>
}

/**
 * Connect a static, locally-authored tile to artifact data using DOM properties only.
 *
 * Without `options.source` the tile asks its own origin for the bytes. With one, the transport
 * hands the picture over and the tile renders whatever URL it is given — and is told *why* when
 * it is given none, so a picture that could not cross says so instead of a broken-image icon.
 */
export function connectArtifactTile(tile: HTMLElement, artifact: ArtifactRef | undefined, options: ArtifactTileOptions = {}): ConnectedTile {
  const tileConnection = new TileConnection(tile as HTMLButtonElement, artifact, options)
  const handles = { presentation: tileConnection.presentation, expire: tileConnection.expire, refuse: tileConnection.refuse }
  if (tileConnection.presentation.state === "unknown") { tileConnection.unknown(); return handles }
  if (tileConnection.presentation.state === "expired") { tileConnection.expire(); return handles }
  return { ...handles, carried: tileConnection.connect() }
}

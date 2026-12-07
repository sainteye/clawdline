import { catalogFormat, catalogRefusalDetail, catalogWord, catalogWordLanguage, currentCatalogTag } from "../../catalog.ts"
import { describeFailure } from "../../lib/failure-text.ts"
import { richText } from "../../lib/markdown.ts"
import { loadingSkeletonHTML } from "../../loading-skeleton.js"
import { nextWord } from "../../next-strings.ts"
import { mountPublishedVideo, readPublishedVideo, type PublishedVideo } from "../../session/video-preview.ts"
import { hostedDocuments, listPublishedDocuments, readPublishedDocument } from "./document-api.ts"
import { mountHTMLPreview } from "./document-html.ts"
import {
  CANONICAL_DOCUMENT_ORIGIN, documentShareURL, isVideoPath, shareDocument, type DocumentIdentity, type DocumentListRow,
  type DocumentLocator, type TextDocument,
} from "./document-links.ts"
import { paintFullscreenLabel } from "./fullscreen.ts"

const text = (key: string) => catalogWord("documents", key)
const format = (key: string, args: readonly unknown[]) => catalogFormat("documents", key, args)
const shareOrigin = hostedDocuments ? CANONICAL_DOCUMENT_ORIGIN : null
const retryable = new Set(["cloud_starting", "offline", "relay_closed", "relay_reconnecting"])
const FAILURE_KEYS: Readonly<Record<string, string>> = {
  malformed_document_locator: "invalidLinkError",
  document_copy_unavailable: "copyUnavailableError",
  document_share_unavailable: "shareUnavailableError",
  video_too_large: "videoTooLarge",
  video_changed: "videoChanged",
  video_not_found: "videoNotFound",
  video_format_unsupported: "videoError",
  video_range_invalid: "videoReadFailed",
  video_answer_invalid: "videoReadFailed",
}

type DocumentView = "idle" | "loading" | "connecting" | "error" | "ready"
type DocumentContent = TextDocument | PublishedVideo

function copy(element: HTMLElement, key: string, values?: readonly unknown[]): void {
  element.textContent = values ? format(key, values) : text(key)
  if (catalogWordLanguage("documents", key) === "en") element.lang = "en"
  else element.removeAttribute("lang")
}

function documentSize(bytes: number): string {
  const tag = currentCatalogTag()
  if (bytes < 1000) {
    return format(bytes === 1 ? "sizeBytesOne" : "sizeBytes", [new Intl.NumberFormat(tag).format(bytes)])
  }
  const units = ["kilobyte", "megabyte", "gigabyte"]
  let value = bytes / 1000
  let unit = 0
  while (value >= 1000 && unit < units.length - 1) {
    value /= 1000
    unit++
  }
  return new Intl.NumberFormat(tag, { style: "unit", unit: units[unit], unitDisplay: "short",
    maximumFractionDigits: value < 10 ? 1 : 0 }).format(value)
}

function failureCode(error: unknown): string | undefined {
  return error && typeof error === "object" && "code" in error && typeof error.code === "string"
    ? error.code : undefined
}

function paintFailure(element: HTMLElement, error: unknown): void {
  const code = failureCode(error)
  const key = code && Object.hasOwn(FAILURE_KEYS, code) ? FAILURE_KEYS[code] : undefined
  const detail = key ? null : catalogRefusalDetail(error)
  const said = describeFailure(code ? error : { code: "document_read_failed" }, {
    sentence: key ? text(key) : detail?.text,
    fallback: text("readFailed"),
  })
  const doc = element.ownerDocument
  const sentence = doc.createElement("span")
  sentence.textContent = said.text
  if ((detail?.lang ?? catalogWordLanguage("documents", key ?? "readFailed")) === "en") sentence.lang = "en"
  const tag = doc.createElement("span")
  tag.textContent = said.tag
  if (element.closest(".document-state")) {
    sentence.className = "failure-text"
    tag.className = "failure-tag"
    element.replaceChildren(sentence, tag)
  } else {
    const parts = catalogWord("legacy", "webFailWithTag").split(/(\{text\}|\{tag\})/u)
    element.replaceChildren(...parts.map(part => part === "{text}" ? sentence : part === "{tag}" ? tag : doc.createTextNode(part)))
  }
}

/** Local and hosted listings use the same truncation header. */
function cutWords(header: string | null): string {
  const parts = new Map<string, number>()
  for (const part of (header ?? "").split(";")) {
    const [name, raw] = part.split("=").map(value => value.trim())
    const count = Number(raw)
    if (name && Number.isFinite(count) && count > 0) parts.set(name, count)
  }
  const listed = parts.get("listed")
  const tasks = parts.get("tasks")
  const walked = parts.get("walked")
  return [
    listed ? nextWord("documentsListed", { count: listed }) : "",
    tasks ? nextWord("documentsTasks", { count: tasks }) : "",
    walked ? nextWord("documentsWalked", { entries: walked.toLocaleString() }) : "",
  ].filter(Boolean).join(" ")
}

function documentElements(page: HTMLElement) {
  const get = <T extends HTMLElement>(id: string) => page.querySelector<T>("#" + id)!
  return {
    page,
    title: get("documents-title"),
    back: get<HTMLButtonElement>("documents-back"),
    listBack: get<HTMLButtonElement>("document-list-back"),
    status: get("documents-status"),
    list: get("documents-list-view"),
    rows: get("documents-rows"),
    viewer: get("document-viewer"),
    documentTitle: get("document-title"),
    meta: get("document-meta"),
    body: get("document-body"),
    share: get<HTMLButtonElement>("document-share"),
    fullscreen: get<HTMLButtonElement>("document-fullscreen"),
    reveal: get<HTMLButtonElement>("document-reveal"),
    card: get("document-state"),
    cardStatus: get("document-state-text"),
    cardDetail: get("document-state-detail"),
    retry: get<HTMLButtonElement>("document-retry"),
    others: get<HTMLButtonElement>("document-others"),
  }
}

type DocumentElements = ReturnType<typeof documentElements>

export class DocumentsPage {
  private identity: DocumentIdentity | null = null
  private locator: DocumentLocator | null = null
  private active = false
  private displayTitle = ""
  private ticket = 0
  private listRead = false
  private viewing: DocumentView = "idle"
  private shareURL: string | null = null
  private retryTimer: ReturnType<typeof setTimeout> | undefined
  private noticeTimer: ReturnType<typeof setTimeout> | undefined
  private readAbort: AbortController | null = null
  private disposeBody: (() => void) | null = null
  private readonly doc: Document
  private readonly cutNote: HTMLElement

  constructor(private readonly elements: DocumentElements, private readonly navigate: (page: string) => void) {
    this.doc = elements.page.ownerDocument
    this.cutNote = this.doc.createElement("p")
    this.cutNote.id = "documents-cut"
    this.cutNote.className = "documents-status"
    this.cutNote.setAttribute("role", "note")
    this.cutNote.hidden = true
    elements.list.append(this.cutNote)
    elements.back.addEventListener("click", () => this.navigate("sessions"))
    elements.listBack.addEventListener("click", () => { void this.loadList() })
    elements.retry.addEventListener("click", () => { if (this.locator) void this.openDocument(this.locator) })
    elements.others.addEventListener("click", () => elements.listBack.click())
    elements.share.addEventListener("click", () => { void this.share() })
    this.paintWords()
  }

  currentLocator(): DocumentLocator | null {
    return this.locator
  }

  enter(): Promise<boolean> {
    this.active = true
    this.paintWords()
    return this.locator ? this.openDocument(this.locator) : this.loadList()
  }

  leave(): void {
    this.active = false
    this.reset()
  }

  openSession(identity: DocumentIdentity): void {
    this.paintWords()
    this.reset()
    this.identity = identity
    const already = this.active
    this.navigate("documents")
    if (already) void this.loadList()
  }

  openSessionError(error: unknown): void {
    this.paintWords()
    this.reset()
    this.navigate("documents")
    this.fail(error)
  }

  openDirect(locator: DocumentLocator | null): void {
    this.paintWords()
    this.reset()
    if (!locator) {
      this.navigate("documents")
      this.fail({ code: "malformed_document_locator" })
      return
    }
    this.locator = locator
    this.identity = { machine: locator.machine, session: locator.session }
    const already = this.active
    this.navigate("documents")
    if (already) void this.openDocument(locator)
  }

  private paintWords(): void {
    const e = this.elements
    copy(e.title, "title")
    copy(e.back, "back")
    copy(e.retry, "retry")
    copy(e.others, "otherDocuments")
    copy(e.cardDetail, "connectingDetail")
    e.listBack.title = text("backToDocuments")
    e.listBack.setAttribute("aria-label", e.listBack.title)
    e.share.setAttribute("aria-label", text("share"))
    e.reveal.title = text("revealControls")
    e.reveal.setAttribute("aria-label", e.reveal.title)
    paintFullscreenLabel(e.fullscreen, e.viewer.classList.contains("is-fullscreen"))
  }

  private releaseBody(): void {
    this.readAbort?.abort()
    this.readAbort = null
    this.disposeBody?.()
    this.disposeBody = null
    this.elements.body.replaceChildren()
  }

  private view(state: DocumentView): void {
    const e = this.elements
    this.viewing = state
    e.viewer.dataset.state = state
    const showCard = !e.viewer.hidden && (state === "loading" || state === "connecting" || state === "error")
    e.card.hidden = !showCard
    e.body.hidden = showCard
    const home = showCard ? e.cardStatus : e.list.parentNode
    if (e.status.parentNode !== home) {
      if (showCard) e.cardStatus.append(e.status)
      else home?.insertBefore(e.status, e.list)
    }
  }

  private show(viewer: boolean): void {
    const e = this.elements
    e.list.hidden = viewer
    e.viewer.hidden = !viewer
    e.listBack.hidden = !viewer
    e.back.hidden = viewer
    e.page.classList.toggle("is-reading", viewer)
    this.view(viewer ? this.viewing : "idle")
  }

  private ready(on: boolean): void {
    this.elements.share.disabled = !on || !this.shareURL
    this.elements.fullscreen.disabled = !on
  }

  private say(key?: string, values?: readonly unknown[]): void {
    clearTimeout(this.noticeTimer)
    const status = this.elements.status
    status.dataset.state = "status"
    if (key) copy(status, key, values)
    else {
      status.replaceChildren()
      status.removeAttribute("lang")
    }
  }

  private fail(error: unknown): void {
    clearTimeout(this.noticeTimer)
    const status = this.elements.status
    status.dataset.state = "error"
    status.removeAttribute("lang")
    paintFailure(status, error)
  }

  private clearDocument(): void {
    this.locator = null
    this.displayTitle = ""
    this.shareURL = null
    this.elements.documentTitle.textContent = ""
    this.elements.meta.textContent = ""
    this.elements.share.title = ""
    this.releaseBody()
    this.ready(false)
    this.view("idle")
  }

  private reset(): void {
    this.ticket++
    clearTimeout(this.retryTimer)
    this.identity = null
    this.listRead = false
    this.clearDocument()
    this.elements.rows.replaceChildren()
    this.show(false)
    this.say()
    this.showCut(null)
  }

  private showCut(header: string | null): void {
    const message = cutWords(header)
    this.cutNote.textContent = message
    this.cutNote.hidden = !message
  }

  private renderRow(row: DocumentListRow): HTMLLIElement {
    const item = this.doc.createElement("li")
    const button = this.doc.createElement("button")
    const name = this.doc.createElement("strong")
    const meta = this.doc.createElement("span")
    button.type = "button"
    button.className = "document-row"
    name.textContent = row.path
    const count = new Intl.NumberFormat(currentCatalogTag()).format(row.bytes)
    const key = row.scope === "task" ? "listTaskMeta" : "listProjectMeta"
    copy(meta, key + (row.bytes === 1 ? "One" : ""), row.scope === "task" ? [row.title || row.task, count] : [count])
    const { machine, session, scope, path, task } = row
    const locator = scope === "task" ? { machine, session, scope, path, task } : { machine, session, scope, path }
    button.addEventListener("click", () => { void this.openDocument(locator, row.scope === "task" ? row.title || row.path : row.path) })
    button.append(name, meta)
    item.append(button)
    return item
  }

  private renderDocument(locator: DocumentLocator, content: DocumentContent): void {
    const e = this.elements
    e.documentTitle.textContent = this.displayTitle
    const size = documentSize(content.byte_count)
    if (locator.scope === "task") copy(e.meta, "taskSize", [locator.path, size])
    else copy(e.meta, "projectSize", [size])
    if ("blob" in content) this.disposeBody = mountPublishedVideo(e.body, content)
    else if (content.media_type === "text/html; charset=utf-8") mountHTMLPreview(e.body, content)
    else e.body.innerHTML = richText(content.text)
    try {
      this.shareURL = documentShareURL(shareOrigin, locator)
      e.share.title = ""
    } catch {
      this.shareURL = null
      e.share.title = catalogWord("legacy", "webFailWithTag")
        .replace("{text}", text("shareUnavailable")).replace("{tag}", "document_share_unavailable")
    }
    this.ready(true)
    this.view("ready")
    this.say()
  }

  private async openDocument(locator: DocumentLocator, title = this.displayTitle || locator.path): Promise<boolean> {
    const mine = ++this.ticket
    clearTimeout(this.retryTimer)
    this.locator = locator
    this.displayTitle = title
    this.identity = { machine: locator.machine, session: locator.session }
    this.show(true)
    this.elements.documentTitle.textContent = locator.path
    this.elements.meta.textContent = ""
    this.releaseBody()
    this.ready(false)
    this.view("loading")
    const video = isVideoPath(locator.path)
    if (video) this.say("videoLoading", [0])
    else this.say("loading")
    this.readAbort = new AbortController()
    const signal = this.readAbort.signal
    try {
      const content = video ? await readPublishedVideo(locator, { signal, progress: percent => {
        if (mine === this.ticket) this.say("videoLoading", [percent])
      } }) : await readPublishedDocument(locator, signal)
      if (mine !== this.ticket) return false
      this.renderDocument(locator, content)
      return true
    } catch (error) {
      if (mine !== this.ticket) return false
      if (!video && retryable.has(failureCode(error) ?? "")) {
        this.view("connecting")
        this.waitForConnection(() => this.openDocument(locator))
      } else {
        this.view("error")
        this.fail(error)
      }
      return false
    }
  }

  private async loadList(): Promise<boolean> {
    const identity = this.identity
    if (!identity) return false
    const mine = ++this.ticket
    clearTimeout(this.retryTimer)
    this.clearDocument()
    this.show(false)
    this.showCut(null)
    if (this.listRead) this.say("loading")
    else {
      this.elements.rows.innerHTML = '<li role="presentation">' + loadingSkeletonHTML(text("loading"), "SK-13") + "</li>"
      this.say()
    }
    try {
      const { rows, truncated } = await listPublishedDocuments(identity)
      if (mine !== this.ticket) return false
      this.elements.rows.replaceChildren(...rows.map(row => this.renderRow(row)))
      this.listRead = true
      this.showCut(truncated)
      this.say(rows.length ? undefined : "empty")
      return true
    } catch (error) {
      if (mine !== this.ticket) return false
      if (!this.listRead) this.elements.rows.replaceChildren()
      if (retryable.has(failureCode(error) ?? "")) this.waitForConnection(() => this.loadList())
      else this.fail(error)
      return false
    }
  }

  private waitForConnection(retry: () => Promise<boolean>): void {
    this.say("connecting")
    this.retryTimer = setTimeout(() => { if (this.active) void retry() }, 750)
  }

  private async share(): Promise<void> {
    if (!this.locator || !shareOrigin || !this.shareURL || this.viewing !== "ready") return
    const mine = this.ticket
    try {
      const result = await shareDocument(this.locator, this.displayTitle || this.locator.path, shareOrigin, this.doc.defaultView?.navigator ?? navigator)
      if (mine !== this.ticket) return
      this.say(result)
      this.noticeTimer = setTimeout(() => this.say(), 4000)
    } catch (error) {
      if (mine === this.ticket) this.fail(error)
    }
  }
}

/** Bind the page markup mounted by the React route. */
export function bindDocuments(doc: Document, navigate: (page: string) => void): DocumentsPage | null {
  const page = doc.getElementById("documents-page")
  return page ? new DocumentsPage(documentElements(page), navigate) : null
}

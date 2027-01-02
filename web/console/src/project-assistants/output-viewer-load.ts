import type * as W from "@clawdline/contract"
import type { ArtifactAssetMeta, SourceClient } from "./client"
import { errorCode } from "./client"
import {
  artifactListedLink,
  bindArtifactAssetHydration,
  loadArtifactAsset,
  loadArtifactView,
  loadOutput,
  reassembleArtifactHTML,
  sniffImageBlob,
} from "./outputs"

type ArtifactAssetHydrator = ReturnType<typeof bindArtifactAssetHydration>
import type { CachedArtifactAsset } from "./output-cache"
import { loadInput } from "./inputs"
import type { LibraryItem } from "./library-items"

const ARTIFACT_ASSET_CONCURRENCY = 4

export interface ViewerValue {
  blob: Blob | null
  name: string
  html: string
  links: string[]
  pictureURL: string
  pdfURL: string
  markdown: string | null
  output?: W.ProjectAssistantOutput
  assets?: ArtifactAssetMeta[]
}

export function extractArtifactLinks(html: string): string[] {
  if (!html || typeof document === "undefined") return []
  const inert = document.createElement("template")
  if (!inert?.content?.querySelectorAll) return []
  inert.innerHTML = html
  return [...new Set([...inert.content.querySelectorAll("a[href]")].map(a => artifactListedLink(a.getAttribute("href"))).filter((h): h is string => h !== null))]
}

async function utf8Text(blob: Blob, maxBytes: number): Promise<string | null> {
  if (blob.size > maxBytes) return null
  const bytes = await blob.arrayBuffer()
  try {
    const text = new TextDecoder("utf-8", { fatal: true }).decode(bytes)
    return text.includes("\0") ? null : text
  } catch {
    return null
  }
}

async function markdownText(blob: Blob, maxBytes: number): Promise<string | null> {
  // Match the existing document reader's text budget. The original stays downloadable.
  return utf8Text(blob, maxBytes)
}

async function htmlPreviewText(blob: Blob, maxBytes: number): Promise<string> {
  if (blob.size <= 0) return ""
  return (await utf8Text(blob, maxBytes)) ?? ""
}

function previewObjectURL(blob: Blob, pictureType: string, isPDF: boolean): string {
  if (pictureType) return URL.createObjectURL(blob.type === pictureType ? blob : blob.slice(0, blob.size, pictureType))
  if (isPDF) return URL.createObjectURL(blob.slice(0, blob.size, "application/pdf"))
  return ""
}

export async function resolveFullArtifact(
  value: ViewerValue,
  hydrated: ReadonlyMap<string, CachedArtifactAsset>,
  source: SourceClient,
  message: W.ProjectAssistantMessage,
  signal: AbortSignal,
): Promise<{ blob: Blob; html: string } | null> {
  if (source.current?.() === false) return null
  if (value.blob) return { blob: value.blob, html: value.html }
  const reassembled = reassembleArtifactHTML(value.html, hydrated)
  if (reassembled !== null) return { blob: new Blob([reassembled], { type: "text/html" }), html: reassembled }
  const o = message.output
  if (!o) return null
  const full = await loadOutput(
    source,
    { key: message.fence.key, conversation_id: message.fence.conversation_id, message_id: message.id, id: "", artifact_id: o.artifact_id, offset: 0 },
    signal,
    () => {},
    { expectedSHA256: value.output?.sha256 ?? o.sha256 },
  )
  return { blob: full.blob, html: await full.blob.text() }
}

async function hydrateArtifactAssets(
  source: SourceClient,
  message: W.ProjectAssistantMessage,
  artifactID: string,
  outputSHA256: string,
  assets: readonly ArtifactAssetMeta[],
  hydrated: Map<string, CachedArtifactAsset>,
  hydrator: ArtifactAssetHydrator | null,
  signal: AbortSignal,
  onStaleVersion: () => void,
): Promise<void> {
  if (!assets.length || !source.artifactAsset) return
  const variant: "preview" | "full" = source.browserRemote === false ? "full" : "preview"
  let cursor = 0
  const worker = async () => {
    while (cursor < assets.length) {
      if (signal.aborted || source.current?.() === false) return
      const asset = assets[cursor++]
      try {
        const loaded = await loadArtifactAsset(source, {
          key: message.fence.key,
          conversation_id: message.fence.conversation_id,
          message_id: message.id,
          artifact_id: artifactID,
          output_sha256: outputSHA256,
          asset_sha256: asset.sha256,
          variant,
        }, signal)
        if (signal.aborted || source.current?.() === false) return
        hydrated.set(asset.sha256, loaded)
        hydrator?.push(asset.sha256, loaded)
      } catch (assetError) {
        if (signal.aborted || source.current?.() === false) return
        if (errorCode(assetError) === "pa_stale_version") {
          onStaleVersion()
          return
        }
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(ARTIFACT_ASSET_CONCURRENCY, assets.length) }, worker))
}

export interface LoadViewerParams {
  source: SourceClient
  kind: LibraryItem["kind"]
  message: W.ProjectAssistantMessage
  file: W.ProjectAssistantInputFile | null
  attachment: W.ProjectAssistantAttachment | null
  name: string
  artifact: boolean
  pdf: boolean
  markdownFile: boolean
  markdownMaxBytes: number
  htmlFile?: boolean
  htmlMaxBytes?: number
  attempt: number
  signal: AbortSignal
  hydrated: Map<string, CachedArtifactAsset>
  hydrator: ArtifactAssetHydrator | null
  onProgress: (loaded: number, total: number) => void
  onResolved?: (output: W.ProjectAssistantOutput) => void
  onValue: (value: ViewerValue) => void
  onPreviewURL: (url: string) => void
  onStaleVersion: () => void
}

async function tryLoadProgressiveArtifact(p: LoadViewerParams): Promise<boolean> {
  if (p.kind !== "output" || !p.artifact || !p.source.canArtifactView?.() || !p.source.artifactView) return false
  const o = p.message.output!
  try {
    const view = await loadArtifactView(
      p.source,
      { key: p.message.fence.key, conversation_id: p.message.fence.conversation_id, message_id: p.message.id, artifact_id: o.artifact_id },
      o.sha256,
      p.signal,
      { bypassCache: p.attempt > 0 },
    )
    if (p.signal.aborted || p.source.current?.() === false) return true
    p.onResolved?.(view.output)
    const shellBlob = view.assets.length === 0 ? new Blob([view.html], { type: "text/html" }) : null
    p.onValue({
      blob: shellBlob,
      name: view.output.name,
      html: view.html,
      links: extractArtifactLinks(view.html),
      pictureURL: "",
      pdfURL: "",
      markdown: null,
      output: view.output,
      assets: view.assets,
    })
    await hydrateArtifactAssets(
      p.source, p.message, o.artifact_id, view.output.sha256, view.assets,
      p.hydrated, p.hydrator, p.signal, p.onStaleVersion,
    )
    return true
  } catch (viewError) {
    if (p.signal.aborted || p.source.current?.() === false) return true
    const code = errorCode(viewError)
    if (code !== "pa_unsupported" && code !== "pa_capacity_full") throw viewError
    return false
  }
}

export async function loadViewerContent(p: LoadViewerParams): Promise<void> {
  if (await tryLoadProgressiveArtifact(p)) return
  let blob: Blob
  let loadedName = p.name
  let html = ""
  let output: W.ProjectAssistantOutput | undefined
  if (p.kind === "output") {
    const o = p.message.output!
    const result = await loadOutput(
      p.source,
      { key: p.message.fence.key, conversation_id: p.message.fence.conversation_id, message_id: p.message.id, id: o.artifact_id ? "" : o.id, artifact_id: o.artifact_id, offset: 0 },
      p.signal,
      p.onProgress,
      { expectedSHA256: o.sha256, bypassCache: p.attempt > 0 },
    )
    blob = result.blob
    output = result.output
    loadedName = result.output.name
    html = p.artifact ? await blob.text() : ""
  } else if (p.file) {
    blob = await loadInput(
      p.source,
      { key: p.message.fence.key, conversation_id: p.message.fence.conversation_id, message_id: p.message.id, id: p.file.id, offset: 0 },
      p.file,
      p.signal,
      p.onProgress,
    )
  } else {
    if (!p.source.attachment || !p.attachment) throw { error: { code: "pa_unsupported" } }
    blob = await p.source.attachment(p.message.fence.key, p.attachment.id, p.signal)
    if (blob.size !== p.attachment.bytes || blob.type !== p.attachment.media_type) throw { error: { code: "pa_invalid" } }
    loadedName = p.attachment.id + "." + ({ "image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp" }[blob.type] ?? "bin")
    p.onProgress(blob.size, blob.size)
  }
  const isPDF = p.pdf && (await blob.slice(0, 5).text()) === "%PDF-"
  const markdown = p.markdownFile ? await markdownText(blob, p.markdownMaxBytes) : null
  if (!p.artifact && p.htmlFile) html = await htmlPreviewText(blob, p.htmlMaxBytes ?? 0)
  const pictureType = p.artifact || html ? "" : p.attachment ? p.attachment.media_type : await sniffImageBlob(blob)
  if (p.signal.aborted || p.source.current?.() === false) return
  if (output) p.onResolved?.(output)
  const previewURL = previewObjectURL(blob, pictureType, isPDF)
  p.onPreviewURL(previewURL)
  p.onValue({
    blob,
    name: loadedName,
    html,
    links: extractArtifactLinks(html),
    pictureURL: pictureType ? previewURL : "",
    pdfURL: isPDF ? previewURL : "",
    markdown,
    output,
  })
}

import { attachVoiceDiagnostics } from "../realtime/voice-events.js"
import { captureApiTarget, installCloudTransport } from "../api-client.js"
import { CloudRelayTransport } from "./api-transport.js"
import { terminalHost } from "./terminal-host.js"
import { readingThrough } from "./machine-switch.js"
import { carryPictures } from "../session/media/transcript-images.js"
import type { StreamHandle, StreamHandlers, StreamTransport } from "@clawdline/core"
import type { CloudReadClient, RelayReader } from "./relay-reader.js"

let activeReader: RelayReader | null = null
let cloudConnectionRetry: (() => void) | null = null

/** Keep a remediation's settings requests on the machine that refused the send. */
export const captureMachineFetch = captureApiTarget
/** Record a failed card without its message, attachment, session or request identifier. */
export async function recordSendDiagnostic(code: string): Promise<void> {
  if (!activeReader) throw new Error("Diagnostic delivery is unavailable")
  await activeReader.recordSendDiagnostic(code)
}
/** The Board's Session list read failed; the local console has no reader and records nothing. */
export function recordSessionListFailure(failure: { code: string; elapsedMs: number }): boolean {
  return activeReader?.reportSessionListFailure(failure) ?? false
}
export function setCloudConnectionRetry(retry: (() => void) | null): void {
  cloudConnectionRetry = retry
}
/** A message card's retry may wake a parked browser line; the local console has no reader. */
export function retryCloudConnection(): void {
  cloudConnectionRetry?.()
}
const fleetListeners = new Set<{ url: string; handlers: StreamHandlers; handle: StreamHandle }>()
const changingFleet: StreamTransport = {
  open(url, handlers) {
    const slot = { url, handlers, handle: activeReader!.stream().open(url, handlers) }
    fleetListeners.add(slot)
    return { close() { slot.handle.close(); fleetListeners.delete(slot) } }
  },
}

export function readThroughRelay(reader: RelayReader): void {
  const previous = activeReader
  if (previous === reader) return
  activeReader = reader
  installCloudTransport(new CloudRelayTransport(reader, () => terminalHost()?.client as CloudReadClient | undefined ?? null, changingFleet))
  readingThrough(reader)
  if (previous) {
    for (const slot of fleetListeners) {
      slot.handle.close()
      slot.handle = reader.stream().open(slot.url, slot.handlers)
    }
    return
  }
  attachVoiceDiagnostics((row) => activeReader?.reportVoiceDiagnostic(row))
  carryPictures(async (artifact, session, size) => {
    const res = await captureApiTarget().fetch(
      "/v1/artifacts/images/" + encodeURIComponent(artifact.id) + "?session=" + encodeURIComponent(session) +
        (size === "thumb" ? "&size=thumb" : ""),
    )
    if (!res.ok) {
      // The tile says the refusal in its own words, by its code
      // (`describeArtifactFailure`): a picture too large for one envelope says
      // its size rather than drawing a broken image.
      const body = (await res.json().catch(() => null)) as { error?: { code?: unknown } | string } | null
      const code = typeof body?.error === "string" ? body.error : body?.error?.code
      throw Object.assign(new Error("picture not carried"), { code: typeof code === "string" ? code : "read_failed" })
    }
    const url = URL.createObjectURL(await res.blob())
    return { url, release: () => URL.revokeObjectURL(url) }
  })
}

import type { SourceClient } from "./client"
import { failure } from "./client.ts"
import { loadInput, INPUT_CHUNK_BYTES, INPUT_DOWNLOAD_CONCURRENCY, inputChunk, inputMetadata } from "./inputs.ts"
import type { LibraryItem } from "./library-items"
import { loadOutput, OUTPUT_CHUNK_BYTES, OUTPUT_CHUNK_CONCURRENCY, outputChunk, outputMetadata } from "./outputs.ts"

type VideoItem = Exclude<LibraryItem, {kind:"picture"}>

export function isBotVideo(item: LibraryItem): item is VideoItem {
  const file = item.kind === "input" ? item.file : item.kind === "output" ? item.message.output : null
  return !!file && !file.deleted && !(item.kind === "output" && item.message.output!.artifact_id) &&
    /\.(mp4|m4v|mov)$/i.test(file.name.trimEnd())
}

/** The source verifies the entire immutable snapshot before serving each range.
 * Only the decoder consumes partial bytes. Downloads retain full digest verification. */
export function botVideo(source: SourceClient, item: VideoItem, progress: (percent:number) => void) {
  const {message} = item
  const file = item.kind === "input" ? inputMetadata(item.file) : outputMetadata(message.output!)
  if (!isBotVideo(item) || !file.bytes) throw failure("pa_invalid")
  const request = {key:message.fence.key, conversation_id:message.fence.conversation_id, message_id:message.id, id:file.id}
  const chunkSize = item.kind === "input" ? INPUT_CHUNK_BYTES : OUTPUT_CHUNK_BYTES
  const concurrency = item.kind === "input" ? INPUT_DOWNLOAD_CONCURRENCY : OUTPUT_CHUNK_CONCURRENCY
  return {
    path:file.name, seekable:true,
    async stream(sink:unknown, startTime:number, signal:AbortSignal) {
      const check = () => {
        if (signal.aborted) throw new DOMException("Aborted", "AbortError")
        if (source.current?.() === false) throw failure("pa_revoked")
      }
      const read = async (offset:number) => {
        check()
        let raw:string
        if (item.kind === "input") {
          if (!source.input) throw failure("pa_unsupported")
          const input = {...request, offset}
          raw = inputChunk(input, offset, await source.input(input, signal), item.file)
        } else {
          if (!source.output) throw failure("pa_unsupported")
          const q = {...request, offset, artifact_id:""}
          const result = outputChunk(q, offset, await source.output(q, signal), message.output!)
          if (result.out.artifact_id) throw failure("pa_scope_denied")
          raw = result.raw
        }
        check()
        const bytes = new Uint8Array(raw.length)
        for (let i=0; i<raw.length; i++) bytes[i] = raw.charCodeAt(i)
        return {bytes, total:file.bytes}
      }
      const [{mp4Stream}, first] = await Promise.all([import("../lib/mp4-stream.js"), read(0)])
      check()
      await mp4Stream(first, chunkSize, file.bytes, read, {signal, startTime, concurrency, progress}).stream(sink)
    }
  }
}

export async function loadVideoDownload(source:SourceClient,item:VideoItem,signal:AbortSignal):Promise<Blob> {
  const {message}=item
  const request={key:message.fence.key,conversation_id:message.fence.conversation_id,message_id:message.id,offset:0}
  if(item.kind==="input")return loadInput(source,{...request,id:item.file.id},item.file,signal,()=>{})
  const output=message.output!
  const full=await loadOutput(source,{...request,id:output.id,artifact_id:""},signal,undefined,{expectedSHA256:output.sha256})
  if(full.output.sha256!==output.sha256)throw failure("pa_stale_version")
  return full.blob
}

import type { SourceClient } from "./client"
import { errorCode, failure } from "./client.ts"
import { VideoDecoderError } from "../lib/video-stream-player.js"
import { loadInput, INPUT_CHUNK_BYTES, INPUT_DOWNLOAD_CONCURRENCY, inputChunk, inputMetadata } from "./inputs.ts"
import type { LibraryItem } from "./library-items"
import { fileDigest, loadOutput, OUTPUT_CHUNK_BYTES, OUTPUT_CHUNK_CONCURRENCY, outputChunk, outputMetadata } from "./outputs.ts"

type VideoItem = Exclude<LibraryItem, {kind:"picture"}>
export type AudioTrack = {name:string;start:number;flags:number;flagByte:number}

export function isBotVideo(item: LibraryItem): item is VideoItem {
  const file = item.kind === "input" ? item.file : item.kind === "output" ? item.message.output : null
  return !!file && !file.deleted && !(item.kind === "output" && item.message.output!.artifact_id) &&
    /\.(mp4|m4v|mov)$/i.test(file.name.trimEnd())
}

/** The source verifies the entire immutable snapshot before serving each range.
 * Only the decoder consumes partial bytes. Downloads retain full digest verification. */
export function botVideo(source: SourceClient, item: VideoItem, progress: (percent:number) => void,
  audio: {audioIndex?:number;onAudio?:(tracks:AudioTrack[],index:number)=>void;onFile?:(file:Blob)=>void} = {}) {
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
      const readOnce = async (offset:number) => {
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
      // A single lost range can be recovered without restarting playback. Share
      // this retry across concurrent reads and honor source backpressure.
      let retried = false
      const read = async (offset:number) => {
        try { return await readOnce(offset) }
        catch (error) {
          if (retried || errorCode(error) !== "pa_offline" || (error as ReturnType<typeof failure>).error.retry_after_seconds > 0) throw error
          retried = true
          return readOnce(offset)
        }
      }
      // An open chat can outlive the deployed streaming module. Wait for
      // source authorization even if the module request fails first.
      const [decoder, first] = await Promise.all([
        import("../lib/mp4-stream.js").catch(cause=>new VideoDecoderError("Streaming module unavailable", {cause})),
        read(0),
      ])
      check()
      if (decoder instanceof VideoDecoderError) throw decoder
      const complete = audio.onFile && (async (bytes:Uint8Array<ArrayBuffer>) => {
        check()
        const hash = await fileDigest(bytes.buffer)
        check()
        if (hash !== file.sha256) throw failure("pa_invalid")
        audio.onFile?.(new Blob([bytes], {type:"video/mp4"}))
      })
      await decoder.mp4Stream(first, chunkSize, file.bytes, read, {signal, startTime, concurrency, progress, audio:{...audio,complete}}).stream(sink)
    }
  }
}

/** Native players can silently pick the first of two enabled tracks, even
 * when both are marked as defaults. Build a playback-only view of the
 * verified file. Mark unselected trak boxes as free space and enable the
 * selected tkhd. Every box length, sample offset and media byte stays put. */
export function videoPlaybackFile(blob:Blob,tracks:AudioTrack[],index:number):Blob {
  const parts:BlobPart[]=[]
  let cursor=0
  if(tracks.length&&!tracks[index])throw failure("pa_invalid")
  for(const [i,track] of tracks.entries()){
    const selected=i===index
    const start=selected?track.flagByte:track.start+4
    const end=start+(selected?1:4)
    if(!Number.isSafeInteger(start)||start<cursor||end>blob.size)throw failure("pa_invalid")
    parts.push(blob.slice(cursor,start),selected?new Uint8Array([track.flags|1]):"free")
    cursor=end
  }
  parts.push(blob.slice(cursor))
  return new Blob(parts,{type:"video/mp4"})
}

export async function loadVideoDownload(source:SourceClient,item:VideoItem,signal:AbortSignal,
  progress?:(n:number,total:number)=>void):Promise<Blob> {
  const {message}=item
  const request={key:message.fence.key,conversation_id:message.fence.conversation_id,message_id:message.id,offset:0}
  if(item.kind==="input")return loadInput(source,{...request,id:item.file.id},item.file,signal,progress??(()=>{}))
  const output=message.output!
  const full=await loadOutput(source,{...request,id:output.id,artifact_id:""},signal,progress,{bypassCache:true})
  if(full.output.artifact_id)throw failure("pa_scope_denied")
  if(full.output.sha256!==output.sha256||full.output.bytes!==output.bytes||full.output.name!==output.name)throw failure("pa_stale_version")
  return full.blob
}

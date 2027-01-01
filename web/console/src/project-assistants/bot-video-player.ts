import { mountStreamingVideo, VideoDecoderError } from "../lib/video-stream-player.js"
import { botVideo, loadVideoDownload, videoPlaybackFile, type AudioTrack } from "./bot-video.ts"
import { errorCode, failure, type SourceClient } from "./client.ts"

export type AudioSelection = {names:string[];index:number;select:(index:number)=>void}
type VideoItem = Parameters<typeof botVideo>[1]
type Playback = {time:number;playing:boolean;muted:boolean;volume:number;rate:number}
type ViewerEvents = {
  progress:(n:number)=>void
  buffering:(b:boolean)=>void
  error:(code:string)=>void
  audio:(value:AudioSelection|null)=>void
}

function position(player:HTMLElement):Playback|undefined {
  const video=player.querySelector("video")
  if(video)return {time:video.currentTime,playing:!video.paused,muted:video.muted,volume:video.volume,rate:video.playbackRate}
}

function restore(video:HTMLVideoElement,previous?:Playback) {
  if(!previous)return
  video.muted=previous.muted
  video.volume=previous.volume
  video.playbackRate=previous.rate
  if(previous.time>0)video.currentTime=previous.time
  if(!previous.playing)return
  // Starting playback in the middle of a WebKit seek can leave it stalled.
  const resume=()=>{if(video.isConnected)void video.play().catch(()=>{})}
  if(video.seeking)video.addEventListener("seeked",resume,{once:true})
  else resume()
}

/** Keep each decoder and its reads scoped to the current viewer. A decoder
 * refusal may use the fully verified file. A source refusal never may. */
export function startVideo(player:HTMLElement,source:SourceClient,item:VideoItem,signal:AbortSignal,
  errorText:string,events:ViewerEvents) {
  let dispose:(()=>void)|undefined
  let file:Blob|undefined,tracks:AudioTrack[]=[],selected=0
  const name=item.kind==="input"?item.file.name:item.message.output!.name
  const failed=(reason:unknown)=>{
    if(signal.aborted)return
    dispose?.()
    events.audio(null)
    events.buffering(false)
    events.error((reason as {code?:string})?.code==="video_format_unsupported"?"video_format_unsupported":errorCode(reason))
  }
  const switchAudio=(index:number)=>play(index,position(player))
  const showAudio=(choices:AudioTrack[],index:number)=>{
    tracks=choices
    selected=index
    events.audio({names:tracks.map(t=>t.name),index,select:switchAudio})
  }
  const fallback=async(previous?:Playback)=>{
    dispose?.()
    events.audio(null)
    events.buffering(true)
    events.progress(0)
    file??=await loadVideoDownload(source,item,signal,(n,total)=>events.progress(Math.floor(n*100/total)))
    play(selected,previous)
  }
  function play(audioIndex?:number,previous?:Playback) {
    if(signal.aborted)return
    if(source.current?.()===false){failed(failure("pa_revoked"));return}
    dispose?.()
    events.buffering(true)
    try {
      if(file){
        const index=audioIndex??selected
        dispose=mountFile(player,videoPlaybackFile(file,tracks,index),name,events,failed,previous)
        if(tracks.length)showAudio(tracks,index)
        return
      }
      events.progress(0)
      const answer=botVideo(source,item,events.progress,{audioIndex,onAudio:showAudio,onFile:blob=>{file=blob}})
      dispose=mountStreamingVideo(player,answer,errorText,{
        playable:(video:HTMLVideoElement)=>{
          const resume=previous
          previous=undefined
          restore(video,resume)
          if(!video.seeking)events.buffering(false)
        },
        waiting:()=>events.buffering(true),playing:()=>events.buffering(false),
        error:(reason:unknown)=>{
          if(signal.aborted)return
          if(reason instanceof VideoDecoderError)void fallback(previous??position(player)).catch(failed)
          else failed(reason)
        },
      })
    }catch(error){failed(error)}
  }
  events.audio(null)
  play()
  return ()=>{dispose?.();file=undefined}
}

function mountFile(player:HTMLElement,blob:Blob,name:string,events:ViewerEvents,failed:(reason:unknown)=>void,
  previous?:Playback) {
  const video=player.ownerDocument.createElement("video")
  video.className="document-video"
  video.setAttribute("aria-label",name)
  video.controls=true
  video.playsInline=true
  video.disableRemotePlayback=true
  video.preload="auto"
  video.onloadeddata=()=>restore(video,previous)
  video.onseeked=video.oncanplay=video.onplaying=()=>{if(!video.seeking)events.buffering(false)}
  video.onwaiting=()=>events.buffering(true)
  video.onerror=()=>failed({code:"video_format_unsupported"})
  const url=URL.createObjectURL(blob)
  player.replaceChildren(video)
  video.src=url
  return ()=>{
    video.onseeked=video.onloadeddata=video.oncanplay=video.onplaying=video.onwaiting=video.onerror=null
    video.pause()
    video.removeAttribute("src")
    video.load()
    URL.revokeObjectURL(url)
    video.remove()
  }
}

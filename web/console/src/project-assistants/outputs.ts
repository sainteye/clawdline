import type * as W from "@clawdline/contract"
import type {SourceClient} from "./client"
import {failure} from "./client.ts"
import {readSource} from "./read-views.ts"

/** The source owns the same registered 100 MiB/5 MiB/384 KiB bounds. */
export function outputMetadata(o:W.ProjectAssistantOutput):W.ProjectAssistantOutput {
  if(!o||typeof o.id!=="string"||!o.id||typeof o.name!=="string"||!o.name||new TextEncoder().encode(o.name).length>(o.artifact_id?200:128)||/\p{Cc}/u.test(o.name)||!o.artifact_id&&/[\/\\]/.test(o.name)||typeof o.artifact_id!=="string"||!/^[0-9a-f]{64}$/.test(o.sha256)||!Number.isSafeInteger(o.bytes)||o.bytes<0||o.bytes>100*1024*1024||o.artifact_id&&o.bytes>5*1024*1024)throw failure("pa_invalid")
  if(o.quiet!==undefined&&(typeof o.quiet!=="boolean"||o.quiet&&!o.artifact_id))throw failure("pa_invalid")
  if(o.title_version!==undefined&&(!Number.isSafeInteger(o.title_version)||o.title_version<0))throw failure("pa_invalid")
  return o
}

/** The largest shared picture a chat fetches whole to show in place
 * (internal/domain/projectassistant.MaxInlineImageBytes, as Codync's INLINE_BYTES). */
export const INLINE_IMAGE_BYTES=20*1024*1024
const IMAGE_TYPES:Record<string,string>={png:"image/png",jpg:"image/jpeg",jpeg:"image/jpeg",heic:"image/heic",heif:"image/heif",gif:"image/gif",webp:"image/webp",avif:"image/avif",tiff:"image/tiff",tif:"image/tiff",bmp:"image/bmp"}
const TRAILING_LABEL=/(?:\s*(?:\([^()]*\)|\uFF08[^\uFF08\uFF09]*\uFF09|\[[^\[\]]*\]|\u3010[^\u3010\u3011]*\u3011))+\s*$/
const BMP_DIB_SIZES=new Set([12,40,52,56,108,124])
const AVIF_BRANDS=new Set(["avif","avis"])
const HEIC_BRANDS=new Set(["heic","heix","hevc","hevx","mif1","msf1"])
/** A Bot's shared file that shows as a picture: Codync's showsAsImage rule.
 * Trailing parenthetical labels such as "photo.jpg (preview)" keep
 * the underlying extension visible. SVG stays a file: it can carry script. */
export function inlineImageType(o:Pick<W.ProjectAssistantOutput,"name"|"bytes"|"artifact_id">):string {
  if(o.artifact_id||o.bytes<=0||o.bytes>INLINE_IMAGE_BYTES)return ""
  const base=o.name.trimEnd().replace(TRAILING_LABEL,"")
  const dot=base.lastIndexOf(".")
  return dot<0?"":IMAGE_TYPES[base.slice(dot+1).toLowerCase()]??""
}

const ascii4=(b:Uint8Array,at:number)=>String.fromCharCode(b[at],b[at+1],b[at+2],b[at+3])

/** Sniff safe raster image formats from verified bytes. SVG and HTML stay files. */
export function sniffImageBytes(b:Uint8Array):string {
  if(b.length>=8&&b[0]===0x89&&b[1]===0x50&&b[2]===0x4e&&b[3]===0x47&&b[4]===0x0d&&b[5]===0x0a&&b[6]===0x1a&&b[7]===0x0a)return "image/png"
  if(b.length>=3&&b[0]===0xff&&b[1]===0xd8&&b[2]===0xff)return "image/jpeg"
  if(b.length>=6&&b[0]===0x47&&b[1]===0x49&&b[2]===0x46&&b[3]===0x38&&(b[4]===0x37||b[4]===0x39)&&b[5]===0x61)return "image/gif"
  if(b.length>=12&&ascii4(b,0)==="RIFF"&&ascii4(b,8)==="WEBP")return "image/webp"
  if(b.length>=26&&b[0]===0x42&&b[1]===0x4d){
    const dib=(b[14]|(b[15]<<8)|(b[16]<<16)|(b[17]<<24))>>>0
    if(BMP_DIB_SIZES.has(dib))return "image/bmp"
  }
  if(b.length>=4&&(b[0]===0x49&&b[1]===0x49&&b[2]===0x2a&&b[3]===0x00||b[0]===0x4d&&b[1]===0x4d&&b[2]===0x00&&b[3]===0x2a))return "image/tiff"
  if(b.length>=12&&ascii4(b,4)==="ftyp"){
    const size=((b[0]<<24)|(b[1]<<16)|(b[2]<<8)|b[3])>>>0
    const end=Math.min(b.length,size>=12?size:b.length)
    const brands=[ascii4(b,8)]
    for(let at=16;at+4<=end;at+=4)brands.push(ascii4(b,at))
    if(brands.some(brand=>AVIF_BRANDS.has(brand)))return "image/avif"
    if(brands.some(brand=>HEIC_BRANDS.has(brand)))return "image/heic"
  }
  return ""
}

export async function sniffImageBlob(blob:Blob):Promise<string> {
  if(!blob.size)return ""
  return sniffImageBytes(new Uint8Array(await blob.slice(0,64).arrayBuffer()))
}

/** A new load starts at zero. No bytes escape until the whole digest agrees. */
export async function loadOutput(source:SourceClient,q:W.ProjectAssistantOutputRequest,signal:AbortSignal,progress:(n:number,total:number)=>void=()=>{}):Promise<{output:W.ProjectAssistantOutput;blob:Blob}> {
  if(!source.output)throw failure("pa_unsupported")
  const check=()=>{if(signal.aborted)throw new DOMException("Aborted","AbortError");if(source.current?.()===false)throw failure("pa_revoked")}
  let offset=0,metadata:W.ProjectAssistantOutput|null=null,bytes:Uint8Array<ArrayBuffer>|null=null
  do {
    check();const r=await source.output({...q,offset},signal);check()
    if(!r||r.contract_version!=="project-assistants.v1"||r.key?.machine_id!==q.key.machine_id||r.key?.bot_id!==q.key.bot_id||r.conversation_id!==q.conversation_id||r.offset!==offset||!r.message_id||!q.artifact_id&&r.message_id!==q.message_id)throw failure("pa_scope_denied")
    const state=readSource(r.source,q.key.machine_id)
    if(!state.fresh||!state.readable||state.state!=="online"||state.access==="hidden")throw failure("pa_revoked")
    const out=outputMetadata(r.output)
    if(q.artifact_id?out.artifact_id!==q.artifact_id:out.id!==q.id)throw failure("pa_scope_denied")
    if(metadata&&(out.id!==metadata.id||out.sha256!==metadata.sha256||out.bytes!==metadata.bytes||out.name!==metadata.name||out.title_version!==metadata.title_version||out.quiet!==metadata.quiet))throw failure("pa_stale_version")
    if(!metadata){metadata=out;bytes=new Uint8Array(out.bytes)}
    if(typeof r.data!=="string"||r.data.length>4*Math.ceil(384*1024/3))throw failure("pa_invalid")
    let raw:string;try{raw=atob(r.data)}catch{throw failure("pa_invalid")}
    if(raw.length>384*1024||raw.length!==Math.min(384*1024,out.bytes-offset))throw failure("pa_invalid")
    for(let i=0;i<raw.length;i++)bytes![offset+i]=raw.charCodeAt(i)
    offset+=raw.length;progress(offset,out.bytes)
  }while(offset<metadata!.bytes)
  const hash=new Uint8Array(await crypto.subtle.digest("SHA-256",bytes!));check()
  if([...hash].map(n=>n.toString(16).padStart(2,"0")).join("")!==metadata!.sha256)throw failure("pa_invalid")
  const type=metadata!.artifact_id?"text/html":sniffImageBytes(bytes!)||inlineImageType(metadata!)||"application/octet-stream"
  return {output:metadata!,blob:new Blob([bytes!],{type})}
}

const attribute=(s:string)=>s.replaceAll("&","&amp;").replaceAll('"',"&quot;").replaceAll("<","&lt;")
/** Shared CSP for the inner artifact frame and every wrapper frame around it.
 * Nested `about:srcdoc` documents inherit their parent's CSP and enforce the
 * intersection, so outer wrappers must allow the same `data:`/`blob:`/`https:`
 * images and `data:` fonts as the inner document.
 *
 * Tradeoff: allowing `https:` in `img-src` means external images can act as
 * tracking beacons (request timing and IP); accepted by the person for report
 * usability so Bots do not have to inline base64 and hit the 5 MiB artifact
 * limit. `no-referrer` is enforced alongside it, while `http:` images, external
 * scripts, `connect-src`, `frame-src`, `form-action`, `base-uri` and
 * `default-src` stay locked. */
export const ARTIFACT_CSP="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob: https:; font-src data:; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'"
export const ARTIFACT_LINK_MESSAGE="clawdline:artifact-open-link"

/** Only absolute `http:` and `https:` URLs may open from an artifact.
 * `javascript:`, `file:`, `data:`, `blob:`, relative paths and custom schemes
 * stay blocked. */
export function safeArtifactLinkURL(raw:unknown):string|null {
  if(typeof raw!=="string")return null
  const trimmed=raw.trim()
  if(!trimmed||/[\u0000-\u001f\u007f]/.test(trimmed))return null
  let url:URL
  try {
    url=new URL(trimmed)
  } catch {
    return null
  }
  return url.protocol==="http:"||url.protocol==="https:"?url.href:null
}

export function artifactLinkFromMessage(data:unknown):string|null {
  if(!data||typeof data!=="object")return null
  const record=data as {type?:unknown;href?:unknown}
  if(record.type!==ARTIFACT_LINK_MESSAGE)return null
  return safeArtifactLinkURL(record.href)
}

export function handleArtifactLinkMessage(
  event:{source:unknown;data:unknown},
  allowSource:(source:unknown)=>boolean,
  open:(url:string)=>void,
  userActivation?:{isActive:boolean},
):boolean {
  if(!allowSource(event.source))return false
  if(userActivation&&!userActivation.isActive)return false
  const url=artifactLinkFromMessage(event.data)
  if(!url)return false
  open(url)
  return true
}

export function openExternalArtifactLink(url:string,doc:Document=document):void {
  const safe=safeArtifactLinkURL(url)
  if(!safe)return
  const a=doc.createElement("a")
  a.href=safe
  a.target="_blank"
  a.rel="noopener noreferrer"
  a.click()
}

/** Listen for validated `http:`/`https:` link clicks relayed from active
 * `.pa-artifact-frame` wrappers while keeping both artifact iframes at
 * `sandbox="allow-scripts"` (no `allow-same-origin`, `allow-top-navigation` or
 * untrusted `allow-popups`). */
export function subscribeArtifactLinks(win:Window=window,doc:Document=document):()=>void {
  const onMessage=(event:MessageEvent)=>{
    handleArtifactLinkMessage(
      event,
      source=>source!=null&&[...doc.querySelectorAll<HTMLIFrameElement>("iframe.pa-artifact-frame")].some(frame=>frame.contentWindow===source),
      url=>openExternalArtifactLink(url,doc),
      (win.navigator as Navigator&{userActivation?:{isActive:boolean}}).userActivation,
    )
  }
  win.addEventListener("message",onMessage)
  return()=>win.removeEventListener("message",onMessage)
}

/** Trusted link opener for the standalone blob tab created by `openBrowser`. */
export const ARTIFACT_TAB_LINK_SCRIPT=`addEventListener("message",function(e){var f=document.querySelector("iframe");if(!f||e.source!==f.contentWindow)return;if(navigator.userActivation&&!navigator.userActivation.isActive)return;var d=e.data;if(!d||d.type!==${JSON.stringify(ARTIFACT_LINK_MESSAGE)}||typeof d.href!=="string")return;try{var u=new URL(d.href);if(u.protocol!=="http:"&&u.protocol!=="https:")return;var a=document.createElement("a");a.href=u.href;a.target="_blank";a.rel="noopener noreferrer";a.click()}catch(_){}})`

const innerLinkScript=`<script>document.addEventListener("click",function(e){var el=e.target;if(el&&!el.closest)el=el.parentElement;var a=el&&el.closest?el.closest("a[href],area[href]"):null;if(!a)return;var raw=(a.getAttribute("href")||"").trim();if(raw.charAt(0)==="#")return;e.preventDefault();if(!e.isTrusted)return;try{var u=new URL(raw);if(u.protocol==="http:"||u.protocol==="https:")parent.postMessage({type:${JSON.stringify(ARTIFACT_LINK_MESSAGE)},href:u.href},"*")}catch(_){}},true)</script>`
const outerLinkRelayScript=`<script>addEventListener("message",function(e){var f=document.querySelector("iframe");if(!f||e.source!==f.contentWindow)return;var d=e.data;if(!d||d.type!==${JSON.stringify(ARTIFACT_LINK_MESSAGE)}||typeof d.href!=="string")return;try{var u=new URL(d.href);if(u.protocol==="http:"||u.protocol==="https:")parent.postMessage({type:${JSON.stringify(ARTIFACT_LINK_MESSAGE)},href:u.href},"*")}catch(_){}})</script>`

// Measure the fallback in its sandbox, where the document's own layout is visible.
const fitArtifact = `<script>
addEventListener("load", () => {
  const root = document.documentElement;
  const fit = () => {
    root.style.zoom = "1";
    root.style.zoom = String(Math.min(1, innerWidth / root.scrollWidth));
  };
  fit();
  addEventListener("resize", fit);
  document.fonts.ready.then(fit);
});
</script>`
/** The trusted outer frame's policy rejects every navigation by its child.
 * Both frames have opaque origins, no app storage, popups, forms or top navigation.
 * Trusted `http:`/`https:` link clicks are relayed to the console host to open
 * in the default browser (desktop shell) or a new tab (web browser). */
export function artifactFrame(html:string,fit=false):string {
  const inner=`<meta http-equiv="Content-Security-Policy" content="${ARTIFACT_CSP}"><meta name="referrer" content="no-referrer">${innerLinkScript}${fit?fitArtifact:""}${html}`
  return `<meta http-equiv="Content-Security-Policy" content="${ARTIFACT_CSP}"><meta name="referrer" content="no-referrer"><style>html,body,iframe{margin:0;width:100%;height:100%;border:0}</style><iframe title="Artifact content" sandbox="allow-scripts" referrerpolicy="no-referrer" srcdoc="${attribute(inner)}"></iframe>${outerLinkRelayScript}`
}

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
 * Exposure accepted by the person for report usability: `img-src https:` lets
 * an artifact's own script send anything it can read, including the whole
 * report's content, to any HTTPS host by encoding it into an image or CSS
 * `url()` address. It is a content exfiltration channel, not only a view
 * beacon. Bots no longer have to inline base64 and hit the 5 MiB artifact
 * limit. `http:` images, external scripts, `connect-src`, `frame-src`,
 * `form-action`, `base-uri` and `default-src` stay locked, and the referrer
 * is withheld (see `stripArtifactReferrerPolicy`). */
export const ARTIFACT_CSP="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob: https:; font-src data:; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'"
export const ARTIFACT_LINK_MESSAGE="clawdline:artifact-open-link"
/** The longest link address an artifact may open. */
export const ARTIFACT_LINK_URL_MAX_BYTES=8192
/** A relayed link must arrive within this long of the real click that made it. */
export const ARTIFACT_LINK_CLICK_WINDOW_MS=1000
/** At most one artifact link opens per this interval, across every artifact. */
export const ARTIFACT_LINK_MIN_INTERVAL_MS=1000
/** At most this many links open from one artifact frame per burst window. */
export const ARTIFACT_LINK_BURST=3
export const ARTIFACT_LINK_BURST_WINDOW_MS=10000
/** Tolerated difference between the frame's and the host's clocks. */
const ARTIFACT_LINK_CLOCK_SKEW_MS=100
/** Cloud's console; an artifact link to it would load in the Cloud tab. */
export const ARTIFACT_CLOUD_ORIGIN="https://app.clawdline.com"
const ARTIFACT_LINK_KEY_PREFIX='<meta name="clawdline-artifact-link-key" content="'

/** Origins an artifact link may never open: the console that is showing it
 * (the shell would load it in its own window, with the token) and Cloud. */
export function artifactLinkBlockedOrigins(location:{origin:string}|undefined=globalThis.location):string[] {
  return [ARTIFACT_CLOUD_ORIGIN,...(location&&/^https?:\/\//.test(location.origin)?[location.origin]:[])]
}

/** Only absolute `http:` and `https:` URLs may open from an artifact.
 * `javascript:`, `file:`, `data:`, `blob:`, relative paths, custom schemes,
 * addresses with credentials, over-long addresses and the console's or
 * Cloud's own origin stay blocked. */
export function safeArtifactLinkURL(raw:unknown,blockedOrigins:readonly string[]=artifactLinkBlockedOrigins()):string|null {
  if(typeof raw!=="string"||raw.length>ARTIFACT_LINK_URL_MAX_BYTES)return null
  const trimmed=raw.trim()
  if(!trimmed||/[\u0000-\u001f\u007f]/.test(trimmed))return null
  let url:URL
  try {
    url=new URL(trimmed)
  } catch {
    return null
  }
  if(url.protocol!=="http:"&&url.protocol!=="https:")return null
  if(url.username||url.password||url.href.length>ARTIFACT_LINK_URL_MAX_BYTES)return null
  if(blockedOrigins.includes(url.origin))return null
  return url.href
}

/** The addresses the share menu lists from an artifact: what an artifact may
 * open, plus `mailto:`, which the person clicks in the console itself. */
export function artifactListedLink(raw:unknown):string|null {
  if(typeof raw==="string"&&/^\s*mailto:/i.test(raw)&&raw.length<=ARTIFACT_LINK_URL_MAX_BYTES&&!/[\u0000-\u001f\u007f]/.test(raw.trim())){
    try {
      const url=new URL(raw.trim())
      return url.protocol==="mailto:"?url.href:null
    } catch {
      return null
    }
  }
  return safeArtifactLinkURL(raw)
}

/** The per-frame key `artifactFrame` wrote at the start of a wrapper's srcdoc. */
export function artifactFrameLinkKey(srcdoc:string|null|undefined):string|null {
  if(!srcdoc?.startsWith(ARTIFACT_LINK_KEY_PREFIX))return null
  const key=srcdoc.slice(ARTIFACT_LINK_KEY_PREFIX.length,ARTIFACT_LINK_KEY_PREFIX.length+32)
  return /^[0-9a-f]{32}$/.test(key)&&srcdoc.startsWith('">',ARTIFACT_LINK_KEY_PREFIX.length+32)?key:null
}

export type ArtifactLinkGate={lastOpenAt:number;frames:WeakMap<object,{key:string;seq:number;opens:number[]}>}
export const newArtifactLinkGate=():ArtifactLinkGate=>({lastOpenAt:-Infinity,frames:new WeakMap()})

/** Decides whether one relayed link message opens. It opens only when the
 * message carries the frame's secret key and a sequence number not used
 * before (the inner frame's trusted click handler is the only holder of the
 * key), arrived within a second of that click, the artifact frame holds the
 * focus (the person is using the artifact, not the console), and the global
 * and per-frame rate limits allow it. Everything else is dropped. */
export function admitArtifactLink(
  gate:ArtifactLinkGate,
  data:unknown,
  frame:{id:object;key:string|null;focused:boolean}|null,
  env:{now:number;userActive?:boolean;blockedOrigins?:readonly string[]},
):string|null {
  if(!frame?.key||!frame.focused||env.userActive===false)return null
  if(!data||typeof data!=="object")return null
  const d=data as {type?:unknown;href?:unknown;key?:unknown;seq?:unknown;at?:unknown}
  if(d.type!==ARTIFACT_LINK_MESSAGE||d.key!==frame.key)return null
  if(typeof d.seq!=="number"||!Number.isSafeInteger(d.seq)||d.seq<1||typeof d.at!=="number"||!Number.isFinite(d.at))return null
  let state=gate.frames.get(frame.id)
  if(!state||state.key!==frame.key){state={key:frame.key,seq:0,opens:[]};gate.frames.set(frame.id,state)}
  if(d.seq<=state.seq)return null
  state.seq=d.seq
  if(env.now-d.at>ARTIFACT_LINK_CLICK_WINDOW_MS||d.at-env.now>ARTIFACT_LINK_CLOCK_SKEW_MS)return null
  const url=safeArtifactLinkURL(d.href,env.blockedOrigins)
  if(!url)return null
  if(env.now-gate.lastOpenAt<ARTIFACT_LINK_MIN_INTERVAL_MS)return null
  state.opens=state.opens.filter(t=>env.now-t<ARTIFACT_LINK_BURST_WINDOW_MS)
  if(state.opens.length>=ARTIFACT_LINK_BURST)return null
  gate.lastOpenAt=env.now
  state.opens.push(env.now)
  return url
}

type ShellLinkWindow=Window&{webkit?:{messageHandlers?:{shellOpenArtifactLink?:{postMessage(body:unknown):void}}}}

/** Opens an admitted artifact link outside the console. The macOS shell gets
 * it through its own handler, which always hands it to the default browser;
 * a web browser opens a new tab with no opener and no referrer. */
export function openExternalArtifactLink(url:string,win:Window=window,doc:Document=document):void {
  const safe=safeArtifactLinkURL(url,artifactLinkBlockedOrigins(win.location))
  if(!safe)return
  const shell=(win as ShellLinkWindow).webkit?.messageHandlers?.shellOpenArtifactLink
  if(shell){
    shell.postMessage({url:safe})
    return
  }
  const a=doc.createElement("a")
  a.href=safe
  a.target="_blank"
  a.rel="noopener noreferrer"
  a.click()
}

/** Listen for link clicks relayed from `.pa-artifact-frame` wrappers and
 * open each one `admitArtifactLink` allows. Both artifact iframes keep
 * `sandbox="allow-scripts"` (no `allow-same-origin`, `allow-top-navigation`
 * or `allow-popups`). */
export function subscribeArtifactLinks(win:Window=window,doc:Document=document):()=>void {
  const gate=newArtifactLinkGate()
  const onMessage=(event:MessageEvent)=>{
    if(event.source==null)return
    const frame=[...doc.querySelectorAll<HTMLIFrameElement>("iframe.pa-artifact-frame")].find(f=>f.contentWindow===event.source)
    if(!frame)return
    const url=admitArtifactLink(gate,event.data,
      {id:frame,key:artifactFrameLinkKey(frame.getAttribute("srcdoc")),focused:doc.activeElement===frame&&doc.hasFocus()},
      {now:win.performance.timeOrigin+win.performance.now(),userActive:(win.navigator as Navigator&{userActivation?:{isActive:boolean}}).userActivation?.isActive,blockedOrigins:artifactLinkBlockedOrigins(win.location)})
    if(url)openExternalArtifactLink(url,win,doc)
  }
  win.addEventListener("message",onMessage)
  return()=>win.removeEventListener("message",onMessage)
}

const j=JSON.stringify
/** The same admission as `admitArtifactLink`, for the standalone blob tab
 * `openBrowser` creates, which cannot import this module. The tab's own
 * origin is the console's, so `location.origin` is blocked there too. */
export const ARTIFACT_TAB_LINK_SCRIPT=`(function(){var T=${j(ARTIFACT_LINK_MESSAGE)},P=${j(ARTIFACT_LINK_KEY_PREFIX)},C=${j(ARTIFACT_CLOUD_ORIGIN)},M=${ARTIFACT_LINK_URL_MAX_BYTES},W=${ARTIFACT_LINK_CLICK_WINDOW_MS},S=${ARTIFACT_LINK_CLOCK_SKEW_MS},I=${ARTIFACT_LINK_MIN_INTERVAL_MS},B=${ARTIFACT_LINK_BURST},BW=${ARTIFACT_LINK_BURST_WINDOW_MS},last=-1/0,st=null;`
+`function key(f){var s=f.getAttribute("srcdoc")||"";if(s.slice(0,P.length)!==P)return null;var k=s.slice(P.length,P.length+32);return /^[0-9a-f]{32}$/.test(k)&&s.slice(P.length+32,P.length+34)==='">'?k:null}`
+`function safe(r){if(typeof r!=="string"||r.length>M)return null;r=r.trim();if(!r||/[\\u0000-\\u001f\\u007f]/.test(r))return null;var u;try{u=new URL(r)}catch(_){return null}if(u.protocol!=="http:"&&u.protocol!=="https:")return null;if(u.username||u.password||u.href.length>M)return null;if(u.origin===C||u.origin===location.origin)return null;return u.href}`
+`addEventListener("message",function(e){var f=document.querySelector("iframe");if(!f||e.source==null||e.source!==f.contentWindow)return;if(document.activeElement!==f||!document.hasFocus())return;if(navigator.userActivation&&!navigator.userActivation.isActive)return;var d=e.data,k=key(f);if(!k||!d||typeof d!=="object"||d.type!==T||d.key!==k)return;if(typeof d.seq!=="number"||!Number.isSafeInteger(d.seq)||d.seq<1||typeof d.at!=="number"||!isFinite(d.at))return;if(!st||st.key!==k)st={key:k,seq:0,opens:[]};if(d.seq<=st.seq)return;st.seq=d.seq;var n=performance.timeOrigin+performance.now();if(n-d.at>W||d.at-n>S)return;var u=safe(d.href);if(!u)return;if(n-last<I)return;st.opens=st.opens.filter(function(t){return n-t<BW});if(st.opens.length>=B)return;last=n;st.opens.push(n);var a=document.createElement("a");a.href=u;a.target="_blank";a.rel="noopener noreferrer";a.click()})})()`

/** The inner frame's link handler. It runs before the artifact's own code,
 * removes its own script element so the key cannot be read from the DOM, and
 * listens first on the window's capture phase so the artifact cannot stop it.
 * Same-document `#fragment` links scroll in the frame: srcdoc resolves them
 * against the console's address, so letting the default run would be a
 * cross-document navigation the wrapper blocks, leaving an error page. Other
 * links send one keyed, numbered message per trusted click; `a.click()` and
 * synthetic events are untrusted and send nothing. */
const innerLinkScript=(key:string)=>`<script>(function(){var s=document.currentScript;if(s)s.remove();var K=${j(key)},T=${j(ARTIFACT_LINK_MESSAGE)},n=0,p=parent,U=URL,F=performance;`
+`addEventListener("click",function(e){var el=e.target;if(el&&el.nodeType!==1)el=el.parentElement;var a=el&&el.closest?el.closest("a[href],area[href]"):null;if(!a)return;e.preventDefault();var raw=(a.getAttribute("href")||"").trim();`
+`if(raw.charAt(0)==="#"){var id=raw.slice(1);try{id=decodeURIComponent(id)}catch(_){}var t=id?document.getElementById(id)||document.getElementsByName(id)[0]:null;if(t&&t.scrollIntoView)t.scrollIntoView();else if(!id||id.toLowerCase()==="top")scrollTo(0,0);return}`
+`if(!e.isTrusted)return;try{var u=new U(raw);if(u.protocol==="http:"||u.protocol==="https:")p.postMessage({type:T,href:u.href,key:K,seq:++n,at:F.timeOrigin+F.now()},"*")}catch(_){}},true)})()</script>`
const outerLinkRelayScript=`<script>addEventListener("message",function(e){var f=document.querySelector("iframe");if(!f||e.source!==f.contentWindow)return;var d=e.data;if(!d||d.type!==${j(ARTIFACT_LINK_MESSAGE)}||typeof d.href!=="string"||typeof d.key!=="string"||typeof d.seq!=="number"||typeof d.at!=="number")return;parent.postMessage({type:d.type,href:d.href,key:d.key,seq:d.seq,at:d.at},"*")})</script>`

/** Removes every `<meta name="referrer">` and `referrerpolicy` attribute from
 * artifact HTML so the wrapper's `no-referrer`, written before it, stays the
 * only policy. WebKit lets a later policy override ours and would send the
 * console's full address, query included, with every image request. Script
 * that adds a policy at run time is not covered. */
export function stripArtifactReferrerPolicy(html:string,parse:((html:string)=>Document)|null=typeof DOMParser==="undefined"?null:h=>new DOMParser().parseFromString(h,"text/html")):string {
  if(!parse){
    // Runtimes without a DOM (unit tests): remove the same things textually.
    return html.replace(/<meta\b[^>]*\bname\s*=\s*["']?\s*referrer\b[^>]*>/gi,"").replace(/\sreferrerpolicy\s*=\s*("[^"]*"|'[^']*'|[^\s>]*)/gi,"").replace(/\sreferrerpolicy(?=[\s/>])/gi,"")
  }
  const doc=parse(html)
  const roots:ParentNode[]=[doc]
  let changed=false
  for(let i=0;i<roots.length;i++){
    const root=roots[i]
    root.querySelectorAll("template").forEach(t=>roots.push((t as HTMLTemplateElement).content))
    root.querySelectorAll("meta[name]").forEach(m=>{if(m.getAttribute("name")!.trim().toLowerCase()==="referrer"){m.remove();changed=true}})
    root.querySelectorAll("[referrerpolicy]").forEach(el=>{el.removeAttribute("referrerpolicy");changed=true})
  }
  return changed?doc.documentElement.outerHTML:html
}

const newLinkKey=()=>[...crypto.getRandomValues(new Uint8Array(16))].map(n=>n.toString(16).padStart(2,"0")).join("")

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
 * Trusted `http:`/`https:` link clicks are relayed, with the frame's secret
 * key, to the console host, which opens them in the default browser (desktop
 * shell) or a new tab (web browser). The key leads the wrapper so the host
 * can read it from the iframe's srcdoc. */
export function artifactFrame(html:string,fit=false,key:string=newLinkKey()):string {
  const inner=`<meta http-equiv="Content-Security-Policy" content="${ARTIFACT_CSP}"><meta name="referrer" content="no-referrer">${innerLinkScript(key)}${fit?fitArtifact:""}${stripArtifactReferrerPolicy(html)}`
  return `${ARTIFACT_LINK_KEY_PREFIX}${key}"><meta http-equiv="Content-Security-Policy" content="${ARTIFACT_CSP}"><meta name="referrer" content="no-referrer"><style>html,body,iframe{margin:0;width:100%;height:100%;border:0}</style><iframe title="Artifact content" sandbox="allow-scripts" referrerpolicy="no-referrer" srcdoc="${attribute(inner)}"></iframe>${outerLinkRelayScript}`
}

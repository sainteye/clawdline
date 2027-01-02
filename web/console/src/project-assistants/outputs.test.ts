import {readFileSync} from "node:fs"
import {createFile} from "mp4box"
import {botVideo,isBotVideo,loadVideoDownload,videoPlaybackFile,type AudioTrack} from "./bot-video.ts"
import {test} from "node:test"
import assert from "node:assert/strict"
import type * as W from "@clawdline/contract"
import type {SourceClient} from "./client"
import {ARTIFACT_ASSET_PREFIX,ARTIFACT_CSP,ARTIFACT_LINK_MESSAGE,ARTIFACT_LINK_URL_MAX_BYTES,artifactTabLinkScript,INLINE_IMAGE_BYTES,isHTMLFileName,MAX_HTML_PREVIEW_BYTES,OUTPUT_CHUNK_BYTES,admitArtifactLink,artifactFrame,artifactFrameLinkKey,artifactListedLink,clearOutputCaches,inlineImageType,loadArtifactAsset,loadArtifactView,loadOutput,loadOutputThumb,newArtifactLinkGate,openExternalArtifactLink,outputMetadata,reassembleArtifactHTML,safeArtifactLinkURL,sniffImageBlob,sniffImageBytes,stripArtifactReferrerPolicy,subscribeArtifactLinks,viewerDownloadName} from "./outputs.ts"
import {errorCode,failure} from "./client.ts"

const key={machine_id:"machine",bot_id:"bot"},q:W.ProjectAssistantOutputRequest={key,conversation_id:"chat",message_id:"message",id:"output",artifact_id:"",offset:0}
async function fixture(bytes:Uint8Array<ArrayBuffer>) {
  const hash=[...new Uint8Array(await crypto.subtle.digest("SHA-256",bytes))].map(n=>n.toString(16).padStart(2,"0")).join("")
  const output:W.ProjectAssistantOutput={id:"output",name:"binary",bytes:bytes.length,sha256:hash,artifact_id:""}
  const calls:number[]=[]
  const source={machineID:key.machine_id,current:()=>true,async output(r:W.ProjectAssistantOutputRequest):Promise<W.ProjectAssistantOutputResponse>{calls.push(r.offset);return{contract_version:"project-assistants.v1",key,conversation_id:"chat",message_id:"message",offset:r.offset,output,data:Buffer.from(bytes.subarray(r.offset,r.offset+384*1024)).toString("base64"),source:{machine_id:key.machine_id,state:"online",access:"interactive",readable:true,writable:true,fresh:true,observed_at:"",capabilities:[]}}}} as unknown as SourceClient
  return{source,output,calls}
}

test("output reads verify all chunks and exact empty/binary snapshots before export",async()=>{
  for(const bytes of [new Uint8Array(),new Uint8Array(384*1024+3).fill(255)]){
    const f=await fixture(bytes),r=await loadOutput(f.source,q,new AbortController().signal)
    assert.deepEqual(new Uint8Array(await r.blob.arrayBuffer()),bytes)
    assert.deepEqual(f.calls,bytes.length?[0,384*1024]:[0])
  }
})

test("output reads refuse corrupt, partial, foreign and changed snapshots",async()=>{
  for(const change of ["corrupt","partial","foreign","changed"]){
    const f=await fixture(new Uint8Array(384*1024+1)),read=f.source.output!
    f.source.output=async(r,s)=>{const answer=await read(r,s);if(change==="corrupt")answer.data="/"+answer.data.slice(1);if(change==="partial")answer.data="";if(change==="foreign")answer.conversation_id="foreign";if(change==="changed"&&r.offset)answer.output={...answer.output,id:"replacement"};return answer}
    await assert.rejects(()=>loadOutput(f.source,q,new AbortController().signal),e=>["pa_invalid","pa_scope_denied","pa_stale_version"].includes(errorCode(e)))
  }
  assert.throws(()=>outputMetadata({id:"x",name:"../escape",bytes:0,sha256:"0".repeat(64),artifact_id:""}),e=>errorCode(e)==="pa_invalid")
})

test("closing or revoking a view discards ignored late bytes and stops subsequent reads",async()=>{
  for(const revoke of [false,true]){
    const f=await fixture(new Uint8Array(384*1024+1)),control=new AbortController(),read=f.source.output!;let live=true,release!:()=>void
    f.source.current=()=>live
    f.source.output=async(r,s)=>{const answer=await read(r,s);await new Promise<void>(resolve=>{release=resolve});return answer}
    const pending=loadOutput(f.source,q,control.signal)
    while(!release)await new Promise(resolve=>setImmediate(resolve))
    if(revoke)live=false;else control.abort();release()
    await assert.rejects(pending,e=>revoke?errorCode(e)==="pa_revoked":(e as Error).name==="AbortError")
    assert.deepEqual(f.calls,[0])
  }
})

test("a shared picture up to 20 MiB shows in place; anything else stays a file card",async()=>{
  const file=(name:string,bytes=1024,artifact_id="")=>({name,bytes,artifact_id})
  assert.equal(inlineImageType(file("daidai_working.jpg")),"image/jpeg")
  assert.equal(inlineImageType(file("Shot.PNG")),"image/png")
  assert.equal(inlineImageType(file("a.webp",INLINE_IMAGE_BYTES)),"image/webp")
  assert.equal(inlineImageType(file("photo.jpg（預覽）")),"image/jpeg")
  assert.equal(inlineImageType(file("photo.jpg (preview)")),"image/jpeg")
  assert.equal(inlineImageType(file("scan.png [1]【預覽】")),"image/png")
  assert.equal(inlineImageType(file("photo.avif")),"image/avif")
  assert.equal(inlineImageType(file("photo.tif")),"image/tiff")
  for(const f of [file("a.webp",INLINE_IMAGE_BYTES+1),file("empty.png",0),file("drawing.svg"),file("drawing.svg (preview)"),file("notes.txt"),file("photo.jpg.txt"),file("photo.jpg.txt (copy)"),file("png"),file("png (1)"),file("page.png",1024,"artifact"),file("page.png（預覽）",1024,"artifact")])
    assert.equal(inlineImageType(f),"",f.name)
  const bytes=new Uint8Array([0x89,0x50,0x4e,0x47]),f=await fixture(bytes)
  f.output.name="picture.png"
  assert.equal((await loadOutput(f.source,q,new AbortController().signal)).blob.type,"image/png")
  f.output.name="binary"
  assert.equal((await loadOutput(f.source,q,new AbortController().signal)).blob.type,"application/octet-stream")
})

test("image byte sniffing detects safe raster formats even without a trailing extension",async()=>{
  const box=(major:string,...compat:string[])=>{
    const brands=[major,...compat],size=16+compat.length*4,out=new Uint8Array(size)
    out[3]=size;out.set([0x66,0x74,0x79,0x70],4)
    out.set(Array.from(major,c=>c.charCodeAt(0)),8)
    compat.forEach((b,i)=>out.set(Array.from(b,c=>c.charCodeAt(0)),16+i*4))
    return out
  }
  const bmp=new Uint8Array(26);bmp[0]=0x42;bmp[1]=0x4d;bmp[14]=40
  assert.equal(sniffImageBytes(new Uint8Array([0x89,0x50,0x4e,0x47,0x0d,0x0a,0x1a,0x0a])),"image/png")
  assert.equal(sniffImageBytes(new Uint8Array([0xff,0xd8,0xff,0xe0])),"image/jpeg")
  assert.equal(sniffImageBytes(new TextEncoder().encode("GIF89a")),"image/gif")
  assert.equal(sniffImageBytes(new TextEncoder().encode("RIFF\x00\x00\x00\x00WEBP")),"image/webp")
  assert.equal(sniffImageBytes(bmp),"image/bmp")
  assert.equal(sniffImageBytes(new Uint8Array([0x49,0x49,0x2a,0x00])),"image/tiff")
  assert.equal(sniffImageBytes(new Uint8Array([0x4d,0x4d,0x00,0x2a])),"image/tiff")
  assert.equal(sniffImageBytes(box("mif1","avif")),"image/avif")
  assert.equal(sniffImageBytes(box("heic","mif1")),"image/heic")
  for(const bad of [new Uint8Array(),new Uint8Array([0x89,0x50,0x4e,0x47]),new TextEncoder().encode("BM plain text that is at least 26 bytes long"),new TextEncoder().encode("<svg xmlns='http://www.w3.org/2000/svg'/>"),new TextEncoder().encode("<!doctype html><script>alert(1)</script>"),new TextEncoder().encode("%PDF-1.7")])
    assert.equal(sniffImageBytes(bad),"")
  const jpeg=new Uint8Array([0xff,0xd8,0xff,0xe0,0x00,0x10]),f=await fixture(jpeg)
  f.output.name="preview-image"
  const loaded=await loadOutput(f.source,q,new AbortController().signal)
  assert.equal(loaded.blob.type,"image/jpeg")
  assert.equal(await sniffImageBlob(loaded.blob),"image/jpeg")
})

test("artifactFrame outer and inner CSPs allow https/data/blob images with no-referrer while keeping scripts, network, http images and sandbox locked",()=>{
  const unescapeAttr=(s:string)=>s.replaceAll("&lt;","<").replaceAll("&quot;",'"').replaceAll("&amp;","&")
  const cspOf=(doc:string)=>{
    const match=doc.match(/<meta http-equiv="Content-Security-Policy" content="([^"]+)">/)
    assert.ok(match,"missing CSP meta tag")
    return match[1]
  }
  const outer=artifactFrame('<img src="https://example.invalid/chart.png">')
  const iframe=outer.match(/<iframe\b([^>]*)srcdoc="([^"]+)"/)
  assert.ok(iframe,"missing inner iframe with srcdoc attribute")
  const innerAttrs=iframe[1]
  assert.match(innerAttrs,/\bsandbox="allow-scripts"/)
  assert.doesNotMatch(innerAttrs,/allow-same-origin|allow-top-navigation|allow-popups/)
  assert.match(innerAttrs,/\breferrerpolicy="no-referrer"/)
  const inner=unescapeAttr(iframe[2])
  for(const doc of [outer,inner]){
    assert.match(doc,/<meta name="referrer" content="no-referrer">/)
  }
  for(const policy of [ARTIFACT_CSP,cspOf(outer),cspOf(inner)]){
    const directives=new Map(policy.split(";").map(part=>part.trim()).filter(Boolean).map(part=>{
      const [name,...values]=part.split(/\s+/)
      return [name,values.join(" ")]
    }))
    assert.equal(directives.get("default-src"),"'none'")
    assert.equal(directives.get("script-src"),"'unsafe-inline'")
    assert.equal(directives.get("style-src"),"'unsafe-inline'")
    assert.equal(directives.get("img-src"),"data: blob: https:")
    assert.doesNotMatch(directives.get("img-src")??"",/\bhttp:/)
    assert.equal(directives.get("font-src"),"data:")
    assert.equal(directives.get("connect-src"),"'none'")
    assert.equal(directives.get("frame-src"),"'none'")
    assert.equal(directives.get("form-action"),"'none'")
    assert.equal(directives.get("base-uri"),"'none'")
  }
})

const consoleOrigin="http://127.0.0.1:7727",blocked=[consoleOrigin,"https://app.clawdline.com"]

test("artifact link policy allows only absolute http(s) URLs and blocks unsafe schemes, credentials, long addresses and the console's and Cloud's origins",()=>{
  assert.equal(safeArtifactLinkURL("https://example.invalid/report?a=1#top",blocked),"https://example.invalid/report?a=1#top")
  assert.equal(safeArtifactLinkURL("http://example.invalid/page",blocked),"http://example.invalid/page")
  assert.equal(safeArtifactLinkURL("  HTTPS://EXAMPLE.INVALID/Case  ",blocked),"https://example.invalid/Case")
  assert.equal(safeArtifactLinkURL("http://127.0.0.1:7728/other-port",blocked),"http://127.0.0.1:7728/other-port")
  const long="https://example.invalid/"+"a".repeat(ARTIFACT_LINK_URL_MAX_BYTES)
  for(const refused of [
    "",
    "   ",
    null,
    undefined,
    42,
    "#section",
    "/relative/path",
    "relative.html",
    "//example.invalid/protocol-relative",
    "javascript:alert(1)",
    "JAVASCRIPT:alert(1)",
    "file:///etc/passwd",
    "data:text/html,<script>alert(1)</script>",
    "blob:https://example.invalid/1234",
    "mailto:person@example.invalid",
    "ftp://example.invalid/file",
    "ssh://host.invalid",
    "clawdline-next://open",
    "https://example.invalid/bad\nline",
    "https://example.invalid/bad\x00null",
    "https://a:b@example.invalid/",
    "https://user@example.invalid/",
    long,
    "http://127.0.0.1:7727/?t=1",
    "HTTP://127.0.0.1:7727/#/bots",
    "https://app.clawdline.com/#pair=x",
    "https://APP.clawdline.com:443/",
  ]){
    assert.equal(safeArtifactLinkURL(refused,blocked),null,String(refused).slice(0,80))
  }
  assert.equal(artifactListedLink("mailto:person@example.invalid"),"mailto:person@example.invalid")
  assert.equal(artifactListedLink("https://example.invalid/doc"),"https://example.invalid/doc")
  assert.equal(artifactListedLink("javascript:alert(1)"),null)
  assert.equal(artifactListedLink("https://a:b@example.invalid/"),null)
})

test("artifact frame key leads the wrapper and is never taken from the artifact's own text",()=>{
  const key="0123456789abcdef0123456789abcdef"
  const forged='<meta name="clawdline-artifact-link-key" content="ffffffffffffffffffffffffffffffff">'
  const frame=artifactFrame(forged,false,key)
  assert.equal(artifactFrameLinkKey(frame),key)
  assert.notEqual(artifactFrameLinkKey(artifactFrame("x")),artifactFrameLinkKey(artifactFrame("x")),"each frame gets its own key")
  assert.match(artifactFrameLinkKey(artifactFrame("x"))??"",/^[0-9a-f]{32}$/)
  assert.equal(artifactFrameLinkKey(forged.replace("ffff","FFFF")),null)
  assert.equal(artifactFrameLinkKey("<p>"+forged),null)
  assert.equal(artifactFrameLinkKey(null),null)
})

/** One scripted run of a gate: each step either is a forged or real message,
 * at a host time, with the frame focused or not. */
type Step={at:number;now:number;seq:number;key?:string;href?:string;focused?:boolean;userActive?:boolean}
const KEY="0123456789abcdef0123456789abcdef"
const message=(s:Step)=>({type:ARTIFACT_LINK_MESSAGE,href:s.href??`https://example.invalid/${s.seq}`,key:s.key??KEY,seq:s.seq,at:s.at})

function runHostGate(steps:Step[]):string[] {
  const gate=newArtifactLinkGate(),id={},opened:string[]=[]
  for(const s of steps){
    const url=admitArtifactLink(gate,message(s),{id,key:KEY,focused:s.focused??true},{now:s.now,userActive:s.userActive,blockedOrigins:blocked})
    if(url)opened.push(url)
  }
  return opened
}

/** Runs the exported tab's copy of the gate, against
 * fakes of the globals it reads. */
function runTabGate(steps:Step[]):string[] {
  const opened:string[]=[],frameWin={},frame={contentWindow:frameWin,getAttribute:()=>artifactFrame("<p>report</p>",false,KEY)}
  let listener:((e:unknown)=>void)|undefined,clock=0,state={focused:true,userActive:undefined as boolean|undefined}
  const doc={
    querySelector:()=>frame,
    get activeElement(){return state.focused?frame:null},
    hasFocus:()=>true,
    createElement:()=>{const a={href:"",target:"",rel:"",click(){assert.equal(a.target,"_blank");assert.equal(a.rel,"noopener noreferrer");opened.push(a.href)}};return a},
  }
  const nav={get userActivation(){return state.userActive===undefined?undefined:{isActive:state.userActive}}}
  new Function("addEventListener","document","navigator","performance","location","URL",artifactTabLinkScript())(
    (name:string,fn:(e:unknown)=>void)=>{assert.equal(name,"message");listener=fn},doc,nav,{timeOrigin:0,now:()=>clock},{origin:consoleOrigin},URL)
  for(const s of steps){
    clock=s.now;state={focused:s.focused??true,userActive:s.userActive}
    listener!({source:frameWin,data:message(s)})
  }
  return opened
}

for(const [name,run] of [["host",runHostGate],["blob tab",runTabGate]] as const){
  test(`${name} artifact link gate: a forged message flood after one real click opens at most one URL`,()=>{
    // One real click at t=1000 relays seq 1. A script then posts every 200 ms for 5 s,
    // with the key it would have to guess, replays of the real seq, and fresh numbers.
    const steps:Step[]=[{at:1000,now:1005,seq:1}]
    for(let t=1200;t<=6000;t+=200){
      steps.push({at:t,now:t,seq:1})
      steps.push({at:t,now:t,seq:t,key:"ffffffffffffffffffffffffffffffff"})
      steps.push({at:1000,now:t,seq:t+1})
    }
    assert.deepEqual(run(steps),["https://example.invalid/1"])
  })

  test(`${name} artifact link gate: typing in the console opens nothing`,()=>{
    // The console's textarea holds focus and its keypresses make the page user-active.
    assert.deepEqual(run([{at:1000,now:1001,seq:1,focused:false,userActive:true},{at:1500,now:1501,seq:2,focused:false,userActive:true}]),[])
  })

  test(`${name} artifact link gate: each real click opens its own link, within the rate limits`,()=>{
    assert.deepEqual(run([
      {at:1000,now:1001,seq:1},
      {at:1500,now:1501,seq:2},           // under the one-second interval
      {at:2100,now:2101,seq:3},
      {at:3200,now:3201,seq:4},
      {at:4300,now:4301,seq:5},           // fourth inside ten seconds: over the burst cap
      {at:11200,now:11201,seq:6},
      {at:13000,now:14100,seq:7},         // arrived more than a second after its click
      {at:20000,now:20001,seq:8,userActive:false},
      {at:21000,now:21001,seq:9,href:"http://127.0.0.1:7727/?token=x"},
      {at:22000,now:22001,seq:10,href:"javascript:alert(1)"},
      {at:23000,now:23001,seq:11},
    ]),["https://example.invalid/1","https://example.invalid/3","https://example.invalid/4","https://example.invalid/6","https://example.invalid/11"])
  })
}

test("subscribeArtifactLinks reads the key from the frame, requires focus, and hands links to the shell when it has a handler",()=>{
  const frameWin={},otherWin={},clicks:string[]=[],shellPosts:unknown[]=[]
  const key="0123456789abcdef0123456789abcdef"
  const frame={contentWindow:frameWin,getAttribute:(name:string)=>{assert.equal(name,"srcdoc");return artifactFrame("<p>r</p>",false,key)}}
  let active:unknown=frame,clock=5000
  const fakeDoc={
    querySelectorAll:()=>[frame],
    get activeElement(){return active},
    hasFocus:()=>true,
    createElement:(tag:string)=>{
      assert.equal(tag,"a")
      const a={href:"",target:"",rel:"",click(){assert.equal(a.target,"_blank");assert.equal(a.rel,"noopener noreferrer");clicks.push(a.href)}}
      return a
    },
  } as unknown as Document
  const listeners:Array<(event:MessageEvent)=>void>=[]
  const fakeWin:Record<string,unknown>={
    location:{origin:consoleOrigin},
    performance:{timeOrigin:0,now:()=>clock},
    navigator:{},
    addEventListener:(name:string,fn:(event:MessageEvent)=>void)=>{assert.equal(name,"message");listeners.push(fn)},
    removeEventListener:(name:string,fn:(event:MessageEvent)=>void)=>{const i=listeners.indexOf(fn);if(i>=0)listeners.splice(i,1)},
  }
  const stop=subscribeArtifactLinks(fakeWin as unknown as Window,fakeDoc)
  const send=(source:object,seq:number,href=`https://example.invalid/${seq}`)=>listeners[0]({source,data:{type:ARTIFACT_LINK_MESSAGE,href,key,seq,at:clock-5}} as unknown as MessageEvent)
  send(frameWin,1)
  clock+=1500;send(otherWin,2)
  active=null;send(frameWin,3)
  active=frame;fakeWin.webkit={messageHandlers:{shellOpenArtifactLink:{postMessage:(b:unknown)=>shellPosts.push(b)}}}
  send(frameWin,4)
  stop()
  assert.equal(listeners.length,0)
  assert.deepEqual(clicks,["https://example.invalid/1"])
  assert.deepEqual(shellPosts,[{url:"https://example.invalid/4"}])

  const direct:string[]=[]
  const doc={createElement:()=>{const a={href:"",target:"",rel:"",click(){direct.push(a.href)}};return a}} as unknown as Document
  const win={location:{origin:consoleOrigin}} as unknown as Window
  openExternalArtifactLink("file:///etc/passwd",win,doc)
  openExternalArtifactLink(consoleOrigin+"/?token=x",win,doc)
  openExternalArtifactLink("https://example.invalid/direct",win,doc)
  assert.deepEqual(direct,["https://example.invalid/direct"])
})

test("artifact referrer policies are stripped so the wrapper's no-referrer stays the only one",()=>{
  // Unit tests have no DOMParser; the browser path is covered in outputs.e2e.mjs.
  const html='<meta name="referrer" content="unsafe-url"><META NAME=Referrer content=origin><img referrerpolicy="unsafe-url" src="https://example.invalid/a.png"><img src="https://example.invalid/b.png" REFERRERPOLICY=origin><img referrerpolicy src="x">'
  const stripped=stripArtifactReferrerPolicy(html,null)
  assert.doesNotMatch(stripped,/referrer/i)
  assert.match(stripped,/a\.png/)
  const inner=artifactFrame(html).match(/srcdoc="([^"]+)"/)![1].replaceAll("&lt;","<").replaceAll("&quot;",'"').replaceAll("&amp;","&")
  assert.equal(inner.match(/<meta name=["']?referrer/gi)?.length,1,"only the wrapper's own no-referrer meta remains")
  assert.doesNotMatch(inner,/referrerpolicy|unsafe-url|content=origin/i)
  assert.match(inner,/^<meta http-equiv="Content-Security-Policy" content="[^"]+"><meta name="referrer" content="no-referrer">/)
  const untouched="<p>no policy here</p>"
  assert.equal(stripArtifactReferrerPolicy(untouched,null),untouched)
})

test("loadOutput fetches multi-chunk files in parallel, caches by sha256, and uses outputRaw when supported",async()=>{
  clearOutputCaches()
  const bytes=new Uint8Array(384*1024*5+17)
  for(let i=0;i<bytes.length;i++)bytes[i]=(i*31)&0xff
  const hash=[...new Uint8Array(await crypto.subtle.digest("SHA-256",bytes))].map(n=>n.toString(16).padStart(2,"0")).join("")
  const output:W.ProjectAssistantOutput={id:"output",name:"big.bin",bytes:bytes.length,sha256:hash,artifact_id:""}
  let inFlight=0,maxInFlight=0,calls=0
  const source={
    machineID:key.machine_id,
    authorizationRevision:"rev-parallel",
    current:()=>true,
    async output(r:W.ProjectAssistantOutputRequest):Promise<W.ProjectAssistantOutputResponse>{
      calls++
      inFlight++
      if(inFlight>maxInFlight)maxInFlight=inFlight
      await new Promise(resolve=>setTimeout(resolve,15))
      inFlight--
      return {
        contract_version:"project-assistants.v1",key,conversation_id:"chat",message_id:"message",offset:r.offset,output,
        data:Buffer.from(bytes.subarray(r.offset,r.offset+384*1024)).toString("base64"),
        source:{machine_id:key.machine_id,state:"online",access:"interactive",readable:true,writable:true,fresh:true,observed_at:"",capabilities:[]},
      }
    },
  } as unknown as SourceClient

  const seenProgress:number[]=[]
  const loaded=await loadOutput(source,q,new AbortController().signal,(n,total)=>seenProgress.push(Math.floor(n*100/total)),{expectedSHA256:hash})
  assert.deepEqual(new Uint8Array(await loaded.blob.arrayBuffer()),bytes)
  assert.equal(calls,6)
  assert.ok(maxInFlight>=2,`expected parallel chunk fetching after offset 0, maxInFlight=${maxInFlight}`)
  assert.equal(seenProgress.at(-1),100)

  // Second load hits cache with zero RPCs.
  const cached=await loadOutput(source,q,new AbortController().signal,()=>{},{expectedSHA256:hash})
  assert.equal(calls,6)
  assert.equal(cached.blob.size,bytes.length)

  // Local binary outputRaw path succeeds in 1 call without hitting chunked output.
  let rawCalls=0
  const localSource={
    ...source,
    authorizationRevision:"rev-raw",
    async outputRaw(){rawCalls++;return {output,blob:new Blob([bytes],{type:"application/octet-stream"})}},
  } as unknown as SourceClient
  const rawLoaded=await loadOutput(localSource,q,new AbortController().signal,()=>{},{expectedSHA256:hash})
  assert.equal(rawCalls,1)
  assert.equal(calls,6)
  assert.equal(rawLoaded.blob.size,bytes.length)
})

test("loadOutputThumb and artifactView/artifactAsset cache thumbnails and reuse embedded images across artifact revisions",async()=>{
  clearOutputCaches()
  const imgBytes=new Uint8Array([0x89,0x50,0x4e,0x47,0x0d,0x0a,0x1a,0x0a,1,2,3,4])
  const assetSHA=[...new Uint8Array(await crypto.subtle.digest("SHA-256",imgBytes))].map(n=>n.toString(16).padStart(2,"0")).join("")
  const outSHA1="1".repeat(64),outSHA2="2".repeat(64)
  let thumbCalls=0,assetCalls=0
  const source={
    machineID:key.machine_id,
    authorizationRevision:"rev-media",
    current:()=>true,
    canOutputThumb:()=>true,
    async outputThumb(){thumbCalls++;return new Blob([new Uint8Array([0xff,0xd8,0xff])],{type:"image/jpeg"})},
    canArtifactView:()=>true,
    async artifactView(req:{artifact_id:string;message_id:string}){
      const isV2=req.message_id==="m2"
      const sha=isV2?outSHA2:outSHA1
      return {
        contract_version:"project-assistants.v1",key,conversation_id:"chat",message_id:req.message_id,
        output:{id:isV2?"o2":"o1",name:isV2?"Draft v2":"Draft v1",bytes:5000,sha256:sha,artifact_id:req.artifact_id},
        html:`<p>${isV2?"Updated text":"Initial text"}</p><img src="${ARTIFACT_ASSET_PREFIX}${assetSHA}">`,
        assets:[{sha256:assetSHA,media_type:"image/png",bytes:imgBytes.length}],
        source:{machine_id:key.machine_id,state:"online",access:"interactive",readable:true,writable:true,fresh:true,observed_at:"",capabilities:[]},
      }
    },
    async artifactAsset(){assetCalls++;return {blob:new Blob([imgBytes],{type:"image/png"}),mediaType:"image/png",variant:"full" as const}},
  } as unknown as SourceClient

  // Thumbnail dedup + cache.
  const [t1,t2]=await Promise.all([
    loadOutputThumb(source,{key,conversation_id:"chat",message_id:"m1",id:"img1",kind:"output"},assetSHA,new AbortController().signal),
    loadOutputThumb(source,{key,conversation_id:"chat",message_id:"m1",id:"img1",kind:"output"},assetSHA,new AbortController().signal),
  ])
  assert.equal(thumbCalls,1)
  assert.equal(t1.type,"image/jpeg")
  assert.equal(t2.size,t1.size)

  // Draft v1 loads shell + asset once; Draft v2 reuses the exact asset from cross-version cache with 0 extra asset requests.
  const v1=await loadArtifactView(source,{key,conversation_id:"chat",message_id:"m1",artifact_id:"art-1"},outSHA1,new AbortController().signal)
  const a1=await loadArtifactAsset(source,{key,conversation_id:"chat",message_id:"m1",artifact_id:"art-1",output_sha256:v1.output.sha256,asset_sha256:assetSHA,variant:"full"},new AbortController().signal)
  const v2=await loadArtifactView(source,{key,conversation_id:"chat",message_id:"m2",artifact_id:"art-1"},outSHA2,new AbortController().signal)
  const a2=await loadArtifactAsset(source,{key,conversation_id:"chat",message_id:"m2",artifact_id:"art-1",output_sha256:v2.output.sha256,asset_sha256:assetSHA,variant:"preview"},new AbortController().signal)
  assert.equal(assetCalls,1,"full-res cached asset satisfies draft v2 preview with zero extra network calls")
  assert.deepEqual(a2.bytes,a1.bytes)

  const fullHTML=reassembleArtifactHTML(v2.html,new Map([[assetSHA,a2]]))
  assert.ok(fullHTML&&fullHTML.includes("Updated text")&&fullHTML.includes("data:image/png;base64,")&&!fullHTML.includes(ARTIFACT_ASSET_PREFIX))
})

test("Bot video starts with the index and first samples, bounds read-ahead and cancels on close",async()=>{
  const chunk=384*1024
  const movie=readFileSync(new URL("../cloud/testdata/video-stream.mp4",import.meta.url))
  let at=0
  while(movie.toString("ascii",at+4,at+8)!=="moov")at+=movie.readUInt32BE(at)
  const padding=Buffer.alloc(chunk*8)
  padding.writeUInt32BE(padding.length);padding.write("mdat",4)
  const f=await fixture(Buffer.concat([movie.subarray(0,at),padding,movie.subarray(at)]))
  f.output.name="test.MP4"
  const message={id:q.message_id,fence:{key,conversation_id:q.conversation_id},output:f.output} as W.ProjectAssistantMessage
  const item={kind:"output" as const,key:"file",message}
  const control=new AbortController()
  let samples=false
  const player=botVideo(f.source,item,()=>{})
  await assert.rejects(player.stream({
    initialize(tracks:unknown[],duration:number){
      assert.equal(duration,2);assert.equal(tracks.length,2)
      assert.deepEqual(f.calls,[0,chunk*8])
    },
    append(parts:unknown[]){
      assert.ok(parts.length>0)
      assert.ok(f.calls.length<=5)
      samples=true
      control.abort()
    },
    finish(){assert.fail("closed before the rest of the file arrived")}
  },0,control.signal),{name:"AbortError"})
  assert.ok(samples)
  assert.ok(!f.calls.includes(chunk*6))
  const read=f.source.output!
  f.source.output=async(r,s)=>{
    const answer=await read(r,s)
    if(r.offset)answer.output={...answer.output,sha256:"0".repeat(64)}
    return answer
  }
  await assert.rejects(player.stream({},0,new AbortController().signal),e=>errorCode(e)==="pa_stale_version")
  assert.equal(isBotVideo({...item,message:{...message,output:{...f.output,artifact_id:"artifact"}}}),false)
})

test("a Bot comparison video streams just the selected audio track alongside the picture",async()=>{
  // The fixture has a tail moov. Give its audio samples a second track
  // with a distinct ID and make that the enabled track in the movie.
  const movie=readFileSync(new URL("../cloud/testdata/video-stream.mp4",import.meta.url))
  const moov=movie.indexOf("moov")-4,audio=movie.lastIndexOf("trak")-4
  const end=audio+movie.readUInt32BE(audio),copy=Buffer.from(movie.subarray(audio,end))
  const tkhd=copy.indexOf("tkhd")-4
  assert.equal(copy[tkhd+8],0)
  copy.writeUInt32BE(3,tkhd+20)
  movie[audio+tkhd+11]&=~1
  movie.writeUInt32BE(movie.readUInt32BE(moov)+copy.length,moov)
  // Keep both tracks within the file size and exercise noninitial chunks.
  const free=Buffer.alloc(Math.max(movie.length,2*OUTPUT_CHUNK_BYTES))
  free.writeUInt32BE(free.length);free.write("free",4)
  const f=await fixture(Buffer.concat([movie.subarray(0,end),copy,movie.subarray(end),free]))
  f.output.name="comparison.mp4"
  const message={id:q.message_id,fence:{key,conversation_id:q.conversation_id},output:f.output} as W.ProjectAssistantMessage
  for(const audioIndex of [undefined,0,1]){
    const before=f.calls.length,files:Blob[]=[]
    let selected=-1,choices:AudioTrack[]=[]
    const player=botVideo(f.source,{kind:"output",key:"file",message},()=>{},{
      audioIndex,onAudio(tracks,index){choices=tracks;selected=index},
      onFile:blob=>files.push(blob),
    })
    const emitted=new Set<number>(),expected=audioIndex===0?[1,2]:[1,3]
    await player.stream({
      initialize(tracks:{id:number}[]){assert.deepEqual(tracks.map(t=>t.id),expected)},
      append(parts:{id:number}[]){for(const part of parts)emitted.add(part.id)},
      finish(){},
    },0,new AbortController().signal)
    assert.deepEqual([...emitted].sort(),expected)
    assert.equal(choices.length,2)
    assert.equal(selected,audioIndex??1)
    assert.equal(files.length,1,"reusing the completed transfer must not require another read")
    assert.equal(f.calls.length-before,Math.ceil(f.output.bytes/OUTPUT_CHUNK_BYTES))
    const original=files[0]
    const download=await loadVideoDownload(f.source,{kind:"output",key:"file",message},new AbortController().signal)
    assert.deepEqual(await original.arrayBuffer(),await download.arrayBuffer())
    const view=videoPlaybackFile(original,choices,selected)
    const parsed=createFile(false)
    parsed.appendBuffer(Object.assign(await view.arrayBuffer(),{fileStart:0}))
    assert.deepEqual(parsed.getInfo().tracks.map(track=>track.id),expected)
    assert.ok(parsed.getTrackById(expected[1]).tkhd.flags&1)
    assert.equal(view.size,original.size)
    assert.equal(view.type,"video/mp4")
    assert.deepEqual(await view.slice(0,moov).arrayBuffer(),await original.slice(0,moov).arrayBuffer())
    assert.equal(Buffer.from(await crypto.subtle.digest("SHA-256",await original.arrayBuffer())).toString("hex"),f.output.sha256)
  }
  const replay:Blob[]=[]
  const player=botVideo(f.source,{kind:"output",key:"file",message},()=>{},{onFile:blob=>replay.push(blob)})
  const sink={initialize(){},append(){},finish(){}}
  await player.stream(sink,1,new AbortController().signal)
  assert.deepEqual(replay,[])
  const closed=new AbortController()
  await assert.rejects(player.stream({...sink,append(){closed.abort()}},0,closed.signal),{name:"AbortError"})
  assert.deepEqual(replay,[])
  f.output.sha256="0".repeat(64)
  await assert.rejects(player.stream(sink,0,new AbortController().signal),e=>errorCode(e)==="pa_invalid")
  assert.deepEqual(replay,[])
})

test("a Bot video recovers one lost range without retrying revoked, stale or denied reads",async()=>{
  const movie=readFileSync(new URL("../cloud/testdata/video-stream.mp4",import.meta.url))
  for(const mode of ["lost","offline","revoked","closed","denied","stale","busy"]){
    const f=await fixture(movie),read=f.source.output!,control=new AbortController()
    f.output.name="example.mp4"
    const message={id:q.message_id,fence:{key,conversation_id:q.conversation_id},output:f.output} as W.ProjectAssistantMessage
    const player=botVideo(f.source,{kind:"output",key:"file",message},()=>{})
    let tries=0,finished=false
    f.source.output=async(r,s)=>{
      tries++
      if(tries>1)return read(r,s)
      if(mode==="revoked")f.source.current=()=>false
      if(mode==="closed")control.abort()
      if(mode==="denied")throw failure("pa_scope_denied")
      if(mode==="stale")throw failure("pa_stale_version")
      if(mode==="busy")throw failure("pa_capacity_full")
      throw failure("pa_offline")
    }
    if(mode==="offline")f.source.output=async()=>{tries++;throw failure("pa_offline")}
    const run=player.stream({initialize(){},append(){},finish(){finished=true}},0,control.signal)
    if(mode==="lost")await run
    else await assert.rejects(run)
    assert.equal(finished,mode==="lost")
    assert.equal(tries,mode==="lost"||mode==="offline"?2:1)
  }
})

test("isHTMLFileName detects .html and .htm files even with trailing labels and ignores other extensions",()=>{
  assert.equal(MAX_HTML_PREVIEW_BYTES,5*1024*1024)
  for(const yes of ["report.html","REPORT.HTM","overview.html (v2)","總覽.html（預覽）","summary.htm [1]"])
    assert.equal(isHTMLFileName(yes),true,yes)
  for(const no of ["report.html.txt","notes.md","html","diagram.svg","archive.zip","report.xhtml",""])
    assert.equal(isHTMLFileName(no),false,no)
  assert.equal(viewerDownloadName("Interactive report",true),"Interactive report.html")
  assert.equal(viewerDownloadName("Quarterly.html (final)",true),"Quarterly.html (final).html")
  assert.equal(viewerDownloadName("report.html",true),"report.html")
  assert.equal(viewerDownloadName("REPORT.HTM",true),"REPORT.HTM")
  assert.equal(viewerDownloadName("展示候選總覽.html",false),"展示候選總覽.html")
  assert.equal(viewerDownloadName("a/b\\c.html",false),"a_b_c.html")
})

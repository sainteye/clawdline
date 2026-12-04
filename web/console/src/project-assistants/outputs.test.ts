import {test} from "node:test"
import assert from "node:assert/strict"
import type * as W from "@clawdline/contract"
import type {SourceClient} from "./client"
import {ARTIFACT_CSP,ARTIFACT_LINK_MESSAGE,INLINE_IMAGE_BYTES,artifactFrame,artifactLinkFromMessage,handleArtifactLinkMessage,inlineImageType,loadOutput,openExternalArtifactLink,outputMetadata,safeArtifactLinkURL,sniffImageBlob,sniffImageBytes,subscribeArtifactLinks} from "./outputs.ts"
import {errorCode} from "./client.ts"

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

test("artifact link policy allows only absolute http(s) URLs and blocks unsafe schemes",()=>{
  assert.equal(safeArtifactLinkURL("https://example.invalid/report?a=1#top"),"https://example.invalid/report?a=1#top")
  assert.equal(safeArtifactLinkURL("http://example.invalid/page"),"http://example.invalid/page")
  assert.equal(safeArtifactLinkURL("  HTTPS://EXAMPLE.INVALID/Case  "),"https://example.invalid/Case")
  for(const blocked of [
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
  ]){
    assert.equal(safeArtifactLinkURL(blocked),null,String(blocked))
  }
  assert.equal(artifactLinkFromMessage({type:ARTIFACT_LINK_MESSAGE,href:"https://example.invalid/doc"}),"https://example.invalid/doc")
  assert.equal(artifactLinkFromMessage({type:"other",href:"https://example.invalid/doc"}),null)
  assert.equal(artifactLinkFromMessage({type:ARTIFACT_LINK_MESSAGE,href:"file:///etc/passwd"}),null)
  assert.equal(artifactLinkFromMessage(null),null)
})

test("artifact link bridge requires trusted frame source, active user gesture, and http(s) URL",()=>{
  const frameWin={},otherWin={},opened:string[]=[]
  assert.equal(
    handleArtifactLinkMessage({source:frameWin,data:{type:ARTIFACT_LINK_MESSAGE,href:"https://example.invalid/ok"}},s=>s===frameWin,u=>opened.push(u),{isActive:true}),
    true,
  )
  assert.equal(
    handleArtifactLinkMessage({source:otherWin,data:{type:ARTIFACT_LINK_MESSAGE,href:"https://example.invalid/wrong-source"}},s=>s===frameWin,u=>opened.push(u),{isActive:true}),
    false,
  )
  assert.equal(
    handleArtifactLinkMessage({source:frameWin,data:{type:ARTIFACT_LINK_MESSAGE,href:"https://example.invalid/no-gesture"}},s=>s===frameWin,u=>opened.push(u),{isActive:false}),
    false,
  )
  assert.equal(
    handleArtifactLinkMessage({source:frameWin,data:{type:ARTIFACT_LINK_MESSAGE,href:"javascript:alert(1)"}},s=>s===frameWin,u=>opened.push(u),{isActive:true}),
    false,
  )
  assert.deepEqual(opened,["https://example.invalid/ok"])

  const clicks:Array<{href:string;target:string;rel:string}>=[]
  const fakeDoc={
    querySelectorAll:()=>[{contentWindow:frameWin}],
    createElement:(tag:string)=>{
      assert.equal(tag,"a")
      const a={href:"",target:"",rel:"",click(){clicks.push({href:a.href,target:a.target,rel:a.rel})}}
      return a
    },
  } as unknown as Document
  openExternalArtifactLink("file:///etc/passwd",fakeDoc)
  openExternalArtifactLink("https://example.invalid/direct",fakeDoc)
  assert.deepEqual(clicks,[{href:"https://example.invalid/direct",target:"_blank",rel:"noopener noreferrer"}])

  const listeners:Array<(event:MessageEvent)=>void>=[]
  let active=true
  const fakeWin={
    navigator:{get userActivation(){return {isActive:active}}},
    addEventListener:(name:string,fn:(event:MessageEvent)=>void)=>{assert.equal(name,"message");listeners.push(fn)},
    removeEventListener:(name:string,fn:(event:MessageEvent)=>void)=>{assert.equal(name,"message");const i=listeners.indexOf(fn);if(i>=0)listeners.splice(i,1)},
  } as unknown as Window
  const stop=subscribeArtifactLinks(fakeWin,fakeDoc)
  assert.equal(listeners.length,1)
  const dispatch=listeners[0]
  dispatch({source:frameWin,data:{type:ARTIFACT_LINK_MESSAGE,href:"http://example.invalid/plain"}} as unknown as MessageEvent)
  active=false
  dispatch({source:frameWin,data:{type:ARTIFACT_LINK_MESSAGE,href:"https://example.invalid/blocked-bg"}} as unknown as MessageEvent)
  active=true
  dispatch({source:otherWin,data:{type:ARTIFACT_LINK_MESSAGE,href:"https://example.invalid/foreign"}} as unknown as MessageEvent)
  stop()
  assert.equal(listeners.length,0)
  assert.deepEqual(clicks,[
    {href:"https://example.invalid/direct",target:"_blank",rel:"noopener noreferrer"},
    {href:"http://example.invalid/plain",target:"_blank",rel:"noopener noreferrer"},
  ])
})

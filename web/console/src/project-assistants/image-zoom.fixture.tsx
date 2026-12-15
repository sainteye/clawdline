/** Real image viewers around a wide drawn picture with small print; no HTTP, source or model. */
import React,{useState} from "react"
import {createRoot} from "react-dom/client"
import type * as W from "@clawdline/contract"
import type {SourceClient} from "./client"
import {ImageViewer} from "./ImageViewer"
import {OutputViewer} from "./OutputViewer"
import {BotPicture} from "./ChatRows"
import {SupportImageGallery} from "../support/images"
import {words} from "./words"
import "./styles.css"
import "../support/support.css"

// A design board three times wider than a phone, its labels 9px high: legible only when zoomed in.
const canvas=document.createElement("canvas")
canvas.width=2400;canvas.height=1200
const ink=canvas.getContext("2d")!
ink.fillStyle="#f4f4f5";ink.fillRect(0,0,2400,1200)
for(let col=0;col<6;col++)for(let row=0;row<3;row++){
  const x=40+col*390,y=40+row*380
  ink.fillStyle=["#dbeafe","#dcfce7","#fef3c7"][row];ink.fillRect(x,y,350,340)
  ink.fillStyle="#18181b";ink.font="bold 22px system-ui";ink.fillText(`Screen ${row*6+col+1}`,x+16,y+36)
  ink.font="9px system-ui"
  for(let line=0;line<24;line++)ink.fillText(`Spacing 8px · label ${line+1} · token pa-${col}-${row}-${line}`,x+16,y+64+line*11)
}
const picture=await new Promise<Blob>(resolve=>canvas.toBlob(b=>resolve(b!),"image/png"))
const pictureBytes=new Uint8Array(await picture.arrayBuffer())
const pictureSHA=[...new Uint8Array(await crypto.subtle.digest("SHA-256",pictureBytes))].map(n=>n.toString(16).padStart(2,"0")).join("")
const jpegBlob=await new Promise<Blob>(resolve=>canvas.toBlob(b=>resolve(b!),"image/jpeg",0.8))
const jpegURL=URL.createObjectURL(jpegBlob)
// Bytes with a valid PNG signature that fail browser image decoding.
const corruptPNGBytes=new Uint8Array([0x89,0x50,0x4e,0x47,0x0d,0x0a,0x1a,0x0a,0x00,0x00,0x00,0x0d,0x49,0x48,0x44,0x52,0xff,0xff])
const corruptPNG=new Blob([corruptPNGBytes],{type:"image/png"})
const corruptSHA=[...new Uint8Array(await crypto.subtle.digest("SHA-256",corruptPNGBytes))].map(n=>n.toString(16).padStart(2,"0")).join("")

const params=new URL(location.href).searchParams
const language=params.get("lang")??"en"
const viewerKind=params.get("viewer")??"image"
document.documentElement.lang=language
const state={closes:0,parentEscapes:0,downloadedName:""}
Object.assign(window,{fixtureZoom:state})

const fence={key:{machine_id:"fixture",bot_id:"bot"},project:{machine_id:"fixture",project_id:"p1",canonical_id:"p1",kind:"repository"},conversation_id:"c1",binding_id:"b1",generation:1} as W.ProjectAssistantMessage["fence"]
const imageMessage={id:"m1",fence,output:{id:"o1",name:"design-board.png",bytes:pictureBytes.length,sha256:pictureSHA,artifact_id:""}} as unknown as W.ProjectAssistantMessage
// A shared image without an extension (e.g. a titled overview) opens in OutputViewer and is sniffed as PNG.
const sharedOutputMessage={id:"m2",fence,output:{id:"o2",name:"Overview Grid",bytes:pictureBytes.length,sha256:pictureSHA,artifact_id:""}} as unknown as W.ProjectAssistantMessage
const corruptOutputMessage={id:"m3",fence,output:{id:"o3",name:"Broken Grid",bytes:corruptPNGBytes.length,sha256:corruptSHA,artifact_id:""}} as unknown as W.ProjectAssistantMessage
const source={
  machineID:"fixture",
  authorizationRevision:"rev1",
  current:()=>true,
  canOutputs:()=>true,
  outputRaw:async(req:{id:string})=>req.id==="o3"?{output:corruptOutputMessage.output!,blob:corruptPNG}:{output:sharedOutputMessage.output!,blob:picture},
  attachment:async()=>picture,
} as unknown as SourceClient

function PictureFixture({w}:{w:ReturnType<typeof words>}){
  const [membersOpen,setMembersOpen]=useState(true)
  const [deleted,setDeleted]=useState(false)
  Object.assign(window,{setPictureDeleted:setDeleted,isMembersOpen:()=>membersOpen})
  return <section onKeyDown={e=>{if(membersOpen&&e.key==="Escape"&&!e.defaultPrevented){e.stopPropagation();state.parentEscapes++;setMembersOpen(false)}}}>
    <button type="button" className="fixture-outside">Outside control</button>
    <div className="pa-message-pictures">
      <BotPicture id="att-1" mediaType="image/jpeg" deleted={deleted} localURL={jpegURL} source={source} botKey={fence.key} w={w}/>
    </div>
  </section>
}

function Fixture(){
  const [open,setOpen]=useState(true)
  const w=words(language)
  const close=()=>{state.closes++;setOpen(false)}
  if(viewerKind==="output"){
    return open?<OutputViewer item={{kind:"output",key:"o2",message:sharedOutputMessage}} source={source} w={w} onClose={close}/>:
      <button type="button" className="fixture-reopen" onClick={()=>setOpen(true)}>Reopen</button>
  }
  if(viewerKind==="output-broken"){
    return open?<OutputViewer item={{kind:"output",key:"o3",message:corruptOutputMessage}} source={source} w={w} onClose={close}/>:
      <button type="button" className="fixture-reopen" onClick={()=>setOpen(true)}>Reopen</button>
  }
  if(viewerKind==="picture"){
    return <PictureFixture w={w}/>
  }
  if(viewerKind==="support"){
    return <SupportImageGallery images={[{id:"overview.png",mime:"image/jpeg",bytes:pictureBytes.length,width:24,height:12,sha256:pictureSHA}]} origin={location.origin} question="q1" admin={false}/>
  }
  return open?<ImageViewer message={imageMessage} source={source} w={w} picture={picture} onClose={close}/>:
    <button type="button" className="fixture-reopen" onClick={()=>setOpen(true)}>Reopen</button>
}
createRoot(document.querySelector("#app")!).render(<main className="project-assistants"><Fixture/></main>)

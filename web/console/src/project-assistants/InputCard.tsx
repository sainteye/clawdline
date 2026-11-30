import {useCallback,useState} from "react"
import {byteWords} from "../byte-words.js"
import type * as W from "@clawdline/contract"
import type {SourceClient} from "./client"
import {OutputViewer} from "./OutputViewer"
import {DeletedFileCard} from "./OutputCard"
import type {Words} from "./words"

export function InputCard({message,file,source,w}:{message:W.ProjectAssistantMessage;file:W.ProjectAssistantInputFile;source:SourceClient;w:Words}) {
  const [open,setOpen]=useState(false)
  const close=useCallback(()=>setOpen(false),[])
  if(file.deleted)return <DeletedFileCard name={"▤ "+file.name} w={w}/>
  return <div className="pa-output-card pa-input-card"><button type="button" disabled={!source.input||!source.canInputs?.()} onClick={()=>setOpen(true)}><strong>▤ {file.name}</strong><small>{w.attachedFile} · {byteWords(file.bytes)}</small></button>{open&&<OutputViewer item={{kind:"input",key:file.id,message,file}} source={source} w={w} onClose={close}/>}</div>
}

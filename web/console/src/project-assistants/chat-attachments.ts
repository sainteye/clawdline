import { useEffect, useRef, useState } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { useChatFileDrop } from "./chat-file-drop"
import { droppedDirectoryReferences, nativeDroppedPaths, type DroppedFiles } from "../session/file-drop.js"
import { pictureDataURL } from "./client"
import { sameConversation, type HeldOutcome, type ViewState } from "./view-state"
import { admittedMessage } from "./chat-observation"
import { MAX_INPUT_BYTES, type DraftInput } from "./inputs"
import { loadSendAttachments, type SendAttachments } from "./send-attachments"
import type { MarkupPicture } from "../session/ImageMarkup.js"
import type { Words } from "./words"
import type { Dispatch, RefObject, SetStateAction } from "react"
import { isSVG, rasterizeSVG } from "../legacy/shots-svg.js"

/** An SVG is drawn to a PNG here: the source stores raster pictures only. */
class UnreadablePicture extends Error {}
function pictureURL(file:File) {
  if(!isSVG(file))return pictureDataURL(file)
  return rasterizeSVG(file).then(picture=>picture.url,()=>{throw new UnreadablePicture()})
}
function pictureFile(file:File) {
  if(file.type.startsWith("image/"))return file
  if(file.type)return null
  const ext=file.name.split(".").pop()?.toLowerCase()
  const mime=ext==="jpg"||ext==="jpeg"?"image/jpeg":ext==="png"||ext==="gif"||ext==="webp"?`image/${ext}`:ext==="svg"?"image/svg+xml":null
  return mime?new File([file],file.name,{type:mime,lastModified:file.lastModified}):null
}

interface AttachStep {
  attachmentsEnabled: boolean
  valid: () => boolean
  setFileError: Dispatch<SetStateAction<string>>
  w: Words
  canAttach: boolean
  canInput: boolean
  addFiles: (selected:readonly File[]) => boolean
  setReadingImages: Dispatch<SetStateAction<number>>
  imageReads: RefObject<number>
  setImages: Dispatch<SetStateAction<MarkupPicture[]>>
  fail: (e:unknown) => void
}

// attachFiles splits a selection into pictures, which are read and
// downscaled here, and files, which join the draft.
function attachFiles(c:AttachStep,selected:readonly File[]) {
  const {attachmentsEnabled,valid,setFileError,w,canAttach,canInput,addFiles,setReadingImages,imageReads,setImages,fail}=c
  if(!attachmentsEnabled||!valid())return
  const pictures:File[]=[],regular:File[]=[]
  for(const file of selected){
    const image=pictureFile(file)
    if(image) pictures.push(image)
    else regular.push(file)
  }
  if(regular.some(file=>!!file.webkitRelativePath)){setFileError(w.foldersUnsupported);return}
  if((pictures.length&&!canAttach)||(regular.length&&!canInput)){setFileError(w.filesUnavailable);return}
  if(regular.length&&!addFiles(regular))return
  if(!pictures.length)return
  setFileError("");setReadingImages(++imageReads.current)
  // Large photos are downscaled here, before they become part of a send.
  void Promise.all(pictures.map(pictureURL)).then(urls=>{
    if(!valid())return
    const added=urls.map(url=>({id:crypto.randomUUID(),url}))
    setImages(old=>[...old,...added])
  })
    .catch(error=>{
      if(!(error instanceof UnreadablePicture))fail(error)
      else if(valid())setFileError(w.pictureUnavailable)
    })
    .finally(()=>{
      const pending=--imageReads.current
      if(valid())setReadingImages(pending)
    })
}

export interface ChatAttachmentsInputs {
  attachmentsFor: (held: HeldOutcome) => string
  busy: boolean
  changeText: (value: string) => void
  clearPendingAttachments: (held: HeldOutcome) => void
  data: W.ProjectAssistantGetResponse | null
  draftKey: string
  enabled: boolean
  entryDraft: { text: string; quote: string; }
  error: string
  fail: (e: unknown) => void
  images: MarkupPicture[]
  legacyBlocked: () => boolean
  marker: string
  messages: W.ProjectAssistantMessage[]
  quote: string
  receipt: W.ProjectAssistantReceipt | null
  reconnecting: boolean
  recoveringID: string
  recoveryKey: string
  repaintJournal: () => void
  scope: Pick<W.ProjectAssistantFence,"key"|"project"|"conversation_id">
  setDraftDurable: Dispatch<SetStateAction<boolean>>
  setImages: Dispatch<SetStateAction<MarkupPicture[]>>
  setQuote: Dispatch<SetStateAction<string>>
  setRecoveringID: Dispatch<SetStateAction<string>>
  setSending: Dispatch<SetStateAction<string | null>>
  setUnknown: Dispatch<SetStateAction<boolean>>
  source: SourceClient
  text: string
  thread: W.ProjectAssistantBackgroundTaskSummary | undefined
  timeline: W.ProjectAssistantReadViewItem[]
  unknown: boolean
  valid: () => boolean
  view: ViewState
  w: Words
}

export function useChatAttachments(c:ChatAttachmentsInputs) {
  const {attachmentsFor,busy,changeText,clearPendingAttachments,data,draftKey,enabled,entryDraft,error,fail,images,legacyBlocked,marker,messages,quote,receipt,reconnecting,recoveringID,recoveryKey,repaintJournal,scope,setDraftDurable,setImages,setQuote,setRecoveringID,setSending,setUnknown,source,text,thread,timeline,unknown,valid,view,w}=c
  const [files,setFiles]=useState<DraftInput[]>([]),[filesLost,setFilesLost]=useState(()=>{try{return localStorage.getItem(marker)==="selected"}catch{return true}})
  const [uploading,setUploading]=useState(""),[fileError,setFileError]=useState("")
  const uploadControl=useRef<AbortController|null>(null)
  const rememberFiles=(selected:boolean)=>{try{if(selected)localStorage.setItem(marker,"selected");else localStorage.removeItem(marker)}catch{setDraftDurable(false)}}
  const canInput=!thread&&!!source.canInputs?.()&&!!source.upload
  const recovering=recoveringID?view.heldOutcomes.find(draftKey,recoveringID):undefined
  const missingPictures=Math.max(0,(recovering?.pictures??0)-images.length)
  const missingFiles=Math.max(0,(recovering?.files?.length??0)-files.length)
  const composerState=useRef({text,quote,images,files})
  composerState.current={text,quote,images,files}
  const [skipMissing,setSkipMissing]=useState(false)
  const [recoveryNotice,setRecoveryNotice]=useState("")
  const setRecovery=(id:string)=>{
    view.stage(recoveryKey,id);view.flush(recoveryKey);setRecoveringID(id);setSkipMissing(false)
  }
  const pausedAssets=useRef<SendAttachments|null>(null)
  const mountedRecovery=useRef(recovering)
  // effect-exception(edited-state): Restores a recovered send's attachments into the composer the person is editing.
  useEffect(()=>{
    const held=mountedRecovery.current
    if(!held)return
    const intent=held.intent as W.ProjectAssistantSendRequest
    if(!sameConversation(intent.fence,scope))return
    const edited=entryDraft.text
    void loadSendAttachments(attachmentsFor(held)).then(assets=>{
      if(!valid()||view.draft(recoveryKey)!==intent.command.idempotency_key||view.draft(draftKey)!==edited)return
      if(intent.quote_message_id)view.quotes.set(draftKey,intent.quote_message_id)
      setQuote(intent.quote_message_id);setImages(old=>old.length?old:assets?.images??[]);setFiles(old=>old.length?old:assets?.files??[])
      setFilesLost(false)
    }).catch(()=>{})
  },[draftKey,valid])
  const addFiles=(selected:readonly File[])=>{
    if(!canInput||busy||unknown||legacyBlocked())return false
    if(selected.some(f=>f.size>MAX_INPUT_BYTES)){setFileError(w.inputLimits);return false}
    if(selected.some(f=>!f.name||f.name==="."||f.name===".."||/[\/\\\p{Cc}]/u.test(f.name)||new TextEncoder().encode(f.name).length>128)){setFileError(w.invalidFileName);return false}
    const next=[...files,...selected.map(file=>({file,id:crypto.randomUUID()}))];setFiles(next);setFileError("");setFilesLost(false);rememberFiles(true);return true
  }
  const canAttach=!thread&&!!source.pictures?.()
  const [readingImages,setReadingImages]=useState(0),imageReads=useRef(0)
  const attachmentsEnabled=(canAttach||canInput)&&enabled&&!unknown&&!busy&&!legacyBlocked()
  const attach=(selected:readonly File[])=>attachFiles({attachmentsEnabled,valid,setFileError,w,canAttach,canInput,addFiles,setReadingImages,imageReads,setImages,fail},selected)

  const liveDraft=useRef(draftKey)
  liveDraft.current=draftKey
  // A folder is not uploaded: its path joins the message, as it does in a Session, and the Bot reads it on its machine.
  const addFolderPaths=(drop:DroppedFiles)=>{
    const target=draftKey
    void nativeDroppedPaths().then(native=>{
      if(!valid()||liveDraft.current!==target)return
      const paths=droppedDirectoryReferences(drop,native)
      if(!paths){setFileError(w.folderPathUnavailable);return}
      const draft=composerState.current.text
      changeText(draft+(draft&&!/\s$/.test(draft)?" ":"")+paths+" ");setFileError("")
    })
  }
  const offline=reconnecting||error==="pa_offline"||!!data&&data.source.state==="offline"
  // The + stays visible where attaching is refused, so the person can still find it;
  // tapping it explains and asks for the status again.
  const attachRefusal=thread||canAttach||canInput?"":offline?w.dropBlockedOffline:w.attachNeedsUpdate
  const {dropTarget,dragHandlers}=useChatFileDrop({thread:!!thread,canAttach,canInput,
    offline,
    readOnly:!enabled||unknown||legacyBlocked(),busy,accepting:attachmentsEnabled},w,attach,addFolderPaths)
  useEffect(()=>{
    const held=view.heldOutcomes.get(draftKey)
    if(!held||held.intent.command.operation!=="send"||!admittedMessage(held.intent as W.ProjectAssistantSendRequest,held.receipt,messages))return
    view.heldOutcomes.settle(draftKey,held.intent.command.idempotency_key,null)
    clearPendingAttachments(held)
    setSending(null);setUnknown(false);repaintJournal()
  },[timeline,receipt,view,draftKey])
  return {attach,attachRefusal,canAttach,canInput,composerState,dragHandlers,dropTarget,fileError,files,filesLost,imageReads,missingFiles,missingPictures,pausedAssets,readingImages,recovering,recoveryNotice,rememberFiles,setFileError,setFiles,setFilesLost,setRecovery,setRecoveryNotice,setSkipMissing,setUploading,skipMissing,uploadControl,uploading}
}

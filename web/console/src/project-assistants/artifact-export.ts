import createDOMPurify from "dompurify"
import {ARTIFACT_CSP,artifactFrame,artifactLinkBlockedOrigins,artifactTabLinkScript} from "./outputs"

type ArtifactTabWindow=Window&{
  webkit?:{messageHandlers?:{shellOpenArtifact?:{postMessage(body:{html:string}):Promise<boolean>}}}
}

function exportHead(shell:Document,policy:string):void {
  const charset=shell.createElement("meta")
  charset.setAttribute("charset","utf-8")
  const csp=shell.createElement("meta")
  csp.httpEquiv="Content-Security-Policy"
  csp.content=policy
  const referrer=shell.createElement("meta")
  referrer.name="referrer"
  referrer.content="no-referrer"
  shell.head.prepend(charset,csp,referrer)
}

function browserDocument(name:string,html:string):Document {
  const shell=document.implementation.createHTMLDocument(name)
  exportHead(shell,ARTIFACT_CSP)
  const style=shell.createElement("style")
  style.textContent="html,body,iframe{margin:0;width:100%;height:100%;border:0}"
  shell.head.append(style)

  // Keep the same opaque frames and link admission as the in-app preview.
  const frame=shell.createElement("iframe")
  frame.setAttribute("sandbox","allow-scripts")
  frame.referrerPolicy="no-referrer"
  frame.title=name
  frame.srcdoc=artifactFrame(html)
  const links=shell.createElement("script")
  links.textContent=artifactTabLinkScript(artifactLinkBlockedOrigins())
  shell.body.append(frame,links)
  return shell
}

const printScript='addEventListener("load",()=>document.fonts.ready.then(()=>window.print()),{once:true})'
// Browsers can strip a nonce when serializing a document to a standalone file.
const printScriptHash="sha256-5PFWJE6lBY5RMe8RVrFbbO+x2Mer34rJuKpOBZ1KC38="

function printDocument(name:string,html:string):Document|null {
  const shell=document.implementation.createHTMLDocument(name)
  // A top-level document paginates the original layout. Only trusted code can
  // run there, even if the artifact's interactive preview normally runs scripts.
  const clean=createDOMPurify(window).sanitize(html,{
    WHOLE_DOCUMENT:true,RETURN_DOM:true,
    FORBID_TAGS:["script","meta","base","link","form","iframe","object","embed","template"],
    FORBID_ATTR:["nonce","loading","autofocus","target"],
  })
  if(!clean)return null
  shell.documentElement.replaceWith(clean)
  shell.title=name
  const script=shell.createElement("script")
  exportHead(shell,`${ARTIFACT_CSP.replace("script-src 'unsafe-inline'",`script-src '${printScriptHash}'`)}; object-src 'none'`)
  const style=shell.createElement("style")
  style.textContent="@media print { html { print-color-adjust: exact; -webkit-print-color-adjust: exact } }"
  script.textContent=printScript
  shell.head.append(style,script)
  return shell
}

export async function openArtifactTab(name:string,html:string,print:boolean,tabURLs:string[]):Promise<boolean> {
  const shell=print?printDocument(name,html):browserDocument(name,html)
  if(!shell)return false
  const source="<!doctype html>"+shell.documentElement.outerHTML
  const bridge=(window as ArtifactTabWindow).webkit?.messageHandlers?.shellOpenArtifact
  if(bridge)return bridge.postMessage({html:source})

  // Opening the blank tab in the click gesture exposes a blocked popup as a
  // failure. Drop the opener before any artifact content enters the tab.
  const tab=window.open("","_blank")
  if(!tab)return false
  const url=URL.createObjectURL(new Blob([source],{type:"text/html;charset=utf-8"}))
  tabURLs.push(url)
  tab.opener=null
  tab.location.replace(url)
  return true
}

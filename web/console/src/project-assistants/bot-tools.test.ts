import { test } from "node:test"
import assert from "node:assert/strict"
import { createRequire } from "node:module"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import React from "react"
import { renderToStaticMarkup } from "react-dom/server"
import type * as W from "@clawdline/contract"
import { botToolEnabled, botToolSelection, botToolsSupported } from "./bot-tools.ts"
import { discoveryRoundTitle } from "./discovery-model.ts"
import type { ChatToolEntryState } from "./ChatToolEntry.tsx"

test("a Bot offers a tool only after the person enables it; an older source keeps Discovery",()=>{
  assert.equal(botToolEnabled({tools:[]},"discovery"),false)
  assert.equal(botToolEnabled({tools:["discovery"]},"discovery"),true)
  assert.equal(botToolsSupported({tools:[]}),true)
  // Older daemons send no list at all; their chats keep the Discovery entry they always had.
  assert.equal(botToolsSupported({} as Pick<W.ProjectAssistantBot,"tools">),false)
  assert.equal(botToolEnabled({} as Pick<W.ProjectAssistantBot,"tools">,"discovery"),true)
  assert.deepEqual(botToolSelection({tools:["unknown","discovery","discovery"]}),["discovery"])
})

test("a round shows the Bot's short title, else the start of its focus",()=>{
  assert.equal(discoveryRoundTitle({title:" Phone checkout ",focus:"long"}),"Phone checkout")
  assert.equal(discoveryRoundTitle({focus:"Mobile checkout"}),"Mobile checkout")
  assert.equal(discoveryRoundTitle({title:"",focus:"Mobile checkout at 390 px.\nWalk the discount code"}),"Mobile checkout at 390 p…")
  const long="手機結帳流程逐一檢查折扣碼、運費與付款步驟，並和桌機版比較每個畫面"
  assert.equal(discoveryRoundTitle({focus:long}),Array.from(long).slice(0,24).join("")+"…")
})

test("the header shows nothing, the one tool, or a toolbox summing every tool",async()=>{
  const {outputFiles}=await build({stdin:{contents:'export {ChatToolEntries} from "./ChatToolEntry";export {words} from "./words"',resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},bundle:true,platform:"node",format:"cjs",packages:"external",write:false,jsx:"automatic",loader:{".css":"empty"}})
  const compiled={exports:{} as {ChatToolEntries:typeof import("./ChatToolEntry.tsx").ChatToolEntries;words:typeof import("./words.ts").words}}
  new Function("require","module","exports",outputFiles[0].text)(createRequire(import.meta.url),compiled,compiled.exports)
  const w=compiled.exports.words("en")
  const tool=(id:string,count:number,running=false):ChatToolEntryState=>({id,name:id,label:id+" label",icon:React.createElement("i"),count,running,onOpen:()=>{}})
  const render=(entries:ChatToolEntryState[])=>renderToStaticMarkup(React.createElement(compiled.exports.ChatToolEntries,{entries,w}))
  assert.equal(render([]),"")
  const one=render([tool("discovery",3,true)])
  assert.match(one,/data-tool="discovery"/)
  assert.match(one,/data-running="true"/)
  assert.match(one,/>3<\/span>/)
  assert.doesNotMatch(one,/aria-haspopup/)
  // A second, synthetic tool stands in for the plugins that follow Discovery.
  const two=render([tool("discovery",3),tool("fixture-notes",2,true)])
  assert.equal(two.match(/pa-chat-tool-entry/g)?.length,1)
  assert.match(two,/data-tool="toolbox"/)
  assert.match(two,/aria-haspopup="menu"/)
  assert.match(two,/aria-label="Tools · 5 waiting"/)
  assert.match(two,/>5<\/span>/)
  assert.match(two,/data-running="true"/)
  const quiet=render([tool("discovery",0),tool("fixture-notes",0)])
  assert.match(quiet,/aria-label="Tools"/)
  assert.doesNotMatch(quiet,/data-running/)
})

import assert from "node:assert/strict"
import {test} from "node:test"
import type * as W from "@clawdline/contract"
import {highlightParts,mergeMessageSearch,searchableQuery,settledQuery} from "./message-search.ts"

const bot=(machine:string,id:string)=>({bot:{key:{machine_id:machine,bot_id:id},name:id}}) as W.ProjectAssistantBotSummary
const hit=(id:string,at:string)=>({message_id:id,message_seq:1,kind:"assistant",at,snippet:"deploy "+id}) as W.ProjectAssistantMessageSearchHit
const answer=(machine:string,bots:W.ProjectAssistantMessageSearchBot[],truncated=false)=>({machineID:machine,response:{contract_version:"v",machine_id:machine,terms:["deploy"],bots,truncated}})

test("a query of one character is not searched; spaces do not count",()=>{
  assert.equal(searchableQuery("部"),null)
  assert.equal(searchableQuery(" a "),null)
  assert.equal(searchableQuery("a b"),"a b")
  assert.equal(searchableQuery(" 部署 "),"部署")
})

test("machines' answers join newest first and keep only Bots the roster shows",()=>{
  const merged=mergeMessageSearch([
    answer("studio",[{key:{machine_id:"studio",bot_id:"old"},count:4,hits:[hit("o1","2026-11-01T00:00:00Z")]},{key:{machine_id:"studio",bot_id:"gone"},count:1,hits:[hit("g","2026-12-03T00:00:00Z")]}]),
    answer("laptop",[{key:{machine_id:"laptop",bot_id:"new"},count:1,hits:[hit("n1","2026-12-01T00:00:00Z")]}],true),
    // An answer naming another machine's Bot is not trusted.
    answer("laptop",[{key:{machine_id:"studio",bot_id:"old"},count:9,hits:[hit("x","2026-12-04T00:00:00Z")]}]),
  ],[bot("studio","old"),bot("laptop","new")])
  assert.deepEqual(merged.groups.map(g=>[g.item.bot.key.bot_id,g.count]),[["new",1],["old",4]])
  assert.equal(merged.truncated,true)
  assert.deepEqual(merged.terms,["deploy"])
})

test("highlights fold ASCII case like the daemon and leave other text alone",()=>{
  assert.deepEqual(highlightParts("Cloud 已部署 to CLOUD",["cloud","部署"]),[
    {text:"Cloud",hit:true},{text:" 已",hit:false},{text:"部署",hit:true},{text:" to ",hit:false},{text:"CLOUD",hit:true}])
  assert.deepEqual(highlightParts("nothing",["deploy"]),[{text:"nothing",hit:false}])
})

test("a query still holding Zhuyin is not searched, and the last settled query stays",()=>{
  assert.equal(searchableQuery("部ㄕㄨˋ"),null)
  assert.equal(searchableQuery("ㄅㄨˋ"),null)
  assert.equal(searchableQuery("部署"),"部署")
  assert.equal(settledQuery("部署","部署ㄕ"),"部署")
  assert.equal(settledQuery("部署","部署審"),"部署審")
  assert.equal(settledQuery("abc",""),"")
})

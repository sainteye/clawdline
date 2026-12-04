import assert from "node:assert/strict"
import {test} from "node:test"
import type * as W from "@clawdline/contract"
import {knownBots} from "./known-bots.ts"

const bot=(machine:string,id:string,name=id)=>({bot:{key:{machine_id:machine,bot_id:id},name}}) as W.ProjectAssistantBotSummary
const ids=(items:readonly W.ProjectAssistantBotSummary[])=>items.map(i=>i.bot.key.machine_id+":"+i.bot.name)

test("a name-filtered Cloud page keeps the Bots seen before the query",()=>{
  const seen=new Map(),sources=[{machineID:"mac",authorizationRevision:"r1"}]
  knownBots(seen,[bot("mac","vivi"),bot("mac","ken")],undefined,sources)
  // The query "部署" filters the source's page to no Bot by name.
  assert.deepEqual(ids(knownBots(seen,[],undefined,sources)),["mac:vivi","mac:ken"])
  // A loaded row is newer than what was seen and comes first.
  assert.deepEqual(ids(knownBots(seen,[bot("mac","ken","Ken renamed")],undefined,sources)),["mac:Ken renamed","mac:vivi"])
})

test("a remembered roster helps, and a changed authorization or gone machine forgets",()=>{
  const seen=new Map()
  const cached={mac:{revision:"r1",items:[bot("mac","vivi")]},old:{revision:"stale",items:[bot("old","x")]}}
  assert.deepEqual(ids(knownBots(seen,[],cached,[{machineID:"mac",authorizationRevision:"r1"},{machineID:"old",authorizationRevision:"r2"}])),["mac:vivi"])
  assert.deepEqual(ids(knownBots(seen,[],undefined,[{machineID:"mac",authorizationRevision:"r2"}])),[])
})

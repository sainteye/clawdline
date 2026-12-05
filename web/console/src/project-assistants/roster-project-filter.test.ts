import { test } from "node:test"
import assert from "node:assert/strict"
import { chooseRosterProject, readRosterProjectFilter, rosterProjectChoices } from "./roster-project-filter.ts"
import type * as W from "@clawdline/contract"

const bot=(machineID:string,projectID:string,at:string)=>({activity_at:at,bot:{key:{machine_id:machineID},project:{kind:"project",project_id:projectID}}}) as unknown as W.ProjectAssistantBotSummary
const rows=[bot("m","quiet","2026-12-01T00:00:00Z"),bot("m","busy","2026-12-05T00:00:00Z"),bot("m","busy","2026-12-02T00:00:00Z"),bot("m","chosen","2026-11-01T00:00:00Z")]
const name=(choice:{key:string})=>JSON.parse(choice.key)[1] as string
const ids=(choices:{key:string}[])=>choices.map(name)

test("without choices the Project with the latest activity comes first and counts its Bots", () => {
  const choices=rosterProjectChoices(rows,{},name,"en")
  assert.deepEqual(choices.map(c=>[name(c),c.bots]),[["busy",2],["quiet",1],["chosen",1]])
})

test("the Projects the person filters to most often come before recent ones", () => {
  let state=readRosterProjectFilter("s",{getItem:()=>null})
  state=chooseRosterProject(state,rosterProjectChoices(rows,{},name,"en")[2].key)
  state=chooseRosterProject(state,"")
  assert.equal(state.selected,"")
  assert.deepEqual(ids(rosterProjectChoices(rows,state.picks,name,"en")),["chosen","busy","quiet"])
})

test("a damaged saved choice reads as all Projects", () => {
  assert.deepEqual(readRosterProjectFilter("s",{getItem:()=>"{not json"}),{selected:"",picks:{}})
  assert.deepEqual(readRosterProjectFilter("s",{getItem:()=>JSON.stringify({selected:7,picks:{a:-1,b:2}})}),{selected:"",picks:{b:2}})
})

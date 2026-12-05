import { useState } from "react"
import type * as W from "@clawdline/contract"
import { projectKey } from "./roster-groups.ts"

/** The roster's Project filter: the chosen Project ("" shows all) and how often each was chosen. */
export interface RosterProjectFilter { selected:string; picks:Readonly<Record<string,number>> }

const storageKey=(scope:string)=>`clawdline.bots.project-filter:${scope}`
const empty:RosterProjectFilter={selected:"",picks:{}}
/** Matches personalRosterProject, so a filter key equals the roster's Project section key. */
const personal="personal"

export function rosterProjectKey(machineID:string,project:W.ProjectAssistantBot["project"]):string {
  return projectKey(machineID,project.kind==="personal"?personal:project.project_id)
}

export function readRosterProjectFilter(scope:string,storage:Pick<Storage,"getItem">):RosterProjectFilter {
  try{
    const value=JSON.parse(storage.getItem(storageKey(scope))??"null")
    if(!value||typeof value!=="object")return empty
    const picks:Record<string,number>={}
    if(value.picks&&typeof value.picks==="object")for(const [key,count] of Object.entries(value.picks))if(typeof count==="number"&&count>0)picks[key]=count
    return {selected:typeof value.selected==="string"?value.selected:"",picks}
  }catch{return empty}
}

/** Choosing a Project counts as one use of it; choosing all Projects counts nothing. */
export function chooseRosterProject(state:RosterProjectFilter,key:string):RosterProjectFilter {
  return {selected:key,picks:key?{...state.picks,[key]:(state.picks[key]??0)+1}:state.picks}
}

export interface RosterProjectChoice { key:string; machineID:string; personal:boolean; bots:number }

/**
 * The Projects that have Bots, most used first: the ones the person filters to
 * most often, then the one with the latest activity, then by name.
 */
export function rosterProjectChoices(items:readonly W.ProjectAssistantBotSummary[],picks:Readonly<Record<string,number>>,nameOf:(choice:RosterProjectChoice)=>string,language:string):RosterProjectChoice[] {
  const found=new Map<string,RosterProjectChoice&{latest:number}>()
  for(const item of items){
    const machineID=item.bot.key.machine_id,key=rosterProjectKey(machineID,item.bot.project),at=Date.parse(item.activity_at)
    const choice=found.get(key)??{key,machineID,personal:item.bot.project.kind==="personal",bots:0,latest:-Infinity}
    choice.bots++
    if(!Number.isNaN(at)&&at>choice.latest)choice.latest=at
    found.set(key,choice)
  }
  return [...found.values()].sort((a,b)=>(picks[b.key]??0)-(picks[a.key]??0)||(a.latest===b.latest?0:b.latest-a.latest)||nameOf(a).localeCompare(nameOf(b),language))
    .map(({latest:_,...choice})=>choice)
}

export function useRosterProjectFilter(scope:string):[RosterProjectFilter,(key:string)=>void] {
  const read=()=>{try{return readRosterProjectFilter(scope,window.localStorage)}catch{return empty}}
  const [saved,setSaved]=useState(()=>({scope,state:read()}))
  // Another roster scope (signed-in account, Cloud or local) keeps its own choice.
  const state=saved.scope===scope?saved.state:read()
  const choose=(key:string)=>{
    const next=chooseRosterProject(state,key)
    try{window.localStorage.setItem(storageKey(scope),JSON.stringify(next))}catch{ /* A storage refusal keeps this page's choice only. */ }
    setSaved({scope,state:next})
  }
  return [state,choose]
}

/** Words a Project's name falls back on. */
export interface RosterProjectWords { personalBots:string; unnamedProject:string }

/**
 * The chosen Project's Bots on the chosen machine ("" for every machine) and a test for rooms.
 * A Project with no Bots here shows everything without forgetting the choice.
 */
export function useRosterProject(scope:string,items:readonly W.ProjectAssistantBotSummary[],machine:string,names:ReadonlyMap<string,string>,words:RosterProjectWords,language:string) {
  const [filter,choose]=useRosterProjectFilter(scope)
  const onMachine=machine?items.filter(item=>item.bot.key.machine_id===machine):items
  const nameOf=(choice:RosterProjectChoice)=>(choice.personal?words.personalBots:names.get(choice.key))||words.unnamedProject
  const choices=rosterProjectChoices(onMachine,filter.picks,nameOf,language)
  const project=choices.some(choice=>choice.key===filter.selected)?filter.selected:""
  const includes=(machineID:string,ref:W.ProjectAssistantBot["project"])=>!project||rosterProjectKey(machineID,ref)===project
  const includesRoom=({group}:{group:{key:{machine_id:string};project:W.ProjectAssistantBot["project"]}})=>includes(group.key.machine_id,group.project)
  return {choices,project,choose,includesRoom,nameOf,total:onMachine.length,shown:project?onMachine.filter(item=>includes(item.bot.key.machine_id,item.bot.project)):onMachine}
}
export type RosterProjects=ReturnType<typeof useRosterProject>

const H="#c4b5ff",B="#8f7cf2",_=null
/** "Personal Bots" has no Project, so it gets its own mark in the Project marks' pixel style: a person, head and shoulders. */
export const personalBotsIcon:W.Icon={accent:B,cells:[
  [_,_,H,H,H,_,_],
  [_,H,H,H,H,H,_],
  [_,H,H,H,H,H,_],
  [_,_,H,H,H,_,_],
  [_,_,_,_,_,_,_],
  [_,B,B,B,B,B,_],
  [B,B,B,B,B,B,B],
]}

/** The roster's Project marks with Personal Bots' mark added for each machine, so its heading and rows show it too. */
export function withPersonalBotsMark(icons:ReadonlyMap<string,W.Icon>,machineIDs:readonly string[]):ReadonlyMap<string,W.Icon> {
  const all=new Map(icons)
  for(const machineID of machineIDs)all.set(projectKey(machineID,personal),personalBotsIcon)
  return all
}

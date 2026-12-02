import {useMemo,useState} from "react"
import type * as W from "@clawdline/contract"
import type {ConnectionLightState} from "../connection-state"
import {useRead} from "../reads/hooks"
import {authorized,errorCode,errorField,failure,projectChoices,type SourceClient} from "./client"
import {catalogFailureIsFinal,readCatalogUntilFinal} from "./catalog-retry"

// Registry capacity (places.registered) plus the daemon's recent-place window.
const projectCatalogLimit = 512 + 40

async function readProjectCatalog(source: SourceClient, current: () => readonly SourceClient[], signal: AbortSignal) {
  const items = new Map<string, W.ProjectAssistantProjectOption>()
  const cursors = new Set<string>()
  let cursor = "", snapshot: W.ProjectAssistantProjectsResponse | undefined
  do {
    const request = { machine_id: source.machineID, cursor, page_size: 100, include_known: true }
    const page = await authorized(source, current, async s => projectChoices(await source.projects(request, s), request), signal)
    if (snapshot && (page.revision !== snapshot.revision || page.personal_workspace !== snapshot.personal_workspace ||
      JSON.stringify(page.agents) !== JSON.stringify(snapshot.agents))) throw failure("pa_cursor_expired")
    snapshot = page
    for (const item of page.items) {
      if (items.has(item.target.project_id)) throw failure("pa_invalid")
      items.set(item.target.project_id, item)
    }
    cursor = page.next_cursor
    if (items.size > projectCatalogLimit || (cursor && items.size === projectCatalogLimit)) throw failure("pa_capacity_full")
    if (cursors.has(cursor)) throw failure("pa_invalid")
    cursors.add(cursor)
  } while (cursor)
  return { ...snapshot, items }
}

export async function projectCatalog(source: SourceClient, current: () => readonly SourceClient[], signal: AbortSignal) {
  try {
    return await readProjectCatalog(source, current, signal)
  } catch (error) {
    // A changed registry invalidates the whole snapshot, including page one.
    if (errorCode(error) !== "pa_cursor_expired" && errorField(error) !== "project_registry_changed") throw error
    return readProjectCatalog(source, current, signal)
  }
}

type Catalog = {revision:string;items:ReadonlyMap<string,W.ProjectAssistantProjectOption>}

export function useProjectCatalog(
  sources: readonly SourceClient[],
  current: () => readonly SourceClient[],
  authorization: string,
  connection: ConnectionLightState,
  rosterRetry: number,
) {
  // Keyed by machine, so a renewed authorization keeps the names it last read
  // on screen until the new read replaces them or the source refuses it.
  const [projectCatalogs,setProjectCatalogs]=useState<ReadonlyMap<string,Catalog>>(new Map())
  const readable=sources.filter(source=>source.current?.()??connection==="live")
  const readKey=readable.length?JSON.stringify([readable.map(source=>[source.machineID,source.authorizationRevision]),rosterRetry]):null
  useRead(readKey,async signal=>{
    const machines=new Set(current().map(source=>source.machineID))
    setProjectCatalogs(old=>new Map([...old].filter(([machine])=>machines.has(machine))))
    // A slow source must not delay the names from sources that already answered.
    await Promise.allSettled(readable.map(async source=>{
      const revision=source.authorizationRevision
      try {
        const {items}=await readCatalogUntilFinal(()=>projectCatalog(source,current,signal),signal,document)
        if(!signal.aborted)setProjectCatalogs(old=>new Map(old).set(source.machineID,{revision,items}))
      } catch (error) {
        if(!signal.aborted&&catalogFailureIsFinal(error))setProjectCatalogs(old=>{const next=new Map(old);next.delete(source.machineID);return next})
        throw error
      }
    }))
  })
  return useMemo(()=>{
    const projectNames=new Map<string,string>(),projectIcons=new Map<string,W.Icon>()
    for(const source of sources){
      const catalog=projectCatalogs.get(source.machineID)
      if(!catalog)continue
      for(const [id,project] of catalog.items){
        const key=JSON.stringify([source.machineID,id])
        projectNames.set(key,project.label)
        if(project.icon)projectIcons.set(key,project.icon)
      }
    }
    return {projectNames,projectIcons}
  },[sources,projectCatalogs,authorization])
}

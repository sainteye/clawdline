import {useCallback,useMemo,useRef,useState} from "react"
import type * as W from "@clawdline/contract"
import type {ConnectionLightState} from "../connection-state"
import {useRead} from "../reads/hooks"
import type {SourceClient} from "./client"
import {catalogFailureIsFinal,readCatalogUntilFinal,type RetryWake} from "./catalog-retry"
import {projectCatalog,resolveProjectCatalogDisplay,summaryProjectLabelsKey,type ProjectCatalogCache,type ProjectCatalogEntry,type ProjectCatalogOptions} from "./project-catalog-read"

export {projectCatalog,resolveProjectCatalogDisplay,summaryProjectLabelsKey,type ProjectCatalogCache,type ProjectCatalogEntry,type ProjectCatalogOptions}

export function useProjectCatalog(
  sources: readonly SourceClient[],
  current: () => readonly SourceClient[],
  authorization: string,
  connection: ConnectionLightState,
  rosterRetry: number,
  catalogCache?: ProjectCatalogCache,
  items: readonly W.ProjectAssistantBotSummary[] = [],
) {
  // Keyed by machine, so a renewed authorization keeps the names it last read
  // on screen until the new read replaces them or the source refuses it.
  // An optional account-scoped cache also survives closing and reopening Bots,
  // while freshMachines lets newer roster summary labels beat stale cache names.
  const [projectCatalogs,setProjectCatalogs]=useState<ReadonlyMap<string,ProjectCatalogEntry>>(()=>new Map(catalogCache??[]))
  const [freshMachines,setFreshMachines]=useState<ReadonlySet<string>>(()=>new Set())
  const waiters=useRef(new Set<()=>void>())
  const subscribeWake=useCallback<RetryWake>(listener=>{waiters.current.add(listener);return()=>{waiters.current.delete(listener)}},[])
  const wakeCatalog=useCallback(()=>{for(const wake of [...waiters.current])wake()},[])
  const readable=sources.filter(source=>source.canReadCatalog?.()??source.current?.()??connection==="live")
  const readKey=readable.length?JSON.stringify([readable.map(source=>[source.machineID,source.authorizationRevision]),rosterRetry]):null
  useRead(readKey,async signal=>{
    const machines=new Set(current().map(source=>source.machineID))
    if(catalogCache)for(const machine of [...catalogCache.keys()])if(!machines.has(machine))catalogCache.delete(machine)
    setProjectCatalogs(old=>new Map([...old].filter(([machine])=>machines.has(machine))))
    setFreshMachines(old=>new Set([...old].filter(machine=>machines.has(machine))))
    // A slow source must not delay the names from sources that already answered.
    await Promise.allSettled(readable.map(async source=>{
      const revision=source.authorizationRevision
      try {
        const {items:catalogItems}=await readCatalogUntilFinal(()=>projectCatalog(source,current,signal,{includeKnown:false}),signal,document,subscribeWake)
        if(!signal.aborted){
          const entry: ProjectCatalogEntry = {revision,items:catalogItems}
          catalogCache?.set(source.machineID,entry)
          setProjectCatalogs(old=>new Map(old).set(source.machineID,entry))
          setFreshMachines(old=>new Set(old).add(source.machineID))
        }
      } catch (error) {
        if(!signal.aborted&&catalogFailureIsFinal(error)){
          catalogCache?.delete(source.machineID)
          setProjectCatalogs(old=>{const next=new Map(old);next.delete(source.machineID);return next})
          setFreshMachines(old=>{const next=new Set(old);next.delete(source.machineID);return next})
        }
        throw error
      }
    }))
  })
  const summaryLabels=summaryProjectLabelsKey(items)
  const resolved=useMemo(()=>resolveProjectCatalogDisplay(sources,projectCatalogs,items,freshMachines),[sources,projectCatalogs,freshMachines,authorization,summaryLabels])
  return {...resolved,wakeCatalog}
}

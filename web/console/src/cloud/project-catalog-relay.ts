import type * as W from "@clawdline/contract"
import { failure } from "../project-assistants/client.ts"

export const knownProjectsAPILevel = 137
export type RegisterBotProject = { machine_id: string; idempotency_key: string; paths: [string] }

export function projectCatalogPath(request: W.ProjectAssistantProjectsRequest, apiLevel: number, includeGemini: boolean) {
  const { machine_id, cursor, page_size, include_known } = request
  const query = new URLSearchParams({ machine_id, cursor, page_size: String(page_size) })
  if (includeGemini) query.set("include_gemini", "true")
  if (include_known && apiLevel >= knownProjectsAPILevel) query.set("include_known", "true")
  return "/v1/project-assistant-targets?" + query
}

export function registeredProjectID(answer: W.PlaceRegistryAnswer) {
  const ids = answer?.added_place_ids
  if (answer?.registered !== true || !Array.isArray(ids) || ids.length !== 1 || typeof ids[0] !== "string" || !ids[0]) throw failure("pa_outcome_unknown")
  return ids[0]
}

export function catalogRelayRequest(url: URL, method: string, init?: RequestInit) {
  if (url.pathname === "/v1/places" && method === "POST") {
    const id = new Headers(init?.headers).get("Idempotency-Key")
    let body: RegisterBotProject
    try { body = JSON.parse(String(init?.body)) } catch { throw failure("pa_invalid") }
    if (url.search || !id || body?.idempotency_key !== id || !Array.isArray(body.paths) ||
      body.paths.length !== 1 || typeof body.paths[0] !== "string" || !body.paths[0]) throw failure("pa_invalid")
    return {word:"project-add",kind:"action" as const,fields:{path:body.paths[0]},id}
  }
  if (url.pathname === "/v1/project-assistant-targets" && method === "GET") {
    const q=Object.fromEntries(url.searchParams), flags=["include_gemini","include_known"]
    const enabled=flags.filter(flag=>q[flag]==="true")
    if (url.searchParams.size !== 3+enabled.length || Object.keys(q).some(key=>!["machine_id","cursor","page_size",...enabled].includes(key)) ||
      !q.machine_id || typeof q.cursor !== "string" || !/^[1-9][0-9]*$/.test(q.page_size) || Number(q.page_size)>100) throw failure("pa_invalid")
    return {word:"project-assistants.projects",kind:"read" as const,fields:{machine_id:q.machine_id,cursor:q.cursor,page_size:Number(q.page_size),...Object.fromEntries(enabled.map(flag=>[flag,true]))},id:""}
  }
  return null
}

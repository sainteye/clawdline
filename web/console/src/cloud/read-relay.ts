import { failure } from "../project-assistants/client.ts"

// Searching the person's and Bots' messages, GET /v1/project-assistant-message-search, arrives at 143.
export const PROJECT_ASSISTANTS_MESSAGE_SEARCH_API_LEVEL = 143

/** GET /v1/model-catalog[?agent=] is the Cloud word model-catalog; any other path is null. */
export function modelCatalogRelayRequest(input: string, init?: RequestInit) {
  const url = new URL(input,"http://source.invalid"), method = init?.method ?? "GET"
  if (url.pathname !== "/v1/model-catalog") return null
  const agent=url.searchParams.get("agent")
  if (method !== "GET" || init?.body != null || [...url.searchParams.keys()].some(key=>key!=="agent") || url.searchParams.getAll("agent").length>1 || agent==="") throw failure("pa_invalid")
  return {word:"model-catalog",kind:"read" as const,fields:agent?{agent}:{},id:""}
}

/** GET /v1/project-assistant-message-search is the Cloud word project-assistants.message-search; any other path is null. */
export function messageSearchRelayRequest(input: string, init?: RequestInit) {
  const url = new URL(input,"http://source.invalid"), method = init?.method ?? "GET", q = url.searchParams
  if (url.pathname !== "/v1/project-assistant-message-search") return null
  const names=[...q.keys()]
  if (method !== "GET" || init?.body != null || !q.get("machine_id") || !q.get("query") ||
    names.some(name=>!["machine_id","query","bot_id"].includes(name)) || new Set(names).size !== names.length || q.has("bot_id") && !q.get("bot_id")) throw failure("pa_invalid")
  return {word:"project-assistants.message-search",kind:"read" as const,fields:{machine_id:q.get("machine_id")!,query:q.get("query")!,bot_id:q.get("bot_id")??""},id:""}
}

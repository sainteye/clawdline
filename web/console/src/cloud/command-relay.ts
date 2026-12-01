import { failure } from "../project-assistants/client.ts"

/** A Bot's background commands and their output, read-only, from this API level. */
export const PROJECT_ASSISTANTS_COMMANDS_API_LEVEL = 136

/** The Bot command routes, `GET …/{bot}/commands` and `…/commands/{id}`. */
export const commandRoute = /^\/v1\/project-assistants\/([^/]+)\/commands(?:\/([^/]+))?$/

/** The two read words a Bot's commands cross Cloud as; nothing else is carried. */
export function commandRelayRequest(url: URL, method: string, init?: RequestInit) {
  const route = commandRoute.exec(url.pathname)
  const q = Object.fromEntries(url.searchParams)
  const bot = route ? decodeURIComponent(route[1]) : "", id = route?.[2] ? decodeURIComponent(route[2]) : ""
  const names = id ? ["machine_id","bytes"] : ["machine_id"]
  if (!bot || method !== "GET" || init?.body != null || url.searchParams.size !== names.length || names.some(n=>!url.searchParams.has(n)) || !q.machine_id ||
    (id && (!/^[1-9][0-9]*$/.test(q.bytes) || !Number.isSafeInteger(Number(q.bytes))))) throw failure("pa_invalid")
  const key = {machine_id:q.machine_id,bot_id:bot}
  return id ? {word:"project-assistants.command-output",kind:"read" as const,fields:{key,id,bytes:Number(q.bytes)},id:""} :
    {word:"project-assistants.commands",kind:"read" as const,fields:{key},id:""}
}

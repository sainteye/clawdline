import { failure } from "../project-assistants/client.ts"

/** A Bot's Library space and deleting its files older than N days (API 135). */
export const PROJECT_ASSISTANTS_LIBRARY_PRUNE_API_LEVEL = 135

/** The Cloud word for a Bot Library route, or null for any other route.
 * GET …/library/usage reads only machine_id; POST …/library/prune carries
 * its command, whose idempotency key names the request. */
export function libraryRelayRequest(input: string, init?: RequestInit) {
  const url = new URL(input,"http://source.invalid"), method = init?.method ?? "GET"
  const match = /^\/v1\/project-assistants\/([^/]+)\/library\/(usage|prune)$/.exec(url.pathname)
  if (!match) return null
  const bot = decodeURIComponent(match[1]), q = Object.fromEntries(url.searchParams)
  if (match[2] === "usage") {
    if (method !== "GET" || init?.body != null || url.searchParams.size !== 1 || !q.machine_id) throw failure("pa_invalid")
    return {word:"project-assistants.library-usage",kind:"read" as const,fields:{machine_id:q.machine_id,bot_id:bot},id:""}
  }
  if (method !== "POST" || url.search || typeof init?.body !== "string") throw failure("pa_invalid")
  const fields: Record<string,unknown> = JSON.parse(init.body)
  const command = fields.command as {key?:{bot_id?:unknown};idempotency_key?:unknown}|undefined
  if (!command || typeof command !== "object" || typeof command.idempotency_key !== "string" || !command.idempotency_key || command.key?.bot_id !== bot ||
    new Headers(init.headers).get("Idempotency-Key") !== command.idempotency_key) throw failure("pa_invalid")
  return {word:"project-assistants.library-prune",kind:"action" as const,fields,id:command.idempotency_key}
}

import type { CarriedWord } from "./carry.js"

export interface WorkV2ReadHost {
  machine: string
  only(url: URL, path: string, ...allowed: string[]): Record<string, string | undefined>
  refuse(method: string, path: string, status: number, code: string, detail: string): Response
  connected(): { _place?: (id: string) => { machine: string; id: string } }
  machineImplements(word: string, machine?: string): boolean
  machineRead(signal: AbortSignal | null | undefined, method: string, path: string, word: CarriedWord, body: Record<string, unknown>, machine?: string): Promise<Response>
}

export async function readWorkV2ItemsRoute(
  host: WorkV2ReadHost,
  url: URL,
  path: string,
  method: string,
  signal: AbortSignal | null | undefined,
): Promise<Response> {
  const q = host.only(url, path, "project", "status", "q", "cursor", "view", "machine")
  if (q.view && q.view !== "cards-v1") return host.refuse(method, path, 400, "bad_request", "Unknown board query field.")
  const targetMachine = q.machine || host.machine
  let project = q.project ?? ""
  if (project) {
    const client = host.connected()
    if (typeof client._place !== "function") {
      throw Object.assign(new Error("the Cloud client cannot resolve this Project"), {
        code: "cloud_not_carried", status: 501,
      })
    }
    const place = client._place(project)
    if (place.machine !== targetMachine) {
      throw Object.assign(new Error("this Project belongs to another machine"), {
        code: "cloud_project_machine_mismatch", status: 409,
      })
    }
    project = place.id
  }
  if (q.view === "cards-v1" && host.machineImplements("work.v2.cards", targetMachine)) {
    return await host.machineRead(signal, method, path, "work.v2.cards", {
      project, status: q.status ?? "open", query: q.q ?? "", ...(q.cursor ? { cursor: q.cursor } : {}),
    }, q.machine || undefined)
  }
  if (q.status !== undefined || q.q !== undefined) {
    return await host.machineRead(signal, method, path, "work.v2.search", {
      project, status: q.status ?? "open", query: q.q ?? "",
      ...(q.cursor ? { cursor: q.cursor } : {}),
    }, q.machine || undefined)
  }
  return await host.machineRead(signal, method, path, "work.v2.items", {
    project, ...(q.cursor ? { cursor: q.cursor } : {}),
  }, q.machine || undefined)
}

import { useSyncExternalStore } from "react"
import type { SessionRow } from "@clawdline/contract"
import { client } from "../client.js"
import { onMachineChanged } from "../cloud/machine-switch.js"
import { useRead } from "../reads/hooks.js"
import { workflowLabel, workflowWord, type WorkflowRecord } from "./workflow-profile.js"
import "./workflow-profile.css"

let transportGeneration = 0
const listeners = new Set<() => void>()
onMachineChanged(() => { transportGeneration++; for (const listener of listeners) listener() })
function subscribe(listener: () => void) { listeners.add(listener); return () => { listeners.delete(listener) } }

/** An immutable launch read is scoped to the current machine, conversation and execution. */
export function WorkflowProfileHeader({ row, machine }: { row: SessionRow | null; machine?: string | null }) {
  const transport = useSyncExternalStore(subscribe, () => transportGeneration)
  const identity = JSON.stringify([machine, row?.id, row?.sessionId, row?.execution_generation, transport])
  const read = useRead(row ? identity : null, async signal => {
    const path = "/v1/sessions/" + encodeURIComponent(row!.id) + "/info?parts=summary"
    const response = await fetch(client.url(path), { signal })
    if (!response.ok) throw new Error("Workflow launch record unavailable")
    const body = await response.json()
    if (!body?.info?.session || (row!.sessionId && body.info.session.sessionId !== row!.sessionId)) throw new Error("Workflow launch identity changed")
    return body.info.workflow as WorkflowRecord | undefined
  })
  const answer: { identity: string; workflow?: WorkflowRecord } | null = read.key !== identity ? null
    : read.status === "ready" ? { identity, workflow: read.data }
    : read.status === "failed" ? { identity, workflow: { state: "unavailable", codegraph_enabled: null } } : null
  if (!row || answer?.identity !== identity) return null
  const workflow = answer.workflow
  if (workflow?.state !== "recorded" || !["superpowers", "poteto"].includes(workflow.profile_id || "")) return null
  return <span className="detail-workflow" title={workflowWord("title") + ": " + workflowLabel(answer.workflow)}>{workflowLabel(answer.workflow)}<span aria-hidden="true"> · </span></span>
}

import { failure } from "../project-assistants/client.ts"
import type { AssistantGrant } from "./project-assistants.ts"

export function checkCloudViewGrant(live: AssistantGrant, minimum: number) {
  if (live.apiLevel === undefined) {
    if (!live.descriptorPending) throw failure(live.online ? "pa_unsupported" : "pa_offline")
    return
  }
  if (live.apiLevel < minimum) throw failure(live.online ? "pa_unsupported" : "pa_offline")
}

export function checkCloudViewCommands(
  advertised: { commands: string[] | null; incomplete: boolean; fromSnapshot: boolean },
  word: string,
) {
  if (advertised.commands && !advertised.incomplete && !advertised.commands.includes(word)) {
    throw failure(advertised.fromSnapshot ? "pa_unsupported" : "pa_offline")
  }
}

export function checkCloudCommands(
  advertised: { commands: string[] | null; incomplete: boolean; fromSnapshot: boolean },
  word: string,
  tracksSnapshots: boolean,
) {
  if (advertised.incomplete || !advertised.commands) throw failure("pa_offline")
  if (!advertised.commands.includes(word)) {
    throw failure(advertised.fromSnapshot || !tracksSnapshots ? "pa_unsupported" : "pa_offline")
  }
}

export function cloudViewErrorField(mode: string, error: unknown): string {
  return mode === "cloud-view" && (error as { code?: unknown } | null)?.code === "cloud_read_timeout"
    ? "read_deadline"
    : ""
}

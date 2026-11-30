import type * as W from "@clawdline/contract"
import { errorCode } from "./client"

/** A write that left this page and may have taken effect, so its outcome is not known. */
export function memoryOutcomeUnknown(error:unknown) {
  return ["unavailable","pa_outcome_unknown","execution_effect_unknown","pa_revoked"].includes(errorCode(error))||(error as Error)?.name==="AbortError"
}

/** Runs a write after the chat's authorized, epoch- and fence-checked preflight read (Chat's `mutate`). */
export type ChatMutate = <T,>(operation:(d:W.ProjectAssistantGetResponse,s:AbortSignal,head:W.ProjectAssistantReadViewResponse)=>Promise<T>,
  options?:{reportReadFailure?:boolean;lifetime?:AbortSignal})=>Promise<T>

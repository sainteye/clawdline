import {Fragment,type ReactNode} from "react"
import type * as W from "@clawdline/contract"
import type {ChatToolEntryState} from "./ChatToolEntry"

/** What one Bot tool contributes to a chat: its header entry, its open
 *  workspace and any cards placed after chat messages. */
export type ChatTool = {
  entry?:ChatToolEntryState
  workspace?:ReactNode
  afterMessage?:(message:W.ProjectAssistantMessage)=>ReactNode
}

/** A hook that supplies one more Bot tool; active is false while the chat
 *  cannot read its tools. */
export type ChatToolHook = (bot:W.ProjectAssistantBot,active:boolean)=>ChatTool

/** Tools beyond the built-in Discovery. Only fixtures register here, and only
 *  at module load, so every Chat calls the same hooks in the same order. */
export const extraChatTools:ChatToolHook[]=[]

export function combineChatTools(tools:readonly ChatTool[]) {
  return {
    toolEntries:tools.flatMap(tool=>tool.entry?[tool.entry]:[]),
    toolWorkspace:tools.map((tool,index)=><Fragment key={index}>{tool.workspace}</Fragment>),
    afterToolMessage:(message:W.ProjectAssistantMessage)=>tools.map((tool,index)=><Fragment key={index}>{tool.afterMessage?.(message)}</Fragment>),
  }
}

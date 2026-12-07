// "My messages" — which turns are the person's, which of them survive the
// search field, where one of them is in the transcript, and the words for the
// sheet before the catalog has arrived. `session/UserMessages.tsx` owns the
// markup and the clicks, and takes every answer from here.
import { publish } from "../bus/bus.ts"
import { OPEN_USER_MESSAGES } from "../bus/channels.ts"
import type { TranscriptEntry } from "@clawdline/contract"

export interface UserMessagesCopy {
  title: string
  empty: string
  search: string
  noMatches: string
}

/** `#session-user-messages`: open "my messages" for the session on screen. */
export function requestUserMessages(): void {
  publish(OPEN_USER_MESSAGES)
}

function authored(entries: TranscriptEntry[], pending: TranscriptEntry[]): TranscriptEntry[] {
  const saved = Array.isArray(entries) ? entries : []
  const tail = Array.isArray(pending) ? pending : []
  return saved.concat(tail).filter((entry) => !!entry && entry.role === "user")
}

/**
 * Turns authored by the person, newest first. A message still travelling to
 * the machine belongs at the top too; `Optimistic` has already removed it by
 * the time the persisted copy appears.
 */
export function userMessageEntries(entries: TranscriptEntry[], pending: TranscriptEntry[]): TranscriptEntry[] {
  return authored(entries, pending).reverse()
}

/** The visible slice while the person types, keeping the original entry objects. */
export function filterUserMessages(entries: TranscriptEntry[], query: string): TranscriptEntry[] {
  const list = Array.isArray(entries) ? entries : []
  const needle = String(query || "").trim().normalize("NFKC").toLocaleLowerCase()
  if (!needle) return list
  return list.filter((entry) =>
    String((entry && entry.text) || "").normalize("NFKC").toLocaleLowerCase().includes(needle),
  )
}

/**
 * The row one of those exact entry objects occupies in the transcript. Text and
 * timestamps are deliberately not identities: a person can send the same
 * sentence twice, including twice in the same second.
 */
export function userMessagePosition(
  entries: TranscriptEntry[],
  pending: TranscriptEntry[],
  selected: TranscriptEntry,
  newestFirst: boolean,
): number {
  const messages = authored(entries, pending)
  const position = messages.indexOf(selected)
  if (position < 0) return -1
  return newestFirst ? messages.length - position - 1 : position
}

/**
 * The words needed before the server's translated string payload has arrived.
 * Traditional and Simplified Chinese cover the request that introduced the
 * view; English is the fallback for every other locale.
 */
export function copyForUserMessages(language: string): UserMessagesCopy {
  const lang = String(language || "").toLowerCase()
  if (["zh-hant", "zh-tw", "zh-hk", "zh-mo"].some((prefix) => lang.startsWith(prefix))) {
    return {
      title: "我傳出的訊息",
      empty: "你還沒有在這個 session 傳出訊息。",
      search: "搜尋我講過的話",
      noMatches: "找不到符合的訊息。",
    }
  }
  if (lang.startsWith("zh")) {
    return {
      title: "我发出的消息",
      empty: "你还没有在这个 session 发出消息。",
      search: "搜索我说过的话",
      noMatches: "找不到匹配的消息。",
    }
  }
  return {
    title: "My messages",
    empty: "You have not sent a message in this session yet.",
    search: "Search what I said",
    noMatches: "No matching messages.",
  }
}

/** The words the sheet needs before the catalog lands. */
export const userMessagesCopy = copyForUserMessages

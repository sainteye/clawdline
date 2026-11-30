import {catalogWord, currentCatalogTag, resolveTag} from "../catalog"

// Copy for the queued-message list kept beside words.ts, which is at its
// file-size ceiling.
export const en = {
  steering: "Sending into the current reply…",
}

export const zhHant: Record<keyof typeof en, string> = {
  steering: "插話中…",
}

export function queueWords(language: string): Record<keyof typeof en, string> {
  const tag = resolveTag(language)
  const base = tag === "zh-Hant" ? zhHant : en
  if (tag !== currentCatalogTag()) return base
  return Object.fromEntries(Object.entries(base).map(([key, fallback]) => {
    const value = catalogWord("botQueue", key)
    return [key, value === `botQueue.${key}` ? fallback : value]
  })) as Record<keyof typeof en, string>
}

import { chatWordsEn, chatWordsZhHant } from "./chat-words.ts"
import { operationWordsEn, operationWordsZhHant } from "./operations-words.ts"
import { requestWordsEn, requestWordsZhHant } from "./requests-words.ts"
import { settingsWordsEn, settingsWordsZhHant } from "./settings-words.ts"
import { towerWordsEn, towerWordsZhHant } from "./tower-words.ts"

/** PA-05 registers these keys as projectAssistants.<key> in both shipped catalogs. */
export const en = {
  ...settingsWordsEn,
  ...requestWordsEn,
  ...operationWordsEn,
  ...towerWordsEn,
  ...chatWordsEn,
} as const

export type WordKey = keyof typeof en

export const zhHant: Record<WordKey, string> = {
  ...settingsWordsZhHant,
  ...requestWordsZhHant,
  ...operationWordsZhHant,
  ...towerWordsZhHant,
  ...chatWordsZhHant,
}

export type Words = Record<WordKey, string>

export function words(language = "en"): Words {
  return /^zh(?:-|$)/i.test(language) ? zhHant : en
}

import { catalogWord } from "../catalog.ts"

export const en = {
  replaceAction: "Back up & update",
  replacing: "Backing up and updating…",
  installedBackedUp: "Backed up the previous file and updated. Assistant sessions started from now on use the latest Clawdline skill.",
  replaceChanged: "{assistants}'s Clawdline skill was modified locally, so it has not been updated yet.",
  replaceOther: "{assistants} already has a skill file that Clawdline did not install, so it was left unchanged.",
  replaceMixed: "{assistants} have existing or locally modified skill files, so they have not been updated yet.",
} as const

export const zhHant: Record<keyof typeof en, string> = {
  replaceAction: "備份並更新",
  replacing: "正在備份並更新…",
  installedBackedUp: "已備份原有檔案並更新完成。之後開啟的助手 Session 都會使用最新版 Clawdline skill。",
  replaceChanged: "{assistants} 的 Clawdline skill 曾在本機修改過，因此尚未自動更新。",
  replaceOther: "{assistants} 目前的 skill 檔案不是由 Clawdline 安裝的，因此尚未自動更新。",
  replaceMixed: "{assistants} 的 skill 檔案已有本機內容或曾修改過，因此尚未自動更新。",
}

export type SkillWordKey = keyof typeof en

export function skillWord(key: SkillWordKey, vars?: Record<string, string | number>): string {
  let out = catalogWord("skillBanner", key)
  if (!out || out === `skillBanner.${key}`) {
    out = en[key]
  }
  if (vars) {
    for (const [name, value] of Object.entries(vars)) {
      out = out.replaceAll(`{${name}}`, String(value))
    }
  }
  return out
}

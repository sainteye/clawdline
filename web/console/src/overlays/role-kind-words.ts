import { catalogWord } from "../catalog.ts"

export const en = {
  refactor: "Refactor",
} as const

export const zhHant: Record<keyof typeof en, string> = {
  refactor: "重構",
}

export type RoleKindWordKey = keyof typeof en

export function roleKindWord(key: RoleKindWordKey): string {
  const out = catalogWord("roleKind", key)
  if (!out || out === `roleKind.${key}`) return en[key]
  return out
}

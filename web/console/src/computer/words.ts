import { catalogWord } from "../catalog.ts"
import type copy from "./copy.json"
import { refusalCode } from "./api.ts"

/** The Computer screens' words, from the catalogs' `computer` domain (copy.json is their source). */
export type ComputerWord = keyof (typeof copy)["en"]

export function cw(key: ComputerWord, holes: Record<string, string | number> = {}): string {
  return catalogWord("computer", key).replace(/\{(\w+)\}/g, (all, name: string) => (name in holes ? String(holes[name]) : all))
}

/** Why a computer route said no, in words; the daemon's message when the code is new. */
export function computerWhy(error: unknown): string {
  const code = refusalCode(error)
  const id = `why.${code}` as ComputerWord
  const said = code ? catalogWord("computer", id) : ""
  if (said && said !== `computer.${id}`) return said
  return (error as Error)?.message || code || String(error)
}

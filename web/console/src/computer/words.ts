import { catalogWord } from "../catalog.ts"
import type copy from "./copy.json"
import { refusalCode } from "./api.ts"

/** The Computer screens' words, from the catalogs' `computer` domain (copy.json is their source). */
export type ComputerWord = keyof (typeof copy)["en"]

export function cw(key: ComputerWord, holes: Record<string, string | number> = {}): string {
  return catalogWord("computer", key).replace(/\{(\w+)\}/g, (all, name: string) => (name in holes ? String(holes[name]) : all))
}

/** Show the same localized reason for a refusal in the panel and in the record. */
export function computerRefusalReason(code: string): string {
  const id = `why.${code}` as ComputerWord
  const said = code ? cw(id) : ""
  if (said && said !== `computer.${id}`) return said
  return cw("why.computer_failed")
}

export function computerWhy(error: unknown): string {
  return computerRefusalReason(refusalCode(error))
}

/** Report an error after the panel that would have shown it was removed. */
export function notifyHandbackFailure(error: unknown): void {
  const message = cw("handbackFailed", { reason: computerWhy(error) })
  void import("../overlays/toast.js").then(({ toast }) => toast(message, true))
}

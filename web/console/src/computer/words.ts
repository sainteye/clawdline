import { catalogWord } from "../catalog.ts"
import type copy from "./copy.json"
import { outcomeUnknown, refusalCode } from "./api.ts"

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

/** A failed action in a template, unless its outcome is unknown: then say so, so nobody repeats it blindly. */
export function computerFailure(error: unknown, template: "actFailed" | "saveFailed"): string {
  return outcomeUnknown(error) ? cw("outcomeUnknown") : cw(template, { reason: computerWhy(error) })
}

const AUDIT_OUTCOMES: Record<string, ComputerWord> = {
  ok: "auditDone", completed: "auditDone", stopped: "auditStopped", unknown: "auditUnknown"
}

/** The record's outcome in the person's language; an outcome this console does not know stays as written. */
export function auditOutcomeWord(outcome: string): string {
  const key = AUDIT_OUTCOMES[outcome]
  return key ? cw(key) : outcome
}

/** The record's operation name in the person's language; unknown operations stay as written. */
export function auditOpWord(op: string): string {
  if (!op) return op
  const id = `op.${op}` as ComputerWord
  const said = cw(id)
  return said && said !== `computer.${id}` ? said : op
}

/** Report an error after the panel that would have shown it was removed. */
export function notifyHandbackFailure(error: unknown): void {
  const message = cw("handbackFailed", { reason: computerWhy(error) })
  void import("../overlays/toast.js").then(({ toast }) => toast(message, true))
}

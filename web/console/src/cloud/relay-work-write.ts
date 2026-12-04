import type { CarriedWord } from "./carry.js"

export type WorkV2ItemActionWord =
  | "work.v2.gate-decision"
  | "work.v2.gate-purge"
  | "work.v2.assign"
  | "work.v2.convert"
  | "work.v2.persona-suggestion"
  | "work.v2.remind"
  | "work.v2.cancel"
  | "work.v2.complete"
  | "work.v2.unassign"
  | "work.v2.seen"
  | "work.v2.image-create"

export type WorkV2ItemActionRoute = { op: "work-v2-item-action"; word: WorkV2ItemActionWord; id: string }

const ACTION_WORDS: Record<string, WorkV2ItemActionWord> = {
  "gate-decision": "work.v2.gate-decision",
  "gate-purge": "work.v2.gate-purge",
  assign: "work.v2.assign",
  convert: "work.v2.convert",
  "persona-suggestion": "work.v2.persona-suggestion",
  remind: "work.v2.remind",
  cancel: "work.v2.cancel",
  complete: "work.v2.complete",
  unassign: "work.v2.unassign",
  seen: "work.v2.seen",
  images: "work.v2.image-create",
}

/** Match POST `/v1/work/v2/items/{id}/{action}` to its Cloud word. */
export function matchWorkV2ItemAction(id: string, action: string): WorkV2ItemActionRoute | null {
  const word = ACTION_WORDS[action]
  return word ? { op: "work-v2-item-action", word, id } : null
}

/** Whether a work-v2 action word uses the shared machine-item spelling. */
export function isWorkV2ItemActionWord(word: CarriedWord): word is WorkV2ItemActionWord {
  return Object.values(ACTION_WORDS).includes(word as WorkV2ItemActionWord)
}

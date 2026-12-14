import { catalogWord } from "../catalog.js"
import { nextWord } from "../next-strings.js"

/** What a row's provider refusal asks of the person, or "" when it carries none. */
export function providerBlockWord(block: string | undefined): string {
  if (block === "model_capacity") return nextWord("sessionModelCapacity")
  if (block === "sign_in_required") return catalogWord("signInGuide", "status")
  return ""
}

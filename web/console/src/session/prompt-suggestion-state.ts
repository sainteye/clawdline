import type { PromptSuggestion } from "@clawdline/contract"

/** Source versions order initial reads and pushed rows without a client clock. */
export class PromptSuggestionState {
  private version = -1
  private suppressed = ""
  private waitingForClear = false
  private lastID = ""
  private held: PromptSuggestion | null = null
  private readonly conversation: string
  private readonly source: PromptSuggestion["source"]
  constructor(conversation: string, source: PromptSuggestion["source"] = "claude-terminal") {
    this.conversation = conversation
    this.source = source
  }
  read(): PromptSuggestion | null { return this.held }
  pause(): void { this.held = null }
  dismiss(): void {
    if (this.lastID) this.suppressed = this.lastID
    else this.waitingForClear = true
    this.held = null
  }
  observe(value: PromptSuggestion | null | undefined): void {
    if (!value || value.source !== this.source || value.conversation_id !== this.conversation ||
      !Number.isSafeInteger(value.observed_at) || value.observed_at <= 0 || value.observed_at < this.version) return
    if (value.state !== "none" && value.state !== "available") return
    this.version = value.observed_at
    if (value.state === "none") {
      if (this.source === "generated" && value.id) {
        this.lastID = value.id
        if (this.waitingForClear) this.suppressed = value.id
      }
      this.held = null
      this.waitingForClear = false
      return
    }
    if (value.state === "available" && typeof value.id === "string" && !!value.id && typeof value.text === "string" && !!value.text) {
      this.lastID = value.id
      if (!this.waitingForClear && value.id !== this.suppressed) this.held = value
    }
  }
}


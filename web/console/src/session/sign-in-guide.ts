/*
 * What the sign-in guide reads from a Session's own CLI screen, and when it
 * opens. The daemon decides that an assistant lost its sign-in
 * (`provider_block: sign_in_required`, transcript/sign_in.go); this file only
 * reads the native terminal's text and this browser's memory of the failure.
 *
 * Nothing is imported at run time, so `node --test` loads this file as it is.
 */

/** Assistants whose CLI has a `/login` command the guide can type for the person. */
export function guideTypesLogin(assistant: string | undefined, backend: string | undefined): boolean {
  return (assistant === "claude" || assistant === "antigravity") && (backend === "tmux" || backend === "iterm")
}

/** The command a person runs in a shell when the CLI itself has no `/login`. */
export function shellLoginCommand(assistant: string | undefined): string {
  if (assistant === "codex") return "codex login --device-auth"
  if (assistant === "antigravity") return "agy login"
  return "claude auth login"
}

// Claude Code draws its input box between ─ rules and opens a dialog under a ▔ rule.
const RULE = /^[─━▔-]{8,}$/

/** The cells after the prompt mark that are not blank, with what the colours say about them. */
function cellsAfterMark(styled: string): { c: string; dim: boolean; inverse: boolean }[] {
  let dim = false, inverse = false, marked = false
  const cells: { c: string; dim: boolean; inverse: boolean }[] = []
  for (let i = 0; i < styled.length; i++) {
    if (styled[i] === "\x1b") {
      const sgr = /^\x1b\[([0-9;:]*)m/.exec(styled.slice(i))
      if (sgr) {
        const codes = (sgr[1] || "0").split(/[;:]/)
        for (let k = 0; k < codes.length; k++) {
          const code = codes[k]
          // An extended colour's parameters are not attributes.
          if (code === "38" || code === "48" || code === "58") { k += codes[k + 1] === "5" ? 2 : codes[k + 1] === "2" ? 4 : 0; continue }
          if (code === "" || code === "0") { dim = false; inverse = false }
          else if (code === "2") dim = true
          else if (code === "22") dim = false
          else if (code === "7") inverse = true
          else if (code === "27") inverse = false
        }
        i += sgr[0].length - 1
        continue
      }
      const other = /^\x1b(?:\[[0-9;:?]*[ -\/]*[@-~]|.)/.exec(styled.slice(i))
      i += (other?.[0].length ?? 1) - 1
      continue
    }
    const c = styled[i]
    if (!marked) { if (c === "❯" || c === ">") marked = true; continue }
    if (c.trim() && c !== "│" && c !== "┃") cells.push({ c, dim, inverse })
  }
  return cells
}

/** The index of the CLI's input line: a prompt mark right under a rule. */
function promptLine(lines: readonly string[]): number {
  for (let i = lines.length - 1; i > 0; i--) if (/^[❯>]/.test(lines[i]) && RULE.test(lines[i - 1])) return i
  return -1
}

const plainLine = (line: string) => line.replace(/[│┃]/g, "").replace(/\u00a0/g, " ").trim()
const plainLines = (text: string) => text.split("\n").map(plainLine)

/**
 * Whether the CLI's prompt is on screen and certainly empty, so typing
 * `/login` cannot join a draft the person left there. Claude Code draws its
 * prompt as `❯` between two rules; after a failed turn it shows a dimmed
 * placeholder there. Only positive evidence counts as empty: nothing after the
 * mark, or, in the coloured grid (tmux), only dimmed text with at most the
 * inverted cursor cell before it. A plain grid with text after the mark, a
 * prompt that runs past one line, or a line the colours do not match is a
 * draft, and the person types `/login` themselves.
 */
export function promptIsEmpty(text: string, styled?: string): boolean {
  const lines = plainLines(text)
  const i = promptLine(lines)
  if (i < 0 || !RULE.test(lines[i + 1] ?? "")) return false
  if (!lines[i].slice(1).trim()) return true
  const same = styled?.split("\n")[i]
  if (same === undefined || plainLine(same.replace(/\x1b\[[0-9;:?]*[ -\/]*[@-~]/g, "")) !== lines[i]) return false
  const cells = cellsAfterMark(same)
  const cursor = cells.findIndex(cell => cell.inverse)
  return cells.some(cell => cell.dim && !cell.inverse) && (cursor < 0 || cursor === 0 && cells.filter(cell => cell.inverse).length === 1) && cells.every(cell => cell.dim || cell.inverse)
}

/** Whether the CLI's input line is on screen with something in it that may be the person's draft. */
export function promptHasDraft(text: string, styled?: string): boolean {
  const lines = plainLines(text)
  return promptLine(lines) >= 0 && !promptIsEmpty(text, styled)
}

/**
 * Whether the CLI carries on with the failed turn by itself once signed in.
 * Claude Code 2.1.346 answered the message that had failed as soon as its
 * "Login successful. Press Enter to continue" was answered, so offering to
 * send it again there would send it twice.
 */
export function continuesAfterSignIn(assistant: string | undefined): boolean {
  return assistant === "claude"
}

export type SignInStage = "choose" | "link" | "done" | "other"

const STAGES: [SignInStage, RegExp][] = [
  ["done", /Login successful/],
  ["link", /Paste code here|Use the URL below to sign in|Browser didn't open/i],
  ["choose", /Select login method/i],
]

/**
 * The CLI's sign-in dialog, if any: the stage and the line it starts on. Only
 * what is under the last rule on the screen is the CLI's current drawing
 * (the input box's bottom edge, or the top edge of a dialog); everything
 * above it is history, including an earlier sign-in's "Login successful".
 */
function signInDialog(text: string): { stage: SignInStage; at: number } {
  const lines = text.split("\n")
  const plain = plainLines(text)
  let below = -1
  for (let i = plain.length - 1; i >= 0; i--) if (RULE.test(plain[i])) { below = i; break }
  let found: { stage: SignInStage; at: number } = { stage: "other", at: -1 }
  for (let i = lines.length - 1; i > below && found.at < 0; i--) {
    for (const [stage, sentence] of STAGES) if (sentence.test(lines[i])) { found = { stage, at: i }; break }
  }
  if (found.stage !== "link") return found
  // The link step starts at its first sentence, so the address under it belongs to it.
  for (let i = found.at - 1; i > below; i--) if (STAGES[1][1].test(lines[i])) found = { stage: "link", at: i }
  return found
}

/**
 * Where the CLI's own sign-in dialog is (Claude Code 2.1.345's sentences).
 * Only the dialog the CLI is drawing counts (see signInDialog), so an earlier
 * "Login successful" cannot pass for this sign-in, even on the screen in
 * between steps that has none of these sentences yet.
 */
export function signInStage(text: string): SignInStage {
  return signInDialog(text).stage
}

/** The sign-in address inside the CLI's current link step, or null. */
export function signInAddress(text: string): string | null {
  const dialog = signInDialog(text)
  return dialog.stage === "link" ? signInLink(text.split("\n").slice(dialog.at).join("\n")) : null
}

/** Whether the CLI is asking for the code the sign-in page shows. */
export function asksForCode(text: string): boolean {
  const dialog = signInDialog(text)
  return dialog.stage === "link" && text.split("\n").slice(dialog.at).some(line => /Paste code here/i.test(line))
}

const SIGN_IN_HOSTS = ["claude.ai", "claude.com", "anthropic.com", "openai.com", "chatgpt.com", "google.com"]

function addressCharacter(c: string): boolean {
  return /^[A-Za-z0-9\-._~:/?#[\]@!$&'()*+,;=%]$/.test(c)
}

/**
 * The sign-in address the CLI drew last, its wrapped lines joined: the last
 * https address on the screen, continued by following lines made only of
 * address characters (Codync's `SignInLink.find`, ac4f939b), and only when
 * the address line filled the screen's width, so a word under an address
 * that ended early is not joined to it. Only an address
 * on a provider's own sign-in host is offered, so a screen cannot turn the
 * guide's button into a link somewhere else.
 */
export function signInLink(text: string): string | null {
  const lines = text.split("\n")
  let at = -1
  for (let i = lines.length - 1; i >= 0; i--) if (lines[i].includes("https://")) { at = i; break }
  if (at < 0) return null
  const line = lines[at]
  const rest = line.slice(line.indexOf("https://")).replace(/\s+$/, "")
  let link = ""
  for (const c of rest) { if (!addressCharacter(c)) break; link += c }
  const width = Math.max(...lines.map(l => l.replace(/\s+$/, "").length))
  if (link.length === rest.length && line.replace(/\s+$/, "").length >= width) {
    for (const next of lines.slice(at + 1)) {
      const piece = next.trim()
      if (!piece || ![...piece].every(addressCharacter)) break
      link += piece
      if (next.replace(/\s+$/, "").length < line.replace(/\s+$/, "").length) break
    }
  }
  let host = ""
  try { host = new URL(link).hostname } catch { return null }
  return SIGN_IN_HOSTS.some(domain => host === domain || host.endsWith("." + domain)) ? link : null
}

/** One sign-in failure of one Session execution, remembered by this browser. */
export interface Episode { shown: boolean; typed: boolean; signedIn: boolean; resent?: boolean }

export interface EpisodeStore { read(): string | null; write(value: string): void }

/**
 * "Shown once per failure": a failure is the stretch during which a Session's
 * row carries the block. The guide opens by itself at its start, never again
 * during it, and the record is forgotten as soon as the row no longer carries
 * the block, so a later failure opens the guide again. `typed` keeps `/login`
 * from being typed by itself twice into the same failure, and `resent` keeps
 * the last message from being sent again twice, across reloads.
 */
export class SignInEpisodes {
  private items: Record<string, Episode> = {}
  private store: EpisodeStore | null
  constructor(store: EpisodeStore | null) {
    this.store = store
    // refusal-ok: an unreadable memory only means the guide may open once more; nothing is refused.
    try { this.items = JSON.parse(store?.read() ?? "{}") ?? {} } catch { this.items = {} }
  }

  static key(id: string, generation: string | number | undefined): string {
    return `${id}:${generation ?? ""}`
  }

  get(key: string): Episode | null {
    return this.items[key] ?? null
  }

  /** The row says the failure is still current; true when the guide should open by itself. */
  begin(key: string): boolean {
    if (this.items[key]) return false
    this.items[key] = { shown: true, typed: false, signedIn: false }
    this.save()
    return true
  }

  mark(key: string, change: Partial<Episode>): void {
    const item = this.items[key]
    if (!item) return
    this.items[key] = { ...item, ...change }
    this.save()
  }

  /** The row no longer carries the block: this failure is over. */
  end(key: string): void {
    if (!this.items[key]) return
    delete this.items[key]
    this.save()
  }

  private save(): void {
    try { this.store?.write(JSON.stringify(this.items)) } catch { /* a private window keeps it for this page only */ }
  }
}

/** The person's newest message, for sending it again after signing in. */
export function lastUserText(entries: readonly { role: string; text: string }[] | undefined): string {
  for (let i = (entries?.length ?? 0) - 1; i >= 0; i--) {
    const entry = entries![i]
    if (entry.role === "user" && entry.text.trim()) return entry.text
  }
  return ""
}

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

const RULE = /^[─━-]{8,}$/

// What Claude Code 2.1.346 draws dimmed in an empty prompt after a failed turn.
const PLACEHOLDERS = ["Once fixed, resend your message"]

/** The characters typed after the prompt mark: not dimmed (a placeholder) and not the inverted cursor cell. */
function typedAfterMark(styled: string): string {
  let dim = false, inverse = false, marked = false, typed = ""
  for (let i = 0; i < styled.length; i++) {
    if (styled[i] === "\x1b") {
      const sgr = /^\x1b\[([0-9;:]*)m/.exec(styled.slice(i))
      if (sgr) {
        for (const code of (sgr[1] || "0").split(/[;:]/)) {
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
    if (!dim && !inverse && c.trim() && c !== "│" && c !== "┃") typed += c
  }
  return typed
}

/**
 * Whether the CLI's prompt is on screen and empty, so typing `/login` cannot
 * join a draft the person left there. Claude Code draws its prompt as `❯`
 * between two rules; after a failed turn it shows a dimmed placeholder there,
 * which is not a draft. With the coloured grid (tmux), only undimmed text
 * after the mark is a draft; without it, only the known placeholder is empty.
 */
export function promptIsEmpty(text: string, styled?: string): boolean {
  const lines = text.split("\n").map(line => line.replace(/[│┃]/g, "").trim())
  const coloured = styled?.split("\n")
  for (let i = lines.length - 1; i > 0; i--) {
    const line = lines[i]
    if (!/^[❯>]/.test(line) || !RULE.test(lines[i - 1])) continue
    const rest = line.slice(1).trim()
    if (!rest || PLACEHOLDERS.includes(rest)) return true
    const same = coloured?.[i]
    if (same === undefined || same.replace(/\x1b\[[0-9;:?]*[ -\/]*[@-~]/g, "").replace(/[│┃]/g, "").trim() !== line) return false
    return typedAfterMark(same) === ""
  }
  return false
}

export type SignInStage = "choose" | "link" | "done" | "other"

/** Where the CLI's own sign-in screen is (Claude Code 2.1.345's sentences). */
export function signInStage(text: string): SignInStage {
  if (/Login successful/.test(text)) return "done"
  if (/Paste code here|Use the URL below to sign in|Browser didn't open/i.test(text) || signInLink(text)) return "link"
  if (/Select login method/i.test(text)) return "choose"
  return "other"
}

const SIGN_IN_HOSTS = ["claude.ai", "claude.com", "anthropic.com", "openai.com", "chatgpt.com", "google.com"]

function addressCharacter(c: string): boolean {
  return /^[A-Za-z0-9\-._~:/?#[\]@!$&'()*+,;=%]$/.test(c)
}

/**
 * The sign-in address the CLI drew last, its wrapped lines joined: the last
 * https address on the screen, continued by following lines made only of
 * address characters (Codync's `SignInLink.find`, ac4f939b). Only an address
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
  if (link.length === rest.length) {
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
export interface Episode { shown: boolean; typed: boolean; signedIn: boolean }

export interface EpisodeStore { read(): string | null; write(value: string): void }

/**
 * "Shown once per failure": a failure is the stretch during which a Session's
 * row carries the block. The guide opens by itself at its start, never again
 * during it, and the record is forgotten as soon as the row no longer carries
 * the block, so a later failure opens the guide again. `typed` keeps `/login`
 * from being typed twice into the same failure.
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

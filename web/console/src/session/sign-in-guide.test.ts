import { test } from "node:test"
import assert from "node:assert/strict"
import { SignInEpisodes, asksForCode, continuesAfterSignIn, guideTypesLogin, promptHasDraft, lastUserText, promptIsEmpty, shellLoginCommand, signInAddress, signInLink, signInStage } from "./sign-in-guide.ts"

const RULE = "─".repeat(40)
const screen = (prompt: string) => ["⏺ Please run /login · API Error: 401 OAuth access token is invalid.", "", RULE, prompt, RULE, "  ? for shortcuts"].join("\n")

test("/login is typed only into an empty prompt", () => {
  assert.equal(promptIsEmpty(screen("❯ ")), true)
  assert.equal(promptIsEmpty(screen("❯")), true)
  assert.equal(promptIsEmpty(screen("❯ a draft the person left")), false)
  // No prompt on screen: a menu, the sign-in screen itself, or a CLI still starting.
  assert.equal(promptIsEmpty("Select login method:\n ❯ 1. Claude account with subscription"), false)
  assert.equal(promptIsEmpty(""), false)
})

test("the placeholder Claude Code dims after a failed turn is not a draft", () => {
  // Captured from Claude Code 2.1.346 with tmux capture-pane -e: the cursor
  // cell inverted, the rest of the placeholder dimmed.
  const placeholder = screen("❯ Once fixed, resend your message")
  const styledPlaceholder = placeholder.replace("❯ Once fixed, resend your message", "\x1b[39m❯\xa0\x1b[7mO\x1b[0;2mnce fixed, resend your message\x1b[0m")
  assert.equal(promptIsEmpty(placeholder, styledPlaceholder), true)
  assert.equal(promptIsEmpty(placeholder), false, "without colours, the same words could be a draft")
  assert.equal(promptIsEmpty(placeholder, placeholder.replace("❯ Once", "❯ \x1b[39mOnce")), false, "the same words typed plainly are a draft")
  const other = screen("❯ Try \"fix lint errors\"")
  assert.equal(promptIsEmpty(other, other.replace("❯ Try", "❯ \x1b[7mT\x1b[0;2mry").replace('errors"', 'errors"\x1b[0m')), true, "any dimmed placeholder")
  assert.equal(promptIsEmpty(other), false, "an unknown placeholder without colours is treated as a draft")
  const draft = screen("❯ abc")
  assert.equal(promptIsEmpty(draft, draft.replace("❯ abc", "❯ abc\x1b[7m \x1b[0m")), false, "typed text with the cursor after it is a draft")
  const one = screen("❯ a")
  assert.equal(promptIsEmpty(one, one.replace("❯ a", "❯ \x1b[7ma\x1b[0m")), false, "a one-letter draft under the cursor is a draft")
  const coloured = screen("❯ Once fixed")
  assert.equal(promptIsEmpty(coloured, coloured.replace("❯ Once fixed", "❯ \x1b[38;2;2;2;2mOnce fixed\x1b[0m")), false, "an extended colour's 2 is not dim")
  const twoLines = ["⏺ Not logged in · Please run /login", RULE, "❯ ", "  the rest of a draft", RULE].join("\n")
  assert.equal(promptIsEmpty(twoLines), false, "a draft on the line under the mark")
})

test("the sign-in address is joined across wrapped lines and kept to sign-in hosts", () => {
  const wrapped = [
    "Browser didn't open? Use the URL below to sign in:",
    "",
    "https://claude.ai/oauth/authorize?code=true&client_id=00000000-0000",
    "-4000-8000-000000000000&response_type=code&state=abc",
    "",
    "Paste code here if prompted >",
  ].join("\n")
  assert.equal(signInLink(wrapped), "https://claude.ai/oauth/authorize?code=true&client_id=00000000-0000-4000-8000-000000000000&response_type=code&state=abc")
  assert.equal(signInStage(wrapped), "link")
  assert.equal(signInLink("Open https://auth.openai.com/codex/device and enter ABCD-1234"), "https://auth.openai.com/codex/device")
  assert.equal(signInLink("See https://evil.example/claude.ai for details"), null)
  assert.equal(signInLink("https://claude.ai.evil.example/oauth"), null)
  assert.equal(signInLink("nothing here"), null)
})

test("only the sign-in dialog the CLI is drawing counts, never an old one above the prompt", () => {
  const old = ["  ⎿  Login successful", "⏺ Please run /login · API Error: 401 OAuth access token is invalid.", RULE, "❯ ", RULE].join("\n")
  assert.equal(signInStage(old), "other", "an old success above the input line is history")
  assert.equal(promptIsEmpty(old), true)
  // Claude Code 2.1.346's real link step, under the line that typed /login.
  const real = ["❯ /login", RULE, "  Login", "  Browser didn't open? Use the URL below to sign in (c to copy)",
    "https://claude.ai/oauth/authorize?code=true&state=abc", "  Paste code here if prompted", "  >", "  esc to cancel"].join("\n")
  assert.equal(signInStage(real), "link")
  assert.equal(signInAddress(real), "https://claude.ai/oauth/authorize?code=true&state=abc", "an address that did not fill the width is not joined to the next line")
  assert.equal(asksForCode(real), true)
  const choose = real.replace(/  Browser[^]*/, "  Select login method:\n  ❯ 1. Claude account with subscription")
  assert.equal(asksForCode(choose), false, "no code before the CLI asks for one")
  const docs = ["See https://docs.anthropic.com/help", RULE, "❯ ", RULE].join("\n")
  assert.equal(signInStage(docs), "other", "a provider address in a reply is not a sign-in screen")
  assert.equal(signInAddress(docs), null)
  assert.equal(signInLink(["https://claude.ai/oauth/x", "Enter", RULE].join("\n")), "https://claude.ai/oauth/x", "a short word under an address ends it")
})

test("the CLI's own sign-in screens are recognised", () => {
  assert.equal(signInStage("Select login method:\n❯ 1. Claude account with subscription"), "choose")
  assert.equal(signInStage("Login successful. Press Enter to continue"), "done")
  assert.equal(signInStage(screen("❯ ")), "other")
})

test("the guide types /login only where the CLI has it", () => {
  assert.equal(guideTypesLogin("claude", "tmux"), true)
  assert.equal(guideTypesLogin("antigravity", "iterm"), true)
  assert.equal(guideTypesLogin("codex", "tmux"), false)
  assert.equal(guideTypesLogin("claude", "claude_remote"), false)
  assert.equal(shellLoginCommand("codex"), "codex login --device-auth")
})

test("a failure opens the guide once and a later failure opens it again", () => {
  let saved = ""
  const store = { read: () => saved || null, write: (v: string) => { saved = v } }
  const episodes = new SignInEpisodes(store)
  const key = SignInEpisodes.key("%3", 2)
  assert.equal(episodes.begin(key), true)
  assert.equal(episodes.begin(key), false, "closed by the person, it does not reopen during the same failure")
  episodes.mark(key, { typed: true })
  assert.equal(new SignInEpisodes(store).get(key)?.typed, true, "a reload keeps /login from being typed twice")
  assert.equal(new SignInEpisodes(store).begin(key), false, "a reload does not reopen it either")
  episodes.mark(key, { resent: true })
  assert.equal(new SignInEpisodes(store).get(key)?.resent, true, "a reload keeps the message from being sent again")
  episodes.end(key)
  assert.equal(episodes.begin(key), true, "the row recovered, so the next failure is a new one")
})

test("a store that cannot be read or written does not stop the guide", () => {
  const episodes = new SignInEpisodes({ read: () => "{not json", write: () => { throw new Error("quota") } })
  assert.equal(episodes.begin("a:1"), true)
  assert.equal(episodes.begin("a:1"), false)
})

test("the message to send again is the person's newest one", () => {
  assert.equal(lastUserText([{ role: "user", text: "first" }, { role: "assistant", text: "Please run /login" }, { role: "user", text: "second" }, { role: "assistant", text: "Please run /login" }]), "second")
  assert.equal(lastUserText([{ role: "assistant", text: "hi" }]), "")
  assert.equal(lastUserText(undefined), "")
})

test("a screen without an input line is not called a draft", () => {
  // Claude Code 2.1.346 between choosing a method and drawing the address.
  const opening = ["❯ hello", "  ⎿  Not logged in · Please run /login", "", "❯ /login", RULE, "  Login", "", "  · Opening browser to sign in…"].join("\n")
  assert.equal(signInStage(opening), "other")
  assert.equal(promptHasDraft(opening), false)
  // Seen live: history from an earlier sign-in above the current dialog.
  const history = ["❯ /login", "  ⎿  Login successful", "", "❯ hello", "  ⎿  Not logged in · Please run /login", "", "❯ /login", "▔".repeat(40), "  Login", "", "  · Opening browser to sign in…"].join("\n")
  assert.equal(signInStage(history), "other", "an earlier success above the dialog is history")
  assert.equal(promptHasDraft(screen("❯ an unfinished thought")), true)
  assert.equal(promptHasDraft(screen("❯ ")), false)
})

test("Claude Code answers the failed message itself after signing in, so it is not offered again", () => {
  assert.equal(continuesAfterSignIn("claude"), true)
  assert.equal(continuesAfterSignIn("antigravity"), false)
  assert.equal(continuesAfterSignIn("codex"), false)
})

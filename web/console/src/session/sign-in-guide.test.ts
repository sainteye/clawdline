import { test } from "node:test"
import assert from "node:assert/strict"
import { SignInEpisodes, guideTypesLogin, lastUserText, promptIsEmpty, shellLoginCommand, signInLink, signInStage } from "./sign-in-guide.ts"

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
  assert.equal(promptIsEmpty(placeholder), true, "without colours the known placeholder is still empty")
  const other = screen("❯ Try \"fix lint errors\"")
  assert.equal(promptIsEmpty(other, other.replace("❯ Try", "❯ \x1b[7mT\x1b[0;2mry").replace('errors"', 'errors"\x1b[0m')), true, "any dimmed placeholder")
  assert.equal(promptIsEmpty(other), false, "an unknown placeholder without colours is treated as a draft")
  const draft = screen("❯ abc")
  assert.equal(promptIsEmpty(draft, draft.replace("❯ abc", "❯ abc\x1b[7m \x1b[0m")), false, "typed text with the cursor after it is a draft")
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

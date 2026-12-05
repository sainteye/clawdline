import assert from "node:assert/strict"
import test from "node:test"
import type { AssistantSkill, SessionRow } from "@clawdline/contract"
import {
  EMPTY_SKILL_PICKER,
  applySkillMatches,
  composerPlaceholder,
  composerSendDisabled,
  hideSkillPicker,
  moveSkillSelection,
  planComposerKeyDown,
  planComposerSubmit,
} from "./composer-state.ts"

const sampleSkills: AssistantSkill[] = [
  { name: "commit", description: "Commit staged changes", source: "project" },
  { name: "review", description: "Review the diff", source: "project" },
  { name: "compact", description: "Compact context", source: "built-in" as AssistantSkill["source"] },
]

function makeRow(overrides: Partial<SessionRow> = {}): SessionRow {
  return {
    id: "%1",
    assistant: "claude",
    backend: "tmux",
    cwd: "/repo",
    sessionId: "conv-1",
    state: "idle",
    source: { freshness: "current", observed_at: 1000, max_age_seconds: 60, provenance: "live" },
    ...overrides,
  } as SessionRow
}

test("skill picker state machine clamps selection, moves within bounds, and resets on hide", () => {
  const opened = applySkillMatches(EMPTY_SKILL_PICKER, sampleSkills)
  assert.equal(opened.shown, true)
  assert.equal(opened.selected, 0)

  const down = moveSkillSelection(opened, 2)
  assert.equal(down?.selected, 2)
  const clampedHigh = moveSkillSelection(down!, 5)
  assert.equal(clampedHigh?.selected, 2)
  const clampedLow = moveSkillSelection(down!, -10)
  assert.equal(clampedLow?.selected, 0)

  // Shrinking matches clamps previous selected index.
  const narrowed = applySkillMatches(down!, [sampleSkills[0]!])
  assert.equal(narrowed.selected, 0)
  assert.equal(narrowed.shown, true)

  // Empty matches closes picker; hiding an already empty picker preserves identity.
  const closed = applySkillMatches(narrowed, [])
  assert.equal(closed, EMPTY_SKILL_PICKER)
  assert.equal(hideSkillPicker(EMPTY_SKILL_PICKER), EMPTY_SKILL_PICKER)
  assert.equal(moveSkillSelection(EMPTY_SKILL_PICKER, 1), null)
})

test("planComposerSubmit routes resume, skill acceptance, stale tools, slash drafts, queues, quit commands, and sends in priority order", () => {
  const base = {
    composing: false,
    inFlight: false,
    shotsBusy: false,
    rawText: "hello",
    pictures: [] as string[],
    allowPictures: true,
    on: true,
    protocolOwned: false,
    queueInBrowser: false,
    skillOpen: false,
    toolAttachment: null,
    toolIdentity: "machine:sess",
    row: makeRow(),
  }

  // Busy / IME guards return noop.
  assert.deepEqual(planComposerSubmit({ ...base, composing: true }), { kind: "noop" })
  assert.deepEqual(planComposerSubmit({ ...base, inFlight: true }), { kind: "noop" })
  assert.deepEqual(planComposerSubmit({ ...base, shotsBusy: true }), { kind: "noop" })

  // Resume command takes priority over skill acceptance.
  assert.deepEqual(planComposerSubmit({ ...base, rawText: "/resume auth", skillOpen: true }), {
    kind: "resume",
    assistant: "claude",
    query: "auth",
  })

  // Open skill menu accepts highlighted skill.
  assert.deepEqual(planComposerSubmit({ ...base, rawText: "/com", skillOpen: true }), { kind: "accept_skill" })

  // Stale tool attachment is rejected.
  assert.deepEqual(
    planComposerSubmit({
      ...base,
      toolAttachment: { id: "t1", title: "Audit", prompt: "check", target: "other:sess", revision: "r1", mode: "prompt" },
    }),
    { kind: "reject_stale_tool" },
  )

  // Antigravity with stale state returns noop before slash-draft check.
  assert.deepEqual(
    planComposerSubmit({ ...base, rawText: "/compact", row: makeRow({ assistant: "antigravity" }) }),
    { kind: "noop" },
  )

  // Antigravity slash draft refused when state is current and not protocol-owned.
  assert.deepEqual(
    planComposerSubmit({
      ...base,
      rawText: "/compact",
      row: makeRow({
        assistant: "antigravity",
        identity: "launch_hook",
        execution_generation: "gen-1",
        source: { freshness: "current", observed_at: Math.floor(Date.now() / 1000) } as SessionRow["source"],
      }),
    }),
    { kind: "reject_slash_draft", catalog: "antigravity" },
  )

  // Grok slash draft uses grok catalog.
  assert.deepEqual(
    planComposerSubmit({ ...base, rawText: "/help", row: makeRow({ assistant: "grok" }) }),
    { kind: "reject_slash_draft", catalog: "grok" },
  )

  // Browser queue path when running turn queues in browser.
  assert.deepEqual(planComposerSubmit({ ...base, queueInBrowser: true }), {
    kind: "queue_in_browser",
    text: "hello",
    pictures: [],
    conversation: "conv-1",
  })

  // Quit command per assistant closes session when no pictures are attached.
  assert.deepEqual(planComposerSubmit({ ...base, rawText: "/exit" }), { kind: "close_session" })
  assert.deepEqual(planComposerSubmit({ ...base, rawText: "/quit", row: makeRow({ assistant: "codex" }) }), {
    kind: "close_session",
  })
  // `/quit` on Claude is NOT a close command; it sends and follows menu/native terminal.
  assert.deepEqual(planComposerSubmit({ ...base, rawText: "/quit" }), {
    kind: "send_local",
    text: "/quit",
    pictures: [],
    conversation: "conv-1",
    followMenu: true,
    openNativeTerminal: true,
  })

  // Remote destination routes to send_remote and respects allowPictures.
  assert.deepEqual(
    planComposerSubmit({
      ...base,
      row: null,
      remote: { machineID: "m1", assistant: "claude", canSend: true, allowPictures: false },
      pictures: ["data:image/png;base64,AA=="],
      allowPictures: false,
    }),
    { kind: "noop" },
  )
  assert.deepEqual(
    planComposerSubmit({
      ...base,
      row: null,
      remote: { machineID: "m1", assistant: "claude", canSend: true, allowPictures: true },
    }),
    { kind: "send_remote", text: "hello", pictures: [] },
  )
})

test("planComposerKeyDown handles IME, skill navigation, prompt suggestion, escape, and Enter on touch vs hardware keyboard", () => {
  const keyBase = {
    shiftKey: false,
    altKey: false,
    ctrlKey: false,
    metaKey: false,
    composing: false,
    isComposing: false,
    keyCode: 13,
    skillShown: false,
    hasGhost: false,
    hasResumeQuery: false,
    hasKeyboard: true,
  }

  // IME active (composing ref, native isComposing, or keyCode 229) ignores Enter.
  assert.deepEqual(planComposerKeyDown({ ...keyBase, key: "Enter", composing: true }), {
    modifiedSpace: false,
    action: "ignore",
  })
  assert.deepEqual(planComposerKeyDown({ ...keyBase, key: "Enter", isComposing: true }), {
    modifiedSpace: false,
    action: "ignore",
  })
  assert.deepEqual(planComposerKeyDown({ ...keyBase, key: "Enter", keyCode: 229 }), {
    modifiedSpace: false,
    action: "ignore",
  })
  assert.deepEqual(planComposerKeyDown({ ...keyBase, key: " ", shiftKey: true, hasGhost: true }), {
    modifiedSpace: true,
    action: "none",
  })

  // Skill menu navigation and dismissal.
  assert.equal(planComposerKeyDown({ ...keyBase, key: "ArrowDown", skillShown: true }).action, "move_skill_down")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "ArrowDown", skillShown: false }).action, "none")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "ArrowUp", skillShown: true }).action, "move_skill_up")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "Escape", skillShown: true }).action, "hide_skills")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "Escape", hasGhost: true, skillShown: true }).action, "dismiss_ghost")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "Escape", hasGhost: false, skillShown: false }).action, "none")

  // Unmodified Space accepts ghost; Tab accepts skill or ghost.
  assert.equal(planComposerKeyDown({ ...keyBase, key: " ", hasGhost: true }).action, "accept_suggestion")
  assert.equal(planComposerKeyDown({ ...keyBase, key: " ", hasGhost: false }).action, "none")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "Tab", skillShown: true }).action, "accept_skill_or_suggestion")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "Tab", hasGhost: true }).action, "accept_skill_or_suggestion")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "Tab", shiftKey: true, skillShown: true }).action, "none")

  // Enter submits on hardware keyboard, inserts newline on touch keyboard unless skill menu or resume is active.
  assert.equal(planComposerKeyDown({ ...keyBase, key: "Enter", hasKeyboard: true }).action, "accept_skill_or_submit")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "Enter", hasKeyboard: false }).action, "none")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "Enter", hasKeyboard: false, skillShown: true }).action, "accept_skill_or_submit")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "Enter", hasKeyboard: false, hasResumeQuery: true }).action, "submit_resume")
  assert.equal(planComposerKeyDown({ ...keyBase, key: "Enter", shiftKey: true }).action, "none")
})

test("composerPlaceholder and composerSendDisabled reflect assistant and busy states", () => {
  assert.equal(
    composerPlaceholder({
      assistant: "codex",
      basePlaceholder: "Message Claude Code…",
      grokPlaceholder: "Ask Grok…",
      antigravityPlaceholder: "Ask Antigravity…",
      assistantName: "Codex",
    }),
    "Message Codex…",
  )
  assert.equal(
    composerPlaceholder({
      assistant: "grok",
      basePlaceholder: "Message Claude Code…",
      grokPlaceholder: "Ask Grok…",
      antigravityPlaceholder: "Ask Antigravity…",
      assistantName: "Grok",
    }),
    "Ask Grok…",
  )
  assert.equal(composerSendDisabled({ on: true, sending: false, shotsBusy: false, voiceBusy: false, text: "  ", shotsCount: 0 }), true)
  assert.equal(composerSendDisabled({ on: true, sending: false, shotsBusy: false, voiceBusy: false, text: "  ", shotsCount: 1 }), false)
  assert.equal(composerSendDisabled({ on: true, sending: true, shotsBusy: false, voiceBusy: false, text: "hi", shotsCount: 0 }), true)
})

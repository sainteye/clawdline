import test from "node:test"
import assert from "node:assert/strict"
import { CALL_WORK_TOOLS, COPILOT_TOOLS, immediateVoiceAction, immediateVoiceRead } from "./copilot-tools.ts"

// The lists below were read from the hand-synced name sets that classified
// the tools before the route table replaced them (2026-11-30). A change to a
// tool's route is a decision about what a managed call may do without the
// work list, so it shows up here as a changed expectation, not silently.
const READS = ['list_session_boards', 'get_session_board', 'get_session_github_changes', 'get_status_briefing', 'list_sessions', 'get_sessions_summary', 'get_session_recap', 'get_session_summary', 'get_session_activity', 'explain_session_reply', 'get_session_screen', 'get_session_updates', 'get_session_notes', 'list_snippets', 'clawdline_help', 'get_devstack_links', 'get_call_status', 'list_machines', 'list_projects']
const ACTIONS = ['open_session', 'answer_session_question', 'open_snippets', 'end_call', 'send_message_to_session']
const CALL_WORK = ['prepare_session_board', 'confirm_session_board', 'list_session_boards', 'get_session_board', 'get_session_github_changes', 'get_status_briefing', 'list_sessions', 'get_sessions_summary', 'get_session_recap', 'get_session_summary', 'get_session_activity', 'explain_session_reply', 'get_session_screen', 'open_session', 'answer_session_question', 'get_session_updates', 'get_session_notes', 'list_snippets', 'open_snippets', 'clawdline_help', 'get_devstack_links', 'get_call_status', 'end_call', 'list_machines', 'list_projects', 'send_message_to_session', 'get_voice_work', 'queue_voice_work', 'retry_voice_work']
const NOT_TOOLS = ['get_voice_work', 'queue_voice_work', 'retry_voice_work', 'nonexistent_tool', 'toString', 'constructor', '__proto__', '']

const names = () => [...COPILOT_TOOLS.map((tool) => tool.name as string), ...NOT_TOOLS]

test("a managed call answers the same tools immediately as reads", () => {
  assert.deepEqual(names().filter((name) => immediateVoiceRead(name, {})), READS)
})

test("opening a Dev Stack tab is not an immediate read, but listing its links is", () => {
  assert.equal(immediateVoiceRead('get_devstack_links', { open: true }), false)
  assert.equal(immediateVoiceRead('get_devstack_links', { open: false }), true)
  assert.equal(immediateVoiceRead('get_devstack_links', {}), true)
})

test("a managed call runs the same tools immediately as actions", () => {
  assert.deepEqual(names().filter((name) => immediateVoiceAction(name)), ACTIONS)
})

test("a managed call is offered the same tools in the same order", () => {
  assert.deepEqual(CALL_WORK_TOOLS.map((tool) => tool.name), CALL_WORK)
  for (const tool of CALL_WORK_TOOLS) {
    const definition = COPILOT_TOOLS.find((candidate) => candidate.name === tool.name)
    if (definition) assert.equal(tool, definition, `${tool.name} is offered as its own definition`)
  }
})

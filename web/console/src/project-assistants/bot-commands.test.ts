import type * as W from "@clawdline/contract"
import { test } from "node:test"
import assert from "node:assert/strict"
import { BOT_COMMANDS_BEAT_MS, commandEnding, commandsBeat, readCommand, shownCommands } from "./bot-commands.ts"
import { openShell, stepShell } from "../session/background.ts"
import { words } from "./words.ts"
import type { SourceClient } from "./client.ts"

const key = { machine_id: "one", bot_id: "bot-one" }
const command = (extra: Partial<W.ProjectAssistantBackgroundCommand>): W.ProjectAssistantBackgroundCommand =>
  ({ id: "b2yfp7ejc", at: 100, started_at: 40, command: "clawdline dev install --rev 107b44177", ended: false, ...extra })

test("an ended Bot command says how it ended, in both languages", () => {
  for (const [locale, exited, failed, stopped] of [["en", "Exited with code 0", "Exited with code 3", "Stopped"], ["zh-TW", "已結束，代碼 0", "已結束，代碼 3", "已停止"]]) {
    const w = words(locale)
    assert.equal(commandEnding(command({ ended: true }), w), exited)
    assert.equal(commandEnding(command({ ended: true, exit_code: 3 }), w), failed)
    assert.equal(commandEnding(command({ ended: true, stopped: true }), w), stopped)
  }
})

test("the Shell panel opened on a Bot command shows its output, then its exit status", async () => {
  const w = words("en")
  let reply: W.ProjectAssistantBackgroundCommandsResponse = { contract_version: "v1", commands: [],
    output: { command: command({}), text: "heavy: waiting for a build slot\n", signature: "a", ended: false } }
  const source = { commandOutput: async () => reply } as unknown as SourceClient
  let view = openShell({ id: "b2yfp7ejc", at: 100 })
  let step = stepShell(view, { kind: "answer", reply: await readCommand(source, key, "b2yfp7ejc", w, new AbortController().signal) })
  view = step.view
  assert.equal(step.poll, true)
  assert.equal(view.meta.command, "clawdline dev install --rev 107b44177")
  assert.equal(view.text, "heavy: waiting for a build slot\n")
  reply = { ...reply, output: { command: command({ ended: true, exit_code: 2 }), text: "failed\n", signature: "b", ended: true } }
  step = stepShell(view, { kind: "answer", reply: await readCommand(source, key, "b2yfp7ejc", w, new AbortController().signal) })
  assert.deepEqual([step.poll, step.view.ended, step.view.endedWord], [false, true, "Exited with code 2"])
})

test("a command the Bot no longer lists is the ordinary end of watching it", async () => {
  const gone = { commandOutput: async () => { throw { contract_version: "v1", error: { code: "pa_not_found" } } } } as unknown as SourceClient
  await assert.rejects(readCommand(gone, key, "b2yfp7ejc", words("en"), new AbortController().signal), (e: { code?: string }) => e.code === "not_found")
})

test("a Bot's chat lists only running commands, and keeps reading while one runs after its turn", () => {
  const listed = [command({ id: "b1" }), command({ id: "b2", ended: true }), command({ id: "b3", ended: true, stopped: true })]
  assert.deepEqual(shownCommands(listed).map(c => c.id), ["b1"])
  assert.deepEqual(shownCommands([command({ ended: true, exit_code: 0 })]), [])
  assert.equal(commandsBeat(false, true), BOT_COMMANDS_BEAT_MS)
  assert.equal(commandsBeat(true, false), BOT_COMMANDS_BEAT_MS)
  assert.equal(commandsBeat(false, false), 0)
})

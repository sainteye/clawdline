import { describe, it } from "node:test"
import assert from "node:assert/strict"
import {
  featureRootChip,
  owedBadgeHTML,
  projectSessionWorkState,
  rootAssignmentOf,
  selfReportedPeerWaitCopy,
  sessionReceiptCopy,
  sessionStatusGlyphHTML,
  sessionWorkStateHTML,
  taskLive,
  taskOfChild,
  taskShaping,
  taskWord,
  tasksOfRoot,
} from "./session-derive.ts"

const COPY = {
  sessionWorkSelfStated: "self-stated",
  sessionWorkOwed: "owed",
  sessionWorkAwaitingMore: "+{n}",
  sessionWorkAwaitingAcceptance: "awaiting acceptance",
  sessionWorkComplete: "work complete",
  sessionWorkReported: "turn reported",
  sessionWorkMilestone: "milestone",
  sessionWorkAcceptanceUnknown: "acceptance unknown",
  sessionWorkReady: "ready",
  sessionWorkHolding: "holding",
  sessionWorkUnknown: "unknown",
  sessionTurnEndedUnreported: "turn ended",
  sessionWorkIdleUnreported: "idle unreported",
  webTaskRoot: "Root",
  webTaskTasks: "Tasks",
  webTaskRunning: "running",
  webTaskDone: "done",
  webTaskFailed: "failed",
}

describe("session-derive (explicit parameters, zero global S)", () => {
  it("computes taskLive, taskShaping, taskOfChild, tasksOfRoot, and taskWord explicitly", () => {
    const liveTask = {
      id: "t-live",
      state: "briefed",
      title: "Live child",
      created: 100,
      child: { terminalId: "%child" },
      root: { terminalId: "%root" },
    }
    const oldFinished = {
      id: "t-old",
      state: "success",
      finishedAt: 50,
      created: 50,
      child: { terminalId: "%child" },
      root: { terminalId: "%root" },
    }
    const lingeringDone = {
      id: "t-linger",
      state: "success",
      finishedAt: 90,
      created: 90,
      child: { terminalId: "%linger" },
      root: { terminalId: "%root" },
    }
    const goneDone = {
      id: "t-gone",
      state: "cancelled",
      finishedAt: 80,
      created: 80,
      child: { terminalId: "%gone" },
      root: { terminalId: "%root" },
    }
    const sessions = [{ id: "%root" }, { id: "%child" }, { id: "%linger" }]
    const tasks = [oldFinished, liveTask, lingeringDone, goneDone]

    assert.equal(taskLive(liveTask), true)
    assert.equal(taskLive(oldFinished), false)
    assert.equal(taskShaping(liveTask, []), true)
    assert.equal(taskShaping(lingeringDone, sessions), true)
    assert.equal(taskShaping(goneDone, sessions), false)
    assert.equal(taskOfChild("%child", tasks), liveTask)
    assert.equal(taskOfChild("%missing", tasks), null)
    assert.deepEqual(
      tasksOfRoot("%root", tasks, sessions).map((t) => t.id),
      ["t-old", "t-live", "t-linger"],
    )
    assert.equal(taskWord(liveTask, COPY), "running")
    assert.equal(taskWord(lingeringDone, COPY), "done")
    assert.equal(taskWord(goneDone, COPY), "failed")
  })

  it("enforces fail-closed safety precedence on projectSessionWorkState", () => {
    assert.deepEqual(
      projectSessionWorkState({ state: "working", work_state: "ready" }, [], []),
      { state: "working", failedClosed: false },
    )
    assert.deepEqual(
      projectSessionWorkState({ provider_block: "model_capacity", state: "idle" }, [], []),
      { state: "waiting_you", failedClosed: false },
    )
    assert.deepEqual(
      projectSessionWorkState({ state: "idle", work_state: "holding", work_provenance: "broker" }, [], []),
      { state: "unknown", failedClosed: true },
    )
    assert.deepEqual(
      projectSessionWorkState({ id: "%root", state: "idle", work_state: "waiting_session" }, [], []),
      { state: "unknown", failedClosed: true },
    )
    const activeChild = { id: "t1", state: "briefed", root: { terminalId: "%root" } }
    assert.deepEqual(
      projectSessionWorkState({ id: "%root", state: "idle", work_state: "waiting_session" }, [activeChild], []),
      { state: "waiting_session", failedClosed: false },
    )
    assert.deepEqual(
      projectSessionWorkState(
        {
          state: "idle",
          work_state: "work_complete",
          disposition: { scope: "session", evidence: "broker_verified_target_landing" },
        },
        [],
        [],
      ),
      { state: "work_complete", failedClosed: false },
    )
    assert.deepEqual(
      projectSessionWorkState({ state: "idle", work_state: "work_complete", disposition: {} }, [], []),
      { state: "unknown", failedClosed: true },
    )
  })

  it("builds featureRootChip, selfReportedPeerWaitCopy, receipt copy, and work state HTML", () => {
    const rootSession = {
      id: "%root",
      root_assignment: { ownership: "independent_root", id: "ra-1", label: "Refactor", state: "briefed" },
    }
    assert.ok(rootAssignmentOf(rootSession))
    assert.equal(rootAssignmentOf({ root_assignment: { ownership: "other", id: "1", label: "x" } }), null)

    const liveChild = { id: "t1", state: "briefed", title: "Review", root: { terminalId: "%root" } }
    const chip = featureRootChip(rootSession, [liveChild], [{ id: "%root" }], COPY)
    assert.deepEqual(chip, {
      text: "Root · 1",
      title: "Refactor · briefed\nTasks: Review",
      live: true,
      childCount: 1,
    })
    assert.equal(
      featureRootChip(
        { id: "%root", root_assignment: { ownership: "independent_root", id: "ra-1", label: "X", state: "failed" } },
        [],
        [],
        COPY,
      ),
      null,
    )

    assert.equal(
      selfReportedPeerWaitCopy(
        { work_provenance: "self", work_note: "waiting on review", work_moved_by: "Codex", work_person_needed: false },
        COPY,
      ),
      "Codex · waiting on review · self-stated",
    )
    assert.equal(selfReportedPeerWaitCopy({ work_provenance: "self", work_person_needed: true }, COPY), "")

    const receipt = sessionReceiptCopy(
      {
        disposition: { scope: "session", title: "Done" },
        acceptance: { state: "pending", title: "Card 5", count: 2 },
      },
      "milestone_complete",
      COPY,
    )
    assert.deepEqual(receipt, {
      label: "awaiting acceptance",
      detail: "Card 5 · +2",
      acceptance: "pending",
    })

    const html = sessionWorkStateHTML(
      {
        state: "idle",
        work_state: "ready",
        work_provenance: "self",
        work_note: "standing by",
        owed: { note: "check PR", since: 1_700_000_000 - 7200, person_needed: true },
      },
      [],
      [],
      COPY,
      1_700_000_000,
    )
    assert.ok(html.includes('data-work-state="ready"'))
    assert.ok(html.includes("standing by · self-stated"))
    assert.ok(html.includes("check PR · 2h"))
    assert.ok(owedBadgeHTML(null, COPY, 1_700_000_000) === "")
    assert.ok(sessionStatusGlyphHTML("📭", "ready").includes("session-status-glyph"))

    // Completion HTML renders 1 check for milestone_complete and 2 checks for work_complete.
    const milestoneHtml = sessionWorkStateHTML(
      {
        state: "idle",
        work_state: "milestone_complete",
        disposition: { scope: "session", evidence: "authenticated_session_delivery", title: "Draft ready" },
        acceptance: { state: "none" },
      },
      [],
      [],
      COPY,
    )
    assert.equal((milestoneHtml.match(/session-work-check/g) ?? []).length, 1)
    assert.ok(milestoneHtml.includes('data-work-state="milestone_complete"'))
    assert.ok(milestoneHtml.includes('data-acceptance="none"'))
    assert.ok(milestoneHtml.includes("turn reported · Draft ready"))

    const closureHtml = sessionWorkStateHTML(
      {
        state: "idle",
        work_state: "work_complete",
        disposition: { scope: "task", taskId: "t-1", evidence: "broker_verified_target_landing", title: "Landed" },
      },
      [],
      [],
      COPY,
    )
    assert.equal((closureHtml.match(/session-work-check/g) ?? []).length, 2)
    assert.ok(closureHtml.includes('data-work-state="work_complete"'))
    assert.ok(closureHtml.includes("work complete · Landed"))

    // Undefined session id must not match tasks whose root terminalId is empty string.
    const emptyRootTask = { id: "t-empty", state: "briefed", root: { terminalId: "" } }
    assert.deepEqual(tasksOfRoot(undefined, [emptyRootTask], []), [])
  })

  it("matches legacy derive.js across non-empty rendered HTML states and preserves explicit [] overrides", async () => {
    const { S } = await import("./js/core/state.js")
    const legacyDerive = await import("./js/view/derive.js")
    const { T } = await import("./js/core/i18n.js")

    const state = S as unknown as { sessions: unknown[]; tasks: unknown[] }
    const prevSessions = state.sessions
    const prevTasks = state.tasks
    try {
      const rootRow = { id: "%root", state: "idle", work_state: "waiting_session" }
      const readyRow = { id: "%ready", state: "idle", work_state: "ready", work_note: "Waiting on review" }
      const milestoneRow = { id: "%ms", state: "idle", work_state: "milestone_complete", work_note: "Delivered" }
      const holdingRow = { id: "%hold", state: "idle", work_state: "holding", work_note: "Paused" }
      const unknownRow = { id: "%unk", state: "idle", work_state: "waiting_session" }
      const liveChild = { id: "t1", state: "briefed", root: { terminalId: "%root" }, child: { terminalId: "%kid" } }
      const doneChild = { id: "t2", state: "success", finishedAt: 10, root: { terminalId: "%root" }, child: { terminalId: "%done" } }
      const tasks = [liveChild, doneChild]
      const sessions = [rootRow, readyRow, milestoneRow, holdingRow, unknownRow, { id: "%done" }]
      state.sessions = sessions
      state.tasks = tasks

      for (const row of [readyRow, milestoneRow, holdingRow, unknownRow]) {
        const tsState = projectSessionWorkState(row, tasks, sessions)
        const legacyState = legacyDerive.projectSessionWorkState(row)
        assert.deepEqual(tsState, legacyState)
        const tsHtml = sessionWorkStateHTML(row, tasks, sessions, T)
        const legacyHtml = legacyDerive.sessionWorkStateHTML(row)
        assert.ok(tsHtml.length > 0, `expected non-empty HTML for ${row.id}`)
        assert.equal(tsHtml, legacyHtml)
      }
      assert.deepEqual(projectSessionWorkState(rootRow, tasks, sessions), legacyDerive.projectSessionWorkState(rootRow))
      // Explicit empty tasks [] overrides published S.tasks (unlike null/undefined fallback).
      assert.deepEqual(projectSessionWorkState(rootRow, [], []), { state: "unknown", failedClosed: true })
      assert.equal(taskShaping(doneChild, [{ id: "%done" }]), true)
      assert.equal(taskShaping(doneChild, []), false)
    } finally {
      state.sessions = prevSessions
      state.tasks = prevTasks
    }
  })
})

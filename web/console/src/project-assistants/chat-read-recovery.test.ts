import { test } from "node:test"
import assert from "node:assert/strict"
import { chatReadFailureState, preemptChatRefresh } from "./chat-read-recovery.ts"
import { serialSnapshotRefresh } from "./snapshot-roster.ts"
import { failure } from "./client.ts"

test("chatReadFailureState surfaces pa_offline for settled grace while keeping silent cursor rebuilds hidden", () => {
  assert.deepEqual(chatReadFailureState(failure("pa_offline")), {
    lock: true, retry: true, reconnecting: true, surfaceError: true,
  })
  assert.deepEqual(chatReadFailureState({ contract_version: "project-assistants.v1", error: { code: "pa_offline", field: "read_deadline", retry_after_seconds: 0 } }), {
    lock: true, retry: true, reconnecting: false, surfaceError: true,
  })
  assert.deepEqual(chatReadFailureState(failure("pa_cursor_expired")), {
    lock: true, retry: true, reconnecting: true, surfaceError: false,
  })
  assert.deepEqual(chatReadFailureState(failure("pa_stale_generation")), {
    lock: true, retry: true, reconnecting: true, surfaceError: false,
  })
  assert.deepEqual(chatReadFailureState(failure("pa_capacity_full")), {
    lock: false, retry: false, reconnecting: false, surfaceError: true,
  })
  assert.deepEqual(chatReadFailureState(failure("pa_unsupported")), {
    lock: true, retry: false, reconnecting: false, surfaceError: true,
  })
})

test("manual refresh preempts a stalled in-flight read instead of queuing behind it", async () => {
  const lifecycle = new AbortController()
  const inFlight: { current: AbortController | null } = { current: null }
  let followInterrupted = 0
  const follow = { interrupt() { followInterrupted++ } }
  const attempts: { manual: boolean; aborted: boolean }[] = []

  const queue = serialSnapshotRefresh(async manual => {
    const control = new AbortController()
    inFlight.current = control
    const record = { manual, aborted: false }
    attempts.push(record)
    try {
      if (attempts.length === 1) {
        await new Promise<void>((_, reject) => {
          control.signal.addEventListener("abort", () => {
            record.aborted = true
            reject(new DOMException("Aborted", "AbortError"))
          }, { once: true })
        })
      }
    } catch {
      if (!control.signal.aborted) throw new Error("unexpected failure")
    } finally {
      if (inFlight.current === control) inFlight.current = null
    }
  }, lifecycle.signal)

  const refresh = (manual = false) => {
    preemptChatRefresh(manual, follow, inFlight)
    return queue(manual)
  }

  const first = refresh(true)
  await Promise.resolve()
  assert.equal(attempts.length, 1)
  assert.equal(attempts[0].aborted, false)

  // Non-manual refresh interrupts follow only and does not cancel an active snapshot.
  void refresh(false)
  assert.equal(attempts[0].aborted, false)
  assert.equal(followInterrupted, 2)

  // Manual refresh aborts the stalled attempt immediately so the retry runs next.
  await refresh(true)
  await first
  assert.equal(attempts[0].aborted, true)
  assert.equal(attempts.length, 2)
  assert.equal(attempts[1].manual, true)
  assert.equal(inFlight.current, null)
})

test("a read refused by a daemon that is shutting down is retried quietly, while Bots turned off still stops", () => {
  const refused = (field: string) => ({ contract_version: "project-assistants.v1", error: { code: "pa_disabled", field, retry_after_seconds: 0 } })
  for (const field of ["host_closed", "server_stopped"]) {
    assert.deepEqual(chatReadFailureState(refused(field)), { lock: true, retry: true, reconnecting: true, surfaceError: false })
  }
  for (const field of ["feature", "source_feature", "view_source_access"]) {
    assert.deepEqual(chatReadFailureState(refused(field)), { lock: true, retry: false, reconnecting: false, surfaceError: true })
  }
})

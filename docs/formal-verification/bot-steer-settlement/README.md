# A steered Bot follow-up settles once, and never stalls unseen

A follow-up that arrives while a Bot's turn is running can be steered into that turn (Send now, or the automatic steer). Three things must hold through storage failures and a restart:

- **AtMostOnce**: its content reaches the agent at most once.
- **SteerOwned**: while the process runs, a durable `Steering` flag whose native answer is known always has an in-memory settlement that will write it. Without that, nothing clears the flag until a restart; the worker treats it as a queue barrier, and the console cannot see it, so the queue stops with no visible reason.
- **OrderKept**: a later follow-up never runs ahead of an earlier one that is still queued.

The temporal property **SteersSettle** says every steer eventually settles, assuming storage eventually recovers and the settlement retry runs. A crash and the person's acknowledgement of an unknown turn are not assumed.

This model is part of item B (the follow-up state redesign). Every change to a turn's lifecycle fields now goes through one method in [`transition.go`](../../../internal/domain/projectassistant/transition.go), checked against `TurnMoveAllowed`, the table the store also applies; `TestOnlyTheTransitionFileWritesTurnLifecycleFields` refuses a direct write elsewhere.

## Code correspondence and bounds

Code correspondence checked at `70da3f090`.

| Model step | Code |
| --- | --- |
| `StartSteer` | [`commitSteerStartLocked`](../../../internal/app/projectassistant/send_now_start.go) commits `Turn.StartSteer` with the `runtime-steer-start` receipt before any native call. A failed commit writes nothing, which the model leaves as no step. |
| `Native` | [`steerWhileUnlocked`](../../../internal/app/projectassistant/send_now.go) makes the one native call; `applyOutcome` maps `injected` to joined, `promptRequired` and `later` to next, `SteerNotSent` to refused. An ambiguous error is `lost`: the agent may have consumed the input. |
| `Settle` | [`settleSteeringOnceLocked`](../../../internal/app/projectassistant/send_now.go) writes the answer in one mutation through `Turn.SettleSteer`: joined → succeeded with `JoinedTurnID`; next or refused → queued with a fallback reason; lost → unknown/`steer_unknown` through `Turn.Finish` (since `c5bfabf0e`). `TurnMoveAllowed` admits queued → unknown only from a steering turn. |
| `SettleReplyLost`, `ClearSettled` | The same write lands but its reply is lost; the next pass finds the turn no longer queued with `Steering` and replays the receipt or drops the settlement. |
| Weak fairness of `Settle` | The worker's bounded `retrySteeringLocked`, then `parkSteeringLocked` and `resumeParkedSteering`, which start a worker again while a settlement is parked. |
| `ClearLostOnFailedWrite` | The code before `c5bfabf0e`: the lost-answer branch wrote unknown directly and cleared the settlement whether or not the write succeeded. Enabled only by `LostClearsOnFailedWrite`. |
| `StartOwnTurn`, `FinishOwnTurn` | [`nextQueuedTurnLocked`](../../../internal/app/projectassistant/runtime.go) starts the first queued turn unless a turn is unknown, running, waiting for permission or `Steering`. |
| `Crash`, `Recover` | The process exits, losing the in-memory settlements; on the next start [`recover`](../../../internal/app/projectassistant/runtime.go) settles what it holds, then turns a running turn or a leftover `Steering` into unknown/`restart`. `ResendAfterRestart` is a deliberately wrong recovery used only as a negative control. |
| `Acknowledge` | A person's next message acknowledges unknown turns ([`AcknowledgeUnknown`](../../../internal/domain/projectassistant/restart.go)); an unknown follow-up is never sent again. |

The configuration covers one running turn, two queued follow-ups, two storage outages and one restart. Assumptions:

- Only one steer or settlement is in flight per Bot at a time, as `steerQueuedLocked` requires.
- Each follow-up is steered at most once; a second Send now press after a refusal is not modeled.
- Storage either accepts a whole mutation or none of it.
- The running turn's own completion write is not failed in the model. The worker's lost-completion path (`worker_lost`) is outside it, as are permission waits, queue edits, removal, restart continuations, rooms and the console's own replay.

This is a check of the model within those bounds. A counterexample is evidence about the model; replay it against the Go path before treating it as a product defect. Update the correspondence when the covered code changes.

## Run

Use Java and [TLC from TLA+ v1.7.4](https://github.com/tlaplus/tlaplus/releases/tag/v1.7.4). Set `TLA2TOOLS_JAR` to the absolute path of the released JAR. Its SHA-256 is `936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88`.

From the repository root:

```sh
(
  set -eu
  cd docs/formal-verification/bot-steer-settlement
  state_dir=$(mktemp -d)
  trap 'rm -rf "$state_dir"' EXIT
  java -XX:+UseParallelGC -cp "${TLA2TOOLS_JAR:?set this to the absolute path to tla2tools.jar}" \
    tlc2.TLC -workers 1 -metadir "$state_dir" BotSteerSettlement
)
```

On 2026-11-30 TLC found 2,610 distinct states (depth 17) with no invariant or temporal property violated.

### Negative controls

Each was run on a copy of the configuration or model in a scratch directory:

| Change | Result |
| --- | --- |
| `LostClearsOnFailedWrite = TRUE` (the code before `c5bfabf0e`) | Exit 12, `SteerOwned` violated: StartSteer, Native (lost), StorageFails, ClearLostOnFailedWrite. This is the stall that `TestALostSteerAnswerSettlesAfterStorageRecovers` reproduces in Go. |
| The same, with `SteerOwned` removed from the invariants | Exit 13, `SteersSettle` violated: the steer never settles without a restart. |
| `ResendAfterRestart = TRUE` | Exit 12, `AtMostOnce` violated: a lost answer, a crash, recovery, then the follow-up runs its own turn. |
| `StartOwnTurn` without `IsHead(m)` | Exit 12, `OrderKept` violated: the second follow-up runs while the first is still queued. |

To check the affected Go path from the repository root:

```sh
tools/check.sh --quick ./internal/app/projectassistant \
  --run='TestALostSteerAnswerSettlesAfterStorageRecovers|TestSteeringQueueResumesAfterSettlementStorageRecovers|TestSendNowLostStartCommitResponseNeverCallsNativeAndReleasesQueue|TestSteeringSettlementRecoversWithoutAnotherNativeRequest'
```

# Broker：Go 版接手派工（第一波）

> 目標：舊 app 退役。**寫這份文件的時候（2026-09-18）它還扮演這台機器的 broker**——每一個 agent session
> 的派工、落地、訊息、收據都走它的 `/v1/orchestrator/*`（`Sources/Orchestrator.swift` 10,745 行）。
> 這一波只做「一個 root 從派工到收工」那條路，做完就能自己跑一次完整迴圈。
>
> **2026-09-19 起舊 app 已經停掉，7717 沒有人在聽，派工全部走這個 daemon 的 7727。** 下面凡是寫成
> 現在式的「舊 app 在扮演 broker」都是當時的事實，留著是為了看清楚這一波要接手的是什麼。

## 這一波有什麼

| 路由 | 認證 | 程式 |
|---|---|---|
| `GET /v1/orchestrator/inventory?project=` | orchestrator token（或已配對裝置） | `orchestrator/inventory.go`、`wire.go` |
| `POST /v1/orchestrator/tasks` | orchestrator token | `dispatch.go`、`draft.go`、`brief.go` |
| `GET /v1/orchestrator/tasks`、`/tasks/<id>` | 同 inventory | `transport/http/tasks.go`（併入 console 的列表）、`orchestrator.go` |
| `POST /tasks/<id>/progress`、`/complete`、`/notify`、`GET /tasks/<id>/inflight` | 該 task 的 secret | `lifecycle.go` |
| `POST /tasks/<id>/landing` | `pending`／`abandoned`：secret 或 token；`landed`／`incorporated`／`nothing_to_land`：只有 token | `lifecycle.go` |
| `POST /tasks/<id>/completion/ack` | orchestrator token | `lifecycle.go` |
| `GET /v1/orchestrator/inflight?project=` | 同 inventory | `lifecycle.go` |
| `POST /v1/orchestrator/messages` | orchestrator token＋`Idempotency-Key` | `messages.go` |
| `GET /v1/orchestrator/whoami?conversation_id=` | orchestrator token | `messages.go` |
| `POST /v1/orchestrator/sessions/<terminal>/complete` | orchestrator token | `messages.go` |
| `GET /v1/orchestrator/sessions/<conversation>/todos?state=outstanding\|closed\|all&cursor=` | orchestrator token | `todos.go`（T2：Session 待辦，只讀；terminal id 回 `409 session_id_is_terminal`） |
| 完成通知（`<clawdline-notice>`）與重送 | — | `notice.go`、`watch.go` |

**Session 待辦（T2，design-decisions D36、board-redesign §5.2）**：每次派工替 root 開一筆 `dispatch:<task id>`，
與 task 同一筆交易寫入；之後每一筆 broker 事實（結算、landing）在它自己的交易裡推進待辦——`landed`／`incorporated`／`nothing_to_land`／
`abandoned`／沒有落地義務的結束→`done`，寫不進待辦就連事實一起不寫。root 被讀數**確定**不在→`handed_off`，
回來→`open`，移交 24 小時仍確定不在→`dropped`；讀不到（unknown）什麼都不動。daemon 啟動的第一個 beat 補齊沒有待辦的
task、跟上還沒結束的待辦。不問人、不推播、不進看板；升級訊號（`cross_session`／`long_lived`／`repeated_failure`）只放在
回應裡給 T4 用。派工的 `task.json` 可帶 `work_id`（小寫 UUID），respawn 會沿用。

**A finished child's notice reaches a root that was busy (`notice.go`, 2026-09-25).** A root showed a question from 19:54
to 22:08 while the person was away; its child finished at 20:07. The pump rightly typed nothing into the menu
(`root_choosing`), but every ten minutes of holding spent an attempt, so the notice was a dead letter at 21:27 — eight
attempts, none of them made — and when the person answered, the root carried on not knowing. It found out two and a half
hours later by asking. Three things changed:

- **A menu is a hold, not an attempt.** While the root shows something waiting to be answered the notice waits for free,
  with `root_choosing` and when the hold began in its `last_error`, up to `maxChoosingHold` (12 hours). At that ceiling
  it goes to dead letter in one step, saying so, and the person is pushed. A busy lane or an occupied composer still
  spends an attempt after ten minutes (`maxNoticeHold`), and other failures spend one each, as before.
- **The pull path carries it.** A root's own `GET /v1/work/v2/agent/session-todos/<conversation>` — which the guide
  has it read at every turn boundary — answers `unacknowledged_completions`: each completion of that root nobody
  acknowledged, pending, delivered or dead, with task id, title, state, `result_path`, `notice_id`, `notice_state`,
  `last_error` and `ack_path`. A ledger that cannot be read says `unacknowledged_completions_unknown` rather than an
  empty list. `clawdline session report` prints them on stderr after the receipt, as it does open to-dos. An ACK
  (the route, `clawdline task show` or `task wait` after printing a finished task, `clawdline task ack`, or a
  landing the root records) takes it off both. An auto-detected landing does not.
- **A dead letter is typed once more when its root reads idle.** Idle is the one moment a line costs nothing: no
  menu, no turn to interrupt, an empty composer. The beat types it there once (`task.completion.retyped`; the attempt
  count past the limit is the durable mark it was spent), the notice stays a dead letter — no second push — and it is
  not typed again. Only dead letters at most `maxRetypeAge` (24 hours) old qualify; older ones wait for a person's
  `reconcile`.

**A notice already on the root's screen is reminded, not retyped (`notice.go`, 2026-10-02).** Measured over the 14
days before: a completion notice was a median 967 characters, 30% of completion events reached their root two or more
times, and the number of copies a root saw was almost exactly the number of attempts — every rung of the
acknowledgement ladder typed the whole notice again, and each copy was re-read on every later call of that
conversation. Of 241 extra copies, 111 came before the root had reached the first, 69 after the root had run
`task show` and not `task ack`, 23 after a daemon restart, 18 after an ACK that did not arrive.

- **Version 3 of the completion notice** carries the task, its state, the notice id, the counts that are not zero and
  one sentence; the result path, the ACK route and the doubled timeout flag went (`docs/messages.md`). For one record
  measured on both versions, against version 2 as it already was once reading closed the notice: 777 → 416
  characters for a plain success, 1,058 → 528 for a committed branch (the common case), 1,073 → 712 for an empty
  one, 822 → 486 for a timeout. A committed branch's cherry-pick alternative moved to `task show`, which prints it
  under the landing line.
- **Reading closes it.** The sentence names only `clawdline task show <id>`, which sends the ACK once it has printed
  a finished task, as `task wait` does; a refused or lost ACK is one stderr line and does not change the exit, and
  the notice stays delivered, so its ladder goes on — with reminders. `clawdline task ack` still works on its own.
- **A notice that has been delivered is followed by a reminder.** When the ledger row has `transport_delivered_at`,
  what the next rung types is a `task_reminder` line of about 340 characters naming the same command, never the whole
  notice again; the row survives a restart, so the choice does too. A notice that has never been delivered is typed
  whole on every retry. Nothing else moved: delivered is still not observed, a reminder sets neither `observed_at`
  nor the ACK, and the two ladders, the eight attempts, dead letter, the holds and `NoticeSeen` are as they were.
  The failure-injection tests are in `notice_reminder_test.go`.

## Keeping a Bot-dispatched work Session open

New child Sessions opened by Bots use round reports by default.
`clawdline setting set bot_work_continuation off` disables round reports for
future dispatches. The broker records the choice at dispatch, so a settings
change or daemon restart does not alter an existing task's report protocol.

The worker writes `report-1.json.tmp` and runs `clawdline task finish
--report-round 1 <task dir>` (optionally attaching bounded UTF-8 text/markdown
files with `--report-file <path>` or `result.json`'s `report_files`, up to 8
files / 64 KiB each / 256 KiB total, copied into daemon storage so the
dispatcher can read them even after worktree cleanup via
`work_status(task_id, report_file="<name>")`). The broker collects the signed
report and `work_status` returns `awaiting_dispatcher`, its `report_round`, its
`review_deadline`, any attached `report_files` metadata, and the resolved
`agent`, `model`, and `effort`. The report appears in the Bot chat. Automatic
review turns follow the Bot's work review setting or the dispatch's
`continue_on_completion` request.

`message_work` supports three mutually exclusive actions — sending follow-up
`text`, closing an awaiting or delivered work Session (`close: true`), or
cancelling an executing work Session (`cancel: true`, requiring `reason`);
combining them returns `pa_invalid` (`work_message_mode_conflict`). Sending
`text` with an idempotency key reuses that Session and worktree and tells the
worker which round to report next. Calling `close: true` on a child that is
still executing without a pending report returns `pa_work_still_executing`
(never a stale round error), pointing the Bot to `cancel: true`. Calling
`cancel: true` stops the live worker (tmux, iTerm, or owned ACP session),
preserves any branch commits for landing, releases file claims, and replays
idempotently on repeat calls by the owning Bot. Replaying `close: true` returns
the settled record.

When `auto_close` is true on a child whose report marks `close.decision: "ready"`
with no claimed writes and no commits to land, the task is not held open on
`work_report_dispatcher_pending`: if a Bot review turn runs, the task settles
as `nothing_to_land` and closes automatically once the review turn finishes; if
`work_review` is off and `continue_on_completion` is false, it closes after the
idle grace without a manual `message_work(close: true)`. Tasks with commits,
dirty checkouts, `hold_open`, or a requested follow-up still wait for review or
landing.

Each task allows three continuations. After a report, the worker waits up to
24 hours, capped by the original task deadline, which usually ends the wait
first (until 2026-11-29 the wait was 15 minutes). Closing settles the task
with the last report's outcome. A deadline or a confirmed loss of the
worker ends the task while retaining its last report. The existing landing
ledger and worktree reclamation take over when the task ends. A report alone
does not make the worktree eligible for removal.

### Reconciling Bot work projections, lookup parity, and peer-origin scope

When the broker accepts a Bot dispatch (`AcceptAssistant` or
`AcceptAssistantRoot`) and projecting the `WorkLink` into the owning Bot chat
fails, `dispatch_work` answers `pa_outcome_unknown` with field
`work_not_persisted` and the accepted `task_id`. The broker record remains the
source of truth; a same-key retry never creates a second task.

- **Value equality on projections:** Owner verification (`Sync` and
  `SyncWorkerReminder`) and link deduplication (`persistExportLink`) compare
  `AssistantOwner` and `WorkLink` by value, including optional
  `AutoClose *bool`, timestamps, and `ReportFiles`, so freshly unmarshaled
  broker records with `auto_close: false` never fail with false
  `pa_scope_denied` (`work_snapshot`) or write duplicate `WorkUpdated` events.
- **Lookup parity (`task_id` and `idempotency_key`):** Both
  `work_status(task_id)` and `work_status(idempotency_key)` share the same
  post-authorization reconciliation and return the synchronized `WorkLink`, the
  `report` body when present (bound to the exact `DeliveryID` for delivered
  Roots via `DeliverySummary` / persisted result message / verified conversation
  event), and the best-effort live `session` observation (including
  `session.last_output`). If the owning Bot moved conversations in the same
  Project, both return broker facts without polluting the new conversation. If
  projection persistence is still failing, both still return broker facts and
  set `projection_pending: true`.
- **Peer-origin work scoping:** Work dispatched while a Bot handles a peer
  request (either in its main conversation — including supplement turns and
  pre-fix records proven via durable turn provenance — or in a private thread
  worker) is readable and messageable by the dispatching Bot (and the
  dispatching thread worker when applicable), scoped strictly to that Bot only;
  other Bots in the same Project or other Projects receive `pa_scope_denied`
  (`work_owner`). Main-chat supplement turns persist their own `WorkLink`
  without hitting `peer_work_origin` or altering the exchange's primary
  `FollowUpWorkID`.
- **Startup and on-demand reconciliation:** On startup (`ReconcileAffectedWork`)
  and on demand (`work_status`, same-key `dispatch_work` retry, `Sync`, and
  `SyncWorkerReminder`), tasks with a missing or stale `WorkLink`, a missing
  `work-result-*` message, or an unrecorded per-round review receipt after a
  refused (`pa_scope_denied`) or superseded completion delivery are re-projected
  and each pending review turn is queued at most once through
  `WakeWorkCompletion`'s receipt key (which treats receipt-key existence alone
  as already delivered). Once projection, result message, and review receipt
  exist, subsequent startups skip the task.
- **Fresh start failures vs restarts:** `SpawnFailureReason` reports
  `restarted` only when a restart actually interrupted or resumed the
  briefing (`Briefing.ResumedAt`, `SpawnRestarted`, or an empty `SpawnError`
  left unbriefed across a restart). A fresh open, configuration, or briefing
  failure that sets `Unbriefed` solely to close and settle the opened session
  immediately reports `could_not_open`.

## Missing reports from Bot-opened Roots

A Root opened with `dispatch_work` in Root mode belongs to the exact
conversation and turn that invoked the tool. A Bot request can authorize a
private worker to open the Root. The requester and the worker's main chat
have their ordinary peer exchange while the Root link, report and reminders
belong to the dispatching thread. For an older peer Root whose owner points
to its main chat, the broker recovers the original fence and turn from the
matching dispatch command receipt before delivering an outstanding effect.
If the receipt cannot prove the owner, delivery is held and the failure is
recorded on the effect.

The daemon checks live Bot Roots and child workers each minute after a
two-minute opening grace. For a newly dispatched round-1 child worker that has
recorded no progress notes and stays quiet for 5 minutes after startup
(`session.worker_early_idle_seconds`), the daemon sends one early-idle reminder
(`early_idle`) sooner than the 15-minute general stuck threshold so the Bot can
inspect or cancel a never-started worker. It can also remind the opener after
two minutes of observed idle state, after 15 minutes of silence while the
terminal still shows working, or on proof of landing from the Root's own
checkout or Board receipt. It accepts an exact Board landing for the
conversation on origin/main, or checks a commit made in a registered Root
worktree against the local origin/main tracking ref or the running dev build.
The checkout owner record must match the conversation or its verified terminal.
Git probes rotate across eligible Roots and references, with at most one
ancestry proof per sweep and no fetch.

`bot.root.delivered` runs immediately after commit instead of waiting for a
later recovery sweep. Idempotent effects deferred while a Bot turn is busy
retry after `orchestrator.deferred_effect_retry_seconds` (10 seconds), and
completion/delivery effects are drained ahead of reminders so a stalled task
never delays another task's finished result.

Each condition is reserved in the same write as its outbox effect. The
effect checks for a real report before notifying. Replay uses one chat
message and at most one review turn for that reminder. The notice quotes
up to 1 KiB of recent output when available and carries any verified commit
or dev version. It keeps the link active for `message_work` and the close
decision unknown until the Root reports. Bot work review settings govern
whether a reminder also wakes the Bot.

## Landing ledger 的字

Landing 是 task 的終止狀態以外、唯一回答「這份交付後來怎麼了」的帳本。它目前有五個字：

| 狀態 | 意思 | 誰可以寫 | 機器驗什麼 |
|---|---|---|---|
| `pending` | 還欠著一個處置 | task secret 或 orchestrator token | 只記義務；不宣稱 Git 現實 |
| `landed` | 這個 task 自己的 delivery commit 已在 target | 只有 orchestrator token | target 與 commit 都能解析；commit 在 target 上；delivery head 是 commit 的祖先；delivery 不是 dispatch base |
| `incorporated` | 這個 task 的非祖先 delivery 由另一個 task 的已驗證 landing 整合進 target | 只有 orchestrator token | 原 delivery 非空且可解析、不是 carrier commit 的祖先；`carrier_task` 是同一 repo 的可讀 task；它的 landing 是 `landed`；target 與 exact commit 都相同；`note` 留下語意判斷 |
| `nothing_to_land` | task 沒有寫出要落地的東西 | 只有 orchestrator token | branch 與 checkout 的既有證據都沒有顯示寫入 |
| `abandoned` | 這份交付不採用 | task secret 或 orchestrator token | 這是處置決定，不冒充 Git 證明 |

**What each settled word lets the inventory offer (2026-11-25).** A finished task's clean checkout
is listed under `droppable` (`do: dispose`) only when the checkout holds nothing the branch and the
record do not, and its owner is provably gone. Each droppable row names the landing state as
`settlement`. `landed`, and any settled word whose branch is on its recorded target, gives
`merged_and_clean` or `branch_empty`. `nothing_to_land` and `abandoned` give `branch_empty` when the
branch has no commit past its base; an abandoned branch that did commit keeps its checkout, because
"not wanted" is a disposition, not evidence. `incorporated` gives `carried_by_landing` while the
carrier's record is still `landed` on the same target and commit, that commit is still on the
target, and the branch has nothing past the delivery head the incorporation proved. Any failed read,
a dirty checkout or a live owner offers nothing. Branches are never removed by this advice.
Before this, only the merged case was offered, so every incorporated, nothing-to-land and abandoned
checkout fell out of the inventory and `tools/check-worktrees.sh` called it `unknown`.

**`landed` the broker records by itself (`landing_detect.go`, 2026-09-25).** A landing used to be settled only when
somebody asked: a root that forgot, or a root refused `409 close_blocked` when it tried to close. In the root transcripts
read that day one root was refused 16 times, the person pressed close six times, settling took 48 calls, and the code
behind its 19 pending landings had long been merged; only the record was missing. So the beat asks git: on the first pass
and every 12th after it (about a minute at the 5-second tick), at most 16 pending landings a look (`landingDetectLimit`),
each look starting after the last task the previous one examined. It reads only the rows that still owe a landing (`store.BrokerTasksOwingLanding`, on the expression index `broker_tasks_landing`), so its cost is what is owed, not the history (G33). A task qualifies when it has finished, its landing is
still `pending`, and it has a delivery branch and base of its own. When its branch head is an ancestor of the target, the
broker records `landed` through **the route's own gate** (`land()`, with the orchestrator's credential), at the target's
current head, with a note saying the broker recorded it; whatever the route would refuse is not written. It does not call
the exported `Land()`: a landing the root records says the root read the delivery and closes its completion notice, and
the broker noticing a merge is not the root reading anything.

**Asked at once by a Board item (`DetectLandingsFor`, 2026-10-02).** A minute is long for a root that has just merged
and types `item finish`: until the beat's next look the finish was refused `landing_required`. So `item finish`, and
`item phase … deploying`, first hand the tasks bound to the item whose landing is still pending to the same
`detectLanding` — at most `landingDetectLimit` of them, each under `landingDetectTimeout` — and read the landings after
it. The same gate decides, and the root's notice is left alone. A look that fails is not a refusal: the step answers from
what is recorded, and a refusal for want of a landing ends with what the look found.

**Root landings (`broker_root_landings`, 2026-10-02).** A Board item whose owning Session proved a commit itself
(`item phase deploying --commit --target --remote [--landing-project]`) has no task to carry the landing. That proof used
to live only as a copy inside the item's `item.phase_changed` payload — 233 of 238 entries into deploying, as the Board
review (R3) counted them — a second truth beside the broker's records (D01). It is now one broker row, written in the same SQLite
transaction as the phase change, keyed by item, repository, commit and target (the same four are the same row), and the
event carries only its `landing_id`. Older events keep their `landing` copy; when the store opens, each copy is given the
root row it would have been (same four keys, same id; `migrateLegacyLandings`), and no event is rewritten. Two copies that share those four keys but name different tips become one row, the first written; on the machine this was measured on that folded 238 visible copies into 236. A binary older than this change, opening the same file after a rollback, reads both the row and the copy and lists such a landing twice. `GET /v1/orchestrator/landings?work_id=<item>` and the item read list the same rows — bound tasks'
`landed`/`incorporated` records and root rows — from one function (`internal/app/work_v2_landings.go`).
One item keeps 64 root rows (`work.root_landings_per_item`); the next is refused `landings_full`.

The target is the record's (D19). A pending landing opens without one, and the broker does **not** fill it with `HEAD`.
It names one only when git proves there is a single candidate: among the local branches whose history holds the delivery
head, leaving out the broker's own `clawdline/task/*` branches and every branch checked out in a linked worktree (an
integration still in progress), exactly one remains — and it is the branch the primary checkout has out, the line work
lands on; a parked branch nobody has checked out is not named even when it is the only holder. None, or two or more,
or one that is not the primary checkout's, is a root's decision. Left alone, and not
counted as failures: an empty delivery (head under its base), a cherry-picked one (not an ancestor), a branch that is
gone. A repository git cannot read, or that takes longer than 10 seconds for one task, costs that task this look and
nothing else; the log says it once per task per distinct reason. A second look changes nothing: a `landed` task is no
longer on the list.

`incorporated` 刻意不假裝 Git 會讀程式語意。它擋得住不存在的 carrier、尚未落地的 carrier、別的 repo、別的 target、
別的 commit、空 delivery，以及其實可以正常記成 `landed` 的祖先關係；它擋不住「整合者解衝突時漏掉一個行為」。後者不是
tree equality 能回答的問題：語意整合本來就會讓兩棵樹不同。判斷依據必須留在 `note`，code review 與測試仍負責內容正確性。
帳本證明的是那個判斷綁在**哪一份原 delivery**以及**哪一筆已驗證落地**上，不是讓人裸寫一句「應該有進去」。
若 carrier 的 landing 日後被更正，舊 landing 仍由 carrier 的 `corrected_from` 與 `landing.corrected` event 保留；
`incorporated` 自己也保存當時驗過的 carrier commit、target commit、原 delivery head 與 base，不會只剩一個會漂移的 task id。

**A reverted delivery is not landed (`delivery_reverted`, 2026-11-25).** Ancestry alone said four deliveries had
landed on `df6468593` — the very commit that backed their merges out — because every commit after a merge descends from
it, the revert included. A fifth was recorded `incorporated` on the same commit: `git cherry` still found its patches
upstream of the revert, and the carrier's landing it leaned on was one of the four. The revert's message did not say
"This reverts commit", and its generated files were regenerated rather than restored, so neither the message nor a
whole-patch check would have seen it. The proof now also asks the trees (`git.DeliveryPresence`,
`internal/adapters/git/reverted.go`): for every path the delivery `base..head` changed, the tree of the named commit and
of the target's current head is classified as *kept* (the path's blob is head's, or the path's own patch applies in
reverse to a temporary index of that tree), *reverted* (the blob is base's, or the patch applies forwards), or
*unknown* (neither: later edits, regenerated files). `landed` is refused `unverified_landing` with reason
`delivery_reverted` when no path is kept and at least one is reverted; `paths_reverted` and `paths_unknown` say how
many. `incorporated` asks the same of the **carrier's** recorded delivery (its landing's `base` and `delivery_head`),
not of the original delivery, whose paths an integration may legitimately rewrite. Measured on this repository: the
four reverted merges read 0 kept and 13–35 reverted at `df6468593`, while each of the 16 most recent first-parent merges
on `main` reads at least one kept path. What it does not catch, by design: a partial revert (any kept path is enough
to accept) and a delivery whose every line was later rewritten (all unknown). Git that cannot answer refuses, reason
`delivery_unknown`. The cost is three name-only diffs plus one or two single-path `git apply --check` runs per path
that is neither base's nor head's; on this repository a 42-path delivery took well under a second.

**Correcting a wrong landing back to `pending`.** A settled landing still does not move to another state, with one
exception: `landed` or `incorporated` may be corrected to `pending`, with the orchestrator token only and a non-empty
`note` saying why (otherwise `403 forbidden` or `400 bad_request`; a different `target` is `landing_conflict`). It is a
correction like any other: the replaced landing is kept as `corrected_from`, and a `landing.corrected` event records
`landing: pending` with `previous_commit`. The pending row keeps that `corrected_from`, and so does a landing proved on
it later; a resend with the same note is a replay. A carried delivery that was `incorporated` on a corrected carrier is not
reopened automatically; correct it the same way. `abandoned` and `nothing_to_land` are a root's decisions, not claims
about the repository, and stay final.

```bash
clawdline task land <task id> pending --note "Its merge was reverted on main by <commit>; the landing was recorded before the broker checked trees."
```

**承載宣告（`carries`）。** child 的 result.json 可以列出它帶上的其他 task（`carries`，最多
`orchestrator.result_carries` = 16 個，不能是自己、不能重複；`taskdir.ValidateResult` 整份退回超過的清單）。broker 證明
這個 carrier 自己的 `landed` 之後（`land()` 結尾的 `incorporateCarried`，`internal/app/orchestrator/landing_carries.go`），
對每個被帶上、仍是 `pending` 的 task 用 `git cherry <carrier landing commit> <delivery head> <base>` 比對 patch-id：
全部 commit 都有等價 patch，才經由同一個 `land()` 記成 `incorporated`（commit 是 carrier 的 landing commit，`carrier_task`
是 carrier，`note` 寫明是 patch-id 比對的結果），所以 `proveIncorporated` 的 repo／target／exact commit／非祖先檢查與
`unverified_landing` 照樣把關。有任何一個 commit 找不到等價 patch、沒有 commit 可比、或 gate 拒絕時，保持 `pending`，
`note` 寫明 carrier 是誰、缺幾個 commit 或被拒絕的原因。這一步失敗不會撤回 carrier 自己的 landing。merge commit 不在
`git cherry` 比對範圍。沒有宣告 `carries`、事後才發現 patch 已全部在 target 上的 delivery，broker 目前**不會**自己找 carrier；
那需要從已落地的 task 反查承載 commit，會讓 beat 的成本跟歷史長度成正比（G33），留待另行設計。

目前看得到、但還沒有新增狀態的形狀：

- 一份 delivery 被拆到兩個以上的 landing commit；一個 `commit` 與一個 `carrier_task` 表達不了完整集合。
- delivery 後來被另一份工作刻意取代，舊內容不應仍被說成在 target；這跟 `abandoned` 的「沒有出貨」不同。
- delivery branch 已被清掉，但 target 上仍有內容證據；現在缺少可在 branch 消失後重建 delivery 身分的證明。

這次只加 `incorporated`：它對應已經發生、而且現有兩筆 task 與 Git commit 都能留下可檢查連結的形狀。其餘形狀需要不同的
證據模型，不能共用一個模糊的「差不多有落地」。

### 下一次要替 ledger 加一個字

1. 在 `internal/app/orchestrator/record.go` 加常數與該狀態專屬的 durable evidence；同步決定 replay／correction 的 `sameAs` 身分。
2. 在 `lifecycle.go` 關閉 request schema、認證與 transition；把證明放在 `landing.go`，所有 unknown 都拒絕，不降級成 false。
3. 逐一走過 projection：inventory 是否 settled、session 待辦與 board 是否關閉、graph、timeline、舊 task projection，以及 reclaim
   是否真的有足夠證據刪東西。這些讀者不一定該把新字當 `landed`；要各自說明。
4. 改 `api/v1/orchestrator.schema.json`，執行 `go run ./tools/contract-gen` 同時產生 Go 與 TypeScript contract；不要手改 generated file。
5. 在非 legacy 的 console 加人能看懂的字。`web/console/src/legacy/js/**` 雖然已是 console 自己的程式碼（`web/console/src/legacy/README.md`），新字仍放在非 legacy 的 console 與它自己的字串目錄，不加進 `public/strings/zh-Hant.json`。
6. 測試要一正一反地釘住每一個 proof gate、wire evidence、derived closing 行為與 replay；最後跑 `contract-gen -check` 和 web checks。

錯誤碼與文字照舊版，包括信封：`{"error":{"code","message","request_id", …extra}}`，**extra 放在 `error` 裡面**。
`stale_inventory` 因此能把整份 inventory 帶回來，重送只要一次來回。

規格來源：舊版路由與 handler（唯讀），加上這台機器真正在用的形狀——本任務自己的 `task.json`、`CHILD.md`，
以及 2026-09-18 當時對 7717 的 `/inflight`（只用本任務自己的 secret）。那個 port 從 2026-09-19 起
沒有人在聽，同一條 `/inflight` 現在問 7727。

## 刻意與舊版不同的地方

| | 舊版 | Go 版 | 為什麼 |
|---|---|---|---|
| task 目錄 | `/tmp/.clawdline/<id>` | `<CLAWDLINE_NEXT_DIR>/tasks/<id>` | 兩個 broker 寫同一個 task 目錄，就是 plan.md §4 要避免的「兩個 app 搶同一份狀態」。inventory 多回一個 `task_root`，caller 才知道 task.json 要寫在哪 |
| worktree 位置 | `~/Library/Application Support/Clawdline/worktrees/<slug>/<id>` | `<CLAWDLINE_NEXT_DIR>/worktrees/<slug>/<id>` | 兩個 broker 共用一個 worktrees 根目錄會互相 prune。slug 規則照舊 |
| task 紀錄 | `~/.config/clawdline/orchestrator.json` | 自己的 SQLite `broker_tasks` | 新派的 task 完全存在新版自己的地方；舊 store 從 2026-10-17 起不再讀 |
| tmux 的 child | （舊版開 iTerm 分頁） | 每個 child 一個新的 detached session，名字 `clawdline-task-<id 前 8 碼>` | `new-window` 不指定 session 會落在 tmux 最後用過的那個——這台機器上是有人正在用的 `clawdline`（25 個視窗）。broker 不可以把 child 放到別人的鍵盤前 |
| 派工前 root 必須在 | 會解析 | 會解析（`root_unresolved`、`conversation_ambiguous`） | 一樣。root 不在，完成通知就沒有收件人 |
| 4 分鐘時鐘 | 沒有 progress note 就 `spawn_failed` | 分頁還活著就不判 `spawn_failed`；分頁不見才判。第一個畫面是對話框的 child 不歸這個時鐘管，留給人回答（下面「A dialog is the person's」） | 見下面「實測抓到的三件事」第二條 |
| `serialize`、`graph`、`attach_session` | 支援 | **明確拒絕**（`bad_task`，說出欄位名） | 還沒做。默默忽略 `serialize` 會把該等待的 task 直接開起來 |
| `reasoning_effort` | 支援 | 支援（codex：`high`／`xhigh`，接成 `--config model_reasoning_effort=…`；antigravity：`low`／`medium`／`high`／`xhigh`／`max`） | 2026-09-20 補上。之前是具名拒絕，而那句拒絕請人「改用 Swift app」——那個 app 已經退役，等於沒有出路；同時 schedule 那邊早就會驗、會存這個欄位，存得下去卻發不出來 |

## 實測抓到的三件事（都有測試）

1. **游標不是 composer。** 第一次派的 child 開在新 checkout，Claude Code 畫出 workspace trust 對話框，
   broker 看到「有 assistant 在 tty 上」就打字加 Enter——那個 Enter 回答了對話框，而游標在「No, exit」。
   child 什麼都沒讀就死了。現在要認得出 composer 才打字：Claude Code 看**有框線的輸入列**（`framedComposer`／`frameUnder`），Codex 不畫框線，看輸入列下方的狀態列（`statusUnder`），沒被告知是哪個 assistant 時一律要框線；沒有框線的 `❯` 是選單的反白，不打
   （`composer.go`；`composer_test.go`、`dialog_test.go`、`codex_test.go` 的 `TestACodexChildHoldingTheTrustDialogIsNeverTypedInto`）。規則看結構，不列舉對話框的字，所以沒見過的對話框也擋得住。
2. **安靜不是失敗。** 時鐘原本把「4 分鐘沒 progress note」當 `spawn_failed`，但 briefing 明說**不要**送心跳，
   於是正常工作的 child 被記成沒開起來（B1 第一次實跑就撞到一次）。現在問分頁本身：不見了、或卡在對話框，才是 spawn 失敗；
   活著就交給 task 自己的 timeout（`spawnVerdict`，`TestSilenceFromALiveChildIsNotASpawnFailure`）。
   另外，打完 briefing 後分頁開始跑一個 turn，就升成 `briefed`——比舊版讀 transcript 找 task 標記弱，註解裡寫明了。
3. **慢步驟不能把過去寫回去。** 通知 pump 打字要幾秒，打完把打字前的副本存回去，蓋掉中間到的 ACK；
   `/complete` 與 beat 收 result.json 可以各結算一次、發兩個 notice id；派工還在打 briefing 時把 `spawning`
   存回去蓋掉剛被證明的 `briefed`。現在所有修改走 `mutate`：鎖內重讀、以**當下**的紀錄決定
   （`race_test.go` 三個測試，另一個寫入者直接在慢步驟裡面發生，不靠時序運氣）。

## Quota evidence at dispatch (2026-09-21)

The admission gate in `internal/app/orchestrator/dispatchsvc/service.go` serializes the capacity
and claims checks through the durable task write within a single daemon process. Checkout planning,
quota reads and terminal launch run outside the gate.

`POST /v1/orchestrator/tasks` reads the same five-second, file-only account readings as
`GET /v1/orchestrator/assistants`. The accepted task keeps that moment under `assistant_quota`:
the broker's `read_at`, both assistants' availability, provider observation time, age, freshness
line, stale flag, windows, and the reason for an unknown reading. This is historical evidence; a
later task read never replaces it with the accounts' current state.

A selected `low` or `exhausted` assistant produces a non-blocking response warning. When another
installed assistant has a better known availability, `assistant_quota_choice` names both readings,
including their numbers and observation times. A selected or installed assistant whose reading is
unknown produces `assistant_quota_unknown`; failure of the whole reader produces
`assistant_quota_unreadable` and is recorded with the task. A retry of an already accepted
dispatch rebuilds these warnings from the stored snapshot rather than measuring the accounts
again.

Quota is not an admission gate. An explicit assistant may have model, capability, or continuity
reasons that the quota reading cannot see, so every warning says that the dispatch continued. This
keeps the guide's contract — nothing refuses a dispatch for quota — true.

`assistant: "auto"` is deliberately not admitted. The providers expose different windows, and a
reading may be stale or unknown; “most remaining” therefore has no stable ordering without a new
policy for incomparable windows, ties, missing evidence, capability, and model requirements.
Silently turning any of those cases into one provider would recreate the missing-evidence defect.
The warning keeps the caller's explicit choice while putting the machine's contrary evidence at
the decision boundary.

## A child that stalls after its briefing (2026-09-25)

Measured on 2026-09-25: the broker typed a child its first line, the model answered a lone `<br>`
in one second and ended its turn, and the tab sat at an empty composer for forty minutes. No
`/accepted` came, so the task stayed `spawning`; the tab was there and quiet, which the spawn clock
(`spawnVerdict`) deliberately decides nothing about; and nothing told the root, which would have
learned at the 240-minute timeout. One line typed into the tab got it working at once.

The beat now watches for that shape and only that shape (`internal/app/orchestrator/stall.go`):

- **Who is watched.** A task still `spawning` whose briefing was typed — the tab is recorded and
  the task is not `unbriefed` — and which has not signed (`/accepted` or `accepted.json`). A
  signed progress note moves a task to `briefed`, so it is not watched either.
- **Idle, on positive evidence only.** Each pass reads the child's own screen. Idle means the tab
  is in the reading, the assistant's prompt is drawn, the composer is empty and nothing on the
  screen is a menu. A live working line, a dialog, a draft or a screen that could not be read
  starts the interval again. A child reading files draws a working line, so a slow child is never
  mistaken for one that stopped. The interval is kept in memory; a restart forgets it and only
  ever waits longer.
- **One nudge.** After `stallIdleLimit` (5 minutes) of unbroken idle readings the child is typed
  one line naming its `CHILD.md` path. It goes
  through `b.Type`, the same lane every typed line takes. The nudge is recorded on the task
  (`stall.nudged_at`, event `task.nudged`) **before** it is typed, so a daemon that restarts never
  types a second one; a typing that fails is recorded (`stall.nudge_error`,
  `task.nudge.failed`) and not retried.
- **Then the root is told.** If the child is still unsigned and idle `stallReportLimit`
  (5 minutes) after the nudge, the task ends `spawn_failed` with a verdict that says it stalled
  (`stall.reported_at`, events `task.stalled` then `task.spawn_failed`). The settlement opens the
  ordinary completion notice, typed with `"kind": "task_stalled"` instead of `task_finished`, whose
  line says to respawn it or dispatch again. It is listed in `GET /v1/orchestrator/completions` and in the root's
  `session-todos` `unacknowledged_completions` (with `kind`) until acknowledged. The child's tab
  is closed as every `spawn_failed` tab is.

**Why it ends the task instead of marking it and leaving it running.** When this was decided there
was no cancel route (there is one now, below, and it is a root's decision, not the broker's),
and `/respawn` only takes a `spawn_failed` task, so a task left `spawning` with a mark on it would
have given the root nothing to do but wait for the timeout. `spawn_failed` is also the true
reading: nothing the child did was ever signed. A new task state was not added because every
reader of the state — the contract, the console, the board and the to-do lines — would have had to
learn it; the verdict and the notice kind carry the difference instead. The cost is on the other
side: a child that wakes after it was reported finds its task over (`/accepted` answers
`not_live`), and its root's respawn is the one that counts.

A child showing a menu is not typed at by this path, and a child whose first screen was a dialog is
not a stall candidate at all: it is waiting for a person (below).

### Cancelling a child dispatched by mistake

`POST /v1/orchestrator/tasks/<id>/cancel` `{"reason":"…"}` (`clawdline task cancel <id> --reason`,
`internal/app/orchestrator/cancel.go`) settles a live task `cancelled` through the same `settle` a
timeout takes: the reason (at most 500 bytes, whitespace collapsed) is the verdict, the landing and
the root's notice are opened in the same transaction, and the child's tab is closed by a
`child.close` outbox effect recorded there too — so a restart between the commit and the close
runs the close then, once. The tab rule is `cancelled_closed`: no linger, because a child stopped
mid-turn is never at rest. Its writes and child slot go with its live state. A branch that carries
commits is kept and its pending landing's note says `branch … was kept and has N commit(s) to look
at`; the notice line and `task show` repeat it.

Who may: the task's root Session, named by its squad capability when it has one and otherwise by
the `session_id` it sends — which is refused (`session_actor_required`) when the root's conversation
does carry a capability, so naming a bound root's id cancels nothing — the dispatching Bot agent
(through `message_work(cancel: true, reason: …)` or `clawdline task cancel` from its running turn),
or the person through the console (local, or a paired device that may send). Anyone else is
`403 not_task_root`, with the root named. A verification gate's task is `409 gate_task_not_cancellable`. An ended task is
`409 task_already_terminal` with its `state`, except a resend under the Idempotency-Key that
cancelled it, which answers the same success with `replayed: true`; the CLI derives that key from
the task and the caller, so running the same cancel twice is one cancel. `clawdline task wait`
exits 5 for a cancelled task when nothing else failed.

## A dialog is the person's (2026-09-26)

Measured on 2026-09-26: a schedule with `permission_mode: full` opened Claude Code with
`--permission-mode bypassPermissions` on a machine that had never accepted that mode. Its first
screen was the bypass-permissions warning with "No, exit" under the highlight. The briefing rightly
typed nothing, then gave up at 90 seconds, settled `spawn_failed` and closed the tab — so the only
person allowed to answer the question never saw it, however many times they pressed Run.

Now the briefing stops on a dialog (two readings in a row) and leaves it:

- The task stays `spawning` with `awaiting_dialog_since` set, the tab stays open, and the protected
  credential remains in the task directory.
- The console draws the dialog's rows as buttons. `app.Inventory` opens the menu gate when the
  screen is a dialog by structure (a caret with no composer under it, `orchestrator.Choosing`);
  before, an unnumbered dialog drawn ahead of any registry entry read as `idle` with no buttons.
  The ordinary waiting push ("有人在等你回答", `docs/push.md`) tells the person, with the time the
  task has left.
- The beat watches the tab (`dialog.go`, `tendDialog`): a composer drawn means the person answered,
  and the briefing is typed once; the assistant gone from the tab, or the tab gone, ends the task
  `spawn_failed` saying so; still the dialog, nothing. The 4-minute clock does not judge it; the
  task's own timeout ends the wait.
- A daemon restart preserves the dialog wait. Before sending, the broker durably consumes the wait
  state. Only a typed refusal confirming that nothing was sent re-arms it. If the credential is
  unavailable when the composer opens, the task ends `spawn_failed` and can be dispatched again.

Nothing in this path ever answers a dialog: that stays the person's decision.

**A dialog after delivery is not an undelivered briefing (2026-11-15).** Two
unsigned children were closed by the four-minute spawn clock with a verdict
claiming their briefing had never been typed. Their native transcripts instead
contained the briefing, the child's opening response and a completed read of
`CHILD.md`; one had requested its acceptance shell command without receiving a
tool result. A menu before signed acceptance can therefore be a tool approval,
not an initial workspace dialog. The spawn clock now uses only positive terminal
absence or the broker's recorded `unbriefed` fact. A live unsigned child at a menu
keeps its original permissions and tab until the person answers, it exits, or its
existing task deadline expires. Nothing is approved, retyped or redispatched.
The exact historical menu text was not preserved, so it is not identified as a
specific permission request. Regression coverage advances the actual broker
clock past four minutes, then verifies signed acceptance, as well as the
unchanged task deadline and initial-dialog protections.

## What the protocol costs a child and a root (2026-09-26)

Measured on 2026-09-26 over a week of transcripts, cost-weighted with cache re-reads: a child spent
about 6% of its cost on protocol and a root about 10%. The parts cut, and where each went:

- **A child reads one file.** `CHILD.md` carries the task itself — title, kind, timeout, declared
  writes, deliverables and the instructions, fenced so their own headings and fences stay theirs
  (`brief.go`, `writeTask`). It was reading `task.json` after `CHILD.md`, 2.4 times a session on
  average (0.9% of its cost). `task.json` stays the daemon's source, rewritten from the admitted
  record at admission, and the briefing names it once as the copy the child need not read.
- **The shared protocol is read once (2026-10-02).** Everything every child is told alike — the
  rules, the verification budget, and what `symbols` and `leftovers` are for —
  is `clawdline guide child` (`orchestrator.ChildGuide`), which `CHILD.md` names by the daemon's
  own path. `CHILD.md` keeps the task, this task's paths, timeout, tab rule and house rules, the
  accept, notify, progress and finish commands, and the `result.json` template, so a child that
  never reads the guide can still finish. A one-word task's `CHILD.md` went from 8,664 to 5,432
  bytes (`TestTheFixedLaunchAdditionsAreMeasured`; the launch prompt's share is in
  `docs/personas.md`).
- **Child commands authenticate locally.** The first input names the task and its `CHILD.md`.
  Before opening the child, the daemon creates an exclusive, owner-protected credential in the
  task directory. The CLI reads it for acceptance, progress, notification, verification notes,
  gate submissions and result collection. On Unix the file is created as 0600 and sealed to 0400
  for verification gates. On Windows it has an owner-only protected DACL. The mode and ACL are
  local filesystem protections. A process already running with the same unrestricted OS identity
  can still access local task files.
- **Offline receipts.** `clawdline task accept` and `task progress` write private receipts when
  loopback is unavailable. `task finish` signs the unsigned draft and publishes the private result
  atomically. The broker still uses `X-Clawdline-Task-Secret` at the HTTP boundary. Already
  dispatched legacy tasks retain their existing environment, stdin and signed-draft compatibility.
  If a new task credential is missing, modified or revoked, use the original directory on the
  dispatching machine or dispatch a fresh task. Deleting the local credential revokes new requests
  while the holder of the orchestrator token retains the existing landing authority.
- **A root reads a compact view.** `clawdline task show <id>` prints state, verdict, the whole
  summary, leftover titles, the symbol count, verification, landing and checkout; `--json` is the
  daemon's whole answer. A root was reading the child's whole `result.json` (2.1%) and `task.json`
  (1.5%).
- **The completion notice is a pointer.** Its `body` says the task, how it ended, the facts that
  are this delivery's alone and the two commands; what to do about a leftover or a landing moved to
  the guide's §5 and §6. Every JSON key it carried is still there.

Sizes, from the same record on both sides (this change's own task, 3,072 bytes of instructions):

| | before | after |
|---|---|---|
| What a child reads to start | `CHILD.md` 9,061 + `task.json` 4,000 (read 2.4× on average) | `CHILD.md` 12,059 |
| Completion notice, plain success | 910 (body 337) | 825 (body 252) |
| Completion notice, empty branch and two leftovers | 1,753 (body 1,134) | 1,100 (body 513) |

## Independent work-gate checks (2026-09-28)

A verification-on Board cycle freezes acceptance criteria and a same-Project candidate commit
before the broker queues an internal `verification_gate` task. The broker admits a detached checkout
at that exact commit and tree, with read-only source and task root; only daemon-owned scratch paths
are writable. The checker returns optional bounded evidence over the task-secret-authenticated
`gate-evidence` endpoint and one typed `gate-result`. The evidence admission lock serializes the
capacity check and artifact write within a single daemon process. The daemon persists exact result
bytes before answering `202`, and collection validates them again before settling the task. Ordinary `task finish`,
direct `result.json`, a moved HEAD, a changed tree or status, and a missing read-only capability
cannot impersonate a PASS. An unavailable loopback has no writable-file fallback.

The coordinator creates durable queued rounds before dispatch, applies bounded backoff for 429,
allows one exact-origin broker respawn after spawn failure and one deterministic technical retry,
and reconciles after restart. A FAIL returns the maker to implementation with the finding; an
unverified `NEEDS_WORK` cannot open Merge. Three consecutive FAILs or exhausted technical attempts
create separate escalation kinds. A live parent Epic owner decides through the machine-authenticated
Agent route; an absent/offline owner falls back to the person, with a 900-second promotion grace
when an owner disappears later. Feedback delivery and notification are recorded separately from
authorization: accepted, executed, delivered, observed, and acknowledged are not interchangeable.
An override is reasoned, candidate-bound authority, never a checker PASS. The final Epic round
requires every child terminal and uses Reality Checker. See `docs/work-system-v2.md` §6.4a for the
Board projection and export/purge recovery.

## Callbacks: waiting without a turn (2026-10-06)

A root that deployed used to keep its turn open while the deploy ran, or end it and poll from later
turns; each poll reread its whole context. `POST /v1/orchestrator/callbacks`
(`clawdline callback --title "…" -- <command…>`, `internal/app/orchestrator/dispatchsvc/callback.go`) hands the
command to the daemon instead. The command's exit settles a task and opens the same notice a
finished child does, so the root ends its turn and is woken. A Bot can start a
callback on any active turn in any existing local directory. The command can
outlive the turn and its result wakes the originating Bot.

The caller declares `--intent wait` (the default) or `--intent heavy` when it starts the callback.
The task record, task views and `task show` carry that intent for agents and people. An automatic
`heavy --handoff` callback declares `heavy`. The Session list shows 🏗️ only when a heavy-intent
callback actually holds the `heavy_compile` lease in its running phase, with matching task and
conversation IDs. A queued heavy callback, a wait callback and an old callback with no recorded
intent have no heavy marker. Its hover and accessible name state what the icon means.

A callback is a task with no tab. **`Record.Callback` is what makes one**, never `kind`: only this
route sets it, and a dispatch naming `kind callback` is refused `bad_task`. It is `briefed` from the
moment it is recorded, holds no child slot (`childrenOf`), has its own caps (8 per root, 16 per
machine, `callback_capacity` 429), carries no claims and adds no work-unit edge. Like a running child, a
running callback keeps its root Session from closing (`child_task_running`, `live_descendant_task`).

Running it:

- **Start** is the `callback.start` outbox effect, recorded with the task. The command runs under
  `/bin/sh -c <wrapper> sh <argv…>` in its own process group, stdout and stderr appended to
  `<task dir>/output.log`. The wrapper writes `pid` and, when the command ends, `exit`. The
  environment is a fixed allowlist (PATH, HOME, locale, USER, LOGNAME, SHELL, TMPDIR, TERM) and never a
  credential.
- **`run.lock`** is flocked by the start and inherited by the command as fd 3, so "the lock is
  held" means "something of this run is alive", across a daemon restart.
- **`attempt`** is written and fsynced, with its directory, after the lock and before the exec. A
  recovery that finds it, with no exit status and the lock free, settles the task `failure` with
  the outcome unknown and **does not run the command again**. A deploy is never run twice by the
  daemon.
- **The lock is the fence between starting and settling**:
  - a start rereads the record after taking the lock and does not begin for a settled task;
  - the beat holds the lock while it settles "no exit status, lock free";
  - so a command never begins after its task told the root it ended.
- **Stop** is the `callback.stop` effect that a cancel or a timeout records with its settlement. It
  signals the group only when `getpgid(pid)` matches and either this process is the one waiting on
  it or the leader's kernel start time matches the recorded one within a second. A reused pid is
  never signalled.
- **Restart.** The beat settles a callback whose `exit` file exists, adopts one whose lock is
  still held, and leaves alone one whose start effect is still open. Only the daemon that
  recorded a callback, or one whose recorder is gone, settles it.

The verdict is the exit status (or signal) and duration, then as many of the last lines of
`output.log` as fit, keeping the last one; the notice line is
`callback <id> finished: <state> (<head>)`. `output.log` is capped at 8 MiB by keeping its newest
output, and the reclaim sweep removes a finished callback's files after 7 days
(`callback_files`). Windows refuses `501 no_callback_capability` until it can stop a process tree.

`tools/wait-hosted-console.sh <sha>` is written to be a callback's command: it waits until the
hosted console serves `<sha>` or later and then runs the CloudGate check
(`docs/hosted-console.md`).

## Milestone handoffs from sandboxed Sessions

`clawdline handoff --summary <file>` uploads the checked summary in the machine-authenticated
`POST /v1/orchestrator/handoffs` body as `summary`, with `milestone: true`. The daemon validates
it with the existing 6 KiB milestone rules, then publishes `handoff.md` and writes
`obligations.md` before opening the receiver. A scheduled Codex task's `full` permission mode
keeps ordinary commands in its workspace sandbox; requested exceptions go through native
Auto-review, rather than being suppressed before a reviewer can decide. The launch itself
does not make the sibling `handoffs` directory writable. Uploading avoids that filesystem
dependency without requesting an exception.

Callers that omit `summary` retain the prewritten-package protocol. An identical uploaded
summary may reuse an unpublished package after a retry; different contents are refused as
`handoff_package_conflict`. Storage failures return `handoff_package_unwritable` and open no
Session. Once the handoff has a durable record, its id replays that record without rewriting
files or opening or typing into a second receiver. `delivered` continues to mean that the first
line was typed, not that the receiver read or completed the work.

## Handoff package retention

A package under `<state dir>/handoffs/<id>` is removed 24 hours after its handoff ended
(`handoff.package_retention_seconds`; decided by the person on 2026-11-27). A handoff has ended
when it is `spawn_failed`, or `delivered` with no Board or Session-board transfer still pending
and, for a milestone handoff, a named receiver. The clock is the record's last write, which is
never earlier than the end. An hourly sweep off the beat (`SweepHandoffPackages`) removes at most
`handoff.package_sweep_rows` packages, records `package_removed_at` on the handoff with a
`handoff.package_removed` event, and logs removed, in-progress, recent and unknown counts. A
handoff still under way is never removed. A directory with no record, an unreadable record, a
record naming another directory, a name that is not a handoff id, or a symbolic link is kept
and counted unknown: nothing proves it ended. `GET /v1/orchestrator/handoffs` carries
`package_removed_at`, so a receiver that cites a file after that time can be told the package
is gone rather than reading a missing path as a fault.

## 還沒做（這一波刻意不做，或做不到）

- `landing-queue`。（`detached-tasks`、`handoffs`、`root-assignments`、`tasks/<id>/respawn`、`graphs`、`waits`、`coordinator/*` 都已經接上路由，見 `internal/daemon/orchestratorhttp/service.go`。）
- `/notify` 走 daemon 的 Web Push（`orchestrator_wiring.go` 設定 `Push:`），受 `notify_limit` 與 `rate_limited` 限制；只有 `Push` 沒接上時才回 `409 not_subscribed`（`Broker.Notify`）。
- messages 的 `Idempotency-Key` 是持久收據（`Broker.Relay` → `Store.ClaimReceipt`）：同 key 同 body 重播第一次的答案並帶 `Idempotent-Replayed: true`，同 key 不同 body 回 `idempotency_key_reused`；打字是 outbox effect，重啟後仍會補上。`images` 不支援：body 只有 `from_session`、`to_session`、`text`。
- 打字前不清 composer 裡的草稿（舊版 `TerminalComposerClear`）。實測看到：relay 的訊息把 child composer 裡一段
  未送出的草稿一起送了出去。
- `result.json.ready` 的收養沒有舊版的 30 秒觀察窗：marker 與 tmp 的 sha256 一致就收。
- whoami 只讀一次 inventory，沒有舊版的「兩次獨立讀取一致」。
- `sessions/<terminal>/complete` 不檢查 session 是否 `working`，也不去重（每次 `created:true`）。
- landing 的 `namesSameCommit` 前綴比對沒做；已落地的 target 不同一律 `landing_conflict`。Correction（`corrected_from`）已做，包含把錯誤的 `landed`／`incorporated` 更正回 `pending`（見〈Landing ledger 的字〉）。
- iTerm 分頁那條路有寫、**沒在這台機器上跑過**（驗收用 tmux，以免在使用者的 iTerm 開分頁）。
- 契約：inventory 本體是 map（原因見 `wire.go`），其他 body 都是 `api/v1/orchestrator.schema.json` 生成的型別。

## 自己跑一次

```bash
go build -o /tmp/x/clawdline ./cmd/clawdline
mkdir -p /tmp/x/dir && echo '{"terminal":"tmux"}' > /tmp/x/dir/config.json
CLAWDLINE_NEXT_PORT=7794 CLAWDLINE_NEXT_DIR=/tmp/x/dir /tmp/x/clawdline serve
OT=$(cat /tmp/x/dir/orchestrator-token)
# 1. whoami → 自己的 conversation id；2. inventory → generation 與 task_root
# 3. 把 task.json 寫到 <task_root>/<id>/，再 POST /v1/orchestrator/tasks {task_id, secret, inventory_generation}
```

第一次在一個新 repo 用 worktree 隔離時，Claude Code 會問那個 repo 要不要信任（worktree 的信任跟著主 repo）。
那是人的決定，broker 不會替人按；先在那個 repo 開一次 claude 回答它。

Session turn receipts accept a short summary with separate complete Git evidence.
See [Session delivery evidence](session-delivery.md) for the schema, adapter
responsibility, bounded validation, acknowledgements and safe retries.

## Bot work report close decisions

A worker sets `close` in `result.json` or `report-N.json`. A Root sets it
with `clawdline session report --close ready` or `--close keep --close-reason "…"`.
The broker preserves the decision and the exact keep reason in its durable
records. Older reports mean keep with an unstated reason. A child reports
ready when its side is complete and leaves the merge to the dispatcher.

The existing [automatic close sweep](session-closeability.md#automatic-close-after-bot-work-lands)
owns all automatic closes in this flow. A later report can replace a keep
decision. If landing is the only hold, set `"until":"landing"` in the report
or `--close-until landing` in the CLI. The same sweep re-evaluates after
integration, subject to dispatcher review, the grace period and safety proof.

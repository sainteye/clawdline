# Persistent Bot work through the existing broker

This module is an opt-in dispatch boundary, not a second task system. A Bot is
not a Session, terminal, human run, schedule or detached automation. Without a
source authority and result sink the typed entry point refuses work; a
dispatch that continues on completion also needs the completion callback. Mounting
HTTP/MCP tools, enabling the feature, native-provider acceptance, Cloud delivery
and release acceptance are separate host integration work.

## Host construction

Construct `orchestrator.NewAssistantAuthority(AssistantAuthorityOptions)` with
`Current func(context.Context, pa.BotKey) (AssistantCurrent, error)`, an
explicit `Clock func() time.Time` and `ResolveProject func(context.Context,
pa.ProjectSelection) (pa.ProjectResolution, error)`. The constructor returns
`(*AssistantAuthority, error)` and rejects a missing dependency.

`Current` must read the source machine's canonical registered Project, Bot,
Conversation, binding, active turn, feature/source access and dispatch policy.
It supplies `Fence`, `Source`, `Feature`, `BotName`, `BotAppearance`, `BotAgent`,
`ActiveTurnID`, `BindingRevoked`, `Project` (a current `pa.ProjectResolution`),
`DispatchAllowed`, `ProjectDispatchAllowed`, `ProjectDispatchAskable`,
`ApprovedProjects`, `AllowedClaims`, `AnyProjectFile`, `Assistant`,
`TimeoutMinutes`, `SharedSettings`, `DispatchAgents`, `Resolved` and `WorkOwner`;
the broker itself sets `BotRequestID`. None of these may be decoded
from model arguments or copied from a client-provided absolute directory.
`AllowedClaims` is an explicit list of exact relative files authorized by host
policy; `AnyProjectFile` instead admits any exact relative file inside the
Project, and the production dispatch policy sets it. Native read approval and
model prose do not establish this policy.

Assign the authority to `Broker.AssistantAuthority`. Construct
`projectassistant.NewWorkBridge(WorkBridgeOptions{Repository, Broker, Clock})`,
which returns `(*BrokerWorkBridge, error)`, then connect
`Broker.AssistantWorkChanged = bridge.Sync`. The callback has the exact type
`func(context.Context, orchestrator.AssistantWorkSnapshot) error`. A dispatch
with `ContinueOnCompletion` also requires `Broker.AssistantWorkCompleted`, of the
same type; without it the request is refused as `work_result_sink`.

Only the host calls
`authority.Issue(ctx, fence, operations, expiresAt)` to obtain a
`pa.AssistantExecutionActor`. Use a deadline from the host's registered runtime
turn policy; this module introduces no default TTL. Dispatch actors need
`pa.DispatchWork` and `pa.ReadWork`. A history reader can receive only
`pa.ReadWork`, including when the feature is disabled but readable data remains.
An independently issued pure ReadWork actor can also read/reconcile after the
execution binding is revoked. Source read authorization, current fence, HMAC
and expiry still apply. A mixed dispatch/read credential retains execution
checks and cannot silently become a history-only credential after revocation
or feature disable; the host must issue a separate pure history reader.

The HMAC key exists only in the authority instance. The signed credential binds
the source/Bot/Project/conversation/binding/generation, operations and expiry.
For an actor with dispatch authority it also binds the source's active turn at
issue time, so an old turn's credential cannot authorize the next turn within
the same execution binding. Every operation rechecks the current source facts;
revoked execution bindings, revoked/unreadable sources, stale generations and
disabled writes fail closed under the separate read/execution rules above.
Restart invalidates old credentials. A new current actor can still read a
historical task from the same Bot/Project/conversation.

`CapabilityID` is private credential material. Do not serialize the actor into
prompts, task files, public API responses or logs. `AssistantOwner`, stored as
`Record.assistant_owner`, contains only public provenance: the historical
fence, Bot name and appearance, turn, original command, request digest, target
Project, persona, `ContinueOnCompletion` and peer-dispatch attribution. It
grants no authority.

## Admission and ownership

`Broker.DispatchAssistant(ctx, pa.WorkRequest)` builds an in-memory draft from
host policy and enters the ordinary `Broker.Dispatch` pipeline. The internal
admission marker is unexported; JSON cannot select this door. Ordinary Session
dispatch still validates its root Session and Squad capability as before.
Replaying a Bot task through an ordinary dispatch request is refused.

The Bot door runs the existing broker claims validator and rejects traversal,
absolute paths, globs, directory claims, symlink components and, unless
`AnyProjectFile` is set, files outside the host's allowed list. An explicitly targeted investigation or a dispatch
with a completion callback may declare an empty list for read-only work. It
always selects `isolation: worktree`; the host chooses the canonical directory,
worker provider, permission ceiling and timeout. It retains inventory freshness,
rate admission, per-owner and machine child capacity, quota evidence, terminal
backpressure, durable task creation, worktree effects, ordinary worker launch,
collection and landing proofs. The existing per-owner child ceiling is also
applied per Bot; this adds no queue or new capacity constant.

Source authorization is checked again immediately before durable creation.
Once accepted, revocation prevents new work but does not erase the task or
claim that an already accepted external effect was cancelled. The Bot actor
has no landing, approve, claim, finish, Session-management or arbitrary-machine
operation. It can hand whole ownership to an independent Root (see "Opening a
Root" below); the Root, not the Bot, then integrates. Board changes still need the existing human/run authority.

`AssistantTaskID(command)` derives a stable UUID from source machine, Bot,
operation and idempotency key. It excludes the content hash intentionally:
reusing the command key with a different hash must conflict. The broker stores
the original command and `AssistantRequestHash(request)`, which independently
covers the historical fence, turn, claims and brief. Neither digest includes
the credential. Identical commands return one accepted task; changed payloads
conflict even if the caller leaves its claimed content hash unchanged.

## Opening a Root

Decided 2026-11-25 (the person, in the COO Bot's chat). An owned child cannot
integrate: its CHILD.md forbids push, merge and worktree commands, and the Bot
actor has no landing operation, so nobody on a Bot's line could legitimately
land work. A Bot therefore chooses per dispatch between a **child** (unchanged:
bounded work that returns a branch for review) and a **Root** (integration,
release, or a whole feature handed off end to end).

- **Tool shape.** `dispatch_work` takes `mode: "child" | "root"`, default
  child, rather than a second tool: the destination, persona, agent rules and
  idempotency key are the same, and a second tool would duplicate them. The
  mode travels in `pa.DispatchChoice.Mode` (omitted when empty, so every
  earlier request hash is unchanged). `claims` may be empty for a Root, and
  `continue_on_completion` is refused with it. `Broker.DispatchAssistant`
  refuses a non-empty mode, so a Root never silently becomes a child. Both
  `dispatch_work` and `work_status` return the resolved `agent`, `model`, and
  `effort` actually used after dispatch rules and daemon defaults (for both
  child tasks and Bot-opened Roots). The companion read-only `list_projects`
  tool returns registered repository Projects that the Bot may name in
  `dispatch_work.project`, obeying the same cross-Project permission rules and
  exposing full paths only when two registered Projects share a basename.
- **Idempotency.** `Broker.DispatchAssistantRoot` runs the same
  `checkAssistantRequest` source authority as a child, then calls the
  ordinary `OpenRootAssignment` with `request_id = AssistantTaskID(command)`.
  A retry replays that Root Assignment receipt and opens nothing; the same key
  with different content is `pa_idempotency_conflict`, because the request
  digest covers the `bot_owner` record including `AssistantRequestHash`.
- **Authority.** The host admits mode root only on a turn with the person's
  authority (`pa.PersonMessageIDs`: a turn they started, or any turn of the
  Bot's own chat they steered a message into) or, for a request card, a
  handoff-woken turn of the card's holder working on that card
  (`botRequestDispatchScope`). A local `message_bot` request can also open
  a Root when its stored exchange and source turn trace to a person's
  direct message. A Bot-only request answers `pa_scope_denied` with field
  `dispatch_root_origin`; a request from another machine stays refused.
  Amended 2026-11-29 by the person: a work report
  they joined could not open the Root they asked for in it, and they had to
  send the request again as its own turn. The same upgrade applies to
  `continue_on_completion`, a Board item named in a joined message, and
  dispatch into another Project. Tools bound when the turn opened (Lead
  controls, team charters, reactions) still follow the turn's origin. The destination rules are the
  child's: the Bot's own Project directly, another Project only through the
  existing permission card. No approval card is added for the Bot's own
  Project; the person sees the new Root Session open, as for a child.
- **Ownership record.** `RootAssignment.BotOwner` (`RootBotOwner`) records the
  Bot's fence, turn, command, request hash, display name, and optional
  request card and Board item. It is provenance, not parentage: the record
  still has no task, secret, timeout, result or landing. The bridge persists
  `AssistantRootLink(a)` as a work link in the Bot's chat, so the chat strip
  shows the Root like other work. The owning Bot's main chat holds the link
  for a peer-request worker. Its `task_id` is the Root Assignment id, and
  the dispatcher's original idempotency key can recover it with `work_status`.
- **Delivery notice.** `ReportSessionDeliveryWithEvidence` queues
  `bot.root.delivered` in the same append as the delivery receipt when the
  reporting terminal is an open, Bot-opened Root whose Bot has not been told.
  The handler calls `Broker.AssistantRootDelivered`; the host's
  `rootDelivered` writes the Root's summary as the link's result message and
  reuses the ordinary work-completion wake (`WakeWorkCompletion`, keyed on the
  Root id, so a replay queues no second turn), honouring the Bot's work review
  setting. On success the row records `bot_owner.delivered_at`; later reports
  from the same Root queue nothing, and a queued duplicate finishes as
  `bot_already_told`. It fires once per Root, not once per report.
- **Closing it.** Decided 2026-11-29, after a Bot could not close nine
  finished Roots it had opened (`close_not_yours` from
  `clawdline session close`, `source_not_found` from `clawdline send`, and
  `message_work` close accepting child tasks only). The person decided that
  the closeability audit, not the caller's relation to a Session, is what
  keeps work open: any agent on the machine may close a Session the audit
  proves `safe` (authority `self` for its own Session, `agent` otherwise),
  never forced, with the exact audit version it read, rechecked inside the
  terminal lane. The Epic owner, board Lead and Bot-owner exceptions are
  gone. A Bot closes a Root it opened with `message_work` `close: true`
  naming the Root Assignment id its work link carries; `report_round` and
  an idempotency key are optional (a missing round closes the current one).
  `Broker.AssistantCloseWork` falls back to the Root Assignment when no task
  has that id, checks the capability's fence against `bot_owner` (so a Bot
  closes only its own work through this tool), and calls
  `Broker.CloseBotRoot`, which is the ordinary agent close plus a check that
  the terminal still runs that Root, so the closure receipt lands on it.
  `close_blocked` is `pa_read_only` field `root_close_blocked`. To stop a still
  executing child or Bot-opened Root early, the Bot calls `message_work` with
  `cancel: true` and `reason` (mutually exclusive with `text` and `close`);
  calling `close: true` on an executing, unreported child returns
  `pa_work_still_executing` instead of a round mismatch.
- **Attached report files.** Both `clawdline task finish --report-file <path>`
  (or `report_files` in `result.json`) and `clawdline session report
  --report-file <path>` copy bounded UTF-8 text/markdown files into daemon
  storage (at most 8 files, 64 KiB each, 256 KiB total, base filenames only).
  `work_status` lists their metadata in `report_files`, and
  `work_status(task_id, report_file="<name>")` returns the verified UTF-8
  content of one explicitly attached file without granting filesystem access to
  worktrees or other paths.
- **Refusals are logged.** Every HTTP refusal and every refused Bot tool
  call writes one `refusal:` line to the daemon log with its code (and the
  route and caller kind, or the tool and field), so a permission rule can be
  checked against what actually fired.
- **The Bot's agent as a CLI caller.** Decided 2026-11-29 with the same
  incident: the Bot's agent runs `clawdline` commands with the machine
  credential and its own native session id in `CLAUDE_CODE_SESSION_ID` /
  `CODEX_THREAD_ID`, and no terminal row has that id. The Host keeps an
  in-memory registry (`projectassistanthost/agent_callers.go`): each owned
  provider open records the native session id with the Bot's key, name,
  agent, folder and the turn's own output tools, and the entry ends with the
  turn's work lifetime. `Broker.BotAgent` reads it; `Broker.LiveCaller` and
  `LiveRootCaller` fall back to it only after the terminal lookup answers
  `session_not_found`, and return a row with the Bot's name and no terminal
  id. Accepted on the caller side only: `clawdline send` (sender), notes
  (source, with an explicit `--target`), session to-dos, and
  `clawdline image send`, which with no `--target` sends the conversation
  and, for a Bot, shows the pictures through the turn's `send_file`.
  `clawdline dispatch` and `clawdline callback` (decided 2026-11-29, task
  d49ebeda) make the Bot their owner instead of a terminal. The broker
  routes a brief whose `root.session_id` is a running Bot agent's (and no
  live terminal's) to that turn's own `dispatch_work` through the
  registry entry (`AgentCaller.Dispatch`), with the CLI task id as the
  idempotency key: the same turn fence, person-authority and claims
  admission, Engine receipt, chat link and work-completion wake as the tool;
  the Bot's dispatch settings choose the agent and model, and the
  CLI's unused draft directory is removed. A callback's `AssistantOwner` is
  built from `AssistantAuthority`'s current view of the Bot key (queried
  through `HostContext` so the route's machine token verdict is never read by
  `projectAssistantSource` as a missing human `gate_proof`), with
  `continue_on_completion`, so no notice is typed and its end wakes the Bot's
  chat. Every active Bot turn can start a callback in any existing local
  directory. The provider process exports the current execution's binding ID
  to the CLI, which sends `bot_binding_id`. The broker checks it against the
  live turn's fence and execution lifetime (`bot_turn_ended` otherwise). A
  native conversation ID can survive a turn and cannot substitute for the
  active execution's binding. It records and uses the resolved
  working directory. Replaying a `task_id` checks matching caller, intent, and
  arguments, environment and timeout (`callback_conflict` otherwise). `clawdline dev install` invoked
  inside a Bot native shell (`CLAWDLINE_BOT_NATIVE_PROCESS=1`) hands off
  through this same callback path with `--intent heavy` (supporting `--task-id`
  and carrying the accepting daemon's fixed target env) so the build and daemon
  restart run detached from the Bot's native process group, survive the
  restart, and wake the Bot afterward. A turn that has ended answers
  `bot_turn_ended`; other Bot admission refusals are `bot_dispatch_refused`
  with code and field; an unknown conversation is still `root_unresolved`.
  Kept: anything that types
  into the caller or hands it a tab. `clawdline handoff` answers
  `sender_is_bot` and names `dispatch_work` in Root mode, because a handoff
  hands its receiver a tab. The browser route still refuses
  (`project-assistants-browser.md`); Board relays need the person's run, which
  a Bot turn does not have. An unknown conversation is refused as before.
- **The Root's brief.** The ordinary five-section Root Assignment brief
  (objective = title, scope = brief, constraints, references, acceptance) plus
  an `OPENED BY A BOT` section: who opened it, that it is nobody's child and
  works under the ordinary Root rules, and that `clawdline session report` is
  what tells the Bot.
- **Concurrency.** Several Roots may push `main`. The existing protection is
  enough for now: ordinary pushes only (never forced), the repository's
  pre-push hook, and re-fetch/merge on rejection. A merge queue is deferred
  until rejected pushes are observed to cost real time.
- **Review.** Review verdicts a Bot recorded stay displayed on its request
  card and are named in the Root's constraints; they are not enforced, as in
  the request card design.

Not built here: the roster's per-Bot count of open Roots and a request-card
row for a Root (the chat strip link covers the opening Bot); a merge queue.

## Receipts and recovery

The ownership split is explicit:

| Fact | Owner |
|---|---|
| Original `WorkRequest.Command` receipt, initially unknown | Runtime |
| `bridge-prepare-<task ID>` receipt before the first broker call | WorkBridge |
| Accepted task, isolated checkout intent, spawn, result and landing | Existing broker |
| `bridge-work-...` receipt, WorkLink, work event and one result message | WorkBridge/source Repository |

The original Runtime receipt is never used to reject the first Bridge call and
is never overwritten by the Bridge. The separate preparation receipt prevents
an unknown Bridge invocation without a broker task from being replayed after a
crash. A broker refusal remains inspectable; a new attempt uses a new command
rather than silently retrying an unknown one.

An accepted task can outlive a failed or missing WorkLink transaction.
`bridge.Status(ctx, currentActor, taskID)` re-reads broker facts and reconstructs
the persisted link and any result event. It never creates, respawns, resumes or
lands a task. `Broker.AssistantStatus` is the sanitized read projection before
source persistence. After Runtime returns `pa_outcome_unknown`, the host can
derive the task ID from the authenticated original command and call `Status`;
the command's Runtime receipt resource is a turn ID, not a task ID. Missing task
evidence is not permission to dispatch again.

After a successful Bridge return the Runtime writes no WorkLink of its own:
`finishDispatch` (`internal/app/projectassistant/runtime_events.go`) reads back
the link the Bridge persisted. The Bridge must not overwrite the original
Runtime command receipt.

## Results and reading

Every broker record mutation calls the opt-in result sink after its store
transaction commits. `Sync` re-reads current broker state before projecting, so
a delayed callback cannot overwrite a later landing with an earlier state.
Its source Repository mutation atomically stores the WorkLink, receipt and
events. A terminal result creates exactly one stable `work-result-<task ID>`
message. Later landing updates the link without creating another message or
incrementing unread. Work state changes are not trace messages.

| Durable broker fact | WorkLink state |
|---|---|
| Queued or spawning, not yet signed by the worker | accepted |
| Worker briefing/acceptance established | executing |
| Success | completed |
| Failure, cancelled or spawn failure | failed |
| Timeout or an unrecognized state | unknown |
| Verified landed or incorporated receipt | landed |

Completed does not imply landed. A failed source transaction leaves the broker
facts intact, logs that projection is pending without private error contents,
and can be repaired by `Status`. The host reconciles the result before delivering a completion callback. A Bot
whose work review setting is off only gets the terminal result published to
its chat and stays idle, unless the dispatch requested the callback.

### Waiting for dispatched work

Since 2026-11-23 every dispatched task is reviewed by default: the Bot's
`work_review` setting (Bot settings, "Take over dispatched work"; omitted means
on, readable and writable through the local API, Cloud and the phone) queues
one review turn for each task. Turned off, the result is only published.
`dispatch_work` with `continue_on_completion: true` still requests the turn
explicitly, whatever the setting, when answering the current request depends on
the worker's result. For a long build, test or
external wait, the brief gives the isolated work Session the command and
asks it to use the existing [command callback](broker.md#callbacks-waiting-without-a-turn-2026-10-06).
Once the dispatch is accepted, the Bot ends its turn. `work_status` is an
ordinary read; until 2026-11-29 a second read of a running task in the same
turn answered `work_completion_pending`.

Worker settlement records a `bot.work.completed` outbox effect in the same
transaction. Every terminal state — success, failure, timeout, cancellation and
`spawn_failed` — takes this one path: the effect reconciles the result and,
when the Bot reviews work or the dispatch requested it, queues at most one
review turn with a reference to the existing result message. The first moment
a Bot-owned task waits for a person (`waiting_for_person`, its briefing held at
a dialog) records `bot.work.waiting`, run right after the commit; it queues the
same single review turn without a quote, telling the Bot to tell the user what
the worker needs. There is no second wake path: both effects go through
`WakeWorkCompletion`, and its `runtime-work-completion-<taskID>` send receipt
is checked for existence, not content, so a task reviewed while waiting is not
reviewed again when it settles, and replay or restart queues nothing.

The review prompt says it is a report on dispatched work, not a new
instruction from the user, and names the task ID, title and state; the result
summary is the quoted message. In the Bot runtime queue, finished work-result
reviews and direct user messages are dequeued ahead of queued reminder turns
for other tasks (and are never blocked behind a future-scheduled routine run),
so a stalled task's reminder cannot delay another task's completed delivery.
For a clean read-only child with `auto_close: true` and `close.decision: "ready"`,
finishing the review turn (or the idle grace when `work_review` is off and
`continue_on_completion` is false) settles the task as `nothing_to_land` and
closes it automatically. Starting a new native session keeps the
Bot's dispatched work in the same conversation. An eligible review can use
the result summary without loading the previous native session's history.
The turn is a host notice and carries no user authorization until the person
steers a message into it (see Opening a Root). Since 2026-11-29 a review first
steers into a reply that is already running, under the person's steering
rules (`trySteerFollowUpLocked`): the Bot's reply-input choice, permission
cards, agent support and a just-ended reply all leave it queued, and joined it
ends `succeeded` with `joined_turn_id` and no prompt of its own. Its receipt
key is unchanged, so it is still told once. Joined into a person's reply, the
report shares that reply's authority, as the person chose. This is an
experiment: before it, every report waited for a turn of its own. A review turn
that dispatches again extends a chain. At the routine follow-up limit
(`bots.follow_up_chain`, 24) the host writes one notice in the chat under the
same receipt. The Bot reply uses the ordinary conversation queue. The task ID keys its send receipt, so a retry of callback delivery
does not launch the worker or queue another Bot turn. The broker's existing
outbox recovery handles interrupted delivery. An unstarted follow-up survives a
daemon restart; an interrupted model prompt is never sent again automatically.
A conversation reset, a forgotten task source or a cancelled originating turn
prevents the quoted result from starting a follow-up. The turn that dispatched
a worker anchors its work card. The worker's latest report has its own creation
event. After an unrelated memory entry is deleted, the owning Bot may review a
report created after that deletion in the same conversation. The task, round,
result message and originating execution must agree. The host checks this at
admission and execution, including restart. A reply still using the old memory
cannot absorb the report. It stays queued for a filtered session. This leaves
ordinary historical quotes, old reports and forgotten source material blocked.

At the assistant boundary, the broker's known `over_capacity` refusal becomes
`pa_capacity_full` with the original retry-after metadata. Its raw diagnostic
sentence is not transported as assistant product copy. This mapping does not
turn a durable unknown preparation into permission to retry: subsequent calls
with that same intent remain unknown unless existing broker facts are recovered.
Localized presentation and the production HTTP/tool envelope remain host work.

Historical reads compare the task's source/Bot/Project/conversation, not the
old binding/generation against the new execution. The reading actor itself must
be current, unexpired and authorized. A task-only link has an empty
`BoardItemID`; no new task navigation URL is invented. The host can expose its
sanitized WorkLink/task ID or connect an existing Board ID when one exists.

## Source adaptation

The structural reference is Codync revision
`234219cef2d3f991f0f7225ba89e3c99cdd34177`, specifically
`host/src/chat/outbox.rs` (`call`/`deliver`),
`host/src/agent/bot/cmd.rs` (`Cmd::SendToUser`) and
`host/src/agent/bot/queue.rs` (`on_cmd`). Their host-owned Bot command/result
boundary and explicit visible-message delivery inform this Go boundary.
This implementation uses the Clawdline broker and transactional source facts;
it does not copy Electron IPC, the upstream host, unbounded channels or an
additional task store. No upstream source text was copied into this module.
The foundation's Apache-2.0 license, NOTICE and derivation record under
`third_party/codync/` remain unchanged.

## Verification and removal

`TestAssistantBroker*` crosses the actual broker entry using empty temporary
SQLite/task directories and real temporary Git repositories/worktrees, with
worker launch replaced before any provider/model call. It covers independent
ownership, durable-before-launch, accepted/executing/completed/landed states,
credential privacy, forged/expired/revoked/cross-scope actors, stale turns and
generations, exact claims, symlinks, per-Bot/machine capacity, terminal
backpressure, late revocation, restart recovery and ordinary Session/Squad
admission. `TestWorkBridge*` covers the Runtime receipt boundary, persisted
links, source-transaction failure, recovery, conflicting payloads, unknown
preparation and one visible result through landing. Source-store semantics
use a Repository port fake in these tests; final cross-module SQLite-store and
native/MCP/Cloud acceptance belong to host integration.

To remove this module, delete the four new Go files and this document, remove
the `AssistantAuthority`, `AssistantWorkChanged` and `assistantMu` fields plus
the post-commit callback from `broker.go`, the `AssistantOwner` field from
`record.go`, the private assistant draft wrapper/branch from `draft.go`, the
typed admission/replay/recheck/per-Bot-capacity additions from `dispatch.go`,
and the Bot-owned briefing branch from `brief.go`. Remove the host constructor
and callback wiring separately. Restore only those additions, preserving other
work in the files. No changes to `lines.go`, `notice.go` or `observe.go` were
needed: a Bot has no fabricated Session line/terminal notice, and durable task
facts plus the source callback/Status carry its result. Keep broker rows,
feature data tables and exports; removing code never deletes Bot data.

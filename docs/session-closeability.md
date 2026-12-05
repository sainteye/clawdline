> **Retired Swift-generation record (through 2026-09-19):** The product reasoning is preserved, but Swift/AppKit/iTerm implementation details, source paths, route inventory, port 7717, `/tmp/.clawdline`, and claims about the running Mac app do not describe the Go daemon. References to unavailable retired files are rendered as code instead of live links.
<!-- clawdline-doc: kind=record audience=both -->

**Current Go daemon (2026-09-29):** An idle Session is `safe` when its process identity and
inventory are current and exact, its assigned Board items and both kinds of to-dos are settled,
and neither the broker nor the Session records unfinished work. `GET /v1/sessions` projects this
from the read-only legacy snapshot and Go records (`internal/transport/http/sessions.go`).
`POST /v1/sessions/:id/close` and `/archive` read the same projection and accept an optional
`expected_closeability_version`; a changed reading is refused. The legacy closure attestation
has no writer in the Go daemon and is no longer required. A Session completion report alone
does not close a Session. Unknown identity, unreadable records, active work, or an explicit
Session debt still prevent ordinary close. A fresh, idle Codex process with `no_record` binding,
an exact PID and start time, and no obligations can close before its first message; unreadable
or ambiguous bindings cannot. The design below documents the retired Swift policy,
including its attestation route, and is retained as historical evidence.
The Go version covers the sorted reason set, including Board and TODO IDs, so a new obligation
invalidates a previously displayed forced-close decision even when both readings are `blocked`.

# Session closeability and Status vNext

Status: phases 1–3 shipped — the projection, the closure attestation, and the compare-and-swap on
close. Phase 4's targeted audit and phase 5's durable audit history are not built; the reasons why
are at the end. This extends existing Session status. It does not replace terminal state, the
`work_state` vocabulary, or the close route's `lost_if_closed` loss gate, all of which still apply
underneath it.

## The missing distinction

Clawdline already has `work_complete`, and it already has a fail-closed `lost_if_closed` check.
They answer narrower questions:

- `work_complete` proves that one process-bound child task has a machine-verified target landing.
- `lost_if_closed` sees live descendants and waits at the instant a close is requested.

Neither proves that a root Session's full responsibility graph is clear. A root can have direct
shared-tree work, a pending landing, an unacknowledged handoff, an external deployment or a user
decision without a child task. This is why idle correctly falls back to `unknown`, why `ready`
cannot mean closeable, and why ordinary roots almost never reach `work_complete`.

Three existing axes stay separate, and this adds a fourth:

- terminal `state`: what the pane is doing now;
- `work_state`: what action a person should take now;
- `owed`: a durable decision or obligation still owed;
- `closeability`: whether this Session can end.

## The projection

Every Session row on `GET /v1/sessions` and `GET /v1/orchestrator/sessions` carries the full
object. Bearings is intentionally reduced and uses the distinctly typed key
`closeability_state` plus `closeability_counts`; the same key never changes type across routes.

```json
{
  "closeability": {
    "state": "blocked",
    "reasons": [{"code": "pending_landing_owned", "kind": "obligation",
                 "subject_kind": "task", "subject_id": "…",
                 "mover": {"kind": "session", "self": true, "person_needed": false}}],
    "mover": {"kind": "session", "self": true, "person_needed": false},
    "observed_at": 1788005803,
    "session_generation": 63,
    "activity_generation": 42,
    "obligation_generation": 91,
    "version": "cl1_2f9a4c31d0be5a7788c1e6b04d3f9021",
    "provenance": ["broker"],
    "attestation_id": null,
    "source": {"provenance": "session_watch", "freshness": "current",
               "observed_at": 1788005790, "max_age_seconds": 45}
  }
}
```

Each value has one action:

- `blocked`: the broker sees a positive obligation; do not close.
- `needs_attestation`: broker blockers are clear, but local or external work is not broker
  observable; obtain an attestation about that exact Session.
- `safe`: broker blockers are clear and a fresh closure attestation is bound to the exact current
  process; the close button may proceed.
- `unknown`: evidence is stale, missing or ambiguous; refresh/audit and fail closed.

`ready` means able to accept work. `safe` means able to end. They are independent. Legacy
`work_complete` stays on the wire and still means task landing rather than root closeability.

### Doubt outranks the list

`unknown` outranks `blocked`, and that ordering is the point. A stale, missing or ambiguous source
does not merely add a row to the obligation list — it makes the list's *completeness* unknown, and
a reader handed an incomplete list reads it as a checklist. So the projection reports the doubt as
the headline and keeps the positive obligations it did see underneath it, rather than presenting a
confident short list of two things to do. Nothing doubtful can pass through `safe`.

### The reason vocabulary

Closed, and grouped by `kind`, because the three groups have three different next actions.

| kind | codes |
| --- | --- |
| `obligation` | `terminal_working`, `terminal_waiting_you`, `own_task_unfinished`, `live_descendant_task`, `task_without_result`, `pending_landing_owned`, `coordination_wait_owned`, `coordination_wait_waiting`, `open_handoff`, `completion_undelivered`, `owed_decision`, `dirty_isolated_worktree`, `touched_claims_without_closure` |
| `evidence` | `terminal_unreadable`, `session_inventory_stale`, `session_inventory_missing`, `session_identity_unbound`, `session_identity_ambiguous` |
| `attestation` | `attestation_missing`, `attestation_superseded` |

Any `evidence` reason forces `unknown`. Any `obligation` reason with no `evidence` reason forces
`blocked`. `attestation` reasons appear only when nothing else is outstanding.

`terminal_unreadable` means no positive terminal state was available for that row. A terminal
listing can still be complete and its process identity can still be exact: the list's screen
sampler may not yet have captured that row, a capture may have failed, or a captured screen may
not contain a recognizable state. These cases must remain unknown until a readable state is
observed. The sampler gives a row awaiting its first eligible capture priority over refreshing
earlier rows, so a slow source cannot indefinitely hide later rows in inventory order.

Every reason names a `mover` — `session` (with `self: true` when it is this one), `person`, `task`
or `broker`. When every outstanding reason points at the same mover, the projection lifts it to
the top-level `mover` field, which is what a UI can put on one line. Several movers is reported as
`null`, because "three different people have to do three different things" is the answer and a
headline naming one of them would be a wrong one.

## Broker-owned evidence

Projected from the current registries rather than stored as a second truth, and from **records
only**: a worktree is dirty because a reading wrote that down, and a claim was touched because the
terminal-state audit said so at the time. Nothing here stats a filesystem or reads a screen at
projection time. A list response settles the obligation clock and copies the task, wait, handoff,
self-state and attestation records once; every row in that response projects from the same
immutable registry snapshot.

- terminal working, waiting or unreadable;
- a task this exact process is executing, still unfinished (`own_task_unfinished`);
- live descendant or attached task;
- a terminal task with no verified result and no summary — a child that died without reporting;
- pending landing and post-delivery worktree/claim closure belong to the dispatching root; an
  executor carries only `own_task_unfinished` while its task is live and is never told to land;
- coordination wait as owner or waiter;
- open handoff;
- an outbound completion delivery not yet acknowledged, dead-lettered included;
- a non-empty `owed` debt;
- a dirty isolated worktree, or claims the audit found touched, with no **settled** landing
  decision recorded — `landed`, `abandoned` or `nothing_to_land`, which is `LandingState.isSettled`
  and not a fourth spelling of it. This read `landed || abandoned` until 2026-09-06, so a delivery
  correctly closed as having written nothing kept both of these rows for ever: no state could clear
  them, because the state it had was not on the list;
- stale (incomplete or older than 45 seconds) or missing Session inventory, an unbound process
  identity, or anything but exactly one inventory row resolving to this exact (assistant,
  conversation) pair.

### The two clocks

`activity_generation` is per terminal. It advances when a terminal is observed *entering* working
or waiting — a new turn — and not for a changed live line inside one turn. It is never reset when
the process in a terminal changes: a counter that is never reused cannot make an old attestation
match a new process by arithmetic, and the full identity comparison refuses that case anyway.

`obligation_generation` is machine-wide and advances only when the *content* of the obligation
evidence above changes, measured as a SHA-256 fingerprint over exactly the fields the projection
reads. It is settled at one choke point, the registry save. Bumping on every write instead would
invalidate an attestation with the very save that stored it, and would make the clock a
measurement of how busy the machine is rather than of whether anything owed changed.

Both are persisted with the registry, so a restart neither invents a tick nor loses one: the first
save after a restart recomputes the same fingerprint over the same records and finds it unchanged,
which is what lets an attestation written before the restart survive it.

### The CAS token

`version` is opaque. Clients compare it; they do not construct or parse it. It is a SHA-256 digest
over the exact process identity, both clocks, and the resulting state.

It deliberately does **not** cover the SessionWatch scan generation. That advances on its own every
few seconds, and a token nobody could hold still long enough to send would make every close a race
rather than proving anything. Scan freshness reaches the reader as `source.freshness`, the
inventory's own `source.observed_at`, and the published `source.max_age_seconds`. Incomplete,
missing, future-dated or older evidence becomes `unknown`, which no close accepts.

## Evidence the broker cannot observe

The broker cannot prove ownership of shared-tree hunks, unregistered local todos, repo-external
artifacts and deployments, user decisions not written to `owed`, or whether direct root work covers
the whole request. `POST /v1/orchestrator/sessions/:id/closure` is where that is answered — see
`api.md` for the request contract.

Before that attestation, the same route family now exposes one exact Board-accountability read.
It joins the Session's direct Board relations with descendant tasks' explicit `workItemId` values
and exact child-Session relations,
pins every item scope and produces the only `audit_id` accepted when that set is non-empty. This
does not let closure declare a card complete: the inventory passes only when existing Board and
broker facts already show a settled result, accepted transfer, settled agent detail, or a current
assistant delivery with enough next-action text for takeover. Open spans, live children and
pending transfers and missing referenced item identities fail closed. Its digest is part of the
opaque closeability version, so a Board change after attestation invalidates the final close CAS.
Board OFF preserves retained history without adding this Board-only gate.

The route is authorized by the machine orchestrator token. Its record is bound to the exact
target terminal, assistant, PID/start and conversation, and to one observed turn through
`activity_generation` rather than through the race-prone requirement that SessionWatch display
`working` in the same millisecond. That binding names what the assertion is about; it does not
authenticate which human or process holding the machine token authored it. Operationally, ask the
target Session for its account before the credential holder posts it. The route rereads the real
terminal and inventory after recording, and only that broker merge may output `safe`.

## Closing

`POST /v1/sessions/:id/end` accepts `expected_closeability_version`, copied from the projection's
opaque token. The broker recomputes at the close:

- matching version and still `safe`: the close proceeds;
- any other state or a moved version: `409 close_not_proven` with the whole projection, reasons
  included;
- `accept_loss: true` remains the explicit human override for a positive `lost_if_closed` victim
  list, and nothing more. It cannot override stale or ambiguous evidence, `needs_attestation`,
  `unknown`, or a superseded attestation — those produce no victim list, and accepting a loss
  nobody can enumerate is not consent.

Omitting the field leaves every existing client exactly where it was. Consequently the proof
protects clients that opt in; an older client or script that omits it retains only the prior
`lost_if_closed` protection.

A closed Session disappears from the live inventory. There is deliberately no live `closed` state
and no permanent record of one; what remains is the bounded `session.end` audit row.

### Closing a Session on purpose

1. Read the row. `safe` and the close is one press with its `version` attached.
2. `blocked`: work the `reasons` list. Each names its subject id and the one thing that moves it —
   land or abandon the landing, release the wait, acknowledge the completion, clear the debt,
   let the child finish.
3. `needs_attestation`: ask that exact Session to account for its local work, then use the machine
   credential to `POST …/closure` with the row's `activity_generation`. The stored subject binding
   is exact; the HTTP credential does not prove who supplied the account.
4. `unknown`: do not close. Take a fresh reading; if it persists, the `reasons` say whether the
   inventory was incomplete, the identity unbound, or two rows are claiming one conversation.
5. Repeat the close with the version from the projection you just read. A refusal is not a retry
   loop: `close_not_proven` carries the current state, and that state is the next thing to work.

## What the machine now takes off this list by itself

**A lock that only ever tightens is not a lock, it is a ratchet.** Every obligation above is added
by a record and removed by a record, and for the landing rows the only thing that ever wrote the
removing record was a person calling `POST /v1/orchestrator/tasks/:id/landing` with this machine's
credential. So `pending_landing_owned` went up and never came down: on 2026-09-06 one root's card
read “21 obligations remain” — twelve pending landings and nine touched-claim rows, from twelve children
that had all reached `success` and whose records nobody had ever closed.

The broker now closes what it can prove by itself, and nothing else. A periodic sweep asks git two
questions and writes only what each one answers:

- **the delivery reached the target** — its head is contained by `refs/heads/<target>` — which
  closes the record through the same verified path the HTTP route takes, and stays the two-check
  landing;
- **nothing of a shared-checkout task's declared write set was outstanding** — every claimed path
  resolving to something git can see, unmodified in its project directory, and identical to
  `refs/heads/<target>`, on two readings five minutes apart — which closes the record carrying no
  verification field at all, so it can never become `work_complete`.

`docs/landing.md` has the full predicate and the bounds it runs under. **The measurement it also
has is not a property of the registry**, which is the correction this paragraph needed: how many of
those twenty-one obligations fall away depends on the registry snapshot *and* on what the shared
checkout looked like at the moment the question was asked, and only the first of those holds still.
Two recomputations of the same snapshot ninety minutes apart on 2026-09-06 answered thirteen and
five, because four of the tasks' claimed files were being edited in between. So the sentence that
survives is the one without a number in it: what the sweep takes off this list is every obligation
whose closure it can prove, and what stays is every one that needs a person.

**What does not change is where the projection reads from.** It still reads **records only** — no
filesystem is stat'd and no screen is read at projection time. The sweep is a separate writer that
happens to write the records the projection reads, on its own clock, off the main queue and outside
the registry lock; a projection has never been able to close anything and still cannot.

**And what the machine still refuses.** A settled record never moves. `abandoned` is a sentence
about somebody giving up, and no machine can observe it. A repository git will not answer for is
skipped rather than read as *nothing landed*. Every other obligation code on the list above —
`coordination_wait_owned`, `open_handoff`, `owed_decision`, `completion_undelivered` — is untouched
by this and is still cleared the way it always was.

## Deep status audit

The current command is a prompt fan-out, not a durable broker audit. The projection above is the
first step of replacing it: `work_reason`, provenance and source freshness/generation are now on
Session rows and in Bearings, so an `unknown` row can be explained without waking anybody.

Not built, on purpose: idempotent targeted audits with a durable run record
(`running | complete | partial | expired`) and per-target state
(`pending | responded | unreachable | timeout | stale | contradiction`). The design note this page
carried says why, and it still holds — do not build a durable audit engine before the projection
can explain today's `unknown` rows. `audit_id` is accepted on the closure route so that the
correlation exists when the audit does. Audits collect evidence; they do not auto-dispatch,
auto-land, auto-close or decide for the user.

## UI

The Session row draws `work_state` and a separate closeability badge — safe to close, N
obligations remain, waiting for session attestation, closeability unknown. The close confirmation
lists the typed reasons with their subjects and movers beside the existing `lost_if_closed` list.

The browser re-decides the state from the frame rather than printing what it was sent: `safe` has
positive preconditions (a current reading, an attestation id, a version, no reason left standing,
and a row this page is not drawing as working, waiting or unreadable) and everything else falls to
`unknown`, which no close accepts. `unknown` carries no icon, for the same reason the work-state
vocabulary gives its absence none.

## Delivery phases

1. **Shipped.** Projection: typed reasons, provenance and generations on the read routes.
2. **Shipped.** Closure attestation and closeability computation.
3. **Shipped.** CAS-bound close route and UI badge.
4. Idempotent targeted deep audit.
5. Durable audit history only if operational evidence shows it is needed.

## A Session's own close takes effect when its turn ends

`clawdline session close` (`POST /v1/work/v2/agent/sessions/<terminal>/close`) is run by the agent
from inside its own turn, so its terminal reads `working` and `terminal_working` (mover: this
session) blocked it every time; observed 2026-10-02 against the daemon built from 37b403d8. Now,
when the caller is the Session itself and that is the **only** reason, the route records the request
and answers `202 {"ok":true,"action":"close_scheduled","id":"<terminal>"}` with a
`session.close_scheduled` event. Any other blocker is still `close_blocked` with every reason; an
unknown closeability is still refused; `force` is still refused; an Epic owner closing a Feature
Root is never scheduled — it closes only an idle Session. `--dry-run` prints that the only thing
left is this turn and exits 0.

The broker's beat (`StartBroker`, every 5 s) sweeps the waiting requests
(`internal/transport/http/agent_close_schedule.go`). Each pass re-runs the full agent audit
(`agentAuditClose`: the list's closeability, unacknowledged completions, children and worktrees):

- still only its turn: it keeps waiting;
- `safe`: it closes through the same `Close(ctx, terminal, false)` as the immediate route and records
  `session.closed`;
- the pane holds another conversation, the Session is gone, or anything else blocks it: the request
  is dropped with `session.close_schedule_dropped` naming why and the reasons;
- the inventory did not complete: no answer either way, it waits.

Bounds (limits N71): one request per terminal (a repeat answers the same 202 and adds nothing), 16
waiting at once (the 17th is refused `429 close_schedule_full`), and 15 minutes of waiting, after
which a still-working terminal's request is dropped `expired`. The requests live in memory: a daemon
restart drops them, and the agent or the person runs the close again.

## Automatic close after Bot work lands

`dispatch_work` accepts `auto_close`, which defaults to true, including on
older dispatch records. Pass false to leave a work Session open for continued
conversation. Both child tasks and independently owned Bot Roots keep the
choice in their durable dispatch records. Ordinary Sessions and non-Bot Roots
do not enter this sweep.

Each authenticated report can request `"close":{"decision":"ready"}` or
`"close":{"decision":"keep","reason":"…"}`. A missing decision means keep
with the localized reason “not stated.” The Bot receives the decision in its
work report, and the Session list shows why a Session was kept. An explicit
keep remains in effect until a newer report replaces it. A keep that also
specifies `"until":"landing"` authorizes re-evaluation once the required
integration is proved. The reason stays verbatim. The daemon never infers
permission from the wording of a reason.

A child needs a successful report, a settled dispatcher review and a broker
landing on the Project repository's primary checkout branch. An integrated round can
settle after the exact dispatcher's
review turn succeeds, or after the Bot has opted out of review and the dispatch
did not request one. A pending correction, failed or unreadable review, or
expired review keeps the Session open. A ready worker leaves merging to its
dispatcher. Recording the landing makes the worker eligible for the same
automatic close sweep. A successful, integrated review round settles through
the existing broker path, without a `message_work close` call.

A Root needs a current `clawdline session report`, delivery to the opening Bot
and a settled review. A missing-report reminder leaves the link
actionable and the close decision unknown. A Root can name its full commit with
`clawdline session report --summary "…" --close ready --landed-commit <full SHA>` from the
clean delivery checkout. The daemon also accepts the Git head and checkout in
structured delivery evidence or an exact Board landing recorded for the
assignment and conversation. A summary alone supplies no Git identity. Both
the live checkout and the reported checkout must belong to the Project and
have clean heads integrated into the primary checkout branch. A newer run or a
replaced execution invalidates a
report. A pending Board acceptance also keeps the Session open.

Transcript and screen reads renew a two-minute lease for their Session. The
daemon checks native tmux attachment and active Cloud terminal watches. When
Cloud is connected, it also accepts a relay receipt from the last two
minutes showing zero subscribers to the target Session's rich row. The
same receipt is used for relay and direct-capable Cloud details, which hold
that subscription while open. When an eligible Session's rich-row receipt is
missing or older than two minutes while viewers are connected, the close path
requests one fresh rich-row publication outside the terminal write lane and
waits briefly for its relay receipt before rechecking inside the lane. A fresh
machine-wide receipt of zero viewers still suffices when there is no direct
carrier. A reconnect or missing or expired evidence keeps the Session open
until evidence returns. The viewer book holds 256 leases and treats overflow
as an unknown audience for the lease interval.

A Gemini or Grok worker is a protocol-owned conversation. Its Host lists it by
its exact Session ID and conversation, and that pair is its identity even after
a daemon restart or an inactivity stop leaves it without a native process; a
missing PID or kernel start is not `session_identity_unbound` for it. It has no
terminal a client can attach to, so the owned Host answers the terminal-viewer
question with a known absence, and the console transcript lease and the Cloud
receipt remain the viewer checks. A row the Host does not list stays unknown.

After a task change or Root report, one coalesced check can run on the existing
broker beat, normally every five seconds. The fallback checks once per minute.
Both paths honor a two-minute grace from the current report and, for children,
from the landing receipt. This gives the dispatcher or viewer time for a
follow-up. The fallback also requires two minutes of known inactivity. The first pass after a daemon restart waits two minutes for viewers
to renew. Each pass rotates through candidates and attempts at most one,
off the request path. Git runs only for the selected candidate, after the
cheap filters. The guarded close rereads the audit and its version inside the
terminal lane, checks current Git ancestry and checkout state, and reads
viewer evidence again before using the ordinary non-force close.

The audit log records `session.auto_close_started`, `session.auto_closed`,
or `session.auto_close_refused` with the work ID and reason. A refusal uses a
stable code in the report or a durable Bot chat follow-up. Repeated checks
of the same report and blocker do not produce another message or a model turn.
A restart
reconstructs candidates from durable task, report and landing records. It
can retry the same verified execution or leave a missing or changed execution
alone. The close leaves checkout removal to the ownership and occupancy rules
in [worktree cleanup](worktrees.md). The broker only removes Bot child
checkouts it can prove landed on `main` and clean, and asks Git to remove
them without force. Root checkouts keep their existing owner-record audit.

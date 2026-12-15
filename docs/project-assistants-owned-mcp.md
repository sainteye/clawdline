# Owned Bot tools over MCP

A Bot's ACP session receives its captured fixed instructions and one private
loopback MCP endpoint. The endpoint calls the existing Host functions for
`send_message`, `dispatch_work`, `work_status` and `message_work`. It does not create another
actor registry, broker, receipt store or model provider. This follows the pinned
Codync host-owned chat-tool boundary; the Go host retains Clawdline's existing
Project, claims, worktree and durable-result authority.

## Execution and authority

`Host` puts its private `NativeTools` functions in the internal `OpenRequest`.
The field is excluded from JSON. Every function captures the actual execution
fence and active turn, checks the current source/feature/revocation state, and
uses the existing engine and broker bridge. The model supplies operation data,
never a Bot/Project identity, actor, human approval or machine credential.

For a read-only child task in its own repository Project, the Bot sends
`claims: []`, omits `project`, and describes the no-write scope in the brief.
This works in direct user, local Bot request, Bot reply and work review turns
that already allow dispatch. The result returns to the dispatching Bot's main
chat, including when automatic work review is off. In local request, reply and
review turns, an explicit name or path that resolves to the Bot's own Project
works the same way. A direct user turn is required to name a different
Project (the cross-Project card). Linking a Board item and requesting
`continue_on_completion` work on any turn.

During a direct user turn, the designated Lead can set `project` on
`dispatch_work` to a unique registered repository folder name or absolute
registered path on this machine. The Host resolves it through the same
Project registry used by Bot setup. The Broker rechecks the canonical
destination before recording the task, checks claims relative to that
repository, and starts a new isolated Session there. Investigations can
declare an empty write set with `claims: []` and describe the investigation
scope in the brief. The work receipt and result belong to the source Bot
conversation. The destination is included in the durable task provenance
and idempotency hash.

Any other Bot with a dispatch policy (allowed, timeout above zero) may set
`project` too, but it first asks the person. The Host shows a
`dispatch_project` permission card in that Bot's chat naming the Bot, the
destination folder, the Session title and the claims, with three choices:
allow this time, always allow this Bot → Project, or decline. No Bot
permission mode answers this card automatically. The turn waits on the card;
an expired or abandoned card never dispatches. The card ID is derived from
the turn and the model's idempotency key, so a resent call reads the same
card's stored answer instead of asking again: allowed reaches the normal
receipt replay, declined stays `pa_declined`, expired stays `pa_expired`.

Always allow saves one exact Bot-to-Project rule in
`project_assistant_dispatch_rules` before the dispatch it allows. The rule is
listed and removed on the existing saved-permission-rules settings surface
(`GET`/`DELETE` of the Bot's rules), as
`clawdline-dispatch-project:<project id> <folder>`; at most
`capacity.MaximumBotDispatchRules` are kept. Only the person's answer or a
saved rule puts a destination in `AssistantCurrent.ApprovedProjects`; the
Broker still rechecks the destination and claims before recording the task.

A card can be raised only on a turn the person started by talking to the Bot.
Turns from another Bot, a room, the Network or a routine are refused with
field `dispatch_project_direct`, telling the Bot to ask the person to talk to
it directly. Saved rules deliberately do not apply to those turns either.
The lead keeps its direct route and is never asked.

`dispatch_work` also takes optional `kind`, `agent`, `model` and `effort`. The broker resolves
them against the machine's Bots settings: explicit `agent`/`model`/`effort`, then the first
available agent of the rule whose kind matches, then Claude Code. A wrong value is refused with
`pa_invalid` and field `dispatch_agent`, `dispatch_effort` or `dispatch_model`; the failure's
`allowed` lists the accepted values. These are still checked against source-owned facts (installed
agents and their launcher vocabularies), so a model argument cannot name an agent this machine
cannot run. See `docs/bots.md`, Bots settings.

`dispatch_work` also takes an optional `mode`, `child` (the default) or `root`. `root` opens an
independently owned Root Session for integration, release or a whole feature handed off end to
end: it may merge, push, deploy and record landings under the repository's ordinary rules, and it
is nobody's child. Only a turn with the person's authority (a direct message, a room assignment, or
a local Bot request with a verified chain to the user) may open a Root; its claims may be empty and
`continue_on_completion` is not used.

Any Bot that may dispatch can also set `persona` on `dispatch_work`, with or
without `project`, to start the work Session with a Session persona
(`docs/personas.md`). The MCP layer only carries the id: the Broker admits it
with the same `admitPersona` rule as every other dispatch, so a built-in id
from `persona.IDs()` or a namespaced custom id from the Squad page is
accepted, and anything else is refused as `pa_invalid` with field `persona`
before any preparation receipt is written. That refusal, and the tool's
description, list the built-in ids generated from `persona.IDs()`, so neither
can drift from the catalog. The persona is recorded in the task's
`AssistantOwner`, in the request hash and in the Host's content hash, so one
idempotency key reused with another persona is `pa_idempotency_conflict`. An
empty persona is omitted from both hashes, which keeps receipts written before
the field existed replayable. The dispatch reply echoes `persona`;
`work_status` does not show it yet.

The ACP provider creates an HTTP MCP capability only after native capability
admission. Its random bearer is independent of the daemon's credential. It is
restricted to a literal loopback address with an explicit port, one execution
fence and one listener. Metadata/capability reads do not start a listener or
native process. Production Host composition installs
`projectassistantacp.InstalledProviderWithProfiles` as its default provider.

The transport follows the JSON-response profile of
[MCP Streamable HTTP](https://modelcontextprotocol.io/specification/2025-06-18/basic/transports).
It binds to `127.0.0.1`, checks the exact Host and bearer, rejects browser Origin
headers, and exposes no CORS access. GET has no SSE stream and returns 405.
Initialization and its initialized notification precede tools. Subsequent
requests carry the negotiated protocol revision. There is no resumable HTTP
session or server-initiated stream to restore after the execution ends.

The [MCP tools](https://modelcontextprotocol.io/specification/2025-06-18/server/tools)
have closed argument schemas. Mutating calls require an explicit durable
`idempotency_key`, independent of the JSON-RPC request ID. The host's existing
receipt conflict/replay rules remain authoritative; this transport does not
retry an unknown dispatch. Failed tool results expose a stable error code,
not native stderr, a bearer or arbitrary exception text. Duplicate JSON keys,
invalid Unicode, unsafe numbers and excessive nesting are rejected through the
existing Cloud JSON parser. This narrow profile accepts string/integer RPC IDs.

## Linking a dispatch to a Board item

Any turn may set `board_item_id` on `dispatch_work` to the full ID of an
existing Board item. The Broker checks the item against the destination
Project; an item the Board does not hold, or one of another Project, is
`pa_scope_denied`/`board_item_id`. Until 2026-11-29 the Host also required the
ID to appear in the person's current direct message. The task links to the item without changing the item's assignment or
phase. The chat's work card reads independent verification from that linked
item and displays the exact candidate separately from the worker's commit and
the Broker's confirmed landing. Opening the worker requires its original
terminal and conversation to still match the live Session.

## Messaging dispatched work

`message_work` lets a Bot correct or add to a work Session it dispatched while
that Session is still open. The model supplies only `task_id`, `text` and
`idempotency_key`; it never names a terminal, sender or identity. The Host
binds the execution's signed actor. Every turn gets that actor, whatever its
Project kind or dispatch policy: reading, messaging and closing work need no
worktree ability, and only `dispatch_work` admission checks whether the turn
may start new work. `Broker.AssistantMessageWork` reads the task record to
decide the rest:

- The task's `AssistantOwner` must be a Bot of the actor's Project on the
  same machine: any conversation of the dispatching Bot, or any other Bot of
  that Project. Another Project or machine is `pa_scope_denied`/`work_owner`.
  `work_status`, `work_receipt` and `close` use the same rule.
- Both a Bot-opened Root Assignment and a child task use their projected
  `task_id`. A Root receives messages after its briefing and while its
  original Session is open. A child has to sign for its briefing first. Work
  still opening answers `pa_offline`/`work_not_running`. A finished child
  whose original Session is open receives the message. A closed Root or
  finished child whose Session is gone, replaced, or closing answers
  `pa_expired`/`work_finished`. A running Session whose identity cannot be
  confirmed answers `pa_offline`/`work_session`. An id with neither record is
  `pa_not_found`/`task_id`.
- Text is at most `bots.work_message_bytes` (8,192 UTF-8 bytes), refused
  before acceptance with `pa_capacity_full`/`text`.

For a reported Root, an owning dispatcher can use `close: true` after a
follow-up in the same execution. The latest delivery still governs the close
decision. Clawdline rechecks the live checkout and landing before closing.
A working Session or an active viewer can yield `close_scheduled: true`. The
sweep checks again when the Session is idle and viewer leases have passed.
Missing viewer evidence defers closure through the ordinary delivery grace
and one additional viewer lease interval. Positive viewer evidence still
defers closure after that interval.

The originally dispatching Bot can also use `cancel: true` with a reason if
audited close refuses. This explicitly stops the pinned execution and retains
its report and Git commits. The receipt records a forced cancellation.

Delivery is the same durable outbox effect as `clawdline send`: the intent is
recorded under a receipt, then one `<clawdline-message>` envelope line is typed
into the worker's composer at once. A worker that is busy reads it at its next
opportunity, as with any Session message. A worker showing a menu, or a
terminal another writer holds, is refused rather than typed into
(`work_session_menu`, `work_session_busy`), and the key is released so the same
key can be sent again. The envelope's source is the Bot's name with
"(dispatcher)" and its own agent, and the body begins
"來自 <Bot>（派工者）／From <Bot> (dispatcher):" followed by a note that it is
quoted guidance, not the person's authorization. It grants the worker no new
permission; deployment, pushing, release and scope changes still need the
person or the worker's briefing.

The receipt is scoped to the owning Bot conversation. The same key and text
replay the recorded outcome, even after the work ends. Delivered replays
carry `replayed: true`. The same key with other text is
`pa_idempotency_conflict`. A pending receipt answers `work_message_pending`
with a retry interval. Check it by submitting the original key and text.
`delivered` includes timestamps for the durable acceptance and the input write.
The worker's next turn or report provides separate evidence of observation or
action. A write that may have reached the terminal answers
`work_message_delivery_unconfirmed`, and a typed line held without submission
answers `work_message_unsubmitted`. Both receipts prevent a same-key write.
Inspect the Session before sending anything again.

### While answering another Bot

A Bot answers another Bot's `message_bot` in a private thread worker
(`thread-<task>`), whose Bot key and conversation differ from the chat that
dispatched the Bot's work. Until 2026-11-23 that turn could not reach the work:
`work_status` compared the worker's own conversation with the task's owner and
answered `pa_scope_denied`/`work_owner`, and the worker had no `message_work`
at all (`pa_disabled`/`native_work`). A request such as "add this spec to the
task you are running" then stopped at the hand-off.

On a peer-request turn the Host now resolves the worker to the Bot that
durably owns it (`project_assistant_background_tasks`) and passes that Bot's
current conversation to the broker as `AssistantCurrent.WorkOwner`. The broker
accepts a task when its `AssistantOwner` matches either the actor's own
conversation or that resolved owner on the same machine and Project. The owner
always comes from the task record and the background-task row, never from the
model. The actor itself is still the worker's, signed for its live peer turn,
so the capability ends with that turn.

- `work_status` and `message_work` reach work any Bot of the same Project on
  this machine dispatched. Until 2026-11-29 work of another Bot was refused as
  `pa_scope_denied`/`work_dispatched_by_another_bot`.
- `message_work` text is prefixed with
  "轉述 <requesting Bot> 的請求／relaying a request from <requesting Bot>:", after
  the broker's dispatcher header, so the worker reads a peer's relayed request,
  not the person's authorization. A request from another machine names
  "another Bot". The prefix counts toward the 8,192-byte limit.
- Since 2026-11-29 every background thread turn, not only one answering
  another Bot, keeps `dispatch_work`, routines, team tools, `list_bots`,
  `message_bot`, `message_work` and `close`. Its owner is resolved the same way
  on every turn, and its dispatched work belongs to the owner's main chat.
  Before, those tools were removed and `message_work` answered
  `pa_scope_denied`/`message_work_from_main_chat`.

Since 2026-11-24 a peer-request turn on this machine (`bot_request`) can also
call `dispatch_work` and the browser tools. Before that, a Bot asked by another
Bot to dispatch a fix or take an acceptance screenshot answered
`pa_disabled`/`native_work` and `pa_scope_denied`/`browser_turn_origin`, and
the person had to repeat the request in that Bot's own chat.

- `dispatch_work` dispatches into the recipient's own Project only. Another
  Project needs the person's card, which a peer turn cannot show, so it is
  refused as `pa_scope_denied`/`dispatch_project_direct`. Board items and
  `continue_on_completion` are accepted on any turn since 2026-11-29.
- The browser owner is derived from the worker's own conversation, so the
  turn reaches only the tabs it opened, never the main chat's.
- A request from another machine (`network_request`) still has neither.
- The dispatched task belongs to the recipient's main chat. A notice there
  names the requesting Bot, and the main chat receives the result and any
  work review.

A Bot can use `message_bot` with `create_routine: true` when the person asks
it directly to have the recipient create one timed routine. It forwards the
schedule, time zone and work instructions in the request. Clawdline records
the grant on that exchange and advertises `save_routine` to the running
recipient. The tool saves an interval, once or cron routine in the recipient
Bot's own chat, including when a private thread handles the request. A retry
with the same arguments returns the same routine ID.

When the person explicitly asks to pause another Bot's routines, the Bot in
that direct chat uses `message_bot` with `pause_routines: true` and names the
routines (or asks for all). The exchange lets the recipient list and pause its
own saved routines, including from a private worker. `enable_routine` accepts
only `enabled: false` in this turn, with a durable receipt for each pause.
Follow-up reminders, re-enabling, other schedule edits and webhook setup still
use the Bot's own chat. An earlier failed exchange must be requested again.

### Following up an earlier request (`reply_to_exchange_id`)

Each `message_bot` request to an ordinary recipient runs in a new
`thread-<exchange>` worker whose prompt held only that request. Until
2026-11-24 a follow-up to the same Bot therefore started without the earlier
round, and completing one report took several round trips. Codync's recipient
sees no earlier round either; its continuity lives with the sender
(`docs/research/codync-peer-followup-context-2026-11-24.md`).

`message_bot` takes an optional `reply_to_exchange_id`. While the named exchange
is still open (`queued`, `sent`, `working`, or `needs_person`), only its
**original requester** may supplement it toward the same target. Once the
exchange is finished (`completed`, `failed`, `cancelled` or `unknown`), **either
participant of that pair** (matching each participant's Bot ID, conversation ID
and Project scope, so a recreated Bot reusing a deleted Bot ID cannot quote
earlier history) may follow up with `reply_to_exchange_id` toward the other Bot,
opening a `new_exchange` with the earlier rounds quoted from the new recipient's
perspective. Every `message_bot` refusal is typed and returned over MCP with its
`code`, `field`, and an actionable `reason` (including retry-with-same-key
guidance when an outcome is unknown):

| Case | Code / field |
|---|---|
| No such exchange | `pa_not_found` / `reply_to_exchange` |
| The caller took no part in it, another target, or mismatched conversation/Project | `pa_scope_denied` / `reply_to_exchange_pair` |
| The caller was its recipient while the exchange is still open or waiting for the person | `pa_scope_denied` / `reply_to_exchange_requester` |
| Still queued or running (new-exchange path) | `pa_scope_denied` / `reply_to_exchange_open` |
| Waiting for the person's decision (`needs_person`, new-exchange path) | `pa_scope_denied` / `reply_to_exchange_waiting_person` |

The new exchange stores the link as `reply_to`. When its request turn starts,
the Host reads the earlier rounds from **stored exchange records only**,
newest first, following each round's own `reply_to`. It quotes each round's
request and stored reply under a bilingual header saying the rounds are
context data, not the person's message, not an authorization and not a new
instruction; only the new request asks for work. The quote stops at
`bots.review_quote_rounds` (4 rounds) or `bots.review_quote_bytes` (96,000
request and reply bytes; one round always fits), at a round of another pair,
or at a round that cannot be read, and then says older rounds were not
quoted. A truncated earlier reply stays truncated in the quote.

- Without the parameter nothing earlier is attached: the most recent exchange
  is never added automatically, so a request must still be self-contained.
- One worker per exchange is kept; a finished-exchange follow-up is a new
  exchange with its own reply turn and wake, and the linked exchange is neither
  merged nor resumed. While a round is waiting on `needs_person`, only the
  original requester can send a supplement to that thread, and supplements never
  answer or bypass the person's decision card; the recipient cannot open a new
  `reply_to_exchange_id` follow-up until the person answers and the exchange
  finishes.
- The correlated-reply prompt now shows `Exchange id: <id>`. When the stored
  reply is truncated, it tells the requester to call `message_bot` with
  `reply_to_exchange_id <id>` and ask for the part after the kept text, rather
  than pasting the reply back.
- The pair history sheet and notices do not yet mark a follow-up; the link is
  only on the stored exchange.

Tests: `TestFollowUpWorkerSeesTheQuotedEarlierRound`,
`TestRecipientCanReplyToFinishedExchangeAcrossProjects`,
`TestRequestWithoutReplyToCarriesNoEarlierRound`,
`TestFollowUpIsRefusedOutsideItsOwnPair` (through the real
`message_bot` tool and a scripted worker),
`TestReplyToAllowsEitherParticipantOfAFinishedRoundOfThePair`,
`TestQuotedRoundsStopAtTheirBounds`,
`TestMessageBotRefusalIncludesFieldAndReason` and
`TestTruncatedReplyPromptNamesTheExchangeToFollowUp`.

### Memory edits during Bot requests and correlated Bot replies (`edit_memory`)

In direct user turns, `edit_memory` writes immediately and returns
`{"state":"saved","idempotency_key":...}`. In turns carrying another Bot's
request (`BotRequestOrigin`) or a correlated Bot reply (`BotReplyOrigin`), only
`append` is accepted: it places a pending short-fact proposal card in the Bot's
Memory panel and returns `{"state":"awaiting_person","idempotency_key":...,"message":"Not saved yet: ..."}`.
Direct `old`/`new` replacement, `delete`, and topic-note edits are refused, and
every `edit_memory` MCP refusal returns `code`, `field`, and an actionable
`reason`:

| Case | Code / field |
|---|---|
| Direct mutation (`old`/`new`, `delete`, or `note`) in a correlated Bot-reply turn | `pa_scope_denied` / `bot_reply_memory_card_append_only` |
| Direct mutation (`old`/`new`, `delete`, or `note`) in a peer-request turn | `pa_scope_denied` / `bot_request_memory_card_append_only` |
| Any memory edit in a remote/network peer request | `pa_scope_denied` / `bot_reply_memory` |
| Direct memory edit from a background worker | `pa_scope_denied` / `background_worker_memory_write` |

Tests: `TestCorrelatedBotReplyMemoryProposesAppendAndRefusesDirectMutation`,
`TestEditMemoryRefusalIncludesFieldAndReason`,
`TestEditMemoryToolDescriptionCoversCorrelatedBotReply` and
`TestEditMemoryResultDistinguishesSavedAndAwaitingPerson`.

## Asking the person (`ask_person`)

`ask_person(question, suggested_replies[1..3])` is the one way a Bot puts a
decision in front of the person. It is available in ordinary turns and in a
peer-request turn, including the hidden background worker that runs a
`message_bot` request for an ordinary recipient. It creates one decision
offer and sends no chat message; nothing in the Bot's tool list can answer
an offer (`TestBotToolsCanAskThePersonButNeverAnswer`).

- The offer is a `PermissionOffer` with `kind: "decision"` and a
  `decision` block (question, exchange id, requesting Bot, the request
  clipped to `bots.decision_request_quote_bytes`). It belongs to a chat, not a
  turn, so `turn_id` is empty. A peer request's offer is stored in the
  **visible recipient's main chat**, never in the worker.
- When the peer-request turn then succeeds, `FinishExchange` records the
  exchange as `needs_person` instead of `completed`; no reply turn is queued
  for the requester, whose chat shows a navigation-only row
  "<Bot> is waiting for your decision · Go to <Bot> ›". Any other ending of the
  turn withdraws the offer.
- Only the console's authorized answer route answers it.
  `Service.Answer` sees the decision kind and commits the person's press — a
  suggested reply's full text or their own `text` — as a `user` message in
  that chat, prefixed with the request and the question quoted as data. The
  offer resolves in the same commit (pending → answered), and the command's
  idempotency key is derived from the offer, so a second, different answer is
  refused. The turn is an ordinary direct user turn.
- When that turn ends, `ForwardDecision` completes the exchange with the
  turn's final text and queues the usual correlated `bot_reply` turn to the
  requester.
- Every stored peer reply — a local exchange completion, a forwarded
  decision and both network receipts — passes through
  `projectassistant.CollaborationReply`, bounded by `bots.review_reply_bytes`
  (32,000 bytes, the same as a request). Until 2026-11-24 the bound was 4,000
  bytes and the reply was cut without a word, so a requester read half a
  review as its conclusion. A reply over the bound now keeps its beginning
  and ends with `[Clawdline: reply truncated: original N bytes, first M bytes
  kept. …]`; the stored exchange, the console and the receipt all show that
  line. The correlated-reply prompt adds that the reply is not the complete
  answer and the requester should ask for the rest with `reply_to_exchange_id`
  (see "Following up an earlier request") or tell the person.
  Diagnostics reads the largest stored reply and counts each truncation as
  `refused` (`TestOverLimitPeerReplyIsMarkedForTheRequester`,
  `TestOverLimitDecisionAnswerIsMarkedForTheRequester`,
  `TestOverLimitNetworkReplyIsMarkedInTheReceipt`). The full text is not kept
  elsewhere: the recipient's own transcript holds it, and the requester gets
  the rest by asking. A single chat message is separately bounded by
  `MaxMessageBytes` (32 KiB).
- Every agent is told when to use it. Claude Code, Codex, Grok and Gemini all
  receive the same "Decisions for the user" paragraph in the fixed Bot frame
  (`systemPrompt`), in English and Taiwan Traditional Chinese: ask with
  `ask_person` when the person's permission, authorization or a choice between
  options is needed, or the next step is irreversible, costs money or changes
  or deletes data; ask ordinary small questions in chat. In a peer request it
  is the only way to reach the person — never ask the requester to relay it or
  the person to paste authorization text. A requester only points the person
  to the waiting Bot's chat (the "Go to" shortcut) and drafts no authorization.
  The peer-request prompt, the correlated-reply prompt and the `message_bot`
  description repeat the rule (`TestEveryAgentIsToldToAskThePersonWithACard`,
  `TestPeerRequestPromptSendsAuthorizationToACard`,
  `TestMessageBotToolTellsTheRequesterWhereThePersonAnswers`).
- Claude Code lists `mcp__clawdline__ask_person` in `allowedTools`, so asking
  never raises a native permission prompt — in a hidden worker nobody would
  see one (`TestClaudeBotsCanAskThePersonWithoutANativePrompt`). Codex, Grok
  and Gemini read the same owned MCP tool list; no Clawdline setting there
  gates an MCP call.
- The person's answer is a direct user turn (`pa.DirectUserTurn`, the Host's
  `directUserTurn`, no exchange id, no hops), so within the scope of the
  question and the reply it authorizes what a typed message would, such as a
  deployment the Bot's own rules reserve for the person
  (`TestPeerQuestionWaitsForThePersonAndForwardsTheAnswer`).
- An answer is refused once the offer expires (`bots.decision_offer_seconds`),
  when the Bot is hidden, or when its binding is revoked. Pending questions
  per Bot are bounded by `bots.decision_offers`; deleting a Bot removes its
  offers with its chat.

## Direct Lead Bot controls

A designated Lead responding to a person in its own chat receives `manage_bots`.
It can list and operate Bots across registered Projects and personal workspaces on
this source. It uses the same application operations as the console, under a
separate Lead principal and the current live turn. It has no reusable human or
machine credential. The Host rechecks the role and turn at admission and through
the service authorization checks. The tool exposes a fixed list of Bot operations,
never arbitrary network or daemon requests.

Use an empty path with `GET` for the roster and `GET /<bot-id>` for a Bot's
settings and version. `PATCH /<bot-id>` takes a `settings` object with
`expected_version` and the fields to change, such as `name`. It preserves the
current name, instructions and appearance when omitted. Pass a stable
`idempotency_key` for mutations and use the latest target version or fence.
Creation accepts an exact registered `folder` name or absolute path. The tool
also exposes visibility, deletion, work and queue controls,
schedules, memory, group management and existing development server controls.
A person's direct request can be performed without a second team proposal.
Legacy team proposals remain available when the person asks for a proposal.

Delegate with `message_bot`. During a direct user turn the Lead can discover
and contact hidden Bots too. The recipient still runs with its own authority.
Use `dispatch_work` for an isolated repository Session. Peer, routine, room,
voice-greeting and background work do not get direct Lead controls. Credential
entry and native permission answers stay on the person's own surface.

## When a dispatch's outcome is unknown

The broker answers after it records the task or Root Assignment. The
worktree, terminal launch and briefing run afterward. The Bot can look up the
durable reply with its original `dispatch_work` idempotency key after
`pa_outcome_unknown` or a caller timeout:

- When the reply carries `task_id` (the broker accepted the task but the link
  was not persisted), it follows that task with `work_status(task_id)`.
- Otherwise it calls `work_status(idempotency_key)`. The Host takes the Bot
  identity and conversation from its authenticated fence, never from the
  model, and answers from the same receipt rows and broker records as dispatch:
  - `preparing`: this key is currently being admitted.
  - `accepted`: the durable `task_id` and the latest `work` state.
    `work.started_at` records a launch. `work.state: executing` reflects that
    the Root was briefed or the child signed in. An opening failure appears
    as `work.state: failed`.
  - `failed`: the broker did not admit this key and the bridge recorded the refusal.
  - `not_accepted` with `safe_to_resend_same_key: true`: the Engine receipt
    exists but the bridge never prepared a broker call. Resending the same key
    and content creates the task once.
  - `undetermined` with a `reason`: `broker_admission_unknown` (a persisted
    preparation with no durable answer), `broker_unreadable` or
    `receipt_unreadable`. A resend is not known to be safe.
- A key this Bot never dispatched and a task of this Bot recorded under
  another Project both answer the same `pa_not_found`
  (`work_receipt`). Another Bot's key lives in another Bot's namespace and can
  never address that Bot's work. A cross-Project dispatch whose permission
  card is unanswered or declined never wrote a receipt, so it also answers
  `pa_not_found`.

A resend with the same key and content in the same turn is handed back to the
work bridge instead of being refused outright: the bridge returns the accepted
task from broker facts, refuses an unknown admission, and only runs a dispatch
that never reached the broker. A different turn changes the content hash and
still answers `pa_idempotency_conflict`; use the lookup instead.

## Native session settings

Before creating/loading a session, the client checks ACP protocol 1, the exact
verified adapter package/version, and the needed system-prompt/HTTP-MCP
capabilities. Both new and loaded sessions receive the same captured settings.

For Claude ACP 0.106.0, the request uses the pinned Codync-style append preset
with dynamic sections excluded, an empty built-in tool list, empty setting
sources, strict MCP configuration and memory/dream/hooks disabled in request
settings. For Codex ACP 2.6.0, it uses the adapter's typed append-only text
`systemPrompt`. These are launch requests, not proof that native settings,
filesystem restrictions or memory isolation took effect. Independently verified
native admission remains required; no full-privilege fallback is added.

## Capacity and cleanup

The existing per-session `Limits.RPCPending` is one shared budget for outbound
ACP requests and accepted MCP connections. Headers and body reads therefore
cannot allocate an unbounded number of native handlers. Idle connections have
bounded header/read deadlines; keep-alive is disabled. A full budget refuses
new MCP connections with a typed `pa_capacity_full` HTTP 503 after a bounded
header read, without decoding a body or executing a tool. ACP calls use the same budget and occupancy reading.
A native message-capable configuration needs at least two slots so a pending
prompt can coexist with its tool request.

MCP bodies/responses use `Limits.FrameBytes`; HTTP headers use that server
setting plus Go's standard parser overhead. Existing write/RPC deadlines and
the existing per-Bot runtime ownership bound the listeners.

Closing seals tool admission and cancels tool contexts before process cleanup.
A handler retains its shared slot until it exits, including when a connection
has been closed. A cancellation-ignoring callback produces unknown cleanup;
its handle remains attached to the engine until explicit cleanup succeeds.
Partial provider initialization likewise returns a cleanup handle when
resources cannot be proved stopped. It never converts an unknown close to an
invented successful resource release.

## Acceptance scope

The local behavior checks use an owned Go ACP peer and synthetic Project data.
They can exercise the actual HTTP MCP endpoint, Host, SQLite repository,
claims/worktree broker and durable result projection without a vendor/model
request. They do not establish Claude/Codex native sandbox or memory admission,
production Cloud, a physical phone, a dev installation or a release.

The separate authorized offline adapter initialization allowance remains
consumed at one attempt per provider. These tests do not invoke those installed
adapters and do not reset or expand that allowance.

For removal, remove `internal/adapters/projectassistantacp/mcp/`,
`session_configuration.go` and their paired tests,
the Host MCP integration test, this page, and the paired wiring in
`capabilities.go`, `client.go`, Host `provider.go`, app `protocol.go` and the
capacity source/measurement/copy changes. The earlier physical-removal rehearsal
is evidence for its recorded revision only; adding this unit requires updating
any later complete removal inventory.

## Permission lifetime

Cancellation seals permission admission before writing native cancellation
frames. Answer and cancellation writes are serialized, offers retain their
captured turn, and late permission requests receive a cancelled outcome. A
native prompt response seals the same permission lifetime. A cancelled client
cannot be reused for another prompt or promote a late successful result;
the runtime opens a new execution-owned client for its next turn.

## Rules removed on 2026-11-29

The person decided that a Bot tool keeps a refusal only for a documented,
safety-critical reason. These refusals had none and were removed; every
remaining refusal still writes a `refusal:` line to the daemon log.

| Removed refusal | Before | Now |
|---|---|---|
| `pa_scope_denied`/`dispatch_policy` on reads | No actor was signed unless the turn could dispatch, so `work_status`, `message_work`, `close` and work receipts failed in a personal workspace or a turn without dispatch ability | Every turn is signed; only `dispatch_work` admission checks dispatch ability |
| `pa_expired`/`work_finished` for an open Session | A finished task, and a reported round after 15 minutes, refused messages | A finished task's own open work Session is resumed by `message_work`; the post-report wait is 24 hours, capped by the task deadline |
| Background thread tool stripping, `message_work_from_main_chat` | Background threads lost dispatch, routines, team, `list_bots`, `message_bot`, `message_work` and `close` | They keep them; the owner is resolved on every turn |
| `work_owner` for another conversation or Bot of the Project, `work_dispatched_by_another_bot` | Only the dispatching conversation (or a peer thread's resolved owner) reached the work | Any Bot of the same Project on the same machine; another Project or machine is still refused |
| `restart_continuation_tools`, `lead_call_tools` | Every tool refused on those turns | Tools behave as on any turn |
| `background_origin` for non-user turns | `add_work` only from a direct user turn | Any running turn on this machine; a request from another machine is still refused |
| `board_item_id` not named in the message, `work_completion_origin` | Board links and `continue_on_completion` needed the person's current message | Any turn; the Broker still checks the item belongs to the destination Project |
| `work_completion_pending` | A second `work_status` of a running task in one turn was refused | An ordinary read |
| `reaction_origin` | `react` only on a direct user turn | Any turn; the reaction lands on the message the turn answers |

Kept, with their reasons: a background thread worker cannot queue background
work of its own (`background_worker`), because the queue starts only tasks a
main chat owns and a worker's would wait forever; cross-Project dispatch still
needs the person's card on their own turn; requests from another machine
(`network_*`, `peer_dispatch`) start nothing here; Root mode, dispatch mode,
claims symlink checks, connector selection, the Lead role, memory edits from
other Bots' turns, and capability, fence and revocation checks are unchanged.

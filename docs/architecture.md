# Architecture

For a visual overview of the current browser paths, databases, storage, and code size, see
[Architecture at a glance](architecture-at-a-glance.html). A [text version](architecture-at-a-glance.md)
is available for readers who prefer a document.

For passwords, credentials and API keys handed to a Session, see [Secret Handoff](secret-handoff.md).

The third provider, Antigravity, was designed in [Antigravity CLI integration design](antigravity-cli.md);
its Sessions now run through the owned ACP host described in
[Existing Session preview](antigravity-acp-client.md#existing-session-preview).

One Go binary is both the daemon and its command line. Work always runs on your own machine. Every
client, whether the native window, a browser tab or the Cloud console, reads the same HTTP + SSE
API, which is defined once, as JSON Schema, before any code is written against it.

```text
  native shell, one per platform         a browser            Clawdline Cloud (optional)
  macOS: Swift + WKWebView               on this machine      app.clawdline.com, via the relay
          |                                   |                        |
          +------------------+----------------+                        |
                             |                                         |
                  React console (web/console)                          |
                             |                                         |
                             |  /v1 over HTTP + SSE                    |  signed, encrypted
                             |  (api/v1/*.schema.json)                 |  envelopes over WSS
                             v                                         v
  +-----------------------------------------------------------------------------------+
  |  clawdline serve, on 127.0.0.1:7727                                               |
  |                                                                                   |
  |  transport/http    the gate, the routes, the event stream                         |
  |  transport/cloud   the line to the relay, pairing, publishing session rows        |
  |  app               the broker, schedules, work, Bots, Squad, Cloud commands       |
  |  domain            pure rules: sessions, tasks, work, auth, capacity, Cloud crypto|
  |  adapters          terminals, processes, transcripts, the SQLite store, push, keys|
  +-----------------------------------------------------------------------------------+
          |                      |                          |
     tmux, iTerm2        ~/.claude, ~/.codex          one SQLite file
     (drive sessions)    (read transcripts, never     in the state directory
                          write)
```

The design notes linked from this page are written in Traditional Chinese. This page is the
English map into them. [docs/README.md](README.md) lists them all.

The separate [Cloud help and FAQ account service](cloud-support.md) stores questions that members explicitly submit to support. This service-owned support lane neither stores machine Session plaintext nor obtains content keys.

## What does not move

The product has ten rules that any change must keep ([plan.md](plan.md) §1):

1. **Coordinate the sessions you already have.** Never take over your keyboard.
2. **Coordination stays on your machine.** Cloud carries ciphertext and holds no task state.
3. **The content key stays on your hardware.** AES-GCM and Ed25519, because they are the
   intersection that needs no extra dependency in Go and in a browser.
4. **Several machines is a Cloud feature.** The open-source app runs on one machine.
5. **Only online and offline are modelled.** Sleep is not.
6. **Delivered is not reviewed, and reviewed is not landed.**
7. **Receipts are durable and typed**: accepted, executed, delivered, observed, acknowledged.
8. **Claims declare write paths first**, and an overlap is refused before work starts.
9. **Claude and Codex are peers.** Either can dispatch the other.
10. **No store-and-forward.** A machine that is offline says so, loudly.

Ten design rules sit under those, each one paid for by a failure: a loop that stops must say so,
everything that accumulates has a written limit, unknown is never read as absent, and so on
([design-guidelines.md](design-guidelines.md)). The implementation decisions that apply them are in
[design-decisions.md](design-decisions.md), which wins wherever an older analysis disagrees.

## Contract first

The API is `api/v1/*.schema.json`. `go run ./tools/contract-gen` generates the Go and TypeScript
types by domain in `internal/contract/zz_generated_*.go` and `web/contract/src/generated/*.ts`.
The TypeScript entry point `web/contract/src/generated.ts` re-exports the domain modules.
`-check` fails if either output is out of date. Route bodies are generated types on both
sides, so a field is changed in one place, the schema, and both the daemon and the console follow.

A refusal has one shape everywhere: `{"error": {"code", "message", "request_id", …}}`. Anything
extra, such as the task holding a claimed path, goes inside `error`. The code is the part a
program reads. A refusal names what it is refusing: a missing platform capability by its name, an
unsupported task field by the field.

A few shapes are not in the contract yet, and each is marked where it is used: the broker's
inventory body (a map), `/v1/strings` (its keys are the catalog), and `/v1/cloud/status`.

## Layers

| Package | Holds |
| --- | --- |
| `internal/domain/*` | Rules without I/O: session identity and state, tasks, work items, device auth, the capacity register, Cloud envelopes and crypto |
| `internal/app/*` | Use cases: the broker (`app/orchestrator`), schedules, work, Cloud commands (`app/cloudops`), Bots (`app/projectassistant`), the Bot network (`app/botnetwork`), Bot dev servers (`app/botdevserver`), the browser bridge (`app/browserbridge`), Squad packages (`app/squadpackages`), and the ports they need (`app/ports`) |
| `internal/adapters/*` | One implementation per port, split by platform in file names (`*_darwin.go`, `*_windows.go`) |
| `internal/transport/http`, `internal/transport/cloud` | The ways in: routes, the gate, SSE; the Cloud line |
| `internal/daemon` | Daemon assembly and HTTP feature modules |
| `internal/contract` | The generated wire types |
| `internal/config` | Where the daemon keeps its state and which ports it uses, plus the repository shape guards |
| `internal/productcopy` | The daemon's fixed, person-facing notification copy |
| `cmd/clawdline` | The binary: `serve`, and the commands that talk to a running daemon |

The rule that holds is the first one in [plan.md](plan.md) §3: **`domain` imports no adapter, no
transport and no app package**, and `TestDomainDoesNotImportSQLite` forbids `database/sql` or
SQLite drivers under `internal/domain/`. `domain/apiperformance` and `domain/refusalmetrics` keep
only pure domain rules and storage ports, while their SQLite implementations live in
`internal/adapters/apiperfstore` and `internal/adapters/refusalmetricsstore` and are wired from
`internal/daemon`. Three domain packages still do file I/O themselves: `domain/icon`,
`domain/projectsync` (its mirror file), and `domain/session` (its turn report files).
`internal/daemon` wires the HTTP transport and feature modules together. The remaining transport
imports of adapters come from `internal/transport/cloud`. Remaining app imports of adapters are
listed in the layer baseline below.

`TestLayersImportOnlyDownward` (`internal/config/codeshape_test.go`) enforces these rules on every
production Go file, for every platform: `domain` imports no app, adapter or transport package;
`app` imports no adapter or transport package; `adapters` imports no transport package; and
`transport` imports no adapter package. The imports that broke the last three on 2026-11-25 are
listed in `internal/config/testdata/layer-baseline.txt`. A new one fails, and a listed one that
disappears must be removed, so the list only shrinks. No `domain` import may be listed.

`TestFunctionsDoNotGrowPastTheirSize` in the same file limits a production function to 100
statements and 40 branches, counting its closures. Statements, not lines, are counted, so a data
table returned as one literal is not long. The functions already over either limit are listed
with their size in `internal/config/testdata/function-size-baseline.txt`. They may not grow,
and a shrunken or removed one must be updated. After a refactor, run the guard with
`CLAWDLINE_TIGHTEN_SHAPE_BASELINES=1` to lower and remove entries. That mode never adds or
raises one. The layer and size guards still fail on new violations in tighten mode. They run
in the uncached repository-copy guards of every `tools/check.sh`.

`TestFilesDoNotGrowPastTheirSize` limits a production file to 1,000 lines. The 52 Go files over
it on 2026-11-30 are listed with a ceiling in `internal/config/testdata/file-size-baseline.txt`:
a listed file may not grow past its ceiling and a new file may not pass the limit. Unlike the
function list, a shrink does not fail. Nearly every edit of a large file changes its length, and a
list that had to follow each edit would repeat the hand-synced catalog line numbers removed on
2026-11-29. A listed file that is gone or fits the limit must leave the list; the tighten mode
also lowers each ceiling to the current length.

`TestStructsDoNotGrowPastTheirSize` and `TestPackagesDoNotGrowPastTheirFileCount` add
architecture-level ratchets in the same file: no production Go type may grow past 40 struct fields
or 100 distinct receiver methods, including methods exposed through embedded same-package structs.
The field count includes fields inside inline anonymous structs. The baseline is
`internal/config/testdata/struct-size-baseline.txt`, covering
`orchestrator.Broker`, `cloud.Link`, `sessions.Service`, `workv2.Service` and other existing large types.
No Go package may grow past 80 non-test, non-generated Go files
(`internal/config/testdata/package-file-count-baseline.txt`, covering `cmd/clawdline` and
`internal/app/projectassistant`). Both enforce
strict ratchets that lower or remove entries via `CLAWDLINE_TIGHTEN_SHAPE_BASELINES=1`.

`tools/check-web-code-shape.mjs` applies the same two ratchets to the console's TypeScript and
runs with the web checks. `web/contract` imports nothing outside itself; `web/core` imports only
itself and `@clawdline/contract`, with no stylesheet or bundler query import and no
`import.meta` ([plan.md](plan.md) §3.1). Neither had a violation on 2026-11-25, so there is no
layer baseline. Each is also type-checked with its own DOM-free tsconfig; before, only the
console's tsconfig, which includes the DOM, ever compiled them. Functions have the same limits as
Go, measured from the outermost function so that a component's handlers count toward the
component; `?:` counts as a branch, and JSX is an expression. The 111 functions already over a
limit are in `web/function-size-baseline.txt`; `--tighten` lowers and removes entries only.
The same file ceiling applies: the 26 console files over 1,000 lines on 2026-11-30 (25 once the voice copilot tools were split the same day) are in
`web/file-size-baseline.txt`. Direct code imports from modern console files into any module under
`web/console/src/legacy/` (including `legacy/js/` and all `legacy/*-bridge.ts` modules, excluding
static CSS/assets) are frozen in `web/legacy-imports-baseline.txt`, which also shrinks only via
`--tighten`.

`web/console/tools/check-timer-workarounds.mjs` keeps the console from ordering its own work by
waiting for the browser: two nested `requestAnimationFrame` calls, or a `setTimeout` callback
with no delay, say "later" without saying what is awaited. The voice copilot waited two frames
for a Session's sheet to mount its listener; it now leaves a request keyed by Session that the
sheet takes when it mounts (`session/snippets-request.ts`). The 16 files that still did so on
2026-11-29 are in `web/timer-workaround-baseline.txt`, whose counts may not grow. Most wait for
the browser itself (a painted frame before a transition or a navigation snapshot, a revoked
download URL); `cloud/CloudSessionSheets.tsx` still waits a frame for a page it navigated to.

Console parts that do not import each other talk through one typed message bus,
`web/console/src/bus/`. Every channel is declared once in `bus/channels.ts` with its name, its
target (`document` or `window`), its detail type and, for a question, its answer type; callers
import the channel, never the string. `publish` dispatches synchronously, so an overlay opened by
a press takes focus inside that press, and a cancelable channel reports a veto. `request` asks one
receiver and returns `answered`, `no_listener` (nobody claimed it during the dispatch), `timeout`
or `failed`; `query` is the same question answered before the call returns. A keyed `mailbox`
holds a request for a receiver that may not be mounted yet: only the matching key takes it, once,
a newer request supersedes an older one and a timeout withdraws it. The Snippet sheet's voice
request uses it (`session/snippets-request.ts`). Components listen with `useChannel`, which keeps
the latest handler without resubscribing; non-React code uses `subscribe` and `respond`. The bus
rides on DOM events rather than an in-memory registry because `dispatchEvent` is synchronous and
isolates a throwing listener, and because the names stay the wire: the macOS shell dispatches
`clawdline:config-reloaded` and `clawdline:agent-setup-changed` on `window`, and end-to-end tests
dispatch raw events. All 39 `clawdline:*` names that existed on 2026-11-29 were moved onto it.
`web/console/tools/check-raw-events.mjs` keeps them there: outside `bus/`, a production file may
not construct a `CustomEvent`, construct an `Event` with a `clawdline:` name, or add or remove a
listener for one. What remained is in `web/raw-event-baseline.txt`, whose counts may not grow:
the voice page's call button, which asks `COPILOT_OPEN` without a Session and has never had a
responder. Events named `clawdline-*` (setup guide, browser setup, pairing, the bar, Bot sound
preferences) are outside the guard and still use plain DOM events.

Reading, polling, ticking and subscribing go through shared hooks rather than an effect written
in each component, because an effect that reads has to abort on unmount and on a new input, drop
an answer that arrives after a newer ask, skip its timer while the page is hidden and keep its
dependency list right, and each new copy was made from the nearest old one.
`web/console/src/reads/hooks.ts` lists them: `usePoll` (`useFleet.ts`) for a route read with
backoff and deadlines; `useRead(key, read, { everyMs, keep })` for a read keyed by its inputs,
where a new key or a refresh aborts the read that is out and the newest answer wins
(`reads/keyed-read.ts`); `useEvery` to call a loader a component already has on a pace;
`useNow(intervalMs, running)` for relative times and stopwatches, one timer per interval for the
whole page (`reads/clock.ts`); `useStore` for a module that keeps its own state, bound with
`useSyncExternalStore`; and `useChannel` for the bus. None of their timers runs while the page is
hidden; a read or tick that came due then is made once when the page is seen again. The survey
behind them, on 2026-11-29, found 883 `useEffect` and 159 `useLayoutEffect` calls and 84
`setInterval` calls in 69 files: 66 effects were interval polls or clocks, 104 one-shot reads, 20
store or bus subscriptions, and the rest DOM listeners, DOM work, timeouts and state
synchronisation, which stay effects. The first migration moved 37 clocks, polls and subscriptions
onto the hooks, leaving 1014 effects and 52 `setInterval` calls in 44 files; the second moved 30
more component polls and clocks and two one-shot reads, leaving 1006 effects and 22 `setInterval`
calls in 20 files. Those 22 sit in non-React modules (injected-timer models, classes, imperative
bridges and DOM clocks) or in polls that must run while hidden or stop themselves mid-read. The
third moved 33 one-shot reads onto `useRead`, leaving 975 effects; the one-shot reads still
written by hand also write state the person edits, chain writes or other side effects, merge
several answers into one map, or own an object URL.
`web/console/tools/check-effects.mjs` keeps both counts per file from growing against
`web/effect-baseline.txt`, together with a third: effects that start asynchronous work (an
await, a promise continuation, an AbortController or an async function, directly or through a
function of the same file). That was 249 effects in 135 files on 2026-11-29. The fourth migration (2026-11-30) gave `useRead` a `replace(data)` for a write's answer and moved 46 more reads, leaving 946 effects, 203 of them asynchronous in 112 files. A second pass added `delayMs`, an updater `replace` and an awaitable `refresh`, leaving 942 effects, 188 of them asynchronous in 103 files. Each of those 188 and each of the 22 `setInterval` calls now names its reason on the line above it, `// effect-exception(<category>): <reason>`; the categories are writes, streams, startup side effects, module loads, object URLs, polls that run while hidden, timers in non-React modules, reads merged into state that writes also change, reads whose timing `useRead` cannot express (paging, per-source merges, answer-dependent intervals), and other. The guard fails an asynchronous effect or `setInterval` without one, and a stale one; `--list` prints them. A file not listed
may have effects but no `setInterval` and no asynchronous effect, and `--tighten` only lowers
counts and records new files at their effect count. Until then a new file could add hand-written
reads freely, which is how the second way of reading kept gaining copies.

A port is one thing the platform does: `TerminalHost` (list, open, send, interrupt, close,
reveal, read the screen), `ProcessHost`, `ScreenHost`, `KeyHost` and others
(`internal/app/ports/ports.go`). A platform capability is answered by name before anything is
tried, so a machine that cannot open a child session refuses the dispatch and says which
capability is missing, rather than recording a task that then fails to spawn
(`internal/app/ports/capabilities.go`).

## Sessions

The daemon lists tmux panes, and iTerm2 sessions on macOS, and matches each terminal to the
`claude`, `codex` or Antigravity (`agy`) process running in it through the process table. Sessions
whose protocol process the daemon owns itself, such as Antigravity over ACP, use the `owned`
backend. A session's state comes from
evidence: what its screen shows and what its own records say. With no evidence, the state is
`unknown`. Transcripts are read from the assistant's own files under `~/.claude` and `~/.codex`.
Nothing is written there.

Codex model-capacity refusals are a separate `provider_block: model_capacity` fact, read from
the latest native turn lifecycle event (`task_complete.error.codex_error_info` equal to
`server_overloaded`, or the exact capacity refusal message). Messages and tool output cannot
create this fact. The existing activity read budget, tail bound and stat cache own this reading;
an unchanged record is not reopened. Later metadata keeps the refusal, while `task_started`, a
successful completion, an interruption or a different terminal failure clears it.

The block projects `work_state: waiting_you` and `work_person_needed: true`, independently of
terminal activity. The console says **Model at capacity · choose another model or retry**. It
does not invent a permission menu or a new terminal state: the action is already covered by
the existing attention vocabulary, and the typed reason distinguishes the remedy. Single-machine
and fleet lists carry the same fact; the content-free Cloud status allowlists only its reason
code and attention signal, never the provider's error prose. This does not change closeability
or automatically retry a provider request. Missing or out-of-tail records cannot establish a
current block, and the existing retained-source freshness rules still apply.

`provider_block: sign_in_required` is the same kind of fact for an assistant whose own error
says its sign-in is missing or no longer valid (`internal/adapters/transcript/sign_in.go`). For
Claude Code it is the newest main assistant record being a synthetic `isApiErrorMessage` whose
sentence is one of Claude Code's sign-in failures (`Please run /login · API Error: 401 …`,
`Not logged in · Please run /login`, `Failed to authenticate …`); a later real reply clears it,
and a message the person sent afterwards does not. For Codex it is the latest `task_complete`
error carrying Codex's own refresh-token failure. A Cloudflare 403 that also says "Please run
/login", a generic `401 Unauthorized`, or the same sentence quoted in prose does not count. The
console opens a sign-in guide over the Session once per failure (`session/SignInGuide.tsx`): it
types `/login` into the Session's own CLI through the native terminal route when the prompt is
empty, offers the sign-in address the CLI drew, and closes when the CLI says it signed in.

Managed Codex versions may keep the rollout on a no-tty `codex app-server` descendant instead of
on the foreground TUI. The same process-table snapshot supplies the parent chain and native
subcommand; only those scoped writers join the existing batched open-file read. Other terminals,
independent `codex exec` trees and unrelated shared daemons are excluded. A directly-held rollout
remains authoritative, and multiple descendant conversation roots remain ambiguous. This binds
both the Terminal Session and its transcript without sending the user's message again.

Display retention uses the same tty join as the live inventory merge. If a terminal source
fails while the process table still sees its tty, the retained tab or pane replaces the
process-only row instead of adding a second Session. Its stable terminal id, state and original
unverified observation stay together. A current terminal reading takes precedence over a retained
one; distinct terminals remain distinct even when their conversation titles match. Retention
still expires under [D55](design-decisions.md), and `Fresh` decision readers receive only the raw
scan, without retained rows.

Provider-native subagents are part of that same read-only inventory, not broker tasks. Claude Code
puts the description written by the spawning turn in an immutable sidecar; Codex identifies an
open subagent through process evidence and puts a distinct nickname and start time in the
rollout's `session_meta` head. The daemon reads those names without reading the conversation below
the head. Claude's running state remains an inference from a recent transcript without a
completion notice; Codex's is direct evidence that the parent process still holds the rollout
open. In the console they are folded into **Session to-dos**, with only their running count on the
closed row. Broker children stay in the main session list, where each already has its own session
row, and are not drawn a second time as provider subagents.

Only a terminal running a known assistant (Claude, Codex or Antigravity), or a process the daemon
owns for one, is a Session. An ordinary shell is never a row, and every
route under `/v1/sessions/{id}/` answers `409 not_an_agent_session` for one, whether it would have
typed, read its screen or read its directory, and whether it came from this machine's network or
from Cloud. The broker's own typing does not pass through those routes, so a child's pane still
receives its briefing in the seconds before `claude` replaces its shell.

`GET /v1/sessions` answers one inventory. `GET /v1/events` streams whole snapshots, named
`sessions` and `orchestrator`, plus `screen` frames for a session being watched. Whole snapshots,
not patches, because a view built from two sources that update at different times shows a state
that never existed ([plan.md](plan.md) §6). The one exception is `orchestrator-progress`: per-task
progress notes, de-duplicated by sequence number and carrying no event id, which a reconnect's
snapshot supersedes.

## What another program writes, and this one only reads

Two of this daemon's readings come from files a *different* program leaves on the machine, and
both are drawn in the console as though they were the daemon's own. Naming them here so that an
empty cell is debugged in the right place:

| What is drawn | The file | Who writes it |
|---|---|---|
| The `.deploy` cell and a session's deploy/CI links | `~/.claude/statusline-cache/ghrun-<owner>-<repo>.json` | Whatever `statusLine.command` names in `~/.claude/settings.json`. Claude Code runs it to draw its own status line; these files are its side effect |
| A project's health and run rows | `~/.claude/statusline-cache/health-*.json`, `run-*.json` | The same tool |

On the machine this was written on that tool is
[claude-bestiary](https://github.com/sainteye/claude-bestiary), by the same person — a status line
that draws each project a creature and polls git, the deploy and the service health it needs to
draw them. Those polls are what lands in that directory, which is how Clawdline shows a deploy row
without ever reaching the network. Another machine will have a different tool there, or none.

**Clawdline never writes them**, a missing file is a legitimate answer, and `state: "none"` means
that tool found nothing worth reporting — not that the repository has no runs. So an empty deploy
cell used to have two causes wearing one face: there is no run, or nobody is writing these files
any more.

**It now says which.** The workflow file carries a `why` beside a state it has nothing to show
for, and until 2026-09-21 no line of this repository had read that key — a person asked twice why
their GitHub row was blank while `{"state":"none","why":"stale-fail"}` sat in the file explaining
itself. `deployQuiet` on `GET /v1/sessions/{id}/info` and `/links` now carries which kind of
silence it was (`no_file`, `unreadable`, `state_not_drawn`, `no_address`), the producer's own
`state` and `why` untranslated, and the file's own `updated_at` — which is how a poller that
stopped is told apart from a project between runs. The dot is unchanged: a state this daemon does
not know still draws nothing, because a red mark that is always wrong is worse than no mark. No
guard goes red when that tool stops writing, and nothing here can make one:
`internal/adapters/projectlinks/status.go` says so beside the code that reads them, and the
console's sentence for each kind is in `web/console/src/overlays/links-note.ts`.

**A `running` row has an age ceiling, and so does the projection that serves it.** On 2026-09-24
a deploy finished at 09:45 and a phone opening that session at 11:14 was shown a bar at 100%.
Two things let that happen. The link projection (`projectlinks/cache.go`) served what it held
however old it was and refreshed behind the request, so the first answer after a quiet hour was
that hour's `running`; past `ServeStaleFor` (two minutes) it now reads again first. And a
workflow file left at `running` by a producer that died before its verdict was drawn for as long
as the file stayed; past 1800 seconds without a rewrite — the ceiling the producers themselves
use — it is now the quiet `running_stale` instead of a row.

That `why` vocabulary is the producer's and is not closed, so neither Go nor the wire maps it:
the console turns the words it knows into sentences and says an unknown one as the word it was
given. A reader that kept only what it recognised would be silent again the first time that tool
learned a new one.

## The broker

The broker is everything under `/v1/orchestrator/*`: dispatching a child session, collecting its
result, recording what landed, and the coordination around that. It lives in
`internal/app/orchestrator`. [broker.md](broker.md) lists its routes and where it deliberately
differs from the Swift app it replaces.

- **Dispatch.** The caller writes `task.json` into the task directory and posts the task id, a
  secret and the inventory generation it read. Posting without a current generation is refused as
  `stale_inventory`, and the refusal carries the current inventory, so the retry is one round
  trip. Claims are checked against every live task before a terminal opens. The daemon writes
  `CHILD.md` and types one line into the child's composer, and only once it can see a composer:
  a dialog is never typed into.
- **Collection.** A beat, every five seconds by default, reads each live task's `result.json`,
  applies timeouts, and notices a child whose terminal disappeared.
- **Completion.** A finished task is announced to the root session that asked, with a notice id
  that retries keep, until the root acknowledges it. After repeated failures the notice becomes a
  dead letter and a person is told.
- **Landing.** A delivery is `landed` only when git ancestry proves the target branch contains it.
- **Coordination.** A machine-wide coordinator role, leases that expire, waits, messages between
  sessions, handoffs of a whole line of work, root assignments, task graphs, and reclaiming
  worktrees that are proved to be landed.

The theory under the coordination routes, one `Obligation` model for waits, landings, handoffs
and dead letters, is in [coordination.md](coordination.md). The full design analysis is in
[broker-design.md](broker-design.md).

## The store

One SQLite file, `clawdline.sqlite3` in the state directory, through `modernc.org/sqlite`, which is
pure Go. There is no cgo anywhere, which is what lets one machine build every platform.

- **One write right.** Every write is one `BEGIN IMMEDIATE` transaction: the read that decides,
  the decision and the write happen inside it. SQLite's lock keeps out every other writer, whether
  that is another goroutine, the CLI or a second daemon (`internal/adapters/store/tx.go`).
- **One fact, one transaction.** Something that can be recomputed is not stored.
- **Effects after facts.** Typing into a terminal, opening a tab or making a checkout is recorded
  in an outbox, in the same commit as the fact that owes it, and runs afterwards. An effect that
  was started and cannot tell whether it happened, such as bytes typed into somebody's terminal,
  is recorded `unknown` and not repeated (`internal/adapters/store/outbox.go`).
- **One spelling of idempotency.** Request receipts are keyed on `(scope, actor, key)`. The same
  key with the same request replays the original answer, and the same key with a different
  request is refused (`internal/adapters/store/receipts.go`).
- **Everything that accumulates has a limit**, a rule for what happens when it is full, and someone
  who finds out. That is the capacity register (`internal/domain/capacity`, `GET /v1/capacity`,
  [limits.md](limits.md)). `clawdline doctor capacity --drill <row>` fills one row on purpose, in a
  throwaway directory, so you can see the warning that fires.

## Work

The Board runs on Work system v2 ([work-system-v2.md](work-system-v2.md), which wins over older
board designs). Its routes are under `/v1/work/v2/`: items, reference images, the Epic gates
(`gate-export`, `gate-purge`, `gate-decision`), `seen`, `persona-suggestion`, Session to-dos
(`session-todos`), human interventions, proposals, and Agent writes under `/v1/work/v2/agent/`.
Items carry steps, documents, phases, Epic children and landing evidence (`internal/app/work_v2*.go`),
in the same SQLite file as the broker, so landing evidence and an item's state can be read in one
transaction. A person's quick to-dos for a Session are the `session_direct_todos` table. The old
v1 `/v1/work/board`, `/v1/work/backlog` and `/v1/work/items/…` paths have no handler.

| | Routes | Created by | Closed by |
| --- | --- | --- | --- |
| Board item | `/v1/work/v2/items`, `/v1/work/v2/items/<id>/…` | a person, or a Session on a person's message | its owning Agent's transition requests, or a person |
| Session to-do | `/v1/work/v2/session-todos/…`, `/v1/work/v2/agent/session-todos/…` | a person, or its Session | the person or its Session |
| Broker to-do | `/v1/sessions/<id>/todos`, `/v1/orchestrator/sessions/<id>/todos` | the broker | the broker |

Proposals and decisions (`/v1/work/proposals`, `/v1/work/decisions`, and v2 proposals) are where a
person joins in. Display states are derived from evidence each time they are read, never written
back. [board-redesign.md](board-redesign.md) has the earlier reasoning.

## Session reasoning effort

The Session information sheet places an ordinal reasoning-effort meter immediately below
model selection, including for read-only viewers. Its ticks show order, not percentages or
comparable amounts of computation between providers or models. Unknown levels remain text;
an absent reading says that the Session has not reported it yet.

Codex reports `effort` from its newest `turn_context`, with its startup card as evidence before
the first turn. A switch may therefore appear only when the next turn starts. Claude Code
reports `perTurnEffort`, falling back to `effort`, from its newest real parent assistant record;
sidechain and synthetic replies do not replace that reading. When the optional status-line
cache retains Claude Code's live `effort.level`, that reading takes precedence. No machine-wide
default is presented as a Session measurement. The same info payload crosses the Cloud relay.

## Schedules

A schedule is a task template with a local wall-clock time and a catch-up window. The clock ticks
once a minute and asks only about the most recent occurrence. An interval counts from the later of
the last run and the moment this daemon first saw the schedule, which is stamped when it is read.
The rule exists because the first version fired every restored or copied schedule on the first
tick. [schedules.md](schedules.md) has the rules; [plan.md](plan.md) §3.2 has the incidents behind
them.

## Cloud

Off by default, and a failure in it never stops the daemon.

- `internal/domain/cloud`: the envelope, canonical JSON (a safe-integer subset of RFC 8785),
  AES-256-GCM with a 12-byte nonce, Ed25519 signatures, HKDF for pairing, health pairing, the
  replay window, channels, the ledger, key epochs and rekeying, and CPace over ristretto255 for
  browser invitations (the one primitive that brings in a dependency, `github.com/gtank/ristretto255`).
  Checked byte for byte against known-answer vectors.
- `internal/adapters/cloud`: the line (`wss://…/v1/connect?role=machine`, the challenge handshake,
  backoff, an outbound spool), plus the account client, the device roster and the devices this
  machine pinned itself. `internal/adapters/cloudkeys` holds key files (mode 0600).
- `internal/transport/cloud`: the seam between the line and the daemon's routes, the link and its
  open retry, the machine's half of pairing, and publishing session rows for the hosted console.
- `internal/app/cloudops`: the commands a viewer can send. **A Cloud command is answered by the
  same route handler, behind the same gate, as a local request**, so there is one set of
  permission checks, not two.

Trust in a viewer is decided on this machine: a device it revoked is always refused, and a device
it pinned during pairing comes before anything the account's roster says. The daemon rechecks `cloud_enabled` and the viewer's operation grant before applying an effect. [cloud-wire.md](cloud-wire.md) is the wire specification; [the implementation record](records/cloud-wire-implementation-2026-09.md) holds what was
measured. [remote.md](remote.md) draws the line between the free product and Cloud.

## The shell and the web

The rule: **every screen is built in the web console, and a native shell keeps only what a web
page cannot do**: its own window and its level, a global hotkey, the terminal's tab, the
clipboard, notifications and the notch. All data and every action go through the daemon's routes.
A shell never touches session data itself.

- **Web to shell**: `window.webkit.messageHandlers.<name>.postMessage({kind: …})` in WebKit
  (WKWebView, and WebKitGTK uses the same name), and `chrome.webview.postMessage` in WebView2.
- **Shell to web**: a `CustomEvent` on `window`, because a message handler has no return value.
- **Signing in**: the shell reads the daemon's local token file (mode 0600) and puts it in the
  webview's cookie store before the first load, so the token never passes through page script or
  an address bar.

The macOS shell starts the daemon bundled inside the app, never one found on `PATH`, so a shell
never talks to a daemon from a different build. [shell-bridge.md](shell-bridge.md) lists every
message, screen by screen, and ends with the minimum a Linux or Windows shell has to implement.

The macOS console window extends its content into a transparent, hidden title bar. Native
close, minimize and fullscreen controls share one compact row with the local/Cloud switch;
navigation stays on the right and blank header space drags the window. There is no permanent
address field or separate window-title row. The local and Cloud webviews retain their separate
cookie stores, page history and zoom settings. This is native shell chrome, so it does not add
window controls to the hosted console or the phone.

The web side is three npm workspaces:

| | Holds | Imports |
| --- | --- | --- |
| `web/contract` | the generated types | nothing |
| `web/core` | the API client, refusals, the fleet store and its ordering rules | no DOM, no React, nothing bundler-specific |
| `web/console` | the React DOM screens | both of the above |

`web/console/src/ui/ProjectPicker.tsx` is the shared project selection control used by
the work board (including its create sheet), the usage overview and the ops documents page. It accepts caller-owned IDs,
labels and marks; callers retain their surrounding layout and control dimensions. The control
owns its non-native menu, keyboard navigation, dismissal and optional refresh on opening.
Usage filter choices come from configured project places, using their configured names and marks.
Their IDs match ledger options by SHA-256 of the exact path, as in `overviewProject`, never by
basename. Only configured projects accepted by the current usage response are offered; historical
Session-only paths and unattributed usage do not become project choices. The all-project reading
and its aggregation remain unchanged. If configured places cannot be read, the all-project
choice remains available. [Console loading inventory](console-loading.md) records the stable
screen IDs and the first-read skeleton behavior.

`core` asks its host for two things: `fetch`, and a stream transport. That split exists so a
future React Native app can reuse everything below the screens ([plan.md](plan.md) §3.1).

## Platforms

The daemon is portable. What it reaches out to touch is not: terminals, the clipboard, the
keyboard, secret storage and the desktop. Each of those is a port with a per-platform adapter,
and a platform that cannot do something says so by name instead of pretending.
[cross-platform.md](cross-platform.md) goes feature by feature and records what each platform
shows when it cannot.

### Settings navigation

The local console settings page has one tablist for browser, work, status, workflow, Chrome,
general machine settings, voice, remote access, session dispatch and dispatch rules. Machine
panes share one mounted `SettingsWindow` with a controlled stable pane name; switching
machine panes retains the window-level settings state and in-flight writes. Leaving the machine settings
unmounts the window so background reads and listeners stop. Its embedded mode still uses the browser
settings API and excludes privileged Cloud sign-in and pairing controls.
Cloud browsers expose every Settings area; the machine's own rows appear only on a local console.
The standalone `settings.html` document and macOS settings window have been removed; the local
browser console embeds the machine-authorized controls in its Settings areas
([Settings page](settings-page.md)). Update deep links open Version and updates.

### Experimental community view plugins

[View Plugin v1](plugins/view-plugin-v1.md) defines the browser-local runtime in
`web/console/src/view-plugins`: an IndexedDB archive registry, a fixed fleet projection covering all
authorized machines and Projects, an opaque srcdoc iframe and a dedicated MessagePort SDK.
The shipped views (`plugins/session-codecraft`, `session-departures`, `session-galaxy`,
`session-kaiju`, `session-lantern-deep`, `session-night-city`, `session-orrery` and
`session-territory`) are independent static ZIP packages, not compiled page modules. The withdrawn
List, Pop and Deadpan identities stay reserved in `view-plugins/retired.ts`.
Each new package supplies a validated, embedded PNG cover. Packing, import and
publication checks refuse a missing cover; the library and launcher use package
artwork rather than an ID-based generic image. Exact previously shipped archives
retain their code and receive authored artwork through a digest-bound compatibility
mapping. Other older stored packages stay readable but need a cover before publication.
Local uses the existing fleet snapshot; Cloud uses the authorized pinned Session
projection source. Neither grants generic API calls or changes the classifier or
broker. The sidebar owns management. The bottom status-bar entry opens
installed views directly (or a compact picker), with a fresh authorized read per
opening and no scope-selection screen. A trusted return control sits below the
iframe, leaving the visible header to the package. Installation reviews the fixed access.
Source namespaces keep cross-machine Session and Project identities distinct;
partial availability is explicit and navigation rechecks the owning source.
Machine-owned installation and cross-device package distribution are deferred.

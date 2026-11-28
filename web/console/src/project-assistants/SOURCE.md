# Bots module integration and source record

## Local roster stream boundary

`SourceClient` optionally exposes `canRoster()` and
`subscribeRoster(request, receive, signal): Promise<void>`. The captured
`ProjectAssistantSourceClient` admits this route only for a local account and
API level 71. Cloud and older clients retain their snapshot methods; the
ordinary Cloud recorder explicitly refuses the local SSE URL.

Each subscription opens one fetch with the normal captured transport and
credentials, without retry, polling, cursor storage or React application.
`validateRosterFrame(value, request)` is also exported for injected clients.
It validates the complete frame, generated metadata enums, safe integers,
key/Project/conversation/source relationships, read cursors, row budgets and
control/data invariants before returning; absent changes become an empty array.
Removed entries may include a fully validated summary. Replay may repeat keys
and revisions, and unread counts remain absolute values.

The incremental decoder accepts UTF-8 and LF/CRLF across arbitrary chunks,
including multiline JSON data. It independently enforces the existing 8 MiB
plaintext and 4096-byte cursor budgets. SSE prefixes and delimiters do not
reduce the plaintext allowance. Comments and unknown fields are discarded
incrementally; their incomplete lines never accumulate. Event names are bounded
by the generated enum, and retained data lines share the plaintext budget.
No new capacity limit is introduced.

The client rechecks its captured authority after transport, after each read,
and immediately before each publication, including after JSON parsing. Wire
readers are opaque source-issued identities, not the host's logical `local` or
account reader label; authority stays with the captured transport/grant. Read
cursor key/conversation relationships are validated, and writable flags are
composed with the live grant. Caller abort rejects with `AbortError`; lifetime revocation retains
`pa_revoked`. Both release listeners and the stream reader. Failed HTTP retains
the existing transport/source refusal envelope. `RosterStreamFailure.kind`
distinguishes malformed framing, capacity refusal, unexpected EOF, resync and
closure. Explicit terminal controls are delivered once and then reject with
their typed terminal reason. No terminal path acknowledges a cursor.

The source behavior follows Codync `9f67eb09084db61b3cca9c84a11bc03df9de29b7`
(`host/src/api/events.rs` and `apps/desktop/src/renderer/store/bot-sync.ts`):
subscription precedes catch-up and repeated durable facts are replacements.
The real Node HTTP SSE test exercises the actual source client with a synthetic
read-only local grant and observes server-side connection closure after caller
abort. Pure and captured-source tests cover split bytes, hostile rows, limits,
authority replacement and terminal paths. `Bots` applies this optional local
stream through `followLiveRoster`: one serial subscription, absolute row
replacement and source-owned revisions, with no List polling. Completed
snapshots and validated change frames alone advance its applied cursor. A
partial snapshot restarts fresh; disconnection marks retained rows stale and
uses the existing 3-second refresh interval only to reconnect. Authority denial
clears rows and stops. Older and Cloud sources keep one serial snapshot
refresh per machine. A held request delays that machine's own updates while
other machines continue on the usual cadence. A failed refresh keeps the last
readable roster for that machine and marks its rows stale. The tower reports
stale rows, and dims the background when every Bot on the displayed scene is
stale.

Cloud roster snapshots are independent of an open chat. For API 132 sources,
the open chat can hold one bounded event read until the source commits a
change to that conversation. The ordinary event cursor still decides which
rows appear, and an absent or refused follow capability uses the normal
polling cadence.

The client keeps at most the registered `bots.roster_client_rows` (1,000),
including removal revisions that prevent stale replay from resurrecting a Bot.
At capacity it requests a fresh snapshot; a snapshot still exceeding that
budget stops with a typed capacity error. Hidden rows retain their validated
management summary, while true deletion leaves a key-only marker. Browser
occupancy is not visible to the source capacity endpoint and is reported unknown.

The same-store HTTP/browser fixture exercises English desktop and Traditional
Chinese mobile dimensions without navigation: activity, writing, permission,
completion, exact replay, independent readers, disconnect/cursor resume,
hidden-management controls, deletion and revocation. It observes zero List
requests, at most one connection per source, the original animated line art,
and reduced motion. It starts no Bot/provider/model. This proves local fixture
composition; it does not prove encrypted Cloud streaming or a physical phone.

The roster uses the existing approved BR-06 SVG outlines, eye strokes and
identity palette. Its activity states follow Codync `9f67eb09084db61b3cca9c84a11bc03df9de29b7`
(`BotRow.tsx` and `host/src/agent/bot/updates.rs`). `Avatar.tsx` supplies the
working glance/blink and waiting-ripple timing. Its moving surface light becomes
a rotating three-color SVG gradient; its radial wave becomes a faint expanding
copy of the outline. The original outline and eyes retain their geometry. A
blurred outline beneath the sharp stroke supplies a static neon halo, including
in the picker. Each saved identity color maps to a fixed set of gradient stops;
storage and transport remain unchanged. Idle/reduced-motion rendering retains
the gradient and halo without motion, and off-screen/hidden avatars stop
scheduling frames. Each avatar owns unique gradient/filter IDs.

The rendering and picker acceptance can be rerun with installed Chromium and
WebKit, without a daemon or provider request:

```sh
BOTS_ARTIFACTS=/absolute/output/directory PLAYWRIGHT_MODULE=/absolute/playwright/index.mjs \
  node web/console/tools/project-assistants-avatar.e2e.mjs
```

This exercises static halo visibility, animated working light, waiting waves,
reduced motion, all eight shapes and identity colors, independent SVG paints,
and English desktop / Traditional Chinese phone-width layouts. It does not
establish production deployment or physical-phone acceptance.

The small thinking orb adapts that commit's actual desktop Canvas implementation
(`components/ThinkingOrb.tsx` and `lib/theme.ts`). See `third_party/codync` and
the console's shipped `public/licenses/` copies for Apache-2.0 and MIT attribution.
The roster subscription is connected for local API71 sources. The encrypted
Cloud transport continues to refuse the local-only stream URL.

The chat header derives its mood from the detail head's current turn and
pending-input count, guarded by current source freshness. `WorkingTransition`
adapts Codync's `views/thread/WorkingTransition.tsx`, `components/Overlay.tsx`
presence and `views/thread/thread.css` at the same pinned commit: preserve the
last activity during the 420 ms height/opacity/transform exit, cancel cleanup
on restart, show the initial snapshot without an entrance, and skip motion
when requested. The chat indicator reuses `ThinkingOrb` working/listening.

Both global entries receive a mood aggregated across readable, visible,
current Bots, with needsInput before working before idle. Identity and unread
remain independent. The host follows the existing roster stream while Bots
is closed; snapshot-only sources retain the existing 15-second interval.
Read/stream failures keep unread counts but mark cached activity stale.
The host releases its stream while the open Bots view owns the subscription.
Run `web/console/tools/project-assistants-motion.e2e.mjs` with the same
`BOTS_ARTIFACTS` and `PLAYWRIGHT_MODULE` variables for the real host/chat/dock
acceptance. Its synthetic source never starts a model or writes to the daemon.

This removable React module implements the approved BR-01 through BR-06 presentation against `docs/project-assistants-handoff.json` (`project-assistants.v1`). It does not enable the feature, add a router entry, install an adapter, start a model, mount a recorder, or contact upstream services.

## Public entry points

- `Bots(props: BotsProps)` from `Bots.tsx` receives `sources: readonly SourceClient[]`, `onClose: () => void`, and optional `language: string` (English by default), `accountKey: string`, `readerID: string`, `viewState: ViewState`, `returnFocus: HTMLElement | null`, `onOpenWork: (ProjectAssistantWorkLink) => void`, `manageHistory: boolean` (false by default), and `onSelectionChange: (ProjectAssistantBotKey | null) => void`.
- `BotOrb(props: BotOrbProps)` from `BotOrb.tsx` receives `onOpen: (opener?: HTMLElement) => void` and optional `language`, `unread`, `pendingPermissions`, and `mood`. The host sums counts only from currently readable sources. The global entry always uses the approved blob and `#e39567`; it never derives appearance from a selected Bot.
- `SourceClient` is defined only in `client.ts`, with readonly `machineID`, `authorizationRevision`, generated request/response types, final `AbortSignal` arguments and optional live-roster support. It is injected. No global active-machine fetch is created here.
- `createViewState(storage?)` from `view-state.ts` retains staged drafts, reply IDs, reading positions and recovery-required scopes. Supply one host-owned instance to preserve these through host remounts. Drafts use account namespace, machine ID and Bot ID, and flush on leaving or hiding instead of per keystroke. Without an explicit account key the source grant namespace is used, so renewed authorization does not reuse another account's drafts. The host should always supply its authenticated account namespace and reader principal.
- `words(language)` and the exported `en` / `zhHant` tables from `words.ts` provide English and Taiwan Traditional Chinese together. Register every key as `projectAssistants.<key>` in both shipped catalogs and register this table with the source catalog checker. No shared catalog was edited by PA-04.

`Bots` always mounts with no selected Bot. Phones show roster, then chat, then roster; desktop shows the roster beside an empty selection prompt until selection. The module can own its nested history with `manageHistory=true`. If the shell owns history instead, leave it false and use the host's route coordination; do not assume `onSelectionChange` itself supplies native Back handling. The host must retain the original Sessions surface, origin route, focus and list scroll, and unmount the feature on `onClose`. Save the actual opener supplied by `BotOrb.onOpen` before hiding Sessions and pass it as `returnFocus`; hiding the origin blurs it before the feature effect can inspect `document.activeElement`. The module restores that exact opener's focus without scrolling. An existing feature instance should be remounted for each orb entry.

Root owns feature admission (default off, hidden if never enabled), Session entry positioning, all-source account lifetime, Cloud permission routes, transport, work destinations, production catalogs, shared capacity registrations, and the existing recorder / call dock. `Composer.tsx` now reuses the existing voice recorder: recognized text is appended to the current draft, and the person still submits it. This is Bot dictation, not a continuous Bot or group call. A call-owned conversation/history, spoken Bot replies and end/late-result boundaries remain separate construction work. Root must verify real voice controls remain usable in the production shell; the fixture uses a synthetic control and opens no media stream. The adaptation table below records the original v1 delivery; see [current remaining runtime boundaries](../../../../docs/project-assistants-runtime.md#remaining-codync-runtime-construction) for later source capabilities and unfinished work.

## Reuse and deliberate adaptations

Upstream: Codync `234219cef2d3f991f0f7225ba89e3c99cdd34177`, Apache-2.0. Preserve the full original [LICENSE](../../../../third_party/codync/LICENSE), [NOTICE](../../../../third_party/codync/NOTICE) and [derivation record](../../../../third_party/codync/DERIVATION.md), already included by the foundation. Copyright 2026 Po Kai Lee and Codync contributors.

| Upstream path under `apps/desktop/src/renderer/` | Retained behavior | Adaptation |
| --- | --- | --- |
| `views/thread/composer-keyboard.ts` | Codync uses Enter to send | Since the person’s 2026-11-23 decision, Bots matches it where there is a mouse and keyboard: Enter sends, Shift+Enter (or Alt+Enter) is a newline, and Ctrl/⌘+Enter also sends. “Desktop” is the pointer, not the width: `L.keyboard()` (`hover: hover` and `pointer: fine`, the test the Session composer uses), read on every key press. A phone or touch tablet keeps Enter for a newline and the Send button for submission; an iPad with only a keyboard attached still reports a coarse pointer, so Enter stays a newline and ⌘+Enter sends, while an iPad with a trackpad or mouse behaves as a desktop. Enter never sends during an input-method composition (composition events, `isComposing`, keyCode 229), chooses the open @ mention instead, and sends only when the Send button would: otherwise it does nothing, adding no newline. `enterKeyHint` is `send` on a desktop, `enter` on touch. |
| `views/thread/Composer.tsx`, `DestinationComposer` | Destination keyed editor, drafts outside editor, quoted reply, wrapping mirror | Drops Electron IPC, attachments, slash/mention, plugins, calls and dictation. CSS grid mirror measures without collapsing the live textarea. No new line-count bound. |
| `views/thread/chat-items.ts`, `buildChat` | Stable row identity, author grouping, one-hour separators | Uses source message IDs and generated message kinds; deduplicates replay by ID and sequence order. Group exchanges, calls and upstream hooks are outside v1. History has no arrival animation, so replay never animates a duplicate. Calendar formatting uses the supplied interface language. |
| `views/thread/queued-messages.ts`, `waitingMessages` / `outsideQueue` | A queued user message appears on exactly one surface | Uses authoritative accepted/queued turn and message IDs. Running transitions restore the message to chat. No unsupported steer/unqueue buttons or upstream host version assumption. |
| `views/thread/PermissionCard.tsx`, `sortedOptions` | Allow before deny, once before persistent options; pending/outcome separation | Generated offer fence is retained. Persistent choices are visibly unavailable in v1. Fresh source and full execution fence are rechecked before answering; expiry is checked again at submission. No permission is selected by focus. |
| `views/thread/ThreadView.tsx`, `Transcript` | Earlier-page scroll-height preservation, follow/latest decision, explicit jump to latest | Uses injected per-source history and stored reading position. No upstream global store, timer constants, group or voice container. |
| `views/thread/trace-turns.ts` | Trace grouped by turn, separate from chat / unread | Typed source trace is shown only when supplied. No invented reasoning or generic narration conversion. |
| `views/BotRoster.tsx`, `views/BotRow.tsx`, `Preview` | Semantic selected row button, composite source identity, permission/activity/latest preview priority | Flat authorized roster, activity sorting and independent opaque source cursors replace upstream store sections, dragging, pins and updater dependencies. |
| `components/Avatar.tsx`, `characterPath` | Eight geometric silhouettes and paired eyes | Exact reviewed BR-06 outline paths and palette from the approved design `build.py`. No canvas cache, dots, provider marks, role icon coupling or arbitrary SVG. Unknown appearance renders a safe fallback without rewriting stored data. |

The approved previews were all visually inspected before implementation. Actual module screenshots and interactions are synthetic fixture evidence, not production API / Cloud acceptance. The fixture intentionally contains same-name / same-ID Bots on two machines.

## Verification and remaining integration

Run the `.test.ts` and `components.test.mjs` tests through the existing console runner. They exercise observable drafts, fences, replay/grouping, queue transitions, composition, source grant invalidation and rendered controls. The e2e harness additionally builds an in-memory bundle, starts one temporary server bound to `127.0.0.1`, rejects all `/v1` calls, exercises Chromium and WebKit at 390 and 1440 pixels, records BR screenshots and requests in both languages, checks bounded600-event entry, frontier continuation, live-history races, offline/disabled history and opener restoration, and closes every page/browser/server in `finally`.

```sh
PLAYWRIGHT_MODULE=/absolute/path/to/existing/playwright/index.mjs \
  BOTS_ARTIFACTS=/absolute/task-owned/evidence-directory \
  node web/console/src/project-assistants/bots.e2e.mjs
```

No dependency is installed by the harness. Its fixture has no real provider, Cloud account, personal Session, microphone or model. Real native read-only enforcement, native memory isolation and resume remain typed unavailable until independently proved by adapter owners. Actual metadata persistence across daemon restart, cross-device monotonic reads, production Cloud grants, physical iPhone keyboard/gestures, runtime work dispatch and production voice coexistence require the integrated candidate and their owning acceptance steps.

The registered chat separator gap is 3,600,000 ms and event refresh interval is
3,000 ms. List/history/view request sizes reuse the frozen 100/100/256 limits,
16 pending turns and 4096 cursor bytes. Chat event polling is serialized, only
scheduled for a visible online writable source, aborted on hide/destination/grant
change/unmount, and stops on failure until manual refresh. Local roster updates
use the separate stream lifecycle described above.

Authenticated persisted messages and work links belong to the exact source machine, Bot, full Project (machine, project ID, canonical ID and kind) and conversation. Their original execution binding and generation remain visible after replacement. Both the event envelope and its nested durable payload must match that scope; initial history, earlier history and recovery snapshots apply the same filter. Permission offers, turn control and traces still require the complete current execution fence, including binding and generation. This UI distinction does not relax native callbacks or Broker work ownership, and does not introduce a model-controlled native trust entry point.

Chat entry now calls the additive API59 `view(snapshot)` directly with the
selected summary's captured conversation. The consistent mandatory snapshot
replaces the window/control state and adopts the source epoch and machine
`head.event_frontier`. It never initializes via GET/history, replays events
from zero or falls back to Export. Refresh uses one bounded `view(events)`
page and advances only to the last included event. History uses opaque live
cursors; work facts merge by identity and observation sequence, including
facts from older executions. Page heads do not move replay past unseen events.

An expired cursor or changed execution fence latches account/Bot recovery,
clears current actions and attempts a fresh bounded snapshot. Snapshot failure
preserves the existing window and draft and stops background recovery. Returning
to the Bot, remounting the same host or making the page visible retries one
bounded snapshot read. The latch stays set until a validated snapshot is
published; a failed read retains its source error and never becomes a synthetic
read-only refusal. The refresh action also retries the read. A fresh
mutation preflight uses this same bounded snapshot port, checks current source,
epoch and full fence after the await, and never advances the displayed replay
cursor. A snapshot with no receipt information cannot resolve an unknown effect.
The existing ViewState holds one unresolved intent/receipt for each account/Bot,
without a new registry, storage format, TTL or automatic effect replay.

Permissions and traces load one summary page, show the exact source totals and
require manual more. Only a complete current-fence stored permission detail
renders answer options; unsafe and persistent options keep the existing denial.
Trace text is fetched only after selection. Capacity refusals retain source
error codes and never produce truncated successful details. See
[the bounded UI record](../../../../docs/project-assistants-read-ui.md) for
validation, race coverage, rerun commands and the remaining integration gates.
Memory inspection/explicit export remain manual transfer operations, with the
pre-existing complete-archive capacity limit; they are not recovery paths.



Removal consists of deleting this subtree and the explicit fixture HTML, then removing only root-owned imports, page admission, entry slot, route coordination and catalog/table registrations. Do not delete persisted Bot data, Project memory or existing voice owners. No production integration import is introduced by this module commit.


## Source-owned Project configuration catalog

The form retains the approved compact settings and original avatar system.
The pinned upstream `views/bots/NewBotView.tsx` and
`views/bots/BotEditorView.tsx` separate the selected computer, Agent picker and
Project destination; this adaptation uses source-registered IDs instead of a
filesystem picker. No arbitrary directory, provider-ready fixture or global
active-machine lookup is introduced.

The SourceClient retains the API58 catalog method
`projects(ProjectAssistantProjectsRequest, AbortSignal)` and returns the
frozen `ProjectAssistantProjectsResponse`. The host's API58 transport owns the
independent `/v1/project-assistant-targets` route and current captured grant.
`catalog.agents` controls configuration choices only; status capabilities
continue to describe native execution and memory verification separately.
The form does not filter Agent choices through native capability readiness.

The first page is requested at the existing 100-row size. Load more is manual,
keeps Project IDs distinct even when labels match, and verifies the same source,
revision and agent set without repeated IDs or cursors. Initial or later errors
keep creation disabled until an explicit successful retry. Retrying an expired
cursor starts a new first page. Switching source clears only the Project
selection and catalog; name, appearance, instructions and policy remain.
Publication is fenced across initial reads, page reads, source replacement,
revocation, close and create preflight. Unknown create settings and idempotency
remain frozen through manual retry; no effect is automatically replayed.
Roster labels read one Project page only and keep ID fallback for unseen rows.

The only added visible key is `projectAssistants.projectsLoading`, with
`Loading Projects…` / `正在載入 Projects…`. Root owns the two shipped catalogs
and semantic/transparency generation. The module changes neither the original
orb and eight avatar outlines, nor Chat/history/recovery/focus/voice ownership.

Run `BOTS_CATALOG_ONLY=1` with the documented browser harness environment for
Chromium/WebKit at 390/1440 and English/Traditional Chinese. Its synthetic
sources expose unavailable native capabilities, 101 Project IDs, same-name
choices, delayed pages, cursor/revision/machine failures, read-only sources
and unknown create outcomes. The scripted first Send for a newly created Bot
returns `adapter_not_found` and invokes no native provider. These real browser
clicks prove form behavior against injected clients, not source persistence,
Server mounting or production Cloud admission. Launch failures are capability
failures, never passing browser acceptance. All pages and the temporary server
close in `finally`; the harness installs no dependencies or external service.


The create preflight status is itself wrapped in `authorized`, so its await
cannot cross a change to the current source object or authorization revision
and then call create. A second effect-entry check precedes create; the source
transport retains its independent current-grant check. The fixture can hold
status, replace/revoke authority before a host render, then release a captured
fresh interactive response. The browser assertion requires zero create calls;
selected refs and cancellation alone cannot pass that controlled scenario.
For a red control, set `BOTS_CREATE_SOURCE` to the retained pre-fix BotCreate
artifact; the harness substitutes only that local module in its in-memory
bundle and never modifies the checkout. Omit it for the delivered candidate.


The frozen candidate passed the eight normal-environment catalog browser
cases. Both retained pre-effect-fence controls failed as intended with one
create call after authority replacement/revocation; the candidate admitted
zero calls. Full request logs and screenshots were retained by the owning
root. The separate `TestProjectAssistantCatalogBridgeThroughServerAndRegistry`
passes normal and race runs against the actual local Bridge/Router/Server,
device gate and PlaceRegistry, including typed cursor/revocation errors and
zero provider initialization. These results do not establish production Cloud
signatures/networking, persistence across devices or physical phone acceptance.


## Additive bounded read port

`view(ProjectAssistantReadViewRequest, AbortSignal)` is method17. Only this
method requires API59. The existing16 methods, metadata catalog and roster
retain API58 support. Unsupported view is a typed, read-only Chat failure;
there is no old-API fallback. The captured Cloud adapter maps exactly
`GET /v1/project-assistants/{encodedBot}/view` and seven query fields to
`project-assistants.view` (read), retaining empty strings and zeroes.
Account, reader, machine, grant revision and API59 are rechecked after transport
and JSON decoding. Metadata does not upgrade native capability readiness.

The added visible key is `projectAssistants.details`: `View details` /
`查看詳細內容`. Root owns the shipped catalogs and generated registrations.
The independent pure read validator rejects malformed mode/payload, scope,
epoch, counts and cursor progression. Source tuple IDs/anchors remain intact;
an older history observation cannot replace a newer work event.

The v3 child ran32 focused helper/component/ViewState tests successfully.
Its captured-source suite passed26 of27; the existing every-word assertion
correctly awaited the backend-owned generated carry addition. The child did
not copy or weaken that assertion. TypeScript checking passed. Chromium and
WebKit were denied at launch by the restricted child environment; these are
not passing UI results. Root owns normal-environment execution of the eight
real browser groups and the original-Chat red control before module acceptance.
No product model, media, paid external API, native provider, production Cloud
or physical phone acceptance is claimed. All product model requests:0.

The default browser harness now exercises the bounded Chat matrix. Set
`BOTS_CATALOG_ONLY=1` for the preserved catalog matrix. For the original-Chat
red control, set `BOTS_CHAT_SOURCE` to the retained seed Chat source; the
harness overrides only that module in memory and never rewrites the checkout.
The first600-journal-event assertion must reject the original implementation.

The next controlled race revision retains the prior v1 Chat separately.
`BOTS_READ_RACE=permission` verifies that second-detail cursor expiry or a
changed generation latches recovery before answering. `BOTS_READ_RACE=parallel`
holds both Send and settings preflights, releases a same-fence recovery first,
then releases ignored-abort old reads and requires zero effects. It also checks
all controllers on unmount. The implementation tracks every active mutation
until its promise settles and aborts all on recovery/snapshot/unmount. Both
races are in the default eight-group matrix; the existing-engine/width/language
environment selectors are for focused red controls only. Root owns real browser
execution of v1 versus this revision; child launch refusal is still not a pass.


The v3 read boundary validates raw Source booleans/enums/capability metadata
and the consumed mandatory Bot, message, work, permission, trace and event
fields before grant composition or publication. Event kind must own exactly
its declared payload. It reuses existing generated enum values and adds no
external runtime dependency. Truthy-string Source and missing Bot counterexamples
were retained red before the correction. The same new view validation runs in
the captured transport; the original16 methods remain unchanged.

Producer-compatible snapshots may include user messages for every counted
pending turn, including running/waiting-permission states. Messages must match
both summary MessageID and TurnID; accepted/queued messages remain mandatory.
Only accepted/queued states appear in the queued footer. A conversation's
retained memory revision may precede the source head, while execution identity
still requires the complete current fence. Both legal inputs have direct tests.

The v4 identity correction preserves another legal producer shape: message and
work rows may share the same ID string. Duplicate checks use kind plus ID,
without changing the source IDs or relaxing duplicate rejection within a kind.
Root supplied a real Store Restore/Read positive control and an exact consumer
Node counterexample; the child retained its own before/after runs and passed
all14 read-view helper tests. Chat, fixture, harness, transport and ViewState
remained byte-identical to v3 for this correction.

Normal v5 browser execution subsequently exposed that the second permission
detail error still reached display without invoking recovery. The v6 actual
permission attempt is wrapped in `withPermissionRecovery`; a late expiry or
changed generation locks the still-current scope and rethrows the original
error, while a stale account/source cannot lock another scope. A direct delayed
operation test checks latch/effects/error identity and no retry; all9 component
tests pass. The mobile browser route now goes Chat → Bots → Sessions before
the existing opener-focus assertion. These correct the observed failed paths;
they do not turn the failed v5 matrix into a passing UI receipt. Normal eight
groups and the retained red controls remain the root's acceptance gate.

## Human memory controls

`MemoryPanel.tsx` exposes the existing human `saveMemory` and source-aware
`forget` operations through the Bot's Memory panel. People enter literal notes
and select saved text rather than copying provenance identifiers. Server-owned
manual provenance, current Project/reader authority and expected revisions stay
unchanged. The panel lists only active entries and reports the retained forgotten
source count; history and external Project/native memory remain separate.

Each uncertain memory mutation retains its exact command, entry identity and
expected revision for an explicit retry. A different mutation cannot replace an
unresolved one. Confirmed writes clear their intent before a display refresh,
so a failed refresh cannot duplicate a saved note. Closing the panel retains an
unconfirmed note/selection until it is reopened in the same Bot chat. These
metadata operations never construct an ACP provider or run a model.

Navigation uses distinct `pagehide` pause and `pageshow` resume handlers. A page
may still report visible while leaving; that state must never start a new
event read during teardown. Draft flushing and owned read cancellation remain
shared with ordinary visibility changes.

## Explicit pre-send alternate settings

The source-qualified existing-settings control follows the directly inspected
Codync `9f67eb09` `Fallbacks.tsx` `FallbacksRow`/`FallbackRow`: ordered numbered rows,
add/move/remove saved with the form, and distinct-login choices.
`FallbackSourceScope` carries only the selected SourceClient from Bots into its
settings descendant. An older injected client has no editing capability by
default. API72 gating remains independent of installed-native qualification.
The Add picker reuses `PaSelect`; rows reuse the `pa-rules` list style.
API82-qualified sources also carry each fallback step's selected login profile.
Per-step model options, rest status and switch-back are not carried (see the doc).
Original version/configuration are captured on mount; unchanged alternates are
omitted, clearing is explicit, and uncertain saves retain a locked visible form.
See [the fallback boundary](../../../../docs/project-assistants-fallback.md)
for the real TCP/browser fixture, its known source-event projection limitation,
and the native/status/switch-back work that this increment does not complete.


## One information-panel settings draft

Details and Bot settings share one mounted `BotSettings` editor. Details owns
standing instructions and the primary Agent/model, login and fallback summary.
Bot settings shows only the secondary disclosures and a link back to the same
conversation setup draft. Library and memory keep their existing independent
panels. The common editor retains draft and unknown-outcome state across tabs
and panel closure; explicit Save/Cancel keep their existing version fencing.

`SettingsDisclosure` mounts its content only after the first explicit expansion,
then keeps it mounted across tab and editor-part changes.
Opening Details therefore does not immediately probe native model configuration,
load extension definitions or read network/rule state. The chosen login profile
still loads its source-owned status. Native login and network commands retain
their own explicit controls; Bot Save does not stage those independent actions.
See [the settings boundary](../../../../docs/project-assistants-settings.md) for
conversation-compaction gaps and the isolated browser acceptance scope.

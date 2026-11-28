# Codync reuse and evidence boundary

Pinned upstream: `leepokai/Codync` at
`234219cef2d3f991f0f7225ba89e3c99cdd34177`. This foundation ports selected pure
rules to Go and defines their integration boundaries. It does not copy or run
the entire host, Electron shell, accounts, relay, cloud or background services.
The original Apache-2.0 LICENSE and NOTICE are preserved verbatim in
`third_party/codync`; its [DERIVATION.md](../third_party/codync/DERIVATION.md)
records modifications and distinguishes completed ports from later work.

## Actual reuse in PA-01

### Fresh-session chat continuation (2026-11-16)

The additional reference for fresh continuation is CodyNC
`9f67eb09084db61b3cca9c84a11bc03df9de29b7`,
`host/src/agent/fallback/carry.rs`: `said`, `repeated(None)` and `Recap::text`.
Its unknown-window branch selects the latest 12 chat messages and quotes at
most 2,000 bytes per message. Clawdline adopts only those two bounds and the
historical-information framing, registered as `bots.carry_messages` and
`bots.carry_quote_bytes`. It does not adopt window estimates, earlier-message
budgets, catch-up, ledgers, history search, model summaries or background dreams
(daily dreaming came later, on its own: [dreaming](project-assistants-dreaming.md)).
`host/src/chat/handoff.rs::build`, `chat/context.rs::resolve` and
`agent/bot/{session,turn}.rs` were also reviewed: frozen memory/instructions,
native resume and deterministic handoff remain separate responsibilities.

The Go adaptation selects main-chat human inputs and successful Bot replies
from the one source-owned Export inside the final `Memory.WithCurrent` check.
Each excerpt retains message, turn and input IDs, sequence, memory revision,
kind, outcome and an explicit truncation flag. Text is cut only at UTF-8
boundaries. Unknown or acknowledged-unknown human inputs can preserve a topic
before any forget fence; their replies are never presented as completed work.
The existing quote provenance and forget rules apply independently to both
the excerpt and its original input. Routine, Bot exchange, host notice,
queued, withdrawn and foreign conversation content is excluded.

This is short-term context in the existing ACP prompt opening, not a memory
write or new wire method. Normal native resume receives no duplicate recap.
Older-than-window or truncated details are not reconstructed or searched for;
in particular, a truncated URL is not evidence of its missing suffix. These
changes have scripted Store/Engine/Host controls and four actual installed
Claude Code/Codex prompt writes passing fresh continuation with zero durable
memory entries. Destination deployment remains separately pending.

| Exact pinned upstream path | Retained structure/rule | Delivery classification and difference |
| --- | --- | --- |
| host/src/store/model.rs | Stable BotConfig independent of lane/entry history; avatar vocabulary, permission setting and profile | Go data-contract adaptation. Source machine/canonical Project identity is added. `auto_read` is deliberately narrower than upstream `auto`. The initial foundation omitted groups, pinning, reordering and provider switching. Later [roster preferences](project-assistants-roster.md) add local pinning and ordering without importing an upstream store. |
| host/src/agent/acp.rs | Incoming request/notification/closed stream separate from pending JSON-RPC responses | Runtime port and scripted pending-prompt/permission fixture. No ACP process client is implemented here; PA-02 ports it. |
| host/src/agent/bot/queue.rs | Per-Bot serial queue; Stop also cancels queued user messages; profile changes reach the next message | Go pure snapshot/transition/admission rules plus fixtures. Durable admission, with no pending-turn count limit, replaces the in-memory queue; a Bot may also run one to six background threads (`BackgroundThreads`). No fallback-provider chain or routines. |
| host/src/agent/bot/turn.rs | Frozen profile/memory at turn start; explicit user-visible messages suppress duplicate final text | Go `CaptureInstructions`, `VisibleReply`, memory-fence rules and executable policy fixtures. No reactions, groups, dreams or active model compaction are imported. |
| host/src/agent/bot/session.rs | Native session lifecycle separate from persistent chat; restart/resume decisions | Explicit Go ExecutionBinding/generation contract. These are Clawdline names, not a claim that upstream declares the same structs. |
| host/src/chat/outbox.rs | send_message is an explicit bubble; last final text is fallback only if no explicit message | Go visible-reply decision, message-byte ceiling and deterministic per-call/final receipt rule. No file/artifact publication tools in v1. |
| host/crates/memory/src/lib.rs, compaction.rs; docs/features/context-and-memory.md | Source-aware memory and summary/handoff lifecycle | Go revision/tombstone/provenance rules and fixed forget/resume fixtures. SQLite is authoritative; Markdown is export only. No model compaction or background dream is implemented. |
| apps/desktop/src/renderer/components/Avatar.tsx; views/BotRoster.tsx, BotRow.tsx; views/thread/ThreadView.tsx, chat-items.ts, trace-turns.ts | Roster/thread, chat/trace separation and stable character vocabulary | Source/design input only in PA-01. PA-04 extracts approved outline geometry and bounded pure behavior; it does not import upstream stores or shaded canvas. |

The Go code was written as an adaptation of these rules, not generated by
translating Rust syntax or copied wholesale. Direct unchanged copies in this
commit are the upstream LICENSE/NOTICE only. Runtime/frontend source extraction
must extend derivation records with the actual paths/functions when delivered.

The six BR-v2 images were visually inspected for this foundation. They establish
the approved static target, not a functioning browser or Cloud acceptance.
N01 fixes the global entry at blob/#e39567 independently of every Bot. PA-04
uses the design's reviewed SVG `shape_path`; retaining a path's provenance is
preferable to importing upstream canvas/theme/cache machinery. The source-map
and voice hazards supplied by the root are incorporated in the handoff.

## Provider facts supplied by the integrating root on 2026-11-12

The following local version/auth/inventory observations came from a separate
read-only provider investigation supplied by the root. PA-01 read that report;
it did not independently rerun native probes or make model calls. Private
paths/account details from that report are deliberately absent here.

| Evidence class | Claude Code | Codex |
| --- | --- | --- |
| Reported installed CLI version | 2.1.322 | 0.166.0 |
| Reported local auth command | Signed in | Signed in |
| What local auth does not establish | Entitlement, nonexpired credential in an isolated runtime or model success | Same |
| ACP executable in bounded PATH/four executable-directory/current global Node inventory | claude-agent-acp not found | codex-acp not found |
| Other private caches | Not inventoried; unknown | Not inventoried; unknown |
| Installed ACP version/protocol/model selection | Unknown | Unknown |
| Effective read-only filesystem and shell denial | Unverified | Unverified |
| Per-Bot/Project memory isolation and resume safety | Unverified | Unverified |
| Admission today | Refuse native send; metadata create/list/read remain usable | Same |

Source-only adapter fingerprints, also supplied by the provider investigation:

| Adapter repository | Source SHA | Source package metadata; not an installed version |
| --- | --- | --- |
| agentclientprotocol/claude-agent-acp | c331e178a5df47448be1a3ed2f71270c3aad2433 | 0.106.0 |
| agentclientprotocol/codex-acp | 9b2a7854599f1b02840846a60b1e902a8dd23ef2 | 2.6.0 |

An earlier no-model Codex sandbox probe failed to initialize under an outer
sandbox, so an unchanged canary was inconclusive. The root's follow-up in an
authorized native environment proved an ordinary write to the disposable
target but the wrapper's read/write attempts both stopped at argument parsing
with exit 2 requesting `--permission-profile`. Neither attempt executed its
target. This is not a successful write-denial test. PA-02 must negotiate and
freeze actual supported CLI/adapter arguments; it cannot treat a legacy flag
example as operational evidence. The root separately launched isolated
Chromium/WebKit harness pages successfully; that proves only harness access,
not Bots UI acceptance.

## Required provider evidence before admitting native mode

1. Resolve an explicitly installed executable; record exact CLI/adapter
   versions, protocol/capability fingerprint and provenance. Do not install via
   npx/registry fallback during a probe. Distinguish absent from uninspected.
2. Establish a supported authentication route in a feature-owned runtime
   directory without copying credentials or silently borrowing shared state.
3. Inspect effective system instructions, owned MCP list, model/mode and
   per-process memory settings. Reject a collision or inherited widening
   setting; prompt text and plan/manual modes do not enforce read-only access.
4. Prove native sandbox startup and a successful normally writable control,
   then deny file and shell writes, including canonical paths/symlinks/worktrees
   and separate tool processes. Native permission answers must not widen it.
5. Prove native automatic memory is disabled or isolated per Bot/Project and
   old histories/summaries cannot bypass forget revision fences. Test foreign
   Bot/Project sources and unchanged external settings/files separately.
6. Record scripted evidence separately from real provider/model behavior.
   Model prompts require a separately approved provider/request/cost cap.

Candidate controls from source inspection are not verified recipes: Claude's
explicit tool removal, owned settings/settings sources, disabled auto-memory
and auto-dream; Codex's installed-schema-supported read-only permission profile,
owned state and disabled `memories` feature. An isolated home does not by itself
retain login. Both require a proved process/tool boundary and owned MCP tools.

Pinned Codync's `host/src/agent/own_memory.rs` does not switch off Codex memory
and its test explicitly excludes Codex from switchable backends. Current
reported CLI evidence recognizes a `memories` feature. Porting that omission
unchanged would violate N02; the capability gate therefore remains closed.

Native failures use typed codes: cli_not_installed, adapter_not_found,
adapter_inventory_unknown, provider_version_unsupported, auth_required,
auth_probe_unknown, auth_rejected, auth_unavailable_in_isolated_runtime,
sandbox_unavailable, read_only_unverified, scope_expansion_denied,
memory_isolation_unverified, resume_forbidden_after_forget,
resume_unsupported and execution_effect_unknown. These are protocol values,
not claims that all corresponding real failure modes were exercised.

No usage-priced API or model request was made by PA-01: request count 0, cost 0.
No provider was installed, logged in/out, restarted or deployed. The root's
reported source probes remain attributed evidence; runtime and product
acceptance belong to PA-02/05 and the eventual authorized native tests.

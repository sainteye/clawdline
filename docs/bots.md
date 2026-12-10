# Persistent Bots: getting started

A Bot is a long-lived assistant bound to one Project. You chat with
it in the console; it remembers what you tell it, works in the Project with
its agent’s own tools, and can hand larger changes to an isolated worker
through Clawdline's Broker. The worker's result comes back to the same chat.

Bots are on by default. Open **Bots** in the Session list and choose the
starred lead assistant. The local lead and its personal workspace are created
without a Cloud account or a model request. The first chat checks the default
Claude Code and Codex accounts on this computer and shows the installation or
sign-in step beside the composer. Drafts stay in the conversation.

## What you need

- macOS or Linux.
- For a Claude Code Bot: Claude Code 2.1.323 or newer, signed in as you
  normally use it. For a Codex Bot: Codex 0.166.0 or newer, signed in, with
  its memories feature off (the default; `codex features list`).
- For a Gemini Bot: Antigravity CLI (`agy`) on macOS or Linux, signed in to
  a personal Google account. The Bot uses an isolated native profile with
  AI Credits off and retains that profile for the Bot's current conversation
  and memory epoch. Choose **Gemini** in the Bot's agent picker.
- For a Grok Bot: Grok Build on macOS or Linux, on the computer that runs
  the Bot.
- Node 22 or newer with npm for Claude Code and Codex.

Clawdline finds both programs itself, including installs from nvm, mise,
asdf, fnm, Volta or Homebrew. You do not place any files. On the first
message, Clawdline installs the ACP adapter it supplies
(`@agentclientprotocol/claude-agent-acp` or `@agentclientprotocol/codex-acp`) with your npm and checks it
against a fixed digest. This takes a few seconds, and later messages reuse
it.

## Change the Bots setting

**Settings** → **Persistent Bots** controls Bots on this computer. A saved
off setting stays off after an update. Local-first Bots keep their source
identity and history when the computer later registers with Cloud. Cloud
viewers cannot access those local-first Bots yet. Machines with an existing
Cloud identity keep their current Bot source and pairing rules.

From a terminal, the same switch is:

```sh
clawdline project-assistants enable
```

`clawdline project-assistants status` shows the current state.
`clawdline project-assistants disable` turns Bots off and keeps saved Bots
and conversations. `clawdline project-assistants setup-claude` runs the
first-use setup ahead of time and prints which Claude Code version it found;
`setup-codex` does the same for Codex. `clawdline project-assistants archive
restore|export --database FILE …` is an offline recovery command: it exports one
Bot's archive or restores one into an explicitly named new database file, never
the daemon's own.

## Manage Bots from a Session

`clawdline bot` manages the running local daemon's Bot source. Run it on the
computer that owns the Bot, including when the Bot is visible through
app.clawdline.com. The daemon needs API level 134 or later. The commands print
JSON on stdout. List and show return Bot IDs, names, Projects, Agents,
visibility and versions, including hidden Bots. List supports a name filter
and an opaque page cursor.

```sh
clawdline bot list --query "Verification"
clawdline bot create --personal --name "Verification Bot" --agent codex
clawdline project list --json
clawdline bot create --project <project-id> --name "Project Helper" --agent codex
clawdline bot show <bot-id>
clawdline bot rename --name "New Name" --version <version-from-show> <bot-id>
clawdline bot hide <bot-id>
clawdline bot unhide <bot-id>
clawdline bot delete --confirm <bot-id>
```

Create sets the permission policy to Ask. It saves the Bot, with optional
instructions from `--instructions-file <path|->`, without starting a model
turn. A Project Bot uses a registered Project ID. Each personal Bot gets a
new personal workspace. Rename changes the name only, and the version check
protects changes made elsewhere. Deleting permanently removes the Bot and
its conversation, memory and settings. Its Project files stay.

For create, rename, hide and unhide, repeat an uncertain write on the same
source with the original options and the `--key` printed on stderr. The
create key determines the Bot ID, so an exact retry while the Bot exists
finds the original Bot. For an uncertain deletion, check the original Bot ID
with `clawdline bot show`. Use `clawdline bot --help` for the options.

The CLI uses the machine's orchestrator token on
`/v1/orchestrator/bots`. Its GET lists by `query`, `cursor` and
`page_size`, or shows one exact `bot_id`. POST creates. PATCH renames,
PUT sets visibility and DELETE removes the `bot_id` named in the query.
Writes carry an `Idempotency-Key`. The console keeps its device grants and
uses the same Bot service and store.

## Bots settings: dispatch rules and memory for every Bot

The gear above the Bots list opens **Bots settings** as a modal (full screen at phone width) with a
side navigation: **Dispatch**, **Shared memory** and **團隊章程** (team charter) (tabs above the pane
at phone width). Its document is stored in `project-assistants/shared-settings.json`. The console
reads and saves it at `/v1/project-assistant-shared-settings` (API 116): GET with `machine_id`; PUT
with `machine_id`, `idempotency_key` (also sent as `Idempotency-Key`), `expected_version` and the
whole `settings` document. The route checks that machine's Bots authority. The older local route
`/v1/project-assistants/shared-settings` is still served. An empty document keeps the earlier
behavior.

- **Show requesters on work cards** (`peer_dispatch_cards`, off when absent). Puts the requesting
  Bot on the work card in the conversation.

- **Default agent.** Four tiles, one per agent (Claude Code, Codex, Gemini, Grok Build), each with
  the agent's own logo. An agent this computer cannot dispatch is shown as "not on this computer"
  and cannot be chosen. The choice, with an optional model and effort, is stored as `default`;
  absent means Claude Code, and Claude Code with nothing else set is stored as absent. A saved
  default whose agent later becomes unavailable falls back to Claude Code.
- **Kinds of work.** A table of rules; each row opens the kind's own page: the work kind (for example
  寫程式, 設計, 生圖), a description that helps the Bot recognize it, a Project scope, and all four
  agents as a list where the order they are picked is the order they are tried (up to four). Each
  picked agent carries a model and an effort. Claude Code and Codex are available when installed;
  Gemini and Grok when their owned session host runs, the same condition under which the Broker
  admits their dispatch. Effort lists only the values the agent's launcher accepts (Codex
  `high`/`xhigh`, Gemini `low`–`max`; Claude Code and Grok none). **Selection is ordered fallback**:
  the first listed agent available here runs the work. When none of a rule's agents is available,
  dispatch fails with `pa_unsupported` `dispatch_rule_agents` instead of silently running another.
- **Model drop-downs** read the machine's [model catalog](model-catalog.md) through
  `useModelCatalog`: one read answers every agent, no Bot is chosen, and the phone reads it over
  the Cloud word `model-catalog`. The first entry is "Agent default (<what it runs>)", meaning no
  model is named. The list shows its loading state (also while the daemon is still asking the
  agent), a failure with a retry, that the agent reported no other models, or that an older
  machine cannot list models; it opens upward when the pane has no room below. A saved model the
  agent no longer lists stays selected and is marked.
- **Precedence in `dispatch_work`**: explicit `agent`/`model`/`effort` > the rule for `kind` > the
  saved default > Claude Code. With no rule and no default, dispatch is exactly as before.
- **The Bot names the kind; the program only looks it up.** Matching is the exact kind name, case
  ignored; no keyword is read from the brief. While any rule applies to the destination Project, a
  Bot's own `dispatch_work` call must give `kind` or `agent`, and a `kind` no applicable rule names
  is refused too. Both refusals are `pa_invalid` `dispatch_kind` with `allowed` listing each kind
  with its description and `none`, which says no kind fits and runs the saved default. Before
  2026-12-04 a missing or unlisted kind silently ran the default: with Codex as the default, Bots
  never passed a kind, and design work went to Codex although the design rule named Claude Code
  first. A brief a Bot's agent relays through `clawdline dispatch` has no `kind` field and still
  runs on the default.
- **Child or Root.** `dispatch_work` opens an owned child by default (`mode: "child"`): bounded
  work that returns a branch for review. `mode: "root"` opens an independently owned Root Session
  for integration, release or a whole handed-off feature; it may merge, push, deploy and record
  landings under the ordinary Root rules, and its `clawdline session report` tells the Bot once.
  Only a turn the person started, or the holder of a request card, may open one
  (`docs/project-assistants-broker.md`, "Opening a Root").
- **Permission.** A Bot's dispatch carries no permission of its own: it is admitted exactly as a
  Session's child is, so every agent, Claude Code included, runs with the person's dispatch
  permission setting, and Grok follows the child-dispatch mapping.
- **Memory for every Bot.** Rows of text, each with a Project scope: *All Projects (including future
  ones)* by default, or chosen Projects. A row whose Projects were all removed applies nowhere. The
  rows that apply enter the prompt as `<shared_memory>`. The team charter, assigned playbooks
  and standing instructions keep their precedence. Among memories, the person's entries for
  this Bot come first, then the person's shared memory, then entries the Bot wrote or organized.
  Approving a Bot proposal keeps the Bot as its author. The latest writer determines
  authorship while earlier sources remain available for forgetting. Each Bot's settings page has **Use memory shared by every Bot** (on by default),
  stored in the same document (`memory_opt_out`).
- **Limits** (`internal/domain/capacity`): 20 shared rows, 1 KiB each, 4 KiB total; 12 rules,
  4 agents per rule; 64 Projects per scope; 256 Bots in `memory_opt_out`.
- **Project overrides** are reserved in the stored shape (`project_overrides`) and already win in
  rule resolution, but the console edits only the machine-wide lists in this version. Resolution
  (`RulesFor`) lists a Project's override rules first, then rules scoped to that Project, then rules
  for All Projects.
- **Shared memory updates.** When the applicable shared memory changes, the Bot receives it in
  its next prompt, including when it resumes the same native session and its own memory has not
  changed. The update follows the same memory delivery path for every supported agent.
- **Reply language.** Choose it in **Bots settings → Shared memory**. With no override, replies
  follow the machine's product language. The current preference reaches each Bot turn and also
  governs fixed Bot notification and delivery text. The Lead's `manage_shared_memory` tool can read
  these settings and change them when the person asks in a direct turn. Cloud and the phone
  use `project-assistants.shared-settings` and `project-assistants.shared-settings-save`.

## Team charter: how the Bots of one Project work together

Each Project can have one **team charter** (團隊章程): plain Markdown you write, in any shape you
like, saying who does what, how work flows and what must be asked of you. Every Bot in that
Project follows it, including the hidden workers that answer requests from other Bots. Where the
charter and a Bot's own instructions or memory disagree, **the charter wins**.

- **Versions.** Every save is a new version that never changes afterwards; the current charter is
  the newest version. Each version records who made it (`person`, `lead_proposal`, `restore`,
  `template`), an optional reason and when. Restoring an old version saves a copy of it as the
  newest version, so nothing is lost. A save names the version it was based on: if someone else
  saved first, it is refused (`pa_stale_version`, field `charter_version`) and you reload.
- **Asking the lead.** In a direct chat, ask the machine's current lead to edit a registered
  Project's charter, workflow or an existing Playbook. The lead reads and saves the requested
  change with `manage_project_charter`, including from its personal workspace. Saves take
  effect immediately and enter version history as edits made on the person's behalf. Each save
  requires the current version and preserves the other parts, including Playbook assignments.
  The live lead role and direct user turn are checked inside the save transaction.
  The same tool lists a Project's pending proposals (`list_proposals`) and, when the person asks,
  dismisses one (`dismiss_proposal` with `proposal_id`), the same effect as Dismiss on the charter
  page. An ID that is not pending answers `pa_not_found` (field `charter_proposal`) rather than
  success, so the lead cannot report a dismissal it did not make.
- **Proposals.** The charter page's request form and explicit requests for a proposal use
  Apply and Dismiss. A proposal on an older version goes stale (`pa_stale_version`, field
  `charter_proposal_base`). Since API 131, a Project Bot can propose edits to its own charter,
  workflow or an existing Playbook in a direct conversation or while answering a teammate
  from the same Project. The request worker makes the proposal in the visible Bot's name.
- **Removing it.** 移除章程 on the charter page (API 123, `POST …/remove` with the
  `expected_version` you read) takes the charter away. It saves a `removed` version with empty
  text: the Project then reads as having no charter (version 0), its pending proposals go, a Bot
  already in a conversation is told once that there is no charter
  (`<team_charter_update version="0">`), and a fresh conversation carries none. The removal keeps
  its number, so a charter made later is numbered after it and every Bot hears that one too; a
  removed version cannot be restored. Personal workspaces belong to one Bot and are not offered
  a charter in Bots settings.
- **When a Bot hears it.** A Bot starting a fresh conversation reads the current charter first,
  as `<team_charter version="N">`, ahead of shared memory and its own memory. A Bot already in a
  conversation reads a changed charter once, at the start of its next prompt
  (`<team_charter_update version="N">`); a charter change never restarts its conversation. The
  charter page shows, for each Bot, the version its latest prompt carried and whether it is
  working now, so you can tell who has not seen a change yet.
- **Limits** (`internal/domain/capacity`): 32 KiB of text per charter; 200 versions kept per
  Project (saving past that removes the oldest, never the current one); 20 pending proposals per
  Project (a new one is refused until you apply or dismiss one); 4 KiB for a request to the lead;
  500 bytes for a version's reason or a proposal's summary; a 256 KiB body for one charter write;
  512 charters listed per machine.
- **Routes** (API 122, paired devices with this machine's Bots authority; every write carries
  `Idempotency-Key`): `GET /v1/project-assistant-charters?machine_id=` lists Projects with a
  charter and those with Bots but none; `GET …/charter?machine_id=&project_id=&version=` reads the
  current charter with its history (`version` 0, or a retained version to read its text);
  `PUT …/charter` saves; `POST …/restore`; `POST …/remove` (API 123); `GET …/readers`; `GET …/proposals`;
  `POST …/proposal-apply`; `POST …/proposal-dismiss`; `POST …/change-request` sends your words to
  the lead. The contract is `api/v1/project-assistant-charters.schema.json`. The same operations
  cross Cloud as the `project-assistants.charter*` words, so a phone can read and edit.
- **In the console.** A Project with a charter shows a 團隊章程 row first in its roster section;
  it opens the charter where a chat would be, one card per `## ` section with a pencil to edit
  that section (its title and body as separate fields, so clearing the body never drops the
  heading; saved as the whole document with `expected_version`), pending proposals as red/green diffs with Apply and Dismiss, and Revise for charter text and workflows, a 版本紀錄 side panel with
  each version's diff and a restore, and a composer that sends a change request.
  The page rereads every ten seconds while visible, at once when the tab becomes visible or the
  charter is opened again, and every two seconds for two minutes after a change request, so the
  lead's proposal appears without a reload even in a background tab. Bots settings
  has a 團隊章程 tab listing each Project and creating a first version from a five-heading
  template. Every call goes through `web/console/src/project-assistants/charter-api.ts`; the
  fixture-backed browser check is `charter.e2e.mjs` (`PLAYWRIGHT_MODULE`, `CHARTER_ARTIFACTS`).
- **Where a Bot disagrees with the charter** (API 124). Each execution binding remembers the
  charter version it was last asked to check (`charter_checked`, starting at 0, so every Bot with a
  charter checks once on its next turn after this shipped). While that is below the current
  version, the next prompt carries a short `<charter_check version="N">` block after whatever
  charter text the prompt or the resumed session already holds: compare the charter once with
  your memory, instructions and any playbook or workspace file your instructions point to, call
  `report_charter_conflict` for each disagreement, change nothing, then continue the request. A
  resumed session gets only the check, never the text again; the native session is not replaced.
  Isolated routines and a Bot's hidden helpers are not asked. The tool is offered in every turn of
  a Bot whose Project has a charter except a compaction turn, Bot-to-Bot request turns included (a
  helper reports for the Bot it works for). A report names the charter version, the source (`memory`, `instructions` or
  `workspace_file` with its workspace-relative path; a memory entry id when known), both exact
  sentences, the section heading and an optional replacement. Reports are deduplicated by Bot,
  version and Bot sentence (a dismissed one stays dismissed); a report on another version than
  the current one is refused; when a Bot is asked to check a newer version its open older reports
  become superseded. Bounds: 50 open reports per Project (a new one is refused until you handle
  one), 50 handled ones kept (oldest removed first), 2 KiB per quoted sentence.
  `GET …/conflicts` lists them with `outdated` and `checked_without_report` (visible Bots asked to
  check the current version that reported nothing); `POST …/conflict-resolve` takes
  `follow_charter`, `change_charter` or `dismiss` with `Idempotency-Key`. The plan is chosen and
  stored before anything changes, so a repeated key finishes the same plan and another key on a
  handled report is stale. `follow_charter` is the person's authority: when the Bot's sentence
  appears exactly once in a short memory fact or in its instructions, the daemon replaces it with
  the suggestion (or removes it) through the ordinary memory save/forget and settings edit paths
  and their revision checks (an instruction change may start a fresh native session, as any
  instruction edit does); for a topic note, a workspace file, or a sentence found zero or several
  times, it sends the Bot a typed turn (`charter_fix`, the person's origin, never authority from
  text) quoting the report so the Bot edits its own memory or file. `change_charter` marks the
  report and the page fills the request box with a sentence naming the Bot and both quotes, which
  the person sends to the lead as in a change request. The Cloud words are
  `project-assistants.charter-conflicts` and `project-assistants.charter-conflict-resolve`.
  In the console the roster row says “N 個衝突”, the page shows a reminder at the top, and a
  ~380px side panel (a full-screen sheet on a phone) lists open reports with
  以章程為準，改掉它的那一句, 改章程 and 封存, the count of Bots that reported nothing, and the
  plain warning that each report is that Bot's own judgment and may miss things. Once handled,
  a report moves into the collapsed disagreement history below the charter and Playbooks.
- **Playbooks** (API 127). A playbook is a named Markdown document that belongs to the charter
  and is assigned to some of the Project's Bots (章程管理裡的 playbook). It is part of the charter
  document: creating, editing, reassigning or removing one saves a new charter version authored by
  `person`, so history, restore, readers and the conflict check cover it. Its `id` (`pb-` and 16
  hex digits) is issued by the daemon and stays the same across versions; its title is one line.
  A Project without a charter cannot hold one (`pa_invalid`, field `charter`); only Bots of the
  same Project can be assigned (`pa_invalid`, field `bot_ids`). Saving the charter text, applying a
  lead proposal and the template create keep the current playbooks, so a client that knows nothing
  of playbooks never removes them; restoring a version brings back that version's text and
  playbooks; removing the charter removes them too.
  - *Delivery.* The daemon delivers a Bot only the playbooks assigned to it, inside the same
    `<team_charter>` or `<team_charter_update>` block, after the charter text and a bilingual rule
    giving the order: charter, then the Bot's playbooks, then its own instructions, then its
    memory. Each appears as `<playbook id="…" title="…">…</playbook>`. A private background
    helper hears its owner's playbooks.
  - *Delivery version.* What a Bot hears changes at its own version: the newest charter version at
    which the text changed or the playbooks it hears changed. Each version row stores this at write
    time (`text_version`, and `deliveries` {bot: version} for Bots whose playbooks changed after the
    text), so a prompt never reads history. A text change moves every Bot; a playbook change moves
    only the Bots it was or is assigned to, so editing one re-delivers once to the Bots it concerns
    and an unassigned Bot hears the charter without it. The binding's charter version, the reader
    row, the `<charter_check>` and a conflict report's version are all this per-Bot number.
  - *Who has read it.* `GET …/readers` adds each Bot's `delivery_version` and `playbook_ids`; a Bot
    has heard its latest content when its read `version` is at least its `delivery_version`.
  - *Bot proposals* (API 131). A Project Bot can use `read_charter` for the current charter
    version and `read_playbooks` to list its Project's Playbooks or read one by id. It submits
    the full title and text for one existing Playbook with `propose_playbook_edit`. The proposal
    appears under the Bot's name. Apply names the reviewed Playbook id and its exact charter
    version, and preserves the Playbook's assignments and all other charter content.
  - *Conflicts.* The check also asks the Bot to compare the charter with its playbooks; a sentence
    in one is reported with source `playbook` and the playbook id as `path`. `follow_charter` on such
    a report replaces the sentence when it appears exactly once in that playbook, as a new charter
    version authored by the person; otherwise it hands the report to the Bot as a `charter_fix`
    turn. A report is current when its version is the reporting Bot's delivery version.
  - *Routes and words.* `PUT …/playbook` with `machine_id, project_id, expected_version,
    idempotency_key, playbook {id?, title, text, bot_ids}, reason` creates (no id) or replaces (an
    id) one playbook; `POST …/playbook-remove` with `id, expected_version`. Both answer the charter
    as `GET …/charter` does, which now carries `playbooks` (and `selected.playbooks` for a requested
    version). A stale base is `pa_stale_version`, field `charter_version`. The Cloud words are
    `project-assistants.charter-playbook-save` and `project-assistants.charter-playbook-remove`.
  - *Limits.* 16 KiB of text per playbook, 120 bytes per title, 64 Bots per playbook, 20 playbooks
    per charter version and 128 KiB for one version's text plus all its playbooks; the 256 KiB
    body bound covers a full playbook write even when every character is escaped.
  - *On the charter page.* A Playbook section follows the charter's sections: one card per
    playbook with its title, first sentence, the assigned visible Bots (their line avatars) and
    whether each has read its latest content (filled dot), has not (hollow dot, amber border), or
    nobody is assigned. A card opens a side panel (a full-screen page at 700 px or narrower) with a
    reminder of who has not read it and whether they are mid-turn, the assigned Bots with the
    version each read, the text as Markdown, edit, reassignment (a bottom sheet on a phone), and a
    quiet delete confirmed once. Each write sends a reason the history shows ("編輯 Playbook『…』",
    "新增…", "更改…交給誰"); `playbook-remove` takes no reason, so its history row reads as an edit
    while its diff names the deleted playbook. The history diff adds one group per changed
    playbook, a playbook's conflict report names it by title, and a machine without
    `canCharterPlaybooks` shows none of this. The header status and the roster line count a Bot as
    current at its own `delivery_version`.
- **Workflow** (API 128). The charter's "一件事怎麼走" (how one piece of work flows) is a small
  state machine, not free text: `states` (`id` of `[a-z0-9-]`, a one-line `title`, the `bot_id`
  of a visible Bot of the Project or empty for any Bot, `kind` `start`, `step` or `done`, an
  optional `note`) and `transitions` (`from`, `to`, an optional outcome `label` such as 審過 or
  不通過, `kind` `normal`, `pass` or `return`). It replaces the free-text section: there is one
  source, and Bots read text generated from it. It lives on the charter version like the
  playbooks; text and playbook saves, a text proposal applied and the template keep it, restore
  brings back that version's, removal clears it.
  - *Who changes it.* In direct chat, the lead can save a workflow on the person's behalf.
    A Project Bot can propose one with `propose_charter_workflow` for the person to Apply.
    A terminal Session can use `clawdline charter workflow set` (`clawdline guide project`). The
    change request from the charter page takes `target: "workflow"`: the lead's turn then carries
    `<charter_workflow_edit_request>` with the current workflow as JSON (`null` when none) and the
    person's words quoted and escaped as data. A workflow proposal is stored beside text proposals
    (`kind: "workflow"`, empty `text`) with the same bounds, staleness (`charter_proposal_base`) and
    apply/dismiss routes; applying it saves a `lead_proposal` version with the current text and
    playbooks unchanged.
  - *Validation.* Exactly one `start`, at least one `done`, unique ids, every transition endpoint
    exists, every non-empty `bot_id` is a visible Bot of this Project (checked inside the write's
    transaction, and again when a proposal is applied), every state reachable from start, nothing
    leaves a `done` state. A refusal is `pa_invalid` (or `pa_capacity_full` past a bound) whose
    field names the rule and, after a colon, the state id or `from->to` transition — for example
    `workflow_unreachable:review`, `workflow_state_bot:deploy`, `workflow_transition_to:open->nowhere`,
    or `#N` for the Nth item when its id is not usable. The lead's tool result and the CLI pass it on;
    the CLI adds a sentence saying what to fix. A kept or restored workflow is checked as a graph
    only: its Bots were checked when it was written.
  - *Delivery.* A workflow change is a text-level change: every Bot of the Project moves to the new
    version (`text_version`) and hears the charter once, followed by the `<charter_check>`, which
    therefore covers the workflow with no change of its own. Inside the charter block, after the
    charter text and before the Bot's playbooks, comes a bilingual heading and one line per state in
    breadth-first order from start, each Bot shown by the display name it has at prompt time (its
    id when it has none):
    `- 派工・審證據（Atlas｜產品開發主管）：審過 → 整合・推 GitHub・裝 dev；動到失敗處理 → 可靠性審查`.
    A state's note follows its line, indented.
  - *Routes and words.* `GET …/charter` carries `workflow` (and `selected.workflow`);
    `GET …/proposals` names each proposal's `kind` and proposed `workflow`; `POST …/change-request`
    takes an optional `target` (`text` or `workflow`). `PUT …/workflow` with `machine_id,
    project_id, expected_version, idempotency_key, workflow, reason` saves the workflow as a `person`
    version, validated as a proposal is; it answers the charter. It is the Session's write: the gate
    accepts this machine's own orchestrator token on `/v1/project-assistant-charters/workflow` and on
    no other charter route, where `GET` answers the charter and `machine_id` may be left out; a
    person's device uses the same path under the machine's Bots authority. The Session acts on the
    person's words in its own conversation, so its version is the person's. The Cloud word
    `project-assistants.charter-workflow-save` carries the write; the change request's `target`
    rides a second shape of `charter-change-request`.
  - *Limits.* 40 states, 80 transitions, 80 bytes per title or label, 300 bytes per note and 40
    bytes per state id (`bots.charter_workflow_*`).
  - *The page.* The charter page draws the workflow (`CharterWorkflow.tsx`) in place of the free-text
    section headed 一件事怎麼走 / How one piece of work flows, which stays readable behind 舊的文字說明
    until the person removes it; with no such section the graph follows the sections. The layout is
    a pure function (`workflow-layout.ts`): the spine is the shortest forward path from the start to
    the nearest done state, other states branch beside the state that first reaches them (left
    where a way back crosses the row), ways back run up a side channel in lanes of their own, and
    unreachable states sit in a bottom row marked 未串接. Each card shows its Bot's avatar, name and
    colour, or 接到事情的 Bot; an off-screen list reads every state and transition as a sentence.
    A pending workflow proposal is drawn above the graph as only what changes (added green dashed,
    removed red and struck, untouched neighbours dimmed) with 套用成第 N 版／先不要／再修一下, and
    請主助理修改 opens the change-request composer with `target: "workflow"`. A phone zooms the graph
    to 70% at least, then scrolls it sideways inside its own box. There is no editor. A machine
    below API 128 shows the text as before.
  - *Storage.* A `workflow` column on the version table (`''` is none) and `kind`/`workflow`
    columns on the proposals table (an older row is a text proposal), added like the playbook
    columns. An older daemon ignores them; a version it saves has no workflow.
- **Storage.** The charter tables live in the Bots database next to the tower floors, outside any
  Bot's own record, keyed by machine and Project. They were added without a schema version bump,
  like the tower floors: an older daemon ignores them. An older daemon that rewrites a Bot drops
  the recorded charter version, which only means the next prompt carries the charter once more.
  The version table's `playbooks`, `text_version` and `deliveries` columns were added the same way,
  as `ALTER TABLE … ADD COLUMN` with defaults when missing; a row saved before them reads as no
  playbooks whose text changed at its own version. An older daemon reads charters without the
  playbooks and never delivers them; a version it saves takes the column defaults, so it carries no
  playbooks and the current charter loses them until a newer daemon restores the version before it.

## Manage another Bot from the lead's chat

A direct request to the current lead can read and edit another Bot's saved
memory, configure its routines, compact its current model context, or start
a fresh provider session. The lead uses the same source operations as the
console through `manage_bots`. It reads the target's current memory revision,
routine fence or Bot version before saving.

**Open a new session** is the context menu action: the next run opens fresh
provider context in the same Bot chat, with history and saved memory still
available. **Compact now** runs in the current native session of an idle
Claude Code or Codex Bot. A compaction receipt means the turn was accepted.
The Agent's compaction report establishes completion.

## Use a Bot

To trigger a Bot routine from GitHub or another service, see [Bot Webhooks](user/bot-webhooks.md) · [繁體中文](user/bot-webhooks.zh-TW.md).

1. Click Bots in the bottom status bar, then **+**. The shortcut rings
   and counts new replies.
2. Give it a name, choose the Project and write its standing instructions.
   Creating a Bot does not call a model.
3. Send a message. Pictures can go with it: press **+**, paste
   them or drop them on the message box (a group room carries at most four per
   message). The Bot sees them as images. Pictures
   also work from a paired Clawdline Cloud browser when its source runs API 68
   or newer. A picture-only message is allowed. Cloud keeps the existing
   transport limits: a send that cannot fit is refused before sending, and a
   picture too large for one encrypted read shows an explicit error. Loading
   and failed reads remain visible; retrying a picture read does not resend
   the message.
   The Bot can send several separate messages during one turn, each delivered
   immediately with `send_message`, as in Codync. Each message carries one useful
   finding, result or question. Once it has sent a message, later final text stays
   in the process trace; it must send any further result explicitly too. If it sends
   no message, its last text segment becomes the fallback reply. Earlier narration
   stays in the trace. A reply to another Bot's request, including one forwarded
   after the person answers its question, carries all the text after the turn's
   last tool call instead: an agent can stream one answer under several message
   ids, and the last segment alone once delivered only its closing status lines. Longer reports can be published as an HTML artifact.
   **View processing steps** keeps separate native narration, thoughts when the agent
   supplies them, and individual tool calls with their status, text output and
   diffs. The supplied Codex adapter's terminal-output metadata is joined in
   order within its own tool, alongside ordinary ACP text output. Text chunks join within their own step; later steps do not overwrite
   earlier ones. An expanded step refreshes when new content arrives. Older
   category-only records retain their original representation; omitted thoughts
   and outputs from earlier turns cannot be recovered by this change.
   While it works, the chat shows what it is
   doing (the tool it is using, or that it is writing) and how long the turn
   has run. A message sent while it is still working waits in line and is
   shown as pending; **×** on a pending message takes it back before it is
   sent, leaving the current reply and the other pending messages alone, and
   **↳** sends it now, into the reply in progress, as in Codync. If that reply
   had just ended, the message keeps its place and goes next. Send now also
   works from a paired Clawdline Cloud browser on a source that supports it.
4. Ask it to dispatch work, for example "add a file and commit it". It
   starts an isolated worker in that Project's worktree, and a work card
   follows the work from accepted to running to done. The worker's summary
   arrives in the chat.
5. **Stop** ends the current reply and any pending ones. Your ordinary
   Sessions are not touched.

Bot avatars keep their outline shapes. Each saved color has a matching
three-color gradient and a soft neon halo, including while idle and in the
shape and color picker. Color choices preview the selected shape. Working
Bots glance, blink and slowly turn the gradient light; Bots waiting for an
answer keep their gaze centered and send a faint contour outward. These
motions follow Codync's activity cadence, adapted to line art. Reduced
motion keeps the gradient and halo without movement. Existing saved shapes
and colors keep the same storage and transport format.

The chat header follows the current turn too. The status-bar shortcut
summarizes visible, authorized Bots: a Bot needing your answer takes
precedence over working Bots, then the entry rests when all are idle.
Unread counts alone do not start a working animation. Stale or disconnected
activity stops moving while unread counts remain available. Local sources
that support the roster stream update the closed entry from that stream;
Cloud and older sources keep the existing snapshot refresh interval.

The chat's working indicator uses the same thinking orb as the roster. It
expands and fades in for new work, then collapses and fades out when work
ends. A quick restart reverses the exit without removing the new activity.
An already-running turn in the initial snapshot appears immediately, and
reduced motion skips these transitions.

A Bot keeps its own memory, as in Codync: when you tell it something lasting
or ask it to remember, change or forget something, it does so with its
memory tools, one short fact per entry. **Memory** in the chat lists every
entry, yours and the Bot's, and forgets the ones you choose. Adding or
changing an entry keeps the Bot's conversation going, and its next reply
starts from the whole memory as it is now; forgetting starts a fresh
conversation that carries only what is still remembered. A Bot keeps at most
256 entries.

**Permissions**, in the Bot's settings and when you create it, decides how
much the agent does on its own before it asks, as in Codync. It lists the
agent's modes, its Auto mode first, then **Approve automatically**:

| Setting | What happens |
| --- | --- |
| **Auto** (Claude Code, Gemini, Grok), **Auto review** (Codex) | The agent decides what's safe and does it, and asks you about the rest. New Bots start here. |
| The agent's other modes: **Manual**, **Accept edits**, **Plan** (Claude Code, Gemini); **Manual** (Grok); **Read-only**, **Workspace access**, **Full access** (Codex) | The agent works in that mode; anything it asks about appears as a permission card. |
| **Approve automatically** | Each request is allowed for you with the agent's allow-once option. |

With any setting your agent's own settings still apply. On a model without
Claude Code's Auto mode, Claude Code works in Accept edits instead; where
Gemini does not offer Auto, it works in Manual. Any other mode
the agent does not offer stops the turn with a reason rather than run it in
another. When the agent asks, a permission card appears in the chat: **Allow
once**, **Always allow**, **Reject once** or **Never**, and **Allow for this
session** when the agent offers it, as in Codync. "Always" is
as the agent defines it. Claude Code keeps the rule in the Project's
`.claude/settings.local.json`; **Standing rules** in the Bot's settings lists
those rules and revokes one, after which Claude Code asks again. From API 92
the list also holds Clawdline's own exact command rules for the Bot's dev
servers and dispatch, for any agent. A paired Cloud browser lists and revokes
them too (API 66, the `rules` and `rule-remove` words). (Codex keeps its own
rules and Clawdline does not list them yet.) If a worker's terminal shows a question, such as whether to trust a
folder, the work card tells you to answer it in that Session.

### Edit a queued message

Open **Edit queued message** on a message that has not started. The source
pauses it at its queue position. Save replaces the text and resumes the queue;
**Keep original and resume** releases the hold with the previous text. Files,
pictures and the quoted message stay attached. A paused message remains
visible to paired devices and survives a daemon restart. A paired device can
reopen the editor or withdraw the message. Once the Bot has reserved the
message for execution, or while it is being sent now, the source refuses an
edit. A group room's messages and a hidden worker's messages cannot be edited.
A paired device needs a source at API 104.

### See the model, context usage and group work

Above the message box, a running Bot shows the model selection reported by its
native session. A Bot with no active turn shows its saved setting or the Agent
default. Choose the model label to open the model list. For Claude Code, Codex
and Grok it is the machine's [model catalog](model-catalog.md), the same list as
Bots settings, with an effort beside it when the agent has no effort option of
its own; the choice is saved as `model` or `model/effort`. The daemon maps it to
the agent's ACP value when it validates and applies it
(`modelcatalog.ToConfiguration`), and a value saved before the catalog keeps
working and shows as its catalog entry (`gpt-5.5/high` as gpt-5.5 with high,
Claude's `default` as the agent default). A choice the agent does not offer is
refused, not guessed. Gemini keeps the Bot's own ACP list: the catalog's
`agy models` slugs are not proven to be the ACP adapter's model ids. Other
switches (fast and the like) still come from the Bot's own configuration answer.
Saving applies the selection when the next turn starts, including when a reply
is already in progress. Model discovery sends no prompt.

A Bot chat shows context tokens when its provider reports a valid reading.
After a successful turn, the last reported reading stays visible for its
current binding and memory revision until another turn starts. In group
chats, the member's name shows who is queued, working or waiting for
permission. Existing Broker tasks from that room turn show their current
states under the same member.

### Talk to a Bot by voice

With a Realtime or GPT-Live voice key configured, the chat's call button opens a voice call
through `BotVoicePanel` (`project-assistants/bot-voice-tools.ts`). The voice model first answers
from its own reads of the called Bot: current activity and approvals, recent chat and memory.
Those reads cannot see other Bots or run the Bot's tools, so when they cannot give a complete
and accurate answer (other Bots' work, what needs the person's attention, the state of the
product) the model sends the question to the Bot with `send_to_bot`, as it does for work
requests. The Bot answers in its chat exactly as for a typed message, so the full reply stays
there to read and copy. The voice model is told to explain that reply in its own words, most
important points first, rather than read it aloud. Whether a model follows this routing needs a
recorded call; the provider-free tests cover only the tools and what they send.

## Files and interactive documents from a Bot

A Bot explicitly shares an output with `send_file` and publishes self-contained
HTML with `publish_artifact`. Both tools require an `idempotency_key`: reuse the
same key and arguments after an uncertain reply. A success means the snapshot
and its chat card are already saved. Project files are never published by scanning
the directory. Give a regular file in the Bot's working directory or an absolute
path in its own scratch directory. The turn includes the exact scratch path. The
native process also receives `CLAWDLINE_BOT_SCRATCH` and the assistant gets that
directory as an additional workspace root under its existing permission mode. Use this directory for
temporary reports, pictures and browser attachments so the Project checkout stays
clean. Relative paths still refer to the working directory. Symlinks, directory
traversal, directories, and special files are refused.

`send_file {idempotency_key, path, name?}` accepts binary, extensionless and empty
files up to 100 MiB. `publish_artifact {idempotency_key, path, title?, artifact?, notify?}`
accepts UTF-8 HTML up to 5 MiB; `notify: false` refreshes the artifact's existing chat card
without posting another (`send_file` refuses `notify`). A new artifact needs a title; titles are trimmed,
up to 200 UTF-8 bytes, with no control characters. For an update, pass the previous
`artifact_id` as `artifact` and publish the complete replacement HTML. Omitting
the title on an update keeps its current title. `list_artifacts {}` returns the
Bot's latest artifact descriptors, newest first, including their stable
`artifact_id`, display `name`, byte count, SHA-256 and the current HTML snapshot's
`path`. That path is for reading; edit a copy in Bot scratch and publish the copy. Leave the stored snapshot intact.

Click a file card to download its verified snapshot. An artifact card opens the
newest published HTML, including when opened from an earlier card. When a Bot
follows an artifact with text in the same turn, its last reply includes a button
to open that artifact. **Library** in the conversation menu lists Bot outputs,
files sent with messages and picture
attachments, grouped by the viewer's local calendar date, newest first. Multiple
revisions of an artifact occupy one library row. Shared-content changes in the
chat refresh the snapshot; already loaded earlier rows remain available within
the same source epoch. Earlier messages can be loaded there on demand without
automatically draining the entire history. Input filenames are preserved; picture
metadata has no original filename, so the library displays a picture label and a
short content ID, and downloads use the complete ID plus the media extension.
The original source may be
edited or deleted, and a daemon restart does not change the saved bytes.

Every authenticated output read names the Bot and conversation. A file also
names its exact message and output ID; an artifact names its stable artifact ID.
The source checks snapshot size and SHA-256 on each read and returns at most
384 KiB. The client verifies the complete size and SHA-256 before displaying HTML
or offering a download. Closing the viewer cancels subsequent reads and discards
late responses; changed authorization invalidates the transfer.

HTML runs in two sandboxed frames with opaque origins. It has no app credentials,
parent-document access, app storage, network access, popup permission or top-level
navigation permission. The trusted outer frame's policy also blocks navigation
of the inner frame. Inline CSS and JavaScript can provide local interaction.
Links inside the document do not navigate the frame; **Open a link** offers its
HTTP, HTTPS and mail links as explicit app-owned clicks. **Save as HTML** exports
the original verified bytes. **Open in browser** opens the verified HTML in a
standalone viewer with the same two sandboxed frames and no opener. A browser
opens a Blob tab, while the macOS app hands a private temporary copy to the
default browser and clears its copies on quit. **Save as PDF** opens the browser's
print dialog for the document's static markup, using its print styles and page
breaks. Select the browser's PDF destination to save it. All library transfers
expose progress, cancel and a failure code with explicit retry. Picture reads use
their existing single-response protocol and report completion after verification;
they do not claim byte-by-byte streaming progress. Read-only devices can read and
download.
On API 78 or newer, **Rename artifact** in the viewer edits the display title.
The human command uses the captured source, full conversation fence, expected
publication ID and title revision. Names are trimmed and use the existing
200-byte artifact-title rule. Read-only devices have no rename control.
A separate persisted overlay updates library rows, old chat cards, output reads
and the native `list_artifacts` result without changing immutable messages,
HTML snapshots, digests or snapshot IDs. Publishing a new revision clears the
overlay; omitting its title retains the effective current title. A replay with
the same key and canonical payload returns the original receipt; a changed
payload conflicts. An uncertain command remains stored under its account,
source, conversation and artifact identity. Only an explicit retry sends that
same command; it never generates a fresh key while unresolved. Title overlays
arrived at store schema 5, so older stores refuse to rewrite title metadata they
cannot retain.
Archives preserve original publications and the display overlay separately.

Copying runs outside the Bot actor and SQL transactions. Current execution
authority is checked during copying and again at publication; Stop, replaced
turns and reconfiguration cannot publish a late card. Each copy has its own
snapshot, so refusing one cannot remove bytes used by another card. An uncertain
SQL acknowledgement preserves a snapshot when its ownership cannot safely be
disproved. Bot deletion removes the stored output directory with the Bot's other
attachments.

Input pictures retain their separate attachment protocol. General input files use
the separate upload protocol described below. The local regression fixture uses an owned
ACP subprocess and real MCP, SQLite and HTTP, with zero provider/model calls.
For its optional real-browser run, supply `PLAYWRIGHT_MODULE`,
`PLAYWRIGHT_BROWSERS_PATH` (or `CHROME`) and a task-owned `CLAWDLINE_OUTPUT_E2E_DIR`, then run
`go test ./internal/transport/http -run '^TestProjectAssistantOutputOwnedMCPHTTP$' -count=1`.

Library coverage has a separate stored-snapshot fixture, without an ACP process:
`go test ./internal/transport/http -run '^TestProjectAssistantLibraryReadOnlySnapshots$' -count=1`
checks snapshot/history paging and reads of outputs, input files and pictures
with a read-only credential. To exercise the real library and captured local/
Cloud source clients in headless Chromium, set task-owned
`CLAWDLINE_LIBRARY_E2E_DIR` and the existing `PLAYWRIGHT_BROWSERS_PATH` (or `CHROME`),
then run `go test ./internal/transport/http -run '^TestProjectAssistantLibraryBrowser$' -count=1`.
The browser fixture installs nothing and closes its own tabs/process/profile.
It is synthetic transport acceptance, not production Cloud pairing or a native
Agent publication receipt.

## Roster activity

The roster follows Codync's four presentation states: `idle`, `working`,
`needsInput` and `error`, plus Clawdline's `waitingOnWork` (below). Working rows show the current tool title, writing or
thinking activity. A permission request uses its actual action title. Idle rows
return to the latest message; errors have a separate red caption. Unread counts
and the machine connection remain independent of these states. A needs-input
badge takes precedence over the avatar's unread dot without hiding the count.

The avatar retains the approved BR-06 SVG outline, original eye strokes and
identity palette. Motion timing follows Codync commit
`9f67eb09084db61b3cca9c84a11bc03df9de29b7`: working eyes glance and blink,
and a waiting contour pulses at its ripple cadence. Idle and reduced-motion
avatars use the original static lines. Animation pauses off screen and while
the page is hidden. The small thinking orb retains its upstream Canvas geometry.
License notices ship under `public/licenses/` in the console.

### Dispatched Sessions (分身)

A Bot that dispatches broker Sessions shows them in three places, all governed
by one switch, **Show dispatched Sessions** in the roster's options menu (on by
default; stored per browser). With it off, rows, avatars, the tower and the
chat footer look exactly as they did before.

- **Take over dispatched work.** On by default in Bot settings (「接手派出的工作」).
  When a dispatched Session finishes, fails, times out, is cancelled, cannot
  start or first waits for you, the Bot gets one review turn, marked as a
  report rather than your instruction, and tells you what happened. Off: the
  result is only posted in the chat. The Bot can still ask for the review of
  one task explicitly. See
  [Waiting for dispatched work](project-assistants-broker.md#waiting-for-dispatched-work).
- **Roster count.** A two-outline mark and a number under the row's time:
  dispatched Sessions accepted, executing or waiting for the person. With no
  active dispatched Sessions the mark takes no space.
- **`waitingOnWork` state.** A Bot whose own chat is idle while its dispatched
  Sessions run shows "Waiting for N Sessions" / 「等 N 個分身完成」. Precedence is
  `needsInput` (own permission, a background thread or a dispatched Session
  waiting for the person) > `error` > `working` (own turn or background
  threads) > `waitingOnWork` > `idle`. The avatar draws a thinner second
  outline that drifts up-right and back every 4 seconds (translation only);
  with reduced motion it is a still, dashed outline. The tower places the Bot
  at its desk in the `oversee` mood. In unread-first order these Bots join the
  working section after Bots that are working themselves, and that section now
  reads the same state the row shows (a Bot working through background threads
  used to be shown as working but not lifted).
- **Chat strip.** The "N running · M need you" button shares the footer line
  with the background capsule. It lists up to `bots.dispatched_strip_rows`
  (5) active Sessions, with the task title, state, elapsed time and
  destination Project. A row opens its Session when the terminal address is
  available. More active Sessions are counted in the link to Sessions.
  Finished work remains available in the chat's work result cards.

The facts come only from broker task records projected into the Bot's work
links (`AssistantWorkSnapshotOf`), never from what the model says. The roster
summary carries them as the optional `dispatched_work {running, executing,
needs_you, delivered}`, where `executing` counts the running Sessions actually
executing and `delivered` counts every finished link whose landing is still owed.
The strip uses the active counts. `status` keeps its four values because the console rejects a
whole roster frame with an unknown status. Work links carry `title`,
`project`, `target_project_id`, `worker_terminal`, `worker_session`,
`started_at`, `finished_at`, `delivery_commit`, `landing`, `landing_target`,
`landing_note` and, for a Session that never started, `failure_reason`. Older sources omit
these fields and the console shows what it showed before. The chat strip reads
the work links in the loaded timeline, so a link older than the loaded pages
is counted on the roster but not listed until earlier messages load.

This first projection is exercised through the real local Store and HTTP
boundary with a synthetic event producer, without a provider/model call.
Set task-owned `CLAWDLINE_ROSTER_E2E_DIR`, `PLAYWRIGHT_MODULE` and
`PLAYWRIGHT_BROWSERS_PATH`, then run
`go test ./internal/transport/http -run '^TestProjectAssistantRosterStatusHTTP$' -count=1`.
That fixture's browser evidence records `eventUpdates: false`. Live updates
have their own fixture: with the same Playwright variables and a task-owned
`CLAWDLINE_ROSTER_LIVE_E2E_DIR`, run
`go test ./internal/transport/http -run '^TestProjectAssistantRosterLiveHTTP$' -count=1`;
its `roster-live.e2e.mjs` evidence records `eventUpdates: true`, because the
local console consumes the roster event feed below. Encrypted Cloud
subscriptions remain pending: a request through Cloud is refused
(`roster_cloud_pending`).


#### When the agent compacts its own context

Claude Code and Codex summarize a full context by themselves. Clawdline records it from what the agent
actually reports: a `compaction_update` with status `completed`, or, only for an agent that never sends
one, a usage reading below half of a previous reading of at least 20K tokens (the rule Codync uses). One
compaction counts once even when both signals arrive. Nothing is guessed from time or message counts.

- The turn in which it happened gets one persistent chat notice, `compacted-<turn id>`: "Earlier context
  was summarized to make room: 345K → 41K", shown in the reader's language (已摘要較早的內容，騰出空間)
  from a notice key, with the English text as fallback (the numbers appear only when the agent
  reported readings on both sides). Only a successful turn writes it, and a group room turn writes none.
- The next turn on the same native binding repeats the Bot's memory once, through the same
  `<memory_update>` renderer and filtered snapshot a resumed session uses when memory changed, so there
  is one source, after a short `<context_restored>` preamble saying why. Instructions are not repeated: Claude Code and Codex keep them in the system prompt,
  which survives compaction, and Gemini hears them on every open. The guard is the persisted notice
  itself: only the most recently started earlier turn of the resumed session counts (each turn mints
  a new binding ID, so it is the binding being replaced), a later turn disarms it, and it survives
  restarts.

#### Compact now and New session from the context meter

Clicking the context meter under a Bot chat opens a small menu (a bottom sheet within the Safe Area on
a phone): **Compact now**, **New session** and **Cancel**. New session is the existing
roster action and confirmation (`fresh_context`): it stops any active turn, invalidates the earlier native
session without carrying a handoff, clears the previous `Last CTX` reading, and confirms above the composer
that the next message starts with a fresh context.

Compact now is `POST /v1/project-assistants/{bot}/messages` with `compact: true`, empty text and an
idempotency key; Cloud carries it as the same `project-assistants.send` word. The source admits one
ordinary, journaled turn with origin `compact` and the chat notice "Compact now / 立即壓縮". Its only
prompt is the agent's own command: Claude Code gets `/compact` followed by a keep-list, Codex a bare
`/compact`. Nothing else is added (no instructions, memory, quote or files), the session's memory
revision is not advanced, and the agent's words about compacting are not posted as a reply.

- **Path.** The compaction is a turn, not the native maintenance port. `BeginCompaction` reserves a
  whole ACP client and no production binding supplies its journal; a turn already has a receipt,
  idempotency, the queue, Stop and restart recovery, and its client closes when it ends, so the next
  message opens a new one.
- **Only while idle.** Refused with a typed error and no write while a turn runs or anything is queued
  or unknown (`pa_capacity_full` / `compact_busy`), before the Bot has a native session
  (`pa_unsupported` / `compact_no_session`) and for other agents (`compact_agent`). The menu disables
  the item and says why. A fresh session is never opened to compact: a queued compaction that would
  need one ends failed before anything is sent.
- **Result.** The agent's `compaction_update` produces the same `compacted-<turn id>` notice as an
  automatic compaction, with before → after usage (the before reading falls back to the last turn's
  stored reading), and the next message repeats memory once. An answered `/compact` that reported no
  compaction ends the turn failed with `compaction_not_reported`; an agent that listed its commands
  without `compact` is refused before the write (`native_compaction`). Neither leaves a turn that
  blocks the next message. A repeated idempotency key returns the first receipt and sends nothing.

Compared with Codync (`9dae3e2b`): Codync has no "Compact now" button; a person types the agent's own
`/compact`, which it passes through when the agent advertised it
([turn.rs#L255-L261](https://github.com/leepokai/Codync/blob/9dae3e2bec9b91a4a42f85a943eb3983f95d0503/host/src/agent/bot/turn.rs#L255-L261)).
Its host-timed compaction is a hidden turn that sends `/compact <keep-list>` to Claude and a bare
`/compact` to Codex
([compaction.rs#L114-L121](https://github.com/leepokai/Codync/blob/9dae3e2bec9b91a4a42f85a943eb3983f95d0503/host/src/agent/bot/compaction.rs#L114-L121),
keep-list [memory compaction.rs#L176-L178](https://github.com/leepokai/Codync/blob/9dae3e2bec9b91a4a42f85a943eb3983f95d0503/host/crates/memory/src/compaction.rs#L176-L178));
Codex hears the keep-list as `compact_prompt` in its launch config
([session.rs#L196-L197](https://github.com/leepokai/Codync/blob/9dae3e2bec9b91a4a42f85a943eb3983f95d0503/host/src/agent/bot/session.rs#L196-L197)).
Deliberate differences: Clawdline offers an explicit menu item instead of a slash command, because its
composer does not list agent commands; the request is a visible notice rather than a hidden turn, so
it has the receipt and failure of any message; Codex's launch configuration is not changed to carry
`compact_prompt`; and an unadvertised command list does not block the send when the agent has not
yet reported one, because Claude Code and Codex both implement `/compact` and an answered prompt that
reports no compaction is a definite failure. See `docs/research/codync-context-recovery-2026-11-23.md`.

### Local roster event feed

API 71 adds local `GET /v1/project-assistants/roster-events?machine_id=…`.
Optional `project_id` narrows the Project; `cursor` or `Last-Event-ID` resumes
the last fully applied frame (both given and different is refused
`pa_cursor_expired`, field `roster_cursor_conflict`). The normal human read gate, current source,
reader, grant and registered Project are required. Read-only viewers can
subscribe. Ordinary Cloud request recorders explicitly refuse this route.

The application subscribes to the production writer Store's content-free
post-commit wake-ups before reading SQLite. Its ViewStore borrows the existing
query-only pool. No polling, provider startup, conversation Export or second
runtime authority is involved. Query-local SQLite JSONB parses a large stored
aggregate once; JSON projections return only current summary facts and reuse
the roster's existing status logic. A files-only message retains the existing
filename preview; text still takes precedence when both are present. Read transactions end before network IO.

Frames are `hello`, `snapshot`, `snapshot-complete`, `changes`, `resync` and
`closure`. Apply an entire data frame before saving its signed cursor. Initial
pages retain their first machine journal frontier while enumerating by Bot key;
changes during enumeration replay afterward, even when the changed key sorts
before the next page. Only `snapshot-complete` establishes a complete roster.
Upserts and hide/delete removals carry a durable roster revision. Unread is an
absolute reader-specific count, so duplicate replay cannot add unread messages.
`has_activity` (API 129) is absolute per reader in the same way.

**What counts as unread (2026-11-27).** A Bot's unread count means it is
telling the person something. Each message records `for_person` when it is
written: true for the last visible Bot message of a turn the person started
(`pa.DirectUserTurn`, not joined, not a silent completion) and for a
`notify_person` message; false for everything else, including replies in
routines, in requests from another Bot, background reports and work results.
The person's own message and replies delivered to this Bot never count. The
Go list path and the roster SQL share `pa.CountsAsUnread`. A message written
before the field existed has none and keeps the earlier Codync rule (any Bot
reply or work result) until it is read, so an upgrade never silently zeroes a
badge the person has not read. Other unread news sets `has_activity`: the row
shows a hollow grey dot named "New activity" / "有新訊息" instead of a count.
Reading the chat, or mark-as-read, clears both. Open `ask_person` questions
are counted by the needs-you mark and `pending_permissions`, not added to the
unread number as well. Unread-first order, the tower badge and the icon count
use only the counted unread.

`notify_person` (summary up to `bots.notify_summary_bytes`, optional detail up
to `bots.notify_detail_bytes`) is offered to every Bot beside `ask_person`.
Its text tells the Bot to use it for a finished delivery, a failure or blocker
the person must know, and what the charter says to report, and not for
progress or anything the person cannot act on. A room turn and a hidden
background worker outside a peer request are refused (`notify_person_scope`);
in a request from another Bot the message lands in the Bot's own main chat.
Read positions do not advance the Bot execution CAS version. They retain their
own durable ReadAdvanced event and roster revision, so viewing a conversation
cannot invalidate a prepared native turn; actual Bot edits still fence stale
execution mutations.
The minimal roster journal survives rich event/aggregate deletion. It is
retained without automatic pruning; future retention must explicitly expire
old cursors. Recreated Bots use the latest journal revision.

Cursors bind machine, optional Project, principal, reader, grant/source access
and a process-local signing epoch. Restart, tampering, changed scope or grants
refuse with `pa_cursor_expired`; epochs never grant authority. Each serialized
publication rechecks authority, Project and conversation/generation identity.
An unavailable Project conservatively refuses the batch rather than exposing
any of its rows. The feed does not grant Project access that the resolver lacks.

The new registered bounds are 64 subscriptions per writer Store, one pending
content-free wake-up per subscription, a 3,600-second connection lifetime and
250 ms authority rechecks. Snapshots reuse 100 rows, replay 256 journal entries,
cursors 4 KiB, frames the 8 MiB plaintext budget, and writes the existing
2,000 ms Bot write deadline. A full wake-up slot latches lag and requires
resync. A blocked writer is interrupted on cancellation/revocation without
holding storage or actor locks. When possible, the response ends with a typed
SSE control; every stream that ends, including at its lifetime limit, also
carries the `X-Clawdline-Roster-Error: pa_cursor_expired` trailer. A broken
socket can lose both: EOF never advances a cursor. Reconnect from the last
applied cursor; start a fresh snapshot if refused.

Focused acceptance uses real SQLite, Service and `httptest.NewServer` SSE bytes:
`go test ./internal/adapters/projectassistantstore ./internal/transport/http
-run 'TestRoster' -count=1`. Set task-owned `CLAWDLINE_ROSTER_SSE_EVIDENCE` to
an existing directory to retain synthetic SSE transcripts. Coverage includes
subscribe/snapshot interleaving, concurrent paginated snapshots, offline
permission/idle/error/read/hide/removal replay, cursor and generation fences,
large histories that cannot aggregate-decode, read-only viewing, overflow,
blocked-write revocation, independent reads and production Store composition.
These checks make zero provider/model requests. They verify the local feed;
browser consumption has its own fixture (above), and recipient-isolated Cloud
delivery and public release enablement remain separate work owned by integration.

## Files attached to a message

From API level 70, explicitly picked, dropped or pasted regular files can be sent
with text or in a files-only message. The Bot composer keeps removable draft chips.
Each general file may be empty, binary or extensionless, up to 100 MiB; filenames
are plain names of at most 128 UTF-8 bytes. A message has no count limit on general
files, which are separate from its picture blocks. Unsupported image formats
are not converted into general files. Session file drops still insert paths.

Uploads use UUID IDs and at most 384 KiB per authenticated request. The source
requires the current Bot, registered Project, conversation and draft execution
fence. Chunks must arrive in order; exact repeated bytes are idempotent, conflicting
bytes are refused. Size and SHA-256 must agree before a send can reference an ID.
A single durable message transaction binds each upload; replay uses the same send
receipt and cannot reuse the file in another message. No private path appears in
public metadata. Only the owned native prompt gets an Attached files list of
verified absolute private paths for native tools to read. The local fixture is a
synthetic ACP subprocess, not a real model or a provider readiness claim.

Other authorized paired devices can download sent inputs from the same Bot and
conversation in bounded chunks. The client checks size and SHA-256 before offering
a download. Queue takeback deletes those private files and their uploads after
the never-started cancellation is durable. Cleanup runs outside execution locks;
a failed filesystem cleanup can be retried with the same takeback command.
Stop-dropped messages keep their Not sent evidence. Sent metadata survives restart. Source revocation, changed
authority and deletion are checked again before publishing each read response.
General files, native picture blocks and explicit output snapshots remain separate.
Send now steers a queued message with its files when the source can reply with
inputs; a message with pictures stays queued when the agent cannot steer images.

Files never enter an offline relay mailbox. A failed send retains the complete
selection for explicit retry. Reloading or leaving a draft loses its File objects;
a durable marker refuses a partial text-only send until the missing selection is
explicitly discarded or selected again. Cancel stops further upload chunks and
ignores late replies. Transfers do not resume in the background. Earlier uploads,
finished or unfinished (at most 100 MiB each), are kept and never refuse a new
upload. Taking back a queued message reclaims its inputs; deleting that
Bot reclaims the entire private input namespace.

Nothing reclaims a Bot's stored files on a schedule: there is no total, count or
age limit and no automatic cleanup. The Library shows the space the Bot's
pictures, inputs and outputs take on this machine
(`GET /v1/project-assistants/{bot}/library/usage`), and the person can delete
the files of every message sent more than N days ago, 1 to 3650
(`POST /v1/project-assistants/{bot}/library/prune`, operation `library-prune`,
API 135, Cloud words `project-assistants.library-usage` and
`project-assistants.library-prune`). `dry_run` counts the files and the bytes
that would be freed without changing anything. A real run first marks every
file of those messages `deleted` in one commit and announces each changed
message with a `files_deleted` event, so an open chat shows "File deleted"
instead of a broken card; it then removes the bytes no shown message still
names. A picture is stored once by digest, so one a newer message shows stays,
and one sent again while the deletion runs is kept. A file whose bytes could not
be removed is counted in `failed`; it stays marked and the next deletion removes
it. One run rewrites at most 500 messages (`bots.library_prune_messages`);
`remaining` counts the files left for another run. Messages whose turn is still
queued or running, and group-room messages, are not touched. Deleted files are
left out of the native output list and of model prompts, and their reads answer
`pa_not_found`.

Run the real HTTP/SQLite/owned-ACP input fixture with
`go test ./internal/transport/http -run '^TestProjectAssistantInputOwnedHTTP$' -count=1`.
Set the existing `PLAYWRIGHT_MODULE`, `PLAYWRIGHT_BROWSERS_PATH` and a task-owned
`CLAWDLINE_INPUT_E2E_DIR` for actual English desktop and Taiwan Traditional Chinese
mobile-dimension Chromium acceptance. This is local browser evidence, not production
Cloud acceptance or a real-phone test. No provider/model requests are made.

## The Bots tower

The building button in the Bots toolbar switches the roster between the list
and the tower: a pixel-art building where each Bot stands according to its
roster state. Until the person chooses, a wide screen with at least one Bot to
show opens on the tower; a phone opens on the list. The choice, the layout, the last floor, the Bot look and the
name-tag switch are this browser's (`localStorage`, read and written inside
`try`/`catch`); the code is in `web/console/src/project-assistants/tower/`, with placement in
`tower/tower-state.ts`.

**Where a Bot stands.** Working Bots sit at desks, waiting ones queue, failing
ones go to the repair corner, recently active ones and idle ones stroll the
lounge, and those quiet for a day sleep. Placement follows the roster status
(`web/console/src/project-assistants/working.ts`), never the raw activity text. Each zone draws at most three Bots
(`bots.tower_zone_shown`); the rest are counted as "N more", which opens a list
whose names open that Bot's chat. Waiting and failing Bots keep a drawn place
first, then the most recently active. The Name tags switch pins a name for
every Bot drawn in the scene, including in the building overview. Busy Bots on a
floor also show an activity line. With the switch off, hovering or focusing a
Bot still reveals its name.

**Unread replies.** A Bot with unread replies (messages that count as unread,
below) carries a New reply badge on its floor and in the building overview. The badge stays visible with name tags
off. A crowded zone's “N more” button and list also show when a Bot inside has
an unread reply. Reading the chat clears the badge when the roster refreshes.

**Floors.** Four floors (4F, 3F, 2F, B1) each have a picture and coordinates in
`tower-scene.ts`. The building layout is offered from seven Bots across two
Projects (`TowerBuildingMinBots`, a console constant). Each machine keeps a versioned document of floor placements in its
Bots database, served at `/v1/project-assistant-floors` (API 97) and carried
over Cloud as `project-assistants.tower-floors` and
`project-assistants.tower-floor-save`. A write names the version it read:
another device's change first is refused as stale and the panel reads the
floors again; a retried write whose reply was lost finds its own effect; an
unknown outcome reads again rather than resending. Projects nobody placed are
spread over the floors by a sort of their identities, so every device agrees.
A removed Project keeps its row, so registering it again does not move its Bots.
Open devices read placements when the tower mounts and when the panel opens;
they are not pushed live.

**The lead.** Each machine's lead Bot (the one marked with a star) wears a cape
and a gold star, always stands on 4F whatever floor its Project has, and
patrols a short beat before each floor's big screen. Waiting, failing, asleep or
with reduced motion it stands at the beat's middle. In the roster each lead has
its own section above Pinned.

**Helpers.** When a Bot hands work elsewhere (Board work links still accepted,
waiting for the person or executing, plus background tasks still waiting or
active; `active_work` on the Bot summary), translucent helpers in its shape
stand on the floor's portal. The HUD's Helpers chip and the portal itself open a
list of whose they are.

**Waiting and allowing in place.** The HUD's waiting chip lists every waiting
Bot across the building. A row can show the full request and, when the offer
has an allow-once option and the source may be written, allow it once: the
offer is read again and its fence, turn and deadline are checked before sending,
and an answer already sent from here is never sent again.

**Pictures.** The floor pictures are WebP, loaded only when the tower first
opens. A page opened before a hosted deployment may ask for the previous
deployment's removed files, which Pages answers with its HTML; the building
therefore fetches every floor's picture when it shows, requests a failed one
once more with a fresh query, and only then shows a Reload note. The elevator
doors rest open, because under reduced motion every animation is removed and
doors that only opened by animating stayed shut over the floor.

**Scene controls.** The layout, look, name tags and elevator start collapsed
behind the floor button on desktop and phone. Choosing a layout or floor closes
the menu.

**Phone.** The picture pans inside its own frame and centres on a busy Bot. The
HUD keeps one row and panels open below the picture. A chat opened from the tower rises as a
bottom sheet with the floor still visible above, and another Bot can be tapped
from there.

**Browser check.** `tower/tower.e2e.mjs` serves the synthetic Bots fixture and
the floor pictures, refuses any `/v1` request, and checks Chromium and WebKit at
390 and 1440 wide in Taiwan Traditional Chinese and English: the building is
offered, the controls start collapsed and clear the wide HUD, name tags toggle
on resting Bots and in the building overview, the floor picture loads, the doors
end open, opening "N more" does not move the floor, and a phone chat is a bottom
sheet over the tower. It installs nothing and calls no model:

```sh
PLAYWRIGHT_MODULE=<existing-playwright-index.mjs> \
BOTS_ARTIFACTS=<task-evidence-directory> \
node web/console/src/project-assistants/tower/tower.e2e.mjs
```

This is local synthetic evidence, not acceptance on a real phone or on the
hosted console.

## Search Bots and their chats

The roster's search box (also shown in tower view, where a typed query swaps
the tower for the list) filters Bots by name or Project as before, and under
the matching rows lists **chat** matches: one row per Bot with its newest
matching message, newest first, and "N more" for the rest. Opening a match
selects the Bot and opens **Find in chat** at that message; the chat header
has no find button of its own (removed at the person's request). Find steps through every match in
the Bot's current conversation, newest first, reading earlier history pages
(at most 40) until the message is on screen, and highlights the words.

What is searched, by decision, is what a person is likely to look for:

- the person's own messages and the Bots' replies only. Notices, work
  reports, command output and background workers' threads are left out; on
  the machine this was measured on that removed about 2,900 notice and work
  rows and 413 background threads;
- listed Bots only (not hidden ones), and only their current conversation;
- a query of at least 2 characters, up to 4 words that must all occur, ASCII
  case folded; any other text, Chinese included, matches as written.

The daemon answers `GET /v1/project-assistant-message-search?machine_id=&query=[&bot_id=]`
(API 143), carried over Cloud as the read word
`project-assistants.message-search`. Its bounds are registered as
`bots.message_search_*`: 200 query bytes, 4 terms, 400 scanned rows, 3 hits
per Bot across the roster, 200 hits within one Bot.

The text lives in `project_assistant_message_search`, a table derived from the
Bot facts by SQLite triggers, so every writer — an older daemon included —
keeps it current in the same transaction, and it is backfilled once when the
table is created. Matching is a substring scan (`instr` on lower-cased text).
FTS5 was measured and rejected: its trigram tokenizer cannot match a
two-character Chinese word such as 部署, which is the most common kind of
Chinese query. A separate engine (Bleve, Meilisearch) would add a second store
to keep consistent. On a machine with 3,935 searchable rows (about 2 MB) the
backfill took 568 ms once and a search 10-12 ms; revisit FTS when the corpus
grows by orders of magnitude.

## If something is missing

- *This Bot needs its CLI on this machine (Claude Code 2.1.323 or newer, or
  Codex 0.166.0 or newer) and Node 22 or newer*: install or update them, sign
  in to the CLI, then send again.
- A reply whose result is unknown is never sent again on its own. Your next
  message marks it as failed and continues.

Technical details are in [project-assistants-native-entry.md](project-assistants-native-entry.md)
and [project-assistants-server.md](project-assistants-server.md).

An existing, disabled Bot installation receives repeatable additive schema
migrations during Host composition before its history read service is exposed.
This seeds the roster journal from existing Bot identities without enabling
execution or constructing a provider. Bots are on unless the setting says
otherwise; a fresh installation whose setting is off keeps no Bot schema until
Bots are turned on. The borrowed read pool remains query-only.

## Bot callbacks, dev installs and deploys

An authorized Project Bot can run long-lived Project commands — including
`clawdline dev install --rev <commit>` and the hosted-console deploy callback in
[docs/hosted-console.md](hosted-console.md) — directly from its own shell without
opening a separate Root Session.

- **Supported path.** Run long-running or restart-bearing commands through
  `clawdline callback --title "…" -- <command…>`, then end the Bot's turn so the
  daemon runs the command in a detached process group and wakes the Bot's chat
  when it finishes. When a Bot runs `clawdline dev install --rev <commit>`
  directly inside its native shell (`CLAWDLINE_BOT_NATIVE_PROCESS=1`), the CLI
  validates the checkout and commit and automatically hands off to a
  daemon-owned `heavy` callback (supporting `--task-id <uuid>` to retry an
  uncertain POST safely). The accepting daemon carries its own installation
  target settings (`CLAWDLINE_NEXT_DIR`, `CLAWDLINE_NEXT_INSTALL_ROOT`,
  `CLAWDLINE_NEXT_BIN_DIR`, `CLAWDLINE_NEXT_PORT`, `CLAWDLINE_NEXT_HOST`, and
  `XDG_*`) onto the callback so non-default installations target the same
  daemon.
- **Required authority.** The daemon admits a Bot callback only when all four
  source-owned checks pass:
  1. **Active turn binding.** The Bot native session still matches the live
     turn's `TurnID`, `Fence`, and active execution lifetime (`bot_turn_ended`
     otherwise).
  2. **Verified chain to the person.** The active turn is a direct user turn, a
     person-steered turn (including a Bot reply taken over by the person with
     Send now), a verified room person turn, or a same-Bot work-completion
     review turn whose originating turn chain leads back to the person without
     crossing a peer request, network request, or routine.
  3. **Project and execution grant.** The Bot belongs to an enabled repository
     Project and its permission setting is not read-only or plan-only (`plan`,
     `read-only`, or `auto_read`).
  4. **Same-Project scope.** The callback's working directory resolves through
     `projects.VerifyProjectWorkspace` inside the Bot's canonical Project
     directory or a registered linked git worktree (rejecting nested foreign
     repositories and unregistered worktrees), and the verified canonical path
     is recorded and executed.
- **What stays refused.** Turns handling another Bot's request
  (`bot_callback_peer_request_refused`), routines without an explicit callback
  grant (`bot_callback_routine_refused`), read-only restart-recovery turns
  (`bot_callback_restart_recovery_refused`), other non-person origins
  (`bot_callback_origin_refused`), Bots without execution grant or in
  read-only/plan mode (`bot_callback_not_granted`), and directories outside the
  Bot's Project (`bot_callback_cross_project_refused`).
- **Restart safety.** Because the callback runs in its own detached process
  group without `CLAWDLINE_BOT_NATIVE_PROCESS` and writes output to its task log
  file, a `dev install` daemon restart does not kill the install. Ending the Bot
  turn after callback acceptance lets the updater switch cleanly; even if the
  Bot turn is still active when the switch begins, `WaitForBotRestart` waits up
  to 15 seconds for the native session to save and the new daemon resumes the
  interrupted turn and settles the finished callback to wake the Bot.

## Bot tools

Bot tools are optional abilities you turn on per Bot under **Tools** in
its settings. Every Bot starts with none. Discovery is the first; the list
is a set of tool ids owned by the Bot's source, so later tools join it
without a new setting.

The chat header shows nothing when no tool is on, the tool's own icon and
badge when one is on, and one toolbox when several are. The toolbox badge
adds up what waits in each tool; its menu lists each tool with its own
badge and running ring and opens that tool's workspace.

Turning a tool off hides its entry and withdraws its agent tools from the
Bot's next turn. When you ask to use Discovery while it is off, the Bot
points you to **Settings → Tools → Discovery** so you can turn it on. A Bot that calls `discover_project` anyway is refused
with `pa_scope_denied` field `discovery_not_enabled`. The tool's data is
kept, and turning it on again shows it. A round already running when
Discovery is turned off continues until its time budget ends. A console reading a source older
than Bot tools receives no list and keeps the Discovery entry it had.

Upgrading turns Discovery on, once, for a Bot that already ran a round or
whose Project already saved a Discovery profile. Every other Bot starts
without it. "Manage the team" saves go through `team-settings`, which
carries the same `tools` list.

## Discovery inbox

Ask a Bot to discover improvements for a registered Project. Turn on
**Discovery** under the Bot's **Tools** first. The first
round uses the surface and sources you agree on in chat. If a site needs
sign-in, take over its browser tab and sign in there. The Bot saves the
Project's answers and runs discovery in a background thread. One card in
the chat shows what the round has found and discarded as it works.

Open **Discovery** in the chat header to compare the before and after
evidence. The workspace header names the latest round by the short title
the Bot gave it, with its status on the same row: what it is looking at
while it runs, then its outcome. A round from before titles shows the
start of its brief. Tap the title to read the whole brief, the Project
and the status in a centered dialog, open the round history, or stop a
running round. The worker captures the same product screen at the same size,
with the proposed change applied temporarily, or uses the product's
console fixture. An illustration fallback is labelled and comes after
matching screenshot pairs. On a phone, tap a finding and switch between
**Before** and **After**.

Findings awaiting a judgment come first. **Revisit** sets a finding
aside, and **Judged** opens the collapsed history of accepted and
rejected findings. The header badge counts pending judgments across the
Bot's Projects. You can save a rejected topic under **Don't raise
again** for the whole Project.

**Worth doing** creates a Board item and queues one discovery hand-off
in the owning Bot's chat. The Bot follows its charter for that item and
posts when it starts. The same judgment can be undone while the item is
untouched and the hand-off turn has yet to start. With **Take over
dispatched work** off, Discovery shows the setting and the Board item
remains available. The latest accepted item is shown in the round card,
and each accepted item has its own Board and available Session links
in **Judged**. An accepted finding follows its Board item. It is **In
progress** while the item is in a working column, has an active Session
assignment, or any Bot on the machine dispatched work for it with
`board_item_id` that has not failed, been cancelled or been refused; that
Session opens from the finding. It is **Live** once
the item is done. The hand-off and the `discover_project` guidance ask
the Bot to dispatch with the finding's Board item, so the link is made
when the work starts. Round history also shows discarded candidates
and their reasons.

The source owns the Project profile, excluded topics, and durable round
and finding records. A finding is a Work v2 proposal with its discovery
evidence attached. Worker admission and round creation share a
transaction. The round reads the background task's lifecycle, while
submission and judgment are checked and written where the proposal
lives. A paired console uses the same reads and judgments over Cloud
when the source provides API 144.

Discovery keeps its store tables and service together, with the Board owning
proposal acceptance and the resulting work item. The two MCP tools register
as one feature group, and both Cloud operations use the Bot's discovery
route. The workspace and round card provide a header entry with an icon,
badge, running state and open action. The chat header owns placement and
focus. A future extension runtime would still need a reviewed capability
boundary for data, tools and UI.

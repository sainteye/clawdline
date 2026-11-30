# Documents

The main documents in this directory, and what kind each is. It is not a complete listing: many
feature pages are reached from the pages below, and the subdirectories are summarized under
[Other directories](#other-directories).

- **Public design note**: how this codebase works, or why it is built the way it is. It stays true
  after the Swift app is retired, and a contributor should read it.
- **Public acceptance contract**: the observable scenarios that a replacement must automate and
  pass before it can be called implemented or replace the current product behavior.
- **Internal migration record**: written while the Go rewrite replaced the Swift app. That covers
  measurements of the old app, porting inventories, wave plans and review logs. They are kept
  because the code and the design notes cite them. Parts of them describe a state that has since
  changed, and where one disagrees with a design note, the design note wins.
- **Work list**: an inventory of what is still wrong, written to be dispatched. Each item says how to
  make it fail, and the list goes stale as items land.
- **User page**: how to finish one job with Clawdline — what you need, the steps with the exact
  labels and commands, how to tell it worked and how to undo it. They link here for the design.

The user pages are in English, as are the project introduction and the pages marked English below.
Some historical design and migration records remain in Traditional Chinese.

## Using Clawdline

Start with the [task-based user index](user/README.md). It leads to a first Session, cross-machine viewing, recovery, permissions, and advanced operations without requiring the API.

| Document | Kind | Language | What it is |
| --- | --- | --- | --- |
| [user/README.md](user/README.md) | User index | English | Choose a task and see its success sign |
| [user/first-session.md](user/first-session.md) | User page | English | Install, open, and answer a first Session |
| [user/cloud-first-look.md](user/cloud-first-look.md) | User page | English | See a paired machine from another device |
| [user/recovery.md](user/recovery.md) | User page | English | Recognize common symptoms and take one next action |
| [user/install.md](user/install.md) | User page | English | Build, start the daemon, open the console, and see a session in the list |
| [user/platforms.md](user/platforms.md) | User page | English | The macOS app, a Linux `systemd --user` service, and what Windows can do |
| [user/sessions.md](user/sessions.md) | User page | English | Read the list, answer Agent attention notes, send messages, start, stop and close Sessions |
| [user/secret-handoff.md](user/secret-handoff.md) | User page | English | Paste a password or key into a Session's one-time Secret Handoff Note |
| [user/keyboard-shortcuts.md](user/keyboard-shortcuts.md) | User page | English | Every key the console answers to |
| [user/notifications.md](user/notifications.md) | User page | English | Web Push on a computer or phone: turning it on, what you are told about, a test |
| [user/remote-access.md](user/remote-access.md) | User page | English | Another computer over SSH, a phone over your own tunnel, and Clawdline Cloud pairing and permissions |
| [user/schedules.md](user/schedules.md) | User page | English | Scheduled tasks on the local clock, and schedule webhooks on Cloud Pro |
| [user/board.md](user/board.md) | User page | English | The Board, direct Session to-dos that wait without interrupting a turn, and later verification |
| [user/clawdfather-and-dispatch.md](user/clawdfather-and-dispatch.md) | User page | English | The Agent skill, dispatching children, callbacks for long commands, landing, handoff, and machine coordination |
| [clawdfather-role.md](clawdfather-role.md) | Decision | English | Board ownership and Clawdfather machine stewardship |
| [user/projects.md](user/projects.md) | User page | English | Adding projects, the Projects page, and bringing project settings to another machine |
| [user/new-machine.md](user/new-machine.md) | User page | English with a Traditional Chinese prompt | One prompt, in English and Traditional Chinese, that has an Agent set up a second machine: git, credentials, clones and project settings |
| [user/usage.md](user/usage.md) | User page | English | Token bills by category, assistant quotas, the compaction window and capacity |
| [doctor.md](doctor.md) | Specification | English | Safe Doctor evidence, bounded retention and explicit private support submission |
| [user/doctor.md](user/doctor.md), [user/doctor.zh-TW.md](user/doctor.zh-TW.md) | User page | English and Traditional Chinese | Check versions and quota failures, download or privately submit a report |
| [provider-quotas.md](provider-quotas.md) | Specification | English | Global quota footer, provider sources, browser preference and refresh behavior |
| [user/troubleshooting.md](user/troubleshooting.md) | User page | English | From a symptom to its cause and fix |
| [user/bot-webhooks.md](user/bot-webhooks.md), [user/bot-webhooks.zh-TW.md](user/bot-webhooks.zh-TW.md) | User page | English and Traditional Chinese | Run a saved Bot routine when GitHub, CI or another service sends an event |
| [user/gemini.md](user/gemini.md), [user/gemini.zh-TW.md](user/gemini.zh-TW.md) | User page | English and Traditional Chinese | The Gemini personal preview, which runs the Antigravity ACP CLI |
| [user/help-center.md](user/help-center.md), [user/help-center.zh-TW.md](user/help-center.zh-TW.md) | User page | English and Traditional Chinese | Community discussions: asking, reporting a problem, proposing a feature |
| [user/voice-copilot.md](user/voice-copilot.md) | User page | English | A voice call that reports on Sessions and acts on them, with your own OpenAI API key |
| [user/model-assignment.zh-TW.md](user/model-assignment.zh-TW.md) | User page | Traditional Chinese | Choosing the model when dispatching a Board ticket |
| [linux-headless-browser.md](linux-headless-browser.md) | User page | English | An agent on Linux cannot screenshot a page: install the browser's libraries and fonts, with or without `sudo` |

## Start here

| Document | Kind | Language | What it is |
| --- | --- | --- | --- |
| [getting-started.md](getting-started.md) | Public design note | English | From a clone to a running console, a session in the list, and Clawdline Cloud |
| [architecture.md](architecture.md) | Public design note | English | The whole system on one page, with links into everything below |
| [secret-handoff.md](secret-handoff.md) | Public design note | English | A Note-backed, one-time path for giving a local tool a password or API key |

## How it is designed

| Document | Kind | Language | What it is |
| --- | --- | --- | --- |
| [contract-model.md](contract-model.md) | Shared vocabulary | English | States, content ownership, compatibility and publishing rules |
| [agent-contract.md](agent-contract.md) | Agent map | English | Build-bound guide entry, operation parts and paired risk checks |
| [ai-squad-contract.md](ai-squad-contract.md) | Public design note | English | Squad contract and role boundaries |
| [repo-health.md](repo-health.md) | Public design note | English | Proposed governance review and document policy |
| [token-ledger.md](token-ledger.md) | Public design note | English | What a session's tokens were spent on — board, protocol, rules, work, delegation — and how the ledger measures it |
| [verifications.md](verifications.md) | Public design note | English | Things waiting to be verified: a change, a date to look again, what would count as it holding and the data it is judged by — the sidebar's Verify, `clawdline verify`, and a scheduled readout |
| [design-guidelines.md](design-guidelines.md) | Public design note | English | Ten design rules, each paid for by a failure: a loop that stops says so, everything that accumulates has a limit, unknown is not absent |
| [design-decisions.md](design-decisions.md) | Public design note | Chinese | The decision register the implementation follows. Where an analysis below disagrees, this wins. It also records decisions about the old app's data |
| [work-system.md](work-system.md) | Public design note | Chinese | The work system on one page: board items, session to-dos, the Backlog and GitHub Issues, each with its lifecycle, what is built and what is only designed, and how the page itself is changed |
| [work-system-v2.md](work-system-v2.md) | Public design note | English | The approved replacement: person-created Project work, human assignment, Agent-driven lifecycle, broker evidence, proposals and direct Session to-dos |
| [work-system-v2-acceptance.md](work-system-v2-acceptance.md) | Public acceptance contract | English | Positive, negative and failure-injection scenarios that must pass before work system v2 can replace the current implementation |
| [limits.md](limits.md) | Public design note | Chinese | Every bounded thing: its limit, what happens when it is full, and who finds out |
| [session-restore.md](session-restore.md) | Public design note | English | Offering back the Claude Code and Codex sessions a reboot or crash took away: the boot-id rule, the record, the routes, and what is not covered |
| [coordination.md](coordination.md) | Public design note | Chinese | The coordinator role redesigned around one `Obligation` model for waits, landings, handoffs and dead letters |
| [broker.md](broker.md) | Public design note | Chinese | The broker's routes and credentials, and where it differs from the Swift app on purpose. Written at its first wave; later waves added handoffs, leases and reclaim |
| [board-redesign.md](board-redesign.md) | Public design note | English | Board, backlog and session to-do: three structures, their lifecycles, and where a person joins in |
| [github-issues.md](github-issues.md) | Public design note | Chinese | What GitHub Issues should take over, what stays local, and the three of its designs worth borrowing |
| [schedules.md](schedules.md) | Public design note | Chinese, migration in English | Schedules: the file format, the clock, catch-up, and importing |
| [push.md](push.md) | Public design note | Chinese | Web Push: the three RFCs, what never leaves the machine, retries |
| [remote.md](remote.md) | Public design note | Chinese | The line between the free product and Cloud, and the pairing promises. Its status table is dated |
| [cloud-wire.md](cloud-wire.md) | Public design note | Chinese | The Cloud wire specification: envelope, canonical JSON, keys, pairing, commands; [dated operation record](records/cloud-operations-2026-09.md) and [dated implementation record](records/cloud-wire-implementation-2026-09.md) |
| [shell-bridge.md](shell-bridge.md) | Public design note | Chinese | The interface between a native shell and the web console, and the minimum a new platform's shell must implement |
| [privacy-guard.md](privacy-guard.md) | Public design note | English | What keeps the person's own things out of a public repository: the working-tree scan, the history scan, the four answers, and the checkpoint that makes a daily run affordable |
| [publishing.md](publishing.md) | Public operations guide | English | CI coverage, the guarded development remote, the filtered publication path, and when GitHub status becomes visible |
| [project-sync.md](project-sync.md) | Public design note | English | A project's name, icon and untracked skills owned by one machine and mirrored read-only on others: identity by git origin, what is never copied, Cloud and file transport |
| [cloud.md](cloud.md) | Public design note | English | The current Go daemon's Cloud components, trust boundary, pairing, requests and hosted-console verification limits |
| [updates.md](updates.md) | Public design note | English | Whether this machine trails the cloud's latest build, `clawdline update`, dev sync, and the not-built auto-update design |
| [squad-packages.md](squad-packages.md) | Public design note | English | Offline squad ZIP format, contribution example, validation, preview, adoption and private export boundaries |
| [cross-platform.md](cross-platform.md) | Public design note | English | Every feature on macOS, Linux and Windows, and what a platform shows when it cannot do something |
| [localization.md](localization.md) | Public design note | English | Shipped languages, separate language preferences, catalog fallback and delivery checks |
| [console-loading.md](console-loading.md) | Internal UI inventory | English | Stable screen IDs, existing skeletons and proposed first-read improvements |

## Working on this repository

| Document | Kind | Language | What it is |
| --- | --- | --- | --- |
| [working-rules.md](working-rules.md) | Public design note | English | The incidents and procedures behind the rules in `AGENTS.md` |
| [checks.md](checks.md) | Public design note | English | Check scope, timing, fallback and cache ownership for `tools/check.sh` |
| [worktrees.md](worktrees.md) | Public design note | English | Worktree lifecycle and `tools/check-worktrees.sh` |
| [disk-lifecycle.md](disk-lifecycle.md) | Public design note | English | Disk cleanup by owner and recorded disposition: task scratch, Root Assignment data, Go build caches |
| [hosted-console.md](hosted-console.md) | Public operations guide | English | Deploying and verifying `app.clawdline.com` |
| [releasing.md](releasing.md) | Public operations guide | English | Cutting, checking and publishing a signed release |
| [linux.md](linux.md) | Internal migration record | English | Running the daemon on a headless Linux server, as measured on 2026-09-20 |
| [bots.md](bots.md) | Public design note | English | Persistent Bots: one long-lived assistant bound to a Project |
| [performance/local-api-review-2026-11-08.md](performance/local-api-review-2026-11-08.md) | Dated review | English | Choosing local API performance work by user impact: baseline and rejected attempts |

## How it got here

| Document | Kind | Language | What it is |
| --- | --- | --- | --- |
| [plan.md](plan.md) | Internal migration record | Chinese | The rewrite's original plan. §1 (the ten rules) and §3 (package layout, the web split) still describe the design; the rest records coexistence with the Swift app and the milestones |
| [cutover.md](cutover.md) | Internal migration record | Chinese | What retiring the Swift app costs, item by item, and in what order |
| [replica.md](replica.md) | Internal migration record | Chinese | How the console was copied screen for screen from the original, and the review rounds |
| [voice-recording-recovery.md](voice-recording-recovery.md) | Browser recording recovery and verification | English | Immediate microphone release, retained audio and manual retry |
| [wave8.md](wave8.md) | Internal migration record | Chinese | The plan for one wave of parallel work: pictures, dictation and the session menu |
| [broker-design.md](broker-design.md) | Internal migration record | Chinese | The analysis of which parts of the old broker to port and which to redesign |
| [broker-design-challenge.md](broker-design-challenge.md) | Internal migration record | Chinese | A deliberate challenge to that analysis: which ports were only history |
| [board-design.md](board-design.md) | Internal migration record | Chinese | The analysis of the old board. Still the reference for the read-only view of its cards |
| [acceptance.md](acceptance.md) | Retired Swift-generation record | English | The 2026-09-16 size, latency and load budgets for the read/write-path refactor; its harness is not in this repository |
| [timeline-design.md](timeline-design.md) | Internal migration record | Chinese | Historical analysis of the retired project timeline |
| [records/unused-code-audit-2026-10-16.md](records/unused-code-audit-2026-10-16.md) | Internal audit | English | Reachability audit and removal of the Project Timeline |

## Historical work list

| Document | Kind | Language | What it is |
| --- | --- | --- | --- |
| [records/first-run-audit.md](records/first-run-audit.md) | Historical work list | Chinese | What somebody who is not the author hits the first time, from `git clone` to a phone: 91 findings with file and line, grouped into ten causes to dispatch as ten pieces of work (2026-09-21) |

## Dated records

[Records index](records/README.md) lists retired documents and dated measurements moved from specifications.

- [Onboarding survey](onboarding-survey.md): optional bilingual questions, consent, persistence and aggregate reporting.

[Sharing images](share-images.md) describes the bilingual repository, README and community preview assets.

## Development experiments

- [Historical Graphify local pilot (2026-10-30)](experiments/graphify-local-pilot-2026-10-30.md): fixed-source retrieval, call relationships, index maintenance and the boundary on adoption.

[Optional CodeGraph guidance and project graph viewer](codegraph-integration.md) describes the machine opt-in, managed local queries, automatic source reconciliation, the Session/Project graph view and explicit first-build ownership.

## Other directories

- [records/](records/README.md): retired documents and dated measurements.
- [security/](security/README.md): data flows, content keys and install acceptance.
- `adr/`: numbered architecture decision records.
- `performance/`: dated performance reviews and acceptance measurements.
- `release-notes/`: notes for each published version.
- `design/`, `design-studies/`, `research/`: dated design proposals, studies and research notes.
- `audits/`, `incidents/`, `experiments/`, `verification/`, `reports/`: dated audits, incident
  write-ups, experiments, verification evidence and HTML reports.
- `plugins/`: the view-plugin format and source-port notes.
- `formal-verification/`: TLA+ models of Bot work completion and of a steered follow-up's settlement.

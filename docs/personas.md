# Session personas

A persona is a role definition a session is launched with: a few kilobytes of text in the
session's system prompt that make it work the way an architect, a reviewer or a security engineer
works. It is chosen when the session opens and stays for the whole conversation. Nothing is given a
persona that nobody chose: every route, flag and field below defaults to none, and none is the
session Clawdline always opened.

The word is `persona` in code, on the wire and in every flag. `role` already names the machine's
coordinator role and the dispatch role contract (docs/design-guidelines.md DG-5). The console may
call it "Role".

The [skill candidate decisions](persona-skill-decisions.md) review one bounded-task candidate for
each built-in persona. They are research records, not installed or adopted skills.

## Integration checks in review roles

Code Reviewer and Reality Checker trace the requested behavior across callers,
producers and consumers, local and remote APIs, clients and CLI, permission gates,
background work, removed paths, and documentation or translations. A required
connection remains in scope even when its code was not edited. Evidence Collector
checks the same connections only as needed to substantiate its assigned claims;
it does not take over the whole-change verdict.

These roles report omitted connections and their concrete consequences instead of
explaining an omission away for the author. Unclear intent is an explicit
`INTENDED? author must confirm:` question, separate from a confirmed defect.
Browser, platform, timing and recorded-data claims remain unverified without
execution evidence. These short reminders supplement a task's full review
checklist; they do not establish equivalent coverage or authorize more reviewers.

The three updated roles receive new content-derived versions. Their previous
definitions remain readable by immutable version, including their earlier skill
references; existing Session snapshots and private handbooks are not rewritten.

## Create your own roles and skills

Run `clawdline guide squad` (alias `clawdline guide persona`) for the complete local Agent
CLI/API contract, runnable private role and skill example, authentication, versioned updates,
retry recovery, bindings and multicolor pixel icons. The same guide ships in Taiwan Traditional
Chinese with `clawdline guide zh-Hant squad`. The published copies are
[English](../skills/clawdline/squad.md) and [Traditional Chinese](../skills/clawdline/squad.zh-TW.md).
The CLI uses the machine orchestrator credential on explicitly admitted Squad routes; it never
borrows a browser credential. Catalog writes are handwritten and do not call a paid AI provider.

Session lists resolve Squad roles from the current process's immutable launch ID and its recorded
terminal. This includes private roles and launches made before the daemon was updated; no restart
of the assistant is needed. Built-in roles keep their short presentation IDs. A process without
the launch marker cannot inherit a previous process's role just because it reuses its terminal.
Legacy launches continue to use the built-in command-line markers described below.

## The catalog

The built-in catalog is closed and compiled into the daemon (`internal/domain/persona`). Each built-in persona is
one Markdown file under `internal/domain/persona/catalog/`, with a frontmatter of exactly eight
keys (`id`, `teams`, `name_en`, `name_zh`, `summary_en`, `summary_zh`, `suggested_kinds`, `source`) and a
body. The files are parsed when the package loads. `TestTheCatalogLoads` turns a malformed file, a
file missing from `persona.Order`, or a text past the bounds into a failing test, so a daemon
never finds one at run time.

Every persona belongs to one or more **teams** (`teams: [engineering, quality]` in the frontmatter,
the same list syntax as `suggested_kinds`; `teams` on the wire). The set is closed, in this order:
`engineering`, `marketing`, `product`, `quality`, `operations`, `design`, `business`, `custom`. `parse`
refuses an empty list, a name outside the set and a name listed twice. The console names the teams
(Engineering, Marketing, Product, Quality, Operations, Design, Business operations, Custom); the catalog only says which.

**The same role may appear in several teams, and that is wanted**: a code reviewer is as much at
home in a quality team as in an engineering one. A persona in two teams is still one persona —
one id, one text, one bot — shown among the chips of each team it belongs to.

The engineering team; the last column is every team the persona is in:

| id | Name | Suggested for | Teams |
| --- | --- | --- | --- |
| `architect` | Architect | epic | engineering |
| `backend` | Backend Engineer | feature | engineering |
| `frontend` | Frontend Engineer | feature | engineering, design |
| `minimal-change` | Minimal-Change Engineer | issue | engineering |
| `code-reviewer` | Code Reviewer | — | engineering, quality |
| `reality-checker` | Reality Checker | — | engineering, quality |
| `security` | Security Engineer | — | engineering, operations |
| `technical-writer` | Technical Writer | — | engineering, marketing |
| `refactor-engineer` | Refactor Engineer | refactor | engineering |
| `architecture-auditor` | Architecture Auditor | — | engineering, quality |

The marketing team, for a session working in a blog, a site or a docs repository. Eight were
adapted, not copied: upstream emoji, hype, invented metrics and tool-specific pipelines were
dropped, and every one edits files in the repository, never posts or sends anything itself, and
writes in the site's own language and locale (Taiwan usage for zh-TW). None is
suggested for a Board kind. The eight below are in the marketing team only; `technical-writer` is in it too.

| id | Name | Traditional Chinese name | Source |
| --- | --- | --- | --- |
| `seo` | SEO Specialist | SEO 專家 | [`marketing-seo-specialist.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/marketing/marketing-seo-specialist.md) |
| `content-writer` | Content Writer | 文章寫手 | [`marketing-content-creator.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/marketing/marketing-content-creator.md), with the long-form voice of `marketing-book-co-author.md` |
| `ai-search` | AI Search Optimizer | AI 搜尋優化師 | [`marketing-ai-citation-strategist.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/marketing/marketing-ai-citation-strategist.md) and `marketing-aeo-foundations.md` |
| `social-media` | Social Media Strategist | 社群策略師 | [`marketing-social-media-strategist.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/marketing/marketing-social-media-strategist.md) |
| `instagram` | Instagram Curator | Instagram 經營 | [`marketing-instagram-curator.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/marketing/marketing-instagram-curator.md) |
| `email` | Email Strategist | 電子報策略師 | [`marketing-email-strategist.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/marketing/marketing-email-strategist.md) |
| `growth` | Growth Hacker | 成長駭客 | [`marketing-growth-hacker.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/marketing/marketing-growth-hacker.md) |
| `pr` | PR & Communications | 公關傳播 | [`marketing-pr-communications-manager.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/marketing/marketing-pr-communications-manager.md) |

The product, quality and operations teams, adapted the same way: upstream emoji, hype, invented
metrics and vendor-specific pipelines were dropped, and each works inside the repository and the
Epic flow — plans, steps, evidence and reports in the project's own language. None is suggested
for a Board kind. `evidence-collector` captures the proof (screenshots, logs, measurements, and how
each was produced) and rules each claim from evidence; an uncapturable claim is unverified with a
reason, never PASS. `reality-checker`
judges the whole change end to end. Their bots are drawn in
`icons_product_quality_operations.go`, one colour family per team.

For the optional independent verification gate, a detached read-only Codex checker uses
`code-reviewer` for Issue and `reality-checker` for the final Epic end-to-end round. Feature uses
`evidence-collector` when it has a reference image or design document, otherwise `reality-checker`.
The selected persona shapes the check, while the gate brief requires the same closed result from
all three: `PASS`, `FAIL`, or `NEEDS_WORK`, per-claim evidence, and a reason for every unverified
claim. No persona text is changed for this gate. A missing result or unavailable checker is a
technical failure, not an inferred PASS. The maker's persona does not grant checker authority.

| id | Name | Traditional Chinese name | Teams | Adapted from |
| --- | --- | --- | --- | --- |
| `product-manager` | Product Manager | 產品經理 | product | [`product-manager.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/product/product-manager.md) |
| `sprint-prioritizer` | Sprint Prioritizer | Sprint 排序員 | product | [`product-sprint-prioritizer.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/product/product-sprint-prioritizer.md) |
| `feedback-synthesizer` | Feedback Synthesizer | 回饋整理師 | product | [`product-feedback-synthesizer.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/product/product-feedback-synthesizer.md) |
| `trend-researcher` | Trend Researcher | 趨勢研究員 | product, marketing | [`product-trend-researcher.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/product/product-trend-researcher.md) |
| `ux-researcher` | UX Researcher | UX 研究員 | product, design | [`design-ux-researcher.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/design/design-ux-researcher.md) |
| `test-automation` | Test Automation Engineer | 自動化測試工程師 | quality, engineering | [`testing-test-automation-engineer.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/testing/testing-test-automation-engineer.md) |
| `accessibility` | Accessibility Auditor | 無障礙稽核員 | quality, design | [`testing-accessibility-auditor.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/testing/testing-accessibility-auditor.md) |
| `performance` | Performance Benchmarker | 效能量測師 | quality, engineering | [`testing-performance-benchmarker.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/testing/testing-performance-benchmarker.md) |
| `api-tester` | API Tester | API 測試員 | quality | [`testing-api-tester.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/testing/testing-api-tester.md) |
| `evidence-collector` | Evidence Collector | 證據蒐集員 | quality | [`testing-evidence-collector.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/testing/testing-evidence-collector.md) |
| `sre` | Site Reliability Engineer | SRE | operations, engineering | [`engineering-sre.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/engineering/engineering-sre.md) |
| `devops` | DevOps Automator | DevOps 自動化工程師 | operations, engineering | [`engineering-devops-automator.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/engineering/engineering-devops-automator.md) |
| `incident-commander` | Incident Commander | 事故指揮官 | operations | [`engineering-incident-response-commander.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/engineering/engineering-incident-response-commander.md) |
| `finops` | FinOps Engineer | FinOps 成本工程師 | operations | [`engineering-finops-engineer.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/engineering/engineering-finops-engineer.md) |
| `secrets` | Secrets & Credentials Engineer | 密鑰憑證工程師 | operations, engineering | [`security-secrets-credential-engineer.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/security/security-secrets-credential-engineer.md) |

The design and business teams, adapted the same way. The design team works on screens, flows,
brand and images in the repository, with screenshots as its evidence; the business team works on
pricing, customers, support, data, developer docs and privacy as analyses and drafts in files,
and never charges, contacts, sends or publishes anything itself. `privacy` advises and checks, and
says it is not legal advice. None is suggested for a Board kind.

| id | Name | Traditional Chinese name | Teams | Adapted from |
| --- | --- | --- | --- | --- |
| `ui-designer` | UI Designer | UI 設計師 | design | [`design-ui-designer.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/design/design-ui-designer.md) |
| `ux-architect` | UX Architect | UX 架構師 | design, engineering | [`design-ux-architect.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/design/design-ux-architect.md) |
| `brand-guardian` | Brand Guardian | 品牌守護者 | design, marketing | [`design-brand-guardian.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/design/design-brand-guardian.md) |
| `ui-finish-gate` | UI Finish Gate | UI 上線把關 | design, quality | [`design-ui-finish-gate-reviewer.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/design/design-ui-finish-gate-reviewer.md) |
| `image-prompt` | Image Prompt Engineer | 圖像提示工程師 | design, marketing | [`design-image-prompt-engineer.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/design/design-image-prompt-engineer.md) |
| `pricing` | Pricing Analyst | 定價分析師 | business | [`specialized-pricing-analyst.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/specialized/specialized-pricing-analyst.md) |
| `customer-success` | Customer Success Manager | 客戶成功經理 | business | [`customer-success-manager.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/specialized/customer-success-manager.md) |
| `support` | Support Responder | 客服專員 | business | [`support-support-responder.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/support/support-support-responder.md) |
| `analytics` | Analytics Reporter | 數據分析師 | business, marketing, product | [`support-analytics-reporter.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/support/support-analytics-reporter.md) |
| `devrel` | Developer Advocate | 開發者推廣 | business, marketing | [`specialized-developer-advocate.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/specialized/specialized-developer-advocate.md) |
| `privacy` | Privacy & Compliance Officer | 隱私法遵官 | business, operations | [`data-privacy-officer.md`](https://github.com/msitarzewski/agency-agents/blob/053ddbbf392a1688fc7043d81529f47ef2cf86c8/specialized/data-privacy-officer.md) and `support-legal-compliance-checker.md` |

Four built-in personas were written for Clawdline rather than adapted: `refactor-engineer` and
`architecture-auditor` live in the engineering/quality teams above, while `zero-review-lead` and
`zh-editor` appear in the Custom team as source examples. `zero-review-lead` owns a review Epic
that re-examines an existing feature or process from zero: it plans the role lenses, gives every
read-only reviewer child the same fact pack, and turns their evidence into a target design and
work items. Its source is `original` (`persona.Original`), so its text ends with
`Source: original to Clawdline.` instead of an upstream credit, and the console shows no source
link. It carries the original `zero-based-review` skill
(`internal/domain/squad/builtin_skills/zero-based-review.md`), which applies whatever a task
writes, because a review child writes nothing. It suggests itself for no Board kind: `architect`
is the only persona that names `epic`. The Board no longer preselects a role from an item's kind,
so a role's suggested kinds are shown in its detail and choose nothing.

| id | Name | Traditional Chinese name | Teams | Source |
| --- | --- | --- | --- | --- |
| `zero-review-lead` | Zero-based Review Lead | 歸零審查召集人 | custom | original |
| `zh-editor` | Chinese Editor | 中文主編 | custom | original |

The two example definitions are versioned at
[`internal/domain/persona/catalog/zero-review-lead.md`](../internal/domain/persona/catalog/zero-review-lead.md)
and [`internal/domain/persona/catalog/zh-editor.md`](../internal/domain/persona/catalog/zh-editor.md).
Their source files remain built in for existing Session IDs; moving them to the Custom team changes
where a person finds them, not the identity of a Session already launched with one.

The Squad page also lets a write-capable person create a role in the Custom team. Its generated
namespaced ID and full definition are stored in the machine's versioned squad catalog. A person
can write the definition directly or explicitly ask the configured AI provider for one editable
draft, review it, then save it as a separate action. The AI draft is never installed on its own.
These personal definitions are not committed to this public repository. A person who wants to
share one can export a squad package and review its contents and license before publishing it.

`suggested_kinds` tells a picker which persona is the safe fallback for a Board item's kind when
exactly one catalog entry names it. It only suggests a choice: no kind gives a persona to
anything.

The Squad page has one machine-wide switch, "Automatically choose roles for Child Sessions."
It defaults on and is stored with this machine's global Squad settings. When off, automatic
candidate reads and Agent child dispatches naming a role receive
`squad_auto_dispatch_disabled`; dispatches without a role continue. This applies across Projects
and does not alter already running Sessions. The person's explicit role choices in Session start
and Board assignment remain available. Per-role auto-assignment eligibility remains a separate
setting and is retained while the machine switch is off.

Every persona has a pixel bot. It is eight columns by seven rows, in the same `Icon` shape a
project's mark uses (`common.schema.json`), and it is defined in `icons.go`.

### What a session is given

The text injected is `persona.Persona.Text()`, built from three parts:

1. **A fixed preamble.** It says the persona shapes how the session thinks and never overrides
   `CLAUDE.md`, `AGENTS.md` or any other project instruction file, the task brief, `CHILD.md`, or
   the Clawdline protocol. When any of them disagrees, they win.
2. **The body** of the catalog file.
3. **A source line** naming the upstream file and its licence, or saying the text is original.

The daemon writes each text to `<state dir>/personas/<id>.md` when it starts
(`app.WritePersonaFiles`), with the upstream licence beside them as `LICENSE.agency-agents`. The
directory is `0700` and each file is `0600`. A file that already holds the same bytes is left
alone. One that differs (an upgraded daemon's new text, or a hand edit) is replaced through a
temporary file and a rename. A session that is already running keeps the text it was launched
with.

### Carried once per launch

A Session launched through a squad snapshot gets one prompt file (`squadfiles.PublishFor`), and it
replaces the persona file rather than joining it (`projects.Admit`). That prompt opens with its own
statement of what it never overrides, so the persona's preamble is dropped there and the persona is
carried once; the persona text itself is unchanged. `CHILD.md` never carries the persona or the role
skills: it is the task, and the system prompt is the role.

A role can carry several default skills (since 2026-11-08; `builtinRoleSkills` in
`internal/domain/squad/builtin_skills.go` is the one table that pairs a role with a built-in
skill). The section lists them in that order, after any change a global or Project override
makes. The role skill section lists only skills that can apply to the task. A dispatched child passes its
declared writes; a built-in skill whose "use this skill when" names a kind of code (Go concurrency,
front-end components, design, layout, typography, motion and accessibility, `squad.SkillAppliesToWrites`) is left out of the prompt when every
declared write is a file of another kind. It is still written into the launch and stays in the
snapshot, so a receipt for it remains valid. Unknown is not "no": an interactive Session, a handoff,
a task without declared writes, or a write that is a directory or a pattern lists every skill. With
nothing to list the section is one line. The usage paragraph is said once, above a non-empty list,
and each entry carries its version and file; source and digest stay in `snapshot.json`.

Measured on 2026-10-02 with `TestTheFixedLaunchAdditionsAreMeasured`, for a one-word task:

| Fixed text | Before | After |
| --- | ---: | ---: |
| `CHILD.md` | 8,664 bytes | 5,432 bytes |
| `backend` prompt, task writes Go | 6,557 bytes | 5,798 bytes |
| `backend` prompt, task writes only docs | 6,557 bytes | 5,063 bytes |
| `seo` prompt (no role skill) | 6,004 bytes | 5,067 bytes |

On 2026-11-08 backend gained `api-and-interface-design`, which applies to any write: its prompt is
6,479 bytes for a task writing Go and 6,128 for one writing only docs, which now lists one skill
instead of one line. `seo` gained skills too, so the role without one is measured with `pricing`
(4,683 bytes).

The protocol `CHILD.md` used to carry is `clawdline guide child` (`orchestrator.ChildGuide`, about
6 KB), read once rather than on every call. The test holds each number under a bound just above it.

## How each assistant is given it

`projects.Admit` takes `LaunchRequest.Persona` and `PersonaDir` and appends the persona's
arguments last, pre-quoted with `ShellQuoted` like every other launch argument. That makes the path
exactly one shell word whatever it holds, whether a space, `'` or `"`. `launch_persona_test.go`
splits each line the way a POSIX shell does and checks this.

- **Claude Code:** `--append-system-prompt-file <state dir>/personas/<id>.md`. Claude Code reads the
  file and appends it to its own system prompt.
- **Codex:** `-c developer_instructions=<TOML basic string>`. The string is
  `persona.CodexInstruction`: one ASCII sentence that opens with `clawdline-persona:<id> - `, names
  the role, and tells Codex to read the persona file completely before its first answer. The value
  is escaped as a TOML basic string (`projects.TOMLString`), and the test decodes it back to the
  exact sentence.

  The persona, Clawdline's Board-language instruction, and the instruction to put human choices
  in an `answer` Note share this one value when they apply,
  so neither replaces the other. **Caveat:** a `-c developer_instructions=…` override *replaces*
  any `developer_instructions` the person set in `~/.codex/config.toml` for that session. It does
  not add to them. A Codex session launched with neither a persona nor a Board language is
  unaffected; its Clawdline skill and the project's `AGENTS.md` remain the instruction surfaces.

  A Codex session given any `-c` override also runs without Codex's shared background server:
  codex-cli 0.157.1 shows the startup warning "command-line configuration overrides (-c, …)
  requires embedded mode". Children and Root Assignments already start Codex that way (their
  directory-trust answer is a `-c` too), so a persona adds nothing new for them; a Codex session
  started from a place with a persona is the one that newly runs embedded. It binds its
  conversation and reports its persona as any other row does (measured 2026-09-27: a disposable
  daemon started `claude` as `code-reviewer` and `codex` as `architect` in tmux; `ps` showed each
  value as one argument, both rows carried `persona`, the Codex row bound its conversation, and
  asked for their role both answered from their persona file).
- **Antigravity:** no launch argument (`PersonaArgs` returns none). A role reaches it only inside
  the Squad launch prompt carried by its prepared context (`AntigravityContext`); a persona or
  Board language without that context is refused (`ErrProviderOptionsUnsupported`), and a persona
  with a context but no Squad prompt is refused as `ErrSquadContextUnavailable`.

Three launch paths take a persona. Every one of them goes through `Admit`. Each admits a built-in
persona ID or a well-formed private role ID (`squad.ValidCustomID`: dot-namespaced and not under
`clawdline.`), which is resolved against the Squad catalog when the Session launches, and refuses
anything else before anything opens. A Board assignment to a new Session reaches the third:

| Path | How it names one |
| --- | --- |
| Start or resume from a place | `POST /v1/places/{place}/start/{assistant}[/{model}]/as/{persona}` and `POST /v1/places/{place}/resume/{assistant}/{conversation}/as/{persona}` |
| A dispatched child | `persona` in `task.json`, or `clawdline dispatch --persona <id>` |
| A Root Assignment | `persona` in `POST /v1/orchestrator/root-assignments` |
| A Board item assigned to a new Session | `persona` in the assign body (below), or `clawdline item child --assign-new --persona <id>` / `clawdline item assign <id> --new --persona <id>` |

A handoff's receiver and a schedule's run carry no persona in this version. No path gives one by
default: a Board item's kind and a dispatch's kind (`plan_review` included) only suggest.

## Routes and contract shapes

`GET /v1/personas` returns `PersonaCatalog` (`api/v1/personas.schema.json`):

```json
{
  "personas": [
    {
      "id": "architect",
      "name": { "en": "Architect", "zh-Hant": "架構師" },
      "summary": { "en": "…", "zh-Hant": "…" },
      "suggested_kinds": ["epic"],
      "icon": { "accent": "#…", "cells": [["#…", null, …], …] },
      "source": "https://github.com/msitarzewski/agency-agents/blob/053ddbbf…/engineering/engineering-software-architect.md"
    }
  ],
  "license": "MIT"
}
```

After the built-in personas the route appends every private Squad role definition, with its
`clawdline.team.*` teams (`custom` when it names none) and empty `suggested_kinds`.

The injected texts stay on the machine and never travel on this route. Any method other than GET
gets `405 method_not_allowed`.

**Start and resume.** `…/as/{persona}` is read as a path segment, like every other input on these
routes, so it is part of the idempotency digest. `as` is recognised only as the second-to-last
segment of a route that already names its assistant:

- `/start/claude/as` is still a model called `as`, and gets 404.
- `/resume/{conversation}/as/{id}` with no assistant gets 404.
- A name that is neither a built-in persona nor a well-formed private role ID gets
  `400 unknown_persona` before anything opens. A private role ID no installed role has is refused
  with the same code when the start resolves it.
- A success answer (`PlaceStarted`, `PlaceResumed`) carries `persona`.

**Dispatch.** The `persona` string in `task.json` is optional. A non-string is refused as
`bad_task` with "persona must be a string". A name that is neither a built-in persona nor a well-formed
private role ID is refused as `bad_task` with "persona must be one of: architect, backend, …"
(the message lists only the built-in IDs). `clawdline dispatch --persona` refuses such a name
locally, before anything is written or sent. The task record keeps it, and `TaskRow.persona` and
`BrokerTask.persona` report it.

**Root Assignment.** `RootAssignmentRequest.persona` is optional, and a name that is neither
a built-in persona nor a well-formed private role ID is `bad_root_assignment`. The Feature Root is launched as that persona. Its `ASSIGNMENT.md` gains a
`PERSONA` section naming the persona and its file. The persona is part of the request the receipt
compares, so the same `request_id` with another persona gets `request_conflict`. A request without
one digests exactly as it did before the field existed. `BrokerRootAssignment.persona` reports it.

**Board assignment.** Three routes assign a Board item to a Session, and each takes an optional
`persona` string beside `mode`:

- the person's `POST /v1/work/v2/items/<id>/assign`: `{"expected_version", "mode": "new_session",
  "assistant"?, "model"?, "persona"?}`;
- the Epic owner's `POST /v1/work/v2/agent/items/<epic id>/children`, in its `assign` object;
- the Epic owner's `POST /v1/work/v2/agent/items/<child id>/assign`, beside `mode`.

An empty or absent `persona` is none. With `"mode": "new_session"`, a name that is neither a
built-in persona nor a well-formed private role ID is `400 unknown_persona`. With `"mode": "existing_session"`, any persona is
`422 persona_not_applicable`: that Session's system prompt was fixed when it opened. Both are
refused before anything is written; on the children route that means before the child is created.
The persona goes into the `RootAssignmentRequest` that opens the Session, so its `ASSIGNMENT.md`
carries the `PERSONA` section.

The assignment records it: `work_v2_assignments.persona` (`TEXT NOT NULL DEFAULT ''`, no CHECK —
the catalog is closed in Go, so a new persona needs no table rebuild). A table from before the
column gains it empty. Each item's `assignments[]` on the Board wire carries `persona` when the
assignment opened one, and leaves it out otherwise.

`clawdline item child … --assign-new --persona <id>` and `clawdline item assign <id> --new
--persona <id>` send it. `--persona` with `--assign-terminal` or `--terminal`, or without a new
Session, is a usage error (exit 2), and so is an id that is neither built in nor a well-formed
private role ID; nothing is asked of the
daemon.

## Reading it back

For Squad launches, the process command line carries an immutable launch ID. The inventory
resolves that ID against the recorded terminal and snapshot before publishing `persona`, including
private roles. Legacy launches use `persona.FromCommandLine`, which recognises the following
in the command line that `ps` reports:

- **Claude:** `--append-system-prompt-file …/personas/<id>.md`, with or without `=`.
- **Codex:** the `clawdline-persona:<id>` marker.

It accepts only ids in the catalog, so a file with the same name elsewhere reads as none. The
process scanner sets `Session.Persona`. When the terminal row and the process row are merged, the
merge keeps it whichever side it arrived on (`richer`). `SessionRow.persona` reports it.

## Console and Cloud

The console calls a persona a "Role". It reads `GET /v1/personas` once per machine
(`web/console/src/personas.ts`), including machines shown in the Cloud fleet. A failed read
temporarily draws no chips or bots. A transient transport, timeout, rate-limit or server failure
is retried once per machine after five seconds; a successful catalog, including an empty one, is
held. A machine that permanently refuses the route still shows the console it showed before this
feature without a broken sheet. When Cloud changes the machine its reader points at, mounted
Session rows subscribe again after the cache is cleared; a row that stays mounted must not keep
an empty catalog from the previous reader. The viewer reports catalog read outcomes to the
paired machine without sending role names.

- **When the start sheet shows roles.** Decided on 2026-11-14 so a first Session is not a choice
  between personas the person has not met. The start sheet draws no role row while the machine
  has no Project, and on its own only after this browser has started five Sessions
  (`session/first-run.ts`, localStorage `clawdline.sessions-started`). A browser seeing its first
  complete Session list with Sessions already on the machine counts as an existing user and
  starts at five, so an upgrade never takes the row away. Settings › Browser › Interface sets
  Automatic, Always or Never. Hiding the row changes nothing for a Session that already has a
  role, and the resume step and the Board keep their rows.

- **The team switcher.** The start sheet, its resume step and the Board's new-Session assignment
  draw one role row (`session/RoleRow.tsx`). When the catalog has personas in more than one team,
  its "Role" label is a native select naming the teams that have at least one persona, in the
  order above (Engineering, Marketing, Product, …), styled like
  the label with a caret so a phone opens its own picker; the chips to its right are "No role"
  and that team's personas only. With a persona chosen, the team shown is the team last picked
  in this browser (localStorage, `clawdline.persona.team`) when it holds the persona, otherwise
  the persona's first team in that order. With none chosen it is the remembered team,
  otherwise engineering. Switching team keeps the chosen persona when the new team holds it too
  (a code reviewer stays chosen from engineering to quality) and otherwise resets the choice to
  "No role": a start never sends a persona the person cannot see. A catalog from an older daemon
  is read as it was: a single `team` string is a list of one, and a catalog with neither field
  (or a Cloud machine not yet updated) is all engineering; with one team the label stays the
  plain "Role" it was. The decisions are pure functions in `personas.ts` (`personaTeams`,
  `shownTeam`, `switchTeam`, `teamsOffered`, `personasOfTeam`). Background Project refreshes keep
  the native select and its unchanged options attached so an open phone picker retains focus.
  `session/resume-role.e2e.ts` checks two actual three-second refreshes with changing Project
  labels on phone and desktop, then switches teams and chooses a role through the retained picker.
- **Session list.** A row whose `persona` the catalog names starts its third line, before the
  state words, with the bot at two pixels a cell and the role's full name in the console's
  language (11.5 px, as the words beside it), with name and summary as its title. Both local and
  Cloud fleet rows draw it. The fleet reads the role from the machine's pinned
  Session list and resolves its name from that machine's catalog; a newly discovered role changes
  the presentation generation so the viewer re-reads the list. The content-free `ss/` status
  channel carries neither the role nor the catalog. The badge sits in the state line's markup,
  so it swipes with the line and adds no height; the name takes at
  most 65 % of the line and does not shrink below its own width, so a long working sentence takes
  the ellipsis instead. The history, all from 2026-09-27: after the assistant's name in the title
  (a 390 px phone cut the name to one character); a line of its own under the state line with a
  24×21 bot (rows 25 px taller, and it did not swipe); the bot alone on the second line (the person
  could not tell which role it was). Measured with mocked rows and the real catalog: every row is
  87.9 px on a 390 px phone and 77.6 px on a desktop, with or without a role; all sixteen names (both teams) fit
  whole at 390 px in both languages, beside a long working sentence too; no sideways scroll.
- **Session info.** Under the status, a "Role" button opens a detail dialog with the catalog
  summary, teams, suggested item kinds, and upstream links. It then reads the immutable launch
  snapshot for that conversation from `GET /v1/squad/session-snapshots/{conversation}` and shows
  the complete definition, handbook, and role skill contents and enabled flags. This paired read
  is distinct from the lightweight `/v1/personas` catalog. A legacy Session without a snapshot
  reads the current versioned Squad definition and, only if it references skills, the catalog's
  matching skill versions; the dialog labels that version as current rather than claiming it was
  launched with those bytes. A refresh keeps the loaded detail and open skill sections. No persona,
  or one the catalog does not name, has no entry.
- **Session detail header.** A row whose `persona` the catalog names shows the bot alone, at two
  pixels a cell, at the head of the line under the session's name, before the path. The name and
  summary are its title and the session button's description (`aria-describedby`), never drawn.
  It was a 32×28 bot between the name and the tools, the largest thing in a phone's header after
  the project mark, and it took 40 px from the session's name. Measured 2026-09-27 with the header's
  markup and stylesheets at 390 px and 1200 px: the line under the name is 15.9 px with and without
  a role, and the name is as wide as with no role. No persona, or one the catalog does not name,
  draws nothing (`headPersona`).
- **Start sheet.** A row of role chips under the assistant chips, "No role" first and chosen by
  default on every opening. It scrolls sideways on a phone. The choice for this start becomes
  the start route's `/as/{persona}`.
- **Resuming from a place.** After the person picks a place to resume in, the same role row stands
  over its past conversations, "No role" chosen. A past conversation's list does not say which
  role it had, so nothing is preselected. A role makes the resume route
  `…/resume/{assistant}/{conversation}/as/{persona}`; both
  sheets build their paths in `web/console/src/session/place-routes.ts`, and
  `place-routes.test.ts` checks that Cloud's `writeRoute` reads each one back as the same resume.
- **Restoring after a reboot.** Each row on the restore sheet shows the role it was launched with
  (`RestorableSession.persona`). Restoring relaunches it with that role; the restore request has
  no field to change it, so the sheet shows it rather than offering chips.
- **Board.** A new-Session assignment keeps its roles behind a collapsed role toggle after the
  model choice; the toggle names the chosen role, or No role. A new Session starts with no role:
  the Board does not preselect one from the item's words or its kind (since 2026-10-04, after a
  kind default sent a persona the person had not chosen). Opening the toggle shows the AI
  suggestion button and the role row; picking a role or **No role** closes it. The button names
  the effective choice, and `persona` goes into the assign body only when one is
  chosen. An unreadable or older catalog still draws no role UI. The existing-Session picker and
  an Epic's children list show the owner's bot when its session row has a persona.

  The **AI suggestion** button is the only way a role is preselected. Opening, rendering or
  scrolling an item sends nothing. The explicit press requests one turn with only the item's kind, title and description through the
  configured provider (currently Codex); it needs no separate Settings consent. Its POST carries
  the item version and an Idempotency-Key; a dropped response is replayed rather than classified
  twice. The daemon gives
  one tool-less turn the closed list of persona ids, English names and summaries — never persona
  prompt bodies, conversations, attachments, Project files or credentials. A returned id is
  accepted only when it is in that catalog. `ambiguous`, malformed, unknown-id, timeout, quota and
  provider failures leave the current selection unchanged. A valid result is preselected, but the
  person can still pick another role or No role afterward; the result line then says the choice
  was changed, and the role row points to it with `aria-describedby`. Editing the item invalidates the shown
  AI result instead of silently applying it to newer words.

On Clawdline Cloud the same bundle reaches the machine through the encrypted relay
(`internal/app/cloudops`, `web/console/src/cloud`):

- **`personas`** is a read the machine answers as `GET /v1/personas`. It is in `Implemented()`, so
  it appears in the machine descriptor's `machine.commands`, and in the generated
  `carry-generated.ts` that `carry.ts` reads. The copied client
  refuses a read the descriptor does not list before anything is sealed
  (`cloud_machine_unsupported`), which is what hides the chips in front of an older daemon.
- **`start` and `resume`** take an optional `persona` and build the `/as/{persona}` route, naming
  the assistant (`claude` when none was given). The relay writer parses `as` only as the
  second-to-last segment, as `placeRoute` does. The copied client's `startPlace` and `resumePlace`
  cannot carry a persona, so a route with one is sent with `_machineRequestAs` under the
  request's Idempotency-Key; one without keeps the old path. When the descriptor says the machine
  does not offer `personas`, a start with one is refused before it is sealed, because an older
  daemon would refuse the extra key as malformed.
- **Board assignment** crosses as the route body, verbatim, so its `persona` needs nothing of the
  relay.
- **AI Board-role suggestion** crosses as `work.v2.persona-suggestion`, with the same paired-device
  actor marker and idempotency key as the local POST. An older machine that does not advertise the
  word is refused before any item content is sealed for it.

## Restore

`restore_sessions` has a `persona` column (`TEXT NOT NULL DEFAULT ''`). A table from before the
column gains it empty. Each boot's reading records the persona a session was running as.
Restoring it resumes the conversation with that persona. If a later build no longer has that
persona, the conversation is restored with none rather than not at all.
`RestorableSession.persona` reports it.

## Bounds

The built-in catalog holds at most **64** personas (`persona.MaxPersonas`); private Squad roles
that `GET /v1/personas` appends are bounded by Squad's own limits, not this one. Each injected text is at most
**8 KiB** (`persona.MaxPersonaBytes`), counting the preamble, the body and the source line. Both
are registered as `personas.catalog` and `personas.text_bytes`, and `/v1/diagnostics.capacity`
reports them; they are registered in `internal/domain/capacity/register_squad.go`. The first 43 shipped texts were 3,782 to 5,149 bytes each
(measured 2026-10-02); `zh-editor` was added later.

One explicit AI role-classification turn is at most **16 KiB** of encoded input
(`personas.suggestion_context_bytes`). The closed catalog and item kind/title stay; the end of an
overlong description is omitted until the request fits. It shares the two admitted small-turn
slots and 30-second deadline with intent planning and smart naming. It is registered in
`internal/domain/capacity/register_squad.go`.

## Does a persona help?

`experiments/personas/` holds five rounds of experiments that ask whether
giving a session the matching persona measurably improves its work. The short answer so far: a
matching persona reliably changes the style and usually the cost, but it did not reliably improve
the result. One round showed a gain for accessibility and a loss for minimal-change (the text was
then rewritten; see `round2-followup/`). A structured brief changed how a verifier worked more than
the persona did. Round 4 (maker tasks with held-out scores, performance and security) was again at
the ceiling: neither persona, brief nor both changed the result, both raised cost, and the brief's
"no evidence, no report" rule made most runs skip a correct timing-safe compare fix. Every
comparison is n = 2 per arm: directional, not significant. Round 5 moved to Codex and a harder
22-check security fixture, but the no-persona calibration still scored 21/22 twice; its
pre-registered stop rule ended the experiment before persona arms, so it makes no comparative
claim. Start at
`experiments/personas/README.md`. A later audit compared all 42 texts with their upstream files
and restored the rules the rewrite had lost or reversed by accident, among them the Evidence
Collector's per-claim verdict with FAIL as the default; see `experiments/personas/rewrite-audit.md`.

## Attribution

Apart from `zero-review-lead`, `zh-editor`, `refactor-engineer` and `architecture-auditor`, which are original and under this repository's licence, the texts
are adapted from [agency-agents](https://github.com/msitarzewski/agency-agents) at commit
`053ddbbf392a1688fc7043d81529f47ef2cf86c8`, which is MIT-licensed:
Copyright (c) 2025 AgentLand Contributors. Each persona's `source` names the upstream files it was
adapted from. The licence is kept word for word in
`internal/domain/persona/catalog/LICENSE.agency-agents`, and a copy is written beside the texts on
disk.


### Display reads and reload validation

The console opts in to `GET /v1/personas?view=display-v1`. The display projection
keeps names, pixel icons, teams, suggested Board kinds and the short summary
used by accessible labels and tooltips. Source and license contents are empty;
the original parameterless reading retains them. Full role instructions remain
on Squad's existing detail path and are never added to the display catalog.

A display reply contains `view`, a SHA-256 `version`, and `catalog`. The digest
uses sorted object keys and Go JSON string escaping, shared by the viewer. Sending the held `version` gives an
`unchanged` receipt only when the current complete display projection matches.
The route still reads the authorized catalog before answering a receipt, so
private additions, renames, icon changes and removals invalidate it. This saves
transport bytes; it does not claim to eliminate server catalog assembly work.

Cloud readers negotiate only with `persona_display_v1` machines. Older peers
receive the original field set. A tab keeps at most one display catalog in
session storage, scoped to account, viewer device and machine and bounded by
the existing 8 MiB read budget. Storage is an untrusted candidate: its digest
is recomputed, and a fresh authorized machine read must confirm it before any
cached role is displayed. Switching scope replaces the slot; sign-out and
revocation clear it. Disabled storage simply forfeits reload savings. Failed
or corrupt validation never exposes the old catalog. The per-page role cache
and existing invalidation after role edits and package adoption remain in place.

# Persona skill candidate decisions

For the separate optional machine-wide debugging/review experiment and its unevaluated
behavioral status, see the [workflow skill pilot](workflow-skill-pilot.md).
It does not change this built-in role catalog or the historical research ledger.

Use this reference when you design the persona squad's skill list. It gives each of the 42 adapted built-in personas one bounded-task candidate and a separate decision about whether the pinned text was ready for **manual preview** during the research cycle. The [machine-readable ledger](persona-skill-decisions.json) preserves that research snapshot, including the exact source, commit, file hash, license evidence, referenced-file audit, fit, and limit for each candidate.

After the person explicitly requested integration on 2026-09-29, the 11 preview-ready candidates were reviewed against the current role manuals and repository rules, then adapted into [bundled skill content](../internal/domain/squad/builtin_skills/) and [versioned catalog entries](../internal/domain/squad/builtin_skills.go). Their roles are backend, frontend, technical-writer, product-manager, ux-researcher, accessibility, sre, devops, incident-commander, finops, and ui-designer. A later review of [Matt Pocock's pinned `code-review` skill](https://github.com/mattpocock/skills/blob/c55ee46073ed923f86ce59a5eb3b6d895095d1b7/skills/engineering/code-review/SKILL.md) added one bounded two-axis skill for `code-reviewer`. A 2026-10-02 round, described [below](#2026-10-02-four-public-skill-collections), added 11 more, and an [original skill](#original-skills) came with the `zero-review-lead` persona; until 2026-11-08 the catalog gave a role at most one skill. [Since then](#2026-11-08-several-skills-per-role) a role can carry several. A [fifth round](#2026-11-08-engineering-and-marketing-skills) and the [design roles' round](#2026-11-08-design-roles-gain-reviewed-upstream-skills) the same day added twenty more, so 33 of the 46 built-in roles carry default skills drawn from 46 built-in skills; 13 carry none. These are local, portable adaptations for the repository in which a Session actually works, not provider skill installations or live network dependencies. Previous bundled texts remain in [version history](../internal/domain/squad/builtin_skill_history/) so pinned Project choices still resolve. The research ledger's `adoption: unverified` describes its earlier snapshot and is intentionally not rewritten as a claim about these later releases.

The `code-reviewer` adaptation retains separate checks for project rules and requested behavior, while the role manual still determines severity and evidence format. It does not install upstream setup tooling, create issue-tracker entries, publish comments, or require parallel agents. The pinned source is MIT licensed; the [copyright and permission notice](licenses/mattpocock-skills-MIT.txt) is bundled. The other candidates from this upstream repository remain research only.

Manual preview in this ledger means a person could read the pinned entry and the reviewed bundled references. It did **not** itself authorize adoption or prove provider execution. The later adoption described above is backed by the bundled content, catalog references, and launch-snapshot tests. For a persona with no preview-ready candidate, render zero skills. Keep its partial-fit research candidate visible only in the decision ledger until the remaining review is done.

## Decision table

| Persona | Bounded candidate | Manual preview |
| --- | --- | --- |
| architect | [architecture-blueprint-generator](https://github.com/github/awesome-copilot/blob/6efe0d035a6415137153bb9b3959589191b7afbe/skills/architecture-blueprint-generator/SKILL.md) | No — The generic blueprint prompt can invent architecture unless every claim is checked against this repository. |
| backend | [golang-concurrency](https://github.com/samber/cc-skills-golang/blob/19a0626ae8565d27a7b7bdf59d8d99d94d7e284c/skills/golang-concurrency/SKILL.md) | Yes |
| frontend | [frontend-component-build](https://github.com/rampstackco/claude-skills/blob/3d4510a94a76ead80122c691b5c480f92f3fbe40/skills/frontend-component-build/SKILL.md) | Yes. Also, since [2026-11-08](#2026-11-08-design-roles-gain-reviewed-upstream-skills): [better-accessibility](https://github.com/jakubkrehel/skills/blob/592aedc44d7d5b3e29740984252902f3e5402a1c/skills/better-accessibility/SKILL.md) and [mobile-native](https://github.com/emilkowalski/skills/blob/a81dbca07f2217b7103e510c0f13f8d5b017afc9/skills/mobile-native/SKILL.md), both yes. |
| minimal-change | [systematic-debugging](https://github.com/obra/superpowers/blob/8ca22dba9a94f28898bbce59f2537ff4d87c747d/skills/systematic-debugging/SKILL.md) | Yes, since 2026-11-08 — its reference audit was closed and it is carried after `smallest-sufficient-change`, which supplies the boundary it lacks. |
| code-reviewer | [go-code-review](https://github.com/cxuu/golang-skills/blob/91f0c2eef559a3168f9d3c38f5f99936d472b508/skills/go-code-review/SKILL.md) | No — Routes to many other Go skills and a shell script; the full dependency graph is not cleared for preview. |
| reality-checker | [qa-skill](https://github.com/Newoahil/QA-skills/blob/bfc5c490b9266292b28e0be189e6f1acacb8bea5/qa-skill/SKILL.md) | No — Its verdict and build checks do not cover Clawdline's complete Epic journey and gate rules. |
| security | [security-review](https://github.com/github/awesome-copilot/blob/6efe0d035a6415137153bb9b3959589191b7afbe/skills/security-review/SKILL.md) | No — Its generic scanner does not encode Cloud identity, public-repo privacy, or local permission rules. |
| technical-writer | [documentation-writer](https://github.com/github/awesome-copilot/blob/6efe0d035a6415137153bb9b3959589191b7afbe/skills/documentation-writer/SKILL.md) | Yes |
| seo | [seo-audit](https://github.com/coreyhaines31/marketingskills/blob/5b2c0007766c6a1cf1d53fd8fc73e979e0821022/skills/seo-audit/SKILL.md) | No — Search behavior changes; its bundled international and writing references are not fully reviewed here. Since 2026-11-08 the role carries `seo-schema` and `seo-hreflang` from another source ([below](#2026-11-08-engineering-and-marketing-skills)). |
| content-writer | [draft-content](https://github.com/anthropics/knowledge-work-plugins/blob/da38ec1ee89d41e5380e652a97382695003396e7/marketing/skills/draft-content/SKILL.md) | No — Product claims and connector assumptions require independent verification. |
| ai-search | [ai-seo](https://github.com/coreyhaines31/marketingskills/blob/5b2c0007766c6a1cf1d53fd8fc73e979e0821022/skills/ai-seo/SKILL.md) | No — Unverified platform-effect claims and multiple references block preview until checked against current primary sources. Since 2026-11-08 the role carries `seo-schema`, which makes no platform-effect claim ([below](#2026-11-08-engineering-and-marketing-skills)). |
| social-media | [social](https://github.com/coreyhaines31/marketingskills/blob/5b2c0007766c6a1cf1d53fd8fc73e979e0821022/skills/social/SKILL.md) | No — Scheduling and publishing are outside this role's authorization; bundled platform references remain open. |
| instagram | [carousel-writer](https://github.com/social-media-skills/skills/blob/6e30eeb2f6736bda8683b6bbaa674af3641d7945/skills/carousel-writer/SKILL.md) | No — Does not independently clear image rights, alt text, or the whole Instagram grid; bundled references remain open. |
| email | [emails](https://github.com/coreyhaines31/marketingskills/blob/5b2c0007766c6a1cf1d53fd8fc73e979e0821022/skills/emails/SKILL.md) | No — Sending, consent, list handling, and integration references need separate review. |
| growth | [ab-testing](https://github.com/coreyhaines31/marketingskills/blob/5b2c0007766c6a1cf1d53fd8fc73e979e0821022/skills/ab-testing/SKILL.md) | No — Local baselines, cost, and statistical assumptions are not supplied by the skill; references remain open. Since 2026-11-08 the role carries `cro`, which proposes tests without promising uplift ([below](#2026-11-08-engineering-and-marketing-skills)). |
| pr | [public-relations](https://github.com/coreyhaines31/marketingskills/blob/5b2c0007766c6a1cf1d53fd8fc73e979e0821022/skills/public-relations/SKILL.md) | No — Outreach requires explicit authorization; media and platform references remain open. |
| zh-editor | None | No — The public Chinese humanizer skills reviewed on 2026-10-06 edit sentences rather than the reader, point, and structure of a whole article; the procedure is in the persona text. |
| product-manager | [write-spec](https://github.com/anthropics/knowledge-work-plugins/blob/da38ec1ee89d41e5380e652a97382695003396e7/product-management/skills/write-spec/SKILL.md) | Yes |
| sprint-prioritizer | [sprint-planning](https://github.com/anthropics/knowledge-work-plugins/blob/da38ec1ee89d41e5380e652a97382695003396e7/product-management/skills/sprint-planning/SKILL.md) | No — Capacity must come from actual Board and team data; connector assumptions remain open. |
| feedback-synthesizer | [synthesize-research](https://github.com/anthropics/knowledge-work-plugins/blob/da38ec1ee89d41e5380e652a97382695003396e7/product-management/skills/synthesize-research/SKILL.md) | No — Must preserve sample size and contrary evidence; connector assumptions remain open. |
| trend-researcher | [competitive-brief](https://github.com/anthropics/knowledge-work-plugins/blob/da38ec1ee89d41e5380e652a97382695003396e7/product-management/skills/competitive-brief/SKILL.md) | No — No public source found here covers the complete dated, independent cross-market trend workflow; zero preview. |
| ux-researcher | [ux-research](https://github.com/rampstackco/claude-skills/blob/3d4510a94a76ead80122c691b5c480f92f3fbe40/skills/ux-research/SKILL.md) | Yes |
| test-automation | [webapp-testing](https://github.com/github/awesome-copilot/blob/6efe0d035a6415137153bb9b3959589191b7afbe/skills/webapp-testing/SKILL.md) | No — Bundled helper code and Cloud relay coverage are not cleared for preview. |
| accessibility | [accessibility-audit](https://github.com/rampstackco/claude-skills/blob/3d4510a94a76ead80122c691b5c480f92f3fbe40/skills/accessibility-audit/SKILL.md) | Yes. Also, since [2026-11-08](#2026-11-08-design-roles-gain-reviewed-upstream-skills): [better-accessibility](https://github.com/jakubkrehel/skills/blob/592aedc44d7d5b3e29740984252902f3e5402a1c/skills/better-accessibility/SKILL.md), yes. |
| performance | [performance-testing](https://github.com/petrkindlmann/qa-skills/blob/b3bb61bd268b147476252c6ed5a0440c87b97441/skills/performance-testing/SKILL.md) | No — Do not stress production; its k6 and Lighthouse examples need a local workload and reference review. |
| api-tester | [api-testing](https://github.com/petrkindlmann/qa-skills/blob/b3bb61bd268b147476252c6ed5a0440c87b97441/skills/api-testing/SKILL.md) | No — Examples use Playwright/JavaScript and need adaptation to Go tests and generated contracts. |
| evidence-collector | [testing](https://github.com/akovalion/paranoid-qa/blob/a244e2bb5b9496c1a34bf08e0fd2b7554e676b6e/skills/testing/SKILL.md) | No — The large QA workflow assumes external tooling and does not by itself create Clawdline's exact claim-evidence package. |
| sre | [monitoring-and-alerting](https://github.com/rampstackco/claude-skills/blob/3d4510a94a76ead80122c691b5c480f92f3fbe40/skills/monitoring-and-alerting/SKILL.md) | Yes |
| devops | [devops-rollout-plan](https://github.com/github/awesome-copilot/blob/6efe0d035a6415137153bb9b3959589191b7afbe/skills/devops-rollout-plan/SKILL.md) | Yes |
| incident-commander | [incident-response](https://github.com/rampstackco/claude-skills/blob/3d4510a94a76ead80122c691b5c480f92f3fbe40/skills/incident-response/SKILL.md) | Yes |
| finops | [cost-optimization](https://github.com/rampstackco/claude-skills/blob/3d4510a94a76ead80122c691b5c480f92f3fbe40/skills/cost-optimization/SKILL.md) | Yes |
| secrets | [secret-scanning](https://github.com/github/awesome-copilot/blob/6efe0d035a6415137153bb9b3959589191b7afbe/skills/secret-scanning/SKILL.md) | No — GitHub Advanced Security assumptions do not replace tools/check-private.sh or credential rotation. |
| ui-designer | [frontend-design](https://github.com/anthropics/skills/blob/8a1541c4a3ffa5a20a5a91de0dcf3f0bab1d1ef4/skills/frontend-design/SKILL.md) | Yes. Also, since [2026-11-08](#2026-11-08-design-roles-gain-reviewed-upstream-skills): [interface-design](https://github.com/Dammyjay93/interface-design/blob/2f9be3206855bcb2d1d0af262c8bae25cba6658d/.claude/skills/interface-design/SKILL.md), [refactoring-ui](https://github.com/wondelai/skills/blob/d8d5d75f83da9f16d8aad5bab5f5b341a4770a30/refactoring-ui/SKILL.md) and [better-typography](https://github.com/jakubkrehel/skills/blob/592aedc44d7d5b3e29740984252902f3e5402a1c/skills/better-typography/SKILL.md), all yes. |
| ux-architect | [UXCraft](https://github.com/Seance1723/UXCraft/blob/cd4136e744f831f530efdbba6f43ac06df6e10e2/SKILL.md) | No — Its extensive memory, templates, scripts, and design assumptions are not cleared for preview. Also, since [2026-11-08](#2026-11-08-design-roles-gain-reviewed-upstream-skills): [better-layout](https://github.com/jakubkrehel/skills/blob/592aedc44d7d5b3e29740984252902f3e5402a1c/skills/better-layout/SKILL.md), yes. |
| brand-guardian | [critique-brand-consistency](https://github.com/Owl-Listener/designer-skills/blob/9a6930cf84a822eb458624bd11c61aac5bbdf224/visual-critique/skills/critique-brand-consistency/SKILL.md) | No — Assumes three brand files that are not this project's canonical sources; visual assets still need checking. Also, since [2026-11-08](#2026-11-08-design-roles-gain-reviewed-upstream-skills): [extract-design-md](https://github.com/google-labs-code/stitch-skills/blob/0337446dadde6f8c94210444e2aa9d546126480f/plugins/stitch-design/skills/extract-design-md/SKILL.md), yes. |
| ui-finish-gate | [frontend-visual-qa](https://github.com/daymade/claude-code-skills/blob/793049513ac79dde7da535cd8315783ff4acf4c0/frontend-visual-qa/SKILL.md) | No — Many bundled references and browser assumptions remain unreviewed; it cannot replace the local gate. Also, since [2026-11-08](#2026-11-08-design-roles-gain-reviewed-upstream-skills): [better-interface](https://github.com/jakubkrehel/skills/blob/592aedc44d7d5b3e29740984252902f3e5402a1c/skills/better-interface/SKILL.md), [review-animations](https://github.com/emilkowalski/skills/blob/a81dbca07f2217b7103e510c0f13f8d5b017afc9/skills/review-animations/SKILL.md), [better-layout](https://github.com/jakubkrehel/skills/blob/592aedc44d7d5b3e29740984252902f3e5402a1c/skills/better-layout/SKILL.md) and [web-interface-guidelines](https://github.com/vercel-labs/web-interface-guidelines/blob/434b7f91364665f2f733b310ec54809bf8f37937/command.md), all yes. |
| image-prompt | [image-prompt](https://github.com/social-media-skills/skills/blob/6e30eeb2f6736bda8683b6bbaa674af3641d7945/skills/image-prompt/SKILL.md) | No — Later steps route to generation/publishing tools and references are unreviewed; no paid generation is authorized. |
| pricing | [pricing](https://github.com/coreyhaines31/marketingskills/blob/5b2c0007766c6a1cf1d53fd8fc73e979e0821022/skills/pricing/SKILL.md) | No — Real prices, costs, checkout policy, and bundled reference claims need independent evidence. |
| customer-success | [customer-success-manager](https://github.com/alirezarezvani/claude-skills/blob/19392f7a08264ed00486a251f5b2098321771f94/business-growth/skills/customer-success-manager/SKILL.md) | No — Uncalibrated fixed scoring and required customer data cannot safely represent this role; zero preview. |
| support | [ticket-triage](https://github.com/anthropics/knowledge-work-plugins/blob/da38ec1ee89d41e5380e652a97382695003396e7/customer-support/skills/ticket-triage/SKILL.md) | No — Must use current product facts and never send a response without authorization; connector assumptions remain open. |
| analytics | [metrics-review](https://github.com/anthropics/knowledge-work-plugins/blob/da38ec1ee89d41e5380e652a97382695003396e7/product-management/skills/metrics-review/SKILL.md) | No — Metric definitions and available data must be confirmed locally; connector assumptions remain open. |
| devrel | [developer-listening](https://github.com/jonathimer/devmarketing-skills/blob/500b44b53220292879223a807ce0d349aafe2537/skills/developer-listening/SKILL.md) | No — Source maturity is limited; public replies and publication require authorization. |
| privacy | [pia-generation](https://github.com/anthropics/claude-for-legal/blob/4a6c651889c97cc9140580363c73e0eb17379c2b/privacy-legal/skills/pia-generation/SKILL.md) | No — It lacks code-level data-flow tracing and jurisdiction-specific legal review; zero preview. |
| refactor-engineer | None | No — Written as an original Clawdline persona for focused refactoring cards; its procedure is in the persona text. |
| architecture-auditor | None | No — Written as an original Clawdline read-only architecture and coupling audit persona; its procedure is in the persona text. |

## How the review was bounded

The earlier two research rounds supplied candidate leads. The more specific second-round finding takes precedence for the 14 personas it revisited. Every retained candidate here has a full upstream commit, a pinned original SKILL.md, its SHA-256, and a pinned applicable license file with its SHA-256. All 42 entries and 18 license sources were fetched and screened without installing or executing their content. Repository popularity was not a decision criterion.

This table and the next paragraph describe the first two rounds. The 2026-10-02 round added 12 more preview-ready candidates, listed in [its own section](#2026-10-02-four-public-skill-collections), so the ledger held 23 after that round. The 2026-11-08 rounds brought it to 52; the self-test below counts all of them.

For the first two rounds' 11 manual-preview candidates, the audit followed local Markdown links and bundled reference paths recursively from the pinned entry. Every visited file is listed with a pinned URL, digest, and read-only review outcome. External links, live services, sample commands, and scripts are excluded from the preview. A preview candidate whose referenced file is omitted fails the upstream closure check. The other 31 candidates retain a bounded fit finding and an open reference audit; their preview decision is blocked with a reason. A bounded fit is not a claim that the skill can take over the whole persona. In particular, the trend, customer-success, and privacy candidates leave core role duties uncovered.

Run the local check from the repository root:

```text
python3 tools/check-persona-skill-decisions.py --self-test
46/46 personas; 82 pinned candidates; 52 manual previews; 1 original skills; 0 upstream file reads; valid
```

The self-test changes the ID order, removes and duplicates an ID, floats a source URL, mismatches license evidence, falsely marks an open audit as preview-ready, drops the original skill from the ledger, and points it at a file that does not exist. Since 2026-11-08 it also drops a shared skill's review from one of its roles, blocks a role's second skill, and gives one role five defaults, a repeated default, an empty list, or a skill its ledger entry never reviewed. To recheck the pinned public files and recursive bundle closure, run `python3 tools/check-persona-skill-decisions.py --self-test --verify-upstream`. On 2026-09-29 this read 74 unique upstream files and passed; on 2026-10-02, with the third round, it read 102; on 2026-11-08, with the fourth, 108, and with both of that day's upstream rounds, 184. The online self-test also drops a real reference from three closed audits (a sibling path, a path two directories up, and a plugin-root path) and requires each to be rejected. The check also requires every skill in the built-in catalog to be a reviewed candidate of each role that carries it, which the ledger had not satisfied for `code-reviewer` until that round, and it ignores links inside fenced examples, which name no file. The online check uses public GitHub file URLs; it does not call a usage-priced API or execute third-party code. The design roles' round added a fifth default on a role already at four, a shared design skill reviewed for only one of its roles, a command entry without its kind, an unknown entry kind and an unknown research round.

This ledger records research and review readiness only. The bundled adaptations (11 from 2026-09-29, `code-reviewer`'s, 11 from 2026-10-02, and the pairs approved on 2026-11-08; 45 of the catalog's 46 built-in skills, the other being original) were each adopted after the person's explicit request; future additions still require checking the candidate against the current persona manual, project rules, actual task, required tools, and measured results. An available skill is not evidence that a Session used it: use requires a receipt tied to that Session and skill.

## 2026-10-02: four public skill collections

The person asked which skills in four public sources could serve the built-in roles. Every source was read without installing or executing anything. A candidate was admitted only if it works in any repository without a network service, paid API, connector, MCP server, hook, script or package installation; has a license file at a pinned commit (MIT or Apache-2.0); and fits a bounded task of one role without inventing data or publishing without authorization. The ledger's third research round records the eleven adopted candidates with pinned digests and closed reference audits, plus the `code-reviewer` source adopted on 2026-09-29, which it had omitted.

| Role | Bundled skill | Source | Why it fits |
| --- | --- | --- | --- |
| content-writer | humanize-prose | [blader/humanizer](https://github.com/blader/humanizer/blob/225a6f39ac85f76ee48dbad772ea4abe4ed6c9d8/SKILL.md) | Removes machine-writing tells without adding facts. English word lists and dash and quote rules were dropped so other languages keep their own punctuation; the pattern list, which draws on a CC BY-SA Wikipedia page, is restated in our own words with credit. |
| minimal-change | smallest-sufficient-change | [DietrichGebert/ponytail](https://github.com/DietrichGebert/ponytail/blob/e3ba2aa6f1e6f0bc4d69eb09c9f0d0a93af56156/skills/ponytail/SKILL.md) | The reuse-first ladder and root-cause rule enforce the smallest sufficient change, the gap that kept the earlier debugging candidate out. Hooks, MCP server, statusline, intensity levels, branded comments and benchmark claims were not adopted. |
| reality-checker | verification-before-completion | [obra/superpowers](https://github.com/obra/superpowers/blob/8ca22dba9a94f28898bbce59f2537ff4d87c747d/skills/verification-before-completion/SKILL.md) | No completion claim without fresh evidence; delegated work is judged by its diff. |
| evidence-collector | map-versus-territory | [tjboudreaux/cc-thinking-skills](https://github.com/tjboudreaux/cc-thinking-skills/blob/7b8fece345dfaa11773be7152ccd194589cb5437/skills/thinking-map-territory/SKILL.md) | Claim, source and freshness, observation, delta: the record this role produces. |
| security | exploit-path-review | [tjboudreaux/cc-thinking-skills](https://github.com/tjboudreaux/cc-thinking-skills/blob/7b8fece345dfaa11773be7152ccd194589cb5437/skills/thinking-red-team/SKILL.md) | Authorization first; a finding needs a complete exploit path and a re-test; zero findings is valid. |
| test-automation | tests-that-catch-breaks | [obra/superpowers](https://github.com/obra/superpowers/blob/8ca22dba9a94f28898bbce59f2537ff4d87c747d/skills/test-driven-development/SKILL.md) | Tests that name the break they catch and are seen failing. The rule to delete code written before its test was replaced by a temporary revert, since this role often covers existing code. |
| support | bug-report-from-user | [rockscy/solo-skills](https://github.com/rockscy/solo-skills/blob/80ec4cfc2ff8aee78243538a2aef999e16509bc3/skills/bug-from-user/SKILL.md) | Trigger, expected, actual, surface, with questions instead of guesses; a draft that sends nothing. |
| feedback-synthesizer | research-synthesis | [rampstackco/claude-skills](https://github.com/rampstackco/claude-skills/blob/3d4510a94a76ead80122c691b5c480f92f3fbe40/skills/discovery-research-synthesis/SKILL.md) | Tag, cluster, name, implication, decision; thin patterns stay tentative. Contacting participants became a proposal. |
| sprint-prioritizer | opportunity-cost | [tjboudreaux/cc-thinking-skills](https://github.com/tjboudreaux/cc-thinking-skills/blob/7b8fece345dfaa11773be7152ccd194589cb5437/skills/thinking-opportunity-cost/SKILL.md) | Every commitment against its best alternative, including doing nothing; skipped for mandatory work. |
| performance | binding-constraint | [tjboudreaux/cc-thinking-skills](https://github.com/tjboudreaux/cc-thinking-skills/blob/7b8fece345dfaa11773be7152ccd194589cb5437/skills/thinking-theory-of-constraints/SKILL.md) | Baseline, one binding constraint, exploit before elevating, remeasure. |
| architect | decision-record | [affaan-m/ECC](https://github.com/affaan-m/ECC/blob/c05b2d6614f62f6db0047669aa4eefb223d478f9/skills/architecture-decision-records/SKILL.md) | Context, alternatives with why-not, consequences; follows the project's existing record and writes only with authorization. |

License notices for these sources are in [`licenses/`](licenses/).

**Deferred**, until [2026-11-08](#2026-11-08-several-skills-per-role), when both were adopted: `ponytail-review` (over-engineering lens for `code-reviewer`) and humanizer for technical-writer, pr, email and devrel needed more than one skill per role. `experimentation-analytics` (rampstackco) covers only A/B result reading and carries unsourced numbers. `security-baseline` and `roadmap-planning` (rampstackco) were weaker fits than the adopted security and prioritization candidates. License notices for the twelve earlier skills, and shipping all notices inside the app, are a separate follow-up.

**Rejected, by reason.**

- *No license file at the pinned commit* (a README or frontmatter claim is not a license grant): ComposioHQ/awesome-claude-skills' own skills, including content-research-writer, meeting-insights-analyzer and changelog-generator; coffeefuelbump CSV Data Summarizer; multica-ai karpathy-guidelines, whose "surgical changes" section would otherwise suit minimal-change.
- *Not permissive*: Anthropic document-skills (all rights reserved); NeoLabHQ context-engineering-kit (GPL-3.0); trailofbits/skills (CC-BY-SA-4.0).
- *Needs a service, connector or installation*: all five Data & Analysis entries in the Composio list (CSV summarizer, Gemini deep-research, a Postgres connection, Firecrawl or Context7 research, and the connector-based app automations); rampstackco SEO audits (Ahrefs MCP); pypict (pip and a helper script); playwright, webapp-testing and similar browser tools; semgrep- and gitleaks-based security reviewers.
- *Publishes or acts without authorization*: EveryInc ce-debug, which commits, pushes and opens a pull request on its own (its minimal-fix excerpt was noted but not needed after ponytail).
- *Too narrow or too framework-bound*: undeadlist api-tester and perf-auditor (fixed Next.js paths and ports), ECC verification-loop (fixed npm, pyright and coverage), EveryInc performance-oracle (fixed thresholds), mhattingpete test-fixing (fixed `make test`).

No candidate passed for api-tester, privacy, seo, trend-researcher, secrets, analytics or the marketing roles; they kept zero skills until seo, ai-search and growth gained theirs [on 2026-11-08](#2026-11-08-engineering-and-marketing-skills), the day email and pr gained [humanize-prose](#2026-11-08-several-skills-per-role).

**How the skills reach a role.** A launch prompt lists each enabled skill with its name, purpose and its own quoted "Use this skill ..." sentence, and asks the role to compare the task with them before starting. Before this change the prompt repeated the skill's ID where its description belonged; on the maintainer's machine 33 of 72 role launches had carried a skill and none had recorded a skill receipt.

**2026-10-02: only the skills that can apply.** The launch prompt is read on every call of the Session, so it lists only the enabled skills that can apply to the task. A dispatched child's declared writes are compared with the kind of code a skill is about, where its own "use this skill when" names one: `golang-concurrency` (Go files) and `frontend-component-build` and `frontend-design` (web files). When every declared write is another kind of file, that skill is left out of the prompt but still written to the launch and kept in the snapshot. Unknown writes list everything. With nothing to list, the section is one line. Source and digest moved out of each entry into `snapshot.json`, and the usage paragraph was shortened and is said only above a non-empty list. The bytes before and after are in [Session personas](personas.md#carried-once-per-launch).

## Original skills

A skill written for Clawdline has no upstream file, commit or digest to pin, and inventing a URL
would make the ledger claim a review that never happened. It is recorded instead as its role's
conclusion `original_skill`, with no candidates and an `original_skill` object: the skill `name`,
the `path` of its bundled text, `written_on`, `license` (the repository's own, MIT) and `why` no
upstream text was used. In [`builtin_skills.go`](../internal/domain/squad/builtin_skills.go) its
source is `persona.Original`. The check requires the two to match in both directions: every
`persona.Original` row has a ledger entry naming the same skill, and every ledger entry has its
text at `internal/domain/squad/builtin_skills/<name>.md`. `--verify-upstream` reads nothing for it.

| Persona | Skill | Purpose |
| --- | --- | --- |
| zero-review-lead | zero-based-review (Zero-Based Review) | Re-justify an existing design from zero with role reviewers. The persona is original too (`source: original`, [Session personas](personas.md)). Written 2026-10-02; no research round was run for it. |

## 2026-11-08: several skills per role

The person decided on 2026-11-08 that a role may have several skills. The catalog now holds each
built-in skill once, by its skill ID, and one table, `builtinRoleSkills` in
[`builtin_skills.go`](../internal/domain/squad/builtin_skills.go), lists each role's default
skills in order. That table is the one place a (role, skill) pair is registered. A role carries at
most four (`squad.MaxBuiltinRoleSkills`, registered as `squad.builtin_role_skills`); a longer,
repeated or unknown entry stops the catalog from building. A skill shared by several roles keeps
the ID, version, digest, text and icon it already had, so a Project setting or Session snapshot
that pinned it still resolves. A role's definition lists all its defaults, so a role that gained
one has a new definition version; its released versions, with the shorter lists, are
reconstructed from the current body and still resolve (`squad.EarlierBuiltinDefinitions`). A new
default goes at the end of its role's list for that reason.

The check now reads the table: each (role, skill) pair needs the skill's pinned source as a
reviewed, preview-eligible candidate *of that role*, so a skill reused by another role is reviewed
for that role's task and limits, recorded as a fourth research round. Every built-in skill must be
carried by at least one role.

| Role | Default skills, in order | Change |
| --- | --- | --- |
| technical-writer | documentation-writer, humanize-prose | humanize-prose added as a final pass after structure and facts are settled |
| pr | humanize-prose | first skill; claims, outlets and outreach stay outside it |
| email | humanize-prose | first skill; sending, consent and list handling stay outside it |
| devrel | humanize-prose | first skill; code samples and publication stay outside it |
| code-reviewer | two-axis-code-review, ponytail-review | over-engineering lens added beside the two-axis review |
| minimal-change | smallest-sufficient-change, systematic-debugging | root-cause debugging added after the smallest-change rules |
| content-writer | humanize-prose | unchanged; the skill keeps its content-writer icon |

`humanize-prose` reuses the text bundled on 2026-10-02 unchanged: the same pinned
[blader/humanizer](https://github.com/blader/humanizer/blob/225a6f39ac85f76ee48dbad772ea4abe4ed6c9d8/SKILL.md)
entry and its closed audit, recorded again under each new role with that role's fit and limits.

Two audits were run as in the earlier rounds: pinned commit, entry SHA-256, licence file SHA-256,
and every local reference followed recursively, then checked online with `--verify-upstream`.

- [`ponytail-review`](https://github.com/DietrichGebert/ponytail/blob/e3ba2aa6f1e6f0bc4d69eb09c9f0d0a93af56156/skills/ponytail-review/SKILL.md)
  was not in the ledger. Its entry has no local references. The adaptation keeps the five tags,
  one line per finding and the line count, and the rule never to mark validation, data-loss
  handling, security, accessibility or a minimal test for deletion; the slash command and mode
  switch were dropped. The licence is the one already bundled for `smallest-sufficient-change`
  ([notice](licenses/dietrichgebert-ponytail-MIT.txt)).
- [`systematic-debugging`](https://github.com/obra/superpowers/blob/8ca22dba9a94f28898bbce59f2537ff4d87c747d/skills/systematic-debugging/SKILL.md)
  was a round-1 candidate with an open audit. Its entry names three sibling notes in code spans
  (`root-cause-tracing.md`, `defense-in-depth.md`, `condition-based-waiting.md`), which name a
  TypeScript example and a bisection script; all six files are pinned in the ledger. The script
  runs `npm test` once per file and was not adopted, nor was the example. The adaptation restates
  the four phases and the backward root-cause trace. Its earlier limit, that it does not enforce
  the smallest-change boundary, is met by carrying it after `smallest-sufficient-change`. The
  licence notice was already bundled ([notice](licenses/obra-superpowers-MIT.txt)).

The reference audit used to follow only Markdown links and `references/`, `assets/` and `scripts/`
paths, so it read `systematic-debugging` as having no references. `--verify-upstream` now also
follows a bare file name in a code span when that file exists beside the entry at the pinned
commit; a name that does not exist there, such as the `template.md` the ADR skill tells a reader
to create, is not a reference. All earlier closed audits still pass. The check's comparison with
[Session personas](personas.md) now requires every persona once rather than in `persona.Order`,
since that page groups `zh-editor` with the Custom team.

**Several skills do not make a role read them all.** A controlled experiment on 2026-11-08 gave
`ui-designer` four enabled skills and ran 8 tasks twice each. Of the 16 task-skill pairs a task
required, the role opened 15; of the 40 it did not need, it skipped 39. The limits are real: one
role, 16 runs, and no control group without skills, so it says the listing is selective, not that
the skills improve the output. Use still requires a Session receipt.

## 2026-11-08: engineering and marketing skills

The person approved ten more role and skill pairs on 2026-11-08. Each was read at a pinned commit
with `gh api … -H 'Accept: application/vnd.github.raw'`, never installed or run, and recorded as the
ledger's fifth research round: entry and licence SHA-256, every local reference followed
recursively, fit and limits for the role that carries it. All ten passed the 2026-10-02 admission
rules after the parts named below were dropped; none was rejected. Existing defaults stay first.

| Role | Default skills, in order | Added skill and pinned source |
| --- | --- | --- |
| architect | decision-record, improve-codebase-architecture, domain-modeling | [improve-codebase-architecture](https://github.com/mattpocock/skills/blob/a496f5513d4a4cf889bc48e189e579f4b0bdf6aa/skills/engineering/improve-codebase-architecture/SKILL.md), [domain-modeling](https://github.com/mattpocock/skills/blob/a496f5513d4a4cf889bc48e189e579f4b0bdf6aa/skills/engineering/domain-modeling/SKILL.md) |
| backend | golang-concurrency, api-and-interface-design | [api-and-interface-design](https://github.com/addyosmani/agent-skills/blob/8bfcc1f9916f2eea55494d8c1fa7f4bde867dd9e/skills/api-and-interface-design/SKILL.md) |
| performance | binding-constraint, performance-optimization | [performance-optimization](https://github.com/addyosmani/agent-skills/blob/8bfcc1f9916f2eea55494d8c1fa7f4bde867dd9e/skills/performance-optimization/SKILL.md) |
| security | exploit-path-review, security-review | [security-review](https://github.com/affaan-m/ECC/blob/b38be6a7f6350964d59328b52f0624e1d1d552d1/skills/security-review/SKILL.md) |
| content-writer | humanize-prose, copywriting | [copywriting](https://github.com/coreyhaines31/marketingskills/blob/88c79f6528a9347420e57ceb1fff9a60de651768/skills/copywriting/SKILL.md) |
| growth | cro | [cro](https://github.com/coreyhaines31/marketingskills/blob/88c79f6528a9347420e57ceb1fff9a60de651768/skills/cro/SKILL.md) |
| seo | seo-schema, seo-hreflang | [seo-schema](https://github.com/AgriciDaniel/claude-seo/blob/6be93f45064ffbadced572b5d5c95f55fd263af0/skills/seo-schema/SKILL.md), [seo-hreflang](https://github.com/AgriciDaniel/claude-seo/blob/6be93f45064ffbadced572b5d5c95f55fd263af0/skills/seo-hreflang/SKILL.md) |
| ai-search | seo-schema | the same `seo-schema`, registered once |
| sprint-prioritizer | opportunity-cost, prioritize-features | [prioritize-features](https://github.com/phuryn/pm-skills/blob/2a12295a7717569baa7be181b4cfebe3ca38a6bb/pm-product-discovery/skills/prioritize-features/SKILL.md) |

What each adaptation dropped, in our own words where the source was long:

- `improve-codebase-architecture`: the HTML report built with Tailwind and Mermaid from CDNs and
  opened in a browser, the interactive "grilling" skill and the parallel sub-agent design pass. The
  `codebase-design` vocabulary it calls by name was read and restated. Proposals only, no edits.
- `domain-modeling`: creating `GLOSSARY.md` and `docs/adr/` in fixed places; it follows the
  project's existing location and writes only within the task's writes.
- `api-and-interface-design`: fixed naming conventions and the TypeScript/REST samples; the project's
  own conventions and generated contracts win. The idempotency rules were kept.
- `performance-optimization`: `npx bundlesize`, `npx --package=@lhci/cli lhci autorun`,
  `npx lighthouse`, the bundle analyzers, the DevTools MCP mention and fixed size and latency
  budgets. The measure, one-change, keep-or-revert and attempt-log method was kept; tools are
  whatever the project already has.
- `security-review`: `npm audit fix`, `npm update` and the `npm ci`/`npm install` sample, and the
  Next.js, Supabase and Solana specifics, made stack-neutral. It is listed after
  `exploit-path-review`, so a checklist gap without an exploit path is a hardening suggestion. The
  licence at this commit matches the bundled [notice](licenses/affaan-m-ecc-MIT.txt).
- `copywriting`: unsourced conversion figures (+81% conversions and similar, a 3x headline result),
  English word lists and dash rules, and the product-marketing file names. The diagnosis, line gate
  and supportable-claims rule were kept, with the source's credit to Profound's MIT skill.
- `cro`: field-count drop-off percentages, enrichment vendors and a link to a floating `main`
  branch. It separates changes from test hypotheses and promises no uplift.
- `seo-schema`: the bundled `parse_html.py` script, the dated lists of types retired or added
  between 2023 and 2026, and the templates file. Which types earn a search feature must be checked,
  dated, against current documentation, or labelled unverified, and the skill makes no ranking or
  AI-citation claim, the two concerns recorded for `seo` and `ai-search`.
- `seo-hreflang`: plugin script calls, the dated region-specific search units, cultural profile
  tables, culture and parity scores, fixed word-count ratios and freshness day thresholds, and the
  dated policy assertions. The hreflang checks and parity checks were kept.
- `prioritize-features`: the fixed top five, `$ARGUMENTS`, and further-reading links to articles and
  a course.

Licence notices were bundled for the four new sources
([addyosmani](licenses/addyosmani-agent-skills-MIT.txt),
[coreyhaines31](licenses/coreyhaines31-marketingskills-MIT.txt),
[AgriciDaniel](licenses/agricidaniel-claude-seo-MIT.txt), [phuryn](licenses/phuryn-pm-skills-MIT.txt));
Matt Pocock's and ECC's were already present and match these commits byte for byte. The seo
skills' per-directory `LICENSE.txt` files only point at the root MIT licence.

**The reference audit now follows paths in code spans.** `performance-optimization` names its
checklist as `../../references/performance-checklist.md`, and the shared schema list names its
deprecated-types note as `${CLAUDE_PLUGIN_ROOT}/skills/seo-schema/references/…`. `--verify-upstream`
used to follow only Markdown links, a bare sibling name, and `references/`, `assets/` and `scripts/`
paths. It now follows any relative path or plugin-root path in a code span when that file exists
at the pinned commit, so a name of a file to create, or of another skill's file, is still not a
reference. Run over every earlier closed audit, the wider rule found one omission: write-spec's
`CONNECTORS.md` names the plugin's `.mcp.json`, a list of hosted MCP endpoints. It was read and
added to that audit; the bundled write-spec text uses no connector and is unchanged.

Released definitions keep resolving. The nine roles' versions before this change are pinned as
literals from `16cfd8960` in `role_skills_test.go`, including growth, seo and ai-search, which
carried no skill and resolve as the no-skill version. Each launch prompt quotes the skill's own
"Use this skill when …" sentence, and a test now keeps that sentence within the 240 characters the
prompt keeps, for every built-in skill.

## 2026-11-08: design roles gain reviewed upstream skills

The person approved these role and skill pairs on 2026-11-08. The ledger records them as a fifth
research round: each pair is a candidate of its own role, with the pinned commit, entry SHA-256,
licence file SHA-256 and a closed audit of every local reference, followed recursively. Nothing
upstream was installed or run. The bundled texts are written from the pinned sources; the shorter
texts used in the 2026-11-08 experiment were not reused. Existing defaults stay first.

| Role | Default skills, in order |
| --- | --- |
| ui-designer | frontend-design, interface-design, visual-hierarchy-audit, better-typography |
| ui-finish-gate | better-interface, motion-review, better-layout, web-interface-review |
| ux-architect | better-layout |
| frontend | frontend-component-build, better-accessibility, mobile-native |
| accessibility | accessibility-audit, better-accessibility |
| brand-guardian | extract-design-md |

`better-layout` and `better-accessibility` are registered once and carried by two roles each; they
carry the ui-finish-gate and accessibility icons. Every new skill except `extract-design-md` is
about web files, so a child whose declared writes are all other kinds of file is not shown it.

| Skill | Source at pinned commit | Files audited | Dropped from the adaptation |
| --- | --- | --- | --- |
| interface-design | [Dammyjay93/interface-design](https://github.com/Dammyjay93/interface-design/blob/2f9be3206855bcb2d1d0af262c8bae25cba6658d/.claude/skills/interface-design/SKILL.md) (MIT) | entry only | slash commands, the render-tool and image-generation passes, the offer to save `.interface-design/system.md`, and advice to add headless libraries (a new dependency now needs the task's authorisation) |
| visual-hierarchy-audit | [wondelai/skills `refactoring-ui`](https://github.com/wondelai/skills/blob/d8d5d75f83da9f16d8aad5bab5f5b341a4770a30/refactoring-ui/SKILL.md) (MIT) | entry and 5 references | further reading with two Amazon affiliate links, the author biography, Tailwind class lists |
| better-typography | [jakubkrehel/skills](https://github.com/jakubkrehel/skills/blob/592aedc44d7d5b3e29740984252902f3e5402a1c/skills/better-typography/SKILL.md) (MIT) | entry and 6 references | Tailwind mappings; English-only quote rules became "each language's own punctuation" |
| better-interface | [jakubkrehel/skills](https://github.com/jakubkrehel/skills/blob/592aedc44d7d5b3e29740984252902f3e5402a1c/skills/better-interface/SKILL.md) (MIT) | entry and `review-format.md` | routing to six sibling skills, four of them not bundled, and to a user-invoked change review; the role's other skills and the project's rules take their place, and a domain without a source is `Not reviewed` |
| motion-review | [emilkowalski/skills `review-animations`](https://github.com/emilkowalski/skills/blob/a81dbca07f2217b7103e510c0f13f8d5b017afc9/skills/review-animations/SKILL.md) (MIT) | entry and `STANDARDS.md` | the fixed "Initial Response" greeting, `disable-model-invocation`, two external easing-site links, library-specific code samples |
| better-layout | [jakubkrehel/skills](https://github.com/jakubkrehel/skills/blob/592aedc44d7d5b3e29740984252902f3e5402a1c/skills/better-layout/SKILL.md) (MIT) | entry and 2 references | code recipes; the rules they illustrate are kept |
| web-interface-review | [vercel-labs/web-interface-guidelines `command.md`](https://github.com/vercel-labs/web-interface-guidelines/blob/434b7f91364665f2f733b310ec54809bf8f37937/command.md) (MIT) | entry only | Title Case, curly quotes and `&` copy rules; React, Next.js and Tailwind items are marked conditional; `install.sh` was not read as a reference or run |
| better-accessibility | [jakubkrehel/skills](https://github.com/jakubkrehel/skills/blob/592aedc44d7d5b3e29740984252902f3e5402a1c/skills/better-accessibility/SKILL.md) (MIT) | entry and 6 references | code recipes; an automated audit is a source of candidates only |
| mobile-native | [emilkowalski/skills](https://github.com/emilkowalski/skills/blob/a81dbca07f2217b7103e510c0f13f8d5b017afc9/skills/mobile-native/SKILL.md) (MIT) | entry only | the fixed "Initial Response" greeting; serving a development server on the network now needs the task's authorisation |
| extract-design-md | [google-labs-code/stitch-skills](https://github.com/google-labs-code/stitch-skills/blob/0337446dadde6f8c94210444e2aa9d546126480f/plugins/stitch-design/skills/extract-design-md/SKILL.md) (Apache-2.0) | entry, 5 framework references and the example DESIGN.md | Phase 4's hand-off to a Stitch MCP and API skill, the Stitch generation-notes section, the `.stitch/` location and the allowed-tools list; the document ends at DESIGN.md written from the project's own source, only where the task declares it |

`web-interface-review` is the first entry that is a command file rather than a `SKILL.md`; the
ledger marks it `entry_kind: command`, and the check accepts a non-`SKILL.md` entry only with that
mark. It was adopted because ui-finish-gate stays at four defaults. The Apache-2.0 source has no
NOTICE file; its adaptation states that it was changed. Licence notices for the six new sources
are in [`licenses/`](licenses/).

**Not adopted.** None of the candidates failed admission. The earlier blocked candidates for
ux-architect (UXCraft), brand-guardian (critique-brand-consistency) and ui-finish-gate
(frontend-visual-qa) stay blocked for the reasons in the decision table. The released one-skill
and zero-skill definitions of these six roles still resolve; tests pin their versions from
`16cfd8960`.

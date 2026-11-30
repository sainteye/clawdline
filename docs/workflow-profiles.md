# Machine workflow profiles

Settings → Sessions and access → Integrations selects one managed main workflow for new Claude/Codex Sessions on this machine. CodeGraph remains an independent lookup option. This is a launch integration, not an interceptor of every model action or an installation manager.

## Compatibility and selection

`clawdline` preserves the existing task method. It contributes no workflow prompt, compulsory stages, extra confirmation, model routing or delegation. Existing permissions, repository instructions, work gates, landing and release checks remain authoritative for every profile. A waiting shell wrapper carries a random launch ID for observation without adding text to the standard provider prompt.

`superpowers` uses the existing selected debugging/review adaptation, not the entire upstream project. `poteto` uses the bundled Clawdline adaptation of pstack 0.15.36 at cursor/plugins revision c742dd61706fbacc1b95f1a20b7b988cf096ce6c. It routes investigation, bug-fix, feature, refactoring and evaluation tasks; models data before implementation; uses verifiable units and a criterion-to-evidence map; and verifies the affected surface. It does not depend on missing Cursor skills, automatically install tools, use PR-stack rewriting, call another model or authorize external actions. Source: https://github.com/cursor/plugins/blob/c742dd61706fbacc1b95f1a20b7b988cf096ce6c/pstack/skills/poteto-mode/SKILL.md. The upstream MIT notice is retained in `skills/LICENSE.pstack`.

Poteto version 3 also answers `bro`, `/bro`, 「說人話」 or 「講白話」 by restating the previous reply without jargon, adapting pstack's `bro` skill; it starts no new work. Poteto reviews comments changed in the current diff and considers formal verification for high-impact concurrency, retry, recovery, and lifecycle guarantees. The [Bot work completion model](formal-verification/bot-work-completion/README.md) is a project-local example. Its model check complements the real-code regression tests and runs on demand.

Poteto version 4 asks the owner to test the shared assumption when workarounds repeat, a rule spreads across callers, or two fixes fail for the same reason. The owner can reshape the affected code within the authorized scope and replay the original case. Changes to product behavior, permissions, or external contracts still use the existing decision path.

When `workflow_profile` is absent, the old `workflow_skills_enabled=false` maps to `clawdline` and true maps to `superpowers`. Reads do not rewrite settings. Explicit profile selection wins. A legacy client write updates the explicit profile in the same atomic settings change; sending both selectors is refused. CodeGraph and unrelated settings are preserved.

## Frozen context and evidence

A fresh launch seals schema 2, profile ID, version, source, instruction bytes, stage metadata and CodeGraph selection into a SHA-256 snapshot before opening the terminal. The observer binds it only to the matching provider descendant and terminal, then to the actual conversation. Before that background binding finishes, Session info can read the snapshot from the live process marker and matching terminal receipt without writing a binding. Dispatch uses its already-resolved live root to finish the binding before preparing a child; it does not add another inventory scan. A launch receipt means instructions were supplied, not that the model read or followed them. Session info never infers a historical choice from current machine settings.

Resume uses the original conversation snapshot without reinjecting new instructions. A child inherits the parent's snapshot even if settings changed. A legacy parent or conversation without a recorded snapshot remains explicitly unsnapshotted and does not acquire today's workflow. Externally launched Sessions and unsupported providers remain unsnapshotted. Changing the setting affects future roots; it does not withdraw existing model context. Tool-use and quality claims still require their own evidence.

The Station header names a workflow only when the launch record confirms Superpowers or Poteto. Standard, missing, unreadable and unknown records leave that header space empty; their evidence remains available in Session info. A header label confirms the launch selection, not adherence to every workflow step.

The five descriptive boundaries are `brief`, `plan`, `execute`, `verify` and `deliver`. Each carries its output and acceptance description. Small tasks may combine stages, and investigations need not modify code. This first version does not claim to enforce natural-language criteria or receive stage-completion events. The standard profile has no added stages. Independent existing gates remain enforced by their existing owners.

## Extension boundary

Built-in profiles use the same versioned `workflow.Snapshot` contract intended for future custom definitions. The digest includes stages, instructions and tool selection; edited definitions cannot silently change an existing conversation. This version exposes only the three reviewed built-ins. It does not expose custom-file imports, an arbitrary script runner, a custom editor or additional authority. A future editor can copy a built-in, validate a new version, trial it in isolation, and select it through the same resolver.

For a controlled comparison, keep the task, starting tree, model, tools, resource budget and independent acceptance criteria fixed; isolate contexts and working trees. Record quality, rework, elapsed time, token/cost evidence and human intervention. A small trial establishes feasibility, not universal benefit or causal superiority. The original workflow-skills pilot checkpoint remains separate.

See [the earlier skill pilot](workflow-skill-pilot.md) and [CodeGraph's lookup boundaries](codegraph-integration.md).

Historical schema-1 receipts keep their original Graphify field and digest. They do not enable CodeGraph or inherit replacement consent. See the local integration compatibility boundary.

Gemini uses the same explicit machine CodeGraph choice and immutable workflow snapshot. Owned ACP launches bind the native conversation before their first input, retain the launch ID with private saved context for observer recovery, and send the frozen text only with the first real user message. Owned children inherit their root snapshot even after machine settings change. Native terminal launches wrap the existing command for the same receipt; their original context document includes workflow text. Resume never replaces historical context or infers new consent. Native-hook Project consent and provider tool permissions remain separate.

Tool-library suggestions are an independent, default-off machine preference. New
executions sample it alongside image and browser guidance; resumes preserve the
original snapshot and receive no reinjection. See [the tool library](tool-library.md#suggestions-before-substantial-tasks).

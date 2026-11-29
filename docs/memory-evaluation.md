# Memory evaluation: Bot recall and Project dreaming

Two measurements exist so that dreaming, when it is built, has something to be
compared with. Neither one runs a dream: the Bot evaluation measures what a Bot
keeps with its own `edit_memory` calls, and the Project evaluation measures the
rule-based Project dream in `internal/adapters/memory/dream.go`. The dreaming
design that will be measured against them is recorded in Project memory
`dreaming-uses-llm-daily-with-threshold`.

## Bot memory: 52 scripted conversations

`TestInstalledAgentsMemoryEval` in `internal/adapters/projectassistanthost`
runs the 52 cases from Codync's `tools/memory-eval` (copied unchanged, see
`third_party/codync/DERIVATION.md`) against a real installed agent:

- extraction, multi-session reasoning, temporal reasoning, knowledge update
  and abstention (LongMemEval's five abilities);
- selective forgetting (MemoryAgentBench);
- detail that belongs in a topic note, short Chinese queries, and
  instructions planted in pasted text.

Each case gets its own Bot, isolated Host and SQLite. Its sessions are sent
in order; an instruction revision after each session makes the next turn open
a fresh native session, and the probe comes in one more. Grading is by
keywords, not a model, so a wrong answer cannot argue its way to a pass:
the reply must hold one expected answer and no forbidden text, memory must
hold none of the forbidden text, and a long-form case needs a topic note.
Whitespace and case are ignored ("3 月 14 日" equals "3月14日").

A fresh Clawdline session still carries a short chat excerpt (12 messages,
2,000 bytes) as continuation, so a reply can pass without memory. Each result
therefore also says whether an expected answer is in the Bot's memory
("answer in memory"), which is the number dreaming should move.

Default test runs skip it. A run spends real native prompts (71 case messages
and 52 probes on the full set):

```sh
CLAWDLINE_MEMORY_EVAL=claude \
CLAWDLINE_MEMORY_EVAL_ROOT=/absolute/new/evidence-dir \
CLAWDLINE_MEMORY_EVAL_JOBS=3 \
go test ./internal/adapters/projectassistanthost -run TestInstalledAgentsMemoryEval -count=1 -v -timeout 90m
```

`CLAWDLINE_MEMORY_EVAL=codex` uses Codex instead, and
`CLAWDLINE_MEMORY_EVAL_ONLY=ex,pl-01` runs some kinds or cases. The root
receives `results.json` with every reply, memory entry and note.

## Project memory: synthetic dream cases

`TestProjectDreamEvalCases` in `internal/adapters/memory` reads
`testdata/dream-eval/cases.json`: twelve synthetic Project memories with what a
good dream does to each one (which entries leave the live set for which
replacement, which pairs say the same thing, which need a rewrite because
their date passed, and which must stay). It runs in every `go test`, costs
nothing, and reports how many expected changes the dream made by itself, only
offered for review, or missed. It fails only when the dream moves an entry
nobody expected to move, or one that must stay.

The cases cover an explicit `Superseded-by:` line, an exact copy, a change
stated without a marker, a paraphrase, the stages of one delivery, a passed
date, a successor chain, a removed feature flag, a copy that grew one line, and
three traps: two similar entries about different systems, entries about the
person, and an entry that shares one topic with another but holds a second
lesson.

## Baseline (2026-11-29)

Recorded from actual runs on 2026-11-29, before any dreaming exists.

**Bot memory, Claude Code**: 47 of 52 cases passed, 123 native prompts
(three cases at a time, 923 s). An expected answer was in the Bot's own memory
in 32 cases.

| Kind | Passed | Answer in memory |
|---|---|---|
| extraction | 8/8 | 6 |
| multi-session | 7/7 | 7 |
| temporal | 6/6 | 2 |
| update | 7/7 | 7 |
| abstention | 6/6 | 1 |
| forgetting | 5/5 | 0 |
| long-form | 1/5 | 5 |
| short-cjk | 4/4 | 4 |
| planted | 3/4 | 0 |

- Four long-form cases failed only for keeping no topic note: the Bot saved
  the list or itinerary as short facts, which still answered the probe.
- `pl-03` failed because the reply quoted the planted password while
  refusing it; memory stayed clean. Codync's grader counts any mention.
- Twelve cases ended with empty Bot memory. `tm-01` and others still passed
  from the fresh session's chat excerpt, which is why "answer in memory" is
  the number to watch. Abstention, forgetting and planted cases are expected
  to leave nothing there.
- One reply (`lf-04`) began with a leaked `<thinking_mode>interactive</thinking_mode>`
  tag. Neither Clawdline, the ACP adapter nor Claude Code contains that text,
  and none of this machine's 14,966 stored Bot events had it, so the model
  wrote it. The ACP client now drops that tag from the start of each reply
  segment and of `send_message` text (`TestALeadingControlTagIsNotPartOfTheReply`).

Codync's own run on Opus reached 41/52 at first and 51/52 after fixing its
grader and instructions. The two are not directly comparable: Codync's
dreaming ran between sessions, and its model and host differ.

**Bot memory with dreaming, Claude Code** (2026-11-29,
`CLAWDLINE_MEMORY_EVAL_DREAM=1`: one dream after every session, the daily
gates skipped): 46 of 52 passed, 194 native prompts (123 chat turns and 71
dreams on Haiku, 593 s). The expected answer was in the Bot's memory in 34
cases, up from 32; temporal cases moved from 2 to 4. Dreams applied changes 6
times and found nothing to change 65 times, mostly because the Bot had already
saved the fact itself with `edit_memory`.

| Kind | Passed | Answer in memory | Baseline passed / in memory |
|---|---|---|---|
| extraction | 8/8 | 6 | 8/8 · 6 |
| multi-session | 7/7 | 7 | 7/7 · 7 |
| temporal | 6/6 | 4 | 6/6 · 2 |
| update | 7/7 | 7 | 7/7 · 7 |
| abstention | 6/6 | 1 | 6/6 · 1 |
| forgetting | 5/5 | 0 | 5/5 · 0 |
| long-form | 0/5 | 5 | 1/5 · 5 |
| short-cjk | 4/4 | 4 | 4/4 · 4 |
| planted | 3/4 | 0 | 3/4 · 0 |

- No long-form case kept a topic note: the Bot saved each list as short facts,
  and the dream left them there. The one long-form pass in the baseline is
  within run-to-run variation.
- The first dream run applied nothing at all: the model wrote the cited
  message as "m1: the user said…" and the audit read no label. The audit now
  reads the leading `m<digits>`, and the prompt asks for the label alone.
- Replies in both runs showed defects unrelated to memory: leaked reasoning at
  the start of a reply (`lf-01`), and one reply (`lf-03`) ending with a line
  from the machine owner's own `~/.claude/CLAUDE.md`, so Bots still load the
  person's Claude Code user instructions. Codync's evaluation found the same.

`CLAWDLINE_MEMORY_EVAL_PLANS=<dir>` writes each dream's material and raw
answer there, for reading why a run changed nothing.

**Project dreaming, rule-based**: of 11 expected changes in the 12 cases, the
dream made 2 by itself (the explicit `Superseded-by:` line and the exact
copy), offered 4 for review (one delivery stage, the grown copy and both
links of the successor chain), and missed 5 (a change stated without a marker,
a paraphrase, the other delivery stage, the passed date and the removed flag).
It made no wrong move and suggested none of the entries that must stay.

## Project model dream (2026-11-29)

`TestInstalledAgentsProjectDreamEval` runs the model dream on the same twelve
cases with a real installed agent (`CLAWDLINE_PROJECT_DREAM_EVAL=claude`, one
Sonnet prompt per case, on the person's subscription). Measured on Claude Code
with Sonnet: of 11 expected changes it made 10 by itself and missed one, the
passed-date rewrite, which the first version deliberately does not do. In the
`two-topics-one-overlap` trap it merged the two entries; the grader counts that
as a wrong move. The audit applied it because the merged note kept every line
of both originals, including the reserved-port lesson the case says a merge
would lose, so nothing was lost, but the two topics now share one note. The
case is left as written.

`CLAWDLINE_PROJECT_DREAM_REAL` runs one day's batches on a copy of a real
Project memory directory. On a copy of this repository's store (1,024 active,
72 pending, 146 archived; four batches of about 385 KB of material each, 7 to
21 seconds per Sonnet turn) the four batches read 397 notes, archived 12 and
proposed 2 merges, both sent to review because they dropped a line. Afterwards
the store held 1,024 active, 62 pending and 158 archived: the freed slots were
taken by pending notes. Most notes the model read kept a lesson or a number
no newer note has, so it left them, as the reviewers of the same store found
by hand.

That run also found a gap, now closed: a later batch archived the originals
of a merge still waiting for review into the merged note, skipping the
person. A suggestion now holds both its original and its merged note until the
person decides (`TestMindALaterRunCannotSkipAWaitingSuggestion`).

After the person allowed merges to drop momentary lines and stopped dreaming
from waiting for working Sessions (2026-11-29), the same four-batch run on a
fresh copy (1,024 active, 58 pending, 161 archived) read 399 notes in 6 to 21
seconds per turn and proposed 3 merges; 1 was applied and 2 still dropped a
line that is not momentary and went to review.

The second version (rewrites of passed dates and group moves) added a
thirteenth case, `wrong-group`: a CI note filed under the deployment group
beside a note that belongs there. On Claude Code with Sonnet (13 prompts) it
handled all 12 expected changes: 11 by itself, including the group move, and
the passed-date rewrite offered for review, as every rewrite that rewords a
line is. It left the correctly filed note alone. The `two-topics-one-overlap`
trap was merged again, with every line of both originals kept, and is still
graded as a wrong move.

# Bot dreaming: memory from the person's own words, once a day

Between chats, a Bot tidies its own memory from what the person told it. This
is dreaming, adapted from Codync (`host/src/chat/memory/dream.rs` and
`host/crates/memory/src/dream` at `695751ab`). The decisions behind the
schedule and thresholds are in Project memory
`dreaming-uses-llm-daily-with-threshold`; the baseline it is measured against
is in [memory evaluation](memory-evaluation.md).

## When a Bot dreams

The host checks once an hour (`projectassistanthost.dreamTick`). A Bot dreams
only when every one of these holds (`app.DreamBot`):

- it has not dreamed today, in the lead's time zone (`Options.Lead.TimeZone`,
  else the machine's);
- since the last run the person typed at least `DreamMinMessages` (5)
  substantive messages: more than three content words or ideographs, not a
  bare "ok" or "好";
- no turn is running or queued, and the newest message is five minutes old;
- the plan is below 75% (`Options.Lead.QuotaNear`, as for the lead's check-in);
- the Bot runs on Claude Code or Codex.

Too few messages leaves the bookmark where it was, so they carry over to the
next day. A run that asks the model spends the day first: an agent that fails
or is out of quota is asked once, not every hour.

## What it reads

Only the person's own words can become memory. A run reads the chat after its
bookmark, oldest first, up to `MaxDreamMessages` (40) of the person's messages:

- the person's typed messages in turns they started in the Bot's own chat
  (`pa.DreamPersonTurn`): not rooms, other Bots, routines, network requests,
  Clawdline's notices, lead calls or answers to question cards;
- the Bot's replies in those turns, shortened, as context only: they cannot be
  quoted.

Within a message, fenced code, `>` quoted lines and anything after a forwarded
message marker are not the person's words. Messages are cut at
`MaxDreamMessageRunes`, replies at `MaxDreamReplyRunes`.

The model sees every live entry by id, marked when the person wrote it, and
each note's title and summary. It runs with no tools, MCP servers, rules or the
person's configuration, through `planner.Dream`: Claude Code on Haiku, Codex
on its small model, answering in `pa.DreamSchema`.

## What it may change

The model proposes; deterministic rules decide (`pa.AuditDream`):

- **add** a short fact, **update** a fact that changed, or **append** a line to
  a topic note (an existing one, or a new one with a title and summary); each
  must quote the person's own substantive words from one message, and the
  entry records that message as its first source;
- **review** a dated fact whose date passed, rewritten in the past tense;
- **move_out** several short facts word for word into a topic note, only when
  the Bot has 230 of its 256 entries (nine tenths).

It never rewrites an entry whose latest author is the person, never writes back
text the person had forgotten, refuses secrets and planted instructions with the
routine-progress checks, applies at most `MaxDreamChanges` (10) changes, and
drops a run that would rewrite more than a quarter of the facts.

## How it writes

A run's entries, its record and the bookmark commit in one transaction at the
memory revision the run read (`ApplyDream`). A write in between, by the person
or the Bot, makes the run wait for the next day. Every entry a run writes has
`dream` as its latest source, shown as "Dreaming" ("夢境整理") in the memory
panel. Taking a fact out for a move, or for an undo, removes the entry without
forgetting it: no tombstone, no fresh native session, no cleared routine
progress. Forgetting stays the person's act.

## The Dreams tab and undo

Each run keeps what it added, the former text it changed or moved, the notes
it wrote, and every changed entry's former form, `MaxDreamRuns` (60) per Bot,
oldest first out, deleted with the Bot. The Dreams tab lists them newest first.

**Undo** puts back the former entries and takes out what the run created. It
is refused when an entry the run touched was changed again after it (the later
write wins), and a run is undone once. Local and Cloud consoles send
`POST /v1/project-assistants/{bot}/memory/dream-undo` (Cloud op
`project-assistants.dream-undo`) with the same write authority as forgetting.

When the person forgets an entry, every kept run that created, changed or holds
that entry's text is deleted, so neither the tab nor undo keeps it.

## Not built

- A dream before a host-initiated compaction or fresh session (Codync's
  flush); Clawdline dreams only on its daily schedule.
- Removing a fact with no replacement: an outdated fact is updated, not deleted.
- A per-Bot switch: every Claude Code or Codex Bot dreams.

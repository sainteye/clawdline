# Project memory: one store a Project's Claude and Codex sessions both read and write

Status: **built, 2026-10-07; groups added 2026-10-07.** Decided as P1 (a) in `docs/shared-project-instructions.md` §5. A
lesson about a Project is recorded once, through `clawdline memory`, and every later Session on that
Project is given its index at launch, whichever assistant it runs.

## Store

- **Where.** `<state dir>/memory/<repo key>/`. The repo key is `orchestrator.RepoSlug` of the
  Project's canonical key (`memory.RepoKey`, held equal by a test): a linked worktree resolves to
  its main repository, so every child of a Project shares its memory. The key's shape
  (`^[a-z0-9-]{1,32}-[0-9a-f]{8}$`) is checked before it becomes a path.
- **Entries.** One Markdown file per entry, `<name>.md`, mode 0600:

  ```markdown
  ---
  name: kebab-case-name
  description: one line, used to decide relevance
  metadata:
    type: user | feedback | project | reference
    group: kebab-case-slug        # only for an entry filed in a group
    enforced_by: TestName         # optional: the check that enforces the entry
    needs_judgment: why           # optional, instead: why it cannot be checked mechanically
  ---

  The body.
  ```

  A name is lowercase letters, digits and single hyphens, at most 64 bytes (it is also the file
  name). The description is one line of at most 512 bytes; the body at most 64 KiB.
- **Classification (optional).** `enforced_by` names the deterministic check (a test, lint, guard
  or hook) that enforces the entry; `needs_judgment` says why it cannot be checked mechanically.
  Each is one line of at most 256 bytes, and an entry carrying both is refused with
  `memory_entry_invalid`. Neither is required, and absent means "not classified": every entry
  written before the field existed reads, lists and rewrites byte-identically. The direction is
  that a lesson that can be a check becomes one, and the prose entry names it; whether to require
  the field was deliberately left open (2026-11-29) so it does not become a new trap.
- **Groups.** An entry with no `group` is *resident*; the index lists it by name. An entry with a
  `group` is listed by `clawdline memory list --group <slug>`, and the index gives the whole group
  one line. A group's one-line "read this when …" description lives in `GROUPS.json` beside the
  entries (`{"groups": [{"slug", "description"}]}`, written by temp file and rename like the rest);
  membership lives only in each entry's frontmatter, so moving an entry is one `update`. A group is
  made or re-described with `clawdline memory group set`; an entry naming a group nobody set is
  refused with `memory_group_not_found`. A group an entry names that the groups file lacks (a file
  restored by hand) is still listed, with an empty description, so its entries stay reachable. A
  groups file that cannot be parsed is `memory_unreadable`, never "no groups". Groups are not
  removed in this version; an empty one stays listed with 0 entries.
- **Index.** `INDEX.md` is generated whenever the active set or its descriptions change. It has a
  heading, then one line per active resident entry, `- name — description`, grouped by type in the order above and
  sorted by name, then a `## Groups` section with one line per group:

  ```text
  - release-steps — before cutting a release — 12 entries: `clawdline memory list --group release-steps`
  ```

  It is bounded at 8 KiB. The group lines are always kept; when the resident lines would pass the
  bound they are cut at a whole line, followed by a line saying how many resident entries were left
  out and that `clawdline memory list` shows them all. `clawdline memory list` says the same under
  its listing, and the route answers `index_cut: true`.
- **Writes.** Each file is written to a temporary file, synced and renamed over the old one, under
  one lock per daemon, so concurrent adds from several Sessions neither interleave nor lose an
  entry. The same add twice answers `unchanged`; a different entry under a name already taken is
  refused, not overwritten.
- **Bounds.** A Project can keep 1,024 active entries, 128 durable pending entries, and 512
  archived originals. New memories go to the pending set when the active set is full. They can be
  listed, read, edited and retried immediately. Only simultaneous active and pending saturation
  refuses a new name with `memory_full`. An archive at its bound leaves further candidates live.
  Each body can hold 64 KiB and each description 512 bytes. A name or group slug can hold 64 bytes.
  A Project can have 16 groups with 256 bytes per group description. Capacity is registered in
  `internal/domain/capacity` (`memory.*`).
- **Unknown is not empty.** A store directory that does not exist is a Project with no memory; one
  that exists and cannot be read is `memory_unreadable` (500), never an empty list.

## CLI and routes

```sh
clawdline memory list   [--group <slug>] [--project <dir>] [--json]
clawdline memory show   <name> [--project <dir>] [--json]
clawdline memory add    --name <n> --description <d> --type <t> [--group <slug>] [--enforced-by <check> | --needs-judgment <reason>] [--body-file <f>] [--project <dir>]
clawdline memory update --name <n> --description <d> --type <t> [--group <slug>] [--enforced-by <check> | --needs-judgment <reason>] [--body-file <f>] [--project <dir>]
clawdline memory forget <name> [--project <dir>]
clawdline memory dream  [--project <dir>] [--json]
clawdline memory restore <name> [--project <dir>]
clawdline memory group  set <slug> --description <when to read it> [--project <dir>]
clawdline memory group  list [--project <dir>] [--json]
clawdline memory import --from-claude [--apply] [--project <dir>]
```

`list` includes active and pending memories and identifies pending entries. `list --group <slug>`
prints that group's live entries. An unknown slug is refused with exit 1. The route's `PUT`
replaces the whole entry, group included; the CLI's `update` without `--group` first reads the
entry and keeps its group, so changing a description never moves an entry, and `--group ""` makes
it resident again. The classification is kept the same way: an `update` without `--enforced-by`
or `--needs-judgment` keeps the entry's current one, either flag replaces it as a whole, and an
empty value clears it.
`--project` defaults to the current directory's git top-level. Without `--body-file` the body is
read from standard input, which must not be a terminal. Name, type and description are checked
before the daemon is asked. Exit 0 is done, 1 refused, 2 a usage mistake, 3 unknown (the daemon did
not answer).

The command writes through the daemon, not the state directory, because a Codex Session's sandbox
cannot write outside its workspace while it can reach the loopback daemon. The routes take the
orchestrator token like the other machine-scoped Project routes:

| Route | Answer | Refusals |
|---|---|---|
| `GET /v1/projects/{place}/memory` | `ProjectMemoryList`: key, active and pending entries, groups with counts, index, whether it was cut | `memory_unreadable` |
| `GET /v1/projects/{place}/memory-dream` | `ProjectMemoryDream`: live and archive counts, last run, proposed changes, review candidates, archived names and reasons | `memory_unreadable` |
| `POST /v1/projects/{place}/memory/{name}/restore` | 200 updated or unchanged. A restore can wait for an active slot | `memory_entry_not_found` 404, `memory_full` 409 |
| `POST /v1/projects/{place}/memory` | `ProjectMemoryWriteAnswer`, 201 created / 200 unchanged | `memory_entry_invalid` 400, `memory_group_not_found` 400, `memory_entry_exists` 409, `memory_full` 409 |
| `GET /v1/projects/{place}/memory/{name}` | `ProjectMemoryEntry` | `memory_entry_not_found` 404 |
| `PUT /v1/projects/{place}/memory/{name}` | updated / unchanged | `memory_entry_not_found` 404, `memory_entry_invalid` 400 |
| `DELETE /v1/projects/{place}/memory/{name}` | forgotten | `memory_entry_not_found` 404 |
| `PUT /v1/projects/{place}/memory-groups/{slug}` | `ProjectMemoryGroupSet` in; the write answer named by the slug, 201 created / 200 updated or unchanged | `memory_entry_invalid` 400, `memory_full` 409 |

The types are in `api/v1/projects.schema.json`. A store that cannot be written answers
`file_permission` 403. `group` is optional on an entry and absent from a resident one, so an older
client's add still works; the CLI and the daemon ship as one binary, and an older daemon refuses a
`group` field it does not know with `bad_request` rather than dropping it.

The lead Bot reaches the same store without the orchestrator token through its owned MCP tool
`manage_project_memory` (list, show, add, update, forget), offered only in the current Lead's
direct turn with the person, the same gate as `manage_project_charter`. Its `update` keeps every
field it leaves out, as the CLI's does. A Project Bot, or the Lead answering another Bot, is not
offered the tool and is refused `lead_user_turn` if it calls it.

## Dreaming and recovery

The daemon checks every five minutes. The first pass and weekly reviews wait for five minutes
without a memory write. Since 2026-11-29 they no longer yield to working Sessions: in a repository
where some Session is always at work the pass did not run for a whole day, and the store's lock and
revision checks already keep a pass from overwriting a concurrent edit. At 820
live entries or more, a changed store can run before the weekly review. The daemon records the
last successful pass and the input fingerprint in `DREAM.json`, so an unchanged store under
pressure does not run every tick. A preview from `clawdline memory dream` is read-only.

Dreaming keeps preferences and feedback in the live set. It can archive a Project or reference
entry with the same type, group, description and body as one it will keep. For a Project record
whose replacement is known, its author can end the body with `Superseded-by: <name>` on a separate
line. Both entries must be live Project records in the same group. Overlapping replacements and
entries with the same description but different bodies can be reviewed in the CLI, as can two
entries whose bodies share most of their lines (`near_duplicate`). Dreaming never archives on age
or a similarity score, and it does not call a model. At 85% of the live bound the person is told,
with the number of suggestions waiting ([memory capacity](memory-capacity.md)).

An archive is an atomic metadata update in the original Markdown file. The entry keeps its name,
body, and existing header data. `memory dream` shows the archive reason and surviving name, and
`memory show <name>` reads the original. `memory restore <name>` takes it out of future automatic
archiving. If the active set is full, the restored original is immediately readable in the pending
set. Maintenance fills available active slots from pending entries. Explicit `memory forget`
removes the named entry in any state. Older daemon builds still read the Markdown files by name,
treating all of them as active and ignoring the maintenance metadata. Editing a file with an
older build may remove that metadata.

The design follows [CodyNC's idle and near-full Dreaming loop](https://github.com/leepokai/Codync/blob/9b47189739216b405416b334b9ada5b5b28176c1/host/src/chat/memory/dream.rs)
and [its preservation of lines moved out of launch memory](https://github.com/leepokai/Codync/blob/9b47189739216b405416b334b9ada5b5b28176c1/host/crates/memory/src/dream/notes.rs).
Clawdline uses deterministic local rules for its shared Project store and keeps originals in the
same files. Their current score on synthetic cases is in [memory evaluation](memory-evaluation.md). The normal add path does not wait for a Dreaming run.

### Model dreaming

The rules above only find candidates; deciding whether two notes say the same thing needs reading
them. On 2026-11-28 the person decided that a model makes that judgement, at most once a local day,
and only when there is enough new material (`dreaming-uses-llm-daily-with-threshold`). The same
five-minute tick checks it after the rule pass (`internal/adapters/memory/mind.go`,
`internal/transport/http/project_memory_mind.go`).

- **When.** At least `MindMinChanged` (5) entries were written since the newest write the last run
  read, or the active set holds 90% of its bound. The store must have been quiet for five minutes
  and Claude Code's plan usage must be below 75% (the bound Bot dreaming uses). A day takes one run, or up to `MindTidyRuns` (4) batches
  while the active set stays at 90% or more, so a full store drains over a few days. A failed run
  waits an hour before the next attempt.
- **Which model.** One Claude Code `-p` turn on Sonnet with no tools, MCP servers, rules or the
  person's configuration; Codex `exec --ephemeral` on its default model when Claude Code is not
  installed. The prompt is `MindPrompt`, shown in full on the transparency page.
- **Material.** The name, type, group and description of every live entry, then the full text of
  at most `MindBodyBudget` (192 KiB) of Project and reference entries: the changed ones, up to three
  live entries of the same type and group whose names share their first two words, and while the
  store is nearly full the next batch in group and name order, continuing where the last batch
  stopped. User and feedback entries are never shown in full and never changed.
- **What is applied.** An archive needs both notes to be ones the model read in full, unchanged
  since, of the same type; it is an ordinary reviewed archive into the successor. A merge needs 2
  to 8 such notes of one type and group, a new valid name and a valid entry. It is applied, its
  originals archived into the merged note, only when every line of every original survives in the
  merged text after list markers, heading marks and spacing are ignored, apart from momentary lines.
  A momentary line, decided by the person on 2026-11-29, is at most 160 characters and names a
  process, tab, callback, Note, terminal, lease or sequence identity with a digit in it, carries a
  UUID, or says something was waiting for, awaiting, not yet done or a next step (等待、尚未、待確認、
  下一步); `isMomentary` and `TestMindMomentaryLines` hold the exact rule. Such lines may be
  dropped and the merge still applies; the archived originals keep them. A merge that drops or
  rewords any other line is written as a pending note and its originals are listed under Suggestions with
  the reason `dream_suggested`, where the person compares them and archives or keeps each one.
- **Passed dates.** A rewrite restates one note whose description or text holds an ISO date
  (`20YY-MM-DD`) before today, such as "frozen until 2026-11-05", in the past tense under a new name.
  It passes the same audit as a merge with one original, so a rewrite that rewords a lasting line,
  which is nearly every one, waits under Suggestions; a note without such a date is refused
  (`no_passed_date`).
- **Groups.** The material lists every group with its description. A group move puts a note the
  model read into another existing group without changing its text, and is applied directly; the
  run records the group it left. A note never moves into the resident set or into a group that does
  not exist (`bad_group`).
- **Bounds.** At most 20 archives, 10 merges, 10 rewrites and 20 group moves are made per run, and
  suggestions stop at 64 waiting.
- **Record.** `DREAM-MODEL.json` beside the entries holds the bookmark, the tidy cursor, the last
  30 runs (what each archived, merged, rewrote and regrouped, and how many proposals each rule
  refused) and the waiting
  suggestions. A run applies only if that file is unchanged since the material was read. Logs name
  counts and refusal codes, never a note's text.
- **Undo.** Every archived original is restored with `clawdline memory restore <name>` or Restore
  in the Archive tab; a merged or rewritten note the person does not want is removed with
  `memory forget`. A group move is undone by updating the note with its old group, which the run
  names.

Deliberately left out: proposals about user or feedback entries, and a one-click undo for a whole
run's group moves. Rewrites and group moves were added on 2026-11-29 as the second version. The opt-in
`TestInstalledAgentsProjectDreamEval` runs the synthetic cases against an installed agent
(`CLAWDLINE_PROJECT_DREAM_EVAL=claude`), or one day's passes on a copy of a real memory directory
(`CLAWDLINE_PROJECT_DREAM_REAL`, `CLAWDLINE_PROJECT_DREAM_OUT`); results are in
[memory evaluation](memory-evaluation.md).

## Managing memory in Projects

Open a Project and select **Memory** beside its Settings and Files. The list shows active and
pending entries, and Archive shows the original names and reasons. Search matches names,
descriptions, groups, and the stored original text, including archived entries. Suggestions
show the original and the retained candidate together with lines found only in the original.
Different stages of the same delivery can be suggested for review. Their names alone never
cause an automatic archive.

Keep marks the original to skip future organizing. Archive preserves the original by name and
keeps its selected replacement as it is. Merge saves the text you confirm into the replacement,
then archives the original. Archive and merge check both revisions you saw. If the last write
fails, both originals remain readable and any saved replacement must be reviewed again before
archiving. Restore brings the original back into the live set, using pending storage if needed.
The Cloud console carries these reads and mutations to the Project's machine. Mutations require
the same write access as other Project settings.

| Route | Answer |
|---|---|
| `GET /v1/projects/{place}/memory-search?query=…` | `ProjectMemorySearch` contains the matching entry names. |
| `POST /v1/projects/{place}/memory/{name}/review` | `ProjectMemoryReview` selects keep, archive, merge, or archive_original. A stale comparison returns `memory_review_stale` (409). |

### Archiving an original without a replacement

`archive_original` archives one Project or reference entry when nothing replaces it. The request
carries the revision the caller read.

```http
POST /v1/projects/{place}/memory/{name}/review
Content-Type: application/json

{"action": "archive_original", "expected": "<revision from GET /v1/projects/{place}/memory/{name}>"}
```

| Case | Answer |
|---|---|
| The live entry still has that revision | 200 `updated`; the entry leaves the list and the launch index |
| The same request again after it was archived | 200 `unchanged`, while the archived original still has the revision that was read |
| The entry changed, was archived another way, or the revision differs | 409 `memory_review_stale` |
| `replacement`, `expected_replacement` or `body` is nonempty, `expected` is empty, the archive marker would exceed the file size limit, or the entry is a user or feedback memory | 400 `memory_entry_invalid` |
| The name is unknown | 404 `memory_entry_not_found` |
| The archive already holds its bound | 409 `memory_full` |

Nothing is written to any other entry. The file gains one indented line under its top-level
`metadata:` line, `clawdline-archived-original: true`; every other header byte, its line endings
and the body stay as they were. A header without a top-level `metadata:` line gains `metadata:`
and the marker just before its closing `---`. The plan from `memory-dream` lists the entry as
`archived_reviewed` with an empty replacement, so it appears in Archive. `memory show` still reads
it by name, search still finds it, and `POST …/{name}/restore` removes the marker and returns it to
the live set as retained, or to pending storage when the active set is full. A retry of an
archive or an active restore rebuilds the index if the file change succeeded before the index
write failed. If the retained storage metadata would push a large imported file past the
read limit, restore refuses the change and leaves its archive readable.

The marker is a separate line, not a `clawdline-storage` value, because older daemons refuse an
unknown storage value and a reviewed archive without a replacement, but ignore unknown indented
metadata. After a rollback an older daemon reads the original as a live entry, keeps reading
every other archive as before, and keeps the marker through its own keep, restore and Dreaming
metadata writes, so the archive is in effect again after an upgrade. Editing the entry with an
older daemon rewrites the header and drops the marker, which restores it.

## Launch delivery

Every launch Clawdline makes — a Session started from the console, a dispatched child, a handoff —
reads the Project's index once and gives both assistants the same text: one sentence telling the
Session where the index came from, how to read an entry and to record Project lessons with
`clawdline memory add` rather than its own assistant's memory, then the index.

- **Codex**: appended to the one `-c developer_instructions` value, after the role sentence and
  before the Note instruction. Codex is given the text, not told to read a file.
- **Claude Code**: one inline `--append-system-prompt` argument after its other arguments, beside
  the role's `--append-system-prompt-file`. Measured with Claude Code 2.1.292 on 2026-10-07: of two
  `--append-system-prompt-file` flags only the last is applied, in either order; an inline
  `--append-system-prompt` beside a file flag keeps both. One inline argument therefore needs no
  composed file and leaves the role file untouched.
- **Typing it.** A launch line that holds a newline is always written to a private script and
  sourced, whatever its length, so a multi-line index reaches the assistant as one argument under
  sh and zsh.
- **No memory, no change.** A Project with no entries launches with byte-identical arguments; a
  store that cannot be read is logged and the launch goes on without memory. A launch carrying more
  than 9 KiB of memory text is refused, which the 8 KiB index bound keeps from happening.

Measured end to end on 2026-10-07 with a daemon of its own on an empty state directory and the
exact shell command `projects.Admit` builds, invented facts in the descriptions:

- Codex (codex-cli 0.160.1, `exec -s workspace-write`) recorded an entry with `clawdline memory
  add`; Claude Code 2.1.292 launched with that memory and Read, Bash, Glob and Grep disallowed
  named the fact; without the memory argument it answered that it did not know.
- Claude Code recorded an entry; Codex launched with that memory and told to run no commands named
  the fact in 3 of 3 runs, running none; without it, it did not know.
- A fact only in an entry's body was not known to a session that could not run `memory show`: the
  index is names and descriptions, so a description should say enough to tell when to read on.
- codex-cli 0.160.1 ignores `-c` overrides placed before its `exec` subcommand; they are delivered
  when they follow it, and to the interactive Codex that Clawdline launches.

## Import from Claude Code

`clawdline memory import --from-claude` reads Claude Code's auto-memory for the Project,
`~/.claude/projects/<slug>/memory/`, where the slug is Claude's folder name for the Project's
directory (and for its main repository, when they differ). It keeps the shape the source's
`MEMORY.md` gives it:

- An entry `MEMORY.md` links directly (`- [Title](file.md) — hook`) is **resident**, even when a
  sub-index links it too.
- A file `MEMORY.md` links that is itself an **index** — named `index-*.md` and linking at least one
  file in the directory, or a file whose non-heading lines are mostly such links — becomes a
  **group**. Its slug is the file name without `index-` and `.md` (else its frontmatter name
  without `index-`); its description is its frontmatter `description`, else the words after its
  link in `MEMORY.md`, cut to 256 bytes. Every entry it links joins the group; an entry two
  sub-indexes link joins the first in `MEMORY.md`'s order.
- An index is never imported as an entry. An index `MEMORY.md` does not link makes no group; the
  entries it lists are imported on their own terms.
- An entry linked from nowhere is imported as resident and named in the plan as "not linked from
  MEMORY.md". Without a `MEMORY.md` every entry is resident.

The plan prints the groups it would create with their entry counts and source file, then the
entries to import (resident first, then each group's), the unlinked ones, the names already in the
store that it will skip, and the files that are not entries with the reason. Only `--apply` writes:
it sets each new group first (a group already in the store keeps its description), then adds each
entry with its group, and it never overwrites a name already in the store. Run twice, the second
run imports nothing. The source is opened read-only; nothing is written under `~/.claude/`.

## Privacy

Memory entries are the person's. They live in the state directory, outside every repository, and
nothing in this repository holds one: the tests use invented entries, and no route or log line
prints an entry's body. A public Project's lessons that every Session needs on every task belong in
`AGENTS.md` instead (P3); the store is for the rest.

## Not built

Cloud wording for the Projects memory view (the console view itself is described above),
memory entries in `clawdline project unify --check`, and any change to Claude Code's own
auto-memory.

<!-- clawdline-doc: kind=spec audience=agent -->

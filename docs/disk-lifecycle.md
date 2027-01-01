# Disk lifecycle and reclaim evidence

Disk cleanup starts with an owner and a recorded disposition, not an age or a
directory name. A task worktree, a task's `work/` scratch directory, a Root
Assignment directory, and the user's shared Go build cache have different
owners and different evidence. Their sizes overlap when one contains another;
do not add them together as a disk total. Compare free space on the same
filesystem before and after a cleanup to measure what it actually released.

## Storage breakdown map (start here)

When investigating disk growth or planning the next storage-governance pass,
start with the seven read-only categories exposed by
`GET /v1/machine/storage/breakdown`
(`internal/app/orchestrator/storage_breakdown.go`, surfaced in **Machine
monitoring → Storage** and **Settings → Upkeep → Advanced**):

| Category (`managed_by`) | State-dir paths (`<stateDir>`) | Current automatic upkeep & bounds | Manual tools, boundaries & next-up hotspots |
| --- | --- | --- | --- |
| `build_cache` (`automatic`) | `task-resources-v1/` | Managed `shared_go` caches target 4 GiB per cache / 16 GiB aggregate with online LRU `go-build` trimming (`resources.shared_go_build_protect_seconds` = 2 h, `resources.shared_go_build_scan_files` = 2M). Non-Linux default `GOCACHE` is trimmed separately via `clawdline go-cache trim` (20 GiB budget / 30 GiB free-space reserve). | Inspect with `clawdline resources list` / `clawdline resources plan`. `go-mod` keeps the full consumer-absent fence; pinned resources are never trimmed. |
| `tasks_and_scratch` (`mixed`) | `tasks/`, `root-assignments/` | Succeeded read-only `review`/`research`/`audit` tasks with `isolation=none`, no callback, and explicitly empty declared writes use a 2 h `work/` grace (`resources.review_scratch_seconds`); general and non-succeeded tasks keep 24 h (earlier under >16 GiB registered scratch pressure); task `artifacts/` expire after 30 days (`resources.artifact_seconds`). Aged (>7 d) idle Go build caches under `root-assignments/<id>/go-cache` verified by Go's README marker and strict cache layout sweep automatically (`resources.root_cache_seconds`). | Legacy `owner_unknown` dirs and non-cache files under `root-assignments/` stay kept for review. Inspect with `clawdline resources inspect-root-assignments` and safely reclaim one idle dir without populated `worktrees/` or `.git` via `clawdline resources reclaim-root-assignment <id> --dry-run\|--apply`. |
| `worktrees` (`mixed`) | `worktrees/`, `root-worktrees/` | Broker sweeps task worktrees after landing/preservation proof; idle, clean, landed `root-worktrees/` sweep automatically after 7 days (`resources.root_worktree_retention_seconds`). Merged `clawdline/task/<uuid>` local branches are CAS-deleted after 7 days (`resources.merged_branch_retention_seconds`). | Unlanded commits, dirty trees, active processes and unknown-owner checkouts are always kept. Audit and clean proved landed checkouts with `tools/check-worktrees.sh` and `--apply`. |
| `bot_runtime` (`automatic`) | `project-assistants/` | Finished Bot turn process traces/receipts in SQLite are pruned on startup/upkeep. Bot scratch is swept separately by age and per-Bot byte use. | Scratch usage and limits appear in Settings → Advanced → Capacity. |
| `databases_and_backups` (`mixed`) | `clawdline.sqlite3*`, `conversations.sqlite*`, `antigravity-sessions/`, `api-performance/`, `refusal-metrics/`, `backups/`, `cloud/machine-peers-v1.sqlite*` | `peerstore` prunes expired inbox/outbox/events/tombstones; `clawdline.sqlite3` compacts aged `usage_transcripts` (preserving overview counters) and runs threshold `VACUUM` (32 MiB freelist / ratio threshold within startup budget). | Pre-upgrade snapshots under `backups/` (~400 MiB each on active machines) and `antigravity-sessions/` do not yet have automatic retention rotation. Keep at least the newest pre-upgrade backup. |
| `browser_profile` (`mixed`) | `chrome-profile/`, `browser-shots/` | Isolated Chromium profile and browser screenshots. | Holds browser sign-in state and cookies — never auto-delete blindly. |
| `reports_and_logs` (`automatic`) | `reports/`, `logs/`, `service.log`, `service.previous.log`, `remote-audit.jsonl` | `service.log` rotates at 2 × 10 MiB (`service.previous.log`); `logs/daemon.log` rotates automatically; `reports/` enforces 50 MiB total / 30-day retention (`diagnostics.reports_total_bytes`). | Failed macOS packaging and `dev install` staging dirs are cleaned by exit traps and defers. |

### External files outside `<stateDir>` and `--uninstall --purge`

Some disk consumers live outside `<stateDir>` and are governed by
`internal/adapters/install/ownership.go` (`<stateDir>/install-ownership.json`,
version 1, rooted `os.OpenRoot` + `SameFile` + SHA-256 verification):

- **Shared Whisper cache (`~/.cache/whisper/*.bin`)**: Always kept in
  `ManualReview` during `clawdline setup --uninstall --purge`, because other
  tools on the same machine may share the downloaded model. Models downloaded by
  Clawdline are recorded with their digest and labeled as Clawdline-downloaded
  in the purge preview so the person can decide.
- **User-Chrome NativeMessaging manifest (`.../NativeMessagingHosts/com.clawdline.browser.json`)**:
  Clawdline-exclusive filename. Eligible for automatic removal on
  `--uninstall --purge` only when recorded in `install-ownership.json` with a
  matching SHA-256 and verified non-symlink regular file; pre-existing custom or
  user-edited manifests are never adopted or auto-removed.
- **Repository `.codegraph/` directories**: Owned by the user's repositories and
  **never** touched by daemon upkeep or uninstall.

### Reference baseline & next-up engineering targets (measured 2026-12-04)

On a heavily used development machine right after Batch 1 landed (`ca3120476`),
total `<stateDir>` usage was ~26.7 GiB before manual legacy cleanup and
**14.02 GiB** afterward (all seven categories `known: true`,
`is_lower_bound: false`):

| Category | Measured after legacy cleanup (2026-12-04) | Notes from the measurement |
| --- | ---: | --- |
| `build_cache` | 8.05 GiB | Online `go-cache` trim already reclaimed 1.08 GiB across 2,619 old entries during builds. |
| `tasks_and_scratch` | 1.54 GiB | Down from ~14 GiB after removing >14 d legacy task dirs, finished `tasks/*/work/` (6.90 GiB alone), and 353 expired + 3 large inactive `root-assignments/` (including a 1.0 GiB private `go-cache/`). |
| `worktrees` | 1.46 GiB | 23 entries; 72 merged `clawdline/task/*` branches removed cleanly. |
| `bot_runtime` | 1.13 GiB | `project-assistants/` runtime files. |
| `databases_and_backups` | 1.07 GiB | Includes `clawdline.sqlite3` (~460 MiB), one kept pre-upgrade backup (397 MiB), and `antigravity-sessions/` (244 MiB). |
| `browser_profile` | 663.6 MiB | Isolated Chrome profile (`chrome-profile/`). |
| `reports_and_logs` | 135.3 MiB | Bounded `service*.log`, `logs/`, and `reports/`. |

**Concrete follow-up items for the next storage pass (Batch 2):**

1. **Shorter `work/` retention for finished read-only/review tasks**: Review
   children routinely leave 250–760 MiB in `tasks/<id>/work/` while their final
   `artifacts/review.md` is a few KB. Waiting 24 h (or stalling on legacy
   `owner_unknown`) lets short-lived scratch dominate `<stateDir>`.
2. **`root-assignments/` private caches & empty `worktrees/` shells**: Teach
   `inspect-root-assignments` / background upkeep to distinguish an empty
   `worktrees/` directory (4 KiB) from a real checkout, and safely expire
   private caches (such as `root-assignments/<id>/go-cache/`) once the
   assignment is idle and closed.
3. **Per-category timeout budget in `ScanStorageBreakdown`**: Before cleanup, a
   single 11 GiB `tasks/` tree exhausted the shared 20 s scan deadline in
   `machine_storage_breakdown.go` and forced the remaining five buckets to
   `known: false`. Split the scan budget per category so one huge tree marks
   only its own bucket as a lower bound.
4. **Secondary retention caps**: Evaluate bounded retention for `backups/`
   (keep newest N pre-upgrade snapshots), `antigravity-sessions/`, and
   `project-assistants/` runtime files while keeping `chrome-profile/` opt-in.

## Disk usage before a dev build

`clawdline dev install` prints the storage report before building a release-based
or Linux source dev install. Run `clawdline resources usage` from the checkout
to print the same report on demand, even when the daemon is unavailable. The
report reads file allocations where the filesystem supports them and falls back
to apparent size. It labels incomplete measurements and leaves the build decision
to the existing disk-reserve check. The report has a ten-second scan budget and
uses the registered per-tree file bound. The byte thresholds are in the capacity
tool register and trigger a warning.

| Area | Owner and contents | Warning | Reclamation and manual command |
| --- | --- | ---: | --- |
| `task-resources-v1` | Resources service. Registered rebuildable caches, scratch, logs and protected outputs. | 32 GiB | Automatic upkeep uses the separate 16 GiB aggregate budgets for registered scratch and cache, a 4 GiB target per cache, retention and the reserve. Use `clawdline resources list` to identify a resource, `clawdline resources plan RESOURCE_UUID > plan.json` to review it, and `clawdline resources apply --plan plan.json --execution EXECUTION_UUID` to apply the reviewed plan with a new execution UUID. |
| `tasks/` | Broker. Temporary `work/`, callback logs, task and result records, and artifacts. Only scratch and cache contents are assumed rebuildable. | 16 GiB | The broker sweeps after the 24-hour scratch grace and keeps saved results and artifacts through scratch cleanup. Separate artifact and log retention apply below. Preview with `clawdline resources reclaim`; run one real sweep with `clawdline resources reclaim --apply`. |
| `worktrees/` | Broker and Git. A checkout can contain the only copy of edits or commits. | 8 GiB | The broker's periodic sweep checks the owner, open files, Git state, and landing or preservation proof. Preview with `clawdline resources reclaim`; run one real sweep with `clawdline resources reclaim --apply`. |
| `root-worktrees/` | The Root checkout owner record and Git. A clean landed tree is reproducible from its commit. | 4 GiB | Run `tools/check-worktrees.sh` in the repository, then `tools/check-worktrees.sh --apply` for proved idle, landed checkouts. Background upkeep also sweeps proved idle, clean, landed Root checkouts after 7 days (`resources.root_worktree_retention_seconds`). |
| System temporary worktrees | Only linked checkouts from this repository's Git inventory under `TMPDIR` or `/tmp`, excluding the two known worktree roots. Contents may be unique. | 4 GiB | Run `tools/check-worktrees.sh` to classify them. Unknown ownership requires manual proof and preservation before the owner can remove a checkout. For new command-scoped checkouts use `tools/check-worktrees.sh --ephemeral -- <command>`. |
| `root-assignments/` | Broker. Briefs, handoffs and any files a Root wrote alongside them. Contents may be unique. | 1 GiB | Inspect with `clawdline resources inspect-root-assignments`; reclaim one verified idle assignment without nested worktrees or `.git` via `clawdline resources reclaim-root-assignment <id> --dry-run\|--apply`. New disposable storage can be registered with `clawdline resources allocate --owner-kind root --owner-id UUID --class scratch`. |

The worktree audit can only measure temporary checkouts it can find through
this repository's Git inventory. A missing inventory is unknown. A byte warning
does not expire a task, grant access to another checkout, or shorten protected
output retention.

## What the broker can currently reclaim

The legacy task reclaimer in `internal/app/orchestrator/resourcesvc/reclaim_scratch.go` checks a terminal
task record, its exact broker-owned path, the default 24-hour grace period, and positive
evidence that the owner left, accepted saved results and an unchanged protected-output
manifest. It rechecks the scratch tree, owner and open readers after recording
intent. A nested Git boundary (a `.git` entry or bare repository layout)
keeps the tree for review with its relative path. No Git subprocess or
remote-tracking reference is used to infer that a nested repository is safe to
discard. Missing output or owner evidence also keeps scratch for review.
Within verified `work/`, names like `artifacts` and `result.json` carry no
special meaning. Symbolic links are inspected by reading their link text and
unlinked through the opened parent directory. Their targets are neither checked
for eligibility nor traversed during removal. On the opened removal root, the
broker compares the current snapshot with the earlier one and keeps the entry
list from that walk. It only removes entries from that list. It checks directory identity
when descending. Before unlinking a file, link, or emptied directory, it moves
the entry to a private name in the same parent and checks its identity and
metadata there. A changed or
populated claim is kept under that name for recovery. The local decision shows
where removal was interrupted. Later sweeps keep scratch with interrupted
claims instead of adopting their contents.
For a callback, the owner proof comes from its process group and run lock.
The broker keeps lock metadata while legacy scratch still depends on it.
Only then does it remove the task's `work/`.
`CHILD.md` and `result.json` remain evidence for the Root; `artifacts/` follows
the retention below. Go
modules downloaded into `work/` may have read-only directories; the removal
prepares directories under that proved scratch path for deletion and leaves
shared module caches and symlink targets alone. A failed removal remains a
`kept` decision with `remove_failed` and can be reconsidered on a later sweep.

Registered scratch is normally retained for 24 hours. When its measured total
exceeds 16 GiB, background maintenance can reclaim it earlier if the task has
ended and all other reclamation checks pass. See the registered scratch policy
below for the required evidence.

The automatic legacy sweep runs hourly with a dedicated 64-row task scratch
lane, followed by a separate 192-row lane for task checkouts, artifacts and
callback files. Each lane advances through provable and unknown owner groups
separately. These are candidate budgets, subject to the sweep deadline and
filesystem latency. The CLI groups the sweep by outcome and reason with measured
bytes. The machine storage view exposes grouped standing decisions and measured
bytes for paired devices, without the task IDs and paths in the local report.

### Task artifacts expire after 30 days (decided 2026-11-23)

The person decided that a finished task keeps `artifacts/` for 30 days
(`resources.artifact_seconds`, `taskresource.ArtifactRetentionSecondsLimit`).
At the decision the task directory held about 4.6 GB of artifacts across 3,451
tasks; that figure is the brief's, not re-measured here. The same sweep decides
about `artifacts/` as subject `task_artifacts` (`reclaimTaskArtifacts` in
`task_resources.go`). It removes the directory only when:

- the task ended `success`, `failure`, `cancelled` or `spawn_failed` and its end
  time is readable; a `timeout` keeps its files because its child may still be
  working, and a missing end time is `ended_at_unknown`;
- 30 days have passed since the end or the later landing;
- the landing is `landed`, `incorporated`, `nothing_to_land` or `abandoned`, or the
  task never had a branch; `pending`, or a branch with no landing, is `landing_unsettled`;
- no registered resource of the task is pinned (`pinned`); an unreadable or
  multi-page resource listing keeps it as `unreadable`;
- the owner is provably gone, nothing has the directory open, and its tree is
  unchanged. Each is checked again after the intent is recorded.

Within the 30 days the sweep records nothing about `artifacts/`. Only
`artifacts/` is removed: `task.json`, `result.json` and the landing record stay.
The standing `broker_reclaim` row (`task_artifacts`, `removed`,
`artifact_retention_expired`) is the record of the expiry. A single task's detail
carries it as `artifacts_expired`, and `clawdline task show` prints that the files
were removed after the retention while keeping the summary. A result that lists
expired artifacts is not treated as an unsaved output. The sweep's per-pass limit
applies, so an existing backlog is worked through over several sweeps.

### Bot scratch expires by age and disk use

The daemon creates `<stateDir>/project-assistants/scratch/<bot-key-digest>/`
as needed, with mode 0700 on POSIX. Only that Bot's tool calls may use it
as an extra source for file transfers. On Windows the daemon's state directory
permissions apply. The digest binds the Bot ID to its machine ID.

Bot runtime upkeep inspects these directories every minute
(`bots.scratch_sweep_seconds`). It removes regular files last modified at
least seven days ago (`bots.scratch_retention_seconds`). Within each Bot's
directory, it then removes files from oldest to newest until the remaining
logical size is at most 1 GiB (`bots.scratch_bytes`). Seven days leaves a
week to resume work across chats or routines. The byte budget leaves room
for several large drafts but caps persistent pressure from one Bot. It is
an upkeep target: a native writer can finish a large file before the next
pass. The daemon claims a candidate by renaming it within the Bot's scratch,
then checks its identity and metadata. If it changed, the daemon restores
it without overwriting a replacement. Interrupted claims are recovered on
the next sweep. When both versions exist, the claimed bytes and their
original path remain in a reserved `.clawdline-scratch-reclaim-*` directory
for recovery. The daemon reports incomplete usage for that directory and
continues processing other expired files.

Deleting a Bot also removes its scratch. Job teardown, chat completion and
normal daemon restarts leave scratch available. Published HTML and shared
files are verified copies in the separate output store. Browser uploads use
separate handoff snapshots. Their existing retention is independent of scratch.
The byte capacity row shows the largest directory against the per-Bot limit
and lists individual measured directories under its explanation.

### Why task scratch stayed after its task ended (measured 2026-11-23)

The machine's task directory held 17 GB, 12.6 GB of it in 100 task `work/`
directories. The reclaimer was not idle: `broker_reclaim` recorded 1,009 removed
task scratch directories totalling 208,227 MB. What stayed had standing `kept`
decisions:

| Standing reason | Tasks | Size at first measurement | Cause |
| --- | ---: | ---: | --- |
| `outputs_unverified` | 38 | 3.2 GB | The saved-result check compared the on-disk `result.json` with the accepted result by `reflect.DeepEqual`. A child writes `"symbols": []`; the store keeps the result with `omitempty`, so it decodes as `nil`. 37 of the 38 differed only that way. The check now compares both as the store encodes them (`sameSavedResult`). |
| `unreadable` (`tree: unverified`) | 13 | 8.5 GB | The scratch tree holds symbolic links (a `node_modules` copy) or a nested `.git` (a repository copy such as `run1/`). Both were review boundaries at the time of the measurement. |
| no decision yet, `within_grace`, `owner_present`, `owner_unknown` | 50 | 0.96 GB | Not yet eligible, or not yet visited by the advancing 64-subject sweep. |

Other cleanup removed most of these directories during the measurement, so
the counts are a snapshot, not a standing total. Children should keep
repository copies out of `work/` when a worktree or `--ephemeral` checkout
would do, because a nested repository keeps the whole scratch directory for a
person to review.

Two `/tmp` sources were separate. The HTTP package's `TestMain` left one
`clawdline-http-test-home-*` per killed or timed-out run (17,873 found); homes
now live under `$TMPDIR/clawdline-http-test-homes/<pid>-<random>`, and the next
run removes those whose PID the kernel reports absent. Root Sessions' copies
under `/tmp` (24.6 GB of `clawdline-*`, 27 of them registered worktrees) had no
owner record; `tools/check-worktrees.sh --root-checkout` now creates them with
one ([worktrees.md](worktrees.md)). Neither change adopts or removes what was
already there.

The worktree reclaimer refreshes the owner reading, Git registration, checkout
snapshot, landing and target before removal. Open files or an unreadable
process inventory keep the checkout. Uncommitted and untracked
non-ignored content is preserved as a branch and a proved patch. An unknown or
active owner, unreadable Git state, nested repository, content filter, or
unproved landing keeps the checkout. `tools/check-worktrees.sh` is the visible
dry-run guard at the integration boundary; see [worktrees.md](worktrees.md).

The Root Assignment's `briefed` state means that the assignment line reached
its terminal. It does not mean the Root completed, left, or released any file.
The Session close, archive, and deferred self-close paths now write a distinct
`root_assignment.closed` receipt into the assignment row and event log after
the exact executor closes. The close route's Root identity comes from the
fresh Session projection, which binds the terminal, assistant and process
launch interval; the stored assignment is checked again for its terminal,
backend and assistant. A replay leaves the first receipt unchanged. The
receipt names the conversation, method, timestamp and whether the close was
forced. A forced close records closure but is not completion evidence. A
refused close or a self-close merely scheduled for later writes no receipt.
If closing succeeds but storing this receipt fails, the response says so and
the Root remains unproved for cleanup.

The supported close paths and their records are:

| Path | Close record | Root receipt |
| --- | --- | --- |
| Person's Session close | `app.Actions.ClosePinned` attempts `session.closed` after terminal close; that event writer logs a store failure but does not fail the close | `root_assignment.closed` in the assignment transaction after the verified executor closes; `forced` reflects the request |
| Person's archive | The same close event, then an archive row; `archive_not_recorded` can follow a successful close | The Root receipt is still attempted for that successful close, including when the archive row fails |
| Agent's immediate self or Epic-owner close | The same close event after a safe close | A safe Root receipt only when the fresh Session projection proves the exact Root executor |
| Agent's deferred self-close | `session.close_scheduled` is logged when queued; the queue itself is in memory. The sweep repeats the close audit, calls the same close action and logs `session.closed` after success | A safe Root receipt is written only after the sweep actually closes the Session; a dropped schedule has none |

The scheduled-close event writer also logs store errors rather than claiming
durability. The assignment row and its `root_assignment.closed` event share a
transaction, so that separate receipt is the durable Root close fact.

GET `/v1/orchestrator/root-assignments` and its single-assignment read carry a
fresh read-only cleanup projection. It separately reports safe completion,
owner present/absent/unknown, scratch registration, and preservation. Owner
absence requires a complete reading from the executor's terminal source with
another terminal seen, plus a readable process CWD table with no process
inside the project or brief directory. This is conservative for shared
projects. There is no broker-registered, separately owned Root scratch path,
and the Root may hold unlanded bytes in a worktree or other files; scratch is
`unregistered`, preservation is `unverified`, and eligibility is always false.
The `root-assignments/<id>` directory holds the brief and sometimes a handoff
pack, so this change never deletes that directory, a Root worktree, or a cache.

## Go build caches

Go's default build cache is shared by commands of the same user. Go validates
cache keys and periodically removes entries not used recently. `go clean
-cache` removes all of its build entries and forces recompilation on the next
build. The shared cache is rebuildable, but it is not a task-owned directory:
the task reclaimer must never chmod or remove it. Root Assignments and Agent
launches inherit the normal Go environment. Editing Codex children with a
verified repository write profile and full-permission Claude children reuse
the canonical Project's managed Go build and module caches when their working
directory is inside a Go module or workspace. The broker registers each child
before it starts and grants only that cache's `go-build` and `go-mod` paths
in the Codex write profile. Linked worktrees use the same Project key. Other
provider permission modes keep their existing filesystem policy.

Older editing children inherited the normal Go environment as well. A
workspace sandbox could read downloaded modules but refuse to write the user
cache. A manual `GOCACHE=<task>/work/go-cache` or `GOMODCACHE=<task>/work/go-mod`
then made that task compile or download everything again. `tools/check.sh`
only attached managed caches for commands registered as callbacks, and older
attachments switched the build cache alone. Pure checks do not require a
compile lease. Use the inherited managed paths for ordinary Go commands, or
a command callback when running outside those child launch profiles. For
isolated experiments, set both paths explicitly in owned scratch and clean
them after the commands exit.

The verification gate has a separate permission boundary. Its read-only checker has
only three broker-owned writable scratch directories, so its launcher sets
`GOCACHE` to the exact task `work/cache` and `GOMODCACHE` below it. Sharing
the user's normal cache would cross that filesystem permission boundary.

Before a gate checker launches, the broker validates its task directory and
scratch as spelled and resolved, refuses symlink escapes, and registers the
exact `work/cache` path in SQLite's `broker_go_caches` with owner kind `task`,
task ID, purpose, rebuildability, and creation time. The row also retains the
last actual cleanup outcome, reason, and time. A dry run changes none of them.
The cache has no independent deletion schedule: its cleanup result follows
the existing task `work/` decision. The broker records a `removing` intent
before unlinking, keeps an active or unknown owner, and retries a failed
removal on the next sweep. A missing scratch after a recorded intent becomes
`removed`; without that intent its disappearance is `unknown`. Read-only
module directories are made traversable only inside proved task scratch;
symlinks are never followed to their targets. A gate cache created by an older
daemon has no registration row, but its task-owned `work/` still follows the
existing task owner proof and reclaim decision. The broker does not invent a
creation timestamp or registration for that older cache.

Root Assignments and Agent launches do not create a separate Go cache in the
broker's launch code. A Session may manually set `GOCACHE` somewhere else,
but that directory has no broker ownership receipt and is not registered or
reclaimed by this mechanism. The register operation is intentionally internal
to the gate dispatch; an arbitrary path, including a shared GOPATH or
GOCACHE, is not admitted as gate scratch.

On Linux, `tools/heavy.sh` uses a persistent wrapper-owned Go cache across
worktrees instead of clearing all Go caches after every command. The root
has a private ownership marker and lock; symlinked or unmarked roots are
refused. Explicit `GOCACHE`/`GOMODCACHE` values stay with their owner, including
broker gate caches. The user's default shared caches are never reclaimed by
this wrapper. Its cache is not a Session-owned disposable directory.

The registered managed-cache budget is 4 GiB, with a 2 GiB filesystem reserve.
Before and after the command, the wrapper measures disk and cache usage. Only
budget or disk pressure triggers reclamation, oldest recognized compiled entries first and
modules only if needed. A still-low preflight refuses the build. Command
failure survives cleanup failure; unreadable ownership or measurements never
authorize deletion. This is a between-command budget, not an in-flight quota.
The implementation, tests and diagnostics are described in [checks](checks.md).
The Linux user-service deploy uses the same wrapper. The previous policy
(2026-10-14) purged build, module, test and fuzz caches after every command;
it avoided indefinite growth but forced each next check to start cold.

### The default shared Go cache outside Linux (2026-11-23)

On 2026-11-23 this machine's default cache (`go env GOCACHE`) reached 75 GB,
57 GB of it written within one day, and the disk fell to about 160 MB free.
Go removes only entries unused for five days and has no size ceiling.
`tools/heavy.sh` on non-Linux machines now runs the command through
`tools/run-heavy-shared-cache.sh`, which afterwards, still inside the compile
slot, runs `clawdline go-cache trim` when the installed binary has it. The
trim uses the registered `build.shared_go_cache_*` bounds: a 20 GiB budget and
a 30 GiB free-space reserve trigger it; it removes only names Go writes
(`xx/<64 hex>-a|-d`) in a directory carrying Go's README marker, oldest-used
first; it keeps every entry used within two hours (Go refreshes mtimes at most
hourly, so a running build's entries are newer) and re-reads each entry just
before unlinking. An explicit `GOCACHE` is never trimmed. A failed listing,
more than the scan bound, an unknown free-space reading or cancellation are
typed errors and remove nothing; the command's own exit status is preserved.
Most of that day's growth came from direct `go test`, `go vet` and
`tools/check.sh` runs, which never pass through `tools/heavy.sh`. So
`tools/check.sh` (gate and `--quick`, not `--plan`) also starts one detached,
low-priority `clawdline go-cache trim` when it exits, pass or fail. It does not
wait for the trim, keeps its own exit status, and writes the trim's output to
`$TMPDIR/clawdline-go-cache-trim.log`. It skips the trim for an explicit
`GOCACHE` (including a Project cache attached with `resources use-go`), inside
the compile slot (`CLAWDLINE_HEAVY` set, where heavy trims after the command),
while another `go-cache trim` process is running, for an installed clawdline
without `go-cache`, and with `CLAWDLINE_CHECK_GO_CACHE_TRIM=0` (the check-modes
fixture, whose `go` is a mock). It uses the same registered bounds; no new
interval was added. `tools/test-check-go-cache-trim.sh` covers the wiring with a
fake clawdline and, with `CHECK_TRIM_E2E_BIN` set to a built clawdline, fills a
throwaway HOME's default cache with 25 sparse 1 GiB entries and requires the
check to bring it to the 20 GiB budget. A bare `go test` run outside
`tools/check.sh` still triggers nothing; the next check or heavy build trims
it, and the protection window keeps what running builds use.

A separate capacity row, `resources.disk_low_free_bytes`, alerts below 20 GiB
free on the daemon's filesystem through the capacity notice channel: at most
once per notice cooldown (24 hours), recovering quietly. The notice measures
the default Go cache, the daemon's `tasks/` and `/tmp`, each bounded by
`resources.disk_source_scan_files`; an unreadable source is reported as
unmeasured or as a lower bound, never as zero. The alert removes nothing.

Before an operator manually clears the shared cache, read `go env GOCACHE`,
the active compile lease and queue, and whether other Go commands are using
it. Wait for builds to finish. Record the exact cache path, approximate bytes
by age, request count if an external service is involved, and filesystem free
space before and after. Do not infer reclaimable space from a sum of directory
sizes or from allocated bytes alone. An unavailable process or lease reading
is an unknown owner, not proof that the cache is idle.

The [task resource lifecycle plan](task-resource-lifecycle-plan.md) describes the
active managed-resource service. Heavy callbacks share a daemon-created Go cache
per canonical Project, independently of their private non-Go cache and scratch.
Every consumer is durably linked before use under the plan/apply mutex. Shared
cache plans require current evidence that every consumer has ended and released
its terminal or process group and run lock. Unknown readers keep the cache.
The Root need not close. Shared caches stay registered while recent Go entries are reused; guarded
plan/apply trims recognized entries oldest-used first when capacity or reserve
requires it. The 4 GiB per-cache value is an eviction target, not a launch
refusal threshold. Active or unverified consumers postpone trimming without
blocking work with sufficient disk reserve. Output sealing
still protects each task's own resources. A compile
request with enough measured disk reserve returns after measurement,
without waiting for optional cache inspection, output hashing or eviction. Unknown
filenames remain protected. The 16 GiB totals for cache and scratch each trigger
a capacity notice. After ordinary cleanup, background maintenance checks the
fixed 16 GiB budget for registered scratch. If that total exceeds the budget, it
can reclaim scratch before the ordinary 24-hour retention ends. The task must
have ended, its owner and readers must be absent, its saved outputs must match
their seal, the path and filesystem identity must verify, and the scratch must
be unpinned. Cleanup starts with the oldest eligible scratch by creation time
and measures the registered scratch again after each removal. It stops once the
total is at or below 16 GiB or the measurement cannot be verified. Raw logs
keep seven days. Low filesystem reserve or unknown required measurements can
refuse later heavy work. Cache entries have no 24-hour delay. A future
Project-scoped Bot uses the same service, without publication, unpinning or
arbitrary-path authority.
Manual legacy/default caches are never silently adopted.

## Remaining product work

These are implementation gaps, not permissions to delete existing data:

1. If Root or Agent sessions gain a Clawdline-managed temporary cache creation
   path, add an authenticated exact-path registration and an owner completion
   receipt before reclaiming it. Manually created paths remain outside this
   broker's cleanup authority.
2. If Root sessions gain broker-owned rebuildable scratch, register its exact
   path at creation. Only then consider removal after safe close, a fresh
   owner-absent reading, and independent proof that worktree or other unlanded
   bytes are preserved. A forced or uncertain close is not that proof.
3. The machine dashboard now reads filesystem free space and grouped standing
   reclaim decisions through `GET /v1/machine/usage`, including failure counts
   and fixed reason codes. It does not show private paths or task identifiers.
   A per-decision last failure and an operator action for retry remain future
   work; the machine summary must stay a bounded read rather than scan caches
   on each page view.
4. Continue testing changed worktrees and filesystem races with failure
   injection. Gate-cache tests cover interruption and retry, active and
   unknown owners, symlink escapes, and read-only directories with an external
   target that stays untouched.
5. Handoff packages under `<state dir>/handoffs/<id>` were never reclaimed
   (measured 2026-11-27 on one machine: 44 packages, 1.2 GB, the largest
   453 MB). The person decided on 2026-11-27 that a package is kept for 24
   hours after its handoff ended and never while it is under way; the
   broker's hourly sweep now removes it (`docs/broker.md`, "Handoff package
   retention"). Packages nothing proves ended are kept and counted unknown;
   resolving them remains a person's decision.

Any new retention window, byte ceiling, row limit, or scan bound belongs in
`internal/domain/capacity` and its registration guard. A cleanup report should
distinguish `removed`, `kept`, and `unknown`, give the reason for each kept
subject, and state the next owner when a person must resolve it.

The shared managed-resource capacity reading includes existing task `work/`,
registered gate caches and non-artifact callback logs. A cache nested in task
scratch is subtracted from that scratch total and counted once as cache. This
accounting does not adopt an external cache or authorize a new deletion path.
The legacy reclaimer retains its own procedure; pressure admission visits its
advancing pages before refusing new heavy work. Artifacts are never removed to
meet a budget; they go only through the 30-day retention above. Entire Root
assignment directories remain outside eviction budgets.


## Admission and callback receipts

A heavy callback returns its durable acceptance before resource preparation runs.
Acceptance does not mean the command started. The persisted start effect owns
preparation and the existing callback limit bounds accepted work; replaying the
same task ID never creates another launch. Caller disconnection does not cancel
the accepted job. Cancellation during preparation still fences the eventual
process launch. Preparation failures are recorded with a fresh receipt context,
including when the measurement attempt exhausted its deadline.

Measurements keep their underlying error for diagnostics. Cancellation and a
measurement deadline produce `resource_measurement_interrupted`, rather than
claiming that legacy data is corrupt. Unknown measurements publish no known total
and do not trigger cleanup. Only a measured shortage of disk reserve permits
a cleanup attempt on the compile path. A service admission under hard capacity
pressure visits one advancing resource page using the existing page limit. The
broker may then inspect one publication page and one
legacy reclaim page before its final admission recheck; background sweeps own the
remaining work. Unknown owners, changed outputs and live readers remain protected.

A reachable daemon's explicit compile refusal stops the CLI command. Recovery
when the daemon cannot be reached remains a separately reported path; a refused
lease is not reported as held. Regression coverage includes slow admission,
request cancellation, replay, cancellation before launch, expired failure receipts,
unknown measurement retention and pressure-page progress.

## Admission failure correlation (2026-11-18)

A missing resource is only a store lookup that positively returns no row.
Cancellation, deadline expiry and unreadable records retain different typed
causes. Machine refusal diagnostics include the source caller, lookup or
measurement phase, a known opaque resource ID and the server deadline when
one exists. The structured diagnostic also has scalar aliases for the existing
CLI refusal renderer. They omit database error text, filesystem paths and data
contents.
The broker records its admission refusal on a fresh record context; this
proves the server decision, not response delivery to a disconnected client.
Callbacks retain the same safe fields in their durable verdict before launch.
Historical refusals without a resource ID or cause remain unknown; a two-minute
runtime alone does not establish which resource failed or whether it was deleted.

The diagnostic does not alter storage limits, the advancing-page admission
policy, output sealing or cleanup authority. A failed lookup never grants
permission to allocate over it, delete a directory, or rerun a command whose
outcome is unknown.

## Short compile requests and managed preparation

Production compile admission persists a normal bounded lease waiter and returns
`queued/storage_preparing` while one coalesced broker worker prepares storage.
The existing reclamation deadline bounds that work, independently of the short
lease HTTP context. A durable result binds the waiter identity, source policy,
service incarnation and resource revision; the registered 60-second readiness
window bounds reuse. Cancellation is terminal for that request identity. A ready
result neither holds the compile slot nor starts a command. A grant consumes its
proof, rechecks the filesystem reserve and invalidates other readiness. A restart
or managed allocation/cache-use change requires another preparation. Existing holders renew without
repeating storage work; explicit refusals and unconfirmed requests never start
the requested native command.

Read-only usage accounting verifies the managed root and counts entries by their
own metadata without following links. It does not apply deletion-only protected
name rules or issue a deletion grant. Inspect/plan/apply still require complete
ownership, publication, identity and absent-use evidence, including the final
pre-unlink check. Unknown accounting still refuses admission.

Shared Go cleanup reads the storage budget and finds a trim candidate before
writing a removal intent. A cache at its target or without trim candidates
receives a kept receipt without rewriting its resource record or invalidating
admission. The budget read leaves the published measurement alone.
A managed allocation, cache attachment or deletion fences
measurement until its registry update settles. Admission repeats a scan once
when its usage revision changes during the scan. If both scans conflict, it
returns HTTP 503 `resource_measurement_changed` with cause `revision_changed`.
Read failures and cancellations retain their original causes. The attempt bound
applies to each scan requested by admission, including the post-cleanup recheck.

Trusted Root check tooling can attach a running callback to its canonical Project
Go cache with `resources use-go`. This uses the existing shared consumer fence;
scheduling intent no longer forces ordinary checks to retain a private compiler
cache. When the daemon supplies a sibling module cache, `tools/check.sh` uses it
unless the command supplied `GOMODCACHE`. Heavy callbacks get both paths at
launch. Explicit overrides and isolated verification remain private. Pure wait
callbacks do not attach, and no arbitrary cache path can be adopted.

Settled sources notify a separate coalesced managed-resource worker. It advances
through existing pages, yielding admission serialization between pages, and uses
the same publication and plan/apply service as an authorized Bot. A daemon start
also schedules a catch-up pass. Legacy worktree scans retain their own schedule
and cannot delay this notification. Completion alone is not idle proof, and all
retention, unknown-owner, active-consumer and retained-output rules remain intact.
The managed 4 GiB target applies to both cache directories together. The sweep
evicts recognized build entries oldest first, then Go module trees and archives
if the build entries cannot cover the deficit. Unknown data stays.

When a managed `shared_go` cache still has active or uncompleted consumers (or
exceeds the whole-tree snapshot `FilesLimit`), `SweepResource` and `Sweep` run
an independent online `go-build` maintenance path (`TrimSharedGoBuild`, receipt
scope `resources.shared_go_build_trim`) instead of stranding the cache until
every historical consumer exits. Online `go-build` maintenance measures via
root-confined `Lstat` up to `resources.shared_go_build_scan_files` (2,000,000
files) without computing a whole-tree digest; above that count it reports a
lower bound and only trims when the measured lower bound already exceeds the
budget. It unlinks only recognized regular `xx/<64-hex>-[ad]` files older than
`resources.shared_go_build_protect_seconds` (two hours), re-stats each file
immediately before single-file unlink, skips concurrently refreshed or vanished
entries instead of aborting the batch, preserves `pinned` resources, writes a
durable `removing` intent and invalidates cached admission state only once an
eligible entry is found, and never touches `go-mod` (which retains the full
consumer-absent fence). Interrupted online trims reconcile back to
`kept/interrupted_cleanup` while keeping the prior execution receipt marked
`outcome_unknown`, allowing the next sweep or attachment to proceed.

On macOS a
terminal callback with a free run lock and a confirmed newer leader of the same
numeric process group can release its old claim. The filesystem reader check
still runs separately before reclamation.

The `clawdline go-cache trim` command operates on Go's user-default cache and
rejects explicit `GOCACHE` values. An oversized managed Project cache is the
resource sweeper's responsibility. Its read-only `resources plan` decision
reports which completion or process-use fact currently blocks cleanup.

Admission waits can be cancelled without waiting for another inspection to
finish; their diagnostics name `admission.wait` separately from filesystem
measurement. Shared-cache attachment reconciles an interrupted trim's original
receipt and owned filesystem identity under the existing mutation fence. It
preserves the bytes, does not repeat the trim, and does not take over another
live process's pending execution. An unverified identity stays blocked. Bot and
daemon adapters share this same Service and Store handle rather than creating
parallel executors with separate mutation fences.

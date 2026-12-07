package dispatchsvc

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/snippet"
	"github.com/sainteye/clawdline/internal/domain/task"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// FinishCommand is the one line a child runs to publish its result:
// `clawdline task finish`, named by this daemon's own absolute path so that it
// needs nothing on the child's PATH — node least of all (D16).
func (b *Service) FinishCommand(dir string, port int) string {
	return b.taskCommand("finish", dir, port)
}

// acceptCommand is the one line a child runs to sign for its briefing.
func (b *Service) acceptCommand(dir string, port int) string {
	return b.taskCommand("accept", dir, port)
}

// AcceptSecretEnv is the legacy task credential input.
const AcceptSecretEnv = "CLAWDLINE_TASK_SECRET"

func (b *Service) taskCommand(verb, dir string, port int) string {
	exe := b.TaskExecutable()
	return fmt.Sprintf("%s task %s --port %d %s", project.ShellQuoted(exe), verb, port, project.ShellQuoted(dir))
}

func (b *Service) TaskExecutable() string {
	exe := b.Executable
	if exe == "" {
		if self, err := os.Executable(); err == nil {
			exe = self
			if resolved, err := filepath.EvalSymlinks(self); err == nil {
				exe = resolved
			}
		}
	}
	if exe == "" {
		exe = "clawdline"
	}
	return exe
}

// FirstLine is what is typed into the child's composer.
//
// The prefix and verbatim announcement identify the child and its task.
func FirstLine(r brokerstate.Record, language string) string {
	return fmt.Sprintf(
		project.ChildFirstLinePrefix+"%s. Say this line first, verbatim: %s Then read %s and follow it exactly.",
		r.ID, announce(r.Title, language), filepath.ToSlash(filepath.Join(r.Dir, "CHILD.md")))
}

// announce is L.t.childAnnounce. Two languages, because this daemon ships one
// catalog (zh-Hant) and English is what everything else falls back to.
func announce(title, language string) string {
	if strings.HasPrefix(language, "zh") {
		return "收到 Clawdline 派來的任務：" + title + "——開始處理。"
	}
	return "Clawdline task received: " + title + " — starting now."
}

// ChildBrief is CHILD.md: this task, this machine's house rules, and the
// exact commands that report, with nothing every child is told alike.
//
// It is generated rather than copied because three things in it are decided per
// task — the directory, the checkout, and the timeout — and a briefing with a
// placeholder in it is a briefing somebody has to interpret.
//
// The protocol every child shares, and the reason behind each command, is
// `clawdline guide child` (ChildGuide). It used to be here, re-read on every
// call of every child: in children's transcripts on 2026-10-02 this file was
// about 4k tokens, 9-20% of the tool output they re-read. What stays is what
// a child cannot do its work without: the task, the commands with this task's
// paths in them, and the result.json contract.
func (b *Service) ChildBrief(r brokerstate.Record, cwd string) string {
	dir := b.tasks.Resources.Tasks.Path(r.ID)
	port := b.Port
	if port == 0 {
		port = 7727
	}
	verification := r.TimeoutMinutes / 3
	reviewTask := briefRequiresReview(r)

	var s strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&s, format+"\n", args...) }

	w("# Clawdline child briefing — task %s", r.ID)
	w("")
	if r.AssistantOwner != nil {
		w("You are a CHILD worker for a persistent Bot, not a human or terminal Root.")
		if r.AssistantReview != nil {
			w("The broker sends each report to the dispatcher, who can reply here or close the task. / broker 會將每輪回報交給派工者，由派工者在此回覆或關閉任務。")
		} else {
			w("The existing broker returns result.json and landing facts to the source Bot chat.")
		}
		if r.AssistantOwner.ContinueOnCompletion {
			w("For a long command or external wait, use the Clawdline command callback and end your turn until it completes. Read the result once when notified. Do not poll with model turns.")
		}
		w("You have no authority to approve, claim or finish Board items for a person.")
		w("Your one job is the task under \"The task\" below.")
	} else if r.Root == nil && r.ScheduleID != "" {
		// A scheduled task has nobody to report back to (D07): it was started
		// by a clock, and saying "a root session" would send it looking for one.
		w("You are a CHILD session started by the schedule %q on this machine. No session", r.ScheduleTitle)
		w("dispatched you and none is waiting on this tab: `result.json` is how the schedule learns")
		w("you finished. Your one job is the task under \"The task\" below.")
	} else {
		w("You are a CHILD session working for a Clawdline root session. Your one job is the task under")
		w("\"The task\" below.")
	}
	// The daemon's copy is named once, so that a child that knows the old
	// protocol does not go and read it: it was 2.4 reads a session, for bytes
	// this file already carries (measured on 2026-09-26).
	w("%s/task.json holds the same; you need not read it.", dir)
	w("Read `%s` once before starting for the shared child rules.", b.childGuideCommand())
	w("")
	w("## The first thing you say")
	w("")
	w("Speak, and write the `summary`, in the language of the person watching this terminal. First")
	w("say exactly this line on its own, then one line on what you will do and where the output goes:")
	w("")
	w("%s", announce(r.Title, b.host.Language))
	w("")
	writeTask(w, r)
	w("## Sign for this briefing, before you start the work")
	w("")
	w("```bash")
	w("%s", b.acceptCommand(dir, port))
	w("```")
	w("")
	if r.Gate != nil {
		b.writeGateCheckerBrief(w, r, cwd, dir, port)
		return s.String()
	}
	w("## Where and how long")
	w("")
	if strings.HasPrefix(b.host.DisplayLanguage(), "zh") {
		w("- %s；成果 %s/artifacts/；暫存 %s/work/。", cwd, dir, dir)
		w("  暫存放可重建檔／原始紀錄，期滿安全才回收；成果留必要證據。")
	} else {
		w("- Work in %s. Deliverables: %s/artifacts/; temporary files:", cwd, dir)
		w("  %s/work/ (temporary binaries/logs). Retention and safety checks apply.", dir)
	}
	if r.BotWorker() {
		w("- Work and verify through delivery. The broker can end this task after %d minutes without observed progress.",
			capacity.MaximumBotWorkerIdleSeconds/60)
		w("  請完成工作與驗證後再交付。若持續 %d 分鐘沒有可觀察到的進展，broker 可以結束任務。",
			capacity.MaximumBotWorkerIdleSeconds/60)
	} else if r.Root == nil && r.ScheduleID != "" {
		// A scheduled run is not ended by its clock while it is still working
		// (scheduled_run.go), so the clock is not a reason to cut the work short.
		w("- The schedule expects this to take about %d minutes. That is not a deadline: while you are", r.TimeoutMinutes)
		w("  still working, the run is not ended by it. Finish the task, then report it in `result.json`;")
		w("  do not cut the work short to beat the clock. Verification still stops after %d minutes.", verification)
	} else {
		w("- You have %d minutes on the wall clock from dispatch; verification stops after %d minutes.", r.TimeoutMinutes, verification)
	}
	if r.Worktree != nil {
		w("- A fresh checkout of commit `%s` on branch `%s`.", r.Worktree.Base, r.Worktree.Branch)
		w("  %s", worktreeCommitInstruction(r))
		w("  Do not push, switch branches, rebase, merge, hard-reset, stash, or run any `git worktree` command.")
	}
	w("")

	if local, hasBase := b.childPolicy(); local != "" || hasBase {
		w("## What this machine says")
		w("")
		if local != "" {
			w("House rules the person wrote for this machine. They are the person's, not this app's;")
			w("where they and your own judgement disagree, follow them and say so in your summary.")
			w("")
			w("%s", local)
			w("")
		}
		if hasBase {
			w("How work is handed out here is in %s; read it only if the task asks", filepath.Join(b.tasks.Dir, PolicyBaseFile))
			w("you to plan work for others.")
			w("")
		}
	}

	w("## Telling the person, and a changed boundary")
	w("")
	w("Up to 5 notifications, only when the person is waiting on you:")
	w("")
	w("```bash")
	w("%s task notify --port %d --title '<at most 80 characters>' --body '<at most 500 characters>' %s",
		project.ShellQuoted(b.TaskExecutable()), port, project.ShellQuoted(dir))
	w("```")
	w("")
	w("One note only when the write set, approach, dependency, risk or blocker materially differs")
	w("from this briefing. If loopback is unavailable, the CLI saves the receipt for the broker.")
	w("")
	w("```bash")
	w("%s task progress --port %d --note '<one sentence, at most 300 characters>' %s",
		project.ShellQuoted(b.TaskExecutable()), port, project.ShellQuoted(dir))
	w("```")
	w("")

	b.writeChildReport(w, r, dir, port, reviewTask)
	return s.String()
}

func (b *Service) writeChildReport(w func(string, ...any), r brokerstate.Record, dir string, port int, reviewTask bool) {
	if r.AssistantReview != nil {
		w("## Reporting each round / 每輪回報")
		w("")
		w("For round 1, write %s/report-1.json.tmp", dir)
	} else {
		w("## Reporting — this is the completion signal, do it exactly")
		w("")
		w("When the work is done, or has failed for good, write %s/result.json.tmp", dir)
	}
	w("with your file-writing tool, not a shell command:")
	w("")
	w("```json")
	w(`{"clawdline_protocol": 1,`)
	w(` "task_id": %q,`, r.ID)
	w(` "status": "success",`)
	if r.BotWorker() {
		w(` "close": {"decision": "ready"},`)
	}
	w(` "summary": "<outcome>\n\n<verification>\n\n<remaining work, if any>",`)
	w(` "symbols": ["<every name your change introduced>", "..."],`)
	w(` "artifacts": ["artifacts/<file>", "..."],`)
	w(` "verification": {"runs": 0, "seconds": 0, "last": "skipped", "scope": "No verification run"},`)
	if reviewTask {
		w(` "review": {"verdict": "safe_to_land", "axes": [`)
		w(`   {"axis": "specification", "status": "pass", "findings": []},`)
		w(`   {"axis": "repository_invariants", "status": "pass", "findings": []},`)
		w(`   {"axis": "runtime_failure_behavior", "status": "pass", "findings": []}]},`)
	}
	w(` "leftovers": [{"title": "<one thing you did not do>", "why": "<why you did not>",`)
	w(`               "suggested_acceptance": "<what would count as done>"}],`)
	w(` "finished_at": "<ISO8601 UTC>"}`)
	w("```")
	w("")
	w(`- "status" is "failure" when you could not do it. `+"`last` is `pass`, `fail` or `skipped`; `scope` is one line of at most %d characters.", task.VerificationScopeLimit)
	if r.BotWorker() {
		w(`- Use "close":{"decision":"ready"} when your side is done. The dispatcher merges and the daemon checks safety.`)
		w(`- Keep open with "close":{"decision":"keep","reason":"<plain language>"}. Add "until":"landing" only if landing is the sole condition. Omission means keep (not stated).`)
		w("  做完請填 ready，由派工者合併。若須保留，填 keep 和原因；只等落地時加 until: landing。省略代表保留（未說明）。")
	}
	w("- Escape bullet line breaks with `\\n`.")
	w("- `verification` is a placeholder. If you ran nothing, keep `skipped` or omit the field; never claim a pass.")
	w("- If a shared dependency directory is not writable, keep changes here; commit if possible. Report `status: failure`, `verification.last: fail`; put the command to rerun and error in `verification.scope`, changed source paths in `artifacts`, and unverified work and commit state in `summary`.")
	if reviewTask {
		w("- A successful review needs `review`. Its verdict is `safe_to_land`, `proceed_with_findings` or `changes_required`.")
		w("  Each of the three named axes has status `pass` with no findings, or `findings` with at least one.")
		w(`  A finding is {"id": "<slug>", "severity": "blocking", "summary": "<one line>", "evidence": ["<file:line or command output>"]}.`)
		w("  `severity` is `blocking` (the work must not go on until it is fixed) or `non_blocking` (worth fixing, does not stop the work).")
		w("  Use `safe_to_land` with no findings, `proceed_with_findings` when every finding is `non_blocking`,")
		w("  and `changes_required` when any finding is `blocking`.")
	}
	w("- `symbols` names what you introduced: functions, types, fields, string keys, test groups.")
	w("- `leftovers`: It is optional and not a new obligation; at most %d entries.", work.LeftoversLimit)
	w("  For each title: %s", work.OutcomeTitleGuide)
	w("  Leave it out when you finished everything you were asked.")
	w("")
	command := b.FinishCommand(dir, port)
	if r.AssistantReview != nil {
		w("Run the command below to publish round 1, then end your turn and wait in this Session. A dispatcher reply names the next round and its command. / 請執行下列指令發布第一輪回報，然後結束本輪並留在原 Session 等待。派工者若回覆，訊息會附下一輪的編號與指令。")
		command += " --report-round 1"
	} else {
		w("Then run this exact command. It checks the file and puts it in place as `result.json`; when the")
		w("check fails it says why and writes nothing, so correct the tmp file and run it again. A non-zero")
		w("exit means the work was not reported.")
	}
	w("")
	w("```bash")
	w("%s", command)
	w("```")
}

func worktreeCommitInstruction(r brokerstate.Record) string {
	if canCommitWorktree(r) {
		return "**Commit early and often, on this branch only.** The branch is the delivery."
	}
	if !r.Worktree.Detached && r.Assistant == project.AssistantCodex && r.PermissionMode == "ask" {
		return "Commit on this branch only if your native Git permissions allow it. Otherwise the root commits."
	}
	return "**Do not commit**: this launch has no verified worktree Git write capability. The root commits."
}

func canCommitWorktree(r brokerstate.Record) bool {
	if r.Worktree == nil || r.Worktree.Detached {
		return false
	}
	switch r.Assistant {
	case project.AssistantClaude:
		return true
	case project.AssistantGrok:
		return r.PermissionMode == "full"
	case project.AssistantCodex:
		return (r.PermissionMode == "edits" || r.PermissionMode == "full") && len(CodexGitWritePaths(r, r.Worktree.Path)) > 0
	default:
		return false
	}
}

// Match the result preflight's review requirement, including graph review nodes.
func briefRequiresReview(r brokerstate.Record) bool {
	if r.Graph != nil {
		if node, ok := r.Graph.Node(r.Graph.CurrentNode); ok {
			return node.Kind == "review"
		}
	}
	for _, word := range strings.FieldsFunc(strings.ToLower(r.Kind), func(ch rune) bool {
		return !unicode.IsLetter(ch) && !unicode.IsNumber(ch)
	}) {
		if word == "review" {
			return true
		}
	}
	return false
}

func (b *Service) writeGateCheckerBrief(w func(string, ...any), r brokerstate.Record, cwd, dir string, port int) {
	g := r.Gate
	scratch := b.tasks.GateScratch(r.ID)
	w("## Immutable verification checker")
	w("")
	w("You are an independent, read-only checker. The checkout and this task root are non-writable.")
	w("Only these daemon-created scratch directories are writable:")
	w("")
	w("- build: `%s` (`$CLAWDLINE_GATE_BUILD_DIR`)", scratch.Build)
	w("- cache: `%s` (`$CLAWDLINE_GATE_CACHE_DIR`)", scratch.Cache)
	w("- temporary files: `%s` (`$CLAWDLINE_GATE_TMP_DIR` and `$TMPDIR`)", scratch.Temp)
	w("")
	w("Do not edit, commit, switch, reset, stash or create repository files. Do not write `result.json`;")
	w("ordinary completion files cannot satisfy a verification gate. If loopback is unavailable, no local")
	w("fallback counts: say the gate is unverified and why, restore loopback, and rerun the same command.")
	w("")
	w("## Frozen candidate")
	w("")
	w("- round: `%s`, attempt: `%d`", g.RoundID, g.Attempt)
	w("- repository: `%s`", g.Candidate.Repository)
	w("- source receipt checkout: `%s`", g.Candidate.Worktree)
	w("- checker checkout: `%s`", cwd)
	w("- candidate commit: `%s`", g.Candidate.Commit)
	w("- candidate tree: `%s`", g.Candidate.Tree)
	w("- cycle base commit: `%s`", g.BaseCommit)
	w("- assignment: `%s`; maker: `%s`; cycle: `%d`", g.Candidate.AssignmentID, g.Candidate.OwnerSessionID, g.Candidate.Cycle)
	w("- criteria version: `%d`; SHA-256: `%s`", g.Acceptance.Version, g.Acceptance.Digest)
	w("")
	w("HEAD movement elsewhere has no authority here. Check only the detached commit and tree above.")
	w("")
	w("## Review scope and integration completeness")
	w("")
	w("Use the cycle base and candidate commits above as BASE and HEAD. %s", snippet.ReviewAssessment)
	w("")
	w("You remain this round's ONE checker. Do not dispatch additional reviewers or change the gate schema.")
	w("Always check ordinary correctness. In CROSS-SURFACE mode, also perform the full D pass:")
	w("%s", snippet.IntegrationReviewInstructions)
	w("")
	w("%s", snippet.ReviewEvidenceLimits)
	w("")
	w("Record scope, triggers, checked connections, intent questions and remaining gaps in the summary.")
	w("Map relevant findings to the existing acceptance claims and their evidence. Do not invent criteria or")
	w("treat unclear intent alone as a confirmed failure. Keep unrelated concerns explicit in the summary;")
	w("the closed verdict must still follow the specified claims and the evidence rules below.")
	w("")
	w("## Acceptance and required checks")
	w("")
	fence := strings.Repeat("`", max(3, longestRun(g.Acceptance.Criteria, '`')+1))
	w("%stext", fence)
	w("%s", strings.TrimRight(g.Acceptance.Criteria, "\n"))
	w("%s", fence)
	w("")
	w("Evaluate every acceptance claim against the frozen candidate. Run the material checks the claim")
	w("requires and attach bounded evidence. A claim is `passed`, `failed`, or `unverified`; when a check")
	w("cannot run, mark it `unverified` and say why. Never turn missing evidence into a pass.")
	w("")
	w("## Upload evidence")
	w("")
	w("Put an artifact under one of the writable scratch directories, then run:")
	w("")
	w("```bash")
	w("%s task gate-evidence --port %d --artifact <stable-id> --media-type <media/type> %s <file>",
		project.ShellQuoted(b.TaskExecutable()), port, project.ShellQuoted(dir))
	w("```")
	w("")
	w("At most %d artifacts, %d bytes each and %d bytes total are accepted. Keep each returned artifact id;")
	w("name it in the claim's `evidence_artifacts`. The command derives a stable idempotency key, so rerunning")
	w("the exact command after response loss returns the original durable receipt; changed bytes are refused.",
		contract.WorkGateEvidenceArtifactsPerTaskLimit, contract.WorkGateEvidenceArtifactBytesLimit,
		contract.WorkGateEvidenceTotalBytesPerTaskLimit)
	w("")
	w("## Submit one closed verdict")
	w("")
	w("Write the JSON below under `$CLAWDLINE_GATE_TMP_DIR`, filling every claim. Use `PASS` only when every")
	w("claim passed, `FAIL` when at least one failed, and `NEEDS_WORK` when at least one is unverified.")
	w("")
	w("```json")
	w(`{"round_id":%q,"task_id":%q,"candidate_commit":%q,"candidate_tree":%q,`, g.RoundID, r.ID, g.Candidate.Commit, g.Candidate.Tree)
	w(` "criteria_version":%d,"criteria_digest":%q,"verdict":"PASS|FAIL|NEEDS_WORK",`, g.Acceptance.Version, g.Acceptance.Digest)
	w(` "claims":[{"criterion":"<exact criterion>","state":"passed|failed|unverified",`)
	w(` "evidence":["<short exact observation>"],"evidence_artifacts":["<uploaded id>"],"reason":"<required for failed/unverified>"}],`)
	w(` "summary":"<closed verdict summary>"}`)
	w("```")
	w("")
	w("Then run:")
	w("")
	w("```bash")
	w("%s task gate-result --port %d %s <json-file>",
		project.ShellQuoted(b.TaskExecutable()), port, project.ShellQuoted(dir))
	w("```")
	w("")
	w("The daemon validates the exact result bytes, frozen identity, referenced durable artifacts, and the")
	w("checkout's unchanged commit/tree before settling. The command succeeds only on a matching durable receipt.")
}

// writeTask is the task itself, as admission validated it: what task.json
// holds, rendered once so the child reads one file.
//
// The instructions go in a fence one backtick longer than the longest run
// inside them, so a fence of their own cannot close it and a heading of
// their own is not one of this briefing's.
func writeTask(w func(string, ...any), r brokerstate.Record) {
	w("## The task")
	w("")
	w("- Title: %s", r.Title)
	w("- Kind: %s", r.Kind)
	if !r.BotWorker() {
		w("- Timeout: %d minutes", r.TimeoutMinutes)
	}
	switch writes := r.Claims; {
	case writes == nil:
		w("- Declared writes: none were declared")
	case len(writes) == 0:
		w("- Declared writes: none — this task writes nothing in the repository")
	default:
		w("- Declared writes (claims): %s", strings.Join(quoted(writes), ", "))
	}
	if len(r.Deliverables) > 0 {
		w("- Deliverables: %s", strings.Join(quoted(r.Deliverables), ", "))
	}
	w("")
	w("Instructions:")
	w("")
	fence := strings.Repeat("`", max(3, longestRun(r.Instructions, '`')+1))
	w("%stext", fence)
	w("%s", strings.TrimRight(r.Instructions, "\n"))
	w("%s", fence)
	w("")
}

func quoted(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = "`" + p + "`"
	}
	return out
}

// longestRun is the length of the longest run of c in s.
func longestRun(s string, c byte) int {
	longest, run := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] != c {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return longest
}

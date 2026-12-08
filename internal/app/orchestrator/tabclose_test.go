package orchestrator

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// What a task's end does to its child's tab (linger.go). Before this, a tmux
// child was closed three minutes after it finished and an iTerm2 child never
// was — so the session list on this Mac only grew — and a schedule's close_tab
// was parsed, stored and answered and acted on nowhere.

// itermChildCloser is an iTerm2 that records each child it is asked to close,
// with the end time it was given, and answers what the test sets.
type itermChildCloser struct {
	fakeLauncher
	calls  sync.Mutex
	asked  []itermCloseCall
	answer error
}

type itermCloseCall struct {
	id     string
	before time.Time
}

func (l *itermChildCloser) CloseITermChild(_ context.Context, id string, before time.Time) (bool, error) {
	l.calls.Lock()
	defer l.calls.Unlock()
	l.asked = append(l.asked, itermCloseCall{id, before})
	if l.answer != nil {
		return false, l.answer
	}
	return true, nil
}

func (l *itermChildCloser) closes() []itermCloseCall {
	l.calls.Lock()
	defer l.calls.Unlock()
	return append([]itermCloseCall(nil), l.asked...)
}

// settledChild stores a briefed child with a tab and settles it.
func settledChild(t *testing.T, b *Broker, ctx context.Context, id, backend, pane string, end State,
	change func(*Record)) Record {
	t.Helper()
	r := Record{Protocol: Protocol, ID: id, Assistant: "claude", Title: "t", State: StateBriefed,
		CreatedAt: b.Now(), Claims: []string{}, ChildTerminalID: pane, ChildBackend: backend}
	if change != nil {
		change(&r)
	}
	if err := b.Save(ctx, r, HashSecret("s"), "task.queued"); err != nil {
		t.Fatal(err)
	}
	settled, err := b.Settle(ctx, id, end, "done", nil)
	if err != nil {
		t.Fatal(err)
	}
	return settled
}

// aReading is one reading of the machine: the sessions, and whether each
// source answered completely. The root's own tab is always in it, so no
// reading here is one "with no terminals in it at all".
func aReading(itermComplete bool, sessions ...session.Session) reading {
	m := map[string]session.Session{"%1": {ID: "%1", Assistant: session.AssistantClaude}}
	for _, s := range sessions {
		m[s.ID] = s
	}
	return reading{Sessions: m, Sources: map[string]bool{"tmux": true, "iterm": itermComplete}}
}

func idleClaude(id string) session.Session {
	return session.Session{ID: id, Assistant: session.AssistantClaude, State: session.StateIdle}
}

func lingerOwed(t *testing.T, b *Broker, ctx context.Context, id string) (ledger.Linger, bool) {
	t.Helper()
	rows, err := proposalstore.NewHandover(testSQLite(b.Store).DB()).Lingers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range rows {
		if l.Task == id {
			return l, true
		}
	}
	return ledger.Linger{}, false
}

func latestEvent(t *testing.T, b *Broker, ctx context.Context, kind, id string) (map[string]any, bool) {
	t.Helper()
	events, err := b.Store.LatestEvents(ctx, kind, []string{id})
	if err != nil {
		t.Fatal(err)
	}
	e, ok := events[id]
	if !ok {
		return nil, false
	}
	var body map[string]any
	_ = json.Unmarshal(e.Payload, &body)
	return body, true
}

// The policy is one table, and every end has a row in it.
func TestTheTabPolicyIsOneTable(t *testing.T) {
	linger := 3 * time.Minute
	plain := Record{}
	sched := func(closeTab string) Record {
		return Record{RecordSchedule: brokerstate.RecordSchedule{ScheduleID: "5c000000-0000-4000-8000-000000000001", ScheduleCloseTab: closeTab}}
	}
	cases := []struct {
		name   string
		r      Record
		end    State
		linger time.Duration
		want   TabPlan
	}{
		{"a success lingers", plain, StateSuccess, linger, TabPlan{Rule: TabRuleLinger, Close: true, After: linger}},
		{"a failure lingers", plain, StateFailure, linger, TabPlan{Rule: TabRuleLinger, Close: true, After: linger}},
		{"a timeout is left open", plain, StateTimeout, linger, TabPlan{Rule: TabRuleUnfinished, Close: false, After: 0}},
		{"a cancel is closed at once", plain, StateCancelled, linger, TabPlan{Rule: TabRuleCancelled, Close: true, After: 0}},
		{"a negative linger keeps it", plain, StateSuccess, -1, TabPlan{Rule: TabRuleLingerOff, Close: false, After: 0}},
		{"a child that never started is closed", plain, StateSpawnFailed, -1, TabPlan{Rule: TabRuleSpawnFailed, Close: true, After: 0}},
		{"on_success after a success", sched("on_success"), StateSuccess, linger, TabPlan{Rule: TabRuleScheduleOnSuccess, Close: true, After: 0}},
		{"on_success after a failure", sched("on_success"), StateFailure, linger, TabPlan{Rule: TabRuleScheduleOnSuccess, Close: false, After: 0}},
		{"no close_tab is on_success", sched(""), StateSuccess, -1, TabPlan{Rule: TabRuleScheduleOnSuccess, Close: true, After: 0}},
		{"always leaves a timeout open", sched("always"), StateTimeout, linger, TabPlan{Rule: TabRuleScheduleAlways, Close: false, After: 0}},
		{"on_success leaves a timeout open", sched("on_success"), StateTimeout, linger, TabPlan{Rule: TabRuleScheduleOnSuccess, Close: false, After: 0}},
		{"always after a failure", sched("always"), StateFailure, -1, TabPlan{Rule: TabRuleScheduleAlways, Close: true, After: 0}},
		{"never after a success", sched("never"), StateSuccess, linger, TabPlan{Rule: TabRuleScheduleNever, Close: false, After: 0}},
		{"a cancel closes even a never", sched("never"), StateCancelled, linger, TabPlan{Rule: TabRuleCancelled, Close: true, After: 0}},
	}
	for _, c := range cases {
		if got := tabPolicy(c.r, c.end, c.linger); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// One task's policy names the rule that applied to *it*, not the setting it
// was read from: three tasks that ended three ways name three different rules,
// and a task still running names none, because which rule applies is decided
// by how it ends.
func TestOneTasksTabPolicyNamesTheRuleThatApplied(t *testing.T) {
	linger := 3 * time.Minute
	end := time.Date(2026, 9, 20, 6, 0, 0, 0, time.UTC)
	ended := func(r Record, state State) Record {
		r.State, r.FinishedAt, r.ChildTerminalID = state, end, "%1"
		return r
	}
	sched := func(closeTab string) Record {
		return Record{RecordSchedule: brokerstate.RecordSchedule{ScheduleID: "5c000000-0000-4000-8000-000000000002", ScheduleCloseTab: closeTab}}
	}
	cases := []struct {
		name    string
		r       Record
		linger  time.Duration
		rule    string
		close   bool
		closeAt time.Time
		setting string
		value   string
	}{
		{"it ended normally", ended(Record{}, StateSuccess), linger,
			TabRuleLinger, true, time.Time{}, TabSettingLinger, "180"},
		{"it timed out", ended(Record{}, StateTimeout), linger,
			TabRuleUnfinished, false, time.Time{}, TabSettingLinger, "180"},
		{"its schedule says close_tab: always", ended(sched(closeTabAlways), StateFailure), linger,
			TabRuleScheduleAlways, true, end, TabSettingCloseTab, closeTabAlways},
		{"its schedule says close_tab: never", ended(sched(closeTabNever), StateSuccess), linger,
			TabRuleScheduleNever, false, time.Time{}, TabSettingCloseTab, closeTabNever},
		{"the linger is off", ended(Record{}, StateSuccess), -1,
			TabRuleLingerOff, false, time.Time{}, TabSettingLinger, "-1"},
		{"its child never started", ended(Record{}, StateSpawnFailed), linger,
			TabRuleSpawnFailed, true, end, TabSettingLinger, "180"},
	}
	seen := map[string]string{}
	for _, c := range cases {
		p := tabPolicyOf(c.r, c.linger)
		if !p.Decided {
			t.Errorf("%s: a task that ended has no rule", c.name)
			continue
		}
		if p.Applied.End != c.r.State || p.Applied.Plan.Rule != c.rule || p.Applied.Plan.Close != c.close {
			t.Errorf("%s: applied %+v, want end %s rule %s close %v", c.name, p.Applied, c.r.State, c.rule, c.close)
		}
		if !p.CloseAt.Equal(c.closeAt) {
			t.Errorf("%s: close_at %v, want %v", c.name, p.CloseAt, c.closeAt)
		}
		if p.Setting != c.setting || p.Value != c.value {
			t.Errorf("%s: setting %s=%s, want %s=%s", c.name, p.Setting, p.Value, c.setting, c.value)
		}
		seen[c.rule] = c.name
	}
	// The three the acceptance names — a normal end, a timeout, and a schedule
	// carrying close_tab — are three different answers and not one sentence
	// repeated.
	for _, rule := range []string{TabRuleLinger, TabRuleUnfinished, TabRuleScheduleAlways} {
		if seen[rule] == "" {
			t.Errorf("no task answered %s", rule)
		}
	}
	if len(seen) != len(cases) {
		t.Errorf("%d rules for %d tasks: some answered the same thing", len(seen), len(cases))
	}

	// A task still running names no rule, and still says what each end would do.
	live := tabPolicyOf(Record{State: StateBriefed}, linger)
	if live.Decided || live.Applied.Plan.Rule != "" {
		t.Errorf("a running task already named a rule: %+v", live.Applied)
	}
	if len(live.Ends) != len(tabEndStates) {
		t.Errorf("a running task states %d ends, want %d", len(live.Ends), len(tabEndStates))
	}
}

// An iTerm2 child is owed a close like a tmux one, and closed on a reading
// whose iTerm2 half did not answer completely: the tab itself was seen, by its
// id, at rest. The end time travels with the close, so a job in the tab is
// ended only when it began before the task ended.
func TestAFinishedITermChildIsClosedEvenWhenITermCannotListEveryWindow(t *testing.T) {
	b, ctx := newTestBroker(t)
	now := time.Date(2026, 9, 19, 6, 0, 0, 0, time.UTC)
	b.Clock = func() time.Time { return now }
	launcher := &itermChildCloser{}
	b.Launcher = launcher
	b.testSettings().OnChildLinger = func() time.Duration { return 3 * time.Minute }
	id := "7ab00001-0000-4000-8000-000000000001"
	r := settledChild(t, b, ctx, id, "iterm", "GUID-1", StateSuccess, nil)

	l, owed := lingerOwed(t, b, ctx, id)
	if !owed || l.Backend != "iterm" || !l.Deadline.Equal(now.Add(3*time.Minute)) {
		t.Fatalf("a finished iTerm2 child owes no close: %+v %v", l, owed)
	}
	partial := aReading(false, idleClaude("GUID-1"))
	if n := b.CloseLingers(ctx, partial); n != 0 || len(launcher.closes()) != 0 {
		t.Fatal("closed before its linger was over")
	}
	now = now.Add(3*time.Minute + time.Second)
	if n := b.CloseLingers(ctx, partial); n != 1 {
		t.Fatalf("closed %d", n)
	}
	asked := launcher.closes()
	if len(asked) != 1 || asked[0].id != "GUID-1" || asked[0].before.Unix() != r.FinishedAt.Unix() {
		t.Fatalf("asked %+v, want GUID-1 with the task's end", asked)
	}
	if _, owed := lingerOwed(t, b, ctx, id); owed {
		t.Fatal("the close is still owed")
	}
}

// "Not seen" is not "gone": an iTerm2 tab absent from a reading whose iTerm2
// half skipped a window is waited for; only a complete iTerm2 answer drops it,
// and dropping it closes nothing.
func TestAnITermTabThatWasNotSeenIsNotCalledGone(t *testing.T) {
	b, ctx := newTestBroker(t)
	now := time.Date(2026, 9, 19, 6, 0, 0, 0, time.UTC)
	b.Clock = func() time.Time { return now }
	launcher := &itermChildCloser{}
	b.Launcher = launcher
	b.testSettings().OnChildLinger = func() time.Duration { return 0 }
	b.LingerStarted = now.Add(-time.Minute) // a broker that was already running
	id := "7ab00002-0000-4000-8000-000000000002"
	settledChild(t, b, ctx, id, "iterm", "GUID-2", StateFailure, nil)
	now = now.Add(time.Second)

	b.CloseLingers(ctx, aReading(false))
	if _, owed := lingerOwed(t, b, ctx, id); !owed {
		t.Fatal("a tab an incomplete iTerm2 reading did not see was dropped as gone")
	}
	b.CloseLingers(ctx, aReading(true))
	if _, owed := lingerOwed(t, b, ctx, id); owed {
		t.Fatal("a complete iTerm2 reading without the tab did not drop it")
	}
	if _, said := latestEvent(t, b, ctx, "task.child.linger.gone", id); !said {
		t.Fatal("no event says the tab was already gone")
	}
	if len(launcher.closes()) != 0 {
		t.Fatal("a tab that is gone was closed")
	}
}

// A tab somebody used after its task ended is theirs. Seen at rest, then
// working again, is a turn the child did not start; a different assistant or
// a different conversation in it is not the child at all. Each is left open,
// with the reason, and never closed.
func TestATabUsedAfterItsTaskEndedIsLeftOpen(t *testing.T) {
	b, ctx := newTestBroker(t)
	start := time.Date(2026, 9, 19, 6, 0, 0, 0, time.UTC)
	now := start
	b.Clock = func() time.Time { return now }
	launcher := &fakeLauncher{}
	b.Launcher = launcher
	b.testSettings().OnChildLinger = func() time.Duration { return 3 * time.Minute }
	resumed := "7ab00003-0000-4000-8000-000000000003"
	other := "7ab00004-0000-4000-8000-000000000004"
	moved := "7ab00005-0000-4000-8000-000000000005"
	settledChild(t, b, ctx, resumed, "tmux", "%41", StateSuccess, nil)
	settledChild(t, b, ctx, other, "tmux", "%42", StateSuccess, nil)
	settledChild(t, b, ctx, moved, "tmux", "%43", StateSuccess, nil)

	conv := func(s session.Session, c string) session.Session { s.ConversationID = c; return s }
	working := idleClaude("%41")
	working.State = session.StateWorking
	now = start.Add(10 * time.Second)
	b.CloseLingers(ctx, aReading(true, idleClaude("%41"), idleClaude("%42"), conv(idleClaude("%43"), "conv-a")))
	now = start.Add(time.Minute)
	b.CloseLingers(ctx, aReading(true, working, idleClaude("%42"), conv(idleClaude("%43"), "conv-a")))
	now = start.Add(3*time.Minute + time.Second)
	codex := session.Session{ID: "%42", Assistant: session.AssistantCodex, State: session.StateIdle}
	b.CloseLingers(ctx, aReading(true, idleClaude("%41"), codex, conv(idleClaude("%43"), "conv-b")))

	if len(launcher.closed) != 0 {
		t.Fatalf("closed %v, a tab somebody else is using", launcher.closed)
	}
	for id, want := range map[string]string{resumed: "a turn began", other: "different assistant", moved: "another conversation"} {
		body, said := latestEvent(t, b, ctx, "task.child.linger.left", id)
		if why, _ := body["why"].(string); !said || !strings.Contains(why, want) {
			t.Errorf("%s: left event %v, want the reason %q", id, body, want)
		}
		if _, owed := lingerOwed(t, b, ctx, id); owed {
			t.Errorf("%s is still owed a close", id)
		}
	}
}

// A schedule's close_tab is what its run's end does to the tab: never keeps
// it, on_success closes a success only, always closes whatever the end — each
// as soon as the tab is at rest, as the Swift app's scheduledCloseAt did.
func TestAScheduledRunFollowsItsCloseTab(t *testing.T) {
	b, ctx := newTestBroker(t)
	now := time.Date(2026, 9, 19, 6, 0, 0, 0, time.UTC)
	b.Clock = func() time.Time { return now }
	b.Launcher = &fakeLauncher{}
	b.testSettings().OnChildLinger = func() time.Duration { return 3 * time.Minute }
	cases := []struct {
		id, closeTab string
		end          State
		owed         bool
	}{
		{"7ab00010-0000-4000-8000-000000000010", "never", StateSuccess, false},
		{"7ab00011-0000-4000-8000-000000000011", "on_success", StateFailure, false},
		{"7ab00012-0000-4000-8000-000000000012", "on_success", StateSuccess, true},
		{"7ab00013-0000-4000-8000-000000000013", "", StateSuccess, true},
		{"7ab00014-0000-4000-8000-000000000014", "always", StateTimeout, false},
		{"7ab00015-0000-4000-8000-000000000015", "always", StateFailure, true},
	}
	for i, c := range cases {
		pane := "%5" + string(rune('0'+i))
		settledChild(t, b, ctx, c.id, "tmux", pane, c.end, func(r *Record) {
			r.ScheduleID, r.ScheduleTitle, r.ScheduleCloseTab = "5c000000-0000-4000-8000-000000000001", "daily", c.closeTab
		})
		l, owed := lingerOwed(t, b, ctx, c.id)
		if owed != c.owed {
			t.Errorf("close_tab %q after %s: owed %v, want %v", c.closeTab, c.end, owed, c.owed)
			continue
		}
		if owed && !l.Deadline.Equal(now) {
			t.Errorf("close_tab %q: due %v, want at once", c.closeTab, l.Deadline)
		}
	}
}

// A schedule's close_tab reaches the task its run becomes, and a respawn of
// that run keeps it.
func TestAScheduledDispatchCarriesItsCloseTab(t *testing.T) {
	b, ctx := newTestBroker(t)
	project := t.TempDir()
	out, err := b.DispatchScheduled(ctx, ScheduledRun{
		TaskID: "7ab00020-0000-4000-8000-000000000020", ScheduleID: "5c000000-0000-4000-8000-000000000002",
		Title: "nightly", CloseTab: "never",
		Template: map[string]any{"assistant": "claude", "title": "nightly", "instructions": "x",
			"project_dir": project, "claims": []string{}, "timeout_minutes": 5},
	})
	if out.Absent {
		t.Fatalf("the run was refused before it was recorded: %v", err)
	}
	r, _, rerr := b.Record(ctx, "7ab00020-0000-4000-8000-000000000020")
	if rerr != nil {
		t.Fatalf("no record: %v (dispatch said %v)", rerr, err)
	}
	if r.ScheduleCloseTab != "never" {
		t.Fatalf("the record's close_tab is %q", r.ScheduleCloseTab)
	}
	if o := scheduleOf(r); o == nil || o.CloseTab != "never" {
		t.Fatalf("a respawn of the run would carry %+v", o)
	}
}

// The settlement says what it did to the tab and by which rule, so "why is
// this tab still open" is answered in the store.
func TestTheSettlementSaysWhatItDidToTheTab(t *testing.T) {
	b, ctx := newTestBroker(t)
	b.Launcher = &fakeLauncher{}
	b.testSettings().OnChildLinger = func() time.Duration { return 3 * time.Minute }
	id := "7ab00030-0000-4000-8000-000000000030"
	settledChild(t, b, ctx, id, "tmux", "%61", StateTimeout, nil)
	body, _ := latestEvent(t, b, ctx, "task.timeout", id)
	tab, _ := body["tab"].(map[string]any)
	if tab["rule"] != TabRuleUnfinished || tab["close"] != false {
		t.Fatalf("the settlement's event says %v", body)
	}
}

// CHILD.md no longer carries the tab policy: the task's answer (`tab`) and the
// settlement's event say what an end does to the tab, and the briefing a child
// copies from stays about the work.
func TestTheBriefingSaysNothingAboutTheTab(t *testing.T) {
	b, _ := newTestBroker(t)
	b.testSettings().OnChildLinger = func() time.Duration { return 3 * time.Minute }
	r := Record{ID: "7ab00040-0000-4000-8000-000000000040", Title: "t", TimeoutMinutes: 30}
	scheduled := r
	scheduled.ScheduleID, scheduled.ScheduleTitle, scheduled.ScheduleCloseTab = "5c000000-0000-4000-8000-000000000003", "daily", "never"
	for name, rec := range map[string]Record{"ordinary": r, "scheduled": scheduled} {
		brief := b.ChildBrief(rec, "/tmp")
		for _, absent := range []string{"What happens to this tab", "orchestrator_child_linger", "`child_linger`", "`close_tab: never`"} {
			if strings.Contains(brief, absent) {
				t.Errorf("%s CHILD.md still says %q", name, absent)
			}
		}
	}
}

// briefResultSample is the result.json sample a CHILD.md shows, with the
// finish time filled in.
func briefResultSample(t *testing.T, brief string) string {
	t.Helper()
	_, rest, ok := strings.Cut(brief, "## Reporting")
	if !ok {
		t.Fatalf("CHILD.md has no Reporting section:\n%s", brief)
	}
	_, rest, ok = strings.Cut(rest, "```json\n")
	if !ok {
		t.Fatalf("the Reporting section has no JSON sample:\n%s", rest)
	}
	sample, _, ok := strings.Cut(rest, "```")
	if !ok {
		t.Fatalf("the JSON sample is not closed:\n%s", rest)
	}
	return strings.ReplaceAll(sample, "<ISO8601 UTC>", "2026-10-02T00:00:00Z")
}

// finishBriefSample finishes a task whose task.json is r's and whose
// result.json.tmp is result, the way `clawdline task finish` does.
func finishBriefSample(t *testing.T, r Record, result string) error {
	t.Helper()
	root := taskdir.New(t.TempDir())
	brief := r.Brief()
	brief.CredentialSHA256 = HashSecret(w1Secret)
	dir, err := root.Write(brief, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.WriteCredential(r.ID, w1Secret); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json.tmp"), []byte(result), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = taskdir.Finish(dir)
	return err
}

// A child that copies CHILD.md's sample and fills in only its own identity
// finishes on the first run: a review task's sample carries a closed review
// receipt, and the verification row claims no run nobody made. A read-only
// child that leaves verification out entirely finishes too.
func TestTheBriefingsResultSampleFinishesFirstTime(t *testing.T) {
	b, _ := newTestBroker(t)
	for _, c := range []struct{ name, kind string }{{"review", "plan_review"}, {"ordinary", "custom"}} {
		r := Record{ID: "7ab00041-0000-4000-8000-000000000041", Title: "t", Kind: c.kind, TimeoutMinutes: 30}
		sample := briefResultSample(t, b.ChildBrief(r, "/tmp"))
		var result taskdir.Result
		if err := json.Unmarshal([]byte(sample), &result); err != nil {
			t.Fatalf("%s: invalid result sample: %v", c.name, err)
		}
		if !strings.Contains(result.Summary, "\n\n") {
			t.Errorf("%s: summary sample has no paragraph break: %q", c.name, result.Summary)
		}
		if !strings.Contains(sample, `"last": "skipped"`) {
			t.Errorf("%s: the sample claims a verification run:\n%s", c.name, sample)
		}
		if err := finishBriefSample(t, r, sample); err != nil {
			t.Errorf("%s: the sample as CHILD.md shows it does not finish: %v\n%s", c.name, err, sample)
		}
		var kept []string
		for _, line := range strings.Split(sample, "\n") {
			if !strings.HasPrefix(line, ` "verification":`) {
				kept = append(kept, line)
			}
		}
		if readOnly := strings.Join(kept, "\n"); readOnly == sample {
			t.Errorf("%s: the sample has no verification row to leave out", c.name)
		} else if err := finishBriefSample(t, r, readOnly); err != nil {
			t.Errorf("%s: the sample without verification does not finish: %v\n%s", c.name, err, readOnly)
		}
	}
}

// A review task's CHILD.md names the review receipt and every value it may
// hold; any other task's says nothing of it.
func TestOnlyAReviewBriefingNamesTheReviewReceipt(t *testing.T) {
	b, _ := newTestBroker(t)
	words := []string{`"review":`, "safe_to_land", "proceed_with_findings", "changes_required", "specification",
		"repository_invariants", "runtime_failure_behavior", "`blocking`", "`non_blocking`"}
	review := b.ChildBrief(Record{ID: "7ab00042-0000-4000-8000-000000000042", Title: "t", Kind: "plan_review", TimeoutMinutes: 30}, "/tmp")
	plain := b.ChildBrief(Record{ID: "7ab00043-0000-4000-8000-000000000043", Title: "t", Kind: "custom", TimeoutMinutes: 30}, "/tmp")
	for _, w := range words {
		if !strings.Contains(review, w) {
			t.Errorf("a review CHILD.md does not name %q", w)
		}
		if strings.Contains(plain, w) {
			t.Errorf("an ordinary CHILD.md names %q", w)
		}
	}
	for name, brief := range map[string]string{"review": review, "ordinary": plain} {
		if strings.Contains(brief, "What happens to this tab") {
			t.Errorf("the %s CHILD.md still states the tab policy", name)
		}
	}
}

// An iTerm2 close that was not answered is recorded as unknown — not done, not
// failed — and is not tried again. One iTerm2 close is made per pass, and none
// for a minute after one went unanswered, so a busy iTerm2 holds the beat
// once rather than once per tab.
func TestAnUnansweredITermCloseIsUnknownAndQuietsTheNext(t *testing.T) {
	b, ctx := newTestBroker(t)
	now := time.Date(2026, 9, 19, 6, 0, 0, 0, time.UTC)
	b.Clock = func() time.Time { return now }
	launcher := &itermChildCloser{answer: terminal.Unconfirmed{Why: "iTerm2 did not answer in time."}}
	b.Launcher = launcher
	b.testSettings().OnChildLinger = func() time.Duration { return 0 }
	b.LingerStarted = now.Add(-time.Minute) // a broker that was already running
	first := "7ab00050-0000-4000-8000-000000000050"
	second := "7ab00051-0000-4000-8000-000000000051"
	settledChild(t, b, ctx, first, "iterm", "GUID-A", StateSuccess, nil)
	settledChild(t, b, ctx, second, "iterm", "GUID-B", StateSuccess, nil)
	now = now.Add(time.Second)
	both := aReading(false, idleClaude("GUID-A"), idleClaude("GUID-B"))

	if n := b.CloseLingers(ctx, both); n != 0 || len(launcher.closes()) != 1 {
		t.Fatalf("closed %d, asked %+v: want one unanswered close", n, launcher.closes())
	}
	asked := launcher.closes()[0].id
	subject := map[string]string{"GUID-A": first, "GUID-B": second}[asked]
	effects, _ := testSQLite(b.Store).Tasks.Outbox.Effects(ctx, EffectCloseChild, subject)
	if len(effects) != 1 || effects[0].State != ledger.EffectUnknown {
		t.Fatalf("the unanswered close was recorded as %+v", effects)
	}
	b.CloseLingers(ctx, both)
	if len(launcher.closes()) != 1 {
		t.Fatal("another iTerm2 close was made while iTerm2 was not answering")
	}
	now = now.Add(itermCloseQuiet + time.Second)
	launcher.answer = nil
	if n := b.CloseLingers(ctx, both); n != 1 || len(launcher.closes()) != 2 || launcher.closes()[1].id == asked {
		t.Fatalf("after the quiet: closed %d, asked %+v", n, launcher.closes())
	}
}

// One iTerm2 close per pass, even when each answers: a close ends the child
// first and can hold the beat for seconds, so eight children finishing
// together are closed over eight passes rather than in one long one.
func TestOneITermCloseIsMadePerPass(t *testing.T) {
	b, ctx := newTestBroker(t)
	now := time.Date(2026, 9, 19, 6, 0, 0, 0, time.UTC)
	b.Clock = func() time.Time { return now }
	launcher := &itermChildCloser{}
	b.Launcher = launcher
	b.testSettings().OnChildLinger = func() time.Duration { return 0 }
	b.LingerStarted = now.Add(-time.Minute) // a broker that was already running
	settledChild(t, b, ctx, "7ab00070-0000-4000-8000-000000000070", "iterm", "GUID-C", StateSuccess, nil)
	settledChild(t, b, ctx, "7ab00071-0000-4000-8000-000000000071", "iterm", "GUID-D", StateSuccess, nil)
	now = now.Add(time.Second)
	both := aReading(false, idleClaude("GUID-C"), idleClaude("GUID-D"))
	if n := b.CloseLingers(ctx, both); n != 1 || len(launcher.closes()) != 1 {
		t.Fatalf("first pass closed %d, asked %+v", n, launcher.closes())
	}
	if n := b.CloseLingers(ctx, both); n != 1 || len(launcher.closes()) != 2 {
		t.Fatalf("second pass closed %d, asked %+v", n, launcher.closes())
	}
}

// A linger nothing can decide — a tab a reading never answers for — is let go
// a day after its deadline, with the reason, rather than asked about for ever.
func TestALingerNothingCanDecideIsLetGoAfterADay(t *testing.T) {
	b, ctx := newTestBroker(t)
	now := time.Date(2026, 9, 19, 6, 0, 0, 0, time.UTC)
	b.Clock = func() time.Time { return now }
	launcher := &fakeLauncher{}
	b.Launcher = launcher
	b.testSettings().OnChildLinger = func() time.Duration { return 0 }
	b.LingerStarted = now.Add(-time.Minute) // a broker that was already running
	id := "7ab00060-0000-4000-8000-000000000060"
	settledChild(t, b, ctx, id, "tmux", "%71", StateSuccess, nil)
	unanswered := reading{Sessions: map[string]session.Session{"%1": {ID: "%1"}}, Sources: map[string]bool{"tmux": false}}
	now = now.Add(time.Hour)
	b.CloseLingers(ctx, unanswered)
	if _, owed := lingerOwed(t, b, ctx, id); !owed {
		t.Fatal("let go within the day")
	}
	now = now.Add(lingerGiveUp)
	b.CloseLingers(ctx, unanswered)
	if _, owed := lingerOwed(t, b, ctx, id); owed {
		t.Fatal("still owed a day after its deadline")
	}
	if _, said := latestEvent(t, b, ctx, "task.child.linger.expired", id); !said || len(launcher.closed) != 0 {
		t.Fatalf("expired without its event, or closed: %v", launcher.closed)
	}
}

// A person's message keeps the tab, even when every reading of it says idle:
// the turn it started began and ended between two beats, and a daemon restart
// would have forgotten what the beats saw anyway. The send route's word is
// written to the store, so a fresh broker on the same store keeps it too.
func TestATabAPersonSentAMessageToIsLeftOpen(t *testing.T) {
	b, ctx := newTestBroker(t)
	start := time.Date(2026, 9, 19, 6, 0, 0, 0, time.UTC)
	now := start
	b.Clock = func() time.Time { return now }
	launcher := &fakeLauncher{}
	b.Launcher = launcher
	b.testSettings().OnChildLinger = func() time.Duration { return 3 * time.Minute }
	talked := "7ab00006-0000-4000-8000-000000000006"
	quiet := "7ab00007-0000-4000-8000-000000000007"
	settledChild(t, b, ctx, talked, "tmux", "%44", StateSuccess, nil)
	settledChild(t, b, ctx, quiet, "tmux", "%45", StateSuccess, nil)

	now = start.Add(10 * time.Second)
	b.CloseLingers(ctx, aReading(true, idleClaude("%44"), idleClaude("%45")))
	now = start.Add(time.Minute)
	if kept, err := b.KeepAfterPersonMessage(ctx, "%44"); err != nil || kept != 1 {
		t.Fatalf("kept %d, %v; want the one close owed to %%44 given up", kept, err)
	}
	if kept, err := b.KeepAfterPersonMessage(ctx, "%44"); err != nil || kept != 0 {
		t.Fatalf("a second message kept %d, %v; nothing is left to give up", kept, err)
	}
	now = start.Add(3*time.Minute + time.Second)
	b.Lingers = lingerMemory{}
	b.CloseLingers(ctx, aReading(true, idleClaude("%44"), idleClaude("%45")))

	for _, c := range launcher.closed {
		if c[0] == "%44" {
			t.Fatalf("closed %v, a tab a person sent a message to", c)
		}
	}
	body, said := latestEvent(t, b, ctx, "task.child.linger.left", talked)
	if why, _ := body["why"].(string); !said || why != LingerReasonPersonMessage {
		t.Errorf("left event %v, want the reason %q", body, LingerReasonPersonMessage)
	}
	if _, owed := lingerOwed(t, b, ctx, talked); owed {
		t.Error("the tab a person wrote to is still owed a close")
	}
	if _, owed := lingerOwed(t, b, ctx, quiet); owed {
		t.Error("the untouched tab was not closed on time")
	}
}

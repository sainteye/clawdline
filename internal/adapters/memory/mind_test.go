package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const mindKey = "repo-0123abcd"

func mindStore(t *testing.T, entries ...Entry) (*Store, string) {
	t.Helper()
	s := New(t.TempDir())
	for _, e := range entries {
		if _, err := s.Add(mindKey, e); err != nil {
			t.Fatalf("add %s: %v", e.Name, err)
		}
	}
	dir, _ := s.Dir(mindKey)
	return s, dir
}

// age moves every entry's write time back so the store is quiet.
func age(t *testing.T, dir string, by time.Duration) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	at := time.Now().Add(-by)
	for _, f := range files {
		if err := os.Chtimes(f, at, at); err != nil {
			t.Fatal(err)
		}
	}
}

func note(name, body string) Entry {
	return Entry{Name: name, Description: "about " + name, Type: TypeProject, Body: body}
}

func TestMindWaitsForEnoughChangedNotesAQuietStoreAndANewDay(t *testing.T) {
	s, dir := mindStore(t, note("a-one", "x\n"), note("a-two", "y\n"), note("a-three", "z\n"), note("a-four", "w\n"))
	now := time.Now()
	age(t, dir, time.Hour)
	if _, due, err := s.MindDue(mindKey, now); err != nil || due {
		t.Fatalf("four changed notes: due=%v err=%v, want not due", due, err)
	}
	if _, err := s.Add(mindKey, note("a-five", "v\n")); err != nil {
		t.Fatal(err)
	}
	if _, due, _ := s.MindDue(mindKey, now); due {
		t.Fatal("a write a moment ago: due, want to wait for a quiet store")
	}
	age(t, dir, time.Hour)
	in, due, err := s.MindDue(mindKey, now)
	if err != nil || !due || len(in.Shown) != 5 {
		t.Fatalf("five changed notes: due=%v shown=%d err=%v", due, len(in.Shown), err)
	}
	if _, err := s.ApplyMind(in, MindPlan{}, "run-1", now, false); err != nil {
		t.Fatal(err)
	}
	if _, due, _ := s.MindDue(mindKey, now); due {
		t.Fatal("the same day after a run: due")
	}
	for i := range 5 {
		if _, err := s.Add(mindKey, note(fmt.Sprintf("b-%d", i), "n\n")); err != nil {
			t.Fatal(err)
		}
	}
	age(t, dir, 10*time.Minute)
	if _, due, _ := s.MindDue(mindKey, now.Add(24*time.Hour)); !due {
		t.Fatal("next day with five new notes: not due")
	}
}

func dueInput(t *testing.T, s *Store, dir string) MindInput {
	t.Helper()
	age(t, dir, time.Hour)
	in, due, err := s.MindDue(mindKey, time.Now())
	if err != nil || !due {
		t.Fatalf("due=%v err=%v", due, err)
	}
	return in
}

func archivePlan(name, successor string) MindPlan {
	var p MindPlan
	p.Archive = append(p.Archive, struct {
		Name      string `json:"name"`
		Successor string `json:"successor"`
		Why       string `json:"why"`
	}{name, successor, "later"})
	return p
}

func TestMindArchivesOnlyReadUnchangedProjectNotes(t *testing.T) {
	pref := Entry{Name: "pref-old", Description: "a preference", Type: TypeUser, Body: "likes x\n"}
	s, dir := mindStore(t, note("work-pending", "waiting\n"), note("work-done", "done\n"), note("work-later", "edited\n"), note("other-a", "a\n"), pref)
	in := dueInput(t, s, dir)
	if _, ok := in.Shown["pref-old"]; ok {
		t.Fatal("a user note was shown as movable")
	}
	if _, err := s.Update(mindKey, note("work-later", "edited again\n")); err != nil {
		t.Fatal(err)
	}
	plan := archivePlan("work-pending", "work-done")
	for _, extra := range []MindPlan{archivePlan("work-later", "work-done"), archivePlan("pref-old", "work-done"), archivePlan("ghost", "work-done")} {
		plan.Archive = append(plan.Archive, extra.Archive...)
	}
	run, err := s.ApplyMind(in, plan, "run-1", time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Archived) != 1 || run.Archived[0].Name != "work-pending" || run.Refused["not_shown_or_changed"] != 3 {
		t.Fatalf("run = %+v", run)
	}
	got, _ := s.Get(mindKey, "work-pending")
	if !got.Storage.archived() || got.Replacement != "work-done" || got.Body != "waiting\n" {
		t.Fatalf("archived original = %+v", got)
	}
	if out, err := s.Restore(mindKey, "work-pending"); err != nil || out != Updated {
		t.Fatalf("restore = %v %v", out, err)
	}
}

func mergePlan(name, body string, sources ...string) MindPlan {
	var p MindPlan
	p.Merge = append(p.Merge, struct {
		Sources     []string `json:"sources"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Body        string   `json:"body"`
		Why         string   `json:"why"`
	}{sources, name, "merged " + name, body, "same work"})
	return p
}

func TestMindAppliesAMergeThatKeepsEveryLineAndListsOneThatDropsALine(t *testing.T) {
	s, dir := mindStore(t,
		note("ship-plan", "- plan step one\n- lesson: measure first\n"),
		note("ship-done", "Shipped 1.2.\nLesson: keep the receipt.\n"),
		note("tour-one", "tour fact A\ntour fact C\n"),
		note("tour-two", "tour fact B\n"),
		note("misc-a", "misc\n"))
	in := dueInput(t, s, dir)
	plan := mergePlan("ship-history", "## Ship\nplan step one\n* lesson: measure first\nShipped 1.2.\nLesson:   keep the receipt.\n", "ship-plan", "ship-done")
	plan.Merge = append(plan.Merge, mergePlan("tour-history", "tour fact A\ntour fact B\n", "tour-one", "tour-two").Merge...)
	run, err := s.ApplyMind(in, plan, "run-1", time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Merged) != 2 || !run.Merged[0].Applied || run.Merged[1].Applied {
		t.Fatalf("merged = %+v", run.Merged)
	}
	for _, name := range []string{"ship-plan", "ship-done"} {
		if got, _ := s.Get(mindKey, name); !got.Storage.archived() || got.Replacement != "ship-history" {
			t.Fatalf("%s = %+v, want archived into ship-history", name, got)
		}
	}
	if got, _ := s.Get(mindKey, "ship-history"); got.Storage != "" {
		t.Fatalf("applied merge storage = %q, want active", got.Storage)
	}
	if got, _ := s.Get(mindKey, "tour-one"); got.Storage.archived() {
		t.Fatal("a merge that dropped a line archived its source")
	}
	dream, err := s.PlanDream(mindKey)
	if err != nil {
		t.Fatal(err)
	}
	var waiting []string
	for _, r := range dream.Review {
		if r.Reason == DreamSuggested {
			waiting = append(waiting, r.Name+">"+r.Replacement)
		}
	}
	if strings.Join(waiting, ",") != "tour-one>tour-history,tour-two>tour-history" {
		t.Fatalf("suggestions = %v", waiting)
	}
	// The person accepts one by archiving it through the review route.
	src, _ := s.Get(mindKey, "tour-one")
	target, _ := s.Get(mindKey, "tour-history")
	if _, err := s.Review(mindKey, "tour-one", ReviewRequest{Action: "archive", Expected: EntryRevision(src), Replacement: "tour-history", ExpectedReplacement: EntryRevision(target)}); err != nil {
		t.Fatal(err)
	}
	dream, _ = s.PlanDream(mindKey)
	for _, r := range dream.Review {
		if r.Name == "tour-one" && r.Reason == DreamSuggested {
			t.Fatal("an accepted suggestion is still listed")
		}
	}
}

func TestMindRefusesMergesAcrossTypesOrGroupsAndTakenNames(t *testing.T) {
	ref := Entry{Name: "x-ref", Description: "a reference", Type: TypeReference, Body: "r\n"}
	s, dir := mindStore(t, note("x-one", "1\n"), note("x-two", "2\n"), ref, note("x-three", "3\n"), note("x-four", "4\n"))
	in := dueInput(t, s, dir)
	plan := mergePlan("x-all", "1\nr\n", "x-one", "x-ref")
	plan.Merge = append(plan.Merge, mergePlan("x-four", "1\n2\n", "x-one", "x-two").Merge...)
	plan.Merge = append(plan.Merge, mergePlan("x-solo", "3\n", "x-three").Merge...)
	run, err := s.ApplyMind(in, plan, "run-1", time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Merged) != 0 || run.Refused["bad_sources"] != 2 || run.Refused["bad_merge"] != 1 {
		t.Fatalf("run = %+v", run)
	}
}

func TestMindDryRunWritesNothing(t *testing.T) {
	s, dir := mindStore(t, note("d-one", "a\n"), note("d-two", "b\n"), note("d-three", "c\n"), note("d-four", "d\n"), note("d-five", "e\n"))
	in := dueInput(t, s, dir)
	before, _ := os.ReadDir(dir)
	plan := mergePlan("d-all", "a\nb\n", "d-one", "d-two")
	plan.Archive = archivePlan("d-three", "d-four").Archive
	run, err := s.ApplyMind(in, plan, "dry", time.Now(), true)
	if err != nil || len(run.Archived) != 1 || len(run.Merged) != 1 {
		t.Fatalf("dry run = %+v %v", run, err)
	}
	after, _ := os.ReadDir(dir)
	if len(before) != len(after) {
		t.Fatalf("files %d -> %d", len(before), len(after))
	}
	if got, _ := s.Get(mindKey, "d-three"); got.Storage.archived() {
		t.Fatal("a dry run archived a note")
	}
	if _, due, _ := s.MindDue(mindKey, time.Now()); !due {
		t.Fatal("a dry run consumed the day")
	}
}

func TestMindTidyBatchesWalkGroupsAcrossRuns(t *testing.T) {
	s := New(t.TempDir())
	dir, _ := s.Dir(mindKey)
	big := strings.Repeat("line of lasting text\n", (EntryBodyLimit-1024)/21)
	entries := []Entry{}
	for i := range mindTidyAt {
		entries = append(entries, Entry{Name: fmt.Sprintf("n-%04d", i), Description: "d", Type: TypeProject, Body: "short\n"})
	}
	for i := range 6 {
		entries = append(entries[:i], append([]Entry{{Name: fmt.Sprintf("big-%d", i), Description: "d", Type: TypeProject, Body: big}}, entries[i:]...)...)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := writeAtomic(filepath.Join(dir, e.Name+".md"), []byte(Format(e))); err != nil {
			t.Fatal(err)
		}
	}
	age(t, dir, time.Hour)
	now := time.Now()
	seen := map[string]int{}
	var last MindInput
	for run := range MindTidyRuns {
		in, due, err := s.MindDue(mindKey, now)
		if err != nil || !due || !in.Tidy {
			t.Fatalf("run %d: due=%v tidy=%v err=%v", run, due, in.Tidy, err)
		}
		if len(in.Material) > MindBodyBudget+len(entries)*64+4096 {
			t.Fatalf("run %d material is %d bytes", run, len(in.Material))
		}
		if run < 3 {
			for name := range in.Shown {
				seen[name]++
			}
		}
		last = in
		if _, err := s.ApplyMind(in, MindPlan{}, fmt.Sprint(run), now, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, due, _ := s.MindDue(mindKey, now); due {
		t.Fatalf("a %dth tidy run on one day", MindTidyRuns+1)
	}
	if len(seen) != len(entries) {
		t.Fatalf("three tidy runs showed %d of %d notes", len(seen), len(entries))
	}
	for name, n := range seen {
		// The first run also shows every note as changed, so a few short
		// ones are read twice; a large note is never sent twice in a walk.
		if n != 1 && strings.HasPrefix(name, "big-") {
			t.Fatalf("%s shown %d times in one walk", name, n)
		}
	}
	if _, ok := last.Shown["big-0"]; !ok {
		t.Fatal("the walk did not start over after the last group")
	}
}

func TestMindALaterRunCannotSkipAWaitingSuggestion(t *testing.T) {
	s, dir := mindStore(t, note("trip-one", "fact A\nfact C\n"), note("trip-two", "fact B\n"), note("c-1", "1\n"), note("c-2", "2\n"), note("c-3", "3\n"))
	in := dueInput(t, s, dir)
	run, err := s.ApplyMind(in, mergePlan("trip-all", "fact A\nfact B\n", "trip-one", "trip-two"), "run-1", time.Now(), false)
	if err != nil || len(run.Review) != 2 {
		t.Fatalf("run = %+v %v", run, err)
	}
	for i := range 5 {
		if _, err := s.Add(mindKey, note(fmt.Sprintf("d-%d", i), "x\n")); err != nil {
			t.Fatal(err)
		}
	}
	age(t, dir, time.Hour)
	in, due, err := s.MindDue(mindKey, time.Now().Add(24*time.Hour))
	if err != nil || !due {
		t.Fatalf("due=%v err=%v", due, err)
	}
	in.Shown["trip-one"], in.Shown["trip-all"] = EntryRevision(mustGet(t, s, "trip-one")), EntryRevision(mustGet(t, s, "trip-all"))
	plan := archivePlan("trip-one", "trip-all")
	plan.Archive = append(plan.Archive, archivePlan("d-0", "trip-all").Archive...)
	run, err = s.ApplyMind(in, plan, "run-2", time.Now(), false)
	if err != nil || len(run.Archived) != 0 {
		t.Fatalf("a later run archived around a waiting suggestion: %+v %v", run, err)
	}
	if got := mustGet(t, s, "trip-one"); got.Storage.archived() {
		t.Fatal("trip-one archived without the person")
	}
}

func mustGet(t *testing.T, s *Store, name string) Entry {
	t.Helper()
	e, err := s.Get(mindKey, name)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestMindMomentaryLines(t *testing.T) {
	for line, want := range map[string]bool{
		"Chrome tab 1234567890 stays open": true,
		"Note " + strings.Join([]string{"aaaaaaaa", "bbbb", "cccc", "dddd", "eeeeeeeeeeee"}, "-") + " resolved": true,
		"daemon PID 4242 on 127.0.0.1:54441":                          true,
		"Waiting for the user to sign in.":                            true,
		"尚未部署到正式環境。":                                                  true,
		"Note the deadline before you start.":                         false,
		"A queue keeps pending messages until they are acknowledged.": false,
		"Run tests with an empty HOME, or they read real history.":    false,
		"Waiting for CI is not a pass: " + strings.Repeat("read every job and its raw log before calling a run cancelled; ", 3): false,
	} {
		if got := isMomentary(mindLine(line)); got != want {
			t.Errorf("isMomentary(%q) = %v, want %v", line, got, want)
		}
	}
}

func TestMindAppliesAMergeThatDropsOnlyMomentaryLines(t *testing.T) {
	s, dir := mindStore(t,
		note("pilot-start", "bwrap needs CODEX_HOME=HOME/.codex.\nDaemon PID 4242, tab 1234567890.\n"),
		note("pilot-login", "Device code failed: TCP refused before TLS.\nWaiting for the user to sign in.\n"),
		note("e-1", "1\n"), note("e-2", "2\n"), note("e-3", "3\n"))
	in := dueInput(t, s, dir)
	run, err := s.ApplyMind(in, mergePlan("pilot-history", "bwrap needs CODEX_HOME=HOME/.codex.\nDevice code failed: TCP refused before TLS.\n", "pilot-start", "pilot-login"), "run-1", time.Now(), false)
	if err != nil || len(run.Merged) != 1 || !run.Merged[0].Applied {
		t.Fatalf("run = %+v %v", run, err)
	}
	if got := mustGet(t, s, "pilot-start"); got.Replacement != "pilot-history" || !strings.Contains(got.Body, "PID 4242") {
		t.Fatalf("original = %+v, want archived with its text", got)
	}
}

func rewritePlan(source, name, body string) MindPlan {
	var p MindPlan
	p.Rewrite = append(p.Rewrite, struct {
		Source      string `json:"source"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Body        string `json:"body"`
		Why         string `json:"why"`
	}{source, name, "past " + source, body, "date passed"})
	return p
}

// A rewrite needs a date before today in the note; one that rewords a line
// waits for the person like any other merge that changes a lasting line.
func TestMindRewritesOnlyANoteWhoseDatePassedAndListsIt(t *testing.T) {
	s, dir := mindStore(t,
		note("freeze-until", "Staging is frozen until 2020-01-05.\n"),
		note("freeze-later", "Staging is frozen until 2099-01-05.\n"),
		note("freeze-plain", "Staging is frozen.\n"),
		note("other-b", "b\n"), note("other-c", "c\n"))
	in := dueInput(t, s, dir)
	plan := rewritePlan("freeze-until", "freeze-until-past", "Staging was frozen until 2020-01-05.\n")
	plan.Rewrite = append(plan.Rewrite, rewritePlan("freeze-later", "freeze-later-past", "Staging was frozen until 2099-01-05.\n").Rewrite...)
	plan.Rewrite = append(plan.Rewrite, rewritePlan("freeze-plain", "freeze-plain-past", "Staging was frozen.\n").Rewrite...)
	run, err := s.ApplyMind(in, plan, "run-1", time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Rewritten) != 1 || run.Rewritten[0].Name != "freeze-until-past" || run.Rewritten[0].Applied || run.Refused["no_passed_date"] != 2 {
		t.Fatalf("run = %+v", run)
	}
	if len(run.Review) != 1 || run.Review[0].Name != "freeze-until" || run.Review[0].Replacement != "freeze-until-past" {
		t.Fatalf("review = %+v", run.Review)
	}
	if got := mustGet(t, s, "freeze-until"); got.Storage.archived() {
		t.Fatal("a rewrite that reworded a line archived its source")
	}
}

func regroupPlan(name, group string) MindPlan {
	var p MindPlan
	p.Regroup = append(p.Regroup, struct {
		Name  string `json:"name"`
		Group string `json:"group"`
		Why   string `json:"why"`
	}{name, group, "subject"})
	return p
}

// A group move needs an existing group other than the note's own and never
// leaves a note resident; the text stays as it was.
func TestMindRegroupsOnlyIntoAnotherExistingGroup(t *testing.T) {
	s := New(t.TempDir())
	for _, g := range []string{"build-test", "cloud-deploy"} {
		if _, err := s.SetGroup(mindKey, g, "about "+g); err != nil {
			t.Fatal(err)
		}
	}
	ci := note("ci-cache", "CI shares one Go cache.\n")
	ci.Group = "cloud-deploy"
	stamp := note("deploy-stamp", "Check BUILD.json.\n")
	stamp.Group = "cloud-deploy"
	for _, e := range []Entry{ci, stamp, note("r-one", "1\n"), note("r-two", "2\n"), note("r-three", "3\n")} {
		if _, err := s.Add(mindKey, e); err != nil {
			t.Fatal(err)
		}
	}
	dir, _ := s.Dir(mindKey)
	in := dueInput(t, s, dir)
	if !strings.Contains(in.Material, "build-test | about build-test") {
		t.Fatal("the material does not list the groups")
	}
	plan := regroupPlan("ci-cache", "build-test")
	for _, extra := range []MindPlan{regroupPlan("deploy-stamp", "cloud-deploy"), regroupPlan("r-one", "nowhere"), regroupPlan("r-two", ""), regroupPlan("ci-cache", "cloud-deploy")} {
		plan.Regroup = append(plan.Regroup, extra.Regroup...)
	}
	run, err := s.ApplyMind(in, plan, "run-1", time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Regrouped) != 1 || run.Regrouped[0] != (MindRegroup{Name: "ci-cache", From: "cloud-deploy", To: "build-test", Why: "subject"}) ||
		run.Refused["bad_group"] != 3 || run.Refused["not_shown_or_changed"] != 1 {
		t.Fatalf("run = %+v", run)
	}
	if got := mustGet(t, s, "ci-cache"); got.Group != "build-test" || got.Body != ci.Body || got.Storage.archived() {
		t.Fatalf("moved note = %+v", got)
	}
}

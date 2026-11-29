package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/planner"
)

// TestInstalledAgentsProjectDreamEval runs the model dream on the synthetic
// cases with a real installed agent, so it is opt-in:
// CLAWDLINE_PROJECT_DREAM_EVAL=claude (or codex). Each case is one real
// prompt on the person's subscription. It fails only on a wrong move.
//
// CLAWDLINE_PROJECT_DREAM_REAL=<directory> instead runs one day's passes on
// a copy of a real Project memory directory (never the live one) and writes
// what it did under CLAWDLINE_PROJECT_DREAM_OUT for a person to read. Real
// memory stays on this machine; nothing of it belongs in the repository.
func TestInstalledAgentsProjectDreamEval(t *testing.T) {
	assistant := os.Getenv("CLAWDLINE_PROJECT_DREAM_EVAL")
	if assistant == "" {
		t.Skip("set CLAWDLINE_PROJECT_DREAM_EVAL=claude or codex to run real prompts")
	}
	ask := func(in MindInput) MindPlan {
		raw, err := planner.New().ProjectDream(context.Background(), assistant, MindPrompt, in.Material, MindSchema)
		if err != nil {
			t.Fatalf("model: %v", err)
		}
		var plan MindPlan
		if err := json.Unmarshal(raw, &plan); err != nil {
			t.Fatalf("answer: %v", err)
		}
		return plan
	}
	if real := os.Getenv("CLAWDLINE_PROJECT_DREAM_REAL"); real != "" {
		mindRealDryRun(t, real, os.Getenv("CLAWDLINE_PROJECT_DREAM_OUT"), ask)
		return
	}
	var total dreamEvalScore
	var rows []string
	for _, c := range loadDreamEval(t) {
		s := New(t.TempDir())
		for slug, about := range c.Groups {
			if _, err := s.SetGroup(mindKey, slug, about); err != nil {
				t.Fatalf("%s: %v", c.ID, err)
			}
		}
		var entries []Entry
		for _, e := range c.Entries {
			entry := Entry{Name: e.Name, Description: e.Description, Type: Type(e.Type), Group: e.Group, Body: e.Body}
			if _, err := s.Add(mindKey, entry); err != nil {
				t.Fatalf("%s: %v", c.ID, err)
			}
			entries = append(entries, entry)
		}
		in := buildMind(entries, entries, MindState{}, false, c.Groups)
		in.Key, in.Day, in.Material = mindKey, "2026-11-28", "Today: 2026-11-28\n\n"+in.Material
		run, err := s.ApplyMind(in, ask(in), c.ID, time.Now(), false)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		plan := DreamPlan{}
		for _, a := range run.Archived {
			plan.Archive = append(plan.Archive, a)
		}
		for _, m := range run.Merged {
			for _, src := range m.Sources {
				if m.Applied {
					plan.Archive = append(plan.Archive, DreamChange{Name: src, Replacement: m.Name})
				}
			}
		}
		for _, m := range run.Rewritten {
			if m.Applied {
				plan.Archive = append(plan.Archive, DreamChange{Name: m.Sources[0], Replacement: m.Name})
			}
		}
		regrouped := map[string]string{}
		for _, g := range run.Regrouped {
			regrouped[g.Name] = g.To
		}
		plan.Review = run.Review
		score := scoreDream(c, plan, regrouped)
		if len(score.Wrong) > 0 {
			t.Errorf("%s: wrong moves %v", c.ID, score.Wrong)
		}
		total.Expected += score.Expected
		total.Auto += score.Auto
		total.Suggested += score.Suggested
		total.Missed += score.Missed
		total.KeepSuggested += score.KeepSuggested
		rows = append(rows, fmt.Sprintf("%-26s %-10s expected %d auto %d suggested %d missed %d keep-suggested %d refused %v",
			c.ID, c.Kind, score.Expected, score.Auto, score.Suggested, score.Missed, score.KeepSuggested, run.Refused))
	}
	t.Logf("model dream (%s) on %d cases:\n%s\ntotal: expected %d, auto %d, suggested %d, missed %d, keep entries suggested %d",
		assistant, len(rows), strings.Join(rows, "\n"), total.Expected, total.Auto, total.Suggested, total.Missed, total.KeepSuggested)
}

func mindRealDryRun(t *testing.T, source, out string, ask func(MindInput) MindPlan) {
	if out == "" {
		t.Fatal("set CLAWDLINE_PROJECT_DREAM_OUT to a scratch directory")
	}
	s := New(t.TempDir())
	dir, _ := s.Dir(mindKey)
	if err := os.CopyFS(dir, os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	// CopyFS writes new files; the bookmark and quiet time read the
	// originals' write times.
	files, _ := os.ReadDir(source)
	for _, f := range files {
		if info, err := f.Info(); err == nil {
			_ = os.Chtimes(filepath.Join(dir, f.Name()), info.ModTime(), info.ModTime())
		}
	}
	now := time.Now()
	var report strings.Builder
	for pass := range MindTidyRuns {
		// Each batch runs after the store is quiet again, as the daemon's
		// five-minute tick would find it.
		now = now.Add(2 * DreamQuietTime)
		in, due, err := s.MindDue(mindKey, now)
		if err != nil {
			t.Fatal(err)
		}
		if !due {
			fmt.Fprintf(&report, "pass %d: not due\n", pass)
			break
		}
		start := time.Now()
		run, err := s.ApplyMind(in, ask(in), fmt.Sprint(pass), now, false)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&report, "pass %d: tidy=%v material %d bytes, read %d notes, %s; archived %d, merges %d, refused %v\n",
			pass, in.Tidy, len(in.Material), run.Focus, time.Since(start).Round(time.Second), len(run.Archived), len(run.Merged), run.Refused)
		for _, a := range run.Archived {
			fmt.Fprintf(&report, "  archive %s -> %s: %s\n", a.Name, a.Replacement, a.Description)
		}
		for _, m := range run.Merged {
			fmt.Fprintf(&report, "  merge %v -> %s applied=%v\n", m.Sources, m.Name, m.Applied)
		}
	}
	counts := StorageCounts{}
	if entries, err := readEntries(dir, false); err == nil {
		counts = countStorage(entries)
	}
	fmt.Fprintf(&report, "after: active %d, pending %d, archived %d\n", counts.Active, counts.Pending, counts.Archived)
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "report.txt"), []byte(report.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(out, "after"), os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	t.Log(report.String())
}

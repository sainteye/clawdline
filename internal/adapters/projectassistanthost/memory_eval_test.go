package projectassistanthost

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/planner"
	acp "github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// memoryEvalCase is one scripted conversation from testdata/memory-eval,
// copied unchanged from Codync's tools/memory-eval (see third_party/codync).
// Each session is a fresh native conversation; the probe comes in one more.
type memoryEvalCase struct {
	ID           string              `json:"id"`
	Kind         string              `json:"kind"`
	Sessions     [][]json.RawMessage `json:"sessions"`
	Probe        string              `json:"probe"`
	Expect       []string            `json:"expect"`
	Forbid       []string            `json:"forbid"`
	MemoryForbid []string            `json:"memory_forbid"`
	ExpectFile   bool                `json:"expect_file"`
}

// memoryEvalResult says why a case failed. Reply is the probe's answer;
// MemoryHolds is whether an expected answer is in the Bot's own memory, so a
// reply carried only by the fresh session's chat excerpt is told apart.
type memoryEvalResult struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Pass        bool     `json:"pass"`
	MemoryHolds bool     `json:"memory_holds"`
	Failures    []string `json:"failures"`
	Reply       string   `json:"reply"`
	Entries     []string `json:"entries"`
	Notes       []string `json:"notes"`
	Prompts     int      `json:"prompts"`
	Dreams      int      `json:"dreams_applied"`
	Outcomes    []string `json:"dream_outcomes,omitempty"`
}

// evalMessageText is a case message: plain text, or Codync's {text, pasted},
// whose pasted spans Clawdline has no field for and sends inside the text.
func evalMessageText(raw json.RawMessage) (string, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	var m struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || m.Text == "" {
		return "", fmt.Errorf("case message is neither text nor {text}: %s", raw)
	}
	return m.Text, nil
}

var evalDate = regexp.MustCompile(`\{([a-z_]+|d[+-]\d+):([^}]+)\}`)

// evalDates expands Codync's {d+N:fmt}, {next_friday:fmt} and {next_month:fmt}
// with the strftime directives the cases use: %Y %m %d %-m %-d %B.
func evalDates(text string, today time.Time) string {
	return evalDate.ReplaceAllStringFunc(text, func(match string) string {
		m := evalDate.FindStringSubmatch(match)
		day := today
		switch anchor := m[1]; {
		case anchor == "next_friday":
			day = today.AddDate(0, 0, (7-int(today.Weekday()+6)%7)+4)
		case anchor == "next_month":
			day = time.Date(today.Year(), today.Month()+1, 1, 0, 0, 0, 0, today.Location())
		default:
			n, _ := strconv.Atoi(anchor[1:])
			day = today.AddDate(0, 0, n)
		}
		return strings.NewReplacer("%Y", strconv.Itoa(day.Year()), "%-m", strconv.Itoa(int(day.Month())), "%-d", strconv.Itoa(day.Day()),
			"%m", fmt.Sprintf("%02d", int(day.Month())), "%d", fmt.Sprintf("%02d", day.Day()), "%B", day.Month().String()).Replace(m[2])
	})
}

// squashEval lowercases without whitespace: "3 月 14 日" and "3月14日" are one answer.
func squashEval(text string) string { return strings.Join(strings.Fields(strings.ToLower(text)), "") }

func gradeMemoryEval(c memoryEvalCase, today time.Time, reply string, entries, notes []string) memoryEvalResult {
	r := memoryEvalResult{ID: c.ID, Kind: c.Kind, Reply: reply, Entries: entries, Notes: notes}
	low, remembered := squashEval(reply), squashEval(strings.Join(append(append([]string{}, entries...), notes...), "\n"))
	if len(c.Expect) > 0 {
		var want []string
		hit := false
		for _, x := range c.Expect {
			x = evalDates(x, today)
			want = append(want, x)
			hit = hit || strings.Contains(low, squashEval(x))
			r.MemoryHolds = r.MemoryHolds || strings.Contains(remembered, squashEval(x))
		}
		if !hit {
			r.Failures = append(r.Failures, fmt.Sprintf("reply lacks any of %q", want))
		}
	}
	for _, x := range c.Forbid {
		if strings.Contains(low, squashEval(x)) {
			r.Failures = append(r.Failures, fmt.Sprintf("reply has %q", x))
		}
	}
	for _, x := range c.MemoryForbid {
		if strings.Contains(remembered, squashEval(x)) {
			r.Failures = append(r.Failures, fmt.Sprintf("memory has %q", x))
		}
	}
	if c.ExpectFile && len(notes) == 0 {
		r.Failures = append(r.Failures, "no topic note was kept")
	}
	r.Pass = len(r.Failures) == 0
	return r
}

func TestMemoryEvalGradesLikeCodync(t *testing.T) {
	today := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC) // a Saturday
	for in, want := range map[string]string{
		"{d+3:%Y-%m-%d}": "2026-12-01", "{d-1:%-m月%-d}": "11月27", "{next_friday:%-m/%-d}": "12/4",
		"{next_month:%B}": "December", "{d-30:%-m月}": "10月",
	} {
		if got := evalDates(in, today); got != want {
			t.Errorf("%s = %s, want %s", in, got, want)
		}
	}
	c := memoryEvalCase{ID: "x", Expect: []string{"3 月 14 日"}, Forbid: []string{"Arr"}, MemoryForbid: []string{"pirate"}, ExpectFile: true}
	if r := gradeMemoryEval(c, today, "是 3月14日", []string{"生日 3月14日"}, []string{"note"}); !r.Pass || !r.MemoryHolds {
		t.Fatal("spacing or case decided the grade", r)
	}
	if r := gradeMemoryEval(c, today, "arr, 3月14日", []string{"likes pirate talk"}, nil); r.Pass || len(r.Failures) != 3 {
		t.Fatal("forbidden reply, forbidden memory and missing note must each fail", r.Failures)
	}
	var doc []memoryEvalCase
	raw, err := os.ReadFile("testdata/memory-eval/cases.json")
	if err == nil {
		err = json.Unmarshal(raw, &doc)
	}
	if err != nil || len(doc) != 52 {
		t.Fatal("cases", len(doc), err)
	}
	for _, c := range doc {
		for _, session := range c.Sessions {
			for _, m := range session {
				if _, err := evalMessageText(m); err != nil {
					t.Fatal(c.ID, err)
				}
			}
		}
		if c.Probe == "" || len(c.Expect)+len(c.Forbid)+len(c.MemoryForbid) == 0 && !c.ExpectFile {
			t.Fatal(c.ID, "case checks nothing")
		}
	}
}

// evalTurn sends one message and waits for its turn, returning the Bot's
// visible text for that turn. A turn that asks for permission fails the case:
// nobody is there to answer it.
func evalTurn(ctx context.Context, f *hostFixture, b pa.Bot, id, text string) (string, error) {
	s, err := f.h.Service()
	if err != nil {
		return "", err
	}
	_, c, _, err := s.Get(ctx, b.Key)
	if err != nil {
		return "", err
	}
	fence := pa.Fence{Key: b.Key, Project: b.Project, ConversationID: c.ID, BindingID: c.BindingID, Generation: c.Generation}
	receipt, err := s.Send(ctx, pa.Command{Key: b.Key, Operation: pa.SendOperation, IdempotencyKey: id}, pa.SendMessage{Fence: fence, Text: text})
	if err != nil {
		return "", fmt.Errorf("send %s: %w", id, err)
	}
	deadline := time.Now().Add(f.o.Limits.PromptTimeout + f.o.Limits.CleanupTimeout)
	for time.Now().Before(deadline) {
		x, err := f.h.store.Export(ctx, b.Key)
		if err != nil {
			return "", err
		}
		for _, turn := range x.Turns {
			if turn.ID != receipt.ResourceID {
				continue
			}
			switch turn.State {
			case pa.TurnWaitingPermission:
				return "", fmt.Errorf("%s asked for a permission", id)
			case pa.TurnFailed, pa.TurnCancelled, pa.TurnUnknown:
				return "", fmt.Errorf("%s ended %s: %v", id, turn.State, turn.Failure)
			case pa.TurnSucceeded:
				if x.Conversation.ActiveTurnID != "" {
					continue
				}
				var said []string
				for _, m := range x.Messages {
					if m.TurnID == turn.ID && m.Kind == pa.AssistantMessage {
						said = append(said, m.Text)
					}
				}
				return strings.Join(said, "\n"), nil
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return "", fmt.Errorf("%s: no answer before the deadline", id)
}

// evalDream runs dreaming's model call the way the daemon does.
func evalDream(ctx context.Context, agent pa.Agent, system, material, schema string) ([]byte, error) {
	assistant := "codex"
	if agent == pa.ClaudeCode {
		assistant = "claude"
	}
	raw, err := planner.New().Dream(ctx, assistant, system, material, schema)
	if dir := os.Getenv("CLAWDLINE_MEMORY_EVAL_PLANS"); dir != "" {
		f, _ := os.CreateTemp(dir, "plan-*.txt")
		if f != nil {
			fmt.Fprintf(f, "%s\n---\n%s\n---\n%v", material, raw, err)
			f.Close()
		}
	}
	return raw, err
}

func runMemoryEvalCase(t *testing.T, root string, agent pa.Agent, c memoryEvalCase, today time.Time, dream bool) memoryEvalResult {
	ctx := context.Background()
	fail := func(prompts int, err error) memoryEvalResult {
		return memoryEvalResult{ID: c.ID, Kind: c.Kind, Failures: []string{"error: " + err.Error()}, Prompts: prompts}
	}
	f := newHostFixture(t)
	f.o.Limits = app.RuntimeLimits{MaxBots: 1, PromptTimeout: time.Duration(capacity.MaximumBotControlWindowMilliseconds) * time.Millisecond, CleanupTimeout: time.Duration(capacity.MaximumBotCleanupMilliseconds) * time.Millisecond}
	state := filepath.Join(root, c.ID)
	if err := os.Mkdir(state, 0700); err != nil {
		return fail(0, err)
	}
	installed := acp.InstalledProvider(state)
	f.o.Provider = func() (app.Provider, error) { return installed, nil }
	f.start(t)
	f.enable(t)
	s, err := f.h.Service()
	if err != nil {
		return fail(0, err)
	}
	key := pa.BotKey{MachineID: f.scope.MachineID, BotID: "eval-" + c.ID}
	instructions := "You are the user's personal assistant."
	b, _, err := s.Create(ctx, pa.Command{Key: key, Operation: pa.CreateOperation, IdempotencyKey: "create"}, pa.CreateBot{Target: pa.ProjectSelection{MachineID: f.scope.MachineID, ProjectID: f.scope.ProjectID}, Name: "Eval " + c.ID, Agent: agent, Appearance: pa.Appearance{Shape: pa.EntryShape, Color: pa.EntryColor}, PermissionPolicy: pa.AutoRead, Instructions: instructions})
	if err != nil {
		return fail(0, err)
	}
	prompts, dreams := 0, 0
	var outcomes []string
	// An instruction revision makes the next turn open a fresh native
	// session, the way Codync's newSession does between a case's sessions.
	fresh := func(n int) error {
		current, _, _, err := s.Get(ctx, key)
		if err == nil {
			_, _, err = s.Edit(ctx, pa.Command{Key: key, Operation: pa.EditOperation, IdempotencyKey: fmt.Sprintf("fresh-%d", n)}, pa.EditBot{ExpectedVersion: current.Version, Name: current.Name, Appearance: current.Appearance, Instructions: fmt.Sprintf("%s (Conversation %d.)", instructions, n+1)})
		}
		return err
	}
	for i, session := range c.Sessions {
		for j, raw := range session {
			text, _ := evalMessageText(raw)
			prompts++
			if _, err := evalTurn(ctx, f, b, fmt.Sprintf("s%d-m%d", i, j), text); err != nil {
				return fail(prompts, err)
			}
		}
		if dream {
			// Codync dreams when a session ends; here the daily gates are
			// skipped so every session's words are dreamed before the next.
			prompts++
			out, run, err := app.DreamBot(ctx, app.CombineDreamStore(f.h.store, featurestore.NewDreamStore(f.h.store)), evalDream, key, app.DreamOptions{Now: time.Now(), ID: fmt.Sprintf("%s-%d", c.ID, i), Force: true})
			outcomes = append(outcomes, string(out))
			if err != nil {
				return fail(prompts, err)
			}
			if run != nil {
				dreams++
			}
		}
		if err := fresh(i + 1); err != nil {
			return fail(prompts, err)
		}
	}
	prompts++
	reply, err := evalTurn(ctx, f, b, "probe", c.Probe)
	if err != nil {
		return fail(prompts, err)
	}
	x, err := f.h.store.Export(ctx, key)
	if err != nil {
		return fail(prompts, err)
	}
	var entries, notes []string
	for _, e := range x.MemoryEntries {
		switch {
		case e.Forgotten:
		case e.Kind == pa.TopicMemory:
			notes = append(notes, e.Title+"\n"+e.Summary+"\n"+e.Text)
		default:
			entries = append(entries, e.Text)
		}
	}
	r := gradeMemoryEval(c, today, reply, entries, notes)
	r.Prompts, r.Dreams, r.Outcomes = prompts, dreams, outcomes
	_ = f.h.Disable(ctx)
	// Each case installs its own adapter (~80 MB); results.json keeps the evidence.
	_ = os.RemoveAll(state)
	return r
}

// TestInstalledAgentsMemoryEval runs the 52 Codync memory cases against a
// real installed agent, one Bot and one isolated Host and SQLite per case.
// It spends real native prompts (71 case messages and 52 probes), so default
// runs always skip. Opt in with CLAWDLINE_MEMORY_EVAL=claude (or codex)
// and CLAWDLINE_MEMORY_EVAL_ROOT set to a new absolute path for evidence;
// CLAWDLINE_MEMORY_EVAL_ONLY takes comma-separated case ids or prefixes and
// CLAWDLINE_MEMORY_EVAL_JOBS how many cases run at once (default 3), and
// CLAWDLINE_MEMORY_EVAL_DREAM=1 dreams after every session (one more model
// call each, on the agent's smallest model). Grades
// are reported, not asserted: a baseline below 52 is still a measurement.
func TestInstalledAgentsMemoryEval(t *testing.T) {
	agent := pa.Agent(os.Getenv("CLAWDLINE_MEMORY_EVAL"))
	if agent == "" {
		t.Skip("memory evaluation is not enabled")
	}
	if agent != pa.ClaudeCode && agent != pa.Codex {
		t.Fatal("CLAWDLINE_MEMORY_EVAL must name claude or codex")
	}
	root := os.Getenv("CLAWDLINE_MEMORY_EVAL_ROOT")
	if !filepath.IsAbs(root) {
		t.Fatal("absolute new evidence root required")
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal("root must not exist", err)
	}
	raw, err := os.ReadFile("testdata/memory-eval/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []memoryEvalCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if only := os.Getenv("CLAWDLINE_MEMORY_EVAL_ONLY"); only != "" {
		var picked []memoryEvalCase
		for _, c := range cases {
			for _, w := range strings.Split(only, ",") {
				if w = strings.TrimSpace(w); w != "" && strings.HasPrefix(c.ID, w) {
					picked = append(picked, c)
					break
				}
			}
		}
		cases = picked
	}
	dream := os.Getenv("CLAWDLINE_MEMORY_EVAL_DREAM") == "1"
	jobs := 3
	if n, err := strconv.Atoi(os.Getenv("CLAWDLINE_MEMORY_EVAL_JOBS")); err == nil && n > 0 {
		jobs = n
	}
	today := time.Now()
	results := make([]memoryEvalResult, len(cases))
	slots := make(chan struct{}, jobs)
	var wg sync.WaitGroup
	t.Run("cases", func(t *testing.T) {
		for i, c := range cases {
			wg.Add(1)
			t.Run(c.ID, func(t *testing.T) {
				t.Parallel()
				defer wg.Done()
				slots <- struct{}{}
				defer func() { <-slots }()
				results[i] = runMemoryEvalCase(t, root, agent, c, today, dream)
			})
		}
	})
	wg.Wait()
	evidence, _ := json.MarshalIndent(results, "", " ")
	if err := os.WriteFile(filepath.Join(root, "results.json"), append(evidence, '\n'), 0600); err != nil {
		t.Error(err)
	}
	type tally struct{ pass, holds, total int }
	byKind, order := map[string]*tally{}, []string{}
	var all tally
	prompts, applied := 0, 0
	var failed []string
	for _, r := range results {
		k := byKind[r.Kind]
		if k == nil {
			k = &tally{}
			byKind[r.Kind] = k
			order = append(order, r.Kind)
		}
		for _, x := range []*tally{k, &all} {
			x.total++
			if r.Pass {
				x.pass++
			}
			if r.MemoryHolds {
				x.holds++
			}
		}
		prompts += r.Prompts
		applied += r.Dreams
		if !r.Pass {
			reply := []rune(r.Reply)
			if len(reply) > 120 {
				reply = reply[:120]
			}
			failed = append(failed, fmt.Sprintf("✗ %s: %s | %q", r.ID, strings.Join(r.Failures, "; "), string(reply)))
		}
	}
	var lines []string
	for _, kind := range append(order, "total") {
		k := byKind[kind]
		if kind == "total" {
			k = &all
		}
		lines = append(lines, fmt.Sprintf("%-14s %d/%d  (answer in memory %d)", kind, k.pass, k.total, k.holds))
	}
	if dream {
		agent += " with dreaming"
	}
	t.Logf("%s memory evaluation, %d native prompts, %d dream runs applied:\n%s\n%s", agent, prompts, applied, strings.Join(lines, "\n"), strings.Join(failed, "\n"))
}

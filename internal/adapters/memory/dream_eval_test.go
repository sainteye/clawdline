package memory

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// dreamEvalCase is one synthetic Project memory with what a good dream does
// to it: which entries leave the live set for which replacement, which pairs
// say the same thing, which need rewriting because time passed, and which
// must stay as they are.
type dreamEvalCase struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Note string `json:"note"`
	// Groups are the Project's groups (slug to description) the entries use.
	Groups  map[string]string `json:"groups"`
	Entries []struct {
		Name, Description, Type, Group, Body string
	} `json:"entries"`
	Expect struct {
		Archive map[string]string `json:"archive"`
		Merge   [][2]string       `json:"merge"`
		Rewrite []string          `json:"rewrite"`
		Regroup map[string]string `json:"regroup"`
		Keep    []string          `json:"keep"`
	} `json:"expect"`
}

// dreamEvalScore counts expected changes a dream made by itself (auto), only
// offered for review (suggested) or missed. A move nobody expected, or one
// that touches an entry that must stay, is a wrong move.
type dreamEvalScore struct {
	Expected, Auto, Suggested, Missed int
	Wrong                             []string
	KeepSuggested                     int
}

func loadDreamEval(t *testing.T) []dreamEvalCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/dream-eval/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Today string          `json:"today"`
		Cases []dreamEvalCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Cases
}

// regrouped is each entry a model dream moved, to its new group; the
// rule-based dream moves none.
func scoreDream(c dreamEvalCase, plan DreamPlan, regrouped map[string]string) dreamEvalScore {
	var s dreamEvalScore
	archived := map[string]string{}
	for _, row := range plan.Archive {
		archived[row.Name] = row.Replacement
	}
	reviewed := map[string]string{}
	for _, row := range plan.Review {
		reviewed[row.Name] = row.Replacement
	}
	expected := map[string]bool{}
	tally := func(auto, suggested bool) {
		s.Expected++
		switch {
		case auto:
			s.Auto++
		case suggested:
			s.Suggested++
		default:
			s.Missed++
		}
	}
	for name, next := range c.Expect.Archive {
		expected[name] = true
		_, offered := reviewed[name]
		got, moved := archived[name]
		tally(moved && got == next, offered || moved)
	}
	for _, pair := range c.Expect.Merge {
		expected[pair[0]], expected[pair[1]] = true, true
		auto := archived[pair[0]] == pair[1] || archived[pair[1]] == pair[0] ||
			archived[pair[0]] != "" && archived[pair[0]] == archived[pair[1]]
		_, a := reviewed[pair[0]]
		_, b := reviewed[pair[1]]
		tally(auto, a || b)
	}
	for _, name := range c.Expect.Rewrite {
		// No rule rewrites an entry; only a model can.
		expected[name] = true
		_, offered := reviewed[name]
		tally(archived[name] != "", offered)
	}
	for name, group := range c.Expect.Regroup {
		tally(regrouped[name] == group, false)
	}
	for name, next := range archived {
		if !expected[name] || slices.Contains(c.Expect.Keep, name) {
			s.Wrong = append(s.Wrong, name+" → "+next)
		}
	}
	for name, group := range regrouped {
		if c.Expect.Regroup[name] != group {
			s.Wrong = append(s.Wrong, name+" → group "+group)
		}
	}
	for _, name := range c.Expect.Keep {
		if _, ok := reviewed[name]; ok {
			s.KeepSuggested++
		}
	}
	return s
}

// The synthetic cases measure what the rule-based dream does today; a model
// dream is measured against the same file later. Today's rules may miss, but
// they must never move an entry nobody expected to move.
func TestProjectDreamEvalCases(t *testing.T) {
	var total dreamEvalScore
	var rows []string
	for _, c := range loadDreamEval(t) {
		var entries []Entry
		for _, e := range c.Entries {
			entry := Entry{Name: e.Name, Description: e.Description, Type: Type(e.Type), Group: e.Group, Body: e.Body}
			if err := Validate(entry); err != nil {
				t.Fatalf("%s: %s: %v", c.ID, e.Name, err)
			}
			entries = append(entries, entry)
		}
		s := scoreDream(c, planDream(entries, dreamStamp{}), nil)
		if len(s.Wrong) > 0 {
			t.Errorf("%s: wrong moves %v", c.ID, s.Wrong)
		}
		total.Expected += s.Expected
		total.Auto += s.Auto
		total.Suggested += s.Suggested
		total.Missed += s.Missed
		total.KeepSuggested += s.KeepSuggested
		rows = append(rows, fmt.Sprintf("%-26s %-10s expected %d auto %d suggested %d missed %d keep-suggested %d", c.ID, c.Kind, s.Expected, s.Auto, s.Suggested, s.Missed, s.KeepSuggested))
	}
	t.Logf("rule-based dream on %d cases:\n%s\ntotal: expected %d, auto %d, suggested %d, missed %d, keep entries suggested %d",
		len(rows), strings.Join(rows, "\n"), total.Expected, total.Auto, total.Suggested, total.Missed, total.KeepSuggested)
}

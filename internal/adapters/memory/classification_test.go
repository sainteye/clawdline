package memory

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An entry may say which check enforces it, or why it needs judgment; the
// line is optional, survives its file, and the two forms exclude each other.
func TestAnEntryMayNameTheCheckThatEnforcesIt(t *testing.T) {
	s := New(t.TempDir())
	dir, _ := s.Dir(testKey)
	enforced := invented("bounds-are-registered", TypeFeedback)
	enforced.EnforcedBy = "TestEveryBoundIsRegistered"
	judged := invented("tone-of-replies", TypeFeedback)
	judged.NeedsJudgment = "whether a reply reads as a person wrote it"
	for _, e := range []Entry{enforced, judged} {
		if out, err := s.Add(testKey, e); err != nil || out != Created {
			t.Fatalf("add %s: %v %v", e.Name, out, err)
		}
		if got, err := s.Get(testKey, e.Name); err != nil || got != e {
			t.Fatalf("got %+v, %v; want %+v", got, err, e)
		}
		if out, err := s.Add(testKey, e); err != nil || out != Unchanged {
			t.Fatalf("the same add again: %v %v", out, err)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(dir, enforced.Name+".md"))
	if !strings.Contains(string(raw), "\nmetadata:\n  type: feedback\n  enforced_by: TestEveryBoundIsRegistered\n---\n") {
		t.Fatalf("enforced_by is not in the entry's metadata:\n%s", raw)
	}

	// A value that opens like a quote or a folded block reads back as written.
	for i, v := range []string{`"tools/check-private.sh"`, "> not folded", "'single'", "tools/check.sh: the commit gate"} {
		odd := invented("odd-check", TypeProject)
		odd.EnforcedBy = v
		write := s.Update
		if i == 0 {
			write = s.Add
		}
		if _, err := write(testKey, odd); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Get(testKey, odd.Name); err != nil || got.EnforcedBy != v {
			t.Fatalf("enforced_by %q read back as %q (%v)", v, got.EnforcedBy, err)
		}
	}

	// Clearing the line on update leaves an unclassified entry.
	cleared := enforced
	cleared.EnforcedBy = ""
	if out, err := s.Update(testKey, cleared); err != nil || out != Updated {
		t.Fatalf("clear: %v %v", out, err)
	}
	if got, _ := s.Get(testKey, enforced.Name); got != cleared {
		t.Fatalf("cleared entry read back as %+v", got)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, enforced.Name+".md")); strings.Contains(string(raw), "enforced_by") {
		t.Fatalf("a cleared entry still names a check:\n%s", raw)
	}

	both := invented("both-forms", TypeFeedback)
	both.EnforcedBy, both.NeedsJudgment = "TestSomething", "and also judgment"
	for _, bad := range []Entry{
		both,
		{Name: "multi-line", Description: "d", Type: TypeUser, Body: "b\n", EnforcedBy: "one\ntwo"},
		{Name: "blank-check", Description: "d", Type: TypeUser, Body: "b\n", NeedsJudgment: "   "},
		{Name: "long-check", Description: "d", Type: TypeUser, Body: "b\n", EnforcedBy: strings.Repeat("x", ClassificationByteLimit+1)},
	} {
		if _, err := s.Add(testKey, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want %v", bad.Name, err, ErrInvalid)
		}
		if _, err := os.Stat(filepath.Join(dir, bad.Name+".md")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was written although refused", bad.Name)
		}
	}
	atBound := invented("long-enough", TypeUser)
	atBound.EnforcedBy = strings.Repeat("x", ClassificationByteLimit)
	if _, err := s.Add(testKey, atBound); err != nil {
		t.Fatalf("a check name at the bound: %v", err)
	}
}

// A file written before the field existed reads, lists and rewrites exactly
// as it did: absent is "not classified", and nothing is added to it.
func TestAnUnclassifiedEntryFileRoundTripsByteForByte(t *testing.T) {
	s := New(t.TempDir())
	dir, _ := s.Dir(testKey)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := "---\nname: older-lesson\ndescription: an invented lesson written before classification\nmetadata:\n  type: project\n---\n\nInvented body.\n"
	path := filepath.Join(dir, "older-lesson.md")
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := s.Get(testKey, "older-lesson")
	if err != nil || e.EnforcedBy != "" || e.NeedsJudgment != "" {
		t.Fatalf("legacy entry: %+v %v", e, err)
	}
	if Format(e) != legacy {
		t.Fatalf("Format changed a legacy entry:\n%q\nwant\n%q", Format(e), legacy)
	}
	if out, err := s.Update(testKey, e); err != nil || out != Unchanged {
		t.Fatalf("the same update: %v %v", out, err)
	}
	l, err := s.Listing(testKey)
	if err != nil || len(l.Entries) != 1 || l.Entries[0].EnforcedBy != "" {
		t.Fatalf("listing: %+v %v", l.Entries, err)
	}
	e.Body = "Changed body.\n"
	if out, err := s.Update(testKey, e); err != nil || out != Updated {
		t.Fatalf("update: %v %v", out, err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != strings.Replace(legacy, "Invented body.", "Changed body.", 1) {
		t.Fatalf("an unclassified update wrote:\n%s", raw)
	}
}

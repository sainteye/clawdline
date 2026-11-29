package memory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRelatedDeliveriesRequireReviewAndMergePreservesTheOriginal(t *testing.T) {
	s := New(t.TempDir())
	old := invented("feature-local-20261001", TypeProject)
	next := invented("feature-shipped-20261002", TypeProject)
	old.Body = "Original-only validation evidence.\n"
	seed(t, s, old, next)
	plan, err := s.PlanDream(testKey)
	if err != nil || len(plan.Archive) != 0 || len(plan.Review) != 1 || plan.Review[0].Reason != "related_delivery" {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	before := ReviewRequest{Action: "merge", Expected: EntryRevision(old), Replacement: next.Name,
		ExpectedReplacement: EntryRevision(next), Body: "Combined delivery and validation.\n"}
	next.Body = "Newly observed deployment evidence.\n"
	if _, err := s.Update(testKey, next); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Review(testKey, old.Name, before); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("stale review: %v", err)
	}
	before.ExpectedReplacement = EntryRevision(next)
	if result, err := s.Review(testKey, old.Name, before); result != Updated || err != nil {
		t.Fatalf("merge: %s %v", result, err)
	}
	if result, err := s.Review(testKey, old.Name, before); result != Unchanged || err != nil {
		t.Fatalf("merge retry: %s %v", result, err)
	}
	archived, err := s.Get(testKey, old.Name)
	if err != nil || archived.Body != old.Body || archived.Storage != archivedReviewed {
		t.Fatalf("archive: %+v %v", archived, err)
	}
	got, err := s.Get(testKey, next.Name)
	if err != nil || got.Body != before.Body {
		t.Fatalf("replacement: %+v %v", got, err)
	}
	names, err := s.Search(testKey, "ORIGINAL-ONLY")
	if err != nil || len(names) != 1 || names[0] != old.Name {
		t.Fatalf("archive search: %v %v", names, err)
	}
	if _, err := s.Restore(testKey, old.Name); err != nil {
		t.Fatal(err)
	}
	plan, err = s.PlanDream(testKey)
	if err != nil || len(plan.Review)+len(plan.Archive) != 0 {
		t.Fatalf("restored original was suggested again: %+v %v", plan, err)
	}
}

func TestKeepingAMemoryRemovesItFromSuggestions(t *testing.T) {
	s := New(t.TempDir())
	a := invented("old-local", TypeProject)
	b := invented("old-shipped", TypeProject)
	b.Description = a.Description
	seed(t, s, b, a)
	if _, err := s.Review(testKey, b.Name, ReviewRequest{Action: "keep", Expected: EntryRevision(b)}); err != nil {
		t.Fatal(err)
	}
	plan, err := s.PlanDream(testKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, suggestions := range [][]DreamChange{plan.Archive, plan.Review} {
		for _, suggestion := range suggestions {
			if strings.EqualFold(suggestion.Name, b.Name) {
				t.Fatalf("retained memory was suggested: %+v", suggestion)
			}
		}
	}
}

func TestRetryingRestoreRepairsItsIndex(t *testing.T) {
	s := New(t.TempDir())
	original := invented("original-to-restore", TypeReference)
	original.Storage = archivedReviewed
	original.Replacement = "current"
	seed(t, s, original, invented("current", TypeReference))
	dir, err := s.Dir(testKey)
	if err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(dir, IndexFile)
	if err := os.Mkdir(index, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(testKey, original.Name); err == nil {
		t.Fatal("expected the index write to fail after restoring the entry")
	}
	restored, err := s.Get(testKey, original.Name)
	if err != nil || !restored.Storage.active() {
		t.Fatalf("entry was not restored: %+v %v", restored, err)
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if outcome, err := s.Restore(testKey, original.Name); err != nil || outcome != Unchanged {
		t.Fatalf("retrying restore: %q %v", outcome, err)
	}
	body, err := os.ReadFile(index)
	if err != nil || !strings.Contains(string(body), original.Name) {
		t.Fatalf("retry did not rebuild the index: %q %v", body, err)
	}
}
func writeRaw(t *testing.T, s *Store, name, text string) string {
	t.Helper()
	dir, err := s.Dir(testKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".md")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestArchivingAnOriginalAloneKeepsItsBytesAndRestoreReturnsIt(t *testing.T) {
	s := New(t.TempDir())
	// CRLF, custom metadata and a body that looks like a header: everything
	// but the marker line must survive byte for byte.
	original := "---\r\nname: lone-original\r\ndescription: an invented lesson\r\nmetadata:\r\n  type: project\r\n  record: historic\r\n---\r\n\r\nBody line.\r\n---\r\nmetadata:\r\n"
	path := writeRaw(t, s, "lone-original", original)
	seed(t, s, invented("a-user-note", TypeUser), invented("a-feedback-note", TypeFeedback))
	entry, err := s.Get(testKey, "lone-original")
	if err != nil {
		t.Fatal(err)
	}
	revision := EntryRevision(entry)
	archive := ReviewRequest{Action: ArchiveOriginal, Expected: revision}
	for _, bad := range []ReviewRequest{
		{Action: ArchiveOriginal},
		{Action: ArchiveOriginal, Expected: revision, Replacement: "a-user-note"},
		{Action: ArchiveOriginal, Expected: revision, ExpectedReplacement: revision},
		{Action: ArchiveOriginal, Expected: revision, Body: "replacement text"},
	} {
		if _, err := s.Review(testKey, "lone-original", bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	for _, name := range []string{"a-user-note", "a-feedback-note"} {
		other, _ := s.Get(testKey, name)
		if _, err := s.Review(testKey, name, ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(other)}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s archived: %v", name, err)
		}
	}
	if _, err := s.Review(testKey, "no-such-note", archive); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := s.Review(testKey, "lone-original", ReviewRequest{Action: ArchiveOriginal, Expected: "stale"}); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("stale: %v", err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != original {
		t.Fatal("a refused review wrote to the original")
	}

	if result, err := s.Review(testKey, "lone-original", archive); result != Updated || err != nil {
		t.Fatalf("archive: %s %v", result, err)
	}
	marked := strings.Replace(original, "metadata:\r\n", "metadata:\r\n  "+archiveMarkKey+": true\r\n", 1)
	if raw, _ := os.ReadFile(path); string(raw) != marked {
		t.Fatalf("archived bytes:\n%q\nwant\n%q", raw, marked)
	}
	if result, err := s.Review(testKey, "lone-original", archive); result != Unchanged || err != nil {
		t.Fatalf("retry: %s %v", result, err)
	}
	if _, err := s.Review(testKey, "lone-original", ReviewRequest{Action: ArchiveOriginal, Expected: "stale"}); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("stale retry: %v", err)
	}
	if _, err := s.Review(testKey, "lone-original", ReviewRequest{Action: "keep", Expected: revision}); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("keep on an archive: %v", err)
	}
	got, err := s.Get(testKey, "lone-original")
	if err != nil || got.Body != entry.Body || got.Description != entry.Description || !got.Storage.archived() {
		t.Fatalf("archived read: %+v %v", got, err)
	}
	listed, err := s.List(testKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range listed {
		if e.Name == "lone-original" {
			t.Fatal("an archived original is still listed")
		}
	}
	if index, _, _, _ := s.Index(testKey); strings.Contains(index, "lone-original") {
		t.Fatal("an archived original is still in the launch index")
	}
	plan, err := s.PlanDream(testKey)
	if err != nil || len(plan.Archived) != 1 || plan.Archived[0] != (DreamChange{Name: "lone-original", Reason: string(archivedReviewed), Description: entry.Description}) || plan.Counts.Archived != 1 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if names, err := s.Search(testKey, "body line"); err != nil || len(names) != 1 {
		t.Fatalf("search: %v %v", names, err)
	}

	if result, err := s.Restore(testKey, "lone-original"); result != Updated || err != nil {
		t.Fatalf("restore: %s %v", result, err)
	}
	restored := strings.Replace(original, "metadata:\r\n", "metadata:\r\n  "+storageKey+": retained\r\n", 1)
	if raw, _ := os.ReadFile(path); string(raw) != restored {
		t.Fatalf("restored bytes:\n%q\nwant\n%q", raw, restored)
	}
	if got, _ := s.Get(testKey, "lone-original"); got.Storage != retained || got.marked {
		t.Fatalf("restored: %+v", got)
	}
}

// An older daemon refuses an unknown clawdline-storage value, so an archive
// without a replacement must stay readable to it as the live original.
func TestAnOriginalArchivedAloneStaysReadableToAnOlderDaemon(t *testing.T) {
	s := New(t.TempDir())
	seed(t, s, invented("lone-original", TypeReference))
	entry, _ := s.Get(testKey, "lone-original")
	if _, err := s.Review(testKey, "lone-original", ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(entry)}); err != nil {
		t.Fatal(err)
	}
	dir, _ := s.Dir(testKey)
	raw, err := os.ReadFile(filepath.Join(dir, "lone-original.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), storageKey) || strings.Contains(string(raw), replacementKey) {
		t.Fatalf("the archive wrote a storage value older readers refuse:\n%s", raw)
	}
	line := "\n  " + archiveMarkKey + ": true\n"
	if strings.Count(string(raw), line) != 1 || strings.Replace(string(raw), line[:len(line)-1], "", 1) != Format(entry) {
		t.Fatalf("the archive is more than one indented marker line:\n%s", raw)
	}
	for _, bad := range []string{"false", "yes", ""} {
		writeRaw(t, s, "odd-marker", strings.Replace(Format(invented("odd-marker", TypeProject)), "  type: project", "  type: project\n  "+archiveMarkKey+": "+bad, 1))
		if _, err := s.Get(testKey, "odd-marker"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("marker %q: %v", bad, err)
		}
	}
	// The in-memory state is never a stored value.
	writeRaw(t, s, "odd-marker", strings.Replace(Format(invented("odd-marker", TypeProject)), "  type: project", "  type: project\n  "+storageKey+": "+string(archivedOriginal), 1))
	if _, err := s.Get(testKey, "odd-marker"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("stored in-memory state: %v", err)
	}
}

func TestArchivingAnOriginalWithoutMetadataEndsItsFoldedHeader(t *testing.T) {
	s := New(t.TempDir())
	original := "---\nname: folded-original\ndescription: >\n  an invented lesson\n  over two lines\ntype: reference\n---\n\nBody.\n"
	path := writeRaw(t, s, "folded-original", original)
	entry, err := s.Get(testKey, "folded-original")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Review(testKey, entry.Name, ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(entry)}); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(original, "type: reference\n", "type: reference\nmetadata:\n  "+archiveMarkKey+": true\n", 1)
	if raw, _ := os.ReadFile(path); string(raw) != want {
		t.Fatalf("archived bytes:\n%q\nwant\n%q", raw, want)
	}
	got, err := s.Get(testKey, entry.Name)
	if err != nil || got.Description != entry.Description || got.Body != entry.Body || got.Storage != archivedOriginal {
		t.Fatalf("archived read: %+v %v", got, err)
	}
}

func TestEveryArchiveKindCoexistsAndRestores(t *testing.T) {
	s := New(t.TempDir())
	keep := invented("kept-note", TypeProject)
	dup := keep
	dup.Name = "dream-duplicate"
	dup.Storage, dup.Replacement = ArchivedDuplicate, keep.Name
	reviewed := invented("reviewed-original", TypeProject)
	reviewed.Storage, reviewed.Replacement = archivedReviewed, keep.Name
	pending := invented("pending-original", TypeProject)
	pending.Storage = Pending
	seed(t, s, keep, dup, reviewed, pending)
	if _, err := s.Review(testKey, pending.Name, ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(pending)}); err != nil {
		t.Fatal(err)
	}
	if result, err := s.Review(testKey, pending.Name, ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(pending)}); result != Unchanged || err != nil {
		t.Fatalf("pending retry: %s %v", result, err)
	}
	// A reviewed archive with its replacement is not an original archived alone.
	if _, err := s.Review(testKey, reviewed.Name, ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(reviewed)}); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("already archived: %v", err)
	}
	plan, err := s.PlanDream(testKey)
	if err != nil || plan.Counts != (StorageCounts{Active: 1, Archived: 3}) || len(plan.Archived) != 3 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	for _, name := range []string{dup.Name, reviewed.Name, pending.Name} {
		if result, err := s.Restore(testKey, name); result != Updated || err != nil {
			t.Fatalf("restore %s: %s %v", name, result, err)
		}
		if got, _ := s.Get(testKey, name); got.Storage != retained {
			t.Fatalf("%s restored as %q", name, got.Storage)
		}
	}
}

func TestAnOriginalArchivedAloneRestoresToPendingWhenTheActiveSetIsFull(t *testing.T) {
	s := New(t.TempDir())
	entries := []Entry{invented("lone-original", TypeProject)}
	for i := range EntryCountLimit - 1 {
		entries = append(entries, invented(fmt.Sprintf("filler-%04d", i), TypeProject))
	}
	seed(t, s, entries...)
	if _, err := s.Review(testKey, "lone-original", ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(entries[0])}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(testKey, invented("filler-last", TypeProject)); err != nil {
		t.Fatal(err)
	}
	if result, err := s.Restore(testKey, "lone-original"); result != Updated || err != nil {
		t.Fatalf("restore: %s %v", result, err)
	}
	if got, _ := s.Get(testKey, "lone-original"); got.Storage != pendingRetained || got.Body != entries[0].Body {
		t.Fatalf("restored: %+v", got)
	}
}

func TestAFullArchiveRefusesAnOriginalArchivedAlone(t *testing.T) {
	s := New(t.TempDir())
	keep := invented("kept-note", TypeProject)
	entries := []Entry{keep, invented("lone-original", TypeProject)}
	for i := range ArchiveEntryLimit {
		e := invented(fmt.Sprintf("archived-%04d", i), TypeProject)
		e.Storage, e.Replacement = archivedReviewed, keep.Name
		entries = append(entries, e)
	}
	seed(t, s, entries...)
	if _, err := s.Review(testKey, "lone-original", ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(entries[1])}); !errors.Is(err, ErrFull) {
		t.Fatalf("full archive: %v", err)
	}
	if got, _ := s.Get(testKey, "lone-original"); got.Storage.archived() {
		t.Fatal("a full archive still took the original")
	}
}

func TestRetryingAnOriginalArchiveRepairsItsIndex(t *testing.T) {
	store := New(t.TempDir())
	original := invented("original-to-archive", TypeProject)
	preserved := invented("still-live", TypeProject)
	seed(t, store, original, preserved)
	dir, err := store.Dir(testKey)
	if err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(dir, IndexFile)
	if err := os.Mkdir(index, 0700); err != nil {
		t.Fatal(err)
	}
	request := ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(original)}
	if _, err := store.Review(testKey, original.Name, request); err == nil {
		t.Fatal("expected the index write to fail after the original was marked")
	}
	marked, err := store.Get(testKey, original.Name)
	if err != nil || !marked.Storage.archived() {
		t.Fatalf("archive marker was lost: %v", err)
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if outcome, err := store.Review(testKey, original.Name, request); err != nil || outcome != Unchanged {
		t.Fatalf("retry did not reconcile the archive: %s %v", outcome, err)
	}
	text, err := os.ReadFile(index)
	if err != nil || !strings.Contains(string(text), preserved.Name) || strings.Contains(string(text), original.Name) {
		t.Fatalf("retry did not rebuild the index: %s %v", text, err)
	}
}

func TestArchiveLeavesAnOriginalReadableWhenItsHeaderHasNoRoomForAMarker(t *testing.T) {
	s := New(t.TempDir())
	original := invented("imported-with-full-header", TypeReference)
	raw := Format(original)
	extra := "imported-metadata: "
	padding := strings.Repeat("x", entryFileReadLimit-len(raw)-len(extra)-1)
	raw = strings.Replace(raw, "\nmetadata:\n", "\n"+extra+padding+"\nmetadata:\n", 1)
	path := writeRaw(t, s, original.Name, raw)
	visible, err := s.Get(testKey, original.Name)
	if err != nil {
		t.Fatalf("read before archive: %v", err)
	}
	request := ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(visible)}
	if _, err := s.Review(testKey, original.Name, request); !errors.Is(err, ErrInvalid) {
		t.Fatalf("archive crossing the file limit: %v", err)
	}
	stored, err := os.ReadFile(path)
	if err != nil || string(stored) != raw {
		t.Fatalf("unsuccessful archive changed the original: %v", err)
	}
	if got, err := s.Get(testKey, original.Name); err != nil || got != visible {
		t.Fatalf("read after refusal: %v", err)
	}
}

func TestRestorePreservesFoldedMemoryMetadata(t *testing.T) {
	s := New(t.TempDir())
	raw := "---\nname: folded-classification\ndescription: original\nmetadata:\n  type: reference\n  needs_judgment: >\n    Context is required.\n    clawdline-storage: it is evidence here.\n---\n\nOriginal body.\n"
	path := writeRaw(t, s, "folded-classification", raw)
	before, err := s.Get(testKey, "folded-classification")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Review(testKey, before.Name, ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(before)}); err != nil {
		t.Fatal(err)
	}
	if outcome, err := s.Restore(testKey, before.Name); err != nil || outcome != Updated {
		t.Fatalf("restore: %s %v", outcome, err)
	}
	got, err := s.Get(testKey, before.Name)
	if err != nil || got.Storage != retained || got.NeedsJudgment != before.NeedsJudgment || got.Body != before.Body {
		t.Fatalf("restored storage=%q judgment=%q body=%q err=%v", got.Storage, got.NeedsJudgment, got.Body, err)
	}
	restored, err := os.ReadFile(path)
	if err != nil || strings.Replace(string(restored), "  "+storageKey+": retained\n", "", 1) != raw {
		t.Fatalf("restore changed other bytes: %q %v", restored, err)
	}
}

func TestPendingRestoreAtTheFileLimitKeepsTheArchiveReadable(t *testing.T) {
	s := New(t.TempDir())
	entry := invented("archive-at-the-file-limit", TypeProject)
	raw := Format(entry)
	marker := "  " + archiveMarkKey + ": true\n"
	extra := "imported-metadata: "
	padding := strings.Repeat("x", entryFileReadLimit-len(marker)-len(raw)-len(extra)-1)
	raw = strings.Replace(raw, "\nmetadata:\n", "\n"+extra+padding+"\nmetadata:\n", 1)
	path := writeRaw(t, s, entry.Name, raw)
	active := make([]Entry, EntryCountLimit)
	for i := range active {
		active[i] = invented(fmt.Sprintf("active-%04d", i), TypeProject)
	}
	seed(t, s, active...)
	if outcome, err := s.Review(testKey, entry.Name, ReviewRequest{Action: ArchiveOriginal, Expected: EntryRevision(entry)}); err != nil || outcome != Updated {
		t.Fatalf("archive: %s %v", outcome, err)
	}
	archived, err := os.ReadFile(path)
	if err != nil || len(archived) != entryFileReadLimit {
		t.Fatalf("archive should fit exactly: %d %v", len(archived), err)
	}
	if _, err := s.Restore(testKey, entry.Name); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected oversized pending restore refusal, got %v", err)
	}
	current, err := os.ReadFile(path)
	if err != nil || string(current) != string(archived) {
		t.Fatal("refused restore changed the archived bytes", err)
	}
	got, err := s.Get(testKey, entry.Name)
	if err != nil || got.Storage != archivedOriginal || got.Body != entry.Body {
		t.Fatalf("archive no longer readable: %q %v", got.Storage, err)
	}
	if _, err := s.List(testKey); err != nil {
		t.Fatalf("memory list became unreadable: %v", err)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(path), active[0].Name+".md")); err != nil {
		t.Fatal(err)
	}
	if outcome, err := s.Restore(testKey, entry.Name); err != nil || outcome != Updated {
		t.Fatalf("restore after freeing an active slot: %s %v", outcome, err)
	}
	if got, err := s.Get(testKey, entry.Name); err != nil || got.Storage != retained || got.Body != entry.Body {
		t.Fatalf("restored original no longer readable: %q %v", got.Storage, err)
	}
}

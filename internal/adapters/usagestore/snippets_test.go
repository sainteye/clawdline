package usagestore_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/domain/snippet"
)

func openSnippetStore(t *testing.T) (*store.Store, context.Context) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Most store tests exercise an otherwise empty collection. The new-install
	// starter is covered separately below; removing it here spends no write quota.
	if _, err := st.DB().Writer().Exec(`DELETE FROM snippets WHERE id IN (?, ?, ?)`, snippet.DefaultZeroReviewID, snippet.DefaultCrossReviewID, snippet.DefaultBoardDriveID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, context.Background()
}

func TestFreshMachineGetsEditableGlobalPlaybookAndDeletedSeedStaysDeleted(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rows, err := usagestore.NewLibrary(st.DB()).Snippets(ctx)
	if err != nil || len(rows) != 3 || !snippet.IsDefaultZeroReview(rows[0]) || snippet.BuiltinPlaybook(rows[1]) != "cross_surface_review" ||
		snippet.BuiltinPlaybook(rows[2]) != "board_drive" {
		t.Fatalf("new machine starter: %#v, %v", rows, err)
	}
	if rows[0].Project != "" || rows[0].Scope != snippet.Playbook {
		t.Fatalf("starter is not global: %#v", rows[0])
	}
	if ref, err := usagestore.NewLibrary(st.DB()).DeleteSnippet(ctx, snippet.DefaultZeroReviewID, time.Now()); err != nil || ref != nil {
		t.Fatal(ref, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err = usagestore.NewLibrary(st.DB()).Snippets(ctx)
	if err != nil || len(rows) != 2 || rows[0].ID != snippet.DefaultCrossReviewID || rows[1].ID != snippet.DefaultBoardDriveID {
		t.Fatalf("deleted starter came back: %#v, %v", rows, err)
	}
}

func TestPlaybookSourceSurvivesReadsEditsAndRestart(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	source := &snippet.SourceRef{Kind: "command", FileID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", PlaceID: "place-one", Scope: "project", Name: "Release now", Version: "version-one"}
	fields := snippet.Fields{Title: "Release", HasTitle: true, Body: "Start release.", HasBody: true, Scope: snippet.Playbook, HasScope: true, Project: "/one", HasProject: true, Source: source, HasSource: true}
	if _, ref, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "linked", fields, roomy, time.Unix(1, 0)); err != nil || ref != nil {
		t.Fatal(ref, err)
	}
	if _, ref, err := usagestore.NewLibrary(st.DB()).UpdateSnippet(ctx, "linked", snippet.Fields{Body: "Check first.", HasBody: true}, roomy, time.Unix(2, 0)); err != nil || ref != nil {
		t.Fatal(ref, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := usagestore.NewLibrary(st.DB()).Snippets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var linked *snippet.Record
	for i := range rows {
		if rows[i].ID == "linked" {
			linked = &rows[i]
		}
	}
	if linked == nil || linked.Source == nil || linked.Source.Name != "Release now" || linked.Body != "Check first." {
		t.Fatalf("source after restart: %+v", linked)
	}
	if _, ref, err := usagestore.NewLibrary(st.DB()).UpdateSnippet(ctx, "linked", snippet.Fields{HasSource: true}, roomy, time.Unix(3, 0)); err != nil || ref != nil {
		t.Fatal(ref, err)
	}
	rows, err = usagestore.NewLibrary(st.DB()).Snippets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == "linked" && row.Source != nil {
			t.Fatalf("source survived unlink: %+v", row.Source)
		}
	}
}

func globalFields(title, body string) snippet.Fields {
	return snippet.Fields{Title: title, HasTitle: true, Body: body, HasBody: true,
		Scope: snippet.Global, HasScope: true}
}

func projectFields(title, body, project string) snippet.Fields {
	f := globalFields(title, body)
	f.Scope, f.Project, f.HasProject = snippet.Project, project, true
	return f
}

// Roomy limits, so a test about one rule is not also a test about the other.
var roomy = snippet.Limits{Total: 100, Scope: 50}

func TestAMachineWithNoSnippetsAnswersAnEmptyList(t *testing.T) {
	st, ctx := openSnippetStore(t)
	rows, err := usagestore.NewLibrary(st.DB()).Snippets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("a fresh store held %d snippet(s)", len(rows))
	}
	total, group, name, err := usagestore.NewLibrary(st.DB()).SnippetCounts(ctx)
	if err != nil || total != 0 || group != 0 || name != "" {
		t.Fatalf("%d %d %q %v", total, group, name, err)
	}
}

// Each new snippet lands after the last one in its own group, and the two
// groups count separately: a project's first snippet is not put after the
// global ones.
func TestANewSnippetLandsAtTheEndOfItsOwnGroup(t *testing.T) {
	st, ctx := openSnippetStore(t)
	now := time.Unix(1_700_000_000, 0)
	first, ref, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "id-1", globalFields("one", "a"), roomy, now)
	if err != nil || ref != nil {
		t.Fatal(err, ref)
	}
	second, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "id-2", globalFields("two", "b"), roomy, now)
	if err != nil {
		t.Fatal(err)
	}
	mine, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "id-3", projectFields("three", "c", "/p"), roomy, now)
	if err != nil {
		t.Fatal(err)
	}
	if first.Position != 100 || second.Position != 200 {
		t.Errorf("global: %d %d", first.Position, second.Position)
	}
	if mine.Position != 100 {
		t.Errorf("a project's first snippet was placed after the global ones: %d", mine.Position)
	}
}

func TestASnippetTheStoreRefusesIsNotWritten(t *testing.T) {
	st, ctx := openSnippetStore(t)
	now := time.Unix(1_700_000_000, 0)
	_, ref, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "id-1", snippet.Fields{Title: "t", HasTitle: true}, roomy, now)
	if err != nil {
		t.Fatal(err)
	}
	if ref == nil || ref.Code != snippet.CodeMalformed {
		t.Fatalf("a body with no scope was accepted: %v", ref)
	}
	rows, _ := usagestore.NewLibrary(st.DB()).Snippets(ctx)
	if len(rows) != 0 {
		t.Fatalf("%d row(s) written by a refused create", len(rows))
	}
	// And the refused create did not spend the disk brake, so the next ten
	// honest writes still go through.
	for i := 0; i < usagestore.SnippetWriteLimitForTest; i++ {
		if _, ref, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "ok-"+string(rune('a'+i)), globalFields("t", "b"), roomy, now); err != nil || ref != nil {
			t.Fatalf("write %d: %v %v", i, err, ref)
		}
	}
}

func TestTheMachinesLimitRefusesAndNothingIsLetGo(t *testing.T) {
	st, ctx := openSnippetStore(t)
	now := time.Unix(1_700_000_000, 0)
	limits := snippet.Limits{Total: 2, Scope: 50}
	for i, id := range []string{"a", "b"} {
		// One window per write: the brake is not what this test is about.
		if _, ref, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, id, globalFields("t", "b"), limits,
			now.Add(time.Duration(i)*time.Hour)); err != nil || ref != nil {
			t.Fatal(err, ref)
		}
	}
	_, ref, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "c", globalFields("t", "b"), limits, now.Add(5*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if ref == nil || ref.Code != snippet.CodeLimitReached || ref.Status != 409 {
		t.Fatalf("a third snippet was accepted past a limit of two: %v", ref)
	}
	rows, _ := usagestore.NewLibrary(st.DB()).Snippets(ctx)
	if len(rows) != 2 {
		t.Fatalf("%d row(s) left; nothing may be let go to make room", len(rows))
	}
}

func TestAGroupsLimitRefusesThatGroupAndNotTheOther(t *testing.T) {
	st, ctx := openSnippetStore(t)
	now := time.Unix(1_700_000_000, 0)
	limits := snippet.Limits{Total: 100, Scope: 1}
	if _, ref, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "g", globalFields("t", "b"), limits, now); err != nil || ref != nil {
		t.Fatal(err, ref)
	}
	_, ref, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "g2", globalFields("t", "b"), limits, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if ref == nil || ref.Code != snippet.CodeLimitReached {
		t.Fatalf("a full group accepted one more: %v", ref)
	}
	if _, ref, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "p", projectFields("t", "b", "/p"), limits,
		now.Add(2*time.Hour)); err != nil || ref != nil {
		t.Fatalf("one group being full refused another: %v %v", err, ref)
	}
}

func TestASnippetMovingIntoAFullGroupIsRefusedAndOneStayingIsNot(t *testing.T) {
	st, ctx := openSnippetStore(t)
	now := time.Unix(1_700_000_000, 0)
	limits := snippet.Limits{Total: 100, Scope: 1}
	if _, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "g", globalFields("global one", "b"), limits, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "p", projectFields("project one", "b", "/p"), limits,
		now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	move := snippet.Fields{Scope: snippet.Global, HasScope: true}
	_, ref, err := usagestore.NewLibrary(st.DB()).UpdateSnippet(ctx, "p", move, limits, now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if ref == nil || ref.Code != snippet.CodeLimitReached {
		t.Fatalf("a move into a full group was accepted: %v", ref)
	}
	// Staying where it is never meets the group's limit, even when that group
	// is full — which it is, of this one snippet.
	rename := snippet.Fields{Title: "renamed", HasTitle: true}
	saved, ref, err := usagestore.NewLibrary(st.DB()).UpdateSnippet(ctx, "p", rename, limits, now.Add(3*time.Hour))
	if err != nil || ref != nil {
		t.Fatalf("a rename in a full group was refused: %v %v", err, ref)
	}
	if saved.Title != "renamed" || saved.Position != 100 {
		t.Errorf("%+v", saved)
	}
}

func TestASnippetThatChangesGroupLandsAtTheEndOfTheNewOne(t *testing.T) {
	st, ctx := openSnippetStore(t)
	now := time.Unix(1_700_000_000, 0)
	for i, id := range []string{"g1", "g2"} {
		if _, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, id, globalFields("t", "b"), roomy,
			now.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "p1", projectFields("t", "b", "/p"), roomy,
		now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	moved, ref, err := usagestore.NewLibrary(st.DB()).UpdateSnippet(ctx, "p1",
		snippet.Fields{Scope: snippet.Global, HasScope: true}, roomy, now.Add(3*time.Hour))
	if err != nil || ref != nil {
		t.Fatal(err, ref)
	}
	if moved.Scope != snippet.Global || moved.Project != "" || moved.Position != 300 {
		t.Fatalf("%+v", moved)
	}
}

func TestASnippetNobodyHasIsNotFoundRatherThanMade(t *testing.T) {
	st, ctx := openSnippetStore(t)
	now := time.Unix(1_700_000_000, 0)
	_, ref, err := usagestore.NewLibrary(st.DB()).UpdateSnippet(ctx, "nobody", globalFields("t", "b"), roomy, now)
	if err != nil {
		t.Fatal(err)
	}
	if ref == nil || ref.Code != snippet.CodeNotFound || ref.Status != 404 {
		t.Fatalf("a save invented a snippet: %v", ref)
	}
	ref, err = usagestore.NewLibrary(st.DB()).DeleteSnippet(ctx, "nobody", now)
	if err != nil {
		t.Fatal(err)
	}
	if ref == nil || ref.Code != snippet.CodeNotFound {
		t.Fatalf("deleting nothing said it worked: %v", ref)
	}
	rows, _ := usagestore.NewLibrary(st.DB()).Snippets(ctx)
	if len(rows) != 0 {
		t.Fatalf("%d row(s)", len(rows))
	}
}

func TestOneGroupIsReorderedWholeOrNotAtAll(t *testing.T) {
	st, ctx := openSnippetStore(t)
	now := time.Unix(1_700_000_000, 0)
	for i, id := range []string{"a", "b", "c"} {
		if _, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, id, globalFields("t"+id, "b"), roomy,
			now.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "p", projectFields("t", "b", "/p"), roomy,
		now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// The project snippet is not a member of the global group, so an order
	// naming it is refused rather than moving it.
	_, ref, err := usagestore.NewLibrary(st.DB()).OrderSnippets(ctx, snippet.Global, "", []string{"a", "b", "p"}, now.Add(4*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if ref == nil || ref.Code != snippet.CodeScopeMismatch {
		t.Fatalf("an order naming another group's snippet was accepted: %v", ref)
	}
	ordered, ref, err := usagestore.NewLibrary(st.DB()).OrderSnippets(ctx, snippet.Global, "", []string{"c", "a", "b"}, now.Add(5*time.Hour))
	if err != nil || ref != nil {
		t.Fatal(err, ref)
	}
	if len(ordered) != 3 || ordered[0].ID != "c" {
		t.Fatalf("%+v", ordered)
	}
	rows, _ := usagestore.NewLibrary(st.DB()).Snippets(ctx)
	seen := []string{}
	for _, r := range rows {
		if r.Scope == snippet.Global {
			seen = append(seen, r.ID)
		}
	}
	if len(seen) != 3 || seen[0] != "c" || seen[1] != "a" || seen[2] != "b" {
		t.Errorf("read back as %v", seen)
	}
	// One press, one token: reordering three rows did not spend three.
	if _, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "after", globalFields("t", "b"), roomy, now.Add(5*time.Hour)); err != nil {
		t.Fatalf("the order spent more than one token: %v", err)
	}
}

func TestTheBrakeRefusesTheEleventhWriteInItsWindowAndTheNextWindowLetsItThrough(t *testing.T) {
	st, ctx := openSnippetStore(t)
	now := time.Unix(1_700_000_000, 0)
	for i := 0; i < usagestore.SnippetWriteLimitForTest; i++ {
		if _, ref, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "id-"+string(rune('a'+i)), globalFields("t", "b"),
			roomy, now); err != nil || ref != nil {
			t.Fatalf("write %d: %v %v", i, err, ref)
		}
	}
	_, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "one-too-many", globalFields("t", "b"), roomy, now)
	if !errors.Is(err, usagestore.SnippetRateLimited) {
		t.Fatalf("the eleventh write in the window was let through: %v", err)
	}
	rows, _ := usagestore.NewLibrary(st.DB()).Snippets(ctx)
	if len(rows) != usagestore.SnippetWriteLimitForTest {
		t.Fatalf("%d row(s); a braked write must write nothing", len(rows))
	}
	if _, ref, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "later", globalFields("t", "b"), roomy,
		now.Add(usagestore.SnippetWriteWindowForTest+time.Second)); err != nil || ref != nil {
		t.Fatalf("the next window did not let a write through: %v %v", err, ref)
	}
}

// The brake's window is rows in the store rather than a list in memory, so a
// machine that was just told to slow down is still slowed down after a restart.
func TestTheBrakeSurvivesAReopen(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0)
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < usagestore.SnippetWriteLimitForTest; i++ {
		if _, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "id-"+string(rune('a'+i)), globalFields("t", "b"),
			roomy, now); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	again, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if _, _, err := usagestore.NewLibrary(again.DB()).CreateSnippet(ctx, "after-restart", globalFields("t", "b"), roomy, now); !errors.Is(err, usagestore.SnippetRateLimited) {
		t.Fatalf("a restart gave the brake back: %v", err)
	}
}

func TestTheCountsNameTheFullestGroup(t *testing.T) {
	st, ctx := openSnippetStore(t)
	now := time.Unix(1_700_000_000, 0)
	if _, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, "g", globalFields("t", "b"), roomy, now); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"p1", "p2"} {
		if _, _, err := usagestore.NewLibrary(st.DB()).CreateSnippet(ctx, id, projectFields("t", "b", "/p"), roomy,
			now.Add(time.Duration(i+1)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	total, fullest, name, err := usagestore.NewLibrary(st.DB()).SnippetCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || fullest != 2 || name != "project /p" {
		t.Fatalf("%d %d %q", total, fullest, name)
	}
}

func TestCrossReviewSeedPreservesAnExistingAuthoredPlaybook(t *testing.T) {
	for _, title := range []string{snippet.DefaultCrossReviewTitle, "跨面向 Code Review"} {
		t.Run(title, func(t *testing.T) {
			dir := t.TempDir()
			st, err := store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			// The board starter is already in the ledger; removing its row isolates the cross-review seed.
			if _, err := st.DB().Writer().Exec(`DELETE FROM snippets WHERE id IN (?, ?)`, snippet.DefaultCrossReviewID, snippet.DefaultBoardDriveID); err != nil {
				t.Fatal(err)
			}
			if _, err := st.DB().Writer().Exec(`DELETE FROM snippet_seeds WHERE seed=?`, snippet.DefaultCrossReviewID); err != nil {
				t.Fatal(err)
			}
			if _, err := st.DB().Writer().Exec(`INSERT INTO snippets VALUES ('authored',?,'Keep my review','playbook','',900,1,2)`, title); err != nil {
				t.Fatal(err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			st, err = store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := usagestore.NewLibrary(st.DB()).Snippets(context.Background())
			if err != nil || len(rows) != 2 || rows[1].ID != "authored" || rows[1].Body != "Keep my review" || rows[1].Position != 900 {
				t.Fatalf("authored review changed: %+v %v", rows, err)
			}
			if _, err := st.DB().Writer().Exec(`DELETE FROM snippets WHERE id='authored'`); err != nil {
				t.Fatal(err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			st, err = store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			rows, err = usagestore.NewLibrary(st.DB()).Snippets(context.Background())
			if err != nil || len(rows) != 1 || rows[0].ID != snippet.DefaultZeroReviewID {
				t.Fatalf("deduplicated review came back: %+v %v", rows, err)
			}
		})
	}
}

func TestCrossReviewSeedWaitsForCapacityAndThenStaysDeleted(t *testing.T) {
	for _, scope := range []snippet.Scope{snippet.Global, snippet.Playbook} {
		t.Run(string(scope), func(t *testing.T) {
			dir := t.TempDir()
			st, err := store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { st.Close() }()
			// The board starter is already in the ledger; removing its row isolates the cross-review seed.
			if _, err := st.DB().Writer().Exec(`DELETE FROM snippets WHERE id IN (?, ?)`, snippet.DefaultCrossReviewID, snippet.DefaultBoardDriveID); err != nil {
				t.Fatal(err)
			}
			if _, err := st.DB().Writer().Exec(`DELETE FROM snippet_seeds WHERE seed=?`, snippet.DefaultCrossReviewID); err != nil {
				t.Fatal(err)
			}
			count := usagestore.SnippetTotalLimit - 1
			if scope == snippet.Playbook {
				count = usagestore.SnippetScopeLimit - 1
			}
			for i := 0; i < count; i++ {
				if _, err := st.DB().Writer().Exec(`INSERT INTO snippets VALUES (?,?,'authored',?,'',?,1,1)`, "authored-"+strconv.Itoa(i), "Authored "+strconv.Itoa(i), scope, (i+2)*100); err != nil {
					t.Fatal(err)
				}
			}
			reopen := func() {
				t.Helper()
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
				st, err = store.Open(dir)
				if err != nil {
					t.Fatal(err)
				}
			}
			seeded := func() int {
				t.Helper()
				var n int
				if err := st.DB().Writer().QueryRow(`SELECT COUNT(*) FROM snippets WHERE id=?`, snippet.DefaultCrossReviewID).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			reopen()
			if seeded() != 0 {
				t.Fatal("starter exceeded capacity")
			}
			if _, err := st.DB().Writer().Exec(`DELETE FROM snippets WHERE id='authored-0'`); err != nil {
				t.Fatal(err)
			}
			reopen()
			if seeded() != 1 {
				t.Fatal("available capacity did not admit deferred starter")
			}
			if _, err := st.DB().Writer().Exec(`DELETE FROM snippets WHERE id=?`, snippet.DefaultCrossReviewID); err != nil {
				t.Fatal(err)
			}
			reopen()
			if seeded() != 0 {
				t.Fatal("deleted starter returned")
			}
		})
	}
}

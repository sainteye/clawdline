package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/workstore"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/work"
)

func TestOpeningAnOlderWorkStoreAddsTheRequestedUserAction(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, sqlitedb.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE work_v2_items (
      id TEXT PRIMARY KEY, project_id TEXT NOT NULL, project_path TEXT NOT NULL, kind TEXT NOT NULL,
      title TEXT NOT NULL, description TEXT NOT NULL, phase TEXT NOT NULL, condition TEXT NOT NULL DEFAULT '',
      deployment_policy TEXT NOT NULL, owner_session TEXT NOT NULL DEFAULT '', created_by TEXT NOT NULL,
      created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, closed_at INTEGER, cycle INTEGER NOT NULL DEFAULT 1,
      version INTEGER NOT NULL DEFAULT 1)`)
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	has, err := hasColumn(s.base.Writer(), "work_v2_items", "user_action")
	if err != nil || !has {
		t.Fatalf("user_action migration: has=%v err=%v", has, err)
	}
}

func TestOpeningAnOlderWorkStoreSnapshotsOnlyInflightAssignments(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, sqlitedb.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE work_v2_items (
  id TEXT PRIMARY KEY, project_id TEXT NOT NULL, project_path TEXT NOT NULL, kind TEXT NOT NULL,
  title TEXT NOT NULL, description TEXT NOT NULL, phase TEXT NOT NULL, condition TEXT NOT NULL DEFAULT '',
  user_action TEXT NOT NULL DEFAULT '', deployment_policy TEXT NOT NULL, owner_session TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, closed_at INTEGER,
  cycle INTEGER NOT NULL DEFAULT 1, version INTEGER NOT NULL DEFAULT 1);
INSERT INTO work_v2_items
  (id,project_id,project_path,kind,title,description,phase,condition,user_action,deployment_policy,
   owner_session,created_by,created_at,updated_at,closed_at,cycle,version)
VALUES
  ('epic-assigned','p','/p','epic','e','  legacy criteria' || char(10),'assigned','','','agent_decides','s','local',1,11,NULL,2,1),
  ('feature-progress','p','/p','feature','f','f','implementing','','','agent_decides','s','local',2,12,NULL,3,1),
  ('issue-verifying','p','/p','issue','i','i','verifying','','','agent_decides','s','local',3,13,NULL,4,1),
  ('epic-created','p','/p','epic','c','c','created','','','agent_decides','','local',4,14,NULL,1,1),
  ('epic-done','p','/p','epic','d','d','done','','','agent_decides','s','local',5,15,15,1,1)`)
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	wants := map[string]struct {
		cycle         int64
		planning      bool
		verify        bool
		snapshotAtSec int64
	}{
		"epic-assigned":    {2, true, false, 11},
		"feature-progress": {3, false, false, 12},
		"issue-verifying":  {4, false, false, 13},
		"epic-created":     {0, false, false, 0},
		"epic-done":        {0, false, false, 0},
	}
	for id, want := range wants {
		got, err := s.Work.Items.WorkV2Item(context.Background(), id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		at := int64(0)
		if !got.GateSnapshotAt.IsZero() {
			at = got.GateSnapshotAt.Unix()
		}
		if got.GateSnapshotCycle != want.cycle || got.PlanningGate != want.planning ||
			got.VerifyGate != want.verify || at != want.snapshotAtSec {
			t.Errorf("%s snapshot = cycle %d at %d planning=%v verify=%v", id,
				got.GateSnapshotCycle, at, got.PlanningGate, got.VerifyGate)
		}
		wantAcceptance := ""
		if id == "epic-assigned" {
			wantAcceptance = "  legacy criteria\n"
		}
		if got.AcceptanceVersion != 1 || got.AcceptanceCriteria != wantAcceptance ||
			got.AcceptanceDigest != work.AcceptanceDigest(wantAcceptance) {
			t.Errorf("%s migrated acceptance = %q v%d %s", id, got.AcceptanceCriteria,
				got.AcceptanceVersion, got.AcceptanceDigest)
		}
		if id == "epic-assigned" {
			plans := []work.DocumentV2{
				{Role: work.DocumentPlan},
				{Role: work.DocumentPlanReview},
				{Role: work.DocumentPlan},
				{Role: work.DocumentPlanReview},
			}
			if err := work.PlanningGate(got, work.PhaseImplementing, plans, work.PlanReviewSummary{}); err != nil {
				t.Errorf("migrated Epic did not preserve its reviewed-plan crossing: %v", err)
			}
		}
	}
}

// A store from before Sessions could create items gains the provenance
// column, and its items read as created by a person.
func TestOpeningAnOlderWorkStoreAddsCreatedViaWithoutLosingItems(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, sqlitedb.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE work_v2_items (
  id TEXT PRIMARY KEY, project_id TEXT NOT NULL, project_path TEXT NOT NULL, kind TEXT NOT NULL,
  title TEXT NOT NULL, description TEXT NOT NULL, phase TEXT NOT NULL, condition TEXT NOT NULL DEFAULT '',
  user_action TEXT NOT NULL DEFAULT '', deployment_policy TEXT NOT NULL, owner_session TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, closed_at INTEGER,
  cycle INTEGER NOT NULL DEFAULT 1, version INTEGER NOT NULL DEFAULT 1);
INSERT INTO work_v2_items
  (id,project_id,project_path,kind,title,description,phase,condition,user_action,deployment_policy,
   owner_session,created_by,created_at,updated_at,closed_at,cycle,version)
VALUES ('item-a','p','/p','issue','Existing','Existing','created','','','agent_decides','','local',1,1,NULL,1,1)`)
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.Work.Items.WorkV2Item(context.Background(), "item-a")
	if err != nil || got.Title != "Existing" || got.CreatedVia != nil {
		t.Fatalf("existing item after the migration: %+v %v", got, err)
	}
	via := &work.CreatedViaV2{Run: "0f0f0f0f-0000-4000-8000-000000000001", Session: "conv", At: 5, Excerpt: "make it"}
	item := work.ItemV2{ID: "item-b", ProjectID: "p", ProjectPath: "/p", Kind: work.KindIssue, Title: "New",
		Description: "New", Phase: work.PhaseCreated, DeploymentPolicy: work.DeployAgentDecides,
		CreatedBy: work.ActorViaSession + via.Run, CreatedAt: time.Unix(5, 0), UpdatedAt: time.Unix(5, 0),
		Cycle: 1, Version: 1, CreatedVia: via}
	if err := s.Work.Items.WriteWorkV2(context.Background(), func(tx *WorkV2Tx) error { return tx.Items().CreateItem(item, item.CreatedBy, `{}`) }); err != nil {
		t.Fatal(err)
	}
	got, err = s.Work.Items.WorkV2Item(context.Background(), "item-b")
	if err != nil || got.CreatedVia == nil || *got.CreatedVia != *via {
		t.Fatalf("provenance round trip: %+v %v", got.CreatedVia, err)
	}
}

func TestOpeningAnOlderWorkStoreAddsCompletionReportsWithoutLosingDocuments(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, sqlitedb.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE work_v2_items (
  id TEXT PRIMARY KEY, project_id TEXT NOT NULL, project_path TEXT NOT NULL, kind TEXT NOT NULL,
  title TEXT NOT NULL, description TEXT NOT NULL, phase TEXT NOT NULL, condition TEXT NOT NULL DEFAULT '',
  user_action TEXT NOT NULL DEFAULT '', deployment_policy TEXT NOT NULL, owner_session TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, closed_at INTEGER,
  cycle INTEGER NOT NULL DEFAULT 1, version INTEGER NOT NULL DEFAULT 1);
CREATE TABLE work_v2_documents (
  id TEXT PRIMARY KEY, work_id TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  role TEXT NOT NULL CHECK (role IN ('spec','design','test','deploy','other')),
  title TEXT NOT NULL, body TEXT NOT NULL DEFAULT '', reference TEXT NOT NULL DEFAULT '',
  position INTEGER NOT NULL, version INTEGER NOT NULL DEFAULT 1, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
INSERT INTO work_v2_items
  (id,project_id,project_path,kind,title,description,phase,condition,user_action,deployment_policy,
   owner_session,created_by,created_at,updated_at,closed_at,cycle,version)
VALUES ('item-a','p','/p','issue','Existing','Existing','created','','','agent_decides','','local',1,1,NULL,1,1);
INSERT INTO work_v2_documents (id,work_id,role,title,body,reference,position,version,created_at,updated_at)
VALUES ('doc-a','item-a','test','Existing test','green','',0,1,1,1)`)
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var count int
	if err := s.base.Writer().QueryRow(`SELECT COUNT(*) FROM work_v2_documents WHERE id='doc-a' AND role='test'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("preserved document: count=%d err=%v", count, err)
	}
	_, err = s.base.Writer().Exec(`INSERT INTO work_v2_documents
      (id,work_id,role,title,body,reference,position,version,created_at,updated_at)
      VALUES ('doc-b','item-a','completion_report','Completion report','root cause','',1,1,2,2)`)
	if err != nil {
		t.Fatalf("completion_report after migration: %v", err)
	}
}

// A store from before an Epic's plan documents has a CHECK that names
// completion_report and not plan or plan_review. Opening it keeps every
// document, takes the two new roles, and opening it again changes nothing.
func TestOpeningAStoreFromBeforePlanDocumentsTakesThemAndStaysPut(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, sqlitedb.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE work_v2_items (
  id TEXT PRIMARY KEY, project_id TEXT NOT NULL, project_path TEXT NOT NULL, kind TEXT NOT NULL,
  title TEXT NOT NULL, description TEXT NOT NULL, phase TEXT NOT NULL, condition TEXT NOT NULL DEFAULT '',
  user_action TEXT NOT NULL DEFAULT '', deployment_policy TEXT NOT NULL, owner_session TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, closed_at INTEGER,
  cycle INTEGER NOT NULL DEFAULT 1, version INTEGER NOT NULL DEFAULT 1);
CREATE TABLE work_v2_documents (
  id         TEXT PRIMARY KEY,
  work_id    TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  role       TEXT NOT NULL CHECK (role IN ('spec','design','test','deploy','completion_report','other')),
  title      TEXT NOT NULL,
  body       TEXT NOT NULL DEFAULT '',
  reference  TEXT NOT NULL DEFAULT '',
  position   INTEGER NOT NULL,
  version    INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX work_v2_documents_item ON work_v2_documents(work_id, position, id);
INSERT INTO work_v2_items
  (id,project_id,project_path,kind,title,description,phase,condition,user_action,deployment_policy,
   owner_session,created_by,created_at,updated_at,closed_at,cycle,version)
VALUES ('item-e','p','/p','epic','Existing','Existing','created','','','agent_decides','','local',1,1,NULL,1,1);
INSERT INTO work_v2_documents (id,work_id,role,title,body,reference,position,version,created_at,updated_at)
VALUES ('doc-a','item-e','completion_report','Report','why','',0,1,1,1),
       ('doc-b','item-e','spec','Spec','what','',1,1,1,1)`)
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.base.Writer().QueryRow(`SELECT COUNT(*) FROM work_v2_documents WHERE work_id='item-e'`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("preserved documents: count=%d err=%v", count, err)
	}
	for i, role := range []string{"plan", "plan_review"} {
		if _, err := s.base.Writer().Exec(`INSERT INTO work_v2_documents
      (id,work_id,role,title,body,reference,position,version,created_at,updated_at)
      VALUES (?,'item-e',?,'t','b','',?,1,2,2)`, "doc-"+role, role, 2+i); err != nil {
			t.Fatalf("%s after migration: %v", role, err)
		}
	}
	var ddl string
	if err := s.base.Writer().QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='work_v2_documents'`).Scan(&ddl); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	var ddlAgain string
	var leftovers int
	if err := again.base.Writer().QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='work_v2_documents'`).Scan(&ddlAgain); err != nil {
		t.Fatal(err)
	}
	if err := again.base.Writer().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name LIKE 'work_v2_documents_before%'`).Scan(&leftovers); err != nil {
		t.Fatal(err)
	}
	if err := again.base.Writer().QueryRow(`SELECT COUNT(*) FROM work_v2_documents WHERE work_id='item-e'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if ddlAgain != ddl || leftovers != 0 || count != 4 {
		t.Fatalf("second open: same DDL %v, leftover tables %d, documents %d", ddlAgain == ddl, leftovers, count)
	}
}

// A reference image stored before photographs stayed JPEG is a PNG row under a
// CHECK that allowed nothing else, with its bytes in the row. Opening that
// store moves the bytes to a file, keeps the row, still a PNG, and lets a JPEG
// in beside it.
func TestOpeningAPNGOnlyImageStoreKeepsItsPicturesAndTakesAJPEG(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, sqlitedb.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE work_v2_items (
  id TEXT PRIMARY KEY, project_id TEXT NOT NULL, project_path TEXT NOT NULL, kind TEXT NOT NULL,
  title TEXT NOT NULL, description TEXT NOT NULL, phase TEXT NOT NULL, condition TEXT NOT NULL DEFAULT '',
  user_action TEXT NOT NULL DEFAULT '', deployment_policy TEXT NOT NULL, owner_session TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, closed_at INTEGER,
  cycle INTEGER NOT NULL DEFAULT 1, version INTEGER NOT NULL DEFAULT 1);
CREATE TABLE work_v2_images (
  id TEXT PRIMARY KEY, work_id TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  title TEXT NOT NULL, media_type TEXT NOT NULL CHECK (media_type = 'image/png'), data BLOB NOT NULL,
  byte_count INTEGER NOT NULL, width INTEGER NOT NULL, height INTEGER NOT NULL, position INTEGER NOT NULL,
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX work_v2_images_item ON work_v2_images(work_id, position, id);
CREATE TABLE session_direct_todos (
  id TEXT PRIMARY KEY, session_id TEXT NOT NULL, text TEXT NOT NULL, created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL, sent_at INTEGER, read_at INTEGER, completed_at INTEGER,
  completed_by TEXT NOT NULL DEFAULT '', version INTEGER NOT NULL DEFAULT 1);
CREATE TABLE session_direct_todo_images (
  id TEXT PRIMARY KEY, todo_id TEXT NOT NULL REFERENCES session_direct_todos(id) ON DELETE CASCADE,
  title TEXT NOT NULL, media_type TEXT NOT NULL CHECK (media_type = 'image/png'), data BLOB NOT NULL,
  byte_count INTEGER NOT NULL, width INTEGER NOT NULL, height INTEGER NOT NULL, position INTEGER NOT NULL,
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL);
INSERT INTO work_v2_items
  (id,project_id,project_path,kind,title,description,phase,condition,user_action,deployment_policy,
   owner_session,created_by,created_at,updated_at,closed_at,cycle,version)
VALUES ('item-a','p','/p','issue','Existing','Existing','created','','','agent_decides','','local',1,1,NULL,1,1);
INSERT INTO work_v2_images VALUES ('32000000-0000-4000-8000-00000000000a','item-a','old.png','image/png',X'89504E47',4,2,2,0,'local',1);
INSERT INTO session_direct_todos (id,session_id,text,created_by,created_at) VALUES ('todo-a','s','t','local',1);
INSERT INTO session_direct_todo_images VALUES ('32000000-0000-4000-8000-00000000001a','todo-a','old.png','image/png',X'89504E47',4,2,2,0,'local',1)`)
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	imgA, timgA := "32000000-0000-4000-8000-00000000000a", "32000000-0000-4000-8000-00000000001a"
	for _, id := range []string{imgA, timgA} {
		data, mediaType, ok, err := s.Work.Media.WorkV2ImageBytes(ctx, id)
		if err != nil || !ok || string(data) != "\x89PNG" || mediaType != "image/png" {
			t.Fatalf("%s after the migration: %q %q %v %v", id, data, mediaType, ok, err)
		}
	}
	for _, table := range []string{"work_v2_images", "session_direct_todo_images"} {
		if has, err := hasColumn(s.base.Writer(), table, "data"); err != nil || has {
			t.Fatalf("%s still has its data column: %v %v", table, has, err)
		}
	}
	imgB, timgB := "32000000-0000-4000-8000-00000000000b", "32000000-0000-4000-8000-00000000001b"
	at := time.Unix(2, 0)
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		if err := tx.Documents().AddImage(work.ImageV2{ID: imgB, WorkID: "item-a", Title: "photo.jpg", MediaType: "image/jpeg",
			Width: 2, Height: 2, Position: 1, CreatedBy: "local", CreatedAt: at}, []byte{0xFF, 0xD8, 0xFF}); err != nil {
			return err
		}
		return tx.Todos().AddDirectTodoImage(work.DirectTodoImageV2{ID: timgB, TodoID: "todo-a", Title: "photo.jpg",
			MediaType: "image/jpeg", Width: 2, Height: 2, Position: 1, CreatedBy: "local", CreatedAt: at}, []byte{0xFF, 0xD8, 0xFF})
	}); err != nil {
		t.Fatalf("a JPEG reference after the migration: %v", err)
	}
	if _, err := s.base.Writer().Exec(`INSERT INTO work_v2_images (id,work_id,title,media_type,sha256,byte_count,width,height,position,created_by,created_at)
    VALUES ('32000000-0000-4000-8000-00000000000c','item-a','x.gif','image/gif','',1,1,1,2,'local',3)`); err == nil {
		t.Fatal("a media type Normalize never writes was stored")
	}
	if data, mediaType, ok, err := s.Work.Media.WorkV2ImageBytes(ctx, imgB); !ok || err != nil || mediaType != "image/jpeg" || len(data) != 3 {
		t.Fatalf("the JPEG reference is not readable: %v %v", ok, err)
	}
	// The cascade still reaches the rebuilt table.
	if _, err := s.base.Writer().Exec(`DELETE FROM session_direct_todos WHERE id='todo-a'`); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := s.Work.Media.WorkV2ImageBytes(ctx, timgA); ok {
		t.Fatal("deleting the to-do left its picture behind")
	}
}

func v2Item(id string, at time.Time) work.ItemV2 {
	return work.ItemV2{ID: id, ProjectID: "project-a", ProjectPath: "/project-a", Kind: work.KindFeature,
		Title: "Visible feature", Description: "What should change", Phase: work.PhaseCreated,
		DeploymentPolicy: work.DeployAgentDecides, CreatedBy: "local", CreatedAt: at, UpdatedAt: at,
		Cycle: 1, Version: 1}
}

func TestWorkV2StoresVersionedItemsAndAppendOnlyEvents(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	i := v2Item("10000000-0000-4000-8000-000000000001", at)
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		return tx.Items().CreateItem(i, "local", `{"kind":"feature"}`)
	}); err != nil {
		t.Fatal(err)
	}
	held, err := s.Work.Items.WorkV2Item(ctx, i.ID)
	if err != nil {
		t.Fatal(err)
	}
	next := held
	next.Title, next.UpdatedAt = "Renamed", at.Add(time.Second)
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		return tx.Items().PutItem(held, next, "item.edited", "session-a", `{}`)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		return tx.Items().PutItem(held, next, "item.edited", "session-a", `{}`)
	}); !errors.Is(err, ledger.ErrConflict) {
		t.Fatalf("stale write answered %v", err)
	}
	events, err := s.Work.Assignments.WorkV2Events(ctx, i.ID, 0, 10)
	if err != nil || len(events) != 2 || events[1].PreviousVersion != 1 || events[1].NextVersion != 2 {
		t.Fatalf("events %+v, %v", events, err)
	}
	if _, err := s.base.Writer().Exec(`UPDATE work_v2_events SET actor='somebody'`); err == nil {
		t.Fatal("event history was editable")
	}
}

func TestWorkV2CardProgressUsesPhaseEventInsteadOfLaterEdit(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	item := v2Item("10000000-0000-4000-8000-000000000002", at)
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Items().CreateItem(item, "local", `{}`) }); err != nil {
		t.Fatal(err)
	}
	change := func(phase work.Phase, kind, payload string, seconds int64) {
		t.Helper()
		prev, err := s.Work.Items.WorkV2Item(ctx, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		next := prev
		next.Phase, next.UpdatedAt = phase, at.Add(time.Duration(seconds)*time.Second)
		if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Items().PutItem(prev, next, kind, "owner", payload) }); err != nil {
			t.Fatal(err)
		}
	}
	change(work.PhaseMerging, "item.phase_changed", `{"to":"merging"}`, 10)
	change(work.PhaseMerging, "item.edited", `{}`, 20)
	progress, err := s.Work.Assignments.WorkV2CardProgress(ctx, []string{item.ID})
	if err != nil || progress[item.ID].PhaseEnteredAt != at.Unix()+10 {
		t.Fatalf("merge progress %+v, %v", progress, err)
	}
	change(work.PhaseDone, "item.phase_changed", `{"to":"done","deployment":"Cloud build 123\nmore"}`, 30)
	progress, err = s.Work.Assignments.WorkV2CardProgress(ctx, []string{item.ID})
	if err != nil || progress[item.ID].DeploymentEvidence != "Cloud build 123\nmore" || progress[item.ID].PhaseEnteredAt != at.Unix()+30 {
		t.Fatalf("done progress %+v, %v", progress, err)
	}
}

func TestWorkV2ListFiltersLifecycleAndSearchesTitleOrDescription(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	open := v2Item("11000000-0000-4000-8000-000000000001", at)
	open.Title = "Search the Board"
	done := v2Item("11000000-0000-4000-8000-000000000002", at.Add(time.Second))
	done.Title, done.Description, done.Phase = "Finished migration", "The archive needle is here", work.PhaseDone
	done.ClosedAt = at.Add(2 * time.Second)
	cancelled := v2Item("11000000-0000-4000-8000-000000000003", at.Add(3*time.Second))
	cancelled.Title, cancelled.Phase, cancelled.ClosedAt = "Abandoned needle", work.PhaseCancelled, at.Add(4*time.Second)
	for _, item := range []work.ItemV2{open, done, cancelled} {
		item := item
		if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Items().CreateItem(item, "local", `{}`) }); err != nil {
			t.Fatal(err)
		}
	}

	rows, truncated, err := s.Work.Items.WorkV2Items(ctx, "", "", "done", "NEEDLE", 20)
	if err != nil || truncated || len(rows) != 1 || rows[0].ID != done.ID {
		t.Fatalf("completed search: %+v truncated=%v err=%v", rows, truncated, err)
	}
	rows, truncated, err = s.Work.Items.WorkV2Items(ctx, "", "", "open", "board", 20)
	if err != nil || truncated || len(rows) != 1 || rows[0].ID != open.ID {
		t.Fatalf("open search: %+v truncated=%v err=%v", rows, truncated, err)
	}
	rows, truncated, err = s.Work.Items.WorkV2Items(ctx, "", "", "all", "needle", 20)
	if err != nil || truncated || len(rows) != 2 || rows[0].ID != cancelled.ID || rows[1].ID != done.ID {
		t.Fatalf("all search: %+v truncated=%v err=%v", rows, truncated, err)
	}
}

func TestWorkV2ProjectCountsMatchTheBoardsOpenFilter(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	rows := []work.ItemV2{
		v2Item("11100000-0000-4000-8000-000000000001", at),
		v2Item("11100000-0000-4000-8000-000000000002", at.Add(time.Second)),
		v2Item("11100000-0000-4000-8000-000000000003", at.Add(2*time.Second)),
		v2Item("11100000-0000-4000-8000-000000000004", at.Add(3*time.Second)),
	}
	rows[0].Phase = work.PhaseImplementing
	rows[1].Phase, rows[1].ClosedAt = work.PhaseDone, at.Add(4*time.Second)
	rows[2].ProjectID, rows[2].ProjectPath = "project-b", "/project-b"
	rows[2].Phase = work.PhaseAssigned
	rows[3].ProjectID, rows[3].ProjectPath = "project-b", "/project-b"
	rows[3].Phase, rows[3].ClosedAt = work.PhaseCancelled, at.Add(5*time.Second)
	for _, item := range rows {
		item := item
		if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Items().CreateItem(item, "local", `{}`) }); err != nil {
			t.Fatal(err)
		}
	}
	counts, err := s.Work.Items.WorkV2ProjectCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := counts["/project-a"]; got != (workstore.WorkV2ProjectCount{Items: 2, Open: 1}) {
		t.Errorf("/project-a = %+v", got)
	}
	if got := counts["/project-b"]; got != (workstore.WorkV2ProjectCount{Items: 2, Open: 1}) {
		t.Errorf("/project-b = %+v", got)
	}
}

func TestWorkV2ListPagesByNewestUpdateWithoutRepeatingRows(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_100_000, 0)
	for n := 0; n < 27; n++ {
		item := v2Item(fmt.Sprintf("12000000-0000-4000-8000-%012d", n), at.Add(time.Duration(n/3)*time.Second))
		if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Items().CreateItem(item, "local", `{}`) }); err != nil {
			t.Fatal(err)
		}
	}
	first, more, err := s.Work.Items.WorkV2ItemsPage(ctx, "", "", "open", "", 0, "", 10)
	if err != nil || !more || len(first) != 10 {
		t.Fatalf("first page: rows=%d more=%v err=%v", len(first), more, err)
	}
	last := first[len(first)-1]
	second, more, err := s.Work.Items.WorkV2ItemsPage(ctx, "", "", "open", "", last.UpdatedAt.Unix(), last.ID, 10)
	if err != nil || !more || len(second) != 10 {
		t.Fatalf("second page: rows=%d more=%v err=%v", len(second), more, err)
	}
	seen := map[string]bool{}
	for _, item := range first {
		seen[item.ID] = true
	}
	for _, item := range second {
		if seen[item.ID] {
			t.Fatalf("%s appeared on both keyset pages", item.ID)
		}
		if item.UpdatedAt.After(last.UpdatedAt) || item.UpdatedAt.Equal(last.UpdatedAt) && item.ID >= last.ID {
			t.Fatalf("second-page row is not after cursor: %+v after %+v", item, last)
		}
	}
}

func TestWorkV2RootAssignmentIsFoundByConversation(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	item := v2Item("10000000-0000-4000-8000-000000000099", at)
	item.Title = "Fix the Session title"
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		if err := tx.Items().CreateItem(item, "local", `{}`); err != nil {
			return err
		}
		return tx.Assignments().CreateAssignment(work.AssignmentV2{ID: "assignment-a", WorkID: item.ID,
			Mode: "new_session", SessionID: "session-a", Assistant: "codex", State: "active",
			HumanActor: "local", RootAssignment: "root-a", CreatedAt: at, UpdatedAt: at})
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Work.Assignments.WorkV2RootAssignmentsForSessions(ctx, "/project-a", "codex", []string{"session-a", "session-b"})
	if err != nil || len(got) != 1 || got["session-a"] != "root-a" {
		t.Fatalf("Root Assignment %v, %v", got, err)
	}
	if got, err := s.Work.Assignments.WorkV2RootAssignmentsForSessions(ctx, "/another-project", "codex", []string{"session-a"}); err != nil || len(got) != 0 {
		t.Fatalf("other project Root Assignment %v, %v", got, err)
	}
	// No place: the live list asks by conversation alone.
	if got, err := s.Work.Assignments.WorkV2RootAssignmentsForSessions(ctx, "", "codex", []string{"session-a"}); err != nil || got["session-a"] != "root-a" {
		t.Fatalf("placeless Root Assignment %v, %v", got, err)
	}
	if got, err := s.Work.Assignments.WorkV2RootAssignmentsForSessions(ctx, "", "claude", []string{"session-a"}); err != nil || len(got) != 0 {
		t.Fatalf("another assistant's Root Assignment %v, %v", got, err)
	}
}

func TestEpicRootParentComesFromTheAssigningOwner(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	epic := v2Item("10000000-0000-4000-8000-000000000101", at)
	epic.Kind = work.KindEpic
	epic.OwnerSession = "new-owner"
	child := v2Item("10000000-0000-4000-8000-000000000102", at)
	child.ParentID = epic.ID
	plain := v2Item("10000000-0000-4000-8000-000000000103", at)
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		for _, item := range []work.ItemV2{epic, child, plain} {
			if err := tx.Items().CreateItem(item, "local", `{}`); err != nil {
				return err
			}
		}
		for _, a := range []work.AssignmentV2{
			{ID: "epic-child", WorkID: child.ID, Mode: "new_session", SessionID: "child-session", Assistant: "codex", State: "released", HumanActor: work.EpicOwnerActor("original-owner"), RootAssignment: "root-child", CreatedAt: at, UpdatedAt: at},
			{ID: "person-child", WorkID: child.ID, Mode: "new_session", SessionID: "person-session", Assistant: "codex", State: "released", HumanActor: "local", RootAssignment: "root-person", CreatedAt: at, UpdatedAt: at},
			{ID: "existing-child", WorkID: child.ID, Mode: "existing_session", SessionID: "existing-session", Assistant: "codex", State: "released", HumanActor: work.EpicOwnerActor("original-owner"), CreatedAt: at, UpdatedAt: at},
			{ID: "plain-root", WorkID: plain.ID, Mode: "new_session", SessionID: "plain-session", Assistant: "codex", State: "active", HumanActor: work.EpicOwnerActor("original-owner"), RootAssignment: "root-plain", CreatedAt: at, UpdatedAt: at},
		} {
			if err := tx.Assignments().CreateAssignment(a); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Work.Assignments.WorkV2EpicRootParentsForSessions(ctx, "codex", []string{"child-session", "person-session", "existing-session", "plain-session"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["child-session"] != (workstore.EpicRootParent{OwnerSession: "original-owner", EpicID: epic.ID}) {
		t.Fatalf("Epic ancestry = %+v", got)
	}
	if other, err := s.Work.Assignments.WorkV2EpicRootParentsForSessions(ctx, "claude", []string{"child-session"}); err != nil || len(other) != 0 {
		t.Fatalf("another assistant's ancestry = %+v, %v", other, err)
	}
}

func TestDirectTodoReadMarksOnlyItsSessionAndDeleteRemovesText(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	rows := []work.DirectTodoV2{
		{ID: "todo-a", SessionID: "session-a", Text: "first", CreatedBy: "local", CreatedAt: at, Version: 1},
		{ID: "todo-b", SessionID: "session-b", Text: "other", CreatedBy: "local", CreatedAt: at, Version: 1},
	}
	for _, row := range rows {
		if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Todos().CreateDirectTodo(row) }); err != nil {
			t.Fatal(err)
		}
	}
	got, _, err := s.Work.Todos.DirectTodosV2(ctx, "session-a", false, true, 20)
	if err != nil || len(got) != 1 || got[0].ReadAt.IsZero() {
		t.Fatalf("read %+v, %v", got, err)
	}
	other, _, _ := s.Work.Todos.DirectTodosV2(ctx, "session-b", false, false, 20)
	if len(other) != 1 || !other[0].ReadAt.IsZero() {
		t.Fatalf("another session was marked: %+v", other)
	}
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		deleted, err := tx.Todos().DeleteDirectTodo("todo-a", "session-a")
		if !deleted && err == nil {
			t.Fatal("todo was not deleted")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, _, _ = s.Work.Todos.DirectTodosV2(ctx, "session-a", true, false, 20)
	if len(got) != 0 {
		t.Fatalf("deleted text remained: %+v", got)
	}
}

func TestDirectTodoReadDoesNotQueueBehindHeldWriter(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	created := time.Unix(1_790_000_000, 0)
	for _, row := range []work.DirectTodoV2{
		{ID: "first", SessionID: "session-a", Text: "first", CreatedBy: "local", CreatedAt: created, Version: 1},
		{ID: "second", SessionID: "session-a", Text: "second", CreatedBy: "local", CreatedAt: created.Add(time.Second), Version: 1},
	} {
		if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Todos().CreateDirectTodo(row) }); err != nil {
			t.Fatal(err)
		}
	}
	holding := make(chan struct{})
	release := make(chan struct{})
	wrote := make(chan error, 1)
	go func() {
		wrote <- s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
			close(holding)
			<-release
			return nil
		})
	}()
	<-holding
	defer func() {
		close(release)
		if err := <-wrote; err != nil {
			t.Errorf("held writer: %v", err)
		}
	}()

	readCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	rows, truncated, err := s.Work.Todos.DirectTodosV2(readCtx, "session-a", false, false, 1)
	if err != nil || !truncated || len(rows) != 1 || rows[0].ID != "first" || !rows[0].ReadAt.IsZero() || rows[0].Version != 1 {
		t.Fatalf("read behind writer: rows=%+v truncated=%v err=%v", rows, truncated, err)
	}
	markCtx, cancelMark := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancelMark()
	if _, _, err := s.Work.Todos.DirectTodosV2(markCtx, "session-a", false, true, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("mark-read bypassed held writer: %v", err)
	}
}

func TestPersonTodoReadKeepsCompletedRowsAfterOpenRows(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	completed := work.DirectTodoV2{ID: "done", SessionID: "session-a", Text: "finished",
		CreatedBy: "local", CreatedAt: at, Version: 1}
	open := work.DirectTodoV2{ID: "open", SessionID: "session-a", Text: "next",
		CreatedBy: "local", CreatedAt: at.Add(time.Minute), Version: 1}
	for _, row := range []work.DirectTodoV2{completed, open} {
		if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Todos().CreateDirectTodo(row) }); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		prev, err := tx.Todos().DirectTodo(completed.ID)
		if err != nil {
			return err
		}
		next := prev
		next.CompletedAt, next.CompletedBy = at.Add(2*time.Minute), "session-a"
		return tx.Todos().PutDirectTodo(prev, next)
	}); err != nil {
		t.Fatal(err)
	}
	rows, truncated, err := s.Work.Todos.DirectTodosV2(ctx, "session-a", true, false, 20)
	if err != nil || truncated || len(rows) != 2 || rows[0].ID != open.ID || rows[1].ID != completed.ID {
		t.Fatalf("person read: %+v truncated=%v err=%v", rows, truncated, err)
	}
}

func TestDirectTodoImagesStayWithTheTodoAndShareTheWorkImageBudget(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	todo := work.DirectTodoV2{ID: "todo-images", SessionID: "session-a", Text: "inspect this",
		CreatedBy: "local", CreatedAt: at, Version: 1}
	image := work.DirectTodoImageV2{ID: "31000000-0000-4000-8000-000000000001", TodoID: todo.ID,
		Title: "failure.png", MediaType: "image/png", Width: 80, Height: 40, Position: 0,
		CreatedBy: "local", CreatedAt: at}
	data := []byte("normalized todo png")
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		if err := tx.Todos().CreateDirectTodo(todo); err != nil {
			return err
		}
		return tx.Todos().AddDirectTodoImage(image, data)
	}); err != nil {
		t.Fatal(err)
	}
	images, err := s.Work.Media.DirectTodoV2Images(ctx, todo.ID)
	if err != nil || len(images) != 1 || images[0].Title != image.Title || images[0].ByteCount != int64(len(data)) {
		t.Fatalf("metadata: %+v, %v", images, err)
	}
	got, mediaType, ok, err := s.Work.Media.WorkV2ImageBytes(ctx, image.ID)
	if err != nil || !ok || string(got) != string(data) || mediaType != "image/png" {
		t.Fatalf("bytes: %q %q %v %v", got, mediaType, ok, err)
	}
	counts, err := s.Work.Items.WorkV2CapacityCounts(ctx)
	if err != nil || counts["images_per_item"] != 1 || counts["image_bytes_total"] != int64(len(data)) {
		t.Fatalf("capacity: %+v, %v", counts, err)
	}
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		deleted, err := tx.Todos().DeleteDirectTodo(todo.ID, todo.SessionID)
		if !deleted && err == nil {
			t.Fatal("todo was not deleted")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.Work.Media.WorkV2ImageBytes(ctx, image.ID); err != nil || ok {
		t.Fatalf("deleted todo left image bytes: %v %v", ok, err)
	}
}

func TestWorkV2ReferenceImagesKeepMetadataAndBytesTogether(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	item := v2Item("30000000-0000-4000-8000-000000000001", at)
	image := work.ImageV2{ID: "30000000-0000-4000-8000-000000000002", WorkID: item.ID, Title: "checkout.png",
		MediaType: "image/png", Width: 80, Height: 40, Position: 2, CreatedBy: "local", CreatedAt: at}
	data := []byte("normalized png bytes")
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		if err := tx.Items().CreateItem(item, "local", `{}`); err != nil {
			return err
		}
		return tx.Documents().AddImage(image, data)
	}); err != nil {
		t.Fatal(err)
	}
	images, err := s.Work.Media.WorkV2Images(ctx, item.ID)
	if err != nil || len(images) != 1 || images[0].Title != image.Title || images[0].ByteCount != int64(len(data)) {
		t.Fatalf("metadata: %+v, %v", images, err)
	}
	got, mediaType, ok, err := s.Work.Media.WorkV2ImageBytes(ctx, image.ID)
	if err != nil || !ok || string(got) != string(data) || mediaType != "image/png" {
		t.Fatalf("bytes: %q %q %v %v", got, mediaType, ok, err)
	}
	counts, err := s.Work.Items.WorkV2CapacityCounts(ctx)
	if err != nil || counts["images_per_item"] != 1 || counts["image_bytes_total"] != int64(len(data)) {
		t.Fatalf("capacity: %+v, %v", counts, err)
	}
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Documents().DeleteImage(image.ID) }); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.Work.Media.WorkV2ImageBytes(ctx, image.ID); err != nil || ok {
		t.Fatalf("deleted image still readable: %v %v", ok, err)
	}
}

func TestWorkV2ReferenceImageCountRefusesWithoutEvicting(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	item := v2Item("31000000-0000-4000-8000-000000000001", at)
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Items().CreateItem(item, "local", `{}`) }); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < WorkV2ImageLimit; n++ {
		id := fmt.Sprintf("31000000-0000-4000-8000-%012d", n+2)
		err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
			return tx.Documents().AddImage(work.ImageV2{ID: id, WorkID: item.ID, Title: id, MediaType: "image/png",
				Width: 1, Height: 1, CreatedBy: "local", CreatedAt: at}, []byte{byte(n)})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	err = s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		return tx.Documents().AddImage(work.ImageV2{ID: "31000000-0000-4000-8000-000000000099", WorkID: item.ID,
			Title: "too many", MediaType: "image/png", Width: 1, Height: 1, CreatedBy: "local", CreatedAt: at}, []byte{9})
	})
	if !errors.Is(err, ledger.ErrWorkV2ImagesFull) {
		t.Fatalf("seventh image answered %v", err)
	}
	images, _ := s.Work.Media.WorkV2Images(ctx, item.ID)
	if len(images) != WorkV2ImageLimit {
		t.Fatalf("limit evicted an existing image: %d", len(images))
	}
}

func TestTheExplicitV1ResetDoesNotTouchV2OrBrokerHistory(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	old := work.Item{ID: "20000000-0000-4000-8000-000000000001", Project: "/old", Title: "old",
		CreatedAt: at, CreatedBy: "user", Place: work.PlaceBacklog, State: work.ItemPlanned, PlacedAt: at}
	if err := s.Work.Board.WriteWork(ctx, func(tx *WorkTx) error {
		return tx.Create(old, ledger.MoveOf(old.ID, work.Change{From: work.PlaceNone, To: work.PlaceBacklog,
			State: work.ItemPlanned, Trigger: "created", Actor: "user"}, at), 0)
	}); err != nil {
		t.Fatal(err)
	}
	newItem := v2Item("20000000-0000-4000-8000-000000000002", at)
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Items().CreateItem(newItem, "local", `{}`) }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.base.Writer().Exec(`INSERT INTO broker_tasks
      (id,project,repository,assistant,state,created_at,updated_at,secret_hash,record,version) VALUES
      ('task-kept','/kept','','codex','queued',?,?,'hash','{}',0)`, at.Unix(), at.Unix()); err != nil {
		t.Fatal(err)
	}
	counts, err := s.Work.Board.ResetWorkV1(ctx)
	if err != nil || counts["work"] != 1 || counts["moves"] != 1 {
		t.Fatalf("reset %+v, %v", counts, err)
	}
	if _, err := s.Work.Items.WorkV2Item(ctx, newItem.ID); err != nil {
		t.Fatalf("v2 item was touched: %v", err)
	}
	var tasks int
	if err := s.base.Writer().QueryRow(`SELECT COUNT(*) FROM broker_tasks WHERE id='task-kept'`).Scan(&tasks); err != nil || tasks != 1 {
		t.Fatalf("broker history was touched: %d %v", tasks, err)
	}
}

func TestPendingAcceptanceFollowsPhaseOccurrenceAndSeenReceipt(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	item := v2Item("10000000-0000-4000-8000-0000000000a1", at)
	item.Title, item.OwnerSession, item.Phase = "Ship the receipt", "session-a", work.PhaseImplementing
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		if err := tx.Items().CreateItem(item, "local", `{}`); err != nil {
			return err
		}
		return tx.Assignments().CreateAssignment(work.AssignmentV2{ID: "assignment-a1", WorkID: item.ID,
			Mode: "existing_session", SessionID: "session-a", State: "active",
			HumanActor: "local", CreatedAt: at, UpdatedAt: at})
	}); err != nil {
		t.Fatal(err)
	}
	change := func(phase work.Phase, seconds int64) {
		t.Helper()
		prev, err := s.Work.Items.WorkV2Item(ctx, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		next := prev
		next.Phase, next.UpdatedAt = phase, at.Add(time.Duration(seconds)*time.Second)
		if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
			if phase == work.PhaseDone {
				next.ClosedAt, next.OwnerSession = next.UpdatedAt, ""
				a, err := tx.Assignments().ActiveAssignment(item.ID)
				if err != nil {
					return err
				}
				a.State, a.ReleasedAt, a.UpdatedAt = "released", next.UpdatedAt, next.UpdatedAt
				if err := tx.Assignments().UpdateAssignment(a); err != nil {
					return err
				}
			}
			return tx.Items().PutItem(prev, next, "item.phase_changed", "session-a", `{}`)
		}); err != nil {
			t.Fatal(err)
		}
	}
	pending := func() map[string]workstore.PendingAcceptance {
		t.Helper()
		got, err := s.Work.Items.WorkV2PendingAcceptanceForSessions(ctx, []string{"session-a", "session-b"})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	if got := pending(); len(got) != 0 {
		t.Fatalf("implementing is not waiting for acceptance: %+v", got)
	}
	change(work.PhaseDeploying, 10)
	if got := pending()["session-a"]; got.WorkID != item.ID || got.Phase != work.PhaseDeploying ||
		got.Title != "Ship the receipt" || got.Count != 1 || got.EnteredAt.Unix() != at.Unix()+10 {
		t.Fatalf("deploying owner %+v", got)
	}
	if got := pending(); len(got) != 1 {
		t.Fatalf("another Session was given the owner's item: %+v", got)
	}
	// A view of another phase than the item is in marks nothing.
	if marked, err := s.Work.Items.MarkWorkV2PhaseSeen(ctx, item.ID, work.PhaseDone, at); err != nil || marked {
		t.Fatalf("stale phase marked %v, %v", marked, err)
	}
	if marked, err := s.Work.Items.MarkWorkV2PhaseSeen(ctx, item.ID, work.PhaseDeploying, at); err != nil || !marked {
		t.Fatalf("seen deploying %v, %v", marked, err)
	}
	if marked, err := s.Work.Items.MarkWorkV2PhaseSeen(ctx, item.ID, work.PhaseDeploying, at); err != nil || marked {
		t.Fatalf("a second view is not a new receipt: %v, %v", marked, err)
	}
	if got := pending(); len(got) != 0 {
		t.Fatalf("seen deploying still pending: %+v", got)
	}
	// Leaving and coming back is a new occurrence, seen by nobody yet.
	change(work.PhaseImplementing, 20)
	change(work.PhaseDeploying, 30)
	if got := pending()["session-a"]; got.WorkID != item.ID || got.EnteredAt.Unix() != at.Unix()+30 {
		t.Fatalf("re-entered deploying %+v", got)
	}
	// Done releases the owner; the Session whose assignment closed it keeps it.
	change(work.PhaseDone, 40)
	if got := pending()["session-a"]; got.WorkID != item.ID || got.Phase != work.PhaseDone {
		t.Fatalf("done item %+v", got)
	}
	if marked, err := s.Work.Items.MarkWorkV2PhaseSeen(ctx, item.ID, work.PhaseDone, at); err != nil || !marked {
		t.Fatalf("seen done %v, %v", marked, err)
	}
	if got := pending(); len(got) != 0 {
		t.Fatalf("seen done still pending: %+v", got)
	}
}

func TestPendingAcceptanceNamesTheNewestAndCountsTheRest(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	for n, title := range []string{"Older", "Newer"} {
		i := v2Item(fmt.Sprintf("10000000-0000-4000-8000-0000000000b%d", n), at)
		i.Title, i.OwnerSession, i.Phase = title, "session-a", work.PhaseMerging
		next := i
		next.Version, next.Phase, next.UpdatedAt = 1, work.PhaseDeploying, at.Add(time.Duration(n+1)*time.Minute)
		if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
			if err := tx.Items().CreateItem(i, "local", `{}`); err != nil {
				return err
			}
			return tx.Items().PutItem(i, next, "item.phase_changed", "session-a", `{}`)
		}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Work.Items.WorkV2PendingAcceptanceForSessions(ctx, []string{"session-a"})
	if err != nil || got["session-a"].Title != "Newer" || got["session-a"].Count != 2 {
		t.Fatalf("pending %+v, %v", got, err)
	}
	// An item that has not changed phase since the receipts began is not raised.
	legacy := v2Item("10000000-0000-4000-8000-0000000000c1", at)
	legacy.OwnerSession, legacy.Phase = "session-c", work.PhaseDeploying
	if err := s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error { return tx.Items().CreateItem(legacy, "local", `{}`) }); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Work.Items.WorkV2PendingAcceptanceForSessions(ctx, []string{"session-c"}); err != nil || len(got) != 0 {
		t.Fatalf("legacy item raised %+v, %v", got, err)
	}
}

func TestFirstTodoReservationAndBindingSurviveStoreReopen(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const owner = "pending:codex:tmux:%4:42:1000"
	td := work.DirectTodoV2{ID: "first-todo", SessionID: owner, Text: "First instruction", CreatedBy: "device:phone", CreatedAt: time.Now(), Version: 1}
	err = s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		if err := tx.Todos().CreateDirectTodo(td); err != nil {
			return err
		}
		return tx.Todos().ReserveFirstTodoSend(td.ID)
	})
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pending, err := s.Work.Todos.HasPendingDirectTodos(ctx)
	if err != nil || !pending {
		t.Fatalf("pending after reopen: %v %v", pending, err)
	}
	err = s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		exists, submitted, err := tx.Todos().FirstTodoSend(td.ID)
		if err != nil {
			return err
		}
		if !exists || submitted {
			t.Fatalf("reservation after reopen: exists=%v submitted=%v", exists, submitted)
		}
		return tx.Todos().BindDirectTodos(owner, "real-conversation")
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := s.Work.Todos.DirectTodosV2(ctx, "real-conversation", true, false, DirectTodoV2Limit)
	if err != nil || len(rows) != 1 || rows[0].ID != td.ID || rows[0].Version != td.Version {
		t.Fatalf("bound rows: %+v %v", rows, err)
	}
	if err = s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		exists, submitted, err := tx.Todos().FirstTodoSend(td.ID)
		if err != nil {
			return err
		}
		if !exists || submitted {
			t.Fatal("binding lost unresolved reservation")
		}
		_, err = tx.Todos().DeleteDirectTodo(td.ID, "real-conversation")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.Work.Items.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		exists, _, err := tx.Todos().FirstTodoSend(td.ID)
		if exists {
			t.Fatal("delete retained first-send reservation")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	pending, err = s.Work.Todos.HasPendingDirectTodos(ctx)
	if err != nil || pending {
		t.Fatalf("pending after bind/delete: %v %v", pending, err)
	}
}

func TestOlderStepsGainCancellationWithoutChangingCompletionFacts(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, sqlitedb.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE work_v2_steps (
 id TEXT PRIMARY KEY, work_id TEXT NOT NULL, title TEXT NOT NULL,
 done INTEGER NOT NULL DEFAULT 0 CHECK(done IN(0,1)), position INTEGER NOT NULL,
 created_by TEXT NOT NULL, completed_by TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL, completed_at INTEGER, version INTEGER NOT NULL DEFAULT 1);
 INSERT INTO work_v2_steps(id,work_id,title,done,position,created_by,created_at,completed_by,completed_at)
 VALUES('pending','item','必要處理',0,0,'agent',1,'',NULL),('done','item','已完成的處理',1,1,'agent',1,'agent',2);`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := st.Work.Items.WorkV2Steps(context.Background(), "item")
	if err != nil || len(rows) != 2 || !rows[0].Open() || rows[1].Status() != "done" || rows[1].CompletedAt.Unix() != 2 {
		t.Fatalf("migration: %+v %v", rows, err)
	}
	err = st.Work.Items.WriteWorkV2(context.Background(), func(tx *WorkV2Tx) error {
		prev, err := tx.Items().Step("pending")
		if err != nil {
			return err
		}
		next := prev
		next.CancelledAt, next.CancelledBy, next.CancelReason = time.Unix(3, 0), "agent", "已與使用者確認不再需要"
		return tx.Items().PutStep(prev, next)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err = st.Work.Items.WorkV2Steps(context.Background(), "item")
	if err != nil || rows[0].Status() != "cancelled" || rows[0].Done || rows[0].CancelReason == "" || rows[0].CancelledBy != "agent" || rows[0].CancelledAt.Unix() != 3 || rows[0].Version != 2 || rows[1].Status() != "done" {
		t.Fatalf("reopened: %+v %v", rows, err)
	}
}

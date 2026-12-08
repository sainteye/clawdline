package store

import (
	"context"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/taskstore"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// A notice its root has read carries observed_at and no ACK, with
// next_retry_at 0. That row is not due, ever — read as the due query reads
// state and deadline alone, it would be due on every pass and fill the
// window the unread ones are taken from. A delivered row nobody has read is
// due on its deadline, across a reopen, exactly as a row written before
// observed_at meant anything but an ACK.
func TestAReadNoticeIsNotDueAndAnUnreadOneStillIsAfterAReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)
	rows := []ledger.BrokerNotice{
		{ID: "n-unread", TaskID: "t-unread", State: "delivered", Attempts: 1, CreatedAt: at,
			DeliveredAt: at, NextRetryAt: at.Add(2 * time.Minute)},
		{ID: "n-read", TaskID: "t-read", State: "delivered", Attempts: 1, CreatedAt: at,
			DeliveredAt: at, ObservedAt: at.Add(time.Minute)},
		{ID: "n-dead-delivered", TaskID: "t-dead-delivered", State: "dead_letter", CreatedAt: at,
			DeliveredAt: at, DeadLetterAt: at.Add(time.Minute)},
		{ID: "n-dead-missing", TaskID: "t-dead-missing", State: "dead_letter", CreatedAt: at,
			DeadLetterAt: at.Add(time.Minute)},
	}
	for _, n := range rows {
		if err := s.Tasks.Broker.SaveBrokerTaskWithNotice(ctx, ledger.BrokerRow{ID: n.TaskID}, &n, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	due, err := s.Tasks.Notices.DueBrokerNotices(ctx, at.Add(time.Hour), 32)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID != "n-unread" {
		t.Fatalf("due after the reopen: %+v", due)
	}
	if early, _ := s.Tasks.Notices.DueBrokerNotices(ctx, at.Add(time.Minute), 32); len(early) != 0 {
		t.Fatalf("due before its deadline: %+v", early)
	}
	counts, err := s.Tasks.Notices.BrokerNoticeCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Delivered != 2 || counts.DeadLetter != 2 || counts.DeadLetterDelivered != 1 || !counts.OldestPending.Equal(at) {
		t.Fatalf("counts: %+v", counts)
	}
	read, err := s.Tasks.Notices.BrokerNotice(ctx, "t-read")
	if err != nil || !read.ObservedAt.Equal(at.Add(time.Minute)) || !read.AcknowledgedAt.IsZero() {
		t.Fatalf("the read row as stored: %+v %v", read, err)
	}
}

func TestFailedNoticeCommitDoesNotReturnEffects(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	n := ledger.BrokerNotice{ID: "notice", TaskID: "task", State: "pending", CreatedAt: time.Now()}
	if err := s.Tasks.Broker.SaveBrokerTaskWithNotice(ctx, ledger.BrokerRow{ID: n.TaskID}, &n, nil); err != nil {
		t.Fatal(err)
	}
	// The update and effect insert succeed, but the deferred foreign key
	// fails at commit.
	if _, err := s.base.Writer().Exec(`CREATE TABLE notice_parent(id INTEGER PRIMARY KEY);
		CREATE TABLE notice_child(id INTEGER REFERENCES notice_parent(id) DEFERRABLE INITIALLY DEFERRED);
		CREATE TRIGGER reject_notice_commit AFTER UPDATE ON broker_notices BEGIN
			INSERT INTO notice_child VALUES(1);
		END`); err != nil {
		t.Fatal(err)
	}
	n.State = "dead_letter"
	applied, ids, err := s.Tasks.Coord.UpdateBrokerNoticeWith(ctx, taskstore.NoticeExpect{State: "pending"}, n, nil,
		[]ledger.Effect{{Kind: "test", Subject: n.TaskID}})
	if err == nil || applied || ids != nil {
		t.Fatalf("failed move returned applied=%v ids=%v err=%v", applied, ids, err)
	}
	row, err := s.Tasks.Notices.BrokerNotice(ctx, n.TaskID)
	if err != nil || row.State != "pending" {
		t.Fatalf("notice after failed commit: %+v %v", row, err)
	}
	effects, err := s.Tasks.Outbox.Effects(ctx, "test", n.TaskID)
	if err != nil || len(effects) != 0 {
		t.Fatalf("effects after failed commit: %+v %v", effects, err)
	}
}

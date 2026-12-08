package peerstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
)

func testEndpoint(machine, session string) agenthandoff.Endpoint {
	return agenthandoff.Endpoint{
		MachineID:           machine,
		SessionID:           session,
		ExecutionGeneration: "11111111111111111111111111111111",
	}
}

func testDigest(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func TestPeerstoreRetiresCompletedItemsPast512AndDeduplicatesReplays(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "private-peers")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	oldAt := time.Now().UTC().Add(-time.Duration(PeerTerminalRetentionSecondsLimit+3600) * time.Second)
	src := testEndpoint("machine-a", "session-a")
	dst := testEndpoint("machine-b", "session-b")

	var firstReq agenthandoff.Request
	for i := 0; i < InboxLimit; i++ {
		body := fmt.Sprintf("msg-%d", i)
		req := agenthandoff.Request{
			RequestID:  fmt.Sprintf("req-%04d", i),
			Kind:       agenthandoff.Message,
			Source:     src,
			Target:     dst,
			GrantID:    "grant-1",
			BodyDigest: testDigest(body),
		}
		if i == 0 {
			firstReq = req
		}
		if err := st.SaveOutbox(ctx, agenthandoff.OutboxItem{
			Request: req, RelayAccepted: "unknown", RelayDelivered: "unknown", At: oldAt,
		}); err != nil {
			t.Fatalf("SaveOutbox %d: %v", i, err)
		}
		if err := st.MarkOutbox(ctx, req.RequestID, "accepted", "delivered"); err != nil {
			t.Fatalf("MarkOutbox %d: %v", i, err)
		}
		if err := st.PutInbox(ctx, agenthandoff.InboxItem{Request: req, Body: body, At: oldAt}); err != nil {
			t.Fatalf("PutInbox %d: %v", i, err)
		}
		if err := st.MarkInboxRead(ctx, req.RequestID, oldAt); err != nil {
			t.Fatalf("MarkInboxRead %d: %v", i, err)
		}
	}

	// 513th item triggers on-demand retirement of terminal items past 14d and succeeds.
	nextBody := "msg-513"
	nextReq := agenthandoff.Request{
		RequestID:  "req-0513",
		Kind:       agenthandoff.Message,
		Source:     src,
		Target:     dst,
		GrantID:    "grant-1",
		BodyDigest: testDigest(nextBody),
	}
	if err := st.SaveOutbox(ctx, agenthandoff.OutboxItem{
		Request: nextReq, RelayAccepted: "unknown", RelayDelivered: "unknown", At: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("513th SaveOutbox failed after completed items: %v", err)
	}
	if err := st.PutInbox(ctx, agenthandoff.InboxItem{Request: nextReq, Body: nextBody, At: time.Now().UTC()}); err != nil {
		t.Fatalf("513th PutInbox failed after completed items: %v", err)
	}

	// Tombstones survive restart and deduplicate identical replays while rejecting conflicts.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.PutInbox(ctx, agenthandoff.InboxItem{Request: firstReq, Body: "msg-0", At: time.Now().UTC()}); err != nil {
		t.Fatalf("identical inbox replay after retirement should succeed: %v", err)
	}
	if err := st.PutInbox(ctx, agenthandoff.InboxItem{Request: firstReq, Body: "tampered", At: time.Now().UTC()}); err == nil {
		t.Fatal("conflicting inbox replay against tombstone should fail")
	}
	if err := st.SaveOutbox(ctx, agenthandoff.OutboxItem{
		Request: firstReq, RelayAccepted: "unknown", RelayDelivered: "unknown", At: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("identical outbox replay after retirement should succeed: %v", err)
	}
	badReq := firstReq
	badReq.BodyDigest = testDigest("other")
	if err := st.SaveOutbox(ctx, agenthandoff.OutboxItem{
		Request: badReq, RelayAccepted: "unknown", RelayDelivered: "unknown", At: time.Now().UTC(),
	}); err == nil {
		t.Fatal("conflicting outbox replay against tombstone should fail")
	}
	tombstones, err := st.TombstoneCount(ctx)
	if err != nil || tombstones < int64(InboxLimit*2) {
		t.Fatalf("expected >= %d tombstones, got %d err=%v", InboxLimit*2, tombstones, err)
	}
}

func TestPeerstoreStillRefuses512UnfinishedItems(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "private-peers")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	oldAt := time.Now().UTC().Add(-time.Duration(PeerTerminalRetentionSecondsLimit+3600) * time.Second)
	recentAt := time.Now().UTC().Add(-time.Hour)
	src := testEndpoint("machine-a", "session-a")
	dst := testEndpoint("machine-b", "session-b")

	for i := 0; i < OutboxLimit; i++ {
		body := fmt.Sprintf("open-%d", i)
		req := agenthandoff.Request{
			RequestID:  fmt.Sprintf("open-%04d", i),
			Kind:       agenthandoff.Message,
			Source:     src,
			Target:     dst,
			GrantID:    "grant-1",
			BodyDigest: testDigest(body),
		}
		// Outbox remains undelivered (unknown); inbox is >14d old but UNREAD so must stay.
		if err := st.SaveOutbox(ctx, agenthandoff.OutboxItem{
			Request: req, RelayAccepted: "unknown", RelayDelivered: "unknown", At: oldAt,
		}); err != nil {
			t.Fatalf("SaveOutbox %d: %v", i, err)
		}
		if err := st.PutInbox(ctx, agenthandoff.InboxItem{Request: req, Body: body, At: oldAt}); err != nil {
			t.Fatalf("PutInbox %d: %v", i, err)
		}
	}

	overflowReq := agenthandoff.Request{
		RequestID:  "overflow",
		Kind:       agenthandoff.Message,
		Source:     src,
		Target:     dst,
		GrantID:    "grant-1",
		BodyDigest: testDigest("overflow"),
	}
	if err := st.SaveOutbox(ctx, agenthandoff.OutboxItem{
		Request: overflowReq, RelayAccepted: "unknown", RelayDelivered: "unknown", At: recentAt,
	}); !errors.Is(err, agenthandoff.ErrRecordsFull) {
		t.Fatalf("expected agenthandoff.ErrRecordsFull for 513th undelivered outbox, got %v", err)
	}
	if err := st.PutInbox(ctx, agenthandoff.InboxItem{Request: overflowReq, Body: "overflow", At: recentAt}); !errors.Is(err, agenthandoff.ErrRecordsFull) {
		t.Fatalf("expected agenthandoff.ErrRecordsFull for 513th recent inbox, got %v", err)
	}
}

func TestPeerstoreSourceAndTargetTasksRetireAfterAckAndRejectDuplicateFinish(t *testing.T) {
	ctx := context.Background()
	srcDir := filepath.Join(t.TempDir(), "src-peers")
	dstDir := filepath.Join(t.TempDir(), "dst-peers")
	srcStore, err := Open(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	defer srcStore.Close()
	dstStore, err := Open(dstDir)
	if err != nil {
		t.Fatal(err)
	}
	defer dstStore.Close()

	srcEP := testEndpoint("machine-a", "session-a")
	dstEP := testEndpoint("machine-b", "session-b")
	taskID := "11111111-1111-4111-8111-111111111111"
	startBody := `{"assistant":"claude","title":"Disk inventory","instructions":"Inspect disk usage without deleting files."}`
	start := agenthandoff.TaskStart{
		TaskID:          taskID,
		RequestID:       "start-req-1",
		Source:          srcEP,
		TargetMachineID: "machine-b",
		TargetProjectID: "project-b",
		PairID:          "pair-1",
		BodyDigest:      testDigest(startBody),
	}
	oldAt := time.Now().UTC().Add(-time.Duration(PeerTerminalRetentionSecondsLimit+3600) * time.Second)

	// Source side: save start + inbound finish, observe + ack.
	startItem := agenthandoff.TaskStartOutboxItem{
		Start: start, Frame: []byte(`{"sealed":"start"}`),
		RelayAccepted: "unknown", RelayDelivered: "unknown", At: oldAt,
	}
	if err := srcStore.SaveTaskStartOutbox(ctx, startItem); err != nil {
		t.Fatal(err)
	}
	finishBody := "all done"
	inFinish := agenthandoff.TaskEvent{
		RequestID:  "finish-req-1",
		Kind:       agenthandoff.TaskEventFinish,
		Start:      start,
		Sender:     dstEP,
		Recipient:  srcEP,
		BodyDigest: testDigest(finishBody),
	}
	if err := srcStore.SaveTaskEvent(ctx, agenthandoff.TaskEventRecord{
		Event: inFinish, Direction: "in", Body: finishBody, At: oldAt,
	}); err != nil {
		t.Fatal(err)
	}
	// Before ack, PruneTerminal must NOT retire the source task.
	if rep, err := srcStore.PruneTerminal(ctx, time.Now().UTC()); err != nil || rep.TaskStartsRetired != 0 {
		t.Fatalf("unacked source task must not retire: rep=%+v err=%v", rep, err)
	}
	if err := srcStore.MarkTaskFinishObserved(ctx, inFinish); err != nil {
		t.Fatal(err)
	}
	if err := srcStore.MarkTaskFinishAcknowledged(ctx, inFinish); err != nil {
		t.Fatal(err)
	}
	// Advance time 15 days past ack -> source task and its events retire into tombstones.
	future := time.Now().UTC().Add(time.Duration(PeerTerminalRetentionSecondsLimit+3600) * time.Second)
	if rep, err := srcStore.PruneTerminal(ctx, future); err != nil || rep.TaskStartsRetired != 1 || rep.EventsRetired != 1 {
		t.Fatalf("expected source task retirement: rep=%+v err=%v", rep, err)
	}
	// Replaying identical TaskStart succeeds via tombstone; reusing RequestID for another task conflicts.
	if err := srcStore.SaveTaskStartOutbox(ctx, startItem); err != nil {
		t.Fatalf("identical TaskStart replay should succeed: %v", err)
	}
	otherTask := startItem
	otherTask.Start.TaskID = "22222222-2222-4222-8222-222222222222"
	if err := srcStore.SaveTaskStartOutbox(ctx, otherTask); err == nil {
		t.Fatal("reusing retired start RequestID for another task should conflict")
	}
	// Duplicate finish event with a new RequestID is rejected by task_finish tombstone.
	dupFinish := inFinish
	dupFinish.RequestID = "finish-req-2"
	if err := srcStore.SaveTaskEvent(ctx, agenthandoff.TaskEventRecord{
		Event: dupFinish, Direction: "in", Body: finishBody, At: future,
	}); err == nil {
		t.Fatal("duplicate inbound finish after retirement must be rejected")
	}
	// Late non-finish message event for an already-retired task is rejected instead of creating an orphan.
	lateMsg := inFinish
	lateMsg.RequestID = "msg-after-retire"
	lateMsg.Kind = agenthandoff.TaskEventMessage
	if err := srcStore.SaveTaskEvent(ctx, agenthandoff.TaskEventRecord{
		Event: lateMsg, Direction: "in", Body: finishBody, At: future,
	}); err == nil {
		t.Fatal("late message event after task retirement must be rejected")
	}

	// Target side: accept, open, finish, deliver outbound finish -> retires past 14d.
	remoteTask := agenthandoff.RemoteTask{Start: start, Body: startBody, State: "accepted", At: oldAt}
	if err := dstStore.SaveRemoteTask(ctx, remoteTask); err != nil {
		t.Fatal(err)
	}
	if err := dstStore.MarkRemoteTaskOpened(ctx, taskID, dstEP.SessionID, dstEP.ExecutionGeneration); err != nil {
		t.Fatal(err)
	}
	if err := dstStore.MarkRemoteTaskFinished(ctx, taskID, finishBody); err != nil {
		t.Fatal(err)
	}
	outFinish := inFinish
	if err := dstStore.SaveTaskEvent(ctx, agenthandoff.TaskEventRecord{
		Event: outFinish, Direction: "out", Frame: []byte(`{"sealed":"finish"}`),
		RelayDelivered: "unknown", At: oldAt,
	}); err != nil {
		t.Fatal(err)
	}
	// Before outbound finish is delivered, must NOT retire.
	if rep, err := dstStore.PruneTerminal(ctx, time.Now().UTC()); err != nil || rep.RemoteTasksRetired != 0 {
		t.Fatalf("undelivered target task must not retire: rep=%+v err=%v", rep, err)
	}
	if err := dstStore.MarkTaskEventDelivered(ctx, outFinish, "delivered"); err != nil {
		t.Fatal(err)
	}
	if rep, err := dstStore.PruneTerminal(ctx, time.Now().UTC()); err != nil || rep.RemoteTasksRetired != 1 || rep.EventsRetired != 1 {
		t.Fatalf("expected target task retirement: rep=%+v err=%v", rep, err)
	}
	if err := dstStore.SaveRemoteTask(ctx, remoteTask); err != nil {
		t.Fatalf("identical RemoteTask replay should succeed: %v", err)
	}
	conflictTask := remoteTask
	conflictTask.Body = "different"
	conflictTask.Start.BodyDigest = testDigest("different")
	if err := dstStore.SaveRemoteTask(ctx, conflictTask); err == nil {
		t.Fatal("conflicting RemoteTask replay should fail")
	}
}

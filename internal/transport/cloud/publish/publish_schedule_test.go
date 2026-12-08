package publish

import (
	"context"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
)

func TestDecideTickScheduleMatrix(t *testing.T) {
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

	if got := decideTick(base, time.Time{}, true, false); got != tickRunPass {
		t.Fatalf("watched tick = %v, want tickRunPass", got)
	}
	if got := decideTick(base, base, true, true); got != tickRunPass {
		t.Fatalf("rewatched tick = %v, want tickRunPass", got)
	}
	if got := decideTick(base, time.Time{}, false, false); got != tickEnterUnwatchedDescriptorOnly {
		t.Fatalf("first unwatched tick = %v, want tickEnterUnwatchedDescriptorOnly", got)
	}
	if got := decideTick(base.Add(UnwatchedProbe-time.Second), base, false, true); got != tickDescriptorOnly {
		t.Fatalf("unwatched before probe = %v, want tickDescriptorOnly", got)
	}
	if got := decideTick(base.Add(UnwatchedProbe), base, false, true); got != tickUnwatchedProbePass {
		t.Fatalf("unwatched at probe boundary = %v, want tickUnwatchedProbePass", got)
	}
}

func TestPublisherAudienceSeenAckedAndReconnectReset(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	p := &Publisher{
		Descriptor: Descriptor{MachineID: "machine-a"},
		Now:        func() time.Time { return now },
	}

	// New socket starts watched until an empty status ack arrives.
	if !p.Watched() {
		t.Fatal("fresh publisher should start watched")
	}

	// Self and empty device IDs are ignored.
	p.Seen("")
	p.Seen("machine-a")
	if p.takeRestate() {
		t.Fatal("empty or self Seen must not trigger restate")
	}

	// Non-status channel acks do not alter watched state.
	now = now.Add(time.Second)
	p.Acked("s/machine-a/session-1", 0)
	if !p.Watched() {
		t.Fatal("s/ channel zero fanout must not mark publisher unwatched")
	}

	// Status channel zero fanout marks unwatched.
	now = now.Add(time.Second)
	p.Acked("ss/machine-a", 0)
	if p.Watched() {
		t.Fatal("ss/ zero fanout should mark publisher unwatched")
	}

	// New viewer Seen wakes watched and sets restate once; duplicate Seen does not re-arm restate.
	now = now.Add(time.Second)
	p.Seen("viewer-1")
	if !p.Watched() {
		t.Fatal("Seen viewer should restore watched state")
	}
	if !p.takeRestate() {
		t.Fatal("first Seen viewer should owe a restate")
	}
	if p.takeRestate() {
		t.Fatal("takeRestate should clear the debt")
	}
	now = now.Add(time.Second)
	p.Seen("viewer-1")
	if p.takeRestate() {
		t.Fatal("duplicate Seen on same socket must not re-arm restate")
	}

	// Positive orch/ ack keeps watched even after earlier zero fanout.
	now = now.Add(time.Second)
	p.Acked("orch/machine-a", 0)
	if p.Watched() {
		t.Fatal("orch/ zero fanout should mark unwatched")
	}
	now = now.Add(time.Second)
	p.Acked("orch/machine-a", 2)
	if !p.Watched() {
		t.Fatal("orch/ positive fanout should restore watched")
	}

	// Reconnect clears audience so previously-seen viewer triggers restate again.
	p.forgetAudience()
	if !p.Watched() {
		t.Fatal("forgetAudience should reset socket to initially watched")
	}
	now = now.Add(time.Second)
	p.Seen("viewer-1")
	if !p.takeRestate() {
		t.Fatal("viewer seen after forgetAudience should trigger restate on the new socket")
	}
}

func TestPublisherChangedHeartbeatAndVolatileCoalescing(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	p := &Publisher{
		Now:           func() time.Time { return now },
		VolatileEvery: 15 * time.Second,
	}

	row1 := map[string]any{
		"state":    "working",
		"line":     "Running tests ↓ 120 tokens",
		"activity": map[string]any{"at": 100, "reply_at": 90},
		"agents":   []string{"a"},
	}
	row2VolatileOnly := map[string]any{
		"state":    "working",
		"line":     "Running tests ↓ 450 tokens",
		"activity": map[string]any{"at": 105, "reply_at": 90},
		"agents":   []string{"a", "b"},
	}
	row3SteadyReply := map[string]any{
		"state":    "working",
		"line":     "Running tests ↓ 460 tokens",
		"activity": map[string]any{"at": 106, "reply_at": 106},
		"agents":   []string{"a", "b"},
	}

	id1, st1 := mustJSON(row1), mustJSON(volatileFree(row1))
	id2, st2 := mustJSON(row2VolatileOnly), mustJSON(volatileFree(row2VolatileOnly))
	id3, st3 := mustJSON(row3SteadyReply), mustJSON(volatileFree(row3SteadyReply))

	if !p.changedCoalesced("s1", id1, st1) {
		t.Fatal("first publish must be accepted")
	}

	// Same identity inside Heartbeat is suppressed.
	now = now.Add(Heartbeat - time.Second)
	if p.changedCoalesced("s1", id1, st1) {
		t.Fatal("identical row before Heartbeat must be skipped")
	}

	// Same identity at Heartbeat is republished.
	now = now.Add(time.Second)
	if !p.changedCoalesced("s1", id1, st1) {
		t.Fatal("identical row at Heartbeat must republish")
	}

	// Volatile-only change inside VolatileEvery is coalesced.
	now = now.Add(5 * time.Second)
	if p.changedCoalesced("s1", id2, st2) {
		t.Fatal("volatile-only change inside window must be coalesced")
	}

	// Volatile-only change once VolatileEvery elapses goes out.
	now = now.Add(10 * time.Second)
	if !p.changedCoalesced("s1", id2, st2) {
		t.Fatal("volatile-only change after window must publish")
	}

	// Steady field change (activity.reply_at) bypasses the coalescing window immediately.
	now = now.Add(time.Second)
	if !p.changedCoalesced("s1", id3, st3) {
		t.Fatal("steady reply_at change must publish immediately")
	}

	// forget clears history so the same payload publishes immediately.
	p.forget("s1")
	if !p.changedCoalesced("s1", id3, st3) {
		t.Fatal("forgotten key must publish immediately")
	}
}

func TestPublisherRichRowWindowAndSnapshotBounds(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	p := &Publisher{
		Now:           func() time.Time { return now },
		VolatileEvery: 15 * time.Second,
		audience: Audience{richAudiences: map[string]richAudience{
			"s/m/zero": {sequence: 1, fanout: 0, at: now},
			"s/m/live": {sequence: 1, fanout: 1, at: now},
		}},
	}

	if got := p.richRowWindow("s/m/zero", false); got != UnwatchedProbe {
		t.Fatalf("unwatched rich row window = %v, want %v", got, UnwatchedProbe)
	}
	if got := p.richRowWindow("s/m/zero", true); got != 15*time.Second {
		t.Fatalf("direct rich row window = %v, want 15s", got)
	}
	if got := p.richRowWindow("s/m/live", false); got != 15*time.Second {
		t.Fatalf("live rich row window = %v, want 15s", got)
	}

	// SnapshotFrom while stopped refuses cloud_starting.
	_, refusal := p.SnapshotFrom(context.Background(), "v1", true)
	if refusal == nil || refusal.Code != "cloud_starting" {
		t.Fatalf("stopped SnapshotFrom refusal = %+v, want cloud_starting", refusal)
	}

	// StateRow while stopped refuses cloud_starting.
	_, refusal = p.StateRow(context.Background(), "v1", "s1")
	if refusal == nil || refusal.Code != "cloud_starting" {
		t.Fatalf("stopped StateRow refusal = %+v, want cloud_starting", refusal)
	}
}

func TestTickReEvaluatesProbeDeadlineAfterUnwatchedLog(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	var reads int
	p := &Publisher{
		Descriptor: Descriptor{MachineID: "machine-a"},
		Now:        func() time.Time { return now },
		Router:     &fixedRouter{body: `{"sessions":[]}`},
		Sessions: func(context.Context) ([]byte, bool) {
			reads++
			return []byte(`{"sessions":[]}`), true
		},
		Publish: func(context.Context, cloudport.SnapshotFrame) error { return nil },
		Log: func(string, ...any) {
			// Simulate synchronous log write crossing the probe deadline.
			now = now.Add(UnwatchedProbe)
		},
	}
	p.resetChangeHistory()
	// Mark unwatched via a zero-fanout status ack.
	p.Acked("ss/machine-a", 0)
	if p.Watched() {
		t.Fatal("expected unwatched publisher")
	}
	p.tick(context.Background())
	if reads != 1 {
		t.Fatalf("expected immediate probe pass when unwatched log elapsed >= UnwatchedProbe, got reads=%d", reads)
	}
}

func TestPublisherCloseDrainsPendingStateRowWaiters(t *testing.T) {
	p := &Publisher{Now: time.Now}
	_ = p.open()
	done := make(chan *cloudops.Refusal, 1)
	go func() {
		_, refusal := p.StateRow(context.Background(), "viewer-1", "session-1")
		done <- refusal
	}()
	deadline := time.Now().Add(time.Second)
	for len(p.sched.rows) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	p.close()
	select {
	case refusal := <-done:
		if refusal == nil || refusal.Code != "cloud_reconnecting" {
			t.Fatalf("StateRow after close = %+v, want cloud_reconnecting", refusal)
		}
	case <-time.After(time.Second):
		t.Fatal("StateRow remained blocked after Publisher.close()")
	}
}

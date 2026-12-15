package publish

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

func nobodyWatching(p *Publisher, out *collector) {
	p.Publish = func(ctx context.Context, o cloudport.SnapshotFrame) error {
		_ = out.publish(ctx, o)
		p.Acked(o.Channel, 0)
		return nil
	}
}

func countedSessions(p *Publisher, builds *atomic.Int32) {
	p.Sessions = func(context.Context) ([]byte, bool) {
		builds.Add(1)
		return []byte(completeScan), true
	}
}

func TestAPublisherNobodyWatchesKeepsOnlyTheDescriptorHeartbeat(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	out := &collector{}
	var builds atomic.Int32
	p := newPublisher(&fixedRouter{body: completeScan}, out)
	p.Now = func() time.Time { return at }
	countedSessions(p, &builds)
	nobodyWatching(p, out)
	ctx := context.Background()

	p.firstPass(ctx)
	if builds.Load() != 1 || !strings.Contains(strings.Join(out.channels(), " "), "ss/mac-01/") {
		t.Fatalf("the first pass built %d lists and published %v", builds.Load(), out.channels())
	}
	if p.Watched() {
		t.Fatal("every receipt fanned out to nobody, yet the publisher believes it is watched")
	}
	out.reset()

	window := Heartbeat + time.Minute
	for elapsed := time.Duration(0); elapsed < window; elapsed += SnapshotInterval {
		at = at.Add(SnapshotInterval)
		p.Pass(ctx)
	}
	probes := int32(window / UnwatchedProbe)
	if n := builds.Load() - 1; n < probes-1 || n > probes {
		t.Fatalf("an unwatched publisher built the Session list %d more times in %s; want about %d probes, not %d passes",
			n, window, probes, window/SnapshotInterval)
	}
	out.reset()

	before := builds.Load()
	p.Seen("phone-01")
	at = at.Add(SnapshotInterval)
	p.Pass(ctx)
	got := strings.Join(out.channels(), " ")
	if builds.Load() != before+1 || !strings.Contains(got, "orch/mac-01") || !strings.Contains(got, "ss/mac-01/") || !strings.Contains(got, InventorySessionID) {
		t.Fatalf("after a viewer was heard from: %d builds, published %q", builds.Load(), got)
	}
}

func TestAPageConnectingAfterAnIdlePeriodGetsACompleteSnapshotAtOnce(t *testing.T) {
	out := &collector{}
	var builds atomic.Int32
	p := newPublisher(&fixedRouter{body: completeScan}, out)
	p.Every = 20 * time.Millisecond
	countedSessions(p, &builds)
	nobodyWatching(p, out)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { _ = p.Run(ctx); close(done) }()
	waitFor(t, "the first pass", func() bool { return builds.Load() == 1 && !p.Watched() })
	time.Sleep(15 * p.Every)
	if n := builds.Load(); n != 1 {
		t.Fatalf("idle passes built the Session list %d more times", n-1)
	}
	out.reset()

	asked := time.Now()
	stated, refusal := p.SnapshotFrom(ctx, "phone-01", true)
	waited := time.Since(asked)
	if refusal != nil {
		t.Fatalf("refused: %+v", *refusal)
	}
	if strings.Join(stated.IDs, ",") != "%19" || !stated.Complete {
		t.Fatalf("answered %+v", stated)
	}
	if waited > time.Second {
		t.Fatalf("the snapshot waited %s", waited)
	}
	if builds.Load() != 2 {
		t.Fatalf("the snapshot was answered from %d builds, want one built for it", builds.Load()-1)
	}
	got := strings.Join(out.channels(), " ")
	for _, want := range []string{"orch/mac-01", "s/mac-01/%2519", "ss/mac-01/", "s/mac-01/" + InventorySessionID} {
		if !strings.Contains(got, want) {
			t.Fatalf("before the answer the machine published %q, missing %s", got, want)
		}
	}
	cancel()
	<-done
}

func TestAnUnwatchedPublisherStillSendsAChangedRowWithinOneProbe(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	out := &collector{}
	var builds atomic.Int32
	p := newPublisher(&fixedRouter{body: completeScan}, out)
	p.Now = func() time.Time { return at }
	countedSessions(p, &builds)
	nobodyWatching(p, out)
	ctx := context.Background()
	p.firstPass(ctx)
	at = at.Add(SnapshotInterval)
	p.Pass(ctx)
	if p.Watched() {
		t.Fatal("every receipt fanned out to nobody, yet the publisher believes it is watched")
	}
	changed := strings.Replace(completeScan, `"tty":"ttys001"`, `"tty":"ttys009"`, 1)
	if changed == completeScan {
		t.Fatal("the fixture has no row to change")
	}
	p.Sessions = func(context.Context) ([]byte, bool) {
		builds.Add(1)
		return []byte(changed), true
	}
	out.reset()
	sent := false
	for elapsed := time.Duration(0); elapsed <= UnwatchedProbe && !sent; elapsed += SnapshotInterval {
		at = at.Add(SnapshotInterval)
		p.Pass(ctx)
		for _, ch := range out.channels() {
			if (strings.HasPrefix(ch, "s/mac-01/") || strings.HasPrefix(ch, "ss/mac-01/")) &&
				!strings.HasSuffix(ch, InventorySessionID) {
				sent = true
			}
		}
	}
	if !sent {
		t.Fatalf("a changed row was not sent within %s while the relay answered nobody; published %v",
			UnwatchedProbe, out.channels())
	}
}

func TestMayHaveSessionViewerUsesFreshEvidenceForTheTarget(t *testing.T) {
	now := time.Now()
	p := &Publisher{Descriptor: Descriptor{MachineID: "machine"}, Now: func() time.Time { return now }}
	const maxAge = 2 * time.Minute
	watching := func() bool { return p.MayHaveSessionViewer("target", maxAge) }
	if !watching() {
		t.Fatal("the relay has not reported an audience")
	}
	p.Acked("ss/machine/target", 0)
	if watching() {
		t.Fatal("a fresh empty machine audience rules out a relay viewer")
	}
	now = now.Add(time.Second)
	p.Acked("ss/machine/target", 1)
	p.RichRowAcked("s/machine/other", 1, 0)
	if !watching() {
		t.Fatal("another Session's receipt cannot establish absence")
	}
	p.RichRowAcked("s/machine/target", 2, 0)
	p.DirectWatching = func() bool { return true }
	if watching() {
		t.Fatal("a machine-list or direct viewer alone is not watching the target")
	}
	p.RichRowAcked("s/machine/target", 3, 1)
	p.RichRowAcked("s/machine/target", 2, 0)
	if !watching() {
		t.Fatal("an older receipt cannot displace a target subscriber")
	}
	p.RichRowAcked("s/machine/target", 4, 0)
	now = now.Add(maxAge + time.Second)
	if !watching() {
		t.Fatal("an expired receipt cannot establish target absence")
	}
	p.RichRowAcked("s/machine/target", 5, 0)
	p.forgetAudience()
	if !watching() {
		t.Fatal("a new connection needs its own audience receipt")
	}
}

func TestResetGenerationClearsStaleAudienceAndCacheAcrossRotation(t *testing.T) {
	now := time.Now()
	router := newPathRouter(
		`{"at":1,"sessions":[]}`,
		tasksBody(map[string]any{"id": taskID(1), "state": "running", "title": "old"}),
	)
	var published []cloudport.SnapshotFrame
	p := &Publisher{
		Descriptor: Descriptor{MachineID: "machine"},
		Router:     router,
		Publish: func(_ context.Context, frame cloudport.SnapshotFrame) error {
			published = append(published, frame)
			return nil
		},
		Now: func() time.Time { return now },
	}

	p.pass(context.Background())
	p.RichRowAcked("s/machine/target", 1, 0)
	if p.MayHaveSessionViewer("target", time.Minute) {
		t.Fatal("generation 1 zero-fanout receipt should report unwatched")
	}
	if len(p.tasks.tasks) != 1 {
		t.Fatalf("generation 1 tasks = %d, want 1", len(p.tasks.tasks))
	}
	if got := p.tasks.reads.Load(); got != 1 {
		t.Fatalf("generation 1 task reads = %d, want 1", got)
	}
	now = now.Add(10 * time.Second)
	if r := p.TaskListReading(); r.Used != 10 {
		t.Fatalf("generation 1 TaskListReading.Used = %d, want 10", r.Used)
	}

	p.TaskListChanged()
	p.ResetGeneration()

	if !p.MayHaveSessionViewer("target", time.Minute) {
		t.Fatal("ResetGeneration left stale zero-fanout receipt from previous generation")
	}
	if len(p.tasks.tasks) != 0 || len(p.index.statusRows) != 0 || len(p.index.listed) != 0 {
		t.Fatal("ResetGeneration did not clear prior generation caches")
	}
	if !p.tasks.moved.Load() {
		t.Fatal("ResetGeneration cleared pending TaskListChanged dirty bit")
	}
	if got := p.tasks.reads.Load(); got != 0 {
		t.Fatalf("post-reset task reads = %d, want 0", got)
	}
	if r := p.TaskListReading(); r.Used != 0 {
		t.Fatalf("post-reset TaskListReading.Used = %d, want 0", r.Used)
	}

	router.mu.Lock()
	router.status["/v1/orchestrator/tasks"] = 503
	router.mu.Unlock()
	published = nil
	p.pass(context.Background())
	for _, f := range published {
		if f.Channel == "orch/machine" && strings.Contains(string(f.Payload), taskID(1)) {
			t.Fatalf("generation 2 emitted stale task from generation 1: %s", f.Payload)
		}
	}
}

func TestSessionViewerKeepsPositiveEvidenceDuringRestate(t *testing.T) {
	now := time.Now()
	p := &Publisher{Descriptor: Descriptor{MachineID: "machine"}, Now: func() time.Time { return now }}
	p.RichRowAcked("s/machine/target", 1, 1)
	p.Seen("a-second-device")
	if watching, known := p.SessionViewer("target", time.Minute); !watching || !known {
		t.Fatalf("fresh target audience during restate = %t %t, want confirmed viewer", watching, known)
	}
	now = now.Add(2 * time.Minute)
	if watching, known := p.SessionViewer("target", time.Minute); watching || known {
		t.Fatalf("expired target audience during restate = %t %t, want unknown", watching, known)
	}
}

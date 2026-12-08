package publish

import (
	"context"
	"errors"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
)

// A page that comes back to a Session list after a long time.
//
// The relay forgets every row when the account's object is evicted, and this
// machine re-sends an unchanged row only on its heartbeat. `Seen` re-states
// everything for a device this socket has never heard from — but a phone that
// was heard from hours ago is not new to a socket that stayed up, so it got
// whichever rows had changed and an incomplete list until each heartbeat came
// round. The page already asks `sessions.snapshot` on every connection that
// did not take over a live socket; these tests are this machine answering it.

// The control: what a returning device got before this word existed. Nothing
// changed and the device was heard from before, so nothing is re-sent.
func TestADeviceHeardFromBeforeIsNotStatedToAgainBySeenAlone(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	out := &collector{}
	publisher := newPublisher(&fixedRouter{body: completeScan}, out)
	publisher.Now = func() time.Time { return at }
	publisher.firstPass(context.Background())
	publisher.Seen("viewer-01")
	at = at.Add(SnapshotInterval)
	publisher.Pass(context.Background())
	out.reset()

	// Hours later, on the same socket, the page is reloaded after an eviction.
	at = at.Add(time.Minute)
	publisher.Seen("viewer-01")
	publisher.Pass(context.Background())
	if names := out.channels(); len(names) != 0 {
		t.Fatalf("expected the old silence; the machine published %v", names)
	}
}

// The fix: the same returning page asks, and every row goes out before the
// answer that names them.
func TestASessionsSnapshotStatesEveryRowBeforeItAnswers(t *testing.T) {
	out := &collector{}
	router := &fixedRouter{body: scanBody(t, true, map[string]bool{"ps": true, "tmux": true, "iterm": true},
		scanRow{id: "%19", tty: "ttys001", backend: "tmux"},
		scanRow{id: "GUID-A", tty: "ttys002", backend: "iterm"})}
	publisher := newPublisher(router, out)
	publisher.Every = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { _ = publisher.Run(ctx); close(done) }()
	waitFor(t, "the first pass", func() bool { return len(legacyChannels(out.channels())) >= 4 })
	// Idle passes publish nothing; wait for one to be sure the first pass is
	// over before the reset.
	time.Sleep(3 * publisher.Every)
	out.reset()

	stated, refusal := publisher.Snapshot(ctx)
	if refusal != nil {
		t.Fatalf("refused: %+v", *refusal)
	}
	if strings.Join(stated.IDs, ",") != "%19,GUID-A" || !stated.Complete {
		t.Fatalf("answered %+v", stated)
	}
	channels := legacyChannels(out.channels())
	want := []string{"orch/mac-01", "s/mac-01/%2519", "s/mac-01/GUID-A", "s/mac-01/" + InventorySessionID}
	if strings.Join(channels, " ") != strings.Join(want, " ") {
		t.Fatalf("before the answer the machine published %v; want %v", channels, want)
	}

	cancel()
	<-done
}

// However many pages ask, one machine states its rows once per window, and a
// burst waiting for that pass is bounded. The one past the bound is told to
// come back, at once, rather than queued.
func TestSessionsSnapshotWaitersAreBoundedAndTheLineGoingDownAnswersThem(t *testing.T) {
	publisher := newPublisher(&fixedRouter{body: completeScan}, &collector{})

	if _, refusal := publisher.Snapshot(context.Background()); refusal == nil || refusal.Code != "cloud_starting" {
		t.Fatalf("a publisher that is not running answered %+v", refusal)
	}

	publisher.open()
	waiting := make(chan *cloudops.Refusal, SessionSnapshotWaitersLimit)
	for i := 0; i < SessionSnapshotWaitersLimit; i++ {
		go func() {
			_, refusal := publisher.Snapshot(context.Background())
			waiting <- refusal
		}()
	}
	waitFor(t, "every waiter", func() bool {
		publisher.mu.Lock()
		defer publisher.mu.Unlock()
		return len(publisher.sched.asks) == SessionSnapshotWaitersLimit
	})

	_, refusal := publisher.Snapshot(context.Background())
	if refusal == nil || refusal.Code != "cloud_read_busy" || refusal.Status != 429 {
		t.Fatalf("the waiter past the bound was answered %+v", refusal)
	}
	if refusal.Detail["retry_after"] != 5 || refusal.Detail["limit"] != SessionSnapshotWaitersLimit {
		t.Fatalf("the busy answer's detail is %v", refusal.Detail)
	}

	// The line goes down before the pass: every waiter is told, none hangs.
	publisher.close()
	for i := 0; i < SessionSnapshotWaitersLimit; i++ {
		select {
		case refusal := <-waiting:
			if refusal == nil || refusal.Code != "cloud_reconnecting" {
				t.Fatalf("a waiter was answered %+v when the line went down", refusal)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d of %d waiters were answered", i, SessionSnapshotWaitersLimit)
		}
	}
}

// Two pages asking inside one window share a pass: the second waits for the
// window rather than buying a second full re-statement at once.
func TestTwoAsksInsideOneWindowShareTheWire(t *testing.T) {
	out := &collector{}
	publisher := newPublisher(&fixedRouter{body: completeScan}, out)
	publisher.Every = 150 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = publisher.Run(ctx) }()
	waitFor(t, "the first pass", func() bool { return len(legacyChannels(out.channels())) >= 3 })
	time.Sleep(publisher.Every + 20*time.Millisecond)

	out.reset()
	if _, refusal := publisher.Snapshot(ctx); refusal != nil {
		t.Fatalf("refused: %+v", *refusal)
	}
	first := len(legacyChannels(out.channels()))
	started := time.Now()
	if _, refusal := publisher.Snapshot(ctx); refusal != nil {
		t.Fatalf("refused: %+v", *refusal)
	}
	if waited := time.Since(started); waited < publisher.Every/2 {
		t.Fatalf("the second ask was answered after %v, inside the %v window", waited, publisher.Every)
	}
	if next := len(legacyChannels(out.channels())); first != 3 || next != 6 {
		t.Fatalf("published %d then %d legacy envelopes; want 3 per re-statement", first, next)
	}
}

// A first recovery from another authenticated viewer need not wait for the
// prior viewer's window. A retry from the same viewer still does.
func TestFirstRecoveryFromAnotherViewerStartsInsideWindow(t *testing.T) {
	out := &collector{}
	publisher := newPublisher(&fixedRouter{body: completeScan}, out)
	publisher.Every = time.Hour
	at := time.Unix(1_700_000_000, 0)
	publisher.Now = func() time.Time { return at }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { _ = publisher.Run(ctx); close(done) }()
	waitFor(t, "first pass", func() bool { return len(legacyChannels(out.channels())) == 3 })
	out.reset()
	answer := make(chan *cloudops.Refusal, 1)
	go func() { _, refusal := publisher.SnapshotFrom(ctx, "viewer-02", true); answer <- refusal }()
	select {
	case refusal := <-answer:
		if refusal != nil {
			t.Fatalf("first recovery refused: %+v", refusal)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("first recovery waited for the restatement window")
	}
	if got := len(legacyChannels(out.channels())); got != 3 {
		t.Fatalf("stated %d envelopes, want 3", got)
	}
	cancel()
	<-done
}

func TestRepeatedRecoveryCannotBuyAnotherImmediatePass(t *testing.T) {
	out := &collector{}
	publisher := newPublisher(&fixedRouter{body: completeScan}, out)
	publisher.Every = time.Hour
	at := time.Unix(1_700_000_000, 0)
	publisher.Now = func() time.Time { return at }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { _ = publisher.Run(ctx); close(done) }()
	waitFor(t, "first pass", func() bool { return len(legacyChannels(out.channels())) == 3 })
	if _, refusal := publisher.SnapshotFrom(ctx, "viewer-01", true); refusal != nil {
		t.Fatalf("first recovery refused: %+v", refusal)
	}
	out.reset()
	retryCtx, stopRetry := context.WithCancel(ctx)
	retryDone := make(chan *cloudops.Refusal, 1)
	go func() { _, refusal := publisher.SnapshotFrom(retryCtx, "viewer-01", true); retryDone <- refusal }()
	waitFor(t, "queued repeated ask", func() bool { return publisher.asked() })
	select {
	case refusal := <-retryDone:
		t.Fatalf("repeated ask ended early: %+v", refusal)
	default:
	}
	if got := len(out.channels()); got != 0 {
		t.Fatalf("repeated ask sent %d envelopes", got)
	}
	stopRetry()
	if refusal := <-retryDone; refusal == nil || refusal.Code != "cloud_reconnecting" {
		t.Fatalf("canceled ask answered %+v", refusal)
	}
	if publisher.asked() {
		t.Fatal("canceled ask still occupies a waiter slot")
	}
	cancel()
	<-done
}

func TestImmediateRecoveryReportsARowRejectedByTheRelay(t *testing.T) {
	out := &collector{}
	publisher := newPublisher(&fixedRouter{body: completeScan}, out)
	publisher.Every = time.Hour
	at := time.Unix(1_700_000_000, 0)
	publisher.Now = func() time.Time { return at }
	reject := make(chan struct{})
	publisher.Publish = func(ctx context.Context, outbound cloudport.SnapshotFrame) error {
		select {
		case <-reject:
			if outbound.Channel == "s/mac-01/%2519" {
				return errors.New("spool full")
			}
		default:
		}
		return out.publish(ctx, outbound)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { _ = publisher.Run(ctx); close(done) }()
	waitFor(t, "first pass", func() bool { return len(legacyChannels(out.channels())) == 3 })
	out.reset()
	close(reject)
	_, refusal := publisher.SnapshotFrom(ctx, "viewer-02", true)
	if refusal == nil || refusal.Code != "reading_busy" {
		t.Fatalf("rejected row answered %+v", refusal)
	}
	if channels := out.channels(); holds(channels, "s/mac-01/"+InventorySessionID) {
		t.Fatalf("rejected row was named by a marker: %v", channels)
	}
	cancel()
	<-done
}

// An id carried while its own source is unreadable is named by the marker, so
// a re-statement has to send its row too: a page that holds nothing would
// otherwise wait on a Session it was never given, for as long as iTerm2 stays
// unreadable.
func TestARestatementSendsTheHeldRowOfACarriedID(t *testing.T) {
	out := &collector{}
	router := &fixedRouter{body: scanBody(t, true, map[string]bool{"ps": true, "tmux": true, "iterm": true},
		scanRow{id: "GUID-A", tty: "ttys001", backend: "iterm"},
		scanRow{id: "GUID-B", tty: "ttys002", backend: "iterm"})}
	publisher := newPublisher(router, out)
	publisher.firstPass(context.Background())
	router.set(scanBody(t, false, map[string]bool{"ps": true, "tmux": true, "iterm": false},
		scanRow{id: "GUID-A", tty: "ttys001", backend: "iterm"}))
	publisher.Pass(context.Background())
	out.reset()

	publisher.restatePass(context.Background())
	if !holds(inventoryNames(t, out), "GUID-B") {
		t.Fatalf("the carried id left the inventory: %v", inventoryNames(t, out))
	}
	row := out.payload(t, "s/mac-01/GUID-B")
	session, _ := row["session"].(map[string]any)
	if session["id"] != "GUID-B" || session["tty"] != "ttys002" {
		t.Fatalf("the carried row went out as %v", row)
	}
	channels := out.channels()
	if channels[len(channels)-1] != "s/mac-01/"+InventorySessionID {
		t.Fatalf("the marker went out before a row it names: %v", channels)
	}

	// Once iTerm2 answers again and the Session is gone, its held row goes
	// with it and is never sent again.
	router.set(scanBody(t, true, map[string]bool{"ps": true, "tmux": true, "iterm": true},
		scanRow{id: "GUID-A", tty: "ttys001", backend: "iterm"}))
	publisher.Pass(context.Background())
	if _, held := publisher.index.held["GUID-B"]; held {
		t.Fatal("a Session its source proved gone is still held for re-sending")
	}
}

// The page asks only a machine whose inventory marker lists the word
// (`_machineHasFeature` in net/cloud-client.js). Before this, the marker said
// `board.items` alone and no page ever asked.
func TestTheInventoryMarkerTellsThePageItMayAskForTheRows(t *testing.T) {
	out := &collector{}
	publisher := newPublisher(&fixedRouter{body: completeScan}, out)
	publisher.firstPass(context.Background())
	marker := out.payload(t, "s/mac-01/"+InventorySessionID)
	words, _ := marker["features"].([]any)
	listed := false
	initialListed := false
	for _, word := range words {
		listed = listed || word == "sessions.snapshot"
		initialListed = initialListed || word == "sessions.snapshot.initial"
	}
	if !listed || !initialListed {
		t.Fatalf("the marker's features are %v; a page will not ask for the rows", words)
	}
	descriptor := out.payload(t, "orch/mac-01")
	commands, _ := descriptor["machine"].(map[string]any)["commands"].([]any)
	listed = false
	initialListed = false
	for _, word := range commands {
		listed = listed || word == "sessions.snapshot"
		initialListed = initialListed || word == "sessions.snapshot.initial"
	}
	if !listed || !initialListed {
		t.Fatal("the descriptor's commands leave the word out, and the page refuses to send a word not in them")
	}
}

// A row the relay refused is not answered as sent: the page would be named a
// Session that never arrives. The re-statement answers a retryable refusal,
// and the next pass tries the row again rather than waiting for its heartbeat.
func TestARowTheRelayRefusedIsNotAnsweredAsStated(t *testing.T) {
	out := &collector{}
	refuse := true
	publisher := newPublisher(&fixedRouter{body: completeScan}, out)
	publisher.Publish = func(ctx context.Context, o cloudport.SnapshotFrame) error {
		if refuse && o.Channel == "s/mac-01/%2519" {
			return errors.New("spool full")
		}
		return out.publish(ctx, o)
	}
	publisher.firstPass(context.Background())
	out.reset()

	publisher.mu.Lock()
	answer := make(chan snapshotResult, 1)
	publisher.sched.asks = []chan snapshotResult{answer}
	publisher.mu.Unlock()
	publisher.restatePass(context.Background())
	result := <-answer
	if result.refusal == nil || result.refusal.Code != "reading_busy" {
		t.Fatalf("a pass whose row was refused answered %+v", result)
	}

	refuse = false
	out.reset()
	publisher.Pass(context.Background())
	if !holds(out.channels(), "s/mac-01/%2519") {
		t.Fatalf("the refused row was not tried again on the next pass: %v", out.channels())
	}
}

// A refresh of an unchanged set states the pass id the viewer already holds.
// The id hashes the set (statusGeneration), so no new id is coming; the answer
// names it, which is what lets the page answer its refresh at once instead of
// waiting for a pass that never comes.
func TestARestatementOfAnUnchangedSetNamesThePassItsMarkerCarries(t *testing.T) {
	out := &collector{}
	router := &fixedRouter{body: scanBody(t, true, map[string]bool{"ps": true, "tmux": true, "iterm": true},
		scanRow{id: "%19", tty: "ttys001", backend: "tmux"})}
	publisher := newPublisher(router, out)
	publisher.Every = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { _ = publisher.Run(ctx); close(done) }()
	marker := "ss/mac-01/" + InventorySessionID
	waitFor(t, "the first status marker", func() bool {
		for _, name := range out.channels() {
			if name == marker {
				return true
			}
		}
		return false
	})
	held, _ := out.payload(t, marker)["snapshot_generation"].(string)
	time.Sleep(3 * publisher.Every)
	out.reset()

	stated, refusal := publisher.Snapshot(ctx)
	if refusal != nil {
		t.Fatalf("refused: %+v", *refusal)
	}
	restated, _ := out.payload(t, marker)["snapshot_generation"].(string)
	if held == "" || stated.Generation != held || restated != held {
		t.Fatalf("the viewer holds pass %q; the restated marker says %q and the answer names %q",
			held, restated, stated.Generation)
	}

	cancel()
	<-done
}

// restated runs one re-statement synchronously and answers what the page is told.
func restated(t *testing.T, publisher *Publisher) snapshotResult {
	t.Helper()
	publisher.mu.Lock()
	answer := make(chan snapshotResult, 1)
	publisher.sched.asks = []chan snapshotResult{answer}
	publisher.mu.Unlock()
	publisher.restatePass(context.Background())
	return <-answer
}

// The pass id a re-statement names is a promise that the viewer holds a marker
// with it. Each case is a pass that stated no ss/ marker, after a pass that did,
// so a stale id or a marker published behind a missing row shows up in the answer.
func TestARestatementNamesNoPassItsMarkerDidNotState(t *testing.T) {
	marker := "ss/mac-01/" + InventorySessionID
	row := "ss/mac-01/%2519"
	partial := scanBody(t, false, map[string]bool{"ps": true, "tmux": true, "iterm": false},
		scanRow{id: "%19", tty: "ttys001", backend: "tmux"})
	for _, tc := range []struct {
		name  string
		fail  string // the channel the relay refuses on the second pass
		body  string // the second pass's reading
		quiet bool   // the marker must not go out on the second pass
	}{
		// A marker behind a row that did not leave names a Session the viewer never gets.
		{name: "a status row was refused", fail: row, body: completeScan, quiet: true},
		{name: "the status marker was refused", fail: marker, body: completeScan},
		// A partial reading publishes a partial barrier for the retained set.
		{name: "the reading was partial", body: partial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := &collector{}
			router := &fixedRouter{body: completeScan}
			publisher := newPublisher(router, out)
			refuse := ""
			publisher.Publish = func(ctx context.Context, o cloudport.SnapshotFrame) error {
				if o.Channel == refuse {
					return errors.New("spool full")
				}
				return out.publish(ctx, o)
			}
			first := restated(t, publisher)
			if first.refusal != nil || first.stated.Generation == "" {
				t.Fatalf("the first pass answered %+v, %+v", first.stated, first.refusal)
			}
			out.reset()
			refuse = tc.fail
			router.set(tc.body)
			second := restated(t, publisher)
			if tc.name == "the reading was partial" {
				if second.refusal != nil || second.stated.Generation == "" || second.stated.Complete || out.payload(t, marker)["complete"] != false {
					t.Fatalf("partial status pass did not state its actual barrier: %+v, %+v", second.stated, second.refusal)
				}
				return
			}
			if second.refusal == nil && second.stated.Generation != "" {
				t.Fatalf("a pass that stated no marker named pass %q (the first pass named %q)",
					second.stated.Generation, first.stated.Generation)
			}
			if tc.quiet && holds(out.channels(), marker) {
				t.Fatalf("the marker went out on a pass that stated no whole set: %v", out.channels())
			}
		})
	}
}

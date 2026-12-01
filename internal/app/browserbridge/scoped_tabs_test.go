package browserbridge

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

var scopedChrome = HostInfo{Mode: "isolated", Version: "fixture", ScopedTabs: "1"}

func pollScoped(b *Bridge) []Command {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return b.Poll(ctx, scopedChrome)
}

func pollOneScoped(t *testing.T, b *Bridge, op string) Command {
	t.Helper()
	got := pollScoped(b)
	if len(got) != 1 || got[0].Op != op {
		t.Fatalf("poll = %+v; want one %s", got, op)
	}
	return got[0]
}

func startScopedOpen(t *testing.T, b *Bridge, ctx, lifetime context.Context) (<-chan error, Command) {
	t.Helper()
	if got := pollScoped(b); len(got) != 0 {
		t.Fatalf("unexpected commands at connect: %+v", got)
	}
	done := make(chan error, 1)
	go func() {
		_, err := b.doOwnedWithAdmission(ctx, "bot-run", "open", json.RawMessage(`{"url":"https://routine.example"}`), lifetime, func() {})
		done <- err
	}()
	waitQueued(t, b, 1)
	return done, pollOneScoped(t, b, scopedOpenOp)
}

func TestScopedOpenCleanupSurvivesDaemonRestart(t *testing.T) {
	for _, receipt := range []bool{false, true} {
		name := "open receipt lost"
		if receipt {
			name = "open receipt persisted"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			b, err := Open(dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			b.owner[11], b.current["bot-chat"] = "bot-chat", 11
			call, cancelCall := context.WithCancel(context.Background())
			defer cancelCall()
			life, end := context.WithCancel(context.Background())
			defer end()
			result, open := startScopedOpen(t, b, call, life)
			opened := Result{ID: open.ID, OK: true, Tab: 12}
			if receipt {
				if err = b.Deliver([]Result{opened}); err != nil {
					t.Fatal(err)
				}
				if err = <-result; err != nil {
					t.Fatal(err)
				}
			} else {
				cancelCall()
				if err = <-result; err != TimedOut {
					t.Fatalf("open lost after polling: %v", err)
				}
			}
			if got := pollScoped(b); len(got) != 0 {
				t.Fatalf("still-running execution was cleaned: %+v", got)
			}

			// Reopen disk state without ending the old lifetime, as on daemon death.
			b, err = Open(dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			b.now = func() time.Time { return now }
			close := pollOneScoped(t, b, scopedCloseOp)
			if close.ID != scopedClosePrefix+open.ID || close.Scope != open.ID || close.Tab != 0 {
				t.Fatalf("cleanup did not use the original open identity: %+v", close)
			}
			if !receipt {
				// The command was sent using only the persistent identity. A late
				// host open result can still be reconciled before the close result.
				if err = b.Deliver([]Result{opened}); err != nil {
					t.Fatal(err)
				}
			}
			// An unacknowledged cleanup is retried with the same identity.
			if got := pollScoped(b); len(got) != 0 {
				t.Fatalf("cleanup retried immediately: %+v", got)
			}
			now = now.Add(b.timeout)
			if retry := pollOneScoped(t, b, scopedCloseOp); retry.ID != close.ID {
				t.Fatalf("cleanup changed identity: %+v", retry)
			}
			closed := Result{ID: close.ID, OK: true, Tab: 12}
			if err = b.Deliver([]Result{closed, opened, closed}); err != nil {
				t.Fatal(err)
			}
			b, err = Open(dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			if b.OwnerOf(11) != "bot-chat" || b.OwnerOf(12) != "" || len(pollScoped(b)) != 0 {
				t.Fatalf("unexpected tabs after restarting with cleanup settled: %+v", b.Status().Tabs)
			}
		})
	}
}

func TestScopedCleanupWaitsForStopAndPersonControl(t *testing.T) {
	b := New(nil)
	life, end := context.WithCancel(context.Background())
	defer end()
	caller := context.Background()
	result, open := startScopedOpen(t, b, caller, life)
	if err := b.Deliver([]Result{{ID: open.ID, OK: true, Tab: 20}}); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := b.SetPersonControl(20, true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.doOwnedWithAdmission(caller, "bot-run", "read", nil, life, func() {}); err != PersonControlling {
		t.Fatalf("while taken over: %v", err)
	}
	if err := b.SetStopped(true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.doOwnedWithAdmission(caller, "bot-run", "read", nil, life, func() {}); err != Stopped {
		t.Fatalf("while stopped: %v", err)
	}
	end()
	if got := pollScoped(b); len(got) != 0 {
		t.Fatalf("cleanup ran while stopped: %+v", got)
	}
	if err := b.SetStopped(false); err != nil {
		t.Fatal(err)
	}
	if got := pollScoped(b); len(got) != 0 {
		t.Fatalf("cleanup closed a tab under person control: %+v", got)
	}
	if err := b.SetPersonControl(20, false); err != nil {
		t.Fatal(err)
	}
	close := pollOneScoped(t, b, scopedCloseOp)
	if err := b.Deliver([]Result{{ID: close.ID, OK: true, Tab: 20}}); err != nil {
		t.Fatal(err)
	}
	if b.OwnerOf(20) != "" {
		t.Fatal("cleanup after handback kept the tab")
	}
}

func TestScopedOpenRequiresCompatibleWorker(t *testing.T) {
	b := New(nil)
	oldWorker := HostInfo{Version: "0.5.0", Folder: "stable"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b.Poll(ctx, oldWorker)
	life, end := context.WithCancel(context.Background())
	defer end()
	_, err := b.doOwnedWithAdmission(context.Background(), "bot-run", "open", json.RawMessage(`{"url":"https://routine.example"}`), life, func() {})
	if err != ExtensionReloadRequired || b.Status().Pending != 0 {
		t.Fatalf("old worker admitted open: %v, pending %d", err, b.Status().Pending)
	}
	done := make(chan error, 1)
	go func() {
		_, err := b.DoOwnedWithAdmission(context.Background(), "bot-chat", "open", json.RawMessage(`{"url":"https://interactive.example"}`), func() {})
		done <- err
	}()
	waitQueued(t, b, 1)
	got := b.Poll(ctx, oldWorker)
	if len(got) != 1 || got[0].Op != "open" {
		t.Fatalf("old worker did not receive interactive open: %+v", got)
	}
	if err := b.Deliver([]Result{{ID: got[0].ID, OK: true, Tab: 17}}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("interactive open: %v", err)
	}
}

func TestExplicitScopedCloseFreesCapacity(t *testing.T) {
	b := New(nil)
	life, end := context.WithCancel(context.Background())
	defer end()
	ctx := context.Background()
	reply, open := startScopedOpen(t, b, ctx, life)
	if err := b.Deliver([]Result{{ID: open.ID, OK: true, Tab: 20}}); err != nil {
		t.Fatal(err)
	}
	if err := <-reply; err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := b.doOwnedWithAdmission(ctx, "bot-run", "close", nil, life, func() {})
		done <- err
	}()
	waitQueued(t, b, 1)
	close := pollOneScoped(t, b, scopedCloseOp)
	if close.Scope != open.ID || close.Tab != 20 {
		t.Fatalf("manual close did not target the scoped open: %+v", close)
	}
	if err := b.Deliver([]Result{{ID: close.ID, OK: true, Tab: 20}}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b.OwnerOf(20) != "" || len(b.scopedTabs) != 0 {
		t.Fatalf("manual close left a tab or reserved capacity: %+v", b.scopedTabs)
	}
	end()
	if got := pollScoped(b); len(got) != 0 {
		t.Fatalf("manual close was repeated when the run ended: %+v", got)
	}
}

func TestEndingScopeWithholdsCommandsBeforeTheirCallerIsCancelled(t *testing.T) {
	b := New(nil)
	life, end := context.WithCancel(context.Background())
	defer end()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reply, open := startScopedOpen(t, b, ctx, life)
	if err := b.Deliver([]Result{{ID: open.ID, OK: true, Tab: 20}}); err != nil {
		t.Fatal(err)
	}
	if err := <-reply; err != nil {
		t.Fatal(err)
	}
	b.timeout = 100 * time.Millisecond
	done := make(chan error, 1)
	go func() {
		_, err := b.doOwnedWithAdmission(ctx, "bot-run", "close", nil, life, func() {})
		done <- err
	}()
	waitQueued(t, b, 1)
	end()
	close := pollOneScoped(t, b, scopedCloseOp)
	if close.ID != scopedClosePrefix+open.ID {
		t.Fatalf("a queued command reached Chrome after the scope ended: %+v", close)
	}
	cancel()
	if err := <-done; err != Cancelled {
		t.Fatalf("withheld close = %v", err)
	}
	if err := b.SetPersonControl(20, true); err != Closing {
		t.Fatalf("withheld close removed automatic cleanup's reservation: %v", err)
	}
}

func TestScopedCleanupIsAdmittedWithAFullCommandQueue(t *testing.T) {
	b := New(nil)
	life, end := context.WithCancel(context.Background())
	defer end()
	reply, open := startScopedOpen(t, b, context.Background(), life)
	if err := b.Deliver([]Result{{ID: open.ID, OK: true, Tab: 20}}); err != nil {
		t.Fatal(err)
	}
	if err := <-reply; err != nil {
		t.Fatal(err)
	}

	for range MaxPendingCommands {
		b.queue = append(b.queue, Command{ID: newID(), Op: "read"})
	}
	last := b.queue[len(b.queue)-1].ID
	end()
	batch := pollScoped(b)
	if len(batch) != MaxPendingCommands || batch[0].Scope != open.ID || batch[0].Op != scopedCloseOp {
		t.Fatalf("cleanup was crowded out by the full command queue: %+v", batch)
	}
	left := pollScoped(b)
	if len(left) != 1 || left[0].ID != last {
		t.Fatalf("cleanup displaced rather than delayed the remaining command: %+v", left)
	}
}

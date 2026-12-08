package mcp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type fakeDeadlineReader struct {
	mu       sync.Mutex
	r        io.Reader
	deadline time.Time
}

func (f *fakeDeadlineReader) Read(p []byte) (int, error) {
	return f.r.Read(p)
}

func (f *fakeDeadlineReader) SetReadDeadline(t time.Time) error {
	f.mu.Lock()
	f.deadline = t
	f.mu.Unlock()
	return nil
}

type fakeConnectorProcess struct {
	stdout     io.Reader
	writeFn    func(context.Context, []byte) error
	closeFn    func(context.Context) error
	closeCalls atomic.Int32
}

func (f *fakeConnectorProcess) Stdout() io.Reader {
	if f.stdout != nil {
		return f.stdout
	}
	return &fakeDeadlineReader{r: bytes.NewReader(nil)}
}

func (f *fakeConnectorProcess) Write(ctx context.Context, line []byte) error {
	if f.writeFn != nil {
		return f.writeFn(ctx, line)
	}
	return nil
}

func (f *fakeConnectorProcess) Close(ctx context.Context) error {
	f.closeCalls.Add(1)
	if f.closeFn != nil {
		return f.closeFn(ctx)
	}
	return nil
}

func reserveTempDir(t *testing.T) func(string, pa.Fence) (string, error) {
	t.Helper()
	var n atomic.Int32
	root := t.TempDir()
	return func(_ string, _ pa.Fence) (string, error) {
		dir := filepath.Join(root, "owner-"+time.Now().Format("150405.000000")+"-"+string(rune('a'+n.Add(1))))
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
		return dir, nil
	}
}

func TestOpenPartialStartupReleasesAndQuarantinesEarlierConnectors(t *testing.T) {
	ref0 := pa.ExtensionRef{ID: "connector:c0", Fingerprint: strings.Repeat("a", 64)}
	ref1 := pa.ExtensionRef{ID: "connector:c1", Fingerprint: strings.Repeat("b", 64)}
	ref2 := pa.ExtensionRef{ID: "connector:c2", Fingerprint: strings.Repeat("c", 64)}
	tools := extensionTestTools{check: func() error { return nil }}

	t.Run("connector_i_fails_cleanly_releases_all", func(t *testing.T) {
		proc0 := &fakeConnectorProcess{}
		var rel0, rel1, rel2, quar0, quar1 atomic.Int32

		host := testHost(testLimits())
		host.ReserveExtension = reserveTempDir(t)
		host.StartConnector = func(_ context.Context, exe string, _, _ []string, _ string) (ConnectorProcess, error) {
			if exe == "/bin/c0" {
				return proc0, nil
			}
			return nil, refusal(pa.Offline, "c1_start_failed")
		}

		owned, err := Open(context.Background(), app.OpenRequest{
			Directory: t.TempDir(),
			Binding:   pa.ExecutionBinding{Fence: testFence()},
			Tools:     tools,
			Extensions: app.NativeExtensions{
				State: t.TempDir(),
				Connectors: []app.NativeConnector{
					{Ref: ref0, Name: "c0", Executable: "/bin/c0",
						ReleaseCredential: func(context.Context) error { rel0.Add(1); return nil },
						Quarantine:        func(context.Context) error { quar0.Add(1); return nil }},
					{Ref: ref1, Name: "c1", Executable: "/bin/c1",
						ReleaseCredential: func(context.Context) error { rel1.Add(1); return nil },
						Quarantine:        func(context.Context) error { quar1.Add(1); return nil }},
					{Ref: ref2, Name: "c2", URL: "http://127.0.0.1:9999",
						ReleaseCredential: func(context.Context) error { rel2.Add(1); return nil }},
				},
			},
		}, host)
		if err == nil || pa.Code(err) != pa.Offline {
			t.Fatalf("expected Offline startup error, got %v", err)
		}
		if owned.Revoke != nil {
			t.Fatalf("expected nil Revoke when partial cleanup succeeded cleanly")
		}
		if proc0.closeCalls.Load() != 1 {
			t.Fatalf("expected connector 0 stdio closed once, got %d", proc0.closeCalls.Load())
		}
		if rel0.Load() != 1 || rel1.Load() != 1 || rel2.Load() != 1 {
			t.Fatalf("expected all connector credentials released once, got rel=(%d,%d,%d)", rel0.Load(), rel1.Load(), rel2.Load())
		}
		if quar0.Load() != 0 || quar1.Load() != 0 {
			t.Fatalf("unexpected quarantines on clean failure: quar=(%d,%d)", quar0.Load(), quar1.Load())
		}
	})

	t.Run("connector_i_uncertain_quarantines_i_and_releases_others", func(t *testing.T) {
		proc0 := &fakeConnectorProcess{}
		var rel0, rel1, rel2, quar0, quar1 atomic.Int32

		host := testHost(testLimits())
		host.ReserveExtension = reserveTempDir(t)
		host.StartConnector = func(_ context.Context, exe string, _, _ []string, _ string) (ConnectorProcess, error) {
			if exe == "/bin/c0" {
				return proc0, nil
			}
			return nil, refusal(pa.ExecutionEffectUnknown, "c1_uncertain_start")
		}

		owned, err := Open(context.Background(), app.OpenRequest{
			Directory: t.TempDir(),
			Binding:   pa.ExecutionBinding{Fence: testFence()},
			Tools:     tools,
			Extensions: app.NativeExtensions{
				State: t.TempDir(),
				Connectors: []app.NativeConnector{
					{Ref: ref0, Name: "c0", Executable: "/bin/c0",
						ReleaseCredential: func(context.Context) error { rel0.Add(1); return nil },
						Quarantine:        func(context.Context) error { quar0.Add(1); return nil }},
					{Ref: ref1, Name: "c1", Executable: "/bin/c1",
						ReleaseCredential: func(context.Context) error { rel1.Add(1); return nil },
						Quarantine:        func(context.Context) error { quar1.Add(1); return nil }},
					{Ref: ref2, Name: "c2", URL: "http://127.0.0.1:9999",
						ReleaseCredential: func(context.Context) error { rel2.Add(1); return nil }},
				},
			},
		}, host)
		if err == nil || pa.Code(err) != pa.ExecutionEffectUnknown {
			t.Fatalf("expected ExecutionEffectUnknown startup error, got %v", err)
		}
		if owned.Revoke != nil {
			t.Fatalf("expected nil Revoke when cleanup/quarantine succeeded")
		}
		if proc0.closeCalls.Load() != 1 || rel0.Load() != 1 || quar0.Load() != 0 {
			t.Fatalf("connector 0 cleanup mismatch: close=%d rel=%d quar=%d", proc0.closeCalls.Load(), rel0.Load(), quar0.Load())
		}
		if rel1.Load() != 0 || quar1.Load() != 1 {
			t.Fatalf("connector 1 should be quarantined, not released: rel=%d quar=%d", rel1.Load(), quar1.Load())
		}
		if rel2.Load() != 1 {
			t.Fatalf("connector 2 credential not released: %d", rel2.Load())
		}
	})

	t.Run("failure_before_start_connector_releases_credentials", func(t *testing.T) {
		var rel0 atomic.Int32
		host := testHost(testLimits())
		owned, err := Open(context.Background(), app.OpenRequest{
			Binding: pa.ExecutionBinding{Fence: testFence()},
			Tools:   nil, // fails before net.Listen / StartConnector
			Extensions: app.NativeExtensions{
				Connectors: []app.NativeConnector{
					{Ref: ref0, Name: "c0", URL: "http://127.0.0.1:9999",
						ReleaseCredential: func(context.Context) error { rel0.Add(1); return nil }},
				},
			},
		}, host)
		if pa.Code(err) != pa.Revoked {
			t.Fatalf("expected Revoked for nil tools, got %v", err)
		}
		if owned.Revoke != nil {
			t.Fatalf("expected nil Revoke after clean early release")
		}
		if rel0.Load() != 1 {
			t.Fatalf("expected pre-allocated credential released on early Open failure, got %d", rel0.Load())
		}
	})

	t.Run("partial_startup_transient_cleanup_failure_is_retryable", func(t *testing.T) {
		var failFirstClose atomic.Bool
		failFirstClose.Store(true)
		proc0 := &fakeConnectorProcess{
			closeFn: func(context.Context) error {
				if failFirstClose.Swap(false) {
					return refusal(pa.ExecutionEffectUnknown, "transient_census")
				}
				return nil
			},
		}
		var rel0, rel1, quar0 atomic.Int32

		host := testHost(testLimits())
		host.ReserveExtension = reserveTempDir(t)
		host.StartConnector = func(_ context.Context, exe string, _, _ []string, _ string) (ConnectorProcess, error) {
			if exe == "/bin/c0" {
				return proc0, nil
			}
			return nil, refusal(pa.Offline, "c1_start_failed")
		}

		owned, err := Open(context.Background(), app.OpenRequest{
			Directory: t.TempDir(),
			Binding:   pa.ExecutionBinding{Fence: testFence()},
			Tools:     tools,
			Extensions: app.NativeExtensions{
				State: t.TempDir(),
				Connectors: []app.NativeConnector{
					{Ref: ref0, Name: "c0", Executable: "/bin/c0",
						ReleaseCredential: func(context.Context) error { rel0.Add(1); return nil },
						Quarantine:        func(context.Context) error { quar0.Add(1); return nil }},
					{Ref: ref1, Name: "c1", Executable: "/bin/c1",
						ReleaseCredential: func(context.Context) error { rel1.Add(1); return nil }},
				},
			},
		}, host)
		if err == nil || owned.Revoke == nil {
			t.Fatalf("expected error + retryable Revoke, got err=%v revoke=%v", err, owned.Revoke != nil)
		}
		if rel0.Load() != 0 || quar0.Load() != 1 || rel1.Load() != 1 {
			t.Fatalf("after first attempt: rel0=%d quar0=%d rel1=%d", rel0.Load(), quar0.Load(), rel1.Load())
		}
		if err := owned.Revoke(context.Background()); err != nil {
			t.Fatalf("retry Revoke failed: %v", err)
		}
		if proc0.closeCalls.Load() != 2 || rel0.Load() != 1 || rel1.Load() != 1 {
			t.Fatalf("after retry: close0=%d rel0=%d rel1=%d", proc0.closeCalls.Load(), rel0.Load(), rel1.Load())
		}
		// Third Revoke is a fast no-op even under a cancelled context.
		cancelled, cancel := context.WithCancel(context.Background())
		cancel()
		if err := owned.Revoke(cancelled); err != nil {
			t.Fatalf("no-op Revoke after completion failed: %v", err)
		}
		if proc0.closeCalls.Load() != 2 || rel0.Load() != 1 || rel1.Load() != 1 {
			t.Fatalf("completed Revoke should not re-run cleanup: close0=%d rel0=%d rel1=%d", proc0.closeCalls.Load(), rel0.Load(), rel1.Load())
		}
	})
}

func TestOwnedMCPRevokeRetriesTransientConnectorCleanupWithoutReplayingHTTP(t *testing.T) {
	var failFirstClose atomic.Bool
	failFirstClose.Store(true)
	proc0 := &fakeConnectorProcess{
		closeFn: func(context.Context) error {
			if failFirstClose.Swap(false) {
				return refusal(pa.ExecutionEffectUnknown, "transient_census")
			}
			return nil
		},
	}
	proc1 := &fakeConnectorProcess{}
	var rel0, rel1, quar0, httpCalls atomic.Int32

	tools := extensionTestTools{
		mcpTestTools: mcpTestTools{
			message: func(context.Context, string, string) error {
				httpCalls.Add(1)
				return nil
			},
		},
		check: func() error { return nil },
	}
	host := testHost(testLimits())
	host.ReserveExtension = reserveTempDir(t)
	host.StartConnector = func(_ context.Context, exe string, _, _ []string, _ string) (ConnectorProcess, error) {
		if exe == "/bin/c0" {
			return proc0, nil
		}
		return proc1, nil
	}

	lease, err := Open(context.Background(), app.OpenRequest{
		Directory: t.TempDir(),
		Binding:   pa.ExecutionBinding{Fence: testFence()},
		Tools:     tools,
		Extensions: app.NativeExtensions{
			State: t.TempDir(),
			Connectors: []app.NativeConnector{
				{Ref: pa.ExtensionRef{ID: "connector:c0", Fingerprint: strings.Repeat("a", 64)}, Name: "c0", Executable: "/bin/c0",
					ReleaseCredential: func(context.Context) error { rel0.Add(1); return nil },
					Quarantine:        func(context.Context) error { quar0.Add(1); return nil }},
				{Ref: pa.ExtensionRef{ID: "connector:c1", Fingerprint: strings.Repeat("b", 64)}, Name: "c1", Executable: "/bin/c1",
					ReleaseCredential: func(context.Context) error { rel1.Add(1); return nil }},
			},
		},
	}, host)
	if err != nil {
		t.Fatal(err)
	}
	f := &mcpFixture{limits: host.Limits, slots: host.Slots, lease: lease, http: &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}}
	defer f.http.CloseIdleConnections()

	f.initialize(t)
	code, body := f.post(t, mcpCall("send_message", map[string]any{"idempotency_key": "k1", "text": "hello"}), nil)
	if code != 200 || !bytes.Contains(body, []byte(`"isError":false`)) || httpCalls.Load() != 1 {
		t.Fatalf("initial send_message failed: %d %s calls=%d", code, body, httpCalls.Load())
	}

	// First Revoke seals HTTP permanently, cleans connector 1, and fails transiently on connector 0.
	if err := lease.Revoke(context.Background()); pa.Code(err) != pa.ExecutionEffectUnknown {
		t.Fatalf("expected transient ExecutionEffectUnknown on first Revoke, got %v", err)
	}
	if proc0.closeCalls.Load() != 1 || rel0.Load() != 0 || quar0.Load() != 1 {
		t.Fatalf("connector 0 after first Revoke: close=%d rel=%d quar=%d", proc0.closeCalls.Load(), rel0.Load(), quar0.Load())
	}
	if proc1.closeCalls.Load() != 1 || rel1.Load() != 1 {
		t.Fatalf("connector 1 should already be cleaned on first Revoke: close=%d rel=%d", proc1.closeCalls.Load(), rel1.Load())
	}

	// Sealed HTTP listener must never accept or replay another request.
	req, _ := http.NewRequest(http.MethodPost, lease.URL, strings.NewReader(mcpCall("send_message", map[string]any{"idempotency_key": "k2", "text": "replay"})))
	req.Header.Set("Authorization", "Bearer "+lease.BearerToken)
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("MCP-Protocol-Version", "2025-06-18")
	if resp, reqErr := f.http.Do(req); reqErr == nil {
		resp.Body.Close()
		t.Fatalf("HTTP server accepted request after Revoke: status=%d", resp.StatusCode)
	}
	if httpCalls.Load() != 1 {
		t.Fatalf("expected zero replayed HTTP calls, got %d", httpCalls.Load())
	}

	// Second Revoke retries ONLY connector 0 and succeeds.
	if err := lease.Revoke(context.Background()); err != nil {
		t.Fatalf("second Revoke should succeed after transient failure clears, got %v", err)
	}
	if proc0.closeCalls.Load() != 2 || rel0.Load() != 1 {
		t.Fatalf("connector 0 after second Revoke: close=%d rel=%d", proc0.closeCalls.Load(), rel0.Load())
	}
	if proc1.closeCalls.Load() != 1 || rel1.Load() != 1 {
		t.Fatalf("already-cleaned connector 1 must not be retried: close=%d rel=%d", proc1.closeCalls.Load(), rel1.Load())
	}

	// Subsequent Revoke is a fast no-op even with a cancelled context.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := lease.Revoke(cancelled); err != nil {
		t.Fatalf("no-op Revoke failed under cancelled ctx: %v", err)
	}
	if proc0.closeCalls.Load() != 2 || rel0.Load() != 1 {
		t.Fatalf("no-op Revoke re-invoked cleanup: close=%d rel=%d", proc0.closeCalls.Load(), rel0.Load())
	}
}

func TestOwnedMCPRevokeAllocatesFreshCleanupTimeoutAfterSlowHTTPDrain(t *testing.T) {
	started := make(chan struct{})
	limits := testLimits()
	limits.CleanupTimeout = 80 * time.Millisecond

	var closeCtxErr, releaseCtxErr error
	var closeRemaining, releaseRemaining time.Duration
	proc := &fakeConnectorProcess{
		closeFn: func(ctx context.Context) error {
			closeCtxErr = ctx.Err()
			if d, ok := ctx.Deadline(); ok {
				closeRemaining = time.Until(d)
			}
			return ctx.Err()
		},
	}

	tools := extensionTestTools{
		mcpTestTools: mcpTestTools{
			message: func(ctx context.Context, _, _ string) error {
				close(started)
				<-ctx.Done()
				// Exceed CleanupTimeout while draining an in-flight HTTP call.
				time.Sleep(150 * time.Millisecond)
				return ctx.Err()
			},
		},
		check: func() error { return nil },
	}
	host := testHost(limits)
	host.ReserveExtension = reserveTempDir(t)
	host.StartConnector = func(context.Context, string, []string, []string, string) (ConnectorProcess, error) {
		return proc, nil
	}

	lease, err := Open(context.Background(), app.OpenRequest{
		Directory: t.TempDir(),
		Binding:   pa.ExecutionBinding{Fence: testFence()},
		Tools:     tools,
		Extensions: app.NativeExtensions{
			State: t.TempDir(),
			Connectors: []app.NativeConnector{
				{
					Ref:        pa.ExtensionRef{ID: "connector:slow", Fingerprint: strings.Repeat("d", 64)},
					Name:       "slow",
					Executable: "/bin/slow",
					ReleaseCredential: func(ctx context.Context) error {
						releaseCtxErr = ctx.Err()
						if d, ok := ctx.Deadline(); ok {
							releaseRemaining = time.Until(d)
						}
						return ctx.Err()
					},
				},
			},
		},
	}, host)
	if err != nil {
		t.Fatal(err)
	}
	f := &mcpFixture{limits: host.Limits, slots: host.Slots, lease: lease, http: &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}}
	defer f.http.CloseIdleConnections()

	f.initialize(t)
	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		req, _ := http.NewRequest(http.MethodPost, lease.URL, strings.NewReader(mcpCall("send_message", map[string]any{"idempotency_key": "slow-drain", "text": "hold"})))
		req.Header.Set("Authorization", "Bearer "+lease.BearerToken)
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("MCP-Protocol-Version", "2025-06-18")
		if r, e := f.http.Do(req); e == nil {
			r.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("slow HTTP tool call did not start")
	}

	revokeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := lease.Revoke(revokeCtx); err != nil {
		t.Fatalf("Revoke failed after slow drain (cleanup budget should be fresh): %v", err)
	}
	<-reqDone
	if closeCtxErr != nil || releaseCtxErr != nil {
		t.Fatalf("cleanup context was already expired after drain: closeErr=%v releaseErr=%v", closeCtxErr, releaseCtxErr)
	}
	if closeRemaining <= 0 || releaseRemaining <= 0 {
		t.Fatalf("expected positive fresh CleanupTimeout deadline, got close=%v release=%v", closeRemaining, releaseRemaining)
	}
}

func TestConnectorStdioQueuedExchangeRechecksAuthority(t *testing.T) {
	var revoked atomic.Bool
	var writes atomic.Int32
	proc := &fakeConnectorProcess{
		writeFn: func(context.Context, []byte) error {
			writes.Add(1)
			return errors.New("should not be written")
		},
	}
	c := &ConnectorStdio{
		p:      proc,
		gate:   make(chan struct{}, 1),
		limits: testLimits(),
		check: func(context.Context) error {
			if revoked.Load() {
				return refusal(pa.Revoked, "queued_in_pkg")
			}
			return nil
		},
	}
	// Hold the gate directly inside package mcp so no exported Gate() is needed.
	c.gate <- struct{}{}
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		_, err := c.Exchange(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`))
		done <- err
	}()
	<-started
	revoked.Store(true)
	<-c.gate
	if err := <-done; pa.Code(err) != pa.Revoked {
		t.Fatalf("expected Revoked after gate release, got %v", err)
	}
	if writes.Load() != 0 {
		t.Fatalf("revoked queued exchange wrote %d times", writes.Load())
	}
}

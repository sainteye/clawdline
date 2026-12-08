package projectassistantacp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/acprpc"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func newPipeClientForReliabilityTest(t *testing.T, agent pa.Agent, limits Limits) (*Client, *os.File, *os.File, func()) {
	t.Helper()
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		inRead.Close()
		inWrite.Close()
		t.Fatal(err)
	}
	errRead, errWrite, err := os.Pipe()
	if err != nil {
		inRead.Close()
		inWrite.Close()
		outRead.Close()
		outWrite.Close()
		t.Fatal(err)
	}
	errWrite.Close()

	done := make(chan struct{})
	surveyDone := make(chan struct{})
	close(surveyDone)
	p := &Process{
		stdin:        inWrite,
		stdout:       outRead,
		stderrReader: errRead,
		limits:       limits,
		write:        make(chan struct{}, 1),
		done:         done,
		stopSurvey:   func() {},
		surveyDone:   surveyDone,
		owned:        map[int]string{},
	}
	client, err := newClient(p, limits, testFence(), func(context.Context, app.ProtocolEvent) error { return nil }, nil, agent)
	if err != nil {
		inRead.Close()
		inWrite.Close()
		outRead.Close()
		outWrite.Close()
		errRead.Close()
		t.Fatal(err)
	}
	client.mu.Lock()
	client.session.id = "sess-rel-1"
	client.mu.Unlock()
	cleanup := func() {
		_ = inWrite.Close()
		_ = inRead.Close()
		_ = outWrite.Close()
		_ = outRead.Close()
		_ = errRead.Close()
		select {
		case <-done:
		default:
			close(done)
		}
		client.fail(errors.New("test cleanup"))
		<-client.life.workerDone
	}
	return client, inRead, outWrite, cleanup
}

func TestSendValidationAndBeforeWriteRollbackAllowSubsequentSend(t *testing.T) {
	limits := testLimits()
	client, inRead, outWrite, cleanup := newPipeClientForReliabilityTest(t, pa.Codex, limits)
	defer cleanup()

	fence := testFence()
	// Drain stdin in background and capture lines.
	lines := make(chan string, 4)
	go func() {
		buf := make([]byte, 4096)
		var acc bytes.Buffer
		for {
			n, err := inRead.Read(buf)
			if n > 0 {
				acc.Write(buf[:n])
				for {
					s := acc.String()
					idx := strings.IndexByte(s, '\n')
					if idx < 0 {
						break
					}
					lines <- s[:idx]
					acc.Reset()
					acc.WriteString(s[idx+1:])
				}
			}
			if err != nil {
				return
			}
		}
	}()

	// 1. Invalid quote must fail before claiming c.turn.id.
	_, err := client.Send(context.Background(), app.PromptRequest{
		Turn:  pa.Turn{ID: "turn-invalid-quote", Fence: fence, Origin: pa.UserOrigin},
		Text:  "hello",
		Quote: &app.PromptQuote{MessageID: "", Text: "referenced"},
	})
	if pa.Code(err) != pa.Invalid {
		t.Fatalf("expected Invalid for empty quote id, got %v", err)
	}
	client.mu.Lock()
	gotTurnID, gotPromptID := client.turn.id, client.turn.promptID
	client.mu.Unlock()
	if gotTurnID != "" || gotPromptID != "" {
		t.Fatalf("invalid quote left turn state dirty: turnID=%q promptID=%q", gotTurnID, gotPromptID)
	}

	// 2. Cancelled context (BeforeWriteError) in Send must roll back c.turn.id and c.turn.promptID.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = client.Send(cancelled, app.PromptRequest{
		Turn: pa.Turn{ID: "turn-cancelled", Fence: fence, Origin: pa.UserOrigin},
		Text: "hello",
	})
	if !acprpc.IsBeforeWrite(err) {
		t.Fatalf("expected BeforeWriteError for cancelled Send, got %v", err)
	}
	client.mu.Lock()
	gotTurnID, gotPromptID = client.turn.id, client.turn.promptID
	client.mu.Unlock()
	if gotTurnID != "" || gotPromptID != "" {
		t.Fatalf("before-write Send failure left turn state dirty: turnID=%q promptID=%q", gotTurnID, gotPromptID)
	}

	// 3. Cancelled context (BeforeWriteError) in sendCompact must also roll back c.turn.id and c.turn.promptID.
	_, err = client.Send(cancelled, app.PromptRequest{
		Turn:    pa.Turn{ID: "turn-compact-cancelled", Fence: fence, Origin: pa.CompactOrigin},
		Compact: true,
	})
	if !acprpc.IsBeforeWrite(err) {
		t.Fatalf("expected BeforeWriteError for cancelled Compact, got %v", err)
	}
	client.mu.Lock()
	gotTurnID, gotPromptID = client.turn.id, client.turn.promptID
	client.mu.Unlock()
	if gotTurnID != "" || gotPromptID != "" {
		t.Fatalf("before-write sendCompact failure left turn state dirty: turnID=%q promptID=%q", gotTurnID, gotPromptID)
	}

	// 4. Subsequent valid Send must succeed (not stuck in CapacityFull("active_prompt")).
	pending, err := client.Send(context.Background(), app.PromptRequest{
		Turn: pa.Turn{ID: "turn-valid", Fence: fence, Origin: pa.UserOrigin},
		Text: "actually send",
	})
	if err != nil {
		t.Fatalf("subsequent Send after rollbacks failed: %v", err)
	}
	select {
	case line := <-lines:
		var f frame
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			t.Fatalf("unmarshal written frame: %v", err)
		}
		reply := frame{JSONRPC: "2.0", ID: f.ID, Result: raw(map[string]string{"text": "ok", "stopReason": "end_turn"})}
		b, _ := json.Marshal(reply)
		_, _ = io.WriteString(outWrite, string(b)+"\n")
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for valid Send frame on stdin")
	}
	res, err := pending.Wait(context.Background())
	if err != nil || res.FinalText != "ok" {
		t.Fatalf("unexpected Wait result: res=%+v err=%v", res, err)
	}
}

func TestClientCloseDoesNotDeadlockBehindBlockedAnswer(t *testing.T) {
	t.Run("blocked_on_write_slot", func(t *testing.T) {
		limits := testLimits()
		limits.RPCTimeout = 10 * time.Second
		limits.CleanupTimeout = 2 * time.Second
		client, inRead, outWrite, cleanup := newPipeClientForReliabilityTest(t, pa.Codex, limits)
		defer cleanup()

		// Hold the process write slot so Answer blocks inside c.write while holding c.perms.answerMu.
		client.p.write <- struct{}{}
		defer func() {
			select {
			case <-client.p.write:
			default:
			}
		}()

		client.mu.Lock()
		client.turn.id = "turn-perm-1"
		client.perms.pending["perm-1"] = nativePermission{
			turnID:  "turn-perm-1",
			id:      json.RawMessage("42"),
			options: map[string]pa.PermissionOption{"allow": {ID: "allow", Kind: pa.AllowOnce}},
		}
		client.mu.Unlock()

		answerDone := make(chan error, 1)
		go func() {
			answerDone <- client.Answer(context.Background(), "perm-1", "allow")
		}()

		// Wait until Answer has removed perm-1 from pending (proving it holds answerMu and is entering c.write).
		deadline := time.Now().Add(time.Second)
		for {
			client.mu.Lock()
			_, stillPending := client.perms.pending["perm-1"]
			client.mu.Unlock()
			if !stillPending {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("Answer did not reach write path")
			}
			time.Sleep(time.Millisecond)
		}

		// Simulate EOF/reap on the fake process so p.Close can finish once Close acquires answerMu.
		client.p.closeOnce.Do(func() {
			close(client.p.done)
			_ = outWrite.Close()
			_ = inRead.Close()
		})

		start := time.Now()
		closeDone := make(chan error, 1)
		go func() {
			closeDone <- client.Close(context.Background())
		}()

		select {
		case err := <-answerDone:
			if err == nil {
				t.Fatal("expected blocked Answer to fail when Close cancelled lifecycle")
			}
		case <-time.After(time.Second):
			t.Fatal("Answer remained blocked after Close cancelled lifecycle")
		}
		select {
		case err := <-closeDone:
			if err != nil {
				t.Fatalf("Close returned unexpected error: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("Close deadlocked behind blocked Answer")
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("Close took too long (%v); should not wait for RPCTimeout", elapsed)
		}
	})

	t.Run("blocked_on_full_stdin_pipe", func(t *testing.T) {
		limits := testLimits()
		limits.RPCTimeout = 10 * time.Second
		limits.CleanupTimeout = 2 * time.Second
		client, inRead, outWrite, cleanup := newPipeClientForReliabilityTest(t, pa.Codex, limits)
		defer cleanup()

		// Fill stdin pipe buffer until non-blocking deadline write times out so
		// Answer blocks inside p.stdin.Write (not only on p.write slot).
		chunk := bytes.Repeat([]byte("x"), 4096)
		for {
			_ = client.p.stdin.SetWriteDeadline(time.Now().Add(2 * time.Millisecond))
			_, werr := client.p.stdin.Write(chunk)
			if werr != nil {
				break
			}
		}
		_ = client.p.stdin.SetWriteDeadline(time.Time{})

		client.mu.Lock()
		client.turn.id = "turn-perm-pipe"
		client.perms.pending["perm-pipe"] = nativePermission{
			turnID:  "turn-perm-pipe",
			id:      json.RawMessage("43"),
			options: map[string]pa.PermissionOption{"allow": {ID: "allow", Kind: pa.AllowOnce}},
		}
		client.mu.Unlock()

		answerDone := make(chan error, 1)
		go func() {
			answerDone <- client.Answer(context.Background(), "perm-pipe", "allow")
		}()

		deadline := time.Now().Add(time.Second)
		for {
			client.mu.Lock()
			_, stillPending := client.perms.pending["perm-pipe"]
			client.mu.Unlock()
			if !stillPending {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("Answer did not reach blocked stdin write")
			}
			time.Sleep(time.Millisecond)
		}
		// Give Answer a brief moment to enter p.stdin.Write.
		time.Sleep(10 * time.Millisecond)

		client.p.closeOnce.Do(func() {
			close(client.p.done)
			_ = outWrite.Close()
		})

		start := time.Now()
		closeDone := make(chan error, 1)
		go func() {
			closeDone <- client.Close(context.Background())
		}()

		select {
		case err := <-answerDone:
			if err == nil {
				t.Fatal("expected pipe-blocked Answer to fail when Close cancelled lifecycle")
			}
		case <-time.After(time.Second):
			_ = inRead.Close()
			t.Fatal("pipe-blocked Answer remained blocked after Close cancelled lifecycle")
		}
		select {
		case err := <-closeDone:
			if err != nil {
				t.Fatalf("Close returned unexpected error: %v", err)
			}
		case <-time.After(time.Second):
			_ = inRead.Close()
			t.Fatal("Close deadlocked behind pipe-blocked Answer")
		}
		_ = inRead.Close()
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("Close took too long (%v); should not wait for RPCTimeout", elapsed)
		}
	})
}

package acprpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFrameReaderElisionAndBounds(t *testing.T) {
	longBase64 := strings.Repeat("A", MinElidedBase64Run+512)
	input := `{"jsonrpc":"2.0","id":1,"result":{"img":"` + longBase64 + `"}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`
	r := NewFrameReader(strings.NewReader(input), 256)

	first, err := r.Next()
	if err != nil {
		t.Fatalf("first frame failed: %v", err)
	}
	if !strings.Contains(string(first), "[clawdline omitted ") {
		t.Fatalf("expected base64 elision, got %s", string(first))
	}
	if _, err := ParseStrictObject(first); err != nil {
		t.Fatalf("elided frame must remain valid JSON: %v", err)
	}

	second, err := r.Next()
	if err != nil || string(second) != `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}` {
		t.Fatalf("EOF-terminated second frame failed: got %q err=%v", string(second), err)
	}
	if _, err := r.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}

	oversized := `{"a":"` + strings.Repeat("word ", MinElidedBase64Run) + `"}` + "\n"
	if _, err := NewFrameReader(strings.NewReader(oversized), MinElidedBase64Run).Next(); !errors.Is(err, ErrFrameTooLong) {
		t.Fatalf("expected ErrFrameTooLong, got %v", err)
	}
}

func TestLineReaderFramesAndFaults(t *testing.T) {
	input := "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"ok\":true}}\n" +
		"{\"jsonrpc\":\"1.0\",\"id\":2,\"result\":{}}\n"
	lr := NewLineReader(strings.NewReader(input))

	f, err := lr.ReadFrame()
	if err != nil || string(f.ID) != "1" {
		t.Fatalf("first frame mismatch: %+v err=%v", f, err)
	}
	if _, err := lr.ReadFrame(); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("wrong jsonrpc version should fail with ErrInvalidFrame, got %v", err)
	}
	if _, err := lr.ReadFrame(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF, got %v", err)
	}

	badJSON := NewLineReader(strings.NewReader("{broken\n"))
	if _, err := badJSON.ReadFrame(); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("malformed JSON should fail with ErrInvalidFrame, got %v", err)
	}

	readBoom := errors.New("pipe broken")
	errReader := NewLineReader(failingReader{err: readBoom})
	if _, err := errReader.ReadFrame(); !errors.Is(err, readBoom) {
		t.Fatalf("expected underlying read error, got %v", err)
	}
}

type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }

func TestParseStrictObjectAndResponse(t *testing.T) {
	// Malformed JSON and truncated objects must consistently return ErrInvalidFrame.
	for _, malformed := range []string{`{broken`, `{"a":}`, `{"a":1`, `[]`} {
		if _, err := ParseStrictObject([]byte(malformed)); !errors.Is(err, ErrInvalidFrame) {
			t.Fatalf("expected ErrInvalidFrame for %q, got %v", malformed, err)
		}
	}
	// Duplicate key via escaped alias must be rejected.
	if _, err := ParseStrictObject([]byte(`{"id":1,"\u0069d":2}`)); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("expected duplicate escaped key rejection, got %v", err)
	}
	// Trailing garbage must be rejected.
	if _, err := ParseStrictObject([]byte(`{"a":1}{"b":2}`)); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("expected trailing token rejection, got %v", err)
	}

	// Valid IDs vs invalid IDs.
	for _, valid := range []string{`1`, `"abc"`, `-42`} {
		if !ValidID([]byte(valid)) {
			t.Fatalf("expected ValidID(%s) = true", valid)
		}
	}
	for _, invalid := range []string{``, `null`, `1.5`, `true`, `{}`} {
		if ValidID([]byte(invalid)) {
			t.Fatalf("expected ValidID(%s) = false", invalid)
		}
	}

	// Valid result response.
	res, rpcErr, err := ParseStrictResponse([]byte(`{"jsonrpc":"2.0","id":7,"result":{"status":"ok"}}`), "7")
	if err != nil || rpcErr != nil || string(res) != `{"status":"ok"}` {
		t.Fatalf("unexpected valid response: res=%s rpcErr=%+v err=%v", res, rpcErr, err)
	}

	// Valid RPC error response.
	_, rpcErr, err = ParseStrictResponse([]byte(`{"jsonrpc":"2.0","id":7,"error":{"code":-32601,"message":"not found","data":"x"}}`), "7")
	if err != nil || rpcErr == nil || rpcErr.Code != -32601 || rpcErr.Message != "not found" {
		t.Fatalf("unexpected rpc error response: rpcErr=%+v err=%v", rpcErr, err)
	}

	// Mismatched ID.
	if _, _, err := ParseStrictResponse([]byte(`{"jsonrpc":"2.0","id":8,"result":{}}`), "7"); !errors.Is(err, ErrUnexpectedID) {
		t.Fatalf("expected ErrUnexpectedID, got %v", err)
	}

	// Invalid shapes: missing/wrong jsonrpc, method present, both result and error,
	// params present, non-object result, null error code.
	for _, bad := range []string{
		`{"id":7,"result":{}}`,
		`{"jsonrpc":"1.0","id":7,"result":{}}`,
		`{"jsonrpc":"2.0","id":7,"method":"x","result":{}}`,
		`{"jsonrpc":"2.0","id":7,"result":{},"error":{"code":-1,"message":"x"}}`,
		`{"jsonrpc":"2.0","id":7,"params":{},"result":{}}`,
		`{"jsonrpc":"2.0","id":7,"result":"not-an-object"}`,
		`{"jsonrpc":"2.0","id":7,"error":{"code":null,"message":"x"}}`,
	} {
		if _, _, err := ParseStrictResponse([]byte(bad), "7"); !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse for %s, got %v", bad, err)
		}
	}
}

type methodOnlyBeforeWriteErr struct{ msg string }

func (e *methodOnlyBeforeWriteErr) Error() string     { return e.msg }
func (e *methodOnlyBeforeWriteErr) BeforeWrite() bool { return true }

type faultDeadlineWriter struct {
	mu           sync.Mutex
	buf          bytes.Buffer
	deadlineErr  error
	writeN       int
	writeErr     error
	entered      chan struct{}
	blockUntil   chan struct{}
	deadlineHits int
}

func (w *faultDeadlineWriter) SetWriteDeadline(time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deadlineHits++
	if w.blockUntil != nil && w.deadlineHits >= 2 {
		select {
		case <-w.blockUntil:
		default:
			close(w.blockUntil)
		}
	}
	return w.deadlineErr
}

func (w *faultDeadlineWriter) Write(p []byte) (int, error) {
	if w.entered != nil {
		close(w.entered)
	}
	if w.blockUntil != nil {
		<-w.blockUntil
		return w.writeN, w.writeErr
	}
	if w.writeErr != nil || w.writeN > 0 {
		n := w.writeN
		if n > 0 {
			w.buf.Write(p[:n])
		}
		return n, w.writeErr
	}
	return w.buf.Write(p)
}

func TestBeforeWriteErrorNormalization(t *testing.T) {
	// Method-only error must be wrapped into BeforeWriteError so it also matches
	// ErrWriteNotStarted and is distinct from a bare concrete error type.
	methodErr := &methodOnlyBeforeWriteErr{msg: "gate denied"}
	wrapped := WrapBeforeWrite(methodErr)
	if _, isBare := wrapped.(*methodOnlyBeforeWriteErr); isBare {
		t.Fatal("WrapBeforeWrite must wrap concrete error types in BeforeWriteError")
	}
	if !IsBeforeWrite(wrapped) || !errors.Is(wrapped, ErrWriteNotStarted) || !errors.Is(wrapped, methodErr) {
		t.Fatalf("method-only normalization failed: %v", wrapped)
	}

	// Sentinel-only error must also normalize to implement BeforeWrite() bool.
	sentinelOnly := errors.Join(ErrWriteNotStarted, errors.New("canceled early"))
	wrappedSentinel := WrapBeforeWrite(sentinelOnly)
	var bw interface{ BeforeWrite() bool }
	if !errors.As(wrappedSentinel, &bw) || !bw.BeforeWrite() || !errors.Is(wrappedSentinel, ErrWriteNotStarted) {
		t.Fatalf("sentinel-only normalization failed: %v", wrappedSentinel)
	}
}

func TestWriteLineAndDeadlineFaultInjection(t *testing.T) {
	// Short write on WriteLine must return io.ErrShortWrite.
	short := &faultDeadlineWriter{writeN: 2}
	if n, err := WriteLine(short, []byte(`{"ok":1}`)); !errors.Is(err, io.ErrShortWrite) || n != 2 {
		t.Fatalf("expected io.ErrShortWrite with n=2, got n=%d err=%v", n, err)
	}

	// Pre-cancelled context -> before-write error.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	w := &faultDeadlineWriter{}
	if _, err := WriteDeadlineBytes(cancelled, w, []byte("abc\n"), nil); !IsBeforeWrite(err) || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected before-write canceled error, got %v", err)
	}

	// before() gate refusal -> before-write error wrapping cause, zero bytes written.
	gateErr := errors.New("steer refused")
	if _, err := WriteDeadlineBytes(context.Background(), w, []byte("abc\n"), func() error { return gateErr }); !IsBeforeWrite(err) || !errors.Is(err, gateErr) || w.buf.Len() != 0 {
		t.Fatalf("expected before-write gate error with 0 bytes, got err=%v len=%d", err, w.buf.Len())
	}

	// SetWriteDeadline failure -> ErrWriteDeadlineFailed and NEVER before-write,
	// even if the underlying deadline error carries a before-write marker.
	dlFail := &faultDeadlineWriter{deadlineErr: WrapBeforeWrite(errors.New("bad fd"))}
	if _, err := WriteDeadlineBytes(context.Background(), dlFail, []byte("abc\n"), nil); !errors.Is(err, ErrWriteDeadlineFailed) || IsBeforeWrite(err) {
		t.Fatalf("expected ErrWriteDeadlineFailed and NOT before-write, got %v", err)
	}

	// Partial write mid-frame -> ErrPartialWrite and NEVER before-write, even
	// if the underlying writer error carries a before-write marker.
	partial := &faultDeadlineWriter{writeN: 2, writeErr: WrapBeforeWrite(errors.New("broken pipe"))}
	if n, err := WriteDeadlineBytes(context.Background(), partial, []byte("abcdef\n"), nil); n != 2 || !errors.Is(err, ErrPartialWrite) || IsBeforeWrite(err) {
		t.Fatalf("partial write must be ErrPartialWrite and NOT before-write: n=%d err=%v", n, err)
	}

	// Blocked write interrupted by context cancel with 0 bytes written -> before-write error.
	// Use entered channel so cancellation deterministically happens inside Write.
	ctx, cancel2 := context.WithCancel(context.Background())
	blocker := &faultDeadlineWriter{
		entered:    make(chan struct{}),
		blockUntil: make(chan struct{}),
		writeN:     0,
		writeErr:   errors.New("i/o timeout"),
	}
	done := make(chan error, 1)
	go func() {
		_, err := WriteDeadlineBytes(ctx, blocker, []byte("hello\n"), nil)
		done <- err
	}()
	select {
	case <-blocker.entered:
	case <-time.After(time.Second):
		t.Fatal("WriteDeadlineBytes did not enter Write")
	}
	cancel2()
	if err := <-done; !IsBeforeWrite(err) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled 0-byte blocked write must be before-write canceled: got %v", err)
	}
	if blocker.deadlineHits != 2 {
		t.Fatalf("expected SetWriteDeadline called twice (initial + cancel drain), got %d", blocker.deadlineHits)
	}
}

func TestPendingTableCorrelationTimeoutAndFailAll(t *testing.T) {
	tbl := NewPendingTable[string]()

	e1, err := tbl.Register("first")
	if err != nil || e1.ID != "1" {
		t.Fatalf("unexpected e1: %+v err=%v", e1, err)
	}
	e2, err := tbl.Register("second")
	if err != nil || e2.ID != "2" {
		t.Fatalf("unexpected e2: %+v err=%v", e2, err)
	}

	// Out-of-order resolution: resolve e2 before e1.
	meta, ok := tbl.Resolve(e2.ID, Response{Value: json.RawMessage(`{"second":true}`)})
	if !ok || meta != "second" {
		t.Fatalf("expected resolve second, got meta=%q ok=%v", meta, ok)
	}
	resp, outcome := tbl.Wait(context.Background(), e2)
	if outcome != WaitResolved || string(resp.Value) != `{"second":true}` {
		t.Fatalf("unexpected e2 wait: %+v outcome=%v", resp, outcome)
	}

	// Buffered response must win over already-cancelled context.
	e3, err := tbl.Register("third")
	if err != nil {
		t.Fatalf("register e3: %v", err)
	}
	tbl.Resolve(e3.ID, Response{Value: json.RawMessage(`{"won":true}`)})
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	resp, outcome = tbl.Wait(cancelled, e3)
	if outcome != WaitResolved || string(resp.Value) != `{"won":true}` {
		t.Fatalf("buffered response must win over cancelled ctx: %+v outcome=%v", resp, outcome)
	}

	// Terminal reply received BEFORE FailAll must win over subsequent EOF/Close.
	e4, err := tbl.Register("fourth")
	if err != nil {
		t.Fatalf("register e4: %v", err)
	}
	tbl.Resolve(e4.ID, Response{Value: json.RawMessage(`{"final":true}`)})

	// Context timeout on still-pending e1.
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer shortCancel()
	if _, outcome := tbl.Wait(shortCtx, e1); outcome != WaitContextDone {
		t.Fatalf("expected WaitContextDone, got %v", outcome)
	}

	// FailAll wakes remaining waiters and is idempotent.
	boom := errors.New("eof")
	if !tbl.FailAll(boom) {
		t.Fatal("first FailAll should return true")
	}
	if tbl.FailAll(errors.New("second")) {
		t.Fatal("second FailAll should return false")
	}
	// e4 already received its value before FailAll; Wait must return that value.
	resp, outcome = tbl.Wait(context.Background(), e4)
	if outcome != WaitResolved || resp.Err != nil || string(resp.Value) != `{"final":true}` {
		t.Fatalf("resolved reply before FailAll must win over close: %+v outcome=%v", resp, outcome)
	}
	// e1 was still pending at FailAll; Wait must deliver boom.
	resp, outcome = tbl.Wait(context.Background(), e1)
	if outcome != WaitResolved || !errors.Is(resp.Err, boom) {
		t.Fatalf("e1 should have received boom from FailAll, got %+v outcome=%v", resp, outcome)
	}
	// Register after FailAll returns BeforeWriteError wrapping boom.
	if _, err := tbl.Register("late"); !IsBeforeWrite(err) || !errors.Is(err, boom) {
		t.Fatalf("late Register should return BeforeWriteError(boom), got %v", err)
	}
}

func TestPendingTableResolveFuncIsAtomicWithFailAll(t *testing.T) {
	tbl := NewPendingTable[string]()
	entry, err := tbl.Register("steer")
	if err != nil {
		t.Fatalf("register: %v", err)
	}

	inBuild := make(chan struct{})
	releaseBuild := make(chan struct{})
	resolveDone := make(chan struct{})
	go func() {
		defer close(resolveDone)
		tbl.ResolveFunc(entry.ID, func(meta string) Response {
			close(inBuild)
			<-releaseBuild
			return Response{Value: json.RawMessage(`{"meta":"` + meta + `"}`)}
		})
	}()

	<-inBuild
	failDone := make(chan bool, 1)
	go func() {
		failDone <- tbl.FailAll(errors.New("eof"))
	}()

	// FailAll must block on t.mu until ResolveFunc finishes delivering to entry.Ch,
	// so Done() cannot close before the terminal reply is buffered.
	select {
	case <-tbl.Done():
		t.Fatal("Done() closed while ResolveFunc still held table lock")
	case <-time.After(15 * time.Millisecond):
	}
	close(releaseBuild)
	<-resolveDone
	if !<-failDone {
		t.Fatal("expected FailAll to close table")
	}

	resp, outcome := tbl.Wait(context.Background(), entry)
	if outcome != WaitResolved || resp.Err != nil || string(resp.Value) != `{"meta":"steer"}` {
		t.Fatalf("terminal reply lost to concurrent FailAll: resp=%+v outcome=%v", resp, outcome)
	}
}

func TestPendingTableFailAllNilAndStripsBeforeWrite(t *testing.T) {
	t.Run("nil error substitutes ErrTableClosed", func(t *testing.T) {
		tbl := NewPendingTable[string]()
		entry, err := tbl.Register("req")
		if err != nil {
			t.Fatalf("register: %v", err)
		}
		if !tbl.FailAll(nil) {
			t.Fatal("expected FailAll(nil) to close table")
		}
		resp, outcome := tbl.Wait(context.Background(), entry)
		if outcome != WaitResolved || !errors.Is(resp.Err, ErrTableClosed) {
			t.Fatalf("expected ErrTableClosed, got resp=%+v outcome=%v", resp, outcome)
		}
		if _, err := tbl.Register("late"); !IsBeforeWrite(err) || !errors.Is(err, ErrTableClosed) {
			t.Fatalf("expected BeforeWriteError(ErrTableClosed), got %v", err)
		}
	})

	t.Run("strips before-write marker from broadcast while preserving causes", func(t *testing.T) {
		tbl := NewPendingTable[string]()
		entry, err := tbl.Register("in-flight")
		if err != nil {
			t.Fatalf("register: %v", err)
		}
		sentinel := errors.New("rpc_timeout")
		joined := errors.Join(sentinel, context.DeadlineExceeded, WrapBeforeWrite(context.Canceled))
		tbl.FailAll(joined)

		resp, outcome := tbl.Wait(context.Background(), entry)
		if outcome != WaitResolved {
			t.Fatalf("expected WaitResolved, got %v", outcome)
		}
		if IsBeforeWrite(resp.Err) {
			t.Fatalf("in-flight waiter must never see IsBeforeWrite=true: %v", resp.Err)
		}
		if !errors.Is(resp.Err, sentinel) || !errors.Is(resp.Err, context.DeadlineExceeded) || !errors.Is(resp.Err, context.Canceled) {
			t.Fatalf("causes lost after stripping before-write: %v", resp.Err)
		}
		if _, err := tbl.Register("late"); !IsBeforeWrite(err) || !errors.Is(err, sentinel) {
			t.Fatalf("late Register must still be BeforeWrite wrapping failure: %v", err)
		}
	})
}

func TestStripBeforeWrite(t *testing.T) {
	if StripBeforeWrite(nil) != nil {
		t.Fatal("StripBeforeWrite(nil) must return nil")
	}
	plain := errors.New("plain")
	if got := StripBeforeWrite(plain); got != plain {
		t.Fatalf("plain error should pass through unchanged, got %v", got)
	}
	if got := StripBeforeWrite(ErrWriteNotStarted); got == nil || IsBeforeWrite(got) {
		t.Fatalf("ErrWriteNotStarted must lose before-write marker: %v", got)
	}
	if got := StripBeforeWrite(BeforeWriteError{}); got == nil || IsBeforeWrite(got) {
		t.Fatalf("empty BeforeWriteError must lose before-write marker: %v", got)
	}
	wrapped := errors.Join(plain, WrapBeforeWrite(context.DeadlineExceeded))
	got := StripBeforeWrite(wrapped)
	if IsBeforeWrite(got) || !errors.Is(got, plain) || !errors.Is(got, context.DeadlineExceeded) {
		t.Fatalf("unexpected stripped joined error: %v", got)
	}
}

func TestQueueFIFOAndClose(t *testing.T) {
	q := NewQueue[int]()
	if !q.Enqueue(10) || !q.Enqueue(20) || q.Len() != 2 {
		t.Fatalf("unexpected enqueue state len=%d", q.Len())
	}
	v1, ok1 := q.Dequeue()
	v2, ok2 := q.Dequeue()
	if !ok1 || v1 != 10 || !ok2 || v2 != 20 {
		t.Fatalf("unexpected FIFO values: (%d,%v) (%d,%v)", v1, ok1, v2, ok2)
	}

	// Blocking Dequeue wakes cleanly on Close.
	closedCh := make(chan bool, 1)
	go func() {
		_, ok := q.Dequeue()
		closedCh <- ok
	}()
	time.Sleep(10 * time.Millisecond)
	q.Close()
	if ok := <-closedCh; ok {
		t.Fatal("Dequeue after Close must return ok=false")
	}
	if q.Enqueue(30) {
		t.Fatal("Enqueue after Close must return false")
	}
}

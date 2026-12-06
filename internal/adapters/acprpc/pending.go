package acprpc

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
)

// ErrTableClosed is substituted when FailAll is called with a nil error so
// pending waiters and late Register calls always observe a non-nil failure.
var ErrTableClosed = errors.New("ACP pending table closed")

// Response carries the settled JSON-RPC result payload or error for a pending call.
type Response struct {
	Value json.RawMessage
	Err   error
}

// PendingEntry identifies one registered in-flight JSON-RPC request.
type PendingEntry[M any] struct {
	ID   string
	Ch   chan Response
	Meta M
}

// WaitOutcome distinguishes how PendingTable.Wait settled.
type WaitOutcome int

const (
	// WaitResolved means a response (value or RPC/transport error) arrived on the entry channel.
	WaitResolved WaitOutcome = iota
	// WaitContextDone means the caller's context expired or was cancelled before a response arrived.
	WaitContextDone
	// WaitClosed means the table was failed/closed before a response arrived.
	WaitClosed
)

// PendingTable manages sequential JSON-RPC request IDs, in-flight response
// channels, and idempotent terminal failure broadcast.
type PendingTable[M any] struct {
	mu      sync.Mutex
	next    uint64
	entries map[string]PendingEntry[M]
	failure error
	closed  bool
	done    chan struct{}
}

// NewPendingTable constructs an empty PendingTable.
func NewPendingTable[M any]() *PendingTable[M] {
	return &PendingTable[M]{
		entries: make(map[string]PendingEntry[M]),
		done:    make(chan struct{}),
	}
}

// Register allocates the next sequential request ID and registers a buffered
// response channel with metadata meta. If the table has already failed, it
// returns a BeforeWriteError wrapping the terminal failure.
func (t *PendingTable[M]) Register(meta M) (PendingEntry[M], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return PendingEntry[M]{}, WrapBeforeWrite(t.failure)
	}
	t.next++
	id := strconv.FormatUint(t.next, 10)
	entry := PendingEntry[M]{
		ID:   id,
		Ch:   make(chan Response, 1),
		Meta: meta,
	}
	t.entries[id] = entry
	return entry, nil
}

// Remove deletes id from the pending map without delivering a response.
func (t *PendingTable[M]) Remove(id string) {
	t.mu.Lock()
	delete(t.entries, id)
	t.mu.Unlock()
}

// PeekMeta looks up metadata for a currently pending id.
func (t *PendingTable[M]) PeekMeta(id string) (M, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, ok := t.entries[id]
	return entry.Meta, ok
}

// ResolveFunc atomically removes id, computes the response from its metadata,
// and delivers it to the buffered waiter channel while holding t.mu.
// Holding t.mu across delivery guarantees a concurrent FailAll cannot close
// Done() between removal and channel send, so Wait never drops a terminal
// reply. build must be fast and must not acquire caller locks that could
// deadlock with concurrent Register, Remove, or FailAll calls.
func (t *PendingTable[M]) ResolveFunc(id string, build func(M) Response) (M, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, ok := t.entries[id]
	if !ok {
		var zero M
		return zero, false
	}
	delete(t.entries, id)
	entry.Ch <- build(entry.Meta)
	return entry.Meta, true
}

// Resolve atomically removes id and delivers resp to its waiter channel while
// holding t.mu. It returns the entry's metadata and true when a pending waiter
// existed.
func (t *PendingTable[M]) Resolve(id string, resp Response) (M, bool) {
	return t.ResolveFunc(id, func(M) Response { return resp })
}

// FailAll transitions the table to a terminal failed state exactly once,
// waking every pending waiter with err and closing Done(). Any before-write
// marker on err is stripped before notifying in-flight waiters (late Register
// calls still wrap the terminal failure in BeforeWriteError). A nil err is
// normalized to ErrTableClosed. Returns true on the first call that closed the
// table.
func (t *PendingTable[M]) FailAll(err error) bool {
	if err == nil {
		err = ErrTableClosed
	} else {
		err = StripBeforeWrite(err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.closed = true
	t.failure = err
	for id, entry := range t.entries {
		entry.Ch <- Response{Err: err}
		delete(t.entries, id)
	}
	close(t.done)
	return true
}

// Done is closed when FailAll has been called.
func (t *PendingTable[M]) Done() <-chan struct{} {
	return t.done
}

// Failure returns the terminal failure recorded by FailAll, or nil if still open.
func (t *PendingTable[M]) Failure() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.failure
}

// Wait awaits entry's response, ctx cancellation, or table closure.
// A response already buffered on entry.Ch wins over concurrent ctx.Done() or
// Done() so a terminal reply received before EOF/Close is never lost.
// When Wait returns WaitContextDone, entry remains registered until the caller
// invokes Remove(entry.ID) or FailAll closes the table.
func (t *PendingTable[M]) Wait(ctx context.Context, entry PendingEntry[M]) (Response, WaitOutcome) {
	select {
	case resp := <-entry.Ch:
		return resp, WaitResolved
	case <-ctx.Done():
		select {
		case resp := <-entry.Ch:
			return resp, WaitResolved
		default:
		}
		return Response{}, WaitContextDone
	case <-t.done:
		select {
		case resp := <-entry.Ch:
			return resp, WaitResolved
		default:
		}
		return Response{Err: t.Failure()}, WaitClosed
	}
}

// Queue is an unbounded FIFO queue with condition-variable wakeup and clean
// close semantics for ordered protocol frame consumption. Memory is bounded by
// the enclosing subprocess turn/process lifecycle and closed on transport fail.
type Queue[T any] struct {
	mu     sync.Mutex
	cond   *sync.Cond
	items  []T
	closed bool
}

// NewQueue constructs an open Queue.
func NewQueue[T any]() *Queue[T] {
	q := &Queue[T]{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

// Enqueue appends item and wakes one waiter. Returns false if the queue is closed.
func (q *Queue[T]) Enqueue(item T) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	q.items = append(q.items, item)
	q.cond.Signal()
	return true
}

// Dequeue blocks until an item is available or the queue is closed.
// Once closed, Dequeue immediately returns (zero, false).
func (q *Queue[T]) Dequeue() (T, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 && !q.closed {
		q.cond.Wait()
	}
	if q.closed {
		var zero T
		return zero, false
	}
	item := q.items[0]
	var zero T
	q.items[0] = zero
	q.items = q.items[1:]
	if len(q.items) == 0 {
		q.items = nil
	}
	return item, true
}

// Close marks the queue closed, drops queued items, and wakes all waiters.
func (q *Queue[T]) Close() {
	q.mu.Lock()
	q.closed = true
	q.items = nil
	q.cond.Broadcast()
	q.mu.Unlock()
}

// Len returns the current queued item count.
func (q *Queue[T]) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

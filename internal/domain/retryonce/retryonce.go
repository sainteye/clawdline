// Package retryonce provides lazy initialization that caches successes and
// explicit permanent errors without latching transient failures.
//
// Plain sync.Once remembers a one-off I/O error, timeout, or transient ENOMEM
// for the rest of the process lifetime. Once[T] and Keyed[K, T] serialize
// initialization attempts with a mutex, publish settled results through an
// immutable atomic.Pointer for lock-free reads, and leave transient errors or
// panics unsettled so subsequent attempts can retry.
package retryonce

import (
	"errors"
	"sync"
	"sync/atomic"
)

type permanentError struct {
	err error
}

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent wraps err so Once.Do and Keyed.Do cache it instead of retrying on
// future calls. Wrapping nil returns nil.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	if IsPermanent(err) {
		return err
	}
	return permanentError{err: err}
}

// IsPermanent reports whether err was marked permanent via Permanent.
func IsPermanent(err error) bool {
	var target permanentError
	return errors.As(err, &target)
}

type settled[T any] struct {
	val T
	err error
}

// Once initializes a value of type T at most once upon success or an explicit
// permanent error. Transient errors and panics are not latched.
//
// All methods (Do, Value, Set, Reset) are safe for concurrent use.
// The zero value is ready for use and must not be copied after first use.
type Once[T any] struct {
	res atomic.Pointer[settled[T]]
	mu  sync.Mutex
}

// Do returns the cached result if already settled, or executes fn while
// holding the mutex so at most one attempt runs at a time. Concurrent callers
// wait for the active attempt; if it succeeds or returns a Permanent error,
// waiters receive that cached result without calling fn. If it returns a
// transient error or panics, the next waiter acquires the lock and runs a
// fresh attempt.
func (o *Once[T]) Do(fn func() (T, error)) (T, error) {
	if r := o.res.Load(); r != nil {
		return r.val, r.err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if r := o.res.Load(); r != nil {
		return r.val, r.err
	}
	v, err := fn()
	if err == nil || IsPermanent(err) {
		o.res.Store(&settled[T]{val: v, err: err})
		return v, err
	}
	var zero T
	return zero, err
}

// Value returns the cached value when initialization succeeded without error.
func (o *Once[T]) Value() (T, bool) {
	r := o.res.Load()
	if r == nil || r.err != nil {
		var zero T
		return zero, false
	}
	return r.val, true
}

// Set marks o as succeeded with v, skipping future fn calls.
func (o *Once[T]) Set(v T) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.res.Store(&settled[T]{val: v})
}

// Reset clears any cached value or permanent error so the next Do runs again.
func (o *Once[T]) Reset() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.res.Store(nil)
}

// Keyed manages an independent Once[T] per comparable key so distinct keys
// initialize concurrently without blocking one another while concurrent callers
// for the same key serialize on that key's Once.
//
// The zero value is ready for use and must not be copied after first use.
type Keyed[K comparable, T any] struct {
	entries sync.Map // K -> *Once[T]
}

func (k *Keyed[K, T]) slot(key K) *Once[T] {
	if existing, ok := k.entries.Load(key); ok {
		return existing.(*Once[T])
	}
	fresh := &Once[T]{}
	actual, _ := k.entries.LoadOrStore(key, fresh)
	return actual.(*Once[T])
}

// Do runs fn at most once per key upon success or permanent error.
func (k *Keyed[K, T]) Do(key K, fn func() (T, error)) (T, error) {
	return k.slot(key).Do(fn)
}

// Value returns the cached value for key if it has succeeded without error.
func (k *Keyed[K, T]) Value(key K) (T, bool) {
	existing, ok := k.entries.Load(key)
	if !ok {
		var zero T
		return zero, false
	}
	return existing.(*Once[T]).Value()
}

// Delete removes key's entry so a subsequent Do initializes it fresh.
// Callers must ensure no Do for key is in flight when calling Delete (for
// example, during test cleanup or after the key's owner has shut down), as an
// in-flight Do still holds a reference to the removed slot.
func (k *Keyed[K, T]) Delete(key K) {
	k.entries.Delete(key)
}

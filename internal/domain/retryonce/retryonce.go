// Package retryonce provides single-flight lazy initialization that caches
// successes and explicit permanent errors without latching transient failures.
//
// Plain sync.Once remembers a one-off I/O error, timeout, or transient ENOMEM
// for the rest of the process lifetime. Once[T] and Keyed[K, T] run the
// initializer under single-flight exclusion, keep the result only when it
// succeeds or returns a Permanent error, and allow subsequent callers to retry
// after any transient failure or panic.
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

// Once initializes a value of type T at most once upon success or an explicit
// permanent error. Transient errors and panics are not latched.
//
// The zero value is ready for use and must not be copied after first use.
type Once[T any] struct {
	done atomic.Bool
	mu   sync.Mutex
	val  T
	err  error
}

// Do returns the cached result if already settled, or executes fn under
// single-flight exclusion. Concurrent callers wait for the active attempt;
// if fn returns a transient error, waiting callers observe that error and the
// next caller retries.
func (o *Once[T]) Do(fn func() (T, error)) (T, error) {
	if o.done.Load() {
		return o.val, o.err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.done.Load() {
		return o.val, o.err
	}
	v, err := fn()
	if err == nil || IsPermanent(err) {
		o.val = v
		o.err = err
		o.done.Store(true)
		return v, err
	}
	var zero T
	return zero, err
}

// Value returns the cached value when initialization succeeded without error.
func (o *Once[T]) Value() (T, bool) {
	if !o.done.Load() {
		var zero T
		return zero, false
	}
	if o.err != nil {
		var zero T
		return zero, false
	}
	return o.val, true
}

// Set marks o as succeeded with v, skipping future fn calls.
func (o *Once[T]) Set(v T) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.val = v
	o.err = nil
	o.done.Store(true)
}

// Reset clears any cached value or permanent error so the next Do runs again.
func (o *Once[T]) Reset() {
	o.mu.Lock()
	defer o.mu.Unlock()
	var zero T
	o.val = zero
	o.err = nil
	o.done.Store(false)
}

// Keyed manages an independent Once[T] per comparable key so distinct keys
// initialize concurrently without blocking one another while duplicate callers
// for the same key share one single-flight attempt.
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
func (k *Keyed[K, T]) Delete(key K) {
	k.entries.Delete(key)
}

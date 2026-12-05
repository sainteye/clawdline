package retryonce

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestOnceRetriesTransientErrorsAndCachesSuccess(t *testing.T) {
	var o Once[string]
	var attempts atomic.Int32
	transient := errors.New("temporary I/O failure")

	if _, ok := o.Value(); ok {
		t.Fatal("Value should be false before first Do")
	}

	got, err := o.Do(func() (string, error) {
		attempts.Add(1)
		return "partial", transient
	})
	if !errors.Is(err, transient) {
		t.Fatalf("attempt 1 err = %v, want %v", err, transient)
	}
	if got != "" {
		t.Fatalf("attempt 1 value = %q, want zero value on transient error", got)
	}
	if _, ok := o.Value(); ok {
		t.Fatal("Value should remain false after transient error")
	}

	got, err = o.Do(func() (string, error) {
		attempts.Add(1)
		return "ready", nil
	})
	if err != nil || got != "ready" {
		t.Fatalf("attempt 2 = (%q, %v), want (\"ready\", nil)", got, err)
	}

	// Third call must return cached value without invoking fn again.
	got, err = o.Do(func() (string, error) {
		attempts.Add(1)
		return "should-not-run", nil
	})
	if err != nil || got != "ready" {
		t.Fatalf("attempt 3 = (%q, %v), want (\"ready\", nil)", got, err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2", attempts.Load())
	}
	if v, ok := o.Value(); !ok || v != "ready" {
		t.Fatalf("Value = (%q, %v), want (\"ready\", true)", v, ok)
	}
}

func TestOnceCachesPermanentErrorAndPreservesUnwrap(t *testing.T) {
	var o Once[int]
	sentinel := errors.New("unsupported platform")
	var attempts atomic.Int32

	_, err := o.Do(func() (int, error) {
		attempts.Add(1)
		return 0, Permanent(fmt.Errorf("probe: %w", sentinel))
	})
	if !errors.Is(err, sentinel) || !IsPermanent(err) {
		t.Fatalf("attempt 1 err = %v, want permanent wrapping %v", err, sentinel)
	}
	if _, ok := o.Value(); ok {
		t.Fatal("Value must be false when settled with permanent error")
	}

	_, err = o.Do(func() (int, error) {
		attempts.Add(1)
		return 42, nil
	})
	if !errors.Is(err, sentinel) || !IsPermanent(err) {
		t.Fatalf("attempt 2 err = %v, want cached permanent error", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts = %d, want 1", attempts.Load())
	}
	if Permanent(nil) != nil {
		t.Fatal("Permanent(nil) must return nil")
	}

	o.Reset()
	got, err := o.Do(func() (int, error) {
		attempts.Add(1)
		return 42, nil
	})
	if err != nil || got != 42 || attempts.Load() != 2 {
		t.Fatalf("after Reset = (%d, %v, attempts=%d), want (42, nil, 2)", got, err, attempts.Load())
	}
}

func TestOnceRecoversFromPanicWithoutLatching(t *testing.T) {
	var o Once[string]
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		_, _ = o.Do(func() (string, error) {
			panic("boom")
		})
	}()
	if !panicked {
		t.Fatal("expected panic to propagate")
	}
	got, err := o.Do(func() (string, error) {
		return "recovered", nil
	})
	if err != nil || got != "recovered" {
		t.Fatalf("after panic = (%q, %v), want (\"recovered\", nil)", got, err)
	}
}

func TestOnceConcurrentSingleFlight(t *testing.T) {
	var o Once[int]
	var running atomic.Int32
	var maxRunning atomic.Int32
	var calls atomic.Int32
	gate := make(chan struct{})

	const workers = 16
	var wg sync.WaitGroup
	results := make([]int, workers)
	errs := make([]error, workers)

	// First wave: fail transiently once while all concurrent callers contend,
	// then succeed on the next attempt; at no point may two initializers run concurrently.
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-gate
			v, err := o.Do(func() (int, error) {
				cur := running.Add(1)
				for {
					prev := maxRunning.Load()
					if cur <= prev || maxRunning.CompareAndSwap(prev, cur) {
						break
					}
				}
				defer running.Add(-1)
				if calls.Add(1) == 1 {
					return 0, errors.New("first attempt failed")
				}
				return 99, nil
			})
			results[idx] = v
			errs[idx] = err
		}(i)
	}
	close(gate)
	wg.Wait()

	if maxRunning.Load() != 1 {
		t.Fatalf("max concurrent executions = %d, want 1", maxRunning.Load())
	}
	if calls.Load() != 2 {
		t.Fatalf("total calls = %d, want 2 (1 failed + 1 succeeded)", calls.Load())
	}
	// Every subsequent caller must read 99 with zero additional fn calls.
	v, err := o.Do(func() (int, error) {
		calls.Add(1)
		return -1, nil
	})
	if err != nil || v != 99 || calls.Load() != 2 {
		t.Fatalf("settled call = (%d, %v, calls=%d), want (99, nil, 2)", v, err, calls.Load())
	}
}

func TestKeyedIsolatesKeysAndRetriesPerKey(t *testing.T) {
	var k Keyed[string, int]
	var aCalls, bCalls atomic.Int32

	// Key "a" fails first then succeeds; key "b" succeeds concurrently without blocking on "a".
	aStarted := make(chan struct{})
	releaseA := make(chan struct{})
	bDone := make(chan struct{})

	go func() {
		_, _ = k.Do("a", func() (int, error) {
			aCalls.Add(1)
			close(aStarted)
			<-releaseA
			return 0, errors.New("transient a")
		})
	}()

	<-aStarted
	go func() {
		defer close(bDone)
		v, err := k.Do("b", func() (int, error) {
			bCalls.Add(1)
			return 20, nil
		})
		if err != nil || v != 20 {
			t.Errorf("key b = (%d, %v), want (20, nil)", v, err)
		}
	}()
	<-bDone // must complete while key "a" is still blocked
	close(releaseA)

	// Retry key "a" until it succeeds.
	v, err := k.Do("a", func() (int, error) {
		if aCalls.Add(1) < 2 {
			return 0, errors.New("still failing")
		}
		return 10, nil
	})
	if err != nil || v != 10 {
		t.Fatalf("key a retry = (%d, %v), want (10, nil)", v, err)
	}
	if got, ok := k.Value("a"); !ok || got != 10 {
		t.Fatalf("Value(a) = (%d, %v), want (10, true)", got, ok)
	}
	k.Delete("a")
	if _, ok := k.Value("a"); ok {
		t.Fatal("Value(a) should be false after Delete")
	}
}

func TestOnceConcurrentResetAndSetRaceFree(t *testing.T) {
	var o Once[int]
	o.Set(1)

	var wg sync.WaitGroup
	const iters = 200
	for i := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range iters {
				_, _ = o.Do(func() (int, error) {
					if (id+j)%3 == 0 {
						return 0, errors.New("transient")
					}
					return id*1000 + j, nil
				})
				_, _ = o.Value()
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := range iters {
			if j%2 == 0 {
				o.Reset()
			} else {
				o.Set(j)
			}
		}
	}()
	wg.Wait()
}

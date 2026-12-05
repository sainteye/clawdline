// Package receipt defines the domain contract for durable idempotency receipts.
//
// Application packages depend on these value types and narrow interfaces rather
// than importing the concrete SQLite adapter in internal/adapters/store, which
// satisfies them implicitly while keeping a single SQLite file and BEGIN
// IMMEDIATE transaction model.
package receipt

import (
	"context"
	"errors"
	"reflect"
	"time"
)

// ErrBusy reports that another writer holds the durable receipt database.
var ErrBusy = errors.New("store busy: another writer holds the database")

// Key names one idempotent request.
type Key struct {
	Scope string
	Actor string
	Key   string
}

// Policy configures a scope's retention window and live-receipt limit.
type Policy struct {
	Window time.Duration
	Limit  int
}

// Outcome describes what claiming or looking up a receipt found.
type Outcome string

const (
	// New: nobody has asked this before; this handle now owns answering it and
	// must Complete or Release it.
	New Outcome = "new"
	// Replay: this exact request was answered; Answer holds that answer.
	Replay Outcome = "replay"
	// Mismatch: the key was used for a different request digest.
	Mismatch Outcome = "mismatch"
	// Pending: the same request is being answered right now by a live holder.
	Pending Outcome = "pending"
	// Expired: the key's window has passed; nothing is run again.
	Expired Outcome = "expired"
	// Full: the scope holds its limit inside the window.
	Full Outcome = "full"
	// Orphaned: the request was being answered by a holder that is provably
	// gone, so whether it took effect is unknown.
	Orphaned Outcome = "orphaned"
	// Missing means no request with this identity was admitted.
	Missing Outcome = "missing"
)

// Answer holds a persisted HTTP-style reply stored alongside a completed receipt.
type Answer struct {
	Status int
	Body   []byte
}

// Claim is the result of ClaimReceipt or LookupReceipt.
type Claim struct {
	Outcome    Outcome
	Answer     Answer
	RetryAfter time.Duration
}

// Claimer is the narrow seam for callers that only claim and complete receipts.
type Claimer interface {
	ClaimReceipt(ctx context.Context, k Key, digest string, p Policy, now time.Time) (Claim, error)
	CompleteReceipt(ctx context.Context, k Key, a Answer) error
}

// Store is the narrow receipt persistence port satisfied implicitly by *store.Store.
type Store interface {
	Claimer
	LookupReceipt(ctx context.Context, k Key) (Claim, error)
	ReleaseReceipt(ctx context.Context, k Key) error
}

// IsNil reports whether an interface value is nil or holds a typed nil pointer,
// protecting application ports against (*store.Store)(nil) passed as an interface.
func IsNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

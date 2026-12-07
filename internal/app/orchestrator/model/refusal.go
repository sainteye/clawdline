package model

import (
	"errors"
	"net/http"

	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
)

// Refusal is a typed no in the Swift app's envelope.
//
// The envelope matters as much as the code. Every refusal from the Swift
// broker is `{"error":{"code","message","request_id", …extra}}`, and the extra
// keys go **inside** `error` — a caller reading `stale_inventory` finds the
// whole inventory there, and one reading `workspace_busy` finds the blocking
// task there. A reimplementation that puts them beside `error` is a different
// protocol wearing the same words.
type Refusal struct {
	Status  int
	Code    string
	Message string
	// RetryAfterSeconds sets both the Retry-After header and the body field.
	RetryAfterSeconds int `json:",omitempty"`
	// RawMessage means the message includes runtime or external content and
	// must not gain a catalog key merely because its bytes match fixed copy.
	RawMessage bool `json:"-"`
	// Extra is merged into the error object. It is `map[string]any` rather
	// than a generated type because its shape differs per code, and the one
	// thing it must never be is a second envelope.
	Extra map[string]any
}

func (r Refusal) Error() string { return r.Code + ": " + r.Message }

func Refuse(status int, code, message string) Refusal {
	return Refusal{Status: status, Code: code, Message: message}
}

func RefuseWith(status int, code, message string, extra map[string]any) Refusal {
	return Refusal{Status: status, Code: code, Message: message, Extra: extra}
}

func RefuseRaw(status int, code, message string) Refusal {
	return Refusal{Status: status, Code: code, Message: message, RawMessage: true}
}

func RefuseRawWith(status int, code, message string, extra map[string]any) Refusal {
	return Refusal{Status: status, Code: code, Message: message, RawMessage: true, Extra: extra}
}

// The refusals more than one route raises, spelled once.
var (
	errNoTask   = Refuse(http.StatusNotFound, "not_found", "No task named that")
	errBadSecre = Refuse(http.StatusForbidden, "forbidden", "That is not this task's secret.")
)

// NotFoundTask is the 404 every route but the ACK uses.
func NotFoundTask() Refusal { return errNoTask }

// IsNotFound is the one answer that proves an id is free.
func IsNotFound(err error) bool {
	ref, ok := err.(Refusal)
	return ok && ref.Code == errNoTask.Code && ref.Status == errNoTask.Status
}

// BadSecret is the 403 a wrong task secret gets. It says nothing about whether
// the task exists — the task is looked up first, so a caller with a bad secret
// has already been told the id is real, which is the Swift app's order and is
// not a leak: holding an id is not holding a capability.
func BadSecret() Refusal { return errBadSecre }

// StoreError is a store failure said as the refusal that fits it. A store
// that was busy — another writer held it past busy_timeout — is contended,
// not broken, and a caller told 503 `orchestrator_store_busy` with a
// Retry-After knows to try again; a write that lost a compare-and-set is a
// 409 `stale_write`, because what it decided was about a row that has since
// changed (D08, G13, G16).
func StoreError(err error) error {
	var ref Refusal
	switch {
	case errors.As(err, &ref):
		return ref
	case errors.Is(err, ledger.ErrNoTask):
		return NotFoundTask()
	case errors.Is(err, receipt.ErrBusy):
		return RefuseWith(http.StatusServiceUnavailable, "orchestrator_store_busy",
			"Another writer held the broker's store longer than this one waits; nothing was changed. Retry.",
			map[string]any{"retry_after": 1, "cause": err.Error()})
	case errors.Is(err, ledger.ErrConflict):
		return RefuseWith(http.StatusConflict, "stale_write",
			"The task changed while this write was being decided; nothing was written. Read it again and retry.",
			map[string]any{"cause": err.Error()})
	}
	return StoreUnavailable(err)
}

// StoreUnavailable is a store that did not answer, said as the Swift app says
// it. It is never an empty answer: "I could not read the tasks" and "there
// are no tasks" are different sentences, and a phone told the second when the
// first was true tells its person their work is gone.
func StoreUnavailable(err error) Refusal {
	return RefuseWith(http.StatusServiceUnavailable, "orchestrator_store_unavailable",
		"The broker's store could not be read; nothing was changed.",
		map[string]any{"cause": err.Error()})
}

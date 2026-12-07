package daemonports

import (
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// WriteBrokerError writes a broker refusal or an internal failure.
func WriteBrokerError(w http.ResponseWriter, err error) { writeBrokerError(w, err) }

// WriteActionRefusal encodes a refusal from a Session action or lookup.
func WriteActionRefusal(w http.ResponseWriter, err error) { writeActionRefusal(w, err) }

// WorkKey reads and validates a request's work receipt key.
func WorkKey(w http.ResponseWriter, r *http.Request, principal string) (store.ReceiptKey, bool) {
	return workKey(w, r, principal)
}

// ClaimReceipt claims a durable request, or returns its existing answer.
func ClaimReceipt(st *store.Store, w http.ResponseWriter, r *http.Request, k store.ReceiptKey, digest string,
	p store.ReceiptPolicy, mismatch string) (*store.ReceiptAnswer, bool) {
	return httptransport.ClaimReceipt(st, w, r, k, digest, p, mismatch)
}

// ExecutionFingerprint pins a Session to the execution observed in its row.
func ExecutionFingerprint(item session.Session) string {
	return executionFingerprint(item, liveOf(item))
}

// WireIcon projects a project icon into the shared HTTP contract.
func WireIcon(grid icon.Grid) *contract.Icon { return wireIcon(grid) }

// SessionVerbIs matches one method and verb without decoding a path separator.
func SessionVerbIs(r *http.Request, verb string, methods ...string) (string, bool) {
	return sessionVerbIs(r, verb, methods...)
}

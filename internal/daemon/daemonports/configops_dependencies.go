package daemonports

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// ReservedStateDirs names the legacy paths a writable state store must reject.
func ReservedStateDirs() []string { return httptransport.LegacyStateDirs() }

// ProductLanguage returns the language for daemon-authored copy.
func ProductLanguage(dir string) string {
	values, err := nextconfig.Open(dir).Read()
	if err != nil {
		return "en"
	}
	language, _ := values.String("product_language")
	return httptransport.ResolveProductLanguage(language)
}

// WriteSquadFailure maps catalog and settings errors to their shared HTTP response.
func WriteSquadFailure(w http.ResponseWriter, err error, read bool) {
	var conflict squadstore.SquadVersionConflict
	switch {
	case errors.As(err, &conflict):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(contract.SquadRefusal{
			Error: "version_conflict", Detail: "The settings changed; reload the current version.",
			CurrentVersion: conflict.Current})
	case errors.Is(err, squadstore.ErrSquadReceiptConflict):
		httptransport.WriteRefusal(w, http.StatusConflict, "idempotency_conflict", "That retry key already names a different write.")
	case errors.Is(err, squadstore.ErrSquadVersionContent):
		httptransport.WriteRefusal(w, http.StatusConflict, "definition_version_conflict", "That immutable version already has different content.")
	case errors.Is(err, squadstore.ErrSquadCapacityFull):
		httptransport.WriteRefusal(w, http.StatusInsufficientStorage, "capacity_full", "The squad store is full.")
	case errors.Is(err, receipt.ErrBusy):
		httptransport.WriteRefusal(w, http.StatusTooManyRequests, "busy", "Another writer held the store; retry.")
	case read:
		httptransport.WriteRefusal(w, http.StatusInternalServerError, "store_unreadable", "The squad store could not be read.")
	default:
		httptransport.WriteRefusal(w, http.StatusInternalServerError, "write_failed", "The squad change could not be saved.")
	}
}

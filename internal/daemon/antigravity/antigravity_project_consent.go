package antigravity

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/antigravityproject"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

const antigravityConsentBodyBytesLimit = capacity.AntigravityConsentRequestBytesLimit

// ProjectConsent handles status and changes after the transport authorizes the
// request and resolves its Project. The manager owns recovery and receipts.
func (s *Service) ProjectConsent(w http.ResponseWriter, r *http.Request, project string, receipt func([]byte) (actor, key, operation string), writeRefusal func(http.ResponseWriter, int, string, string)) (contract.AntigravityConsentStatus, bool) {
	var empty contract.AntigravityConsentStatus
	owner := s.antigravityProjectOwner.Load()
	if owner == nil {
		writeRefusal(w, 503, "antigravity_project_unavailable", "Antigravity consent is unavailable on this machine. Read its status again before changing it.")
		return empty, false
	}
	if r.Method == http.MethodGet {
		// Read even unknown-length bodies through a bounded reader; no chunked
		// request body may be mistaken for an empty read.
		b, e := io.ReadAll(io.LimitReader(r.Body, 1))
		if e != nil || len(b) != 0 {
			writeRefusal(w, 400, "bad_request", "An Antigravity consent read takes no body.")
			return empty, false
		}
		return antigravityConsentStatus(w, r, owner, project, writeRefusal)
	}

	key := r.Header.Get("Idempotency-Key")
	if len(key) == 0 || len(key) > usagestore.AntigravityConsentIdentityBytesLimit || strings.ContainsFunc(key, func(c rune) bool { return c < 33 || c > 126 }) {
		writeRefusal(w, 400, "bad_request", "Antigravity consent needs an Idempotency-Key of at most 128 visible ASCII bytes.")
		return empty, false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, antigravityConsentBodyBytesLimit+1))
	if err != nil || len(body) > antigravityConsentBodyBytesLimit {
		writeRefusal(w, 413, "antigravity_consent_body_too_large", "An Antigravity consent change is at most 4096 bytes.")
		return empty, false
	}
	var input contract.AntigravityConsentChange
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil || dec.Decode(new(any)) != io.EOF || input.Revision < 0 || input.Scope != antigravityproject.Scope || (input.Action != contract.AntigravityConsentChangeActionEnable && input.Action != contract.AntigravityConsentChangeActionDisable) {
		writeRefusal(w, 400, "bad_request", "Approve the displayed Antigravity consent scope and revision.")
		return empty, false
	}
	// Go's zero integer cannot distinguish an approved revision zero from a
	// missing/null required field. Require its actual presence on the wire.
	var required struct {
		Revision *int64 `json:"revision"`
	}
	if json.Unmarshal(body, &required) != nil || required.Revision == nil {
		writeRefusal(w, 400, "bad_request", "Approve the displayed Antigravity consent scope and revision.")
		return empty, false
	}
	canonical, _ := json.Marshal(input)
	actor, receiptKey, operation := receipt(canonical)
	switch input.Action {
	case contract.AntigravityConsentChangeActionEnable:
		p := input.Preview
		if p == nil || (p.BeforeDigest != "absent" && !antigravityConsentDigest(p.BeforeDigest)) || !antigravityConsentDigest(p.HelperDigest) || !antigravityConsentDigest(p.ManagedDigest) {
			writeRefusal(w, 400, "bad_request", "Approve the displayed Antigravity consent scope and revision.")
			return empty, false
		}
		// The coordinator validates this exact approved plan against the current
		// image, catalog and files, including recovery after a lost answer.
		_, err = owner.Enable(r.Context(), antigravityproject.Plan{ProjectRoot: project, Workspace: project, Revision: input.Revision, BeforeDigest: p.BeforeDigest, HelperDigest: p.HelperDigest, ManagedDigest: p.ManagedDigest}, actor, receiptKey, operation)
	case contract.AntigravityConsentChangeActionDisable:
		if input.Preview != nil {
			writeRefusal(w, 400, "bad_request", "Approve the displayed Antigravity consent scope and revision.")
			return empty, false
		}
		_, err = owner.Disable(r.Context(), project, input.Revision, actor, receiptKey, operation)
	}
	if err != nil {
		writeAntigravityConsentRefusal(w, err, writeRefusal)
		return empty, false
	}
	// Historical command answers never become the displayed current state.
	return antigravityConsentStatus(w, r, owner, project, writeRefusal)
}

func antigravityConsentStatus(w http.ResponseWriter, r *http.Request, owner *antigravityproject.Manager, project string, writeRefusal func(http.ResponseWriter, int, string, string)) (contract.AntigravityConsentStatus, bool) {
	out, err := owner.Status(r.Context(), project)
	if err != nil {
		writeAntigravityConsentRefusal(w, err, writeRefusal)
		return contract.AntigravityConsentStatus{}, false
	}
	return antigravityConsentWire(out), true
}

func antigravityConsentDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32 && strings.ToLower(s) == s
}
func antigravityConsentWire(s antigravityproject.Snapshot) contract.AntigravityConsentStatus {
	out := contract.AntigravityConsentStatus{Phase: contract.AntigravityConsentStatusPhase(s.Consent.Phase), Revision: s.Consent.Revision, Scope: antigravityproject.Scope, Hooks: contract.AntigravityConsentStatusHooks(s.Hooks), Reason: s.Reason}
	if p := s.Preview; p != nil {
		out.Preview = &contract.AntigravityConsentPreview{BeforeDigest: p.BeforeDigest, HelperDigest: p.HelperDigest, ManagedDigest: p.ManagedDigest}
	}
	return out
}
func writeAntigravityConsentRefusal(w http.ResponseWriter, err error, writeRefusal func(http.ResponseWriter, int, string, string)) {
	code, status := "antigravity_project_unavailable", 503
	var project antigravityproject.Error
	var consent usagestore.AntigravityConsentError
	if errors.As(err, &project) {
		code = string(project)
		status = 409
	}
	if errors.As(err, &consent) {
		code = string(consent)
		status = 409
		switch consent {
		case usagestore.AntigravityConsentBusy, usagestore.AntigravityConsentUnreadable, usagestore.AntigravityConsentWriteFailed:
			status = 503
		case usagestore.AntigravityConsentCapacity:
			status = 429
		}
	}
	// Even a refused write may have prepared, installed or revoked. Readers must
	// refresh before describing effects, then retry only the same reviewed input.
	writeRefusal(w, status, code, "Read Antigravity consent again to check its current state. If an answer was lost, retry only the same approved change with the same key.")
}

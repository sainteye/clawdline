package daemon

import (
	"net/http"

	"strings"
	"testing"
)

// The address book is the orchestrator token's.
func TestTheAddressBookIsRefusedByName(t *testing.T) {
	s := intOrchServer(t)
	local, _ := intOrchTokens(t, s)
	rec := intOrchServe(s.Handler(), intOrchRequest(http.MethodGet, "/v1/orchestrator/sessions", "", local, "", ""))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "a wait can name") {
		t.Fatalf("address book without the token: %d %s", rec.Code, rec.Body)
	}
}

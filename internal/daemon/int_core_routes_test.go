package daemon

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
)

// On 2026-10-04 a console newer than its daemon said 「讀取失敗」 beside features
// the daemon simply lacked (docs/updates.md). A top-level route it lacked said
// 501 not_implemented, but a sub-route under one of the prefix handlers said
// 404 not_found — the same answer as a record that is not there. Both now say
// 501 and name the route, through the one helper the fallback uses.
func TestAnUnknownSubrouteNamesItselfLikeAnUnknownRoute(t *testing.T) {
	s := intSessNew(t)
	h := s.Handler()
	token, _ := intSessCredentials(t, s)
	for _, ask := range []struct{ method, path string }{
		{http.MethodGet, "/v1/a-route-nobody-has-written-yet"},
		{http.MethodGet, "/v1/work/nosuch"},
		{http.MethodGet, "/v1/work/v2/nosuch"},
		{http.MethodGet, "/v1/squad/nosuch"},
		{http.MethodPost, "/v1/squad-packages/nosuch"},
		{http.MethodGet, "/v1/push/nosuch"},
		{http.MethodGet, "/v1/auth/nosuch"},
		{http.MethodGet, "/v1/usage/nosuch"},
		{http.MethodGet, "/v1/orchestrator/waits/nosuch"},
		{http.MethodPost, "/v1/orchestrator/tasks/some-task/nosuch"},
		{http.MethodGet, "/v1/verifications"},
		{http.MethodPost, "/v1/verifications"},
		{http.MethodGet, "/v1/verifications/old-record"},
		{http.MethodDelete, "/v1/verifications/old-record"},
		{http.MethodPost, "/v1/verifications/old-record/notes"},
		{http.MethodPost, "/v1/verifications/old-record/criteria/0"},
		{http.MethodPost, "/v1/verifications/old-record/close"},
		{http.MethodPost, "/v1/orchestrator/tasks/some-task/verification-note"},
		{http.MethodGet, "/v1/places/some-place/nosuch"},
	} {
		rec := (intCoreCall{method: ask.method, path: ask.path, body: `{}`, headers: map[string]string{
			"Authorization": "Bearer " + token, "Content-Type": "application/json",
		}}).do(h)
		var refusal contract.Refusal
		_ = json.Unmarshal(rec.Body.Bytes(), &refusal)
		if rec.Code != http.StatusNotImplemented || refusal.Error != "not_implemented" || refusal.Route != ask.path {
			t.Errorf("%s %s answered %d: %s", ask.method, ask.path, rec.Code, rec.Body)
		}
	}
}

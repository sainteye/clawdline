package http

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/auth"
)

// These are existing sensitive route shapes, not an invented authorization
// policy. A spy immediately behind the real gate proves that refusal happens
// before a handler can read content or execute an operation. Each route also
// has an admitted control, so a broken fixture cannot look like protection.
func TestSecurityBoundaryStopsBeforeSensitiveHandlers(t *testing.T) {
	f, _ := newGateFixture(t)
	pending, err := f.g.auth.BeginPairing("synthetic pending browser")
	if err != nil || pending.ID == "" {
		t.Fatalf("begin pairing: %v", err)
	}
	id, revoked, err := f.g.auth.AddDevice("synthetic revoked browser", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.g.auth.Revoke(id); err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/v1/transcript?session=%254"},
		{http.MethodGet, "/v1/sessions/%254/documents/project/report.html"},
		{http.MethodGet, "/v1/artifacts/images/1a000000-0000-4000-8000-000000000001"},
		{http.MethodGet, "/v1/terminals/synthetic-terminal/history"},
		{http.MethodPost, "/v1/terminals/synthetic-terminal/input"},
		{http.MethodPost, "/v1/sessions/%254/send"},
	} {
		t.Run(route.method+route.path, func(t *testing.T) {
			reads, writes := 0, 0
			const content = "synthetic-private-content"
			backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					reads++
				} else {
					writes++
				}
				_, _ = w.Write([]byte(content))
			})
			h := f.g.wrapWithPolicies(testRoutePolicies(), backend)
			for _, scenario := range []struct {
				name, token, host, site string
				status                  int
			}{
				{"no credential", "", "", "", http.StatusUnauthorized},
				{"pending pairing is not a credential", pending.ID, "", "", http.StatusUnauthorized},
				{"invalid bearer", "synthetic-invalid-credential", "", "", http.StatusUnauthorized},
				{"revoked bearer", revoked, "", "", http.StatusUnauthorized},
				{"rebinding from loopback", f.send, "rebound.invalid:7757", "same-origin", http.StatusForbidden},
				{"loopback suffix is not loopback", f.send, "localhost.attacker.invalid:7757", "", http.StatusForbidden},
				{"cross-site fetch", f.send, "", "cross-site", http.StatusForbidden},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					reads, writes = 0, 0
					headers := map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": scenario.site}
					if scenario.token != "" {
						headers["Authorization"] = "Bearer " + scenario.token
					}
					rec := call{method: route.method, path: route.path, host: scenario.host, body: `{}`, headers: headers}.do(h)
					if rec.Code != scenario.status || reads != 0 || writes != 0 || strings.Contains(rec.Body.String(), content) {
						t.Fatalf("status=%d want=%d reads=%d writes=%d leaked=%v", rec.Code, scenario.status, reads, writes, strings.Contains(rec.Body.String(), content))
					}
				})
			}
			if route.method == http.MethodPost {
				for _, scenario := range []struct{ name, origin, site, media string }{
					{"cookie without origin", "", "", "application/json"},
					{"cookie from another port", "http://127.0.0.1:9999", "same-site", "application/json"},
					{"cookie from another host", "https://attacker.invalid", "", "application/json"},
					{"opaque origin", "null", "", "application/json"},
					{"same-site is not same-origin", "http://127.0.0.1:7757", "same-site", "application/json"},
					{"form post", "http://127.0.0.1:7757", "same-origin", "application/x-www-form-urlencoded"},
				} {
					t.Run(scenario.name, func(t *testing.T) {
						reads, writes = 0, 0
						want := http.StatusForbidden
						if scenario.media != "application/json" {
							want = http.StatusUnsupportedMediaType
						}
						rec := call{method: route.method, path: route.path, body: `{}`, headers: map[string]string{
							"Cookie": sessionCookie + "=" + f.send, "Origin": scenario.origin, "Sec-Fetch-Site": scenario.site, "Content-Type": scenario.media,
						}}.do(h)
						if rec.Code != want || reads != 0 || writes != 0 {
							t.Fatalf("status=%d want=%d reads=%d writes=%d", rec.Code, want, reads, writes)
						}
					})
				}
			}
			reads, writes = 0, 0
			rec := call{method: route.method, path: route.path, body: `{}`, headers: map[string]string{
				"Authorization": "Bearer " + f.send, "Content-Type": "application/json",
			}}.do(h)
			if rec.Code != http.StatusOK || rec.Body.String() != content || reads+writes != 1 {
				t.Fatalf("admitted control: status=%d reads=%d writes=%d", rec.Code, reads, writes)
			}
		})
	}
}

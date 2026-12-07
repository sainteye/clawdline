package http

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
)

// The open health answers two things about the door and nothing about the
// machine: whether this asker is let in, and whether there is a password door.
func TestHealthAnswersTheDoor(t *testing.T) {
	f, _ := newGateFixture(t)
	s := &Server{cfg: config.Config{Dir: "/secret/state/dir", Port: 7757}}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", s.health)
	h := f.g.wrapWithPolicies(testRoutePolicies(), mux)
	read := func(headers map[string]string) contract.Health {
		t.Helper()
		rec := call{method: http.MethodGet, path: "/v1/health", headers: headers}.do(h)
		var got contract.Health
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("health: %d %s", rec.Code, rec.Body)
		}
		return got
	}
	if got := read(nil); got.Authed || got.Password {
		t.Fatalf("nobody, no password: %+v", got)
	}
	if got := read(map[string]string{"Cookie": "clawdline-next=not-a-token"}); got.Authed {
		t.Fatalf("a cookie that is not ours: %+v", got)
	}
	if got := read(map[string]string{"Cookie": "clawdline-next=" + f.read}); !got.Authed {
		t.Fatalf("a paired reader: %+v", got)
	}
	if err := f.g.auth.SetPassword("correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	if got := read(nil); got.Authed || !got.Password {
		t.Fatalf("a password door, and nobody through it: %+v", got)
	}
}

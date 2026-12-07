package daemon

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/auth"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Legacy callers still issue a Read+Send credential when they only name Read.
func TestEveryPairedDeviceCanSend(t *testing.T) {
	p := intProvWaitingPane("%4", "")
	s := intProvPaneServer(t, p)
	local, _, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	authority := httptransport.GateForConfig(s.cfg, httptransport.GateOptions{}).Authority()
	_, sender, err := authority.AddDevice("sender", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	_, legacyReader, err := authority.AddDevice("legacy reader", auth.NewCaps(auth.Read), false)
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	check := func(when string) {
		t.Helper()
		for i, token := range []string{legacyReader, sender, local} {
			rec := intProvCall{path: "/v1/sessions/%254/send", body: `{"text":"check the fixture"}`,
				headers: map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json",
					"Idempotency-Key": httptransport.RequestID()}}.intProvDo(h)
			if rec.Code != http.StatusOK {
				t.Errorf("%s: credential %d answered %d %s", when, i, rec.Code, rec.Body)
			}
		}
	}
	check("no config.json")
	if err := os.WriteFile(filepath.Join(s.cfg.Dir, "config.json"), []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	check("config.json unreadable")
	if len(p.intProvDone()) != 6 {
		t.Fatalf("paired sends reached the terminal %d times, want 6", len(p.intProvDone()))
	}
	if err := os.Remove(filepath.Join(s.cfg.Dir, "config.json")); err != nil {
		t.Fatal(err)
	}
	rec := intProvCall{path: "/v1/settings", body: `{"remote_write":true}`,
		headers: map[string]string{"Authorization": "Bearer " + local, "Content-Type": "application/json"}}.intProvDo(h)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "bad_request") {
		t.Fatalf("legacy device switch answered %d %s", rec.Code, rec.Body)
	}
}

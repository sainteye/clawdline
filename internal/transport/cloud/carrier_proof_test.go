package cloud

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	cloudterminal "github.com/sainteye/clawdline/internal/transport/cloud/terminal"
)

func TestTerminalAuthorityConsultsWiredTerminalIngressProof(t *testing.T) {
	viewer, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	file := nextconfig.Open(t.TempDir())
	if _, err := file.Set(map[string]any{domaincloud.KeyEnabled: true}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": []adaptercloud.RosterDevice{{
			ID:        "viewer",
			PublicKey: base64.StdEncoding.EncodeToString(viewer.PublicKey()),
			Caps:      []string{"read_transcript"},
		}}})
	}))
	defer server.Close()
	l := &Link{
		identity:     cloudport.Identity{MachineID: "machine"},
		opts:         LinkOptions{Now: time.Now},
		readSettings: testReadSettingsFile(file),
		settings:     cloudport.Settings{Enabled: true},
		roster:       wrapTestRoster(adaptercloud.NewRoster(server.URL, "credential", time.Now)),
	}
	termSvc := cloudterminal.New(l.TerminalHost())
	l.SetTerminalIngress(termSvc)

	if verdict, _ := l.accessPolicy().terminalAuthority("viewer", true); verdict != TerminalDenied {
		t.Fatalf("unauthenticated viewer verdict = %v, want TerminalDenied", verdict)
	}
	termSvc.Deliver(cloudport.TerminalInbound{Sender: "viewer", VerifiedKey: viewer.PublicKey()})
	if verdict, why := l.accessPolicy().terminalAuthority("viewer", true); verdict != TerminalAllowed {
		t.Fatalf("authenticated viewer verdict = %v (%s), want TerminalAllowed", verdict, why)
	}
}

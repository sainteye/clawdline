package cloudhttp

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type browserInviteLine struct {
	pairingOnlyLine
	invites *cloudtransport.BrowserInvites
}

func (l browserInviteLine) BrowserInvites() *cloudtransport.BrowserInvites { return l.invites }

func TestBrowserInviteRoutesUseTheLocalGate(t *testing.T) {
	f := newRouteHarness(t, New(Options{StateDir: t.TempDir()}))
	line := browserInviteLine{invites: &cloudtransport.BrowserInvites{
		Pinned: adaptercloud.NewPinnedStore(filepath.Join(f.dir, "pins")),
	}}
	httptransport.SetCloudLine(f.dir, line)
	t.Cleanup(func() { httptransport.SetCloudLine(f.dir, nil) })
	for _, path := range []string{"/v1/cloud/browser-invites", "/v1/cloud/browser-invites/invalid"} {
		if rec := f.do(http.MethodGet, path, f.phone, ""); rec.Code != http.StatusForbidden {
			t.Errorf("paired device reached %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	rec := f.do(http.MethodGet, "/v1/cloud/browser-invites", f.local, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"invites":[]`) {
		t.Fatalf("local invite list: %d %s", rec.Code, rec.Body)
	}
}

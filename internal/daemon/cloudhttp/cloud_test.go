package cloudhttp

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func syntheticViewerPin(t *testing.T) *adaptercloud.PinnedStore {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pins := adaptercloud.NewPinnedStore(filepath.Join(t.TempDir(), "pins"))
	if err := pins.Pin("synthetic-account", domaincloud.PinnedDevice{DeviceID: "viewer", PublicKey: base64.StdEncoding.EncodeToString(pub)}); err != nil {
		t.Fatal(err)
	}
	return pins
}

func TestCloudViewerGrantRequiresTheMachineTokenAndRejectsRouterLocalBearer(t *testing.T) {
	svc := New(Options{StateDir: t.TempDir()})
	f := newRouteHarness(t, svc)
	pins := syntheticViewerPin(t)
	pair := &enrollment.Pairing{Pinned: pins}
	svc.SetEnrollment(&Enrollment{Pairing: pair})
	httptransport.SetCloudLine(f.dir, pairingOnlyLine{pairing: pair})
	t.Cleanup(func() { httptransport.SetCloudLine(f.dir, nil); svc.SetEnrollment(nil) })
	remote := f.phone
	path := "/v1/cloud/devices/grant"
	for _, token := range []string{"", remote} {
		got := f.do(http.MethodPost, path, token, `{"device":"viewer","scope":"operate"}`)
		if got.Code != 401 && got.Code != 403 {
			t.Fatalf("remote grant: %d %s", got.Code, got.Body)
		}
	}
	for _, scope := range []string{domaincloud.ScopeReadOnly, domaincloud.ScopeOperate} {
		got := f.do(http.MethodPost, path, f.local, `{"device":"viewer","scope":"`+scope+`"}`)
		if got.Code != 200 {
			t.Fatalf("local grant: %d %s", got.Code, got.Body)
		}
		if actual, err := pins.ViewerScope("viewer"); err != nil || actual != scope {
			t.Fatalf("grant: %q %v", actual, err)
		}
	}
	// The Cloud router holds the local bearer but is still a remote viewer.
	router := cloudtransport.Router{Handler: f.handler, Authorize: cloudtransport.LocalAuthorizer(f.local, "")}
	for _, path := range []string{path, "/v1/cloud/pairing", "/v1/cloud/pairing/offer", "/v1/cloud/devices/revoke"} {
		res, err := router.Do(context.Background(), cloudops.LocalRequest{Method: "POST", Path: path, Viewer: "viewer", Body: []byte(`{"device":"viewer","scope":"operate","offer":"synthetic"}`)})
		if err != nil || res.Status != 403 {
			t.Fatalf("Cloud management %s: %d %s %v", path, res.Status, res.Body, err)
		}
	}
	if got := f.do(http.MethodPost, path, f.local, `{"device":"missing","scope":"operate"}`); got.Code != 404 {
		t.Fatal(got.Code, got.Body)
	}
	if got := f.do(http.MethodPost, path, f.local, `{"device":"viewer","scope":"admin"}`); got.Code != 400 {
		t.Fatal(got.Code, got.Body)
	}
	pair.OnScopeChange = func(string) error { return errors.New("synthetic sweep failed") }
	if got := f.do(http.MethodPost, path, f.local, `{"device":"viewer","scope":"readonly"}`); got.Code != 503 || !strings.Contains(got.Body.String(), "viewer_scope_applied_cleanup_failed") {
		t.Fatalf("partial grant: %d %s", got.Code, got.Body)
	}
	if scope, err := pins.ViewerScope("viewer"); err != nil || scope != domaincloud.ScopeReadOnly {
		t.Fatalf("partial grant elevated: %q %v", scope, err)
	}

}

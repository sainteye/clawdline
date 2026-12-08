package cloudhttp

import (
	"crypto/ed25519"
	"encoding/base64"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"

	"io/fs"

	"net/http"

	"os"
	"path/filepath"
	"reflect"

	"strings"
	"testing"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/productcopy"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func cloudDiskSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[path] = string(b)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCloudUpdateUnavailableRejectsManagementWithoutDiskWrites(t *testing.T) {
	const message = "The Cloud connection is not available in this daemon."
	key := httptransport.FixedRefusalKey(message)
	if key == "" || productcopy.HTTPRefusalText("zh-Hant", key, message) == message {
		t.Fatal("Cloud update refusal must have English and Taiwan Traditional Chinese copy")
	}
	svc := New(Options{StateDir: t.TempDir()})
	f := newRouteHarness(t, svc)
	// Real durable pin/key stores, all synthetic and confined to this fixture.
	pins := adaptercloud.NewPinnedStore(filepath.Join(f.dir, "synthetic-pins"))
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pins.Pin("synthetic-account", domaincloud.PinnedDevice{DeviceID: "viewer", Scope: domaincloud.ScopeReadOnly, PublicKey: base64.StdEncoding.EncodeToString(pub)}); err != nil {
		t.Fatal(err)
	}
	keys, err := cloudkeys.Open(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := domaincloud.LoadOrCreateMasterSecret(keys, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.LoadOrCreateContentKey(nil); err != nil {
		t.Fatal(err)
	}
	baseline := cloudDiskSnapshot(t, f.dir)
	t.Cleanup(func() { httptransport.SetCloudLine(f.dir, nil); svc.SetEnrollment(nil) })
	// Even if enrollment was previously mounted, update-gate unavailability must
	// refuse every management route including identity pairing and browser invites.
	svc.SetEnrollment(&Enrollment{
		Pairing:  &enrollment.Pairing{Pinned: pins},
		Identity: &enrollment.IdentityPairing{Pinned: pins},
		Invites:  &enrollment.BrowserInvites{Pinned: pins},
	})
	for _, blocked := range []bool{false, true} {
		if blocked {
			httptransport.SetCloudUnavailable(f.dir)
		} else {
			httptransport.SetCloudLine(f.dir, nil)
		}
		for _, path := range []string{
			"/v1/cloud/pairing", "/v1/cloud/pairing/offer",
			"/v1/cloud/pairing/identity", "/v1/cloud/browser-invites",
			"/v1/cloud/devices/revoke", "/v1/cloud/devices/grant", "/v1/cloud/keys/rotate",
		} {
			got := f.do(http.MethodPost, path, f.local, `{"device":"viewer","scope":"operate","offer":"synthetic","confirm":true}`)
			wantStatus, wantCode := http.StatusConflict, "cloud_off"
			if blocked {
				wantStatus, wantCode = http.StatusServiceUnavailable, "cloud_runtime_unavailable"
			}
			if got.Code != wantStatus || !strings.Contains(got.Body.String(), wantCode) {
				t.Fatalf("blocked=%v %s: %d %s", blocked, path, got.Code, got.Body)
			}
			if !reflect.DeepEqual(baseline, cloudDiskSnapshot(t, f.dir)) {
				t.Fatalf("%s changed durable pins/journal/keys", path)
			}
			t.Logf("blocked=%v %s: HTTP %d code=%s disk unchanged", blocked, path, got.Code, wantCode)
		}
	}
	pair := &enrollment.Pairing{Pinned: pins}
	svc.SetEnrollment(&Enrollment{Pairing: pair})
	httptransport.SetCloudLine(f.dir, pairingOnlyLine{pairing: pair})
	// When content-key runtime is off (Rekey == nil), cloud.rekey_pending must
	// remain a known zero reading rather than Unmeasured.
	if reading := svc.CapacityMeasures()["cloud.rekey_pending"](); !reading.Known || reading.Used != 0 {
		t.Fatalf("rekey_pending with runtime disabled = %+v, want Known=true Used=0", reading)
	}
	got := f.do(http.MethodPost, "/v1/cloud/devices/grant", f.local, `{"device":"viewer","scope":"operate"}`)
	if got.Code != http.StatusOK {
		t.Fatalf("resumed grant: %d %s", got.Code, got.Body)
	}
	if scope, err := pins.ViewerScope("viewer"); err != nil || scope != domaincloud.ScopeOperate {
		t.Fatalf("resumed scope %s %v", scope, err)
	}
	if reflect.DeepEqual(baseline, cloudDiskSnapshot(t, f.dir)) {
		t.Fatal("resumed grant did not exercise durable mutation")
	}
}

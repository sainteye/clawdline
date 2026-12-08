package cloudwiring

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

func setupEnabledCloudDir(t *testing.T, apiURL string) (string, *cloudkeys.Files) {
	t.Helper()
	dir := t.TempDir()
	keys, err := cloudkeys.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := adaptercloud.NewIdentityStore(keys.Dir()).Save(adaptercloud.Identity{
		AccountID: "acct-1", MachineID: "mac-1", MachineCredential: "cred-1", APIBase: apiURL,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := nextconfig.Open(dir).Set(map[string]any{
		"cloud_enabled":   true,
		"cloud_relay_url": "ws://127.0.0.1:1/v1/connect",
		"cloud_api_base":  apiURL,
	}); err != nil {
		t.Fatal(err)
	}
	return dir, keys
}

func TestOpenLinkWiresSharedAuthorityAndFollowsCurrentEpoch(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": []any{}})
	}))
	t.Cleanup(api.Close)
	dir, keys := setupEnabledCloudDir(t, api.URL)

	viewer, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pins := adaptercloud.NewPinnedStore(keys.Dir())
	if err := pins.Pin("acct-1", domaincloud.PinnedDevice{
		DeviceID: "viewer-1", PublicKey: base64.StdEncoding.EncodeToString(viewer.PublicKey()),
		Scope: domaincloud.ScopeReadOnly, PairedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}

	link, set, err := OpenLink(cloudtransport.LinkOptions{
		Dir: dir, ContentKeyRuntime: true, Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !link.Enabled() || set == nil || set.Rekey == nil || set.Pairing == nil || set.Identity == nil || set.Invites == nil {
		t.Fatalf("OpenLink returned incomplete enrollment set: enabled=%v set=%+v", link.Enabled(), set)
	}

	// All enrollment components must share the exact same authority mutex,
	// generation counter, and registered roster deadline.
	if set.Pairing.Authority != &set.Rekey.Mu || set.Identity.Authority != &set.Rekey.Mu || set.Invites.Authority != &set.Rekey.Mu {
		t.Fatal("enrollment services do not share RekeyController.Mu")
	}
	if set.Pairing.Generation != &set.Rekey.Generation || set.Identity.Generation != &set.Rekey.Generation {
		t.Fatal("pairing services do not share RekeyController.Generation")
	}
	if set.Pairing.RevokeContent == nil {
		t.Fatal("Pairing.RevokeContent is nil under ContentKeyRuntime")
	}
	if set.Rekey.RosterDeadline != cloudtransport.CloudTerminalRosterDeadlineLimit*time.Second {
		t.Fatalf("RosterDeadline = %v, want %v", set.Rekey.RosterDeadline, cloudtransport.CloudTerminalRosterDeadlineLimit*time.Second)
	}

	// Revoking via Pairing must bump Rekey.Generation and rotate the live epoch
	// visible through Pairing/Identity/Invites ContentState readers.
	beforeState, err := set.Pairing.ContentState()
	if err != nil {
		t.Fatal(err)
	}
	beforeGen := set.Rekey.Generation.Load()
	changed, err := set.Pairing.Revoke("viewer-1")
	if err != nil || !changed {
		t.Fatalf("Pairing.Revoke = %v, %v", changed, err)
	}
	if set.Rekey.Generation.Load() <= beforeGen {
		t.Fatal("Pairing.Revoke did not bump Rekey.Generation")
	}
	afterPairing, err := set.Pairing.ContentState()
	if err != nil || afterPairing.Epoch != beforeState.Epoch+1 {
		t.Fatalf("Pairing.ContentState after revoke = %+v, %v (before epoch %d)", afterPairing, err, beforeState.Epoch)
	}
	afterIdentity, err := set.Identity.ContentState()
	if err != nil || afterIdentity.KeyID != afterPairing.KeyID {
		t.Fatalf("Identity.ContentState diverged: %+v vs %+v (%v)", afterIdentity, afterPairing, err)
	}
	afterInvites, err := set.Invites.ContentState()
	if err != nil || afterInvites.KeyID != afterPairing.KeyID {
		t.Fatalf("Invites.ContentState diverged: %+v vs %+v (%v)", afterInvites, afterPairing, err)
	}
}

func TestOpenLinkRejectsCustomOnContentEpoch(t *testing.T) {
	dir, _ := setupEnabledCloudDir(t, "http://127.0.0.1:1")
	_, _, err := OpenLink(cloudtransport.LinkOptions{
		Dir: dir, ContentKeyRuntime: true,
		OnContentEpoch: func(cloudport.RekeyHost) (func([]byte) error, func(domaincloud.RevocationIntent) error, *sync.Mutex) {
			return nil, nil, nil
		},
	})
	if err == nil {
		t.Fatal("OpenLink accepted a custom OnContentEpoch that would bypass enrollment authority wiring")
	}
}

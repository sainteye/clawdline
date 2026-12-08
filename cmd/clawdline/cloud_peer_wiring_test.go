package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon"
	"github.com/sainteye/clawdline/internal/daemon/cloudwiring"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestSyncCloudSubsystemsPreservesDisabledPeerContractAndWiresIngress(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	cfg := config.Config{Dir: dir}
	srv, cloudSvc, err := daemon.NewWithCloud(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	// 1. Disabled Link: syncCloudSubsystems keeps a disabled peer service mounted
	// so HTTP routes preserve their original 409/200 refusal contract and capacity
	// reports Known=true (zero usage) instead of Unmeasured.
	disabledLink, enroll, err := cloudwiring.OpenLink(cloudtransport.LinkOptions{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if disabledLink.Enabled() {
		t.Fatal("expected disabled link in empty temp dir")
	}
	httptransport.SetCloudLine(dir, disabledLink)
	t.Cleanup(func() { httptransport.SetCloudLine(dir, nil) })
	syncCloudSubsystems(disabledLink, enroll, cloudSvc, srv, nil)
	if watching, known := cloudSvc.MayHaveSessionViewer("sess-1", time.Minute); !known || watching {
		t.Fatalf("disabled Link MayHaveSessionViewer = (%v, %v), want (false, true)", watching, known)
	}
	if termR := cloudSvc.CapacityMeasures()[capacity.CloudTerminalConnections](); !termR.Known || termR.Used != 0 {
		t.Fatalf("disabled Link terminal connections reading = %+v, want Known=true Used=0", termR)
	}

	handler := srv.Handler()
	tokenRaw, err := os.ReadFile(filepath.Join(dir, "local-token"))
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(tokenRaw))
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	ctrl := do(http.MethodPost, "/v1/cloud/peer/control", `{"action":"status"}`)
	if ctrl.Code != http.StatusConflict || !strings.Contains(ctrl.Body.String(), "peer_control_refused") {
		t.Fatalf("disabled peer control = %d %s, want 409 peer_control_refused", ctrl.Code, ctrl.Body.String())
	}

	send := do(http.MethodPost, "/v1/cloud/peer/send", `{"request":{"request_id":"r1"},"body":"hi"}`)
	if send.Code != http.StatusOK || !strings.Contains(send.Body.String(), "peer_send_unavailable") {
		t.Fatalf("disabled peer send = %d %s, want 200 peer_send_unavailable", send.Code, send.Body.String())
	}

	measure := cloudSvc.CapacityMeasures()[capacity.CloudPeerIngress]
	reading := measure()
	if !reading.Known || reading.Used != 0 {
		t.Fatalf("disabled CloudPeerIngress = %+v, want Known=true Used=0", reading)
	}

	// 2. Enabled Link: syncCloudSubsystems must attach peerSvc via SetPeerIngress
	// so Link.Run starts the peer queues synchronously (removing SetPeerIngress
	// leaves reading.Note == "the Cloud peer line has no socket" and fails here).
	enabledDir := t.TempDir()
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"devices":[]}`))
	}))
	t.Cleanup(apiSrv.Close)
	keys, err := cloudkeys.Open(enabledDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := adaptercloud.NewIdentityStore(keys.Dir()).Save(adaptercloud.Identity{
		AccountID: "acct-1", MachineID: "mac-1", MachineCredential: "cred-1", APIBase: apiSrv.URL,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := nextconfig.Open(enabledDir).Set(map[string]any{
		"cloud_enabled": true, "cloud_relay_url": "ws://127.0.0.1:1/v1/connect", "cloud_api_base": apiSrv.URL,
	}); err != nil {
		t.Fatal(err)
	}
	enabledLink, enabledEnroll, err := cloudwiring.OpenLink(cloudtransport.LinkOptions{Dir: enabledDir})
	if err != nil {
		t.Fatal(err)
	}
	if !enabledLink.Enabled() {
		t.Fatal("expected enabled link")
	}
	httptransport.SetCloudLine(dir, enabledLink)
	syncCloudSubsystems(enabledLink, enabledEnroll, cloudSvc, srv, nil)
	if watching, known := cloudSvc.MayHaveSessionViewer("sess-1", time.Minute); !known || !watching {
		t.Fatalf("enabled disconnected Link MayHaveSessionViewer = (%v, %v), want (true, true)", watching, known)
	}
	if taskR := cloudSvc.CapacityMeasures()[capacity.CloudTaskListReread](); !taskR.Known {
		t.Fatalf("enabled Link task list reading = %+v, want Known=true", taskR)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = enabledLink.Run(ctx)
	}()
	deadline := time.Now().Add(3 * time.Second)
	active := false
	for time.Now().Before(deadline) {
		r := measure()
		if r.Known && r.Note == "" {
			active = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if !active {
		t.Fatalf("Link.Run did not start peer ingress attached by syncCloudSubsystems; last reading = %+v", measure())
	}
}

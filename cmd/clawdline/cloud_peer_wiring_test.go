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
	// Reload handover (service cleared while Link remains registered) must report
	// the replacement note, distinct from CloudRuntimeBlocked.
	cloudSvc.SetTerminalService(nil)
	if r := cloudSvc.CapacityMeasures()[capacity.CloudTerminalConnections](); r.Known || !strings.Contains(r.Err, "replaced") {
		t.Fatalf("reloading terminal capacity = %+v, want Unmeasured with replacement note", r)
	}
	syncCloudSubsystems(disabledLink, enroll, cloudSvc, srv, nil)
	// Update-blocked sentinel overrides any mounted terminal reader.
	httptransport.SetCloudUnavailable(dir)
	if r := cloudSvc.CapacityMeasures()[capacity.CloudTerminalConnections](); r.Known || !strings.Contains(r.Err, "does not report") {
		t.Fatalf("blocked terminal capacity = %+v, want Unmeasured sentinel note", r)
	}
	httptransport.SetCloudLine(dir, disabledLink)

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
	if watching, known := cloudSvc.MayHaveSessionViewer("sess-1", time.Minute); watching || known {
		t.Fatalf("enabled disconnected Link MayHaveSessionViewer = (%v, %v), want unknown viewer evidence", watching, known)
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
	termIngress := cloudSvc.CapacityMeasures()[capacity.CloudTerminalIngress]
	deadline := time.Now().Add(3 * time.Second)
	peerActive, termActive := false, false
	for time.Now().Before(deadline) {
		if r := measure(); r.Known && r.Note == "" {
			peerActive = true
		}
		if r := termIngress(); r.Known && r.Note == "" {
			termActive = true
		}
		if peerActive && termActive {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if !peerActive {
		t.Fatalf("Link.Run did not start peer ingress attached by syncCloudSubsystems; last reading = %+v", measure())
	}
	if !termActive {
		t.Fatalf("Link.Run did not start terminal ingress attached by syncCloudSubsystems; last reading = %+v", termIngress())
	}
}

func TestSyncCloudSubsystemsWiresSharedPublisherForTaskListSignal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	srv, cloudSvc, err := daemon.NewWithCloud(config.Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"devices":[]}`))
	}))
	t.Cleanup(apiSrv.Close)

	keys, err := cloudkeys.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := adaptercloud.NewIdentityStore(keys.Dir()).Save(adaptercloud.Identity{
		AccountID: "acct-tasklist", MachineID: "mac-tasklist", MachineCredential: "cred-tasklist", APIBase: apiSrv.URL,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := nextconfig.Open(dir).Set(map[string]any{
		"cloud_enabled": true, "cloud_relay_url": "ws://127.0.0.1:1/v1/connect", "cloud_api_base": apiSrv.URL,
	}); err != nil {
		t.Fatal(err)
	}

	link, enroll, err := cloudwiring.OpenLink(cloudtransport.LinkOptions{
		Dir:     dir,
		Handler: srv.Handler(),
		Now:     time.Now,
	})
	if err != nil || link.OpenFailure() != nil {
		t.Fatalf("OpenLink err=%v openFailure=%v", err, link.OpenFailure())
	}
	httptransport.SetCloudLine(dir, link)
	t.Cleanup(func() { httptransport.SetCloudLine(dir, nil) })

	syncCloudSubsystems(link, enroll, cloudSvc, srv, func(string, ...any) {})

	// Clearing the publish service drops CloudTaskListReread to Unmeasured; re-syncing
	// restores it and routes TaskListChanged through the wired Publisher instance.
	if r := cloudSvc.CapacityMeasures()[capacity.CloudTaskListReread](); !r.Known {
		t.Fatalf("CloudTaskListReread should be Known after syncCloudSubsystems; got %+v", r)
	}
	cloudSvc.TaskListChanged()
	cloudSvc.SetPublishService(nil)
	if r := cloudSvc.CapacityMeasures()[capacity.CloudTaskListReread](); r.Known {
		t.Fatalf("CloudTaskListReread should be Unmeasured after SetPublishService(nil); got %+v", r)
	}
	syncCloudSubsystems(link, enroll, cloudSvc, srv, func(string, ...any) {})
	cloudSvc.TaskListChanged()
	if r := cloudSvc.CapacityMeasures()[capacity.CloudTaskListReread](); !r.Known {
		t.Fatalf("CloudTaskListReread should be Known after re-sync; got %+v", r)
	}
}

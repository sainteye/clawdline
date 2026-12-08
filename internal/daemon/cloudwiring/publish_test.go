package cloudwiring

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	cloudterminal "github.com/sainteye/clawdline/internal/transport/cloud/terminal"
)

func TestNewPublisherWiresHostAndIngressToLink(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": []any{}})
	}))
	t.Cleanup(api.Close)
	dir, _ := setupEnabledCloudDir(t, api.URL)

	link, _, err := OpenLink(cloudtransport.LinkOptions{
		Dir: dir, Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	pub := NewPublisher(link)
	if pub == nil {
		t.Fatal("NewPublisher returned nil for enabled signed-in Link")
	}
	if pub.MachineID != "mac-1" {
		t.Fatalf("MachineID = %q, want mac-1", pub.MachineID)
	}
	if pub.Publish == nil || pub.ConnectionState == nil || pub.WatchesTerminal == nil || pub.DirectWatching == nil || pub.OperationAccess == nil {
		t.Fatal("NewPublisher omitted required live PublishHost callbacks")
	}
	if pub.ProbeAckTimeout != cloudterminal.CloudTerminalDirectAckSecondsLimit*time.Second {
		t.Fatalf("ProbeAckTimeout = %v, want %v", pub.ProbeAckTimeout, cloudterminal.CloudTerminalDirectAckSecondsLimit*time.Second)
	}
	if !pub.ReadContentV1 {
		t.Fatal("wired Link should advertise ReadContentV1=true")
	}
	// Disabled/unconfigured link returns nil publisher.
	disabledLink, _, err := OpenLink(cloudtransport.LinkOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if NewPublisher(disabledLink) != nil {
		t.Fatal("NewPublisher returned non-nil for disabled Link")
	}
	// Signed-in Link whose Open failed (environment mismatch) must also return nil publisher.
	brokenDir, _ := setupEnabledCloudDir(t, api.URL)
	if _, err := nextconfig.Open(brokenDir).Set(map[string]any{"cloud_api_base": "https://other.example"}); err != nil {
		t.Fatal(err)
	}
	brokenLink, _, err := OpenLink(cloudtransport.LinkOptions{Dir: brokenDir, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	if brokenLink.OpenFailure() == nil {
		t.Fatal("expected OpenFailure for mismatched environment")
	}
	if NewPublisher(brokenLink) != nil {
		t.Fatal("NewPublisher returned non-nil for Link with OpenFailure")
	}
	// TaskListReading reports known zero before first read.
	if reading := pub.TaskListReading(); !reading.Known || reading.Used != 0 {
		t.Fatalf("initial TaskListReading = %+v, want Known=true Used=0", reading)
	}
	// Verify Link delegates RestateContentKey through SetPublishIngress.
	stub := &stubPublishIngress{}
	link.SetPublishIngress(stub)
	link.RekeyHost().RestateContentKey()
	if stub.restated != 1 {
		t.Fatalf("RestateContentKey delegated %d times, want 1", stub.restated)
	}
	// Attaching real Publisher lets Link delegate cleanly.
	link.SetPublishIngress(pub)
	if _, refusal := pub.Snapshot(context.Background()); refusal == nil || refusal.Code != "cloud_starting" {
		t.Fatalf("stopped Snapshot refusal = %+v, want cloud_starting", refusal)
	}
}

type stubPublishIngress struct {
	cloudport.PublishIngress
	restated int
}

func (s *stubPublishIngress) RestateContentKey() { s.restated++ }

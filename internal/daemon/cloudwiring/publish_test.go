package cloudwiring

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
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
	// Disabled/unconfigured link returns nil publisher.
	disabledLink, _, err := OpenLink(cloudtransport.LinkOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if NewPublisher(disabledLink) != nil {
		t.Fatal("NewPublisher returned non-nil for disabled Link")
	}
	// TaskListReading reports known zero before first read.
	if reading := pub.TaskListReading(); !reading.Known || reading.Used != 0 {
		t.Fatalf("initial TaskListReading = %+v, want Known=true Used=0", reading)
	}
	// Attaching to Link via SetPublishIngress lets Link delegate safely.
	link.SetPublishIngress(pub)
	if _, refusal := pub.Snapshot(context.Background()); refusal == nil || refusal.Code != "cloud_starting" {
		t.Fatalf("stopped Snapshot refusal = %+v, want cloud_starting", refusal)
	}
}

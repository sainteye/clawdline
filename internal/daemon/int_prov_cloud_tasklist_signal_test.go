package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/cloudhttp"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

type intProvPublishStub struct {
	told int
}

func (p *intProvPublishStub) TaskListChanged()                                          { p.told++ }
func (p *intProvPublishStub) TaskListReading() capacity.Reading                         { return capacity.Reading{Known: true} }
func (p *intProvPublishStub) SessionViewer(string, time.Duration) (bool, bool)          { return false, true }
func (p *intProvPublishStub) ProbeSessionViewer(context.Context, string, time.Duration) {}

// The broker's signal reaches the wired Cloud publish service, and a daemon
// with no wired publisher is a safe no-op.
func TestTheTaskListSignalReachesTheCloudLine(t *testing.T) {
	dir := t.TempDir()
	s := intProvNew(t, config.Config{Dir: dir})

	// No publisher wired: the broker's call is a no-op, not a panic.
	noteTaskListChanged(s)

	cloudSvc := cloudhttp.New(cloudhttp.Options{StateDir: dir})
	s.ext.cloudPublish = cloudSvc
	noteTaskListChanged(s)

	pub := &intProvPublishStub{}
	cloudSvc.SetPublishService(pub)
	t.Cleanup(func() { cloudSvc.SetPublishService(nil) })
	noteTaskListChanged(s)
	noteTaskListChanged(s)
	if pub.told != 2 {
		t.Errorf("the publisher was told %d times, want 2", pub.told)
	}

	// Another machine's daemon is isolated from this one's publisher.
	other := intProvNew(t, config.Config{})
	noteTaskListChanged(other)
	if pub.told != 2 {
		t.Errorf("a second daemon's write was told to this publisher: %d", pub.told)
	}
}

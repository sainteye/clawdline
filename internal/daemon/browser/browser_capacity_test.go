package browser

import (
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func TestBrowserCloseReceiptUsageIsUnknownUntilMeasured(t *testing.T) {
	s := newTestBrowser(t)
	measures := s.CapacityMeasures()
	for name := range measures {
		if area := capacity.AreaOf(name); area != "browser" {
			t.Errorf("%s belongs to %q, want browser", name, area)
		}
	}
	for _, name := range []string{capacity.BrowserCloseReceipts, capacity.BrowserCloseReceiptBytes} {
		reading := measures[name]()
		var entry capacity.Entry
		for _, e := range capacity.Register() {
			if e.Name == name {
				entry = e
				break
			}
		}
		st, _ := capacity.NewTracker().Observe(capacity.Resolved{Entry: entry, Limit: entry.Limit}, reading, time.Now())
		if reading.Known || st.State != capacity.Unknown {
			t.Fatalf("unmeasured %s appeared empty: %+v %+v", name, reading, st)
		}
	}
}

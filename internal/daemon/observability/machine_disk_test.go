package observability

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func TestMachineStorageUnknownAndZeroAreDifferent(t *testing.T) {
	now := time.Unix(1234, 0)
	if disk := machineDiskFromCapacity(nil, time.Time{}, false); disk.Known || disk.At != 0 {
		t.Fatalf("missing capacity pass looks measured: %+v", disk)
	}
	rows := []capacity.Status{{Resolved: capacity.Resolved{Entry: capacity.Entry{Name: capacity.StoreDB}},
		Reading: capacity.Reading{Known: true, HasDiskFree: true, DiskFree: 0}}}
	if disk := machineDiskFromCapacity(rows, now, false); !disk.Known || disk.FreeBytes != 0 || disk.At != 1234 {
		t.Fatalf("zero free bytes was lost: %+v", disk)
	}
	if body, err := json.Marshal(machineDiskFromCapacity(rows, now, false)); err != nil || !strings.Contains(string(body), `"free_bytes":0`) {
		t.Fatalf("zero free bytes disappeared from JSON: %s, %v", body, err)
	}
	if disk := machineDiskFromCapacity(rows, now, true); disk.Known {
		t.Fatalf("stalled beat looks current: %+v", disk)
	}
	rows[0].Reading.HasDiskFree = false
	if disk := machineDiskFromCapacity(rows, now, false); disk.Known {
		t.Fatalf("failed statfs looks measured: %+v", disk)
	}
}

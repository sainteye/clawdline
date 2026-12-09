package resourcesvc

import (
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
)

func TestEnableFailsWhenResourceStoreIncomplete(t *testing.T) {
	t.Run("unwired store callback", func(t *testing.T) {
		svc := &Service{FS: brokerfs.Resources{}}
		if err := svc.Enable(t.TempDir()); err == nil {
			t.Fatal("expected error when store callback is nil")
		}
		if svc.Managed != nil {
			t.Fatal("expected Managed service to remain nil (fenced) when store callback is nil")
		}
	})
	t.Run("partial store repos", func(t *testing.T) {
		svc := &Service{
			FS:    brokerfs.Resources{},
			store: func() Store { return Store{} },
		}
		if err := svc.Enable(t.TempDir()); err == nil {
			t.Fatal("expected error when receipts/resources store is nil")
		}
		if svc.Managed != nil {
			t.Fatal("expected Managed service to remain nil (fenced) when store repos are incomplete")
		}
	})
}

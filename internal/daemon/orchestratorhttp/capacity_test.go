package orchestratorhttp

import (
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func TestBrokerAndResourceMeasuresCoverTheirRegisteredRows(t *testing.T) {
	broker := moduleBroker(t)
	svc := New(Runtime{Broker: broker, Store: broker.Ledger.Store.Events.(*store.Store), StateDir: broker.Ledger.Dir})
	for area, measures := range map[string]map[string]func() capacity.Reading{
		"broker":    svc.BrokerCapacityMeasures(),
		"resources": svc.ResourcesCapacityMeasures(),
	} {
		for _, entry := range capacity.Register() {
			if capacity.AreaOf(entry.Name) == area && measures[entry.Name] == nil {
				t.Errorf("no reading for %s", entry.Name)
			}
		}
		for name, measure := range measures {
			if got := capacity.AreaOf(name); got != area {
				t.Errorf("%s belongs to %s, measured under %s", name, got, area)
			}
			_ = measure()
		}
	}
}

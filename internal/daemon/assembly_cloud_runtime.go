package daemon

import (
	"context"
	"sort"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

// CloudBroker shares the daemon's durable broker with Cloud and remote work.
func (part *productAssembly) CloudBroker() *orchestrator.Broker { s := part.server; return s.broker }

// CloudVersion returns the version announced to the Cloud control plane.
func (part *productAssembly) CloudVersion() string { s := part.server; return s.Version() }

// CloudAssistantInstalled uses the same installed-assistant check as quotas.
func (part *productAssembly) CloudAssistantInstalled(assistant string, now time.Time) bool {
	s := part.server
	return s.quotaReader().Quota(assistant, now).Installed
}

// CloudFreshReading scans for a current execution on behalf of remote work.
func (part *productAssembly) CloudFreshReading(ctx context.Context) session.Inventory {
	s := part.server
	return s.freshReading(ctx)
}

// CloudObserveExecutions records the same execution pins as the Session list.
func (part *productAssembly) CloudObserveExecutions(ctx context.Context, inventory session.Inventory, items []session.Session) map[string]string {
	s := part.server
	lives := make([]ownrecords.Live, 0, len(items))
	for _, item := range items {
		lives = append(lives, daemonports.SessionLive(item))
	}
	return s.observeExecutions(ctx, inventory, items, lives)
}

// CloudInventory projects the daemon's dispatch catalog and Console Session rows.
func (part *productAssembly) CloudInventory(ctx context.Context) (projects, sessions any, assistants []contract.StartAssistant) {
	s := part.server
	inventory := s.freshReading(ctx)
	catalog := s.workV2Projects(ctx)
	ordered := make([]workv2.ProjectWire, 0, len(catalog))
	for _, project := range catalog {
		ordered = append(ordered, project)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	return ordered, s.sessionsPayloadFrom(ctx, inventory), s.availableAssistants()
}

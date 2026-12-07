package http

import (
	"context"
	"sort"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

// CloudBroker shares the daemon's durable broker with Cloud and remote work.
func (s *Server) CloudBroker() *orchestrator.Broker { return s.broker }

// CloudVersion returns the version announced to the Cloud control plane.
func (s *Server) CloudVersion() string { return s.version }

// CloudAssistantInstalled uses the same installed-assistant check as quotas.
func (s *Server) CloudAssistantInstalled(assistant string, now time.Time) bool {
	return s.quotaReader().Quota(assistant, now).Installed
}

// CloudFreshReading scans for a current execution on behalf of remote work.
func (s *Server) CloudFreshReading(ctx context.Context) session.Inventory { return s.freshReading(ctx) }

// CloudObserveExecutions records the same execution pins as the Session list.
func (s *Server) CloudObserveExecutions(ctx context.Context, inventory session.Inventory, items []session.Session) map[string]string {
	lives := make([]ownrecords.Live, 0, len(items))
	for _, item := range items {
		lives = append(lives, liveOf(item))
	}
	return s.observeExecutions(ctx, inventory, items, lives)
}

// CloudInventory projects the daemon's dispatch catalog and Console Session rows.
func (s *Server) CloudInventory(ctx context.Context) (projects, sessions any, assistants []contract.StartAssistant) {
	inventory := s.freshReading(ctx)
	catalog := s.workV2Projects(ctx)
	ordered := make([]workv2.ProjectWire, 0, len(catalog))
	for _, project := range catalog {
		ordered = append(ordered, project)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	return ordered, s.sessionsPayloadFrom(ctx, inventory), s.availableAssistants()
}

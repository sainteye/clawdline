package daemon

import (
	"context"
	"sort"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

// CloudAssistantInstalled uses the same installed-assistant check as quotas.
func CloudAssistantInstalled(s *Server, assistant string, now time.Time) bool {
	return quotaReader(s).Quota(assistant, now).Installed
}

// CloudObserveExecutions records the same execution pins as the Session list.
func CloudObserveExecutions(s *Server, ctx context.Context, inventory session.Inventory, items []session.Session) map[string]string {
	lives := make([]ownrecords.Live, 0, len(items))
	for _, item := range items {
		lives = append(lives, daemonports.SessionLive(item))
	}
	return observeExecutions(s, ctx, inventory, items, lives)
}

// CloudInventory projects the daemon's dispatch catalog and Console Session rows.
func CloudInventory(s *Server, ctx context.Context) (projects, sessions any, assistants []contract.StartAssistant) {
	inventory := s.freshReading(ctx)
	catalog := workV2Projects(s, ctx)
	ordered := make([]workv2.ProjectWire, 0, len(catalog))
	for _, project := range catalog {
		ordered = append(ordered, project)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	return ordered, sessionsPayloadFrom(s, ctx, inventory), availableAssistants(s)
}

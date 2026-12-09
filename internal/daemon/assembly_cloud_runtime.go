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

// cloudAssistantInstalled uses the same installed-assistant check as quotas.
func (a *configCloudAssembly) cloudAssistantInstalled(assistant string, now time.Time) bool {
	return a.integrations.quotaReader().Quota(assistant, now).Installed
}

// cloudObserveExecutions records the same execution pins as the Session list.
func (a *configCloudAssembly) cloudObserveExecutions(ctx context.Context, inventory session.Inventory, items []session.Session) map[string]string {
	lives := make([]ownrecords.Live, 0, len(items))
	for _, item := range items {
		lives = append(lives, daemonports.SessionLive(item))
	}
	return a.lifecycle.observeExecutions(ctx, inventory, items, lives)
}

// cloudInventory projects the daemon's dispatch catalog and Console Session rows.
func (a *configCloudAssembly) cloudInventory(ctx context.Context) (projects, sessions any, assistants []contract.StartAssistant) {
	inventory := a.host.sessionProviders().FreshReading(ctx)
	catalog := a.projects.workV2Projects(ctx)
	ordered := make([]workv2.ProjectWire, 0, len(catalog))
	for _, project := range catalog {
		ordered = append(ordered, project)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	return ordered, a.sessions.payloadFrom(ctx, inventory), a.projects.availableAssistants()
}

package projectassistants

import (
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/projectsops"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *botHTTP) registeredProjectLabels(ids []string) map[string]string {
	if len(ids) == 0 {
		return nil
	}
	wanted := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" {
			wanted[id] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	rows, _, err := s.projectRegistry().Snapshot()
	if err != nil || len(rows) == 0 || int64(len(rows)) > httptransport.CapacityLimit(capacity.PlacesRegistered) {
		return nil
	}
	labels := make(map[string]string, len(wanted))
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		id := projects.PlaceID(row.Path)
		if seen[id] {
			return nil
		}
		seen[id] = true
		if _, ok := wanted[id]; !ok {
			continue
		}
		label := s.icons.Label(row.Path)
		if strings.TrimSpace(label) == "" {
			label = filepath.Base(row.Path)
		}
		if !projectsops.ValidProjectLabel(label) {
			return nil
		}
		labels[id] = label
	}
	return labels
}

func (h *projectAssistantHTTP) projectLabelsFor(ids []string) map[string]string {
	if h.options.ProjectLabels == nil || len(ids) == 0 {
		return nil
	}
	return h.options.ProjectLabels(ids)
}

func collectSummaryProjectIDs(items []pa.BotSummary) []string {
	var ids []string
	seen := make(map[string]struct{})
	for _, item := range items {
		scope := item.Bot.Project
		if scope.Kind == pa.PersonalWorkspace || scope.ProjectID == "" {
			continue
		}
		if _, ok := seen[scope.ProjectID]; ok {
			continue
		}
		seen[scope.ProjectID] = struct{}{}
		ids = append(ids, scope.ProjectID)
	}
	return ids
}

func collectRosterFrameProjectIDs(changes []pa.RosterChange) []string {
	var ids []string
	seen := make(map[string]struct{})
	for _, change := range changes {
		if change.Summary == nil {
			continue
		}
		scope := change.Summary.Bot.Project
		if scope.Kind == pa.PersonalWorkspace || scope.ProjectID == "" {
			continue
		}
		if _, ok := seen[scope.ProjectID]; ok {
			continue
		}
		seen[scope.ProjectID] = struct{}{}
		ids = append(ids, scope.ProjectID)
	}
	return ids
}

func applyProjectLabel(summary *contract.ProjectAssistantBotSummary, labels map[string]string) {
	if summary == nil || len(labels) == 0 || summary.Bot.Project.Kind == contract.ProjectAssistantProjectKindPersonal || summary.Bot.Project.ProjectID == "" {
		return
	}
	if label := labels[summary.Bot.Project.ProjectID]; label != "" {
		summary.ProjectLabel = label
	}
}

func (h *projectAssistantHTTP) wireListResponse(page pa.BotPage) (contract.ProjectAssistantListResponse, error) {
	labels := h.projectLabelsFor(collectSummaryProjectIDs(page.Items))
	response := contract.ProjectAssistantListResponse{
		ContractVersion: pa.ContractVersion,
		Items:           make([]contract.ProjectAssistantBotSummary, len(page.Items)),
		Sources:         make([]contract.ProjectAssistantSourceStatus, len(page.Sources)),
		NextCursor:      page.NextCursor,
	}
	var err error
	for i, item := range page.Items {
		response.Items[i], err = paWireBotSummary(item)
		if err != nil {
			return contract.ProjectAssistantListResponse{}, err
		}
		applyProjectLabel(&response.Items[i], labels)
	}
	for i, source := range page.Sources {
		response.Sources[i], err = paWireSourceStatus(source)
		if err != nil {
			return contract.ProjectAssistantListResponse{}, err
		}
	}
	return response, nil
}

func (h *projectAssistantHTTP) wireRosterFrame(frame pa.RosterFrame) (contract.ProjectAssistantRosterFrame, error) {
	labels := h.projectLabelsFor(collectRosterFrameProjectIDs(frame.Changes))
	return paWireRosterFrame(frame, labels)
}

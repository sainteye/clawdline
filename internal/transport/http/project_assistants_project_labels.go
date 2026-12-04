package http

import (
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *Server) registeredProjectLabels() map[string]string {
	registry, err := s.readProjectRegistry()
	if err != nil || len(registry.Choices) == 0 {
		return nil
	}
	labels := make(map[string]string, len(registry.Choices))
	for _, choice := range registry.Choices {
		labels[choice.ID] = choice.Label
	}
	return labels
}

func (h *projectAssistantHTTP) projectLabels() map[string]string {
	if h.options.ProjectLabels == nil {
		return nil
	}
	return h.options.ProjectLabels()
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
	var labels map[string]string
	if len(page.Items) > 0 {
		labels = h.projectLabels()
	}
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
	var labels map[string]string
	if len(frame.Changes) > 0 {
		labels = h.projectLabels()
	}
	return paWireRosterFrame(frame, labels)
}

package projectassistants

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/productcopy"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *runtimeState) projectAssistantSharedSettings() projectassistantstore.SharedSettings {
	return projectassistantstore.SharedSettings{Dir: filepath.Join(s.cfg.Dir, "project-assistants")}
}

// projectAssistantDispatchAgents lists agents a Bot dispatch can run on this
// machine, with the effort values each launcher accepts. Gemini and Grok are
// available exactly when the broker would admit their dispatch: their owned
// session host is running.
func (s *botHTTP) projectAssistantDispatchAgents(now time.Time) []pa.DispatchAgentOption {
	var out []pa.DispatchAgentOption
	for _, agent := range []pa.Agent{pa.ClaudeCode, pa.Codex, pa.Gemini, pa.Grok} {
		available := false
		switch agent {
		case pa.Gemini, pa.Grok:
			available = s.OwnedAgent != nil && s.OwnedAgent(session.Assistant(agent))
		default:
			available = s.quotaReader().Observe(string(agent), now).Installed
		}
		if !available {
			continue
		}
		out = append(out, pa.DispatchAgentOption{Agent: agent, Efforts: modelcatalog.Efforts(string(agent))})
	}
	return out
}

type sharedSettingsReply struct {
	Settings pa.SharedSettings        `json:"settings"`
	Agents   []pa.DispatchAgentOption `json:"agents"`
	Limits   map[string]int           `json:"limits"`
}

func sharedSettingsLimits() map[string]int {
	return map[string]int{"memory_entries": pa.MaxSharedMemoryEntries, "memory_entry_bytes": pa.MaxSharedMemoryEntryBytes,
		"memory_total_bytes": pa.MaxSharedMemoryTotalBytes, "rules": pa.MaxDispatchRules, "rule_agents": pa.MaxDispatchRuleAgents}
}

// projectAssistantSharedSettingsRoute reads and replaces the machine's
// dispatch rules and shared Bot memory. PUT carries expected_version.
func (s *botHTTP) projectAssistantSharedSettingsRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	store := s.projectAssistantSharedSettings()
	agents := s.projectAssistantDispatchAgents(time.Now())
	if agents == nil {
		agents = []pa.DispatchAgentOption{}
	}
	switch r.Method {
	case http.MethodGet:
		current, err := store.Load()
		if err != nil {
			paWriteHTTPFailure(w, err)
			return
		}
		httptransport.WriteJSON(w, sharedSettingsReply{current, agents, sharedSettingsLimits()})
	case http.MethodPut:
		var body struct {
			ExpectedVersion *int64            `json:"expected_version"`
			Settings        pa.SharedSettings `json:"settings"`
		}
		dec := json.NewDecoder(io.LimitReader(r.Body, pa.MaxSharedSettingsBodyBytes))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil || body.ExpectedVersion == nil {
			paWriteHTTPFailure(w, paHTTPFailure(pa.Invalid, "body"))
			return
		}
		if current, err := store.Load(); err == nil {
			if err = s.newDispatchModelsOffered(current, body.Settings); err != nil {
				paWriteHTTPFailure(w, err)
				return
			}
		}
		saved, err := store.Save(*body.ExpectedVersion, body.Settings)
		if err != nil {
			paWriteHTTPFailure(w, err)
			return
		}
		httptransport.WriteJSON(w, sharedSettingsReply{saved, agents, sharedSettingsLimits()})
	default:
		paWriteHTTPFailure(w, paHTTPFailure(pa.Unsupported, "method"))
	}
}

// projectAssistantSharedMemory reads the stored document on every prompt so
// a saved change reaches the next fresh, compacted or memory-updated prompt.
func (s *botHTTP) projectAssistantSharedMemory(_ context.Context, bot pa.Bot) string {
	shared, err := s.projectAssistantSharedSettings().Load()
	if err != nil {
		return ""
	}
	return pa.SharedMemoryOpening(shared, bot.Project.ProjectID, shared.UsesSharedMemory(bot.Key.BotID))
}

func (s *runtimeState) BotReplyLanguage() string {
	shared, err := s.projectAssistantSharedSettings().Load()
	if err == nil && shared.ReplyLanguage != nil && slices.Contains(productcopy.Languages, *shared.ReplyLanguage) {
		return *shared.ReplyLanguage
	}
	return daemonports.ProductLanguage(s.cfg.Dir)
}

// newDispatchModelsOffered refuses a dispatch default or rule whose model the
// agent's own list does not offer, naming what it does offer. Only a model this
// save introduces is checked: a saved one the agent has since dropped must not
// make every other edit, such as a memory change, impossible.
func (s *botHTTP) newDispatchModelsOffered(before, after pa.SharedSettings) error {
	saved := map[string]bool{}
	key := func(a pa.DispatchRuleAgent) string { return string(a.Agent) + "\x00" + a.Model }
	if before.Default != nil {
		saved[key(*before.Default)] = true
	}
	for _, rule := range before.Rules {
		for _, a := range rule.Agents {
			saved[key(a)] = true
		}
	}
	check := func(field string, a pa.DispatchRuleAgent) error {
		if a.Model == "" || saved[key(a)] {
			return nil
		}
		if offered, available := s.modelOffered(string(a.Agent), a.Model); !offered {
			return &pa.Failure{Code: pa.Invalid, Field: field, Allowed: strings.Join(available, ", ")}
		}
		return nil
	}
	if after.Default != nil {
		if err := check("default_model", *after.Default); err != nil {
			return err
		}
	}
	for _, rule := range after.Rules {
		for _, a := range rule.Agents {
			if err := check("dispatch_rule_model", a); err != nil {
				return err
			}
		}
	}
	return nil
}

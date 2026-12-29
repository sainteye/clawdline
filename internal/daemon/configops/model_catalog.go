package configops

import (
	"net/http"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/modelcatalog"
	"github.com/sainteye/clawdline/internal/contract"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// modelCatalog is the daemon's one model catalog (docs/model-catalog.md),
// built on first use. The fast tier reads the agent's own files or CLI; the
// agent tier asks the agent itself through the Bots discovery slot, under
// the machine's own model-catalog identity, and only while Bots are enabled.
func (s *Service) modelCatalog() *modelcatalog.Service {
	s.modelCatalogOnce.Do(func() {
		probe := s.modelCatalogProbe
		if probe == nil {
			probe = s.runtime.DiscoverModels
		}
		native := s.modelCatalogNative
		if native == nil {
			native = nativeModels
		}
		s.modelCatalogService = modelcatalog.New(modelcatalog.Options{Native: native, Probe: probe})
	})
	return s.modelCatalogService
}

func nativeModels(agent string) []mc.Model {
	home, _ := os.UserHomeDir()
	rows := transcript.Models(home, agent)
	out := make([]modelcatalog.NativeModel, 0, len(rows))
	for _, r := range rows {
		out = append(out, modelcatalog.NativeModel{Name: r.Name, Command: r.Command})
	}
	return modelcatalog.FromNative(out)
}

// modelCatalogRoute answers GET /v1/model-catalog: every agent, or the one
// named by ?agent=. It never waits for an agent: a read that starts a
// background discovery says so with refreshing, and the reader polls.
func (s *Service) modelCatalogRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	for key := range q {
		if key != "agent" {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "the only parameter is agent")
			return
		}
	}
	var catalogs []mc.Catalog
	if agent := q.Get("agent"); q.Has("agent") {
		c, err := s.modelCatalog().Read(agent)
		if err != nil {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "unknown_agent", "agent is one of claude, codex, antigravity, grok")
			return
		}
		catalogs = []mc.Catalog{c}
	} else {
		catalogs = s.modelCatalog().ReadAll()
	}
	httptransport.WriteJSON(w, modelCatalogAnswer(catalogs))
}

func withRouterModels(c mc.Catalog) mc.Catalog {
	if c.Agent != mc.Codex {
		return c
	}
	rows := make([]mc.Model, 0, len(mc.RouterModels)+len(c.Models))
	for _, m := range mc.RouterModels {
		rows = append(rows, mc.Model{Value: m.Slug, Name: m.Name + " · OpenRouter", Description: m.ID})
	}
	for _, m := range c.Models {
		if len(rows) >= mc.MaxCatalogModels {
			break
		}
		if _, ok := mc.RouterChoice(m.Value); !ok {
			rows = append(rows, m)
		}
	}
	c.Models = rows
	return c
}

func modelCatalogAnswer(catalogs []mc.Catalog) contract.ModelCatalogAnswer {
	out := contract.ModelCatalogAnswer{Agents: make([]contract.ModelCatalogAgent, 0, len(catalogs))}
	for _, c := range catalogs {
		c = withRouterModels(c)
		models := make([]contract.ModelCatalogModel, 0, len(c.Models))
		for _, m := range c.Models {
			models = append(models, contract.ModelCatalogModel{Value: m.Value, Name: m.Name, Description: m.Description})
		}
		agent := contract.ModelCatalogAgent{
			Agent: c.Agent, Models: models, DefaultName: c.DefaultName, Efforts: append([]string{}, c.Efforts...),
			Source: string(c.Source), Refreshing: c.Refreshing, Problem: c.Problem, ProblemField: c.ProblemField,
		}
		if !c.ObservedAt.IsZero() {
			agent.ObservedAt = c.ObservedAt.UTC().Format(time.RFC3339)
		}
		out.Agents = append(out.Agents, agent)
	}
	return out
}

// ModelOffered checks a model against the agent's own catalog answer. Only
// Antigravity is checked: its ACP answer is the list its launch selects from,
// and a saved value outside it fails as model_not_offered after the child
// opened. Other agents accept aliases their lists do not show. The read never
// waits for an agent; without the agent's answer the model is admitted.
func (s *Service) ModelOffered(agent, model string) (bool, []string) {
	if agent != mc.Antigravity {
		return true, nil
	}
	c, err := s.modelCatalog().Read(agent)
	if err != nil {
		return true, nil
	}
	if offered, known := mc.Offers(c, model); known && !offered {
		return false, mc.Values(c)
	}
	return true, nil
}

// ReadModelCatalog supplies a catalog to the transport's remaining Session settings and transcript callers.
func (s *Service) ReadModelCatalog(agent string) (mc.Catalog, error) {
	c, err := s.modelCatalog().Read(agent)
	return withRouterModels(c), err
}

// ModelCatalogUsage supplies the live readings for the shared capacity report.
func (s *Service) ModelCatalogUsage() (int, int64, int) {
	return s.modelCatalog().Usage()
}

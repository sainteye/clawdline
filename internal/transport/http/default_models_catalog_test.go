package http

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
)

func TestTheDefaultModelsPickerListsTheCatalogsModels(t *testing.T) {
	s := &Server{cfg: config.Config{Dir: filepath.Join(t.TempDir(), "next")}}
	WithConfigOps(ConfigOpsHooks{ReadModelCatalog: func(agent string) (mc.Catalog, error) {
		out := mc.Catalog{Agent: agent}
		switch agent {
		case "codex":
			out.Models = []mc.Model{{Value: "model-sol"}, {Value: "model-astra"}}
		case "claude":
			out.Models = []mc.Model{{Value: "opus", Name: "Opus 5.5"}}
		}
		return out, nil
	}})(s)
	rec := defaultModelsCall(t, s, http.MethodGet, "", "")
	var out defaultModelsAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if got := out.Models["codex"]; len(got) != 2 || got[0].Value != "model-sol" || got[1].Value != "model-astra" {
		t.Fatalf("codex models: %+v", got)
	}
	if got := out.Models["claude"]; len(got) != 1 || got[0].Label != "Opus 5.5" {
		t.Fatalf("claude models: %+v", got)
	}
}

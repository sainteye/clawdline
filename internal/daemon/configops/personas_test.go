package configops

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/persona"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

// Opt-in private replay input stays outside this public repository. Only
// aggregate sizes are printed; no catalog content becomes a fixture.
func TestReplayPersonaDisplayCatalog(t *testing.T) {
	directory := os.Getenv("CLAWDLINE_PERSONA_REPLAY_DIR")
	if directory == "" {
		t.Skip("no private replay directory requested")
	}
	raw, err := os.ReadFile(filepath.Join(directory, "personas.json"))
	if err != nil {
		t.Fatal(err)
	}
	var catalog contract.PersonaCatalog
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	first := personaDisplay(catalog, "")
	for _, sample := range []struct {
		name  string
		reply contract.PersonaDisplayReply
	}{
		{"persona-display.json", first}, {"persona-unchanged.json", personaDisplay(catalog, first.Version)},
	} {
		body, err := json.Marshal(sample.reply)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, sample.name), body, 0600); err != nil {
			t.Fatal(err)
		}
		t.Logf("sample=%s bytes=%d roles=%d", sample.name, len(body), len(catalog.Personas))
	}
}

// The catalog route lists every persona in the picker's order, with its bot,
// and never the text a session is launched with.
func TestThePersonaCatalogIsListedWithoutItsTexts(t *testing.T) {
	f := newStoreFixture(t)
	status, raw := f.ask(http.MethodGet, "/v1/personas", f.readOnly, "", "")
	if status != http.StatusOK {
		t.Fatalf("GET: %d %s", status, raw)
	}
	var got contract.PersonaCatalog
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Personas) != len(persona.IDs()) || len(got.Personas) < 16 || got.License != "MIT" {
		t.Fatalf("%d personas, licence %q", len(got.Personas), got.License)
	}
	for i, p := range got.Personas {
		if len(p.Teams) == 0 {
			t.Errorf("%s: no team", p.ID)
		}
		if p.ID != persona.IDs()[i] || p.Name.ZhHant == "" || p.Summary.En == "" || len(p.Icon.Cells) != 7 ||
			(p.Source != persona.Original && !strings.Contains(p.Source, persona.UpstreamCommit)) {
			t.Errorf("%d: %+v", i, p)
		}
	}
	if strings.Contains(raw, "Clawdline persona") || strings.Contains(raw, "never overrides") {
		t.Fatal("the injected text is on the wire")
	}
	var wire map[string]any
	_ = json.Unmarshal([]byte(raw), &wire)
	first := wire["personas"].([]any)[0].(map[string]any)
	if _, ok := first["name"].(map[string]any)["zh-Hant"]; !ok {
		t.Fatalf("the names are not keyed by language: %v", first["name"])
	}

	status, _ = f.ask(http.MethodPost, "/v1/personas", f.sender, "{}", "")
	if status != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", status)
	}
}

func TestPersonaDisplayRevalidatesTheWholeProjection(t *testing.T) {
	f := newStoreFixture(t)
	status, raw := f.ask(http.MethodGet, "/v1/personas?view=display-v1", f.readOnly, "", "")
	if status != http.StatusOK {
		t.Fatalf("display: %d %s", status, raw)
	}
	var first contract.PersonaDisplayReply
	if err := json.Unmarshal([]byte(raw), &first); err != nil {
		t.Fatal(err)
	}
	if first.View != "display-v1" || !personaCatalogVersion(first.Version) || first.Unchanged {
		t.Fatalf("bad receipt: %+v", first)
	}
	if first.Catalog == nil {
		t.Fatal("missing display catalog")
	}
	display := *first.Catalog
	full := personaCatalog()
	if len(display.Personas) != len(full.Personas) || display.License != "" {
		t.Fatal("display lost roles or retained provenance")
	}
	for i, p := range display.Personas {
		if p.ID != full.Personas[i].ID || p.Name != full.Personas[i].Name || p.Summary != full.Personas[i].Summary || len(p.Icon.Cells) != 7 || len(p.Teams) == 0 || p.Source != "" {
			t.Fatalf("lost display metadata at %d", i)
		}
	}
	status, raw = f.ask(http.MethodGet, "/v1/personas?view=display-v1&version="+first.Version, f.readOnly, "", "")
	var receipt contract.PersonaDisplayReply
	_ = json.Unmarshal([]byte(raw), &receipt)
	if status != 200 || !receipt.Unchanged || receipt.Version != first.Version || receipt.Catalog != nil {
		t.Fatalf("unchanged: %d %s", status, raw)
	}
	for _, path := range []string{"/v1/personas?view=unknown", "/v1/personas?version=" + first.Version, "/v1/personas?view=display-v1&version=wrong"} {
		status, _ = f.ask(http.MethodGet, path, f.readOnly, "", "")
		if status != http.StatusBadRequest {
			t.Fatalf("%s: %d", path, status)
		}
	}
	// A private role addition, rename, icon update or removal changes the
	// projection version even when built-in roles did not change.
	full.Personas = append(full.Personas, contract.Persona{ID: "private-role", Name: contract.PersonaNames{En: "Private role"}})
	added := personaDisplay(full, first.Version)
	if added.Unchanged || added.Version == first.Version {
		t.Fatal("addition reused the old version")
	}
	full.Personas[len(full.Personas)-1].Name.En = "Renamed role"
	if personaDisplay(full, added.Version).Unchanged {
		t.Fatal("rename reused the old version")
	}
	full.Personas = full.Personas[:len(full.Personas)-1]
	if personaDisplay(full, added.Version).Unchanged {
		t.Fatal("removal reused the old version")
	}
}

func TestPersonaDisplayVersionMatchesEscapedUnicode(t *testing.T) {
	catalog := contract.PersonaCatalog{Personas: []contract.Persona{{ID: "example", Name: contract.PersonaNames{En: "A<&>\u2028\u2029 \"quoted\"\n", ZhHant: "角色"}}}}
	if got := personaDisplay(catalog, "").Version; got != "9b9953cf5eeb72ef57532b2acd4bd71d080352606c9234f9def774c48b86bf88" {
		t.Fatalf("cross-viewer digest: %s", got)
	}
}

// The squad catalog write is served by internal/daemon/squadhttp; this
// fixture writes the definition straight to the shared store.
func TestCreatedRoleAppearsInCustomPicker(t *testing.T) {
	f := newStoreFixture(t)
	if status, raw := f.ask(http.MethodGet, "/v1/personas", f.readOnly, "", ""); status != http.StatusOK || strings.Contains(raw, "personal.persona.release-editor") {
		t.Fatalf("before=%d %s", status, raw)
	}
	icon := squad.Builtins().Definitions[0].Icon
	definition := squad.Definition{
		DefinitionID: "personal.persona.release-editor", Version: "1.0.0", Source: "person", License: "UNLICENSED",
		Name:    squad.Names{En: "Release editor", ZhHant: "版本主編"},
		Summary: squad.Names{En: "Reviews release notes", ZhHant: "檢查版本說明"},
		Body:    "Check claims against the source.", Icon: icon,
		Teams: []squad.Reference{{ID: "clawdline.team.custom", Version: "1"}}, Skills: []squad.SkillReference{},
	}
	definition.Digest = squad.Digest(definition)
	payload, _ := json.Marshal(definition)
	if _, err := squadstore.New(f.runtime.Store.DB()).SaveSquadEntity(context.Background(), store.SquadEntityRow{
		Kind: "definition", ID: definition.DefinitionID, Version: definition.Version,
		Digest: definition.Digest, Payload: payload}, 0, "create-release-editor", squadstore.DefaultSquadLimits()); err != nil {
		t.Fatal(err)
	}
	if status, raw := f.ask("GET", "/v1/personas", f.readOnly, "", ""); status != 200 || strings.Contains(raw, "Clawdline persona") {
		t.Fatalf("summary leaked full content: %d, %s", status, raw)
	}
	status, raw := f.ask(http.MethodGet, "/v1/personas", f.readOnly, "", "")
	var listed contract.PersonaCatalog
	if status != http.StatusOK || json.Unmarshal([]byte(raw), &listed) != nil {
		t.Fatalf("list=%d %s", status, raw)
	}
	found := false
	for _, p := range listed.Personas {
		if p.ID == definition.DefinitionID {
			found = len(p.Teams) == 1 && p.Teams[0] == "custom" && p.Name.ZhHant == "版本主編"
		}
	}
	if !found {
		t.Fatalf("custom role missing from picker: %s", raw)
	}
}

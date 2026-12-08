package squadhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// /v1/squad is the private, versioned counterpart to the compatible summary
// at /v1/personas. The gate admits paired readers; only Local or Send may write.
func (s *Service) squadRoute(w http.ResponseWriter, r *http.Request) {
	switch httptransport.RoutePath(r) {
	case "/v1/squad/catalog":
		if r.Method == http.MethodGet {
			s.squadCatalogRead(w, r)
		} else if r.Method == http.MethodPost {
			s.squadEntityWrite(w, r)
		} else {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET or POST.")
		}
	case "/v1/squad/settings":
		if r.Method == http.MethodGet {
			s.squadSettingsRead(w, r)
		} else if r.Method == http.MethodPut {
			s.squadSettingsWrite(w, r)
		} else {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET or PUT.")
		}
	case "/v1/squad/motion":
		if r.Method == http.MethodPut {
			s.squadMotionWrite(w, r)
		} else {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use PUT.")
		}
	case "/v1/squad/scopes":
		if r.Method != http.MethodGet {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET.")
			return
		}
		s.squadScopesRead(w, r)
	case "/v1/squad/role-draft":
		s.squadRoleDraft(w, r)
	case "/v1/squad/skill-sources":
		s.squadSkillSources(w, r)
	case "/v1/squad/auto-candidates":
		s.squadCandidateRead(w, r)
	case "/v1/squad/session-snapshots":
		s.squadSessionSnapshotsRead(w, r)
	default:
		if strings.HasPrefix(httptransport.RoutePath(r), "/v1/squad/session-snapshots/") {
			s.squadSessionSnapshotRead(w, r)
			return
		}
		if strings.HasPrefix(httptransport.RoutePath(r), "/v1/squad/definitions/") && r.Method == http.MethodGet {
			s.squadDefinitionRead(w, r)
			return
		}
		httptransport.WriteNoSuchRoute(w, r)
	}
}

// squadSessionSnapshotRead returns the immutable role bytes used at launch.
// A missing snapshot is explicit so an older Session is never described as
// though the current catalog were the instructions it received.
func (s *Service) squadSessionSnapshotRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Session role snapshots are read with GET.")
		return
	}
	conversation := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/squad/session-snapshots/")
	if conversation == "" || strings.Contains(conversation, "/") {
		httptransport.WriteRefusal(w, http.StatusNotFound, "snapshot_not_found", "No role snapshot belongs to that conversation.")
		return
	}
	document, id, found, err := squadstore.NewLaunch(s.core().Store.DB()).SquadSnapshotForConversation(r.Context(), conversation)
	if err != nil {
		daemonports.WriteSquadFailure(w, err, true)
		return
	}
	if !found {
		httptransport.WriteRefusal(w, http.StatusNotFound, "snapshot_not_found", "No role snapshot belongs to that conversation.")
		return
	}
	httptransport.WriteJSON(w, struct {
		SnapshotID string          `json:"snapshot_id"`
		Snapshot   json.RawMessage `json:"snapshot"`
	}{SnapshotID: id, Snapshot: document})
}

// squadRowSkill is what a Session list row draws for one enabled Skill of
// its launch snapshot: never the Skill's content, which only the open
// Session reads (squadSessionSnapshotRead).
type squadRowSkill struct {
	ID      string      `json:"id"`
	Version string      `json:"version"`
	Name    squad.Names `json:"name"`
	Purpose squad.Names `json:"purpose"`
	Icon    squad.Icon  `json:"icon"`
}

type squadRowSnapshot struct {
	ConversationID string          `json:"conversation_id"`
	SnapshotID     string          `json:"snapshot_id"`
	DefinitionID   string          `json:"definition_id"`
	ScopeID        string          `json:"scope_id"`
	Skills         []squadRowSkill `json:"skills"`
}

// squadSessionSnapshotsRead answers the role rows on screen in one read:
// `conversation=` names up to store.MaxSquadSnapshotConversations of them
// (repeatable, comma-separated, the event filter's ID rules). A conversation
// with no snapshot is left out, as an older Session.
func (s *Service) squadSessionSnapshotsRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Session role snapshots are read with GET.")
		return
	}
	conversations, ok := squadConversationList(r.URL.Query()["conversation"], squadstore.MaxSquadSnapshotConversations)
	if !ok || len(conversations) == 0 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Name 1 to "+strconv.Itoa(squadstore.MaxSquadSnapshotConversations)+" conversations, each non-empty and printable.")
		return
	}
	out := make([]squadRowSnapshot, 0, len(conversations))
	for _, conversation := range conversations {
		document, id, found, err := squadstore.NewLaunch(s.core().Store.DB()).SquadSnapshotForConversation(r.Context(), conversation)
		if err != nil {
			daemonports.WriteSquadFailure(w, err, true)
			return
		}
		if !found {
			continue
		}
		var snapshot squad.LaunchSnapshot
		if err := json.Unmarshal(document, &snapshot); err != nil {
			httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "A role snapshot could not be read.")
			return
		}
		row := squadRowSnapshot{ConversationID: conversation, SnapshotID: id, DefinitionID: snapshot.DefinitionID,
			ScopeID: snapshot.ScopeID, Skills: []squadRowSkill{}}
		for _, skill := range snapshot.Skills {
			if skill.Enabled {
				row.Skills = append(row.Skills, squadRowSkill{ID: skill.ID, Version: skill.Version, Name: skill.Name, Purpose: skill.Purpose, Icon: skill.Icon})
			}
		}
		out = append(out, row)
	}
	httptransport.WriteJSON(w, struct {
		Snapshots []squadRowSnapshot `json:"snapshots"`
	}{Snapshots: out})
}

func (s *Service) squadCandidateRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET.")
		return
	}
	actor, err := s.actor(r)
	if err != nil || !actor.Verified || actor.ScopeID == "" {
		httptransport.WriteRefusal(w, http.StatusForbidden, "actor_unverified",
			"A bound Session capability is required.")
		return
	}
	kind := projects.ScopeRepository
	if strings.HasPrefix(actor.ScopeID, "place:") {
		kind = projects.ScopePlace
	}
	effective, err := s.core().Effective(r.Context(),
		projects.Scope{Kind: kind, ID: actor.ScopeID}, "")
	if err != nil {
		daemonports.WriteSquadFailure(w, err, true)
		return
	}
	candidates, err := squad.Candidates(actor, effective)
	if errors.Is(err, squad.ErrActorNotManager) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "actor_not_manager",
			"Only a verified management Session may request automatic candidates.")
		return
	}
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusForbidden, "actor_unverified",
			"A bound Session capability is required.")
		return
	}
	if !effective.AutoDispatch.Value {
		httptransport.WriteRefusal(w, http.StatusConflict, "squad_auto_dispatch_disabled", "Automatic role selection is off on this machine.")
		return
	}
	httptransport.WriteJSON(w, contract.SquadCandidates{ScopeID: actor.ScopeID, DefinitionIds: candidates})
}

func squadWriteAllowed(r *http.Request) bool {
	a := httptransport.AccessOf(r)
	v := a.Verdict()
	return (a.IsMachine() && httptransport.SquadAgentPath(httptransport.RoutePath(r))) || (v.Allowed && (v.Local || httptransport.MaySend(r)))
}

func squadWriteDoor(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !squadWriteAllowed(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "Squad changes need a write-capable person.")
		return "", false
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || len(key) > 200 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "idempotency_key_required",
			"Every squad write needs an Idempotency-Key of at most 200 characters.")
		return "", false
	}
	// The credential-derived principal separates two writers' retry keys.
	principal := httptransport.PersonPrincipal(r)
	if httptransport.AccessOf(r).IsMachine() {
		principal = "agent"
	}
	if httptransport.AccessOf(r).Verdict().Local {
		principal = "local"
	}
	return principal + ":" + key, true
}

func squadBody(w http.ResponseWriter, r *http.Request, out any) bool {
	raw, err := io.ReadAll(io.LimitReader(r.Body, httptransport.CapacityLimit(capacity.SquadRequestBytes)+1))
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The squad request could not be read.")
		return false
	}
	if int64(len(raw)) > httptransport.CapacityLimit(capacity.SquadRequestBytes) {
		httptransport.WriteRefusal(w, http.StatusRequestEntityTooLarge, "body_too_large", "The squad request is too large.")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil || dec.Decode(new(any)) != io.EOF {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The squad request is not one JSON object of the expected shape.")
		return false
	}
	return true
}

func (s *Service) squadScopesRead(w http.ResponseWriter, r *http.Request) {
	saved, err := squadstore.New(s.core().Store.DB()).SquadScopes(r.Context())
	if err != nil {
		daemonports.WriteSquadFailure(w, err, true)
		return
	}
	out := squad.ScopeList{Scopes: []squad.ScopeInfo{}, ScopeIDs: saved}
	seen := map[string]bool{}
	for _, p := range s.core().Places(r.Context()) {
		scope, ok := projects.ResolveScope(p.Path)
		if !ok {
			continue
		}
		out.Scopes = append(out.Scopes, squad.ScopeInfo{
			PlaceID: p.ID, ScopeID: scope.ID, Kind: scope.Kind,
			Label: p.Label, Path: p.Path})
		seen[scope.ID] = true
	}
	for _, id := range saved {
		if seen[id] {
			continue
		}
		kind := projects.ScopeRepository
		if strings.HasPrefix(id, "place:") {
			kind = projects.ScopePlace
		}
		out.Scopes = append(out.Scopes, squad.ScopeInfo{
			ScopeID: id, Kind: kind, Label: id})
	}
	httptransport.WriteJSON(w, out)
}

func (s *Service) squadCatalogRead(w http.ResponseWriter, r *http.Request) {
	c, err := s.core().Catalog(r.Context())
	if err != nil {
		daemonports.WriteSquadFailure(w, err, true)
		return
	}
	httptransport.WriteJSON(w, c)
}

func (s *Service) squadDefinitionRead(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/squad/definitions/")
	if id == "" || strings.Contains(id, "/") {
		httptransport.WriteRefusal(w, http.StatusNotFound, "unknown_definition", "No definition has that ID.")
		return
	}
	c, err := s.core().Catalog(r.Context())
	if err != nil {
		daemonports.WriteSquadFailure(w, err, true)
		return
	}
	resolved, _ := squad.ResolveID(id)
	version := r.URL.Query().Get("version")
	for _, d := range c.Definitions {
		if d.DefinitionID == resolved && (version == "" || version == d.Version) {
			httptransport.WriteJSON(w, d)
			return
		}
		if d.DefinitionID == resolved {
			if historical, ok := squad.HistoricalBuiltinRoleDefinition(d, version); ok {
				httptransport.WriteJSON(w, historical)
				return
			}
		}
		if d.DefinitionID == resolved && version != "" {
			for _, previous := range squad.EarlierBuiltinDefinitions(d) {
				if version == previous.Version {
					httptransport.WriteJSON(w, previous)
					return
				}
			}
		}
	}
	if version != "" {
		row, ok, err := squadstore.New(s.core().Store.DB()).SquadEntityVersion(r.Context(), "definition", resolved, version)
		if err != nil {
			daemonports.WriteSquadFailure(w, err, true)
			return
		}
		if ok {
			var d squad.Definition
			if err := json.Unmarshal(row.Payload, &d); err != nil || d.Digest != row.Digest {
				daemonports.WriteSquadFailure(w, errors.New("invalid historical definition"), true)
				return
			}
			httptransport.WriteJSON(w, d)
			return
		}
	}
	httptransport.WriteRefusal(w, http.StatusNotFound, "unknown_definition", "No definition has that ID and version.")
}

func (s *Service) squadSettingsRead(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if len(q) > 2 || len(q["place_id"]) > 1 || len(q["scope_id"]) > 1 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Name one Project scope.")
		return
	}
	for name := range q {
		if name != "place_id" && name != "scope_id" {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Unknown squad setting query.")
			return
		}
	}
	placeID, scopeID := q.Get("place_id"), q.Get("scope_id")
	scope, err := s.core().Scope(r.Context(), placeID, scopeID)
	if err != nil {
		squadScopeRefusal(w, err)
		return
	}
	out, err := s.core().Effective(r.Context(), scope, placeID)
	if err != nil {
		daemonports.WriteSquadFailure(w, err, true)
		return
	}
	httptransport.WriteJSON(w, out)
}

func (s *Service) squadSettingsWrite(w http.ResponseWriter, r *http.Request) {
	key, ok := squadWriteDoor(w, r)
	if !ok {
		return
	}
	var req contract.SquadSaveRequest
	if !squadBody(w, r, &req) {
		return
	}
	if req.ExpectedVersion < 0 || req.DefinitionID == "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Name a definition and nonnegative expected_version.")
		return
	}
	scope, err := s.core().Scope(r.Context(), req.PlaceID, req.ScopeID)
	if err != nil {
		squadScopeRefusal(w, err)
		return
	}
	catalog, err := s.core().Catalog(r.Context())
	if err != nil {
		daemonports.WriteSquadFailure(w, err, true)
		return
	}
	id, _ := squad.ResolveID(req.DefinitionID)
	found := false
	for _, d := range catalog.Definitions {
		if d.DefinitionID == id {
			found = true
			break
		}
	}
	if !found {
		httptransport.WriteRefusal(w, http.StatusNotFound, "unknown_definition", "No definition has that ID.")
		return
	}
	var patch squad.Patch
	if req.Overrides.Handbook != nil {
		patch.SetHandbook = true
		v := req.Overrides.Handbook.Value
		if len(v) > int(httptransport.CapacityLimit(capacity.SquadBodyBytes)) {
			httptransport.WriteRefusal(w, http.StatusRequestEntityTooLarge, "body_too_large", "The handbook is too large.")
			return
		}
		if req.Overrides.Handbook.Present {
			patch.Handbook = &v
		}
	}
	if req.Overrides.AutoAssign != nil {
		patch.SetAutoAssign = true
		v := req.Overrides.AutoAssign.Value
		if req.Overrides.AutoAssign.Present {
			patch.AutoAssign = &v
		}
	}
	if req.Overrides.Skills != nil {
		patch.SetSkills = true
		choices := make([]squad.Choice, 0, len(req.Overrides.Skills.Value))
		seen := map[string]bool{}
		for _, ref := range req.Overrides.Skills.Value {
			valid := false
			for _, skill := range catalog.Skills {
				if skill.SkillID == ref.ID && skill.Version == ref.Version {
					valid = true
					break
				}
			}
			if !valid {
				_, valid = squad.HistoricalBuiltinSkill(ref.ID, ref.Version)
			}
			if !valid {
				_, exists, err := squadstore.New(s.core().Store.DB()).SquadEntityVersion(r.Context(), "skill", ref.ID, ref.Version)
				if err != nil {
					daemonports.WriteSquadFailure(w, err, true)
					return
				}
				valid = exists
			}
			if !valid || seen[ref.ID] {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "unknown_reference", "A skill reference is missing or repeated.")
				return
			}
			seen[ref.ID] = true
			choices = append(choices, squad.Choice{ID: ref.ID, Version: ref.Version, Enabled: ref.Enabled})
		}
		if req.Overrides.Skills.Present {
			patch.Skills = &choices
		}
	}
	if !patch.SetHandbook && !patch.SetAutoAssign && !patch.SetSkills {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Name at least one setting to change.")
		return
	}
	version, err := squadstore.New(s.core().Store.DB()).PatchSquadSetting(context.WithoutCancel(r.Context()), scope.ID, id,
		req.ExpectedVersion, patch, key, squadLimits())
	if err != nil {
		daemonports.WriteSquadFailure(w, err, false)
		return
	}
	httptransport.WriteJSON(w, contract.SquadWriteReply{ScopeID: scope.ID, Version: version})
}

func (s *Service) squadMotionWrite(w http.ResponseWriter, r *http.Request) {
	key, ok := squadWriteDoor(w, r)
	if !ok {
		return
	}
	var req contract.SquadMotionRequest
	if !squadBody(w, r, &req) {
		return
	}
	if req.ExpectedVersion < 0 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "expected_version must be nonnegative.")
		return
	}
	scope, err := s.core().Scope(r.Context(), req.PlaceID, req.ScopeID)
	if err != nil {
		squadScopeRefusal(w, err)
		return
	}
	if req.Motion == nil && req.AutoDispatch == nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Supply motion or auto_dispatch.")
		return
	}
	if req.AutoDispatch != nil && scope.ID != "global" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Machine role dispatch is a global setting.")
		return
	}
	rows, err := squadstore.New(s.core().Store.DB()).SquadSettings(r.Context(), scope.ID)
	if err != nil {
		daemonports.WriteSquadFailure(w, err, false)
		return
	}
	row, err := squadRows(rows)
	if err != nil {
		daemonports.WriteSquadFailure(w, err, false)
		return
	}
	override, err := squadMotionRow(row[""])
	if err != nil {
		daemonports.WriteSquadFailure(w, err, false)
		return
	}
	if req.Motion != nil {
		override.Motion = nil
		if req.Motion.Present {
			v := req.Motion.Value
			override.Motion = &v
		}
	}
	if req.AutoDispatch != nil {
		override.AutoDispatch = nil
		if req.AutoDispatch.Present {
			v := req.AutoDispatch.Value
			override.AutoDispatch = &v
		}
	}
	payload, _ := json.Marshal(override)
	version, err := squadstore.New(s.core().Store.DB()).SaveSquadSetting(context.WithoutCancel(r.Context()),
		scope.ID, "", req.ExpectedVersion, payload, key, squadLimits())
	if err != nil {
		daemonports.WriteSquadFailure(w, err, false)
		return
	}
	httptransport.WriteJSON(w, contract.SquadWriteReply{ScopeID: scope.ID, Version: version})
}

func squadReferencesValid(kind string, d squad.Definition, t squad.Team, c squad.Catalog) bool {
	switch kind {
	case "definition":
		seen := map[string]bool{}
		for _, ref := range d.Teams {
			found := false
			for _, team := range c.Teams {
				if team.TeamID == ref.ID && team.Version == ref.Version {
					found = true
					break
				}
			}
			if !found || seen[ref.ID] {
				return false
			}
			seen[ref.ID] = true
		}
		seen = map[string]bool{}
		for _, ref := range d.Skills {
			found := false
			for _, skill := range c.Skills {
				if skill.SkillID == ref.ID && skill.Version == ref.Version {
					found = true
					break
				}
			}
			if !found || seen[ref.ID] {
				return false
			}
			seen[ref.ID] = true
		}
	case "team":
		seen := map[string]bool{}
		for _, ref := range t.Personas {
			found := false
			for _, definition := range c.Definitions {
				if definition.DefinitionID == ref.ID && definition.Version == ref.Version {
					found = true
					break
				}
			}
			if !found || seen[ref.ID] {
				return false
			}
			seen[ref.ID] = true
		}
	}
	return true
}

func squadIconValid(icon squad.Icon) bool {
	if icon.Accent == "" || len(icon.Cells) != 7 {
		return false
	}
	for _, row := range icon.Cells {
		if len(row) != 8 {
			return false
		}
	}
	return true
}

func buildSquadDefinitionRow(w http.ResponseWriter, req contract.SquadEntityRequest, catalog squad.Catalog) (squadstore.SquadEntityRow, bool) {
	if req.Entity.Definition == nil || req.Entity.Skill != nil || req.Entity.Team != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A definition write names exactly one definition.")
		return squadstore.SquadEntityRow{}, false
	}
	raw, _ := json.Marshal(req.Entity.Definition)
	var d squad.Definition
	_ = json.Unmarshal(raw, &d)
	if !squad.ValidCustomID(d.DefinitionID) || d.Builtin || d.ShortID != "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "builtin_read_only", "Built-in IDs and aliases cannot be changed.")
		return squadstore.SquadEntityRow{}, false
	}
	if len(d.Body) > int(httptransport.CapacityLimit(capacity.SquadBodyBytes)) || d.Version == "" ||
		d.Source == "" || d.License == "" || d.Name.En == "" || !squadIconValid(d.Icon) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The definition lacks required metadata or exceeds its text limit.")
		return squadstore.SquadEntityRow{}, false
	}
	if d.Teams == nil {
		d.Teams = []squad.Reference{}
	}
	if d.Skills == nil {
		d.Skills = []squad.SkillReference{}
	}
	if !squadReferencesValid("definition", d, squad.Team{}, catalog) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "unknown_reference", "A team or skill reference is missing or repeated.")
		return squadstore.SquadEntityRow{}, false
	}
	given := d.Digest
	d.Digest = ""
	digest := squad.Digest(d)
	if given != "" && given != digest {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "digest_mismatch", "The definition digest does not match its content.")
		return squadstore.SquadEntityRow{}, false
	}
	d.Digest = digest
	payload, _ := json.Marshal(d)
	return squadstore.SquadEntityRow{Kind: "definition", ID: d.DefinitionID, Version: d.Version, Digest: digest, Payload: payload}, true
}

func buildSquadTeamRow(w http.ResponseWriter, req contract.SquadEntityRequest, catalog squad.Catalog) (squadstore.SquadEntityRow, bool) {
	if req.Entity.Team == nil || req.Entity.Definition != nil || req.Entity.Skill != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A team write names exactly one team.")
		return squadstore.SquadEntityRow{}, false
	}
	raw, _ := json.Marshal(req.Entity.Team)
	var d squad.Team
	_ = json.Unmarshal(raw, &d)
	if !squad.ValidCustomID(d.TeamID) || d.Builtin {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "builtin_read_only", "Built-in teams cannot be changed.")
		return squadstore.SquadEntityRow{}, false
	}
	if d.Version == "" || d.Source == "" || d.License == "" || d.Name.En == "" || !squadIconValid(d.Icon) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The team lacks required metadata.")
		return squadstore.SquadEntityRow{}, false
	}
	if d.Personas == nil {
		d.Personas = []squad.Reference{}
	}
	if !squadReferencesValid("team", squad.Definition{}, d, catalog) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "unknown_reference", "A persona reference is missing or repeated.")
		return squadstore.SquadEntityRow{}, false
	}
	given := d.Digest
	d.Digest = ""
	digest := squad.Digest(d)
	if given != "" && given != digest {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "digest_mismatch", "The team digest does not match its content.")
		return squadstore.SquadEntityRow{}, false
	}
	d.Digest = digest
	payload, _ := json.Marshal(d)
	return squadstore.SquadEntityRow{Kind: "team", ID: d.TeamID, Version: d.Version, Digest: digest, Payload: payload}, true
}

func buildSquadSkillRow(w http.ResponseWriter, req contract.SquadEntityRequest) (squadstore.SquadEntityRow, bool) {
	if req.Entity.Skill == nil || req.Entity.Definition != nil || req.Entity.Team != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A skill write names exactly one skill.")
		return squadstore.SquadEntityRow{}, false
	}
	raw, _ := json.Marshal(req.Entity.Skill)
	var d squad.Skill
	_ = json.Unmarshal(raw, &d)
	if !squad.ValidCustomID(d.SkillID) || d.Builtin {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "builtin_read_only", "Built-in skills cannot be changed.")
		return squadstore.SquadEntityRow{}, false
	}
	if !squad.ValidSkillFiles(d.Content, d.Files) || (len(d.Files) > 0 && !d.Folder) ||
		(d.Folder && strings.TrimSpace(d.Content) == "") || d.Version == "" ||
		d.Source == "" || d.License == "" || d.Name.En == "" ||
		d.Purpose.En == "" || !squadIconValid(d.Icon) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The skill lacks required metadata or its folder files are invalid or too large.")
		return squadstore.SquadEntityRow{}, false
	}
	given := d.Digest
	d.Digest = ""
	digest := squad.Digest(d)
	if given != "" && given != digest {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "digest_mismatch", "The skill digest does not match its content.")
		return squadstore.SquadEntityRow{}, false
	}
	d.Digest = digest
	payload, _ := json.Marshal(d)
	return squadstore.SquadEntityRow{Kind: "skill", ID: d.SkillID, Version: d.Version, Digest: digest, Payload: payload}, true
}

func (s *Service) squadEntityWrite(w http.ResponseWriter, r *http.Request) {
	key, ok := squadWriteDoor(w, r)
	if !ok {
		return
	}
	var req contract.SquadEntityRequest
	if !squadBody(w, r, &req) {
		return
	}
	if req.ExpectedVersion < 0 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "expected_version must be nonnegative.")
		return
	}
	catalog, err := s.core().Catalog(r.Context())
	if err != nil {
		daemonports.WriteSquadFailure(w, err, true)
		return
	}
	var row squadstore.SquadEntityRow
	switch req.Kind {
	case "definition":
		row, ok = buildSquadDefinitionRow(w, req, catalog)
	case "team":
		row, ok = buildSquadTeamRow(w, req, catalog)
	case "skill":
		row, ok = buildSquadSkillRow(w, req)
	default:
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "kind must be definition, team or skill.")
		return
	}
	if !ok {
		return
	}
	version, err := squadstore.New(s.core().Store.DB()).SaveSquadEntity(context.WithoutCancel(r.Context()), row,
		req.ExpectedVersion, key, squadLimits())
	if err != nil {
		daemonports.WriteSquadFailure(w, err, false)
		return
	}
	httptransport.WriteJSON(w, contract.SquadEntityReply{
		CatalogVersion: version, ID: row.ID, Version: row.Version, Digest: row.Digest})
}

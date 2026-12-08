package squadhttp

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Core reads the store-backed squad catalog, settings and launch snapshots.
type Core struct {
	Store *store.Store
	// PlaceLookup resolves a known place ID; nil searches PlaceList.
	PlaceLookup func(context.Context, string) (projects.Scope, bool)
	// PlaceList lists the Projects this machine knows.
	PlaceList func(context.Context) []projects.Place
}

func squadLimits() squadstore.SquadLimits {
	return squadstore.SquadLimits{
		Entities:     httptransport.CapacityLimit(capacity.SquadEntities),
		SettingsRows: httptransport.CapacityLimit(capacity.SquadSettingsRows),
		Receipts:     httptransport.CapacityLimit(capacity.SquadReceipts),
	}
}

func (c *Core) KnownPlace(ctx context.Context, placeID string) (projects.Scope, bool) {
	if c.PlaceLookup != nil {
		return c.PlaceLookup(ctx, placeID)
	}
	for _, p := range c.Places(ctx) {
		if p.ID == placeID {
			return projects.ResolveScope(p.Path)
		}
	}
	return projects.Scope{}, false
}

func (c *Core) Places(ctx context.Context) []projects.Place {
	if c.PlaceList != nil {
		return c.PlaceList(ctx)
	}
	return nil
}

func (c *Core) Catalog(ctx context.Context) (squad.Catalog, error) {
	version, rows, err := squadstore.New(c.Store.DB()).SquadCatalogRows(ctx, false)
	if err != nil {
		return squad.Catalog{}, err
	}
	out := squad.Builtins()
	out.CatalogVersion = version
	for _, row := range rows {
		switch row.Kind {
		case "definition":
			var d squad.Definition
			if err := json.Unmarshal(row.Payload, &d); err != nil || d.DefinitionID != row.ID ||
				d.Version != row.Version || d.Digest != row.Digest {
				return squad.Catalog{}, errors.New("invalid catalog definition")
			}
			out.Definitions = append(out.Definitions, d)
		case "team":
			var d squad.Team
			if err := json.Unmarshal(row.Payload, &d); err != nil || d.TeamID != row.ID ||
				d.Version != row.Version || d.Digest != row.Digest {
				return squad.Catalog{}, errors.New("invalid catalog team")
			}
			out.Teams = append(out.Teams, d)
		case "skill":
			var d squad.Skill
			if err := json.Unmarshal(row.Payload, &d); err != nil || d.SkillID != row.ID ||
				d.Version != row.Version || d.Digest != row.Digest {
				return squad.Catalog{}, errors.New("invalid catalog skill")
			}
			out.Skills = append(out.Skills, d)
		default:
			return squad.Catalog{}, errors.New("invalid catalog kind")
		}
	}
	return out, nil
}

func squadRows(rows []squadstore.SquadSettingRow) (map[string]squadstore.SquadSettingRow, error) {
	out := map[string]squadstore.SquadSettingRow{}
	for _, row := range rows {
		if !json.Valid(row.Payload) {
			return nil, errors.New("invalid setting payload")
		}
		out[row.DefinitionID] = row
	}
	return out, nil
}

func squadOverrideRow(row squadstore.SquadSettingRow) (squad.Override, error) {
	if row.Version == 0 {
		return squad.Override{}, nil
	}
	var v squad.Override
	err := json.Unmarshal(row.Payload, &v)
	return v, err
}

func squadMotionRow(row squadstore.SquadSettingRow) (squad.MotionOverride, error) {
	if row.Version == 0 {
		return squad.MotionOverride{}, nil
	}
	var v squad.MotionOverride
	err := json.Unmarshal(row.Payload, &v)
	return v, err
}

func (c *Core) AutoDispatchEnabled(ctx context.Context) (bool, error) {
	rows, err := squadstore.New(c.Store.DB()).SquadSettings(ctx, "global")
	if err != nil {
		return false, err
	}
	settings, err := squadRows(rows)
	if err != nil {
		return false, err
	}
	value, err := squadMotionRow(settings[""])
	if err != nil {
		return false, err
	}
	return value.AutoDispatch == nil || *value.AutoDispatch, nil
}

func squadDefaultChoices(d squad.Definition) []squad.Choice {
	out := make([]squad.Choice, 0, len(d.Skills))
	for _, r := range d.Skills {
		out = append(out, squad.Choice{ID: r.ID, Version: r.Version, Enabled: r.Enabled})
	}
	return out
}

func (c *Core) Effective(ctx context.Context, scope projects.Scope, placeID string) (squad.Effective, error) {
	catalog, err := c.Catalog(ctx)
	if err != nil {
		return squad.Effective{}, err
	}
	globalRows, err := squadstore.New(c.Store.DB()).SquadSettings(ctx, "global")
	if err != nil {
		return squad.Effective{}, err
	}
	global, err := squadRows(globalRows)
	if err != nil {
		return squad.Effective{}, err
	}
	project := map[string]squadstore.SquadSettingRow{}
	if scope.ID != "global" {
		rows, err := squadstore.New(c.Store.DB()).SquadSettings(ctx, scope.ID)
		if err != nil {
			return squad.Effective{}, err
		}
		project, err = squadRows(rows)
		if err != nil {
			return squad.Effective{}, err
		}
	}
	gm, err := squadMotionRow(global[""])
	if err != nil {
		return squad.Effective{}, err
	}
	pm, err := squadMotionRow(project[""])
	if err != nil {
		return squad.Effective{}, err
	}
	out := squad.Effective{
		PlaceID: placeID, ScopeID: scope.ID, ScopeKind: scope.Kind,
		Motion:              squad.Resolve(true, gm.Motion, global[""].Version, pm.Motion, project[""].Version),
		AutoDispatch:        squad.Resolve(true, gm.AutoDispatch, global[""].Version, (*bool)(nil), 0),
		AutoDispatchVersion: global[""].Version,
		Personas:            make([]squad.EffectivePersona, 0, len(catalog.Definitions)),
	}
	out.MotionSettingsVersion = project[""].Version
	if scope.ID == "global" {
		out.MotionSettingsVersion = global[""].Version
	}
	for _, d := range catalog.Definitions {
		gRow, pRow := global[d.DefinitionID], project[d.DefinitionID]
		g, err := squadOverrideRow(gRow)
		if err != nil {
			return squad.Effective{}, err
		}
		p, err := squadOverrideRow(pRow)
		if err != nil {
			return squad.Effective{}, err
		}
		defaultEligible := d.Builtin
		version := pRow.Version
		if scope.ID == "global" {
			version = gRow.Version
		}
		e := squad.EffectivePersona{
			DefinitionID: d.DefinitionID, Version: version,
			Handbook:       squad.Resolve("", g.Handbook, gRow.Version, p.Handbook, pRow.Version),
			GlobalHandbook: squad.Resolve("", g.Handbook, gRow.Version, (*string)(nil), 0),
			AutoAssign:     squad.Resolve(defaultEligible, g.AutoAssign, gRow.Version, p.AutoAssign, pRow.Version),
			Skills:         squad.Resolve(squadDefaultChoices(d), g.Skills, gRow.Version, p.Skills, pRow.Version),
		}
		out.Personas = append(out.Personas, e)
	}
	return out, nil
}

func (c *Core) Scope(ctx context.Context, placeID, scopeID string) (projects.Scope, error) {
	if placeID != "" && scopeID != "" {
		return projects.Scope{}, errors.New("scope_mismatch")
	}
	if placeID == "" && scopeID == "" {
		return projects.Scope{Kind: "global", ID: "global"}, nil
	}
	if placeID != "" {
		scope, ok := c.KnownPlace(ctx, placeID)
		if !ok {
			return projects.Scope{}, errors.New("unknown_project")
		}
		return scope, nil
	}
	ids, err := squadstore.New(c.Store.DB()).SquadScopes(ctx)
	if err != nil {
		return projects.Scope{}, err
	}
	for _, id := range ids {
		if id == scopeID {
			kind := projects.ScopeRepository
			if strings.HasPrefix(id, "place:") {
				kind = projects.ScopePlace
			}
			return projects.Scope{Kind: kind, ID: id}, nil
		}
	}
	for _, p := range c.Places(ctx) {
		if scope, ok := projects.ResolveScope(p.Path); ok && scope.ID == scopeID {
			return scope, nil
		}
	}
	return projects.Scope{}, errors.New("unknown_project")
}

var errSquadLaunchSkill = errors.New("unknown_skill_version")

func (c *Core) ResolveSnapshot(ctx context.Context, personaID, projectPath string) (json.RawMessage, error) {
	snapshot, err := c.ResolveLaunch(ctx, personaID, projectPath)
	if err != nil {
		return nil, err
	}
	return json.Marshal(snapshot)
}

// ResolveLaunch reads the complete, versioned value for one session start.
// Its caller owns publication and persistence of the returned snapshot. An
// empty projectPath selects global settings; a nonempty path must resolve to
// an absolute Project path.
func (c *Core) ResolveLaunch(ctx context.Context, personaID, projectPath string) (squad.LaunchSnapshot, error) {
	scope := projects.Scope{Kind: "global", ID: "global"}
	if projectPath != "" {
		resolved, ok := projects.ResolveScope(projectPath)
		if !ok {
			return squad.LaunchSnapshot{}, daemonports.ErrSquadLaunchProject
		}
		scope = resolved
	}
	catalog, err := c.Catalog(ctx)
	if err != nil {
		return squad.LaunchSnapshot{}, err
	}
	id, _ := squad.ResolveID(personaID)
	var definition *squad.Definition
	for i := range catalog.Definitions {
		if catalog.Definitions[i].DefinitionID == id {
			definition = &catalog.Definitions[i]
			break
		}
	}
	if definition == nil {
		return squad.LaunchSnapshot{}, daemonports.ErrSquadLaunchDefinition
	}
	effective, err := c.Effective(ctx, scope, "")
	if err != nil {
		return squad.LaunchSnapshot{}, err
	}
	var choice *squad.EffectivePersona
	for i := range effective.Personas {
		if effective.Personas[i].DefinitionID == id {
			choice = &effective.Personas[i]
			break
		}
	}
	if choice == nil {
		return squad.LaunchSnapshot{}, daemonports.ErrSquadLaunchDefinition
	}
	out := squad.LaunchSnapshot{
		DefinitionID: id, ScopeID: scope.ID, ScopeKind: scope.Kind,
		Definition: *definition,
		Handbook: squad.LaunchHandbook{
			Text: choice.Handbook.Value, Source: choice.Handbook.Source,
			Present: choice.Handbook.Present, Version: choice.Handbook.Version,
		},
		AutoAssignEnabled: choice.AutoAssign.Value,
		Skills:            []squad.LaunchSkill{},
	}
	for _, ref := range choice.Skills.Value {
		var selected *squad.Skill
		for i := range catalog.Skills {
			if catalog.Skills[i].SkillID == ref.ID && catalog.Skills[i].Version == ref.Version {
				selected = &catalog.Skills[i]
				break
			}
		}
		if selected == nil {
			if historical, ok := squad.HistoricalBuiltinSkill(ref.ID, ref.Version); ok {
				selected = &historical
			}
		}
		if selected == nil {
			row, ok, err := squadstore.New(c.Store.DB()).SquadEntityVersion(ctx, "skill", ref.ID, ref.Version)
			if err != nil {
				return squad.LaunchSnapshot{}, err
			}
			if !ok {
				return squad.LaunchSnapshot{}, errSquadLaunchSkill
			}
			var historical squad.Skill
			if err := json.Unmarshal(row.Payload, &historical); err != nil ||
				historical.SkillID != ref.ID || historical.Version != ref.Version ||
				historical.Digest != row.Digest {
				return squad.LaunchSnapshot{}, errSquadLaunchSkill
			}
			selected = &historical
		}
		out.Skills = append(out.Skills, squad.LaunchSkill{
			ID: ref.ID, Version: ref.Version, Enabled: ref.Enabled, Skill: *selected,
		})
	}
	return out, nil
}

// SessionRole keeps the presentation tied to the current provider process,
// including launches that predate this daemon. It never uses a task title.
func (c *Core) SessionRole(ctx context.Context, row session.Session) string {
	id, err := squadstore.NewLaunch(c.Store.DB()).SquadRoleForLaunch(ctx, row.SquadLaunchID, row.ID)
	if err != nil {
		log.Printf("squad role reading: %v", err)
		return ""
	}
	// The presentation catalog retains short IDs for built-in roles.
	return strings.TrimPrefix(id, "clawdline.persona.")
}

// RequireWorkActor makes a Board agent mutation prove the active root
// Session that owns the Epic. Legacy sessions without a snapshot retain their
// prior machine-token path; a bound launch never gets that fallback.
func (c *Core) RequireWorkActor(w http.ResponseWriter, r *http.Request, conversationID string) bool {
	capability := r.Header.Get(httptransport.SquadSessionCapabilityHeader)
	actor, bound, err := squadstore.NewLaunch(c.Store.DB()).AuthenticateSquadActor(r.Context(), capability)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The Session actor could not be checked.")
		return false
	}
	if bound && actor.ConversationID == conversationID {
		return true
	}
	if !bound && capability == "" {
		_, _, hasSnapshot, err := squadstore.NewLaunch(c.Store.DB()).SquadSnapshotForConversation(r.Context(), conversationID)
		if err != nil {
			httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The Session actor could not be checked.")
			return false
		}
		if !hasSnapshot {
			return true
		}
	}
	httptransport.WriteRefusal(w, http.StatusForbidden, "session_actor_required", "The current owner Session's squad capability is required.")
	return false
}

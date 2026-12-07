package projectassistants

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/projectsops"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// This independent route leaves every valid Bot ID (including "projects")
// available under /v1/project-assistants/. It never initializes a Host/provider.
func (s *botHTTP) projectAssistantTargetsRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	encoded, err := s.projectAssistantTargetsReply(r)
	if err != nil {
		paWriteHTTPFailure(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(encoded)
}

func (s *botHTTP) projectAssistantTargetsAuthority(ctx context.Context, machine string) (app.Authority, error) {
	return s.projectAssistantMachineAuthority(ctx, machine, false)
}

// projectAssistantMachineAuthority is a person's authority over this machine's
// Bots as a whole, for metadata that belongs to no single Bot.
func (s *botHTTP) projectAssistantMachineAuthority(ctx context.Context, machine string, write bool) (app.Authority, error) {
	i, err := s.hostRuntime().Identity()
	if err != nil {
		return app.Authority{}, err
	}
	if machine == "" || machine != i.MachineID {
		return app.Authority{}, paHTTPFailure(pa.ScopeDenied, "machine_id")
	}
	a := httptransport.AccessFromContext(ctx)
	if !a.Present() {
		return app.Authority{}, paHTTPFailure(pa.ScopeDenied, "gate_proof")
	}
	if _, _, _, _, _, err = s.hostRuntime().projectAssistantHuman(ctx, a, i); err != nil {
		return app.Authority{}, err
	}
	s.projectAssistants.mu.RLock()
	host := s.projectAssistants.host
	s.projectAssistants.mu.RUnlock()
	if host == nil {
		// A default-off metadata read must not install feature tables or enable
		// anything. Retained history uses the existing Source access policy.
		return app.Authority{}, paHTTPFailure(pa.Disabled, "source_feature")
	}
	authority, err := s.hostRuntime().projectAssistantAuthority(ctx, pa.BotKey{MachineID: machine}, write)
	if err != nil {
		return authority, err
	}
	if err = pa.CheckSource(authority.Source, write); err != nil {
		return authority, err
	}
	if authority.Source.MachineID != machine || authority.PrincipalID == "" || authority.ReaderID == "" || authority.AuthorizationRevision == "" {
		return authority, paHTTPFailure(pa.ScopeDenied, "source_authority")
	}
	if authority.Source.State != pa.SourceOnline || !authority.Source.Fresh {
		return authority, paHTTPFailure(pa.Offline, "source")
	}
	if authority.Source.Access == pa.Hidden {
		return authority, paHTTPFailure(pa.Disabled, "source_feature")
	}
	return authority, nil
}

func (s *botHTTP) paTargetsRegistry() (projectsops.ProjectRegistrySnapshot, error) {
	registry, err := projectsops.ReadProjectRegistry(s.projectRegistry(), s.icons.Label)
	switch {
	case errors.Is(err, projects.ErrPlaceRegistryFull):
		return registry, paHTTPFailure(pa.CapacityFull, "project_registry")
	case errors.Is(err, projectsops.ErrAmbiguousRegisteredProject):
		return registry, paHTTPFailure(pa.ScopeDenied, "ambiguous_project")
	case errors.Is(err, projectsops.ErrInvalidRegisteredLabel):
		return registry, paHTTPFailure(pa.StaleVersion, "project_label")
	case err != nil:
		return registry, paHTTPFailure(pa.StaleVersion, "project_registry")
	}
	return registry, nil
}

func (s *botHTTP) projectAssistantTargetCatalog(machine string, choices []contract.RegisteredProjectChoice) []contract.ProjectAssistantProjectOption {
	items := make([]contract.ProjectAssistantProjectOption, 0, len(choices))
	for _, choice := range choices {
		grid, _ := s.icons.Resolve(choice.Path)
		row := contract.ProjectAssistantProjectOption{Label: choice.Label, Icon: daemonports.WireIcon(grid),
			Target: contract.ProjectAssistantProjectSelection{MachineID: machine, ProjectID: choice.ID}}
		if choice.Eligibility == contract.ProjectEligibilityNotRegistered {
			row.Eligibility, row.Path = choice.Eligibility, choice.Path
		}
		items = append(items, row)
	}
	return items
}

func paTargetsBinding(authority app.Authority, revision string) ([sha256.Size]byte, error) {
	// Observation time changes on each fresh read; every authorization and
	// source-policy field remains part of the binding and publication fence.
	authority.Source.ObservedAt = time.Time{}
	encoded, err := json.Marshal(struct {
		Version   string
		Authority app.Authority
		Revision  string
	}{"project-assistant-targets.v1", authority, revision})
	return sha256.Sum256(encoded), err
}

func paTargetsCursor(key []byte, binding [sha256.Size]byte, after string) string {
	data := append(append([]byte{}, binding[:]...), []byte(after)...)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("project-assistant-targets.v1\x00"))
	_, _ = mac.Write(data)
	return base64.RawURLEncoding.EncodeToString(append(data, mac.Sum(nil)...))
}

func paTargetsStart(cursor string, key []byte, binding [sha256.Size]byte, items []contract.ProjectAssistantProjectOption) (int, error) {
	if cursor == "" {
		return 0, nil
	}
	// Fixed cryptographic framing, not a new configurable capacity bound. Test
	// the encoded length before allocating from an untrusted query value.
	size := sha256.Size*2 + len(projects.PlaceID(""))
	if len(cursor) != base64.RawURLEncoding.EncodedLen(size) {
		return 0, paHTTPFailure(pa.CursorExpired, "projects_cursor")
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	if err != nil || len(data) != size {
		return 0, paHTTPFailure(pa.CursorExpired, "projects_cursor")
	}
	after := string(data[sha256.Size : size-sha256.Size])
	if !hmac.Equal([]byte(cursor), []byte(paTargetsCursor(key, binding, after))) {
		return 0, paHTTPFailure(pa.CursorExpired, "projects_cursor")
	}
	for i, item := range items {
		if item.Target.ProjectID == after && i+1 < len(items) {
			return i + 1, nil
		}
	}
	// A cursor always names a real nonterminal boundary. Never fabricate an
	// empty page for a deleted, invented or final row.
	return 0, paHTTPFailure(pa.CursorExpired, "projects_cursor")
}

func paTargetsEncodePage(response contract.ProjectAssistantProjectsResponse) ([]byte, bool, error) {
	encoded, err := json.Marshal(response)
	if err != nil {
		return nil, false, err
	}
	encoded = append(encoded, '\n') // the HTTP JSON encoder's complete body
	// machinePlan replies on read:<request>. Existing requestName accepts at
	// most 128 printable bytes; '<' has the maximum JSON expansion per byte.
	// This derives an upper bound from that existing rule, not an extra limit.
	// The paired Cloud budget test fails if requestName or machinePlan changes.
	replyName := "read:" + strings.Repeat("<", 128)
	cloudSize, err := cloudops.ProjectAssistantReadReplySize(replyName, http.StatusOK, encoded)
	if err != nil {
		return nil, false, err
	}
	fits := len(encoded) <= cloudops.ReadPlaintextBytesLimit && cloudSize <= cloudops.ReadPlaintextBytesLimit
	return encoded, fits, nil
}

func (s *botHTTP) projectAssistantTargetsReply(r *http.Request) ([]byte, error) {
	if r.Method != http.MethodGet || httptransport.RoutePath(r) != "/v1/project-assistant-targets" {
		return nil, paHTTPFailure(pa.Invalid, "route")
	}
	fields := []string{"machine_id", "cursor", "page_size"}
	values := r.URL.Query()
	flags := []string{"include_gemini", "include_known"}
	for _, flag := range flags {
		if values.Has(flag) {
			fields = append(fields, flag)
		}
	}
	query, err := paHTTPQuery(r, fields...)
	if err != nil {
		return nil, err
	}
	for _, flag := range flags {
		if query.Has(flag) && query.Get(flag) != "true" {
			return nil, paHTTPFailure(pa.Invalid, flag)
		}
	}
	size, err := paHTTPNumber(query, "page_size")
	if err != nil || size < 1 || size > pa.MaxPageRows {
		return nil, paHTTPFailure(pa.Invalid, "page_size")
	}
	machine := query.Get("machine_id")
	authority, err := s.projectAssistantTargetsAuthority(r.Context(), machine)
	if err != nil {
		return nil, err
	}
	registry, err := s.paTargetsRegistry()
	if err != nil {
		return nil, err
	}
	var recent []projects.Place
	if query.Has("include_known") && s.RecentPlaces != nil {
		// The same gated read as /v1/places. The target endpoint adds no
		// project filesystem probes or canonical scope checks of its own.
		recent = s.RecentPlaces(r.Context())
	}
	choices := projectsops.ProjectCatalogChoices(registry, recent)
	sort.Slice(choices, func(i, j int) bool { return choices[i].ID < choices[j].ID })
	metadata, err := json.Marshal(struct {
		Registry projectsops.ProjectRegistrySnapshot
		Choices  []contract.RegisteredProjectChoice
	}{registry, choices})
	if err != nil {
		return nil, paHTTPFailure(pa.StaleVersion, "project_registry")
	}
	digest := sha256.Sum256(metadata)
	revision := hex.EncodeToString(digest[:])
	items := s.projectAssistantTargetCatalog(machine, choices)
	binding, err := paTargetsBinding(authority, revision)
	if err != nil {
		return nil, err
	}
	// Read an existing daemon secret only. A metadata read creates no token,
	// cursor cache or per-principal state; rotating the token expires cursors.
	secret, err := s.gate().ReadLocalToken()
	if err != nil || secret == "" {
		return nil, paHTTPFailure(pa.Revoked, "cursor_key")
	}
	start, err := paTargetsStart(query.Get("cursor"), []byte(secret), binding, items)
	if err != nil {
		return nil, err
	}
	source, err := paWireSourceStatus(authority.Source)
	if err != nil {
		return nil, err
	}
	agents := []contract.ProjectAssistantAgent{contract.ProjectAssistantAgentClaude, contract.ProjectAssistantAgentCodex, contract.ProjectAssistantAgentGrok}
	// Earlier consoles reject the entire catalog when they encounter an unknown agent.
	if query.Has("include_gemini") {
		agents = contract.ProjectAssistantAgentValues
	}
	response := contract.ProjectAssistantProjectsResponse{ContractVersion: pa.ContractVersion, Source: source,
		Agents:   agents,
		Revision: revision, Items: []contract.ProjectAssistantProjectOption{}, PersonalWorkspace: true}
	var encoded []byte
	if start == len(items) {
		var fits bool
		encoded, fits, err = paTargetsEncodePage(response)
		if err != nil {
			return nil, err
		}
		if !fits {
			return nil, paHTTPFailure(pa.CapacityFull, "projects_reply")
		}
	}
	for end := start + 1; end <= len(items) && end-start <= int(size); end++ {
		response.Items = items[start:end]
		response.HasMore = end < len(items)
		response.NextCursor = ""
		if response.HasMore {
			response.NextCursor = paTargetsCursor([]byte(secret), binding, items[end-1].Target.ProjectID)
		}
		candidate, fits, err := paTargetsEncodePage(response)
		if err != nil {
			return nil, err
		}
		if fits {
			encoded = candidate
		}
		// Check all allowed prefixes: the final catalog row removes the
		// cursor and can fit even when the preceding prefix narrowly cannot.
	}
	if encoded == nil {
		return nil, paHTTPFailure(pa.CapacityFull, "projects_reply")
	}
	if s.projectAssistantTargetsBeforePublish != nil {
		s.projectAssistantTargetsBeforePublish()
	}
	currentRegistry, err := s.paTargetsRegistry()
	if err != nil {
		return nil, err
	}
	if !slices.Equal(registry.Choices, currentRegistry.Choices) || !slices.Equal(registry.Hidden, currentRegistry.Hidden) {
		return nil, paHTTPFailure(pa.CursorExpired, "project_registry_changed")
	}
	current, err := s.projectAssistantTargetsAuthority(r.Context(), machine)
	if err != nil {
		return nil, err
	}
	currentBinding, err := paTargetsBinding(current, revision)
	if err != nil {
		return nil, err
	}
	if currentBinding != binding {
		return nil, paHTTPFailure(pa.Revoked, "source_authority_changed")
	}
	return encoded, r.Context().Err()
}

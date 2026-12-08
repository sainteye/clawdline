// Package manifest joins the daemon's HTTP authorization policies with the
// paired-device operation vocabulary.
package manifest

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/sainteye/clawdline/internal/domain/cloudvocab"
)

//go:embed operations.json
var operationsJSON []byte

type PolicyID string

const (
	DeviceDefault         PolicyID = "device_default"
	Open                  PolicyID = "open"
	OpenReadOnlyWrite     PolicyID = "open_read_only_write"
	NoStore               PolicyID = "no_store"
	ReadOnlyWrite         PolicyID = "read_only_write"
	Machine               PolicyID = "machine"
	MachineHandler        PolicyID = "machine_handler"
	SendPeer              PolicyID = "send_peer"
	MachineOrSend         PolicyID = "machine_or_send"
	MachineBoard          PolicyID = "machine_board"
	Orchestrator          PolicyID = "orchestrator"
	Squad                 PolicyID = "squad"
	SquadPackages         PolicyID = "squad_packages"
	ToolLibrary           PolicyID = "tool_library"
	Push                  PolicyID = "push"
	DispatchPolicy        PolicyID = "dispatch_policy"
	Sessions              PolicyID = "sessions"
	Projects              PolicyID = "projects"
	ProjectAssistants     PolicyID = "project_assistants"
	ChartersSubtree       PolicyID = "charters_subtree"
	OrchestratorTasks     PolicyID = "orchestrator_tasks"
	OrchestratorProposals PolicyID = "orchestrator_proposals"
	LocalOnly             PolicyID = "local_only"
	LocalOrSend           PolicyID = "local_or_send"
	MachineOnly           PolicyID = "machine_only"
	MachineOrSendMsg      PolicyID = "machine_or_send_msg"
)

// Scope summarizes the gate policy, including any alternate or path-specific
// credentials. A scope describes the gate; a handler can impose narrower rules.
type Scope string

const (
	ScopeOpen       Scope = "open"
	ScopeDevice     Scope = "device"
	ScopeLocal      Scope = "local"
	ScopeMachine    Scope = "machine"
	ScopeTaskSecret Scope = "task_secret"
	ScopeMixed      Scope = "mixed"
)

type policySpec struct {
	scope        Scope
	writeMessage bool
}

var policies = map[PolicyID]policySpec{
	DeviceDefault:         {ScopeDevice, false},
	Open:                  {ScopeOpen, false},
	OpenReadOnlyWrite:     {ScopeOpen, false},
	NoStore:               {ScopeDevice, false},
	ReadOnlyWrite:         {ScopeDevice, false},
	Machine:               {ScopeMachine, false},
	MachineHandler:        {ScopeMachine, false},
	SendPeer:              {ScopeDevice, true},
	MachineOrSend:         {ScopeMixed, true},
	MachineBoard:          {ScopeMixed, true},
	Orchestrator:          {ScopeMachine, true},
	Squad:                 {ScopeMixed, true},
	SquadPackages:         {ScopeDevice, true},
	ToolLibrary:           {ScopeMixed, true},
	Push:                  {ScopeDevice, false},
	DispatchPolicy:        {ScopeLocal, true},
	Sessions:              {ScopeMixed, false},
	Projects:              {ScopeMixed, false},
	ProjectAssistants:     {ScopeDevice, false},
	ChartersSubtree:       {ScopeMixed, false},
	OrchestratorTasks:     {ScopeTaskSecret, false},
	OrchestratorProposals: {ScopeTaskSecret, false},
	LocalOnly:             {ScopeLocal, true},
	LocalOrSend:           {ScopeDevice, true},
	MachineOnly:           {ScopeMachine, true},
	MachineOrSendMsg:      {ScopeMixed, true},
}

// HTTPRoute declares the gate for a mux pattern or an unregistered fallback
// prefix. The method is the API inventory's label; handlers enforce methods.
type HTTPRoute struct {
	Method   string   `json:"method,omitempty"`
	Pattern  string   `json:"pattern"`
	Domain   string   `json:"domain"`
	Policy   PolicyID `json:"policy"`
	Scope    Scope    `json:"scope"`
	WriteMsg string   `json:"write_msg,omitempty"`
}

// CloudOperation is a vocabulary entry joined to its registered mux pattern.
// An empty HTTPRoutePattern denotes an operation with no local HTTP route.
type CloudOperation struct {
	Op               string
	Kind             cloudvocab.Kind
	WriteGate        bool
	ReadLevel        bool
	DeviceActor      bool
	LocalExemption   bool
	LocalMethod      string
	HTTPRoutePattern string
	HandDecoded      bool
	Implemented      bool
}

type cloudLink struct {
	Op               string `json:"op"`
	HTTPRoutePattern string `json:"http_route_pattern"`
}

type document struct {
	HTTPRoutes      []HTTPRoute `json:"http_routes"`
	Fallbacks       []HTTPRoute `json:"fallbacks"`
	CloudOperations []cloudLink `json:"cloud_operations"`
}

// Manifest is an immutable index of the validated HTTP and Cloud contracts.
type Manifest struct {
	routes    []HTTPRoute
	fallbacks []HTTPRoute
	byPattern map[string]HTTPRoute
	cloud     []CloudOperation
}

var loadEmbedded = sync.OnceValues(func() (*Manifest, error) { return Parse(operationsJSON) })

// Load validates the embedded manifest and joins it to the embedded vocabulary.
func Load() (*Manifest, error) { return loadEmbedded() }

// Parse validates operation manifest bytes against the embedded Cloud vocabulary.
func Parse(raw []byte) (*Manifest, error) {
	vocabulary, err := cloudvocab.Operations()
	if err != nil {
		return nil, err
	}
	return parse(raw, vocabulary)
}

// MatchesEmbedded reports whether raw is the manifest used by this build.
func MatchesEmbedded(raw []byte) bool { return bytes.Equal(raw, operationsJSON) }

func mustLoad() *Manifest {
	m, err := Load()
	if err != nil {
		panic(err)
	}
	return m
}

// HTTPRoutes returns the registered route policies in pattern order.
func HTTPRoutes() []HTTPRoute { return slices.Clone(mustLoad().routes) }

// HTTPRouteForPattern looks up a registered pattern by exact identity.
func HTTPRouteForPattern(pattern string) (HTTPRoute, bool) {
	route, ok := mustLoad().byPattern[pattern]
	return route, ok
}

// Fallbacks returns the policies for unregistered namespace subpaths.
func Fallbacks() []HTTPRoute { return slices.Clone(mustLoad().fallbacks) }

// CloudOperations returns the complete relay allowlist in operation order.
func CloudOperations() []CloudOperation { return slices.Clone(mustLoad().cloud) }

func parse(raw []byte, vocabulary []cloudvocab.Operation) (*Manifest, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var d document
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("operation manifest: %w", err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("operation manifest: trailing data after the document")
	}
	m := &Manifest{routes: d.HTTPRoutes, fallbacks: d.Fallbacks, byPattern: make(map[string]HTTPRoute, len(d.HTTPRoutes))}
	if err := validateRoutes(d.HTTPRoutes, false); err != nil {
		return nil, err
	}
	if err := validateRoutes(d.Fallbacks, true); err != nil {
		return nil, err
	}
	for _, r := range d.HTTPRoutes {
		m.byPattern[r.Pattern] = r
	}
	for _, r := range d.Fallbacks {
		if _, registered := m.byPattern[r.Pattern]; registered {
			return nil, fmt.Errorf("operation manifest: fallback %s duplicates a registered pattern", r.Pattern)
		}
	}
	if err := m.joinCloud(d.CloudOperations, vocabulary); err != nil {
		return nil, err
	}
	return m, nil
}

func validateRoutes(rows []HTTPRoute, fallback bool) error {
	if len(rows) == 0 {
		return fmt.Errorf("operation manifest: no HTTP routes (fallback=%t)", fallback)
	}
	previous := ""
	for _, r := range rows {
		p := strings.TrimSuffix(r.Pattern, "/")
		if p == "" || !strings.HasPrefix(p, "/") || path.Clean(p) != p || strings.ContainsAny(p, " \t\r\n%?#{*}\\") {
			return fmt.Errorf("operation manifest: invalid HTTP pattern %q", r.Pattern)
		}
		if r.Pattern <= previous {
			return fmt.Errorf("operation manifest: duplicate or unsorted HTTP pattern %s", r.Pattern)
		}
		previous = r.Pattern
		if r.Domain == "" {
			return fmt.Errorf("operation manifest: %s has no domain", r.Pattern)
		}
		if fallback {
			if p == r.Pattern || r.Method != "" {
				return fmt.Errorf("operation manifest: fallback %s must be a method-independent subtree", r.Pattern)
			}
		} else if r.Method != "*" && r.Method != "GET" && r.Method != "POST" {
			return fmt.Errorf("operation manifest: %s has invalid method %q", r.Pattern, r.Method)
		}
		spec, ok := policies[r.Policy]
		if !ok {
			return fmt.Errorf("operation manifest: %s has invalid policy %q", r.Pattern, r.Policy)
		}
		if r.Scope != spec.scope {
			return fmt.Errorf("operation manifest: %s with %s has scope %q, want %q", r.Pattern, r.Policy, r.Scope, spec.scope)
		}
		if spec.writeMessage != (strings.TrimSpace(r.WriteMsg) != "") {
			return fmt.Errorf("operation manifest: %s with %s has an incorrect write_msg declaration", r.Pattern, r.Policy)
		}
	}
	return nil
}

func (m *Manifest) joinCloud(links []cloudLink, vocabulary []cloudvocab.Operation) error {
	byOp := make(map[string]string, len(links))
	previous := ""
	for _, link := range links {
		if link.Op <= previous {
			return fmt.Errorf("operation manifest: duplicate or unsorted Cloud operation %q", link.Op)
		}
		previous = link.Op
		if _, ok := m.byPattern[link.HTTPRoutePattern]; !ok {
			return fmt.Errorf("operation manifest: Cloud operation %s links to unknown HTTP pattern %q", link.Op, link.HTTPRoutePattern)
		}
		byOp[link.Op] = link.HTTPRoutePattern
	}

	m.cloud = make([]CloudOperation, 0, len(vocabulary))
	for _, word := range vocabulary {
		if word.Kind == cloudvocab.Read && word.WriteGate {
			return fmt.Errorf("operation manifest: Cloud read %s cannot require the write gate", word.Op)
		}
		pattern, linked := byOp[word.Op]
		if (word.Local != nil) != linked {
			return fmt.Errorf("operation manifest: Cloud operation %s has an incorrect HTTP linkage", word.Op)
		}
		op := CloudOperation{
			Op: word.Op, Kind: word.Kind, WriteGate: word.WriteGate,
			ReadLevel:   word.Kind == cloudvocab.Command && !word.WriteGate,
			HandDecoded: word.Decode.Hand != "", Implemented: word.Console != cloudvocab.NoMachineRoute,
			HTTPRoutePattern: pattern,
		}
		if linked {
			delete(byOp, word.Op)
			op.DeviceActor = word.Local.Device
			op.LocalExemption = word.Local.LocalExemption
			op.LocalMethod = word.Local.Method
			for _, shape := range word.Shapes {
				route := m.routeForTemplate(shape.Path)
				if route.Pattern != pattern || (route.Method != "*" && route.Method != op.LocalMethod) {
					return fmt.Errorf("operation manifest: Cloud operation %s %s %s links to %s, resolves to %s %s",
						word.Op, op.LocalMethod, shape.Path, pattern, route.Method, route.Pattern)
				}
			}
		}
		m.cloud = append(m.cloud, op)
	}
	for _, link := range links {
		if _, unknown := byOp[link.Op]; unknown {
			return fmt.Errorf("operation manifest: Cloud operation %s is absent from the vocabulary", link.Op)
		}
	}
	return nil
}

// Route selection uses the literal part of a template. The runtime check also
// tests the concrete requests emitted by every decoder.
func (m *Manifest) routeForTemplate(template string) HTTPRoute {
	literal, _, dynamic := strings.Cut(template, "{")
	if !dynamic {
		if route, ok := m.byPattern[literal]; ok {
			return route
		}
	}
	var best HTTPRoute
	for _, r := range m.routes {
		if len(r.Pattern) > len(best.Pattern) && strings.HasSuffix(r.Pattern, "/") && strings.HasPrefix(literal, r.Pattern) {
			best = r
		}
	}
	return best
}

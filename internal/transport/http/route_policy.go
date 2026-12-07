package http

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/auth"
)

type writeRule uint8

const (
	// writeDefault enforces the gate's standard read-only refusal for paired
	// devices while allowing local console, Send-capable devices, and machine
	// credentials (on machine-scoped routes).
	writeDefault writeRule = iota
	// writeAllowReadOnly lets read-only paired devices reach the handler on a
	// changing method (the handler enforces its own narrower contract).
	writeAllowReadOnly
	// writeSendOnly requires auth.Send (not machine alone).
	writeSendOnly
	// writeMachineOnly requires the orchestrator credential.
	writeMachineOnly
	// writeMachineOrSend requires either the orchestrator credential or auth.Send.
	writeMachineOrSend
	// writeLocalOnly requires this machine's own local token.
	writeLocalOnly
	// writeLocalOrSend requires either this machine's local token or auth.Send.
	writeLocalOrSend
	// writeSquad allows machine credentials on squadAgentPath or local/Send.
	writeSquad
	// writeSquadPackages allows read-only preview/export and requires local/Send
	// (or squadAgentPath for machine) on mutating subpaths.
	writeSquadPackages
	// writeToolLibrary applies writeMachineOrLocalOrSend only to /v1/tool-library
	// and /v1/tool-library/prepare, falling back to writeDefault elsewhere.
	writeToolLibrary
	// writePush allows read-only paired devices on subscribe/unsubscribe/test and
	// applies writeDefault elsewhere.
	writePush
	// writeHandlerOwned defers write authorization to the handler itself
	// (e.g. dispatch and task-secret routes) after the default read-only guard.
	writeHandlerOwned
)

// routePolicy declares the gate's admission and write-authorization contract
// beside the route that registers the handler. Keeping the route pattern and
// its policy on the same row prevents the gate and mux from drifting apart.
type routePolicy struct {
	declared           bool
	open               bool
	noStore            bool
	machine            bool
	machineMatch       func(p string) bool
	localReadOnly      bool
	localReadOnlyMsg   string
	taskSecret         func(method, p string) bool
	readOnlyWriteMatch func(method, p string) bool
	write              writeRule
	writeMsg           string
}

var (
	policyDeviceDefault     = routePolicy{declared: true}
	policyOpen              = routePolicy{declared: true, open: true}
	policyOpenReadOnlyWrite = routePolicy{declared: true, open: true, write: writeAllowReadOnly}
	policyNoStore           = routePolicy{declared: true, noStore: true}
	policyReadOnlyWrite     = routePolicy{declared: true, write: writeAllowReadOnly}
	policyMachine           = routePolicy{declared: true, machine: true}
	policyMachineHandler    = routePolicy{declared: true, machine: true, write: writeHandlerOwned}
	policySendPeer          = routePolicy{declared: true, write: writeSendOnly, writeMsg: "This device may read, and not send peer work."}
	policyMachineOrSend     = routePolicy{declared: true, machine: true, write: writeMachineOrSend, writeMsg: "This device may read, and not send."}
	policyMachineBoard      = routePolicy{declared: true, machine: true, write: writeMachineOrSend, writeMsg: "This device may only read the board."}
	policyOrchestrator      = routePolicy{declared: true, machine: true, write: writeMachineOnly, writeMsg: "That needs the orchestrator token."}
	policySquad             = routePolicy{declared: true, machineMatch: squadAgentPath, write: writeSquad, writeMsg: "This device may read the squad, and not change it."}
	policySquadPackages     = routePolicy{declared: true, machineMatch: squadAgentPath, write: writeSquadPackages, writeMsg: "This device may read the squad, and not change it."}
	policyToolLibrary       = routePolicy{declared: true, machineMatch: toolLibraryMachinePath, write: writeToolLibrary, writeMsg: "Saving or preparing a tool needs send permission."}
	policyPush              = routePolicy{declared: true, write: writePush}
	policyDispatchPolicy    = routePolicy{
		declared:         true,
		localReadOnly:    true,
		localReadOnlyMsg: "Only this machine may read its dispatch policy.",
		write:            writeLocalOnly,
		writeMsg:         "Only this machine may read or change its dispatch policy.",
	}
	policySessions = routePolicy{
		declared:     true,
		machineMatch: sessionOutputsPath,
	}
	policyProjects = routePolicy{
		declared:     true,
		machineMatch: projectMachineSubpath,
	}
	policyProjectAssistants = routePolicy{
		declared:           true,
		readOnlyWriteMatch: projectAssistantMetadataWrite,
	}
	policyChartersSubtree = routePolicy{
		declared: true,
		machineMatch: func(p string) bool {
			return p == "/v1/project-assistant-charters/workflow"
		},
	}
	policyOrchestratorTasks = routePolicy{
		declared:   true,
		machine:    true,
		taskSecret: taskSecretTaskPath,
		write:      writeHandlerOwned,
	}
	policyOrchestratorProposals = routePolicy{
		declared:   true,
		machine:    true,
		taskSecret: taskSecretProposalPath,
		write:      writeHandlerOwned,
	}
)

func policyLocalOnly(msg string) routePolicy {
	return routePolicy{declared: true, write: writeLocalOnly, writeMsg: msg}
}

func policyLocalOrSend(msg string) routePolicy {
	return routePolicy{declared: true, write: writeLocalOrSend, writeMsg: msg}
}

func policyMachineOnly(msg string) routePolicy {
	return routePolicy{declared: true, machine: true, write: writeMachineOnly, writeMsg: msg}
}

func policyMachineOrSendMsg(msg string) routePolicy {
	return routePolicy{declared: true, machine: true, write: writeMachineOrSend, writeMsg: msg}
}

func toolLibraryMachinePath(p string) bool {
	return p == "/v1/tool-library" || p == "/v1/tool-library/prepare"
}

func sessionOutputsPath(p string) bool {
	rest, ok := strings.CutPrefix(p, "/v1/sessions/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	return len(parts) == 2 && parts[0] != "" && parts[1] == "outputs"
}

func projectMachineSubpath(p string) bool {
	rest, ok := strings.CutPrefix(p, "/v1/projects/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		return false
	}
	switch parts[1] {
	case "worktrees", "memory", "memory-dream", "memory-search", "memory-groups", "ops":
		return true
	}
	return false
}

func taskSecretProposalPath(method, p string) bool {
	return method == http.MethodPost && p == "/v1/orchestrator/proposals"
}

func taskSecretTaskPath(method, p string) bool {
	if !strings.HasPrefix(p, "/v1/orchestrator/tasks/") {
		return false
	}
	switch method {
	case http.MethodPost:
		return strings.HasSuffix(p, "/complete") || strings.HasSuffix(p, "/notify") ||
			strings.HasSuffix(p, "/landing") || strings.HasSuffix(p, "/progress") ||
			strings.HasSuffix(p, "/accepted") ||
			strings.HasSuffix(p, "/gate-evidence") || strings.HasSuffix(p, "/gate-result")
	case http.MethodGet:
		return strings.HasSuffix(p, "/inflight")
	}
	return false
}

func pushReadOnlyPath(p string) bool {
	return p == "/v1/push/subscribe" || p == "/v1/push/unsubscribe" || p == "/v1/push/test"
}

func squadPackageReadOnlyPath(p string) bool {
	return p == "/v1/squad-packages/preview" || p == "/v1/squad-packages/export"
}

type prefixPolicy struct {
	prefix string
	policy routePolicy
}

// routePolicyTable mirrors http.ServeMux's pattern precedence (exact pattern
// first, then longest trailing-slash subtree prefix) using the routes declared
// by Server.routeTable.
type routePolicyTable struct {
	exact     map[string]routePolicy
	prefixes  []prefixPolicy
	fallbacks []prefixPolicy
}

// VerifyDeclaredPolicies checks the complete mux table, including modules.
func VerifyDeclaredPolicies(s *Server) error {
	routes := s.routeTable()
	seen := make(map[string]string, len(routes))
	for _, rt := range routes {
		if !rt.policy.declared {
			return fmt.Errorf("route %s %s has no declared policy", rt.Method, rt.Pattern)
		}
		if previous, exists := seen[rt.Pattern]; exists {
			return fmt.Errorf("duplicate mux pattern %s (%s and %s)", rt.Pattern, previous, rt.Method)
		}
		seen[rt.Pattern] = rt.Method
	}
	return nil
}

func buildRoutePolicyTable(routes []route) *routePolicyTable {
	t := &routePolicyTable{
		exact: make(map[string]routePolicy, len(routes)),
		// Namespace fallbacks keep unregistered subpaths under these prefixes
		// aligned with their registered siblings (fail-closed, preserving
		// machine-scoped 501 responses for unknown sub-routes).
		fallbacks: []prefixPolicy{
			{prefix: "/v1/orchestrator/", policy: policyOrchestrator},
			{prefix: "/v1/cloud/peer/", policy: policySendPeer},
			{prefix: "/v1/browser/", policy: policyMachine},
			{prefix: "/v1/computer/", policy: policyMachine},
		},
	}
	seenPrefix := make(map[string]bool)
	for _, rt := range routes {
		pat := rt.Pattern
		if strings.HasSuffix(pat, "/") {
			if !seenPrefix[pat] {
				seenPrefix[pat] = true
				t.prefixes = append(t.prefixes, prefixPolicy{prefix: pat, policy: rt.policy})
			}
			continue
		}
		t.exact[pat] = rt.policy
	}
	sort.Slice(t.prefixes, func(i, j int) bool {
		if len(t.prefixes[i].prefix) != len(t.prefixes[j].prefix) {
			return len(t.prefixes[i].prefix) > len(t.prefixes[j].prefix)
		}
		return t.prefixes[i].prefix < t.prefixes[j].prefix
	})
	return t
}

// canonicalPolicyPath decodes each segment of a safe, cleaned route path so
// exact and prefix policy lookups agree with http.ServeMux's decoded route
// matching (e.g. /v1/settings/dispatch%2Dpolicy -> /v1/settings/dispatch-policy).
// If the path is not readable (contains %2F, %5C, %00, dot segments, or bad
// escapes), it is returned untouched so no separator can ever be synthesized.
func canonicalPolicyPath(p string) string {
	if p == "" || !strings.Contains(p, "%") || !readablePath(p) {
		return p
	}
	parts := strings.Split(p, "/")
	for i, part := range parts {
		if strings.Contains(part, "%") {
			parts[i] = decodeSegment(part)
		}
	}
	return strings.Join(parts, "/")
}

func (t *routePolicyTable) lookup(p string) (routePolicy, bool) {
	cp := canonicalPolicyPath(p)
	if pol, ok := t.exact[cp]; ok {
		return pol, true
	}
	for _, entry := range t.prefixes {
		if strings.HasPrefix(cp, entry.prefix) {
			return entry.policy, true
		}
	}
	for _, entry := range t.fallbacks {
		if strings.HasPrefix(cp, entry.prefix) {
			return entry.policy, true
		}
	}
	return policyDeviceDefault, false
}

func (p routePolicy) allowsMachine(path string) bool {
	if p.machine {
		return true
	}
	if p.machineMatch != nil {
		return p.machineMatch(canonicalPolicyPath(path))
	}
	return false
}

func (p routePolicy) allowsTaskSecret(method, path string) bool {
	return p.taskSecret != nil && p.taskSecret(method, canonicalPolicyPath(path))
}

func (p routePolicy) allowsReadOnlyWrite(method, path string) bool {
	cp := canonicalPolicyPath(path)
	switch p.write {
	case writeAllowReadOnly:
		return true
	case writePush:
		return pushReadOnlyPath(cp)
	case writeSquadPackages:
		return squadPackageReadOnlyPath(cp)
	}
	// readOnlyWriteMatch (e.g. projectAssistantMetadataWrite) intentionally
	// checks the raw route path so percent-encoded action verbs do not match.
	return p.readOnlyWriteMatch != nil && p.readOnlyWriteMatch(method, path)
}

func (p routePolicy) checkWrite(method, path string, machine bool, v auth.Verdict) (int, string, string) {
	if !isChange(method) {
		return 0, "", ""
	}
	send := v.Allowed && v.Caps.Has(auth.Send)
	if v.Allowed && !v.Local && !send && !machine && !p.allowsReadOnlyWrite(method, path) {
		return http.StatusForbidden, "forbidden", "This device may read, and not send."
	}
	cp := canonicalPolicyPath(path)
	switch p.write {
	case writeDefault, writeAllowReadOnly, writePush, writeHandlerOwned:
		return 0, "", ""
	case writeSendOnly:
		if !send {
			return http.StatusForbidden, "forbidden", p.writeMsg
		}
	case writeMachineOnly:
		if !machine {
			return http.StatusForbidden, "forbidden", p.writeMsg
		}
	case writeMachineOrSend:
		if !machine && !send {
			return http.StatusForbidden, "forbidden", p.writeMsg
		}
	case writeLocalOnly:
		if !(v.Allowed && v.Local) {
			return http.StatusForbidden, "forbidden", p.writeMsg
		}
	case writeLocalOrSend:
		if !(v.Allowed && (v.Local || send)) {
			return http.StatusForbidden, "forbidden", p.writeMsg
		}
	case writeToolLibrary:
		if toolLibraryMachinePath(cp) && !machine && !(v.Allowed && (v.Local || send)) {
			return http.StatusForbidden, "forbidden", p.writeMsg
		}
	case writeSquad:
		if machine && squadAgentPath(cp) {
			return 0, "", ""
		}
		if !(v.Allowed && (v.Local || send)) {
			return http.StatusForbidden, "forbidden", p.writeMsg
		}
	case writeSquadPackages:
		if squadPackageReadOnlyPath(cp) {
			if !v.Allowed {
				return http.StatusForbidden, "forbidden", "This device may not read squad packages."
			}
			return 0, "", ""
		}
		if machine && squadAgentPath(cp) {
			return 0, "", ""
		}
		if !(v.Allowed && (v.Local || send)) {
			return http.StatusForbidden, "forbidden", p.writeMsg
		}
	}
	return 0, "", ""
}

// openStaticAssetPath covers console shell and static bundle files served by
// the fallback handler (not registered in the API routeTable).
func openStaticAssetPath(p string) bool {
	switch p {
	case "/", "/index.html", "/manifest.webmanifest", "/hero-orchestration.webp", "/sw.js", "/favicon.ico":
		return true
	}
	for _, prefix := range []string{"/app/", "/assets/", "/strings/"} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	for _, prefix := range []string{"/splash-", "/icon-", "/project-", "/apple-touch-icon"} {
		if strings.HasPrefix(p, prefix) && strings.HasSuffix(p, ".png") {
			return true
		}
	}
	return false
}

package http

import (
	"maps"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/manifest"
)

func TestOperationManifestRejectsRouteDrift(t *testing.T) {
	var routes []route
	for _, row := range manifest.HTTPRoutes() {
		routes = append(routes, route{Route: Route{Method: row.Method, Pattern: row.Pattern}, policy: MustPolicyForRoute(row.Pattern)})
	}
	if err := verifyDeclaredPolicies(routes, true); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func([]route) []route
		want string
	}{
		{"missing from mux", func(rs []route) []route { return rs[1:] }, "absent from the mux"},
		{"missing from manifest", func(rs []route) []route { rs[0].Pattern = "/v1/missing"; return rs }, "no declaration"},
		{"wrong method", func(rs []route) []route { rs[0].Method = "PATCH"; return rs }, "has mux method"},
		{"wrong policy", func(rs []route) []route { rs[0].policy.open = true; return rs }, "different runtime policy"},
		{"different refusal", func(rs []route) []route { rs[0].policy.writeMsg = "Other refusal."; return rs }, "refusal message"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := verifyDeclaredPolicies(tc.edit(append([]route(nil), routes...)), true); err == nil ||
				!strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v; want %q", err, tc.want)
			}
		})
	}
}

func TestOperationManifestFailClosedFallbacks(t *testing.T) {
	table := testRoutePolicies()
	seen := map[string]bool{}
	for _, tc := range []struct {
		path, prefix string
		machine      bool
		writeRule    writeRule
	}{
		{"/v1/browser/future", "/v1/browser/", true, writeDefault},
		{"/v1/cloud/peer/future", "/v1/cloud/peer/", false, writeSendOnly},
		{"/v1/computer/future", "/v1/computer/", true, writeDefault},
		{"/v1/orchestrator/future", "/v1/orchestrator/", true, writeMachineOnly},
	} {
		policy, prefix := table.lookup(tc.path)
		if prefix != tc.prefix || policy.open || policy.allowsMachine(tc.path) != tc.machine || policy.write != tc.writeRule {
			t.Errorf("%s matched %q with policy %+v", tc.path, prefix, policy)
		}
		reader := auth.Verdict{Allowed: true, Caps: auth.NewCaps(auth.Read)}
		if status, _, _ := policy.checkWrite("POST", tc.path, false, reader); status == 0 {
			t.Errorf("%s let a read-only device write", tc.path)
		}
		seen[prefix] = true
	}
	declared := map[string]bool{}
	for _, entry := range manifest.Fallbacks() {
		declared[entry.Pattern] = true
	}
	if !maps.Equal(seen, declared) {
		t.Fatalf("fallbacks matched: %v; declared: %v", seen, declared)
	}
}

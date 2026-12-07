package manifest

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/cloudvocab"
)

func TestOperationManifestIntegrity(t *testing.T) {
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	routes, fallbacks, operations := HTTPRoutes(), Fallbacks(), CloudOperations()
	var namespaces []string
	for _, row := range fallbacks {
		namespaces = append(namespaces, row.Pattern)
	}
	if want := []string{"/v1/browser/", "/v1/cloud/peer/", "/v1/computer/", "/v1/orchestrator/"}; !slices.Equal(namespaces, want) {
		t.Fatalf("fallback namespaces %v; want %v", namespaces, want)
	}
	vocabulary, err := cloudvocab.Operations()
	if err != nil {
		t.Fatal(err)
	}
	if len(operations) != len(vocabulary) {
		t.Fatalf("manifest has %d operations; vocabulary has %d", len(operations), len(vocabulary))
	}
	routed := 0
	for i, op := range operations {
		row := vocabulary[i]
		if op.Op != row.Op || op.Kind != row.Kind || op.WriteGate != row.WriteGate ||
			op.ReadLevel != slices.Contains(row.Special, "read_level") ||
			op.Implemented != (row.Console != cloudvocab.NoMachineRoute) ||
			op.HandDecoded != (row.Decode.Hand != "") {
			t.Errorf("operation metadata differs at %s: %+v", row.Op, op)
		}
		if row.Local == nil {
			if op.HTTPRoutePattern != "" || op.LocalMethod != "" || op.DeviceActor || op.LocalExemption {
				t.Errorf("route-less operation has HTTP metadata: %+v", op)
			}
			continue
		}
		routed++
		if _, found := HTTPRouteForPattern(op.HTTPRoutePattern); !found ||
			op.LocalMethod != row.Local.Method || op.DeviceActor != row.Local.Device || op.LocalExemption != row.Local.LocalExemption {
			t.Errorf("operation HTTP metadata differs at %s: %+v", row.Op, op)
		}
	}
	t.Logf("%d HTTP routes, %d fallbacks, %d Cloud operations, %d routed", len(routes), len(fallbacks), len(operations), routed)
}

func TestOperationManifestRejectsInvalidDeclarations(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*document)
		want   string
	}{
		{"duplicate route", func(d *document) { d.HTTPRoutes[1] = d.HTTPRoutes[0] }, "duplicate or unsorted HTTP pattern"},
		{"unsorted routes", func(d *document) { d.HTTPRoutes[0], d.HTTPRoutes[1] = d.HTTPRoutes[1], d.HTTPRoutes[0] }, "duplicate or unsorted HTTP pattern"},
		{"unknown policy", func(d *document) { d.HTTPRoutes[0].Policy = "unknown" }, "invalid policy"},
		{"wrong scope", func(d *document) { d.HTTPRoutes[0].Scope = ScopeOpen }, "has scope"},
		{"missing write message", func(d *document) { d.Fallbacks[1].WriteMsg = "" }, "write_msg declaration"},
		{"fallback without slash", func(d *document) { d.Fallbacks[0].Pattern = "/v1/browser" }, "must be a method-independent subtree"},
		{"duplicate operation", func(d *document) { d.CloudOperations[1] = d.CloudOperations[0] }, "duplicate or unsorted Cloud operation"},
		{"missing operation", func(d *document) { d.CloudOperations = d.CloudOperations[1:] }, "incorrect HTTP linkage"},
		{"unknown pattern", func(d *document) { d.CloudOperations[0].HTTPRoutePattern = "/v1/unknown" }, "links to unknown HTTP pattern"},
		{"wrong registered pattern", func(d *document) { d.CloudOperations[0].HTTPRoutePattern = "/v1/health" }, "resolves to"},
		{"unknown operation", func(d *document) {
			d.CloudOperations = append(d.CloudOperations, cloudLink{"zz-foreign-operation", "/v1/health"})
		}, "absent from the vocabulary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d document
			if err := json.Unmarshal(operationsJSON, &d); err != nil {
				t.Fatal(err)
			}
			tc.mutate(&d)
			raw, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Parse(raw); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v; want %q", err, tc.want)
			}
		})
	}
	unknown := bytes.Replace(operationsJSON, []byte(`"http_routes"`), []byte(`"unexpected": true, "http_routes"`), 1)
	if _, err := Parse(unknown); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unexpected manifest fields were accepted: %v", err)
	}
	if _, err := Parse(append(bytes.Clone(operationsJSON), []byte("{}")...)); err == nil || !strings.Contains(err.Error(), "trailing data") {
		t.Fatalf("trailing manifest values were accepted: %v", err)
	}
}

func TestOperationManifestRejectsCloudReadWithWriteGate(t *testing.T) {
	vocabulary, err := cloudvocab.Operations()
	if err != nil {
		t.Fatal(err)
	}
	vocabulary = slices.Clone(vocabulary)
	for i, word := range vocabulary {
		if word.Kind == cloudvocab.Read {
			vocabulary[i].WriteGate = true
			want := "Cloud read " + word.Op + " cannot require the write gate"
			if _, err := parse(operationsJSON, vocabulary); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v; want %q", err, want)
			}
			return
		}
	}
	t.Fatal("Cloud vocabulary has no read operation to test")
}

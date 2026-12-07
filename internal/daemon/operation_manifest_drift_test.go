package daemon

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/manifest"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestOperationManifestMatchesDaemon(t *testing.T) {
	if err := httptransport.VerifyOperationManifest(Routes(), true); err != nil {
		t.Fatal(err)
	}
	srv := intSessNew(t)
	if err := srv.Server.VerifyOperationManifest(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d assembled HTTP routes, %d fallback namespaces and %d Cloud operations",
		len(srv.Routes()), len(manifest.Fallbacks()), len(manifest.CloudOperations()))
}

func TestOperationManifestRoutePolicyGolden(t *testing.T) {
	const golden = "testdata/http-route-policies.golden"
	const update = "CLAWDLINE_UPDATE_POLICY_GOLDEN"
	srv := intSessNew(t)
	rows := srv.Server.RoutePolicySnapshot()
	if want := len(srv.Routes()) + len(manifest.Fallbacks()); len(rows) != want {
		t.Fatalf("HTTP policy snapshot has %d rows, want %d routes and fallbacks", len(rows), want)
	}
	actual := strings.Join(rows, "\n") + "\n"
	if os.Getenv(update) == "1" {
		if err := os.WriteFile(golden, []byte(actual), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	expected, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(expected) != actual {
		t.Fatalf("effective HTTP route policies changed (-golden +assembled):\n%s\nAfter reviewing the change, regenerate with %s=1 go test ./internal/daemon -run '^TestOperationManifestRoutePolicyGolden$' -count=1",
			policySnapshotDiff(string(expected), actual), update)
	}
}

func policySnapshotDiff(expected, actual string) string {
	want := strings.Split(strings.TrimSuffix(expected, "\n"), "\n")
	got := strings.Split(strings.TrimSuffix(actual, "\n"), "\n")
	var diff strings.Builder
	for _, line := range want {
		if !slices.Contains(got, line) {
			fmt.Fprintln(&diff, "- "+line)
		}
	}
	for _, line := range got {
		if !slices.Contains(want, line) {
			fmt.Fprintln(&diff, "+ "+line)
		}
	}
	if diff.Len() == 0 {
		return "The snapshot has different row order, duplicate rows or line endings."
	}
	return diff.String()
}

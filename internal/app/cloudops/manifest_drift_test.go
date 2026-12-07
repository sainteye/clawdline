package cloudops

import (
	"slices"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/manifest"
)

func TestOperationManifestMatchesCloudCatalog(t *testing.T) {
	if err := VerifyCatalog(); err != nil {
		t.Fatal(err)
	}
	routed := make(map[string]bool)
	shapes := 0
	if err := VerifyManifest(func(op manifest.CloudOperation, _ LocalRequest) error {
		routed[op.Op] = true
		shapes++
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	rows := manifest.CloudOperations()
	var words, implemented []string
	for _, row := range rows {
		words = append(words, row.Op)
		if row.Implemented {
			implemented = append(implemented, row.Op)
		}
		if got := routed[row.Op]; got != (row.HTTPRoutePattern != "") {
			t.Errorf("%s: routed example=%v, HTTP pattern=%q", row.Op, got, row.HTTPRoutePattern)
		}
	}
	if got := Vocabulary(); !slices.Equal(got, words) {
		t.Fatalf("catalog has %d words, manifest has %d (names must match)", len(got), len(words))
	}
	if got := Implemented(); !slices.Equal(got, implemented) {
		t.Fatalf("catalog implements %d words, manifest names %d (names must match)", len(got), len(implemented))
	}
	t.Logf("%d Cloud operations, %d implemented, %d routed operations sampled across %d decoder examples",
		len(words), len(implemented), len(routed), shapes)
}

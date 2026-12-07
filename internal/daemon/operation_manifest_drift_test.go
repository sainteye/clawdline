package daemon

import (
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

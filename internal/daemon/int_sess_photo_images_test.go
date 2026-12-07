package daemon

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// A photograph is stored as the JPEG it is, and both picture routes answer it
// under image/jpeg: that header is the media type the Cloud line carries to
// the phone (cloudops.shapeImage), so a wrong one here is a wrong one there.
func TestIntSessAStoredPhotographIsServedAsAJPEG(t *testing.T) {
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 6, 4)), nil); err != nil {
		t.Fatal(err)
	}

	s := intSessNew(t)
	st := s.store
	at := time.Unix(1_790_000_000, 0)
	itemID, imageID := "33000000-0000-4000-8000-000000000001", "33000000-0000-4000-8000-000000000002"
	normalized, err := artifacts.Normalize(context.Background(), photo.Bytes(), artifacts.ProductionPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Work.Items.WriteWorkV2(context.Background(), func(tx *store.WorkV2Tx) error {
		if err := tx.Items().CreateItem(work.ItemV2{ID: itemID, ProjectID: "p", ProjectPath: "/p", Kind: work.KindFeature,
			Title: "Reference", Description: "See the photograph", Phase: work.PhaseCreated,
			DeploymentPolicy: work.DeployAgentDecides, CreatedBy: "local", CreatedAt: at, UpdatedAt: at,
			Cycle: 1, Version: 1}, "local", `{}`); err != nil {
			return err
		}
		return tx.Documents().AddImage(work.ImageV2{ID: imageID, WorkID: itemID, Title: "photo.jpg", MediaType: normalized.MediaType,
			Width: normalized.Width, Height: normalized.Height, CreatedBy: "local", CreatedAt: at}, normalized.Data)
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/work/v2/images/" + imageID, "/v1/work/v2/images/" + imageID + "?size=thumb"} {
		rec := httptest.NewRecorder()
		s.intSessWorkRoute(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" ||
			!bytes.HasPrefix(rec.Body.Bytes(), []byte{0xFF, 0xD8, 0xFF}) {
			t.Fatalf("%s: %d %v", path, rec.Code, rec.Header())
		}
	}
}

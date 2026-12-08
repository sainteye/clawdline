//go:build darwin || linux

package daemon

import ()

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func intProvGeminiImageFile(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "synthetic.png")
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func intProvGeminiImageReply(t *testing.T, s *Server, row session.Session, text string) contract.TranscriptPage {
	t.Helper()
	if err := os.WriteFile(filepath.Join(row.CWD, "reply-text"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	intProvSendAutomaticFixture(t, s, row, "Synthetic request")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		page := intProvTranscriptPageBeforeProjection(t, s, row.ID, 200, 0, true, true)
		for _, e := range page.Entries {
			if e.Role == "assistant" {
				return page
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("assistant reply missing")
	return contract.TranscriptPage{}
}
func TestGeminiImageMarkersUseExistingArtifactProjection(t *testing.T) {
	s, row := intProvAutomaticGeminiFixture(t)
	stored, err := artifacts.NewStore(s.cfg.Dir).ImportPaths(context.Background(), []string{intProvGeminiImageFile(t)}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	id := stored[0].Artifact.ID
	page := intProvGeminiImageReply(t, s, row, "Screenshot\n"+artifacts.Marker(id))
	for _, e := range page.Entries {
		if e.Role != "assistant" {
			continue
		}
		if strings.Contains(e.Text, "clawdline-image") || len(e.Artifacts) != 1 || e.Artifacts[0].ID != id || e.Artifacts[0].State != "" {
			t.Fatal("native marker remained prose or lost its live artifact")
		}
		return
	}
	t.Fatal("assistant missing")
}
func TestGeminiImageSendBindsNextReplyWithoutAMarker(t *testing.T) {
	s, row := intProvAutomaticGeminiFixture(t)

	body, _ := json.Marshal(map[string]any{"terminal": row.ID, "images": []map[string]string{{"path": intProvGeminiImageFile(t)}}})
	req := httptest.NewRequest(http.MethodPost, "/v1/artifacts/images", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	intProvMachineRequest(t, s, req)
	rec := httptest.NewRecorder()
	intProvServe(t, s, rec, req)
	var stored contract.ImageStoreResult
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &stored) != nil || len(stored.Artifacts) != 1 {
		t.Fatalf("owned image send refused: %d %s", rec.Code, rec.Body)
	}
	page := intProvGeminiImageReply(t, s, row, "Here is the screenshot without a marker")
	found := false
	for _, e := range page.Entries {
		if e.Role == "assistant" && len(e.Artifacts) == 1 && e.Artifacts[0].ID == stored.Artifacts[0].ID {
			found = true
		}
	}
	if !found {
		t.Fatal("image did not attach to exact native reply")
	}
	if err := os.WriteFile(filepath.Join(row.CWD, "reply-text"), []byte("A later reply"), 0600); err != nil {
		t.Fatal(err)
	}
	intProvSendAutomaticFixture(t, s, row, "A later request")
	h := ownedHost(s, session.AssistantAntigravity)
	deadline := time.Now().Add(time.Second)
	var newest contract.TranscriptPage
	for time.Now().Before(deadline) {
		newest = intProvTranscriptPageBeforeProjection(t, s, row.ID, 1, 0, true, true)
		if len(newest.Entries) == 1 && newest.Entries[0].Text == "A later reply" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if len(newest.Entries) != 1 || len(newest.Entries[0].Artifacts) != 0 {
		t.Fatal("image moved to a later reply")
	}
	before := newest.NextBefore
	older := intProvTranscriptPageBeforeProjection(t, s, row.ID, 200, before, true, true, newest.Signature)
	count := 0
	for _, e := range older.Entries {
		count += len(e.Artifacts)
	}
	if count != 1 {
		t.Fatal("paging duplicated or lost the image", count)
	}
	if err := h.Shutdown(); err != nil {
		t.Fatal(err)
	}
	intProvSetOwnedFixtureHost(s, session.AssistantAntigravity, nil)
	stop, err := intProvStartAntigravityFixture(s, t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	page = intProvTranscriptPageBeforeProjection(t, s, row.ID, 200, 0, true, true)
	count = 0
	for _, e := range page.Entries {
		count += len(e.Artifacts)
	}
	if count != 1 {
		t.Fatal("restart lost the image anchor", count)
	}

}

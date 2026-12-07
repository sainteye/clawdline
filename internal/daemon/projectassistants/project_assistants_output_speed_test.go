package projectassistants

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	store "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func makeNoisePNG(t *testing.T, w, h int, seed byte) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	state := uint32(0x9e3779b9 ^ uint32(seed+1)*0x85ebca6b)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			img.SetNRGBA(x, y, color.NRGBA{
				R: byte(state),
				G: byte(state >> 8),
				B: byte(state >> 16),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProjectAssistantOutputRawThumbArtifactViewAndCloudFastReads(t *testing.T) {
	f := newPAHTTPFixture(t)
	outputsDir := t.TempDir()
	outputs := store.Outputs{Dir: outputsDir}
	thumbs := artifacts.NewThumbnailCache(8 << 20)
	artCache := store.NewArtifactMediaCache(pa.MaxArtifactAssetCacheBytes)

	f.handler = newProjectAssistantHTTP(projectAssistantHTTPOptions{
		Service:       f.service,
		MachineID:     f.key.MachineID,
		Outputs:       outputs,
		Thumbs:        thumbs,
		ArtifactCache: artCache,
		Status:        func(context.Context) (pa.SourceStatus, error) { return f.source, nil },
	})
	f.create(t)

	// Seed one large PNG output and one HTML artifact with an embedded large PNG (> 120 KiB).
	srcDir := t.TempDir()
	largePNG := makeNoisePNG(t, 640, 480, 7)
	if len(largePNG) <= 120<<10 {
		t.Fatalf("expected large PNG > 120 KiB, got %d", len(largePNG))
	}
	pngPath := filepath.Join(srcDir, "chart.png")
	if err := os.WriteFile(pngPath, largePNG, 0600); err != nil {
		t.Fatal(err)
	}
	pngOut, err := outputs.Snapshot(context.Background(), f.key, srcDir, "chart.png", false, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	pngOut.ID = "out-png"
	pngOut.Name = "chart.png"

	htmlDoc := `<!doctype html><html><body><h1>Fast Report</h1><p>` + strings.Repeat("report copy ", 80) + `</p><img src="data:image/png;base64,` + base64.StdEncoding.EncodeToString(largePNG) + `"></body></html>`
	htmlPath := filepath.Join(srcDir, "report.html")
	if err := os.WriteFile(htmlPath, []byte(htmlDoc), 0600); err != nil {
		t.Fatal(err)
	}
	artOut, err := outputs.Snapshot(context.Background(), f.key, srcDir, "report.html", true, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	artOut.ID = "out-art"
	artOut.ArtifactID = "art-fast"
	artOut.Name = "Fast Report"

	convID := f.repo.conversation.ID
	fence := pa.Fence{Key: f.key, Project: f.repo.bot.Project, ConversationID: convID}
	exp, err := f.repo.Export(context.Background(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	exp.Messages = append(exp.Messages,
		pa.Message{ID: "msg-png", Seq: 1, Fence: fence, Kind: pa.AssistantMessage, Output: &pngOut},
		pa.Message{ID: "msg-art", Seq: 2, Fence: fence, Kind: pa.AssistantMessage, Output: &artOut},
	)
	f.repo.snapshot = &exp

	get := func(path string, accept string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if accept != "" {
			r.Header.Set("Accept", accept)
		}
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		return w
	}

	// 1. Local raw binary output read: 1 request, exact bytes, valid base64 metadata header.
	q := url.Values{
		"machine_id":      {f.key.MachineID},
		"conversation_id": {convID},
		"message_id":      {"msg-png"},
		"id":              {"out-png"},
		"artifact_id":     {""},
	}
	rawRec := get("/v1/project-assistants/"+f.key.BotID+"/output-raw?"+q.Encode(), "")
	if rawRec.Code != http.StatusOK || rawRec.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rawRec.Body.Bytes(), largePNG) {
		t.Fatalf("output-raw: status=%d ct=%q bytes=%d want=%d", rawRec.Code, rawRec.Header().Get("Content-Type"), rawRec.Body.Len(), len(largePNG))
	}
	metaBytes, err := base64.StdEncoding.DecodeString(rawRec.Header().Get("X-Clawdline-Output-Meta"))
	if err != nil {
		t.Fatalf("meta header decode: %v", err)
	}
	var wireMeta contract.ProjectAssistantOutput
	if err := json.Unmarshal(metaBytes, &wireMeta); err != nil || wireMeta.Sha256 != pngOut.SHA256 {
		t.Fatalf("meta header json: %+v err=%v", wireMeta, err)
	}

	// 2. Output thumbnail: binary JPEG for local, JSON envelope for Cloud, drastically smaller than PNG.
	tq := url.Values{
		"machine_id":      {f.key.MachineID},
		"conversation_id": {convID},
		"message_id":      {"msg-png"},
		"id":              {"out-png"},
		"kind":            {"output"},
	}
	thumbBin := get("/v1/project-assistants/"+f.key.BotID+"/output-thumb?"+tq.Encode(), "image/jpeg")
	if thumbBin.Code != http.StatusOK || thumbBin.Header().Get("Content-Type") != "image/jpeg" || thumbBin.Body.Len() == 0 || thumbBin.Body.Len() >= len(largePNG)/4 {
		t.Fatalf("output-thumb binary: status=%d ct=%q len=%d orig=%d", thumbBin.Code, thumbBin.Header().Get("Content-Type"), thumbBin.Body.Len(), len(largePNG))
	}
	thumbJSON := get("/v1/project-assistants/"+f.key.BotID+"/output-thumb?"+tq.Encode(), "")
	if thumbJSON.Code != http.StatusOK {
		t.Fatalf("output-thumb json: status=%d body=%s", thumbJSON.Code, thumbJSON.Body.String())
	}
	var thumbResp paOutputThumbResponse
	if err := json.Unmarshal(thumbJSON.Body.Bytes(), &thumbResp); err != nil || thumbResp.MediaType != "image/jpeg" || thumbResp.SHA256 != pngOut.SHA256 {
		t.Fatalf("output-thumb json decode: %+v err=%v", thumbResp, err)
	}

	// 3. Artifact view returns lightweight HTML shell without the large inline PNG.
	vq := url.Values{
		"machine_id":      {f.key.MachineID},
		"conversation_id": {convID},
		"message_id":      {"msg-art"},
		"artifact_id":     {"art-fast"},
	}
	viewRec := get("/v1/project-assistants/"+f.key.BotID+"/artifact-view?"+vq.Encode(), "")
	if viewRec.Code != http.StatusOK {
		t.Fatalf("artifact-view: status=%d body=%s", viewRec.Code, viewRec.Body.String())
	}
	var viewResp paArtifactViewResponse
	if err := json.Unmarshal(viewRec.Body.Bytes(), &viewResp); err != nil {
		t.Fatal(err)
	}
	if len(viewResp.Assets) != 1 || len(viewResp.HTML) >= len(htmlDoc)/10 {
		t.Fatalf("artifact-view did not shrink shell: assets=%d shellLen=%d origLen=%d", len(viewResp.Assets), len(viewResp.HTML), len(htmlDoc))
	}
	assetSHA := viewResp.Assets[0].SHA256
	if !strings.Contains(viewResp.HTML, store.ArtifactAssetPrefix+assetSHA) {
		t.Fatalf("artifact-view shell missing asset token")
	}

	// 4. Artifact asset: full returns exact SHA-256 bytes, preview returns smaller JPEG, stale output_sha256 rejected.
	aq := url.Values{
		"machine_id":      {f.key.MachineID},
		"conversation_id": {convID},
		"message_id":      {"msg-art"},
		"artifact_id":     {"art-fast"},
		"output_sha256":   {artOut.SHA256},
		"asset_sha256":    {assetSHA},
		"variant":         {"full"},
	}
	fullBin := get("/v1/project-assistants/"+f.key.BotID+"/artifact-asset?"+aq.Encode(), "application/octet-stream")
	if fullBin.Code != http.StatusOK || !bytes.Equal(fullBin.Body.Bytes(), largePNG) || fullBin.Header().Get("X-Clawdline-Asset-Variant") != "full" {
		t.Fatalf("artifact-asset full: status=%d len=%d variant=%q", fullBin.Code, fullBin.Body.Len(), fullBin.Header().Get("X-Clawdline-Asset-Variant"))
	}
	aq.Set("variant", "preview")
	prevBin := get("/v1/project-assistants/"+f.key.BotID+"/artifact-asset?"+aq.Encode(), "application/octet-stream")
	if prevBin.Code != http.StatusOK || prevBin.Body.Len() >= len(largePNG) {
		t.Fatalf("artifact-asset preview did not shrink large noise PNG: status=%d len=%d orig=%d", prevBin.Code, prevBin.Body.Len(), len(largePNG))
	}
	aq.Set("output_sha256", strings.Repeat("0", 64))
	staleRec := get("/v1/project-assistants/"+f.key.BotID+"/artifact-asset?"+aq.Encode(), "")
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 stale version for mismatched output_sha256, got %d body=%s", staleRec.Code, staleRec.Body.String())
	}

	// 5. Cloud r/ direct read + gzip-v1 compression works end-to-end for artifact-view and output.
	bridge := cloudops.Bridge{
		MachineID:     f.key.MachineID,
		Router:        cloudHandlerRouter{h: f.handler},
		AllowCommands: func() bool { return true },
		TranscriptAuthority: func(context.Context, string, ed25519.PublicKey) cloudops.Authority {
			return cloudops.Authority{ClockReady: true, RosterReadable: true, RosterAllowsSender: true, WriteGateAllows: true, ReadTranscriptAllows: true}
		},
	}
	reqBody, _ := json.Marshal(map[string]any{
		"type":            "project-assistants.artifact-view",
		"session":         cloudops.MachineReplySession,
		"request":         "req-art-view-1",
		"machine_id":      f.key.MachineID,
		"bot_id":          f.key.BotID,
		"conversation_id": convID,
		"message_id":      "msg-art",
		"artifact_id":     "art-fast",
		"accept_encoding": "gzip-v1",
	})
	ans := bridge.Handle(context.Background(), cloudops.Command{
		Channel:   "r/" + cloudops.ChannelSegment(f.key.MachineID),
		Class:     cloudops.ClassCtl,
		Sender:    "viewer-1",
		Sequence:  42,
		Plaintext: reqBody,
	})
	if !ans.OK() || !strings.HasSuffix(ans.Name, ".encoding.gzip-v1") {
		t.Fatalf("cloud r/ gzip artifact-view failed: ok=%v status=%d code=%s name=%s", ans.OK(), ans.Status, ans.Code, ans.Name)
	}
	if !bytes.HasPrefix(ans.Payload, []byte{'g', 'z', '1', 0}) {
		t.Fatalf("expected gzip-v1 payload prefix for artifact-view")
	}
	gr, err := gzip.NewReader(bytes.NewReader(ans.Payload[4:]))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(gr)
	gr.Close()
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Read      string                 `json:"read"`
		MachineID string                 `json:"machine_id"`
		Seq       uint64                 `json:"seq"`
		Status    int                    `json:"status"`
		Body      paArtifactViewResponse `json:"body"`
	}
	if err := json.Unmarshal(plain, &env); err != nil {
		t.Fatal(err)
	}
	if env.Status != 200 || env.MachineID != f.key.MachineID || env.Seq != 42 || len(env.Body.Assets) != 1 {
		t.Fatalf("unexpected decoded r/ gzip artifact-view envelope: %+v", env)
	}
	sum := sha256.Sum256(largePNG)
	if env.Body.Assets[0].SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("asset sha mismatch")
	}
	t.Logf("artifact HTML %d B -> shell %d B -> gzip-v1 Cloud payload %d B (%.1fx smaller than raw)", len(htmlDoc), len(viewResp.HTML), len(ans.Payload), float64(len(htmlDoc))/float64(len(ans.Payload)))
}

type cloudHandlerRouter struct{ h http.Handler }

func (c cloudHandlerRouter) Do(ctx context.Context, req cloudops.LocalRequest) (cloudops.LocalResponse, error) {
	u := req.Path
	if len(req.Query) > 0 {
		q := url.Values{}
		for k, v := range req.Query {
			q.Set(k, v)
		}
		u += "?" + q.Encode()
	}
	r := httptest.NewRequest(req.Method, u, bytes.NewReader(req.Body)).WithContext(ctx)
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return cloudops.LocalResponse{Status: w.Code, ContentType: w.Header().Get("Content-Type"), Body: w.Body.Bytes()}, nil
}

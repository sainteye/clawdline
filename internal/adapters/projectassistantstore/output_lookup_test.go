package projectassistantstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func syntheticLargePNG(t *testing.T, w, h int, seed byte) []byte {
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

func TestSplitArtifactMediaExtractsDeduplicatesAndCaches(t *testing.T) {
	pngA := syntheticLargePNG(t, 260, 260, 1)
	if len(pngA) < 40<<10 {
		t.Fatalf("expected synthetic PNG >= 40 KiB, got %d", len(pngA))
	}
	pngB := syntheticLargePNG(t, 240, 240, 2)
	tinyPNG := syntheticLargePNG(t, 8, 8, 3)

	b64A := base64.StdEncoding.EncodeToString(pngA)
	b64B := base64.StdEncoding.EncodeToString(pngB)
	b64Tiny := base64.StdEncoding.EncodeToString(tinyPNG)
	html := `<!doctype html><html><body>` +
		`<img src="data:image/png;base64,` + b64A + `">` +
		`<img src="data:image/png;base64,` + b64A + `">` +
		`<div style="background:url(data:image/png;base64,` + b64B + `)"></div>` +
		`<img src="data:image/png;base64,` + b64Tiny + `">` +
		`<img src="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=">` +
		`</body></html>`

	split := SplitArtifactMedia([]byte(html))
	if len(split.Assets) != 2 {
		t.Fatalf("expected 2 unique deferred assets, got %d", len(split.Assets))
	}
	sumA := sha256.Sum256(pngA)
	hexA := hex.EncodeToString(sumA[:])
	sumB := sha256.Sum256(pngB)
	hexB := hex.EncodeToString(sumB[:])

	if strings.Count(split.ShellHTML, ArtifactAssetPrefix+hexA) != 2 {
		t.Fatalf("expected duplicate image A replaced twice in shell")
	}
	if strings.Count(split.ShellHTML, ArtifactAssetPrefix+hexB) != 1 {
		t.Fatalf("expected image B replaced once in shell")
	}
	if !strings.Contains(split.ShellHTML, "data:image/png;base64,"+b64Tiny) {
		t.Fatalf("expected tiny inline image (<32 KiB) to remain inline")
	}
	if !strings.Contains(split.ShellHTML, "data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=") {
		t.Fatalf("expected inline SVG to remain inline")
	}
	if !bytes.Equal(split.BySHA256[hexA].Data, pngA) || !bytes.Equal(split.BySHA256[hexB].Data, pngB) {
		t.Fatalf("extracted bytes did not match originals")
	}

	cache := NewArtifactMediaCache(split.sizeBytes + 64)
	cache.Put("out-1", split)
	if got, ok := cache.Get("out-1"); !ok || got.ShellHTML != split.ShellHTML {
		t.Fatalf("expected cache hit for out-1")
	}
	cache.Put("out-2", split)
	if _, ok := cache.Get("out-1"); ok {
		t.Fatalf("expected LRU eviction of out-1 when budget exceeded")
	}
	if _, ok := cache.Get("out-2"); !ok {
		t.Fatalf("expected out-2 retained in cache")
	}
}

func TestResolveOutputAndInputMatchExportAndSkipJournal(t *testing.T) {
	ctx := context.Background()
	store := openBenchStore(t)

	key := pa.BotKey{MachineID: "m1", BotID: "bot-1"}
	project := pa.ProjectScope{MachineID: "m1", ProjectID: "proj-1", CanonicalID: "proj-1", Kind: pa.RepositoryProject}
	now := time.Now().UTC().Truncate(time.Second)
	convID := "conv-1"
	fence := pa.Fence{Key: key, Project: project, ConversationID: convID}

	sha1 := strings.Repeat("a", 64)
	sha2 := strings.Repeat("b", 64)
	sha3 := strings.Repeat("c", 64)
	shaFile := strings.Repeat("d", 64)
	shaDeleted := strings.Repeat("e", 64)
	shaIn := strings.Repeat("f", 64)

	inFile := pa.InputFile{ID: "11111111-1111-4111-8111-111111111111", Name: "shot.png", Bytes: 1024, SHA256: shaIn}
	agg := aggregate{
		Bot: pa.Bot{
			Key:              key,
			Project:          project,
			Name:             "Bot One",
			Agent:            pa.Codex,
			PermissionPolicy: pa.Ask,
			ConversationID:   convID,
			CreatedAt:        now,
			UpdatedAt:        now,
			Version:          1,
		},
		Conversation: pa.Conversation{ID: convID, Key: key},
		Turns: map[string]pa.Turn{
			"turn-chat":      {ID: "turn-chat", Fence: fence, State: pa.TurnSucceeded},
			"turn-room":      {ID: "turn-room", Fence: fence, State: pa.TurnSucceeded, Room: &pa.RoomTicket{}},
			"turn-cancelled": {ID: "turn-cancelled", Fence: fence, State: pa.TurnCancelled},
		},
		ArtifactTitles: map[string]pa.ArtifactDisplayTitle{
			"art-1": {ArtifactID: "art-1", OutputID: "out-v2", Title: "Renamed Draft", Version: 2},
		},
		Messages: []pa.Message{
			{ID: "m-in", Seq: 1, Fence: fence, Kind: pa.UserMessage, TurnID: "turn-chat", Text: "upload", Files: []pa.InputFile{inFile}},
			{ID: "m-in-cancelled", Seq: 2, Fence: fence, Kind: pa.UserMessage, TurnID: "turn-cancelled", Text: "withdrawn", Files: []pa.InputFile{inFile}},
			{ID: "m-file", Seq: 3, Fence: fence, Kind: pa.AssistantMessage, TurnID: "turn-chat", Output: &pa.Output{ID: "file-1", Name: "pic.png", Bytes: 4096, SHA256: shaFile}},
			{ID: "m-del", Seq: 4, Fence: fence, Kind: pa.AssistantMessage, TurnID: "turn-chat", Output: &pa.Output{ID: "file-del", Name: "gone.png", Bytes: 128, SHA256: shaDeleted, Deleted: true}},
			{ID: "m-art-v1", Seq: 5, Fence: fence, Kind: pa.AssistantMessage, TurnID: "turn-chat", Output: &pa.Output{ID: "out-v1", Name: "Draft v1", Bytes: 1000, SHA256: sha1, ArtifactID: "art-1"}},
			{ID: "m-art-v2", Seq: 6, Fence: fence, Kind: pa.AssistantMessage, TurnID: "turn-chat", Output: &pa.Output{ID: "out-v2", Name: "Draft v2", Bytes: 2000, SHA256: sha2, ArtifactID: "art-1"}},
			{ID: "m-art-room", Seq: 7, Fence: fence, Kind: pa.AssistantMessage, TurnID: "turn-room", Output: &pa.Output{ID: "out-room", Name: "Room Draft", Bytes: 3000, SHA256: sha3, ArtifactID: "art-1"}},
		},
	}
	insertStoredAggregate(t, store.db, agg)

	// Populate 1,500 synthetic journal events so Export() does realistic work.
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO project_assistant_events(seq,machine,bot,event_id,data) VALUES(?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("trace payload ", 60)
	for i := 0; i < 1500; i++ {
		ev := pa.Event{
			ID:    "ev-" + hex.EncodeToString([]byte{byte(i >> 8), byte(i)}),
			Seq:   int64(i + 1),
			Fence: fence,
			Kind:  pa.TurnUpdated,
			Trace: &pa.Trace{ID: "tr", TurnID: "turn-chat", Text: payload},
		}
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stmt.ExecContext(ctx, ev.Seq, key.MachineID, key.BotID, ev.ID, raw); err != nil {
			t.Fatal(err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// 1. Artifact resolves to newest non-room version with renamed display title.
	out, msgID, err := store.ResolveOutput(ctx, key, convID, "", "", "art-1")
	if err != nil {
		t.Fatalf("ResolveOutput artifact: %v", err)
	}
	if msgID != "m-art-v2" || out.ID != "out-v2" || out.SHA256 != sha2 || out.Name != "Renamed Draft" || out.TitleVersion != 2 {
		t.Fatalf("unexpected resolved artifact: msg=%s out=%+v", msgID, out)
	}

	// 2. File output resolves by exact message + id.
	out, msgID, err = store.ResolveOutput(ctx, key, convID, "m-file", "file-1", "")
	if err != nil || msgID != "m-file" || out.SHA256 != shaFile {
		t.Fatalf("ResolveOutput file: msg=%s out=%+v err=%v", msgID, out, err)
	}

	// 3. Deleted output, room-only output, foreign conversation are refused cleanly.
	if _, _, err := store.ResolveOutput(ctx, key, convID, "m-del", "file-del", ""); pa.Code(err) != pa.NotFound {
		t.Fatalf("expected NotFound for deleted output, got %v", err)
	}
	if _, _, err := store.ResolveOutput(ctx, key, convID, "m-art-room", "out-room", ""); pa.Code(err) != pa.NotFound {
		t.Fatalf("expected NotFound for room-turn output, got %v", err)
	}
	if _, _, err := store.ResolveOutput(ctx, key, "foreign-conv", "m-file", "file-1", ""); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("expected ScopeDenied for foreign conversation, got %v", err)
	}

	// 4. Input lookup resolves committed upload and refuses withdrawn turn.
	gotIn, gotFence, err := store.ResolveInput(ctx, key, convID, "m-in", inFile.ID)
	if err != nil || gotIn != inFile || gotFence != fence {
		t.Fatalf("ResolveInput: file=%+v fence=%+v err=%v", gotIn, gotFence, err)
	}
	if _, _, err := store.ResolveInput(ctx, key, convID, "m-in-cancelled", inFile.ID); pa.Code(err) != pa.NotFound {
		t.Fatalf("expected NotFound for cancelled turn input, got %v", err)
	}

	// 5. Measure Export() vs ResolveOutput() latency on the 1,500-event Bot.
	t0 := time.Now()
	if _, err := store.Export(ctx, key); err != nil {
		t.Fatal(err)
	}
	exportDur := time.Since(t0)

	t1 := time.Now()
	for i := 0; i < 10; i++ {
		if _, _, err := store.ResolveOutput(ctx, key, convID, "", "", "art-1"); err != nil {
			t.Fatal(err)
		}
	}
	resolveAvg := time.Since(t1) / 10
	t.Logf("1,500-event Bot: Export=%s vs ResolveOutput(avg 10)=%s (%.1fx faster)", exportDur, resolveAvg, float64(exportDur)/float64(max(resolveAvg, time.Nanosecond)))
}

package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// A task whose artifacts expired still reads with its summary, and its detail
// says the files were removed by retention rather than never written.
func TestTaskDetailSaysExpiredArtifactsAndKeepsTheSummary(t *testing.T) {
	const id = "a7e10000-0000-4000-8000-000000000030"
	s := intOrchServer(t)
	local, _ := intOrchTokens(t, s)
	ctx := context.Background()
	ended := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Kind: "custom", Assistant: "claude",
		Title: "Old delivery", State: model.StateSuccess, Claims: []string{}, ProjectDir: t.TempDir(),
		CreatedAt: ended.Add(-time.Hour), FinishedAt: ended, TimeoutMinutes: 60,
		Result: &taskdir.Result{Protocol: brokerstate.Protocol, TaskID: id, Status: "success",
			Summary: "The delivered summary", Artifacts: []string{"artifacts/report.md"}}}
	if _, err := s.store.Tasks.Broker.CreateBrokerTask(ctx, ledger.BrokerRow{ID: id, Project: r.ProjectDir, Assistant: r.Assistant,
		State: string(r.State), CreatedAt: r.CreatedAt, UpdatedAt: ended, SecretHash: brokerstate.HashSecret("fixture"),
		Record: r.Encode()}, nil); err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	read := func() (task struct {
		Summary          string          `json:"summary"`
		ArtifactsExpired json.RawMessage `json:"artifacts_expired"`
	}) {
		t.Helper()
		response := intOrchServe(h, intOrchRequest(http.MethodGet, "/v1/orchestrator/tasks/"+id, "", local, "", ""))
		var detail struct {
			Task struct {
				Summary          string          `json:"summary"`
				ArtifactsExpired json.RawMessage `json:"artifacts_expired"`
			} `json:"task"`
		}
		if err := json.NewDecoder(response.Body).Decode(&detail); err != nil || response.Code != 200 {
			t.Fatalf("status %d: %v", response.Code, err)
		}
		return detail.Task
	}
	if got := read(); got.ArtifactsExpired != nil || got.Summary != "The delivered summary" {
		t.Fatalf("before expiry: %+v", got)
	}
	removedAt := ended.Add(31 * 24 * time.Hour)
	if _, err := proposalstore.NewHandover(s.store.DB()).MarkReclaim(ctx, ledger.Reclaim{Task: id, Subject: resourcesvc.ReclaimTaskArtifacts,
		Outcome: resourcesvc.ReclaimRemoved, Reason: resourcesvc.WhyArtifactRetention, Bytes: 4096, LastAt: removedAt}, nil); err != nil {
		t.Fatal(err)
	}
	got := read()
	var expired struct {
		At               int64  `json:"at"`
		Reason           string `json:"reason"`
		Bytes            int64  `json:"bytes"`
		RetentionSeconds int64  `json:"retention_seconds"`
	}
	if err := json.Unmarshal(got.ArtifactsExpired, &expired); err != nil || got.Summary != "The delivered summary" ||
		expired.At != removedAt.Unix() || expired.Reason != "artifact_retention_expired" || expired.Bytes != 4096 ||
		expired.RetentionSeconds != taskresource.ArtifactRetentionSecondsLimit {
		t.Fatalf("after expiry: %+v %s %v", got, got.ArtifactsExpired, err)
	}
}

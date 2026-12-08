package app

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// The landings recorded for one Board item, read one way for both readers:
// the item (GET /v1/work/v2/items/<id>) and the broker's landings route
// (GET /v1/orchestrator/landings?work_id=<id>). Each is the broker's own
// record — a bound task's landing, or a root landing row — so the two answers
// cannot disagree about what landed (D01).

// Where a recorded landing comes from.
const (
	// LandingSourceTask is a bound broker task's landed or incorporated record.
	LandingSourceTask = "task"
	// LandingSourceRoot is a broker_root_landings row: a landing the owning
	// Session proved with no child task, or a copy an older daemon wrote into
	// the item's phase event, which the store gave a row when it opened.
	LandingSourceRoot = "root"
)

// ItemLandingV2 is one recorded landing of an item.
type ItemLandingV2 struct {
	// ID is the record's own id: the task id for a task landing, the row id
	// for a root landing.
	ID           string
	Source       string
	Task         string
	State        string
	Repository   string
	Target       string
	Commit       string
	TargetCommit string
	Remote       string
	RemoteCommit string
	RecordedAt   time.Time
}

// LandingStateUnknown is a bound task whose record could not be decoded: the
// landing it may hold cannot be told from none, so the list says so in a row
// of its own rather than reading shorter.
const LandingStateUnknown = "unknown"

// itemLandings composes the two sources.
func itemLandings(item work.ItemV2, rows []ledger.BrokerRow, roots []ledger.RootLanding) []ItemLandingV2 {
	out := []ItemLandingV2{}
	for _, row := range rows {
		r, err := brokerstate.Decode(row.Record)
		if err != nil {
			out = append(out, ItemLandingV2{ID: row.ID, Source: LandingSourceTask, Task: row.ID, State: LandingStateUnknown})
			continue
		}
		l := r.Landing
		if l == nil || (l.State != model.LandingLanded && l.State != model.LandingIncorporated) {
			continue
		}
		repo := l.Repo
		if repo == "" && r.Worktree != nil {
			repo = r.Worktree.Repository
		}
		if repo == "" {
			repo = item.ProjectPath
		}
		out = append(out, ItemLandingV2{ID: r.ID, Source: LandingSourceTask, Task: r.ID, State: string(l.State),
			Repository: repo, Target: l.Target, Commit: l.Commit, TargetCommit: l.TargetCommit, RecordedAt: l.At})
	}
	for _, l := range roots {
		out = append(out, ItemLandingV2{ID: l.ID, Source: LandingSourceRoot, State: string(model.LandingLanded),
			Repository: l.Repository, Target: l.Target, Commit: l.Commit, TargetCommit: l.TargetCommit,
			Remote: l.Remote, RemoteCommit: l.RemoteCommit, RecordedAt: l.RecordedAt})
	}
	return out
}

// readItemLandings reads an item's landings outside a write.
func (w *WorkSystemV2) readItemLandings(ctx context.Context, item work.ItemV2) ([]ItemLandingV2, error) {
	rows, err := w.Store.WorkV2Tasks(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	roots, err := w.Store.RootLandings(ctx, item.ID, ledger.WorkV2RootLandingLimit)
	if err != nil {
		return nil, err
	}
	return itemLandings(item, rows, roots), nil
}

// ItemLandings is every landing recorded for one item: what
// `clawdline landings --work-id` lists. An item that does not exist is
// work_not_found, not an empty list.
func (w *WorkSystemV2) ItemLandings(ctx context.Context, id string) ([]ItemLandingV2, error) {
	item, err := w.Store.WorkV2Item(ctx, id)
	if err != nil {
		return nil, mapWorkV2Error(err)
	}
	out, err := w.readItemLandings(ctx, item)
	return out, mapWorkV2Error(err)
}

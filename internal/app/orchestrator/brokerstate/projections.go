package brokerstate

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
)

// Completions lists envelopes that still need acknowledgement and, if requested,
// envelopes acknowledged in the last week.
func (b *TaskLedger) Completions(ctx context.Context, all bool) ([]outboxsvc.Completion[Record], error) {
	return outboxsvc.Completions(ctx, b.Store.CompletionReader(), b.Now(), all, func(ctx context.Context, id string) (Record, error) {
		r, _, err := b.Record(ctx, id)
		return r, err
	}, func(id string) Record {
		return Record{ID: id, State: StateUnreadable}
	})
}

func graphTask(r Record) outboxsvc.GraphTask {
	t := outboxsvc.GraphTask{ID: r.ID, Graph: r.Graph, CreatedAt: r.CreatedAt, State: r.State}
	if r.Result != nil {
		t.Review = r.Result.Review
	}
	if r.Landing != nil {
		t.Landing = r.Landing.State
		t.HasLandingProof = r.Landing.TargetCommit != "" || r.Landing.DeliveryHead != ""
	}
	return t
}

func graphTasks(records []Record) []outboxsvc.GraphTask {
	var tasks []outboxsvc.GraphTask
	for _, r := range records {
		if r.Graph != nil {
			tasks = append(tasks, graphTask(r))
		}
	}
	return tasks
}

func (b *TaskLedger) CheckGraph(ctx context.Context, r Record) error {
	if r.Graph == nil {
		return nil
	}
	records, err := b.DecodedRecords(ctx)
	if err != nil {
		return err
	}
	return outboxsvc.CheckGraph(graphTask(r), graphTasks(records))
}

// Graphs returns the current state of the graphs named by the broker's tasks.
func (b *TaskLedger) Graphs(ctx context.Context) ([]outboxsvc.GraphView, error) {
	records, err := b.DecodedRecords(ctx)
	if err != nil {
		return nil, err
	}
	return outboxsvc.GraphViews(graphTasks(records)), nil
}

package brokerstate

import (
	"context"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/productcopy"
)

func (b *TaskLedger) RootCloseJournal() botsvc.RootCloseJournal {
	if b == nil || b.Store == nil {
		return nil
	}
	return b.Store.Handovers
}

func (b *TaskLedger) RootSweepJournal() botsvc.RootSweepJournal {
	if b == nil {
		return nil
	}
	return b.Store.RootSweepJournal()
}

func (b *TaskLedger) ReportFilesRoot() string {
	return filepath.Join(b.Dir, "report-files")
}

// Notes reads what a task has said.
func (b *TaskLedger) Notes(ctx context.Context, id string) ([]ledger.BrokerNote, error) {
	return b.Store.Tasks.BrokerNotes(ctx, id, ProgressKept)
}

// Progress records one material boundary change.
func (b *TaskLedger) Progress(ctx context.Context, id, secret, note string) (Record, error) {
	if _, _, err := b.Authenticate(ctx, id, secret); err != nil {
		return Record{}, err
	}
	trimmed := strings.TrimSpace(note)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > ProgressLimit {
		return Record{}, model.Refuse(http.StatusBadRequest, "bad_request",
			"note must be a non-empty sentence of at most "+strconv.Itoa(ProgressLimit)+" characters.")
	}
	var (
		stored ledger.BrokerNote
		added  bool
	)
	at := b.Now()
	record, _, err := b.MutateTx(ctx, id, "task.briefed", func(tx ports.BrokerTaskTx, r *Record) ([]ledger.Effect, error) {
		if r.State.Terminal() {
			return nil, model.Refuse(http.StatusConflict, "not_live",
				"This task is over; what it did belongs in its summary.")
		}
		var err error
		if stored, added, err = tx.AppendNote(id, trimmed, at); err != nil {
			return nil, err
		}
		if r.State != model.StateSpawning && r.State != model.StateQueued {
			return nil, ErrUnchanged
		}
		r.State = model.StateBriefed
		return nil, nil
	})
	if err == nil && added {
		b.Outbox.PublishProgress(stored)
	}
	return record, err
}

// Accept is the child signing for its briefing (docs/design-decisions.md D10).
func (b *TaskLedger) Accept(ctx context.Context, id, secret string) (Record, error) {
	if _, _, err := b.Authenticate(ctx, id, secret); err != nil {
		return Record{}, err
	}
	now := b.Now()
	return b.Mutate(ctx, id, "task.accepted", func(r *Record) error {
		if r.State.Terminal() {
			return model.Refuse(http.StatusConflict, "not_live",
				"This task is over; a receipt for its briefing changes nothing now.")
		}
		changed := false
		if r.AcceptedAt.IsZero() {
			r.AcceptedAt = now
			changed = true
		}
		if r.State == model.StateSpawning || r.State == model.StateQueued {
			r.State = model.StateBriefed
			changed = true
		}
		if !changed {
			return ErrUnchanged
		}
		return nil
	})
}

func (b *SessionHost) NotificationLanguage() string {
	return productcopy.Resolve(b.ProductLanguage())
}

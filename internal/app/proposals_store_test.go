package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type fakeProposalRepository struct {
	proposals      []work.Proposal
	proposalByID   map[string]work.Proposal
	tally          store.ProposalTally
	decisions      []work.Decision
	decisionByID   map[string]work.Decision
	decisionCounts map[work.DecisionState]int64
	todosByWork    map[string][]work.Todo
	digests        []store.DigestRow
}

func (f *fakeProposalRepository) WriteWork(context.Context, func(*store.WorkTx) error) error {
	return errors.New("unexpected write in read-only fake")
}

func (f *fakeProposalRepository) Proposals(context.Context, store.ProposalQuery) ([]work.Proposal, error) {
	return f.proposals, nil
}

func (f *fakeProposalRepository) ProposalRow(_ context.Context, id string) (work.Proposal, error) {
	row, ok := f.proposalByID[id]
	if !ok {
		return work.Proposal{}, store.ErrNoProposal
	}
	return row, nil
}

func (f *fakeProposalRepository) ProposalTally(context.Context) (store.ProposalTally, error) {
	return f.tally, nil
}

func (f *fakeProposalRepository) PendingProposals(context.Context, int) ([]string, error) {
	return nil, nil
}

func (f *fakeProposalRepository) DueProposals(context.Context, time.Time) ([]string, error) {
	return nil, nil
}

func (f *fakeProposalRepository) UnproposedLines(context.Context, int) ([]store.UnproposedLine, error) {
	return nil, nil
}

func (f *fakeProposalRepository) Decisions(context.Context, store.DecisionQuery) ([]work.Decision, error) {
	return f.decisions, nil
}

func (f *fakeProposalRepository) DecisionRow(_ context.Context, id string) (work.Decision, error) {
	row, ok := f.decisionByID[id]
	if !ok {
		return work.Decision{}, store.ErrNoDecision
	}
	return row, nil
}

func (f *fakeProposalRepository) DecisionCounts(context.Context) (map[work.DecisionState]int64, error) {
	return f.decisionCounts, nil
}

func (f *fakeProposalRepository) DueDecisions(context.Context, time.Time) ([]string, error) {
	return nil, nil
}

func (f *fakeProposalRepository) StalePushes(context.Context, time.Time) ([]string, error) {
	return nil, nil
}

func (f *fakeProposalRepository) TodosOfWork(_ context.Context, workID string) ([]work.Todo, error) {
	return f.todosByWork[workID], nil
}

func (f *fakeProposalRepository) HasDigest(context.Context, string) (bool, error) {
	return false, nil
}

func (f *fakeProposalRepository) Digests(context.Context, work.DigestKind, int64, int) ([]store.DigestRow, error) {
	return f.digests, nil
}

func (f *fakeProposalRepository) WorkBoard(context.Context, string, time.Time, int) ([]work.Item, bool, error) {
	return nil, false, nil
}

func (f *fakeProposalRepository) WorkTasks(context.Context, []string) (map[string][]store.BrokerRow, error) {
	return nil, nil
}

func TestParticipationReadsThroughPureProposalRepositoryFake(t *testing.T) {
	now := time.Unix(1730000000, 0).UTC()
	prop := work.Proposal{
		ID:        "prop-1",
		WorkID:    "work-1",
		Title:     "Fake proposal",
		State:     work.ProposalPending,
		CreatedAt: now,
	}
	dec := work.Decision{
		ID:        "dec-1",
		WorkID:    "work-1",
		Question:  "Ship now?",
		State:     work.DecisionOpen,
		CreatedAt: now,
	}
	fake := &fakeProposalRepository{
		proposals:    []work.Proposal{prop},
		proposalByID: map[string]work.Proposal{prop.ID: prop},
		tally: store.ProposalTally{
			AskTrue:     2,
			AskFalse:    1,
			AskedInline: 2,
			ByState:     map[work.ProposalState]int64{work.ProposalPending: 1},
		},
		decisions:      []work.Decision{dec},
		decisionByID:   map[string]work.Decision{dec.ID: dec},
		decisionCounts: map[work.DecisionState]int64{work.DecisionOpen: 1},
		todosByWork: map[string][]work.Todo{
			"work-1": {{ID: "t1", State: work.TodoStateOpen}},
		},
		digests: []store.DigestRow{
			{Kind: work.DigestDaily, Key: "2026-12-06", From: now, To: now.Add(time.Hour), CreatedAt: now, Body: json.RawMessage(`{"period":"2026-12-06"}`)},
		},
	}

	p := NewParticipationWithRepository(nil, fake)

	page, err := p.ProposalList(context.Background(), work.ProposalPending, "", "")
	if err != nil || len(page.Rows) != 1 || page.Rows[0].SubjectStatus != work.SubjectOwed {
		t.Fatalf("unexpected ProposalList: %+v err=%v", page, err)
	}

	gotProp, err := p.Proposal(context.Background(), prop.ID)
	if err != nil || gotProp.Title != "Fake proposal" || gotProp.SubjectStatus != work.SubjectOwed {
		t.Fatalf("unexpected Proposal: %+v err=%v", gotProp, err)
	}
	if _, err := p.Proposal(context.Background(), "missing"); err == nil {
		t.Fatal("expected missing proposal error")
	} else {
		var we *WorkError
		if !errors.As(err, &we) || we.Status != http.StatusNotFound || we.Code != "proposal_not_found" {
			t.Fatalf("expected 404 proposal_not_found, got %v", err)
		}
	}

	decPage, err := p.DecisionList(context.Background(), work.DecisionOpen, "", "")
	if err != nil || len(decPage.Rows) != 1 || decPage.Rows[0].ID != dec.ID {
		t.Fatalf("unexpected DecisionList: %+v err=%v", decPage, err)
	}
	gotDec, err := p.Decision(context.Background(), dec.ID)
	if err != nil || gotDec.Question != "Ship now?" {
		t.Fatalf("unexpected Decision: %+v err=%v", gotDec, err)
	}
	if _, err := p.Decision(context.Background(), "missing"); err == nil {
		t.Fatal("expected missing decision error")
	} else {
		var we *WorkError
		if !errors.As(err, &we) || we.Status != http.StatusNotFound || we.Code != "decision_not_found" {
			t.Fatalf("expected 404 decision_not_found, got %v", err)
		}
	}

	digests, err := p.DigestList(context.Background(), work.DigestDaily, "")
	if err != nil || len(digests.Rows) != 1 || digests.Rows[0].Key != "2026-12-06" {
		t.Fatalf("unexpected DigestList: %+v err=%v", digests, err)
	}

	counts, err := p.Counts(context.Background())
	if err != nil || counts.Pending != 1 || counts.AskTrue != 2 || !counts.Matched {
		t.Fatalf("unexpected Counts: %+v err=%v", counts, err)
	}
}

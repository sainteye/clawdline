package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func requireLeadCharter(ctx context.Context, r reader, fence pa.Fence, turnID string) error {
	a, err := load(ctx, r, fence.Key)
	if err != nil {
		return err
	}
	turn, err := exchangeActive(a, fence, turnID)
	if err != nil {
		return err
	}
	if !a.Bot.Lead || a.Bot.Hidden || a.BackgroundOwner != nil || !pa.DirectUserTurn(turn) {
		return failure(pa.ScopeDenied, "lead_user_turn")
	}
	return nil
}

func (s *CharterStore) RequireLeadCharter(ctx context.Context, fence pa.Fence, turnID string) error {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return requireLeadCharter(ctx, tx, fence, turnID)
}

func (s *CharterStore) ReadLeadCharter(ctx context.Context, fence pa.Fence, turnID, project string) (pa.CharterVersion, error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return pa.CharterVersion{}, err
	}
	defer tx.Rollback()
	if err := requireLeadCharter(ctx, tx, fence, turnID); err != nil {
		return pa.CharterVersion{}, err
	}
	return currentCharter(ctx, tx, fence.Key.MachineID, project)
}

// SaveLeadCharter records a save on the person's behalf. The writer checks
// the Lead's live turn in the same transaction as the version and insert.
func (s *CharterStore) SaveLeadCharter(ctx context.Context, fence pa.Fence, turnID string, q app.LeadCharterRequest, at time.Time) (pa.CharterVersion, error) {
	if err := q.Validate(); err != nil {
		return pa.CharterVersion{}, err
	}
	if q.Action == "read" {
		return pa.CharterVersion{}, failure(pa.Invalid, "charter_action")
	}
	if err := pa.ValidateCharterProject(q.Project); err != nil {
		return pa.CharterVersion{}, err
	}
	if err := pa.ValidateCharterText("", q.Reason); err != nil {
		return pa.CharterVersion{}, err
	}
	w := CharterWrite{
		MachineID: fence.Key.MachineID, ProjectID: q.Project, ExpectedVersion: *q.BaseVersion,
		Reason: q.Reason, Author: pa.CharterByPerson, At: at,
		authorize: func(tx *sql.Tx) error { return requireLeadCharter(ctx, tx, fence, turnID) },
	}
	switch q.Action {
	case "save_text":
		w.Text = *q.Text
		if err := pa.ValidateCharterText(w.Text, w.Reason); err != nil {
			return pa.CharterVersion{}, err
		}
	case "save_workflow":
		if err := pa.ValidateCharterWorkflow(*q.Workflow, nil); err != nil {
			return pa.CharterVersion{}, err
		}
		w.shape = charterWithWorkflow(ctx, w.MachineID, q.Project, *q.Workflow)
	case "save_playbook":
		playbook := pa.CharterPlaybook{ID: q.PlaybookID, Title: q.Title, Text: *q.Text}
		if err := pa.ValidateCharterPlaybook(playbook); err != nil {
			return pa.CharterVersion{}, err
		}
		w.shape = func(_ *sql.Tx, current pa.CharterVersion) (charterBody, error) {
			return withProposedPlaybook(current, playbook)
		}
	}
	payload, err := json.Marshal(q)
	if err != nil {
		return pa.CharterVersion{}, err
	}
	digest := charterDigest("lead-charter", fence.Key.BotID, turnID, string(payload))
	w.IdempotencyKey = "lead-" + digest
	return s.insertCharter(ctx, w, digest, nil)
}

// LeadCharterProposals lists a Project's pending proposals for the Lead's
// live direct turn in one read-only WAL snapshot.
func (s *CharterStore) LeadCharterProposals(ctx context.Context, fence pa.Fence, turnID, project string) ([]pa.CharterProposal, error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireLeadCharter(ctx, tx, fence, turnID); err != nil {
		return nil, err
	}
	return charterProposals(ctx, tx, fence.Key.MachineID, project)
}

// DismissLeadCharterProposal sets one pending proposal aside on the person's
// behalf, as the charter page's Dismiss does. Unlike that button it answers
// not_found for an ID that is not pending, so the Lead cannot report a
// dismissal of a proposal it misnamed.
func (s *CharterStore) DismissLeadCharterProposal(ctx context.Context, fence pa.Fence, turnID, project, id string) error {
	if id == "" {
		return failure(pa.Invalid, "proposal_id")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireLeadCharter(ctx, tx, fence, turnID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_charter_proposals WHERE machine=? AND project=? AND id=?`, fence.Key.MachineID, project, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return failure(pa.NotFound, "charter_proposal")
	}
	return tx.Commit()
}

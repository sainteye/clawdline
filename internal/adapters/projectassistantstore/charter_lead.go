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

func (s *Store) RequireLeadCharter(ctx context.Context, fence pa.Fence, turnID string) error {
	return requireLeadCharter(ctx, s.reader, fence, turnID)
}

func (s *Store) ReadLeadCharter(ctx context.Context, fence pa.Fence, turnID, project string) (pa.CharterVersion, error) {
	tx, err := s.reader.BeginTx(ctx, nil)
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
func (s *Store) SaveLeadCharter(ctx context.Context, fence pa.Fence, turnID string, q app.LeadCharterRequest, at time.Time) (pa.CharterVersion, error) {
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

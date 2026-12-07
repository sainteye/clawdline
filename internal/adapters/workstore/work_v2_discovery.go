package workstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

const workV2DiscoverySchema = `
CREATE TABLE IF NOT EXISTS discovery_rounds (
  id TEXT PRIMARY KEY, machine TEXT NOT NULL, bot TEXT NOT NULL,
  project_id TEXT NOT NULL, project_path TEXT NOT NULL, project_name TEXT NOT NULL,
  focus TEXT NOT NULL, sources TEXT NOT NULL, card_message_id TEXT NOT NULL,
  time_budget INTEGER NOT NULL, looking_at TEXT NOT NULL DEFAULT '', seen_at DATETIME,
  stop_requested_at DATETIME
);
CREATE INDEX IF NOT EXISTS discovery_rounds_bot ON discovery_rounds(machine, bot, project_id);
CREATE TABLE IF NOT EXISTS discovery_profiles (
  machine TEXT NOT NULL, project_id TEXT NOT NULL, data TEXT NOT NULL,
  PRIMARY KEY(machine, project_id)
);
CREATE TABLE IF NOT EXISTS discovery_rules (
  machine TEXT NOT NULL, project_id TEXT NOT NULL, id TEXT NOT NULL,
  topic TEXT NOT NULL, reason TEXT NOT NULL,
  PRIMARY KEY(machine, project_id, id), UNIQUE(machine, project_id, topic)
);
CREATE TABLE IF NOT EXISTS discovery_findings (
  proposal_id TEXT PRIMARY KEY REFERENCES work_v2_proposals(id),
  round_id TEXT NOT NULL REFERENCES discovery_rounds(id), data TEXT NOT NULL,
  revisit INTEGER NOT NULL DEFAULT 0, reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS discovery_findings_round ON discovery_findings(round_id, proposal_id);
CREATE TABLE IF NOT EXISTS discovery_discarded (
  round_id TEXT NOT NULL REFERENCES discovery_rounds(id), id TEXT NOT NULL,
  title TEXT NOT NULL, reason TEXT NOT NULL, PRIMARY KEY(round_id, id)
);
`

func (s *AssignmentStore) DiscoveryProfile(ctx context.Context, machine, project string) (*work.DiscoveryProfile, error) {
	var raw []byte
	err := s.base.Reader().QueryRowContext(ctx, `SELECT data FROM discovery_profiles WHERE machine=? AND project_id=?`, machine, project).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p work.DiscoveryProfile
	return &p, json.Unmarshal(raw, &p)
}

func (s *AssignmentStore) SaveDiscoveryProfile(ctx context.Context, machine, project string, p work.DiscoveryProfile) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return (&ItemStore{s.repository}).WriteWorkV2(ctx, func(t *WorkV2Tx) error {
		return t.Discovery().discoveryWrite(`INSERT INTO discovery_profiles(machine,project_id,data) VALUES(?,?,?)
			ON CONFLICT(machine,project_id) DO UPDATE SET data=excluded.data`, machine, project, raw)
	})
}

func (t *DiscoveryTx) discoveryWrite(query string, args ...any) error {
	r, err := t.tx.ExecContext(t.ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	t.wrote += n
	return err
}

func (s *AssignmentStore) DiscoveryRules(ctx context.Context, machine, project string, offset, limit int) ([]work.DiscoveryRule, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT id,topic,reason FROM discovery_rules WHERE machine=? AND project_id=? ORDER BY topic,id LIMIT ? OFFSET ?`, machine, project, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.DiscoveryRule{}
	for rows.Next() {
		var r work.DiscoveryRule
		if err := rows.Scan(&r.ID, &r.Topic, &r.Reason); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (t *DiscoveryTx) PutDiscoveryRule(machine, project string, r work.DiscoveryRule) error {
	return t.discoveryWrite(`INSERT INTO discovery_rules(machine,project_id,id,topic,reason) VALUES(?,?,?,?,?)
		ON CONFLICT(machine,project_id,topic) DO UPDATE SET reason=excluded.reason`,
		machine, project, r.ID, work.NormalizeDiscoveryTopic(r.Topic), r.Reason)
}

func (t *DiscoveryTx) RemoveDiscoveryRule(machine, project, id string) error {
	return t.discoveryWrite(`DELETE FROM discovery_rules WHERE machine=? AND project_id=? AND id=?`, machine, project, id)
}

// DiscoveryWorker resolves the Project from the admitted task and only
// allows the matching worker to write while that task holds its queue slot.
func (t *DiscoveryTx) DiscoveryWorker(machine, owner, round, worker string) (project, path string, err error) {
	err = t.tx.QueryRowContext(t.ctx, `SELECT d.project_id,d.project_path FROM discovery_rounds d
		JOIN project_assistant_background_tasks b ON b.machine=d.machine AND b.bot=d.bot AND b.task=d.id
		WHERE d.machine=? AND d.bot=? AND d.id=? AND b.worker=? AND b.state='active' AND d.stop_requested_at IS NULL`,
		machine, owner, round, worker).Scan(&project, &path)
	return
}

func (t *DiscoveryTx) DiscoveryRuleMatches(machine, project, topic string) (bool, error) {
	var matches bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM discovery_rules
		WHERE machine=? AND project_id=? AND topic=?)`, machine, project, work.NormalizeDiscoveryTopic(topic)).Scan(&matches)
	return matches, err
}

func (t *DiscoveryTx) DiscoveryProgress(round, lookingAt string) error {
	return t.discoveryWrite(`UPDATE discovery_rounds SET looking_at=? WHERE id=?`, lookingAt, round)
}

func (t *DiscoveryTx) DiscoveryDiscard(c work.DiscoveryCandidate) error {
	return t.discoveryWrite(`INSERT INTO discovery_discarded(round_id,id,title,reason) VALUES(?,?,?,?) ON CONFLICT DO NOTHING`,
		c.RoundID, c.ID, c.Title, c.Reason)
}

func (t *DiscoveryTx) DiscoverySubmitted(round, id string) (string, error) {
	var result string
	err := t.tx.QueryRowContext(t.ctx, `
		SELECT '' FROM discovery_findings WHERE round_id=? AND proposal_id=?
		UNION ALL SELECT reason FROM discovery_discarded WHERE round_id=? AND id=?`, round, id, round, id).Scan(&result)
	return result, err
}

func (t *DiscoveryTx) CreateDiscoveryProposal(p work.ProposalV2, f work.DiscoveryFinding) error {
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := (&ProposalTx{t.workV2State}).insertProposal(p); err != nil {
		return err
	}
	return t.discoveryWrite(`INSERT INTO discovery_findings(proposal_id,round_id,data) VALUES(?,?,?)`, p.ID, f.RoundID, raw)
}

func (t *DiscoveryTx) IsDiscoveryProposal(id string) (bool, error) {
	var exists bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM discovery_findings WHERE proposal_id=?)`, id).Scan(&exists)
	return exists, err
}

func (t *DiscoveryTx) DiscoveryFinding(machine, bot, id string) (work.DiscoveryFinding, error) {
	var f work.DiscoveryFinding
	var raw []byte
	err := t.tx.QueryRowContext(t.ctx, `SELECT f.data FROM discovery_findings f JOIN discovery_rounds d ON d.id=f.round_id
		WHERE d.machine=? AND d.bot=? AND f.proposal_id=?`, machine, bot, id).Scan(&raw)
	if err != nil {
		return f, err
	}
	err = json.Unmarshal(raw, &f)
	return f, err
}

func (t *DiscoveryTx) QueueDiscoveryHandoff(h work.DiscoveryHandoff) (int64, error) {
	body, err := json.Marshal(h)
	if err != nil {
		return 0, err
	}
	id, err := ledger.InsertEffect(t.ctx, t.tx, t.s.base.Owner().String(), Effect{Kind: work.DiscoveryHandoffEffect, Subject: h.WorkID, Payload: body})
	if err == nil {
		t.wrote++
	}
	return id, err
}

func (s *AssignmentStore) DiscoveryHandoff(ctx context.Context, h work.DiscoveryHandoff) (work.ProposalV2, work.DiscoveryFinding, error) {
	var p work.ProposalV2
	var f work.DiscoveryFinding
	var data []byte
	err := s.base.Reader().QueryRowContext(ctx, `SELECT p.id,p.project_id,p.project_path,p.title,p.description,p.suggested_acceptance,f.data
		FROM discovery_findings f JOIN discovery_rounds d ON d.id=f.round_id
		JOIN work_v2_proposals p ON p.id=f.proposal_id JOIN work_v2_items w ON w.id=p.accepted_work_id
		WHERE d.machine=? AND d.bot=? AND w.id=? AND w.phase NOT IN ('done','cancelled') AND p.state='accepted'`,
		h.Machine, h.Bot, h.WorkID).Scan(&p.ID, &p.ProjectID, &p.ProjectPath, &p.Title, &p.Description, &p.SuggestedAcceptance, &data)
	if err != nil {
		return p, f, err
	}
	return p, f, json.Unmarshal(data, &f)
}

func (t *DiscoveryTx) DiscoveryHandoffStarted(machine, bot, id string) (bool, error) {
	var started bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM project_assistant_bot_facts a
		WHERE a.machine=? AND a.bot=? AND a.collection='Turns'
		AND json_extract(CAST(a.data AS TEXT),'$.idempotency_key')=?
		AND json_extract(CAST(a.data AS TEXT),'$.started_at') IS NOT NULL)`,
		machine, bot, work.DiscoveryHandoffPrefix+id).Scan(&started)
	return started, err
}

func (t *DiscoveryTx) SetDiscoveryJudgment(id string, revisit bool, reason string) error {
	return t.discoveryWrite(`UPDATE discovery_findings SET revisit=?,reason=? WHERE proposal_id=?`, revisit, reason, id)
}

// DiscoverySeen acknowledges the completion marks visible to this Bot.
// Rounds still running or still waiting for a judgment keep their mark.
func (t *DiscoveryTx) DiscoverySeen(machine, bot string, now time.Time) error {
	return t.discoveryWrite(`UPDATE discovery_rounds AS d SET seen_at=? WHERE machine=? AND bot=? AND seen_at IS NULL
		AND EXISTS(SELECT 1 FROM project_assistant_background_tasks b WHERE b.machine=d.machine AND b.bot=d.bot AND b.task=d.id AND b.state='succeeded')
		AND NOT EXISTS(SELECT 1 FROM discovery_findings f JOIN work_v2_proposals p ON p.id=f.proposal_id
			WHERE f.round_id=d.id AND p.state='pending' AND f.revisit=0)`, now, machine, bot)
}

const discoveryRoundFrom = ` FROM discovery_rounds d JOIN project_assistant_background_tasks b
 ON b.machine=d.machine AND b.bot=d.bot AND b.task=d.id
 LEFT JOIN (
 SELECT f.round_id,
 sum(CASE WHEN p.state='pending' AND f.revisit=0 THEN 1 ELSE 0 END) pending,
 sum(CASE WHEN p.state='accepted' THEN 1 ELSE 0 END) accepted,
 count(*) found
 FROM discovery_findings f JOIN work_v2_proposals p ON p.id=f.proposal_id
 GROUP BY f.round_id
 ) AS tally ON tally.round_id=d.id`

func (s *AssignmentStore) DiscoveryProjects(ctx context.Context, machine, bot string) ([]work.DiscoveryProject, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT d.project_id, max(d.project_name), sum(coalesce(tally.pending,0)), count(*),
		max(b.state IN ('waiting','active')),
		max(b.state='succeeded' AND d.seen_at IS NULL AND coalesce(tally.pending,0)=0)`+
		discoveryRoundFrom+` WHERE d.machine=? AND d.bot=? GROUP BY d.project_id ORDER BY 3 DESC, 2, 1`, machine, bot)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.DiscoveryProject{}
	for rows.Next() {
		var p work.DiscoveryProject
		if err := rows.Scan(&p.ID, &p.Name, &p.Pending, &p.Rounds, &p.Running, &p.Unseen); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *AssignmentStore) DiscoveryRounds(ctx context.Context, machine, bot, project string, offset, limit int) ([]work.DiscoveryRound, error) {
	return s.discoveryRounds(ctx, machine, bot, project, "", offset, limit)
}

func (s *AssignmentStore) DiscoveryCards(ctx context.Context, machine, bot, messageIDs string, offset, limit int) ([]work.DiscoveryRound, error) {
	return s.discoveryRounds(ctx, machine, bot, "", messageIDs, offset, limit)
}

// A finding is live once its Board card is done.
const discoveryDeployment = `coalesce(w.phase='done',0)`

// An accepted finding follows its Board card. A card that is done is live. A
// card is in progress while it sits in a working column, has an active
// Session assignment, or any Bot on this machine linked live dispatched work
// to it with board_item_id; that link or assignment names the Session to
// open. A failed, cancelled or refused dispatch does not count. Otherwise the
// card has only been created. The CROSS JOIN keeps Bots as the outer loop so
// the facts table is read by its (machine, bot, collection) key instead of
// scanning every message when SQLite has no statistics.
const discoveryWorkData = `(SELECT json_object(
	'work_id', w.id, 'project_id', w.project_id, 'proposal_id', p.id, 'title', w.title,
	'state', CASE WHEN w.phase='done' THEN 'deployed'
		WHEN w.phase='cancelled' THEN 'workCreated'
		WHEN w.phase<>'created' OR l.data IS NOT NULL OR a.id IS NOT NULL THEN 'implementing'
		ELSE 'workCreated' END,
	'handoff', coalesce((SELECT CASE WHEN e.outcome='off' THEN 'off'
		WHEN e.state IN ('failed','unknown') THEN 'failed'
		WHEN EXISTS (SELECT 1 FROM project_assistant_bot_facts t WHERE t.machine=d.machine AND t.bot=d.bot AND t.collection='Turns'
			AND json_extract(CAST(t.data AS TEXT),'$.idempotency_key')='` + work.DiscoveryHandoffPrefix + `'||w.id
			AND json_extract(CAST(t.data AS TEXT),'$.state') IN ('failed','cancelled','unknown')) THEN 'failed' ELSE '' END FROM outbox e
		WHERE e.kind='` + work.DiscoveryHandoffEffect + `' AND e.subject=w.id ORDER BY e.id DESC LIMIT 1),''),
	'task_id', coalesce(json_extract(l.data,'$.task_id'),''),
	'worker_session', coalesce(nullif(json_extract(l.data,'$.worker_session'),''),a.session_id,''),
	'worker_terminal', coalesce(nullif(json_extract(l.data,'$.worker_terminal'),''),a.terminal_id,'')
) FROM work_v2_items w
LEFT JOIN (SELECT CAST(f.data AS TEXT) AS data, f.machine FROM project_assistant_bots b2
	CROSS JOIN project_assistant_bot_facts f ON f.machine=b2.machine AND f.bot=b2.bot AND f.collection='WorkLinks'
	WHERE json_extract(CAST(f.data AS TEXT),'$.state') IN ('accepted','waiting_for_person','awaiting_dispatcher','executing','completed')) l
	ON l.machine=d.machine AND json_extract(l.data,'$.board_item_id')=w.id
LEFT JOIN work_v2_assignments a ON a.work_id=w.id AND a.state='active'
WHERE w.id=p.accepted_work_id
ORDER BY json_extract(l.data,'$.started_at') DESC,json_extract(l.data,'$.task_id') DESC LIMIT 1)`

func (s *AssignmentStore) discoveryRounds(ctx context.Context, machine, bot, project, messageIDs string, offset, limit int) ([]work.DiscoveryRound, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT d.id,d.project_id,d.project_name,d.focus,d.title,d.sources,d.card_message_id,
		b.started_at,b.ended_at,d.seen_at,d.time_budget,b.state,d.looking_at,
		b.state='waiting' AND EXISTS(SELECT 1 FROM project_assistant_bot_facts origin
			WHERE origin.machine=d.machine AND origin.bot=d.bot AND origin.collection='Turns'
			AND origin.member=json_extract(CAST(b.data AS TEXT),'$.origin_turn_id')
			AND json_extract(CAST(origin.data AS TEXT),'$.state') IN ('queued','accepted','running','waiting_permission')),
		coalesce(tally.found,0),coalesce(tally.pending,0),coalesce(tally.accepted,0),
		(SELECT count(*) FROM discovery_discarded WHERE round_id=d.id),
		(SELECT `+discoveryWorkData+` FROM discovery_findings latest
		 JOIN work_v2_proposals p ON p.id=latest.proposal_id
		 WHERE latest.round_id=d.id AND p.state='accepted' ORDER BY p.resolved_at DESC,p.id DESC LIMIT 1)`+
		discoveryRoundFrom+` WHERE d.machine=? AND d.bot=? AND (?='' OR d.project_id=?)
		AND (?='' OR d.card_message_id IN (SELECT value FROM json_each(?)))
		ORDER BY b.order_id DESC LIMIT ? OFFSET ?`, machine, bot, project, project, messageIDs, messageIDs, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.DiscoveryRound{}
	for rows.Next() {
		var r work.DiscoveryRound
		var sources, linked []byte
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ProjectName, &r.Focus, &r.Title, &sources, &r.CardMessageID,
			&r.StartedAt, &r.EndedAt, &r.SeenAt, &r.TimeBudget, &r.Status, &r.Progress.LookingAt, &r.WaitingForReply,
			&r.Progress.Found, &r.Pending, &r.Accepted, &r.Progress.Discarded, &linked); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(sources, &r.Sources); err != nil {
			return nil, err
		}
		if len(linked) > 0 {
			if err := json.Unmarshal(linked, &r.Work); err != nil {
				return nil, err
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

const discoveryRank = `coalesce(json_extract(CAST(f.data AS TEXT),'$.after.comparable'),0)`

const discoveryCursorRank = `coalesce(json_extract(CAST(cursor_finding.data AS TEXT),'$.after.comparable'),0)`

func (s *AssignmentStore) DiscoveryProposals(ctx context.Context, machine, bot, project, kind, group, after string, limit int) ([]work.DiscoveryProposal, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT p.id,p.title,f.data,p.state,f.revisit,f.reason,p.accepted_work_id,
		`+discoveryDeployment+`,p.version,`+discoveryWorkData+`
		FROM discovery_findings f JOIN discovery_rounds d ON d.id=f.round_id
		JOIN work_v2_proposals p ON p.id=f.proposal_id LEFT JOIN work_v2_items w ON w.id=p.accepted_work_id
		LEFT JOIN work_v2_proposals cursor ON cursor.id=?
		LEFT JOIN discovery_findings cursor_finding ON cursor_finding.proposal_id=cursor.id
		LEFT JOIN discovery_rounds cursor_round ON cursor_round.id=cursor_finding.round_id
		WHERE d.machine=? AND d.bot=? AND d.project_id=?
		AND (?='' OR json_extract(CAST(f.data AS TEXT),'$.type')=?)
		AND (?='' OR (cursor_round.machine,cursor_round.bot,cursor_round.project_id)=(d.machine,d.bot,d.project_id)
			AND (?='' OR json_extract(CAST(cursor_finding.data AS TEXT),'$.type')=?)
			AND (`+discoveryRank+`,p.created_at,p.id)<(`+discoveryCursorRank+`,cursor.created_at,cursor.id))
		AND CASE ? WHEN 'pending' THEN p.state='pending' AND f.revisit=0
			WHEN 'revisit' THEN p.state='pending' AND f.revisit=1
			WHEN 'judged' THEN p.state<>'pending' ELSE 0 END
		ORDER BY `+discoveryRank+` DESC,p.created_at DESC,p.id DESC LIMIT ?`, after, machine, bot, project, kind, kind, after, kind, kind, group, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.DiscoveryProposal{}
	for rows.Next() {
		var p work.DiscoveryProposal
		var data, linked []byte
		if err := rows.Scan(&p.ID, &p.Title, &data, &p.State, &p.Revisit, &p.Reason, &p.WorkID, &p.Deployed, &p.Version, &linked); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &p.Finding); err != nil {
			return nil, err
		}
		if len(linked) > 0 {
			if err := json.Unmarshal(linked, &p.Work); err != nil {
				return nil, err
			}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *AssignmentStore) DiscoveryDiscarded(ctx context.Context, machine, bot, round string, offset, limit int) ([]work.DiscoveryCandidate, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT c.id,c.title,c.reason,c.round_id
		FROM discovery_discarded c JOIN discovery_rounds d ON d.id=c.round_id
		WHERE d.machine=? AND d.bot=? AND d.id=? ORDER BY c.rowid LIMIT ? OFFSET ?`, machine, bot, round, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.DiscoveryCandidate{}
	for rows.Next() {
		var c work.DiscoveryCandidate
		if err := rows.Scan(&c.ID, &c.Title, &c.Reason, &c.RoundID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

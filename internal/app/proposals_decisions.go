package app

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/productcopy"
)

// ——— Decisions ———

// DecisionRequest is a session's question to a person, as its route decoded
// it.
type DecisionRequest struct {
	Session  string
	WorkID   string
	TaskID   string
	Project  string
	Question string
	Options  []work.Option
	Default  string
	Blocking bool
	// Due is how long it waits for an answer; zero is the policy's.
	Due time.Duration
}

// DecisionFiler files a route's answer inside the change's transaction.
type DecisionFiler func(work.Decision) (receipt.Key, receipt.Answer, bool)

// OpenDecision records a session's question. A blocking one is pushed after
// the row is written, once, and the push's outcome is recorded apart: the
// answer this returns — and files — says `pending` for it, which is what was
// true when the question was admitted.
func (p *Participation) OpenDecision(ctx context.Context, req DecisionRequest, file DecisionFiler) (work.Decision, error) {
	switch {
	case checkSession(req.Session) != nil:
		return work.Decision{}, checkSession(req.Session)
	case req.WorkID == "":
		return work.Decision{}, workRefusal(422, "decision_source_required",
			"A decision belongs to the Board item that gives the question its context; work_id is required.")
	case !orchestrator.IsTaskID(req.WorkID):
		return work.Decision{}, workRefusal(400, "invalid_work_id", "work_id is a lowercase UUID.")
	case req.TaskID != "" && !orchestrator.IsTaskID(req.TaskID):
		return work.Decision{}, workRefusal(400, "invalid_task_id", "task_id is a broker task id.")
	case utf8.RuneCountInString(req.Project) > workProjectLimit:
		return work.Decision{}, workRefusal(400, "invalid_project", "project is at most "+strconv.Itoa(workProjectLimit)+" characters.")
	}
	now := p.now()
	var d work.Decision
	err := p.store().WriteWork(ctx, func(tx *store.WorkTx) error {
		project, err := decisionSource(tx, req.WorkID, req.Session)
		if err != nil {
			return err
		}
		d, err = work.NewDecision(work.Decision{ID: newWorkID(), Session: req.Session, WorkID: req.WorkID,
			TaskID: req.TaskID, Project: project, Question: req.Question, Options: req.Options,
			Default: req.Default, Blocking: req.Blocking}, req.Due, p.Decisions, now)
		if err != nil {
			return err
		}
		if err := tx.PutDecision(d, nil, limitOr(p.DecisionLimit, ledger.DecisionOpenLimit)); err != nil {
			return err
		}
		if file != nil {
			if k, a, ok := file(d); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	if err != nil {
		return work.Decision{}, participationRefusal(err)
	}
	if d.Blocking {
		p.PushDecision(context.WithoutCancel(ctx), d.ID)
	}
	return d, nil
}

// decisionSource accepts the current v2 Board and the read-only v1 residue
// during cutover. In both, the asking Session must own one open item. Project
// is derived from that item, never trusted from the request.
func decisionSource(tx *store.WorkTx, id, session string) (string, error) {
	item, err := tx.WorkV2Item(id)
	switch {
	case err == nil:
		if item.Phase.Terminal() {
			return "", workRefusal(409, "decision_source_closed", "A closed Board item cannot receive a new decision.")
		}
		if item.OwnerSession != session {
			return "", workRefusal(409, "decision_source_invalid", "The decision's Board item is not owned by this Session.")
		}
		return item.ProjectPath, nil
	case !errors.Is(err, ledger.ErrNoWorkV2):
		return "", err
	}
	legacy, err := tx.Item(id)
	if errors.Is(err, ledger.ErrNoWork) {
		return "", workRefusal(404, "decision_source_not_found", "No Board item has that work_id.")
	}
	if err != nil {
		return "", err
	}
	if legacy.Place != work.PlaceBoard || legacy.Owner != session ||
		!(legacy.State == work.ItemActive || legacy.State == work.ItemAwaitingClosure) {
		return "", workRefusal(409, "decision_source_invalid", "The decision's Board item is not open and owned by this Session.")
	}
	return legacy.Project, nil
}

// pushText is a blocking decision's notification, its title and its body,
// inside the push's own bounds (80 and 500 characters).
func pushText(d work.Decision, loc *time.Location) (string, string) {
	return pushTextLanguage("zh-Hant", d, loc)
}

func pushTextLanguage(language string, d work.Decision, loc *time.Location) (string, string) {
	title := productcopy.Format(language, "decision.title", map[string]string{"question": d.Question})
	if utf8.RuneCountInString(title) > 80 {
		title = string([]rune(title)[:79]) + "…"
	}
	labels := []string{}
	fallback := d.Default
	for _, o := range d.Options {
		labels = append(labels, o.Label)
		if o.ID == d.Default {
			fallback = o.Label
		}
	}
	if loc == nil {
		loc = time.UTC
	}
	body := productcopy.Format(language, "decision.body", map[string]string{
		"options": strings.Join(labels, productcopy.Format(language, "decision.option_separator", nil)),
		"at":      d.DueAt.In(loc).Format("01-02 15:04"),
		"default": fallback,
	})
	if utf8.RuneCountInString(body) > 500 {
		body = string([]rune(body)[:499]) + "…"
	}
	return title, body
}

func (p *Participation) decisionPushText(d work.Decision, loc *time.Location) (string, string) {
	language := "en"
	if p.ProductLanguage != nil {
		language = p.ProductLanguage()
	}
	return pushTextLanguage(language, d, loc)
}

// PushDecision pushes a blocking decision recorded as pending, once, and
// records what happened. The budget is read, and the outcome written, each in
// its own transaction; the push itself is outside both (D08).
func (p *Participation) PushDecision(ctx context.Context, id string) work.PushState {
	now := p.now()
	var d work.Decision
	outcome := work.PushState("")
	err := p.store().WriteWork(ctx, func(tx *store.WorkTx) error {
		prev, err := tx.Decision(id)
		if err != nil {
			return err
		}
		d = prev
		if prev.Push != work.PushPending {
			outcome = prev.Push
			return nil
		}
		n, err := tx.PushesSince(now.Add(-time.Hour))
		if err != nil {
			return err
		}
		switch {
		case p.PushEnabled != nil && !p.PushEnabled():
			outcome = work.PushNotSubscribed
		case n >= decisionPushHourLimit:
			outcome = work.PushOverBudget
		case p.Push == nil:
			outcome = work.PushNotSubscribed
		default:
			return nil
		}
		next := prev
		next.Push = outcome
		return tx.PutDecision(next, &prev, 0)
	})
	if err != nil || outcome != "" {
		return outcome
	}
	title, body := p.decisionPushText(d, p.Proposals.Location)
	sent, failed, perr := p.Push(ctx, title, body, "decision-"+d.ID)
	switch {
	case perr != nil || (failed > 0 && sent == 0):
		outcome = work.PushFailed
	case sent == 0:
		outcome = work.PushNotSubscribed
	default:
		outcome = work.PushSent
	}
	_ = p.store().WriteWork(ctx, func(tx *store.WorkTx) error {
		prev, err := tx.Decision(id)
		if err != nil || prev.Push != work.PushPending {
			return err
		}
		next := prev
		next.Push = outcome
		if outcome == work.PushSent {
			next.PushedAt = p.now()
		}
		return tx.PutDecision(next, &prev, 0)
	})
	return outcome
}

// AnswerDecision is a person's answer. On the board item the decision is
// about, it is the item's newest fact, written as a move in this
// transaction. via is as Answer's: a decision is one root's question, and
// only a message to that root answers it.
func (p *Participation) AnswerDecision(ctx context.Context, id, option, actor, principal string,
	via *work.Run, file DecisionFiler) (work.Decision, error) {
	if err := checkRelay(actor, via); err != nil {
		return work.Decision{}, err
	}
	now := p.now()
	var out work.Decision
	var closed *DecisionClosure
	err := p.store().WriteWork(ctx, func(tx *store.WorkTx) error {
		closed = nil
		prev, err := tx.Decision(id)
		if err != nil {
			return err
		}
		if via != nil {
			if err := work.RelayTo(*via, prev.Session, prev.CreatedAt); err != nil {
				return err
			}
		}
		next, err := work.AnswerDecision(prev, option, actor, now)
		if err != nil {
			return err
		}
		if err := tx.PutDecision(next, &prev, 0); err != nil {
			return err
		}
		next.Version = prev.Version + 1
		out = next
		if closed, err = p.decisionMove(tx, next, principal, via, now); err != nil {
			return err
		}
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	if err == nil {
		p.tellClosed(ctx, closed)
	}
	return out, participationRefusal(err)
}

// DismissDecision is a person setting a decision aside without choosing any
// of its options: the question went stale, or no option fits. It withdraws
// the decision, clears the waiting_user of the item it was about in the same
// transaction, and tells the owning Session it was dismissed so the Session
// does not keep waiting on an answer that will never come. via is as
// AnswerDecision's.
func (p *Participation) DismissDecision(ctx context.Context, id, actor, principal string,
	via *work.Run, file DecisionFiler) (work.Decision, error) {
	if err := checkRelay(actor, via); err != nil {
		return work.Decision{}, err
	}
	now := p.now()
	var out work.Decision
	var closed *DecisionClosure
	err := p.store().WriteWork(ctx, func(tx *store.WorkTx) error {
		closed = nil
		prev, err := tx.Decision(id)
		if err != nil {
			return err
		}
		if via != nil {
			if err := work.RelayTo(*via, prev.Session, prev.CreatedAt); err != nil {
				return err
			}
		}
		next, err := work.DismissDecision(prev, actor, now)
		if err != nil {
			return err
		}
		if err := tx.PutDecision(next, &prev, 0); err != nil {
			return err
		}
		next.Version = prev.Version + 1
		out = next
		if closed, err = p.decisionMove(tx, next, principal, via, now); err != nil {
			return err
		}
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	if err == nil {
		p.tellClosed(ctx, closed)
	}
	return out, participationRefusal(err)
}

// decisionMove writes a closed decision's fact on the board item it is
// about, in the transaction that closed it. On the current Board, an item
// whose waiting_user points at this decision leaves the wait, and the event
// records the answer: a crash can never leave a closed decision with its item
// still waiting. On the v1 residue it is the item's newest move.
func (p *Participation) decisionMove(tx *store.WorkTx, d work.Decision, principal string, via *work.Run,
	now time.Time) (*DecisionClosure, error) {
	if d.WorkID == "" {
		return nil, nil
	}
	var closed *DecisionClosure
	err := tx.WorkV2(func(v *store.WorkV2Tx) error {
		it, err := v.Items().Item(d.WorkID)
		if errors.Is(err, ledger.ErrNoWorkV2) {
			return nil
		}
		if err != nil {
			return err
		}
		if it.DecisionID != d.ID || it.Condition != work.ConditionWaitingUser {
			return nil
		}
		owner, err := v.Assignments().ActiveAssignment(it.ID)
		if err != nil {
			return err
		}
		next := it
		next.Condition, next.UserAction, next.DecisionID, next.UpdatedAt = "", "", "", now
		event := map[string]any{"decision_id": d.ID, "state": d.State, "answer": d.Answer,
			"label": d.OptionLabel(d.Answer), "answered_by": d.AnsweredBy}
		if principal != "" {
			event["principal"] = principal
		}
		if via != nil {
			event["run"] = via.Evidence()
		}
		if err := v.Items().PutItem(it, next, "decision.closed", d.AnsweredBy, payload(event)); err != nil {
			return err
		}
		closed = &DecisionClosure{Decision: d, ItemID: it.ID, Title: it.Title, Owner: owner}
		return nil
	})
	if err != nil || closed != nil {
		return closed, err
	}
	it, err := tx.Item(d.WorkID)
	if errors.Is(err, ledger.ErrNoWork) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if it.Place != work.PlaceBoard || !(it.State == work.ItemActive || it.State == work.ItemAwaitingClosure) {
		return nil, nil
	}
	c := work.DecisionChange(d, it, now)
	if principal != "" {
		c.Evidence["principal"] = principal
	}
	if via != nil {
		c.Evidence["run"] = via.Evidence()
	}
	return nil, tx.Put(it, c.Apply(it, now), ledger.MoveOf(it.ID, c, now))
}

// DecisionPage is one read of the decisions.
type DecisionPage struct {
	Counts map[work.DecisionState]int64
	Rows   []work.Decision
	Next   string
}

// DecisionList reads one page of decisions, newest first.
func (p *Participation) DecisionList(ctx context.Context, state work.DecisionState, session, cursor string) (DecisionPage, error) {
	q := ledger.DecisionQuery{State: state, Session: session, Limit: WorkPageSize + 1}
	if cursor != "" {
		at, id, err := parseCreatedCursor(cursor)
		if err != nil {
			return DecisionPage{}, err
		}
		q.AfterCreated, q.AfterID = at, id
	}
	rows, err := p.store().Decisions(ctx, q)
	if err != nil {
		return DecisionPage{}, participationRefusal(err)
	}
	counts, err := p.store().DecisionCounts(ctx)
	if err != nil {
		return DecisionPage{}, participationRefusal(err)
	}
	page := DecisionPage{Counts: counts, Rows: rows}
	if len(rows) > WorkPageSize {
		page.Rows = rows[:WorkPageSize]
		last := page.Rows[len(page.Rows)-1]
		page.Next = strconv.FormatInt(last.CreatedAt.Unix(), 10) + ":" + last.ID
	}
	return page, nil
}

// Decision reads one decision.
func (p *Participation) Decision(ctx context.Context, id string) (work.Decision, error) {
	d, err := p.store().DecisionRow(ctx, id)
	return d, participationRefusal(err)
}

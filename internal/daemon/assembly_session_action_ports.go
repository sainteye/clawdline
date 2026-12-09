package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (a *sessionAssembly) recordRootClosure(ctx context.Context, assignment string, closed session.Session, method string, forced bool) error {
	if a.ext != nil && a.ext.browser != nil {
		a.ext.browser.ForgetClosedSession(closed.ConversationID)
	}
	broker := a.host.brokerHandle()
	if assignment == "" || broker == nil {
		return nil
	}
	return broker.Beat.RecordRootClosure(context.WithoutCancel(ctx), assignment, closed, method, forced)
}

// An agent's audit and close are separate reads. A reused terminal must not
// turn the earlier Root projection into a receipt for a later Session.
func (a *sessionAssembly) recordAuditedRootClosure(ctx context.Context, audit daemonports.WorkCloseAudit, closed session.Session, method string) error {
	if audit.RootAssignment == "" {
		if a.ext != nil && a.ext.browser != nil {
			a.ext.browser.ForgetClosedSession(closed.ConversationID)
		}
		return nil
	}
	before := audit.Target
	if before.ID != closed.ID || before.Backend != closed.Backend || before.Assistant != closed.Assistant ||
		(before.PID != 0 && before.PID != closed.PID) ||
		(before.ConversationID != "" && before.ConversationID != closed.ConversationID) ||
		(before.PID == 0 && before.ConversationID == "") {
		return errors.New("closed Session changed since Root identity was audited")
	}
	return a.recordRootClosure(ctx, audit.RootAssignment, closed, method, false)
}

// closeActions is actions for a person's close: a forced one first takes the
// session off the Board items it owns that nobody has started, through the
// same operation the Board's own unassign route runs, in the person's name;
// every one takes it off the items waiting on the person to deploy, and
// stops the heavy commands it handed to the daemon once it is gone.
func (a *sessionAssembly) closeActions(r *http.Request) app.Actions {
	return a.closeActionsAs(httptransport.PersonPrincipal(r))
}

// closeActionsAs is closeActions in a named principal's name: a close carried
// out later, when the request that asked for it is gone.
func (a *sessionAssembly) closeActionsAs(actor string) app.Actions {
	act := a.actions()
	if a.host.storeHandle() == nil {
		return act
	}
	act.ReleaseUnstarted = func(ctx context.Context, sess session.Session) error {
		return a.releaseUnstarted(ctx, sess.ConversationID, actor)
	}
	act.ReleaseAwaitingDeploy = func(ctx context.Context, sess session.Session) error {
		return a.releaseAwaitingDeploy(ctx, sess.ConversationID, actor)
	}
	act.StopHeavyCallbacks = func(ctx context.Context, sess session.Session) {
		if lc := a.host.lifecycleSvc(); lc != nil {
			lc.StopHeavyCallbacks(ctx, sess, actor)
		}
	}
	return act
}

// releaseAwaitingDeploy takes the conversation off every Board item it owns
// that waits on the person to deploy it, keeping that decision open. An item
// already released answers item_unassigned and is skipped, so a retried close
// goes on from where the first stopped.
func (a *sessionAssembly) releaseAwaitingDeploy(ctx context.Context, conversation, actor string) error {
	items, err := sessionstore.New(a.host.storeHandle().DB()).DeployingAwaitingPersonItems(ctx, conversation)
	if err != nil {
		return err
	}
	for _, item := range items {
		_, err := a.work.workV2().ReleaseAtClose(ctx, item.ID, item.Version, actor)
		var refused *app.WorkError
		if errors.As(err, &refused) && refused.Code == "item_unassigned" {
			continue
		}
		if err != nil {
			return fmt.Errorf("release board item %s: %w", item.ID, err)
		}
	}
	return nil
}

// releaseUnstarted unassigns every unstarted Board item the conversation owns.
// An item somebody else already took off it, or that started meanwhile, is no
// longer this close's to release: the first answers item_unassigned, and the
// second is not in the list, so a retried close after a partial release goes
// on from where the first stopped.
func (a *sessionAssembly) releaseUnstarted(ctx context.Context, conversation, actor string) error {
	items, err := sessionstore.New(a.host.storeHandle().DB()).UnstartedBoardItems(ctx, conversation)
	if err != nil {
		return err
	}
	for _, item := range items {
		_, err := a.work.workV2().Unassign(ctx, item.ID, item.Version, actor, nil)
		var refused *app.WorkError
		if errors.As(err, &refused) && refused.Code == "item_unassigned" {
			continue
		}
		if err != nil {
			return fmt.Errorf("release board item %s: %w", item.ID, err)
		}
	}
	return nil
}

// personWrote records what a person's typed message to sent establishes: the
// one reading that says they are there (proposals.go, board-redesign §4.3),
// the run the session relays their words under (runs.go, U4), and — for a
// finished child — that its pending close is given up, because the
// conversation is theirs again. That last one is written to the store now
// rather than left to the beat to infer from two readings
// (orchestrator/linger.go).
func (a *sessionAssembly) personWrote(ctx context.Context, r *http.Request, sent session.Session, text string) {
	a.work.heardFrom(sent)
	a.orchestrator.issueRun(ctx, r, sent, text)
	broker := a.host.brokerHandle()
	if broker == nil {
		return
	}
	if _, err := broker.Beat.KeepAfterPersonMessage(ctx, sent.ID); err != nil {
		log.Printf("send: the pending close of %s could not be given up: %v", sent.ID, err)
	}
}

type processPin struct {
	pid            int
	started        time.Time
	rootAssignment string
}

func (a *sessionAssembly) closeEvidence(w http.ResponseWriter, ctx context.Context, id, expected string, force bool, pin *processPin) bool {
	svc := a.service()
	if svc == nil {
		httptransport.WriteRefusal(w, http.StatusConflict, "close_inventory_unavailable", "A fresh Session inventory did not complete. Try again after the next scan.")
		return false
	}
	evidence, ok := svc.CloseEvidence(w, ctx, id, expected, force)
	if pin != nil {
		*pin = processPin{pid: evidence.PID, started: evidence.Started, rootAssignment: evidence.RootAssignment}
	}
	return ok
}

func (a *sessionAssembly) actions() app.Actions {
	if svc := a.service(); svc != nil {
		return svc.Actions()
	}
	return app.Actions{Store: a.host.storeHandle()}
}

func (a *sessionAssembly) find(ctx context.Context, id string) (session.Session, error) {
	return a.actions().Find(ctx, id)
}

func (a *sessionAssembly) findForRead(ctx context.Context, id string) (session.Session, error) {
	return a.actions().FindForRead(ctx, id)
}

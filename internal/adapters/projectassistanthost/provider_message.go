package projectassistanthost

import (
	"context"
	"errors"
	"net/http"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

var _ app.WorkMessageTools = NativeWork{}
var _ app.WorkCloseTools = NativeWork{}

// relayedWorkMessage names the Bot whose request the dispatcher passes on. A
// requester on another machine, or one no longer readable, is named generically.
func relayedWorkMessage(requester, text string) string {
	if requester == "" {
		return "轉述另一個 Bot 的請求／relaying a request from another Bot:\n" + text
	}
	return "轉述 " + requester + " 的請求／relaying a request from " + requester + ":\n" + text
}

// peerRequester reads the name of the local Bot that sent this peer request
// from the exchange record. A network request carries no local Bot name.
func (h *Host) peerRequester(ctx context.Context, key pa.BotKey, turn pa.Turn) string {
	return h.peerDispatchRequester(ctx, key, turn).Name
}

func (h *Host) peerDispatchRequester(ctx context.Context, key pa.BotKey, turn pa.Turn) pa.Bot {
	if turn.Origin != pa.BotRequestOrigin || turn.ExchangeID == "" {
		return pa.Bot{}
	}
	x, err := h.store.Exchange(ctx, key, turn.ExchangeID)
	if err != nil {
		return pa.Bot{}
	}
	sender, err := h.store.Bot(ctx, x.Source.Key)
	if err != nil {
		return pa.Bot{}
	}
	return sender
}

// peerWorkOwner resolves a private thread worker to the conversation of the
// Bot that durably owns it, the chat its dispatched work belongs to. A Bot's
// own chat, a missing owner or a changed Project resolves to nothing.
func peerWorkOwner(ctx context.Context, st *featurestore.Store, worker pa.Bot) pa.Fence {
	owner, err := st.BackgroundOwner(ctx, worker.Key)
	if err != nil || owner.BotID == "" || owner.MachineID != worker.Key.MachineID {
		return pa.Fence{}
	}
	bot, err := st.Bot(ctx, owner)
	if err != nil || bot.Project != worker.Project || bot.ConversationID == "" {
		return pa.Fence{}
	}
	return pa.Fence{Key: owner, Project: bot.Project, ConversationID: bot.ConversationID}
}

// dispatchPeerWork gives the broker a deterministic main-chat owner. That
// turn is written with the work projection only after durable admission.
func (h *Host) dispatchPeerWork(ctx context.Context, r *app.Engine, owner pa.Fence, turn pa.Turn, q pa.WorkRequest) (pa.WorkLink, error) {
	if owner.Key.BotID == "" {
		return pa.WorkLink{}, failure(pa.ScopeDenied, "work_owner")
	}
	taskID := botsvc.AssistantTaskID(q.Command)
	q.OwnerTurnID = app.PeerDispatchNoticePrefix + taskID
	fence, err := r.Collaboration.PeerDispatchFence(ctx, owner, q.OwnerTurnID)
	if err != nil {
		return pa.WorkLink{}, err
	}
	q.OwnerFence = fence
	requester := h.peerDispatchRequester(ctx, q.Command.Key, turn)
	q.PeerDispatch = pa.PeerDispatchAttribution{Requester: requester.Name, Appearance: requester.Appearance, Language: h.productLanguage()}
	link, dispatchErr := r.DispatchWork(ctx, q)
	if dispatchErr == nil || link.TaskID != "" || q.Choice.Mode == pa.DispatchModeRoot {
		return link, dispatchErr
	}
	// A lost response must not turn admitted work into a refusal. Read the
	// durable task even when the native tool's waiting context expired.
	ctx = context.WithoutCancel(ctx)
	var refusal model.Refusal
	if _, _, probe := h.o.Broker.Work.Ledger.Record(ctx, taskID); !errors.As(probe, &refusal) || refusal.Status != http.StatusNotFound || refusal.Code != "not_found" {
		return link, dispatchErr
	}
	var typed *pa.Failure
	code, field := "dispatch_failed", ""
	switch {
	case errors.As(dispatchErr, &typed):
		if typed.Code == pa.OutcomeUnknown {
			return link, dispatchErr
		}
		code, field = string(typed.Code), typed.Field
	case errors.As(dispatchErr, &refusal):
		code = refusal.Code
	case errors.Is(dispatchErr, context.DeadlineExceeded):
		code = "deadline_exceeded"
	case errors.Is(dispatchErr, context.Canceled):
		code = "cancelled"
	}
	if err = r.Collaboration.RecordPeerDispatchFailure(ctx, q, taskID, code, field); err != nil {
		return link, errors.Join(dispatchErr, err)
	}
	return link, dispatchErr
}

// productLanguage is the language a chat notice is written in when it is
// recorded; an absent reader means English.
func (h *Host) productLanguage() string {
	if h.o.ProductLanguage == nil {
		return "en"
	}
	return h.o.ProductLanguage()
}

// MessageWork binds message_work to the execution's own signed actor. The
// broker then decides from the task record whether this Bot, or another Bot
// of its Project on this machine, dispatched a work Session that is still
// open; the model never supplies a terminal, an owner or an identity.
//
// On a turn answering another Bot, the text is prefixed with who asked, so the
// worker reads a relayed request from a peer rather than its dispatcher's own
// words. Neither is the person's authorization.
func (w NativeWork) MessageWork(ctx context.Context, taskID, text, key string) (pa.WorkMessageReceipt, error) {
	if !w.caps.workControl || w.scope == nil {
		return pa.WorkMessageReceipt{}, failure(pa.Disabled, "native_work")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.WorkMessageReceipt{}, e
	}
	defer cancel()
	if pa.IsPeerRequest(s.turn.Origin) {
		text = relayedWorkMessage(s.h.peerRequester(ctx, s.q.Bot.Key, s.turn), text)
	}
	if e = s.journal(ctx, "message_work"); e != nil {
		return pa.WorkMessageReceipt{}, e
	}
	return s.b.Message(ctx, s.actor, taskID, text, key)
}

func (w NativeWork) CloseWork(ctx context.Context, taskID string, round int) (pa.WorkLink, error) {
	if !w.caps.workControl || w.scope == nil {
		return pa.WorkLink{}, failure(pa.Disabled, "native_work")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.WorkLink{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "message_work"); e != nil {
		return pa.WorkLink{}, e
	}
	return s.b.CloseWork(ctx, s.actor, taskID, round)
}

func (w NativeWork) CancelWork(ctx context.Context, taskID, reason, key string) (pa.WorkLink, error) {
	if !w.caps.workControl || w.scope == nil {
		return pa.WorkLink{}, failure(pa.Disabled, "native_work")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.WorkLink{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "message_work"); e != nil {
		return pa.WorkLink{}, e
	}
	return s.b.CancelWork(ctx, s.actor, taskID, reason, key)
}

func (w NativeWork) ListProjects(ctx context.Context) ([]app.ListedProject, error) {
	if !w.caps.dispatch || w.scope == nil {
		return nil, failure(pa.Disabled, "native_work")
	}
	return w.scope.listProjects(ctx)
}

func (w NativeWork) ReadWorkReportFile(ctx context.Context, taskID, name string) (pa.WorkReportFileContent, error) {
	if !w.caps.workRead || w.scope == nil {
		return pa.WorkReportFileContent{}, failure(pa.Disabled, "native_work")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.WorkReportFileContent{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "status"); e != nil {
		return pa.WorkReportFileContent{}, e
	}
	return s.b.ReadReportFile(ctx, s.actor, taskID, name)
}

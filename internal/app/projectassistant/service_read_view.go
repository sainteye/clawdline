package projectassistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	"github.com/sainteye/clawdline/internal/domain/botreadtrace"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// ReadViewResult carries facts and a publication fence. The caller must call
// Revalidate after serialization and immediately before publishing any bytes.
// Neither the epoch nor the SQL snapshot is proof of current human authority.
type ReadViewResult struct {
	View   ReadView
	Source pa.SourceStatus
	check  func(context.Context) error
}

func (r ReadViewResult) Revalidate(ctx context.Context) error {
	if r.check == nil {
		return serviceFailure(pa.ScopeDenied, "view_publication")
	}
	return r.check(ctx)
}

// ObservedAt is descriptive, not authority. Everything that determines the
// current source ceiling is bound, including write downgrades on a read page.
func readViewBinding(a Authority) string {
	b, _ := json.Marshal(struct {
		Principal, Reader, Revision, Machine string
		State                                pa.SourceState
		Access                               pa.Access
		Readable, Writable, Fresh            bool
		Feature                              pa.FeatureState
	}{a.PrincipalID, a.ReaderID, a.AuthorizationRevision, a.Source.MachineID,
		a.Source.State, a.Source.Access, a.Source.Readable, a.Source.Writable, a.Source.Fresh, a.Feature})
	hash := sha256.Sum256(b)
	return hex.EncodeToString(hash[:])
}

func readViewAuthority(ctx context.Context, s *Service, key pa.BotKey) (Authority, error) {
	a, err := s.authorize(ctx, key, false)
	if err == nil && (a.Source.State != pa.SourceOnline || !a.Source.Fresh) {
		err = serviceFailure(pa.Offline, "view_source")
	}
	if err == nil && a.Source.Access != pa.Interactive && a.Source.Access != pa.HistoryOnly {
		err = serviceFailure(pa.Disabled, "view_source_access")
	}
	return a, err
}

// View is additive: missing composition refuses only this new projection.
// Only an interrupted, idle chat with write access probes continuation readiness.
func (s *Service) View(ctx context.Context, q pa.ReadViewRequest) (ReadViewResult, error) {
	if err := pa.CheckReadViewRequest(q); err != nil {
		return ReadViewResult{}, err
	}
	authorize := botreadtrace.Measure(ctx, "view_authority")
	workerCtx, _, err := backgroundChannel(ctx, s, q.Key)
	if err != nil {
		authorize()
		return ReadViewResult{}, err
	}
	ctx = workerCtx
	a, err := readViewAuthority(ctx, s, q.Key)
	authorize()
	if err != nil {
		return ReadViewResult{}, err
	}
	if s.opts.ReadViews == nil || s.opts.ReadViewByteLimit <= 0 {
		return ReadViewResult{}, serviceFailure(pa.Unsupported, "read_views")
	}
	binding := readViewBinding(a)
	check := func(ctx context.Context) error {
		currentCtx, _, err := backgroundChannel(ctx, s, q.Key)
		if err != nil {
			return err
		}
		current, err := readViewAuthority(currentCtx, s, q.Key)
		if err != nil {
			return err
		}
		if readViewBinding(current) != binding {
			return serviceFailure(pa.Revoked, "view_authority_changed")
		}
		return ctx.Err()
	}
	view, err := s.opts.ReadViews.Read(ctx, ReadViewQuery{Request: q,
		AuthorizationBinding: binding, ByteLimit: s.opts.ReadViewByteLimit,
		CursorByteLimit: pa.MaxReadViewCursorBytes})
	if err != nil {
		return ReadViewResult{}, err
	}
	h := view.Head
	if h.Key != q.Key || h.Project.MachineID != q.Key.MachineID || pa.ValidateScope(h.Project) != nil ||
		h.Conversation.Key != q.Key || h.Conversation.ID != q.ConversationID ||
		h.CurrentFence.Key != q.Key || h.CurrentFence.Project != h.Project || h.CurrentFence.ConversationID != q.ConversationID ||
		h.CurrentFence.BindingID != h.Conversation.BindingID || h.CurrentFence.Generation != h.Conversation.Generation ||
		view.Mode != q.Mode || view.SourceEpoch == "" || (q.SourceEpoch != "" && q.SourceEpoch != view.SourceEpoch) {
		return ReadViewResult{}, serviceFailure(pa.ScopeDenied, "view_identity")
	}
	if view.Snapshot != nil && (view.Snapshot.Bot.Key != q.Key || view.Snapshot.Bot.Project != h.Project || view.Snapshot.Bot.ConversationID != q.ConversationID) {
		return ReadViewResult{}, serviceFailure(pa.ScopeDenied, "view_snapshot_identity")
	}
	if a.Source.Writable && a.Feature.CheckWrite() == nil && h.UnknownTurnCount == 1 && h.Conversation.ActiveTurnID == "" &&
		(q.Mode == pa.ReadViewSnapshot || q.Mode == pa.ReadViewEvents) {
		if resume, ok := s.opts.Runtime.(interface {
			RestartResumeTurn(context.Context, ReadViewHead) string
		}); ok {
			view.Head.ResumeTurnID = resume.RestartResumeTurn(ctx, h)
		}
	}
	recheck := botreadtrace.Measure(ctx, "view_revalidate")
	err = check(ctx)
	recheck()
	if err != nil {
		return ReadViewResult{}, err
	}
	if view.Snapshot != nil {
		for i := range view.Snapshot.QueuedMessages {
			personalizeReaction(&view.Snapshot.QueuedMessages[i], a.ReaderID)
		}
	}
	for i := range view.Items {
		personalizeReaction(view.Items[i].Message, a.ReaderID)
		if e := view.Items[i].Event; e != nil {
			personalizeReaction(e.Message, a.ReaderID)
		}
	}
	return ReadViewResult{View: view, Source: a.Source, check: check}, nil
}

// FollowView subscribes before reading the cursor. A committed update in
// that gap is either in the first view or remains signalled. The read
// transaction ends before the wait.
func (s *Service) FollowView(ctx context.Context, q pa.ReadViewRequest) (ReadViewResult, error) {
	if q.Mode != pa.ReadViewEvents {
		return ReadViewResult{}, serviceFailure(pa.Invalid, "view_follow_mode")
	}
	wakeups, canSubscribe := s.opts.Repository.(interface {
		SubscribeChat(pa.BotKey, string) (<-chan struct{}, func(), error)
	})
	views, canCheck := s.opts.ReadViews.(interface {
		ChatChanged(context.Context, ReadViewHead) (bool, error)
	})
	if !canSubscribe || !canCheck {
		return ReadViewResult{}, serviceFailure(pa.Unsupported, "view_follow")
	}
	urgent, closeSubscription, err := wakeups.SubscribeChat(q.Key, q.ConversationID)
	if err != nil {
		return ReadViewResult{}, err
	}
	defer closeSubscription()
	page, err := s.View(ctx, q)
	if err != nil || page.View.HasMore {
		return page, err
	}
	for _, item := range page.View.Items {
		if item.Event != nil && pa.WakesChat(item.Event.Kind) {
			return page, nil
		}
	}
	endWait := apiperformance.BeginLongPollWait(ctx)
	timer := time.NewTimer(time.Duration(capacity.MaximumBotRefreshMilliseconds) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		endWait()
		return ReadViewResult{}, ctx.Err()
	case <-urgent:
		endWait()
		return s.View(ctx, q)
	case <-timer.C:
		endWait()
		changed, err := views.ChatChanged(ctx, page.View.Head)
		if err != nil {
			return ReadViewResult{}, err
		}
		if changed {
			return s.View(ctx, q)
		}
		return page, nil
	}
}

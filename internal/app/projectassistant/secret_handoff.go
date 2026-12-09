package projectassistant

import (
	"context"
	"errors"
	"time"

	rootapp "github.com/sainteye/clawdline/internal/app"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (ds *DecisionService) secretHandoffs() (SecretHandoffRepository, error) {
	p, ok := ds.o.Repository.(SecretHandoffRepository)
	if !ok {
		return nil, runtimeFailure(pa.Unsupported, "secret_handoff")
	}
	return p, nil
}

// RequestSecret records a one-time Secret Handoff card in the Bot's main chat
// from an active, person-rooted turn. It never accepts or returns a secret.
func (ds *DecisionService) RequestSecret(ctx context.Context, fence pa.Fence, turnID string, q pa.RequestSecretInput) (pa.PermissionOffer, error) {
	p, err := ds.secretHandoffs()
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	if err = pa.CheckRequestSecret(q); err != nil {
		return pa.PermissionOffer{}, err
	}
	a, err := ds.pool.acquire(fence.Key)
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	defer ds.pool.release(a)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped.Load() || a.turnID != turnID {
		return pa.PermissionOffer{}, runtimeFailure(pa.StaleGeneration, "secret_handoff_turn")
	}
	bot, err := ds.o.Repository.Bot(ctx, fence.Key)
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	if err = ds.pool.authorized(ctx, bot.Key, bot.Project); err != nil {
		return pa.PermissionOffer{}, err
	}
	return p.OfferSecretHandoff(ctx, fence, turnID, q, ds.o.Clock())
}

// secretHandoffReceiptPayload excludes the secret value and its length so
// durable receipts can never be used as an offline guessing oracle.
type secretHandoffReceiptPayload struct {
	Version string `json:"version"`
	OfferID string `json:"offer_id"`
	Action  string `json:"action"`
}

// SecretHandoffHandler owns person-to-Bot Secret Handoff submission and
// decline without growing Service.
type SecretHandoffHandler struct {
	repo      Repository
	runtime   Runtime
	secrets   SecretHandoffMemory
	authorize func(context.Context, pa.BotKey, bool) (Authority, error)
	clock     func() time.Time
}

// NewSecretHandoffHandler constructs the dedicated Secret Handoff collaborator.
func NewSecretHandoffHandler(opts ServiceOptions) *SecretHandoffHandler {
	return &SecretHandoffHandler{
		repo:      opts.Repository,
		runtime:   opts.Runtime,
		secrets:   opts.SecretHandoffs,
		authorize: opts.Authorize,
		clock:     opts.Clock,
	}
}

func (h *SecretHandoffHandler) checkAuthority(ctx context.Context, key pa.BotKey) (Authority, error) {
	a, err := h.authorize(ctx, key, true)
	if err != nil {
		return Authority{}, err
	}
	if err = pa.CheckSource(a.Source, true); err != nil {
		return Authority{}, err
	}
	if err = a.Feature.CheckWrite(); err != nil {
		return Authority{}, err
	}
	return a, nil
}

func (h *SecretHandoffHandler) recheckEffect(ctx context.Context, key pa.BotKey, expected Authority) (Authority, error) {
	current, err := h.checkAuthority(ctx, key)
	if err != nil {
		return Authority{}, err
	}
	return sameEffectAuthority(expected, current)
}

func (h *SecretHandoffHandler) replay(ctx context.Context, c pa.Command) (*pa.Receipt, error) {
	r, err := h.repo.Receipt(ctx, c)
	if err != nil {
		return nil, err
	}
	if _, err = pa.DecideReplay(c, r); err != nil {
		return nil, err
	}
	return r, nil
}

// Submit handles a person's submission or decline on a Bot Secret Handoff
// card. The value lives only in memory with a short TTL and never enters the
// offer, chat messages, receipts, or audit records.
func (h *SecretHandoffHandler) Submit(ctx context.Context, action pa.SecretHandoffAction, value []byte) (pa.Receipt, error) {
	if h == nil || h.repo == nil || h.runtime == nil || h.authorize == nil || h.clock == nil {
		return pa.Receipt{}, serviceFailure(pa.Unsupported, "secret_handoff")
	}
	if err := pa.CheckSecretHandoffAction(action); err != nil {
		return pa.Receipt{}, err
	}
	if action.Action == pa.SecretHandoffActionSubmit {
		if len(value) == 0 {
			return pa.Receipt{}, serviceFailure(pa.Invalid, "secret_empty")
		}
		if len(value) > rootapp.MaxSecretHandoffBytes {
			return pa.Receipt{}, serviceFailure(pa.CapacityFull, "secret_too_large")
		}
		if h.secrets == nil {
			return pa.Receipt{}, serviceFailure(pa.Unsupported, "secret_handoff")
		}
	}
	a, err := h.checkAuthority(ctx, action.Command.Key)
	if err != nil {
		return pa.Receipt{}, pa.NotSent(err, "secret_handoff_authority")
	}
	if action.Command.Key != action.Fence.Key {
		return pa.Receipt{}, serviceFailure(pa.ScopeDenied, "secret_handoff_key")
	}
	if _, err = canonicalCommand(action.Command, pa.SecretHandoffOperation, a.PrincipalID, secretHandoffReceiptPayload{
		Version: "bot-secret-handoff-operation-v1",
		OfferID: action.OfferID,
		Action:  action.Action,
	}); err != nil {
		return pa.Receipt{}, pa.NotSent(err, "secret_handoff_command")
	}
	a, err = h.recheckEffect(ctx, action.Command.Key, a)
	if err != nil {
		return pa.Receipt{}, pa.NotSent(err, "secret_handoff_authority")
	}
	offer, err := h.repo.Permission(ctx, action.Command.Key, action.OfferID)
	if err != nil {
		return pa.Receipt{}, pa.NotSent(err, "secret_handoff_offer")
	}
	if offer.Kind != pa.SecretHandoffOfferKind || offer.SecretHandoff == nil {
		return pa.Receipt{}, serviceFailure(pa.Invalid, "secret_handoff_offer")
	}
	cmd := action.Command
	cmd.Operation, cmd.IdempotencyKey, cmd.ClientAttemptID = pa.SendOperation, "secret-handoff-"+offer.ID, ""
	cmd, err = canonicalCommand(cmd, pa.SendOperation, a.PrincipalID, secretHandoffReceiptPayload{
		Version: "bot-secret-handoff-operation-v1",
		OfferID: offer.ID,
		Action:  action.Action,
	})
	if err != nil {
		return pa.Receipt{}, err
	}
	prior, err := h.replay(ctx, cmd)
	if pa.Code(err) == pa.IdempotencyConflict {
		return pa.Receipt{}, serviceFailure(pa.StaleVersion, "secret_handoff_closed")
	}
	if err != nil {
		return pa.Receipt{}, pa.NotSent(err, "secret_handoff_receipt")
	}
	if prior != nil {
		return *prior, nil
	}
	bot, err := h.repo.Bot(ctx, action.Command.Key)
	if err != nil {
		return pa.Receipt{}, pa.NotSent(err, "secret_handoff_bot")
	}
	conv, err := h.repo.Conversation(ctx, action.Command.Key, bot.ConversationID)
	if err != nil {
		return pa.Receipt{}, pa.NotSent(err, "secret_handoff_conversation")
	}
	if err = pa.CheckSecretHandoffOffer(offer, action, bot, h.clock()); err != nil {
		return pa.Receipt{}, err
	}
	resolved := offer
	resolved.State = pa.PermissionResolved
	req := *offer.SecretHandoff
	if action.Action == pa.SecretHandoffActionDecline {
		req.Status = pa.SecretHandoffStatusDeclined
	} else {
		req.Status = pa.SecretHandoffStatusReceived
	}
	resolved.SecretHandoff = &req
	message := pa.SendMessage{
		Fence: currentFence(bot, conv),
		Text:  pa.SecretHandoffPrompt(resolved, action.Action),
	}
	authorityCheck := func(ctx context.Context) error {
		_, e := h.recheckEffect(ctx, action.Command.Key, a)
		return e
	}
	submit := func() (pa.Receipt, error) {
		return h.runtime.Submit(ctx, Submission{
			Command:        cmd,
			Message:        message,
			CallerReaderID: a.ReaderID,
			Decision:       &resolved,
			InputOwner:     InputOwner{Authority: readViewBinding(a)},
			AuthorityCheck: authorityCheck,
			Feature:        a.Feature,
			Source:         a.Source,
		})
	}
	if action.Action == pa.SecretHandoffActionDecline {
		return submit()
	}
	scope := pa.BotSecretScope(bot.Key, bot.ConversationID)
	var receipt pa.Receipt
	if err := h.secrets.PutAndCommit(offer.ID, scope, value, func() error {
		var subErr error
		receipt, subErr = submit()
		return subErr
	}); err != nil {
		switch {
		case errors.Is(err, rootapp.ErrSecretFull):
			return pa.Receipt{}, serviceFailure(pa.CapacityFull, "secret_handoffs_full")
		case errors.Is(err, rootapp.ErrSecretUnavailable):
			return pa.Receipt{}, serviceFailure(pa.StaleVersion, "secret_handoff_closed")
		default:
			return pa.Receipt{}, err
		}
	}
	return receipt, nil
}

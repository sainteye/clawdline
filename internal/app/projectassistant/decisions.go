package projectassistant

import (
	"context"
	"strings"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type decisionPool interface {
	acquire(pa.BotKey) (*runtimeActor, error)
	release(*runtimeActor)
	authorized(context.Context, pa.BotKey, pa.ProjectScope) error
}

type decisionWaker interface {
	wakeBot(pa.BotKey)
}

// DecisionService owns Bot-to-person decision offers, question listing,
// withdrawal, expiry, memory proposals, and forwarding answers back to peers.
type DecisionService struct {
	o      *RuntimeOptions
	pool   decisionPool
	collab decisionWaker
}

func (ds *DecisionService) decisions() (DecisionRepository, error) {
	p, ok := ds.o.Repository.(DecisionRepository)
	if !ok {
		return nil, runtimeFailure(pa.Unsupported, "decisions")
	}
	return p, nil
}

// AskPerson records a question for the person from the Bot's active turn.
// In a peer request the question lands in the visible recipient's main chat.
func (ds *DecisionService) AskPerson(ctx context.Context, fence pa.Fence, turnID string, q pa.AskPersonRequest) (pa.PermissionOffer, error) {
	p, err := ds.decisions()
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	if err = pa.CheckAskPerson(q); err != nil {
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
		return pa.PermissionOffer{}, runtimeFailure(pa.StaleGeneration, "decision_turn")
	}
	bot, err := ds.o.Repository.Bot(ctx, fence.Key)
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	if err = ds.pool.authorized(ctx, bot.Key, bot.Project); err != nil {
		return pa.PermissionOffer{}, err
	}
	return p.OfferDecision(ctx, fence, turnID, q, ds.o.Clock())
}

func (ds *DecisionService) questions() (QuestionRepository, error) {
	p, ok := ds.o.Repository.(QuestionRepository)
	if !ok {
		return nil, runtimeFailure(pa.Unsupported, "questions")
	}
	return p, nil
}

// ListQuestions returns the open questions in the Bot's visible chat, from
// its active turn.
func (ds *DecisionService) ListQuestions(ctx context.Context, fence pa.Fence, turnID string) ([]pa.PendingQuestion, error) {
	p, err := ds.questions()
	if err != nil {
		return nil, err
	}
	return p.PendingQuestions(ctx, fence, turnID)
}

// WithdrawQuestion closes one of the Bot's own open questions from its
// active turn. A requesting Bot that waited on it is woken with the reason.
func (ds *DecisionService) WithdrawQuestion(ctx context.Context, fence pa.Fence, turnID string, q pa.WithdrawQuestionRequest) (pa.PermissionOffer, error) {
	p, err := ds.questions()
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	if err = pa.CheckWithdrawQuestion(q); err != nil {
		return pa.PermissionOffer{}, err
	}
	a, err := ds.pool.acquire(fence.Key)
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	defer ds.pool.release(a)
	a.mu.Lock()
	if a.stopped.Load() || a.turnID != turnID {
		a.mu.Unlock()
		return pa.PermissionOffer{}, runtimeFailure(pa.StaleGeneration, "decision_turn")
	}
	offer, x, err := p.WithdrawQuestion(ctx, fence, turnID, q, ds.o.Clock())
	a.mu.Unlock()
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	if x.Delivery == "queued" || x.Delivery == "waiting" {
		ds.collab.wakeBot(x.Source.Key)
	}
	return offer, nil
}

// ExpireWaitingDecisions closes questions for the person that expired while
// a requesting Bot waited on them, and wakes each requester with that reply.
func (ds *DecisionService) ExpireWaitingDecisions(ctx context.Context, machine string, at time.Time) error {
	p, ok := ds.o.Repository.(DecisionExpiry)
	if !ok {
		return nil
	}
	expired, err := p.ExpireWaitingDecisions(ctx, machine, at)
	for _, x := range expired {
		if x.Delivery == "queued" || x.Delivery == "waiting" {
			ds.collab.wakeBot(x.Source.Key)
		}
	}
	return err
}

// ProposeMemory turns a short fact a Bot wants to remember while answering
// another Bot into a proposal in its Memory panel. Text from a peer
// never reaches memory on the Bot's own say: only the person's press on the
// card writes it.
func (ds *DecisionService) ProposeMemory(ctx context.Context, fence pa.Fence, turnID, text string) (pa.PermissionOffer, error) {
	text = strings.TrimSpace(text)
	if err := pa.CheckMemoryProposal(text); err != nil {
		return pa.PermissionOffer{}, err
	}
	return ds.AskPerson(ctx, fence, turnID, pa.AskPersonRequest{Question: pa.MemoryProposalQuestion, SuggestedReplies: []string{"Save", "Don't save"}, Memory: text})
}

// forwardDecision sends the result of the person's answer turn back to the
// Bot that was waiting for it.
func (ds *DecisionService) forwardDecision(ctx context.Context, key pa.BotKey, t pa.Turn, text string) error {
	p, err := ds.decisions()
	if err != nil {
		return err
	}
	x, err := p.ForwardDecision(ctx, key, t, text, ds.o.Clock())
	if err != nil {
		return err
	}
	if x.Delivery == "queued" || x.Delivery == "waiting" {
		ds.collab.wakeBot(x.Source.Key)
	}
	return nil
}

// answerDecision commits the person's press as their own message in the chat
// that asked. The offer resolves in the same commit, so it is answered once.
// A press whose reply was lost replays its receipt before any state check,
// so the same answer never turns into "already answered". Every refusal
// before Submit has written nothing and stays a typed, retryable one.
func answerDecision(ctx context.Context, s *Service, c pa.Command, answer pa.PermissionAnswer, offer pa.PermissionOffer, a Authority) (pa.Receipt, error) {
	if offer.Kind == pa.DecisionOfferKind && offer.Decision != nil && offer.Decision.Memory != "" {
		return answerMemoryProposal(ctx, s, c, answer, offer, a)
	}
	text, err := pa.DecisionAnswerText(offer, answer)
	if err != nil {
		return pa.Receipt{}, err
	}
	// One key per offer, hashed over the answer and not the chat's
	// current fence, which a restart or fallback may have moved: the same
	// answer replays its receipt, and a different one finds the offer
	// already answered.
	cmd := c
	cmd.Operation, cmd.IdempotencyKey, cmd.ClientAttemptID = pa.SendOperation, "decision-"+offer.ID, ""
	cmd, err = canonicalCommand(cmd, pa.SendOperation, a.PrincipalID, decisionAnswerPayload{OfferID: offer.ID, OptionID: answer.OptionID, Text: text})
	if err != nil {
		return pa.Receipt{}, err
	}
	prior, err := s.replay(ctx, cmd)
	if pa.Code(err) == pa.IdempotencyConflict {
		return pa.Receipt{}, serviceFailure(pa.StaleVersion, "decision_answered")
	}
	if err != nil {
		// An unreadable receipt may belong to a reply that already committed,
		// so keep the outcome uncertain instead of claiming NotSent.
		return pa.Receipt{}, err
	}
	if prior != nil {
		return *prior, nil
	}
	bot, err := s.opts.Repository.Bot(ctx, c.Key)
	if err != nil {
		return pa.Receipt{}, pa.NotSent(err, "decision_bot")
	}
	conv, err := s.opts.Repository.Conversation(ctx, c.Key, bot.ConversationID)
	if err != nil {
		return pa.Receipt{}, pa.NotSent(err, "decision_conversation")
	}
	if err = pa.CheckDecision(offer, answer, bot, s.opts.Clock()); err != nil {
		return pa.Receipt{}, err
	}
	resolved := offer
	resolved.State, resolved.SelectedOptionID, resolved.AnsweredAt = pa.PermissionResolved, answer.OptionID, s.opts.Clock()
	d := *offer.Decision
	d.AnswerText = text
	resolved.Decision = &d
	message := pa.SendMessage{Fence: currentFence(bot, conv), Text: pa.DecisionPrompt(offer, text)}
	if err = pa.ValidateInputSend(message.Text, nil, nil); err != nil {
		return pa.Receipt{}, err
	}
	authorityCheck := func(ctx context.Context) error {
		_, e := authorizeEffect(ctx, s, c.Key, true, a)
		return e
	}
	return s.opts.Runtime.Submit(ctx, Submission{Command: cmd, Message: message, CallerReaderID: a.ReaderID, Decision: &resolved, InputOwner: InputOwner{Authority: readViewBinding(a)}, AuthorityCheck: authorityCheck, Feature: a.Feature, Source: a.Source})
}

// decisionAnswerPayload is what a decision answer's idempotency hash covers.
type decisionAnswerPayload struct {
	OfferID  string `json:"offer_id"`
	OptionID string `json:"option_id,omitempty"`
	Text     string `json:"text"`
}

// answerMemoryProposal writes the Bot's proposed fact when the
// person presses Save, then resolves the card. Don't save only
// resolves it. A memory card sends no message, so it never reaches Submit.
// As for any decision, a repeated press replays its receipt before any state
// check; the entry is written before the card resolves, and a retried press
// finds the entry already there, so a failed resolve never loses it.
func answerMemoryProposal(ctx context.Context, s *Service, c pa.Command, answer pa.PermissionAnswer, offer pa.PermissionOffer, a Authority) (pa.Receipt, error) {
	if answer.Text != "" || answer.OptionID != pa.MemorySaveOptionID && answer.OptionID != pa.MemorySkipOptionID {
		return pa.Receipt{}, serviceFailure(pa.Invalid, "memory_answer")
	}
	cmd := c
	cmd.Operation, cmd.IdempotencyKey, cmd.ClientAttemptID = pa.AnswerOperation, "memory-card-"+offer.ID, ""
	cmd, err := canonicalCommand(cmd, pa.AnswerOperation, a.PrincipalID, answer)
	if err != nil {
		return pa.Receipt{}, err
	}
	prior, err := s.replay(ctx, cmd)
	if pa.Code(err) == pa.IdempotencyConflict {
		return pa.Receipt{}, serviceFailure(pa.StaleVersion, "decision_answered")
	}
	if err != nil {
		return pa.Receipt{}, err
	}
	if prior != nil {
		return *prior, nil
	}
	bot, err := s.opts.Repository.Bot(ctx, c.Key)
	if err != nil {
		return pa.Receipt{}, err
	}
	if err = pa.CheckDecision(offer, answer, bot, s.opts.Clock()); err != nil {
		return pa.Receipt{}, err
	}
	if answer.OptionID == pa.MemorySaveOptionID {
		if err = saveProposedMemory(ctx, s, c, offer, bot, a); err != nil {
			return pa.Receipt{}, err
		}
		// Saving advanced the Bot's version; resolve against the current one.
		if bot, err = s.opts.Repository.Bot(ctx, c.Key); err != nil {
			return pa.Receipt{}, err
		}
	}
	if _, err = authorizeEffect(ctx, s, c.Key, true, a); err != nil {
		return pa.Receipt{}, err
	}
	now := s.opts.Clock()
	resolved := offer
	resolved.State, resolved.SelectedOptionID, resolved.AnsweredAt = pa.PermissionResolved, answer.OptionID, now
	next := bot
	next.Version++
	next.UpdatedAt = now
	copy := resolved
	m := Mutation{Command: cmd, ExpectedVersion: bot.Version, Bot: &next, Permissions: []pa.PermissionOffer{resolved},
		Receipt: pa.Receipt{ID: s.opts.ID(), Command: cmd, State: pa.EffectDelivered, ResourceID: offer.ID},
		Events:  []pa.Event{{Version: pa.ContractVersion, ID: s.opts.ID(), At: now, Fence: offer.Fence, Kind: pa.PermissionAnswered, Permission: &copy}}}
	return s.opts.Repository.Commit(ctx, m)
}

func saveProposedMemory(ctx context.Context, s *Service, c pa.Command, offer pa.PermissionOffer, bot pa.Bot, a Authority) error {
	id := pa.MemoryProposalEntryID(offer.ID)
	x, err := s.opts.Repository.Export(ctx, bot.Key)
	if err != nil {
		return err
	}
	for _, e := range x.MemoryEntries {
		if e.ID == id && !e.Forgotten {
			return nil
		}
	}
	current, err := s.opts.Memory.Current(ctx, bot.Key)
	if err != nil {
		return err
	}
	entry := pa.MemoryEntry{ID: id, Key: bot.Key, Project: bot.Project, Text: offer.Decision.Memory, Revision: current.Revision,
		Sources: []pa.MemorySource{{ID: "manual:" + id, Key: bot.Key, Project: bot.Project, Kind: pa.ApprovedBotMemorySource, Revision: current.Revision}}}
	cmd := c
	cmd.Operation, cmd.IdempotencyKey, cmd.ClientAttemptID = pa.MemorySaveOperation, "memory-card-save-"+offer.ID, ""
	cmd, err = canonicalCommand(cmd, pa.MemorySaveOperation, a.PrincipalID, struct {
		Entry            pa.MemoryEntry
		ExpectedRevision int64
	}{entry, current.Revision})
	if err != nil {
		return err
	}
	if _, err = authorizeEffect(ctx, s, c.Key, true, a); err != nil {
		return err
	}
	_, err = s.opts.Memory.Save(ctx, MemoryWrite{Command: cmd, Entry: entry, ExpectedRevision: current.Revision})
	return err
}

package brokerstate

import (
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type AssistantReview = model.AssistantReview

const (
	AssistantReviewClosed       = botsvc.ReviewClosed
	AssistantReviewCancelled    = botsvc.ReviewCancelled
	AssistantReviewTimeout      = botsvc.ReviewTimeout
	AssistantReviewSessionEnded = botsvc.ReviewSessionEnded
)

func (r Record) BotReview() botsvc.ReviewState {
	return botsvc.ReviewState{State: r.State, Review: r.AssistantReview, Report: r.Result, Executor: BotChildExecutor(r)}
}

func (r Record) AwaitingDispatcher() bool { return r.BotReview().AwaitingDispatcher() }

func (r Record) AssistantReviewDeadline() time.Time { return r.BotReview().Deadline() }

func (r Record) AssistantReviewExpired(now time.Time) bool { return r.BotReview().Expired(now) }

func (r Record) ExpectedReportRound() int { return r.BotReview().ExpectedRound() }

func SameAssistantWorkSession(r Record, s session.Session) bool {
	return BotChildExecutor(r).Matches(s)
}

func BotCancelBy(key pa.BotKey) string {
	return "bot:" + key.BotID
}

var ErrAssistantReviewChanged = botsvc.ErrReviewChanged

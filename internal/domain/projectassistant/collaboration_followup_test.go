package projectassistant

import (
	"strconv"
	"strings"
	"testing"
)

func followUpParticipant(id, conv, project string) ExchangeParticipant {
	return ExchangeParticipant{
		Endpoint: ExchangeEndpoint{Key: BotKey{MachineID: "m", BotID: id}, ConversationID: conv},
		Project:  ProjectScope{MachineID: "m", ProjectID: project, CanonicalID: "canon-" + project, Kind: RepositoryProject},
	}
}

func followUpRound(id, replyTo string, size int) Exchange {
	a, b := followUpParticipant("a", "conv-a", "proj-a"), followUpParticipant("b", "conv-b", "proj-b")
	return Exchange{
		ID: id, ReplyTo: replyTo,
		Project: a.Project, TargetProject: b.Project,
		Source: a.Endpoint, Target: b.Endpoint,
		Outcome: ExchangeCompleted, Request: strings.Repeat("q", size), Reply: strings.Repeat("r", size),
	}
}

func TestReplyToAllowsEitherParticipantOfAFinishedRoundOfThePair(t *testing.T) {
	a := followUpParticipant("a", "conv-a", "proj-a")
	b := followUpParticipant("b", "conv-b", "proj-b")
	c := followUpParticipant("c", "conv-c", "proj-c")
	aNewConv := followUpParticipant("a", "conv-a-recreated", "proj-a")
	aNewProj := followUpParticipant("a", "conv-a", "proj-other")
	bNewConv := followUpParticipant("b", "conv-b-recreated", "proj-b")
	x := followUpRound("x", "", 1)
	if err := CheckReplyTo(x, a, b); err != nil {
		t.Fatalf("a finished round of the pair was refused for requester: %v", err)
	}
	if err := CheckReplyTo(x, b, a); err != nil {
		t.Fatalf("a finished round of the pair was refused for recipient: %v", err)
	}
	for _, tc := range []struct {
		name           string
		x              Exchange
		source, target ExchangeParticipant
		field          string
	}{
		{"other target from requester", x, a, c, "reply_to_exchange_pair"},
		{"other target from recipient", x, b, c, "reply_to_exchange_pair"},
		{"bystander", x, c, b, "reply_to_exchange_pair"},
		{"recreated requester conversation", x, aNewConv, b, "reply_to_exchange_pair"},
		{"recreated requester target conversation", x, b, aNewConv, "reply_to_exchange_pair"},
		{"recreated requester project", x, aNewProj, b, "reply_to_exchange_pair"},
		{"recreated recipient conversation", x, a, bNewConv, "reply_to_exchange_pair"},
		{"queued requester", withOutcome(x, ExchangeQueued), a, b, "reply_to_exchange_open"},
		{"queued recipient", withOutcome(x, ExchangeQueued), b, a, "reply_to_exchange_open"},
		{"running requester", withOutcome(x, ExchangeSent), a, b, "reply_to_exchange_open"},
		{"waiting for the person requester", withOutcome(x, ExchangeNeedsPerson), a, b, "reply_to_exchange_waiting_person"},
		{"waiting for the person recipient", withOutcome(x, ExchangeNeedsPerson), b, a, "reply_to_exchange_waiting_person"},
	} {
		err := CheckReplyTo(tc.x, tc.source, tc.target)
		if Code(err) != ScopeDenied || err.(*Failure).Field != tc.field {
			t.Errorf("%s: want %s %s, got %v", tc.name, ScopeDenied, tc.field, err)
		}
	}
	for _, o := range []ExchangeOutcome{ExchangeFailed, ExchangeCancelled, ExchangeUnknown} {
		if err := CheckReplyTo(withOutcome(x, o), a, b); err != nil {
			t.Errorf("a %s round must be quotable by requester: %v", o, err)
		}
		if err := CheckReplyTo(withOutcome(x, o), b, a); err != nil {
			t.Errorf("a %s round must be quotable by recipient: %v", o, err)
		}
	}
	// Supplementing an open exchange remains restricted to the original requester.
	if err := CheckExchangeRequester(x, a, b); err != nil {
		t.Errorf("original requester supplement check failed: %v", err)
	}
	if err := CheckExchangeRequester(x, b, a); Code(err) != ScopeDenied || err.(*Failure).Field != "reply_to_exchange_requester" {
		t.Errorf("recipient supplement check: want reply_to_exchange_requester, got %v", err)
	}
	if err := CheckExchangeRequester(x, b, c); Code(err) != ScopeDenied || err.(*Failure).Field != "reply_to_exchange_pair" {
		t.Errorf("recipient wrong-target supplement check: want reply_to_exchange_pair, got %v", err)
	}
	if err := CheckExchangeRequester(x, aNewConv, b); Code(err) != ScopeDenied || err.(*Failure).Field != "reply_to_exchange_pair" {
		t.Errorf("recreated requester supplement check: want reply_to_exchange_pair, got %v", err)
	}
}

func withOutcome(x Exchange, o ExchangeOutcome) Exchange { x.Outcome = o; return x }

func TestQuotedRoundsStopAtTheirBounds(t *testing.T) {
	a, b := followUpParticipant("a", "conv-a", "proj-a"), followUpParticipant("b", "conv-b", "proj-b")
	var chain []Exchange
	for i := 0; i < MaxCollaborationQuoteRounds+2; i++ {
		chain = append(chain, followUpRound("x"+strconv.Itoa(i), "x"+strconv.Itoa(i+1), 10))
	}
	kept, omitted := QuoteRounds(chain, a, b)
	if len(kept) != MaxCollaborationQuoteRounds || !omitted || kept[0].ID != "x0" {
		t.Fatalf("round bound: kept %d omitted %v", len(kept), omitted)
	}
	// The largest possible single round always fits; a second one does not.
	big := []Exchange{followUpRound("big0", "big1", MaxCollaborationRequestBytes), followUpRound("big1", "", MaxCollaborationRequestBytes)}
	kept, omitted = QuoteRounds(big, a, b)
	if len(kept) != 1 || !omitted {
		t.Fatalf("byte bound: kept %d omitted %v", len(kept), omitted)
	}
	total := 0
	for _, x := range kept {
		total += len(x.Request) + len(x.Reply)
	}
	if total > MaxCollaborationQuoteBytes {
		t.Fatalf("quote of %d bytes exceeds its %d-byte budget", total, MaxCollaborationQuoteBytes)
	}
	// A round of another pair ends the chain even if it was linked.
	foreign := followUpRound("y", "", 1)
	foreign.Target.Key.BotID = "c"
	kept, omitted = QuoteRounds([]Exchange{followUpRound("x", "y", 1), foreign}, a, b)
	if len(kept) != 1 || !omitted {
		t.Fatalf("foreign round: kept %d omitted %v", len(kept), omitted)
	}
	// A round from a deleted/recreated conversation with the same Bot ID stops the chain.
	staleIdentity := followUpRound("old-conv", "", 1)
	staleIdentity.Source.ConversationID = "conv-a-deleted"
	kept, omitted = QuoteRounds([]Exchange{followUpRound("x", "old-conv", 1), staleIdentity}, a, b)
	if len(kept) != 1 || !omitted {
		t.Fatalf("stale conversation identity round: kept %d omitted %v", len(kept), omitted)
	}
	kept, omitted = QuoteRounds([]Exchange{followUpRound("x", "", 1)}, a, b)
	if len(kept) != 1 || omitted {
		t.Fatalf("complete chain: kept %d omitted %v", len(kept), omitted)
	}
	// Alternating rounds between the same pair stay in the quoted chain.
	rev := Exchange{
		ID: "x-rev", ReplyTo: "x-init",
		Project: b.Project, TargetProject: a.Project,
		Source: b.Endpoint, Target: a.Endpoint,
		Outcome: ExchangeCompleted, Request: "q", Reply: "r",
	}
	kept, omitted = QuoteRounds([]Exchange{rev, followUpRound("x-init", "", 1)}, a, b)
	if len(kept) != 2 || omitted {
		t.Fatalf("alternating same-pair chain: kept %d omitted %v", len(kept), omitted)
	}
}

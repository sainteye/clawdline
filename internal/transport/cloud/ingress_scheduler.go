package cloud

import (
	"context"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
)

// CloudReadConcurrencyLimit bounds execution, independently of waiting reads.
// A finite burst may wait without making the dispatcher or command lane wait.
const CloudReadConcurrencyLimit = 8

// CloudReadQueueLimit bounds reads waiting for those workers. Only a full
// waiting queue is refused as cloud_ingress_busy; eight occupied workers alone
// are ordinary load, not evidence that the next read cannot be answered.
const CloudReadQueueLimit = 64

// CloudLaneRefusalsLimit bounds pending busy replies independently of reads
// and commands. A blocked carrier or spool must not hold their dispatcher.
const CloudLaneRefusalsLimit = 16

// ingressScheduler sorts decrypted Cloud requests into their execution lanes
// (session snapshot, Bot chat follow, bounded concurrent reads, and serial
// commands) without blocking the dispatcher goroutine, and routes lane
// overflows onto a separate bounded busy-refusal worker.
type ingressScheduler struct {
	readLane          *readLaneLimiter
	queueDepth        int
	readQueueDepth    int
	refusalQueueDepth int
	requests          <-chan Inbound
	ingressRefusals   <-chan Inbound
	currentService    func() Service
	health            *connectionhealth.Tracker
	answer            func(ctx context.Context, service Service, request Inbound) bool
	refuseBusy        func(ctx context.Context, service Service, request Inbound, lane string, limit int) bool
	ingressUnanswered func(request Inbound, why string)
	logf              func(format string, args ...any)
}

func (s *ingressScheduler) log(format string, args ...any) {
	if s.logf != nil {
		s.logf(format, args...)
	}
}

// run sorts decrypted requests into independent execution lanes without ever
// blocking the dispatcher goroutine. Commands run serially on one worker so
// typing into a session never reorders; reads run concurrently on a fixed
// worker pool with a bounded FIFO so pickers and dialogs do not stall behind
// a slow command; Bot chat follow reads use their own bounded slot pool; and
// lane overflows enqueue a typed cloud_ingress_busy reply on an independent
// refusal worker so a stalled carrier or spool cannot block new commands.
// Every started worker is joined via answers.Wait before run returns.
func (s *ingressScheduler) run(ctx context.Context) error {
	var answers sync.WaitGroup
	defer answers.Wait()

	depth := s.queueDepth
	commands := make(chan pending, depth)
	readDepth := min(depth, CloudReadQueueLimit)
	if s.readQueueDepth > 0 {
		readDepth = min(readDepth, s.readQueueDepth)
	}
	reads := make(chan pending, readDepth)
	follows := make(chan struct{}, capacity.MaximumCloudBotFollowWaiters)
	refusalDepth := CloudLaneRefusalsLimit
	if s.refusalQueueDepth > 0 {
		refusalDepth = min(refusalDepth, s.refusalQueueDepth)
	}
	refusals := make(chan laneRefusal, refusalDepth)
	s.readLane.configure(reads, follows, refusals)

	answers.Add(1)
	go func() {
		defer answers.Done()
		s.readLane.runRefusals(ctx, refusals, func(ctx context.Context, next laneRefusal) bool {
			return s.refuseBusy(ctx, next.service, next.request, next.lane, next.limit)
		}, s.unansweredBusy)
	}()
	defer close(refusals)

	for i := 0; i < CloudReadConcurrencyLimit; i++ {
		answers.Add(1)
		go func() {
			defer answers.Done()
			s.runReads(ctx, reads)
		}()
	}
	defer close(reads)

	answers.Add(1)
	go func() {
		defer answers.Done()
		s.runCommands(ctx, commands)
	}()
	defer close(commands)

	requests := s.requests
	ingressRefusals := s.ingressRefusals
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case request, open := <-ingressRefusals:
			if !open {
				ingressRefusals = nil
				if requests == nil {
					return nil
				}
				continue
			}
			s.queueBusy(refusals, laneRefusal{service: s.currentService(), request: request, lane: "ingress", limit: depth, ingress: true})
		case request, open := <-requests:
			if !open {
				requests = nil
				if ingressRefusals == nil {
					return nil
				}
				continue
			}
			s.dispatchRequest(ctx, &answers, reads, commands, follows, refusals, readDepth, depth, request)
		}
	}
}

func (s *ingressScheduler) dispatchRequest(
	ctx context.Context,
	answers *sync.WaitGroup,
	reads chan<- pending,
	commands chan<- pending,
	follows chan struct{},
	refusals chan<- laneRefusal,
	readDepth int,
	commandDepth int,
	request Inbound,
) {
	// Snapshot the current service on this goroutine so a concurrent key
	// rotation rewiring Link.service cannot race a late answer.
	service := s.currentService()
	read, followsBot := cloudops.ClassifyRead(request.Plaintext)
	switch {
	case cloudops.AsksForSessions(request.Plaintext):
		h := s.lanePhase(request, connectionhealth.ClassStatus, connectionhealth.LocSessionsLane)
		answers.Add(1)
		go func() {
			defer answers.Done()
			s.answerTraced(ctx, service, request, h, connectionhealth.LocSessionsHandler)
		}()
	case followsBot:
		select {
		case follows <- struct{}{}:
			h := s.lanePhase(request, connectionhealth.ClassRead, connectionhealth.LocReadLane)
			answers.Go(func() {
				defer func() { <-follows }()
				s.answerTraced(ctx, service, request, h, connectionhealth.LocReadHandler)
			})
		default:
			s.queueBusy(refusals, laneRefusal{service: service, request: request, lane: "Bot chat follow", limit: cap(follows)})
		}
	case read:
		h := s.lanePhase(request, connectionhealth.ClassRead, connectionhealth.LocReadLane)
		select {
		case reads <- pending{service: service, request: request, health: h, queuedAt: time.Now()}:
			s.readLane.observePressure(request, s.logf)
		default:
			h.End(false)
			s.readLane.recordQueueRefused()
			s.readLane.observePressure(request, s.logf)
			s.queueBusy(refusals, laneRefusal{service: service, request: request, lane: "read queue", limit: readDepth})
		}
	default:
		// The phase begins before the send, so a command waiting behind a
		// stuck one shows lane_queued with its own age.
		h := s.lanePhase(request, connectionhealth.ClassControl, connectionhealth.LocCommandLane)
		select {
		case commands <- pending{service: service, request: request, health: h}:
		default:
			h.End(false)
			s.queueBusy(refusals, laneRefusal{service: service, request: request, lane: "command lane", limit: commandDepth})
		}
	}
}

func (s *ingressScheduler) queueBusy(queue chan<- laneRefusal, next laneRefusal) {
	select {
	case queue <- next:
	default:
		s.unansweredBusy(next, "the busy reply queue is full")
	}
}

func (s *ingressScheduler) unansweredBusy(next laneRefusal, why string) {
	s.readLane.recordRefusalDropped()
	if next.ingress {
		if s.ingressUnanswered != nil {
			s.ingressUnanswered(next.request, why)
		}
	} else {
		s.log("cloud: a full %s refused a request and its sender could not be told: %s", next.lane, why)
	}
}

// runReads uses a fixed pool: neither a burst nor an unresponsive route can
// grow the number of executing goroutines. Cancellation discards queued reads
// before routing them; a normal queue close drains the reads already accepted.
func (s *ingressScheduler) runReads(ctx context.Context, reads <-chan pending) {
	for next := range reads {
		if ctx.Err() != nil {
			next.health.End(false)
			continue
		}
		flight := s.readLane.takeSlot(next)
		s.readLane.observePressure(next.request, s.logf)
		func() {
			defer s.readLane.releaseSlot(flight, s.logf)
			service := next.service
			service.ReadHandled = func() {
				s.readLane.markHandled(flight, time.Now())
			}
			s.answerTraced(ctx, service, next.request, next.health, connectionhealth.LocReadHandler)
		}()
	}
}

// runCommands answers commands one at a time until the lane is closed. A
// command still waiting when the link stops is not started: its effect would
// land after the line that should carry its answer has gone.
func (s *ingressScheduler) runCommands(ctx context.Context, commands <-chan pending) {
	for next := range commands {
		if ctx.Err() != nil {
			next.health.End(false)
			continue
		}
		s.answerTraced(ctx, next.service, next.request, next.health, connectionhealth.LocCommandHandler)
	}
}

func (s *ingressScheduler) lanePhase(request Inbound, class connectionhealth.Class, location string) connectionhealth.Handle {
	t := s.health
	correlation := request.Correlation
	if !connectionhealth.ValidID(correlation) {
		correlation = t.NewCorrelation()
	}
	return t.Start(connectionhealth.DaemonSpec(connectionhealth.StageLaneQueued, class, location, correlation))
}

func (s *ingressScheduler) answerTraced(ctx context.Context, service Service, request Inbound, h connectionhealth.Handle, location string) {
	_ = h.Step(connectionhealth.StageHandlerStarted, location)
	ctx = connectionhealth.WithCorrelation(ctx, s.health, h.Correlation())
	ok := false
	defer func() { h.End(ok) }()
	ok = s.answer(ctx, service, request)
	_ = h.Progress(connectionhealth.StageHandlerCompleted)
}

func newLinkIngressScheduler(l *Link) *ingressScheduler {
	return newLinkIngressSchedulerFor(l, l.currentGeneration())
}

func newLinkIngressSchedulerFor(l *Link, gen linkGeneration) *ingressScheduler {
	s := &ingressScheduler{
		readLane:          &l.readLane,
		queueDepth:        int(capacity.Default(capacity.CloudRelayQueue)),
		readQueueDepth:    l.opts.ReadQueueDepth,
		refusalQueueDepth: l.opts.RefusalQueueDepth,
		currentService:    func() Service { return gen.service },
		health:            l.opts.Health,
		logf:              l.logf,
		answer: func(ctx context.Context, service Service, request Inbound) bool {
			if gen.authorityMu != nil && !cloudops.IsRead(request.Plaintext) && !cloudops.AsksForSessions(request.Plaintext) {
				gen.authorityMu.Lock()
				defer gen.authorityMu.Unlock()
			}
			answer := service.Answer(ctx, request)
			l.mu.Lock()
			l.lifecycle.answered++
			if !answer.OK() {
				l.lifecycle.refused++
			}
			l.mu.Unlock()
			return answer.OK()
		},
		refuseBusy: func(ctx context.Context, service Service, request Inbound, lane string, limit int) bool {
			why := service.Busy(ctx, request, limit)
			l.mu.Lock()
			l.lifecycle.answered++
			l.lifecycle.refused++
			l.mu.Unlock()
			if why != "" {
				l.logf("cloud: a request from %s seq=%d was refused at a full %s (%d) and its sender could not be told: %s",
					request.Sender, request.Sequence, lane, limit, why)
				return false
			}
			l.logf("cloud: the %s is full (%d); refused a request from %s seq=%d, and its sender is told to retry",
				lane, limit, request.Sender, request.Sequence)
			return true
		},
	}
	if gen.relay != nil {
		s.queueDepth = gen.relay.QueueDepth()
		s.requests = gen.relay.Requests()
		s.ingressRefusals = gen.relay.Refused()
		s.ingressUnanswered = gen.relay.Unanswered
	}
	return s
}

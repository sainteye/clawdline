// Package cloud is the inbound transport seam between the Cloud relay and
// internal/app/cloudops, plus the in-process local HTTP router.
package cloud

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/botreadtrace"
	"github.com/sainteye/clawdline/internal/domain/cloud"
)

// Inbound is one signature-verified, decrypted Cloud request from the transport.
type Inbound struct {
	ReceivedAt   time.Time
	FrameStarted time.Time
	Channel      string
	Class        string
	Sender       string
	Sequence     uint64
	Plaintext    []byte
	VerifiedKey  ed25519.PublicKey
	Direct       bool   // arrived over the sender's direct carrier; answer routes back the same way
	Correlation  string // opaque connection-health correlation id, or "" when off
}

// Outbound is one answer ready to seal onto a wire channel.
type Outbound struct {
	Channel string
	Class   string
	Payload []byte
	Key     cloud.ContentKey // per-connection terminal key; empty uses account content key
	KeyID   string
	Reply   Reply
	// Refusal marks a small typed busy/overflow answer admitted under
	// Spool.ReserveRefusal past channel caps so waiters are told instead of timing out.
	Refusal  bool
	Headroom bool // holds large answers to the channel's small-answer reserve
	// Direct routes onto Reply.Sender's carrier without relay fallback: a direct
	// page is not subscribed to the relay channel, so spooling would reach nobody.
	Direct bool
}

// Reply carries metadata about the answered request for logs and correlation.
type Reply struct {
	Sender   string
	Sequence uint64
	Name     string
	Status   int
	Code     string
}

// Transport supplies inbound decrypted requests and publishes outbound answers.
type Transport interface {
	Requests() <-chan Inbound
	Publish(ctx context.Context, out Outbound) error
}

// Service pumps one Transport through one cloudops.Bridge.
type Service struct {
	MachineID   string
	Bridge      cloudops.Bridge
	Transport   Transport
	Log         func(format string, args ...any)
	Now         func() time.Time
	Acted       func()
	ReadHandled func()
	OnRefusal   func(status int, code, operation, layer, field string)
}

const slowReadAnswer = 5 * time.Second

// AnswerChannel returns the transcript/reply channel `t/<machine>/<session>`.
func AnswerChannel(machine, session string) string {
	return "t/" + cloudops.ChannelSegment(machine) + "/" + cloudops.ChannelSegment(session)
}

// Congested is a transport that identifies per-channel capacity errors and reports the channel limit.
type Congested interface {
	ChannelFull(err error) bool
	ChannelByteLimit() int
}

// Refuser is a transport whose ingress queue turns away overflow requests for Service to refuse.
type Refuser interface {
	Refused() <-chan Inbound
	QueueDepth() int
	Unanswered(in Inbound, why string)
}

// Run answers requests until the transport closes or ctx is cancelled.
func (s Service) Run(ctx context.Context) error {
	if r, ok := s.Transport.(Refuser); ok {
		go s.refuse(ctx, r)
	}
	requests := s.Transport.Requests()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case request, open := <-requests:
			if !open {
				return nil
			}
			s.Answer(ctx, request)
		}
	}
}

// Answer handles one request and publishes what it decided.
//
// A request whose answer has no channel is not a failure and not a silence: it
// is the case where the body named no waiter this machine may safely settle,
// and the refusal is recorded here instead of being published somewhere a
// different reader would receive it.
func (s Service) Answer(ctx context.Context, request Inbound) (answer cloudops.Answer) {
	observation := botreadtrace.FromCommand(request.Plaintext)
	publication := "unpublished"
	if observation != nil {
		observation.Between("source_open", request.FrameStarted, request.ReceivedAt)
		observation.Between("source_queue", request.ReceivedAt, time.Now())
		ctx = botreadtrace.With(ctx, observation)
		defer func() { s.logBotRead(observation, request, answer, publication) }()
	}
	if !request.Direct && request.Channel != "" {
		ctx = withCloudRelay(ctx)
	}
	started := s.now()
	command := replyCommand(request)
	handled := botreadtrace.Measure(ctx, "bridge")
	answer = s.Bridge.Handle(ctx, command)
	handled()
	if s.ReadHandled != nil {
		s.ReadHandled()
	}
	s.recordRefusal(answer)
	if !answer.Published() {
		s.logf("cloud: %s answered nobody: session=%s status=%d code=%s sender=%s seq=%d",
			answer.Name, subjectOrUnknown(answer.Subject), answer.Status, answer.Code,
			request.Sender, request.Sequence)
		return answer
	}
	channel := AnswerChannel(s.MachineID, answer.Session)
	// The one channel rule this side has to keep: a build may read more
	// channels than it may write, and publishing on one it has not been
	// cleared for is how a reader nobody deployed starts receiving envelopes.
	if err := cloud.ProducibleChannel(channel); err != nil {
		s.logf("cloud: %s could not be published: %v", answer.Name, err)
		return answer
	}
	out := Outbound{Channel: channel, Class: string(cloud.ClassStream), Payload: answer.Payload,
		Headroom: answer.Session == cloudops.MachineReplySession, Direct: request.Direct,
		Reply: Reply{Sender: request.Sender, Sequence: request.Sequence, Name: answer.Name,
			Status: answer.Status, Code: answer.Code}}
	published := botreadtrace.Measure(ctx, "response_publish")
	err := s.Transport.Publish(ctx, out)
	published()
	if err != nil {
		publication = "publish_failed"
		// The answer's own channel is the only way back to the asker, so a
		// publication that cannot leave is never retried into a second
		// effect. But a full channel is not a reason to say nothing: the
		// answer is what will not fit, and the sentence saying so will, under
		// the reserve. Measured on 2026-09-21: a transcript channel refused
		// 34 answers over one evening, each of them one log line on this
		// machine and sixty seconds of "loading" on somebody's phone.
		if errors.Is(err, cloud.ErrSendWindowTooSmall) {
			s.tellAnswerRefused(ctx, request, answer, s.Bridge.UnsendableReply(command), err)
			return answer
		}
		if c, ok := s.Transport.(Congested); ok && c.ChannelFull(err) {
			s.tellAnswerRefused(ctx, request, answer, s.Bridge.Undeliverable(command, c.ChannelByteLimit()), err)
			return answer
		}
		s.logf("cloud: %s (operation=%s) was not delivered: %v", answer.Name,
			operationOrUnknown(answer.Operation), err)
		return answer
	}
	// Successful delivery used to leave no trace at all for a Cloud command.
	// In particular, a phone could close a terminal and the daemon log showed
	// only the reply ack and later inventory counts — nothing tied the effect
	// to the request. Log only authenticated envelope metadata and the typed
	// outcome; never the command body, message text, or credentials.
	publication = "publish_accepted"
	if answer.Mutating {
		if s.Acted != nil && answer.OK() && answer.Subject != "" &&
			(answer.Subject != cloudops.MachineReplySession || answer.Operation == "start" || answer.Operation == "resume") {
			s.Acted()
		}
		s.logf("cloud: command answered: operation=%s session=%s status=%d code=%s%s sender=%s seq=%d",
			operationOrUnknown(answer.Operation), subjectOrUnknown(answer.Subject), answer.Status,
			codeOrOK(answer.Code), fieldSuffix(answer.Field), request.Sender, request.Sequence)
		return answer
	}
	// A read is frequent — transcripts, status, the Session to-dos a page
	// refreshes — so one that answered 2xx quickly stays silent. One that was
	// refused or was slow is the line a person reading their phone's
	// "loading" needs to find on this machine.
	if elapsed := s.now().Sub(started); !answer.OK() || elapsed > slowReadAnswer {
		s.logf("cloud: read answered: operation=%s session=%s status=%d code=%s%s ms=%d sender=%s seq=%d",
			operationOrUnknown(answer.Operation), subjectOrUnknown(answer.Subject), answer.Status, codeOrOK(answer.Code), fieldSuffix(answer.Field),
			elapsed.Milliseconds(), request.Sender, request.Sequence)
	}
	return answer
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func operationOrUnknown(operation string) string {
	if operation == "" {
		return "unknown"
	}
	return operation
}

// fieldSuffix names the request field a typed refusal blamed, such as
// `field=body`; the field is a fixed name from this daemon's code, never input.
func fieldSuffix(field string) string {
	if field == "" {
		return ""
	}
	return " field=" + field
}

func codeOrOK(code string) string {
	if code == "" {
		return "ok"
	}
	return code
}

func (s Service) logBotRead(record *botreadtrace.Record, request Inbound, answer cloudops.Answer, publication string) {
	row, err := json.Marshal(struct {
		*botreadtrace.Record
		Sequence    uint64 `json:"sequence"`
		Operation   string `json:"connection_operation,omitempty"`
		Status      int    `json:"status"`
		Code        string `json:"code"`
		Publication string `json:"publication"`
	}{record, request.Sequence, request.Correlation, answer.Status, codeOrOK(answer.Code), publication})
	if err == nil {
		s.logf("cloud: bot_view %s", row)
	}
}

// The typed refusal follows the original request's identity and operation.
func replyCommand(request Inbound) cloudops.Command {
	return cloudops.Command{
		Channel:     request.Channel,
		Class:       cloudops.Class(request.Class),
		Sender:      request.Sender,
		VerifiedKey: request.VerifiedKey,
		Sequence:    request.Sequence,
		Plaintext:   request.Plaintext,
	}
}

// tellAnswerRefused publishes the small refusal on the original reply channel.
func (s Service) tellAnswerRefused(ctx context.Context, request Inbound, answer, refusal cloudops.Answer, cause error) {
	if !refusal.Published() {
		s.logf("cloud: %s (operation=%s) did not fit its channel and its sender could not be told: the request names no waiter (%s): %v",
			answer.Name, operationOrUnknown(answer.Operation), refusal.Code, cause)
		return
	}
	channel := AnswerChannel(s.MachineID, refusal.Session)
	if err := cloud.ProducibleChannel(channel); err != nil {
		s.logf("cloud: %s (operation=%s) did not fit its channel and its sender could not be told: %v", answer.Name, operationOrUnknown(answer.Operation), err)
		return
	}
	out := Outbound{Channel: channel, Class: string(cloud.ClassStream), Payload: refusal.Payload,
		Refusal: true,
		Reply: Reply{Sender: request.Sender, Sequence: request.Sequence, Name: refusal.Name,
			Status: refusal.Status, Code: refusal.Code}}
	if err := s.Transport.Publish(ctx, out); err != nil {
		// Since 2026-09-25 this is a channel with as many refusals owed as
		// `cloud.spool_refusals` allows, or a spool at its global caps — not
		// a second waiter on a channel that is already telling a first.
		s.logf("cloud: %s (operation=%s) did not fit its channel and the refusal did not either: %v (channel: %v) sender=%s seq=%d",
			answer.Name, operationOrUnknown(answer.Operation), err, cause, request.Sender, request.Sequence)
		return
	}
	s.logf("cloud: %s (operation=%s) did not fit its channel and its sender was told %s (%d): %v",
		answer.Name, operationOrUnknown(answer.Operation), refusal.Code, refusal.Status, cause)
}

// refuse tells every request the transport turned away that it was.
func (s Service) refuse(ctx context.Context, r Refuser) {
	refused := r.Refused()
	for {
		select {
		case <-ctx.Done():
			return
		case request, open := <-refused:
			if !open {
				return
			}
			if why := s.Busy(ctx, request, r.QueueDepth()); why != "" {
				r.Unanswered(request, why)
			}
		}
	}
}

// Busy answers one request the queue turned away with `cloud_ingress_busy`,
// on the channel its sender waits on. It returns why the sender could not be
// told, or "" when the answer was handed to the transport.
func (s Service) Busy(ctx context.Context, request Inbound, limit int) (why string) {
	observation := botreadtrace.FromCommand(request.Plaintext)
	if observation != nil {
		observation.Between("source_open", request.FrameStarted, request.ReceivedAt)
		observation.Between("source_queue", request.ReceivedAt, time.Now())
		ctx = botreadtrace.With(ctx, observation)
	}
	answer := s.Bridge.Busy(replyCommand(request), limit)
	if observation != nil {
		defer func() {
			publication := "busy_reply_accepted"
			if why != "" {
				publication = "busy_reply_failed"
			}
			s.logBotRead(observation, request, answer, publication)
		}()
	}
	s.recordRefusal(answer)
	if !answer.Published() {
		return "the request names no waiter a refusal may be published to (" + answer.Code + ")"
	}
	channel := AnswerChannel(s.MachineID, answer.Session)
	if err := cloud.ProducibleChannel(channel); err != nil {
		return err.Error()
	}
	out := Outbound{Channel: channel, Class: string(cloud.ClassStream), Payload: answer.Payload,
		Direct: request.Direct, Refusal: true,
		Reply: Reply{Sender: request.Sender, Sequence: request.Sequence, Name: answer.Name,
			Status: answer.Status, Code: answer.Code}}
	if err := s.Transport.Publish(ctx, out); err != nil {
		return "the refusal could not be sent: " + err.Error()
	}
	return ""
}

func (s Service) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (s Service) recordRefusal(answer cloudops.Answer) {
	if (!answer.OK() || answer.Code != "") && s.OnRefusal != nil && !answer.LocalRefused {
		s.OnRefusal(answer.Status, answer.Code, answer.Operation, answer.Layer, answer.Field)
	}
}

func subjectOrUnknown(subject string) string {
	if subject == "" {
		return "unknown"
	}
	return subject
}

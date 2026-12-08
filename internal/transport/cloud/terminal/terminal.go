package terminal

// Signed Cloud terminal requests enter here, never through the HTTP Router.
// The transport has already verified the envelope signature and replay window;
// the sender in cloudport.TerminalInbound is the only principal this file accepts.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/terminals"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

const (
	CloudTerminalConnectionsLimit       = 64
	CloudTerminalViewerConnectionsLimit = 16
	CloudTerminalRequestBytesLimit      = 6<<20 + 4<<10
	// CloudTerminalReceiptsLimit receipts are kept per connection, each for
	// CloudTerminalReceiptSecondsLimit, so that a request id sent again gets
	// the same answer. When full, the oldest receipt is evicted early and
	// logged as stage receipt_evicted rather than refusing new typing.
	CloudTerminalReceiptsLimit                = 512
	CloudTerminalReceiptSecondsLimit          = 15
	CloudTerminalKeySecondsLimit              = 600
	CloudTerminalIngressLimit                 = 16
	CloudTerminalListIngressLimit             = 16
	CloudTerminalRefusalsLimit                = 16
	CloudTerminalRevocationRetireSecondsLimit = 3
	CloudTerminalFrameHeartbeatSecondsLimit   = 3
	CloudTerminalUnconfirmedSecondsLimit      = 15
	CloudTerminalHistoryReceiptBytesLimit     = 8 << 10
	CloudTerminalHistoryLineBytesLimit        = 4 << 10
	CloudTerminalHistoryCaptureBytesLimit     = 4 << 20
	CloudTerminalObservationRowsLimit         = 128
	CloudTerminalStageRoutineEvery            = 64
	CloudTerminalStageNotableEvery            = 16
	CloudTerminalReceiptBusyRetriesLimit      = 3
	CloudTerminalReceiptBusyRetrySecondsLimit = 2
	CloudTerminalSweepSecondsLimit            = 1
)

var terminalUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type terminalRequest struct {
	V          int             `json:"v"`
	Type       string          `json:"type"`
	RequestID  string          `json:"request_id"`
	Connection string          `json:"connection"`
	Operation  string          `json:"operation"`
	TerminalID string          `json:"terminal_id,omitempty"`
	ProjectID  string          `json:"project_id,omitempty"`
	Client     string          `json:"client,omitempty"`
	Epoch      uint64          `json:"epoch,omitempty"`
	Seq        uint64          `json:"seq,omitempty"`
	KeyID      string          `json:"key_id,omitempty"`
	Key        string          `json:"key,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
}

type terminalReceipt struct {
	V          int    `json:"v"`
	Type       string `json:"type"`
	RequestID  string `json:"request_id"`
	Connection string `json:"connection"`
	Operation  string `json:"operation"`
	TerminalID string `json:"terminal_id,omitempty"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
	Result     any    `json:"result,omitempty"`
	// reason is the stage row's word for which check refused it; it is
	// never sent (see stageReason).
	reason string
}

type framePipeline struct {
	seq                 uint64
	publishedSeq        uint64
	pendingSeq          uint64
	pending             bool
	pendingAt           time.Time
	pendingChannel      string
	deltaV1             bool
	base                *terminal.Frame
	baseSeq             uint64
	baseTerminalID      terminal.ID
	candidate           *terminal.Frame
	candidateSeq        uint64
	candidateTerminalID terminal.ID
}

type receiptWindow struct {
	watchSeq        uint64
	watchPending    bool
	watchDeadline   time.Time
	rekeySeq        uint64
	rekeyPending    bool
	activateSeq     uint64
	activatePending bool
	activateOld     *terminalConnection
	items           map[string][]byte
	pending         map[string]bool
	order           []string
	times           []time.Time
	evicted         int
	ops             map[uint64]string
	retries         map[uint64]receiptRetry
	direct          bool
}

type carrierProbe struct {
	carrier   string
	directSeq uint64
	pending   bool
	seq       uint64
	at        time.Time
	since     time.Time
	n         uint64
}

type terminalConnection struct {
	viewer, id, keyID   string
	key                 domaincloud.ContentKey
	expires             time.Time
	terminalID          terminal.ID
	client              string
	unconfirmedDeadline time.Time
	watchCancel         context.CancelFunc
	watchReady          chan struct{}
	rekeyPending        bool
	denied              bool
	deniedAt            time.Time
	unverifiedSince     time.Time
	stageLines          int
	stageRoutine        int
	stageNotable        int
	frames              framePipeline
	receipts            receiptWindow
	probe               carrierProbe
}

type receiptRetry struct {
	receipt terminalReceipt
	attempt int
}

func terminalReceiptSettleID(channel string, seq uint64) string {
	return channel + "/" + strconv.FormatUint(seq, 10)
}

func (s *Service) ReceiptSettled(channel string, seq uint64, kind cloudport.SettleKind) {
	out := s.terminals.settleReceipt(s.host.MachineID(), channel, seq, kind)
	if out.stage != "" {
		s.logf("%s", out.stage)
	}
	if out.failed != nil {
		s.closeTerminalConnection(out.failed)
	}
	if out.resend != nil {
		resend, again := out.resend, out.again
		s.terminals.afterFunc(CloudTerminalReceiptBusyRetrySecondsLimit*time.Second, func() {
			if s.getTerminalConnection(resend.viewer, resend.id) == resend {
				_ = s.sendTerminalReceiptAttempt(context.Background(), resend, again.receipt, again.attempt)
			}
		})
	}
	if out.startRekey != nil {
		go s.startRekeyTerminalWatch(out.startRekey)
	}
	if out.retireOld != nil {
		s.closeTerminalConnection(out.retireOld)
	}
	if out.retireTarget != nil {
		s.closeTerminalConnection(out.retireTarget)
	}
}

func (s *Service) startRekeyTerminalWatch(c *terminalConnection) {
	svc, err := s.terminalService()
	if err != nil {
		s.closeTerminalConnection(c)
		return
	}
	name, _ := s.host.PinnedViewerName(c.viewer)
	p := terminals.Principal{Device: c.viewer, Name: name, Cloud: true}
	if err := svc.Allow(p); terminals.Unverified(err) {
		s.closeTerminalConnection(c)
		return
	} else if err != nil {
		s.revokeRegisteredTerminal(context.Background(), c)
		return
	}
	id, client, valid := s.terminals.rekeyWatchState(c, s.now)
	if !valid || !id.Valid() {
		s.closeTerminalConnection(c)
		return
	}
	if err := s.watchTerminal(context.Background(), svc, p, c, id, client); err != nil {
		s.closeTerminalConnection(c)
		return
	}
	s.terminals.signalWatchReady(c)
}

func (s *Service) terminalMetadataAction(ctx context.Context, action string, c *terminalConnection) error {
	if s.terminals.metadata != nil {
		return s.terminals.metadata(ctx, action, c)
	}
	if !s.host.HasTransport() {
		return cloudport.ErrRelayNotReady
	}
	return s.host.TerminalConnection(ctx, action, c.viewer, c.id, c.expires)
}

// Refusal is queued while relay registration remains active. The connection
// stops host effects immediately; retirement follows this receipt's relay
// settlement, or the bounded revocation tombstone when no ack arrives.
func (s *Service) refuseRegisteredTerminal(ctx context.Context, c *terminalConnection, receipt terminalReceipt) {
	if !s.terminals.markDeniedForRefusal(c, s.now) {
		return
	}
	data, err := json.Marshal(receipt)
	if err != nil || !s.host.HasRelay() {
		s.closeTerminalConnection(c)
		return
	}
	channel := terminalReceiptChannel(s.host.MachineID(), c)
	err = s.terminals.publishTrackedRetire(channel, c, func() (uint64, error) {
		return s.host.PublishTracked(ctx, cloudport.TerminalOutbound{Channel: channel,
			Class: string(domaincloud.ClassCtl), Payload: data, Key: c.key, KeyID: c.keyID})
	})
	if err != nil {
		s.closeTerminalConnection(c)
		return
	}
	s.logTerminalStage(c, "receipt_published", receipt.Operation, "refused")
}

func (s *Service) revokeRegisteredTerminal(ctx context.Context, c *terminalConnection) {
	if !s.terminals.markDeniedForRevocation(c, s.now) {
		return
	}
	data, err := json.Marshal(map[string]any{"v": 1, "type": "terminal_notice", "connection": c.id,
		"code": "terminal_access_revoked", "machine_incarnation": s.machineIncarnation})
	if err != nil || !s.host.HasRelay() {
		s.closeTerminalConnection(c)
		return
	}
	channel := terminalReceiptChannel(s.host.MachineID(), c)
	err = s.terminals.publishTrackedRetire(channel, c, func() (uint64, error) {
		return s.host.PublishTracked(ctx, cloudport.TerminalOutbound{Channel: channel,
			Class: string(domaincloud.ClassCtl), Payload: data, Key: c.key, KeyID: c.keyID})
	})
	if err != nil {
		s.closeTerminalConnection(c)
	}
}

func terminalConnectionID(viewer, connection string) string { return viewer + "/" + connection }

func (s *Service) Deliver(in cloudport.TerminalInbound) {
	s.terminals.recordAuthenticated(in.Sender, in.VerifiedKey, &s.direct)
	isList := in.Channel == "termi/"+s.host.MachineID()+"/"+in.Sender && in.Class == string(domaincloud.ClassCtl)
	if isList {
		if req, err := decodeTerminalRequest(in.Plaintext); err != nil || req.Operation != "list" {
			isList = false
		}
	}
	s.queueMu.RLock()
	lane := s.requests
	refusals := s.refusals
	if isList {
		lane = s.lists
	}
	s.queueMu.RUnlock()
	if lane == nil {
		s.logf("cloud terminal: not running; sender=%s seq=%d dropped", in.Sender, in.Sequence)
		return
	}
	select {
	case lane <- in:
	default:
		select {
		case refusals <- in:
		default:
			s.logf("cloud terminal: ingress and refusal lanes are full; sender=%s seq=%d was unanswered", in.Sender, in.Sequence)
		}
	}
}

func (s *Service) runTerminal(ctx context.Context, requests, lists, refusals <-chan cloudport.TerminalInbound) {
	refusalDone := make(chan struct{})
	listDone := make(chan struct{})
	sweepDone := make(chan struct{})
	go func() {
		defer close(sweepDone)
		ticker := time.NewTicker(CloudTerminalSweepSecondsLimit * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.sweepTerminalConnections()
				s.sweepDirectCarriers()
			}
		}
	}()
	go func() {
		defer close(listDone)
		for {
			select {
			case <-ctx.Done():
				return
			case in := <-lists:
				s.handleTerminal(ctx, in)
			}
		}
	}()
	go func() {
		defer close(refusalDone)
		for {
			select {
			case <-ctx.Done():
				return
			case in := <-refusals:
				s.refuseTerminalBusy(ctx, in)
			}
		}
	}()
	defer func() { <-listDone; <-refusalDone; <-sweepDone }()
	for {
		select {
		case <-ctx.Done():
			return
		case in := <-requests:
			s.handleTerminal(ctx, in)
		}
	}
}

func (s *Service) sweepTerminalConnections() {
	connections := s.terminals.listSnapshot()
	svc, err := s.terminalService()
	for _, c := range connections {
		present, dropped, denied := s.terminals.dropIfExpired(c, s.now)
		if !present {
			continue
		}
		if dropped {
			s.retireTerminalConnection(c)
			s.directOwnerRetired(c)
			continue
		}
		if denied {
			s.sweepDirect(c)
			continue
		}
		access := err
		if access == nil {
			access = svc.Allow(terminals.Principal{Device: c.viewer, Cloud: true})
		}
		switch {
		case access == nil:
			s.terminals.clearUnverified(c)
			s.sweepDirect(c)
		case err == nil && terminals.Unverified(access):
			if s.terminals.markUnverifiedExpired(c, s.now) {
				s.logf("cloud terminal: retired connection of %s after %d s without verifiable authority", c.viewer,
					CloudTerminalUnverifiedRetireSecondsLimit)
				s.closeTerminalConnection(c)
			} else {
				s.sweepDirect(c)
			}
		default:
			s.revokeRegisteredTerminal(context.Background(), c)
		}
	}
}

func (s *Service) refuseTerminalBusy(ctx context.Context, in cloudport.TerminalInbound) {
	req, err := decodeTerminalRequest(in.Plaintext)
	if err != nil {
		return
	}
	s.logTerminalBusy(in.Sender, req.Operation, "the terminal lanes are full")
	if req.Operation == carrierOfferOperation {
		// A carrier has no terminal connection. Its waiter receives the
		// refusal on the same machine reply channel as a successful answer.
		s.publishCarrierAnswer(ctx, req.RequestID, nil, 503, string(terminal.CodeBusy))
		return
	}
	c := s.getTerminalConnection(in.Sender, req.Connection)
	if c == nil && (req.Operation == "open_connection" || req.Operation == "rekey_connection") {
		key, err := parseConnectionKey(req)
		if err != nil {
			return
		}
		c = &terminalConnection{viewer: in.Sender, id: req.Connection, keyID: req.KeyID, key: key,
			receipts: receiptWindow{items: map[string][]byte{}}}
	}
	if c == nil {
		return
	}
	s.sendTerminalReceipt(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
		Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
		Status: "refused", Error: string(terminal.CodeBusy)})
}

func (s *Service) OnDisconnect() {
	for _, c := range s.terminals.closeAll() {
		s.retireTerminalConnection(c)
	}
}

func (s *Service) RevokeViewer(viewer string) error {
	for _, c := range s.terminals.viewerConnections(viewer) {
		s.revokeRegisteredTerminal(context.Background(), c)
	}
	return nil
}

func decodeTerminalRequest(raw []byte) (terminalRequest, error) {
	var req terminalRequest
	if len(raw) == 0 || len(raw) > CloudTerminalRequestBytesLimit {
		return req, terminal.Refuse(terminal.CodeInvalid, "terminal request size is invalid")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF ||
		req.V != 1 || req.Type != "terminal_request" || !terminalUUID.MatchString(req.RequestID) ||
		!validConnection(req.Connection) {
		return terminalRequest{}, terminal.Refuse(terminal.CodeInvalid, "terminal request shape is invalid")
	}
	return req, nil
}

func validConnection(id string) bool {
	if len(id) != 22 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(id)
	return err == nil && len(raw) == 16 && base64.RawURLEncoding.EncodeToString(raw) == id
}

func parseConnectionKey(req terminalRequest) (domaincloud.ContentKey, error) {
	if len(req.KeyID) != 25 || !strings.HasPrefix(req.KeyID, "rk-") || !validConnection(req.KeyID[3:]) {
		return domaincloud.ContentKey{}, terminal.Refuse(terminal.CodeInvalid, "terminal key id is invalid")
	}
	raw, err := base64.StdEncoding.DecodeString(req.Key)
	if err != nil || base64.StdEncoding.EncodeToString(raw) != req.Key {
		return domaincloud.ContentKey{}, terminal.Refuse(terminal.CodeInvalid, "terminal key is invalid")
	}
	return domaincloud.ContentKeyFromBytes(raw)
}

func (s *Service) terminalService() (*terminals.Service, error) {
	svc, err := s.host.TerminalService()
	if err != nil {
		return nil, err
	}
	if svc == nil {
		return nil, terminal.Refuse(terminal.CodeUnsupported, "Cloud terminals are unavailable")
	}
	return svc, nil
}

// handleTerminal handles only the dedicated termi rail. It is deliberately
// separate from cloudops.Bridge and Router, which cannot grant terminal access.
func (s *Service) handleTerminal(ctx context.Context, in cloudport.TerminalInbound) {
	if unlock := s.host.LockAuthority(); unlock != nil {
		defer unlock()
	}
	if in.Channel != "termi/"+s.host.MachineID()+"/"+in.Sender || in.Class != string(domaincloud.ClassCtl) {
		return
	}
	req, err := decodeTerminalRequest(in.Plaintext)
	if err != nil {
		s.logf("cloud terminal: malformed signed request from %s: %v", in.Sender, err)
		return
	}
	name, _ := s.host.PinnedViewerName(in.Sender)
	p := terminals.Principal{Device: in.Sender, Name: name, Cloud: true}
	svc, err := s.terminalService()
	if err != nil {
		s.handleTerminalUnavailable(ctx, p, req, err)
		return
	}
	if req.Operation == "open_connection" || req.Operation == "rekey_connection" {
		s.openTerminalConnection(ctx, svc, p, req)
		return
	}
	if req.Operation == carrierOfferOperation {
		s.handleCarrierOffer(ctx, svc, p, req)
		return
	}
	c := s.getTerminalConnection(in.Sender, req.Connection)
	if c == nil {
		return // No key exists to encrypt a trustworthy receipt to this tab.
	}
	if !s.authorizeTerminalConnection(ctx, svc, p, c, req) {
		return
	}
	if req.Operation == "direct_offer" {
		s.handleDirectOffer(ctx, svc, p, c, req)
		return
	}
	previous, busy := s.terminals.claimReceiptSlot(c, req.RequestID)
	if previous != nil {
		s.replayTerminalReceipt(ctx, c, req, previous)
		return
	}
	if busy {
		s.publishTerminalBusyRefusal(ctx, c, req)
		return
	}
	defer s.terminals.releaseReceiptSlot(c, req.RequestID)
	s.executeTerminalOperation(ctx, svc, p, c, req)
}

func (s *Service) handleTerminalUnavailable(ctx context.Context, p terminals.Principal, req terminalRequest, err error) {
	s.logf("cloud terminal: service unavailable: %v", err)
	if req.Operation == "open_connection" || req.Operation == "rekey_connection" {
		s.openTerminalConnection(ctx, nil, p, req)
		return
	}
	if c := s.getTerminalConnection(p.Device, req.Connection); c != nil {
		s.refuseRegisteredTerminal(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
			Status: "refused", Error: string(terminal.CodeUnsupported)})
	}
}

func (s *Service) authorizeTerminalConnection(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	c *terminalConnection, req terminalRequest) bool {
	if s.terminals.isDenied(c) {
		s.refuseRegisteredTerminal(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
			Status: "refused", Error: string(terminal.CodeForbidden)})
		return false
	}
	if err := svc.Allow(p); terminals.Unverified(err) {
		s.logTerminalBusy(c.viewer, req.Operation, "access unverified: "+err.Error())
		s.sendTerminalReceipt(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
			Status: "refused", Error: string(terminal.CodeBusy)})
		return false
	} else if err != nil {
		s.refuseRegisteredTerminal(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
			Status: "refused", Error: string(terminal.CodeForbidden)})
		return false
	}
	s.terminals.clearUnconfirmedDeadline(c)
	return true
}

func (s *Service) replayTerminalReceipt(ctx context.Context, c *terminalConnection, req terminalRequest, previous []byte) {
	var original terminalReceipt
	if json.Unmarshal(previous, &original) != nil || original.Operation != req.Operation || original.TerminalID != req.TerminalID {
		bad, _ := json.Marshal(terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
			Status: "refused", Error: string(terminal.CodeInvalid)})
		_ = s.host.Publish(ctx, cloudport.TerminalOutbound{Channel: terminalReceiptChannel(s.host.MachineID(), c),
			Class: string(domaincloud.ClassCtl), Payload: bad, Key: c.key, KeyID: c.keyID})
		s.logTerminalStage(c, "receipt_published", req.Operation, "refused")
		return
	}
	_ = s.sendTerminalReceipt(ctx, c, original)
}

func (s *Service) publishTerminalBusyRefusal(ctx context.Context, c *terminalConnection, req terminalRequest) {
	s.logTerminalBusy(c.viewer, req.Operation, "the same request is still being answered")
	busy, _ := json.Marshal(terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
		Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
		Status: "refused", Error: string(terminal.CodeBusy)})
	_ = s.host.Publish(ctx, cloudport.TerminalOutbound{Channel: terminalReceiptChannel(s.host.MachineID(), c),
		Class: string(domaincloud.ClassCtl), Payload: busy, Key: c.key, KeyID: c.keyID})
	s.logTerminalStage(c, "receipt_published", req.Operation, "refused")
}

func (s *Service) executeTerminalOperation(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	c *terminalConnection, req terminalRequest) {
	result, err := s.terminalOperation(ctx, svc, p, c, req)
	receipt := terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
		Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
		Status: "ok", Result: result}
	if err != nil {
		code, known := terminal.CodeOf(err)
		if !known {
			code = terminal.CodeUnreachable
		}
		receipt.Status, receipt.Error, receipt.Result, receipt.reason = "refused", string(code), nil, stageReasonOf(err)
		if code == terminal.CodeBusy {
			s.logTerminalBusy(c.viewer, req.Operation, err.Error())
		}
		if code == terminal.CodeInputStateUnknown {
			receipt.Status = "unknown"
		}
		var refusal *terminals.Refusal
		if errors.As(err, &refusal) && refusal.Applied > 0 {
			receipt.Result = map[string]any{"applied_through": refusal.Applied}
		}
	}
	publicationErr := s.sendTerminalReceipt(ctx, c, receipt)
	if req.Operation == "release_connection" && receipt.Status == "ok" && publicationErr == nil {
		s.terminals.markReleased(c, s.now)
	}
	isWatchOp := req.Operation == "open" || req.Operation == "read" || req.Operation == "capture"
	if isWatchOp && receipt.Status == "ok" && publicationErr != nil {
		s.closeTerminalConnection(c)
	}
	if isWatchOp && receipt.Status != "ok" {
		s.terminals.cancelPendingWatch(c)
	}
}

func (s *Service) openTerminalConnection(ctx context.Context, svc *terminals.Service, p terminals.Principal, req terminalRequest) {
	key, err := parseConnectionKey(req)
	if err != nil {
		return
	}
	preCode := ""
	var old *terminalConnection
	if req.Operation == "rekey_connection" {
		old, preCode = s.terminalRekeySource(p.Device, req)
	}
	c := &terminalConnection{viewer: p.Device, id: req.Connection, keyID: req.KeyID, key: key,
		expires: s.now().Add(CloudTerminalKeySecondsLimit * time.Second), receipts: receiptWindow{items: map[string][]byte{}},
		unconfirmedDeadline: s.now().Add(CloudTerminalUnconfirmedSecondsLimit * time.Second),
		rekeyPending:        req.Operation == "rekey_connection"}
	preCode = s.applyOpenConnectionBody(p, req, c, preCode)
	if preCode == "" && old != nil {
		s.terminals.copyRekeyTarget(old, c)
	}
	switch verdict, why := s.host.TerminalAuthority(p.Device, false); verdict {
	case cloudport.TerminalDenied:
		return
	case cloudport.TerminalUnverified:
		s.logTerminalBusy(p.Device, req.Operation, "access unverified: "+why)
		s.sendTerminalReceipt(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, Status: "refused", Error: string(terminal.CodeBusy)})
		return
	}
	admit := s.terminals.admitOrExisting(c, preCode)
	if admit.existing != nil {
		s.answerExistingOpenConnection(ctx, admit, req)
		return
	}
	if !admit.admitted {
		s.logf("cloud terminal: refused terminal_connections_full op=%s viewer=%s why=connections full: %d of %d for this viewer, %d of %d on this machine",
			terminalStageWord(req.Operation), p.Device, admit.viewerCount, CloudTerminalViewerConnectionsLimit, admit.totalCount, CloudTerminalConnectionsLimit)
		c.expires = s.now().Add(CloudTerminalUnconfirmedSecondsLimit * time.Second)
		if s.terminalMetadataAction(ctx, "register", c) == nil {
			s.sendTerminalReceipt(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
				Connection: req.Connection, Operation: req.Operation, Status: "refused", Error: "terminal_connections_full"})
		}
		return
	}
	if s.terminalMetadataAction(ctx, "register", c) != nil {
		s.closeTerminalConnection(c)
		return
	}
	code := s.validateRegisteredConnectionAccess(svc, p, req, preCode)
	if code != "" {
		s.refuseRegisteredTerminal(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, Status: "refused", Error: code})
		return
	}
	if err := s.sendTerminalReceipt(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
		Connection: req.Connection, Operation: req.Operation, Status: "ok", Result: s.connectionResult(c)}); err != nil {
		s.closeTerminalConnection(c)
	}
}

func (s *Service) applyOpenConnectionBody(p terminals.Principal, req terminalRequest, c *terminalConnection, preCode string) string {
	if req.Operation == "open_connection" {
		var body struct {
			FrameDeltaV1 bool `json:"frame_delta_v1"`
		}
		if len(req.Body) == 0 || strictTerminalBody(req.Body, &body) {
			c.frames.deltaV1 = body.FrameDeltaV1
		}
		return preCode
	}
	var body struct {
		OldConnection  string `json:"old_connection"`
		FrameDeltaV1   bool   `json:"frame_delta_v1"`
		Carrier        string `json:"carrier"`
		DirectReceipts bool   `json:"direct_receipts"`
	}
	if !strictTerminalBody(req.Body, &body) {
		return preCode
	}
	c.frames.deltaV1 = body.FrameDeltaV1
	if body.Carrier == carrierDirect && preCode == "" {
		switch {
		case !s.directEnabled():
			return string(terminal.CodeDirectDisabled)
		case !s.directPeerOpen(p.Device):
			return string(terminal.CodeDirectUnavailable)
		default:
			c.probe.carrier = carrierDirect
			c.receipts.direct = body.DirectReceipts
		}
	} else if body.Carrier != "" && preCode == "" {
		return string(terminal.CodeInvalid)
	}
	return preCode
}

func (s *Service) answerExistingOpenConnection(ctx context.Context, admit admitConnectionResult, req terminalRequest) {
	if admit.existingOK {
		s.sendTerminalReceipt(ctx, admit.existing, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, Status: "ok", Result: s.connectionResult(admit.existing)})
	} else if admit.existingKeyMatch {
		s.sendTerminalReceipt(ctx, admit.existing, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, Status: "refused", Error: string(terminal.CodeInvalid)})
	}
}

func (s *Service) validateRegisteredConnectionAccess(svc *terminals.Service, p terminals.Principal, req terminalRequest, preCode string) string {
	code := preCode
	if err := s.host.TerminalViewerAccess(p.Device); terminals.Unverified(err) {
		code = string(terminal.CodeBusy)
		s.logTerminalBusy(p.Device, req.Operation, "access unverified: "+err.Error())
	} else if err != nil {
		code = string(terminal.CodeForbidden)
	} else if svc == nil {
		code = string(terminal.CodeUnsupported)
	} else if err := svc.Allow(p); terminals.Unverified(err) {
		code = string(terminal.CodeBusy)
		s.logTerminalBusy(p.Device, req.Operation, "access unverified: "+err.Error())
	} else if err != nil {
		code = string(terminal.CodeForbidden)
	}
	return code
}

func (s *Service) terminalRekeySource(viewer string, req terminalRequest) (*terminalConnection, string) {
	var body struct {
		OldConnection  string `json:"old_connection"`
		FrameDeltaV1   bool   `json:"frame_delta_v1"`
		Carrier        string `json:"carrier"`
		DirectReceipts bool   `json:"direct_receipts"`
	}
	if !strictTerminalBody(req.Body, &body) || !validConnection(body.OldConnection) || body.OldConnection == req.Connection {
		return nil, string(terminal.CodeInvalid)
	}
	old := s.getTerminalConnection(viewer, body.OldConnection)
	if old == nil || !s.terminals.rekeySourceValid(old, s.now) {
		return nil, string(terminal.CodeInvalid)
	}
	return old, ""
}

func (s *Service) connectionResult(c *terminalConnection) any {
	result := map[string]any{"connection": c.id, "key_id": c.keyID,
		"expires_at": float64(c.expires.UnixMilli()) / 1000, "machine_incarnation": s.machineIncarnation}
	if c.frames.deltaV1 {
		result["frame_delta_v1"] = true
	}
	if c.probe.carrier == carrierDirect {
		result["carrier"] = carrierDirect
		if c.receipts.direct {
			result["direct_receipts"] = true
		}
	}
	return result
}

func (s *Service) getTerminalConnection(viewer, connection string) *terminalConnection {
	live, expired := s.terminals.get(viewer, connection, s.now)
	if expired != nil {
		s.retireTerminalConnection(expired)
	}
	return live
}

// terminalConnectionGone drops only this relay registration, including a list-only connection
// whose browser disappeared. The terminal service and its host process remain untouched.
func (s *Service) ConnectionGone(viewer, connection string) {
	if c := s.terminals.lookup(viewer, connection); c != nil {
		s.dropTerminalConnection(c, false)
	}
}

func (s *Service) closeTerminalConnection(c *terminalConnection) {
	s.dropTerminalConnection(c, true)
}

func (s *Service) dropTerminalConnection(c *terminalConnection, retireRelay bool) {
	if s.terminals.drop(c) {
		if retireRelay {
			s.retireTerminalConnection(c)
		}
		s.directOwnerRetired(c)
	}
}

func (s *Service) retireTerminalConnection(c *terminalConnection) {
	if !s.host.HasTransport() && s.terminals.metadata == nil {
		return
	}
	_, gen := s.currentRun()
	s.spawnRunTask(gen, func(runCtx context.Context, _ uint64) {
		ctx, cancel := context.WithTimeout(runCtx, 2*time.Second)
		defer cancel()
		if err := s.terminalMetadataAction(ctx, "retire", c); err != nil {
			s.logf("cloud terminal: relay retirement failed viewer=%s connection=%s: %v", c.viewer, c.id, err)
		}
	})
}

func (s *Service) sendTerminalReceipt(ctx context.Context, c *terminalConnection, receipt terminalReceipt) error {
	return s.sendTerminalReceiptAttempt(ctx, c, receipt, 0)
}

// sendTerminalReceiptAttempt publishes a receipt; attempt counts the times
// the relay already refused this one with rate_limited.
func (s *Service) sendTerminalReceiptAttempt(ctx context.Context, c *terminalConnection, receipt terminalReceipt, attempt int) error {
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if s.sendDirectReceipt(c, receipt, data) {
		return nil
	}
	if !s.host.HasRelay() {
		return cloudport.ErrRelayNotReady
	}
	s.terminals.mu.Lock()
	seq, err := s.host.PublishTracked(ctx, cloudport.TerminalOutbound{Channel: terminalReceiptChannel(s.host.MachineID(), c),
		Class: string(domaincloud.ClassCtl), Payload: data, Key: c.key, KeyID: c.keyID})
	now := s.now()
	if err == nil && receipt.Status == "ok" && (receipt.Operation == "open" || receipt.Operation == "read" || receipt.Operation == "capture") && c.watchReady != nil {
		c.receipts.watchPending = true
		c.receipts.watchSeq = seq
		c.receipts.watchDeadline = now.Add(CloudTerminalUnconfirmedSecondsLimit * time.Second)
	}
	if err == nil && receipt.Status == "ok" && (receipt.Operation == "open" || receipt.Operation == "read" || receipt.Operation == "rekey_connection") {
		c.unconfirmedDeadline = now.Add(CloudTerminalUnconfirmedSecondsLimit * time.Second)
	}
	if err == nil && receipt.Status == "ok" && receipt.Operation == "rekey_connection" && c.rekeyPending {
		c.receipts.rekeyPending = true
		c.receipts.rekeySeq = seq
	}
	if err == nil && receipt.Status == "ok" && receipt.Operation == "activate_connection" {
		if result, ok := receipt.Result.(map[string]any); ok {
			if oldID, ok := result["retired_connection"].(string); ok {
				c.receipts.activateOld = s.terminals.connections[terminalConnectionID(c.viewer, oldID)]
				c.receipts.activateSeq = seq
				c.receipts.activatePending = true
			}
		}
	}
	if err == nil && receipt.Status == "ok" && receipt.Operation == "release_connection" {
		s.terminals.recordRetireAfterReceiptLocked(terminalReceiptSettleID(terminalReceiptChannel(s.host.MachineID(), c), seq), c)
	}
	evicted := s.terminals.rememberReceiptLocked(c, receipt.RequestID, data, now)
	stage := ""
	if err == nil {
		if c.receipts.ops == nil {
			c.receipts.ops = map[uint64]string{}
		}
		if len(c.receipts.ops) < CloudTerminalReceiptsLimit {
			c.receipts.ops[seq] = receipt.Operation
		}
		if c.receipts.retries == nil {
			c.receipts.retries = map[uint64]receiptRetry{}
		}
		if len(c.receipts.retries) < CloudTerminalReceiptsLimit {
			c.receipts.retries[seq] = receiptRetry{receipt: receipt, attempt: attempt}
		}
		stage = withRefusalCode(s.terminals.stageLocked(c, "receipt_published", receipt.Operation, receiptStatus(receipt.Status)), receipt)
	}
	s.terminals.mu.Unlock()
	if evicted != "" {
		s.logf("%s", evicted)
	}
	if stage != "" {
		s.logf("%s", stage)
	}
	if err != nil {
		s.logf("cloud terminal: %s receipt was not accepted for delivery: %v", receipt.Operation, err)
	}
	return err
}

var directReceiptOperations = map[string]bool{"input": true, "paste": true, "resize": true, "control": true, "history": true}

func (s *Service) sendDirectReceipt(c *terminalConnection, receipt terminalReceipt, data []byte) bool {
	s.terminals.mu.Lock()
	direct := c.probe.carrier == carrierDirect && c.receipts.direct && directReceiptOperations[receipt.Operation] &&
		s.terminals.connections[terminalConnectionID(c.viewer, c.id)] == c
	s.terminals.mu.Unlock()
	if !direct || s.sendDirectEnvelope(c, terminalReceiptChannel(s.host.MachineID(), c), domaincloud.ClassCtl, data) != nil {
		return false
	}
	s.terminals.mu.Lock()
	evicted := s.terminals.rememberReceiptLocked(c, receipt.RequestID, data, s.now())
	stage := withRefusalCode(s.terminals.stageLocked(c, "receipt_published", receipt.Operation, receiptStatus(receipt.Status)+"_direct"), receipt)
	s.terminals.mu.Unlock()
	if evicted != "" {
		s.logf("%s", evicted)
	}
	if stage != "" {
		s.logf("%s", stage)
	}
	return true
}

var routineStageOutcomes = map[string]bool{"ok": true, "ok_direct": true, "delivered": true}

func (s *Service) logTerminalBusy(viewer, operation, why string) {
	s.logf("cloud terminal: refused terminal_busy op=%s viewer=%s why=%s", terminalStageWord(operation), viewer, why)
}

func (s *Service) logTerminalStage(c *terminalConnection, stage, operation, outcome string) {
	if line := s.terminals.logStage(c, stage, operation, outcome); line != "" {
		s.logf("%s", line)
	}
}

var terminalStageWordPattern = regexp.MustCompile(`^[a-z_]{1,48}$`)

func terminalStageWord(word string) string {
	if word == "" {
		return "-"
	}
	if !terminalStageWordPattern.MatchString(word) {
		return "unrecognized"
	}
	return word
}

func withRefusalCode(stage string, receipt terminalReceipt) string {
	if stage == "" || receipt.Error == "" {
		return stage
	}
	stage += " code=" + terminalStageWord(receipt.Error)
	if receipt.reason != "" {
		stage += " reason=" + terminalStageWord(receipt.reason)
	}
	return stage
}

type stageReason struct {
	error
	reason string
}

func (r stageReason) Unwrap() error { return r.error }

func refuseWithReason(reason string, code terminal.RefusalCode, detail string) error {
	return stageReason{error: terminal.Refuse(code, detail), reason: reason}
}

func stageReasonOf(err error) string {
	var r stageReason
	if errors.As(err, &r) {
		return r.reason
	}
	if _, known := terminal.CodeOf(err); err != nil && !known {
		return "untyped"
	}
	return ""
}

func receiptStatus(status string) string {
	if status == "ok" || status == "unknown" {
		return status
	}
	return "refused"
}

func terminalReceiptChannel(machine string, c *terminalConnection) string {
	return "termr/" + machine + "/" + c.viewer + "/" + c.id
}

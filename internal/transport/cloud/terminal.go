package cloud

// Signed Cloud terminal requests enter here, never through the HTTP Router.
// The transport has already verified the envelope signature and replay window;
// the sender in Inbound is the only principal this file accepts.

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

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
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

// TerminalCapacity reports the terminal rail without exposing its keys or
// terminal contents to diagnostics.
func (l *Link) TerminalCapacity(name string) capacity.Reading {
	if name == capacity.CloudTerminalDirectPeers {
		// This row needs only the direct-peer table.
		return capacity.Reading{Known: true, Used: l.direct.activePeerCount()}
	}
	return l.terminals.capacity(name, len(l.terminalRequests), len(l.terminalLists), len(l.terminalRefusals))
}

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

type terminalConnection struct {
	viewer, id, keyID        string
	key                      domaincloud.ContentKey
	expires                  time.Time
	terminalID               terminal.ID
	client                   string
	frameSeq                 uint64
	publishedFrameSeq        uint64
	framePendingSeq          uint64
	framePending             bool
	frameDeltaV1             bool
	frameBase                *terminal.Frame
	frameBaseSeq             uint64
	frameBaseTerminalID      terminal.ID
	frameCandidate           *terminal.Frame
	frameCandidateSeq        uint64
	frameCandidateTerminalID terminal.ID
	framePendingChannel      string
	watchReceiptSeq          uint64
	watchReceiptPending      bool
	watchReceiptDeadline     time.Time
	rekeyReceiptSeq          uint64
	rekeyReceiptPending      bool
	activateReceiptSeq       uint64
	activateReceiptPending   bool
	activateOld              *terminalConnection
	unconfirmedDeadline      time.Time
	watchCancel              context.CancelFunc
	watchReady               chan struct{}
	receipts                 map[string][]byte
	pendingReceipts          map[string]bool
	receiptOrder             []string
	receiptTimes             []time.Time
	rekeyPending             bool
	denied                   bool
	deniedAt                 time.Time
	unverifiedSince          time.Time
	stageLines               int
	stageRoutine             int
	stageNotable             int
	receiptsEvicted          int
	receiptOps               map[uint64]string
	receiptRetries           map[uint64]receiptRetry
	directReceipts           bool
	carrier                  string
	directSeq                uint64
	framePendingAt           time.Time
	probePending             bool
	probeSeq                 uint64
	probeAt                  time.Time
	probeSince               time.Time
	probeN                   uint64
}

type receiptRetry struct {
	receipt terminalReceipt
	attempt int
}

func terminalReceiptSettleID(channel string, seq uint64) string {
	return channel + "/" + strconv.FormatUint(seq, 10)
}

func (l *Link) terminalReceiptSettled(channel string, seq uint64, kind adaptercloud.SettleKind) {
	out := l.terminals.settleReceipt(l.identity.MachineID, channel, seq, kind)
	if out.stage != "" {
		l.logf("%s", out.stage)
	}
	if out.failed != nil {
		l.closeTerminalConnection(out.failed)
	}
	if out.resend != nil {
		resend, again := out.resend, out.again
		l.terminalAfterFunc(CloudTerminalReceiptBusyRetrySecondsLimit*time.Second, func() {
			if l.getTerminalConnection(resend.viewer, resend.id) == resend {
				_ = l.sendTerminalReceiptAttempt(context.Background(), resend, again.receipt, again.attempt)
			}
		})
	}
	if out.startRekey != nil {
		go l.startRekeyTerminalWatch(out.startRekey)
	}
	if out.retireOld != nil {
		l.closeTerminalConnection(out.retireOld)
	}
	if out.retireTarget != nil {
		l.closeTerminalConnection(out.retireTarget)
	}
}

func (l *Link) terminalAfterFunc(d time.Duration, f func()) {
	l.terminals.afterFunc(d, f)
}

func (l *Link) startRekeyTerminalWatch(c *terminalConnection) {
	svc, err := l.terminalService()
	if err != nil {
		l.closeTerminalConnection(c)
		return
	}
	name, _ := l.PinnedTerminalViewer(c.viewer)
	p := terminals.Principal{Device: c.viewer, Name: name, Cloud: true}
	if err := svc.Allow(p); terminals.Unverified(err) {
		l.closeTerminalConnection(c)
		return
	} else if err != nil {
		l.revokeRegisteredTerminal(context.Background(), c)
		return
	}
	id, client, valid := l.terminals.rekeyWatchState(c, l.opts.Now())
	if !valid || !id.Valid() {
		l.closeTerminalConnection(c)
		return
	}
	if err := l.watchTerminal(context.Background(), svc, p, c, id, client); err != nil {
		l.closeTerminalConnection(c)
		return
	}
	l.terminals.signalWatchReady(c)
}

func (l *Link) terminalMetadataAction(ctx context.Context, action string, c *terminalConnection) error {
	if l.terminals.metadata != nil {
		return l.terminals.metadata(ctx, action, c)
	}
	if l.transport == nil {
		return ErrRelayNotReady
	}
	return l.transport.TerminalConnection(ctx, action, c.viewer, c.id, c.expires)
}

// Refusal is queued while relay registration remains active. The connection
// stops host effects immediately; retirement follows this receipt's relay
// settlement, or the bounded revocation tombstone when no ack arrives.
func (l *Link) refuseRegisteredTerminal(ctx context.Context, c *terminalConnection, receipt terminalReceipt) {
	if !l.terminals.markDeniedForRefusal(c, l.opts.Now()) {
		return
	}
	data, err := json.Marshal(receipt)
	if err != nil || l.relay == nil {
		l.closeTerminalConnection(c)
		return
	}
	channel := terminalReceiptChannel(l.identity.MachineID, c)
	l.terminals.mu.Lock()
	seq, err := l.relay.PublishTracked(ctx, Outbound{Channel: channel,
		Class: string(domaincloud.ClassCtl), Payload: data, Key: c.key, KeyID: c.keyID})
	if err == nil {
		l.terminals.recordRetireAfterReceiptLocked(terminalReceiptSettleID(channel, seq), c)
	}
	l.terminals.mu.Unlock()
	if err != nil {
		l.closeTerminalConnection(c)
		return
	}
	l.logTerminalStage(c, "receipt_published", receipt.Operation, "refused")
}

func (l *Link) revokeRegisteredTerminal(ctx context.Context, c *terminalConnection) {
	if !l.terminals.markDeniedForRevocation(c, l.opts.Now()) {
		return
	}
	data, err := json.Marshal(map[string]any{"v": 1, "type": "terminal_notice", "connection": c.id,
		"code": "terminal_access_revoked", "machine_incarnation": l.machineIncarnation})
	if err != nil || l.relay == nil {
		l.closeTerminalConnection(c)
		return
	}
	channel := terminalReceiptChannel(l.identity.MachineID, c)
	l.terminals.mu.Lock()
	seq, err := l.relay.PublishTracked(ctx, Outbound{Channel: channel,
		Class: string(domaincloud.ClassCtl), Payload: data, Key: c.key, KeyID: c.keyID})
	if err == nil {
		l.terminals.recordRetireAfterReceiptLocked(terminalReceiptSettleID(channel, seq), c)
	}
	l.terminals.mu.Unlock()
	if err != nil {
		l.closeTerminalConnection(c)
	}
}

func terminalConnectionID(viewer, connection string) string { return viewer + "/" + connection }

func (l *Link) deliverTerminal(in Inbound) {
	l.terminals.recordAuthenticated(in.Sender, in.VerifiedKey, &l.direct)
	lane := l.terminalRequests
	if in.Channel == "termi/"+l.identity.MachineID+"/"+in.Sender && in.Class == string(domaincloud.ClassCtl) {
		if req, err := decodeTerminalRequest(in.Plaintext); err == nil && req.Operation == "list" {
			lane = l.terminalLists
		}
	}
	select {
	case lane <- in:
	default:
		select {
		case l.terminalRefusals <- in:
		default:
			l.logf("cloud terminal: ingress and refusal lanes are full; sender=%s seq=%d was unanswered", in.Sender, in.Sequence)
		}
	}
}

func (l *Link) runTerminal(ctx context.Context) {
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
				l.sweepTerminalConnections()
				l.sweepDirectCarriers()
			}
		}
	}()
	go func() {
		defer close(listDone)
		for {
			select {
			case <-ctx.Done():
				return
			case in := <-l.terminalLists:
				l.handleTerminal(ctx, in)
			}
		}
	}()
	go func() {
		defer close(refusalDone)
		for {
			select {
			case <-ctx.Done():
				return
			case in := <-l.terminalRefusals:
				l.refuseTerminalBusy(ctx, in)
			}
		}
	}()
	defer func() { <-listDone; <-refusalDone; <-sweepDone }()
	for {
		select {
		case <-ctx.Done():
			return
		case in := <-l.terminalRequests:
			l.handleTerminal(ctx, in)
		}
	}
}

func (l *Link) sweepTerminalConnections() {
	connections := l.terminals.listSnapshot()
	svc, err := l.terminalService()
	for _, c := range connections {
		now := l.opts.Now()
		denied, deniedAt, unconfirmedDeadline, watchReceiptDeadline := l.terminals.sweepDeadlines(c)
		if !c.expires.After(now) || (!unconfirmedDeadline.IsZero() && !unconfirmedDeadline.After(now)) ||
			(!watchReceiptDeadline.IsZero() && !watchReceiptDeadline.After(now)) ||
			(denied && !deniedAt.Add(CloudTerminalRevocationRetireSecondsLimit*time.Second).After(now)) {
			l.closeTerminalConnection(c)
			continue
		} else if denied {
			l.sweepDirect(c)
			continue
		}
		access := err
		if access == nil {
			access = svc.Allow(terminals.Principal{Device: c.viewer, Cloud: true})
		}
		switch {
		case access == nil:
			l.terminals.clearUnverified(c)
			l.sweepDirect(c)
		case err == nil && terminals.Unverified(access):
			if l.terminals.markUnverifiedExpired(c, l.opts.Now()) {
				l.logf("cloud terminal: retired connection of %s after %d s without verifiable authority", c.viewer,
					CloudTerminalUnverifiedRetireSecondsLimit)
				l.closeTerminalConnection(c)
			} else {
				l.sweepDirect(c)
			}
		default:
			l.revokeRegisteredTerminal(context.Background(), c)
		}
	}
}

func (l *Link) refuseTerminalBusy(ctx context.Context, in Inbound) {
	req, err := decodeTerminalRequest(in.Plaintext)
	if err != nil {
		return
	}
	l.logTerminalBusy(in.Sender, req.Operation, "the terminal lanes are full")
	if req.Operation == carrierOfferOperation {
		l.publishCarrierAnswer(ctx, req.RequestID, nil, 503, string(terminal.CodeBusy))
		return
	}
	c := l.getTerminalConnection(in.Sender, req.Connection)
	if c == nil && (req.Operation == "open_connection" || req.Operation == "rekey_connection") {
		key, err := parseConnectionKey(req)
		if err != nil {
			return
		}
		c = &terminalConnection{viewer: in.Sender, id: req.Connection, keyID: req.KeyID, key: key,
			receipts: map[string][]byte{}}
	}
	if c == nil {
		return
	}
	l.sendTerminalReceipt(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
		Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
		Status: "refused", Error: string(terminal.CodeBusy)})
}

func (l *Link) closeAllTerminalConnections() {
	for _, c := range l.terminals.closeAll() {
		l.retireTerminalConnection(c)
	}
}

func (l *Link) revokeTerminalViewer(viewer string) error {
	for _, c := range l.terminals.viewerConnections(viewer) {
		l.revokeRegisteredTerminal(context.Background(), c)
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

func (l *Link) terminalService() (*terminals.Service, error) {
	if l.opts.TerminalService == nil {
		return nil, terminal.Refuse(terminal.CodeUnsupported, "Cloud terminals are unavailable")
	}
	return l.opts.TerminalService()
}

// handleTerminal handles only the dedicated termi rail. It is deliberately
// separate from cloudops.Bridge and Router, which cannot grant terminal access.
func (l *Link) handleTerminal(ctx context.Context, in Inbound) {
	if l.contentAuthority != nil {
		l.contentAuthority.mu.Lock()
		defer l.contentAuthority.mu.Unlock()
	}
	if in.Channel != "termi/"+l.identity.MachineID+"/"+in.Sender || in.Class != string(domaincloud.ClassCtl) {
		return
	}
	req, err := decodeTerminalRequest(in.Plaintext)
	if err != nil {
		l.logf("cloud terminal: malformed signed request from %s: %v", in.Sender, err)
		return
	}
	name, _ := l.PinnedTerminalViewer(in.Sender)
	p := terminals.Principal{Device: in.Sender, Name: name, Cloud: true}
	svc, err := l.terminalService()
	if err != nil {
		l.handleTerminalUnavailable(ctx, p, req, err)
		return
	}
	if req.Operation == "open_connection" || req.Operation == "rekey_connection" {
		l.openTerminalConnection(ctx, svc, p, req)
		return
	}
	if req.Operation == carrierOfferOperation {
		l.handleCarrierOffer(ctx, svc, p, req)
		return
	}
	c := l.getTerminalConnection(in.Sender, req.Connection)
	if c == nil {
		return // No key exists to encrypt a trustworthy receipt to this tab.
	}
	if !l.authorizeTerminalConnection(ctx, svc, p, c, req) {
		return
	}
	if req.Operation == "direct_offer" {
		l.handleDirectOffer(ctx, svc, p, c, req)
		return
	}
	if previous := l.terminalReceipt(c, req.RequestID); previous != nil {
		l.replayTerminalReceipt(ctx, c, req, previous)
		return
	}
	previous, busy := l.terminals.claimReceiptSlot(c, req.RequestID)
	if previous != nil {
		l.replayTerminalReceipt(ctx, c, req, previous)
		return
	}
	if busy {
		l.publishTerminalBusyRefusal(ctx, c, req)
		return
	}
	defer l.terminals.releaseReceiptSlot(c, req.RequestID)
	l.executeTerminalOperation(ctx, svc, p, c, req)
}

func (l *Link) handleTerminalUnavailable(ctx context.Context, p terminals.Principal, req terminalRequest, err error) {
	l.logf("cloud terminal: service unavailable: %v", err)
	if req.Operation == "open_connection" || req.Operation == "rekey_connection" {
		l.openTerminalConnection(ctx, nil, p, req)
		return
	}
	if c := l.getTerminalConnection(p.Device, req.Connection); c != nil {
		l.refuseRegisteredTerminal(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
			Status: "refused", Error: string(terminal.CodeUnsupported)})
	}
}

func (l *Link) authorizeTerminalConnection(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	c *terminalConnection, req terminalRequest) bool {
	if l.terminals.isDenied(c) {
		l.refuseRegisteredTerminal(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
			Status: "refused", Error: string(terminal.CodeForbidden)})
		return false
	}
	if err := svc.Allow(p); terminals.Unverified(err) {
		l.logTerminalBusy(c.viewer, req.Operation, "access unverified: "+err.Error())
		l.sendTerminalReceipt(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
			Status: "refused", Error: string(terminal.CodeBusy)})
		return false
	} else if err != nil {
		l.refuseRegisteredTerminal(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
			Status: "refused", Error: string(terminal.CodeForbidden)})
		return false
	}
	l.terminals.clearUnconfirmedDeadline(c)
	return true
}

func (l *Link) replayTerminalReceipt(ctx context.Context, c *terminalConnection, req terminalRequest, previous []byte) {
	var original terminalReceipt
	if json.Unmarshal(previous, &original) != nil || original.Operation != req.Operation || original.TerminalID != req.TerminalID {
		bad, _ := json.Marshal(terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
			Status: "refused", Error: string(terminal.CodeInvalid)})
		_ = l.publishTerminal(ctx, Outbound{Channel: terminalReceiptChannel(l.identity.MachineID, c),
			Class: string(domaincloud.ClassCtl), Payload: bad, Key: c.key, KeyID: c.keyID})
		l.logTerminalStage(c, "receipt_published", req.Operation, "refused")
		return
	}
	_ = l.sendTerminalReceipt(ctx, c, original)
}

func (l *Link) publishTerminalBusyRefusal(ctx context.Context, c *terminalConnection, req terminalRequest) {
	l.logTerminalBusy(c.viewer, req.Operation, "the same request is still being answered")
	busy, _ := json.Marshal(terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
		Connection: req.Connection, Operation: req.Operation, TerminalID: req.TerminalID,
		Status: "refused", Error: string(terminal.CodeBusy)})
	_ = l.publishTerminal(ctx, Outbound{Channel: terminalReceiptChannel(l.identity.MachineID, c),
		Class: string(domaincloud.ClassCtl), Payload: busy, Key: c.key, KeyID: c.keyID})
	l.logTerminalStage(c, "receipt_published", req.Operation, "refused")
}

func (l *Link) executeTerminalOperation(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	c *terminalConnection, req terminalRequest) {
	result, err := l.terminalOperation(ctx, svc, p, c, req)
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
			l.logTerminalBusy(c.viewer, req.Operation, err.Error())
		}
		if code == terminal.CodeInputStateUnknown {
			receipt.Status = "unknown"
		}
		var refusal *terminals.Refusal
		if errors.As(err, &refusal) && refusal.Applied > 0 {
			receipt.Result = map[string]any{"applied_through": refusal.Applied}
		}
	}
	publicationErr := l.sendTerminalReceipt(ctx, c, receipt)
	if req.Operation == "release_connection" && receipt.Status == "ok" && publicationErr == nil {
		l.terminals.markReleased(c, l.opts.Now())
	}
	isWatchOp := req.Operation == "open" || req.Operation == "read" || req.Operation == "capture"
	if isWatchOp && receipt.Status == "ok" && publicationErr != nil {
		l.closeTerminalConnection(c)
	}
	if isWatchOp && receipt.Status != "ok" {
		l.terminals.cancelPendingWatch(c)
	}
}

func (l *Link) openTerminalConnection(ctx context.Context, svc *terminals.Service, p terminals.Principal, req terminalRequest) {
	key, err := parseConnectionKey(req)
	if err != nil {
		return
	}
	preCode := ""
	var old *terminalConnection
	if req.Operation == "rekey_connection" {
		old, preCode = l.terminalRekeySource(p.Device, req)
	}
	c := &terminalConnection{viewer: p.Device, id: req.Connection, keyID: req.KeyID, key: key,
		expires: l.opts.Now().Add(CloudTerminalKeySecondsLimit * time.Second), receipts: map[string][]byte{},
		unconfirmedDeadline: l.opts.Now().Add(CloudTerminalUnconfirmedSecondsLimit * time.Second),
		rekeyPending:        req.Operation == "rekey_connection"}
	preCode = l.applyOpenConnectionBody(p, req, c, preCode)
	if preCode == "" && old != nil {
		l.terminals.copyRekeyTarget(old, c)
	}
	switch verdict, why := l.terminalAuthority(p.Device, false); verdict {
	case TerminalDenied:
		return
	case TerminalUnverified:
		l.logTerminalBusy(p.Device, req.Operation, "access unverified: "+why)
		l.sendTerminalReceipt(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, Status: "refused", Error: string(terminal.CodeBusy)})
		return
	}
	existing, admitted, viewerConnections, total := l.terminals.admitOrExisting(c)
	if existing != nil {
		l.answerExistingOpenConnection(ctx, existing, c, req, preCode)
		return
	}
	if !admitted {
		l.logf("cloud terminal: refused terminal_connections_full op=%s viewer=%s why=connections full: %d of %d for this viewer, %d of %d on this machine",
			terminalStageWord(req.Operation), p.Device, viewerConnections, CloudTerminalViewerConnectionsLimit, total, CloudTerminalConnectionsLimit)
		c.expires = l.opts.Now().Add(CloudTerminalUnconfirmedSecondsLimit * time.Second)
		if l.terminalMetadataAction(ctx, "register", c) == nil {
			l.sendTerminalReceipt(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
				Connection: req.Connection, Operation: req.Operation, Status: "refused", Error: "terminal_connections_full"})
		}
		return
	}
	if l.terminalMetadataAction(ctx, "register", c) != nil {
		l.closeTerminalConnection(c)
		return
	}
	code := l.validateRegisteredConnectionAccess(svc, p, req, preCode)
	if code != "" {
		l.refuseRegisteredTerminal(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, Status: "refused", Error: code})
		return
	}
	if err := l.sendTerminalReceipt(ctx, c, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
		Connection: req.Connection, Operation: req.Operation, Status: "ok", Result: l.connectionResult(c)}); err != nil {
		l.closeTerminalConnection(c)
	}
}

func (l *Link) applyOpenConnectionBody(p terminals.Principal, req terminalRequest, c *terminalConnection, preCode string) string {
	if req.Operation == "open_connection" {
		var body struct {
			FrameDeltaV1 bool `json:"frame_delta_v1"`
		}
		if len(req.Body) == 0 || strictTerminalBody(req.Body, &body) {
			c.frameDeltaV1 = body.FrameDeltaV1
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
	c.frameDeltaV1 = body.FrameDeltaV1
	if body.Carrier == carrierDirect && preCode == "" {
		switch {
		case !l.directEnabled():
			return string(terminal.CodeDirectDisabled)
		case !l.directPeerOpen(p.Device):
			return string(terminal.CodeDirectUnavailable)
		default:
			c.carrier = carrierDirect
			c.directReceipts = body.DirectReceipts
		}
	} else if body.Carrier != "" && preCode == "" {
		return string(terminal.CodeInvalid)
	}
	return preCode
}

func (l *Link) answerExistingOpenConnection(ctx context.Context, old, c *terminalConnection, req terminalRequest, preCode string) {
	if preCode == "" && !old.denied && old.keyID == c.keyID && bytes.Equal(old.key.Bytes(), c.key.Bytes()) {
		l.sendTerminalReceipt(ctx, old, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, Status: "ok", Result: l.connectionResult(old)})
	} else if old.keyID == c.keyID && bytes.Equal(old.key.Bytes(), c.key.Bytes()) {
		l.sendTerminalReceipt(ctx, old, terminalReceipt{V: 1, Type: "terminal_receipt", RequestID: req.RequestID,
			Connection: req.Connection, Operation: req.Operation, Status: "refused", Error: string(terminal.CodeInvalid)})
	}
}

func (l *Link) validateRegisteredConnectionAccess(svc *terminals.Service, p terminals.Principal, req terminalRequest, preCode string) string {
	code := preCode
	if err := l.TerminalViewerAccess(p.Device); terminals.Unverified(err) {
		code = string(terminal.CodeBusy)
		l.logTerminalBusy(p.Device, req.Operation, "access unverified: "+err.Error())
	} else if err != nil {
		code = string(terminal.CodeForbidden)
	} else if svc == nil {
		code = string(terminal.CodeUnsupported)
	} else if err := svc.Allow(p); terminals.Unverified(err) {
		code = string(terminal.CodeBusy)
		l.logTerminalBusy(p.Device, req.Operation, "access unverified: "+err.Error())
	} else if err != nil {
		code = string(terminal.CodeForbidden)
	}
	return code
}

func (l *Link) terminalRekeySource(viewer string, req terminalRequest) (*terminalConnection, string) {
	var body struct {
		OldConnection  string `json:"old_connection"`
		FrameDeltaV1   bool   `json:"frame_delta_v1"`
		Carrier        string `json:"carrier"`
		DirectReceipts bool   `json:"direct_receipts"`
	}
	if !strictTerminalBody(req.Body, &body) || !validConnection(body.OldConnection) || body.OldConnection == req.Connection {
		return nil, string(terminal.CodeInvalid)
	}
	old := l.getTerminalConnection(viewer, body.OldConnection)
	if old == nil || !l.terminals.rekeySourceValid(old, l.opts.Now()) {
		return nil, string(terminal.CodeInvalid)
	}
	return old, ""
}

func (l *Link) connectionResult(c *terminalConnection) any {
	result := map[string]any{"connection": c.id, "key_id": c.keyID,
		"expires_at": float64(c.expires.UnixMilli()) / 1000, "machine_incarnation": l.machineIncarnation}
	if c.frameDeltaV1 {
		result["frame_delta_v1"] = true
	}
	if c.carrier == carrierDirect {
		result["carrier"] = carrierDirect
		if c.directReceipts {
			result["direct_receipts"] = true
		}
	}
	return result
}

func (l *Link) getTerminalConnection(viewer, connection string) *terminalConnection {
	live, expired := l.terminals.get(viewer, connection, l.opts.Now())
	if expired != nil {
		l.retireTerminalConnection(expired)
	}
	return live
}

// terminalConnectionGone drops only this relay registration, including a list-only connection
// whose browser disappeared. The terminal service and its host process remain untouched.
func (l *Link) terminalConnectionGone(viewer, connection string) {
	if c := l.terminals.lookup(viewer, connection); c != nil {
		l.dropTerminalConnection(c, false)
	}
}

func (l *Link) closeTerminalConnection(c *terminalConnection) {
	l.dropTerminalConnection(c, true)
}

func (l *Link) dropTerminalConnection(c *terminalConnection, retireRelay bool) {
	if l.terminals.drop(c) {
		if retireRelay {
			l.retireTerminalConnection(c)
		}
		l.directOwnerRetired(c)
	}
}

func (l *Link) retireTerminalConnection(c *terminalConnection) {
	if l.transport == nil && l.terminals.metadata == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := l.terminalMetadataAction(ctx, "retire", c); err != nil {
			l.logf("cloud terminal: relay retirement failed viewer=%s connection=%s: %v", c.viewer, c.id, err)
		}
	}()
}

func (l *Link) terminalReceipt(c *terminalConnection, requestID string) []byte {
	return l.terminals.receipt(c, requestID)
}

func (l *Link) sendTerminalReceipt(ctx context.Context, c *terminalConnection, receipt terminalReceipt) error {
	return l.sendTerminalReceiptAttempt(ctx, c, receipt, 0)
}

// sendTerminalReceiptAttempt publishes a receipt; attempt counts the times
// the relay already refused this one with rate_limited.
func (l *Link) sendTerminalReceiptAttempt(ctx context.Context, c *terminalConnection, receipt terminalReceipt, attempt int) error {
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if l.sendDirectReceipt(c, receipt, data) {
		return nil
	}
	if l.relay == nil {
		return ErrRelayNotReady
	}
	l.terminals.mu.Lock()
	seq, err := l.relay.PublishTracked(ctx, Outbound{Channel: terminalReceiptChannel(l.identity.MachineID, c),
		Class: string(domaincloud.ClassCtl), Payload: data, Key: c.key, KeyID: c.keyID})
	now := l.opts.Now()
	if err == nil && receipt.Status == "ok" && (receipt.Operation == "open" || receipt.Operation == "read" || receipt.Operation == "capture") && c.watchReady != nil {
		c.watchReceiptPending = true
		c.watchReceiptSeq = seq
		c.watchReceiptDeadline = now.Add(CloudTerminalUnconfirmedSecondsLimit * time.Second)
	}
	if err == nil && receipt.Status == "ok" && (receipt.Operation == "open" || receipt.Operation == "read" || receipt.Operation == "rekey_connection") {
		c.unconfirmedDeadline = now.Add(CloudTerminalUnconfirmedSecondsLimit * time.Second)
	}
	if err == nil && receipt.Status == "ok" && receipt.Operation == "rekey_connection" && c.rekeyPending {
		c.rekeyReceiptPending = true
		c.rekeyReceiptSeq = seq
	}
	if err == nil && receipt.Status == "ok" && receipt.Operation == "activate_connection" {
		if result, ok := receipt.Result.(map[string]any); ok {
			if oldID, ok := result["retired_connection"].(string); ok {
				c.activateOld = l.terminals.connections[terminalConnectionID(c.viewer, oldID)]
				c.activateReceiptSeq = seq
				c.activateReceiptPending = true
			}
		}
	}
	if err == nil && receipt.Status == "ok" && receipt.Operation == "release_connection" {
		l.terminals.recordRetireAfterReceiptLocked(terminalReceiptSettleID(terminalReceiptChannel(l.identity.MachineID, c), seq), c)
	}
	evicted := l.terminals.rememberReceiptLocked(c, receipt.RequestID, data, now)
	stage := ""
	if err == nil {
		if c.receiptOps == nil {
			c.receiptOps = map[uint64]string{}
		}
		if len(c.receiptOps) < CloudTerminalReceiptsLimit {
			c.receiptOps[seq] = receipt.Operation
		}
		if c.receiptRetries == nil {
			c.receiptRetries = map[uint64]receiptRetry{}
		}
		if len(c.receiptRetries) < CloudTerminalReceiptsLimit {
			c.receiptRetries[seq] = receiptRetry{receipt: receipt, attempt: attempt}
		}
		stage = withRefusalCode(l.terminals.stageLocked(c, "receipt_published", receipt.Operation, receiptStatus(receipt.Status)), receipt)
	}
	l.terminals.mu.Unlock()
	if evicted != "" {
		l.logf("%s", evicted)
	}
	if stage != "" {
		l.logf("%s", stage)
	}
	if err != nil {
		l.logf("cloud terminal: %s receipt was not accepted for delivery: %v", receipt.Operation, err)
	}
	return err
}

var directReceiptOperations = map[string]bool{"input": true, "paste": true, "resize": true, "control": true, "history": true}

func (l *Link) sendDirectReceipt(c *terminalConnection, receipt terminalReceipt, data []byte) bool {
	l.terminals.mu.Lock()
	direct := c.carrier == carrierDirect && c.directReceipts && directReceiptOperations[receipt.Operation] &&
		l.terminals.connections[terminalConnectionID(c.viewer, c.id)] == c
	l.terminals.mu.Unlock()
	if !direct || l.sendDirectEnvelope(c, terminalReceiptChannel(l.identity.MachineID, c), domaincloud.ClassCtl, data) != nil {
		return false
	}
	l.terminals.mu.Lock()
	evicted := l.terminals.rememberReceiptLocked(c, receipt.RequestID, data, l.opts.Now())
	stage := withRefusalCode(l.terminals.stageLocked(c, "receipt_published", receipt.Operation, receiptStatus(receipt.Status)+"_direct"), receipt)
	l.terminals.mu.Unlock()
	if evicted != "" {
		l.logf("%s", evicted)
	}
	if stage != "" {
		l.logf("%s", stage)
	}
	return true
}

var routineStageOutcomes = map[string]bool{"ok": true, "ok_direct": true, "delivered": true}

func (l *Link) logTerminalBusy(viewer, operation, why string) {
	l.logf("cloud terminal: refused terminal_busy op=%s viewer=%s why=%s", terminalStageWord(operation), viewer, why)
}

func (l *Link) logTerminalStage(c *terminalConnection, stage, operation, outcome string) {
	if line := l.terminals.logStage(c, stage, operation, outcome); line != "" {
		l.logf("%s", line)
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

func (l *Link) publishTerminal(ctx context.Context, out Outbound) error {
	if l.relay == nil {
		return ErrRelayNotReady
	}
	return l.relay.Publish(ctx, out)
}

package terminal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"io"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/contract"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

func (s *Service) terminalOperation(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	c *terminalConnection, req terminalRequest) (any, error) {
	if err := s.verifyTerminalOperationScope(p, req); err != nil {
		return nil, err
	}
	id := terminal.ID(req.TerminalID)
	if !operationOmitsTerminalID(req.Operation) && (!id.Valid() || req.TerminalID == "") {
		return nil, terminal.Refuse(terminal.CodeInvalid, "terminal_id is invalid")
	}
	switch req.Operation {
	case "activate_connection":
		return s.terminalOpActivate(p, c, req)
	case "list":
		return s.terminalOpList(ctx, svc, p, req)
	case "open":
		return s.terminalOpOpen(ctx, svc, p, c, req)
	case "read", "capture":
		return s.terminalOpReadOrCapture(ctx, svc, p, c, id, req)
	case "history":
		return s.terminalOpHistory(ctx, svc, p, id, req)
	case "control":
		return s.terminalOpControl(ctx, svc, p, c, id, req)
	case "input", "paste":
		return s.terminalOpInputOrPaste(ctx, svc, p, id, req)
	case "resize":
		return s.terminalOpResize(ctx, svc, p, id, req)
	case "close":
		return s.terminalOpClose(ctx, svc, p, id, req)
	case "renew_connection":
		// The connection key has an absolute ten-minute lifetime. Renewal is
		// an authenticated liveness query, not a way to extend that lifetime.
		return s.connectionResult(c), nil
	case "release_connection":
		return map[string]any{"released": true}, nil
	default:
		return nil, terminal.Refuse(terminal.CodeInvalid, "terminal operation is unknown")
	}
}

func operationOmitsTerminalID(op string) bool {
	switch op {
	case "list", "open", "renew_connection", "activate_connection", "release_connection":
		return true
	default:
		return false
	}
}

func (s *Service) verifyTerminalOperationScope(p terminals.Principal, req terminalRequest) error {
	// Carrier choice does not grant operation authority. The shared service
	// repeats this check after its lane waits; this check also protects custom
	// in-process terminal providers that predate the operation callback.
	effect := req.Operation == "open" || req.Operation == "input" || req.Operation == "paste" ||
		req.Operation == "resize" || req.Operation == "close"
	if req.Operation == "control" {
		var body struct {
			Action string `json:"action"`
		}
		if json.Unmarshal(req.Body, &body) == nil {
			effect = body.Action != ""
		}
	}
	if !effect {
		return nil
	}
	scope, enforced, err := s.host.ViewerScope(p.Device)
	if !enforced {
		return nil
	}
	if err != nil {
		return terminal.Refuse(terminal.CodeForbidden, "the viewer grant cannot be verified")
	}
	if scope != domaincloud.ScopeOperate {
		return terminal.Refuse(terminal.CodeViewerReadOnly, "This device may read, and not send.")
	}
	return nil
}

func (s *Service) terminalOpActivate(p terminals.Principal, c *terminalConnection, req terminalRequest) (any, error) {
	var body struct {
		OldConnection string `json:"old_connection"`
		FirstFrameSeq uint64 `json:"first_frame_seq"`
	}
	if !strictTerminalBody(req.Body, &body) || !validConnection(body.OldConnection) || body.OldConnection == c.id || body.FirstFrameSeq == 0 {
		return nil, refuseWithReason("activation_body", terminal.CodeInvalid, "activation body is invalid")
	}
	old := s.getTerminalConnection(p.Device, body.OldConnection)
	if old == nil {
		return nil, refuseWithReason("activation_old_gone", terminal.CodeInvalid, "old connection is unavailable")
	}
	// Activation moves this viewer's frames and receipts from the old key to the
	// new one; it types nothing. The lease is judged on every input, so it is
	// not asked here.
	s.terminals.mu.Lock()
	reason := ""
	switch {
	case !c.rekeyPending:
		reason = "activation_not_rekeying"
	case !c.terminalID.Valid() || old.terminalID != c.terminalID:
		reason = "activation_other_terminal"
	case c.client == "" || old.client != c.client:
		reason = "activation_other_client"
	case body.FirstFrameSeq > c.frames.publishedSeq:
		reason = "activation_frame_unpublished"
	}
	s.terminals.mu.Unlock()
	if reason != "" {
		return nil, refuseWithReason(reason, terminal.CodeInvalid, "the new connection's terminal, client or frame is unverified")
	}
	if c.probe.carrier == carrierDirect {
		// Before the receipt: settling it closes the old connection, and the
		// peer must not go with it.
		s.direct.moveOwner(p.Device, c.id)
	}
	return map[string]any{"connection": c.id, "retired_connection": old.id}, nil
}

func (s *Service) terminalOpList(ctx context.Context, svc *terminals.Service, p terminals.Principal, req terminalRequest) (any, error) {
	rows, err := svc.List(ctx, p, req.ProjectID)
	if err != nil {
		return nil, err
	}
	out := make([]contract.Terminal, 0, len(rows))
	for _, row := range rows {
		out = append(out, cloudWireTerminal(row, p, req.Client))
	}
	return map[string]any{"terminals": out}, nil
}

func (s *Service) terminalOpOpen(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	c *terminalConnection, req terminalRequest) (any, error) {
	var body struct {
		Cols int `json:"cols"`
		Rows int `json:"rows"`
	}
	if !strictTerminalBody(req.Body, &body) || body.Cols <= 0 || body.Rows <= 0 {
		return nil, terminal.Refuse(terminal.CodeInvalid, "open needs project_id, cols and rows")
	}
	dir, ok := s.host.TerminalProject(ctx, req.ProjectID)
	if !ok {
		return nil, terminal.Refuse(terminal.CodeInvalid, "project_id is unknown")
	}
	t, err := svc.Open(ctx, p, ports.OpenTerminal{ProjectPath: dir, ProjectID: req.ProjectID, Cols: body.Cols, Rows: body.Rows})
	if err != nil {
		return nil, err
	}
	row, err := svc.Find(ctx, p, t.ID)
	if err != nil {
		return nil, err
	}
	if err := s.watchTerminal(ctx, svc, p, c, t.ID, req.Client); err != nil {
		return nil, err
	}
	return cloudWireTerminal(row, p, req.Client), nil
}

func (s *Service) terminalOpReadOrCapture(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	c *terminalConnection, id terminal.ID, req terminalRequest) (any, error) {
	row, err := svc.Find(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if err := s.watchTerminal(ctx, svc, p, c, id, req.Client); err != nil {
		return nil, err
	}
	if req.Operation == "capture" {
		return map[string]any{"terminal_id": req.TerminalID}, nil
	}
	return cloudWireTerminal(row, p, req.Client), nil
}

func (s *Service) terminalOpHistory(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	id terminal.ID, req terminalRequest) (any, error) {
	var body struct {
		Lines int `json:"lines"`
	}
	if len(req.Body) > 0 && !strictTerminalBody(req.Body, &body) {
		return nil, terminal.Refuse(terminal.CodeInvalid, "history body is invalid")
	}
	lines, err := svc.HistoryBounded(ctx, p, id, body.Lines, CloudTerminalHistoryCaptureBytesLimit)
	if err != nil {
		return nil, err
	}
	if lines == nil {
		lines = []string{}
	}
	return boundedCloudHistory(lines, req)
}

func (s *Service) terminalOpControl(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	c *terminalConnection, id terminal.ID, req terminalRequest) (any, error) {
	if req.Client == "" {
		return nil, terminal.Refuse(terminal.CodeInvalid, "control needs client")
	}
	var body struct {
		Action terminals.Action `json:"action"`
	}
	if len(req.Body) > 0 && !strictTerminalBody(req.Body, &body) {
		return nil, terminal.Refuse(terminal.CodeInvalid, "control body is invalid")
	}
	var control terminals.Control
	if body.Action == "" {
		if _, err := svc.Find(ctx, p, id); err != nil {
			return nil, err
		}
		control = svc.Control(id)
	} else {
		var err error
		control, err = svc.SetControl(ctx, p, id, req.Client, body.Action)
		if err != nil {
			return nil, err
		}
	}
	unknown := control.Held && control.Holder.Device == p.Device && control.Client == req.Client && control.Unknown
	if control.Held && control.Holder.Device == p.Device && control.Client == req.Client {
		s.terminals.mu.Lock()
		if s.terminals.connections[terminalConnectionID(c.viewer, c.id)] == c {
			c.client = req.Client
		}
		s.terminals.mu.Unlock()
	}
	return map[string]any{"machine_incarnation": s.machineIncarnation,
		"control": cloudWireControl(control, p, req.Client), "input_state_unknown": unknown}, nil
}

func (s *Service) terminalOpInputOrPaste(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	id terminal.ID, req terminalRequest) (any, error) {
	if req.Client == "" || req.Epoch == 0 || req.Seq == 0 {
		return nil, terminal.Refuse(terminal.CodeInvalid, "input needs client, epoch and seq")
	}
	var body struct {
		Data string `json:"data"`
		Text string `json:"text"`
	}
	if !strictTerminalBody(req.Body, &body) {
		return nil, terminal.Refuse(terminal.CodeInvalid, "input body is invalid")
	}
	var applied uint64
	var dup bool
	var err error
	if req.Operation == "input" {
		data, decodeErr := base64.StdEncoding.DecodeString(body.Data)
		if decodeErr != nil || len(data) == 0 {
			return nil, terminal.Refuse(terminal.CodeInvalid, "input data is invalid")
		}
		applied, dup, err = svc.Input(ctx, p, id, req.Client, req.Epoch, req.Seq, data)
	} else {
		if body.Text == "" {
			return nil, terminal.Refuse(terminal.CodeInvalid, "paste text is empty")
		}
		applied, dup, err = svc.Paste(ctx, p, id, req.Client, req.Epoch, req.Seq, body.Text)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"applied_through": applied, "duplicate": dup}, nil
}

func (s *Service) terminalOpResize(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	id terminal.ID, req terminalRequest) (any, error) {
	var body struct {
		Cols int `json:"cols"`
		Rows int `json:"rows"`
	}
	if !strictTerminalBody(req.Body, &body) || req.Client == "" || req.Epoch == 0 || body.Cols <= 0 || body.Rows <= 0 {
		return nil, terminal.Refuse(terminal.CodeInvalid, "resize body is invalid")
	}
	if err := svc.Resize(ctx, p, id, req.Client, req.Epoch, body.Cols, body.Rows); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *Service) terminalOpClose(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	id terminal.ID, req terminalRequest) (any, error) {
	if req.Client == "" || req.Epoch == 0 {
		return nil, terminal.Refuse(terminal.CodeInvalid, "close needs client and epoch")
	}
	if err := svc.Close(ctx, p, id, req.Client, req.Epoch); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func strictTerminalBody(raw json.RawMessage, out any) bool {
	if len(raw) == 0 {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return false
	}
	return dec.Decode(new(any)) == io.EOF
}

func cloudWireControl(c terminals.Control, viewer terminals.Principal, client string) contract.TerminalControl {
	out := contract.TerminalControl{Held: c.Held, Epoch: int64(c.Epoch)}
	if !c.Held {
		return out
	}
	same := c.Holder.Device == viewer.Device
	name := c.Holder.Name
	if name == "" {
		name = "?"
	}
	out.Holder = &contract.TerminalHolder{Name: name, Local: c.Holder.Local,
		SameDevice: same, SameClient: same && c.Client == client}
	out.ExpiresAt = float64(c.Expires.UnixMilli()) / 1000
	if out.Holder.SameClient {
		out.AppliedThrough = int64(c.Applied)
	}
	return out
}

func cloudWireTerminal(row terminals.Listed, viewer terminals.Principal, client string) contract.Terminal {
	return contract.Terminal{ID: string(row.ID), ProjectID: row.ProjectID, Created: row.Created.Unix(),
		Status: contract.TerminalStatus(row.Status), Cols: int64(row.Cols), Rows: int64(row.Rows),
		Dir: row.Dir, Control: cloudWireControl(row.Control, viewer, client)}
}

func cloudWireFrame(frame terminal.Frame) contract.TerminalFrame {
	lines := frame.Lines
	if lines == nil {
		lines = []string{}
	}
	mouse := contract.TerminalMouseMode(frame.Modes.Mouse)
	if mouse == "" {
		mouse = contract.TerminalMouseMode(terminal.MouseNone)
	}
	return contract.TerminalFrame{Rev: frame.Rev, At: float64(frame.At.UnixMilli()) / 1000,
		Cols: int64(frame.Cols), Rows: int64(frame.Rows), Lines: lines, Dead: frame.Dead,
		Cursor: contract.TerminalCursor{X: int64(frame.Cursor.X), Y: int64(frame.Cursor.Y),
			Visible: frame.Cursor.Visible, Shape: contract.TerminalCursorShape(frame.Cursor.Shape), Blinking: frame.Cursor.Blinking},
		Modes: contract.TerminalModes{AppCursor: frame.Modes.AppCursor, AppKeypad: frame.Modes.AppKeypad,
			Mouse: mouse, MouseSgr: frame.Modes.MouseSGR, Alt: frame.Modes.Alt}}
}

type terminalChangedRow struct {
	Row  int    `json:"row"`
	Line string `json:"line"`
}

// terminalScreenHash commits to the exact UTF-8 line sequence, including empty rows.
func terminalScreenHash(lines []string) (string, bool) {
	if uint64(len(lines)) > uint64(^uint32(0)) {
		return "", false
	}
	h := sha256.New()
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(lines)))
	_, _ = h.Write(size[:])
	for _, line := range lines {
		if uint64(len(line)) > uint64(^uint32(0)) {
			return "", false
		}
		binary.BigEndian.PutUint32(size[:], uint32(len(line)))
		_, _ = h.Write(size[:])
		_, _ = h.Write([]byte(line))
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func terminalDeltaPayload(id terminal.ID, c *terminalConnection, seq uint64, frame terminal.Frame) ([]byte, bool) {
	base := c.frames.base
	if base == nil || !c.frames.deltaV1 || base.Cols != frame.Cols || base.Rows != frame.Rows ||
		base.Modes.Alt != frame.Modes.Alt || len(base.Lines) != len(frame.Lines) || c.frames.baseSeq == 0 ||
		c.frames.baseTerminalID != id ||
		frame.At.Sub(base.At) >= CloudTerminalFrameHeartbeatSecondsLimit*time.Second {
		return nil, false
	}
	hash, ok := terminalScreenHash(frame.Lines)
	if !ok {
		return nil, false
	}
	changed := make([]terminalChangedRow, 0)
	for row, line := range frame.Lines {
		if line != base.Lines[row] {
			changed = append(changed, terminalChangedRow{Row: row, Line: line})
		}
	}
	wire := cloudWireFrame(frame)
	payload, err := json.Marshal(map[string]any{"v": 1, "type": "terminal_frame_delta", "terminal_id": string(id),
		"connection": c.id, "frame_seq": seq, "base_seq": c.frames.baseSeq, "base_rev": base.Rev,
		"captured_at": wire.At, "rev": wire.Rev, "at": wire.At, "cols": wire.Cols, "rows": wire.Rows,
		"dead": wire.Dead, "cursor": wire.Cursor, "modes": wire.Modes,
		"changed_rows": changed, "screen_hash": hash})
	return payload, err == nil
}

func (s *Service) watchTerminal(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	c *terminalConnection, id terminal.ID, client string) error {
	if client == "" {
		s.terminals.mu.Lock()
		if c.terminalID == id {
			client = c.client
		}
		s.terminals.mu.Unlock()
	}
	watch, err := svc.Watch(ctx, p, id, client)
	if err != nil {
		return err
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	s.terminals.mu.Lock()
	if s.terminals.connections[terminalConnectionID(c.viewer, c.id)] != c || c.denied {
		s.terminals.mu.Unlock()
		watch.Stop()
		cancel()
		return context.Canceled
	}
	if c.watchCancel != nil {
		c.watchCancel()
	}
	ready := make(chan struct{})
	c.watchCancel, c.watchReady, c.terminalID, c.client = cancel, ready, id, client
	s.terminals.mu.Unlock()
	go func() {
		defer watch.Stop()
		select {
		case <-ready:
		case <-watchCtx.Done():
			return
		}
		_ = watch.RunWithFrameHeartbeat(watchCtx, CloudTerminalFrameHeartbeatSecondsLimit*time.Second, func(e terminals.Event) error {
			if e.Kind != terminals.EventFrame {
				return nil
			}
			return s.sendTerminalFrame(watchCtx, svc, p, c, id, e.Frame)
		})
	}()
	return nil
}

func (s *Service) sendTerminalFrame(ctx context.Context, svc *terminals.Service, p terminals.Principal,
	c *terminalConnection, id terminal.ID, frame terminal.Frame) error {
	if err := svc.Allow(p); terminals.Unverified(err) {
		return terminals.ErrFrameDeferred
	} else if err != nil {
		s.revokeRegisteredTerminal(ctx, c)
		return err
	}
	s.terminals.mu.Lock()
	if s.terminals.connections[terminalConnectionID(c.viewer, c.id)] != c || c.terminalID != id ||
		!c.expires.After(s.now()) || c.denied {
		s.terminals.mu.Unlock()
		return context.Canceled
	}
	if c.frames.pending {
		s.terminals.mu.Unlock()
		return terminals.ErrFrameDeferred
	}
	c.frames.seq++
	seq := c.frames.seq
	deltaState := terminalConnection{id: c.id, frames: framePipeline{
		deltaV1: c.frames.deltaV1, base: c.frames.base, baseSeq: c.frames.baseSeq, baseTerminalID: c.frames.baseTerminalID,
	}}
	s.terminals.mu.Unlock()
	payload, err := json.Marshal(map[string]any{"v": 1, "type": "terminal_frame",
		"terminal_id": string(id), "connection": c.id, "frame_seq": seq,
		"captured_at": float64(frame.At.UnixMilli()) / 1000, "frame": cloudWireFrame(frame)})
	if err != nil {
		return err
	}
	channel := "term/" + s.host.MachineID() + "/" + c.viewer + "/" + c.id
	if delta, ok := terminalDeltaPayload(id, &deltaState, seq, frame); ok && len(delta) < len(payload) {
		payload = delta
		channel = "termd/" + s.host.MachineID() + "/" + c.viewer + "/" + c.id
	}
	if err := svc.Allow(p); terminals.Unverified(err) {
		return terminals.ErrFrameDeferred
	} else if err != nil {
		s.revokeRegisteredTerminal(ctx, c)
		return err
	}
	return s.publishTerminalFrame(ctx, c, id, seq, channel, payload, frame)
}

func (s *Service) publishTerminalFrame(ctx context.Context, c *terminalConnection, id terminal.ID,
	seq uint64, channel string, payload []byte, frame terminal.Frame) error {
	s.terminals.mu.Lock()
	if s.terminals.connections[terminalConnectionID(c.viewer, c.id)] != c || c.terminalID != id ||
		!c.expires.After(s.now()) || c.denied {
		s.terminals.mu.Unlock()
		return context.Canceled
	}
	if c.frames.pending {
		s.terminals.mu.Unlock()
		return terminals.ErrFrameDeferred
	}
	if c.probe.carrier == carrierDirect {
		candidate := frame
		candidate.Lines = append([]string(nil), frame.Lines...)
		c.frames.pending = true
		c.frames.pendingChannel = carrierDirect
		c.frames.pendingAt = s.now()
		c.frames.candidate = &candidate
		c.frames.candidateSeq = seq
		c.frames.candidateTerminalID = id
		c.frames.publishedSeq = seq
		s.terminals.mu.Unlock()
		if err := s.sendDirectEnvelope(c, channel, domaincloud.ClassStream, payload); err != nil {
			go s.closeTerminalConnection(c)
			return err
		}
		return nil
	}
	if !s.host.HasRelay() {
		s.terminals.mu.Unlock()
		return cloudport.ErrRelayNotReady
	}
	envelopeSeq, err := s.host.PublishTracked(ctx, cloudport.TerminalOutbound{Channel: channel,
		Class: string(domaincloud.ClassStream), Payload: payload, Key: c.key, KeyID: c.keyID})
	if err != nil && strings.HasPrefix(channel, "termd/") {
		payload, _ = json.Marshal(map[string]any{"v": 1, "type": "terminal_frame",
			"terminal_id": string(id), "connection": c.id, "frame_seq": seq,
			"captured_at": float64(frame.At.UnixMilli()) / 1000, "frame": cloudWireFrame(frame)})
		channel = "term/" + s.host.MachineID() + "/" + c.viewer + "/" + c.id
		envelopeSeq, err = s.host.PublishTracked(ctx, cloudport.TerminalOutbound{Channel: channel,
			Class: string(domaincloud.ClassStream), Payload: payload, Key: c.key, KeyID: c.keyID})
	}
	if err == nil {
		c.frames.pending = true
		c.frames.pendingSeq = envelopeSeq
		c.frames.pendingChannel = channel
		candidate := frame
		candidate.Lines = append([]string(nil), frame.Lines...)
		c.frames.candidate = &candidate
		c.frames.candidateSeq = seq
		c.frames.candidateTerminalID = id
		c.frames.publishedSeq = seq
	}
	s.terminals.mu.Unlock()
	return err
}

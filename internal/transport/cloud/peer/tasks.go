package peer

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	peerapp "github.com/sainteye/clawdline/internal/app/agenthandoff"
	peercontract "github.com/sainteye/clawdline/internal/domain/agenthandoff"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

type peerTaskStartFrame struct {
	Type            string `json:"type"`
	SourcePublicKey string `json:"source_public_key,omitempty"`
	peercontract.TaskStartEnvelope
}

type peerTaskProbeFrame struct {
	Type            string                 `json:"type"`
	Probe           peercontract.TaskProbe `json:"probe"`
	SignerPublicKey string                 `json:"signer_public_key,omitempty"`
	SourcePublicKey string                 `json:"source_public_key"`
}

type peerTaskEventFrame struct {
	Type            string `json:"type"`
	SignerPublicKey string `json:"signer_public_key,omitempty"`
	SourcePublicKey string `json:"source_public_key"`
	peercontract.TaskEventEnvelope
}

// TaskStartSubmission is source-side evidence only. A socket write cannot
// establish relay acceptance or target execution.
type TaskStartSubmission struct {
	TaskID           string `json:"task_id"`
	RequestID        string `json:"request_id"`
	RelayAccepted    string `json:"relay_accepted"`
	RelayDelivered   string `json:"relay_delivered"`
	MachineExecution string `json:"machine_execution"`
}

func (s *Service) runTaskNotices(ctx context.Context) {
	if s.runtime == nil || s.hooks.TaskNotice == nil || s.runtime.Snapshot().Keys == nil {
		return
	}
	var st cloudport.PeerStore
	defer func() {
		if st != nil {
			_ = st.Close()
		}
	}()
	ticker := time.NewTicker(s.noticeEvery)
	defer ticker.Stop()
	for {
		if st == nil {
			if opened, err := s.openPeerStore(); err == nil {
				st = opened
			}
		}
		if st != nil {
			s.deliverPendingNotices(ctx, st, true)
			s.deliverPendingNotices(ctx, st, false)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) deliverPendingNotices(ctx context.Context, st cloudport.PeerStore, finishes bool) {
	if ctx.Err() != nil || (finishes && s.hooks.TaskNotice == nil) || (!finishes && s.hooks.TaskMessageNotice == nil) {
		return
	}
	var (
		rows []peercontract.TaskEventRecord
		err  error
	)
	if finishes {
		rows, err = st.PendingTaskFinishes(ctx)
	} else {
		rows, err = st.PendingTaskMessages(ctx)
	}
	if err != nil {
		return
	}
	machineID := s.runtime.Snapshot().Identity.MachineID
	for i, row := range rows {
		if i >= PeerIngressLimit || ctx.Err() != nil {
			return
		}
		owner := row.Event.Recipient.MachineID
		if finishes {
			owner = row.Event.Start.Source.MachineID
		}
		if owner != machineID || !s.taskNoticeAuthorized(ctx, st, row.Event.Start) {
			continue
		}
		noticeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		if finishes {
			err = s.hooks.TaskNotice(noticeCtx, row.Event.Start)
		} else {
			err = s.hooks.TaskMessageNotice(noticeCtx, row.Event)
		}
		cancel()
		if err != nil {
			continue
		}
		if finishes {
			if err := st.MarkTaskFinishNotified(ctx, row.Event); err != nil {
				s.logf("cloud peer task notice: could not record task %s: %v", row.Event.Start.TaskID, err)
			}
		} else if err := st.MarkTaskMessageNotified(ctx, row.Event); err != nil {
			s.logf("cloud peer task message: notice remains pending: %v", err)
		}
	}
}

func (s *Service) taskNoticeAuthorized(ctx context.Context, st cloudport.PeerStore, start peercontract.TaskStart) bool {
	pair, err := st.Pair(ctx, start.PairID)
	return err == nil && pair.TargetSignature != "" && pair.RevokedAt.IsZero() &&
		s.now().Before(pair.ExpiresAt) && s.authorizeTaskStart(ctx, s.runtime.Snapshot().Identity, start, pair) == nil
}

func (s *Service) authorizeTaskStart(ctx context.Context, identity cloudport.Identity,
	start peercontract.TaskStart, pair peercontract.Pair) error {
	api := s.accountClient(identity.APIBase)
	if api == nil {
		return errors.New("peer_authority_unavailable")
	}
	auth, err := api.AuthorizePeerTaskStart(ctx, identity.MachineCredential, start, pair.SourcePublicKey)
	if err != nil || !auth.Authorized || auth.PairID != pair.ID || auth.SourcePublicKey != pair.SourcePublicKey ||
		auth.SourceKeyFingerprint != pair.SourceFingerprint || auth.TargetMachineID != pair.TargetMachineID {
		return errors.New("peer_authority_unavailable")
	}
	return nil
}

func (s *Service) verifyTaskStartAuthority(ctx context.Context, st cloudport.PeerStore,
	identity cloudport.Identity, keys cloudport.KeySource, start peercontract.TaskStart) (peercontract.Pair, domaincloud.DeviceKey, error) {
	pair, err := st.Pair(ctx, start.PairID)
	if err != nil || !s.pairActive(pair, identity.MachineID, start.TargetMachineID) {
		return peercontract.Pair{}, domaincloud.DeviceKey{}, errors.New("peer_pair_inactive")
	}
	key, err := requireSigningKey(keys, pair.SourceFingerprint)
	if err != nil {
		return peercontract.Pair{}, domaincloud.DeviceKey{}, err
	}
	return pair, key, s.authorizeTaskStart(ctx, identity, start, pair)
}

func (s *Service) PublishTaskStart(ctx context.Context, start peercontract.TaskStart, body []byte) (TaskStartSubmission, error) {
	answer := TaskStartSubmission{TaskID: start.TaskID, RequestID: start.RequestID,
		RelayAccepted: "unknown", RelayDelivered: "unknown", MachineExecution: "unknown"}
	snap, ok := s.activeOutbound()
	identity, keys := snap.Identity, snap.Keys
	if !ok || start.Source.MachineID != identity.MachineID {
		return answer, errors.New("peer_task_start_unavailable")
	}
	if err := peercontract.ValidateTaskStart(start, body); err != nil {
		return answer, err
	}
	if err := s.hooks.AdmitTarget(ctx, start.Source.MachineID, start.Source.SessionID, start.Source.ExecutionGeneration); err != nil {
		return answer, err
	}
	st, err := s.openPeerStore()
	if err != nil {
		return answer, err
	}
	defer st.Close()
	if prior, err := st.TaskStartOutbox(ctx, start.TaskID); err == nil {
		if prior.Start != start {
			return answer, errors.New("peer_task_start_outbox_conflict")
		}
		return s.resendTaskStart(ctx, st, snap, prior)
	} else if !errors.Is(err, peercontract.ErrRecordNotFound) {
		return answer, err
	}
	pair, key, err := s.verifyTaskStartAuthority(ctx, st, identity, keys, start)
	if err != nil {
		return answer, err
	}
	private, err := ecdh.X25519().NewPrivateKey(pair.LocalPrivateKey)
	if err != nil {
		return answer, err
	}
	envelope, err := peercontract.SealTaskStart(start, body, pairKeys(pair), private, ed25519.NewKeyFromSeed(key.Seed()))
	if err != nil {
		return answer, err
	}
	frame, err := json.Marshal(struct {
		Type string `json:"type"`
		peercontract.TaskStartEnvelope
	}{Type: "peer_task_start_publish", TaskStartEnvelope: envelope})
	if err != nil {
		return answer, err
	}
	if err := st.SaveTaskStartOutbox(ctx, peercontract.TaskStartOutboxItem{
		Start: start, Frame: frame, RelayAccepted: "unknown", RelayDelivered: "unknown", At: s.now(),
	}); err != nil {
		return answer, err
	}
	transport, err := s.transportForSend(snap.Generation)
	if err != nil {
		return answer, err
	}
	return answer, transport.PublishPeerTaskStart(frame)
}

// RetryTaskStart resends the same signed ciphertext after checking the source
// execution and the pair again. It never creates a second task or request ID.
func (s *Service) RetryTaskStart(ctx context.Context, taskID string) (TaskStartSubmission, error) {
	answer := TaskStartSubmission{TaskID: taskID, RelayAccepted: "unknown", RelayDelivered: "unknown", MachineExecution: "unknown"}
	snap, ok := s.activeOutbound()
	if !ok {
		return answer, errors.New("peer_task_start_unavailable")
	}
	st, err := s.openPeerStore()
	if err != nil {
		return answer, err
	}
	defer st.Close()
	item, err := st.TaskStartOutbox(ctx, taskID)
	if err != nil {
		return answer, err
	}
	return s.resendTaskStart(ctx, st, snap, item)
}

func (s *Service) resendTaskStart(ctx context.Context, st cloudport.PeerStore, snap cloudport.PeerSnapshot,
	item peercontract.TaskStartOutboxItem) (TaskStartSubmission, error) {
	start := item.Start
	answer := TaskStartSubmission{
		TaskID: start.TaskID, RequestID: start.RequestID,
		RelayAccepted: item.RelayAccepted, RelayDelivered: item.RelayDelivered, MachineExecution: "unknown",
	}
	if len(item.Frame) == 0 || start.Source.MachineID != snap.Identity.MachineID {
		return answer, errors.New("peer_task_start_frame_unavailable")
	}
	if err := s.hooks.AdmitTarget(ctx, start.Source.MachineID, start.Source.SessionID, start.Source.ExecutionGeneration); err != nil {
		return answer, err
	}
	if _, _, err := s.verifyTaskStartAuthority(ctx, st, snap.Identity, snap.Keys, start); err != nil {
		return answer, err
	}
	transport, err := s.transportForSend(snap.Generation)
	if err != nil {
		return answer, err
	}
	return answer, transport.PublishPeerTaskStart(item.Frame)
}

func (s *Service) verifyTaskEventAuthority(ctx context.Context, st cloudport.PeerStore,
	identity cloudport.Identity, keys cloudport.KeySource, event peercontract.TaskEvent,
	body []byte, checkOwnership bool) (peercontract.Pair, domaincloud.DeviceKey, error) {
	pair, err := st.Pair(ctx, event.Start.PairID)
	if err != nil || !s.pairActive(pair, event.Start.Source.MachineID, event.Start.TargetMachineID) {
		return peercontract.Pair{}, domaincloud.DeviceKey{}, errors.New("peer_pair_inactive")
	}
	signerFingerprint := pair.TargetFingerprint
	if identity.MachineID == pair.SourceMachineID {
		signerFingerprint = pair.SourceFingerprint
		if checkOwnership {
			start, err := st.TaskStartOutbox(ctx, event.Start.TaskID)
			if err != nil || start.Start != event.Start || start.TargetSessionID != event.Recipient.SessionID ||
				start.TargetGeneration != event.Recipient.ExecutionGeneration {
				return peercontract.Pair{}, domaincloud.DeviceKey{}, errors.New("peer_task_target_unverified")
			}
		}
	} else if checkOwnership {
		task, err := st.RemoteTask(ctx, event.Start.TaskID)
		stateValid := (task.State == "opened" && event.Kind != peercontract.TaskEventFinish) ||
			(event.Kind == peercontract.TaskEventFinish && task.State == "finished" && task.Result == string(body))
		if err != nil || task.Start != event.Start || !stateValid ||
			task.TargetSessionID != event.Sender.SessionID || task.TargetGeneration != event.Sender.ExecutionGeneration {
			return peercontract.Pair{}, domaincloud.DeviceKey{}, errors.New("peer_task_source_unverified")
		}
	}
	key, err := requireSigningKey(keys, signerFingerprint)
	if err != nil {
		return peercontract.Pair{}, domaincloud.DeviceKey{}, err
	}
	return pair, key, s.authorizeTaskStart(ctx, identity, event.Start, pair)
}

// PublishTaskEvent stores the exact sealed frame before writing to the relay.
// The sender's local Session and task ownership are rechecked at every send.
func (s *Service) PublishTaskEvent(ctx context.Context, event peercontract.TaskEvent, body []byte) error {
	snap, ok := s.activeOutbound()
	identity, keys := snap.Identity, snap.Keys
	if !ok || event.Sender.MachineID != identity.MachineID {
		return errors.New("peer_task_event_unavailable")
	}
	if err := peercontract.ValidateTaskEvent(event, body); err != nil {
		return err
	}
	if err := s.hooks.AdmitTarget(ctx, event.Sender.MachineID, event.Sender.SessionID, event.Sender.ExecutionGeneration); err != nil {
		return err
	}
	st, err := s.openPeerStore()
	if err != nil {
		return err
	}
	defer st.Close()
	if prior, err := st.TaskEventByRequest(ctx, event.RequestID); err == nil {
		if prior.Direction != "out" || prior.Event != event {
			return errors.New("peer_task_event_request_conflict")
		}
		if len(prior.Frame) == 0 {
			return errors.New("peer_task_event_outbox_missing")
		}
		if err := s.hooks.AdmitTarget(ctx, prior.Event.Sender.MachineID, prior.Event.Sender.SessionID, prior.Event.Sender.ExecutionGeneration); err != nil {
			return err
		}
		if _, _, err := s.verifyTaskEventAuthority(ctx, st, identity, keys, prior.Event, nil, false); err != nil {
			return err
		}
		transport, err := s.transportForSend(snap.Generation)
		if err != nil {
			return err
		}
		return transport.PublishPeerTaskEvent(prior.Frame)
	} else if !errors.Is(err, peercontract.ErrRecordNotFound) {
		return err
	}
	pair, key, err := s.verifyTaskEventAuthority(ctx, st, identity, keys, event, body, true)
	if err != nil {
		return err
	}
	private, err := ecdh.X25519().NewPrivateKey(pair.LocalPrivateKey)
	if err != nil {
		return err
	}
	envelope, err := peercontract.SealTaskEvent(event, body, pairKeys(pair), private, ed25519.NewKeyFromSeed(key.Seed()))
	if err != nil {
		return err
	}
	frame, err := json.Marshal(struct {
		Type            string `json:"type"`
		SourcePublicKey string `json:"source_public_key"`
		peercontract.TaskEventEnvelope
	}{Type: "peer_task_event_publish", SourcePublicKey: pair.SourcePublicKey, TaskEventEnvelope: envelope})
	if err != nil {
		return err
	}
	if err := st.SaveTaskEvent(ctx, peercontract.TaskEventRecord{
		Event: event, Direction: "out", Frame: frame, RelayDelivered: "unknown", At: s.now(),
	}); err != nil {
		return err
	}
	transport, err := s.transportForSend(snap.Generation)
	if err != nil {
		return err
	}
	return transport.PublishPeerTaskEvent(frame)
}

func (s *Service) receivePeerTaskStart(ctx context.Context, raw []byte) {
	if s.runtime == nil || s.hooks.Receipts == nil || s.hooks.TaskStartOpen == nil {
		return
	}
	snap := s.runtime.Snapshot()
	identity, keys := snap.Identity, snap.Keys
	var frame peerTaskStartFrame
	if keys == nil || snap.Transport == nil || json.Unmarshal(raw, &frame) != nil ||
		frame.Type != "peer_task_start_envelope" || frame.Start.TargetMachineID != identity.MachineID {
		return
	}
	st, err := s.openPeerStore()
	if err != nil {
		return
	}
	defer st.Close()
	pair, err := st.Pair(ctx, frame.Start.PairID)
	if err != nil || !s.pairActive(pair, frame.Start.Source.MachineID, identity.MachineID) {
		return
	}
	signer, private, err := decodePairCrypto(pair.SourcePublicKey, pair.LocalPrivateKey)
	if err != nil {
		return
	}
	body, err := peercontract.OpenTaskStart(frame.TaskStartEnvelope, pairKeys(pair), private, signer)
	if err != nil {
		return
	}
	key, err := requireSigningKey(keys, pair.TargetFingerprint)
	if err != nil {
		return
	}
	challenge, err := peercontract.NewTaskChallenge(frame.Start, ed25519.NewKeyFromSeed(key.Seed()))
	if err != nil {
		return
	}
	transport, err := s.transportForSend(snap.Generation)
	if err != nil || !s.awaitSourceProof(ctx, transport, frame.Start.TaskID, pair.SourcePublicKey, challenge) {
		return
	}
	principal := peercontract.Principal{
		MachineID: pair.SourceMachineID, KeyFingerprint: pair.SourceFingerprint, PairID: pair.ID, MachinePeer: true,
	}
	facts := func(ctx context.Context, start peercontract.TaskStart, p peercontract.Principal) (peercontract.TaskStartFacts, error) {
		answer, err := s.taskStartFacts(ctx, start, p)
		answer.SourceCurrent = err == nil
		return answer, err
	}
	if s.hooks.TaskStartFacts != nil {
		facts = s.hooks.TaskStartFacts
	}
	starter := peerapp.TaskStarter{Receipts: s.hooks.Receipts, Facts: facts, Open: s.hooks.TaskStartOpen, Now: s.now}
	result := starter.Start(ctx, frame.Start, body, principal)
	s.logf("cloud peer task start: task %s machine execution %s code %s", result.TaskID, result.MachineExecution, result.Code)
	if result.Code == "ok" && result.TargetSessionID != "" && result.TargetGeneration != "" {
		openedBody := []byte(`{"state":"opened"}`)
		sum := sha256.Sum256(openedBody)
		event := peercontract.TaskEvent{
			Start: frame.Start, RequestID: "opened-" + frame.Start.TaskID, Kind: peercontract.TaskEventOpened,
			Sender: peercontract.Endpoint{MachineID: identity.MachineID,
				SessionID: result.TargetSessionID, ExecutionGeneration: result.TargetGeneration},
			Recipient: frame.Start.Source, BodyDigest: hex.EncodeToString(sum[:]),
		}
		if err := s.PublishTaskEvent(ctx, event, openedBody); err != nil {
			s.logf("cloud peer task start: opened event for task %s remains pending: %v", frame.Start.TaskID, err)
		}
	}
}

func (s *Service) awaitSourceProof(ctx context.Context, transport cloudport.PeerTransport,
	taskID, sourcePublicKey string, challenge peercontract.TaskProbe) bool {
	reply := make(chan peercontract.TaskProbe, 1)
	s.mu.Lock()
	if len(s.taskPending) >= PeerTaskStartIngressLimit {
		s.mu.Unlock()
		s.logf("cloud peer task start: source proof capacity reached")
		return false
	}
	if _, exists := s.taskPending[taskID]; exists {
		s.mu.Unlock()
		return false
	}
	s.taskPending[taskID] = pendingTaskProof{challenge: challenge, reply: reply}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.taskPending, taskID); s.mu.Unlock() }()
	if publishProbe(transport, challenge, sourcePublicKey) != nil {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(8 * time.Second):
		s.logf("cloud peer task start: source execution proof unavailable for task %s", taskID)
		return false
	case <-reply:
		return true
	}
}

func publishProbe(transport cloudport.PeerTransport, probe peercontract.TaskProbe, sourcePublicKey string) error {
	encoded, err := json.Marshal(struct {
		Type            string                 `json:"type"`
		Probe           peercontract.TaskProbe `json:"probe"`
		SourcePublicKey string                 `json:"source_public_key"`
	}{Type: "peer_task_probe_publish", Probe: probe, SourcePublicKey: sourcePublicKey})
	if err != nil {
		return err
	}
	return transport.PublishPeerTaskProbe(encoded)
}

func (s *Service) taskStartFacts(ctx context.Context, start peercontract.TaskStart,
	principal peercontract.Principal) (peercontract.TaskStartFacts, error) {
	snap := s.runtime.Snapshot()
	identity := snap.Identity
	facts := peercontract.TaskStartFacts{
		LocalMachineID: identity.MachineID, Principal: principal,
		MachineWritesAllowed: snap.AllowCommands, Now: s.now(),
	}
	if snap.Keys == nil {
		return facts, errors.New("peer_task_start_unavailable")
	}
	st, err := s.openPeerStore()
	if err != nil {
		return facts, err
	}
	defer st.Close()
	pair, err := st.Pair(ctx, start.PairID)
	if err != nil {
		if errors.Is(err, peercontract.ErrRecordNotFound) {
			return facts, nil
		}
		return facts, err
	}
	if pair.SourceMachineID != principal.MachineID || pair.SourceFingerprint != principal.KeyFingerprint ||
		!s.pairActive(pair, principal.MachineID, identity.MachineID) {
		return facts, nil
	}
	if err := s.authorizeTaskStart(ctx, identity, start, pair); err != nil {
		return facts, err
	}
	facts.PairActive = true
	if s.hooks.TaskProject != nil {
		_, facts.ProjectAvailable = s.hooks.TaskProject(ctx, start.TargetProjectID)
	}
	return facts, nil
}

func (s *Service) receivePeerTaskProbe(ctx context.Context, raw []byte) {
	if s.runtime == nil || s.hooks.AdmitTarget == nil {
		return
	}
	snap := s.runtime.Snapshot()
	identity, keys := snap.Identity, snap.Keys
	var frame peerTaskProbeFrame
	if keys == nil || snap.Transport == nil || json.Unmarshal(raw, &frame) != nil ||
		frame.Type != "peer_task_probe_envelope" || peercontract.ValidateTaskStartHeader(frame.Probe.Start) != nil {
		return
	}
	start := frame.Probe.Start
	st, err := s.openPeerStore()
	if err != nil {
		return
	}
	defer st.Close()
	pair, err := st.Pair(ctx, start.PairID)
	if err != nil || !s.pairActive(pair, start.Source.MachineID, start.TargetMachineID) ||
		frame.SourcePublicKey != pair.SourcePublicKey {
		return
	}
	sourceSigner, err := base64.StdEncoding.Strict().DecodeString(pair.SourcePublicKey)
	if err != nil || len(sourceSigner) != ed25519.PublicKeySize {
		return
	}
	switch frame.Probe.Kind {
	case peercontract.TaskProbeChallenge:
		if identity.MachineID != pair.SourceMachineID {
			return
		}
		targetSigner, err := base64.StdEncoding.Strict().DecodeString(pair.TargetPublicKey)
		if err != nil || len(targetSigner) != ed25519.PublicKeySize || peercontract.VerifyTaskProbe(frame.Probe, targetSigner) != nil {
			return
		}
		item, err := st.TaskStartOutbox(ctx, start.TaskID)
		if err != nil || item.Start != start ||
			s.hooks.AdmitTarget(ctx, start.Source.MachineID, start.Source.SessionID, start.Source.ExecutionGeneration) != nil ||
			s.authorizeTaskStart(ctx, identity, start, pair) != nil {
			return
		}
		key, err := requireSigningKey(keys, pair.SourceFingerprint)
		if err != nil {
			return
		}
		if proof, err := peercontract.AnswerTaskChallenge(frame.Probe, targetSigner, ed25519.NewKeyFromSeed(key.Seed())); err == nil {
			if transport, err := s.transportForSend(snap.Generation); err == nil {
				_ = publishProbe(transport, proof, pair.SourcePublicKey)
			}
		}
	case peercontract.TaskProbeProof:
		if identity.MachineID != pair.TargetMachineID || peercontract.VerifyTaskProbe(frame.Probe, sourceSigner) != nil {
			return
		}
		s.mu.Lock()
		pending, exists := s.taskPending[start.TaskID]
		s.mu.Unlock()
		if !exists || peercontract.MatchTaskProof(pending.challenge, frame.Probe, sourceSigner) != nil {
			return
		}
		select {
		case pending.reply <- frame.Probe:
		default:
		}
	}
}

func (s *Service) receivePeerTaskEvent(ctx context.Context, raw []byte) {
	if s.runtime == nil {
		return
	}
	snap := s.runtime.Snapshot()
	if snap.Keys == nil {
		return
	}
	identity := snap.Identity
	var frame peerTaskEventFrame
	if json.Unmarshal(raw, &frame) != nil || frame.Type != "peer_task_event_envelope" ||
		peercontract.ValidateTaskEventHeader(frame.Event) != nil || frame.Event.Recipient.MachineID != identity.MachineID {
		return
	}
	event := frame.Event
	st, err := s.openPeerStore()
	if err != nil {
		return
	}
	defer st.Close()
	pair, err := st.Pair(ctx, event.Start.PairID)
	if err != nil || !s.pairActive(pair, event.Start.Source.MachineID, event.Start.TargetMachineID) ||
		frame.SourcePublicKey != pair.SourcePublicKey {
		return
	}
	signerKey := pair.TargetPublicKey
	if event.Sender.MachineID == pair.SourceMachineID {
		signerKey = pair.SourcePublicKey
	}
	signer, private, err := decodePairCrypto(signerKey, pair.LocalPrivateKey)
	if err != nil {
		return
	}
	body, err := peercontract.OpenTaskEvent(frame.TaskEventEnvelope, pairKeys(pair), private, signer)
	if err != nil || s.authorizeTaskStart(ctx, identity, event.Start, pair) != nil {
		return
	}
	if identity.MachineID == pair.SourceMachineID {
		start, err := st.TaskStartOutbox(ctx, event.Start.TaskID)
		if err != nil || start.Start != event.Start {
			return
		}
		if event.Kind == peercontract.TaskEventOpened {
			if st.MarkTaskStartOpened(ctx, event.Start.TaskID, event.Sender.SessionID, event.Sender.ExecutionGeneration) != nil {
				return
			}
		} else if start.TargetSessionID != event.Sender.SessionID || start.TargetGeneration != event.Sender.ExecutionGeneration {
			return
		}
	} else {
		task, err := st.RemoteTask(ctx, event.Start.TaskID)
		if err != nil || task.Start != event.Start || task.State != "opened" ||
			task.TargetSessionID != event.Recipient.SessionID || task.TargetGeneration != event.Recipient.ExecutionGeneration ||
			s.hooks.AdmitTarget == nil || s.hooks.AdmitTarget(ctx, pair.TargetMachineID, event.Recipient.SessionID, event.Recipient.ExecutionGeneration) != nil {
			return
		}
	}
	if err := st.SaveTaskEvent(ctx, peercontract.TaskEventRecord{
		Event: event, Direction: "in", Body: string(body), At: s.now(),
	}); err != nil {
		s.logf("cloud peer task event: task %s event %s could not be saved: %v", event.Start.TaskID, event.RequestID, err)
	}
}

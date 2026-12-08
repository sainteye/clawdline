package peer

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"encoding/json"
	"errors"

	peerapp "github.com/sainteye/clawdline/internal/app/agenthandoff"
	peercontract "github.com/sainteye/clawdline/internal/domain/agenthandoff"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

type peerFrame struct {
	Type            string `json:"type"`
	SourcePublicKey string `json:"source_public_key,omitempty"`
	peercontract.Envelope
}

type peerAck struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
	Status    string `json:"status"`
}

func (s *Service) recordPeerAck(ctx context.Context, raw []byte) {
	s.recordDiscoveryStatus(raw)
	var ack peerAck
	if json.Unmarshal(raw, &ack) != nil || ack.RequestID == "" ||
		(ack.Status != "delivered" && ack.Status != "machine_offline" && ack.Status != "unknown") {
		return
	}
	st, err := s.openPeerStore()
	if err != nil {
		return
	}
	defer st.Close()
	switch ack.Type {
	case "peer_ack":
		if err := st.MarkOutbox(ctx, ack.RequestID, "accepted", ack.Status); err != nil {
			s.logf("cloud peer: could not record ack for %s: %v", ack.RequestID, err)
		}
	case "peer_task_start_ack":
		if item, err := st.TaskStartOutboxByRequest(ctx, ack.RequestID); err != nil {
			s.logf("cloud peer task start: could not find ack request %s: %v", ack.RequestID, err)
		} else if err := st.MarkTaskStartOutbox(ctx, item.Start.TaskID, ack.Status); err != nil {
			s.logf("cloud peer task start: could not record ack for %s: %v", ack.RequestID, err)
		}
	case "peer_task_event_ack":
		if record, err := st.TaskEventByRequest(ctx, ack.RequestID); err == nil && record.Direction == "out" {
			if err := st.MarkTaskEventDelivered(ctx, record.Event, ack.Status); err != nil {
				s.logf("cloud peer task event: could not record ack for %s: %v", ack.RequestID, err)
			}
		}
	}
}

func (s *Service) receivePeer(ctx context.Context, raw []byte) {
	if s.runtime == nil || s.hooks.Receipts == nil || s.hooks.AdmitTarget == nil || s.hooks.Execute == nil {
		return
	}
	identity := s.runtime.Snapshot().Identity
	var frame peerFrame
	if json.Unmarshal(raw, &frame) != nil || frame.Type != "peer_envelope" ||
		frame.Request.Target.MachineID != identity.MachineID {
		return
	}
	st, err := s.openPeerStore()
	if err != nil {
		return
	}
	defer st.Close()
	pair, _, err := peerAuthorityRows(ctx, st, frame.Request.GrantID)
	if err != nil || !s.pairActive(pair, frame.Request.Source.MachineID, identity.MachineID) {
		return
	}
	// The relay hint is deliberately ignored; only the local signed pin supplies the key.
	signer, private, err := decodePairCrypto(pair.SourcePublicKey, pair.LocalPrivateKey)
	if err != nil {
		return
	}
	body, err := peercontract.Open(frame.Envelope, pairKeys(pair), private, signer)
	if err != nil {
		return
	}
	principal := peercontract.Principal{
		MachineID: pair.SourceMachineID, KeyFingerprint: pair.SourceFingerprint, PairID: pair.ID, MachinePeer: true,
	}
	receiver := peerapp.Receiver{Receipts: s.hooks.Receipts, Facts: s.peerFacts, Execute: s.hooks.Execute, Now: s.now}
	result := receiver.Receive(ctx, frame.Request, body, principal)
	s.logf("cloud peer: request %s machine execution %s code %s", result.RequestID, result.MachineExecution, result.Code)
}

// A machine pair is the authority for every current Session on its directed
// edge. Older, Session-specific grants remain readable for in-flight work.
func peerAuthorityRows(ctx context.Context, st cloudport.PeerStore, id string) (peercontract.Pair, *peercontract.PinnedGrant, error) {
	if pair, err := st.Pair(ctx, id); err == nil {
		return pair, nil, nil
	} else if !errors.Is(err, peercontract.ErrRecordNotFound) {
		return peercontract.Pair{}, nil, err
	}
	grant, err := st.Grant(ctx, id)
	if err != nil || !grant.RevokedAt.IsZero() {
		return peercontract.Pair{}, nil, errors.New("peer_grant_denied")
	}
	pair, err := st.Pair(ctx, grant.PairID)
	return pair, &grant, err
}

func (s *Service) authorizePeerRequest(ctx context.Context, identity cloudport.Identity,
	request peercontract.Request, pair peercontract.Pair, targetMachine string) error {
	api := s.accountClient(identity.APIBase)
	if api == nil {
		return errors.New("peer_authority_unavailable")
	}
	auth, err := api.AuthorizePeer(ctx, identity.MachineCredential, request, pair.SourcePublicKey)
	if err != nil || !auth.Authorized || auth.SourcePublicKey != pair.SourcePublicKey ||
		auth.SourceKeyFingerprint != pair.SourceFingerprint ||
		auth.TargetMachineID != targetMachine || auth.GrantID != request.GrantID {
		return errors.New("peer_authority_unavailable")
	}
	return nil
}

func (s *Service) peerFacts(ctx context.Context, request peercontract.Request,
	principal peercontract.Principal) (peercontract.Facts, error) {
	identity := s.runtime.Snapshot().Identity
	st, err := s.openPeerStore()
	if err != nil {
		return peercontract.Facts{}, err
	}
	defer st.Close()
	pair, grant, err := peerAuthorityRows(ctx, st, request.GrantID)
	if err != nil {
		return peercontract.Facts{}, err
	}
	if pair.ID != principal.PairID || pair.SourceFingerprint != principal.KeyFingerprint ||
		pair.SourceMachineID != principal.MachineID || pair.TargetMachineID != identity.MachineID {
		return peercontract.Facts{}, errors.New("peer_pin_mismatch")
	}
	if err := s.authorizePeerRequest(ctx, identity, request, pair, identity.MachineID); err != nil {
		return peercontract.Facts{}, err
	}
	current := s.hooks.AdmitTarget(ctx, request.Target.MachineID,
		request.Target.SessionID, request.Target.ExecutionGeneration) == nil
	return peercontract.Facts{
		LocalMachineID: identity.MachineID, Principal: principal,
		PairActive:    pair.TargetSignature != "" && pair.RevokedAt.IsZero() && s.now().Before(pair.ExpiresAt),
		MachineAccess: grant == nil, GrantReadable: grant != nil,
		Grant: peerGrantFacts(grant), PeerCapability: true, LocalCapability: true,
		MachineWritesAllowed: s.runtime.Snapshot().AllowCommands, TargetCurrent: current, Now: s.now(),
	}, nil
}

func peerGrantFacts(grant *peercontract.PinnedGrant) peercontract.Grant {
	if grant == nil {
		return peercontract.Grant{}
	}
	return peercontract.Grant{
		ID: grant.ID, PairID: grant.PairID, SourceMachineID: grant.Source.MachineID,
		SourceSessionID: grant.Source.SessionID, SourceGeneration: grant.Source.ExecutionGeneration,
		TargetMachineID: grant.Target.MachineID, TargetSessionID: grant.Target.SessionID,
		TargetGeneration: grant.Target.ExecutionGeneration, PeerKeyFingerprint: grant.SourceKeyFingerprint,
		AllowMessage: grant.AllowMessage, AllowHandoff: grant.AllowHandoff,
		Revoked: !grant.RevokedAt.IsZero(), ExpiresAt: grant.ExpiresAt,
	}
}

// PublishPeer signs and encrypts a fixed source and target. The result reports
// only the local write to the relay socket; it makes no execution claim.
func (s *Service) PublishPeer(ctx context.Context, request peercontract.Request, body []byte) (peerapp.Result, error) {
	answer := peerapp.Result{
		RequestID: request.RequestID, MachineExecution: "unknown", RelayAccepted: "unknown",
		RelayDelivered: "unknown", SessionDelivered: "unknown", AgentObserved: "unknown", AgentAcknowledged: "unknown",
	}
	snap, ok := s.activeOutbound()
	identity, keys := snap.Identity, snap.Keys
	if !ok || request.Source.MachineID != identity.MachineID || len(body) == 0 || len(body) > peercontract.MaxBodyBytes {
		return answer, errors.New("peer_send_unavailable")
	}
	if err := peercontract.Validate(request, body); err != nil {
		return answer, err
	}
	if err := s.hooks.AdmitTarget(ctx, request.Source.MachineID, request.Source.SessionID, request.Source.ExecutionGeneration); err != nil {
		return answer, err
	}
	st, err := s.openPeerStore()
	if err != nil {
		return answer, err
	}
	defer st.Close()
	pair, grant, err := peerAuthorityRows(ctx, st, request.GrantID)
	if grant != nil && (!s.now().Before(grant.ExpiresAt) || grant.Source != request.Source || grant.Target != request.Target ||
		(request.Kind == peercontract.Message && !grant.AllowMessage) || (request.Kind == peercontract.Handoff && !grant.AllowHandoff)) {
		return answer, errors.New("peer_grant_denied")
	}
	if err != nil || !s.pairActive(pair, identity.MachineID, request.Target.MachineID) ||
		(grant != nil && (grant.SourceKeyFingerprint != pair.SourceFingerprint || grant.ExpiresAt.After(pair.ExpiresAt))) {
		return answer, errors.New("peer_pair_inactive")
	}
	key, err := requireSigningKey(keys, pair.SourceFingerprint)
	if err != nil {
		return answer, err
	}
	if err := s.authorizePeerRequest(ctx, identity, request, pair, request.Target.MachineID); err != nil {
		return answer, err
	}
	private, err := ecdh.X25519().NewPrivateKey(pair.LocalPrivateKey)
	if err != nil {
		return answer, err
	}
	envelope, err := peercontract.Seal(request, body, pairKeys(pair), private, ed25519.NewKeyFromSeed(key.Seed()))
	if err != nil {
		return answer, err
	}
	frame, err := json.Marshal(struct {
		Type string `json:"type"`
		peercontract.Envelope
	}{Type: "peer_publish", Envelope: envelope})
	if err != nil {
		return answer, err
	}
	if err := st.SaveOutbox(ctx, peercontract.OutboxItem{
		Request: request, RelayAccepted: "unknown", RelayDelivered: "unknown", At: s.now(),
	}); err != nil {
		return answer, err
	}
	transport, err := s.transportForSend(snap.Generation)
	if err != nil {
		return answer, err
	}
	return answer, transport.PublishPeer(frame)
}

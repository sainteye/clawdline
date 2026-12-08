package peer

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	peercontract "github.com/sainteye/clawdline/internal/domain/agenthandoff"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

const DiscoveryReplyLimit = 1

type discoveryFrame struct {
	Type string `json:"type"`
	peercontract.DiscoveryEnvelope
}

// InspectPeer reads current inventory through the machine pair, without a
// viewer identity and without starting a target Session.
func (s *Service) InspectPeer(ctx context.Context, source peercontract.Endpoint, machine, pairID string) ([]byte, error) {
	if s.hooks.AdmitTarget == nil || s.hooks.AdmitTarget(ctx, source.MachineID, source.SessionID, source.ExecutionGeneration) != nil {
		return nil, errors.New("remote_source_unverified")
	}
	nonce := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	body := []byte(`{"kind":"inventory"}`)
	sum := sha256.Sum256(body)
	query := peercontract.Discovery{
		RequestID: hex.EncodeToString(nonce), Source: source,
		TargetMachineID: machine, PairID: pairID, BodyDigest: hex.EncodeToString(sum[:]),
	}
	if peercontract.ValidateDiscovery(query, body) != nil {
		return nil, errors.New("remote_discovery_invalid")
	}
	pending := pendingDiscovery{query: query, reply: make(chan []byte, DiscoveryReplyLimit)}
	s.mu.Lock()
	if s.discovery == nil {
		s.discovery = make(map[string]pendingDiscovery)
	}
	if len(s.discovery) >= PeerIngressLimit {
		s.mu.Unlock()
		return nil, errors.New("remote_discovery_busy")
	}
	s.discovery[query.RequestID] = pending
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.discovery, query.RequestID); s.mu.Unlock() }()
	if err := s.publishDiscovery(ctx, query, body); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, errors.New("remote_discovery_timeout")
	case reply := <-pending.reply:
		if s.hooks.AdmitTarget(ctx, source.MachineID, source.SessionID, source.ExecutionGeneration) != nil {
			return nil, errors.New("remote_source_unverified")
		}
		return reply, nil
	}
}

func (s *Service) discoveryPair(ctx context.Context, query peercontract.Discovery) (peercontract.Pair, cloudport.PeerSnapshot, error) {
	if s.runtime == nil {
		return peercontract.Pair{}, cloudport.PeerSnapshot{}, errors.New("remote_discovery_unavailable")
	}
	snap := s.runtime.Snapshot()
	if snap.Keys == nil || snap.Transport == nil || !snap.AllowCommands {
		return peercontract.Pair{}, cloudport.PeerSnapshot{}, errors.New("remote_discovery_unavailable")
	}
	identity := snap.Identity
	st, err := s.openPeerStore()
	if err != nil {
		return peercontract.Pair{}, cloudport.PeerSnapshot{}, err
	}
	defer st.Close()
	pair, err := st.Pair(ctx, query.PairID)
	if err != nil || !s.pairActive(pair, query.Source.MachineID, query.TargetMachineID) ||
		(identity.MachineID != pair.SourceMachineID && identity.MachineID != pair.TargetMachineID) {
		return peercontract.Pair{}, cloudport.PeerSnapshot{}, errors.New("remote_pair_inactive")
	}
	api := s.accountClient(identity.APIBase)
	if api == nil {
		return peercontract.Pair{}, cloudport.PeerSnapshot{}, errors.New("remote_authority_unavailable")
	}
	live, err := api.GetPeerPair(ctx, identity.MachineCredential, pair.ID)
	if err != nil {
		return peercontract.Pair{}, cloudport.PeerSnapshot{}, errors.New("remote_authority_unavailable")
	}
	expires, expiryErr := time.Parse(time.RFC3339Nano, live.ExpiresAt)
	if expiryErr != nil || !s.now().Before(expires) || live.PairID != pair.ID ||
		live.SourceMachineID != pair.SourceMachineID || live.TargetMachineID != pair.TargetMachineID ||
		live.SourcePublicKey != pair.SourcePublicKey || live.TargetPublicKey != pair.TargetPublicKey ||
		live.SourceKeyFingerprint != pair.SourceFingerprint || live.TargetKeyFingerprint != pair.TargetFingerprint ||
		live.AcceptedAt == nil || live.RevokedAt != nil || live.TargetAcceptSignature == nil ||
		*live.TargetAcceptSignature != pair.TargetSignature || live.SourceOfferSignature != pair.SourceSignature {
		return peercontract.Pair{}, cloudport.PeerSnapshot{}, errors.New("remote_pair_inactive")
	}
	return pair, snap, nil
}

func (s *Service) publishDiscovery(ctx context.Context, query peercontract.Discovery, body []byte) error {
	pair, snap, err := s.discoveryPair(ctx, query)
	if err != nil {
		return err
	}
	expected, wantFP := pair.SourceMachineID, pair.SourceFingerprint
	if query.Reply {
		expected, wantFP = pair.TargetMachineID, pair.TargetFingerprint
	}
	key, err := requireSigningKey(snap.Keys, wantFP)
	if err != nil || snap.Identity.MachineID != expected {
		return errors.New("remote_signer_changed")
	}
	private, err := ecdh.X25519().NewPrivateKey(pair.LocalPrivateKey)
	if err != nil {
		return err
	}
	envelope, err := peercontract.SealDiscovery(query, body, pairKeys(pair), private, ed25519.NewKeyFromSeed(key.Seed()))
	if err != nil {
		return err
	}
	frame, err := json.Marshal(discoveryFrame{Type: "peer_discovery_publish", DiscoveryEnvelope: envelope})
	if err != nil {
		return err
	}
	transport, err := s.transportForSend(snap.Generation)
	if err != nil {
		return err
	}
	return transport.PublishPeerDiscovery(frame)
}

func (s *Service) receiveDiscovery(ctx context.Context, raw []byte) {
	if s.runtime == nil {
		return
	}
	var frame discoveryFrame
	if json.Unmarshal(raw, &frame) != nil || frame.Type != "peer_discovery_envelope" {
		return
	}
	query := frame.Query
	expected := query.TargetMachineID
	if query.Reply {
		expected = query.Source.MachineID
	}
	if s.runtime.Snapshot().Identity.MachineID != expected {
		return
	}
	pair, _, err := s.discoveryPair(ctx, query)
	if err != nil {
		return
	}
	public := pair.SourcePublicKey
	if query.Reply {
		public = pair.TargetPublicKey
	}
	signer, private, err := decodePairCrypto(public, pair.LocalPrivateKey)
	if err != nil {
		return
	}
	body, err := peercontract.OpenDiscovery(frame.DiscoveryEnvelope, pairKeys(pair), private, signer)
	if err != nil {
		return
	}
	if query.Reply {
		s.mu.Lock()
		pending, found := s.discovery[query.RequestID]
		s.mu.Unlock()
		want := query
		want.Reply, want.BodyDigest = false, pending.query.BodyDigest
		if !found || want != pending.query {
			return
		}
		select {
		case pending.reply <- body:
		default:
		}
		return
	}
	if string(body) != `{"kind":"inventory"}` || s.hooks.Inventory == nil {
		return
	}
	reply, err := s.hooks.Inventory(ctx)
	if err != nil {
		reply, _ = json.Marshal(map[string]string{"error": "remote_inventory_unavailable"})
	}
	if len(reply) == 0 || len(reply) > peercontract.MaxBodyBytes {
		reply = []byte(`{"error":"remote_inventory_too_large"}`)
	}
	sum := sha256.Sum256(reply)
	query.Reply, query.BodyDigest = true, hex.EncodeToString(sum[:])
	if err := s.publishDiscovery(ctx, query, reply); err != nil {
		s.logf("cloud peer discovery: reply refused: %v", err)
	}
}

func (s *Service) recordDiscoveryStatus(raw []byte) {
	var status struct {
		Type      string `json:"type"`
		RequestID string `json:"request_id"`
		Status    string `json:"status"`
		Code      string `json:"code"`
	}
	if json.Unmarshal(raw, &status) != nil {
		return
	}
	code := ""
	if status.Type == "peer_discovery_ack" && status.Status == "machine_offline" {
		code = "remote_machine_offline"
	} else if status.Type == "peer_discovery_error" {
		code = status.Code
	}
	if code == "" {
		return
	}
	s.mu.Lock()
	pending, found := s.discovery[status.RequestID]
	s.mu.Unlock()
	if !found {
		return
	}
	body, _ := json.Marshal(map[string]string{"error": code})
	select {
	case pending.reply <- body:
	default:
	}
}

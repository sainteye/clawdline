package terminal

// The viewer's shared direct carrier (docs/cloud-terminal-wire.md, Session
// reads on the carrier).
//
// `direct.go` opens a data channel for a terminal connection. This file opens
// the same channel for a viewer that has no terminal at all, so that a phone
// reading a transcript gets the local network instead of a round trip to San
// Jose, and so that a terminal opened later borrows that one channel rather
// than negotiating a second (the machine allows one peer per viewer).
//
// Two things are deliberately not here. There is no new relay channel: the
// offer is an ordinary signed `termi` request, which only this machine
// receives, and the answer is an ordinary read answer on the machine's reply
// channel, which the page already reads `sessions.list` from. And there is no
// new authority: the offer is admitted by exactly the terminal's rules, and
// every read that then arrives on the channel is authorized again, one read at
// a time, by the same `read_transcript` check as a read off the relay.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"strings"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/terminals"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

// carrierOfferOperation is the `termi` operation that opens a carrier.
const carrierOfferOperation = "carrier_offer"

// carrierAnswerAAD binds a sealed answer SDP to the offer it answers.
const carrierAnswerAAD = "clawdline-direct-answer-v1/"

// carrierOfferBody is the one field a `carrier_offer` carries.
//
// The offer SDP is in the clear inside the envelope. Nobody but this machine
// receives a `termi` envelope, and its plaintext is already sealed under the
// account content key — a second seal would hide the viewer's addresses from
// the one reader allowed to have them. The **answer** is sealed again, because
// it travels on a channel every device of the account may read and it carries
// this machine's own addresses, which the relay has never seen.
type carrierOfferBody struct {
	SDP string `json:"sdp"`
}

// handleCarrierOffer answers a `carrier_offer` off the terminal lane.
//
// Gathering candidates takes a round trip to a STUN server, so the answer is
// made on a goroutine of its own: a read waiting in the ordinary Cloud queue
// must not wait behind it, and neither must someone typing into a terminal.
func (s *Service) handleCarrierOffer(ctx context.Context, svc *terminals.Service, p terminals.Principal, req terminalRequest) {
	viewer := p.Device
	refuse := func(err error) {
		code, known := terminal.CodeOf(err)
		if !known {
			code = terminal.CodeUnreachable
		}
		if code == terminal.CodeBusy {
			s.logTerminalBusy(viewer, req.Operation, err.Error())
		}
		status := 503
		switch code {
		case terminal.CodeForbidden:
			status = 403
		case terminal.CodeInvalid:
			status = 400
		}
		s.publishCarrierAnswer(ctx, req.RequestID, nil, status, string(code))
	}
	key, err := parseConnectionKey(req)
	if err != nil {
		refuse(err)
		return
	}
	var body carrierOfferBody
	if !strictTerminalBody(req.Body, &body) || body.SDP == "" || len(body.SDP) > CloudTerminalDirectSDPBytesLimit {
		refuse(terminal.Refuse(terminal.CodeInvalid, "the carrier offer is not an SDP"))
		return
	}
	if err := svc.Allow(p); terminals.Unverified(err) {
		refuse(err) // terminal_busy: the page stays on the relay and may offer again
		return
	} else if err != nil {
		refuse(terminal.Refuse(terminal.CodeForbidden, "this device may not open a direct carrier to this machine"))
		return
	}
	if hasContentEpoch, _ := s.host.UseContentKey(func(domaincloud.ContentKeyState) error { return nil }); hasContentEpoch && s.host.CarrierPairingRequired(viewer) {
		s.logf("cloud: carrier offer refused: code=machine_pairing_required sender=%s", viewer)
		s.publishCarrierAnswer(ctx, req.RequestID, nil, 403, "machine_pairing_required")
		return
	}
	_, gen := s.currentRun()
	previous, err := s.reserveDirectOffer(viewer, true, gen)
	if err != nil {
		refuse(err)
		return
	}
	// A channel that died without this machine hearing it must still be
	// replaceable. The reservation above is already in place, so neither
	// closing the old channel nor another offer can take its slot.
	if previous != nil {
		s.closeDirectPeer(previous, "its viewer offered a new carrier")
	}
	if !s.spawnRunTask(gen, func(runCtx context.Context, runGen uint64) {
		answer, err := s.answerDirectOffer(runCtx, runGen, viewer, "", true, req.Connection, body.SDP)
		if err != nil {
			s.direct.releaseReservation(viewer, runGen)
			if runCtx.Err() == nil {
				refuse(err)
			}
			return
		}
		peer := s.direct.peer(viewer)
		sealed, err := sealCarrierAnswer(key, req.Connection, answer)
		if err != nil {
			if peer != nil {
				s.closeDirectPeer(peer, "the carrier answer could not be sealed")
			}
			if runCtx.Err() == nil {
				refuse(terminal.Refuse(terminal.CodeUnreachable, "the carrier answer could not be sealed"))
			}
			return
		}
		// `direct_receipts` is the same offer the terminal's own `direct_offer`
		// makes: a terminal that borrows this carrier may ask for its everyday
		// receipts on the channel rather than the relay.
		if s.publishCarrierAnswer(runCtx, req.RequestID,
			map[string]any{"carrier": req.Connection, "sdp_sealed": sealed, "direct_receipts": true, "direct_local_network": s.host.DirectLocalNetworkEnabled()},
			200, "") != nil {
			if peer != nil {
				s.closeDirectPeer(peer, "the carrier answer could not be sent")
			}
			return
		}
		s.directAnswerSent(viewer)
	}) {
		s.direct.releaseReservation(viewer, gen)
	}
}

// publishCarrierAnswer puts one carrier answer on this machine's reply channel
// in the exact shape of every other read answer, so the page's existing read
// machinery settles it without a new rule (`cloudops.Bridge.contentReadAnswer`).
func (s *Service) publishCarrierAnswer(ctx context.Context, request string, body map[string]any, status int, code string) error {
	if !s.host.HasRelay() {
		return cloudport.ErrRelayNotReady
	}
	answer := map[string]any{
		"read":       "read:" + request,
		"status":     status,
		"machine_id": s.host.MachineID(),
		"session_id": cloudops.MachineReplySession,
	}
	if code != "" {
		answer["error"] = map[string]any{"code": code,
			"message": "This machine could not open a direct carrier for this device."}
	} else {
		answer["body"] = body
	}
	payload, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	channel := answerChannel(s.host.MachineID(), cloudops.MachineReplySession)
	if err := domaincloud.ProducibleChannel(channel); err != nil {
		return err
	}
	err = s.host.Publish(ctx, cloudport.TerminalOutbound{Channel: channel, Class: string(domaincloud.ClassStream),
		Payload: payload, Headroom: true,
		Reply: cloudport.TerminalReply{Name: "read:" + request, Status: status, Code: code}})
	if err != nil {
		s.logf("cloud carrier: a carrier answer was not delivered: %v", err)
	}
	return err
}

// sealCarrierAnswer seals the machine's answer SDP under the key the viewer
// minted for it. The output is base64 of nonce||ciphertext, which is the shape
// the offer uses in the other direction (`openDirectOffer`).
func sealCarrierAnswer(key domaincloud.ContentKey, connection, sdp string) (string, error) {
	block, err := aes.NewCipher(key.Bytes())
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, nonce, []byte(sdp), []byte(carrierAnswerAAD+connection))
	return base64.StdEncoding.EncodeToString(append(nonce, sealed...)), nil
}

func answerChannel(machine, session string) string {
	return "t/" + machine + "/" + session
}

// sendCarrierEnvelope seals one Session answer for a viewer's carrier and
// writes it to the data channel. This is `Relay.Direct`.
//
// The answer is sealed under the account content key, exactly as the relay
// would seal it, so the page opens it with the key it already holds. What is
// the carrier's own is the envelope sequence: the browser reads a sender's
// sequence as strictly increasing, and an answer that travelled the short way
// must not be able to sit in front of a relay answer's number.
func (s *Service) SendCarrierEnvelope(viewer, channel string, class domaincloud.Class, payload []byte) error {
	used, err := s.host.UseContentKey(func(state domaincloud.ContentKeyState) error {
		return s.sendCarrierAtEpoch(viewer, channel, class, payload, state.Key, state.KeyID, true)
	})
	if used {
		return err
	}
	_, secret, keyID, ok := s.host.SealCarrierMaterial()
	if !ok {
		return cloudport.ErrNoDirectCarrier
	}
	return s.sendCarrierAtEpoch(viewer, channel, class, payload, secret, keyID, false)
}

func (s *Service) sendCarrierAtEpoch(viewer, channel string, class domaincloud.Class, payload []byte, key domaincloud.ContentKey, keyID string, hasContentEpoch bool) error {
	if !strings.HasPrefix(channel, "t/") {
		// Only a read's answer travels this way. A status row or an
		// orchestrator snapshot is the relay's retained value, and moving one
		// here would leave a reconnecting page realigning from a row this
		// machine never published there.
		return cloudport.ErrNoDirectCarrier
	}
	peer := s.direct.peer(viewer)
	signer, ok := s.host.SealSigner()
	if peer == nil || !ok {
		return cloudport.ErrNoDirectCarrier
	}
	peer.carrierSendMu.Lock()
	defer peer.carrierSendMu.Unlock()

	peer.mu.Lock()
	open := peer.open && !peer.closed
	peer.mu.Unlock()
	if !open {
		return cloudport.ErrNoDirectCarrier
	}

	pairingRequired := hasContentEpoch && s.host.CarrierPairingRequired(viewer)
	peer.mu.Lock()
	if !peer.open || peer.closed {
		peer.mu.Unlock()
		return cloudport.ErrNoDirectCarrier
	}
	// This DTLS channel was authenticated by the signed carrier offer/answer.
	// A fixed refusal carries no content or authority and needs no content key.
	if pairingRequired {
		dc := peer.dc
		peer.mu.Unlock()
		peer.sendMu.Lock()
		err := dc.SendText(`{"t":"read_error","code":"machine_pairing_required"}`)
		peer.sendMu.Unlock()
		s.logf("cloud: carrier read refused: code=machine_pairing_required sender=%s control_delivered=%t", viewer, err == nil)
		return domaincloud.ErrRekey
	}
	peer.mu.Unlock()

	peer.carrierSeq++
	envelope, err := domaincloud.Seal(payload, domaincloud.SealParams{
		Ch: channel, Seq: peer.carrierSeq, Ts: uint64(s.now().UnixMilli()), Class: class,
		KeyID: keyID, Sender: s.host.MachineID(), Key: key, Signer: signer,
	})
	if err != nil {
		return err
	}
	sealed, err := envelope.CanonicalJSON()
	if err != nil {
		return err
	}
	data, err := json.Marshal(directMessage{T: "env", E: sealed})
	if err != nil {
		return err
	}
	return peer.sendWithinEpoch(data)
}

// mirrorStatusRow puts one Session row this machine has just published on
// every open carrier as well. This is `Relay.MirrorStatus`.
//
// It sends the very envelope the relay will deliver — same channel, same
// sequence, same seal — rather than resealing it per peer the way an answer is
// resealed. The browser orders a row against this machine's other rows by that
// number, so a carrier number would make a current row look older than the
// list it belongs to. The carrier is a second road for the envelope, not a
// second numbering, and the page accepts it from either road.
//
// Measured on 2026-10-11: the relay publish of `s/<machine>/<session>` settled
// `fanout=0` — no device was subscribed — while the page that wanted that row
// was spending a relay round trip and one of its eight subscription channels
// to ask for it. Nothing is spooled here and nothing is retried: a data
// channel either delivers the row or is gone, and the page that loses one is
// the page that goes back to the relay for it.
func (s *Service) MirrorStatusRow(channel string, sealed []byte) {
	data, err := json.Marshal(directMessage{T: "env", E: sealed})
	if err != nil {
		return
	}
	for _, peer := range s.direct.snapshotPeers(false) {
		// A channel that will not take it is not a failure of this publish:
		// the row is on the relay, where that page reads it.
		_ = peer.sendWithinEpoch(data)
	}
}

// sweepDirectCarriers closes a carrier whose viewer this machine or the
// account has thrown out. It is defence in depth rather than the gate: every
// read on a carrier is authorized by itself, so a revoked device reading one
// is refused whether or not its channel is still up. What this adds is that
// the channel does not stay up.
//
// "Cannot tell right now" closes nothing. The roster being unreadable is not a
// revocation, and tearing down a working channel over it would move every read
// back onto the relay for as long as the account API is unreachable.
func (s *Service) sweepDirectCarriers() {
	for _, peer := range s.direct.snapshotPeers(true) {
		if verdict, why := s.host.TerminalAuthority(peer.viewer, true); verdict == cloudport.TerminalDenied {
			s.closeDirectPeer(peer, "the carrier's device may no longer read this machine: "+why)
		}
	}
}

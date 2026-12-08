package enrollment

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

const RawRekeyIntervalSecondsLimit = 2

// RekeyController orders key disclosure, final pairing pins, content-key
// revocations, and raw rekey answers without touching adapters directly.
type RekeyController struct {
	Host           cloudport.RekeyHost
	RosterDeadline time.Duration
	Mu             sync.Mutex
	Generation     atomic.Uint64

	admission sync.Mutex
	last      time.Time
}

func (c *RekeyController) ResumeRevocation(r domaincloud.RevocationIntent) error {
	keys, pinned, epoch := c.Host.Keys(), c.Host.Pinned(), c.Host.ContentEpoch()
	recoverRotation := func() (domaincloud.ContentKeyState, error) {
		if _, err := pinned.Revoke(r.Viewer, c.Host.Now()); err != nil {
			return domaincloud.ContentKeyState{}, err
		}
		if _, err := keys.RecoverContentKey(); err != nil {
			return domaincloud.ContentKeyState{}, err
		}
		return keys.RotateContentKey(r.Operation, r.ExpectedEpoch, rand.Reader)
	}
	if _, err := epoch.Recover(recoverRotation, c.Host.RetireContent); err != nil {
		return err
	}
	if err := c.Host.RevokeTerminalViewer(r.Viewer); err != nil {
		return err
	}
	c.Host.CloseDirectPeerOf(r.Viewer, "its local pin was revoked")
	if err := keys.CompleteRevocation(r); err != nil {
		return err
	}
	c.Host.RestateContentKey()
	return nil
}

func (c *RekeyController) RevokeViewer(viewer string) (bool, error) {
	return c.RevokeViewerWithJournal(viewer, c.Host.Keys().BeginRevocation)
}

func (c *RekeyController) RevokeViewerWithJournal(viewer string, begin func(string, uint64) (domaincloud.RevocationIntent, error)) (bool, error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	keys, pinned, epoch := c.Host.Keys(), c.Host.Pinned(), c.Host.ContentEpoch()
	if r, pending, err := keys.PendingRevocation(); err != nil {
		_, halted := epoch.Recover(func() (domaincloud.ContentKeyState, error) {
			return domaincloud.ContentKeyState{}, err
		}, c.Host.RetireContent)
		return false, halted
	} else if pending {
		if err := c.ResumeRevocation(r); err != nil {
			return false, err
		}
		if r.Viewer == viewer {
			return true, nil
		}
	}
	rows, err := pinned.Devices()
	if err != nil {
		return false, err
	}
	active := false
	for _, row := range rows {
		if row.DeviceID == viewer && row.Active() {
			active = true
		}
	}
	c.Generation.Add(1)
	if !active {
		return false, nil
	}
	var r domaincloud.RevocationIntent
	_, err = epoch.Recover(func() (domaincloud.ContentKeyState, error) {
		state, err := keys.RecoverContentKey()
		if err != nil {
			return domaincloud.ContentKeyState{}, err
		}
		r, err = begin(viewer, state.Epoch)
		if err != nil {
			return domaincloud.ContentKeyState{}, err
		}
		if _, err := pinned.Revoke(viewer, c.Host.Now()); err != nil {
			return domaincloud.ContentKeyState{}, err
		}
		return keys.RotateContentKey(r.Operation, r.ExpectedEpoch, rand.Reader)
	}, c.Host.RetireContent)
	if err != nil {
		return true, err
	}
	if err := c.Host.RevokeTerminalViewer(viewer); err != nil {
		return true, err
	}
	c.Host.CloseDirectPeerOf(viewer, "its local pin was revoked")
	if err := keys.CompleteRevocation(r); err != nil {
		return true, err
	}
	c.Host.RestateContentKey()
	return true, nil
}

func (c *RekeyController) EnqueueRekey(raw []byte) error {
	if c == nil || c.Host == nil || len(raw) > domaincloud.MaxRekeyBodyBytes {
		return domaincloud.ErrRekey
	}
	c.admission.Lock()
	now := c.Host.Now()
	if !c.last.IsZero() && now.Sub(c.last) < RawRekeyIntervalSecondsLimit*time.Second {
		c.admission.Unlock()
		return domaincloud.ErrRekeyOverload
	}
	c.last = now
	c.admission.Unlock()
	return c.AnswerRekey(raw, c.Host.SendRekeyAnswer)
}

func (c *RekeyController) AnswerRekey(raw []byte, send func([]byte) error) error {
	if c == nil || c.Host == nil {
		return domaincloud.ErrRekey
	}
	c.Mu.Lock()
	defer c.Mu.Unlock()
	var offer domaincloud.RekeyOffer
	if len(raw) > domaincloud.MaxRekeyBodyBytes || json.Unmarshal(raw, &offer) != nil {
		return domaincloud.ErrRekey
	}
	identity, pinned, keys, epoch := c.Host.Identity(), c.Host.Pinned(), c.Host.Keys(), c.Host.ContentEpoch()
	key, err := pinned.ActiveRekeyPin(identity.AccountID, offer.ViewerDeviceID)
	if err != nil {
		return err
	}
	authority := domaincloud.RekeyAuthority{
		AccountID: identity.AccountID, MachineID: identity.MachineID,
		ViewerDeviceID: offer.ViewerDeviceID, ActiveViewerKey: key,
	}
	if _, err := domaincloud.VerifyRekeyOffer(raw, authority, c.Host.Now().UnixMilli()); err != nil {
		return err
	}
	deadline := c.RosterDeadline
	if deadline <= 0 {
		deadline = RawRekeyIntervalSecondsLimit * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	devices, err := c.Host.RefreshRosterDevices(ctx)
	if err != nil {
		return err
	}
	allowed := false
	for _, row := range devices {
		if row.ID != offer.ViewerDeviceID || row.Revoked || !bytes.Equal(row.PublicKey, authority.ActiveViewerKey) {
			continue
		}
		for _, cap := range row.Caps {
			if cap == "read_transcript" {
				allowed = true
			}
		}
	}
	if !allowed {
		return domaincloud.ErrRekey
	}
	machine, err := domaincloud.LoadOrCreateDeviceKey(keys, rand.Reader)
	if err != nil {
		return err
	}
	ephemeral, err := domaincloud.NewX25519PrivateKey(rand.Reader)
	if err != nil {
		return err
	}
	nonce := make([]byte, domaincloud.NonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	return epoch.Use(func(state domaincloud.ContentKeyState) error {
		key, err := pinned.ActiveRekeyPin(identity.AccountID, offer.ViewerDeviceID)
		if err != nil || !bytes.Equal(key, authority.ActiveViewerKey) {
			return domaincloud.ErrRekey
		}
		answer, err := domaincloud.SealRekeyAnswer(raw, authority, state, machine, ephemeral, nonce, c.Host.Now().UnixMilli())
		if err != nil {
			return err
		}
		if send == nil {
			return errors.New("raw rekey sender unavailable")
		}
		return send(answer)
	})
}

func (c *RekeyController) PendingReading() capacity.Reading {
	if c == nil || c.Host == nil {
		return capacity.Reading{Known: true, Note: "content-key runtime is disabled"}
	}
	return capacity.Reading{Known: true, Used: int64(c.Host.RekeyPending())}
}

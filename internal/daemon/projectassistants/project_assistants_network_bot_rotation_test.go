package projectassistants

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
)

func TestBotOwnerRebuildsAfterSigningKeyRotation(t *testing.T) {
	f := newPAServerFixture(t, true)
	keys, err := cloudkeys.Open(f.s.cfg.Dir)
	if err != nil {
		t.Fatal(err)
	}
	writeKey := func() domaincloud.DeviceKey {
		t.Helper()
		key, err := domaincloud.NewDeviceKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if err := keys.SaveDeviceKey(key); err != nil {
			t.Fatal(err)
		}
		return key
	}
	writeKey()
	_, err = f.s.settingsFile().Set(map[string]any{
		domaincloud.KeyEnabled:  true,
		domaincloud.KeyAPIBase:  f.identity.APIBase,
		domaincloud.KeyRelayURL: "wss://invalid.example/v1/connect",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.enable(t)
	old := f.s.projectAssistants.network
	if old == nil {
		t.Fatal("initial Bot network owner is missing")
	}
	if err := old.current(t.Context()); err != nil {
		t.Fatalf("initial signer check failed: %v", err)
	}

	// Rotate disk signing key and verify StartProjectAssistants rebuilds the Bot owner.
	writeKey()
	if err := f.s.StartProjectAssistants(t.Context()); err != nil {
		t.Fatal(err)
	}
	afterReload := f.s.projectAssistants.network
	if afterReload == old {
		t.Fatal("StartProjectAssistants retained stale Bot owner after signing-key rotation")
	}
	if err := afterReload.current(t.Context()); err != nil {
		t.Fatalf("rebuilt Bot owner after StartProjectAssistants failed current(): %v", err)
	}

	// Rotate disk signing key again and verify StartBotNetwork (used on single rotation handover)
	// also rebuilds the Bot owner with the new signer.
	writeKey()
	botCtx, stopBot := context.WithCancel(t.Context())
	done := f.s.StartBotNetwork(botCtx, nil)
	afterRotation := f.s.projectAssistants.network
	stopBot()
	<-done
	if afterRotation == afterReload {
		t.Fatal("StartBotNetwork retained stale Bot owner after signing-key rotation")
	}
	if err := afterRotation.current(t.Context()); err != nil {
		t.Fatalf("rebuilt Bot owner after StartBotNetwork failed current(): %v", err)
	}
}

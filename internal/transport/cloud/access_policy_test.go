package cloud

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"testing"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

type fakePinnedStore struct {
	refused      map[string]bool
	refusedErr   error
	keys         map[string]ed25519.PublicKey
	keysErr      error
	devices      []domaincloud.PinnedDevice
	devicesErr   error
	invited      map[string]bool
	scopes       map[string]string
	scopeErr     error
	defaultScope string
}

func (f *fakePinnedStore) Refused(sender string) (bool, error) {
	if f.refusedErr != nil {
		return false, f.refusedErr
	}
	return f.refused[sender], nil
}

func (f *fakePinnedStore) PublicKeyFor(sender string) (ed25519.PublicKey, bool, error) {
	if f.keysErr != nil {
		return nil, false, f.keysErr
	}
	k, ok := f.keys[sender]
	return k, ok, nil
}

func (f *fakePinnedStore) Devices() ([]domaincloud.PinnedDevice, error) {
	if f.devicesErr != nil {
		return nil, f.devicesErr
	}
	return f.devices, nil
}

func (f *fakePinnedStore) IsInvited(sender string) bool {
	return f.invited[sender]
}

func (f *fakePinnedStore) ViewerScope(sender string) (string, error) {
	if f.scopeErr != nil {
		return "", f.scopeErr
	}
	if scope, ok := f.scopes[sender]; ok {
		return scope, nil
	}
	if f.defaultScope != "" {
		return f.defaultScope, nil
	}
	return domaincloud.ScopeOperate, nil
}

type fakeDeviceRoster struct {
	readable bool
	readErr  error
	devices  []adaptercloud.RosterDevice
	keys     map[string]ed25519.PublicKey
}

func (f *fakeDeviceRoster) Readable() (bool, error) {
	return f.readable, f.readErr
}

func (f *fakeDeviceRoster) Devices() []adaptercloud.RosterDevice {
	return f.devices
}

func (f *fakeDeviceRoster) PublicKeyFor(sender string) (ed25519.PublicKey, bool) {
	k, ok := f.keys[sender]
	return k, ok
}

func mustTestPubKey(t *testing.T) (ed25519.PublicKey, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	return pub, base64.StdEncoding.EncodeToString(pub)
}

func TestAccessPolicyPublicKeyForPrecedence(t *testing.T) {
	pinnedKey, _ := mustTestPubKey(t)
	rosterKey, _ := mustTestPubKey(t)
	invitedKey, _ := mustTestPubKey(t)

	cases := []struct {
		name    string
		policy  accessPolicy
		sender  string
		wantOK  bool
		wantKey ed25519.PublicKey
	}{
		{
			name: "local revocation beats roster",
			policy: accessPolicy{
				pinned: &fakePinnedStore{refused: map[string]bool{"v1": true}},
				roster: &fakeDeviceRoster{keys: map[string]ed25519.PublicKey{"v1": rosterKey}},
			},
			sender: "v1",
			wantOK: false,
		},
		{
			name: "unreadable pin file fails closed",
			policy: accessPolicy{
				pinned: &fakePinnedStore{refusedErr: errors.New("disk read error")},
				roster: &fakeDeviceRoster{keys: map[string]ed25519.PublicKey{"v1": rosterKey}},
			},
			sender: "v1",
			wantOK: false,
		},
		{
			name: "pin overrides roster key",
			policy: accessPolicy{
				pinned: &fakePinnedStore{keys: map[string]ed25519.PublicKey{"v1": pinnedKey}},
				roster: &fakeDeviceRoster{keys: map[string]ed25519.PublicKey{"v1": rosterKey}},
			},
			sender:  "v1",
			wantOK:  true,
			wantKey: pinnedKey,
		},
		{
			name: "invited browser without live pin is refused",
			policy: accessPolicy{
				pinned: &fakePinnedStore{},
				roster: &fakeDeviceRoster{
					devices: []adaptercloud.RosterDevice{{ID: "inv1", Kind: adaptercloud.RosterKindInvitedBrowser}},
					keys:    map[string]ed25519.PublicKey{"inv1": invitedKey},
				},
			},
			sender: "inv1",
			wantOK: false,
		},
		{
			name: "non-invited unpinned browser falls back to roster",
			policy: accessPolicy{
				pinned: &fakePinnedStore{},
				roster: &fakeDeviceRoster{
					devices: []adaptercloud.RosterDevice{{ID: "v2", Kind: "browser"}},
					keys:    map[string]ed25519.PublicKey{"v2": rosterKey},
				},
			},
			sender:  "v2",
			wantOK:  true,
			wantKey: rosterKey,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.policy.publicKeyFor(tc.sender)
			if ok != tc.wantOK {
				t.Fatalf("publicKeyFor(%q) ok = %v, want %v", tc.sender, ok, tc.wantOK)
			}
			if tc.wantOK && !bytes.Equal(got, tc.wantKey) {
				t.Fatalf("publicKeyFor(%q) returned unexpected key", tc.sender)
			}
		})
	}
}

func TestAccessPolicyTerminalAuthorityAndOperate(t *testing.T) {
	pub, pubB64 := mustTestPubKey(t)
	otherPub, otherB64 := mustTestPubKey(t)
	revokedAt := "2026-12-01T00:00:00Z"

	enabledSettings := func() (cloudport.Settings, error) {
		return cloudport.Settings{Enabled: true}, nil
	}
	disabledSettings := func() (cloudport.Settings, error) {
		return cloudport.Settings{Enabled: false}, nil
	}
	brokenSettings := func() (cloudport.Settings, error) {
		return cloudport.Settings{}, errors.New("broken settings")
	}

	cases := []struct {
		name        string
		policy      accessPolicy
		withKey     bool
		wantVerdict TerminalVerdict
		wantWhy     string
	}{
		{
			name:        "cloud off on boot denies",
			policy:      accessPolicy{enabledOnBoot: false},
			withKey:     true,
			wantVerdict: TerminalDenied,
			wantWhy:     "Cloud is off on this machine",
		},
		{
			name:        "unreadable settings returns unverified",
			policy:      accessPolicy{enabledOnBoot: true, readSettings: brokenSettings},
			withKey:     true,
			wantVerdict: TerminalUnverified,
			wantWhy:     "this machine's Cloud settings could not be read",
		},
		{
			name:        "settings flipped off denies",
			policy:      accessPolicy{enabledOnBoot: true, readSettings: disabledSettings},
			withKey:     true,
			wantVerdict: TerminalDenied,
			wantWhy:     "Cloud is off on this machine",
		},
		{
			name: "local revocation denies even when roster is stale",
			policy: accessPolicy{
				enabledOnBoot: true,
				readSettings:  enabledSettings,
				pinned:        &fakePinnedStore{refused: map[string]bool{"v1": true}},
				roster:        &fakeDeviceRoster{},
				rosterFresh:   func() error { return errors.New("roster down") },
			},
			withKey:     true,
			wantVerdict: TerminalDenied,
			wantWhy:     "this machine revoked the device",
		},
		{
			name: "unpinned without authenticated envelope key denies",
			policy: accessPolicy{
				enabledOnBoot: true,
				readSettings:  enabledSettings,
				pinned:        &fakePinnedStore{},
				roster:        &fakeDeviceRoster{},
				rosterFresh:   func() error { return nil },
			},
			withKey:     true,
			wantVerdict: TerminalDenied,
			wantWhy:     "this device has not authenticated a terminal envelope for this machine",
		},
		{
			name: "stale roster returns unverified",
			policy: accessPolicy{
				enabledOnBoot: true,
				readSettings:  enabledSettings,
				pinned:        &fakePinnedStore{keys: map[string]ed25519.PublicKey{"v1": pub}},
				roster:        &fakeDeviceRoster{},
				rosterFresh:   func() error { return errRosterReadWait },
			},
			withKey:     true,
			wantVerdict: TerminalUnverified,
			wantWhy:     "the device roster could not be read",
		},
		{
			name: "account revocation denies",
			policy: accessPolicy{
				enabledOnBoot: true,
				readSettings:  enabledSettings,
				pinned:        &fakePinnedStore{keys: map[string]ed25519.PublicKey{"v1": pub}},
				roster: &fakeDeviceRoster{
					devices: []adaptercloud.RosterDevice{{ID: "v1", PublicKey: pubB64, RevokedAt: &revokedAt}},
				},
				rosterFresh: func() error { return nil },
			},
			withKey:     true,
			wantVerdict: TerminalDenied,
			wantWhy:     "the account revoked the device",
		},
		{
			name: "roster key mismatch against pin denies",
			policy: accessPolicy{
				enabledOnBoot: true,
				readSettings:  enabledSettings,
				pinned:        &fakePinnedStore{keys: map[string]ed25519.PublicKey{"v1": pub}},
				roster: &fakeDeviceRoster{
					devices: []adaptercloud.RosterDevice{{ID: "v1", PublicKey: otherB64}},
				},
				rosterFresh: func() error { return nil },
			},
			withKey:     true,
			wantVerdict: TerminalDenied,
			wantWhy:     "the account's key for the device is not the paired one",
		},
		{
			name: "authenticated key matching roster allows unpinned viewer",
			policy: accessPolicy{
				enabledOnBoot:    true,
				readSettings:     enabledSettings,
				pinned:           &fakePinnedStore{},
				authenticatedKey: func(string) ed25519.PublicKey { return otherPub },
				roster: &fakeDeviceRoster{
					devices: []adaptercloud.RosterDevice{{ID: "v1", PublicKey: otherB64}},
				},
				rosterFresh: func() error { return nil },
			},
			withKey:     true,
			wantVerdict: TerminalAllowed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict, why := tc.policy.terminalAuthority("v1", tc.withKey)
			if verdict != tc.wantVerdict || why != tc.wantWhy {
				t.Fatalf("terminalAuthority = (%v, %q), want (%v, %q)", verdict, why, tc.wantVerdict, tc.wantWhy)
			}
		})
	}

	t.Run("read-only viewer is refused before roster check on operate", func(t *testing.T) {
		p := accessPolicy{
			enabledOnBoot: true,
			readSettings:  enabledSettings,
			pinned:        &fakePinnedStore{scopes: map[string]string{"v1": domaincloud.ScopeReadOnly}},
			roster:        &fakeDeviceRoster{},
			rosterFresh:   func() error { return errors.New("roster down") },
		}
		err := p.terminalViewerOperate("v1")
		var refusal *terminal.Refusal
		if !errors.As(err, &refusal) || refusal.Code != terminal.CodeViewerReadOnly {
			t.Fatalf("terminalViewerOperate err = %v, want %s", err, terminal.CodeViewerReadOnly)
		}
	})
}

func TestAccessPolicyAuthorityAndTranscriptAuthority(t *testing.T) {
	pub, pubB64 := mustTestPubKey(t)
	otherPub, _ := mustTestPubKey(t)
	enabledSettings := func() (cloudport.Settings, error) {
		return cloudport.Settings{Enabled: true}, nil
	}

	t.Run("write gate enforces key match, write gate setting, and viewer scope", func(t *testing.T) {
		p := accessPolicy{
			enabledOnBoot: true,
			readSettings:  enabledSettings,
			pinned: &fakePinnedStore{
				keys:   map[string]ed25519.PublicKey{"v1": pub},
				scopes: map[string]string{"v1": domaincloud.ScopeReadOnly},
			},
			roster: &fakeDeviceRoster{
				readable: true,
				devices:  []adaptercloud.RosterDevice{{ID: "v1", PublicKey: pubB64}},
			},
		}
		got := p.authority(context.Background(), "v1", pub, true)
		if !got.RosterAllowsSender || !got.WriteGateAllows || !got.ViewerReadOnly {
			t.Fatalf("unexpected authority for read-only pinned viewer: %+v", got)
		}
		mismatch := p.authority(context.Background(), "v1", otherPub, true)
		if mismatch.RosterAllowsSender {
			t.Fatalf("expected key mismatch to fail write gate authority: %+v", mismatch)
		}
		disabled := p
		disabled.readSettings = func() (cloudport.Settings, error) {
			return cloudport.Settings{Enabled: false}, nil
		}
		gotDisabled := disabled.authority(context.Background(), "v1", pub, true)
		if !gotDisabled.RosterAllowsSender || gotDisabled.WriteGateAllows {
			t.Fatalf("disabled Cloud settings must deny write gate: %+v", gotDisabled)
		}
	})

	t.Run("nil roster reports unreadable and denies authority", func(t *testing.T) {
		l := &Link{settings: cloudport.Settings{Enabled: true}}
		got := l.authority(context.Background(), "v1", pub, true)
		if got.RosterReadable || got.RosterAllowsSender || got.WriteGateAllows {
			t.Fatalf("nil roster must fail closed: %+v", got)
		}
	})

	t.Run("invited browser requires live local pin", func(t *testing.T) {
		p := accessPolicy{
			enabledOnBoot: true,
			readSettings:  enabledSettings,
			pinned:        &fakePinnedStore{},
			roster: &fakeDeviceRoster{
				readable: true,
				devices:  []adaptercloud.RosterDevice{{ID: "inv1", Kind: adaptercloud.RosterKindInvitedBrowser, PublicKey: pubB64}},
			},
		}
		got := p.authority(context.Background(), "inv1", pub, false)
		if got.RosterAllowsSender || !got.Invited {
			t.Fatalf("invited browser without pin must not be allowed: %+v", got)
		}
	})

	t.Run("transcript authority checks freshness, key match, and capability", func(t *testing.T) {
		stale := accessPolicy{
			enabledOnBoot: true,
			readSettings:  enabledSettings,
			roster: &fakeDeviceRoster{
				readable: true,
				devices:  []adaptercloud.RosterDevice{{ID: "v1", PublicKey: pubB64, Caps: []string{"read_transcript"}}},
			},
			rosterFresh: func() error { return errRosterReadWait },
		}
		if got := stale.transcriptAuthority(context.Background(), "v1", pub); got.RosterAllowsSender || got.ReadTranscriptAllows {
			t.Fatalf("stale roster must not grant transcript authority: %+v", got)
		}

		fresh := accessPolicy{
			enabledOnBoot: true,
			readSettings:  enabledSettings,
			pinned:        &fakePinnedStore{keys: map[string]ed25519.PublicKey{"v1": pub}},
			roster: &fakeDeviceRoster{
				readable: true,
				devices:  []adaptercloud.RosterDevice{{ID: "v1", PublicKey: pubB64, Caps: []string{"read_transcript"}}},
			},
			rosterFresh: func() error { return nil },
		}
		got := fresh.transcriptAuthority(context.Background(), "v1", pub)
		if !got.RosterAllowsSender || !got.ReadTranscriptAllows {
			t.Fatalf("fresh roster with cap must grant transcript authority: %+v", got)
		}

		badKey := fresh.transcriptAuthority(context.Background(), "v1", otherPub)
		if badKey.RosterAllowsSender || badKey.ReadTranscriptAllows {
			t.Fatalf("mismatched verified key must fail transcript authority: %+v", badKey)
		}
	})
}

func TestAccessPolicyViewerSummaryMergesPinsAndRoster(t *testing.T) {
	revokedAt := "2026-12-01T00:00:00Z"
	p := accessPolicy{
		pinned: &fakePinnedStore{
			devices: []domaincloud.PinnedDevice{
				{DeviceID: "v1", Name: "Old Name", Fingerprint: "FP1", PairedAt: 100},
			},
		},
		roster: &fakeDeviceRoster{
			readable: true,
			devices: []adaptercloud.RosterDevice{
				{ID: "v1", Kind: "browser", Name: "New Name", Caps: []string{"read_transcript"}},
				{ID: "v2", Kind: "phone", Name: "Phone", Fingerprint: "FP2"},
				{ID: "v3", Kind: "browser", RevokedAt: &revokedAt},
			},
		},
	}

	got := p.viewerSummary()
	if !got.PinnedReadable || !got.RosterReadable {
		t.Fatalf("expected both sources readable: %+v", got)
	}
	if len(got.Devices) != 2 {
		t.Fatalf("len(Devices) = %d, want 2 (revoked roster-only excluded)", len(got.Devices))
	}
	if got.Devices[0].ID != "v1" || !got.Devices[0].Pinned || got.Devices[0].Name != "New Name" || got.Devices[0].Kind != "browser" {
		t.Fatalf("unexpected merged pinned row: %+v", got.Devices[0])
	}
	if got.Devices[1].ID != "v2" || got.Devices[1].Pinned || got.Devices[1].Kind != "phone" {
		t.Fatalf("unexpected roster-only row: %+v", got.Devices[1])
	}
}

package enrollment

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

type stubInviteCancelClient struct {
	cloudport.BrowserInviteClient
	polls  atomic.Int32
	admits atomic.Int32
}

func (c *stubInviteCancelClient) StartBrowserInvite(context.Context, string, string) (domaincloud.BrowserInviteStart, error) {
	return domaincloud.BrowserInviteStart{InviteID: domaincloud.InviteAlphabet[:domaincloud.InviteIDChars], ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}, nil
}

func (c *stubInviteCancelClient) PollBrowserInvite(ctx context.Context, _, _ string) (domaincloud.BrowserInvitePoll, error) {
	c.polls.Add(1)
	<-ctx.Done()
	return domaincloud.BrowserInvitePoll{}, ctx.Err()
}

func (c *stubInviteCancelClient) AdmitBrowserInvite(context.Context, string, string, string, string, int64) (domaincloud.BrowserInviteAdmit, error) {
	c.admits.Add(1)
	return domaincloud.BrowserInviteAdmit{DeviceID: "dev_invited"}, nil
}

func (c *stubInviteCancelClient) DenyBrowserInvite(context.Context, string, string) error { return nil }
func (c *stubInviteCancelClient) RevokeInvitedBrowser(context.Context, string, string) error {
	return nil
}

type noopPinnedStore struct{ cloudport.PinnedStore }

func TestBrowserInvitesCancelAllStopsPollsAndBlocksLateStartOrAdmit(t *testing.T) {
	client := &stubInviteCancelClient{}
	b := &BrowserInvites{
		AccountID: "acct", MachineID: "mac", Credential: "cred",
		Client: client, Pinned: noopPinnedStore{},
		Keys: func() (domaincloud.DeviceKey, domaincloud.ContentKey, error) {
			k, _ := domaincloud.NewDeviceKey(rand.Reader)
			return k, domaincloud.ContentKey{}, nil
		},
		PollInterval: 5 * time.Millisecond,
	}
	if _, err := b.Start(context.Background(), "8h"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for client.polls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	b.CancelAll()

	if _, err := b.Start(context.Background(), "8h"); !errors.Is(err, domaincloud.ErrPairingUnavailable) {
		t.Fatalf("Start after CancelAll = %v, want ErrPairingUnavailable", err)
	}
	if _, err := b.admit(context.Background(), &browserInvite{cancelled: true}); !errors.Is(err, domaincloud.ErrInviteUnusable) {
		t.Fatalf("admit after CancelAll = %v, want ErrInviteUnusable", err)
	}
	if client.admits.Load() != 0 {
		t.Fatalf("AdmitBrowserInvite called %d times after CancelAll", client.admits.Load())
	}
}

type stubPairingClient struct{ cloudport.PairingClient }

func (stubPairingClient) StartInvitation(context.Context, string, []byte) (domaincloud.InvitationStart, error) {
	return domaincloud.InvitationStart{
		InvitationID: "inv_test_pairing",
		ExpiresIn:    60,
	}, nil
}

func TestPairingCloseRejectsLateBeginAndRekeyGuardsNilHost(t *testing.T) {
	p := &Pairing{
		AccountID: "acct", MachineID: "mac", Credential: "cred",
		Client: stubPairingClient{}, Pinned: noopPinnedStore{},
		Keys: func() (domaincloud.DeviceKey, domaincloud.ContentKey, error) {
			k, _ := domaincloud.NewDeviceKey(rand.Reader)
			pub, _, _ := ed25519.GenerateKey(rand.Reader)
			_ = pub
			return k, domaincloud.ContentKey{}, nil
		},
	}
	p.Close()
	if _, err := p.Begin(context.Background(), domaincloud.ScopeOperate); !errors.Is(err, domaincloud.ErrPairingUnavailable) {
		t.Fatalf("Begin after Close = %v, want ErrPairingUnavailable", err)
	}

	var nilRC *RekeyController
	if err := nilRC.ResumeRevocation(domaincloud.RevocationIntent{}); !errors.Is(err, domaincloud.ErrPairingUnavailable) {
		t.Fatalf("nil RekeyController ResumeRevocation = %v", err)
	}
	emptyRC := &RekeyController{}
	if _, err := emptyRC.RevokeViewer("v1"); !errors.Is(err, domaincloud.ErrPairingUnavailable) {
		t.Fatalf("nil-host RekeyController RevokeViewer = %v", err)
	}
	if err := emptyRC.AnswerRekey([]byte(`{}`), nil); !errors.Is(err, domaincloud.ErrRekey) {
		t.Fatalf("nil-host RekeyController AnswerRekey = %v", err)
	}
}

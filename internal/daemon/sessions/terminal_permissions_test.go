package sessions

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func syntheticViewerPin(t *testing.T) *adaptercloud.PinnedStore {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pins := adaptercloud.NewPinnedStore(filepath.Join(t.TempDir(), "pins"))
	if err := pins.Pin("synthetic-account", domaincloud.PinnedDevice{DeviceID: "viewer", PublicKey: base64.StdEncoding.EncodeToString(pub)}); err != nil {
		t.Fatal(err)
	}
	return pins
}

type scopeTerminalLine struct {
	pins *adaptercloud.PinnedStore
}

func (l scopeTerminalLine) Status() cloudtransport.Status {
	return cloudtransport.Status{Enabled: true}
}
func (l scopeTerminalLine) PinnedTerminalViewer(string) (string, bool) { return "synthetic", true }
func (l scopeTerminalLine) TerminalViewerAccess(string) error          { return nil }
func (l scopeTerminalLine) TerminalViewerOperate(device string) error {
	scope, err := l.pins.ViewerScope(device)
	if err != nil || scope != domaincloud.ScopeOperate {
		return terminal.Refuse(terminal.RefusalCode("viewer_read_only"), "This device may read, and not send.")
	}
	return nil
}

func TestCloudDowngradeVoidsTerminalLeaseAndPreservesReads(t *testing.T) {
	f := newTermFixture(t, newFakeTerms())
	id := terminal.ID(f.open(f.local).ID)
	pins := syntheticViewerPin(t)
	pair := &enrollment.Pairing{Pinned: pins}
	httptransport.SetCloudLine(f.dir, scopeTerminalLine{pins: pins})
	t.Cleanup(func() { httptransport.SetCloudLine(f.dir, nil) })
	svc, err := f.s.TerminalService()
	if err != nil {
		t.Fatal(err)
	}
	pair.OnScopeChange = func(string) error { svc.Revalidate(); return nil }
	p := terminals.Principal{Cloud: true, Device: "viewer"}
	lease, err := svc.SetControl(context.Background(), p, id, "tab", terminals.Acquire)
	if err != nil {
		t.Fatal(err)
	}
	watch, err := svc.Watch(context.Background(), p, id, "tab")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Stop()
	if err := pair.SetViewerScope("viewer", domaincloud.ScopeReadOnly); err != nil {
		t.Fatal(err)
	}
	if svc.Control(id).Held {
		t.Fatal("downgrade retained lease")
	}
	if _, err := svc.List(context.Background(), p, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Find(context.Background(), p, id); err != nil {
		t.Fatal(err)
	}
	for _, effect := range []func() error{
		func() error {
			_, _, err := svc.Input(context.Background(), p, id, "tab", lease.Epoch, 1, []byte("forbidden"))
			return err
		},
		func() error { return svc.Resize(context.Background(), p, id, "tab", lease.Epoch, 80, 24) },
		func() error { return svc.Close(context.Background(), p, id, "tab", lease.Epoch) },
		func() error {
			_, err := svc.SetControl(context.Background(), p, id, "tab", terminals.Acquire)
			return err
		},
	} {
		if code, _ := terminal.CodeOf(effect()); code != "viewer_read_only" {
			t.Fatalf("effect: %s", code)
		}
	}
	// The stream's next event must remain readable after the lease notification.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stop := errors.New("frame observed")
	frames := 0
	err = watch.Run(ctx, func(event terminals.Event) error {
		if event.Kind == terminals.EventRefusal {
			encoded, _ := json.Marshal(event)
			t.Fatalf("downgrade closed read stream: %s", encoded)
		}
		if event.Kind == terminals.EventFrame {
			frames++
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || frames != 1 {
		t.Fatalf("readonly stream: frames=%d err=%v", frames, err)
	}
}

func TestDirectReadOnlyTerminalReadsRemainAndEffectsStop(t *testing.T) {
	f := newTermFixture(t, newFakeTerms())
	term := f.open(f.local)
	id, token := f.device("phone", true)
	svc, err := f.s.TerminalService()
	if err != nil {
		t.Fatal(err)
	}
	p := terminals.Principal{Device: id}
	if _, err := svc.SetControl(context.Background(), p, terminal.ID(term.ID), "tab", terminals.Acquire); err != nil {
		t.Fatal(err)
	}
	if err := f.gate.Authority().SetPermission(id, true); err != nil {
		t.Fatal(err)
	}
	svc.Revalidate()
	if got := f.do(http.MethodGet, "/v1/terminals", token, ""); got.Code != 200 {
		t.Fatal(got.Code, got.Body)
	}
	watch, err := svc.Watch(context.Background(), p, terminal.ID(term.ID), "reader")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Stop()
	if code, ok := terminal.CodeOf(svc.Resize(context.Background(), p, terminal.ID(term.ID), "tab", 1, 80, 24)); !ok || code != terminal.CodeForbidden {
		t.Fatalf("reader resize must fail authorization, not only lease checks: %q", code)
	}
	if code, ok := terminal.CodeOf(svc.Close(context.Background(), p, terminal.ID(term.ID), "tab", 1)); !ok || code != terminal.CodeForbidden {
		t.Fatalf("reader close must fail authorization, not only lease checks: %q", code)
	}
	if got := f.do(http.MethodPost, "/v1/terminals", token, `{"project_id":"prj_test","cols":80,"rows":24}`); got.Code != 403 {
		t.Fatal(got.Code, got.Body)
	}
	if _, got := f.control(term.ID, token, "tab", "acquire"); got.Code != 403 {
		t.Fatal(got.Code, got.Body)
	}
	if got := f.input(term.ID, token, "tab", 1, 1, "forbidden"); got.Code != 403 {
		t.Fatal(got.Code, got.Body)
	}
}

// The live auth authority and terminal service share revocation events:
// revoke-all must close an already admitted stream and release its lease,
// without letting the old token's next input reach the terminal host.
func TestSecurityBoundaryRevokeAllEndsStreamAndReleasesLease(t *testing.T) {
	host := newFakeTerms()
	f := newTermFixture(t, host)
	term := f.open(f.local)
	_, token := f.device("synthetic browser", true)
	control, rec := f.control(term.ID, token, "old-client", "takeover")
	if rec.Code != http.StatusOK {
		t.Fatalf("takeover: %d", rec.Code)
	}
	stream, status := f.stream(f.server(), term.ID, token, "old-client")
	if status != http.StatusOK {
		t.Fatalf("stream: %d", status)
	}
	stream.until(t, 2*time.Second, "initial frame", func(e sseEvent) bool { return e.name == "frame" })
	if rec := f.input(term.ID, token, "old-client", control.Epoch, 1, "synthetic-before"); rec.Code != http.StatusOK {
		t.Fatalf("admitted input: %d", rec.Code)
	}
	if len(host.typedNow()) != 1 {
		t.Fatal("admitted control did not reach terminal host")
	}
	if removed, err := f.gate.Authority().RevokeAll(); err != nil || removed != 1 {
		t.Fatalf("revoke-all removed %d devices: %v", removed, err)
	}
	_, events := stream.ended(t, time.Second)
	if len(events) == 0 || !strings.Contains(events[len(events)-1].data, "terminal_access_revoked") {
		t.Fatal("stream ended without the revocation refusal")
	}
	if rec := f.input(term.ID, token, "old-client", control.Epoch, 2, "synthetic-after"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked input: %d", rec.Code)
	}
	if got := host.typedNow(); len(got) != 1 || got[0] != "synthetic-before" {
		t.Fatal("revoked input reached terminal host")
	}
	if next, rec := f.control(term.ID, f.local, "new-client", "acquire"); rec.Code != http.StatusOK || !next.Held {
		t.Fatal("revoke-all did not release the terminal lease")
	}
}

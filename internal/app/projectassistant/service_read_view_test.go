package projectassistant

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type fakeReadViews struct {
	query       ReadViewQuery
	view        ReadView
	calls       int
	during      func()
	onRead      func(call int) (ReadView, error)
	chatChanged func(context.Context, ReadViewHead) (bool, error)
}

func (f *fakeReadViews) Read(_ context.Context, q ReadViewQuery) (ReadView, error) {
	f.query = q
	f.calls++
	if f.during != nil {
		f.during()
	}
	if f.onRead != nil {
		return f.onRead(f.calls)
	}
	return f.view, nil
}

func (f *fakeReadViews) ChatChanged(ctx context.Context, head ReadViewHead) (bool, error) {
	if f.chatChanged != nil {
		return f.chatChanged(ctx, head)
	}
	return false, nil
}

type followRepo struct {
	Repository
	urgent chan struct{}
}

func (r *followRepo) SubscribeChat(pa.BotKey, string) (<-chan struct{}, func(), error) {
	return r.urgent, func() {}, nil
}

func serviceReadViewFixture(t *testing.T) (*serviceFixture, *fakeReadViews, pa.ReadViewRequest) {
	t.Helper()
	f := newServiceFixture(t)
	b := f.create(t)
	c := f.repo.conversation
	port := &fakeReadViews{view: ReadView{Mode: pa.ReadViewSnapshot, SourceEpoch: "reader-incarnation",
		Head: ReadViewHead{Key: f.key, Project: b.Project, Conversation: c,
			CurrentFence: pa.Fence{Key: f.key, Project: b.Project, ConversationID: c.ID}, BotVersion: 1},
		Snapshot: &ReadSnapshot{Bot: b}}}
	f.s.opts.ReadViews = port
	f.s.opts.ReadViewByteLimit = cloudops.ReadPlaintextBytesLimit
	return f, port, pa.ReadViewRequest{Key: f.key, ConversationID: c.ID, Mode: pa.ReadViewSnapshot, PageSize: 100}
}

func TestServiceReadViewFreshAuthorityAtReadAndPublication(t *testing.T) {
	changes := map[string]func(*Authority){
		"principal":       func(a *Authority) { a.PrincipalID = "other" },
		"reader":          func(a *Authority) { a.ReaderID = "other" },
		"revision":        func(a *Authority) { a.AuthorizationRevision = "new" },
		"machine":         func(a *Authority) { a.Source.MachineID = "other" },
		"revoke":          func(a *Authority) { a.Source.State = pa.SourceRevoked },
		"offline":         func(a *Authority) { a.Source.State = pa.SourceOffline },
		"expired":         func(a *Authority) { a.Source.Fresh = false },
		"read ceiling":    func(a *Authority) { a.Source.Readable = false },
		"write downgrade": func(a *Authority) { a.Source.Writable = false },
		"feature downgrade": func(a *Authority) {
			a.Feature.Enabled = false
			a.Feature.HasData = true
			a.Source.Access = pa.HistoryOnly
		},
		"hidden": func(a *Authority) { a.Feature = pa.FeatureState{}; a.Source.Access = pa.Hidden },
	}
	for name, change := range changes {
		for _, phase := range []string{"before", "during", "publication"} {
			t.Run(name+"/"+phase, func(t *testing.T) {
				f, port, q := serviceReadViewFixture(t)
				if phase == "before" {
					change(&f.authority)
				}
				if phase == "during" {
					port.during = func() { change(&f.authority) }
				}
				result, err := f.s.View(context.Background(), q)
				if phase == "before" && (name == "principal" || name == "reader" || name == "revision" || name == "write downgrade" || name == "feature downgrade") {
					if err != nil {
						t.Fatal(err)
					}
					return // current readable authority is valid
				}
				if phase == "publication" {
					if err != nil {
						t.Fatal(err)
					}
					change(&f.authority)
					err = result.Revalidate(context.Background())
				}
				if err == nil {
					t.Fatal("changed authority published content")
				}
				if f.repo.exports != 0 || f.runtime.calls != 0 {
					t.Fatal("read invoked aggregate/provider")
				}
			})
		}
	}
}

func TestServiceReadViewBindingsBudgetsAndOptionalComposition(t *testing.T) {
	f, port, q := serviceReadViewFixture(t)
	result, err := f.s.View(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if port.query.ByteLimit != cloudops.ReadPlaintextBytesLimit || port.query.CursorByteLimit != pa.MaxReadViewCursorBytes || port.query.AuthorizationBinding == "" || port.query.Request != q {
		t.Fatalf("untrusted query: %+v", port.query)
	}
	binding := port.query.AuthorizationBinding
	f.authority.Source.ObservedAt = time.Now()
	if err = result.Revalidate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.View(context.Background(), q); err != nil || port.query.AuthorizationBinding != binding {
		t.Fatalf("timestamp invalidated stable binding: %v", err)
	}
	f.authority.ReaderID = "new-reader"
	if _, err = f.s.View(context.Background(), q); err != nil || port.query.AuthorizationBinding == binding {
		t.Fatalf("reader missing from binding: %v", err)
	}
	f.s.opts.ReadViews = nil
	if _, err = f.s.View(context.Background(), q); pa.Code(err) != pa.Unsupported {
		t.Fatal(err)
	}
	if _, _, _, err = f.s.Get(context.Background(), q.Key); err != nil {
		t.Fatalf("old method broken: %v", err)
	}
	if err = (ReadViewResult{}).Revalidate(context.Background()); pa.Code(err) != pa.ScopeDenied {
		t.Fatal(err)
	}
}

func TestServiceReadViewRejectsForeignStoredIdentity(t *testing.T) {
	for _, name := range []string{"key", "project", "conversation", "conversation-key", "fence", "fence-generation", "epoch", "mode"} {
		t.Run(name, func(t *testing.T) {
			f, port, q := serviceReadViewFixture(t)
			switch name {
			case "key":
				port.view.Head.Key.BotID = "other"
			case "project":
				port.view.Head.Project.MachineID = "other"
			case "conversation":
				port.view.Head.Conversation.ID = "other"
			case "conversation-key":
				port.view.Head.Conversation.Key.BotID = "other"
			case "fence":
				port.view.Head.CurrentFence.Project.CanonicalID = "other"
			case "fence-generation":
				port.view.Head.CurrentFence.Generation++
			case "epoch":
				port.view.SourceEpoch = ""
			case "mode":
				port.view.Mode = pa.ReadViewHistory
			}
			if _, err := f.s.View(context.Background(), q); pa.Code(err) != pa.ScopeDenied {
				t.Fatalf("foreign identity: %v", err)
			}
		})
	}
}

func TestFollowViewLongPollTimingPreservesWorkAndExcludesIdleWait(t *testing.T) {
	setup := func(t *testing.T) (*serviceFixture, *fakeReadViews, *followRepo, pa.ReadViewRequest, *apiperformance.Runtime) {
		t.Helper()
		f, port, q := serviceReadViewFixture(t)
		q.Mode = pa.ReadViewEvents
		q.SourceEpoch = "reader-incarnation"
		port.view.Mode = pa.ReadViewEvents
		repo := &followRepo{Repository: f.s.opts.Repository, urgent: make(chan struct{}, 1)}
		f.s.opts.Repository = repo
		rt := apiperformance.New(apiperformance.Options{Dir: t.TempDir(), Build: "test-follow"})
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = rt.Close(ctx)
		})
		return f, port, repo, q, rt
	}

	t.Run("slow initial read stays recorded", func(t *testing.T) {
		f, port, _, q, rt := setup(t)
		port.onRead = func(int) (ReadView, error) {
			time.Sleep(520 * time.Millisecond)
			v := port.view
			v.HasMore = true
			return v, nil
		}
		op := rt.Begin("GET /v1/project-assistants/:id/view-follow [events]")
		_, err := f.s.FollowView(apiperformance.WithObservedOperation(context.Background(), op), q)
		op.Done(200, false)
		if err != nil {
			t.Fatalf("FollowView: %v", err)
		}
		snap, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.RecentSlow) != 1 || snap.RecentSlow[0].DurationMS < 500 {
			t.Fatalf("expected slow initial read in RecentSlow, got %+v", snap.RecentSlow)
		}
	})

	t.Run("idle wait then short post-wake reread hides wait in inflight and slow log", func(t *testing.T) {
		f, port, repo, q, rt := setup(t)
		rereadStarted := make(chan struct{})
		rereadRelease := make(chan struct{})
		port.onRead = func(call int) (ReadView, error) {
			if call == 2 {
				close(rereadStarted)
				<-rereadRelease
			}
			return port.view, nil
		}
		op := rt.Begin("GET /v1/project-assistants/:id/view-follow [events]")
		done := make(chan error, 1)
		go func() {
			_, err := f.s.FollowView(apiperformance.WithObservedOperation(context.Background(), op), q)
			op.Done(200, false)
			done <- err
		}()

		time.Sleep(150 * time.Millisecond)
		duringWait, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(duringWait.Inflight) != 0 {
			t.Fatalf("expected FollowView hidden from Inflight while idle waiting, got %+v", duringWait.Inflight)
		}
		time.Sleep(400 * time.Millisecond)
		repo.urgent <- struct{}{}
		select {
		case <-rereadStarted:
		case err := <-done:
			t.Fatalf("FollowView returned before post-wake reread: %v", err)
		}

		duringReread, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(duringReread.Inflight) != 1 {
			t.Fatalf("expected FollowView visible in Inflight during post-wake reread, got %+v", duringReread.Inflight)
		}
		if duringReread.Inflight[0].ElapsedMS >= 250 {
			t.Fatalf("expected post-wake Inflight ElapsedMS to exclude 550ms idle wait (<250ms), got %dms", duringReread.Inflight[0].ElapsedMS)
		}
		close(rereadRelease)
		if err := <-done; err != nil {
			t.Fatalf("FollowView: %v", err)
		}
		after, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(after.RecentSlow) != 0 {
			t.Fatalf("expected short post-wake FollowView not recorded as slow, got %+v", after.RecentSlow)
		}
	})

	t.Run("idle wait then slow post-wake error records only work duration", func(t *testing.T) {
		f, port, repo, q, rt := setup(t)
		port.onRead = func(call int) (ReadView, error) {
			if call == 2 {
				time.Sleep(530 * time.Millisecond)
				return ReadView{}, errors.New("read failed after wake")
			}
			return port.view, nil
		}
		op := rt.Begin("GET /v1/project-assistants/:id/view-follow [events]")
		done := make(chan error, 1)
		go func() {
			_, err := f.s.FollowView(apiperformance.WithObservedOperation(context.Background(), op), q)
			op.Done(500, false)
			done <- err
		}()
		time.Sleep(520 * time.Millisecond)
		repo.urgent <- struct{}{}
		if err := <-done; err == nil {
			t.Fatal("expected post-wake read error")
		}
		after, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(after.RecentSlow) != 1 || after.RecentSlow[0].DurationMS < 500 || after.RecentSlow[0].DurationMS >= 950 {
			t.Fatalf("expected slow post-wake error (~530ms work only), got %+v", after.RecentSlow)
		}
	})

	t.Run("cancel during idle wait is not slow", func(t *testing.T) {
		f, _, _, q, rt := setup(t)
		op := rt.Begin("GET /v1/project-assistants/:id/view-follow [events]")
		ctx, cancel := context.WithTimeout(apiperformance.WithObservedOperation(context.Background(), op), 520*time.Millisecond)
		defer cancel()
		_, err := f.s.FollowView(ctx, q)
		op.Done(499, true)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}
		after, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(after.RecentSlow) != 0 {
			t.Fatalf("expected cancelled idle wait not recorded as slow, got %+v", after.RecentSlow)
		}
	})

	t.Run("timeout probe slow ChatChanged excludes idle wait from inflight and slow log", func(t *testing.T) {
		f, port, _, q, rt := setup(t)
		probeStarted := make(chan struct{})
		port.chatChanged = func(context.Context, ReadViewHead) (bool, error) {
			close(probeStarted)
			time.Sleep(530 * time.Millisecond)
			return false, nil
		}
		op := rt.Begin("GET /v1/project-assistants/:id/view-follow [events]")
		done := make(chan error, 1)
		go func() {
			_, err := f.s.FollowView(apiperformance.WithObservedOperation(context.Background(), op), q)
			op.Done(200, false)
			done <- err
		}()
		time.Sleep(200 * time.Millisecond)
		duringWait, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(duringWait.Inflight) != 0 {
			t.Fatalf("expected FollowView hidden during 3s idle wait, got %+v", duringWait.Inflight)
		}
		select {
		case <-probeStarted:
		case err := <-done:
			t.Fatalf("FollowView returned before ChatChanged probe: %v", err)
		}
		duringProbe, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(duringProbe.Inflight) != 1 || duringProbe.Inflight[0].ElapsedMS >= 1000 {
			t.Fatalf("expected ChatChanged inflight ElapsedMS to exclude 3s wait (<1000ms), got %+v", duringProbe.Inflight)
		}
		if err := <-done; err != nil {
			t.Fatalf("FollowView timeout probe: %v", err)
		}
		after, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(after.RecentSlow) != 1 || after.RecentSlow[0].DurationMS < 500 || after.RecentSlow[0].DurationMS >= 1500 {
			t.Fatalf("expected slow ChatChanged work only (~530ms, excluding 3s wait), got %+v", after.RecentSlow)
		}
	})
}

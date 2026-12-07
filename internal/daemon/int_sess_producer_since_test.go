package daemon

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
)

// A look right after a press must read the machine after the press. A build
// that began before it is waited out, never answered as the fresh list.
func TestIntSessAFreshListIsNeverABuildThatBeganBeforeTheMoment(t *testing.T) {
	var reads atomic.Int32
	release := make(chan struct{})
	var l daemonports.LatestSessionProduct[int32]
	l.SetBuilder(func(context.Context) (int32, error) {
		n := reads.Add(1)
		if n == 1 {
			<-release
		}
		return n, nil
	})
	// A build is in flight: some stream's tick, begun before the press.
	go func() { _, _ = l.Refresh() }()
	for reads.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	pressed := time.Now()
	answered := make(chan int32, 1)
	go func() { v, _ := l.Since(pressed); answered <- v }()
	time.Sleep(20 * time.Millisecond)
	close(release)
	select {
	case v := <-answered:
		if v != 2 {
			t.Fatalf("the look after the press was answered build %d; want a build begun after it", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the look after the press never came back")
	}
}

// The build a look asks for reads its scan from after the moment too: the
// moment rides the build's context to the inventory (app.WithReadingSince).
func TestIntSessAFreshListAsksItsReadingsForTheMoment(t *testing.T) {
	var asked time.Time
	var l daemonports.LatestSessionProduct[int]
	l.SetBuilder(func(ctx context.Context) (int, error) {
		asked, _ = app.ReadingSince(ctx)
		return 1, nil
	})
	pressed := time.Now()
	if _, err := l.Since(pressed); err != nil {
		t.Fatal(err)
	}
	if !asked.Equal(pressed) {
		t.Fatalf("the build was asked for readings since %v; want %v", asked, pressed)
	}
	asked = time.Time{}
	if _, err := l.Refresh(); err != nil || !asked.IsZero() {
		t.Fatalf("an ordinary build was asked for a moment: %v %v", asked, err)
	}
}

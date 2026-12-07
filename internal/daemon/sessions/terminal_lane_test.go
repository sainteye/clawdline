package sessions

import (
	"context"
	"net/http"
	"testing"

	"github.com/sainteye/clawdline/internal/app/terminals"
)

// Saturating the terminal lane refuses a controlled input before the host runs.
func TestAFullTerminalLaneRefusesASecondOperation(t *testing.T) {
	f := newTermFixture(t, newFakeTerms())
	term := f.open(f.local)
	c, _ := f.control(term.ID, f.local, "a", "acquire")
	svc, err := f.s.TerminalService()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < terminals.LaneLimit; i++ {
		release, err := svc.Lanes().Acquire(context.Background(), "filler-"+string(rune('a'+i)))
		if err != nil {
			t.Fatalf("filling slot %d: %v", i, err)
		}
		defer release()
	}
	if rec := f.input(term.ID, f.local, "a", c.Epoch, 1, "x"); rec.Code != http.StatusTooManyRequests || termCode(rec) != "terminal_busy" {
		t.Fatalf("a terminal input with its lane full: %d %s", rec.Code, rec.Body)
	}
}

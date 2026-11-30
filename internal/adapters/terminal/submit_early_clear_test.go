package terminal

import (
	"context"
	"testing"
	"time"
)

type transientFailInput struct {
	screens []struct {
		text string
		ok   bool
	}
	step   int
	enters int
}

func (f *transientFailInput) paste(context.Context, string) error { return nil }
func (f *transientFailInput) enter(context.Context) error {
	f.enters++
	return nil
}
func (f *transientFailInput) screen(context.Context) (string, bool) {
	if f.step >= len(f.screens) {
		last := f.screens[len(f.screens)-1]
		return last.text, last.ok
	}
	cur := f.screens[f.step]
	f.step++
	return cur.text, cur.ok
}

func TestSubmitRetriesWhenEarlyCaptureFails(t *testing.T) {
	oldNudge := nudgePauses
	nudgePauses = []time.Duration{120 * time.Millisecond, 120 * time.Millisecond}
	t.Cleanup(func() { nudgePauses = oldNudge })

	before := "────────\n❯ \n────────\n"
	held := "────────\n❯ hello review\n────────\n"
	cleared := "────────\n❯ \n────────\n"

	in := &transientFailInput{
		screens: []struct {
			text string
			ok   bool
		}{
			{text: before, ok: true},  // before paste
			{text: held, ok: true},    // awaitShown confirms paste
			{text: "", ok: false},     // 40ms early check fails transiently
			{text: "", ok: false},     // 100ms early check fails transiently
			{text: held, ok: true},    // full pause check still sees held text -> must nudge!
			{text: cleared, ok: true}, // after 2nd Enter, composer cleared
		},
	}
	if err := submit(context.Background(), in, "hello review", time.Second); err != nil {
		t.Fatalf("submit = %v", err)
	}
	if in.enters != 2 {
		t.Fatalf("enters = %d, want 2 (transient early capture failure must not skip nudge Enter)", in.enters)
	}
}

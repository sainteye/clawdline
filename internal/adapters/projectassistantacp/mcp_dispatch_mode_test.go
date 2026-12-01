package projectassistantacp

import (
	"context"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestDispatchWorkModeChoosesChildOrRoot(t *testing.T) {
	for _, c := range []struct {
		args, mode string
		ok         bool
	}{
		{`{"idempotency_key":"k","brief":"b","claims":["a.go"]}`, "", true},
		{`{"idempotency_key":"k","brief":"b","claims":["a.go"],"mode":"child"}`, "", true},
		{`{"idempotency_key":"k","brief":"b","claims":[],"mode":"root"}`, pa.DispatchModeRoot, true},
		// An empty write set is read-only work for a child (2418aece).
		{`{"idempotency_key":"k","brief":"b","claims":[]}`, "", true},
		{`{"idempotency_key":"k","brief":"b"}`, "", false},
		{`{"idempotency_key":"k","brief":"b","claims":[],"mode":"root","continue_on_completion":true}`, "", false},
		{`{"idempotency_key":"k","brief":"b","claims":["a.go"],"mode":"owner"}`, "", false},
	} {
		q, ctx, err := decodeDispatchWork(context.Background(), []byte(c.args))
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.args, err, c.ok)
			continue
		}
		if c.ok && (q.Mode != c.mode || pa.DispatchChoiceFrom(ctx).Mode != c.mode) {
			t.Errorf("%s: mode = %q / %q, want %q", c.args, q.Mode, pa.DispatchChoiceFrom(ctx).Mode, c.mode)
		}
	}
}

func TestDispatchWorkKeepsAnExplicitAutoCloseOptOut(t *testing.T) {
	for _, option := range []string{"", `,"auto_close":true`, `,"auto_close":false`} {
		_, ctx, err := decodeDispatchWork(context.Background(), []byte(`{"idempotency_key":"work","title":"Keep drafts","brief":"Change drafts","claims":[]`+option+`}`))
		if err != nil {
			t.Fatal(err)
		}
		got := pa.DispatchChoiceFrom(ctx).AutoClose
		if option == `,"auto_close":false` {
			if got == nil || *got {
				t.Fatal("explicit false lost before dispatch")
			}
		} else if got != nil {
			t.Fatal("default should keep existing dispatch fingerprints")
		}
	}
}

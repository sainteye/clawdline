package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type intOrchProgressSource struct {
	live     <-chan contract.BrokerProgressEvent
	snapshot func() []contract.BrokerProgressEvent
}

func (s intOrchProgressSource) SubscribeProgress() (<-chan contract.BrokerProgressEvent, func()) {
	return s.live, func() {}
}

func (s intOrchProgressSource) RecentProgress(context.Context) ([]contract.BrokerProgressEvent, error) {
	return s.snapshot(), nil
}

type intOrchStreamRecorder struct {
	*httptest.ResponseRecorder
	flush func(string)
}

func (r *intOrchStreamRecorder) Flush() {
	r.ResponseRecorder.Flush()
	r.flush(r.Body.String())
}

func intOrchEventFrames[T any](t *testing.T, stream, event string) []T {
	t.Helper()
	var result []T
	for frame := range strings.SplitSeq(stream, "\n\n") {
		raw, ok := strings.CutPrefix(frame, "event: "+event+"\ndata: ")
		if !ok {
			continue
		}
		var payload T
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			t.Fatalf("invalid %s event: %s (%v)", event, raw, err)
		}
		result = append(result, payload)
	}
	return result
}

func TestAProgressNoteIsSentOncePerConnection(t *testing.T) {
	s := intOrchServer(t)
	local, _ := intOrchTokens(t, s)
	one := contract.BrokerProgressEvent{Seq: 1, TaskID: "t", Note: "one"}
	two := contract.BrokerProgressEvent{Seq: 2, TaskID: "u", Note: "two"}
	three := contract.BrokerProgressEvent{Seq: 3, TaskID: "t", Note: "three"}
	four := contract.BrokerProgressEvent{Seq: 4, TaskID: "t", Note: "end marker"}
	live := make(chan contract.BrokerProgressEvent, 4)
	for _, note := range []contract.BrokerProgressEvent{three, two, one, four} {
		live <- note
	}
	close(live)
	httptransport.WithEventSources(httptransport.EventSources{Progress: func() httptransport.ProgressSource {
		return intOrchProgressSource{live: live, snapshot: func() []contract.BrokerProgressEvent {
			return []contract.BrokerProgressEvent{one, three}
		}}
	}})(s.Server)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	rec := &intOrchStreamRecorder{ResponseRecorder: httptest.NewRecorder(), flush: func(body string) {
		if strings.Contains(body, "end marker") {
			cancel()
		}
	}}
	s.Handler().ServeHTTP(rec, intOrchRequest(http.MethodGet, "/v1/events", "", local, "", "").WithContext(ctx))
	var got []int64
	for _, frame := range intOrchEventFrames[contract.BrokerProgressFrame](t, rec.Body.String(), "orchestrator-progress") {
		for _, note := range frame.Notes {
			got = append(got, note.Seq)
		}
	}
	if want := []int64{1, 3, 2, 4}; !reflect.DeepEqual(got, want) {
		t.Fatalf("progress sequence = %v, want %v", got, want)
	}
}

func TestAStreamThatFellBehindIsToldTheNewestRevision(t *testing.T) {
	s := intOrchServer(t)
	local, _ := intOrchTokens(t, s)
	httptransport.WithEventSources(httptransport.EventSources{Progress: func() httptransport.ProgressSource {
		return intOrchProgressSource{snapshot: func() []contract.BrokerProgressEvent {
			for i := 0; i < 100; i++ {
				s.PublishScreen("%1", fmt.Sprintf("rev-%02d", i))
			}
			s.PublishScreen("%2", "other")
			return nil
		}}
	}})(s.Server)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	rec := &intOrchStreamRecorder{ResponseRecorder: httptest.NewRecorder(), flush: func(body string) {
		if strings.Contains(body, "other") {
			cancel()
		}
	}}
	s.Handler().ServeHTTP(rec, intOrchRequest(http.MethodGet, "/v1/events", "", local, "", "").WithContext(ctx))
	got := intOrchEventFrames[contract.ScreenEvent](t, rec.Body.String(), "screen")
	if len(got) != 2 || got[0].ID != "%1" || got[0].Revision != "rev-99" || got[1].ID != "%2" || got[1].Revision != "other" {
		t.Fatalf("screen revisions: %+v", got)
	}
	if reading := s.ScreenEventReading(); reading.Counters.Coalesced != 99 || reading.Counters.Disconnected != 0 {
		t.Fatalf("screen capacity reading: %+v", reading)
	}
}

func TestAStreamTooFarBehindIsEndedAndCounted(t *testing.T) {
	s := intOrchServer(t)
	local, _ := intOrchTokens(t, s)
	ready, resume := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	httptransport.WithEventSources(httptransport.EventSources{Progress: func() httptransport.ProgressSource {
		return intOrchProgressSource{snapshot: func() []contract.BrokerProgressEvent {
			close(ready)
			select {
			case <-resume:
			case <-ctx.Done():
			}
			return nil
		}}
	}})(s.Server)
	slow := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Handler().ServeHTTP(slow, intOrchRequest(http.MethodGet, "/v1/events", "", local, "", "").WithContext(ctx))
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("slow stream did not subscribe")
	}
	for i := int64(0); i <= httptransport.CapacityLimit(capacity.SSEScreenPending); i++ {
		s.PublishScreen(fmt.Sprintf("%%%d", i), "r")
	}
	close(resume)
	select {
	case <-done:
		if ctx.Err() != nil {
			t.Fatal("slow stream ended only when the request timed out")
		}
	case <-ctx.Done():
		t.Fatal("slow stream stayed open after exceeding the bound")
	}
	if reading := s.ScreenEventReading(); reading.Counters.Disconnected != 1 || reading.Used != 0 {
		t.Fatalf("disconnect capacity reading: %+v", reading)
	}
	httptransport.WithEventSources(httptransport.EventSources{Progress: func() httptransport.ProgressSource {
		return intOrchProgressSource{snapshot: func() []contract.BrokerProgressEvent {
			s.PublishScreen("%fresh", "r")
			return nil
		}}
	}})(s.Server)
	fresh := &intOrchStreamRecorder{ResponseRecorder: httptest.NewRecorder(), flush: func(body string) {
		if strings.Contains(body, "%fresh") {
			cancel()
		}
	}}
	s.Handler().ServeHTTP(fresh, intOrchRequest(http.MethodGet, "/v1/events", "", local, "", "").WithContext(ctx))
	got := intOrchEventFrames[contract.ScreenEvent](t, fresh.Body.String(), "screen")
	if len(got) != 1 || got[0].ID != "%fresh" {
		t.Fatalf("reconnected stream revisions: %+v", got)
	}
}

func TestAPictureStoredIsMeasuredAtOnce(t *testing.T) {
	t.Setenv("CLAWDLINE_NEXT_TICK", "1h")
	s := intOrchCapacityServer(t)
	svc := s.sessionService().(*sessions.Service)
	intOrchStartCapacityFixture(t, s)
	waitFor := func(want int64) {
		t.Helper()
		intOrchWaitForCapacity(t, s, func(d contract.CapacityDiagnostics) bool {
			e := intOrchCapacityEntry(t, d, capacity.ArtifactsDrops)
			return e.Used != nil && *e.Used == want
		})
	}
	waitFor(0)
	if _, err := svc.ActionPictures().Drops.Store([]byte("png"), time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(3)
}

package cloud

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReadLaneLimiterSlotsPressureAndReadings(t *testing.T) {
	var lim readLaneLimiter
	reads := make(chan pending, 2)
	follows := make(chan struct{}, 2)
	refusals := make(chan laneRefusal, 2)
	lim.configure(reads, follows, refusals)

	if !lim.queueConfigured() {
		t.Fatal("expected queueConfigured=true")
	}
	rCap, refCap := lim.queueCapacities()
	if rCap != 2 || refCap != 2 {
		t.Fatalf("unexpected capacities: reads=%d refusals=%d", rCap, refCap)
	}

	// Fill all concurrency slots plus one waiting read to trigger pressure logging.
	req := Inbound{Channel: "r/m1/s1", Plaintext: []byte(`{"type":"sessions.snapshot"}`)}
	reads <- pending{request: req, queuedAt: time.Now()}
	flights := make([]*readFlight, 0, CloudReadConcurrencyLimit)
	for i := 0; i < CloudReadConcurrencyLimit; i++ {
		f := lim.takeSlot(pending{request: req, queuedAt: time.Now()})
		lim.markHandled(f, time.Now())
		flights = append(flights, f)
	}

	var logMu sync.Mutex
	var logs []string
	logf := func(format string, args ...any) {
		logMu.Lock()
		logs = append(logs, format)
		logMu.Unlock()
	}
	lim.observePressure(req, logf)
	lim.recordQueueRefused()
	lim.recordRefusalDropped()

	active, waiting := lim.readings()
	if active.Used != CloudReadConcurrencyLimit || waiting.Used != 1 || waiting.Counters.Refused != 1 {
		t.Fatalf("unexpected lane readings: active=%+v waiting=%+v", active, waiting)
	}
	if !strings.Contains(waiting.Note, "holds 2") {
		t.Fatalf("expected non-default queue note, got %q", waiting.Note)
	}
	if ref := lim.refusalReading(); ref.Counters.Dropped != 1 {
		t.Fatalf("expected refusal dropped=1, got %+v", ref)
	}

	<-reads
	for _, f := range flights {
		lim.releaseSlot(f, logf)
	}
	if lim.activeCount() != 0 {
		t.Fatalf("expected activeCount=0 after releasing all slots, got %d", lim.activeCount())
	}
	logMu.Lock()
	gotLogs := len(logs)
	logMu.Unlock()
	if gotLogs < CloudReadConcurrencyLimit+1 {
		t.Fatalf("expected pressure snapshot + release logs for observed slots, got %d", gotLogs)
	}
}

package cloud

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIngressSchedulerCommandOverflowAndSerialOrder(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	requests := make(chan Inbound, 16)
	ingressRefusals := make(chan Inbound)
	var limiter readLaneLimiter

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	var closeInputsOnce sync.Once
	closeInputs := func() {
		closeInputsOnce.Do(func() {
			close(requests)
			close(ingressRefusals)
		})
	}

	var mu sync.Mutex
	var executed []uint64
	var busyLimits []int
	busyCh := make(chan string, 4)

	sched := &ingressScheduler{
		readLane:        &limiter,
		queueDepth:      1, // 1 executing + 1 queued; 3rd command overflows
		requests:        requests,
		ingressRefusals: ingressRefusals,
		currentService:  func() Service { return Service{} },
		answer: func(_ context.Context, _ Service, req Inbound) bool {
			if req.Sequence == 1 {
				close(firstStarted)
				<-releaseFirst
			}
			mu.Lock()
			executed = append(executed, req.Sequence)
			mu.Unlock()
			return true
		},
		refuseBusy: func(_ context.Context, _ Service, _ Inbound, lane string, limit int) bool {
			mu.Lock()
			busyLimits = append(busyLimits, limit)
			mu.Unlock()
			busyCh <- lane
			return true
		},
	}

	done := make(chan error, 1)
	go func() { done <- sched.run(ctx) }()
	defer func() {
		cancel()
		release()
		closeInputs()
		<-done
	}()

	cmd := []byte(`{"type":"send","id":"s1","text":"hi"}`)
	requests <- Inbound{Sender: "v1", Sequence: 1, Plaintext: cmd}
	<-firstStarted
	// Sequence 2 fills the depth-1 command buffer; sequence 3 overflows it.
	requests <- Inbound{Sender: "v1", Sequence: 2, Plaintext: cmd}
	requests <- Inbound{Sender: "v1", Sequence: 3, Plaintext: cmd}

	select {
	case lane := <-busyCh:
		if lane != "command lane" {
			t.Fatalf("busy lane = %q, want %q", lane, "command lane")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for command lane busy refusal")
	}

	release()
	closeInputs()
	if err := <-done; err != nil {
		t.Fatalf("sched.run returned error: %v", err)
	}
	// Put nil back so defer's <-done does not block.
	done <- nil

	mu.Lock()
	defer mu.Unlock()
	if len(executed) != 2 || executed[0] != 1 || executed[1] != 2 {
		t.Fatalf("executed order = %v, want [1 2]", executed)
	}
	if len(busyLimits) != 1 || busyLimits[0] != 1 {
		t.Fatalf("busy limits = %v, want [1]", busyLimits)
	}
}

func TestIngressSchedulerReadQueueOverflowAndRefusalDropCounting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	requests := make(chan Inbound, 32)
	ingressRefusals := make(chan Inbound, 4)
	var limiter readLaneLimiter

	workersBusy := make(chan struct{}, CloudReadConcurrencyLimit)
	releaseReads := make(chan struct{})
	refusalStarted := make(chan struct{}, 1)
	releaseRefusal := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() {
		releaseOnce.Do(func() {
			close(releaseReads)
			close(releaseRefusal)
		})
	}
	var closeInputsOnce sync.Once
	closeInputs := func() {
		closeInputsOnce.Do(func() {
			close(requests)
			close(ingressRefusals)
		})
	}
	var ingressDropped atomic.Int32

	sched := &ingressScheduler{
		readLane:          &limiter,
		queueDepth:        16,
		readQueueDepth:    1,
		refusalQueueDepth: 1,
		requests:          requests,
		ingressRefusals:   ingressRefusals,
		currentService:    func() Service { return Service{} },
		answer: func(_ context.Context, _ Service, _ Inbound) bool {
			workersBusy <- struct{}{}
			<-releaseReads
			return true
		},
		refuseBusy: func(_ context.Context, _ Service, _ Inbound, _ string, _ int) bool {
			select {
			case refusalStarted <- struct{}{}:
			default:
			}
			<-releaseRefusal
			return true
		},
		ingressUnanswered: func(_ Inbound, _ string) {
			ingressDropped.Add(1)
		},
	}

	done := make(chan error, 1)
	go func() { done <- sched.run(ctx) }()
	defer func() {
		cancel()
		releaseAll()
		closeInputs()
		<-done
	}()

	readBody := []byte(`{"type":"places"}`)
	// Occupy workers one by one so a single-core scheduler (GOMAXPROCS=1) cannot
	// overflow the depth-1 read queue before all 8 workers start running.
	for i := uint64(1); i <= CloudReadConcurrencyLimit; i++ {
		requests <- Inbound{Sender: "v1", Sequence: i, Plaintext: readBody}
		select {
		case <-workersBusy:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for read worker %d to start", i)
		}
	}

	// Fill the 1-slot read queue, then overflow it once to block the single
	// refusal worker on releaseRefusal.
	requests <- Inbound{Sender: "v1", Sequence: 100, Plaintext: readBody}
	requests <- Inbound{Sender: "v1", Sequence: 101, Plaintext: readBody}
	select {
	case <-refusalStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for refusal worker to take first busy reply")
	}

	// Fill the 1-slot refusal buffer (seq 102) and force one drop (seq 103),
	// then wait until the dispatcher has definitively recorded that drop before
	// sending an ingress refusal on the separate ingressRefusals channel.
	requests <- Inbound{Sender: "v1", Sequence: 102, Plaintext: readBody}
	requests <- Inbound{Sender: "v1", Sequence: 103, Plaintext: readBody}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if limiter.refusalReading().Counters.Dropped >= 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if limiter.refusalReading().Counters.Dropped < 1 {
		t.Fatal("timed out waiting for refusal queue to saturate before ingress refusal")
	}

	ingressRefusals <- Inbound{Sender: "v1", Sequence: 200, Plaintext: readBody}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ingressDropped.Load() >= 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	_, waiting := limiter.readings()
	ref := limiter.refusalReading()
	if waiting.Counters.Refused < 3 {
		t.Fatalf("read queue refused = %d, want >= 3", waiting.Counters.Refused)
	}
	if ref.Counters.Dropped < 2 {
		t.Fatalf("refusal dropped = %d, want >= 2", ref.Counters.Dropped)
	}
	if ingressDropped.Load() < 1 {
		t.Fatalf("ingress unanswered = %d, want >= 1", ingressDropped.Load())
	}

	releaseAll()
	closeInputs()
	if err := <-done; err != nil {
		t.Fatalf("sched.run returned error: %v", err)
	}
	done <- nil
}

func TestIngressSchedulerCancellationSkipsQueuedCommands(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	requests := make(chan Inbound, 4)
	ingressRefusals := make(chan Inbound)
	var limiter readLaneLimiter

	firstStarted := make(chan struct{})
	syncReadStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	var ranSecond atomic.Bool

	sched := &ingressScheduler{
		readLane:        &limiter,
		queueDepth:      4,
		requests:        requests,
		ingressRefusals: ingressRefusals,
		currentService:  func() Service { return Service{} },
		answer: func(_ context.Context, _ Service, req Inbound) bool {
			switch req.Sequence {
			case 1:
				close(firstStarted)
				<-releaseFirst
			case 2:
				ranSecond.Store(true)
			case 3:
				close(syncReadStarted)
			}
			return true
		},
		refuseBusy: func(_ context.Context, _ Service, _ Inbound, _ string, _ int) bool { return true },
	}

	done := make(chan error, 1)
	go func() { done <- sched.run(ctx) }()
	defer func() {
		cancel()
		release()
		<-done
	}()

	cmd := []byte(`{"type":"send","id":"s1","text":"hi"}`)
	readBody := []byte(`{"type":"places"}`)
	requests <- Inbound{Sender: "v1", Sequence: 1, Plaintext: cmd}
	<-firstStarted
	// Enqueue sequence 2 on the command lane followed by an independent read
	// (sequence 3) on the same requests channel. Once sequence 3 reaches its
	// read worker, the single-goroutine dispatcher has already placed sequence 2
	// into the commands channel.
	requests <- Inbound{Sender: "v1", Sequence: 2, Plaintext: cmd}
	requests <- Inbound{Sender: "v1", Sequence: 3, Plaintext: readBody}
	select {
	case <-syncReadStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for barrier read after queued command")
	}

	cancel()
	release()

	if err := <-done; err != context.Canceled {
		t.Fatalf("sched.run err = %v, want context.Canceled", err)
	}
	done <- nil
	if ranSecond.Load() {
		t.Fatal("queued command ran after context cancellation")
	}
}

package projectassistantacp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
)

func TestFailureDropsQueuedRequestBeforeNativeWrite(t *testing.T) {
	input, stdin, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	defer stdin.Close()
	stdout, output := io.Pipe()
	defer stdout.Close()
	defer output.Close()

	p := &Process{stdin: stdin, stdout: stdout, write: make(chan struct{}, 1)}
	sinkStarted, releaseSink := make(chan struct{}), make(chan struct{})
	c, err := NewClient(p, testLimits(), testFence(), func(context.Context, app.ProtocolEvent) error {
		close(sinkStarted)
		<-releaseSink
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.session.id, c.turn.id = "synthetic-session", "turn"
	c.mu.Unlock()

	if !c.enqueue(incoming{f: frame{
		Method: "session/update",
		Params: []byte(`{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"one"}}}`),
	}}) {
		t.Fatal("first update was not queued")
	}
	select {
	case <-sinkStarted:
	case <-time.After(time.Second):
		t.Fatal("first update did not enter sink")
	}

	if !c.enqueue(incoming{f: frame{ID: []byte("71"), Method: "unknown/synthetic"}}) {
		t.Fatal("second frame was not queued")
	}

	// Simulate the exact race window where fail() has recorded c.session.failure under
	// c.mu while c.queue has not been closed yet and the sink is finishing.
	c.mu.Lock()
	c.session.failure = errors.New("synthetic failure")
	close(releaseSink)

	reply := make(chan string, 1)
	go func() {
		line, err := bufio.NewReader(input).ReadString('\n')
		if err == nil {
			reply <- line
		}
	}()

	// Hold c.mu briefly so consume() dequeues item #71 from Queue.mu and blocks
	// on c.mu, then release c.mu and finish fail() teardown.
	time.Sleep(30 * time.Millisecond)
	c.mu.Unlock()
	c.fail(errors.New("synthetic failure"))
	<-c.life.workerDone

	select {
	case line := <-reply:
		t.Fatalf("queued request wrote a reply after failure was recorded: %s", line)
	case <-time.After(150 * time.Millisecond):
	}
}

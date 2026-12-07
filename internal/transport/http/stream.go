package http

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
)

// streamTick is how often this daemon looks at the machine for the stream.
func StreamTick() time.Duration {
	if v := os.Getenv("CLAWDLINE_NEXT_STREAM"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 250*time.Millisecond {
			return d
		}
	}
	return 2 * time.Second
}

// heartbeat is how often the stream says something even when nothing changed.
//
// A stream that goes quiet is indistinguishable from a stream that died, to
// every proxy between here and the browser and to the browser itself. The
// comment costs two bytes and removes that ambiguity.
const heartbeat = 15 * time.Second

// ownEvents publishes this daemon's own stream.
//
// The `orchestrator` frame is this daemon's task list, which reads the Swift
// app's store (read-only) and adds its own tasks; see tasksPayload.
func (s *Server) ownEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeRefusal(w, http.StatusInternalServerError, "no_flush",
			"this connection cannot stream")
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	// Nothing should buffer an event stream on the way to the client. Local
	// proxies and reverse proxies both honour this, and without it the console
	// looks frozen for as long as the buffer takes to fill.
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// The tick is the producer's, shared by every stream and the Cloud
	// publisher (producer.go). What this connection does with each product is
	// its own: it sends what differs from what it last told this client.
	var lists SessionEventSource
	var ticks <-chan struct{}
	if s.ext != nil && s.ext.events.Sessions != nil {
		lists = s.ext.events.Sessions()
		subscription, updates := lists.Subscribe()
		defer lists.Unsubscribe(subscription)
		ticks = updates
	}
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()

	// last is the part of the payload that carries information, so an unchanged
	// machine does not wake the client. The timestamp and the counters are
	// excluded deliberately: they differ on every read by construction, and
	// comparing them would make every tick look like news. So is the working
	// line's clock (changeIdentity).
	var last []byte
	send := func(event SessionEvent) {
		if event.Identity == nil || bytes.Equal(event.Identity, last) {
			return
		}
		last = event.Identity
		payload, err := json.Marshal(event.Payload)
		if err != nil {
			return
		}
		fmt.Fprintf(w, "event: sessions\nid: %d\ndata: %s\n\n", event.Generation, payload)
		flusher.Flush()
	}

	// The task list rides the same stream, as it does from the Swift app: a
	// task is briefed and finishes on its own clock, without the session list
	// changing. Sent when its rows change, compared without `at`.
	var lastTasks []byte
	sendTasks := func(list contract.TaskList) {
		body, err := json.Marshal(struct {
			Tasks any
			Page  any
			Store any
		}{list.Tasks, list.Page, list.Store})
		if err != nil || bytes.Equal(body, lastTasks) {
			return
		}
		lastTasks = body
		payload, err := json.Marshal(list)
		if err != nil {
			return
		}
		fmt.Fprintf(w, "event: orchestrator\ndata: %s\n\n", payload)
		flusher.Flush()
	}

	// A moved screen rides this stream too, and it is the only frame here that
	// is not on the tick: a pane that wrote something is news the moment tmux
	// says so, about four milliseconds later, and putting it on a two-second
	// clock would turn the live screen back into the sampler it exists not to
	// be. Only the revision travels — the screen itself is fetched through the
	// authenticated GET, exactly as a transcript append is.
	token, screens := s.screenBus.subscribe()
	defer s.screenBus.unsubscribe(token)
	// The broker's progress notes ride here too (events.go, progressFeed).
	feed := s.openProgress()
	defer feed.close()

	// The first frame goes out at once. A client that had to wait one tick to
	// see anything would show an empty fleet for two seconds, and an empty
	// fleet is a statement.
	if lists.Snapshot != nil {
		send(lists.Snapshot())
		if list, err := lists.TaskList(); err == nil {
			sendTasks(list)
		}
	}
	feed.snapshot(r.Context(), w, flusher)

	for {
		select {
		case <-r.Context().Done():
			return
		case <-screens.ready:
			// Whatever is waiting, newest revision of each screen that moved.
			for _, moved := range s.screenBus.take(screens) {
				payload, err := json.Marshal(moved)
				if err != nil {
					continue
				}
				fmt.Fprintf(w, "event: screen\ndata: %s\n\n", payload)
			}
			flusher.Flush()
		case <-screens.gone:
			// The bus ended this stream: too many screens moved while it was
			// not reading. Ending the response is how the page learns it; its
			// EventSource reconnects and everything is read afresh (N19).
			return
		case note, ok := <-feed.notes:
			if ok {
				feed.write(w, flusher, note)
			} else {
				feed.notes = nil
			}
		case <-ticks:
			// The newest product, whichever tick it came from: a stream that
			// fell behind sends the machine as it is now, once.
			if snapshot, ok := lists.PeekSnapshot(); ok {
				send(snapshot)
			}
			if list, ok := lists.PeekTasks(); ok {
				sendTasks(list)
			}
		case <-beat.C:
			fmt.Fprint(w, ": still here\n\n")
			flusher.Flush()
		}
	}
}

package voicecopilot

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// A preview has no stored receipt or LLM pass. It may use the Whisper slot
// only while it is idle, and the stopped recording still owns the final draft.
func (s *Service) voicePreviewRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST.")
		return
	}
	if !httptransport.MaySend(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "This device may read, and not send.")
		return
	}
	samples, ok := voiceSamplesWithin(w, r, capacity.MaximumWhisperPreviewBodyBytes, capacity.WhisperPreviewSeconds*time.Second,
		"Send a shorter preview recording.")
	if !ok {
		return
	}
	if !voiceTryPreview() {
		httptransport.WriteRefusal(w, http.StatusTooManyRequests, "busy", "Whisper is busy with another recording.")
		return
	}
	defer voiceLeave()

	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), capacity.MaximumWhisperPreviewMilliseconds*time.Millisecond)
	defer cancel()
	text, err := voiceEngine(s).Transcribe(ctx, samples)
	if err != nil {
		writeVoiceFailure(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, contract.VoiceResult{Text: text, Ms: time.Since(started).Milliseconds()})
}

func voiceTryPreview() bool {
	voiceQueued.Lock()
	defer voiceQueued.Unlock()
	if voiceQueued.n != 0 {
		return false
	}
	voiceQueued.n++
	return true
}

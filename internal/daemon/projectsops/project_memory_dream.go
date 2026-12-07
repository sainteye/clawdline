package projectsops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *Service) projectMemoryDreamRoute(w http.ResponseWriter, r *http.Request, placeID, name, action string) {
	method := http.MethodGet
	if name != "" {
		method = http.MethodPost
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "")
		return
	}
	if (action != "memory-search" && r.URL.RawQuery != "") || action != "review" && (r.ContentLength != 0 || len(r.TransferEncoding) != 0) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "")
		return
	}
	if name != "" && !httptransport.MachineAuthed(r) && !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "")
		return
	}
	project, found := s.runtime.Project(r.Context(), placeID)
	if !found {
		httptransport.WriteRefusal(w, http.StatusNotFound, "project_not_found", "")
		return
	}
	key, ok := memory.KeyFor(project.Path)
	if !ok {
		httptransport.WriteRefusal(w, http.StatusNotFound, "project_not_found", "")
		return
	}
	store := s.memory
	if action == "memory-search" {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(query) != 1 || len(query["query"]) != 1 {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "")
			return
		}
		matches, err := store.Search(key, query.Get("query"))
		if err != nil {
			writeMemoryRefusal(w, err)
			return
		}
		httptransport.WriteJSON(w, struct {
			Matches []string `json:"matches"`
		}{matches})
		return
	}
	if name != "" {
		var result memory.Outcome
		var err error
		switch action {
		case "restore":
			result, err = store.Restore(key, name)
		case "review":
			body, readErr := io.ReadAll(io.LimitReader(r.Body, memoryRequestBodyLimit+1))
			if readErr != nil || len(body) > memoryRequestBodyLimit {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "")
				return
			}
			var review memory.ReviewRequest
			decoder := json.NewDecoder(bytes.NewReader(body))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&review) != nil || decoder.Decode(new(any)) != io.EOF {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "")
				return
			}
			result, err = store.Review(key, name, review)
		}
		if errors.Is(err, memory.ErrReviewStale) {
			httptransport.WriteRefusal(w, http.StatusConflict, "memory_review_stale", "")
			return
		}
		if err != nil {
			writeMemoryRefusal(w, err)
			return
		}
		httptransport.WriteJSON(w, contract.ProjectMemoryWriteAnswer{Name: name, Outcome: contract.ProjectMemoryOutcome(result)})
		return
	}
	plan, err := store.PlanDream(key)
	if err != nil {
		writeMemoryRefusal(w, err)
		return
	}
	httptransport.WriteJSON(w, plan)
}

// MaintainProjectMemory runs the rule pass and then the model dream. Neither
// waits for working Sessions: the person decided on 2026-11-29 that a
// repository with Sessions always at work must still get its memory tidied,
// and both passes write only entries unchanged since they read them. Both
// still wait for five minutes without a memory write.
func (s *Service) MaintainProjectMemory(ctx context.Context) {
	ticker := time.NewTicker(memory.DreamQuietTime)
	defer ticker.Stop()
	idle := func(string) bool { return false }
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			err := s.memory.MaintainDreams(ctx, now, idle)
			if err != nil && ctx.Err() == nil {
				log.Printf("project memory maintenance: %v", err)
			}
			s.dreamProjectMemory(ctx, now, idle)
		}
	}
}

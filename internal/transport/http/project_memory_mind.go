package http

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/adapters/planner"
)

// projectMemoryDream runs one Project memory dream turn. Tests replace it.
var projectMemoryDream = func(ctx context.Context, assistant, system, material, schema string) ([]byte, error) {
	return planner.New().ProjectDream(ctx, assistant, system, material, schema)
}

// projectMemoryQuotaNear is an optional test override for checking whether an
// assistant's plan usage is past 75%; nil reads this Server's own quotaReader.
var projectMemoryQuotaNear func(assistant string, now time.Time) bool

func (s *Server) isProjectMemoryQuotaNear(assistant string, now time.Time) bool {
	if projectMemoryQuotaNear != nil {
		return projectMemoryQuotaNear(assistant, now)
	}
	quota := s.quotaReader().Observe(assistant, now)
	if quota.Stale {
		return false
	}
	for _, window := range quota.Windows {
		if window.Hit || window.UsedPercent != nil && *window.UsedPercent > 75 {
			return true
		}
	}
	return false
}

// mindRetry is how long a Project whose dream failed waits before the next
// attempt, so a broken assistant is not asked every five minutes.
const mindRetry = time.Hour

var (
	mindMu      sync.Mutex
	mindRunning bool
	mindFailed  = map[string]time.Time{}
)

// dreamProjectMemory starts one background pass over the Projects whose
// model dream is due, unless one is already running (docs/project-memory.md).
func (s *Server) dreamProjectMemory(ctx context.Context, now time.Time, busy func(string) bool) {
	mindMu.Lock()
	if mindRunning {
		mindMu.Unlock()
		return
	}
	mindRunning = true
	mindMu.Unlock()
	go func() {
		defer func() {
			mindMu.Lock()
			mindRunning = false
			mindMu.Unlock()
		}()
		store := s.memoryStore()
		keys, err := store.MindKeys()
		if err != nil {
			return
		}
		for _, key := range keys {
			if ctx.Err() != nil {
				return
			}
			mindMu.Lock()
			failed := now.Sub(mindFailed[key]) < mindRetry
			mindMu.Unlock()
			if busy(key) || failed {
				continue
			}
			if err := s.dreamOneProject(ctx, store, key, now); err != nil {
				mindMu.Lock()
				mindFailed[key] = now
				mindMu.Unlock()
				// Only the error class: a model's answer can quote memory.
				log.Printf("project memory dream for %s failed: %s", key, mindFailure(err))
			}
		}
	}()
}

func mindFailure(err error) string {
	switch {
	case errors.Is(err, planner.ErrNoPlanner):
		return "no assistant"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "stopped"
	}
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return "unreadable answer"
	}
	return "model or store"
}

func dreamOneProject(ctx context.Context, store *memory.Store, key string, now time.Time) error {
	return (*Server)(nil).dreamOneProject(ctx, store, key, now)
}

func (s *Server) dreamOneProject(ctx context.Context, store *memory.Store, key string, now time.Time) error {
	in, due, err := store.MindDue(key, now)
	if err != nil || !due {
		return err
	}
	var raw []byte
	err = planner.ErrNoPlanner
	for _, assistant := range []string{"claude", "codex"} {
		if s.isProjectMemoryQuotaNear(assistant, now) {
			log.Printf("project memory dream for %s waits: %s usage is past 75%%", key, assistant)
			return nil
		}
		raw, err = projectMemoryDream(ctx, assistant, memory.MindPrompt, in.Material, memory.MindSchema)
		if !errors.Is(err, planner.ErrNoPlanner) {
			break
		}
	}
	if err != nil {
		return err
	}
	var plan memory.MindPlan
	if err := json.Unmarshal(raw, &plan); err != nil {
		return err
	}
	run, err := store.ApplyMind(in, plan, uuid.NewString(), time.Now(), false)
	if err != nil {
		return err
	}
	applied := 0
	for _, m := range run.Merged {
		if m.Applied {
			applied++
		}
	}
	log.Printf("project memory dream for %s: read %d notes, archived %d, merged %d (%d for review), rewrote %d, regrouped %d, refused %v",
		key, run.Focus, len(run.Archived), applied, len(run.Merged)-applied, len(run.Rewritten), len(run.Regrouped), run.Refused)
	return nil
}

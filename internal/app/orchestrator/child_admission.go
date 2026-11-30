package orchestrator

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
)

// ModelAdmission is the Broker's view of what each assistant offers.
type ModelAdmission struct {
	// ModelOffered answers whether assistant's own model list offers model,
	// and the values it does offer. It must answer at once and say offered
	// when no such list is at hand: only a list proves a model is gone. Nil
	// admits every model and leaves the check to the child's launch.
	ModelOffered func(assistant, model string) (offered bool, available []string)
}

// checkChildLaunch refuses, before a task, a checkout or a tab exists, a
// child this machine cannot open (capability.go, broker-design #43) or a
// model its assistant does not offer, naming the values it does.
func (b *Broker) checkChildLaunch(ctx context.Context, record Record) error {
	if projects.OwnedAssistant(record.Assistant) {
		if !b.ownedChildAvailableFor(ctx, record.Assistant) {
			return refuse(http.StatusUnprocessableEntity, "provider_permission_unsupported",
				"Antigravity owned dispatch is unavailable.")
		}
	} else if err := b.checkChildCapability(ctx); err != nil {
		return err
	}
	if available, refused := b.modelNotOffered(record.Assistant, record.Model); refused {
		return refuseWith(http.StatusUnprocessableEntity, "model_not_offered",
			"The model this task would run is not one the assistant offers; nothing was recorded or opened. Name one of available, or change the saved default.",
			map[string]any{"assistant": record.Assistant, "model": b.effectiveModel(record.Assistant, record.Model), "available": available})
	}
	return nil
}

// effectiveModel is the model a child is launched with: the one the task
// names, else the machine's saved default (spawn applies the same rule).
func (b *Broker) effectiveModel(assistant, model string) string {
	if model == "" && b.DefaultModel != nil {
		model = b.DefaultModel(assistant)
	}
	return model
}

// modelNotOffered reports a model the assistant's own list does not offer,
// with the values it does, so a dispatch is refused before a task, a checkout
// or a tab exists rather than by the child's launch.
func (b *Broker) modelNotOffered(assistant, model string) ([]string, bool) {
	model = b.effectiveModel(assistant, model)
	if b.ModelOffered == nil || model == "" {
		return nil, false
	}
	offered, available := b.ModelOffered(assistant, model)
	return available, !offered
}

// admitDispatch takes one ticket from the rate window, or refuses.
func (b *Broker) admitDispatch() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	kept := b.dispatches[:0]
	for _, at := range b.dispatches {
		if now.Sub(at) < rateWindow {
			kept = append(kept, at)
		}
	}
	b.dispatches = kept
	limit := b.machineChildren()
	if limit < 10 {
		limit = 10
	}
	if len(b.dispatches) >= limit {
		return refuse(http.StatusTooManyRequests, "rate_limited",
			"Too many dispatches; wait a few minutes.")
	}
	b.dispatches = append(b.dispatches, now)
	return nil
}

// refundDispatch gives the ticket back when the dispatch did not happen. A
// refusal that consumed a ticket punishes a caller for asking correctly.
func (b *Broker) refundDispatch() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := len(b.dispatches); n > 0 {
		b.dispatches = b.dispatches[:n-1]
	}
}

func (b *Broker) planChildCheckout(ctx context.Context, record Record) (Record, string, []store.Effect, []Warning, error) {
	var warnings []Warning
	cwd := record.ProjectDir
	var effects []store.Effect
	if record.Isolation == IsolationWorktree {
		var (
			w    *Worktree
			more []Warning
			err  error
		)
		if record.Gate != nil {
			w, more, err = b.planGateWorktree(ctx, record)
		} else {
			w, more, err = b.planWorktree(ctx, record)
		}
		if err != nil {
			return Record{}, "", nil, nil, err
		}
		// Made after the task is recorded, never before (G14): the checkout is
		// an effect the task's creation owes, recorded with it as intent.
		payload, _ := json.Marshal(worktreeEffect{Repository: w.Repository, Path: w.Path, Branch: w.Branch, Base: w.Base, Detached: w.Detached})
		effects = append(effects, store.Effect{Kind: EffectWorktree, Subject: record.ID, Payload: payload})
		warnings = append(warnings, more...)
		record.Worktree = w
		record.Repository = w.Repository
		// The claims hold no lease in the shared tree — the work went
		// somewhere else — and they are **kept**, unchanged, as the declared
		// write set this branch lands (D21). The first version of this broker
		// emptied them here and stored nothing in their place, while its own
		// comment and the schema both said they were kept.
		if len(record.Claims) > 0 {
			warnings = append(warnings, Warning{
				Code:  "claims_ignored_for_worktree",
				Paths: sortedUnique(record.Claims),
				Message: "Claims inside project_dir reserve nothing in the shared tree because this task uses an " +
					"isolated worktree; they are kept as its declared_writes, the set its branch lands.",
			})
		}
		source := w.Repository
		if record.Gate != nil {
			source = record.Gate.Candidate.Worktree
		}
		rel, relErr := filepath.Rel(source, record.ProjectDir)
		if relErr != nil || strings.HasPrefix(rel, "..") {
			rel = "."
		}
		cwd = filepath.Clean(filepath.Join(w.Path, rel))
	}
	return record, cwd, effects, warnings, nil
}

func (b *Broker) launchAcceptedChild(ctx context.Context, record Record, cwd, secret, hash string, opening func(), ids []int64) {
	launch, cancel := effectContext(ctx)
	go func() {
		defer cancel()
		defer opening()
		if _, err := b.finishChildDispatch(launch, record, cwd, secret, hash, opening, nil, ids); err != nil {
			log.Printf("broker: accepted Bot task %s could not record its opening: %v", record.ID, err)
		}
	}()
}

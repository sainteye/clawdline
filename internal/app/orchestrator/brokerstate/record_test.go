package brokerstate

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
	"github.com/sainteye/clawdline/internal/domain/task"
)

func TestRecordJSONRoundTripFlatSchema(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	reqWindow := int64(200000)
	launchWindow := int64(180000)
	orig := Record{
		Protocol:            Protocol,
		ID:                  "11111111-1111-1111-1111-111111111111",
		Kind:                "implement",
		Assistant:           "codex",
		PermissionMode:      "workspace-write",
		Claims:              []string{"a.go"},
		Isolation:           IsolationWorktree,
		LeaseScope:          LeaseWorktree,
		ProjectDir:          "/repo",
		Repository:          "/repo",
		Dir:                 "/tasks/1",
		Title:               "title",
		Instructions:        "do the thing",
		Deliverables:        []string{"out.txt"},
		TimeoutMinutes:      30,
		CreatedAt:           now,
		Root:                &model.RootRef{SessionID: "root-1", Assistant: "claude"},
		WorkID:              "work-1",
		Callback:            &model.Callback{},
		State:               model.StateSuccess,
		Worktree:            &Worktree{Repository: "/repo", Path: "/wt", Branch: "b", Base: "abc"},
		ChildTerminalID:     "term-1",
		ChildBackend:        "tmux",
		ChildConversationID: "conv-1",
		SpawnedAt:           now.Add(time.Second),
		AcceptedAt:          now.Add(2 * time.Second),
		FinishedAt:          now.Add(3 * time.Second),
		Result:              &task.Result{Status: "success", Summary: "done"},
		Verdict:             "ok",
		Landing:             &Landing{State: model.LandingLanded, Target: "main"},
		Notice:              &model.Notice{ID: "ignored-in-json"},
		RecordLaunchOptions: RecordLaunchOptions{
			Model:                "gpt-5.4",
			ReasoningEffort:      "high",
			Persona:              "builder",
			AutoCompactRequested: &reqWindow,
			AutoCompactWindow:    &launchWindow,
			AssistantQuota:       &AssistantQuotaDecision{ReadAt: now},
			SharedGoCache:        &resourcesvc.ChildGoCache{},
			Dispatcher:           "owner-1",
		},
		RecordOwnership: RecordOwnership{
			Investigation:          &schedulewebhook.InvestigationRef{},
			AssistantOwner:         &model.AssistantOwner{},
			AssistantReview:        &model.AssistantReview{EndReason: "closed"},
			CloseAmendedAt:         now.Add(4 * time.Second),
			WorkInputRevision:      2,
			ReportedInputRevision:  1,
			CloseRequestedFor:      now.Add(5 * time.Second),
			CloseAmendmentRound:    1,
			BatchID:                "batch-1",
			AlsoWorkIDs:            []string{"work-2"},
			WorkFrom:               "named",
			Graph:                  &outboxsvc.Graph{CurrentNode: "n1"},
			Gate:                   &GateOrigin{Origin: "gate", RoundID: "r1"},
			RootTerminalID:         "root-term",
			ParentRootAssignmentID: "ra-1",
		},
		RecordBriefingState: RecordBriefingState{
			DispatchBase:        "base-1",
			Cancellation:        &Cancellation{By: "root"},
			Preservation:        &WorkPreservation{Branch: "keep"},
			SpawnError:          "none",
			Unbriefed:           true,
			SpawnRestarted:      true,
			AwaitingDialogSince: now.Add(6 * time.Second),
			Stall:               &Stall{NudgedAt: now.Add(7 * time.Second)},
			WorkerReminders:     &model.WorkerReminders{},
			Briefing:            &Briefing{},
			RespawnOf:           "prev-task",
			RespawnGeneration:   2,
		},
		RecordSchedule: RecordSchedule{
			ScheduleID:                  "sched-1",
			ScheduleTitle:               "nightly",
			ScheduleCloseTab:            "always",
			ScheduleArchiveConversation: true,
			ChildConversationArchivedAt: now.Add(9 * time.Second),
		},
	}

	raw := orig.Encode()
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("unmarshal flat map: %v", err)
	}
	for _, disallowed := range []string{"RecordLaunchOptions", "RecordOwnership", "RecordBriefingState", "RecordSchedule", "Notice"} {
		if _, exists := top[disallowed]; exists {
			t.Fatalf("unexpected top-level JSON key %q in %s", disallowed, string(raw))
		}
	}
	wantKeys := []string{
		"clawdline_protocol", "task_id", "kind", "assistant", "permission_mode",
		"claims", "isolation", "lease_scope", "project_dir", "repository", "dir",
		"title", "instructions", "deliverables", "timeout_minutes", "created_at",
		"root", "work_id", "callback", "state", "worktree", "child_terminal_id",
		"child_backend", "child_conversation_id", "spawned_at", "accepted_at",
		"finished_at", "result", "verdict", "landing",
		"model", "reasoning_effort", "persona", "auto_compact_requested",
		"auto_compact_window", "assistant_quota", "shared_go_cache", "dispatcher",
		"investigation", "assistant_owner", "assistant_review", "close_amended_at",
		"work_input_revision", "reported_input_revision", "close_requested_for",
		"close_amendment_round", "batch_id", "also_work_ids", "work_from", "graph",
		"verification_gate", "root_terminal_id", "parent_root_assignment_id",
		"dispatch_base", "cancellation", "work_preservation", "spawn_error",
		"unbriefed", "spawn_restarted", "awaiting_dialog_since", "stall",
		"worker_reminders", "briefing", "respawn_of", "respawn_generation",
		"schedule_id", "schedule_title", "schedule_close_tab",
		"schedule_archive_conversation", "child_conversation_archived_at",
	}
	if len(top) != len(wantKeys) {
		t.Fatalf("top-level JSON key count = %d, want %d", len(top), len(wantKeys))
	}
	for _, k := range wantKeys {
		if _, ok := top[k]; !ok {
			t.Errorf("missing expected top-level JSON key %q", k)
		}
	}

	got, err := Decode(raw)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	want := orig
	want.Notice = nil
	normalizeRecordTimesUTC(&got)
	normalizeRecordTimesUTC(&want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded record mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}

	// Verify omitzero omits zero timestamps on promoted fields.
	minimal := Record{Protocol: Protocol, ID: "id-min", State: model.StateQueued}.Encode()
	var minTop map[string]any
	if err := json.Unmarshal(minimal, &minTop); err != nil {
		t.Fatalf("unmarshal minimal: %v", err)
	}
	for _, omitted := range []string{"close_amended_at", "close_requested_for", "schedule_id", "model", "spawn_error"} {
		if _, exists := minTop[omitted]; exists {
			t.Errorf("expected minimal JSON to omit %q, got %s", omitted, string(minimal))
		}
	}
}

func normalizeRecordTimesUTC(r *Record) {
	normalizeTime := func(t *time.Time) {
		if !t.IsZero() {
			*t = t.UTC()
		}
	}
	normalizeTime(&r.CreatedAt)
	normalizeTime(&r.SpawnedAt)
	normalizeTime(&r.AcceptedAt)
	normalizeTime(&r.FinishedAt)
	normalizeTime(&r.CloseAmendedAt)
	normalizeTime(&r.CloseRequestedFor)
	normalizeTime(&r.AwaitingDialogSince)
	normalizeTime(&r.ChildConversationArchivedAt)
	if r.AssistantQuota != nil {
		normalizeTime(&r.AssistantQuota.ReadAt)
	}
	if r.Stall != nil {
		normalizeTime(&r.Stall.NudgedAt)
	}
}

func TestErrNotificationPortUnavailableUnified(t *testing.T) {
	if !errors.Is(ErrNotificationPortUnavailable, outboxsvc.ErrNotificationPortUnavailable) {
		t.Fatal("brokerstate.ErrNotificationPortUnavailable must match outboxsvc.ErrNotificationPortUnavailable")
	}
	if _, _, err := (NotificationPortFuncs{}).Send(context.Background(), "", "", "", "", outboxsvc.PushDestination{}); !errors.Is(err, outboxsvc.ErrNotificationPortUnavailable) {
		t.Fatalf("NotificationPortFuncs.Send err = %v, want outboxsvc.ErrNotificationPortUnavailable", err)
	}
	if _, err := (NotificationPortFuncs{}).BotPermission(context.Background(), pa.BotKey{}, "perm-1"); !errors.Is(err, outboxsvc.ErrNotificationPortUnavailable) {
		t.Fatalf("NotificationPortFuncs.BotPermission err = %v, want outboxsvc.ErrNotificationPortUnavailable", err)
	}
	var svc outboxsvc.Service[Record]
	if _, _, err := svc.SendPush(context.Background(), "", "", "", "", outboxsvc.PushDestination{}); !errors.Is(err, ErrNotificationPortUnavailable) {
		t.Fatalf("outboxsvc.Service.SendPush err = %v, want brokerstate.ErrNotificationPortUnavailable", err)
	}
}

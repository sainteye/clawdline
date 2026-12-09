package botsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"time"

	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestNilServiceGuards(t *testing.T) {
	var svc *Service[struct{}]

	payload, _ := json.Marshal(BotDecisionPush{Bot: "b1", Conversation: "c1"})
	eff := ledger.Effect{
		Kind:      EffectBotDecisionPush,
		State:     ledger.EffectPending,
		Payload:   payload,
		CreatedAt: time.Now(),
	}
	if svc.HoldBotDecisionPush(eff, time.Now, time.Minute) {
		t.Fatal("nil Service.HoldBotDecisionPush should return false")
	}

	svc.AttachBotPermission(func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) {
		return pa.PermissionOffer{}, nil
	})
	if svc.permissionReader() != nil {
		t.Fatal("nil Service.permissionReader should return nil")
	}
	if svc.PermissionReader(nil) != nil {
		t.Fatal("nil Service.PermissionReader(nil) should return nil")
	}

	svc.ReportViewing("b1", "c1", true, time.Now())
	if got := svc.ViewingCount(); got != 0 {
		t.Fatalf("nil Service.ViewingCount() = %d, want 0", got)
	}
}

func TestIsLowercaseUUID(t *testing.T) {
	hexLower := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	cases := []struct {
		in   string
		want bool
	}{
		{"11111111-1111-1111-1111-111111111111", true},
		{"00000000-0000-0000-0000-000000000000", true},
		{hexLower, true},
		{strings.ToUpper(hexLower), false},
		{strings.Repeat("1", 32), false},
		{strings.Repeat("-", 36), false},
		{"1111111-11111-1111-1111-111111111111", false},
		{"11111111-1111-1111-1111-11111111111g", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isLowercaseUUID(tc.in); got != tc.want {
			t.Errorf("isLowercaseUUID(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestRootAssignmentsForTerminalsNilJournalReturnsStoreError(t *testing.T) {
	_, err := RootAssignmentsForTerminals(context.Background(), nil, []string{"%1"})
	if err == nil {
		t.Fatal("expected store error for nil journal")
	}
	var ref model.Refusal
	if !errors.As(err, &ref) || ref.Status == 0 {
		t.Fatalf("expected typed model.Refusal store error, got %v", err)
	}
}

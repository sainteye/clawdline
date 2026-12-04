package work

import (
	"testing"
	"time"
)

func TestEffectiveConditionMarksStaleAndOwnerOfflineWithoutFalseAlarms(t *testing.T) {
	now := time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC)
	monthAgo := now.Add(-31 * 24 * time.Hour)
	twoDaysAgo := now.Add(-48 * time.Hour)
	threeDaysAgo := now.Add(-72 * time.Hour)

	cases := []struct {
		name      string
		item      ItemV2
		owner     OwnerLiveness
		wantCond  Condition
		wantStale int64
	}{
		{
			name:      "implementing silent for 31 days with ended session reports owner_offline and stale days",
			item:      ItemV2{Kind: KindFeature, Phase: PhaseImplementing, OwnerSession: "s1", UpdatedAt: monthAgo},
			owner:     OwnerEnded,
			wantCond:  ConditionOwnerOffline,
			wantStale: 31,
		},
		{
			name:      "implementing silent for 3 days with idle session reports stale",
			item:      ItemV2{Kind: KindFeature, Phase: PhaseImplementing, OwnerSession: "s1", UpdatedAt: threeDaysAgo},
			owner:     OwnerIdle,
			wantCond:  ConditionStale,
			wantStale: 3,
		},
		{
			name:      "implementing silent for 2 days stays normal",
			item:      ItemV2{Kind: KindFeature, Phase: PhaseImplementing, OwnerSession: "s1", UpdatedAt: twoDaysAgo},
			owner:     OwnerIdle,
			wantCond:  "",
			wantStale: 0,
		},
		{
			name:      "implementing whose owner session is actively working does not false-alarm",
			item:      ItemV2{Kind: KindFeature, Phase: PhaseImplementing, OwnerSession: "s1", UpdatedAt: monthAgo},
			owner:     OwnerWorking,
			wantCond:  "",
			wantStale: 0,
		},
		{
			name:      "assigned item before execution starts does not alarm as owner_offline",
			item:      ItemV2{Kind: KindFeature, Phase: PhaseAssigned, OwnerSession: "s1", UpdatedAt: twoDaysAgo},
			owner:     OwnerEnded,
			wantCond:  "",
			wantStale: 0,
		},
		{
			name:      "legacy implementing item without owner session never reports stale",
			item:      ItemV2{Kind: KindFeature, Phase: PhaseImplementing, OwnerSession: "", UpdatedAt: monthAgo},
			owner:     OwnerUnknown,
			wantCond:  "",
			wantStale: 0,
		},
		{
			name:      "implementing item with zero updated_at never computes bogus stale days",
			item:      ItemV2{Kind: KindFeature, Phase: PhaseImplementing, OwnerSession: "s1"},
			owner:     OwnerIdle,
			wantCond:  "",
			wantStale: 0,
		},
		{
			name:      "waiting_user is preserved instead of overwritten with stale",
			item:      ItemV2{Kind: KindFeature, Phase: PhaseImplementing, OwnerSession: "s1", Condition: ConditionWaitingUser, DecisionID: "d1", UpdatedAt: monthAgo},
			owner:     OwnerEnded,
			wantCond:  ConditionWaitingUser,
			wantStale: 0,
		},
		{
			name:      "blocked/paused item is preserved instead of overwritten with stale",
			item:      ItemV2{Kind: KindFeature, Phase: PhaseImplementing, OwnerSession: "s1", Condition: ConditionBlocked, UpdatedAt: monthAgo},
			owner:     OwnerIdle,
			wantCond:  ConditionBlocked,
			wantStale: 0,
		},
		{
			name:      "done item never reports stale",
			item:      ItemV2{Kind: KindFeature, Phase: PhaseDone, OwnerSession: "s1", UpdatedAt: monthAgo},
			owner:     OwnerEnded,
			wantCond:  "",
			wantStale: 0,
		},
		{
			name:      "plan never reports stale",
			item:      ItemV2{Kind: KindPlan, Phase: PhaseCreated, UpdatedAt: monthAgo},
			owner:     OwnerUnknown,
			wantCond:  "",
			wantStale: 0,
		},
		{
			name:      "unassigned created item never reports stale",
			item:      ItemV2{Kind: KindFeature, Phase: PhaseCreated, UpdatedAt: monthAgo},
			owner:     OwnerUnknown,
			wantCond:  "",
			wantStale: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotCond, gotStale := EffectiveCondition(tc.item, tc.owner, now)
			if gotCond != tc.wantCond || gotStale != tc.wantStale {
				t.Fatalf("EffectiveCondition() = (%q, %d), want (%q, %d)", gotCond, gotStale, tc.wantCond, tc.wantStale)
			}
		})
	}
}

package schedulestore_test

import (
	"context"
	"errors"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/schedulestore"
	"github.com/sainteye/clawdline/internal/adapters/store"
)

func TestWebhookDeliveryReservationIsIdempotentAndRejectsDifferentBytes(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	row := schedulestore.ScheduleWebhookDelivery{Version: 1, DeliveryID: "swd_a", DeliveryDigest: "digest-a",
		HookID: "swh_a", State: "prepared", TaskID: "task-a", CreatedAt: 1, UpdatedAt: 1}
	got, created, err := schedulestore.New(st.DB()).ReserveScheduleWebhookDelivery(ctx, row)
	if err != nil || !created || got.TaskID != "task-a" {
		t.Fatalf("first reserve: %+v %v %v", got, created, err)
	}
	got, created, err = schedulestore.New(st.DB()).ReserveScheduleWebhookDelivery(ctx, row)
	if err != nil || created || got.TaskID != "task-a" {
		t.Fatalf("replay: %+v %v %v", got, created, err)
	}
	row.DeliveryDigest = "digest-b"
	if _, _, err := schedulestore.New(st.DB()).ReserveScheduleWebhookDelivery(ctx, row); !errors.Is(err, schedulestore.ErrWebhookDeliveryConflict) {
		t.Fatalf("different delivery bytes answered %v", err)
	}
}

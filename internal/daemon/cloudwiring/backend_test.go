package cloudwiring

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

func TestOnlyAuthoritativeOpenFailuresAreFinal(t *testing.T) {
	final := []error{
		cloudport.ErrNoIdentity,
		adaptercloud.ErrNoIdentity,
		adaptercloud.ErrOtherEnvironment,
		adaptercloud.ErrUnauthorized,
		&adaptercloud.RelayError{Code: "device_revoked"},
	}
	for _, err := range final {
		if !OpenRefusedForGood(err) {
			t.Errorf("%v was retried", err)
		}
	}
	for _, err := range []error{nil, os.ErrPermission, errors.New("input/output error"), &adaptercloud.RelayError{Code: "token_expired"}} {
		if OpenRefusedForGood(err) {
			t.Errorf("%v was treated as final", err)
		}
	}
}

func TestLinkClientWiringHelpers(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": []any{}})
	}))
	t.Cleanup(api.Close)

	disabled, _, err := OpenLink(cloudtransport.LinkOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := ScheduleWebhooks(disabled); ok {
		t.Fatal("disabled link should not expose ScheduleWebhooks")
	}
	if _, _, ok := BotRoutineHooks(disabled); ok {
		t.Fatal("disabled link should not expose BotRoutineHooks")
	}
	if BotNetworkTransport(disabled) != nil {
		t.Fatal("disabled link should have nil BotNetworkTransport")
	}
	if _, ok := PushClientFor(disabled); ok {
		t.Fatal("disabled link should not expose PushClient")
	}

	dir, _ := setupEnabledCloudDir(t, api.URL)
	enabled, _, err := OpenLink(cloudtransport.LinkOptions{Dir: dir, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	if id, client, ok := ScheduleWebhooks(enabled); !ok || id.MachineID != "mac-1" || client == nil {
		t.Fatalf("ScheduleWebhooks = (%+v, %v, %v), want active mac-1 client", id, client, ok)
	}
	if id, client, ok := BotRoutineHooks(enabled); !ok || id.MachineID != "mac-1" || client == nil {
		t.Fatalf("BotRoutineHooks = (%+v, %v, %v), want active mac-1 client", id, client, ok)
	}
	if BotNetworkTransport(enabled) == nil {
		t.Fatal("enabled link should expose non-nil BotNetworkTransport")
	}
	if _, ok := PushClientFor(enabled); !ok {
		t.Fatal("enabled link should expose PushClient")
	}
}

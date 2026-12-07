package projectsops

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
)

// The server list is a read, and nothing else is: a POST is refused by name.
func TestTheServerListRunsNothing(t *testing.T) {
	f := newProjectFixture(t, Options{})
	rec := f.request(http.MethodPost, "/v1/devstacks", `{}`, "", f.local)
	if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(rec.Body.String(), `"method_not_allowed"`) {
		t.Fatalf("a POST: %d %s", rec.Code, rec.Body)
	}
	rec = f.request(http.MethodGet, "/v1/devstacks", "", "", f.machine)
	var reply contract.DevStacksReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("a GET on an empty machine: %d %s", rec.Code, rec.Body)
	}
	if reply.Stacks == nil || len(reply.Stacks) != 0 || reply.ObservedAt == 0 {
		t.Fatalf("answer %s", rec.Body)
	}
}

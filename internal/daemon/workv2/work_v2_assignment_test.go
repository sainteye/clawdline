package workv2

import (
	"testing"
)

func TestGrokEpicAssignmentKeepsTheChosenProvider(t *testing.T) {
	if err := (workV2EpicAssignRequest{Mode: "new_session", Assistant: "grok"}).check(); err != nil {
		t.Fatal(err)
	}
}

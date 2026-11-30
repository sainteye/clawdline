package projectassistant

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"
)

func TestASlowAdmissionLogsWhereItWaitedAndNothingElse(t *testing.T) {
	var out bytes.Buffer
	original := log.Writer()
	log.SetOutput(&out)
	defer log.SetOutput(original)
	logSlowSubmit("quick", 10*time.Millisecond, 5*time.Millisecond, 20*time.Millisecond)
	if out.Len() != 0 {
		t.Fatalf("a quick admission was logged: %q", out.String())
	}
	logSlowSubmit("slow", 30*time.Second, 12*time.Second, 15*time.Second)
	line := out.String()
	for _, want := range []string{"key=slow", "actor_wait_ms=30000", "capabilities_ms=12000", "admission_ms=15000"} {
		if !strings.Contains(line, want) {
			t.Errorf("log %q lacks %q", line, want)
		}
	}
}

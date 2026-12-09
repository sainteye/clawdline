package projectassistants

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	botstore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/config"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestBotScratchCapacityKeepsSuccessfulMeasurementsWhenOneCleanupFails(t *testing.T) {
	s := New(config.Config{Dir: t.TempDir()})
	outputs := s.hostRuntime().projectAssistantOutputs()
	a := pa.BotKey{MachineID: "source", BotID: "good"}
	b := pa.BotKey{MachineID: "source", BotID: "bad"}
	good, err := outputs.Scratch(a)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(good, "draft.txt"), []byte("12345678"), 0600); err != nil {
		t.Fatal(err)
	}
	bad, err := outputs.Scratch(b)
	if err != nil {
		t.Fatal(err)
	}
	claim := filepath.Join(bad, ".clawdline-scratch-reclaim-TEST")
	if err := os.Mkdir(claim, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claim, "file"), []byte("unsettled"), 0600); err != nil {
		t.Fatal(err)
	}
	s.hostRuntime().maintainBotScratch(t.Context())
	r := s.runtimeState.capacityHTTP().scratchBytesMeasure()
	if r.Known || r.Err == "" || r.Used != 8 || !strings.Contains(r.Note, botstore.ScratchIdentity(a)+" (8 B)") ||
		strings.Contains(r.Note, botstore.ScratchIdentity(b)) {
		t.Fatalf("partial measurement: %+v", r)
	}
}

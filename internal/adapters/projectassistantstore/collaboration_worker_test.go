package projectassistantstore

import (
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A private background worker is hidden from directories, but it contacts
// the Bots its owner may: its own hidden record would refuse every Bot.
func TestABackgroundWorkerContactsTheBotsItsOwnerMay(t *testing.T) {
	_, s, _ := testDB(t)
	owner := seed(t, s, "owner")
	peer := seed(t, s, "peer")
	worker := owner
	worker.Key.BotID, worker.Hidden = "thread-first", true
	turn := pa.Turn{Origin: pa.UserOrigin}
	if pa.MayContactBot(worker, peer, turn) {
		t.Fatal("fixture: a hidden worker record already contacts Bots")
	}
	tx, err := s.db.BeginTx(testContext, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	source, err := contactSource(testContext, tx, aggregate{Bot: worker, BackgroundOwner: &owner.Key})
	if err != nil || source.Key != owner.Key || !pa.MayContactBot(source, peer, turn) {
		t.Fatalf("worker contact source = %+v, %v", source.Key, err)
	}
	self, err := contactSource(testContext, tx, aggregate{Bot: peer})
	if err != nil || self.Key != peer.Key {
		t.Fatalf("ordinary Bot contact source = %+v, %v", self.Key, err)
	}
}

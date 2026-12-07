package sqlitedb

import (
	"encoding/hex"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestOwnerUsesTheProcessAndAFreshNonce(t *testing.T) {
	dir := t.TempDir()
	a := openTestDB(t, dir, WithSchema(exampleSchema)).Owner()
	b := openTestDB(t, dir).Owner()
	pid, nonce, ok := strings.Cut(a.String(), ":")
	decoded, err := hex.DecodeString(nonce)
	if !ok || pid != strconv.Itoa(os.Getpid()) || err != nil || len(decoded) != 8 {
		t.Fatalf("unexpected owner identity %q", a)
	}
	if a == b || a.Gone(a.String()) || !a.Gone(b.String()) {
		t.Fatalf("wrong same-PID owner decisions for %q and %q", a, b)
	}
	for _, invalid := range []string{"", "wrong", "abc:x", "-1:x", "0:x"} {
		if a.Gone(invalid) {
			t.Errorf("invalid owner %q treated as gone", invalid)
		}
	}
	if gone, _ := ProcessGone(os.Getpid()); gone {
		t.Fatal("running process treated as gone")
	}
}

package antigravity

import (
	"errors"
	"fmt"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/antigravityprocess"
)

func TestOwnedAuthRequiredMatchesProcessErrorCode(t *testing.T) {
	authErr := &antigravityprocess.Error{Code: "auth_required"}
	if !ownedAuthRequired(authErr) {
		t.Fatal("direct auth_required error was not recognised")
	}
	if !ownedAuthRequired(fmt.Errorf("wrapped: %w", authErr)) {
		t.Fatal("wrapped auth_required error was not recognised")
	}
	if ownedAuthRequired(&antigravityprocess.Error{Code: "other"}) {
		t.Fatal("non-auth error was misclassified as auth_required")
	}
	if ownedAuthRequired(errors.New("auth_required")) {
		t.Fatal("plain error was misclassified as auth_required")
	}
}

package projectfiles

import (
	"errors"

	"github.com/sainteye/clawdline/internal/domain/privacy"
)

// ErrSensitive refuses the content of a file whose name conventionally holds
// a credential. A viewer may still see the filename.
var ErrSensitive = errors.New("file is named like a credential and is not previewed")

// Sensitive reports whether the project file reader refuses a path's contents.
func Sensitive(path string) bool { return privacy.CredentialPath(path) }

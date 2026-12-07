package dispatchsvc

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"os"
	"path/filepath"
)

//go:embed dispatch-policy.md
var basePolicy []byte

// PolicyBaseFile and PolicyLocalFile are the two names, in either directory.
const (
	PolicyBaseFile  = "dispatch-policy.md"
	PolicyLocalFile = "dispatch-policy.local.md"
)

// ProjectPolicy writes the shipped base into dir when what is there is not
// the same bytes. It answers whether it wrote. A file it cannot read is
// replaced — the base is this daemon's, not a person's — but a directory it
// cannot write is an error, said once by the caller.
func ProjectPolicy(dir string) (bool, error) {
	path := filepath.Join(dir, PolicyBaseFile)
	if held, err := os.ReadFile(path); err == nil && sha256.Sum256(held) == sha256.Sum256(basePolicy) {
		return false, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, basePolicy, 0o644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	return true, nil
}

// PolicySource says where a composition's two halves came from.
type PolicySource struct {
	// Base is "next" (this daemon's projected copy) or "shipped" (the copy in
	// the binary, when the projected file could not be read).
	Base string
	// Local is "next" or "none". The retired Swift app's copy ("legacy") is
	// no longer read (docs/cutover.md §7).
	Local string
}

// ReadPolicy is the house rules for one dispatch: the projected base, and the
// person's local file from this daemon's directory. A local file that is
// missing or cannot be read is an empty one: the policy is advice to a child.
func ReadPolicy(dir string) (base, local string, src PolicySource) {
	if held, err := os.ReadFile(filepath.Join(dir, PolicyBaseFile)); err == nil {
		base, src.Base = string(held), "next"
	} else {
		base, src.Base = string(basePolicy), "shipped"
	}
	src.Local = "none"
	if held, err := os.ReadFile(filepath.Join(dir, PolicyLocalFile)); err == nil {
		return base, string(held), PolicySource{Base: src.Base, Local: "next"}
	}
	return base, "", src
}

// ShippedPolicy is the base as it is compiled in.
func ShippedPolicy() []byte { return bytes.Clone(basePolicy) }

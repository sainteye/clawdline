package projectsops

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/icon"
	domain "github.com/sainteye/clawdline/internal/domain/projectsync"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

type syncFixture struct {
	routerFixture
	bridge cloudops.Bridge
}

func newSyncFixture(t *testing.T, origin, skill string) syncFixture {
	t.Helper()
	f := newProjectFixture(t, Options{ProjectSync: testProjectSyncFactory()})
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", origin}} {
		if out, err := exec.Command("git", append([]string{"-C", f.root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if skill != "" {
		dir := filepath.Join(f.root, ".claude", "skills", "deploy")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skill), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return syncFixture{routerFixture: f, bridge: cloudops.Bridge{
		MachineID: "mac-01",
		Router: cloudtransport.Router{
			Handler: f.handler, Authorize: cloudtransport.LocalAuthorizer(f.local, f.machine),
		},
		AllowCommands: func() bool { return true },
	}}
}

// ask gives the Bridge the plaintext of a viewer's command.
func (f syncFixture) ask(t *testing.T, seq uint64, body map[string]any) cloudops.Answer {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return f.bridge.Handle(t.Context(), cloudops.Command{
		Channel: "ctl/mac-01", Class: cloudops.ClassCtl, Sender: "web_viewer-01", Sequence: seq, Plaintext: raw,
	})
}

func TestCloudCarriesProjectSettingsFromASourceToAMirror(t *testing.T) {
	src := newSyncFixture(t, "git@github.com:acme/shop.git", "deploy steps")
	dst := newSyncFixture(t, "https://github.com/acme/shop", "")
	machine := cloudops.MachineReplySession

	a := src.ask(t, 1, map[string]any{"type": "project-manifest", "session": machine, "request": "m"})
	var manifest domain.Manifest
	if !a.OK() || unwrap(a.Payload, &manifest) != nil || len(manifest.Projects) != 1 {
		t.Fatalf("manifest: %d %s", a.Status, a.Payload)
	}
	a = src.ask(t, 2, map[string]any{"type": "project-entry", "session": machine, "request": "e", "repo": manifest.Projects[0].Repo})
	var entry struct {
		Project map[string]any `json:"project"`
	}
	if !a.OK() || unwrap(a.Payload, &entry) != nil || entry.Project["repo"] != "github.com/acme/shop" {
		t.Fatalf("entry: %d %s", a.Status, a.Payload)
	}
	entry.Project["label"] = "Acme Shop"

	apply := func(seq uint64) cloudops.Answer {
		a := dst.ask(t, seq, map[string]any{"type": "project-mirror-apply", "session": machine, "request": "apply",
			"item": map[string]any{"source": map[string]any{"machine": "mac-01", "name": "Studio"}, "project": entry.Project, "clone": false}})
		return a
	}
	dst.bridge.AllowCommands = func() bool { return false }
	if a := apply(3); a.OK() {
		t.Fatal("an apply passed the remote-write gate while it was off")
	}
	dst.bridge.AllowCommands = func() bool { return true }
	if a := apply(4); !a.OK() {
		t.Fatalf("apply: %d %s", a.Status, a.Payload)
	}
	data, err := os.ReadFile(filepath.Join(dst.root, ".claude", "skills", "deploy", "SKILL.md"))
	if err != nil || string(data) != "deploy steps" {
		t.Fatalf("the skill did not arrive: %q %v", data, err)
	}
	if got := dst.icons.Label(dst.root); got != "Acme Shop" {
		t.Fatalf("the mirror's label is %q", got)
	}

	// The mirror's icon is the source's.
	if _, source := dst.icons.Resolve(dst.root); source != icon.SourceMirrored {
		t.Fatalf("the project icon source is %q before detach, want mirror", source)
	}
	a = dst.ask(t, 5, map[string]any{"type": "project-mirror", "session": machine, "request": "state"})
	var state struct {
		Projects []domain.Record `json:"projects"`
	}
	if !a.OK() || unwrap(a.Payload, &state) != nil || len(state.Projects) != 1 || state.Projects[0].Source.Name != "Studio" {
		t.Fatalf("mirror state: %d %s", a.Status, a.Payload)
	}
	mirrors := dst.service.ProjectSyncCapacityMeasures()["projectsync.mirrored"]
	if reading := mirrors(); !reading.Known || reading.Used != 1 {
		t.Fatalf("mirror capacity after apply: %+v", reading)
	}
	a = dst.ask(t, 6, map[string]any{"type": "project-mirror-detach", "session": machine, "request": "detach", "repo": "github.com/acme/shop"})
	if !a.OK() {
		t.Fatalf("detach: %d %s", a.Status, a.Payload)
	}
	if _, source := dst.icons.Resolve(dst.root); source == icon.SourceMirrored {
		t.Fatal("a detached project still uses the mirrored mark")
	}
	if reading := mirrors(); !reading.Known || reading.Used != 0 {
		t.Fatalf("mirror capacity after detach: %+v", reading)
	}
}

// unwrap reads the route's answer out of a read envelope's payload.
func unwrap(payload []byte, into any) error {
	var outer struct {
		Body json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(payload, &outer); err != nil {
		return err
	}
	return json.Unmarshal(outer.Body, into)
}

func TestALargeProjectFitsItsOwnBound(t *testing.T) {
	src := newSyncFixture(t, "git@github.com:acme/big.git", "")
	dst := newSyncFixture(t, "https://github.com/acme/big", "")
	big := make([]byte, 220<<10)
	for i := 0; i < 7; i++ {
		dir := filepath.Join(src.root, ".claude", "skills", string(rune('a'+i)))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), big[:len(big)-i], 0o644); err != nil {
			t.Fatal(err)
		}
	}
	machine := cloudops.MachineReplySession
	a := src.ask(t, 1, map[string]any{"type": "project-entry", "session": machine, "request": "e", "repo": "github.com/acme/big"})
	var entry struct {
		Project map[string]any `json:"project"`
	}
	if !a.OK() || unwrap(a.Payload, &entry) != nil {
		t.Fatalf("entry: %d", a.Status)
	}
	a = dst.ask(t, 2, map[string]any{"type": "project-mirror-apply", "session": machine, "request": "apply",
		"item": map[string]any{"source": map[string]any{"machine": "mac-01", "name": "Studio"}, "project": entry.Project, "clone": false}})
	if !a.OK() {
		t.Fatalf("a 1.5 MB project was refused: %d %.200s", a.Status, a.Payload)
	}
}

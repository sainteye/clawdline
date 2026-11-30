package config_test

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A Bot turn's lifecycle fields change only in the domain's transition file,
// which checks every move against the table the store also applies
// (internal/domain/projectassistant/transition.go). Before it, State was
// written from eleven production files and the queue fields from six, each
// with its own idea of which combinations were legal.
//
// The check is typed: State and Failure are field names on many types, and
// the read view reuses the queue field names. It type-checks every
// production package that imports the domain package against the
// compiler's export data, for this machine's GOOS.

const (
	turnDomainPath     = "github.com/sainteye/clawdline/internal/domain/projectassistant"
	turnTransitionFile = "internal/domain/projectassistant/transition.go"
)

// turnLifecycleFields are written only by the transition file. A new turn may
// name its initial State and Failure in its composite literal (a routine that
// cannot be scheduled is created failed); nothing else.
var turnLifecycleFields = map[string]bool{
	"State": true, "Steering": true, "SteerFallback": true, "QueueEditID": true,
	"JoinedTurnID": true, "Failure": true, "StartedAt": true,
}

type goListPackage struct {
	ImportPath, Dir, Export string
	GoFiles, CgoFiles       []string
	Imports                 []string
}

func isDomainTurn(t types.Type) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	return ok && n.Obj().Name() == "Turn" && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == turnDomainPath
}

// turnWriteProblems reports every assignment to a lifecycle field of a domain
// Turn, and every composite literal that sets one other than State.
func turnWriteProblems(fset *token.FileSet, root string, files []*ast.File, info *types.Info) []string {
	var problems []string
	report := func(n ast.Node, field, how string) {
		pos := fset.Position(n.Pos())
		rel, err := filepath.Rel(root, pos.Filename)
		if err != nil {
			rel = pos.Filename
		}
		rel = filepath.ToSlash(rel)
		if rel == turnTransitionFile {
			return
		}
		problems = append(problems, fmt.Sprintf("%s:%d %s Turn.%s; use a transition method in %s so the move is checked against TurnMoveAllowed",
			rel, pos.Line, how, field, turnTransitionFile))
	}
	turnField := func(e ast.Expr) (string, bool) {
		sel, ok := ast.Unparen(e).(*ast.SelectorExpr)
		if !ok || !turnLifecycleFields[sel.Sel.Name] {
			return "", false
		}
		s := info.Selections[sel]
		if s == nil || s.Kind() != types.FieldVal || !isDomainTurn(s.Recv()) {
			return "", false
		}
		return sel.Sel.Name, true
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				for _, lhs := range x.Lhs {
					if field, ok := turnField(lhs); ok {
						report(lhs, field, "assigns")
					}
				}
			case *ast.IncDecStmt:
				if field, ok := turnField(x.X); ok {
					report(x, field, "assigns")
				}
			case *ast.UnaryExpr:
				if field, ok := turnField(x.X); ok && x.Op == token.AND {
					report(x, field, "takes the address of")
				}
			case *ast.CompositeLit:
				if tv, ok := info.Types[x]; ok && isDomainTurn(tv.Type) {
					for _, el := range x.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						key, ok := kv.Key.(*ast.Ident)
						if ok && turnLifecycleFields[key.Name] && key.Name != "State" && key.Name != "Failure" {
							report(kv, key.Name, "creates a turn with")
						}
					}
				}
			}
			return true
		})
	}
	return problems
}

func TestOnlyTheTransitionFileWritesTurnLifecycleFields(t *testing.T) {
	root := repoRoot(t)
	cmd := exec.Command("go", "list", "-export", "-deps", "-json=ImportPath,Dir,Export,GoFiles,CgoFiles,Imports", "./internal/...", "./cmd/...")
	cmd.Dir = root
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	exports := map[string]string{}
	var checked []goListPackage
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	for dec.More() {
		var p goListPackage
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		exports[p.ImportPath] = p.Export
		if !strings.HasPrefix(p.ImportPath, "github.com/sainteye/clawdline/") {
			continue
		}
		for _, imp := range p.Imports {
			if imp == turnDomainPath || p.ImportPath == turnDomainPath {
				checked = append(checked, p)
				break
			}
		}
	}
	if len(checked) < 20 {
		t.Fatalf("found %d packages importing %s; the scan is not reading the tree", len(checked), turnDomainPath)
	}
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		if exports[path] == "" {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(exports[path])
	})
	var problems []string
	for _, p := range checked {
		var files []*ast.File
		for _, name := range append(append([]string{}, p.GoFiles...), p.CgoFiles...) {
			f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
		info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}
		conf := types.Config{Importer: imp.(types.ImporterFrom), FakeImportC: true}
		if _, err := conf.Check(p.ImportPath, fset, files, info); err != nil {
			t.Fatalf("type-checking %s: %v", p.ImportPath, err)
		}
		problems = append(problems, turnWriteProblems(fset, root, files, info)...)
	}
	sort.Strings(problems)
	for _, p := range problems {
		t.Error(p)
	}
}

// The guard driven red: a direct write, an address taken and a literal that
// sets a queue field fail; a new turn's initial State and Failure and writes
// to other types' State do not.
func TestTheTurnTransitionGuardRefusesADirectWrite(t *testing.T) {
	root := repoRoot(t)
	cmd := exec.Command("go", "list", "-export", "-json=ImportPath,Export", turnDomainPath)
	cmd.Dir = root
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	var p goListPackage
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	src := `package probe
import pa "` + turnDomainPath + `"
type offer struct{ State string }
func probe(t pa.Turn, o offer) pa.Turn {
	t.State = pa.TurnRunning
	t.Steering, o.State = true, "x"
	_ = &t.QueueEditID
	_ = pa.Turn{State: pa.TurnFailed, Failure: &pa.Failure{}}
	return pa.Turn{State: pa.TurnQueued, JoinedTurnID: "other"}
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(root, "internal", "probe", "probe.go"), src, 0)
	if err != nil {
		t.Fatal(err)
	}
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		if path != turnDomainPath {
			return nil, fmt.Errorf("unexpected import %s", path)
		}
		return os.Open(p.Export)
	})
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}
	if _, err := (&types.Config{Importer: imp.(types.ImporterFrom)}).Check("probe", fset, []*ast.File{f}, info); err != nil {
		t.Fatal(err)
	}
	got := turnWriteProblems(fset, root, []*ast.File{f}, info)
	want := []string{"probe.go:5 assigns Turn.State", "probe.go:6 assigns Turn.Steering", "probe.go:7 takes the address of Turn.QueueEditID", "probe.go:9 creates a turn with Turn.JoinedTurnID"}
	if len(got) != len(want) {
		t.Fatalf("problems = %q, want one for each of %q", got, want)
	}
	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("problem %d = %q, want %q", i, got[i], want[i])
		}
	}
}

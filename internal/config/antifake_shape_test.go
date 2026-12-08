package config_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	// maxForwardingMethods bounds pure delegating shell methods on one Go type.
	// Types that only wrap and forward dozens of methods hide god-struct mass
	// behind thin facades instead of letting callers talk to cohesive collaborators.
	maxForwardingMethods = 20
	// maxPackageReexports bounds type aliases (`type X = Y`) and imported
	// symbol re-exports (`var/const X = pkg.Y`) in one production package so
	// refactors cannot fake slimming by leaving hundreds of compatibility aliases.
	maxPackageReexports = 15
)

func importLocalNames(f *ast.File) map[string]bool {
	names := map[string]bool{}
	for _, imp := range f.Imports {
		if imp.Name != nil {
			if imp.Name.Name != "_" && imp.Name.Name != "." {
				names[imp.Name.Name] = true
			}
			continue
		}
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		parts := strings.Split(path, "/")
		if last := parts[len(parts)-1]; last != "" {
			names[last] = true
		}
	}
	return names
}

func measureAntiFakeShape(pkg string, f *ast.File, forwarding map[string]map[string]bool, reexports map[string]int) {
	imports := importLocalNames(f)
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, spec := range d.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok && ts.Assign.IsValid() {
						reexports[pkg]++
					}
				}
			case token.VAR, token.CONST:
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, val := range vs.Values {
						if isImportedSelector(val, imports) {
							reexports[pkg]++
						}
					}
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil || len(d.Recv.List) == 0 || d.Body == nil {
				continue
			}
			recvType := receiverTypeName(d.Recv.List[0].Type)
			if recvType == "" {
				continue
			}
			recvName := ""
			if len(d.Recv.List[0].Names) > 0 {
				recvName = d.Recv.List[0].Names[0].Name
			}
			if recvName == "" || recvName == "_" {
				continue
			}
			if isForwardingMethod(d.Body, recvName) {
				key := pkg + "\t" + recvType
				if forwarding[key] == nil {
					forwarding[key] = map[string]bool{}
				}
				forwarding[key][d.Name.Name] = true
			}
		}
	}
}

func isImportedSelector(expr ast.Expr, imports map[string]bool) bool {
	sel, ok := ast.Unparen(expr).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := ast.Unparen(sel.X).(*ast.Ident)
	return ok && imports[id.Name]
}

// isForwardingMethod reports whether body is a pure thin delegating shell:
// either a single call/return-call delegating through the receiver, or a single
// nil-receiver/nil-field guard followed immediately by that delegation call.
func isForwardingMethod(body *ast.BlockStmt, recv string) bool {
	if body == nil {
		return false
	}
	switch len(body.List) {
	case 1:
		return isDelegatingStmt(body.List[0], recv)
	case 2:
		return isNilGuardIf(body.List[0], recv) && isDelegatingStmt(body.List[1], recv)
	default:
		return false
	}
}

func isNilGuardIf(stmt ast.Stmt, recv string) bool {
	ifStmt, ok := stmt.(*ast.IfStmt)
	if !ok || ifStmt.Init != nil || ifStmt.Else != nil || ifStmt.Body == nil || len(ifStmt.Body.List) > 1 {
		return false
	}
	if len(ifStmt.Body.List) == 1 {
		if _, isRet := ifStmt.Body.List[0].(*ast.ReturnStmt); !isRet {
			return false
		}
	}
	return exprMentionsIdent(ifStmt.Cond, recv) && exprMentionsIdent(ifStmt.Cond, "nil")
}

func isDelegatingStmt(stmt ast.Stmt, recv string) bool {
	var call *ast.CallExpr
	switch s := stmt.(type) {
	case *ast.ReturnStmt:
		if len(s.Results) != 1 {
			return false
		}
		c, ok := ast.Unparen(s.Results[0]).(*ast.CallExpr)
		if !ok {
			return false
		}
		call = c
	case *ast.ExprStmt:
		c, ok := ast.Unparen(s.X).(*ast.CallExpr)
		if !ok {
			return false
		}
		call = c
	default:
		return false
	}
	if exprMentionsIdent(call.Fun, recv) {
		return true
	}
	for _, arg := range call.Args {
		if exprMentionsIdent(arg, recv) {
			return true
		}
	}
	return false
}

func exprMentionsIdent(expr ast.Expr, name string) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if found {
			return false
		}
		if id, ok := n.(*ast.Ident); ok && id.Name == name {
			found = true
			return false
		}
		return true
	})
	return found
}

func collectForwardingCounts(forwarding map[string]map[string]bool, aliases map[string]string) map[string]int {
	merged := map[string]map[string]bool{}
	for key, ms := range forwarding {
		canonical := resolveTypeAlias(key, aliases)
		if merged[canonical] == nil {
			merged[canonical] = map[string]bool{}
		}
		maps.Copy(merged[canonical], ms)
	}
	out := map[string]int{}
	for k, ms := range merged {
		out[k] = len(ms)
	}
	return out
}

func forwardingProblems(found map[string]int, baseline []string) (problems, unfixed, tightened []string) {
	listed := map[string]bool{}
	for _, line := range baseline {
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			msg := "a forwarding-shell baseline line is not pkg<TAB>type<TAB>count: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		limit, err := strconv.Atoi(f[2])
		if err != nil {
			msg := "a forwarding-shell baseline line has a non-number: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		key := f[0] + "\t" + f[1]
		where := f[0] + "." + f[1]
		if listed[key] {
			msg := "listed twice in the forwarding-shell baseline: " + where
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		listed[key] = true
		now, ok := found[key]
		switch {
		case !ok:
			problems = append(problems, "the forwarding-shell baseline names a type that is gone, take its line out: "+where)
			continue
		case now <= maxForwardingMethods:
			problems = append(problems, fmt.Sprintf("%s now has %d forwarding methods, within the limit of %d; take its line out", where, now, maxForwardingMethods))
			continue
		case now > limit:
			msg := fmt.Sprintf("%s grew to %d forwarding methods; its baseline is %d. Let callers use cohesive collaborators directly instead of adding forwarding shells", where, now, limit)
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
		case now < limit:
			problems = append(problems, fmt.Sprintf("%s shrank to %d forwarding methods; lower its baseline from %d", where, now, limit))
		}
		tightened = append(tightened, fmt.Sprintf("%s\t%s\t%d", f[0], f[1], min(limit, now)))
	}
	var fresh []string
	for key, n := range found {
		if n > maxForwardingMethods && !listed[key] {
			fresh = append(fresh, fmt.Sprintf("%s has %d forwarding methods; a type may have at most %d. Remove forwarding shells instead of hiding a god struct behind thin wrappers",
				strings.Replace(key, "\t", ".", 1), n, maxForwardingMethods))
		}
	}
	sort.Strings(fresh)
	return append(problems, fresh...), append(unfixed, fresh...), tightened
}

func reexportProblems(found map[string]int, baseline []string) (problems, unfixed, tightened []string) {
	listed := map[string]bool{}
	for _, line := range baseline {
		f := strings.Split(line, "\t")
		if len(f) != 2 {
			msg := "a reexport-alias baseline line is not pkg<TAB>count: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		limit, err := strconv.Atoi(f[1])
		if err != nil {
			msg := "a reexport-alias baseline line has a non-number: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		if listed[f[0]] {
			msg := "listed twice in the reexport-alias baseline: " + f[0]
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		listed[f[0]] = true
		now, ok := found[f[0]]
		switch {
		case !ok:
			problems = append(problems, "the reexport-alias baseline names a package that is gone, take its line out: "+f[0])
			continue
		case now <= maxPackageReexports:
			problems = append(problems, fmt.Sprintf("%s now has %d re-export aliases, within the limit of %d; take its line out", f[0], now, maxPackageReexports))
			continue
		case now > limit:
			msg := fmt.Sprintf("%s grew to %d re-export aliases; its baseline is %d. Update callers to import the owning package directly instead of adding compatibility aliases", f[0], now, limit)
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
		case now < limit:
			problems = append(problems, fmt.Sprintf("%s shrank to %d re-export aliases; lower its baseline from %d", f[0], now, limit))
		}
		tightened = append(tightened, fmt.Sprintf("%s\t%d", f[0], min(limit, now)))
	}
	var fresh []string
	for pkg, n := range found {
		if n > maxPackageReexports && !listed[pkg] {
			fresh = append(fresh, fmt.Sprintf("%s has %d re-export aliases; a package may have at most %d. Import the owning package directly instead of creating alias shells",
				pkg, n, maxPackageReexports))
		}
	}
	sort.Strings(fresh)
	return append(problems, fresh...), append(unfixed, fresh...), tightened
}

func TestTypesDoNotHideBehindForwardingShells(t *testing.T) {
	root := repoRoot(t)
	shape := scanCodeShape(t, root)
	path := filepath.Join(root, "internal", "config", "testdata", "forwarding-shell-baseline.txt")
	header, baseline := baselineLines(t, path)
	problems, unfixed, tightened := forwardingProblems(shape.forwarding, baseline)
	if os.Getenv(tightenShapeBaselines) == "1" {
		writeBaseline(t, path, header, tightened)
		t.Logf("rewrote %s with %d types", path, len(tightened))
		for _, p := range unfixed {
			t.Error(p)
		}
		return
	}
	for _, p := range problems {
		t.Error(p)
	}
}

func TestPackagesDoNotHideBehindReexportAliases(t *testing.T) {
	root := repoRoot(t)
	shape := scanCodeShape(t, root)
	path := filepath.Join(root, "internal", "config", "testdata", "reexport-alias-baseline.txt")
	header, baseline := baselineLines(t, path)
	problems, unfixed, tightened := reexportProblems(shape.reexports, baseline)
	if os.Getenv(tightenShapeBaselines) == "1" {
		writeBaseline(t, path, header, tightened)
		t.Logf("rewrote %s with %d packages", path, len(tightened))
		for _, p := range unfixed {
			t.Error(p)
		}
		return
	}
	for _, p := range problems {
		t.Error(p)
	}
}

func TestForwardingShellGuardCatchesDelegationShells(t *testing.T) {
	src := `package sample
type Shell struct { sub *inner }
func (s *Shell) One(x int) int { return s.sub.One(x) }
func (s *Shell) Two() { s.sub.Two() }
func (s *Shell) Three(x int) int {
	if s == nil || s.sub == nil { return 0 }
	return s.sub.Three(x)
}
func (s *Shell) RealWork(x int) int {
	y := x + 1
	if y > 10 {
		return y * 2
	}
	return s.sub.One(y)
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "sample.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	fwd := map[string]map[string]bool{}
	re := map[string]int{}
	measureAntiFakeShape("internal/sample", f, fwd, re)
	if got := len(fwd["internal/sample\tShell"]); got != 3 {
		t.Fatalf("forwarding count = %d, want 3 (got %v)", got, fwd["internal/sample\tShell"])
	}
	problems, unfixed, _ := forwardingProblems(
		map[string]int{"internal/sample\tShell": maxForwardingMethods + 1, "internal/sample\tListed": 25},
		[]string{"internal/sample\tListed\t24"},
	)
	if len(problems) != 2 || len(unfixed) != 2 {
		t.Fatalf("expected 2 unfixed violations (fresh + growth), got problems=%v unfixed=%v", problems, unfixed)
	}
}

func TestReexportAliasGuardCatchesAliasAndVarReexports(t *testing.T) {
	src := `package sample
import (
	"errors"
	sub "example.com/repo/internal/sub"
)
type A = sub.A
type B = sub.B
var ErrOne = sub.ErrOne
const MaxOne = sub.MaxOne
var localErr = errors.New("local")
type RealStruct struct { x int }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "sample.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	fwd := map[string]map[string]bool{}
	re := map[string]int{}
	measureAntiFakeShape("internal/sample", f, fwd, re)
	if got := re["internal/sample"]; got != 4 {
		t.Fatalf("reexport count = %d, want 4", got)
	}
	problems, unfixed, _ := reexportProblems(
		map[string]int{"internal/sample": maxPackageReexports + 1, "internal/listed": 20},
		[]string{"internal/listed\t19"},
	)
	if len(problems) != 2 || len(unfixed) != 2 {
		t.Fatalf("expected 2 unfixed violations (fresh + growth), got problems=%v unfixed=%v", problems, unfixed)
	}
}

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
	// Go struct embedding (promoted methods) is a composition mechanism rather
	// than hand-written forwarding wrappers and is bounded separately by the
	// struct-size guard for same-package promoted methods.
	maxForwardingMethods = 20
	// maxPackageReexports bounds type aliases (`type X = Y`), internal-module
	// symbol re-exports (`var/const X = sub.Y`), and top-level forwarding
	// functions (`func F(...) { return sub.F(...) }`) in one production package
	// so refactors cannot fake slimming by leaving hundreds of compatibility shells.
	maxPackageReexports = 15
)

type antiFakeFileRecord struct {
	pkg  string
	file *ast.File
}

type antiFakeCollector struct {
	module       string
	files        []antiFakeFileRecord
	pkgNames     map[string]string
	pkgExported  map[string]map[string]bool
	forwarding   map[string]map[string]bool
	reexportsOut map[string]int
}

func newAntiFakeCollector(module string) *antiFakeCollector {
	return &antiFakeCollector{
		module:       module,
		pkgNames:     map[string]string{},
		pkgExported:  map[string]map[string]bool{},
		forwarding:   map[string]map[string]bool{},
		reexportsOut: map[string]int{},
	}
}

func (c *antiFakeCollector) addFile(pkg string, f *ast.File) {
	c.files = append(c.files, antiFakeFileRecord{pkg: pkg, file: f})
	if f.Name != nil && f.Name.Name != "" {
		c.pkgNames[pkg] = f.Name.Name
	}
	if c.pkgExported[pkg] == nil {
		c.pkgExported[pkg] = map[string]bool{}
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name != nil && s.Name.IsExported() {
						c.pkgExported[pkg][s.Name.Name] = true
					}
				case *ast.ValueSpec:
					for _, name := range s.Names {
						if name != nil && name.IsExported() {
							c.pkgExported[pkg][name.Name] = true
						}
					}
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name != nil && d.Name.IsExported() {
				c.pkgExported[pkg][d.Name.Name] = true
			}
		}
	}
}

func (c *antiFakeCollector) finalize(typeAliases map[string]string) (forwarding map[string]int, reexports map[string]int) {
	type pendingIdentRef struct {
		source string
		target string
	}
	directValueReexports := map[string]map[string]bool{}
	localValueAliases := map[string][]pendingIdentRef{}

	for _, rec := range c.files {
		pkg := rec.pkg
		f := rec.file
		internalImports, dotImportPkgs := c.internalImportNames(f)
		if directValueReexports[pkg] == nil {
			directValueReexports[pkg] = map[string]bool{}
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				switch d.Tok {
				case token.TYPE:
					for _, spec := range d.Specs {
						if ts, ok := spec.(*ast.TypeSpec); ok && ts.Assign.IsValid() {
							c.reexportsOut[pkg]++
						}
					}
				case token.VAR, token.CONST:
					var lastConstValues []ast.Expr
					for _, spec := range d.Specs {
						vs, ok := spec.(*ast.ValueSpec)
						if !ok {
							continue
						}
						values := vs.Values
						if d.Tok == token.CONST {
							if len(values) > 0 {
								lastConstValues = values
							} else {
								values = lastConstValues
							}
						}
						for i, val := range values {
							name := ""
							if i < len(vs.Names) && vs.Names[i] != nil {
								name = vs.Names[i].Name
							}
							if c.isInternalReexportExpr(val, internalImports, dotImportPkgs) {
								c.reexportsOut[pkg]++
								if name != "" && name != "_" {
									directValueReexports[pkg][name] = true
								}
								continue
							}
							if id, ok := ast.Unparen(val).(*ast.Ident); ok && name != "" && name != "_" && id.Name != "_" {
								localValueAliases[pkg] = append(localValueAliases[pkg], pendingIdentRef{source: name, target: id.Name})
							}
						}
					}
				}
			case *ast.FuncDecl:
				if d.Body == nil {
					continue
				}
				if d.Recv == nil || len(d.Recv.List) == 0 {
					if c.isTopLevelForwardingFunc(d, internalImports, dotImportPkgs) {
						c.reexportsOut[pkg]++
					}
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
				if isForwardingMethod(d, recvName) {
					key := pkg + "\t" + recvType
					if c.forwarding[key] == nil {
						c.forwarding[key] = map[string]bool{}
					}
					c.forwarding[key][d.Name.Name] = true
				}
			}
		}
	}

	// Propagate same-package value hops (`var local = sub.X; var Exported = local`)
	// to a fixed point so multi-file indirection cannot hide re-exports.
	for pkg, refs := range localValueAliases {
		known := directValueReexports[pkg]
		if len(known) == 0 {
			continue
		}
		for {
			changed := false
			for _, ref := range refs {
				if known[ref.target] && !known[ref.source] {
					known[ref.source] = true
					c.reexportsOut[pkg]++
					changed = true
				}
			}
			if !changed {
				break
			}
		}
	}

	return collectForwardingCounts(c.forwarding, typeAliases), c.reexportsOut
}

func (c *antiFakeCollector) internalImportNames(f *ast.File) (named map[string]bool, dotPkgs []string) {
	named = map[string]bool{}
	prefix := c.module + "/"
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if c.module != "" && !strings.HasPrefix(path, prefix) {
			continue
		}
		rel := strings.TrimPrefix(path, prefix)
		if imp.Name != nil {
			switch imp.Name.Name {
			case "_":
				continue
			case ".":
				dotPkgs = append(dotPkgs, rel)
			default:
				named[imp.Name.Name] = true
			}
			continue
		}
		if declared := c.pkgNames[rel]; declared != "" {
			named[declared] = true
			continue
		}
		parts := strings.Split(path, "/")
		if last := parts[len(parts)-1]; last != "" {
			named[last] = true
		}
	}
	return named, dotPkgs
}

func unwrapGenericInstantiation(expr ast.Expr) ast.Expr {
	expr = ast.Unparen(expr)
	switch e := expr.(type) {
	case *ast.IndexExpr:
		return ast.Unparen(e.X)
	case *ast.IndexListExpr:
		return ast.Unparen(e.X)
	default:
		return expr
	}
}

func (c *antiFakeCollector) isInternalReexportExpr(expr ast.Expr, internalImports map[string]bool, dotImportPkgs []string) bool {
	target := unwrapGenericInstantiation(expr)
	if sel, ok := target.(*ast.SelectorExpr); ok {
		if id, ok := ast.Unparen(sel.X).(*ast.Ident); ok && internalImports[id.Name] {
			return true
		}
		return false
	}
	if id, ok := target.(*ast.Ident); ok && len(dotImportPkgs) > 0 {
		for _, dep := range dotImportPkgs {
			if c.pkgExported[dep][id.Name] {
				return true
			}
		}
	}
	return false
}

func (c *antiFakeCollector) isTopLevelForwardingFunc(d *ast.FuncDecl, internalImports map[string]bool, dotImportPkgs []string) bool {
	if d.Body == nil {
		return false
	}
	callMatches := func(call *ast.CallExpr) bool {
		return c.isInternalReexportExpr(call.Fun, internalImports, dotImportPkgs)
	}
	return isBodyThinDelegation(d.Body.List, namedResultIdents(d.Type), callMatches)
}

// isForwardingMethod reports whether d is a pure thin delegating shell:
// a call through the receiver (or a collaborator bound from the receiver),
// optionally preceded by a nil guard, and optionally returning via temporary
// locals or named results without adding real logic.
func isForwardingMethod(d *ast.FuncDecl, recv string) bool {
	if d.Body == nil || len(d.Body.List) == 0 {
		return false
	}
	stmts := d.Body.List
	aliases := map[string]bool{recv: true}
	if len(stmts) >= 2 && isNilGuardIf(stmts[0], recv) {
		stmts = stmts[1:]
	}
	if len(stmts) >= 2 {
		if bound, ok := receiverAliasBinding(stmts[0], aliases); ok {
			aliases[bound] = true
			stmts = stmts[1:]
		}
	}
	callMatches := func(call *ast.CallExpr) bool {
		return isReceiverDelegationCall(call, aliases)
	}
	return isBodyThinDelegation(stmts, namedResultIdents(d.Type), callMatches)
}

func isBodyThinDelegation(stmts []ast.Stmt, namedResults map[string]bool, callMatches func(*ast.CallExpr) bool) bool {
	switch len(stmts) {
	case 1:
		call, ok := directStmtCall(stmts[0])
		return ok && callMatches(call)
	case 2:
		return isAssignThenReturnDelegation(stmts[0], stmts[1], namedResults, callMatches)
	default:
		return false
	}
}

func directStmtCall(stmt ast.Stmt) (*ast.CallExpr, bool) {
	switch s := stmt.(type) {
	case *ast.ReturnStmt:
		if len(s.Results) != 1 {
			return nil, false
		}
		c, ok := ast.Unparen(s.Results[0]).(*ast.CallExpr)
		return c, ok
	case *ast.ExprStmt:
		c, ok := ast.Unparen(s.X).(*ast.CallExpr)
		return c, ok
	default:
		return nil, false
	}
}

func isAssignThenReturnDelegation(first, second ast.Stmt, namedResults map[string]bool, callMatches func(*ast.CallExpr) bool) bool {
	assign, ok := first.(*ast.AssignStmt)
	if !ok || (assign.Tok != token.DEFINE && assign.Tok != token.ASSIGN) || len(assign.Rhs) != 1 || len(assign.Lhs) == 0 {
		return false
	}
	call, ok := ast.Unparen(assign.Rhs[0]).(*ast.CallExpr)
	if !ok || !callMatches(call) {
		return false
	}
	lhsNames := make([]string, len(assign.Lhs))
	for i, expr := range assign.Lhs {
		id, ok := ast.Unparen(expr).(*ast.Ident)
		if !ok {
			return false
		}
		lhsNames[i] = id.Name
	}
	ret, ok := second.(*ast.ReturnStmt)
	if !ok {
		return false
	}
	if len(ret.Results) == 0 {
		if len(namedResults) == 0 {
			return false
		}
		for _, name := range lhsNames {
			if name != "_" && !namedResults[name] {
				return false
			}
		}
		return true
	}
	if len(ret.Results) != len(lhsNames) {
		return false
	}
	for i, expr := range ret.Results {
		id, ok := ast.Unparen(expr).(*ast.Ident)
		if !ok || id.Name != lhsNames[i] {
			return false
		}
	}
	return true
}

func namedResultIdents(ft *ast.FuncType) map[string]bool {
	if ft == nil || ft.Results == nil {
		return nil
	}
	out := map[string]bool{}
	for _, field := range ft.Results.List {
		for _, name := range field.Names {
			if name != nil && name.Name != "" && name.Name != "_" {
				out[name.Name] = true
			}
		}
	}
	return out
}

func receiverAliasBinding(stmt ast.Stmt, aliases map[string]bool) (string, bool) {
	assign, ok := stmt.(*ast.AssignStmt)
	if !ok || assign.Tok != token.DEFINE || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return "", false
	}
	id, ok := ast.Unparen(assign.Lhs[0]).(*ast.Ident)
	if !ok || id.Name == "" || id.Name == "_" {
		return "", false
	}
	if !exprRootedAt(assign.Rhs[0], aliases) {
		return "", false
	}
	return id.Name, true
}

func isReceiverDelegationCall(call *ast.CallExpr, aliases map[string]bool) bool {
	target := unwrapGenericInstantiation(call.Fun)
	sel, ok := target.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	return exprRootedAt(sel.X, aliases)
}

func exprRootedAt(expr ast.Expr, roots map[string]bool) bool {
	switch e := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return roots[e.Name]
	case *ast.SelectorExpr:
		return exprRootedAt(e.X, roots)
	case *ast.StarExpr:
		return exprRootedAt(e.X, roots)
	case *ast.IndexExpr:
		return exprRootedAt(e.X, roots)
	case *ast.CallExpr:
		if sel, ok := unwrapGenericInstantiation(e.Fun).(*ast.SelectorExpr); ok {
			return exprRootedAt(sel.X, roots)
		}
		return false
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
	return isNilEqualityCond(ifStmt.Cond, map[string]bool{recv: true})
}

func isNilEqualityCond(expr ast.Expr, roots map[string]bool) bool {
	bin, ok := ast.Unparen(expr).(*ast.BinaryExpr)
	if !ok {
		return false
	}
	switch bin.Op {
	case token.LOR:
		return isNilEqualityCond(bin.X, roots) && isNilEqualityCond(bin.Y, roots)
	case token.EQL:
		return (exprRootedAt(bin.X, roots) && isNilIdent(bin.Y)) || (isNilIdent(bin.X) && exprRootedAt(bin.Y, roots))
	default:
		return false
	}
}

func isNilIdent(expr ast.Expr) bool {
	id, ok := ast.Unparen(expr).(*ast.Ident)
	return ok && id.Name == "nil"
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

func forwardingProblems(found map[string]int, baseline []string) (problems, unfixed, tightened []string, malformed bool) {
	listed := map[string]bool{}
	for _, line := range baseline {
		f := strings.Split(line, "\t")
		if len(f) != 3 || strings.TrimSpace(f[0]) == "" || strings.TrimSpace(f[1]) == "" {
			msg := "a forwarding-shell baseline line is not pkg<TAB>type<TAB>count: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			malformed = true
			continue
		}
		limit, err := strconv.Atoi(f[2])
		if err != nil || limit < 0 {
			msg := "a forwarding-shell baseline line has an invalid count: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			malformed = true
			continue
		}
		key := f[0] + "\t" + f[1]
		where := f[0] + "." + f[1]
		if listed[key] {
			msg := "listed twice in the forwarding-shell baseline: " + where
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			malformed = true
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
	return append(problems, fresh...), append(unfixed, fresh...), tightened, malformed
}

func reexportProblems(found map[string]int, baseline []string) (problems, unfixed, tightened []string, malformed bool) {
	listed := map[string]bool{}
	for _, line := range baseline {
		f := strings.Split(line, "\t")
		if len(f) != 2 || strings.TrimSpace(f[0]) == "" {
			msg := "a reexport-alias baseline line is not pkg<TAB>count: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			malformed = true
			continue
		}
		limit, err := strconv.Atoi(f[1])
		if err != nil || limit < 0 {
			msg := "a reexport-alias baseline line has an invalid count: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			malformed = true
			continue
		}
		if listed[f[0]] {
			msg := "listed twice in the reexport-alias baseline: " + f[0]
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			malformed = true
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
	return append(problems, fresh...), append(unfixed, fresh...), tightened, malformed
}

func TestTypesDoNotHideBehindForwardingShells(t *testing.T) {
	root := repoRoot(t)
	shape := scanCodeShape(t, root)
	if shape.files < 200 {
		t.Fatalf("scanned only %d files; expected full repository scan", shape.files)
	}
	path := filepath.Join(root, "internal", "config", "testdata", "forwarding-shell-baseline.txt")
	header, baseline := baselineLines(t, path)
	problems, unfixed, tightened, malformed := forwardingProblems(shape.forwarding, baseline)
	if os.Getenv(tightenShapeBaselines) == "1" {
		if !malformed {
			writeBaseline(t, path, header, tightened)
			t.Logf("rewrote %s with %d types", path, len(tightened))
		}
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
	if shape.files < 200 {
		t.Fatalf("scanned only %d files; expected full repository scan", shape.files)
	}
	path := filepath.Join(root, "internal", "config", "testdata", "reexport-alias-baseline.txt")
	header, baseline := baselineLines(t, path)
	problems, unfixed, tightened, malformed := reexportProblems(shape.reexports, baseline)
	if os.Getenv(tightenShapeBaselines) == "1" {
		if !malformed {
			writeBaseline(t, path, header, tightened)
			t.Logf("rewrote %s with %d packages", path, len(tightened))
		}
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
import (
	"fmt"
	"strings"
)
type Shell struct { sub *inner; id string; items []int }
func (s *Shell) One(x int) int { return s.sub.One(x) }
func (s *Shell) Two() { s.sub.Two() }
func (s *Shell) Three(x int) int {
	if s == nil || s.sub == nil { return 0 }
	return s.sub.Three(x)
}
func (s *Shell) Four(x int) (int, error) {
	v, err := s.sub.Four(x)
	return v, err
}
func (s *Shell) Five(x int) (v int, err error) {
	v, err = s.sub.Five(x)
	return
}
func (s *Shell) Six(x int) int {
	sub := s.sub
	return sub.Six(x)
}
func (s *Shell) FormatID() string { return fmt.Sprintf("%s", s.id) }
func (s *Shell) TrimmedID() string { return strings.TrimSpace(s.id) }
func (s *Shell) Count() int { return len(s.items) }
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
	col := newAntiFakeCollector("example.com/repo")
	col.addFile("internal/sample", f)
	fwd, _ := col.finalize(nil)
	if got := fwd["internal/sample\tShell"]; got != 6 {
		t.Fatalf("forwarding count = %d, want 6 (got %v)", got, col.forwarding["internal/sample\tShell"])
	}
	problems, unfixed, tightened, malformed := forwardingProblems(
		map[string]int{
			"internal/sample\tShell":  maxForwardingMethods + 1,
			"internal/sample\tGrew":   25,
			"internal/sample\tShrank": 22,
			"internal/sample\tClean":  maxForwardingMethods,
		},
		[]string{
			"internal/sample\tGrew\t24",
			"internal/sample\tShrank\t26",
			"internal/sample\tClean\t25",
			"internal/sample\tGone\t25",
		},
	)
	if malformed {
		t.Fatalf("unexpected malformed flag")
	}
	if len(unfixed) != 2 {
		t.Fatalf("expected 2 unfixed violations (fresh + growth), got unfixed=%v problems=%v", unfixed, problems)
	}
	wantTightened := []string{"internal/sample\tGrew\t24", "internal/sample\tShrank\t22"}
	if strings.Join(tightened, "\n") != strings.Join(wantTightened, "\n") {
		t.Fatalf("tightened = %v, want %v", tightened, wantTightened)
	}
	_, _, _, malformedDup := forwardingProblems(map[string]int{"internal/sample\tDup": 30}, []string{"internal/sample\tDup\t40", "internal/sample\tDup\t25"})
	if !malformedDup {
		t.Fatal("expected duplicate baseline entry to set malformed=true")
	}
	_, _, _, malformedNeg := forwardingProblems(map[string]int{}, []string{"\tEmpty\t10", "internal/sample\tNeg\t-1"})
	if !malformedNeg {
		t.Fatal("expected blank pkg / negative count to set malformed=true")
	}
}

func TestReexportAliasGuardCatchesAliasAndVarReexports(t *testing.T) {
	fset := token.NewFileSet()
	parse := func(name, src string) *ast.File {
		t.Helper()
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	col := newAntiFakeCollector("example.com/repo")
	// Internal package whose directory ends in v2 but declares package original.
	col.addFile("internal/dep/v2", parse("dep.go", `package original
const ExportedConst = 1
func ExportedFunc(x int) int { return x }
func GenericSort[T any](s []T) []T { return s }
`))
	col.addFile("internal/dotdep", parse("dot.go", `package dotdep
func DotHelper() {}
`))
	col.addFile("internal/sample", parse("sample1.go", `package sample
import (
	"errors"
	"time"
	"example.com/repo/internal/dep/v2"
	. "example.com/repo/internal/dotdep"
)
type A = original.A
var ErrOne = original.ExportedConst
var GenericAlias = original.GenericSort[int]
var DotAlias = DotHelper
const (
	C1 = original.ExportedConst
	C2
)
var localHop = original.ExportedFunc
func WrapTop(x int) int { return original.ExportedFunc(x) }
func WrapNamed(x int) (out int) { out = original.ExportedFunc(x); return }
// Standard library values and local errors must not count as internal re-exports.
var StdTimeout = time.Second
var StdErr = errors.ErrUnsupported
var localErr = errors.New("local")
type RealStruct struct { x int }
`))
	col.addFile("internal/sample", parse("sample2.go", `package sample
var ExportedViaHop = localHop
`))
	_, re := col.finalize(nil)
	// Counted: A (1), ErrOne (2), GenericAlias (3), DotAlias (4), C1 (5), C2 (6),
	// localHop (7), WrapTop (8), WrapNamed (9), ExportedViaHop (10).
	if got := re["internal/sample"]; got != 10 {
		t.Fatalf("reexport count = %d, want 10", got)
	}
	problems, unfixed, tightened, malformed := reexportProblems(
		map[string]int{
			"internal/sample": maxPackageReexports + 1,
			"internal/grew":   20,
			"internal/shrank": 17,
			"internal/clean":  maxPackageReexports,
		},
		[]string{
			"internal/grew\t19",
			"internal/shrank\t22",
			"internal/clean\t20",
			"internal/gone\t20",
		},
	)
	if malformed {
		t.Fatalf("unexpected malformed flag")
	}
	if len(unfixed) != 2 {
		t.Fatalf("expected 2 unfixed violations (fresh + growth), got unfixed=%v problems=%v", unfixed, problems)
	}
	wantTightened := []string{"internal/grew\t19", "internal/shrank\t17"}
	if strings.Join(tightened, "\n") != strings.Join(wantTightened, "\n") {
		t.Fatalf("tightened = %v, want %v", tightened, wantTightened)
	}
	_, _, _, malformedBad := reexportProblems(map[string]int{}, []string{"\t5", "internal/neg\t-2", "internal/dup\t20", "internal/dup\t18"})
	if !malformedBad {
		t.Fatal("expected blank/negative/duplicate reexport baseline entries to set malformed=true")
	}
}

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
	// struct-size guard for same-package and cross-package promoted methods.
	maxForwardingMethods = 20
	// maxPackageReexports bounds exported type aliases (`type X = sub.Y`),
	// internal-module symbol re-exports (`var/const X = sub.Y`), and exported
	// top-level forwarding functions (`func F(...) { return sub.F(...) }`) in one
	// production package so refactors cannot fake slimming by leaving hundreds of
	// compatibility shells.
	maxPackageReexports = 15
)

type antiFakeFileRecord struct {
	pkg  string
	file *ast.File
}

type antiFakeCollector struct {
	module           string
	files            []antiFakeFileRecord
	pkgNames         map[string]string
	pkgExported      map[string]map[string]bool
	pkgExportedTypes map[string]map[string]bool
	pkgCallables     map[string]map[string]bool
	forwarding       map[string]map[string]bool
	reexportsOut     map[string]int
}

func newAntiFakeCollector(module string) *antiFakeCollector {
	return &antiFakeCollector{
		module:           module,
		pkgNames:         map[string]string{},
		pkgExported:      map[string]map[string]bool{},
		pkgExportedTypes: map[string]map[string]bool{},
		pkgCallables:     map[string]map[string]bool{},
		forwarding:       map[string]map[string]bool{},
		reexportsOut:     map[string]int{},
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
	if c.pkgExportedTypes[pkg] == nil {
		c.pkgExportedTypes[pkg] = map[string]bool{}
	}
	if c.pkgCallables[pkg] == nil {
		c.pkgCallables[pkg] = map[string]bool{}
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name != nil && s.Name.IsExported() {
						c.pkgExported[pkg][s.Name.Name] = true
						c.pkgExportedTypes[pkg][s.Name.Name] = true
					}
				case *ast.ValueSpec:
					for _, name := range s.Names {
						if name == nil || name.Name == "" || name.Name == "_" {
							continue
						}
						if name.IsExported() {
							c.pkgExported[pkg][name.Name] = true
						}
						if d.Tok == token.VAR {
							c.pkgCallables[pkg][name.Name] = true
						}
					}
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name != nil && d.Name.Name != "" && d.Name.Name != "_" {
				c.pkgCallables[pkg][d.Name.Name] = true
				if d.Name.IsExported() {
					c.pkgExported[pkg][d.Name.Name] = true
				}
			}
		}
	}
}

func (c *antiFakeCollector) finalize(typeAliases map[string]string) (forwarding map[string]int, reexports map[string]int) {
	type pendingIdentRef struct {
		source string
		target string
	}
	directTypeReexports := map[string]map[string]bool{}
	localTypeAliases := map[string][]pendingIdentRef{}
	directValueReexports := map[string]map[string]bool{}
	localValueAliases := map[string][]pendingIdentRef{}
	exportedReexports := map[string]map[string]bool{}

	recordExported := func(pkg, name string) {
		if !ast.IsExported(name) {
			return
		}
		if exportedReexports[pkg] == nil {
			exportedReexports[pkg] = map[string]bool{}
		}
		exportedReexports[pkg][name] = true
	}

	for _, rec := range c.files {
		pkg := rec.pkg
		f := rec.file
		internalImports, dotImportPkgs := c.internalImportNames(f)
		if directTypeReexports[pkg] == nil {
			directTypeReexports[pkg] = map[string]bool{}
		}
		if directValueReexports[pkg] == nil {
			directValueReexports[pkg] = map[string]bool{}
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				switch d.Tok {
				case token.TYPE:
					for _, spec := range d.Specs {
						ts, ok := spec.(*ast.TypeSpec)
						if !ok || !ts.Assign.IsValid() || ts.Name == nil {
							continue
						}
						name := ts.Name.Name
						if name == "" || name == "_" {
							continue
						}
						if c.isInternalTypeAliasExpr(ts.Type, internalImports, dotImportPkgs) {
							directTypeReexports[pkg][name] = true
							recordExported(pkg, name)
							continue
						}
						if id, ok := unwrapTypeBase(ts.Type).(*ast.Ident); ok && id.Name != "" && id.Name != "_" {
							localTypeAliases[pkg] = append(localTypeAliases[pkg], pendingIdentRef{source: name, target: id.Name})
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
							if name == "" || name == "_" {
								continue
							}
							if c.isInternalReexportValueExpr(val, internalImports, dotImportPkgs) {
								directValueReexports[pkg][name] = true
								recordExported(pkg, name)
								continue
							}
							if target, ok := localIdentTarget(val); ok {
								localValueAliases[pkg] = append(localValueAliases[pkg], pendingIdentRef{source: name, target: target})
								continue
							}
							if fl, ok := ast.Unparen(val).(*ast.FuncLit); ok && fl.Body != nil && fl.Type != nil {
								if target, ok := c.funcBodySamePkgForwardTarget(fl.Type, fl.Body.List, pkg); ok {
									localValueAliases[pkg] = append(localValueAliases[pkg], pendingIdentRef{source: name, target: target})
								}
							}
						}
					}
				}
			case *ast.FuncDecl:
				if d.Body == nil || d.Name == nil {
					continue
				}
				if d.Recv == nil || len(d.Recv.List) == 0 {
					name := d.Name.Name
					if name == "" || name == "_" {
						continue
					}
					if c.isTopLevelForwardingFunc(d, internalImports, dotImportPkgs) {
						directValueReexports[pkg][name] = true
						recordExported(pkg, name)
						continue
					}
					if target, ok := c.topLevelSamePkgForwardTarget(d, pkg); ok {
						localValueAliases[pkg] = append(localValueAliases[pkg], pendingIdentRef{source: name, target: target})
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
				if c.isForwardingMethod(d, pkg, recvName, internalImports, dotImportPkgs) {
					key := pkg + "\t" + recvType
					if c.forwarding[key] == nil {
						c.forwarding[key] = map[string]bool{}
					}
					c.forwarding[key][d.Name.Name] = true
				}
			}
		}
	}

	// Propagate same-package type and value hops (`type local = sub.T; type Exported = local`,
	// `var local = sub.X; var Exported = local`, or unexported forwarding wrappers)
	// to a fixed point so multi-file indirection cannot hide exported re-exports.
	propagate := func(direct map[string]map[string]bool, aliases map[string][]pendingIdentRef) {
		for pkg, refs := range aliases {
			known := direct[pkg]
			if len(known) == 0 {
				continue
			}
			for {
				changed := false
				for _, ref := range refs {
					if known[ref.target] && !known[ref.source] {
						known[ref.source] = true
						recordExported(pkg, ref.source)
						changed = true
					}
				}
				if !changed {
					break
				}
			}
		}
	}
	propagate(directTypeReexports, localTypeAliases)
	propagate(directValueReexports, localValueAliases)

	for pkg, names := range exportedReexports {
		if len(names) > 0 {
			c.reexportsOut[pkg] = len(names)
		}
	}

	return collectForwardingCounts(c.forwarding, typeAliases), c.reexportsOut
}

func (c *antiFakeCollector) internalImportNames(f *ast.File) (named map[string]string, dotPkgs []string) {
	named = map[string]string{}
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
				named[imp.Name.Name] = rel
			}
			continue
		}
		if declared := c.pkgNames[rel]; declared != "" {
			named[declared] = rel
			continue
		}
		parts := strings.Split(path, "/")
		if last := parts[len(parts)-1]; last != "" {
			named[last] = rel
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

func unwrapTypeBase(expr ast.Expr) ast.Expr {
	for {
		expr = ast.Unparen(expr)
		switch e := expr.(type) {
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		default:
			return expr
		}
	}
}

func localIdentTarget(expr ast.Expr) (string, bool) {
	e := unwrapGenericInstantiation(expr)
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		e = unwrapGenericInstantiation(u.X)
	}
	id, ok := e.(*ast.Ident)
	if !ok || id.Name == "" || id.Name == "_" {
		return "", false
	}
	return id.Name, true
}

func (c *antiFakeCollector) isInternalSymbolRef(expr ast.Expr, internalImports map[string]string, dotImportPkgs []string, locals map[string]bool, excludeTypes bool) bool {
	target := unwrapGenericInstantiation(expr)
	if sel, ok := target.(*ast.SelectorExpr); ok {
		if id, ok := ast.Unparen(sel.X).(*ast.Ident); ok && !locals[id.Name] {
			if rel, ok := internalImports[id.Name]; ok {
				if excludeTypes && c.pkgExportedTypes[rel][sel.Sel.Name] {
					return false
				}
				return true
			}
		}
		return false
	}
	if id, ok := target.(*ast.Ident); ok && !locals[id.Name] && len(dotImportPkgs) > 0 {
		for _, dep := range dotImportPkgs {
			if c.pkgExported[dep][id.Name] {
				if excludeTypes && c.pkgExportedTypes[dep][id.Name] {
					continue
				}
				return true
			}
		}
	}
	return false
}

func (c *antiFakeCollector) isInternalTypeAliasExpr(expr ast.Expr, internalImports map[string]string, dotImportPkgs []string) bool {
	base := unwrapTypeBase(expr)
	return c.isInternalSymbolRef(base, internalImports, dotImportPkgs, nil, false)
}

func (c *antiFakeCollector) isInternalReexportValueExpr(expr ast.Expr, internalImports map[string]string, dotImportPkgs []string) bool {
	target := unwrapGenericInstantiation(expr)
	switch e := target.(type) {
	case *ast.FuncLit:
		return c.isFuncLitForwarding(e, internalImports, dotImportPkgs)
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return c.isInternalSymbolRef(e.X, internalImports, dotImportPkgs, nil, false)
		}
		return false
	case *ast.SelectorExpr:
		if c.isInternalSymbolRef(e, internalImports, dotImportPkgs, nil, false) {
			return true
		}
		// Method expressions such as (*sub.T).M, (sub.T).M, or sub.T.M.
		base := unwrapTypeBase(e.X)
		return c.isInternalSymbolRef(base, internalImports, dotImportPkgs, nil, false)
	case *ast.Ident:
		return c.isInternalSymbolRef(e, internalImports, dotImportPkgs, nil, false)
	default:
		return false
	}
}

func (c *antiFakeCollector) isFuncLitForwarding(fl *ast.FuncLit, internalImports map[string]string, dotImportPkgs []string) bool {
	if fl == nil || fl.Body == nil || fl.Type == nil {
		return false
	}
	return c.isForwardingFuncBody(fl.Type, fl.Body.List, internalImports, dotImportPkgs)
}

func (c *antiFakeCollector) isTopLevelForwardingFunc(d *ast.FuncDecl, internalImports map[string]string, dotImportPkgs []string) bool {
	if d == nil || d.Body == nil || d.Type == nil {
		return false
	}
	return c.isForwardingFuncBody(d.Type, d.Body.List, internalImports, dotImportPkgs)
}

func (c *antiFakeCollector) isForwardingFuncBody(ft *ast.FuncType, stmts []ast.Stmt, internalImports map[string]string, dotImportPkgs []string) bool {
	if len(stmts) == 0 {
		return false
	}
	params := funcParamNames(ft)
	locals := funcScopeBindings(ft, nil)
	reexportAliases := map[string]bool{}

	for len(stmts) >= 2 {
		name, rhs, ok := singleLocalBinding(stmts[0])
		if !ok {
			break
		}
		if c.isInternalCallableAlias(rhs, internalImports, dotImportPkgs, locals, reexportAliases) {
			reexportAliases[name] = true
			locals[name] = true
			delete(params, name)
			stmts = stmts[1:]
			continue
		}
		break
	}

	callMatches := func(call *ast.CallExpr) bool {
		if !argsArePureForwardedParams(call.Args, params) {
			return false
		}
		return c.isInternalCallableAlias(call.Fun, internalImports, dotImportPkgs, locals, reexportAliases)
	}
	return isBodyThinDelegation(stmts, namedResultIdents(ft), callMatches)
}

func (c *antiFakeCollector) isInternalCallableAlias(expr ast.Expr, internalImports map[string]string, dotImportPkgs []string, locals, reexportAliases map[string]bool) bool {
	target := unwrapGenericInstantiation(expr)
	if id, ok := target.(*ast.Ident); ok && reexportAliases[id.Name] {
		return true
	}
	if sel, ok := target.(*ast.SelectorExpr); ok {
		if c.isInternalSymbolRef(sel, internalImports, dotImportPkgs, locals, true) {
			return true
		}
		base := unwrapTypeBase(sel.X)
		return c.isInternalSymbolRef(base, internalImports, dotImportPkgs, locals, false)
	}
	return c.isInternalSymbolRef(target, internalImports, dotImportPkgs, locals, true)
}

// topLevelSamePkgForwardTarget reports whether d is a thin pass-through to a
// same-package callable (e.g., `func Exported(x int) int { return helper(x) }`)
// so unexported re-export wrappers propagate to exported callers.
func (c *antiFakeCollector) topLevelSamePkgForwardTarget(d *ast.FuncDecl, pkg string) (string, bool) {
	if d == nil || d.Body == nil || d.Type == nil {
		return "", false
	}
	return c.funcBodySamePkgForwardTarget(d.Type, d.Body.List, pkg)
}

func (c *antiFakeCollector) funcBodySamePkgForwardTarget(ft *ast.FuncType, stmts []ast.Stmt, pkg string) (string, bool) {
	if ft == nil || len(stmts) == 0 {
		return "", false
	}
	params := funcParamNames(ft)
	locals := funcScopeBindings(ft, nil)
	var matchedTarget string
	callMatches := func(call *ast.CallExpr) bool {
		if !argsArePureForwardedParams(call.Args, params) {
			return false
		}
		id, ok := unwrapGenericInstantiation(call.Fun).(*ast.Ident)
		if !ok || locals[id.Name] || !c.pkgCallables[pkg][id.Name] {
			return false
		}
		matchedTarget = id.Name
		return true
	}
	if isBodyThinDelegation(stmts, namedResultIdents(ft), callMatches) {
		return matchedTarget, true
	}
	return "", false
}

// isForwardingMethod reports whether d is a pure thin delegating shell:
// a call through a collaborator bound from the receiver (including method values
// such as `fn := s.sub.Do; return fn(n)`), or a thin call to a same-package or
// internal-package helper forwarding the receiver or one of its fields with
// unchanged parameters, optionally preceded by nil guards and local aliases,
// and optionally returning via temporary locals or named results without adding
// real logic. Same-receiver overloads (`s.otherMethod(...)`) and calls that add
// constants, closures, composite literals, or derived arguments are excluded.
func (c *antiFakeCollector) isForwardingMethod(d *ast.FuncDecl, pkg, recv string, internalImports map[string]string, dotImportPkgs []string) bool {
	if d.Body == nil || len(d.Body.List) == 0 {
		return false
	}
	stmts := d.Body.List
	params := funcParamNames(d.Type)
	locals := funcScopeBindings(d.Type, d.Recv)
	// depths tracks expressions rooted at the receiver:
	//   0 = receiver itself (`s`, `self := s`)
	//   1 = collaborator field/getter (`s.sub`, `sub := s.sub`, `s.getSub()`)
	//  >=2 = collaborator method value (`s.sub.Do`, `fn := s.sub.Do`, `fn := sub.Do`)
	depths := map[string]int{recv: 0}
	// pureFieldAliases tracks identifiers that are pure receiver or field paths
	// (no embedded function calls), used when validating helper arguments.
	pureFieldAliases := map[string]bool{recv: true}

	for len(stmts) >= 2 {
		if isNilGuardIf(stmts[0], depths, params) {
			stmts = stmts[1:]
			continue
		}
		if name, depth, pureField, ok := receiverAliasBinding(stmts[0], depths, pureFieldAliases, params); ok {
			depths[name] = depth
			if pureField {
				pureFieldAliases[name] = true
			}
			locals[name] = true
			delete(params, name)
			stmts = stmts[1:]
			continue
		}
		break
	}

	callMatches := func(call *ast.CallExpr) bool {
		if isCollaboratorDelegationCall(call, depths, params) {
			return true
		}
		return c.isHelperDelegationCall(call, pkg, internalImports, dotImportPkgs, locals, params, pureFieldAliases)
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

func funcParamNames(ft *ast.FuncType) map[string]bool {
	out := map[string]bool{}
	if ft == nil || ft.Params == nil {
		return out
	}
	for _, field := range ft.Params.List {
		for _, name := range field.Names {
			if name != nil && name.Name != "" && name.Name != "_" {
				out[name.Name] = true
			}
		}
	}
	return out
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

// funcScopeBindings collects identifiers bound in the function signature
// (receiver, type parameters, parameters, and named result parameters).
func funcScopeBindings(ft *ast.FuncType, recv *ast.FieldList) map[string]bool {
	out := map[string]bool{}
	addFields := func(fl *ast.FieldList) {
		if fl == nil {
			return
		}
		for _, field := range fl.List {
			for _, name := range field.Names {
				if name != nil && name.Name != "" && name.Name != "_" {
					out[name.Name] = true
				}
			}
		}
	}
	addFields(recv)
	if ft != nil {
		addFields(ft.TypeParams)
		addFields(ft.Params)
		addFields(ft.Results)
	}
	return out
}

func singleLocalBinding(stmt ast.Stmt) (name string, rhs ast.Expr, ok bool) {
	switch s := stmt.(type) {
	case *ast.AssignStmt:
		if s.Tok != token.DEFINE || len(s.Lhs) != 1 || len(s.Rhs) != 1 {
			return "", nil, false
		}
		id, ok := ast.Unparen(s.Lhs[0]).(*ast.Ident)
		if !ok || id.Name == "" || id.Name == "_" {
			return "", nil, false
		}
		return id.Name, s.Rhs[0], true
	case *ast.DeclStmt:
		gd, ok := s.Decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR || len(gd.Specs) != 1 {
			return "", nil, false
		}
		vs, ok := gd.Specs[0].(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 || vs.Names[0] == nil {
			return "", nil, false
		}
		id := vs.Names[0].Name
		if id == "" || id == "_" {
			return "", nil, false
		}
		return id, vs.Values[0], true
	default:
		return "", nil, false
	}
}

func argsArePureForwardedParams(args []ast.Expr, params map[string]bool) bool {
	for _, arg := range args {
		id, ok := ast.Unparen(arg).(*ast.Ident)
		if !ok || !params[id.Name] {
			return false
		}
	}
	return true
}

func isPureReceiverFieldExpr(expr ast.Expr, pureFieldAliases map[string]bool) bool {
	switch e := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return pureFieldAliases[e.Name]
	case *ast.SelectorExpr:
		return isPureReceiverFieldExpr(e.X, pureFieldAliases)
	default:
		return false
	}
}

func receiverAliasBinding(stmt ast.Stmt, depths map[string]int, pureFieldAliases, params map[string]bool) (string, int, bool, bool) {
	name, rhs, ok := singleLocalBinding(stmt)
	if !ok {
		return "", 0, false, false
	}
	depth, ok := receiverExprDepth(rhs, depths, params)
	if !ok {
		return "", 0, false, false
	}
	return name, depth, isPureReceiverFieldExpr(rhs, pureFieldAliases), true
}

func isCollaboratorDelegationCall(call *ast.CallExpr, depths map[string]int, params map[string]bool) bool {
	if !argsArePureForwardedParams(call.Args, params) {
		return false
	}
	target := unwrapGenericInstantiation(call.Fun)
	depth, ok := receiverExprDepth(target, depths, params)
	// depth >= 2 requires at least one collaborator hop beyond the receiver:
	//   s.sub.Do(...)     -> depth 2 (caught)
	//   fn := s.sub.Do; fn(...) -> depth 2 (caught)
	//   s.otherMethod(...) -> depth 1 (same-receiver overload, excluded)
	return ok && depth >= 2
}

func (c *antiFakeCollector) isHelperDelegationCall(call *ast.CallExpr, pkg string, internalImports map[string]string, dotImportPkgs []string, locals, params, pureFieldAliases map[string]bool) bool {
	target := unwrapGenericInstantiation(call.Fun)
	isHelper := false
	switch e := target.(type) {
	case *ast.Ident:
		if !locals[e.Name] {
			if c.pkgCallables[pkg][e.Name] {
				isHelper = true
			} else {
				isHelper = c.isInternalSymbolRef(e, internalImports, dotImportPkgs, locals, true)
			}
		}
	case *ast.SelectorExpr:
		isHelper = c.isInternalSymbolRef(e, internalImports, dotImportPkgs, locals, true)
	}
	if !isHelper {
		return false
	}
	recvArgs := 0
	for _, arg := range call.Args {
		u := ast.Unparen(arg)
		if id, ok := u.(*ast.Ident); ok && params[id.Name] {
			continue
		}
		if isPureReceiverFieldExpr(u, pureFieldAliases) {
			recvArgs++
			continue
		}
		return false
	}
	return recvArgs == 1
}

// receiverExprDepth computes how many member hops expr is beyond the receiver.
// depth 0 is the receiver itself, depth 1 is a direct field or same-receiver
// method, and depth >= 2 is a collaborator method or nested member.
func receiverExprDepth(expr ast.Expr, depths map[string]int, params map[string]bool) (int, bool) {
	switch e := ast.Unparen(expr).(type) {
	case *ast.Ident:
		d, ok := depths[e.Name]
		return d, ok
	case *ast.SelectorExpr:
		d, ok := receiverExprDepth(e.X, depths, params)
		if !ok {
			return 0, false
		}
		return d + 1, true
	case *ast.StarExpr:
		return receiverExprDepth(e.X, depths, params)
	case *ast.IndexExpr:
		d, ok := receiverExprDepth(e.X, depths, params)
		if !ok {
			return 0, false
		}
		// Indexing a depth-0 receiver (`s[i]`) yields an element collaborator;
		// indexing a deeper expression preserves depth so generic method
		// instantiations (`s.otherMethod[int]`) do not inflate depth.
		if d == 0 {
			return 1, true
		}
		return d, true
	case *ast.IndexListExpr:
		return receiverExprDepth(e.X, depths, params)
	case *ast.CallExpr:
		if !argsArePureForwardedParams(e.Args, params) {
			return 0, false
		}
		target := unwrapGenericInstantiation(e.Fun)
		d, ok := receiverExprDepth(target, depths, params)
		if !ok || d < 1 {
			return 0, false
		}
		return d, true
	default:
		return 0, false
	}
}

func isNilGuardIf(stmt ast.Stmt, depths map[string]int, params map[string]bool) bool {
	ifStmt, ok := stmt.(*ast.IfStmt)
	if !ok || ifStmt.Init != nil || ifStmt.Else != nil || ifStmt.Body == nil || len(ifStmt.Body.List) > 1 {
		return false
	}
	if len(ifStmt.Body.List) == 1 {
		if _, isRet := ifStmt.Body.List[0].(*ast.ReturnStmt); !isRet {
			return false
		}
	}
	return isNilEqualityCond(ifStmt.Cond, depths, params)
}

func isNilEqualityCond(expr ast.Expr, depths map[string]int, params map[string]bool) bool {
	bin, ok := ast.Unparen(expr).(*ast.BinaryExpr)
	if !ok {
		return false
	}
	switch bin.Op {
	case token.LOR:
		return isNilEqualityCond(bin.X, depths, params) && isNilEqualityCond(bin.Y, depths, params)
	case token.EQL:
		_, xRooted := receiverExprDepth(bin.X, depths, params)
		_, yRooted := receiverExprDepth(bin.Y, depths, params)
		return (xRooted && isNilIdent(bin.Y)) || (isNilIdent(bin.X) && yRooted)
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
		if len(f) != 3 || f[0] == "" || f[1] == "" || f[0] != strings.TrimSpace(f[0]) || f[1] != strings.TrimSpace(f[1]) {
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
		if len(f) != 2 || f[0] == "" || f[0] != strings.TrimSpace(f[0]) {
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
	if shape.files < 500 {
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
	if shape.files < 500 {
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
	_, _, _, malformedWS := forwardingProblems(map[string]int{}, []string{" internal/sample\tShell\t25", "internal/sample\tShell \t25"})
	if !malformedWS {
		t.Fatal("expected leading/trailing whitespace around baseline keys to set malformed=true")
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
	// Counted exported declarations only (localHop is unexported, used only for hop propagation):
	// A (1), ErrOne (2), GenericAlias (3), DotAlias (4), C1 (5), C2 (6),
	// WrapTop (7), WrapNamed (8), ExportedViaHop (9).
	if got := re["internal/sample"]; got != 9 {
		t.Fatalf("reexport count = %d, want 9", got)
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
	_, _, _, malformedBad := reexportProblems(map[string]int{}, []string{"\t5", "internal/neg\t-2", "internal/dup\t20", "internal/dup\t18", " internal/ws\t20"})
	if !malformedBad {
		t.Fatal("expected blank/negative/duplicate/whitespace reexport baseline entries to set malformed=true")
	}
}

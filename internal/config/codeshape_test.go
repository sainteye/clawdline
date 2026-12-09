package config_test

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Ratchets on the shape of the Go code keep small changes from quietly
// piling every new case into the nearest function or reaching across layers.
//
// Layers: docs/plan.md §3 says `domain` imports no adapter or transport, and
// `transport` imports no adapter; docs/architecture.md adds that app use cases
// reach the platform through ports. The second rule and the app rule were not
// true when this guard was written, so the edges that broke them are listed in
// testdata/layer-baseline.txt. A new edge fails. A listed edge that is gone
// fails too, so the list only shrinks. Nothing under `domain` may be listed.
//
// Functions: a function with more than maxFunctionStatements statements or
// maxFunctionBranches branches is hard to review because its correctness
// depends on conditions established far from the line being read. Those that
// already existed are in testdata/function-size-baseline.txt with their size.
// They may not grow; a new one over either limit fails; one that has shrunk or
// gone must have its line lowered or removed. Statements, not lines, are
// counted, so a long data table (one return of a literal) is not a long
// function.
//
// Only production files are measured: tests may wire real adapters together.
// Generated files are skipped. Every GOOS file is read, not only this
// machine's, so a Windows-only file cannot hide an edge.
//
// Files: a production file over maxFileLines lines is one every agent must
// read a large part of before changing it, and the place parallel work
// collides. Those over the limit when this guard was written are in
// testdata/file-size-baseline.txt with their line count, which is a ceiling:
// the file may not grow past it, and a new file may not pass the limit.
// Unlike a function, a file that shrinks below its ceiling does not fail,
// because nearly every edit of a large file changes its length and a list
// that had to follow each one would be the hand-synced list this repository
// already removed once. A listed file that is gone or now fits the limit
// must have its line removed.
//
// Structs: count fields in inline struct types and distinct methods reachable
// through same-package struct embeddings. An over-limit type may only shrink.
//
// After a refactor shrinks something, run the guard with
// CLAWDLINE_TIGHTEN_SHAPE_BASELINES=1 to rewrite the shape baselines. That mode
// only removes entries and lowers numbers; it never adds or raises one, so
// growing past the baseline is a hand edit that a reviewer sees in the diff.

const (
	maxFunctionStatements = 100
	maxFunctionBranches   = 40
	maxFileLines          = 1000
	maxStructFields       = 40
	maxTypeMethods        = 100
	maxPackageFiles       = 80
)

const tightenShapeBaselines = "CLAWDLINE_TIGHTEN_SHAPE_BASELINES"

// forbiddenLayers maps a layer to the layers its production code may not
// import.
var forbiddenLayers = map[string][]string{
	"domain":    {"app", "adapters", "transport", "daemon", "cmd"},
	"app":       {"adapters", "transport", "daemon", "cmd"},
	"adapters":  {"transport", "daemon", "cmd"},
	"transport": {"adapters", "daemon", "cmd"},
}

// layerOf names the layer of a repository-relative package directory or
// module-relative import path, or "" outside the layered tree.
func layerOf(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if parts[0] == "cmd" {
		return "cmd"
	}
	if len(parts) >= 2 && parts[0] == "internal" {
		switch parts[1] {
		case "domain", "app", "adapters", "transport", "daemon":
			return parts[1]
		}
	}
	return ""
}

func forbidden(fromLayer, toLayer string) bool {
	for _, l := range forbiddenLayers[fromLayer] {
		if l == toLayer {
			return true
		}
	}
	return false
}

type functionSize struct {
	statements, branches int
}

func (s functionSize) over() bool {
	return s.statements > maxFunctionStatements || s.branches > maxFunctionBranches
}

type structSize struct {
	fields, methods int
}

func (s structSize) over() bool {
	return s.fields > maxStructFields || s.methods > maxTypeMethods
}

type structLiteral struct {
	ownFields         int
	embedded          []rawTypeRef
	fieldOnlyEmbedded []rawTypeRef
}

type structDeclaration struct {
	literal  bool
	decls    []structLiteral
	rawBases []rawTypeRef
}

type resolvedStructDeclaration struct {
	decls    []resolvedStructLiteral
	embedded []string
}

type resolvedStructLiteral struct {
	ownFields         int
	embedded          []string
	fieldOnlyEmbedded []string
}

type fileImportTable struct {
	named     map[string]string
	unaliased []string
	dot       []string
}

type rawTypeRef struct {
	pkg      string
	imports  fileImportTable
	impName  string
	name     string
	typeArgs []rawTypeRef
}

// measureFunction counts the statements and branches in a body, including
// those of the closures it declares: a closure is still read as part of the
// function that holds it.
func measureFunction(body *ast.BlockStmt) functionSize {
	var s functionSize
	ast.Inspect(body, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.BlockStmt, *ast.EmptyStmt:
		case ast.Stmt:
			s.statements++
		}
		switch n.(type) {
		case *ast.IfStmt, *ast.CaseClause, *ast.CommClause, *ast.ForStmt, *ast.RangeStmt:
			s.branches++
		}
		return true
	})
	return s
}

func receiverTypeName(t ast.Expr) string {
	for {
		switch x := t.(type) {
		case *ast.ParenExpr:
			t = x.X
			continue
		case *ast.StarExpr:
			t = x.X
			continue
		case *ast.IndexExpr:
			t = x.X
			continue
		case *ast.IndexListExpr:
			t = x.X
			continue
		}
		break
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// peelRefExpr unwraps parens, variadic ellipsis, pointer stars, and generic
// instantiation brackets from a type expression. It recognizes both unqualified
// local identifiers (impName == "") and package-qualified selectors (impName != "").
func peelRefExpr(t ast.Expr) (impName, name string, isPtr bool, typeArgs []ast.Expr) {
	for {
		switch x := t.(type) {
		case *ast.ParenExpr:
			t = x.X
			continue
		case *ast.Ellipsis:
			t = x.Elt
			continue
		case *ast.StarExpr:
			isPtr = true
			t = x.X
			continue
		case *ast.IndexExpr:
			if typeArgs == nil {
				typeArgs = []ast.Expr{x.Index}
			}
			t = x.X
			continue
		case *ast.IndexListExpr:
			if typeArgs == nil {
				typeArgs = x.Indices
			}
			t = x.X
			continue
		}
		break
	}
	switch x := t.(type) {
	case *ast.Ident:
		return "", x.Name, isPtr, typeArgs
	case *ast.SelectorExpr:
		if pkgID, ok := x.X.(*ast.Ident); ok {
			return pkgID.Name, x.Sel.Name, isPtr, typeArgs
		}
	}
	return "", "", false, nil
}

// peelTypeExpr unwraps parens, variadic ellipsis, pointer stars, and generic
// instantiation brackets from a type expression. When the underlying type is an
// unqualified local identifier, it returns that name, whether any `*` was seen,
// and any generic type argument expressions.
func peelTypeExpr(t ast.Expr) (name string, isPtr bool, typeArgs []ast.Expr) {
	impName, name, isPtr, typeArgs := peelRefExpr(t)
	if impName != "" {
		return "", false, nil
	}
	return name, isPtr, typeArgs
}

func typeParamNames(list *ast.FieldList) map[string]bool {
	if list == nil || len(list.List) == 0 {
		return nil
	}
	out := map[string]bool{}
	for _, fld := range list.List {
		for _, id := range fld.Names {
			out[id.Name] = true
		}
	}
	return out
}

func typeParamIndex(list *ast.FieldList) map[string]int {
	if list == nil || len(list.List) == 0 {
		return nil
	}
	out := map[string]int{}
	idx := 0
	for _, fld := range list.List {
		for _, id := range fld.Names {
			out[id.Name] = idx
			idx++
		}
	}
	return out
}

// receiverTypeParamNames extracts type parameter names from a method receiver
// such as `*Box[T]` or `Map[K, V]` so they are not confused with same-package
// concrete types of the same name.
func receiverTypeParamNames(t ast.Expr) map[string]bool {
	for {
		switch x := t.(type) {
		case *ast.ParenExpr:
			t = x.X
			continue
		case *ast.StarExpr:
			t = x.X
			continue
		}
		break
	}
	var indices []ast.Expr
	switch x := t.(type) {
	case *ast.IndexExpr:
		indices = []ast.Expr{x.Index}
	case *ast.IndexListExpr:
		indices = x.Indices
	default:
		return nil
	}
	out := map[string]bool{}
	for _, idx := range indices {
		if id, ok := ast.Unparen(idx).(*ast.Ident); ok {
			out[id.Name] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type paramCoupling struct {
	pkg        string
	funcID     string
	rawRecv    string
	target     string
	isPtr      bool
	typeArgs   []string
	typeArgPtr []bool
}

type genericTypeDef struct {
	isPtr       bool
	paramIndex  int
	targetKey   string
	argMapping  []int
	concreteArg []string
	concretePtr []bool
}

type genericInst struct {
	targetKey string
	isPtr     bool
	args      []string
	argPtrs   []bool
}

type typeShapeCollector struct {
	module          string
	pkgNames        map[string]map[string]bool
	structs         map[string]structDeclaration
	declaredTypes   map[string]bool
	methods         map[string]map[string]bool
	ifaceMethods    map[string]map[string]bool
	ifaceEmbedded   map[string][]rawTypeRef
	aliases         map[string]string
	rawEmbedAliases map[string][]rawTypeRef
	ptrTypes        map[string]string
	definedBases    map[string]string
	genericTypes    map[string]genericTypeDef
	typeSpecInsts   map[string]genericInst
	couplings       []paramCoupling
}

func newTypeShapeCollector(module string) *typeShapeCollector {
	return &typeShapeCollector{
		module:          module,
		pkgNames:        map[string]map[string]bool{},
		structs:         map[string]structDeclaration{},
		declaredTypes:   map[string]bool{},
		methods:         map[string]map[string]bool{},
		ifaceMethods:    map[string]map[string]bool{},
		ifaceEmbedded:   map[string][]rawTypeRef{},
		aliases:         map[string]string{},
		rawEmbedAliases: map[string][]rawTypeRef{},
		ptrTypes:        map[string]string{},
		definedBases:    map[string]string{},
		genericTypes:    map[string]genericTypeDef{},
		typeSpecInsts:   map[string]genericInst{},
	}
}

func isBuildIgnored(f *ast.File) bool {
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			if c.Pos() > f.Package {
				return false
			}
			txt := strings.TrimSpace(strings.TrimPrefix(c.Text, "//"))
			if txt == "go:build ignore" || txt == "+build ignore" {
				return true
			}
		}
	}
	return false
}

func makeRawTypeRef(pkg string, imports fileImportTable, expr ast.Expr) (rawTypeRef, bool) {
	impName, name, _, typeArgs := peelRefExpr(expr)
	if name == "" {
		return rawTypeRef{}, false
	}
	ref := rawTypeRef{
		pkg:     pkg,
		imports: imports,
		impName: impName,
		name:    name,
	}
	if len(typeArgs) > 0 {
		ref.typeArgs = make([]rawTypeRef, len(typeArgs))
		for i, ta := range typeArgs {
			if argRef, ok := makeRawTypeRef(pkg, imports, ta); ok {
				ref.typeArgs[i] = argRef
			}
		}
	}
	return ref, true
}

func (tc *typeShapeCollector) fileImports(f *ast.File) fileImportTable {
	tbl := fileImportTable{named: map[string]string{}}
	if tc.module == "" {
		return tbl
	}
	prefix := tc.module + "/"
	for _, imp := range f.Imports {
		target, err := strconv.Unquote(imp.Path.Value)
		if err != nil || !strings.HasPrefix(target, prefix) {
			continue
		}
		relPkg := strings.TrimPrefix(target, prefix)
		if imp.Name != nil {
			switch imp.Name.Name {
			case "_":
				continue
			case ".":
				tbl.dot = append(tbl.dot, relPkg)
			default:
				tbl.named[imp.Name.Name] = relPkg
			}
		} else {
			tbl.unaliased = append(tbl.unaliased, relPkg)
		}
	}
	return tbl
}

func (tc *typeShapeCollector) hasKnownType(key string) bool {
	if tc.declaredTypes[key] || tc.aliases[key] != "" || tc.ptrTypes[key] != "" {
		return true
	}
	if len(tc.rawEmbedAliases[key]) > 0 {
		return true
	}
	if _, ok := tc.genericTypes[key]; ok {
		return true
	}
	if _, ok := tc.structs[key]; ok {
		return true
	}
	if _, ok := tc.methods[key]; ok {
		return true
	}
	if _, ok := tc.ifaceMethods[key]; ok {
		return true
	}
	if _, ok := tc.ifaceEmbedded[key]; ok {
		return true
	}
	return false
}

func (tc *typeShapeCollector) resolveRawRef(ref rawTypeRef) string {
	return tc.resolveRawRefDepth(ref, 0)
}

func (tc *typeShapeCollector) resolveRawRefDepth(ref rawTypeRef, depth int) string {
	if ref.name == "" || depth > 16 {
		return ""
	}
	var resolved string
	if ref.impName == "" {
		localKey := ref.pkg + "\t" + ref.name
		if tc.hasKnownType(localKey) || len(ref.imports.dot) == 0 || !ast.IsExported(ref.name) {
			resolved = localKey
		} else {
			resolved = localKey
			for _, dotPkg := range ref.imports.dot {
				cand := dotPkg + "\t" + ref.name
				if tc.hasKnownType(cand) {
					resolved = cand
					break
				}
			}
		}
	} else if targetPkg, ok := ref.imports.named[ref.impName]; ok {
		resolved = targetPkg + "\t" + ref.name
	} else {
		for _, candPkg := range ref.imports.unaliased {
			names := tc.pkgNames[candPkg]
			if len(names) > 0 {
				if names[ref.impName] {
					resolved = candPkg + "\t" + ref.name
					break
				}
				continue
			}
			if path.Base(candPkg) == ref.impName {
				resolved = candPkg + "\t" + ref.name
				break
			}
		}
	}
	if resolved != "" && len(ref.typeArgs) > 0 {
		if def, ok := tc.genericTypes[resolved]; ok && def.paramIndex >= 0 && def.paramIndex < len(ref.typeArgs) {
			if argTarget := tc.resolveRawRefDepth(ref.typeArgs[def.paramIndex], depth+1); argTarget != "" {
				return argTarget
			}
		}
	}
	return resolved
}

// recordTypeExprCouplings recursively walks a parameter or constraint type
// expression, recording every direct *T, local named type (for pointer-alias/
// defined-type resolution), generic instantiation (e.g. Ref[Engine]), and
// composite wrapper ([]*T, [1]*T, map[K]*T, chan *T, func(*T), struct{ *T }).
func (tc *typeShapeCollector) recordTypeExprCouplings(pkg, funcID, rawRecv string, expr ast.Expr, tparams map[string]bool) {
	var walk func(e ast.Expr, isPtr bool)
	walk = func(e ast.Expr, isPtr bool) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *ast.ParenExpr:
			walk(x.X, isPtr)
		case *ast.Ellipsis:
			walk(x.Elt, isPtr)
		case *ast.StarExpr:
			walk(x.X, true)
		case *ast.UnaryExpr:
			// Generic constraint approximation `~*Engine`.
			walk(x.X, isPtr)
		case *ast.BinaryExpr:
			// Generic constraint union `*A | *B`.
			walk(x.X, isPtr)
			walk(x.Y, isPtr)
		case *ast.Ident:
			if tparams[x.Name] {
				return
			}
			tc.couplings = append(tc.couplings, paramCoupling{
				pkg:     pkg,
				funcID:  funcID,
				rawRecv: rawRecv,
				target:  x.Name,
				isPtr:   isPtr,
			})
		case *ast.IndexExpr:
			tc.recordGenericInstCoupling(pkg, funcID, rawRecv, x.X, []ast.Expr{x.Index}, isPtr, tparams)
			walk(x.Index, false)
		case *ast.IndexListExpr:
			tc.recordGenericInstCoupling(pkg, funcID, rawRecv, x.X, x.Indices, isPtr, tparams)
			for _, idx := range x.Indices {
				walk(idx, false)
			}
		case *ast.ArrayType:
			walk(x.Elt, false)
		case *ast.MapType:
			walk(x.Key, false)
			walk(x.Value, false)
		case *ast.ChanType:
			walk(x.Value, false)
		case *ast.StructType:
			if x.Fields != nil {
				for _, fld := range x.Fields.List {
					walk(fld.Type, false)
				}
			}
		case *ast.FuncType:
			if x.Params != nil {
				for _, fld := range x.Params.List {
					walk(fld.Type, false)
				}
			}
		case *ast.InterfaceType:
			if x.Methods != nil {
				for _, fld := range x.Methods.List {
					if len(fld.Names) == 0 {
						// Embedded type constraint element (e.g. `interface{ *Engine }`).
						walk(fld.Type, false)
					}
				}
			}
		}
	}
	walk(expr, false)
}

func (tc *typeShapeCollector) recordGenericInstCoupling(pkg, funcID, rawRecv string, baseExpr ast.Expr, indices []ast.Expr, isPtr bool, tparams map[string]bool) {
	baseName, basePtr, _ := peelTypeExpr(baseExpr)
	if baseName == "" || tparams[baseName] {
		return
	}
	args := make([]string, len(indices))
	argPtrs := make([]bool, len(indices))
	for i, idx := range indices {
		aName, aPtr, _ := peelTypeExpr(idx)
		if aName != "" && !tparams[aName] {
			args[i] = aName
			argPtrs[i] = aPtr
		}
	}
	tc.couplings = append(tc.couplings, paramCoupling{
		pkg:        pkg,
		funcID:     funcID,
		rawRecv:    rawRecv,
		target:     baseName,
		isPtr:      isPtr || basePtr,
		typeArgs:   args,
		typeArgPtr: argPtrs,
	})
}

func (tc *typeShapeCollector) recordFuncTypeCoupling(pkg, funcID, rawRecv string, ft *ast.FuncType, tparams map[string]bool) {
	if ft == nil {
		return
	}
	if ft.TypeParams != nil {
		for _, fld := range ft.TypeParams.List {
			tc.recordTypeExprCouplings(pkg, funcID, rawRecv, fld.Type, tparams)
		}
	}
	if ft.Params != nil {
		for _, fld := range ft.Params.List {
			tc.recordTypeExprCouplings(pkg, funcID, rawRecv, fld.Type, tparams)
		}
	}
}

func functionName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	if recv := receiverTypeName(fd.Recv.List[0].Type); recv != "" {
		return recv + "." + fd.Name.Name
	}
	return fd.Name.Name
}

// addFile records struct field counts, embedded types (same-package and
// cross-package), type aliases, pointer type definitions/aliases (including
// generic pointer aliases and defined-type chains), distinct receiver method
// names, internal interface methods, and same-package functions, func vars,
// and cross-type methods taking *T in any parameter or constraint position for
// one file, keyed by "pkg<TAB>type". Across GOOS files, flattened field counts
// keep the maximum declaration, and embedded types, method names, and *T
// coupled functions are retained from every file.
func (tc *typeShapeCollector) addFile(pkg string, f *ast.File) {
	if f.Name != nil && f.Name.Name != "" && !strings.HasSuffix(f.Name.Name, "_test") && !isBuildIgnored(f) {
		if tc.pkgNames[pkg] == nil {
			tc.pkgNames[pkg] = map[string]bool{}
		}
		tc.pkgNames[pkg][f.Name.Name] = true
	}
	imports := tc.fileImports(f)
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					key := pkg + "\t" + ts.Name.Name
					if !ts.Assign.IsValid() {
						tc.declaredTypes[key] = true
					}
					if st, ok := ast.Unparen(ts.Type).(*ast.StructType); ok {
						decl := tc.structs[key]
						decl.literal = true
						decl.decls = append(decl.decls, extractStructLiteral(pkg, imports, st))
						tc.structs[key] = decl
						continue
					}
					if it, ok := ast.Unparen(ts.Type).(*ast.InterfaceType); ok {
						if it.Methods != nil {
							for _, fld := range it.Methods.List {
								if len(fld.Names) > 0 {
									if tc.ifaceMethods[key] == nil {
										tc.ifaceMethods[key] = map[string]bool{}
									}
									for _, id := range fld.Names {
										if id.Name != "" && id.Name != "_" {
											tc.ifaceMethods[key][id.Name] = true
										}
									}
								} else if ref, ok := makeRawTypeRef(pkg, imports, fld.Type); ok {
									tc.ifaceEmbedded[key] = append(tc.ifaceEmbedded[key], ref)
								}
							}
						}
						continue
					}
					tpIdx := typeParamIndex(ts.TypeParams)
					impName, target, isPtr, typeArgs := peelRefExpr(ts.Type)
					if target == "" {
						continue
					}
					if impName != "" {
						if ref, ok := makeRawTypeRef(pkg, imports, ts.Type); ok {
							if ts.Assign.IsValid() {
								tc.rawEmbedAliases[key] = append(tc.rawEmbedAliases[key], ref)
							} else if !isPtr {
								decl := tc.structs[key]
								decl.rawBases = append(decl.rawBases, ref)
								tc.structs[key] = decl
							}
						}
						continue
					}
					if len(tpIdx) > 0 {
						if pIdx, isParam := tpIdx[target]; isParam {
							tc.genericTypes[key] = genericTypeDef{
								isPtr:      isPtr,
								paramIndex: pIdx,
							}
							continue
						}
						if target != ts.Name.Name && len(typeArgs) > 0 {
							argMap := make([]int, len(typeArgs))
							concArgs := make([]string, len(typeArgs))
							concPtrs := make([]bool, len(typeArgs))
							for i, ta := range typeArgs {
								aName, aPtr, _ := peelTypeExpr(ta)
								if idx, ok := tpIdx[aName]; ok && !aPtr {
									argMap[i] = idx
								} else {
									argMap[i] = -1
									concArgs[i] = aName
									concPtrs[i] = aPtr
								}
							}
							tc.genericTypes[key] = genericTypeDef{
								isPtr:       isPtr,
								paramIndex:  -1,
								targetKey:   pkg + "\t" + target,
								argMapping:  argMap,
								concreteArg: concArgs,
								concretePtr: concPtrs,
							}
						}
					}
					if target == ts.Name.Name {
						continue
					}
					base := pkg + "\t" + target
					if len(tpIdx) == 0 && len(typeArgs) > 0 {
						args := make([]string, len(typeArgs))
						argPtrs := make([]bool, len(typeArgs))
						for i, ta := range typeArgs {
							aName, aPtr, _ := peelTypeExpr(ta)
							args[i] = aName
							argPtrs[i] = aPtr
						}
						tc.typeSpecInsts[key] = genericInst{
							targetKey: base,
							isPtr:     isPtr,
							args:      args,
							argPtrs:   argPtrs,
						}
					}
					if isPtr {
						tc.ptrTypes[key] = base
						if ts.Assign.IsValid() {
							if ref, ok := makeRawTypeRef(pkg, imports, ts.Type); ok {
								tc.rawEmbedAliases[key] = append(tc.rawEmbedAliases[key], ref)
							}
						}
					} else if ts.Assign.IsValid() {
						tc.aliases[key] = base
						if len(imports.dot) > 0 && ast.IsExported(target) {
							if ref, ok := makeRawTypeRef(pkg, imports, ts.Type); ok {
								tc.rawEmbedAliases[key] = append(tc.rawEmbedAliases[key], ref)
							}
						} else if len(typeArgs) > 0 {
							if ref, ok := makeRawTypeRef(pkg, imports, ts.Type); ok {
								tc.rawEmbedAliases[key] = append(tc.rawEmbedAliases[key], ref)
							}
						}
					} else {
						decl := tc.structs[key]
						if ref, ok := makeRawTypeRef(pkg, imports, ts.Type); ok {
							decl.rawBases = append(decl.rawBases, ref)
						}
						tc.structs[key] = decl
						tc.definedBases[key] = base
					}
				}
			case token.VAR:
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					if vs.Type != nil {
						if ft, ok := ast.Unparen(vs.Type).(*ast.FuncType); ok {
							for _, name := range vs.Names {
								if name.Name == "_" {
									continue
								}
								tc.recordFuncTypeCoupling(pkg, "var:"+name.Name, "", ft, nil)
							}
						}
					}
					for i, val := range vs.Values {
						varName := ""
						if i < len(vs.Names) {
							varName = vs.Names[i].Name
						} else if len(vs.Names) > 0 {
							varName = vs.Names[0].Name
						}
						if varName == "" || varName == "_" {
							continue
						}
						litIdx := 0
						ast.Inspect(val, func(n ast.Node) bool {
							fl, ok := n.(*ast.FuncLit)
							if !ok {
								return true
							}
							funcID := "var:" + varName
							if litIdx > 0 {
								funcID = fmt.Sprintf("var:%s#%d", varName, litIdx)
							}
							litIdx++
							tc.recordFuncTypeCoupling(pkg, funcID, "", fl.Type, nil)
							return true
						})
					}
				}
			}
		case *ast.FuncDecl:
			tparams := typeParamNames(d.Type.TypeParams)
			if d.Recv != nil && len(d.Recv.List) > 0 {
				recv := receiverTypeName(d.Recv.List[0].Type)
				if recv != "" {
					key := pkg + "\t" + recv
					if tc.methods[key] == nil {
						tc.methods[key] = map[string]bool{}
					}
					tc.methods[key][d.Name.Name] = true
				}
				if recvTParams := receiverTypeParamNames(d.Recv.List[0].Type); len(recvTParams) > 0 {
					if tparams == nil {
						tparams = recvTParams
					} else {
						maps.Copy(tparams, recvTParams)
					}
				}
				// A method on a different same-package type taking *T still
				// couples to T (prevents hiding *Engine helpers on struct{} ops).
				// Self-couplings (including through aliases) are filtered after
				// alias resolution in collect().
				if d.Name.Name != "_" {
					tc.recordFuncTypeCoupling(pkg, "recv:"+recv+"."+d.Name.Name, recv, d.Type, tparams)
				}
				continue
			}
			if d.Name.Name == "init" || d.Name.Name == "_" {
				continue
			}
			tc.recordFuncTypeCoupling(pkg, "func:"+d.Name.Name, "", d.Type, tparams)
		}
	}
}

func extractStructLiteral(pkg string, imports fileImportTable, st *ast.StructType) structLiteral {
	var lit structLiteral
	if st == nil || st.Fields == nil {
		return lit
	}
	collectNestedStructs := func(expr ast.Expr) (int, []rawTypeRef) {
		var nestedOwn int
		var nestedEmbedded []rawTypeRef
		ast.Inspect(expr, func(n ast.Node) bool {
			if nested, ok := n.(*ast.StructType); ok {
				sub := extractStructLiteral(pkg, imports, nested)
				nestedOwn += sub.ownFields
				nestedEmbedded = append(nestedEmbedded, sub.embedded...)
				nestedEmbedded = append(nestedEmbedded, sub.fieldOnlyEmbedded...)
				return false
			}
			return true
		})
		return nestedOwn, nestedEmbedded
	}
	for _, fld := range st.Fields.List {
		if len(fld.Names) == 0 {
			if ref, ok := makeRawTypeRef(pkg, imports, fld.Type); ok {
				lit.embedded = append(lit.embedded, ref)
				// Also inspect inline structs inside generic type arguments of an
				// anonymous embedded type, e.g. `struct{ Gen[struct{ a, b int }] }`.
				_, _, _, typeArgs := peelRefExpr(fld.Type)
				for _, ta := range typeArgs {
					nestedOwn, nestedEmbedded := collectNestedStructs(ta)
					lit.ownFields += nestedOwn
					lit.fieldOnlyEmbedded = append(lit.fieldOnlyEmbedded, nestedEmbedded...)
				}
				continue
			}
			lit.ownFields++
			continue
		}
		mult := len(fld.Names)
		nestedOwn, nestedEmbedded := collectNestedStructs(fld.Type)
		lit.ownFields += mult * (1 + nestedOwn)
		for range mult {
			lit.fieldOnlyEmbedded = append(lit.fieldOnlyEmbedded, nestedEmbedded...)
		}
	}
	return lit
}

func resolveTypeAlias(key string, aliases map[string]string) string {
	if aliases[key] == "" {
		return key
	}
	seen := map[string]bool{}
	for next := aliases[key]; next != "" && !seen[next]; next = aliases[key] {
		seen[key] = true
		key = next
	}
	return key
}

// expandAliases returns every terminal target reachable from key through
// same-package aliases and multi-target (cross-package / pointer / GOOS-split)
// embed aliases, safely breaking alias cycles.
func expandAliases(key string, localAliases map[string]string, embedAliases map[string][]string) []string {
	var out []string
	seen := map[string]bool{}
	var walk func(string)
	walk = func(cur string) {
		if cur == "" || seen[cur] {
			return
		}
		seen[cur] = true
		hasNext := false
		if targets := embedAliases[cur]; len(targets) > 0 {
			hasNext = true
			for _, next := range targets {
				walk(next)
			}
		}
		if next := localAliases[cur]; next != "" {
			if len(embedAliases[cur]) == 0 {
				hasNext = true
				walk(next)
			}
		}
		if !hasNext {
			out = append(out, cur)
		}
	}
	walk(key)
	if len(out) == 0 && key != "" {
		return []string{key}
	}
	return out
}

// A definition such as type New Existing keeps the underlying struct's fields
// (including its embeddings). The new type has its own receiver methods.
func (tc *typeShapeCollector) resolveStructDeclarations(embedAliases map[string][]string) map[string]resolvedStructDeclaration {
	resolved := map[string]resolvedStructDeclaration{}
	active := map[string]bool{}
	var resolve func(string) (resolvedStructDeclaration, bool)
	resolve = func(key string) (resolvedStructDeclaration, bool) {
		if decl, ok := resolved[key]; ok {
			return decl, true
		}
		raw, ok := tc.structs[key]
		if !ok || active[key] {
			return resolvedStructDeclaration{}, false
		}
		active[key] = true
		isStruct := raw.literal
		var out resolvedStructDeclaration
		for _, lit := range raw.decls {
			rl := resolvedStructLiteral{ownFields: lit.ownFields}
			for _, emb := range lit.embedded {
				target := tc.resolveRawRef(emb)
				rl.embedded = append(rl.embedded, target)
				if target != "" {
					out.embedded = append(out.embedded, target)
				}
			}
			for _, emb := range lit.fieldOnlyEmbedded {
				rl.fieldOnlyEmbedded = append(rl.fieldOnlyEmbedded, tc.resolveRawRef(emb))
			}
			out.decls = append(out.decls, rl)
		}
		for _, baseRef := range raw.rawBases {
			baseKey := tc.resolveRawRef(baseRef)
			if baseKey == "" {
				continue
			}
			for _, target := range expandAliases(baseKey, tc.aliases, embedAliases) {
				if underlying, ok := resolve(target); ok {
					isStruct = true
					out.decls = append(out.decls, underlying.decls...)
					out.embedded = append(out.embedded, underlying.embedded...)
				}
			}
		}
		delete(active, key)
		if isStruct {
			resolved[key] = out
		}
		return out, isStruct
	}
	for key := range tc.structs {
		resolve(key)
	}
	return resolved
}

// countFlattenedStructFields returns the effective field count of a struct
// after flattening anonymous embedded structs (both same-package and
// cross-package internal structs, including through type aliases). Across GOOS
// declarations it takes the conservative per-type maximum (upper bound across
// build targets); an empty embedded struct still occupies 1 field slot on its
// container. Cyclic pointer embeddings break at the back-edge with 1 slot and
// never poison the shared memo table, keeping measurements deterministic across
// map iteration order.
func countFlattenedStructFields(
	key string,
	structs map[string]resolvedStructDeclaration,
	localAliases map[string]string,
	embedAliases map[string][]string,
	memo map[string]int,
	visiting map[string]bool,
) (int, bool) {
	if n, ok := memo[key]; ok {
		return n, false
	}
	if visiting[key] {
		return 1, true
	}
	decl, ok := structs[key]
	if !ok {
		return 1, false
	}
	visiting[key] = true
	best := 0
	hitCycle := false
	contrib := func(rawTarget string) int {
		if rawTarget == "" {
			return 1
		}
		bestTarget := 1
		for _, target := range expandAliases(rawTarget, localAliases, embedAliases) {
			if _, isStruct := structs[target]; !isStruct {
				continue
			}
			n, cyc := countFlattenedStructFields(target, structs, localAliases, embedAliases, memo, visiting)
			if cyc {
				hitCycle = true
			}
			if n > bestTarget {
				bestTarget = n
			}
		}
		return bestTarget
	}
	for _, lit := range decl.decls {
		total := lit.ownFields
		for _, emb := range lit.embedded {
			total += contrib(emb)
		}
		for _, emb := range lit.fieldOnlyEmbedded {
			total += contrib(emb)
		}
		if total > best {
			best = total
		}
	}
	delete(visiting, key)
	if !hitCycle {
		memo[key] = best
	}
	return best, hitCycle
}

// Each embedded struct or interface contributes its promoted method names:
// same-package embeddings promote all methods; cross-package embeddings
// promote exported methods (matching Go visibility). A union across Go targets
// also keeps names that may be shadowed or ambiguous on some targets.
func countStructMethods(
	rootKey string,
	structs map[string]resolvedStructDeclaration,
	methods map[string]map[string]bool,
	ifaceMethods map[string]map[string]bool,
	ifaceEmbedded map[string][]string,
	localAliases map[string]string,
	embedAliases map[string][]string,
) int {
	if len(structs[rootKey].embedded) == 0 {
		return len(methods[rootKey])
	}
	rootPkg, _, _ := strings.Cut(rootKey, "\t")
	names := map[string]bool{}
	seen := map[string]bool{}
	addMethods := func(ownerKey string, ms map[string]bool) {
		ownerPkg, _, _ := strings.Cut(ownerKey, "\t")
		samePkg := ownerPkg == rootPkg
		for m := range ms {
			if samePkg || ast.IsExported(m) {
				names[m] = true
			}
		}
	}
	var visit func(string)
	visit = func(cur string) {
		if cur == "" || seen[cur] {
			return
		}
		seen[cur] = true
		addMethods(cur, methods[cur])
		addMethods(cur, ifaceMethods[cur])
		for _, rawTarget := range structs[cur].embedded {
			for _, target := range expandAliases(rawTarget, localAliases, embedAliases) {
				if target == "" {
					continue
				}
				_, hasStruct := structs[target]
				_, hasMethods := methods[target]
				_, hasIface := ifaceMethods[target]
				_, hasIfaceEmb := ifaceEmbedded[target]
				if hasStruct || hasMethods || hasIface || hasIfaceEmb {
					visit(target)
				}
			}
		}
		for _, rawTarget := range ifaceEmbedded[cur] {
			for _, target := range expandAliases(rawTarget, localAliases, embedAliases) {
				if target != "" {
					visit(target)
				}
			}
		}
	}
	visit(rootKey)
	return len(names)
}

// resolveGenericPointer resolves a generic instantiation such as Ref[Engine]
// through generic pointer aliases/definitions (e.g. `type Ref[T any] = *T` or
// `type Ref[T any] *T`, including chained generic wrappers).
func (tc *typeShapeCollector) resolveGenericPointer(key string, args []string, argPtrs []bool) (string, bool) {
	seen := map[string]bool{}
	cur := key
	curArgs := args
	curArgPtrs := argPtrs
	isPtr := false
	for !seen[cur] {
		seen[cur] = true
		def, ok := tc.genericTypes[cur]
		if !ok {
			return "", false
		}
		if def.isPtr {
			isPtr = true
		}
		if def.paramIndex >= 0 {
			if def.paramIndex >= len(curArgs) || curArgs[def.paramIndex] == "" {
				return "", false
			}
			pkg, _, _ := strings.Cut(cur, "\t")
			argKey := pkg + "\t" + curArgs[def.paramIndex]
			if isPtr || (def.paramIndex < len(curArgPtrs) && curArgPtrs[def.paramIndex]) {
				canonical, _ := tc.resolvePointerTarget(argKey)
				return canonical, true
			}
			return tc.resolvePointerTarget(argKey)
		}
		if def.targetKey == "" {
			return "", false
		}
		nextArgs := make([]string, len(def.argMapping))
		nextPtrs := make([]bool, len(def.argMapping))
		for i, mapped := range def.argMapping {
			if mapped >= 0 && mapped < len(curArgs) {
				nextArgs[i] = curArgs[mapped]
				if mapped < len(curArgPtrs) {
					nextPtrs[i] = curArgPtrs[mapped]
				}
			} else if i < len(def.concreteArg) {
				nextArgs[i] = def.concreteArg[i]
				if i < len(def.concretePtr) {
					nextPtrs[i] = def.concretePtr[i]
				}
			}
		}
		cur = def.targetKey
		curArgs = nextArgs
		curArgPtrs = nextPtrs
	}
	return "", false
}

// resolvePointerTarget resolves key through alias, pointer-type, defined-type,
// and instantiated generic pointer chains (e.g. `type P1 *Engine; type P2 P1`,
// `type Ref[T any] = *T; type R = Ref[Engine]`). Returns (canonical, true) when
// the chain passes through at least one pointer definition/alias; otherwise
// returns (resolveTypeAlias(key, aliases), false) so non-pointer defined types
// like `type Derived Engine` stay distinct on `*Derived`.
func (tc *typeShapeCollector) resolvePointerTarget(key string) (string, bool) {
	seen := map[string]bool{}
	cur := key
	lastPtrTarget := ""
	for !seen[cur] {
		seen[cur] = true
		if inst, ok := tc.typeSpecInsts[cur]; ok {
			if resolved, isPtr := tc.resolveGenericPointer(inst.targetKey, inst.args, inst.argPtrs); isPtr {
				return resolved, true
			}
		}
		if next := tc.aliases[cur]; next != "" {
			cur = next
			continue
		}
		if next := tc.ptrTypes[cur]; next != "" {
			cur = next
			lastPtrTarget = cur
			continue
		}
		if next := tc.definedBases[cur]; next != "" {
			cur = next
			continue
		}
		break
	}
	if lastPtrTarget != "" {
		return resolveTypeAlias(lastPtrTarget, tc.aliases), true
	}
	return resolveTypeAlias(key, tc.aliases), false
}

func (tc *typeShapeCollector) collect() map[string]structSize {
	mergedMethods := map[string]map[string]bool{}
	for key, ms := range tc.methods {
		canonical := resolveTypeAlias(key, tc.aliases)
		if mergedMethods[canonical] == nil {
			mergedMethods[canonical] = map[string]bool{}
		}
		maps.Copy(mergedMethods[canonical], ms)
	}
	mergedFree := map[string]map[string]bool{}
	addFree := func(canonical, rawRecv, pkg, funcID string) {
		if rawRecv != "" {
			canonicalRecv := resolveTypeAlias(pkg+"\t"+rawRecv, tc.aliases)
			if canonical == canonicalRecv {
				return
			}
		}
		if mergedFree[canonical] == nil {
			mergedFree[canonical] = map[string]bool{}
		}
		mergedFree[canonical][funcID] = true
	}
	for _, c := range tc.couplings {
		key := c.pkg + "\t" + c.target
		if len(c.typeArgs) > 0 {
			if canonical, isPtr := tc.resolveGenericPointer(key, c.typeArgs, c.typeArgPtr); isPtr {
				addFree(canonical, c.rawRecv, c.pkg, c.funcID)
				continue
			}
		}
		canonical, isPtr := tc.resolvePointerTarget(key)
		if c.isPtr || isPtr {
			addFree(canonical, c.rawRecv, c.pkg, c.funcID)
		}
	}
	embedAliases := map[string][]string{}
	for key, refs := range tc.rawEmbedAliases {
		for _, ref := range refs {
			if target := tc.resolveRawRef(ref); target != "" {
				embedAliases[key] = append(embedAliases[key], target)
			}
		}
	}
	resolvedIfaceEmbedded := map[string][]string{}
	for key, refs := range tc.ifaceEmbedded {
		for _, ref := range refs {
			if target := tc.resolveRawRef(ref); target != "" {
				resolvedIfaceEmbedded[key] = append(resolvedIfaceEmbedded[key], target)
			}
		}
	}
	// Defined types whose underlying type is an interface (e.g. `type NewAPI dep.Port`
	// or `type LocalAPI LocalPort`) carry the underlying interface's method set when
	// embedded in a struct, without turning the defined interface into a struct.
	isIface := map[string]bool{}
	for k := range tc.ifaceMethods {
		isIface[k] = true
	}
	for k := range resolvedIfaceEmbedded {
		isIface[k] = true
	}
	for changed := true; changed; {
		changed = false
		for key, raw := range tc.structs {
			if raw.literal || isIface[key] {
				continue
			}
			for _, baseRef := range raw.rawBases {
				baseKey := tc.resolveRawRef(baseRef)
				if baseKey == "" {
					continue
				}
				for _, target := range expandAliases(baseKey, tc.aliases, embedAliases) {
					if isIface[target] {
						resolvedIfaceEmbedded[key] = append(resolvedIfaceEmbedded[key], target)
						isIface[key] = true
						changed = true
					}
				}
			}
		}
	}
	structs := tc.resolveStructDeclarations(embedAliases)
	fieldMemo := map[string]int{}
	out := map[string]structSize{}
	for k := range structs {
		fields, _ := countFlattenedStructFields(k, structs, tc.aliases, embedAliases, fieldMemo, map[string]bool{})
		methods := countStructMethods(k, structs, mergedMethods, tc.ifaceMethods, resolvedIfaceEmbedded, tc.aliases, embedAliases) + len(mergedFree[k])
		out[k] = structSize{fields: fields, methods: methods}
	}
	for k, ms := range mergedMethods {
		if _, seen := out[k]; !seen {
			out[k] = structSize{methods: len(ms) + len(mergedFree[k])}
		}
	}
	for k := range tc.declaredTypes {
		if _, seen := out[k]; !seen && len(mergedFree[k]) > 0 {
			out[k] = structSize{methods: len(mergedFree[k])}
		}
	}
	return out
}

// measureFile returns every function in one parsed file keyed by
// "path<TAB>name"; repeated names (init) get "#2", "#3".
func measureFile(rel string, f *ast.File, into map[string]functionSize) {
	seen := map[string]int{}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		name := functionName(fd)
		seen[name]++
		if seen[name] > 1 {
			name += "#" + strconv.Itoa(seen[name])
		}
		into[rel+"\t"+name] = measureFunction(fd.Body)
	}
}

type codeShape struct {
	edges      map[string]bool // "from to", forbidden-layer edges only
	functions  map[string]functionSize
	lines      map[string]int        // production file -> its line count
	structs    map[string]structSize // "pkg<TAB>type" -> fields and distinct methods
	pkgFiles   map[string]int        // pkg -> production Go file count
	forwarding map[string]int        // "pkg<TAB>type" -> pure forwarding-shell methods
	reexports  map[string]int        // pkg -> type-alias & imported-symbol re-exports
	files      int
}

func scanCodeShape(t *testing.T, root string) codeShape {
	t.Helper()
	module := modulePath(t, root)
	shape := codeShape{
		edges:      map[string]bool{},
		functions:  map[string]functionSize{},
		lines:      map[string]int{},
		structs:    map[string]structSize{},
		pkgFiles:   map[string]int{},
		forwarding: map[string]int{},
		reexports:  map[string]int{},
	}
	typeCollector := newTypeShapeCollector(module)
	antiFake := newAntiFakeCollector(module)
	fset := token.NewFileSet()
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if d.IsDir() {
				if name == "testdata" || name == "vendor" || name == "node_modules" || (strings.HasPrefix(name, ".") && path != root) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			if ast.IsGenerated(f) {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			shape.files++
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			shape.lines[rel] = strings.Count(string(src), "\n")
			pkg := filepath.ToSlash(filepath.Dir(rel))
			shape.pkgFiles[pkg]++
			from := layerOf(pkg)
			for _, imp := range f.Imports {
				target, err := strconv.Unquote(imp.Path.Value)
				if err != nil || !strings.HasPrefix(target, module+"/") {
					continue
				}
				target = strings.TrimPrefix(target, module+"/")
				if forbidden(from, layerOf(target)) {
					shape.edges[pkg+" "+target] = true
				}
			}
			measureFile(rel, f, shape.functions)
			typeCollector.addFile(pkg, f)
			antiFake.addFile(pkg, f)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	shape.structs = typeCollector.collect()
	shape.forwarding, shape.reexports = antiFake.finalize(typeCollector.aliases)
	return shape
}

func modulePath(t *testing.T, root string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(rest)
		}
	}
	t.Fatal("go.mod names no module")
	return ""
}

// baselineLines reads a baseline file: blank lines and # comments are skipped,
// and the leading comment block is returned so a rewrite keeps it.
func baselineLines(t *testing.T, path string) (header []string, lines []string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	inHeader := true
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") {
			if inHeader {
				header = append(header, line)
			}
			continue
		}
		inHeader = false
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return header, lines
}

func writeBaseline(t *testing.T, path string, header, lines []string) {
	t.Helper()
	sort.Strings(lines)
	var out string
	if len(header) > 0 {
		out = strings.Join(header, "\n") + "\n"
	}
	if len(lines) > 0 {
		out += strings.Join(lines, "\n") + "\n"
	}
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
}

// layerProblems compares the forbidden edges found with the baseline.
// tightened is the baseline with every gone edge removed. unfixed holds
// violations that remain in tighten mode.
func layerProblems(found map[string]bool, baseline []string) (problems, unfixed, tightened []string) {
	listed := map[string]bool{}
	for _, e := range baseline {
		parts := strings.Fields(e)
		if len(parts) != 2 {
			msg := "a layer baseline line is not from<SPACE>to: " + e
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		if listed[e] {
			msg := "listed twice in the layer baseline: " + e
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		listed[e] = true
		if layerOf(parts[0]) == "domain" {
			msg := "domain may never be on the layer baseline: " + e
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
		}
		if found[e] {
			tightened = append(tightened, e)
		} else {
			problems = append(problems, "the layer baseline names an import that is gone, take its line out: "+e)
		}
	}
	var fresh []string
	for e := range found {
		if !listed[e] {
			parts := strings.Fields(e)
			fresh = append(fresh, fmt.Sprintf("%s imports %s: a %s package may not import %s. Reach it through a port in internal/app/ports, or move the code to the layer that owns it",
				parts[0], parts[1], layerOf(parts[0]), layerOf(parts[1])))
		}
	}
	sort.Strings(fresh)
	return append(problems, fresh...), append(unfixed, fresh...), tightened
}

// functionProblems compares measured functions with the baseline.
// tightened is the baseline with gone or fitting entries removed and every
// number lowered to its current value. unfixed holds growth, fresh violations,
// and malformed lines that tighten must still fail on.
func functionProblems(found map[string]functionSize, baseline []string) (problems, unfixed, tightened []string) {
	listed := map[string]bool{}
	for _, line := range baseline {
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			msg := "a function baseline line is not path<TAB>name<TAB>statements<TAB>branches: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		st, err1 := strconv.Atoi(f[2])
		br, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil {
			msg := "a function baseline line has a non-number: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		key := f[0] + "\t" + f[1]
		where := f[0] + " " + f[1]
		if listed[key] {
			msg := "listed twice in the function baseline: " + where
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		listed[key] = true
		now, ok := found[key]
		switch {
		case !ok:
			problems = append(problems, "the function baseline names a function that is gone, take its line out: "+where)
			continue
		case !now.over():
			problems = append(problems, fmt.Sprintf("%s now fits the limits (%d statements, %d branches), take its line out", where, now.statements, now.branches))
			continue
		}
		if now.statements > st || now.branches > br {
			msg := fmt.Sprintf("%s grew to %d statements and %d branches; its baseline is %d and %d. Split out the new case instead of adding it here",
				where, now.statements, now.branches, st, br)
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
		} else if now.statements < st || now.branches < br {
			problems = append(problems, fmt.Sprintf("%s shrank to %d statements and %d branches; lower its baseline from %d and %d",
				where, now.statements, now.branches, st, br))
		}
		tightened = append(tightened, fmt.Sprintf("%s\t%s\t%d\t%d", f[0], f[1], min(st, now.statements), min(br, now.branches)))
	}
	var fresh []string
	for key, s := range found {
		if s.over() && !listed[key] {
			fresh = append(fresh, fmt.Sprintf("%s has %d statements and %d branches; the limits are %d and %d. Split it into functions that can each be read on their own",
				strings.Replace(key, "\t", " ", 1), s.statements, s.branches, maxFunctionStatements, maxFunctionBranches))
		}
	}
	sort.Strings(fresh)
	return append(problems, fresh...), append(unfixed, fresh...), tightened
}

// fileProblems compares production file lengths with their ceilings.
// tightened is the baseline with gone or fitting files removed and every
// ceiling lowered to the file's current length. unfixed holds growth, fresh
// violations, and malformed lines that tighten must still fail on.
func fileProblems(found map[string]int, baseline []string) (problems, unfixed, tightened []string) {
	listed := map[string]bool{}
	for _, line := range baseline {
		f := strings.Split(line, "\t")
		if len(f) != 2 {
			msg := "a file baseline line is not path<TAB>lines: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		ceiling, err := strconv.Atoi(f[1])
		if err != nil {
			msg := "a file baseline line has a non-number: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		if listed[f[0]] {
			msg := "listed twice in the file baseline: " + f[0]
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		listed[f[0]] = true
		now, ok := found[f[0]]
		switch {
		case !ok:
			problems = append(problems, "the file baseline names a file that is gone, take its line out: "+f[0])
			continue
		case now <= maxFileLines:
			problems = append(problems, fmt.Sprintf("%s now has %d lines, within the limit of %d; take its line out of the file baseline", f[0], now, maxFileLines))
			continue
		case now > ceiling:
			msg := fmt.Sprintf("%s grew to %d lines; its ceiling is %d. Put the new code in a file of its own, named for what it owns, instead of adding it here",
				f[0], now, ceiling)
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
		}
		tightened = append(tightened, fmt.Sprintf("%s\t%d", f[0], min(ceiling, now)))
	}
	var fresh []string
	for path, n := range found {
		if n > maxFileLines && !listed[path] {
			fresh = append(fresh, fmt.Sprintf("%s has %d lines; a file may have at most %d. Split it by what each part owns",
				path, n, maxFileLines))
		}
	}
	sort.Strings(fresh)
	return append(problems, fresh...), append(unfixed, fresh...), tightened
}

func TestFilesDoNotGrowPastTheirSize(t *testing.T) {
	root := repoRoot(t)
	shape := scanCodeShape(t, root)
	if len(shape.lines) < 500 {
		t.Fatalf("the scan counted %d production files; it is not reading the tree", len(shape.lines))
	}
	path := filepath.Join(root, "internal", "config", "testdata", "file-size-baseline.txt")
	header, baseline := baselineLines(t, path)
	problems, unfixed, tightened := fileProblems(shape.lines, baseline)
	if os.Getenv(tightenShapeBaselines) == "1" {
		writeBaseline(t, path, header, tightened)
		t.Logf("rewrote %s with %d files", path, len(tightened))
		problems = unfixed
	}
	for _, p := range problems {
		t.Error(p)
	}
}

func TestAFileGuardRefusesGrowthAndANewLongFileButNotAShrink(t *testing.T) {
	found := map[string]int{"a.go": 1500, "b.go": 1200, "c.go": 1001, "d.go": 900}
	problems, unfixed, tightened := fileProblems(found, []string{"a.go\t1400", "b.go\t1300", "d.go\t1100", "gone.go\t2000"})
	assertProblems(t, problems, []string{"a.go grew to 1500 lines; its ceiling is 1400", "d.go now has 900 lines", "names a file that is gone", "c.go has 1001 lines"})
	assertProblems(t, unfixed, []string{"a.go grew to 1500 lines; its ceiling is 1400", "c.go has 1001 lines"})
	if want := []string{"a.go\t1400", "b.go\t1200"}; strings.Join(tightened, ",") != strings.Join(want, ",") {
		t.Errorf("tightened = %q, want %q", tightened, want)
	}
}

func TestLayersImportOnlyDownward(t *testing.T) {
	root := repoRoot(t)
	shape := scanCodeShape(t, root)
	if shape.files < 500 {
		t.Fatalf("the scan read %d production Go files; it is not reading the tree", shape.files)
	}
	path := filepath.Join(root, "internal", "config", "testdata", "layer-baseline.txt")
	header, baseline := baselineLines(t, path)
	problems, unfixed, tightened := layerProblems(shape.edges, baseline)
	if os.Getenv(tightenShapeBaselines) == "1" {
		writeBaseline(t, path, header, tightened)
		t.Logf("rewrote %s with %d edges", path, len(tightened))
		problems = unfixed
	}
	for _, p := range problems {
		t.Error(p)
	}
}

func TestFunctionsDoNotGrowPastTheirSize(t *testing.T) {
	root := repoRoot(t)
	shape := scanCodeShape(t, root)
	if len(shape.functions) < 5000 {
		t.Fatalf("the scan measured %d functions; it is not reading the tree", len(shape.functions))
	}
	path := filepath.Join(root, "internal", "config", "testdata", "function-size-baseline.txt")
	header, baseline := baselineLines(t, path)
	problems, unfixed, tightened := functionProblems(shape.functions, baseline)
	if os.Getenv(tightenShapeBaselines) == "1" {
		writeBaseline(t, path, header, tightened)
		t.Logf("rewrote %s with %d functions", path, len(tightened))
		problems = unfixed
	}
	for _, p := range problems {
		t.Error(p)
	}
}

// structProblems compares measured struct fields and distinct receiver methods
// against the baseline. Each dimension uses max(baseline, limit) as its ceiling
// so a type listed only for excess methods (such as store.Store) can still add
// fields up to maxStructFields, and a type listed only for excess fields can
// still add methods up to maxTypeMethods. tightened drops entries that vanished
// or now fit both limits and lowers each over-limit dimension to max(limit, now).
// unfixed holds growth, fresh violations, and malformed lines that tighten must
// still fail on.
func structProblems(found map[string]structSize, baseline []string) (problems, unfixed, tightened []string) {
	listed := map[string]bool{}
	for _, line := range baseline {
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			msg := "a struct baseline line is not pkg<TAB>type<TAB>fields<TAB>methods: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		fields, err1 := strconv.Atoi(f[2])
		methods, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil {
			msg := "a struct baseline line has a non-number: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		key := f[0] + "\t" + f[1]
		where := f[0] + "." + f[1]
		if listed[key] {
			msg := "listed twice in the struct baseline: " + where
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		listed[key] = true
		now, ok := found[key]
		switch {
		case !ok:
			problems = append(problems, "the struct baseline names a type that is gone, take its line out: "+where)
			continue
		case !now.over():
			problems = append(problems, fmt.Sprintf("%s now fits the limits (%d fields, %d methods), take its line out", where, now.fields, now.methods))
			continue
		}
		effFields := max(fields, maxStructFields)
		effMethods := max(methods, maxTypeMethods)
		nextFields := max(maxStructFields, min(effFields, now.fields))
		nextMethods := max(maxTypeMethods, min(effMethods, now.methods))
		if now.fields > effFields || now.methods > effMethods {
			msg := fmt.Sprintf("%s grew to %d fields and %d methods; its baseline ceilings are %d and %d. Extract a cohesive collaborator or feature module instead of growing this type",
				where, now.fields, now.methods, effFields, effMethods)
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
		} else if nextFields < effFields || nextMethods < effMethods {
			problems = append(problems, fmt.Sprintf("%s shrank to %d fields and %d methods; lower its baseline ceilings from %d and %d to %d and %d",
				where, now.fields, now.methods, effFields, effMethods, nextFields, nextMethods))
		}
		tightened = append(tightened, fmt.Sprintf("%s\t%s\t%d\t%d", f[0], f[1], nextFields, nextMethods))
	}
	var fresh []string
	for key, s := range found {
		if s.over() && !listed[key] {
			fresh = append(fresh, fmt.Sprintf("%s has %d fields and %d methods; the limits are %d and %d. Split responsibilities instead of creating a new god struct",
				strings.Replace(key, "\t", ".", 1), s.fields, s.methods, maxStructFields, maxTypeMethods))
		}
	}
	sort.Strings(fresh)
	return append(problems, fresh...), append(unfixed, fresh...), tightened
}

// packageFileProblems compares production Go file counts per package against
// the baseline. tightened drops entries that vanished or now fit the limit and
// lowers every count to its current value (never raises). unfixed holds growth,
// fresh violations, and malformed lines that tighten must still fail on.
func packageFileProblems(found map[string]int, baseline []string) (problems, unfixed, tightened []string) {
	listed := map[string]bool{}
	for _, line := range baseline {
		f := strings.Split(line, "\t")
		if len(f) != 2 {
			msg := "a package-file baseline line is not pkg<TAB>files: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		limit, err := strconv.Atoi(f[1])
		if err != nil {
			msg := "a package-file baseline line has a non-number: " + line
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		if listed[f[0]] {
			msg := "listed twice in the package-file baseline: " + f[0]
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
			continue
		}
		listed[f[0]] = true
		now, ok := found[f[0]]
		switch {
		case !ok:
			problems = append(problems, "the package-file baseline names a package that is gone, take its line out: "+f[0])
			continue
		case now <= maxPackageFiles:
			problems = append(problems, fmt.Sprintf("%s now has %d production files, within the limit of %d; take its line out of the package-file baseline", f[0], now, maxPackageFiles))
			continue
		case now > limit:
			msg := fmt.Sprintf("%s grew to %d production files; its baseline is %d. Move the new responsibility into a dedicated subpackage or feature module instead of adding files here",
				f[0], now, limit)
			problems = append(problems, msg)
			unfixed = append(unfixed, msg)
		case now < limit:
			problems = append(problems, fmt.Sprintf("%s shrank to %d production files; lower its baseline from %d", f[0], now, limit))
		}
		tightened = append(tightened, fmt.Sprintf("%s\t%d", f[0], min(limit, now)))
	}
	var fresh []string
	for pkg, n := range found {
		if n > maxPackageFiles && !listed[pkg] {
			fresh = append(fresh, fmt.Sprintf("%s has %d production files; a package may have at most %d. Split it into focused subpackages",
				pkg, n, maxPackageFiles))
		}
	}
	sort.Strings(fresh)
	return append(problems, fresh...), append(unfixed, fresh...), tightened
}

func TestStructsDoNotGrowPastTheirSize(t *testing.T) {
	root := repoRoot(t)
	shape := scanCodeShape(t, root)
	if len(shape.structs) < 500 {
		t.Fatalf("the scan measured %d types; it is not reading the tree", len(shape.structs))
	}
	path := filepath.Join(root, "internal", "config", "testdata", "struct-size-baseline.txt")
	header, baseline := baselineLines(t, path)
	problems, unfixed, tightened := structProblems(shape.structs, baseline)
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

func TestPackagesDoNotGrowPastTheirFileCount(t *testing.T) {
	root := repoRoot(t)
	shape := scanCodeShape(t, root)
	if len(shape.pkgFiles) < 50 {
		t.Fatalf("the scan measured %d packages; it is not reading the tree", len(shape.pkgFiles))
	}
	path := filepath.Join(root, "internal", "config", "testdata", "package-file-count-baseline.txt")
	header, baseline := baselineLines(t, path)
	problems, unfixed, tightened := packageFileProblems(shape.pkgFiles, baseline)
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

// The guards shown to go red on the cases they exist for.

func TestALayerGuardRefusesANewEdgeAndAGoneOne(t *testing.T) {
	if !forbidden("domain", layerOf("internal/adapters/store")) || forbidden("adapters", layerOf("internal/app/ports")) {
		t.Fatal("layer rules are not what the docs say")
	}
	for _, layer := range []string{"domain", "app", "adapters", "transport"} {
		if !forbidden(layer, layerOf("internal/daemon")) {
			t.Fatalf("%s must not be allowed to import internal/daemon", layer)
		}
	}
	if forbidden("daemon", layerOf("internal/transport/http")) || forbidden("cmd", layerOf("internal/daemon")) {
		t.Fatal("composition roots must be allowed to import lower layers and internal/daemon")
	}
	found := map[string]bool{
		"internal/domain/work internal/adapters/store":    true,
		"internal/transport/http internal/adapters/store": true,
	}
	problems, unfixed, tightened := layerProblems(found, []string{
		"internal/transport/http internal/adapters/store",
		"internal/app/orchestrator internal/adapters/store",
	})
	want := []string{
		"the layer baseline names an import that is gone",
		"internal/domain/work imports internal/adapters/store",
	}
	assertProblems(t, problems, want)
	assertProblems(t, unfixed, []string{"internal/domain/work imports internal/adapters/store"})
	if len(tightened) != 1 || tightened[0] != "internal/transport/http internal/adapters/store" {
		t.Errorf("tightened = %v", tightened)
	}
	problems, unfixed, _ = layerProblems(found, []string{"internal/domain/work internal/adapters/store", "internal/transport/http internal/adapters/store"})
	assertProblems(t, problems, []string{"domain may never be on the layer baseline"})
	assertProblems(t, unfixed, []string{"domain may never be on the layer baseline"})
}

func TestAFunctionGuardRefusesGrowthAndANewLongFunction(t *testing.T) {
	src := "package p\nfunc small() { if true { return } }\nfunc long() {\n" +
		strings.Repeat("\tif x := 1; x > 0 { _ = x }\n", maxFunctionBranches+1) + "}\n"
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]functionSize{}
	measureFile("internal/app/p/p.go", f, found)
	if got := found["internal/app/p/p.go\tsmall"]; got != (functionSize{statements: 2, branches: 1}) {
		t.Fatalf("small measured %+v", got)
	}
	long := found["internal/app/p/p.go\tlong"]
	if long.branches != maxFunctionBranches+1 {
		t.Fatalf("long measured %+v", long)
	}

	problems, unfixed, _ := functionProblems(found, nil)
	assertProblems(t, problems, []string{"internal/app/p/p.go long has"})
	assertProblems(t, unfixed, []string{"internal/app/p/p.go long has"})

	grown := fmt.Sprintf("internal/app/p/p.go\tlong\t%d\t%d", long.statements-1, long.branches)
	problems, unfixed, _ = functionProblems(found, []string{grown})
	assertProblems(t, problems, []string{"grew to"})
	assertProblems(t, unfixed, []string{"grew to"})

	roomy := fmt.Sprintf("internal/app/p/p.go\tlong\t%d\t%d", long.statements+5, long.branches)
	problems, unfixed, tightened := functionProblems(found, []string{roomy, "internal/app/p/p.go\tgone\t200\t50", "internal/app/p/p.go\tsmall\t200\t50"})
	assertProblems(t, problems, []string{"shrank to", "names a function that is gone", "now fits the limits"})
	assertProblems(t, unfixed, nil)
	if want := fmt.Sprintf("internal/app/p/p.go\tlong\t%d\t%d", long.statements, long.branches); len(tightened) != 1 || tightened[0] != want {
		t.Errorf("tightened = %q, want %q", tightened, want)
	}
}

func TestTheFunctionGuardDoesNotCountADataTable(t *testing.T) {
	src := "package p\nfunc table() []int {\n\treturn []int{\n" + strings.Repeat("\t\t1,\n", 1000) + "\t}\n}\n"
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]functionSize{}
	measureFile("p.go", f, found)
	if got := found["p.go\ttable"]; got.over() {
		t.Fatalf("a 1000-line literal measured as %+v", got)
	}
}

func TestAStructGuardCountsPromotedMethods(t *testing.T) {
	const pkg = "internal/app/p"
	src := `package p
type Leaf[T any] struct{}
type LeafAlias = Leaf[int]
type Middle struct{ *LeafAlias }
type Derived Middle
type Outer struct{ Derived }
func (*Middle) ParentOnly() {}
func (*Outer) OwnFirst() {}
func (*Outer) OwnSecond() {}
`
	for i := range maxTypeMethods - 1 {
		src += fmt.Sprintf("func (*Leaf[T]) Method%d() {}\n", i)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	tc := newTypeShapeCollector("")
	tc.addFile(pkg, f)
	sizes := tc.collect()
	if got := sizes[pkg+"\tDerived"]; got != (structSize{fields: 1, methods: maxTypeMethods - 1}) {
		t.Fatalf("derived struct measured %+v, want its inherited fields and promoted methods", got)
	}
	_, unfixed, _ := structProblems(sizes, nil)
	assertProblems(t, unfixed, []string{
		fmt.Sprintf("%s.Outer has 1 fields and %d methods", pkg, maxTypeMethods+1),
	})
}

func TestAStructGuardCountsCrossPackageEmbeddingsAndFlattenedFields(t *testing.T) {
	const (
		module   = "example.com/mod"
		subPkg   = "internal/app/sub"
		misPkg   = "internal/app/dir_name"
		ifacePkg = "internal/app/ports"
		outerPkg = "internal/app/outer"
	)
	subSrc := `package sub
type inner struct{ u1, u2 int }
func (*inner) InnerExported() {}
func (*inner) innerHidden() {}

type Service struct {
	inner
	A, B int
}
func (*Service) Run() {}
func (*Service) Stop() {}
func (*Service) localOnly() {}

type Gen[T any] struct {
	g1, g2, g3 int
}
func (*Gen[T]) GenOp() {}
func (*Gen[T]) genHidden() {}
`
	// Package name ("renamed") differs from directory basename ("dir_name").
	misSrc := `package renamed
type Part struct { p1, p2, p3, p4 int }
func (*Part) Step() {}
func (*Part) secret() {}
`
	ifaceSrc := `package ports
type Base interface {
	BaseMethod()
	baseHidden()
}
type Port interface {
	Base
	PortMethod()
}
`
	outerSrc := `package outer
import (
	"example.com/mod/internal/app/dir_name"
	"example.com/mod/internal/app/ports"
	subalias "example.com/mod/internal/app/sub"
)
type svcAlias = subalias.Service
type genAlias[T any] = subalias.Gen[T]

type LocalEmbed struct { l1, l2 int }
func (*LocalEmbed) localPromoted() {}

type Outer struct {
	*svcAlias
	*genAlias[int]
	renamed.Part
	ports.Port
	LocalEmbed
	namedOnly *subalias.Service
	own       int
}
func (*Outer) Own() {}
func (*Outer) Stop() {} // overrides Service.Stop; must not double-count

type Derived subalias.Service
func (*Derived) Extra() {}
`
	fset := token.NewFileSet()
	parse := func(name, src string) *ast.File {
		t.Helper()
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	// Deliberately add outer BEFORE sub/dir_name/ports to prove WalkDir order independence.
	tc := newTypeShapeCollector(module)
	tc.addFile(outerPkg, parse("outer.go", outerSrc))
	tc.addFile(subPkg, parse("sub.go", subSrc))
	tc.addFile(misPkg, parse("mis.go", misSrc))
	tc.addFile(ifacePkg, parse("ports.go", ifaceSrc))
	sizes := tc.collect()

	// sub.Service: inner(2) + A,B(2) = 4 fields; own(Run,Stop,localOnly=3) + inner(InnerExported,innerHidden=2) = 5 methods.
	if got := sizes[subPkg+"\tService"]; got != (structSize{fields: 4, methods: 5}) {
		t.Fatalf("sub.Service measured %+v, want {fields:4 methods:5}", got)
	}
	// Outer fields: svcAlias(4) + genAlias(3) + renamed.Part(4) + ports.Port(1) + LocalEmbed(2) + namedOnly(1) + own(1) = 16.
	// Outer methods: Own, Stop (own=2) + svcAlias exported(Run, InnerExported=2; Stop deduped; localOnly/innerHidden excluded)
	//   + genAlias exported(GenOp=1) + renamed.Part exported(Step=1) + ports.Port exported(BaseMethod, PortMethod=2; baseHidden excluded)
	//   + LocalEmbed same-pkg(localPromoted=1) = 9.
	if got := sizes[outerPkg+"\tOuter"]; got != (structSize{fields: 16, methods: 9}) {
		t.Fatalf("outer.Outer measured %+v, want {fields:16 methods:9}", got)
	}
	// Derived subalias.Service: inherits flattened fields (4) and promoted exported methods from inner (InnerExported),
	// plus its own Extra(), NOT Service's own Run/Stop/localOnly.
	if got := sizes[outerPkg+"\tDerived"]; got != (structSize{fields: 4, methods: 2}) {
		t.Fatalf("outer.Derived measured %+v, want {fields:4 methods:2}", got)
	}
	// Interfaces must not appear as struct entries.
	if _, leaked := sizes[ifacePkg+"\tPort"]; leaked {
		t.Fatalf("interface ports.Port leaked into struct sizes: %+v", sizes[ifacePkg+"\tPort"])
	}
}

func TestAStructGuardEmbeddingEdgeCases(t *testing.T) {
	const (
		module   = "example.com/mod"
		subPkg   = "internal/app/sub"
		ifacePkg = "internal/app/ports"
		outerPkg = "internal/app/outer"
	)
	fset := token.NewFileSet()
	parse := func(name, src string) *ast.File {
		t.Helper()
		f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}

	// 1. Cyclic pointer embeddings must produce deterministic results across map iteration order.
	cycSrc := `package p
type A struct { *B; a1 int }
type B struct { *A; b1, b2 int }
`
	for range 32 {
		tc := newTypeShapeCollector(module)
		tc.addFile(outerPkg, parse("cyc.go", cycSrc))
		sizes := tc.collect()
		// A: a1(1) + B(b1,b2(2) + back-edge A(1)) = 4; B: b1,b2(2) + A(a1(1) + back-edge B(1)) = 4.
		if got := sizes[outerPkg+"\tA"]; got.fields != 4 {
			t.Fatalf("cyclic A fields = %d, want 4", got.fields)
		}
		if got := sizes[outerPkg+"\tB"]; got.fields != 4 {
			t.Fatalf("cyclic B fields = %d, want 4", got.fields)
		}
	}

	// 2. Anonymous generic embedded type with inline struct type argument must still count inline fields.
	var genInline strings.Builder
	genInline.WriteString("package p\ntype Gen[T any] struct{}\ntype Bad struct { Gen[struct {\n")
	for i := range maxStructFields {
		fmt.Fprintf(&genInline, "f%d int\n", i)
	}
	genInline.WriteString("}] }\n")
	gtc := newTypeShapeCollector(module)
	gtc.addFile(outerPkg, parse("gen_inline.go", genInline.String()))
	_, unfixed, _ := structProblems(gtc.collect(), nil)
	assertProblems(t, unfixed, []string{
		fmt.Sprintf("%s.Bad has %d fields and 0 methods", outerPkg, maxStructFields+1),
	})

	// 3. Pointer aliases, generic pointer aliases, dot imports (with exported-only lookup so
	// built-in error never binds to an unexported error struct), defined generic structs,
	// defined interfaces, inline fieldOnlyEmbedded, GOOS-split cross-package aliases, and
	// //go:build ignore package-main files in the same directory.
	subSrc := `package sub
type Big struct { a, b, c int }
func (*Big) Exported() {}
func (*Big) hidden() {}
type error struct { e1, e2, e3, e4 int } // unexported; dot-import must NOT bind built-in error
type Gen[T any] struct { g1, g2, g3 int }
func (*Gen[T]) GenOp() {}
type LinuxGlue struct { l1, l2, l3, l4 int }
type WinGlue struct { w1 int }
`
	ignoreSrc := `//go:build ignore

package main
func main() {}
`
	ifaceSrc := `package ports
type API interface {
	One()
	Two()
	hiddenIface()
}
`
	outerLinux := `package outer
import (
	. "example.com/mod/internal/app/sub"
	"example.com/mod/internal/app/ports"
	"example.com/mod/internal/app/sub"
)
type PtrBig = *sub.Big
type Ref[T any] = *T
type DotAlias = Big
type NewGen[T any] sub.Gen[T]
type NewAPI ports.API
type Glue = sub.LinuxGlue

type ViaPtrAlias struct { PtrBig }
type ViaGenericRef struct { Ref[sub.Big] }
type ViaDot struct {
	DotAlias
	error
}
type ViaNewGen struct { NewGen[int] }
type ViaNewAPI struct { NewAPI }
type ViaInline struct {
	bag struct { sub.Big }
}
type ViaGlue struct { Glue }
`
	outerWin := `package outer
import "example.com/mod/internal/app/sub"
type Glue = sub.WinGlue
`
	tc := newTypeShapeCollector(module)
	tc.addFile(subPkg, parse("sub.go", subSrc))
	tc.addFile(subPkg, parse("tool_ignore.go", ignoreSrc))
	tc.addFile(ifacePkg, parse("ports.go", ifaceSrc))
	tc.addFile(outerPkg, parse("outer_linux.go", outerLinux))
	tc.addFile(outerPkg, parse("outer_windows.go", outerWin))
	sizes := tc.collect()

	if got := sizes[outerPkg+"\tViaPtrAlias"]; got != (structSize{fields: 3, methods: 1}) {
		t.Fatalf("ViaPtrAlias = %+v, want {fields:3 methods:1}", got)
	}
	if got := sizes[outerPkg+"\tViaGenericRef"]; got != (structSize{fields: 3, methods: 1}) {
		t.Fatalf("ViaGenericRef = %+v, want {fields:3 methods:1}", got)
	}
	// DotAlias -> sub.Big (3 fields, 1 exported method); built-in error must count as 1 field, 0 methods.
	if got := sizes[outerPkg+"\tViaDot"]; got != (structSize{fields: 4, methods: 1}) {
		t.Fatalf("ViaDot = %+v, want {fields:4 methods:1}", got)
	}
	if got := sizes[outerPkg+"\tViaNewGen"]; got != (structSize{fields: 3, methods: 0}) {
		t.Fatalf("ViaNewGen = %+v, want {fields:3 methods:0}", got)
	}
	// NewAPI wraps ports.API (One, Two exported; hiddenIface excluded).
	if got := sizes[outerPkg+"\tViaNewAPI"]; got != (structSize{fields: 1, methods: 2}) {
		t.Fatalf("ViaNewAPI = %+v, want {fields:1 methods:2}", got)
	}
	if _, leaked := sizes[outerPkg+"\tNewAPI"]; leaked {
		t.Fatalf("defined interface NewAPI leaked into struct sizes: %+v", sizes[outerPkg+"\tNewAPI"])
	}
	// Inline named struct bag{sub.Big}: 1 (bag) + 3 (Big) = 4 fields, 0 promoted methods.
	if got := sizes[outerPkg+"\tViaInline"]; got != (structSize{fields: 4, methods: 0}) {
		t.Fatalf("ViaInline = %+v, want {fields:4 methods:0}", got)
	}
	// GOOS-split cross-package alias Glue: max(LinuxGlue=4, WinGlue=1) = 4.
	if got := sizes[outerPkg+"\tViaGlue"]; got != (structSize{fields: 4, methods: 0}) {
		t.Fatalf("ViaGlue = %+v, want {fields:4 methods:0}", got)
	}
}

func TestAStructGuardCountsSamePackagePointerParamFunctions(t *testing.T) {
	const pkg = "internal/app/p"
	src := `package p
import "context"
type Engine struct{ a int }
type EngineAlias = Engine
type EnginePtrAlias = *Engine
type EnginePtrDef *Engine
type EnginePtrChain = EnginePtrAlias
type engineOps struct{}
type Value struct{ v int }
func (e *Engine) MethodOne() {}
func firstParam(e *Engine) {}
func afterCtx(ctx context.Context, e *Engine) {}
func laterParam(id string, opts int, e *Engine) {}
func variadicParam(es ...*Engine) {}
func viaAlias(e *EngineAlias) {}
func viaPtrAlias(e EnginePtrAlias) {}
func viaPtrDef(e EnginePtrDef) {}
func viaPtrChain(e EnginePtrChain) {}
func pairParams(a, b *Engine) {}
var varHelper = func(e *Engine) {}
func (engineOps) opsTouch(e *Engine) {}
func genericShadow[Engine any](e *Engine) {}
func NewEngine() *Engine { return nil }
func valueHelper(v Value) {}
func builtinPtr(s *string) {}
`
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	tc := newTypeShapeCollector("")
	tc.addFile(pkg, f)
	sizes := tc.collect()
	// Engine: 1 receiver method + 11 distinct coupled forms (firstParam, afterCtx,
	// laterParam, variadicParam, viaAlias, viaPtrAlias, viaPtrDef, viaPtrChain,
	// pairParams, varHelper, engineOps.opsTouch). genericShadow, NewEngine,
	// valueHelper, and builtinPtr are excluded.
	if got := sizes[pkg+"\tEngine"]; got != (structSize{fields: 1, methods: 12}) {
		t.Fatalf("Engine measured %+v, want {fields:1 methods:12}", got)
	}
	if got := sizes[pkg+"\tValue"]; got != (structSize{fields: 1, methods: 0}) {
		t.Fatalf("Value measured %+v, want {fields:1 methods:0} (value params do not inflate)", got)
	}
	if _, leaked := sizes[pkg+"\tstring"]; leaked {
		t.Fatalf("builtin *string param created fake type entry %+v", sizes[pkg+"\tstring"])
	}

	// Regression: 101 functions taking a pointer alias exceed maxTypeMethods.
	var bulk strings.Builder
	bulk.WriteString("package p\ntype Bulk struct{ x int }\ntype bulkPtr = *Bulk\n")
	for i := range maxTypeMethods + 1 {
		fmt.Fprintf(&bulk, "func step%d(b bulkPtr) {}\n", i)
	}
	bf, err := parser.ParseFile(token.NewFileSet(), "bulk.go", bulk.String(), 0)
	if err != nil {
		t.Fatal(err)
	}
	btc := newTypeShapeCollector("")
	btc.addFile(pkg, bf)
	bSizes := btc.collect()
	_, unfixed, _ := structProblems(bSizes, nil)
	assertProblems(t, unfixed, []string{
		fmt.Sprintf("%s.Bulk has 1 fields and %d methods", pkg, maxTypeMethods+1),
	})
}

func TestAStructGuardHardenedPointerCouplingAndEdgeCases(t *testing.T) {
	const pkg = "internal/app/p"
	src := `package p
type Engine (struct{ a, b int })
type EngineAlias = Engine
type EnginePtrAlias = *Engine
type P1 *Engine
type P2 P1
type Ref[T any] = *T
type RefDef[T any] *T
type RefPair[K comparable, V any] = *V
type RefWrap[T any] = Ref[T]
type AliasedInst = Ref[Engine]
type Derived Engine
type Box[T any] struct{ v T }
type fnType func(*Engine)
type state map[string]any

// Same-type methods with alias/pointer-alias params must NOT double-count.
func (e *Engine) Merge(o *EngineAlias) {}
func (e *Engine) MergePtr(o EnginePtrAlias) {}
func (e *EngineAlias) MergeFromAlias(o *Engine) {}

// Generic receiver parameter named Engine must NOT couple to concrete struct Engine.
func (b *Box[Engine]) Set(x *Engine) {}

// Defined non-pointer type Derived: *Derived counts on Derived, value Derived counts on neither.
func touchDerived(d *Derived) {}
func readDerived(d Derived) {}

// Hardened coupling forms targeting Engine (14 distinct coupled items):
func viaDefinedPtrChain(e P2) {}
func viaGenericRef(e Ref[Engine]) {}
func viaGenericRefDef(e RefDef[Engine]) {}
func viaGenericRefPair(e RefPair[string, Engine]) {}
func viaGenericRefWrap(e RefWrap[Engine]) {}
func viaAliasedInst(e AliasedInst) {}
func viaArray(e [1]*Engine) {}
func viaSlice(e []*Engine) {}
func viaMap(m map[string]*Engine) {}
func viaChan(ch chan *Engine) {}
func viaFuncParam(cb func(*Engine)) {}
func viaAnonStruct(w struct{ *Engine }) {}
func viaConstraint[P *Engine](e P) {}
var varTypedHook func(*Engine)
var varConverted = fnType(func(e *Engine) {})
var varDispatch = struct{ a, b func(*Engine) }{
	a: func(e *Engine) {},
	b: func(e *Engine) {},
}

// Non-struct defined type with 0 receiver methods and *state functions.
func stateStep1(s *state) {}
func stateStep2(s *state) {}
`
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	tc := newTypeShapeCollector("")
	tc.addFile(pkg, f)
	sizes := tc.collect()

	// Engine:
	// - fields: 2 (parenthesized struct unwrapped via ast.Unparen)
	// - methods: 3 receiver methods (Merge, MergePtr, MergeFromAlias — no double-count!)
	//   + 13 funcs + 4 var entries (varTypedHook, varConverted, varDispatch, varDispatch#1)
	//   = 20 total. Box[Engine].Set, touchDerived, readDerived are excluded.
	if got := sizes[pkg+"\tEngine"]; got != (structSize{fields: 2, methods: 20}) {
		t.Fatalf("Engine measured %+v, want {fields:2 methods:20}", got)
	}
	if got := sizes[pkg+"\tDerived"]; got != (structSize{fields: 2, methods: 1}) {
		t.Fatalf("Derived measured %+v, want {fields:2 methods:1}", got)
	}
	if got := sizes[pkg+"\tstate"]; got != (structSize{fields: 0, methods: 2}) {
		t.Fatalf("non-struct defined type state measured %+v, want {fields:0 methods:2}", got)
	}
	if got := sizes[pkg+"\tBox"]; got != (structSize{fields: 1, methods: 1}) {
		t.Fatalf("Box measured %+v, want {fields:1 methods:1}", got)
	}

	// Non-struct defined type exceeding maxTypeMethods via *state functions must fail structProblems.
	var stateBulk strings.Builder
	stateBulk.WriteString("package p\ntype state map[string]any\n")
	for i := range maxTypeMethods + 1 {
		fmt.Fprintf(&stateBulk, "func step%d(s *state) {}\n", i)
	}
	sf, err := parser.ParseFile(token.NewFileSet(), "state.go", stateBulk.String(), 0)
	if err != nil {
		t.Fatal(err)
	}
	stc := newTypeShapeCollector("")
	stc.addFile(pkg, sf)
	_, unfixed, _ := structProblems(stc.collect(), nil)
	assertProblems(t, unfixed, []string{
		fmt.Sprintf("%s.state has 0 fields and %d methods", pkg, maxTypeMethods+1),
	})
}

func TestWriteBaselineOmitsLeadingNewlineWhenHeaderIsEmpty(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "no-header.txt")
	writeBaseline(t, p1, nil, []string{"b", "a"})
	got1, err := os.ReadFile(p1)
	if err != nil {
		t.Fatal(err)
	}
	if string(got1) != "a\nb\n" {
		t.Fatalf("writeBaseline(nil, [b a]) = %q, want %q", string(got1), "a\nb\n")
	}
	p2 := filepath.Join(dir, "empty.txt")
	writeBaseline(t, p2, nil, nil)
	got2, err := os.ReadFile(p2)
	if err != nil {
		t.Fatal(err)
	}
	if string(got2) != "" {
		t.Fatalf("writeBaseline(nil, nil) = %q, want empty", string(got2))
	}
}

func TestAStructGuardCountsFieldsInInlineStructs(t *testing.T) {
	const pkg = "internal/app/p"
	src := "package p\ntype Outer struct { state struct { nested *struct {\n"
	for i := range maxStructFields - 1 {
		src += fmt.Sprintf("field%d int\n", i)
	}
	src += "} } }\n"
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	tc := newTypeShapeCollector("")
	tc.addFile(pkg, f)
	sizes := tc.collect()
	_, unfixed, _ := structProblems(sizes, nil)
	assertProblems(t, unfixed, []string{
		fmt.Sprintf("%s.Outer has %d fields and 0 methods", pkg, maxStructFields+1),
	})
}

func TestAStructGuardRefusesGrowthNewGodStructAndShrinkage(t *testing.T) {
	// Embedded fields count as 1, grouped names count individually,
	// parenthesized and local type-alias receivers fold onto the canonical
	// type, and platform-split duplicate method names count once.
	src1 := "package p\ntype Embed struct{}\ntype Big struct {\n\tEmbed\n\ta, b int\n}\ntype BigAlias = Big\ntype DeepAlias = BigAlias\nfunc (b *Big) One() {}\nfunc (b *Big) Platform() {}\n"
	src2 := "package p\nfunc (b *Big) Platform() {}\nfunc (b *((Big))) Two() {}\nfunc (b *BigAlias) Three() {}\nfunc (b DeepAlias) Four() {}\n"
	fset := token.NewFileSet()
	f1, err := parser.ParseFile(fset, "p_darwin.go", src1, 0)
	if err != nil {
		t.Fatal(err)
	}
	f2, err := parser.ParseFile(fset, "p_linux.go", src2, 0)
	if err != nil {
		t.Fatal(err)
	}
	tc := newTypeShapeCollector("")
	tc.addFile("internal/app/p", f1)
	tc.addFile("internal/app/p", f2)
	sizes := tc.collect()
	if got := sizes["internal/app/p\tBig"]; got != (structSize{fields: 3, methods: 5}) {
		t.Fatalf("Big measured %+v, want {fields:3 methods:5}", got)
	}
	if _, leaked := sizes["internal/app/p\tBigAlias"]; leaked {
		t.Fatalf("alias BigAlias must fold into Big, got separate entry %+v", sizes["internal/app/p\tBigAlias"])
	}

	// Under-limit dimensions (Store's 8 fields <= 40, Options' 1 method <= 100)
	// may grow up to the global limit without failing, while over-limit
	// dimensions remain strictly ratcheted.
	found := map[string]structSize{
		"internal/transport/http\tServer": {fields: 110, methods: 500},
		"internal/adapters/store\tStore":  {fields: 8, methods: 375},
		"internal/adapters/opts\tOptions": {fields: 44, methods: 1},
		"internal/app/new\tBag":           {fields: maxStructFields + 1, methods: 0},
		"internal/app/fit\tSmall":         {fields: 10, methods: 5},
	}
	problems, unfixed, tightened := structProblems(found, []string{
		"internal/transport/http\tServer\t109\t500",
		"internal/adapters/store\tStore\t40\t380",
		"internal/adapters/opts\tOptions\t44\t100",
		"internal/app/fit\tSmall\t50\t100",
		"internal/app/gone\tOld\t50\t100",
	})
	assertProblems(t, problems, []string{
		"internal/transport/http.Server grew to 110 fields and 500 methods; its baseline ceilings are 109 and 500",
		"internal/adapters/store.Store shrank to 8 fields and 375 methods; lower its baseline ceilings from 40 and 380 to 40 and 375",
		"internal/app/fit.Small now fits the limits",
		"names a type that is gone",
		"internal/app/new.Bag has 41 fields and 0 methods",
	})
	assertProblems(t, unfixed, []string{
		"internal/transport/http.Server grew to 110 fields and 500 methods",
		"internal/app/new.Bag has 41 fields and 0 methods",
	})
	want := []string{
		"internal/transport/http\tServer\t109\t500",
		"internal/adapters/store\tStore\t40\t375",
		"internal/adapters/opts\tOptions\t44\t100",
	}
	if strings.Join(tightened, ",") != strings.Join(want, ",") {
		t.Errorf("tightened = %q, want %q", tightened, want)
	}
}

func TestAPackageFileGuardRefusesGrowthNewLargePackageAndShrinkage(t *testing.T) {
	found := map[string]int{
		"internal/transport/http":   313,
		"internal/app/orchestrator": 110,
		"internal/app/newmonolith":  maxPackageFiles + 1,
		"internal/app/slim":         maxPackageFiles,
	}
	problems, unfixed, tightened := packageFileProblems(found, []string{
		"internal/transport/http\t312",
		"internal/app/orchestrator\t115",
		"internal/app/slim\t90",
		"internal/app/gone\t95",
	})
	assertProblems(t, problems, []string{
		"internal/transport/http grew to 313 production files; its baseline is 312",
		"internal/app/orchestrator shrank to 110 production files; lower its baseline from 115",
		"internal/app/slim now has 80 production files, within the limit of 80",
		"names a package that is gone",
		"internal/app/newmonolith has 81 production files",
	})
	assertProblems(t, unfixed, []string{
		"internal/transport/http grew to 313 production files",
		"internal/app/newmonolith has 81 production files",
	})
	want := []string{
		"internal/transport/http\t312",
		"internal/app/orchestrator\t110",
	}
	if strings.Join(tightened, ",") != strings.Join(want, ",") {
		t.Errorf("tightened = %q, want %q", tightened, want)
	}
}

func TestScanCodeShapeSkipsGoIgnoredDotAndUnderscoreFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(root, "internal", "app", "sample")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "cmd"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"real.go":      "package sample\n",
		"_ignored.go":  "package sample\n",
		".hidden.go":   "package sample\n",
		"real_test.go": "package sample\n",
		"zz_gen.go":    "// Code generated by test. DO NOT EDIT.\npackage sample\n",
	} {
		if err := os.WriteFile(filepath.Join(pkgDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shape := scanCodeShape(t, root)
	if got := shape.pkgFiles["internal/app/sample"]; got != 1 {
		t.Fatalf("pkgFiles = %d, want 1 (only real.go)", got)
	}
}

func assertProblems(t *testing.T, problems, want []string) {
	t.Helper()
	if len(problems) != len(want) {
		t.Fatalf("problems = %q, want one for each of %q", problems, want)
	}
	for _, w := range want {
		hit := false
		for _, p := range problems {
			if strings.Contains(p, w) {
				hit = true
			}
		}
		if !hit {
			t.Errorf("no problem says %q: %q", w, problems)
		}
	}
}

// TestDomainDoesNotImportSQLite guards against database/sql or SQLite drivers
// re-entering internal/domain (both production and test files). Persistence
// adapters belong under internal/adapters/* behind domain storage ports.
func TestDomainDoesNotImportSQLite(t *testing.T) {
	root := repoRoot(t)
	domainRoot := filepath.Join(root, "internal", "domain")
	fset := token.NewFileSet()
	var violations []string
	err := filepath.WalkDir(domainRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		rel, _ := filepath.Rel(root, path)
		for _, imp := range file.Imports {
			target, unqErr := strconv.Unquote(imp.Path.Value)
			if unqErr != nil {
				continue
			}
			if target == "database/sql" || strings.HasPrefix(target, "database/sql/") || strings.Contains(target, "sqlite") {
				violations = append(violations, fmt.Sprintf("%s imports %s", filepath.ToSlash(rel), target))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/domain: %v", err)
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Fatalf("SQLite/SQL imports are forbidden under internal/domain:\n%s", strings.Join(violations, "\n"))
	}
}

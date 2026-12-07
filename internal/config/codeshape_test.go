package config_test

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Two ratchets on the shape of the Go code, so that work done one small
// increment at a time cannot quietly pile every new case into the nearest
// function or reach across a layer because it was the shortest path.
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

func functionName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	if recv := receiverTypeName(fd.Recv.List[0].Type); recv != "" {
		return recv + "." + fd.Name.Name
	}
	return fd.Name.Name
}

// measureTypes records struct field counts, same-package type aliases, and
// distinct receiver method names for every top-level type declared in one file,
// keyed by "pkg<TAB>type". Across GOOS files, field counts keep the maximum
// declaration and method names are deduplicated (after resolving local type
// aliases) so platform-split files and alias receivers are counted accurately.
func measureTypes(pkg string, f *ast.File, fields map[string]int, methods map[string]map[string]bool, aliases map[string]map[string]string) {
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, spec := range d.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				if ts.Assign.IsValid() {
					if target := receiverTypeName(ts.Type); target != "" && target != ts.Name.Name {
						if aliases[pkg] == nil {
							aliases[pkg] = map[string]string{}
						}
						aliases[pkg][ts.Name.Name] = target
					}
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok {
					continue
				}
				n := 0
				for _, fld := range st.Fields.List {
					if len(fld.Names) == 0 {
						n++
					} else {
						n += len(fld.Names)
					}
				}
				key := pkg + "\t" + ts.Name.Name
				if n > fields[key] {
					fields[key] = n
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil || len(d.Recv.List) == 0 {
				continue
			}
			recv := receiverTypeName(d.Recv.List[0].Type)
			if recv == "" {
				continue
			}
			key := pkg + "\t" + recv
			if methods[key] == nil {
				methods[key] = map[string]bool{}
			}
			methods[key][d.Name.Name] = true
		}
	}
}

func resolveTypeAlias(pkg, name string, aliases map[string]map[string]string) string {
	pkgAliases := aliases[pkg]
	if len(pkgAliases) == 0 {
		return name
	}
	seen := map[string]bool{name: true}
	cur := name
	for {
		next, ok := pkgAliases[cur]
		if !ok || seen[next] {
			return cur
		}
		seen[next] = true
		cur = next
	}
}

func collectStructSizes(fields map[string]int, methods map[string]map[string]bool, aliases map[string]map[string]string) map[string]structSize {
	mergedMethods := map[string]map[string]bool{}
	for key, ms := range methods {
		parts := strings.SplitN(key, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		canonical := parts[0] + "\t" + resolveTypeAlias(parts[0], parts[1], aliases)
		if mergedMethods[canonical] == nil {
			mergedMethods[canonical] = map[string]bool{}
		}
		for m := range ms {
			mergedMethods[canonical][m] = true
		}
	}
	out := map[string]structSize{}
	for k, n := range fields {
		out[k] = structSize{fields: n, methods: len(mergedMethods[k])}
	}
	for k, ms := range mergedMethods {
		if _, seen := out[k]; !seen {
			out[k] = structSize{methods: len(ms)}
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
	edges     map[string]bool // "from to", forbidden-layer edges only
	functions map[string]functionSize
	lines     map[string]int        // production file -> its line count
	structs   map[string]structSize // "pkg<TAB>type" -> fields and distinct methods
	pkgFiles  map[string]int        // pkg -> production Go file count
	files     int
}

func scanCodeShape(t *testing.T, root string) codeShape {
	t.Helper()
	module := modulePath(t, root)
	shape := codeShape{
		edges:     map[string]bool{},
		functions: map[string]functionSize{},
		lines:     map[string]int{},
		structs:   map[string]structSize{},
		pkgFiles:  map[string]int{},
	}
	structFields := map[string]int{}
	typeMethods := map[string]map[string]bool{}
	typeAliases := map[string]map[string]string{}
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
			measureTypes(pkg, f, structFields, typeMethods, typeAliases)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	shape.structs = collectStructSizes(structFields, typeMethods, typeAliases)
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
	out := strings.Join(header, "\n") + "\n" + strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
}

// layerProblems compares the forbidden edges found with the baseline.
// tightened is the baseline with every gone edge removed.
func layerProblems(found map[string]bool, baseline []string) (problems, tightened []string) {
	listed := map[string]bool{}
	for _, e := range baseline {
		if listed[e] {
			problems = append(problems, "listed twice in the layer baseline: "+e)
			continue
		}
		listed[e] = true
		if layerOf(strings.Fields(e)[0]) == "domain" {
			problems = append(problems, "domain may never be on the layer baseline: "+e)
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
			fresh = append(fresh, e)
		}
	}
	sort.Strings(fresh)
	for _, e := range fresh {
		parts := strings.Fields(e)
		problems = append(problems, fmt.Sprintf("%s imports %s: a %s package may not import %s. Reach it through a port in internal/app/ports, or move the code to the layer that owns it",
			parts[0], parts[1], layerOf(parts[0]), layerOf(parts[1])))
	}
	return problems, tightened
}

// functionProblems compares measured functions with the baseline.
// tightened is the baseline with gone or fitting entries removed and every
// number lowered to its current value.
func functionProblems(found map[string]functionSize, baseline []string) (problems, tightened []string) {
	listed := map[string]bool{}
	for _, line := range baseline {
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			problems = append(problems, "a function baseline line is not path<TAB>name<TAB>statements<TAB>branches: "+line)
			continue
		}
		st, err1 := strconv.Atoi(f[2])
		br, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil {
			problems = append(problems, "a function baseline line has a non-number: "+line)
			continue
		}
		key := f[0] + "\t" + f[1]
		where := f[0] + " " + f[1]
		if listed[key] {
			problems = append(problems, "listed twice in the function baseline: "+where)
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
			problems = append(problems, fmt.Sprintf("%s grew to %d statements and %d branches; its baseline is %d and %d. Split out the new case instead of adding it here",
				where, now.statements, now.branches, st, br))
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
	return append(problems, fresh...), tightened
}

// fileProblems compares production file lengths with their ceilings.
// tightened is the baseline with gone or fitting files removed and every
// ceiling lowered to the file's current length.
func fileProblems(found map[string]int, baseline []string) (problems, tightened []string) {
	listed := map[string]bool{}
	for _, line := range baseline {
		f := strings.Split(line, "\t")
		if len(f) != 2 {
			problems = append(problems, "a file baseline line is not path<TAB>lines: "+line)
			continue
		}
		ceiling, err := strconv.Atoi(f[1])
		if err != nil {
			problems = append(problems, "a file baseline line has a non-number: "+line)
			continue
		}
		if listed[f[0]] {
			problems = append(problems, "listed twice in the file baseline: "+f[0])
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
			problems = append(problems, fmt.Sprintf("%s grew to %d lines; its ceiling is %d. Put the new code in a file of its own, named for what it owns, instead of adding it here",
				f[0], now, ceiling))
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
	return append(problems, fresh...), tightened
}

func TestFilesDoNotGrowPastTheirSize(t *testing.T) {
	root := repoRoot(t)
	shape := scanCodeShape(t, root)
	if len(shape.lines) < 500 {
		t.Fatalf("the scan counted %d production files; it is not reading the tree", len(shape.lines))
	}
	path := filepath.Join(root, "internal", "config", "testdata", "file-size-baseline.txt")
	header, baseline := baselineLines(t, path)
	problems, tightened := fileProblems(shape.lines, baseline)
	if os.Getenv(tightenShapeBaselines) == "1" {
		writeBaseline(t, path, header, tightened)
		t.Logf("rewrote %s with %d files", path, len(tightened))
		return
	}
	for _, p := range problems {
		t.Error(p)
	}
}

func TestAFileGuardRefusesGrowthAndANewLongFileButNotAShrink(t *testing.T) {
	found := map[string]int{"a.go": 1500, "b.go": 1200, "c.go": 1001, "d.go": 900}
	problems, tightened := fileProblems(found, []string{"a.go\t1400", "b.go\t1300", "d.go\t1100", "gone.go\t2000"})
	assertProblems(t, problems, []string{"a.go grew to 1500 lines; its ceiling is 1400", "d.go now has 900 lines", "names a file that is gone", "c.go has 1001 lines"})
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
	problems, tightened := layerProblems(shape.edges, baseline)
	if os.Getenv(tightenShapeBaselines) == "1" {
		writeBaseline(t, path, header, tightened)
		t.Logf("rewrote %s with %d edges", path, len(tightened))
		return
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
	problems, tightened := functionProblems(shape.functions, baseline)
	if os.Getenv(tightenShapeBaselines) == "1" {
		writeBaseline(t, path, header, tightened)
		t.Logf("rewrote %s with %d functions", path, len(tightened))
		return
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
	problems, tightened := layerProblems(found, []string{
		"internal/transport/http internal/adapters/store",
		"internal/app/orchestrator internal/adapters/store",
	})
	want := []string{
		"the layer baseline names an import that is gone",
		"internal/domain/work imports internal/adapters/store",
	}
	assertProblems(t, problems, want)
	if len(tightened) != 1 || tightened[0] != "internal/transport/http internal/adapters/store" {
		t.Errorf("tightened = %v", tightened)
	}
	problems, _ = layerProblems(found, []string{"internal/domain/work internal/adapters/store", "internal/transport/http internal/adapters/store"})
	assertProblems(t, problems, []string{"domain may never be on the layer baseline"})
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

	problems, _ := functionProblems(found, nil)
	assertProblems(t, problems, []string{"internal/app/p/p.go long has"})

	grown := fmt.Sprintf("internal/app/p/p.go\tlong\t%d\t%d", long.statements-1, long.branches)
	problems, _ = functionProblems(found, []string{grown})
	assertProblems(t, problems, []string{"grew to"})

	roomy := fmt.Sprintf("internal/app/p/p.go\tlong\t%d\t%d", long.statements+5, long.branches)
	problems, tightened := functionProblems(found, []string{roomy, "internal/app/p/p.go\tgone\t200\t50", "internal/app/p/p.go\tsmall\t200\t50"})
	assertProblems(t, problems, []string{"shrank to", "names a function that is gone", "now fits the limits"})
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
	fields := map[string]int{}
	methods := map[string]map[string]bool{}
	aliases := map[string]map[string]string{}
	measureTypes("internal/app/p", f1, fields, methods, aliases)
	measureTypes("internal/app/p", f2, fields, methods, aliases)
	sizes := collectStructSizes(fields, methods, aliases)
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

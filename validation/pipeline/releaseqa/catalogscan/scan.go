package main

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const testifySuitePath = "github.com/stretchr/testify/suite"

// Test is one catalog entry. Unexported fields feed the linkers and are not written.
type Test struct {
	ID              string   `json:"id"`
	Dir             string   `json:"dir"`
	Package         string   `json:"package"`
	File            string   `json:"file"`
	Line            int      `json:"line"`
	Runner          string   `json:"runner"`
	Suite           string   `json:"suite"`
	Name            string   `json:"name"`
	BuildConstraint string   `json:"build_constraint"`
	BuildTags       []string `json:"build_tags"`
	QaseIDs         []int    `json:"qase_ids"`
	Owners          []string `json:"owners"`
	Components      []string `json:"components"`

	imports  []string
	literals map[string]bool
}

// goFile is a parsed _test.go file.
type goFile struct {
	rel        string // slash path relative to root
	ast        *ast.File
	fset       *token.FileSet
	constraint string
	imports    []string
	suiteName  string // local name of the testify suite import, "" if not imported
}

// method is a func with a receiver named Test*.
type method struct {
	name string
	file *goFile
	decl *ast.FuncDecl
}

// scanTests parses every _test.go file under root/validation and root/interoperability.
func scanTests(root string) ([]Test, error) {
	byDir := map[string][]string{}
	for _, top := range []string{"validation", "interoperability"} {
		start := filepath.Join(root, top)
		if _, err := os.Stat(start); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				// Same dirs the go tool ignores.
				if p != start && (d.Name() == "testdata" || d.Name() == "vendor" || strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_")) {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(d.Name(), "_test.go") {
				rel, err := filepath.Rel(root, p)
				if err != nil {
					return err
				}
				rel = filepath.ToSlash(rel)
				byDir[path.Dir(rel)] = append(byDir[path.Dir(rel)], rel)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	modules := map[string]string{}
	var tests []Test
	for dir, files := range byDir {
		sort.Strings(files)
		pkg, err := importPath(root, dir, modules)
		if err != nil {
			return nil, err
		}
		dirTests, err := scanDir(root, dir, pkg, files)
		if err != nil {
			return nil, err
		}
		tests = append(tests, dirTests...)
	}
	sort.Slice(tests, func(i, j int) bool { return tests[i].ID < tests[j].ID })
	return tests, nil
}

func scanDir(root, dir, pkg string, files []string) ([]Test, error) {
	var parsed []*goFile
	methods := map[string][]method{} // receiver type -> Test* methods
	for _, rel := range files {
		f, err := parseFile(root, rel)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, f)
		for _, decl := range f.ast.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || !isTestName(fn.Name.Name) || fn.Type.Params.NumFields() != 0 {
				continue
			}
			if recv := typeName(fn.Recv.List[0].Type); recv != "" {
				methods[recv] = append(methods[recv], method{name: fn.Name.Name, file: f, decl: fn})
			}
		}
	}

	var tests []Test
	for _, f := range parsed {
		for _, decl := range f.ast.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !isTestName(fn.Name.Name) || !takesTestingT(fn) {
				continue
			}
			runner := fn.Name.Name
			var suiteTests []Test
			for _, suiteType := range suiteRunTypes(f, fn) {
				for _, m := range methods[suiteType] {
					t := newTest(dir, pkg, m.file, m.decl)
					t.ID = dir + "/" + runner + "/" + m.name
					t.Runner, t.Suite, t.Name = runner, suiteType, m.name
					if f != m.file {
						t.BuildConstraint = andConstraints(f.constraint, m.file.constraint)
						t.imports = append(t.imports, f.imports...)
					}
					suiteTests = append(suiteTests, t)
				}
			}
			if len(suiteTests) > 0 {
				tests = append(tests, suiteTests...)
				continue
			}
			// Plain test, or a runner whose suite methods could not be found.
			t := newTest(dir, pkg, f, fn)
			t.ID = dir + "/" + runner
			t.Runner, t.Name = runner, runner
			tests = append(tests, t)
		}
	}

	for i := range tests {
		tags, err := buildTags(tests[i].BuildConstraint)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", tests[i].File, err)
		}
		tests[i].BuildTags = tags
	}
	return tests, nil
}

func newTest(dir, pkg string, f *goFile, fn *ast.FuncDecl) Test {
	return Test{
		Dir:             dir,
		Package:         pkg,
		File:            f.rel,
		Line:            f.fset.Position(fn.Pos()).Line,
		BuildConstraint: f.constraint,
		QaseIDs:         []int{},
		Owners:          []string{},
		Components:      []string{},
		imports:         append([]string(nil), f.imports...),
		literals:        stringLiterals(fn.Body),
	}
}

func parseFile(root, rel string) (*goFile, error) {
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, filepath.Join(root, rel), nil, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	f := &goFile{rel: rel, ast: af, fset: fset}
	for _, imp := range af.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		f.imports = append(f.imports, p)
		if p == testifySuitePath {
			f.suiteName = "suite"
			if imp.Name != nil {
				f.suiteName = imp.Name.Name
			}
		}
	}
	// The //go:build line must come before the package clause.
	for _, cg := range af.Comments {
		if cg.Pos() > af.Package {
			break
		}
		for _, c := range cg.List {
			if constraint.IsGoBuild(c.Text) {
				f.constraint = strings.TrimSpace(strings.TrimPrefix(c.Text, "//go:build"))
			}
		}
	}
	return f, nil
}

// buildTags returns the sorted, unique identifiers of a //go:build expression.
func buildTags(expr string) ([]string, error) {
	tags := []string{}
	if expr == "" {
		return tags, nil
	}
	e, err := constraint.Parse("//go:build " + expr)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	e.Eval(func(tag string) bool {
		if !seen[tag] {
			seen[tag] = true
			tags = append(tags, tag)
		}
		return false
	})
	sort.Strings(tags)
	return tags, nil
}

func andConstraints(a, b string) string {
	switch {
	case a == b || b == "":
		return a
	case a == "":
		return b
	}
	return "(" + a + ") && (" + b + ")"
}

// isTestName mirrors the go tool rule: "Test" followed by end or a non-lowercase rune.
func isTestName(name string) bool {
	if !strings.HasPrefix(name, "Test") {
		return false
	}
	r, _ := utf8.DecodeRuneInString(name[len("Test"):])
	return len(name) == len("Test") || !unicode.IsLower(r)
}

// takesTestingT reports whether fn has the single parameter *<pkg>.T.
func takesTestingT(fn *ast.FuncDecl) bool {
	params := fn.Type.Params.List
	if len(params) != 1 || len(params[0].Names) > 1 {
		return false
	}
	star, ok := params[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "T"
}

// suiteRunTypes returns the local suite types passed to suite.Run inside fn.
func suiteRunTypes(f *goFile, fn *ast.FuncDecl) []string {
	if f.suiteName == "" || fn.Body == nil {
		return nil
	}
	var types []string
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Run" {
			return true
		}
		if x, ok := sel.X.(*ast.Ident); !ok || x.Name != f.suiteName {
			return true
		}
		if t := exprType(call.Args[1], fn.Body); t != "" {
			types = append(types, t)
		}
		return true
	})
	return types
}

// exprType resolves new(S), &S{}, S{} or a local variable holding one of them to "S".
func exprType(e ast.Expr, body *ast.BlockStmt) string {
	switch e := e.(type) {
	case *ast.CallExpr:
		if id, ok := e.Fun.(*ast.Ident); ok && id.Name == "new" && len(e.Args) == 1 {
			return typeName(e.Args[0])
		}
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return exprType(e.X, body)
		}
	case *ast.CompositeLit:
		return typeName(e.Type)
	case *ast.Ident:
		return varType(e.Name, body)
	}
	return ""
}

// varType finds the type of a local variable declared with := or var in body.
func varType(name string, body *ast.BlockStmt) string {
	var found string
	ast.Inspect(body, func(n ast.Node) bool {
		if found != "" {
			return false
		}
		switch n := n.(type) {
		case *ast.AssignStmt:
			for i, lhs := range n.Lhs {
				if id, ok := lhs.(*ast.Ident); ok && id.Name == name && i < len(n.Rhs) {
					found = exprType(n.Rhs[i], nil)
				}
			}
		case *ast.ValueSpec:
			for i, id := range n.Names {
				if id.Name != name {
					continue
				}
				if n.Type != nil {
					found = typeName(n.Type)
				} else if i < len(n.Values) {
					found = exprType(n.Values[i], nil)
				}
			}
		}
		return true
	})
	return found
}

// typeName returns "S" for S or *S. Types from other packages return "".
func typeName(e ast.Expr) string {
	if star, ok := e.(*ast.StarExpr); ok {
		e = star.X
	}
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func stringLiterals(body *ast.BlockStmt) map[string]bool {
	lits := map[string]bool{}
	if body == nil {
		return lits
	}
	ast.Inspect(body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, err := strconv.Unquote(lit.Value); err == nil {
				lits[s] = true
			}
		}
		return true
	})
	return lits
}

// importPath derives the package path from the nearest go.mod at or above dir.
func importPath(root, dir string, modules map[string]string) (string, error) {
	for d := dir; ; d = path.Dir(d) {
		mod, ok := modules[d]
		if !ok {
			data, err := os.ReadFile(filepath.Join(root, d, "go.mod"))
			if err != nil && !os.IsNotExist(err) {
				return "", err
			}
			mod = modulePath(data)
			modules[d] = mod
		}
		if mod != "" {
			return path.Join(mod, strings.TrimPrefix(strings.TrimPrefix(dir, d), "/")), nil
		}
		if d == "." {
			return "", fmt.Errorf("no go.mod with a module line above %s", dir)
		}
	}
}

func modulePath(gomod []byte) string {
	for _, line := range strings.Split(string(gomod), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "module" {
			return strings.Trim(f[1], `"`)
		}
	}
	return ""
}

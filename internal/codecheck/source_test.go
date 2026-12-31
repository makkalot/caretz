package codecheck

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/makkalot/caretz"

// repo is the module's parsed non-test source, for every platform.
type repo struct {
	fset  *token.FileSet
	files []*sourceFile
	// decls holds functions by id. Build tags can give one id several bodies.
	decls map[string][]*function
	// methods holds method ids by package and method name.
	methods map[[2]string][]string
}

type sourceFile struct {
	path    string // relative to the module, with slashes
	pkg     string // directory of path, or the module's name for its root
	syntax  *ast.File
	imports map[string]string // name used in this file -> import path
}

// function is a top-level function or method, with the function literals in it,
// or a package-level declaration that isn't a function.
type function struct {
	id   string // internal/app.acpFileSender.SendFile
	file *sourceFile
	node ast.Decl
}

type finding struct {
	path string
	line int
	text string
}

func report(t *testing.T, findings []finding) {
	t.Helper()
	slices.SortFunc(findings, func(a, b finding) int {
		return cmp.Or(strings.Compare(a.path, b.path), cmp.Compare(a.line, b.line), strings.Compare(a.text, b.text))
	})
	for _, f := range slices.Compact(findings) {
		t.Errorf("%s:%d: %s", f.path, f.line, f.text)
	}
}

func loadRepo(t *testing.T) *repo {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	read := func(path string) error {
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		sources[filepath.ToSlash(rel)] = string(data)
		return err
	}
	top, err := filepath.Glob(filepath.Join(root, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range top {
		if err := read(path); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"cmd", "internal", "lib"} {
		if err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			return read(path)
		}); err != nil {
			t.Fatal(err)
		}
	}
	return parseRepo(t, sources)
}

// parseRepo parses sources, keyed by path relative to the module.
func parseRepo(t *testing.T, sources map[string]string) *repo {
	t.Helper()
	r := &repo{fset: token.NewFileSet(), decls: map[string][]*function{}, methods: map[[2]string][]string{}}
	for name, source := range sources {
		syntax, err := parser.ParseFile(r.fset, name, source, 0)
		if err != nil {
			t.Fatal(err)
		}
		file := &sourceFile{path: name, pkg: path.Dir(name), syntax: syntax, imports: map[string]string{}}
		if file.pkg == "." {
			file.pkg = path.Base(modulePath)
		}
		for _, spec := range syntax.Imports {
			target, _ := strconv.Unquote(spec.Path.Value)
			local := path.Base(target)
			if spec.Name != nil {
				local = spec.Name.Name
			}
			file.imports[local] = target
		}
		r.files = append(r.files, file)
		for _, decl := range syntax.Decls {
			r.add(file, decl)
		}
	}
	return r
}

func (r *repo) add(file *sourceFile, decl ast.Decl) {
	id := file.pkg + ".var"
	if fn, ok := decl.(*ast.FuncDecl); ok {
		id = file.pkg + "." + fn.Name.Name
		if fn.Recv != nil && len(fn.Recv.List) == 1 {
			id = file.pkg + "." + receiverName(fn.Recv.List[0].Type) + "." + fn.Name.Name
			key := [2]string{file.pkg, fn.Name.Name}
			r.methods[key] = append(r.methods[key], id)
		}
	}
	r.decls[id] = append(r.decls[id], &function{id: id, file: file, node: decl})
}

func receiverName(expr ast.Expr) string {
	switch expr := expr.(type) {
	case *ast.StarExpr:
		return receiverName(expr.X)
	case *ast.IndexExpr:
		return receiverName(expr.X)
	case *ast.IndexListExpr:
		return receiverName(expr.X)
	case *ast.Ident:
		return expr.Name
	}
	return "?"
}

func (r *repo) finding(file *sourceFile, pos token.Pos, format string, args ...any) finding {
	return finding{path: file.path, line: r.fset.Position(pos).Line, text: fmt.Sprintf(format, args...)}
}

// imported returns the import path and name when expr is package.Name.
func (f *sourceFile) imported(expr ast.Node) (string, string, bool) {
	selector, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", "", false
	}
	// A resolved identifier is a local variable that shadows the package.
	name, ok := selector.X.(*ast.Ident)
	if !ok || name.Obj != nil || f.imports[name.Name] == "" {
		return "", "", false
	}
	return f.imports[name.Name], selector.Sel.Name, true
}

// uses returns the ids of the module's functions that node refers to, called
// or not. Without type information a method matches every method of that name
// in the same package, so it can return too much but follows any receiver.
// Calls through an interface into another package are not followed.
func (r *repo) uses(file *sourceFile, node ast.Node) []string {
	var ids []string
	add := func(id string) {
		if r.decls[id] != nil {
			ids = append(ids, id)
		}
	}
	ast.Inspect(node, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.SelectorExpr:
			if target, name, ok := file.imported(node); ok {
				if target == modulePath {
					add(path.Base(modulePath) + "." + name)
				} else if pkg, ok := strings.CutPrefix(target, modulePath+"/"); ok {
					add(pkg + "." + name)
				}
				return false
			}
			ids = append(ids, r.methods[[2]string{file.pkg, node.Sel.Name}]...)
		case *ast.Ident:
			add(file.pkg + "." + node.Name)
		}
		return true
	})
	return ids
}

// reachable returns every function reached from roots, with the function that
// led to it. It doesn't look inside packages in stop.
func (r *repo) reachable(roots []string, stop map[string]string) map[string]string {
	from := map[string]string{}
	var queue []string
	visit := func(id, caller string) {
		if _, seen := from[id]; !seen {
			from[id] = caller
			queue = append(queue, id)
		}
	}
	for _, root := range slices.Sorted(slices.Values(roots)) {
		visit(root, "")
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, fn := range r.decls[id] {
			if stop[fn.file.pkg] != "" {
				continue
			}
			for _, used := range r.uses(fn.file, fn.node) {
				visit(used, id)
			}
		}
	}
	return from
}

// funcscan lists every function in a Go module that acquires a resource or takes a lock.
//
// Usage: funcscan <module dir>   (writes JSON to stdout)
//
// It is syntactic (go/parser, no type checking), so it is used only to build the sampling
// frame, never as ground truth. Skipped: _test.go, vendor/, testdata/, examples, generated files.
// Groups:
//
//	file: os.Open, os.Create, os.OpenFile, os.CreateTemp
//	db:   .Begin/.BeginTx/.Query/.QueryContext/.Prepare/.PrepareContext/.Conn in a file importing database/sql
//	lock: .Lock()/.RLock() on any value in a file importing sync
package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type Func struct {
	File   string   `json:"file"`
	Line   int      `json:"line"`
	End    int      `json:"end"`
	Name   string   `json:"name"`
	Groups []string `json:"groups"`
	Calls  []string `json:"calls"`
	HasDef bool     `json:"has_defer"`
	Lines  int      `json:"lines"`
}

type Out struct {
	GoFiles   int    `json:"go_files"`
	TestFiles int    `json:"test_files"`
	GoLines   int    `json:"go_lines"`
	Funcs     []Func `json:"funcs"`
}

var fileCalls = map[string]bool{"Open": true, "Create": true, "OpenFile": true, "CreateTemp": true}
var dbCalls = map[string]bool{"Begin": true, "BeginTx": true, "Query": true, "QueryContext": true,
	"Prepare": true, "PrepareContext": true, "Conn": true}

func skipDir(rel string) bool {
	for _, p := range strings.Split(rel, string(filepath.Separator)) {
		if p == "vendor" || p == "testdata" || p == "examples" || p == "example" || p == "_examples" ||
			(strings.HasPrefix(p, ".") && p != ".") {
			return true
		}
	}
	return false
}

func main() {
	root := os.Args[1]
	var out Out
	fset := token.NewFileSet()
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if rel != "." && skipDir(rel) {
				return filepath.SkipDir
			}
			// nested modules are out of scope
			if rel != "." {
				if _, e := os.Stat(filepath.Join(path, "go.mod")); e == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		if strings.HasSuffix(path, "_test.go") {
			out.TestFiles++
			return nil
		}
		src, e := os.ReadFile(path)
		if e != nil {
			return nil
		}
		head := string(src[:min(len(src), 600)])
		if strings.Contains(head, "Code generated") && strings.Contains(head, "DO NOT EDIT") {
			return nil
		}
		f, e := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
		if e != nil {
			return nil
		}
		out.GoFiles++
		out.GoLines += strings.Count(string(src), "\n")
		imports := map[string]string{} // local name -> path
		for _, im := range f.Imports {
			p := strings.Trim(im.Path.Value, `"`)
			n := filepath.Base(p)
			if im.Name != nil {
				n = im.Name.Name
			}
			imports[n] = p
		}
		hasSQL, hasSync := false, false
		osName := ""
		for n, p := range imports {
			switch p {
			case "database/sql":
				hasSQL = true
			case "sync":
				hasSync = true
			case "os":
				osName = n
			}
		}
		for _, decl := range f.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			groups := map[string]bool{}
			calls := map[string]bool{}
			hasDef := false
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.DeferStmt:
					hasDef = true
				case *ast.CallExpr:
					sel, ok := x.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					m := sel.Sel.Name
					if id, ok := sel.X.(*ast.Ident); ok && osName != "" && id.Name == osName && fileCalls[m] {
						groups["file"] = true
						calls["os."+m] = true
					} else if hasSQL && dbCalls[m] {
						groups["db"] = true
						calls["."+m] = true
					} else if hasSync && (m == "Lock" || m == "RLock") && len(x.Args) == 0 {
						groups["lock"] = true
						calls["."+m] = true
					}
				}
				return true
			})
			if len(groups) == 0 {
				continue
			}
			name := fd.Name.Name
			if fd.Recv != nil && len(fd.Recv.List) > 0 {
				t := fd.Recv.List[0].Type
				if s, ok := t.(*ast.StarExpr); ok {
					t = s.X
				}
				if ix, ok := t.(*ast.IndexExpr); ok {
					t = ix.X
				}
				if id, ok := t.(*ast.Ident); ok {
					name = id.Name + "." + name
				}
			}
			fn := Func{File: rel, Line: fset.Position(fd.Pos()).Line, End: fset.Position(fd.End()).Line,
				Name: name, HasDef: hasDef}
			fn.Lines = fn.End - fn.Line + 1
			for _, g := range []string{"file", "db", "lock"} {
				if groups[g] {
					fn.Groups = append(fn.Groups, g)
				}
			}
			for c := range calls {
				fn.Calls = append(fn.Calls, c)
			}
			out.Funcs = append(out.Funcs, fn)
		}
		return nil
	})
	json.NewEncoder(os.Stdout).Encode(out)
}

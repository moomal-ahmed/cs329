// Command patternscan is a syntactic (go/ast) scan of resource-management patterns in a Go
// module, with type information used where it is cheap. It is driven by
// scripts/corpus_patterns.py and prints one JSON object on stdout.
//
//	patternscan -dir <module root> [-loc-only]
//
// Scope: the non-test, non-generated, non-vendored .go files of the packages matched by
// `./...` in <module root> (nested modules are not part of ./... and are skipped). Files that
// the current GOOS/GOARCH build excludes (other-OS backends) are parsed too and scanned
// without types; files constrained by `//go:build ignore` are skipped. Load with
// CGO_ENABLED=0 for reproducibility.
//
// LOC: for every scanned file, the number of lines that hold at least one Go token other
// than a comment (go/scanner), i.e. blank and comment-only lines are not counted.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Counts holds one repo's (or one file's) pattern counts. Field names are the JSON columns.
type Counts struct {
	Files        int `json:"files"`
	FilesUntyped int `json:"files_untyped"` // build-excluded files scanned without types
	LOC          int `json:"loc"`
	Funcs        int `json:"funcs"`  // FuncDecl + FuncLit bodies
	Defers       int `json:"defers"` // all defer statements

	DeferClose        int `json:"defer_close"`           // defer X.Close()
	DeferCloseClosure int `json:"defer_close_closure"`   // defer func(){ ... X.Close() ... }()
	DeferBodyClose    int `json:"defer_resp_body_close"` // defer X.Body.Close() / closure, X *http.Response (or untyped: field named Body)

	DeferUnlock        int `json:"defer_unlock"`              // defer X.Unlock() / X.RUnlock()
	DeferUnlockClosure int `json:"defer_unlock_closure"`      // defer func(){ ... X.Unlock() ... }()
	DeferUnlockSync    int `json:"defer_unlock_sync"`         // subset of the two above whose method is from package sync (typed files only)
	LockCalls          int `json:"lock_calls"`                // X.Lock() / X.RLock() calls
	LockNoDeferUnlock  int `json:"lock_without_defer_unlock"` // Lock/RLock with no deferred matching unlock on the same receiver in the same function

	DeferRollback      int `json:"defer_rollback"`        // defer X.Rollback() or closure containing X.Rollback()
	DeferRollbackSQLTx int `json:"defer_rollback_sql_tx"` // subset with X a *database/sql.Tx
	Commit             int `json:"commit_calls"`          // X.Commit() calls
	CommitSQLTx        int `json:"commit_calls_sql_tx"`   // subset with X a *database/sql.Tx

	AcqOsOpen   int `json:"acq_os_open"`    // os.Open / os.Create / os.OpenFile
	AcqSQLOpen  int `json:"acq_sql_open"`   // sql.Open / sql.OpenDB
	AcqSQLBegin int `json:"acq_sql_begin"`  // (*sql.DB|*sql.Conn).Begin/BeginTx (untyped: X.Begin()/X.BeginTx())
	AcqNetDial  int `json:"acq_net_dial"`   // net.Dial / DialTimeout / DialTCP / DialUDP / DialUnix / (*net.Dialer).Dial[Context]
	AcqHTTP     int `json:"acq_http"`       // http.Get/Head/Post/PostForm, (*http.Client).Do/Get/Head/Post/PostForm
	RespBodyUse int `json:"resp_body_refs"` // X.Body selections with X *http.Response (typed files only)

	DeferInLoop        int `json:"defer_in_loop"`                     // defer lexically inside a for/range of the same function
	DeferCaptureReassn int `json:"defer_closure_captures_reassigned"` // deferred closure reads a local that is assigned after the defer
	DeferNamedResult   int `json:"defer_closure_writes_named_result"` // deferred closure assigns a named result of its function
}

func (c *Counts) add(o *Counts) {
	a, b := toMap(c), toMap(o)
	for k, v := range b {
		a[k] += v
	}
	data, _ := json.Marshal(a)
	*c = Counts{}
	json.Unmarshal(data, c)
}

func toMap(c *Counts) map[string]int {
	data, _ := json.Marshal(c)
	m := map[string]int{}
	json.Unmarshal(data, &m)
	return m
}

type Output struct {
	Dir       string            `json:"dir"`
	Packages  int               `json:"packages"`
	LoadErrs  []string          `json:"load_errors"`
	Totals    Counts            `json:"totals"`
	ByPackage map[string]Counts `json:"by_package,omitempty"`
	// Sites lists file:line (relative to -dir) for the less common patterns, with -sites
	Sites map[string][]string `json:"sites,omitempty"`
}

func main() {
	dir := flag.String("dir", ".", "module root")
	perPkg := flag.Bool("per-package", false, "also report counts per package")
	withSites := flag.Bool("sites", false, "also list file:line of the less common patterns")
	flag.Parse()
	abs, _ := filepath.Abs(*dir)
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes |
			packages.NeedTypesInfo | packages.NeedCompiledGoFiles,
		Dir: abs, Tests: false,
		Env: append(os.Environ(), "CGO_ENABLED=0"),
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	out := Output{Dir: abs, LoadErrs: []string{}, ByPackage: map[string]Counts{}, Sites: map[string][]string{}}
	sites := out.Sites
	seen := map[string]bool{}
	for _, p := range pkgs {
		out.Packages++
		for _, e := range p.Errors {
			out.LoadErrs = append(out.LoadErrs, e.Error())
		}
		var pc Counts
		for i, f := range p.Syntax {
			name := p.Fset.File(f.Pos()).Name()
			if i < len(p.CompiledGoFiles) {
				name = p.CompiledGoFiles[i]
			}
			if skipFile(name) || seen[name] || ast.IsGenerated(f) {
				continue
			}
			seen[name] = true
			s := &scan{fset: p.Fset, info: p.TypesInfo, sites: sites, root: abs}
			s.file(f)
			s.c.Files++
			s.c.LOC = countLOC(name)
			pc.add(&s.c)
		}
		// build-excluded files (other GOOS/GOARCH): parse and scan without types
		for _, name := range p.IgnoredFiles {
			if skipFile(name) || seen[name] || !strings.HasSuffix(name, ".go") {
				continue
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, name, nil, parser.ParseComments)
			if err != nil || ast.IsGenerated(f) || buildIgnore(f) {
				continue
			}
			seen[name] = true
			s := &scan{fset: fset, sites: sites, root: abs}
			s.file(f)
			s.c.Files++
			s.c.FilesUntyped++
			s.c.LOC = countLOC(name)
			pc.add(&s.c)
		}
		out.Totals.add(&pc)
		if *perPkg {
			out.ByPackage[p.PkgPath] = pc
		}
	}
	if !*perPkg {
		out.ByPackage = nil
	}
	if !*withSites {
		out.Sites = nil
	} else {
		for _, v := range out.Sites {
			sort.Strings(v)
		}
	}
	sort.Strings(out.LoadErrs)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.Encode(out)
}

func skipFile(name string) bool {
	if strings.HasSuffix(name, "_test.go") {
		return true
	}
	sl := filepath.ToSlash(name)
	return strings.Contains(sl, "/vendor/") || strings.Contains(sl, "/testdata/")
}

func buildIgnore(f *ast.File) bool {
	for _, cg := range f.Comments {
		if cg.Pos() > f.Package {
			break
		}
		for _, c := range cg.List {
			if constraint.IsGoBuild(c.Text) {
				if x, err := constraint.Parse(c.Text); err == nil && !x.Eval(func(tag string) bool { return tag != "ignore" }) {
					return true
				}
			}
		}
	}
	return false
}

// countLOC counts lines holding at least one non-comment token.
func countLOC(name string) int {
	src, err := os.ReadFile(name)
	if err != nil {
		return 0
	}
	fset := token.NewFileSet()
	tf := fset.AddFile(name, -1, len(src))
	var s scanner.Scanner
	s.Init(tf, src, nil, 0) // comments skipped; automatic semicolons are reported but carry lit "\n"
	lines := map[int]bool{}
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.SEMICOLON && lit == "\n" {
			continue
		}
		lines[tf.Line(pos)] = true
		if tok == token.STRING && strings.HasPrefix(lit, "`") { // raw strings spanning lines
			for i := 1; i <= strings.Count(lit, "\n"); i++ {
				lines[tf.Line(pos)+i] = true
			}
		}
	}
	return len(lines)
}

type scan struct {
	fset *token.FileSet
	info  *types.Info // nil for untyped files
	c     Counts
	sites map[string][]string
	root  string
}

func (s *scan) hit(key string, pos token.Pos) {
	p := s.fset.Position(pos)
	rel, err := filepath.Rel(s.root, p.Filename)
	if err != nil {
		rel = p.Filename
	}
	s.sites[key] = append(s.sites[key], fmt.Sprintf("%s:%d", filepath.ToSlash(rel), p.Line))
}

func (s *scan) file(f *ast.File) {
	ast.Inspect(f, func(n ast.Node) bool {
		switch fn := n.(type) {
		case *ast.FuncDecl:
			if fn.Body != nil {
				s.function(fn.Type, fn.Body)
			}
		case *ast.FuncLit:
			s.function(fn.Type, fn.Body)
		case *ast.CallExpr:
			s.call(fn)
		case *ast.SelectorExpr:
			if fn.Sel.Name == "Body" && s.info != nil && isNamed(s.info.TypeOf(fn.X), "net/http", "Response") {
				s.c.RespBodyUse++
			}
		}
		return true
	})
}

// --- helpers on call expressions ---

func methodCall(e ast.Expr) (recv ast.Expr, name string, ok bool) {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return nil, "", false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return nil, "", false
	}
	return sel.X, sel.Sel.Name, true
}

func deref(t types.Type) types.Type {
	if p, ok := t.(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}

func isNamed(t types.Type, pkg, name string) bool {
	if t == nil {
		return false
	}
	n, ok := types.Unalias(deref(t)).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == pkg && n.Obj().Name() == name
}

// calleeFunc returns the *types.Func a call statically refers to (typed files).
func (s *scan) calleeFunc(call *ast.CallExpr) *types.Func {
	if s.info == nil {
		return nil
	}
	var id *ast.Ident
	switch f := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	default:
		return nil
	}
	fn, _ := s.info.Uses[id].(*types.Func)
	return fn
}

func funcKey(fn *types.Func) string {
	if fn.Pkg() == nil {
		return fn.Name()
	}
	sig := fn.Type().(*types.Signature)
	if r := sig.Recv(); r != nil {
		t := deref(r.Type())
		if n, ok := types.Unalias(t).(*types.Named); ok {
			return fn.Pkg().Path() + ".(" + n.Obj().Name() + ")." + fn.Name()
		}
		return fn.Pkg().Path() + ".(?)." + fn.Name()
	}
	return fn.Pkg().Path() + "." + fn.Name()
}

func (s *scan) methodPkg(call *ast.CallExpr) string {
	if fn := s.calleeFunc(call); fn != nil && fn.Pkg() != nil {
		return fn.Pkg().Path()
	}
	return ""
}

func (s *scan) isSQLTx(recv ast.Expr) bool {
	return s.info != nil && isNamed(s.info.TypeOf(recv), "database/sql", "Tx")
}

func (s *scan) call(call *ast.CallExpr) {
	fn := s.calleeFunc(call)
	recv, name, isSel := methodCall(call)
	if fn != nil {
		switch funcKey(fn) {
		case "os.Open", "os.Create", "os.OpenFile":
			s.c.AcqOsOpen++
		case "database/sql.Open", "database/sql.OpenDB":
			s.c.AcqSQLOpen++
		case "database/sql.(DB).Begin", "database/sql.(DB).BeginTx", "database/sql.(Conn).BeginTx":
			s.c.AcqSQLBegin++
			s.hit("acq_sql_begin", call.Pos())
		case "net.Dial", "net.DialTimeout", "net.DialTCP", "net.DialUDP", "net.DialUnix", "net.DialIP",
			"net.(Dialer).Dial", "net.(Dialer).DialContext":
			s.c.AcqNetDial++
		case "net/http.Get", "net/http.Head", "net/http.Post", "net/http.PostForm",
			"net/http.(Client).Do", "net/http.(Client).Get", "net/http.(Client).Head", "net/http.(Client).Post", "net/http.(Client).PostForm":
			s.c.AcqHTTP++
		}
	} else if isSel && s.info == nil {
		// untyped fallback: package-qualified names and method names
		pkg := ""
		if id, ok := recv.(*ast.Ident); ok {
			pkg = id.Name
		}
		switch {
		case pkg == "os" && (name == "Open" || name == "Create" || name == "OpenFile"):
			s.c.AcqOsOpen++
		case pkg == "sql" && (name == "Open" || name == "OpenDB"):
			s.c.AcqSQLOpen++
		case pkg != "sql" && (name == "Begin" || name == "BeginTx"):
			s.c.AcqSQLBegin++
		case pkg == "net" && strings.HasPrefix(name, "Dial"):
			s.c.AcqNetDial++
		case pkg == "http" && (name == "Get" || name == "Head" || name == "Post" || name == "PostForm"):
			s.c.AcqHTTP++
		}
	}
	if isSel && len(call.Args) == 0 {
		switch name {
		case "Lock", "RLock":
			s.c.LockCalls++
		case "Commit":
			s.c.Commit++
			if s.isSQLTx(recv) {
				s.c.CommitSQLTx++
				s.hit("commit_calls_sql_tx", call.Pos())
			}
		}
	}
}

// --- per-function analysis ---

type lockSite struct {
	pos  token.Pos
	recv string
	kind string // Lock | RLock
}

func (s *scan) function(ft *ast.FuncType, body *ast.BlockStmt) {
	s.c.Funcs++
	// named results
	named := map[types.Object]bool{}
	namedNames := map[string]bool{}
	if ft.Results != nil {
		for _, fld := range ft.Results.List {
			for _, id := range fld.Names {
				if id.Name == "_" {
					continue
				}
				namedNames[id.Name] = true
				if s.info != nil {
					if o := s.info.Defs[id]; o != nil {
						named[o] = true
					}
				}
			}
		}
	}
	var locks []lockSite
	deferredUnlock := map[string]bool{} // "Unlock:recv" / "RUnlock:recv"
	type assignSite struct {
		pos  token.Pos
		obj  types.Object
		name string
	}
	var assigns []assignSite // assignments in this function, outside nested closures
	var defers []*ast.DeferStmt
	loopDepth := 0

	recordAssign := func(lhs ast.Expr, pos token.Pos) {
		id, ok := ast.Unparen(lhs).(*ast.Ident)
		if !ok || id.Name == "_" {
			return
		}
		var o types.Object
		if s.info != nil {
			o = s.info.Uses[id]
			if o == nil {
				o = s.info.Defs[id]
			}
		}
		assigns = append(assigns, assignSite{pos, o, id.Name})
	}

	// walk the body without descending into nested func literals (they are their own functions),
	// except that a deferred closure's unlock counts for this function.
	var walk func(n ast.Node)
	walk = func(n ast.Node) {
		ast.Inspect(n, func(m ast.Node) bool {
			switch x := m.(type) {
			case *ast.FuncLit:
				return false
			case *ast.ForStmt:
				if x.Init != nil {
					walk(x.Init)
				}
				if x.Cond != nil {
					walk(x.Cond)
				}
				loopDepth++
				if x.Post != nil {
					walk(x.Post)
				}
				walk(x.Body)
				loopDepth--
				return false
			case *ast.RangeStmt:
				walk(x.X)
				if x.Tok == token.ASSIGN {
					if x.Key != nil {
						recordAssign(x.Key, x.Pos())
					}
					if x.Value != nil {
						recordAssign(x.Value, x.Pos())
					}
				}
				loopDepth++
				walk(x.Body)
				loopDepth--
				return false
			case *ast.AssignStmt:
				if x.Tok != token.DEFINE {
					for _, l := range x.Lhs {
						recordAssign(l, x.Pos())
					}
				} else if s.info != nil {
					// := may reassign already-declared variables
					for _, l := range x.Lhs {
						if id, ok := l.(*ast.Ident); ok && s.info.Defs[id] == nil && s.info.Uses[id] != nil {
							recordAssign(l, x.Pos())
						}
					}
				}
			case *ast.IncDecStmt:
				recordAssign(x.X, x.Pos())
			case *ast.CallExpr:
				if recv, name, ok := methodCall(x); ok && len(x.Args) == 0 && (name == "Lock" || name == "RLock") {
					locks = append(locks, lockSite{x.Pos(), types.ExprString(recv), name})
				}
			case *ast.DeferStmt:
				s.c.Defers++
				defers = append(defers, x)
				if loopDepth > 0 {
					s.c.DeferInLoop++
					s.hit("defer_in_loop", x.Pos())
				}
				s.deferStmt(x, deferredUnlock)
				// walk the call's arguments (not a closure body)
				for _, a := range x.Call.Args {
					walk(a)
				}
				if _, ok := x.Call.Fun.(*ast.FuncLit); !ok {
					walk(x.Call.Fun)
				}
				return false
			}
			return true
		})
	}
	walk(body)

	for _, l := range locks {
		want := "Unlock:" + l.recv
		if l.kind == "RLock" {
			want = "RUnlock:" + l.recv
		}
		if !deferredUnlock[want] {
			s.c.LockNoDeferUnlock++
			s.hit("lock_without_defer_unlock", l.pos)
		}
	}

	// deferred closures: captured-and-reassigned locals, named-result writes
	for _, d := range defers {
		lit, ok := d.Call.Fun.(*ast.FuncLit)
		if !ok {
			continue
		}
		reads := map[types.Object]bool{}
		readNames := map[string]bool{}
		writesNamed := false
		local := map[string]bool{} // untyped: names declared inside the closure
		ast.Inspect(lit.Body, func(m ast.Node) bool {
			switch x := m.(type) {
			case *ast.Ident:
				if s.info != nil {
					if o, ok := s.info.Uses[x].(*types.Var); ok && !o.IsField() && o.Parent() != nil &&
						o.Pos() < lit.Pos() && o.Pos() >= body.Pos()-1 {
						reads[o] = true
					} else if o, ok := s.info.Uses[x].(*types.Var); ok && named[o] {
						reads[o] = true
					}
				} else {
					readNames[x.Name] = true
				}
			case *ast.AssignStmt:
				for _, l := range x.Lhs {
					id, ok := ast.Unparen(l).(*ast.Ident)
					if !ok {
						continue
					}
					if x.Tok == token.DEFINE {
						local[id.Name] = true
						continue
					}
					if s.info != nil {
						if named[s.info.Uses[id]] {
							writesNamed = true
						}
					} else if namedNames[id.Name] && !local[id.Name] {
						writesNamed = true
					}
				}
			}
			return true
		})
		// params of the outer function are also captured locals: include objects declared in ft
		if s.info != nil {
			ast.Inspect(lit.Body, func(m ast.Node) bool {
				if id, ok := m.(*ast.Ident); ok {
					if o, ok := s.info.Uses[id].(*types.Var); ok && !o.IsField() && o.Pos() >= ft.Pos() && o.Pos() < body.Pos() {
						reads[o] = true
					}
				}
				return true
			})
		}
		captureReassigned := false
		for _, a := range assigns {
			if a.pos <= d.Pos() {
				continue
			}
			if s.info != nil {
				if a.obj != nil && reads[a.obj] {
					captureReassigned = true
				}
			} else if readNames[a.name] && !local[a.name] {
				captureReassigned = true
			}
		}
		if captureReassigned {
			s.c.DeferCaptureReassn++
			s.hit("defer_closure_captures_reassigned", d.Pos())
		}
		if writesNamed {
			s.c.DeferNamedResult++
			s.hit("defer_closure_writes_named_result", d.Pos())
		}
	}
}

func (s *scan) deferStmt(d *ast.DeferStmt, deferredUnlock map[string]bool) {
	call := d.Call
	if recv, name, ok := methodCall(call); ok {
		s.classifyDeferred(call, recv, name, false, deferredUnlock)
		return
	}
	lit, ok := call.Fun.(*ast.FuncLit)
	if !ok {
		return
	}
	// closure: count each pattern at most once per defer
	seen := map[string]bool{}
	ast.Inspect(lit.Body, func(m ast.Node) bool {
		if _, ok := m.(*ast.FuncLit); ok {
			return false
		}
		c, ok := m.(*ast.CallExpr)
		if !ok {
			return true
		}
		if recv, name, ok := methodCall(c); ok {
			key := name
			if name == "Close" && isBody(recv) {
				key = "BodyClose"
			}
			if name == "Unlock" || name == "RUnlock" {
				deferredUnlock[name+":"+types.ExprString(recv)] = true
			}
			if !seen[key] {
				seen[key] = true
				s.classifyDeferred(c, recv, name, true, nil)
			}
		}
		return true
	})
}

func isBody(recv ast.Expr) bool {
	sel, ok := ast.Unparen(recv).(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Body"
}

func (s *scan) classifyDeferred(call *ast.CallExpr, recv ast.Expr, name string, closure bool, deferredUnlock map[string]bool) {
	switch name {
	case "Close":
		if closure {
			s.c.DeferCloseClosure++
		} else {
			s.c.DeferClose++
		}
		if sel, ok := ast.Unparen(recv).(*ast.SelectorExpr); ok && sel.Sel.Name == "Body" {
			if s.info == nil || isNamed(s.info.TypeOf(sel.X), "net/http", "Response") {
				s.c.DeferBodyClose++
			}
		}
	case "Unlock", "RUnlock":
		if closure {
			s.c.DeferUnlockClosure++
		} else {
			s.c.DeferUnlock++
		}
		if deferredUnlock != nil {
			deferredUnlock[name+":"+types.ExprString(recv)] = true
		}
		if s.methodPkg(call) == "sync" {
			s.c.DeferUnlockSync++
		}
	case "Rollback":
		s.c.DeferRollback++
		s.hit("defer_rollback", call.Pos())
		if s.isSQLTx(recv) {
			s.c.DeferRollbackSQLTx++
		}
	}
}

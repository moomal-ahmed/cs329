package analysis

// Rust generation for mutex-protected structs (the lock analysis' MUTEX_INNER plan) and for
// the goroutine + sync.WaitGroup fork/join pattern.
//
//   type Counter struct { mu sync.Mutex; hits int; label string }   // hits guarded, label init-only
//     =>  struct Counter { inner: Mutex<CounterInner>, label: String }
//         struct CounterInner { hits: i64 }
//   c.mu.Lock(); defer c.mu.Unlock(); c.hits++
//     =>  let mut __g1 = c.inner.lock().unwrap_or_else(|e| e.into_inner()); __g1.hits += 1;
//   c.mu.Unlock()                       =>  drop(__g1);
//   c.applyLocked(v)  (LOCKED_HELPER)    =>  c.apply_locked(&mut *__g1, v)   // fn apply_locked(&self, __g: &mut CounterInner, ..)
//   var wg sync.WaitGroup; for ... { wg.Add(1); go func() { defer wg.Done(); body }() }; wg.Wait()
//     =>  std::thread::scope(|__s| { for ... { __s.spawn(move || { body }); } });
//
// The guard is the only way to reach the guarded fields, so a translation that compiles also
// respects the guarded-by relation the analysis inferred. Poisoning is ignored
// (unwrap_or_else(|e| e.into_inner())) because a Go mutex is simply unlocked by a deferred
// Unlock during a panic and stays usable.

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

type guardInfo struct {
	name     string
	deferred bool
	depth    int
	helper   bool
}

type lockGen struct {
	reports    map[string]*LockReport // struct type name (this package) -> report
	globals    map[string]*LockReport // package-level mutex name -> report
	guards     map[string]*guardInfo  // receiver key ("self", "c", "global:mu") -> live guard
	scopeOpen  bool
	scopeDepth int
	wg         *types.Var
	n          int
}

func newLockGen(locks []*LockReport, pkgPath string) *lockGen {
	lg := &lockGen{reports: map[string]*LockReport{}, globals: map[string]*LockReport{}, guards: map[string]*guardInfo{}}
	for _, lr := range locks {
		if lr.Package != pkgPath {
			continue
		}
		if strings.HasPrefix(lr.Type, "var ") {
			lg.globals[strings.TrimPrefix(lr.Type, "var ")] = lr
		} else {
			lg.reports[lr.Type] = lr
		}
	}
	return lg
}

// lockReportOf returns the lock report of the struct type t (or *t) in this package.
func (g *gen) lockReportOf(t types.Type) *LockReport {
	if g.lk == nil || t == nil {
		return nil
	}
	n := namedOf(t)
	if n == nil || n.Obj().Pkg() != g.pkg.Types {
		return nil
	}
	return g.lk.reports[n.Obj().Name()]
}

func guardedField(lr *LockReport, f string) bool {
	for _, x := range lr.Fields {
		if x.Field == f {
			return x.Status == "guarded"
		}
	}
	return false
}

func isMutexField(lr *LockReport, f string) bool {
	for _, m := range lr.Mutexes {
		if m == f {
			return true
		}
	}
	return false
}

// lockStructDecl emits the Rust layout for a struct with a mutex.
func (g *gen) lockStructDecl(s *ast.TypeSpec) (string, bool) {
	obj := g.info.Defs[s.Name]
	if obj == nil {
		return "", false
	}
	lr := g.lockReportOf(obj.Type())
	if lr == nil {
		return "", false
	}
	if lr.Category == "C" {
		return "", false
	}
	st := obj.Type().Underlying().(*types.Struct)
	if len(lr.Mutexes) != 1 {
		g.fail(s, "struct %s with %d mutexes (one supported)", s.Name.Name, len(lr.Mutexes))
	}
	lockT := "Mutex"
	if lr.RW {
		lockT = "RwLock"
	}
	sn := camel(s.Name.Name)
	var outer, inner []string
	outer = append(outer, fmt.Sprintf("    inner: %s<%sInner>,", lockT, sn))
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		if isMutexField(lr, f.Name()) {
			continue
		}
		line := fmt.Sprintf("    %s: %s,", local(f.Name()), g.rtype(f.Type(), s))
		if guardedField(lr, f.Name()) {
			inner = append(inner, line)
			continue
		}
		for _, fg := range lr.Fields {
			if fg.Field == f.Name() && fg.Status == "unguarded-written" {
				g.fail(s, "field %s.%s is written without the lock (EXCLUSIVE_FIELD is not generated)", s.Name.Name, f.Name())
			}
		}
		outer = append(outer, line)
	}
	g.forms = append(g.forms, fmt.Sprintf("struct %s: MUTEX_INNER (%s<%sInner>)", s.Name.Name, lockT, sn))
	return fmt.Sprintf("struct %s {\n%s\n}\nstruct %sInner {\n%s\n}\n", sn, strings.Join(outer, "\n"), sn, strings.Join(inner, "\n")), true
}

// lockStructLit renders a composite literal of a struct with a mutex.
func (g *gen) lockStructLit(lr *LockReport, sn string, cl *ast.CompositeLit, out *[]string) string {
	st := g.info.TypeOf(cl).Underlying().(*types.Struct)
	vals := map[string]string{}
	for i, el := range cl.Elts {
		var name string
		var ve ast.Expr
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			name, ve = kv.Key.(*ast.Ident).Name, kv.Value
		} else {
			name, ve = st.Field(i).Name(), el
		}
		vals[name] = g.expr(ve, out)
	}
	lockT := "Mutex"
	if lr.RW {
		lockT = "RwLock"
	}
	var outer, inner []string
	for j := 0; j < st.NumFields(); j++ {
		f := st.Field(j)
		if isMutexField(lr, f.Name()) {
			continue
		}
		v, ok := vals[f.Name()]
		if !ok {
			v = g.zero(f.Type(), cl)
		}
		p := fmt.Sprintf("%s: %s", local(f.Name()), v)
		if guardedField(lr, f.Name()) {
			inner = append(inner, p)
		} else {
			outer = append(outer, p)
		}
	}
	all := append([]string{fmt.Sprintf("inner: %s::new(%sInner { %s })", lockT, sn, strings.Join(inner, ", "))}, outer...)
	return fmt.Sprintf("%s { %s }", sn, strings.Join(all, ", "))
}

// recvKey: the key of the object a selector's base refers to ("self", a local, or "").
func (g *gen) recvKey(e ast.Expr) string {
	if v := g.varOfIdent(e); v != nil {
		if g.isGlobal(v) {
			return "global:" + v.Name()
		}
		if vi := g.vars[v]; vi != nil {
			return vi.rust
		}
	}
	return ""
}

// lockField translates an access to a guarded field through the live guard.
func (g *gen) lockField(x *ast.SelectorExpr) (string, bool) {
	lr := g.lockReportOf(g.info.TypeOf(x.X))
	if lr == nil || !guardedField(lr, x.Sel.Name) {
		return "", false
	}
	key := g.recvKey(x.X)
	gi := g.lk.guards[key]
	if gi == nil {
		g.fail(x, "guarded field %s accessed without holding its lock", types.ExprString(x))
		return "()", true
	}
	return gi.name + "." + local(x.Sel.Name), true
}

// mutexSel recognizes X.mu.Op() / mu.Op() (global): returns the receiver key and the op.
func (g *gen) mutexSel(c *ast.CallExpr) (key string, op string, rw bool, ok bool) {
	sel, ok1 := c.Fun.(*ast.SelectorExpr)
	if !ok1 {
		return
	}
	t := g.info.TypeOf(sel.X)
	isM, isRW := isMutexType(t)
	if !isM {
		return
	}
	switch base := ast.Unparen(sel.X).(type) {
	case *ast.SelectorExpr: // c.mu
		lr := g.lockReportOf(g.info.TypeOf(base.X))
		if lr == nil {
			return
		}
		return g.recvKey(base.X), sel.Sel.Name, isRW, true
	case *ast.Ident: // global mu
		if v := g.varOfIdent(base); v != nil && g.isGlobal(v) {
			return "global:" + v.Name(), sel.Sel.Name, isRW, true
		}
	}
	return
}

func (g *gen) isWaitGroup(t types.Type) bool {
	n := namedOf(t)
	return n != nil && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "sync" && n.Obj().Name() == "WaitGroup"
}

func (g *gen) wgCall(c *ast.CallExpr) (string, bool) {
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	if t := g.info.TypeOf(sel.X); t != nil && g.isWaitGroup(t) {
		return sel.Sel.Name, true
	}
	if t := g.info.TypeOf(sel.X); t != nil {
		if p, ok := t.(*types.Pointer); ok && g.isWaitGroup(p.Elem()) {
			return sel.Sel.Name, true
		}
	}
	return "", false
}

// lockStmt handles statements that involve mutexes, WaitGroups, goroutines, append and range.
func (g *gen) lockStmt(s ast.Stmt, out *[]string) bool {
	if g.lk == nil {
		return false
	}
	emit := func(f string, a ...any) { *out = append(*out, fmt.Sprintf(f, a...)) }
	switch x := s.(type) {
	case *ast.ExprStmt:
		c, ok := x.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		if key, op, rw, ok := g.mutexSel(c); ok {
			switch op {
			case "Lock", "RLock":
				g.lk.n++
				name := fmt.Sprintf("__g%d", g.lk.n)
				target := ""
				if strings.HasPrefix(key, "global:") {
					target = strings.ToUpper(strings.TrimPrefix(key, "global:"))
				} else {
					target = key + ".inner"
				}
				acq := "lock()"
				if rw {
					acq = "write()"
					if op == "RLock" {
						acq = "read()"
					}
				}
				emit("let mut %s = %s.%s.unwrap_or_else(|e| e.into_inner());", name, target, acq)
				g.lk.guards[key] = &guardInfo{name: name, depth: g.nested + g.inIf + g.inLoop}
			case "Unlock", "RUnlock":
				gi := g.lk.guards[key]
				if gi == nil {
					g.fail(x, "Unlock without a guard in this function")
					return true
				}
				emit("drop(%s);", gi.name)
				delete(g.lk.guards, key)
			default:
				g.fail(x, "mutex method %s", op)
			}
			return true
		}
		if op, ok := g.wgCall(c); ok {
			switch op {
			case "Add", "Done":
				// fork/join is structural in Rust: nothing to emit
			case "Wait":
				if !g.lk.scopeOpen || g.lk.scopeDepth != g.nested+g.inIf+g.inLoop {
					g.fail(x, "wg.Wait() not at the level of its WaitGroup declaration")
					return true
				}
				emit("});")
				g.lk.scopeOpen = false
			default:
				g.fail(x, "WaitGroup.%s", op)
			}
			return true
		}
	case *ast.DeferStmt:
		if key, op, _, ok := g.mutexSel(x.Call); ok && (op == "Unlock" || op == "RUnlock") {
			gi := g.lk.guards[key]
			if gi == nil || gi.depth != 0 {
				g.fail(x, "deferred Unlock of a lock taken inside a block (not generated)")
				return true
			}
			gi.deferred = true // the guard lives to the end of the function, like the deferred Unlock
			g.forms = append(g.forms, fmt.Sprintf("line %d: SCOPE_GUARD (deferred unlock)", g.line(x)))
			return true
		}
		if op, ok := g.wgCall(x.Call); ok && op == "Done" {
			return true
		}
	case *ast.DeclStmt:
		gd := x.Decl.(*ast.GenDecl)
		if len(gd.Specs) == 1 {
			if vs, ok := gd.Specs[0].(*ast.ValueSpec); ok && len(vs.Names) == 1 {
				v := g.info.Defs[vs.Names[0]].(*types.Var)
				if g.isWaitGroup(v.Type()) {
					if g.lk.scopeOpen {
						g.fail(x, "nested WaitGroups")
						return true
					}
					g.lk.scopeOpen, g.lk.scopeDepth, g.lk.wg = true, g.nested+g.inIf+g.inLoop, v
					emit("std::thread::scope(|__s| {")
					g.forms = append(g.forms, fmt.Sprintf("line %d: THREAD_SCOPE (WaitGroup fork/join)", g.line(x)))
					return true
				}
			}
		}
	case *ast.GoStmt:
		lit, ok := x.Call.Fun.(*ast.FuncLit)
		if !ok {
			g.fail(x, "go statement other than go func(...){...}(...)")
			return true
		}
		if !g.lk.scopeOpen {
			g.fail(x, "goroutine without a WaitGroup join")
			return true
		}
		// clone captured strings/slices so each goroutine owns its copy (Go copies them too)
		emit("{")
		seen := map[*types.Var]bool{}
		ast.Inspect(lit.Body, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			v, ok := g.info.Uses[id].(*types.Var)
			if !ok || seen[v] || g.isGlobal(v) || v.Pos() >= lit.Pos() && v.Pos() < lit.End() {
				return true
			}
			seen[v] = true
			if vi := g.vars[v]; vi != nil {
				rt := g.rtype(v.Type(), id)
				if rt == "String" || strings.HasPrefix(rt, "Vec<") {
					emit("let %s = %s.clone();", vi.rust, vi.rust)
				}
			}
			return true
		})
		// arguments are evaluated at the go statement, then moved into the goroutine
		if len(x.Call.Args) > 0 {
			sig := g.info.TypeOf(lit).(*types.Signature)
			for i, a := range x.Call.Args {
				pv := sig.Params().At(i)
				vi := g.vars[pv]
				if vi == nil {
					vi = &varInfo{rust: local(pv.Name())}
					g.vars[pv] = vi
				}
				vi.cell = false
				emit("let mut %s = %s;", vi.rust, g.expr(a, out))
			}
		}
		saved := g.lk.guards
		g.lk.guards = map[string]*guardInfo{}
		var body []string
		g.inGo++
		g.stmts(lit.Body.List, &body)
		g.inGo--
		g.lk.guards = saved
		emit("__s.spawn(move || {")
		*out = append(*out, body...)
		emit("});")
		emit("}")
		return true
	case *ast.AssignStmt:
		// X = append(X, v)  =>  X.push(v)
		if len(x.Lhs) == 1 && len(x.Rhs) == 1 && x.Tok == token.ASSIGN {
			if c, ok := x.Rhs[0].(*ast.CallExpr); ok {
				if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "append" && len(c.Args) == 2 && c.Ellipsis == token.NoPos {
					if types.ExprString(c.Args[0]) == types.ExprString(x.Lhs[0]) {
						emit("%s.push(%s);", g.lvalue(x.Lhs[0]), g.expr(c.Args[1], out))
						return true
					}
				}
			}
			// X = nil for a slice
			if id, ok := x.Rhs[0].(*ast.Ident); ok && id.Name == "nil" {
				if _, ok := g.info.TypeOf(x.Lhs[0]).Underlying().(*types.Slice); ok {
					emit("%s = Vec::new();", g.lvalue(x.Lhs[0]))
					return true
				}
			}
		}
	case *ast.RangeStmt:
		if _, ok := g.info.TypeOf(x.X).Underlying().(*types.Slice); !ok {
			return false // maps and integers: gen.rangeStmt
		}
		g.tmp++
		lbl, cont := fmt.Sprintf("'loop%d", g.tmp), fmt.Sprintf("'iter%d", g.tmp)
		ki, vi := "_", "_"
		bindV := func(e ast.Expr) string {
			id, ok := e.(*ast.Ident)
			if !ok || id.Name == "_" {
				return "_"
			}
			v, _ := g.info.Defs[id].(*types.Var)
			if v == nil {
				v, _ = g.info.Uses[id].(*types.Var)
			}
			if v == nil {
				return "_"
			}
			info := g.vars[v]
			if info == nil {
				info = &varInfo{rust: local(v.Name())}
				g.vars[v] = info
			}
			return info.rust
		}
		if x.Key != nil {
			ki = bindV(x.Key)
		}
		if x.Value != nil {
			vi = bindV(x.Value)
		}
		emit("{")
		emit("let __r = %s;", g.expr(x.X, out))
		emit("%s: for (__i, __x) in __r.into_iter().enumerate() {", lbl)
		if ki != "_" {
			emit("let mut %s = __i as i64;", ki)
		}
		if vi != "_" {
			emit("let mut %s = __x;", vi)
		}
		g.loops = append(g.loops, [2]string{lbl, cont})
		g.inLoop++
		emit("%s: {", cont)
		g.stmts(x.Body.List, out)
		emit("}")
		g.inLoop--
		g.loops = g.loops[:len(g.loops)-1]
		emit("}")
		emit("}")
		return true
	case *ast.ReturnStmt:
		if g.lk.scopeOpen {
			g.fail(x, "return inside a WaitGroup fork/join region")
			return true
		}
	}
	return false
}

// lockedHelperParam: when fd is a LOCKED_HELPER, the extra guard parameter and its key.
func (g *gen) lockedHelperParam(fd *ast.FuncDecl) string {
	if g.lk == nil || fd.Recv == nil {
		return ""
	}
	lr := g.lockReportOf(g.info.TypeOf(fd.Recv.List[0].Type))
	if lr == nil {
		return ""
	}
	fn := g.ssaFunc(fd)
	if fn == nil {
		return ""
	}
	name := g.a.fnName(fn)
	for _, h := range lr.Helpers {
		if h == name {
			g.lk.guards["self"] = &guardInfo{name: "__g", helper: true, deferred: true}
			g.forms = append(g.forms, fmt.Sprintf("%s: LOCKED_HELPER (takes the guard)", fd.Name.Name))
			return fmt.Sprintf("__g: &mut %sInner", camel(namedOf(g.info.TypeOf(fd.Recv.List[0].Type)).Obj().Name()))
		}
	}
	return ""
}

// helperGuardArg: the guard argument for a call to a LOCKED_HELPER method.
func (g *gen) helperGuardArg(c *ast.CallExpr, fobj *types.Func) (string, bool) {
	if g.lk == nil {
		return "", false
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	lr := g.lockReportOf(g.info.TypeOf(sel.X))
	if lr == nil {
		return "", false
	}
	fn := g.a.prog.FuncValue(fobj)
	if fn == nil {
		return "", false
	}
	name := g.a.fnName(fn)
	for _, h := range lr.Helpers {
		if h == name {
			gi := g.lk.guards[g.recvKey(sel.X)]
			if gi == nil {
				g.fail(c, "call to locked helper %s without holding the lock", fobj.Name())
				return "", true
			}
			return "&mut *" + gi.name, true
		}
	}
	return "", false
}

// goSprint renders fmt.Sprint(args...) with Go's spacing rule: a space between operands when
// neither side is a string.
func (g *gen) goSprint(c *ast.CallExpr, out *[]string) string {
	var ph []string
	var args []string
	isStr := func(e ast.Expr) bool {
		b, ok := g.info.TypeOf(e).Underlying().(*types.Basic)
		return ok && b.Info()&types.IsString != 0
	}
	for i, a := range c.Args {
		if i > 0 && !isStr(c.Args[i-1]) && !isStr(a) {
			ph = append(ph, " ")
		}
		ph = append(ph, "{}")
		args = append(args, g.expr(a, out))
	}
	return fmt.Sprintf("format!(%q, %s)", strings.Join(ph, ""), strings.Join(args, ", "))
}

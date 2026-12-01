package analysis

// Hybrid generation: RescFlow translates everything that touches a resource or a lock; the plain
// computation RescFlow has no model for is compiled by Rustygo (github.com/KarpelesLab/rustygo) and
// called through a byte-codec bridge.
//
//   - Call-site bridging: a call RescFlow cannot model (a standard-library function, a builtin it
//     does not translate) is routed to a generated Go shim when every argument and result has a
//     bridge type (int, bool, string, error, []string, []int) and the callee is pure computation:
//     no file/network/database I/O, no concurrency, no clocks or randomness (bridgeDenied).
//   - Function bridging: a plain helper of the program (no resource, lock, goroutine, channel or
//     package-level variable, bridge-typed signature, only pure callees) that RescFlow cannot
//     translate natively is compiled by Rustygo whole; its callers call the shim.
//   - Rustygo runs on macOS only for code that never reaches the kernel, which is exactly what
//     the purity rule admits. The Go side is emitted for GOOS=linux (Rustygo's syscall layer sits
//     on Rust std) and compiled natively.
//
// Values cross as bytes (rescflow_rt::rg on the Rust side, rgshim on the Go side), copied in and
// out of Rustygo's heap at the call, so no garbage-collected pointer is ever held by RescFlow code.
// Known semantic limit: error values cross as their message, so error identity (errors.Is against
// a sentinel) does not survive the bridge; functions comparing errors are not bridged.

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// HybridConfig selects hybrid generation; Rustygo == "" disables it.
type HybridConfig struct {
	Rustygo string // path to the rustygo binary
	GoRoot  string // standalone Go 1.26 root rustygo overlays
}

type bshim struct {
	id        int
	params    []string // bridge types of the arguments, in order
	results   []string // bridge types of the results
	call      string   // Go call expression over a0..an
	writeback []int    // argument indices whose slice is copied back after the call
	why       string   // what was bridged, for the report
}

type hybrid struct {
	cfg     HybridConfig
	shims   []*bshim
	bridged map[*types.Func]bool // program helpers compiled by Rustygo whole
	imports map[string]string    // import path -> alias in the shim file
	notes   []string
}

func newHybrid(cfg HybridConfig) *hybrid {
	return &hybrid{cfg: cfg, bridged: map[*types.Func]bool{}, imports: map[string]string{}}
}

// bridgeDenied: packages whose functions do I/O, start or synchronize goroutines, read clocks or
// randomness, or depend on process state. Calls into them never cross the bridge.
var bridgeDeniedPkgs = map[string]bool{
	"os": true, "os/exec": true, "os/signal": true, "os/user": true, "io": true, "io/ioutil": true, "io/fs": true,
	"bufio": true, "net": true, "net/http": true, "net/url": false, "syscall": true, "database/sql": true,
	"database/sql/driver": true, "log": true, "log/slog": true, "sync": true, "sync/atomic": true, "time": true,
	"math/rand": true, "math/rand/v2": true, "crypto/rand": true, "runtime": true, "context": true,
	"embed": true, "plugin": true, "unsafe": true, "reflect": true,
}

func bridgeDenied(f *types.Func) bool {
	if f == nil || f.Pkg() == nil {
		return false
	}
	p := f.Pkg().Path()
	if bridgeDeniedPkgs[p] || strings.HasPrefix(p, "net/") && p != "net/url" || strings.HasPrefix(p, "os/") {
		return true
	}
	n := f.Name()
	switch p {
	case "fmt":
		return strings.HasPrefix(n, "Print") || strings.HasPrefix(n, "Fprint") || n == "Scan" || n == "Scanf" ||
			n == "Scanln" || strings.HasPrefix(n, "Fscan")
	case "path/filepath":
		return strings.HasPrefix(n, "Walk") || n == "Glob" || n == "Abs" || n == "EvalSymlinks"
	case "errors":
		return n == "Is" || n == "As" || n == "Unwrap" // error identity does not cross the bridge
	}
	return false
}

// bridgeType: the bridge type of a Go type, or "" when it cannot cross.
func bridgeType(t types.Type) string {
	if t == nil {
		return ""
	}
	if isErrorType(t) {
		return "error"
	}
	if _, named := t.(*types.Named); named {
		return "" // named types (time.Duration, os.FileMode, ...) carry methods and identity
	}
	switch u := types.Unalias(t).(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Int, types.UntypedInt:
			return "int"
		case types.Bool, types.UntypedBool:
			return "bool"
		case types.String, types.UntypedString:
			return "string"
		}
	case *types.Slice:
		switch bridgeType(u.Elem()) {
		case "string":
			return "[]string"
		case "int":
			return "[]int"
		}
	}
	return ""
}

func bridgeRust(bt string) string {
	return map[string]string{"int": "i64", "bool": "bool", "string": "String", "[]string": "Vec<String>",
		"[]int": "Vec<i64>", "error": "go::Error"}[bt]
}

func bridgeGo(bt string) string { return bt }

// codec method names (identical on both sides)
func bridgeCodec(bt string) string {
	return map[string]string{"int": "Int", "bool": "Bool", "string": "String", "[]string": "Strings",
		"[]int": "Ints", "error": "Error"}[bt]
}

func resultTypes(t types.Type) ([]types.Type, bool) {
	switch tt := t.(type) {
	case nil:
		return nil, true
	case *types.Tuple:
		var out []types.Type
		for i := 0; i < tt.Len(); i++ {
			out = append(out, tt.At(i).Type())
		}
		return out, true
	}
	return []types.Type{t}, true
}

// ------------------------------------------------------------------ call-site bridging

// tryBridge routes call c to Rustygo if allowed; ok=false leaves the failure to the caller.
func (g *gen) tryBridge(c *ast.CallExpr, out *[]string) (string, bool) {
	h := g.hy
	if h == nil {
		return "", false
	}
	var callee string
	var fobj *types.Func
	var what string
	switch f := ast.Unparen(c.Fun).(type) {
	case *ast.Ident:
		if b, ok := g.info.Uses[f].(*types.Builtin); ok {
			switch b.Name() {
			case "append", "copy", "min", "max", "make":
			default:
				return "", false
			}
			callee, what = b.Name(), "builtin "+b.Name()
		} else if fn, ok := g.info.Uses[f].(*types.Func); ok && fn.Pkg() == g.pkg.Types && h.bridged[fn] {
			callee, fobj, what = f.Name, fn, "helper "+f.Name
		} else {
			return "", false
		}
	case *ast.SelectorExpr:
		id, ok := f.X.(*ast.Ident)
		if !ok {
			return "", false
		}
		pn, ok := g.info.Uses[id].(*types.PkgName)
		if !ok {
			return "", false // methods do not cross the bridge
		}
		fn, ok := g.info.Uses[f.Sel].(*types.Func)
		if !ok || bridgeDenied(fn) {
			return "", false
		}
		path := pn.Imported().Path()
		alias, ok := h.imports[path]
		if !ok {
			alias = fmt.Sprintf("rgp%d", len(h.imports))
			h.imports[path] = alias
		}
		callee, fobj, what = alias+"."+f.Sel.Name, fn, path+"."+f.Sel.Name
	default:
		return "", false
	}
	if fobj != nil {
		if sig, ok := fobj.Type().(*types.Signature); ok && sig.TypeParams().Len() > 0 {
			return "", false
		}
	}
	s := &bshim{id: len(h.shims) + 1, why: what}
	var goArgs, rsArgs []string
	for i, a := range c.Args {
		if i == 0 && callee == "make" {
			// make's first argument is a type: only []string / []int
			bt := bridgeType(g.info.TypeOf(c))
			if bt != "[]string" && bt != "[]int" {
				return "", false
			}
			goArgs = append(goArgs, bt)
			continue
		}
		at := g.info.TypeOf(a)
		if tv, ok := g.info.Types[a]; ok && tv.IsNil() {
			return "", false
		}
		bt := bridgeType(at)
		if bt == "" || isResource(at) {
			return "", false
		}
		k := len(s.params)
		s.params = append(s.params, bt)
		ga := fmt.Sprintf("a%d", k)
		if i == len(c.Args)-1 && c.Ellipsis != token.NoPos {
			ga += "..."
		}
		goArgs = append(goArgs, ga)
		if strings.HasPrefix(bt, "[]") {
			if id, ok := ast.Unparen(a).(*ast.Ident); ok {
				if v := g.varOfIdent(id); v != nil && !g.isGlobal(v) && g.vars[v] != nil && callee != "append" {
					s.writeback = append(s.writeback, k)
				}
			}
		}
	}
	rts, _ := resultTypes(g.info.TypeOf(c))
	if tup, ok := g.info.TypeOf(c).(*types.Tuple); ok && tup.Len() == 0 {
		rts = nil
	}
	for _, t := range rts {
		bt := bridgeType(t)
		if bt == "" {
			return "", false
		}
		s.results = append(s.results, bt)
	}
	// every type checked: only now translate the arguments (which may emit statements)
	for i, a := range c.Args {
		if i == 0 && callee == "make" {
			continue
		}
		rsArgs = append(rsArgs, g.expr(a, out))
	}
	s.call = fmt.Sprintf("%s(%s)", callee, strings.Join(goArgs, ", "))
	h.shims = append(h.shims, s)
	g.forms = append(g.forms, fmt.Sprintf("line %d: RUSTYGO_BRIDGE (%s)", g.line(c), what))
	callRs := fmt.Sprintf("rgb::shim_%d(%s)", s.id, strings.Join(rsArgs, ", "))
	if len(s.writeback) == 0 {
		return callRs, true
	}
	// slices the callee may have changed in place are copied back into the caller's variable
	var ws, assigns []string
	for j, k := range s.writeback {
		w := fmt.Sprintf("__w%d", j)
		ws = append(ws, w)
		idx := 0
		for i, a := range c.Args {
			if bt := bridgeType(g.info.TypeOf(a)); bt != "" {
				if idx == k {
					assigns = append(assigns, fmt.Sprintf("%s = %s;", g.lvalue(c.Args[i]), w))
				}
				idx++
			}
		}
	}
	return fmt.Sprintf("{ let (__r, %s) = %s; %s __r }", strings.Join(ws, ", "), callRs, strings.Join(assigns, " ")), true
}


// ------------------------------------------------------------------ function bridging

// bridgeable reports whether helper fd may be compiled by Rustygo whole (purity and signature).
func (g *gen) bridgeableHelper(fd *ast.FuncDecl, ok map[*types.Func]bool) bool {
	if fd.Recv != nil || fd.Body == nil || fd.Name.Name == "main" || fd.Name.Name == "init" {
		return false
	}
	obj, _ := g.info.Defs[fd.Name].(*types.Func)
	if obj == nil {
		return false
	}
	sig := obj.Type().(*types.Signature)
	if sig.TypeParams().Len() > 0 || sig.Variadic() {
		return false
	}
	for _, tup := range []*types.Tuple{sig.Params(), sig.Results()} {
		for i := 0; i < tup.Len(); i++ {
			if bridgeType(tup.At(i).Type()) == "" {
				return false
			}
		}
	}
	pure := true
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if !pure {
			return false
		}
		switch x := n.(type) {
		case *ast.GoStmt, *ast.DeferStmt, *ast.SendStmt, *ast.SelectStmt:
			pure = false
		case *ast.UnaryExpr:
			if x.Op == token.ARROW {
				pure = false
			}
		case *ast.Ident:
			if v, isVar := g.info.Uses[x].(*types.Var); isVar && v.Parent() == g.pkg.Types.Scope() {
				pure = false // package-level state lives on the RescFlow side
			}
			if t := g.info.TypeOf(x); t != nil {
				if isResource(t) || g.isWaitGroup(t) {
					pure = false
				}
				if m, _ := isMutexType(t); m {
					pure = false
				}
				if _, ch := types.Unalias(t).Underlying().(*types.Chan); ch {
					pure = false
				}
			}
		case *ast.SelectorExpr:
			if v, isVar := g.info.Uses[x.Sel].(*types.Var); isVar && !v.IsField() && v.Pkg() != g.pkg.Types {
				pure = false // another package's variable (io.EOF, os.Args, ...)
			}
		case *ast.CallExpr:
			fn := g.calleeFunc(x)
			if fn == nil {
				return true // builtins, conversions, func values: checked through their operands
			}
			if fn.Pkg() == g.pkg.Types {
				if !ok[fn] && fn != obj {
					pure = false
				}
			} else if bridgeDenied(fn) {
				pure = false
			} else if s, isSig := fn.Type().(*types.Signature); isSig && s.Recv() != nil {
				if rp := recvPkg(s.Recv().Type()); rp != "" && (bridgeDeniedPkgs[rp] || strings.HasPrefix(rp, "net/") || strings.HasPrefix(rp, "os/")) {
					pure = false
				}
			}
		}
		return true
	})
	return pure
}

func recvPkg(t types.Type) string {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	if n, ok := t.(*types.Named); ok && n.Obj().Pkg() != nil {
		return n.Obj().Pkg().Path()
	}
	return ""
}

// planBridges decides which helpers Rustygo compiles: pure, bridge-typed helpers that RescFlow
// cannot translate natively (it tries first; native Rust is preferred).
func (g *gen) planBridges(decls []ast.Decl) {
	if g.hy == nil {
		return
	}
	var fds []*ast.FuncDecl
	for _, d := range decls {
		if fd, ok := d.(*ast.FuncDecl); ok {
			fds = append(fds, fd)
		}
	}
	ok := map[*types.Func]bool{}
	for changed := true; changed; {
		changed = false
		for _, fd := range fds {
			obj, _ := g.info.Defs[fd.Name].(*types.Func)
			if obj != nil && !ok[obj] && g.bridgeableHelper(fd, ok) {
				ok[obj], changed = true, true
			}
		}
	}
	for _, fd := range fds {
		obj, _ := g.info.Defs[fd.Name].(*types.Func)
		if !ok[obj] {
			continue
		}
		ne, nf, ns := len(g.errs), len(g.forms), len(g.hy.shims)
		g.funcDecl(fd)
		failed := len(g.errs) > ne
		g.errs, g.forms, g.hy.shims = g.errs[:ne], g.forms[:nf], g.hy.shims[:ns]
		if failed {
			g.hy.bridged[obj] = true
			g.hy.notes = append(g.hy.notes, fmt.Sprintf("helper %s compiled by Rustygo", fd.Name.Name))
		}
	}
}

// ------------------------------------------------------------------ building the bridge

var reMainFunc = regexp.MustCompile(`(?m)^func main\(\)`)
var reInitFunc = regexp.MustCompile(`(?m)^func init\(\)`)
var rePkgMain = regexp.MustCompile(`(?m)^package main\b`)

// build writes the Go bridge module, runs rustygo, and returns the Rust module, the Cargo
// dependency lines, and the init call; err describes a failure (the program is then unsupported).
func (h *hybrid) build(dir string, srcFiles []string) (rsMod string, deps []string, err error) {
	gdir := filepath.Join(dir, "rg", "go")
	os.RemoveAll(filepath.Join(dir, "rg"))
	for _, d := range []string{"prog", "rgshim"} {
		os.MkdirAll(filepath.Join(gdir, d), 0o755)
	}
	os.WriteFile(filepath.Join(gdir, "go.mod"), []byte("module rgbridge\n\ngo 1.26\n"), 0o644)
	for _, f := range srcFiles {
		b, e := os.ReadFile(f)
		if e != nil {
			return "", nil, e
		}
		s := rePkgMain.ReplaceAllString(string(b), "package prog")
		s = reMainFunc.ReplaceAllString(s, "func rgOriginalMain()")
		s = reInitFunc.ReplaceAllString(s, "func rgDisabledInit()") // init runs on the RescFlow side only
		os.WriteFile(filepath.Join(gdir, "prog", filepath.Base(f)), []byte(s), 0o644)
	}
	os.WriteFile(filepath.Join(gdir, "rgshim", "codec.go"), []byte(goCodec), 0o644)
	// shims
	var sb strings.Builder
	sb.WriteString("// Generated by RescFlow (hybrid). Do not edit.\npackage prog\n\nimport (\n\t\"rgbridge/rgshim\"\n")
	var paths []string
	for p := range h.imports {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		fmt.Fprintf(&sb, "\t%s %q\n", h.imports[p], p)
	}
	sb.WriteString(")\n\nvar _ = rgshim.NewEnc\n")
	var keep []string
	for _, s := range h.shims {
		fmt.Fprintf(&sb, "\n// %s\nfunc RgShim%d(in []byte) []byte {\n\td := rgshim.NewDec(in)\n\t_ = d\n", s.why, s.id)
		for k, bt := range s.params {
			fmt.Fprintf(&sb, "\ta%d := d.%s()\n", k, bridgeCodec(bt))
		}
		var rs []string
		for k := range s.results {
			rs = append(rs, fmt.Sprintf("r%d", k))
		}
		if len(rs) > 0 {
			fmt.Fprintf(&sb, "\t%s := %s\n", strings.Join(rs, ", "), s.call)
		} else {
			fmt.Fprintf(&sb, "\t%s\n", s.call)
		}
		sb.WriteString("\te := rgshim.NewEnc()\n")
		for k, bt := range s.results {
			fmt.Fprintf(&sb, "\te.%s(r%d)\n", bridgeCodec(bt), k)
		}
		for _, k := range s.writeback {
			fmt.Fprintf(&sb, "\te.%s(a%d)\n", bridgeCodec(s.params[k]), k)
		}
		sb.WriteString("\treturn e.Bytes()\n}\n")
		keep = append(keep, fmt.Sprintf("prog.RgShim%d", s.id))
	}
	os.WriteFile(filepath.Join(gdir, "prog", "rg_shims.go"), []byte(sb.String()), 0o644)
	mainGo := fmt.Sprintf("// Generated by RescFlow (hybrid). Do not edit.\npackage main\n\nimport \"rgbridge/prog\"\n\n"+
		"// keep makes every shim reachable; the branch never runs.\nvar keep = []func([]byte) []byte{%s}\n\n"+
		"func main() {\n\tif len(keep) == -1 {\n\t\tfor _, f := range keep {\n\t\t\tf(nil)\n\t\t}\n\t}\n}\n", strings.Join(keep, ", "))
	os.WriteFile(filepath.Join(gdir, "main.go"), []byte(mainGo), 0o644)
	// rustygo
	// a per-program folder name: Cargo hashes path dependencies by their path relative to the
	// package, so two programs with the same relative path would share (wrong) build artifacts in a
	// common target directory
	emit := filepath.Join(dir, "rg", "emit_"+regexp.MustCompile(`[^A-Za-z0-9_]`).ReplaceAllString(filepath.Base(dir), "_"))
	cmd := exec.Command(h.cfg.Rustygo, "emit", "-o", emit, ".")
	cmd.Dir = gdir
	env := os.Environ()
	env = append(env, "GOOS=linux", "GOARCH="+runtime.GOARCH, "GOTOOLCHAIN=local", "GOFLAGS=-mod=mod")
	if h.cfg.GoRoot != "" {
		env = append(env, "GOROOT="+h.cfg.GoRoot, "PATH="+filepath.Join(h.cfg.GoRoot, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	cmd.Env = env
	if o, e := cmd.CombinedOutput(); e != nil {
		msg := strings.TrimSpace(string(o))
		if len(msg) > 600 {
			msg = msg[:600]
		}
		return "", nil, fmt.Errorf("rustygo could not compile the bridged Go: %s", msg)
	}
	ct, e := os.ReadFile(filepath.Join(emit, "Cargo.toml"))
	if e != nil {
		return "", nil, e
	}
	for _, l := range strings.Split(string(ct), "\n") {
		if strings.HasPrefix(l, "rustygo = ") {
			deps = append(deps, l)
		}
	}
	var progCrate, rootCrate string
	ents, _ := os.ReadDir(emit)
	for _, en := range ents {
		if !en.IsDir() || !strings.HasPrefix(en.Name(), "go_b") {
			continue
		}
		deps = append(deps, fmt.Sprintf("%s = { path = %q }", en.Name(), filepath.Join(emit, en.Name())))
		lib, _ := os.ReadFile(filepath.Join(emit, en.Name(), "src", "lib.rs"))
		if strings.Contains(string(lib), "pub mod rgbridge__prog;") {
			progCrate = en.Name()
		}
		if strings.Contains(string(lib), "pub mod rgbridge;") {
			rootCrate = en.Name()
		}
	}
	mainRs, _ := os.ReadFile(filepath.Join(emit, "src", "main.rs"))
	initErr := regexp.MustCompile(`init_runtime_errors\([^)]*\);`).FindString(string(mainRs))
	if progCrate == "" || rootCrate == "" || initErr == "" {
		return "", nil, fmt.Errorf("rustygo output layout not recognised")
	}
	var rb strings.Builder
	rb.WriteString("\n// Bridge to the plain Go code compiled by Rustygo (hybrid mode). Rustygo's runtime is bound to\n// the thread that started it, so every call runs on one bridge thread; callers on any thread send\n// the encoded arguments and wait for the encoded results.\nmod rgb {\n    use rescflow_rt::{go, rg};\n    use rustygo::prelude::*;\n    use std::sync::{mpsc, Mutex, OnceLock};\n\n")
	rb.WriteString("    type Job = (usize, Vec<u8>, mpsc::Sender<Vec<u8>>);\n    static TX: OnceLock<Mutex<mpsc::Sender<Job>>> = OnceLock::new();\n\n")
	rb.WriteString("    fn to_go(b: &[u8]) -> Slice<Slot<u8>> {\n        let s = Slice::<Slot<u8>>::make(b.len() as i64, b.len() as i64);\n        for (i, x) in b.iter().enumerate() {\n            s.at(i as i64).store(*x);\n        }\n        s\n    }\n")
	rb.WriteString("    fn from_go(s: Slice<Slot<u8>>) -> Vec<u8> {\n        s.with_bytes(|b| b.to_vec())\n    }\n")
	var table []string
	for _, s := range h.shims {
		table = append(table, fmt.Sprintf("%s::rgbridge__prog::RgShim%d", progCrate, s.id))
	}
	fmt.Fprintf(&rb, "    const SHIMS: &[fn(Slice<Slot<u8>>) -> Slice<Slot<u8>>] = &[%s];\n\n", strings.Join(table, ", "))
	fmt.Fprintf(&rb, "    fn sender() -> &'static Mutex<mpsc::Sender<Job>> {\n        TX.get_or_init(|| {\n            let (tx, rx) = mpsc::channel::<Job>();\n            std::thread::Builder::new()\n                .name(\"rustygo-bridge\".into())\n                .stack_size(64 << 20)\n                .spawn(move || {\n                    rustygo::panic::%s\n                    %s::rgbridge::init();\n                    for (id, input, reply) in rx {\n                        let out = from_go(SHIMS[id](to_go(&input)));\n                        let _ = reply.send(out);\n                    }\n                })\n                .expect(\"rustygo bridge thread\");\n            Mutex::new(tx)\n        })\n    }\n\n", initErr, rootCrate)
	rb.WriteString("    /// Starts the bridge thread (and Rustygo's package initialisation) before the program runs.\n    pub fn init() {\n        let _ = sender();\n    }\n\n")
	rb.WriteString("    fn call(id: usize, input: Vec<u8>) -> Vec<u8> {\n        let (rtx, rrx) = mpsc::channel();\n        sender().lock().unwrap().send((id, input, rtx)).expect(\"rustygo bridge thread stopped\");\n        rrx.recv().unwrap_or_else(|_| go::panic(String::from(\"rustygo bridge: the bridged Go code panicked\")))\n    }\n\n")
	for i, s := range h.shims {
		var ps, enc []string
		for k, bt := range s.params {
			ps = append(ps, fmt.Sprintf("a%d: %s", k, bridgeRust(bt)))
			enc = append(enc, fmt.Sprintf("e.%s(&a%d);", strings.ToLower(bridgeCodec(bt)), k))
		}
		var rts, dec, rv []string
		for k, bt := range s.results {
			rts = append(rts, bridgeRust(bt))
			dec = append(dec, fmt.Sprintf("let r%d = d.%s();", k, strings.ToLower(bridgeCodec(bt))))
			rv = append(rv, fmt.Sprintf("r%d", k))
		}
		ret, val := "()", "()"
		if len(rts) == 1 {
			ret, val = rts[0], rv[0]
		} else if len(rts) > 1 {
			ret, val = "("+strings.Join(rts, ", ")+")", "("+strings.Join(rv, ", ")+")"
		}
		if len(s.writeback) > 0 {
			rets := []string{ret}
			vals := []string{val}
			for j, k := range s.writeback {
				rets = append(rets, bridgeRust(s.params[k]))
				dec = append(dec, fmt.Sprintf("let w%d = d.%s();", j, strings.ToLower(bridgeCodec(s.params[k]))))
				vals = append(vals, fmt.Sprintf("w%d", j))
			}
			ret, val = "("+strings.Join(rets, ", ")+")", "("+strings.Join(vals, ", ")+")"
		}
		fmt.Fprintf(&rb, "    // %s\n    pub fn shim_%d(%s) -> %s {\n        let mut e = rg::Enc::new();\n        %s\n        let out = call(%d, e.bytes().to_vec());\n        let mut d = rg::Dec::new(&out);\n        %s\n        %s\n    }\n",
			s.why, s.id, strings.Join(ps, ", "), ret, strings.Join(enc, "\n        "), i, strings.Join(dec, "\n        "), val)
	}
	rb.WriteString("}\n")
	return rb.String(), deps, nil
}

const goCodec = `// Package rgshim is the byte codec RescFlow-generated Rust and Rustygo-compiled Go use to pass
// plain values across the bridge (mirrors rescflow_rt::rg). int: 8 bytes LE; bool: 1 byte;
// string: 4-byte LE length + bytes; slice: 4-byte LE count + items; error: 0 (nil) or 1 + message.
package rgshim

import "errors"

type Enc struct{ b []byte }

func NewEnc() *Enc           { return &Enc{} }
func (e *Enc) Bytes() []byte { return e.b }
func (e *Enc) u32(n int)     { e.b = append(e.b, byte(n), byte(n>>8), byte(n>>16), byte(n>>24)) }
func (e *Enc) Int(n int) {
	u := uint64(n)
	for i := 0; i < 8; i++ {
		e.b = append(e.b, byte(u>>(8*i)))
	}
}
func (e *Enc) Bool(v bool) {
	if v {
		e.b = append(e.b, 1)
	} else {
		e.b = append(e.b, 0)
	}
}
func (e *Enc) String(s string) { e.u32(len(s)); e.b = append(e.b, s...) }
func (e *Enc) Strings(xs []string) {
	e.u32(len(xs))
	for _, x := range xs {
		e.String(x)
	}
}
func (e *Enc) Ints(xs []int) {
	e.u32(len(xs))
	for _, x := range xs {
		e.Int(x)
	}
}
func (e *Enc) Error(err error) {
	if err == nil {
		e.b = append(e.b, 0)
		return
	}
	e.b = append(e.b, 1)
	e.String(err.Error())
}

type Dec struct {
	b []byte
	i int
}

func NewDec(b []byte) *Dec { return &Dec{b: b} }
func (d *Dec) u32() int {
	n := int(d.b[d.i]) | int(d.b[d.i+1])<<8 | int(d.b[d.i+2])<<16 | int(d.b[d.i+3])<<24
	d.i += 4
	return n
}
func (d *Dec) Int() int {
	var u uint64
	for i := 0; i < 8; i++ {
		u |= uint64(d.b[d.i+i]) << (8 * i)
	}
	d.i += 8
	return int(u)
}
func (d *Dec) Bool() bool { v := d.b[d.i] != 0; d.i++; return v }
func (d *Dec) String() string {
	n := d.u32()
	s := string(d.b[d.i : d.i+n])
	d.i += n
	return s
}
func (d *Dec) Strings() []string {
	n := d.u32()
	out := make([]string, n)
	for i := range out {
		out[i] = d.String()
	}
	return out
}
func (d *Dec) Ints() []int {
	n := d.u32()
	out := make([]int, n)
	for i := range out {
		out[i] = d.Int()
	}
	return out
}
func (d *Dec) Error() error {
	if d.Bool() {
		return errors.New(d.String())
	}
	return nil
}
`

// isStringToBytes: e is the conversion []byte(s) with s a string.
func (g *gen) isStringToBytes(e ast.Expr) bool {
	c, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || len(c.Args) != 1 {
		return false
	}
	if tv, ok := g.info.Types[c.Fun]; !ok || !tv.IsType() {
		return false
	}
	sl, ok := types.Unalias(g.info.TypeOf(c)).(*types.Slice)
	if !ok {
		return false
	}
	b, ok := sl.Elem().(*types.Basic)
	return ok && b.Kind() == types.Byte && bridgeType(g.info.TypeOf(c.Args[0])) == "string"
}

// bridgeSprintf formats fmt.Sprintf(args...) on the Rustygo side (used for fmt.Fprintf to a
// file: RescFlow writes, Rustygo formats). Hybrid mode only.
func (g *gen) bridgeSprintf(args []ast.Expr, at ast.Node, out *[]string) (string, bool) {
	h := g.hy
	if h == nil {
		return "", false
	}
	s := &bshim{id: len(h.shims) + 1, why: "fmt.Sprintf (formatting for fmt.Fprintf)", results: []string{"string"}}
	var goArgs []string
	for i, a := range args {
		bt := bridgeType(g.info.TypeOf(a))
		if bt == "" || isResource(g.info.TypeOf(a)) {
			return "", false
		}
		s.params = append(s.params, bt)
		goArgs = append(goArgs, fmt.Sprintf("a%d", i))
	}
	alias, ok := h.imports["fmt"]
	if !ok {
		alias = fmt.Sprintf("rgp%d", len(h.imports))
		h.imports["fmt"] = alias
	}
	var rs []string
	for _, a := range args {
		rs = append(rs, g.expr(a, out))
	}
	s.call = fmt.Sprintf("%s.Sprintf(%s)", alias, strings.Join(goArgs, ", "))
	h.shims = append(h.shims, s)
	g.forms = append(g.forms, fmt.Sprintf("line %d: RUSTYGO_BRIDGE (fmt.Sprintf for Fprintf)", g.line(at)))
	return fmt.Sprintf("rgb::shim_%d(%s)", s.id, strings.Join(rs, ", ")), true
}

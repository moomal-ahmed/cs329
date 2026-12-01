package analysis

// Lock analysis: Go's sync.Mutex / sync.RWMutex translated to Rust's Mutex<T> / RwLock<T>.
//
// A file is a value that is acquired, used and released; a Go mutex is different in two ways
// that make it the hardest resource to translate:
//
//  1. Acquisition does not create a value: Lock() changes the state of an existing object, and
//     the matching Unlock() may be deferred, explicit, conditional, or in another function.
//  2. Rust ties the lock to the data it protects (Mutex<T> owns T; the guard is the only way to
//     reach T), while Go leaves the relation implicit: any field may be read or written whether
//     or not a mutex is held. A translation therefore needs the guarded-by relation, which no
//     single function shows: it is a property of every access to the field in the package.
//
// So this pass has two parts.
//
//   - A per-function lockset dataflow over SSA: which mutexes are held (must / may) at each
//     point, including deferred unlocks (direct and in deferred closures) and the lock effects
//     of called functions (summaries: "returns with in:K.mu held", "expects in:K.mu held").
//     It reports double locks (self-deadlock), unlocks of unlocked mutexes (a fatal error in
//     Go), locks still held when a function returns, and copies of a mutex.
//   - A package-wide guarded-by inference: every access to a field of a struct that contains a
//     mutex is recorded with the locks held there. Unexported helpers inherit the locks that are
//     held at every one of their call sites ("requires mu", e.g. fooLocked()). A field is
//     guarded by mu when every access outside a constructor holds mu (writes: exclusively);
//     accesses that sometimes hold it and sometimes do not are reported as inconsistent.
//
// From these facts each struct gets a category and a Rust layout plan:
//   A  every shared field is consistently guarded, every critical section starts and ends in
//      one function: struct T { inner: Mutex<TInner>, ...immutable fields }, guard = lock region.
//   B  a valid layout exists but needs a documented choice: helpers that run with the lock held
//      (pass &mut TInner vs. re-lock), or fields written without the lock where the struct is
//      not shared (keep outside the Mutex, &mut self).
//   C  inconsistent guarding (a data race or a deliberate racy read), a write under a read
//      lock, a lock held across a function return, a copied mutex, a double lock / bad unlock,
//      or a lock reached through an interface (sync.Locker).

import (
	"fmt"
	"go/token"
	"go/types"
	"sort"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// LockReport is the lock-analysis output for one struct type (or package-level mutex).
type LockReport struct {
	Type      string        `json:"type"`
	Package   string        `json:"package"`
	Mutexes   []string      `json:"mutexes"` // field names (or global names) of the mutexes
	RW        bool          `json:"rw"`
	Fields    []*FieldGuard `json:"fields"`
	Anomalies []string      `json:"anomalies"`
	Helpers   []string      `json:"locked_helpers"` // functions that run with the lock held by their callers
	Category  string        `json:"category"`
	Plan      string        `json:"plan"`
	Rust      string        `json:"rust"`
	Review    []string      `json:"review,omitempty"`
	Facts     []string      `json:"facts"`
	// Functions gives a verdict per function that locks this mutex, touches a field of this
	// type, or runs with its lock held: C only when a problem was found in that function itself.
	Functions []*FuncLock `json:"functions,omitempty"`
}

// FuncLock is the lock verdict for one function.
type FuncLock struct {
	Func     string   `json:"func"`
	Category string   `json:"category"`
	Review   []string `json:"review,omitempty"`
}

// FieldGuard is the inferred guarded-by fact for one field.
type FieldGuard struct {
	Field    string   `json:"field"`
	Status   string   `json:"status"` // guarded | init-only | unguarded-written | unguarded-read | inconsistent | write-under-rlock
	GuardBy  string   `json:"guard_by,omitempty"`
	Accesses int      `json:"accesses"`
	Held     int      `json:"held"`
	Writes   int      `json:"writes"`
	Unlocked []string `json:"unlocked_sites,omitempty"` // accesses without the guard (when others hold it)
}

type lkey struct {
	base ssa.Value // root of the access path to the object the mutex lives in (nil: package-level)
	path string    // field/load path from the root (".3*.1"): s.inner.mu and a second load of s.inner are the same object
	loc  string    // T#field | global:name | local:name
}

func (k lkey) String() string { return fmt.Sprintf("%p%s|%s", k.base, k.path, k.loc) }

// canon reduces a pointer expression to (root value, access path), so that two separate SSA
// loads of the same field (f.fileData.Lock(); defer f.fileData.Unlock()) name the same object.
// Assumption (recorded in the report): the intermediate pointers are not reassigned in between.
func canon(v ssa.Value) (ssa.Value, string) {
	v = strip(v)
	switch x := v.(type) {
	case *ssa.FieldAddr:
		r, p := canon(x.X)
		return r, p + fmt.Sprintf(".%d", x.Field)
	case *ssa.Field:
		r, p := canon(x.X)
		return r, p + fmt.Sprintf(".%d", x.Field)
	case *ssa.IndexAddr:
		// a[i]: the same index value names the same element (constants by value)
		r, p := canon(x.X)
		if c, ok := x.Index.(*ssa.Const); ok {
			return r, p + "[" + c.Value.ExactString() + "]"
		}
		return r, p + fmt.Sprintf("[%p]", x.Index)
	case *ssa.UnOp:
		if x.Op == token.MUL {
			switch x.X.(type) {
			case *ssa.FieldAddr, *ssa.Alloc, *ssa.FreeVar, *ssa.Global, *ssa.Parameter, *ssa.IndexAddr:
				r, p := canon(x.X)
				return r, p + "*"
			}
		}
	}
	return v, ""
}

type lstate struct {
	must map[string]byte // key -> 'w' | 'r'
	may  map[string]byte
	pend []string // deferred unlocks, registration order
	cond bool     // some deferred unlock is registered on some paths only
}

func newLstate() *lstate { return &lstate{must: map[string]byte{}, may: map[string]byte{}} }

func (s *lstate) clone() *lstate {
	c := newLstate()
	for k, v := range s.must {
		c.must[k] = v
	}
	for k, v := range s.may {
		c.may[k] = v
	}
	c.pend = append([]string(nil), s.pend...)
	c.cond = s.cond
	return c
}

func (s *lstate) sig() string {
	var p []string
	for k, v := range s.must {
		p = append(p, "M"+k+string(v))
	}
	for k, v := range s.may {
		p = append(p, "m"+k+string(v))
	}
	sort.Strings(p)
	return strings.Join(p, ",") + "|" + strings.Join(s.pend, ",") + fmt.Sprint(s.cond)
}

func joinL(a, b *lstate) *lstate {
	if a == nil {
		return b.clone()
	}
	r := newLstate()
	for k, v := range a.must {
		if b.must[k] == v {
			r.must[k] = v
		}
	}
	for k, v := range a.may {
		r.may[k] = v
	}
	for k, v := range b.may {
		if r.may[k] == 0 || v == 'w' {
			r.may[k] = v
		}
	}
	if strings.Join(a.pend, ",") == strings.Join(b.pend, ",") {
		r.pend = append([]string(nil), a.pend...)
	} else {
		r.pend = unionStrings(a.pend, b.pend)
		r.cond = true
	}
	r.cond = r.cond || a.cond || b.cond
	return r
}

type lockAccess struct {
	field string // T.f
	typ   string // T
	base  ssa.Value
	path  string
	write bool
	fresh bool
	fn    *ssa.Function
	pos   token.Pos
	held  map[string]byte // keys held (must) at the access
}

type lockCallSite struct {
	caller *ssa.Function
	args   []ssa.Value
	held   map[string]byte
}

type lockSummary struct {
	acquires map[string]byte // "in:K|loc" held at every return, not held on entry
	releases map[string]byte // "in:K|loc" unlocked without a local Lock (expects it held)
	takes    map[string]byte // "in:K|loc" locked at some point inside (directly or in callees)
}

type lockAnalyzer struct {
	a         *Analyzer
	fns       []*ssa.Function
	sums      map[*ssa.Function]*lockSummary
	busy      map[*ssa.Function]bool
	accesses  []*lockAccess
	sites     map[*ssa.Function][]lockCallSite
	anomalies map[string][]string // type (or global) -> anomaly messages
	keyName   map[string]string   // key -> readable name
	keyLoc    map[string]string   // key -> loc
	entry     map[*ssa.Function]map[string]byte
	types     map[string]*types.Named
	rw        map[string]bool // loc -> RWMutex
	globals   map[string]bool
	baseOf    map[string]ssa.Value           // key -> root of the base object
	pathOf    map[string]string              // key -> access path from the root
	curFn     string                         // function being recorded (final pass)
	anomFn    map[string]map[string][]string // type (or global) -> function -> anomaly messages
	touch     map[string]map[string]bool     // type (or global) -> functions that lock its mutex
}

func isMutexType(t types.Type) (bool, bool) {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Pkg() == nil || n.Obj().Pkg().Path() != "sync" {
		return false, false
	}
	switch n.Obj().Name() {
	case "Mutex":
		return true, false
	case "RWMutex":
		return true, true
	}
	return false, false
}

// structMutexes returns the mutex fields of struct type n.
func structMutexes(n *types.Named) (fields []string, rw bool) {
	s, ok := n.Underlying().(*types.Struct)
	if !ok {
		return nil, false
	}
	for i := 0; i < s.NumFields(); i++ {
		if m, r := isMutexType(s.Field(i).Type()); m {
			fields = append(fields, s.Field(i).Name())
			rw = rw || r
		}
	}
	return
}

func namedOf(t types.Type) *types.Named {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	n, _ := t.(*types.Named)
	return n
}

func strip(v ssa.Value) ssa.Value {
	for {
		switch x := v.(type) {
		case *ssa.ChangeType:
			v = x.X
		case *ssa.Convert:
			v = x.X
		default:
			return v
		}
	}
}

// mutexKey locates the mutex a Lock/Unlock receiver points to.
func (la *lockAnalyzer) mutexKey(v ssa.Value) (lkey, bool) {
	v = strip(v)
	switch x := v.(type) {
	case *ssa.FieldAddr:
		n := namedOf(x.X.Type())
		if n == nil {
			return lkey{}, false
		}
		s := n.Underlying().(*types.Struct)
		loc := qualName(n) + "#" + s.Field(x.Field).Name()
		_, rw := isMutexType(s.Field(x.Field).Type())
		la.rw[loc] = rw
		la.types[qualName(n)] = n
		root, path := canon(x.X)
		return lkey{base: root, path: path, loc: loc}, true
	case *ssa.Global:
		_, rw := isMutexType(x.Type().(*types.Pointer).Elem())
		loc := "global:" + x.Pkg.Pkg.Path() + "." + x.Name()
		la.rw[loc] = rw
		la.globals[loc] = true
		return lkey{loc: loc}, true
	case *ssa.Alloc:
		return lkey{base: x, loc: "local:" + x.Comment}, true
	case *ssa.Parameter, *ssa.FreeVar:
		// a *sync.Mutex passed in: the key is the pointer itself
		return lkey{base: x, loc: "*mutex"}, true
	}
	return lkey{}, false
}

// lockOp classifies a call as a mutex operation.
func lockOp(c *ssa.CallCommon) (op string, recv ssa.Value, iface bool) {
	if c.IsInvoke() {
		if n := namedOf(c.Value.Type()); n != nil && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "sync" && n.Obj().Name() == "Locker" {
			return c.Method.Name(), c.Value, true
		}
		return "", nil, false
	}
	fn := c.StaticCallee()
	if fn == nil || fn.Signature.Recv() == nil || len(c.Args) == 0 {
		return "", nil, false
	}
	if m, _ := isMutexType(namedOf(fn.Signature.Recv().Type())); !m {
		return "", nil, false
	}
	switch fn.Name() {
	case "Lock", "Unlock", "RLock", "RUnlock", "TryLock", "TryRLock", "RLocker":
		return fn.Name(), c.Args[0], false
	}
	return "", nil, false
}

func (la *lockAnalyzer) name(k lkey, fn *ssa.Function) string {
	b := "?"
	if k.base == nil {
		return strings.TrimPrefix(k.loc, "global:")
	}
	switch x := k.base.(type) {
	case *ssa.Parameter:
		b = x.Name()
	case *ssa.FreeVar:
		b = x.Name()
	case *ssa.Alloc:
		b = x.Comment
	default:
		b = k.base.Name()
	}
	if i := strings.Index(k.loc, "#"); i >= 0 {
		return b + "." + k.loc[i+1:]
	}
	return b
}

func (la *lockAnalyzer) reg(k lkey, fn *ssa.Function) string {
	s := k.String()
	la.baseOf[s], la.pathOf[s] = k.base, k.path
	if _, ok := la.keyName[s]; !ok {
		la.keyName[s] = la.name(k, fn)
		la.keyLoc[s] = k.loc
	}
	return s
}

func (la *lockAnalyzer) anomaly(loc, msg string) {
	t := loc
	if i := strings.Index(loc, "#"); i >= 0 && !strings.HasPrefix(loc, "global:") {
		t = loc[:i]
	}
	for _, x := range la.anomalies[t] {
		if x == msg {
			return
		}
	}
	la.anomalies[t] = append(la.anomalies[t], msg)
	if la.curFn != "" {
		if la.anomFn[t] == nil {
			la.anomFn[t] = map[string][]string{}
		}
		la.anomFn[t][la.curFn] = appendUnique(la.anomFn[t][la.curFn], msg)
	}
}

// typeOfLoc maps a key location (T#mu, global:name) to its report key.
func typeOfLoc(loc string) string {
	if i := strings.Index(loc, "#"); i >= 0 && !strings.HasPrefix(loc, "global:") {
		return loc[:i]
	}
	return loc
}

// paramIndex returns the input index of v in fn (params, then free variables), or -1.
func paramIndex(fn *ssa.Function, v ssa.Value) int {
	for i, p := range fn.Params {
		if p == v {
			return i
		}
	}
	for i, f := range fn.FreeVars {
		if f == v {
			return len(fn.Params) + i
		}
	}
	return -1
}

func (la *lockAnalyzer) summary(fn *ssa.Function) *lockSummary {
	if s := la.sums[fn]; s != nil {
		return s
	}
	if la.busy[fn] || len(fn.Blocks) == 0 || !la.a.local[fn] {
		return &lockSummary{acquires: map[string]byte{}, releases: map[string]byte{}, takes: map[string]byte{}}
	}
	la.busy[fn] = true
	s := la.analyzeFn(fn, false)
	la.busy[fn] = false
	la.sums[fn] = s
	return s
}

// analyzeFn runs the lockset dataflow on fn; with rec it also records accesses, call sites and
// anomalies (the final pass, after the fixpoint).
func (la *lockAnalyzer) analyzeFn(fn *ssa.Function, rec bool) *lockSummary {
	sum := &lockSummary{acquires: map[string]byte{}, releases: map[string]byte{}, takes: map[string]byte{}}
	if rec {
		la.curFn = la.a.fnName(fn)
	}
	in := map[*ssa.BasicBlock]*lstate{fn.Blocks[0]: newLstate()}
	order := fn.DomPreorder()
	var retStates []*lstate
	pos := func(p token.Pos) string {
		if p == token.NoPos {
			return "function exit (deferred)"
		}
		f, l := la.a.pos(p)
		return fmt.Sprintf("%s:%d", f, l)
	}
	for round := 0; round < 60; round++ {
		changed := false
		retStates = nil
		for _, b := range order {
			st := in[b]
			if st == nil {
				continue
			}
			st = st.clone()
			for _, ins := range b.Instrs {
				la.step(fn, ins, st, sum, false, pos)
				if _, ok := ins.(*ssa.Return); ok {
					retStates = append(retStates, st.clone())
				}
			}
			for _, s := range b.Succs {
				j := joinL(in[s], st)
				if in[s] == nil || in[s].sig() != j.sig() {
					in[s] = j
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
	if rec {
		for _, b := range order {
			st := in[b]
			if st == nil {
				continue
			}
			st = st.clone()
			for _, ins := range b.Instrs {
				la.step(fn, ins, st, sum, true, pos)
			}
		}
	}
	// summary: locks on inputs held at every return (acquired here and handed to the caller)
	for i, rs := range retStates {
		cur := map[string]byte{}
		for k, m := range rs.must {
			if loc, k2 := la.keyLoc[k], la.inputKey(fn, k); k2 != "" && loc != "" {
				cur[k2] = m
			}
		}
		if i == 0 {
			sum.acquires = cur
		} else {
			for k := range sum.acquires {
				if _, ok := cur[k]; !ok {
					delete(sum.acquires, k)
				}
			}
		}
	}
	if rec {
		for _, rs := range retStates {
			for k := range rs.may {
				if ik := la.inputKey(fn, k); ik != "" {
					if _, all := sum.acquires[ik]; all {
						continue // held at every return: reported below as a cross-function section
					}
				}
				la.anomaly(la.keyLoc[k], fmt.Sprintf("%s may still be locked when %s returns (locked on some paths only)", la.keyName[k], la.a.fnName(fn)))
			}
		}
		for ik := range sum.acquires {
			_, _, loc, _ := splitInputKey(ik)
			la.anomaly(loc, fmt.Sprintf("%s returns with %s locked: the critical section spans functions (Rust would have to return the guard)", la.a.fnName(fn), readable(loc)))
		}
		for ik := range sum.releases {
			_, _, loc, _ := splitInputKey(ik)
			la.anomaly(loc, fmt.Sprintf("%s unlocks %s that its caller locked: the critical section spans functions", la.a.fnName(fn), readable(loc)))
		}
	}
	return sum
}

// inputKey maps a key whose base is an input of fn to "in:K<path>|loc".
func (la *lockAnalyzer) inputKey(fn *ssa.Function, key string) string {
	base, ok := la.baseOf[key]
	if !ok || base == nil {
		return "" // unknown, or package-level: same in every function
	}
	if i := paramIndex(fn, base); i >= 0 {
		return fmt.Sprintf("in:%d%s|%s", i, la.pathOf[key], la.keyLoc[key])
	}
	return ""
}

func splitInputKey(ik string) (int, string, string, bool) {
	if !strings.HasPrefix(ik, "in:") {
		return 0, "", "", false
	}
	rest := ik[3:]
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	bar := strings.Index(rest, "|")
	if i == 0 || bar < i {
		return 0, "", "", false
	}
	var k int
	fmt.Sscanf(rest[:i], "%d", &k)
	return k, rest[i:bar], rest[bar+1:], true
}

func (la *lockAnalyzer) step(fn *ssa.Function, ins ssa.Instruction, st *lstate, sum *lockSummary, rec bool, pos func(token.Pos) string) {
	lockK := func(v ssa.Value) (string, bool) {
		k, ok := la.mutexKey(v)
		if !ok {
			return "", false
		}
		s := la.reg(k, fn)
		la.baseOf[s] = k.base
		return s, true
	}
	apply := func(op, key string, p token.Pos) {
		loc := la.keyLoc[key]
		nm := la.keyName[key]
		switch op {
		case "Lock", "RLock":
			mode := byte('w')
			if op == "RLock" {
				mode = 'r'
			}
			if rec {
				if m, ok := st.must[key]; ok && (m == 'w' || mode == 'w') {
					la.anomaly(loc, fmt.Sprintf("%s locked twice on a path at %s (self-deadlock)", nm, pos(p)))
				} else if m, ok := st.may[key]; ok && (m == 'w' || mode == 'w') {
					la.anomaly(loc, fmt.Sprintf("%s may already be locked at %s (possible self-deadlock)", nm, pos(p)))
				}
			}
			st.must[key], st.may[key] = mode, mode
			if rec && loc != "" {
				t := typeOfLoc(loc)
				if la.touch[t] == nil {
					la.touch[t] = map[string]bool{}
				}
				la.touch[t][la.a.fnName(fn)] = true
			}
			if ik := la.inputKey(fn, key); ik != "" {
				sum.takes[ik] = mode
			} else if la.baseOf[key] == nil {
				sum.takes["global|"+loc] = mode
			}
		case "Unlock", "RUnlock":
			if _, ok := st.may[key]; !ok {
				if ik := la.inputKey(fn, key); ik != "" {
					sum.releases[ik] = 'w'
				} else if rec {
					la.anomaly(loc, fmt.Sprintf("%s unlocked at %s while not locked on any path (fatal error in Go)", nm, pos(p)))
				}
			} else if _, ok := st.must[key]; !ok && rec {
				la.anomaly(loc, fmt.Sprintf("%s unlocked at %s but locked only on some paths", nm, pos(p)))
			}
			delete(st.must, key)
			delete(st.may, key)
		}
	}
	switch x := ins.(type) {
	case *ssa.Call:
		if op, recv, iface := lockOp(&x.Call); op != "" {
			if iface {
				if rec {
					la.anomaly("iface", fmt.Sprintf("lock through the sync.Locker interface at %s: which mutex is unknown", pos(x.Pos())))
				}
				return
			}
			if strings.HasPrefix(op, "Try") {
				if k, ok := lockK(recv); ok && rec {
					la.anomaly(la.keyLoc[k], fmt.Sprintf("%s at %s: conditional acquisition (not modeled)", op, pos(x.Pos())))
				}
				return
			}
			if k, ok := lockK(recv); ok {
				apply(op, k, x.Pos())
			}
			return
		}
		callee := x.Call.StaticCallee()
		var args []ssa.Value
		if mc, ok := x.Call.Value.(*ssa.MakeClosure); ok {
			callee = mc.Fn.(*ssa.Function)
			args = append(append(args, x.Call.Args...), mc.Bindings...)
		} else {
			args = x.Call.Args
		}
		if callee == nil || !la.a.local[callee] {
			return
		}
		if rec {
			held := map[string]byte{}
			for k, m := range st.must {
				held[k] = m
			}
			la.sites[callee] = append(la.sites[callee], lockCallSite{caller: fn, args: args, held: held})
		}
		cs := la.summary(callee)
		for ik, m := range cs.takes {
			key := ""
			if strings.HasPrefix(ik, "global|") {
				key = la.reg(lkey{loc: strings.TrimPrefix(ik, "global|")}, fn)
				la.baseOf[key] = nil
			} else {
				key = la.mapInput(ik, args, fn)
			}
			if key == "" {
				continue
			}
			if held, ok := st.must[key]; ok && rec && (held == 'w' || m == 'w') {
				if _, rel := cs.releases[ik]; !rel {
					la.anomaly(la.keyLoc[key], fmt.Sprintf("%s is held while calling %s, which locks it again at %s (self-deadlock: Go mutexes are not reentrant)", la.keyName[key], la.a.fnName(callee), pos(x.Pos())))
				}
			}
			if !strings.HasPrefix(ik, "global|") {
				if ck := la.inputKey(fn, key); ck != "" {
					sum.takes[ck] = m
				}
			} else {
				sum.takes[ik] = m
			}
		}
		for ik, m := range cs.releases {
			if key := la.mapInput(ik, args, fn); key != "" {
				if _, ok := st.may[key]; !ok && rec {
					la.anomaly(la.keyLoc[key], fmt.Sprintf("%s expects %s locked, but it is not at %s", la.a.fnName(callee), la.keyName[key], pos(x.Pos())))
				}
				delete(st.must, key)
				delete(st.may, key)
				_ = m
			}
		}
		for ik, m := range cs.acquires {
			if key := la.mapInput(ik, args, fn); key != "" {
				st.must[key], st.may[key] = m, m
			}
		}
	case *ssa.Defer:
		if op, recv, _ := lockOp(&x.Call); op == "Unlock" || op == "RUnlock" {
			if k, ok := lockK(recv); ok {
				st.pend = append(st.pend, k)
			}
			return
		}
		if mc, ok := x.Call.Value.(*ssa.MakeClosure); ok {
			for _, k := range la.closureUnlocks(mc, fn) {
				st.pend = append(st.pend, k)
			}
		}
	case *ssa.RunDefers:
		for i := len(st.pend) - 1; i >= 0; i-- {
			apply("Unlock", st.pend[i], x.Pos())
		}
		st.pend = nil
	case *ssa.Go:
		// a goroutine runs concurrently: locks held here are not held inside it
	case *ssa.FieldAddr:
		if rec {
			la.recordAccess(fn, x, st)
		}
	case *ssa.UnOp:
		if rec && x.Op == token.MUL {
			if n := namedOf(x.Type()); n != nil && x.Type() == types.Type(n) {
				if mf, _ := structMutexes(n); len(mf) > 0 {
					p := x.Pos()
					for _, r := range *x.Referrers() {
						if p == token.NoPos {
							p = r.Pos()
						}
					}
					where := la.a.fnName(fn)
					if p != token.NoPos {
						where = pos(p) + " in " + where
					}
					la.anomaly(qualName(n)+"#", fmt.Sprintf("value of %s (contains a mutex) copied at %s: the copy has its own lock state", n.Obj().Name(), where))
				}
			}
		}
	}
}

// mapInput maps "in:K<path>|loc" of a callee onto the caller's key for argument K.
func (la *lockAnalyzer) mapInput(ik string, args []ssa.Value, caller *ssa.Function) string {
	k, path, loc, ok := splitInputKey(ik)
	if !ok || k >= len(args) {
		return ""
	}
	root, p := canon(args[k])
	key := lkey{base: root, path: p + path, loc: loc}
	if loc == "*mutex" && path == "" {
		if kk, ok := la.mutexKey(args[k]); ok {
			key = kk
		}
	}
	return la.reg(key, caller)
}

// closureUnlocks: keys a deferred closure unlocks, in the caller's terms.
func (la *lockAnalyzer) closureUnlocks(mc *ssa.MakeClosure, caller *ssa.Function) []string {
	fn := mc.Fn.(*ssa.Function)
	var out []string
	for _, b := range fn.Blocks {
		for _, ins := range b.Instrs {
			c, ok := ins.(*ssa.Call)
			if !ok {
				continue
			}
			op, recv, _ := lockOp(&c.Call)
			if op != "Unlock" && op != "RUnlock" {
				continue
			}
			k, ok := la.mutexKey(recv)
			if !ok {
				continue
			}
			// translate a free-variable base into the caller's binding
			base, path := k.base, k.path
			if fv, ok := base.(*ssa.FreeVar); ok {
				for i, f := range fn.FreeVars {
					if f == fv {
						r, p := canon(mc.Bindings[i])
						// a captured variable is a cell: the closure's load "*" of it is the
						// binding's value
						path = strings.TrimPrefix(path, "*")
						if _, isAlloc := r.(*ssa.Alloc); isAlloc && p == "" {
							p = "*"
						}
						base, path = r, p+path
					}
				}
			}
			nk := lkey{base: base, path: path, loc: k.loc}
			if base != nil {
				if al, ok := base.(*ssa.Alloc); ok && k.loc == "*mutex" {
					nk = lkey{base: al, loc: "local:" + al.Comment}
				}
			}
			s := la.reg(nk, caller)
			la.baseOf[s] = nk.base
			out = append(out, s)
		}
	}
	return out
}

func (la *lockAnalyzer) recordAccess(fn *ssa.Function, x *ssa.FieldAddr, st *lstate) {
	n := namedOf(x.X.Type())
	if n == nil {
		return
	}
	mf, _ := structMutexes(n)
	if len(mf) == 0 {
		return
	}
	s := n.Underlying().(*types.Struct)
	f := s.Field(x.Field)
	if m, _ := isMutexType(f.Type()); m {
		return
	}
	if ok, _ := isWaitGroupLike(f.Type()); ok {
		return
	}
	write := false
	used := false
	for _, r := range *x.Referrers() {
		switch u := r.(type) {
		case *ssa.Store:
			if u.Addr == x {
				write = true
			}
			used = true
		case *ssa.UnOp:
			used = true
		case *ssa.Call:
			used = true
			write = true // &s.f passed to a call (append-in-place, Scan, atomic ...): may write
		default:
			used = true
		}
	}
	if !used {
		return
	}
	base, path := canon(x.X)
	fresh := false
	if _, ok := base.(*ssa.Alloc); ok && path == "" {
		fresh = true // composite literal / new(T) in this function: not yet shared
	}
	held := map[string]byte{}
	for k, m := range st.must {
		held[k] = m
	}
	la.accesses = append(la.accesses, &lockAccess{field: qualName(n) + "#" + f.Name(), typ: qualName(n),
		base: base, path: path, write: write, fresh: fresh, fn: fn, pos: x.Pos(), held: held})
}

func qualName(n *types.Named) string {
	if n.Obj().Pkg() == nil {
		return n.Obj().Name()
	}
	return n.Obj().Pkg().Path() + "." + n.Obj().Name()
}

// readable turns an internal loc ("pkg/path.T#mu", "global:pkg.v") into "T.mu" / "v".
func readable(loc string) string {
	loc = strings.TrimPrefix(loc, "global:")
	if i := strings.LastIndex(loc, "/"); i >= 0 {
		loc = loc[i+1:]
	}
	if i := strings.Index(loc, "."); i >= 0 {
		loc = loc[i+1:]
	}
	return strings.Replace(loc, "#", ".", 1)
}

func isWaitGroupLike(t types.Type) (bool, bool) {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return false, false
	}
	p := n.Obj().Pkg().Path()
	if p == "sync" || p == "sync/atomic" {
		return true, false // WaitGroup, Once, Cond, atomics: synchronize themselves
	}
	return false, false
}

// entryLocks: the locks held at every call site of an unexported helper, in its own terms.
func (la *lockAnalyzer) computeEntry() {
	la.entry = map[*ssa.Function]map[string]byte{}
	for iter := 0; iter < 4; iter++ {
		for _, fn := range la.fns {
			sites := la.sites[fn]
			exported := fn.Object() != nil && fn.Object().Exported() && !strings.HasSuffix(fn.Name(), "Locked")
			if len(sites) == 0 || exported || fn.Parent() != nil || addressTaken(fn) {
				continue
			}
			var common map[string]byte
			for i, cs := range sites {
				held := map[string]byte{}
				for k, m := range cs.held {
					held[k] = m
				}
				for k, m := range la.entry[cs.caller] {
					held[k] = m
				}
				// translate caller keys whose base is an argument into "in:K|loc"
				cur := map[string]byte{}
				for k, m := range held {
					base, path, loc := la.baseOf[k], la.pathOf[k], la.keyLoc[k]
					for ai, a := range cs.args {
						r, p := canon(a)
						if base != nil && r == base && strings.HasPrefix(path, p) {
							cur[fmt.Sprintf("in:%d%s|%s", ai, path[len(p):], loc)] = m
						}
					}
					if base == nil {
						cur["global|"+loc] = m
					}
				}
				if i == 0 {
					common = cur
				} else {
					for k := range common {
						if _, ok := cur[k]; !ok {
							delete(common, k)
						}
					}
				}
			}
			// back to fn's own keys
			own := map[string]byte{}
			for ik, m := range common {
				if strings.HasPrefix(ik, "global|") {
					loc := strings.TrimPrefix(ik, "global|")
					s := la.reg(lkey{loc: loc}, fn)
					la.baseOf[s] = nil
					own[s] = m
					continue
				}
				k, path, loc, ok := splitInputKey(ik)
				if !ok {
					continue
				}
				var in ssa.Value
				if k < len(fn.Params) {
					in = fn.Params[k]
				} else if k-len(fn.Params) < len(fn.FreeVars) {
					in = fn.FreeVars[k-len(fn.Params)]
				}
				if in == nil {
					continue
				}
				s := la.reg(lkey{base: in, path: path, loc: loc}, fn)
				own[s] = m
			}
			la.entry[fn] = own
		}
	}
}

func addressTaken(fn *ssa.Function) bool {
	if fn.Referrers() == nil {
		return false
	}
	for _, r := range *fn.Referrers() {
		if c, ok := r.(ssa.CallInstruction); ok && c.Common().Value == fn {
			continue
		}
		return true
	}
	return false
}

// RunLocks runs the lock analysis over the analyzed functions and returns one report per
// struct type that contains a mutex (and per package-level mutex).
func (a *Analyzer) RunLocks(fns []*ssa.Function) []*LockReport {
	la := &lockAnalyzer{a: a, fns: fns, sums: map[*ssa.Function]*lockSummary{}, busy: map[*ssa.Function]bool{},
		sites: map[*ssa.Function][]lockCallSite{}, anomalies: map[string][]string{}, keyName: map[string]string{},
		keyLoc: map[string]string{}, types: map[string]*types.Named{}, rw: map[string]bool{}, globals: map[string]bool{},
		baseOf: map[string]ssa.Value{}, pathOf: map[string]string{},
		anomFn: map[string]map[string][]string{}, touch: map[string]map[string]bool{}}
	for _, fn := range fns {
		la.summary(fn)
	}
	for _, fn := range fns {
		if len(fn.Blocks) > 0 && la.a.local[fn] {
			la.analyzeFn(fn, true)
		}
	}
	la.computeEntry()
	// struct types with a mutex that appear in the analyzed packages
	for _, fn := range fns {
		if fn.Pkg == nil {
			continue
		}
		for _, m := range fn.Pkg.Members {
			if t, ok := m.(*ssa.Type); ok {
				if n, ok := t.Type().(*types.Named); ok {
					if mf, _ := structMutexes(n); len(mf) > 0 {
						la.types[qualName(n)] = n
					}
				}
			}
		}
	}
	return la.reports()
}

func (la *lockAnalyzer) reports() []*LockReport {
	out := []*LockReport{}
	byType := map[string][]*lockAccess{}
	for _, ac := range la.accesses {
		byType[ac.typ] = append(byType[ac.typ], ac)
	}
	names := []string{}
	for t := range la.types {
		names = append(names, t)
	}
	sort.Strings(names)
	for _, t := range names {
		n := la.types[t]
		mf, rw := structMutexes(n)
		pkg := ""
		if n.Obj().Pkg() != nil {
			pkg = n.Obj().Pkg().Path()
		}
		lr := &LockReport{Type: n.Obj().Name(), Package: pkg, Mutexes: mf, RW: rw, Fields: []*FieldGuard{}, Anomalies: []string{}, Helpers: []string{}, Facts: []string{}}
		lr.Anomalies = append(lr.Anomalies, la.anomalies[t]...)
		lr.Anomalies = append(lr.Anomalies, la.anomalies[t+"#"]...)
		// per field
		fields := map[string][]*lockAccess{}
		var order []string
		for _, ac := range byType[t] {
			if _, ok := fields[ac.field]; !ok {
				order = append(order, ac.field)
			}
			fields[ac.field] = append(fields[ac.field], ac)
		}
		sort.Strings(order)
		helpers := map[string]bool{}
		fnReview := map[string][]string{}
		for _, ac := range byType[t] {
			if !ac.fresh {
				fnReview[la.a.fnName(ac.fn)] = fnReview[la.a.fnName(ac.fn)]
			}
		}
		for _, f := range order {
			fg := &FieldGuard{Field: strings.TrimPrefix(f, t+"#")}
			counts := map[string]int{}
			wcount := map[string]int{}
			var shared []*lockAccess
			for _, ac := range fields[f] {
				if ac.fresh {
					continue
				}
				shared = append(shared, ac)
				fg.Accesses++
				if ac.write {
					fg.Writes++
				}
				held := map[string]byte{}
				for k, m := range ac.held {
					held[k] = m
				}
				fromEntry := false
				for k, m := range la.entry[ac.fn] {
					if _, ok := held[k]; !ok {
						fromEntry = true
					}
					held[k] = m
				}
				counted := false
				for k, m := range held {
					if la.baseOf[k] != ac.base || la.pathOf[k] != ac.path {
						continue
					}
					loc := la.keyLoc[k]
					if !strings.HasPrefix(loc, t+"#") {
						continue
					}
					mu := strings.TrimPrefix(loc, t+"#")
					counted = true
					counts[mu]++
					if ac.write && m == 'w' {
						wcount[mu]++
					}
					if fromEntry {
						helpers[la.a.fnName(ac.fn)] = true
					}
				}
				if !counted && byName(ac.fn) && len(mf) == 1 {
					// Go convention: a method named ...Locked runs with the lock held by its caller
					counts[mf[0]]++
					if ac.write {
						wcount[mf[0]]++
					}
					helpers[la.a.fnName(ac.fn)] = true
				}
			}
			best := ""
			for _, mu := range mf {
				if best == "" || counts[mu] > counts[best] {
					best = mu
				}
			}
			fg.Held = counts[best]
			switch {
			case fg.Accesses == 0:
				fg.Status = "init-only"
			case counts[best] == fg.Accesses && wcount[best] < fg.Writes:
				fg.Status, fg.GuardBy = "write-under-rlock", best
			case counts[best] == fg.Accesses:
				fg.Status, fg.GuardBy = "guarded", best
			case counts[best]*2 < fg.Accesses && fg.Writes > 0:
				// held on fewer than half of the accesses: weak evidence that best guards this
				// field at all; treated as not guarded by it (no per-access race warning)
				fg.Status = "unguarded-written"
			case counts[best]*2 < fg.Accesses:
				fg.Status = "unguarded-read"
			default:
				fg.Status, fg.GuardBy = "inconsistent", best
				for _, ac := range shared {
					ok := false
					for k := range ac.held {
						ok = ok || (la.baseOf[k] == ac.base && la.pathOf[k] == ac.path && la.keyLoc[k] == t+"#"+best)
					}
					for k := range la.entry[ac.fn] {
						ok = ok || (la.baseOf[k] == ac.base && la.pathOf[k] == ac.path && la.keyLoc[k] == t+"#"+best)
					}
					ok = ok || (byName(ac.fn) && len(mf) == 1)
					if !ok {
						file, line := la.a.pos(ac.pos)
						rw := "read"
						if ac.write {
							rw = "write"
						}
						fg.Unlocked = appendUnique(fg.Unlocked, fmt.Sprintf("%s:%d %s in %s", file, line, rw, la.a.fnName(ac.fn)))
						fnReview[la.a.fnName(ac.fn)] = appendUnique(fnReview[la.a.fnName(ac.fn)], fmt.Sprintf("field %s is accessed under %s elsewhere but not here (%s:%d %s)", fg.Field, best, file, line, rw))
					}
				}
			}
			if fg.Status == "write-under-rlock" {
				for _, ac := range shared {
					if ac.write {
						fnReview[la.a.fnName(ac.fn)] = appendUnique(fnReview[la.a.fnName(ac.fn)], fmt.Sprintf("field %s is written while holding only the read lock of %s", fg.Field, best))
					}
				}
			}
			lr.Fields = append(lr.Fields, fg)
		}
		for h := range helpers {
			lr.Helpers = append(lr.Helpers, h)
		}
		sort.Strings(lr.Helpers)
		classifyLocks(lr)
		la.funcVerdicts(lr, []string{t, t + "#"}, fnReview)
		out = append(out, lr)
	}
	// package-level mutexes
	var gl []string
	for g := range la.globals {
		gl = append(gl, g)
	}
	sort.Strings(gl)
	for _, g := range gl {
		gname := strings.TrimPrefix(g, "global:")
		gpkg := gname[:strings.LastIndex(gname, ".")]
		lr := &LockReport{Type: "var " + gname[strings.LastIndex(gname, ".")+1:], Package: gpkg, Mutexes: []string{gname[strings.LastIndex(gname, ".")+1:]}, RW: la.rw[g], Fields: []*FieldGuard{}, Helpers: []string{}, Facts: []string{}}
		lr.Anomalies = append([]string{}, la.anomalies[g]...)
		classifyLocks(lr)
		la.funcVerdicts(lr, []string{g}, map[string][]string{})
		out = append(out, lr)
	}
	if len(la.anomalies["iface"]) > 0 {
		lr := &LockReport{Type: "(sync.Locker)", Fields: []*FieldGuard{}, Helpers: []string{}, Facts: []string{}, Anomalies: la.anomalies["iface"]}
		classifyLocks(lr)
		out = append(out, lr)
	}
	return out
}

// funcVerdicts gives every involved function its own category: C if a lock problem was found
// in that function (an anomaly raised while analyzing it, or an access to a guarded field
// without the guard), B if it runs with the lock held by its callers, A otherwise.
func (la *lockAnalyzer) funcVerdicts(lr *LockReport, keys []string, fnReview map[string][]string) {
	rev := map[string][]string{}
	for f, r := range fnReview {
		rev[f] = append(rev[f], r...)
	}
	for _, k := range keys {
		for f := range la.touch[k] {
			rev[f] = rev[f]
		}
		for f, ms := range la.anomFn[k] {
			rev[f] = append(rev[f], ms...)
		}
	}
	for _, h := range lr.Helpers {
		rev[h] = rev[h]
	}
	helper := map[string]bool{}
	for _, h := range lr.Helpers {
		helper[h] = true
	}
	var names []string
	for f := range rev {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		fl := &FuncLock{Func: f, Category: "A"}
		switch {
		case len(rev[f]) > 0:
			fl.Category, fl.Review = "C", dedupe(rev[f])
		case helper[f]:
			fl.Category = "B"
		}
		lr.Functions = append(lr.Functions, fl)
	}
}

// classifyLocks applies the lock rules (category, plan, Rust layout).
func classifyLocks(lr *LockReport) {
	var review []string
	for _, a := range lr.Anomalies {
		review = append(review, a)
	}
	var guarded, outside []string
	unguardedWritten := false
	for _, f := range lr.Fields {
		lr.Facts = append(lr.Facts, fmt.Sprintf("field %s: %s (%d/%d accesses hold %s, %d writes)", f.Field, f.Status, f.Held, f.Accesses, f.GuardBy, f.Writes))
		switch f.Status {
		case "guarded":
			guarded = append(guarded, f.Field)
		case "inconsistent":
			review = append(review, fmt.Sprintf("field %s is accessed under %s on %d of %d accesses but not at %s: data race, or a deliberate unsynchronized access?", f.Field, f.GuardBy, f.Held, f.Accesses, strings.Join(f.Unlocked, "; ")))
		case "write-under-rlock":
			review = append(review, fmt.Sprintf("field %s is written while holding only the read lock of %s", f.Field, f.GuardBy))
		case "unguarded-written":
			unguardedWritten = true
			outside = append(outside, f.Field)
		default:
			outside = append(outside, f.Field)
		}
	}
	lockT := "Mutex"
	guardCall := "lock()"
	if lr.RW {
		lockT, guardCall = "RwLock", "write() / read()"
	}
	inner := lr.Type + "Inner"
	switch {
	case len(review) > 0:
		lr.Category, lr.Plan, lr.Review = "C", "REVIEW", dedupe(review)
		lr.Rust = rustShape["REVIEW"]
	case len(lr.Helpers) > 0 || unguardedWritten:
		lr.Category = "B"
		lr.Plan = "MUTEX_INNER"
		if len(lr.Helpers) > 0 {
			lr.Plan += " + LOCKED_HELPER"
			lr.Facts = append(lr.Facts, "helpers run with the lock held by every caller: "+strings.Join(lr.Helpers, ", "))
		}
		if unguardedWritten {
			lr.Plan += " + EXCLUSIVE_FIELD"
		}
		lr.Rust = fmt.Sprintf("struct %s { inner: %s<%s>, %s } struct %s { %s }; helpers take `g: &mut %s` (choice rule: callers always hold the lock, so the guard is passed instead of re-locking, which would change atomicity); fields written without the lock stay outside and need &mut self (choice rule: they are written only where the struct is exclusively owned)",
			lr.Type, lockT, inner, strings.Join(outside, ", "), inner, strings.Join(guarded, ", "), inner)
	default:
		lr.Category, lr.Plan = "A", "MUTEX_INNER"
		lr.Rust = fmt.Sprintf("struct %s { inner: %s<%s>, %s } struct %s { %s }; each critical section: let g = self.inner.%s.unwrap_or_else(|e| e.into_inner()) (guard dropped where Go unlocks; poisoning ignored, as Go has none)",
			lr.Type, lockT, inner, strings.Join(outside, ", "), inner, strings.Join(guarded, ", "), guardCall)
	}
}

// byName: the function follows the Go naming convention for "caller holds the lock".
func byName(fn *ssa.Function) bool {
	n := fn.Name()
	if i := strings.Index(n, "$"); i >= 0 {
		n = n[:i]
	}
	return strings.HasSuffix(n, "Locked") || strings.HasSuffix(n, "_locked")
}


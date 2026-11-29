// Package analysis is RescFlow's memory-aware resource analysis on top of go/ssa.
//
// go/ssa gives values, control flow, memory cells (Alloc), loads/stores, closure
// bindings, defer registration and exit points. This package adds what go/ssa does not
// know: which values are resources, what each memory cell holds at each point, whether
// each resource is open or closed, which deferred calls are pending, and - at every exit -
// which resource each pending defer actually acts on.
package analysis

import (
	"go/types"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// apiKind classifies a callee against the known resource API ("Models and rules" box).
type apiKind int

const (
	apiNone apiKind = iota
	apiAcquire
	apiRelease
	apiUse
	apiExit // os.Exit / log.Fatal*: terminates without running defers
)

// ---------------------------------------------------------------- resource kinds
//
// The resource model is a table: each kind names its Go type, how it is acquired, which
// methods release it, and what a second release means. Files were the first kind; database
// transactions, result sets, prepared statements, connections and DB handles follow the same
// acquire / use / release protocol, so the dataflow analysis is shared and only this table and
// the release semantics differ.

// ResKind describes one kind of resource.
type ResKind struct {
	Name     string          // file | tx | rows | stmt | conn | db
	Pkg, Typ string          // the pointer-to-named type: *Pkg.Typ
	Release  map[string]bool // methods that end the resource
	// Second says what a release of an already-released resource does:
	//   "error"   - an error / undefined, the program should not rely on it (double Close of a file)
	//   "noop"    - defined no-op for these methods (Rows/Stmt/DB Close are idempotent;
	//               Tx.Rollback after Commit returns ErrTxDone and does nothing)
	Second   string
	NoopOps  map[string]bool // methods whose repeated call is the defined no-op (Second == "noop")
}

var resKinds = []*ResKind{
	{Name: "file", Pkg: "os", Typ: "File", Release: map[string]bool{"Close": true}, Second: "error"},
	{Name: "tx", Pkg: "database/sql", Typ: "Tx", Release: map[string]bool{"Commit": true, "Rollback": true}, Second: "noop", NoopOps: map[string]bool{"Rollback": true}},
	{Name: "rows", Pkg: "database/sql", Typ: "Rows", Release: map[string]bool{"Close": true}, Second: "noop", NoopOps: map[string]bool{"Close": true}},
	{Name: "stmt", Pkg: "database/sql", Typ: "Stmt", Release: map[string]bool{"Close": true}, Second: "noop", NoopOps: map[string]bool{"Close": true}},
	{Name: "conn", Pkg: "database/sql", Typ: "Conn", Release: map[string]bool{"Close": true}, Second: "error"},
	{Name: "db", Pkg: "database/sql", Typ: "DB", Release: map[string]bool{"Close": true}, Second: "noop", NoopOps: map[string]bool{"Close": true}},
}

// acquireFuncs are package-level functions that return a fresh resource (and an error).
var acquireFuncs = map[string]bool{
	"os.Open": true, "os.OpenFile": true, "os.Create": true, "os.CreateTemp": true, "os.OpenInRoot": true,
	"database/sql.Open": true, "database/sql.OpenDB": true,
}

// acquireMethods: receiver type name . method -> acquires a fresh resource.
var acquireMethods = map[string]bool{
	"DB.Begin": true, "DB.BeginTx": true, "Conn.BeginTx": true,
	"DB.Query": true, "DB.QueryContext": true, "Tx.Query": true, "Tx.QueryContext": true,
	"Conn.QueryContext": true, "Stmt.Query": true, "Stmt.QueryContext": true,
	"DB.Prepare": true, "DB.PrepareContext": true, "Tx.Prepare": true, "Tx.PrepareContext": true,
	"Conn.PrepareContext": true, "DB.Conn": true,
}

// kindOf returns the resource kind of type t (a pointer to a modeled named type), or nil.
func kindOf(t types.Type) *ResKind {
	p, ok := types.Unalias(t).(*types.Pointer)
	if !ok {
		return nil
	}
	n, ok := types.Unalias(p.Elem()).(*types.Named)
	if !ok {
		return nil
	}
	o := n.Obj()
	if o.Pkg() == nil {
		return nil
	}
	for _, k := range resKinds {
		if o.Pkg().Path() == k.Pkg && o.Name() == k.Typ {
			return k
		}
	}
	return nil
}

func isResource(t types.Type) bool { return kindOf(t) != nil }

func isOSFile(t types.Type) bool {
	k := kindOf(t)
	return k != nil && k.Name == "file"
}

// acquiredKind: the kind of resource a call to fn returns, if fn is a modeled acquisition.
func acquiredKind(fn *ssa.Function) *ResKind {
	res := fn.Signature.Results()
	for i := 0; i < res.Len(); i++ {
		if k := kindOf(res.At(i).Type()); k != nil {
			return k
		}
	}
	return nil
}

func classifyAPI(fn *ssa.Function) apiKind {
	if fn == nil {
		return apiNone
	}
	obj, _ := fn.Object().(*types.Func)
	if obj == nil || obj.Pkg() == nil {
		return apiNone
	}
	path, name := obj.Pkg().Path(), obj.Name()
	recv := fn.Signature.Recv()
	if recv == nil {
		if acquireFuncs[path+"."+name] {
			return apiAcquire
		}
		if (path == "os" && name == "Exit") || (path == "log" && (name == "Fatal" || name == "Fatalf" || name == "Fatalln")) {
			return apiExit
		}
		return apiNone
	}
	k := kindOf(recv.Type())
	if k == nil {
		return apiNone
	}
	if acquireMethods[k.Typ+"."+name] && acquiredKind(fn) != nil {
		return apiAcquire // also a use of the receiver (tx.Query uses tx, acquires rows)
	}
	if k.Release[name] {
		return apiRelease
	}
	return apiUse
}

// releaseOp returns the method name of a modeled release (Close, Commit, Rollback).
func releaseOp(fn *ssa.Function) string {
	if obj, _ := fn.Object().(*types.Func); obj != nil {
		return obj.Name()
	}
	return ""
}

// mayHold reports whether a value of type t can (transitively) refer to a resource.
// Interfaces other than `error` may hold anything; func values are handled separately.
func mayHold(t types.Type) bool { return mayHoldSeen(t, map[types.Type]bool{}) }

func mayHoldSeen(t types.Type, seen map[types.Type]bool) bool {
	t = types.Unalias(t)
	if seen[t] {
		return false
	}
	seen[t] = true
	if isResource(t) {
		return true
	}
	switch u := t.(type) {
	case *types.Named:
		if o := u.Obj(); o.Pkg() == nil && o.Name() == "error" {
			return false
		}
		return mayHoldSeen(u.Underlying(), seen)
	case *types.Pointer:
		return mayHoldSeen(u.Elem(), seen)
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if mayHoldSeen(u.Field(i).Type(), seen) {
				return true
			}
		}
	case *types.Interface:
		return true
	case *types.Slice:
		return mayHoldSeen(u.Elem(), seen)
	case *types.Array:
		return mayHoldSeen(u.Elem(), seen)
	case *types.Map:
		return mayHoldSeen(u.Elem(), seen) || mayHoldSeen(u.Key(), seen)
	case *types.Chan:
		return mayHoldSeen(u.Elem(), seen)
	case *types.Tuple:
		for i := 0; i < u.Len(); i++ {
			if mayHoldSeen(u.At(i).Type(), seen) {
				return true
			}
		}
	}
	return false
}

func isErrorType(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() == nil && n.Obj().Name() == "error"
}

func isBool(t types.Type) bool {
	b, ok := types.Unalias(t).Underlying().(*types.Basic)
	return ok && b.Kind() == types.Bool
}

// ---------------------------------------------------------------- standard-library model
//
// A resource passed to the standard library would otherwise reach "a callee with no analyzable
// body", and the resource could no longer be followed (this was the main source of category C
// in the real-world corpus). The standard library's I/O functions follow a small number of
// documented ownership conventions, which this table records:
//   borrow  - the callee uses the resource during the call and keeps no reference
//             (io.Copy, io.ReadAll, fmt.Fprintf, (*bufio.Reader).ReadString, ...);
//   wrap    - the result holds a reference to the resource but does not own it: closing the
//             wrapper does not close the resource (bufio.NewReader, gzip.NewReader,
//             json.NewDecoder, io.TeeReader, ...); the result aliases the resource;
//   retain  - the callee stores the resource beyond the call (container/list, sync.Pool,
//             runtime.SetFinalizer, http.Serve, ...): it escapes, as before.

// stdRetain: standard-library functions/methods that keep a reference beyond the call.
var stdRetain = map[string]bool{
	"container/list": true, "container/heap": true, "container/ring": true,
	"sync.Pool.Put": true, "sync.Map.Store": true, "sync.Map.LoadOrStore": true, "sync.Map.Swap": true,
	"sync/atomic.Value.Store": true, "sync/atomic.Value.Swap": true, "sync/atomic.Pointer.Store": true,
	"runtime.SetFinalizer": true, "runtime.AddCleanup": true, "context.WithValue": true,
	"net/http.Serve": true, "net/http.ServeTLS": true, "reflect": true, "unsafe": true,
	"os/signal": true, "time.AfterFunc": true, "sync.Once.Do": true, "sync.OnceFunc": true,
}

func isStdPath(path string) bool {
	first := path
	if i := strings.Index(path, "/"); i >= 0 {
		first = path[:i]
	}
	return !strings.Contains(first, ".") && path != "main"
}

// stdModel classifies a call to a standard-library function: "" (not modeled: unknown callee),
// "borrow", "wrap" or "retain".
func stdModel(fn *ssa.Function) string {
	obj, _ := fn.Object().(*types.Func)
	if obj == nil || obj.Pkg() == nil || !isStdPath(obj.Pkg().Path()) {
		return ""
	}
	path, name := obj.Pkg().Path(), obj.Name()
	key := path + "." + name
	if recv := fn.Signature.Recv(); recv != nil {
		t := recv.Type()
		if p, ok := types.Unalias(t).(*types.Pointer); ok {
			t = p.Elem()
		}
		if n, ok := types.Unalias(t).(*types.Named); ok {
			key = path + "." + n.Obj().Name() + "." + name
		}
	}
	if stdRetain[path] || stdRetain[key] {
		return "retain"
	}
	// a func-typed parameter would be called by the library: not modeled
	params := fn.Signature.Params()
	for i := 0; i < params.Len(); i++ {
		if _, ok := types.Unalias(params.At(i).Type()).Underlying().(*types.Signature); ok {
			return ""
		}
	}
	res := fn.Signature.Results()
	for i := 0; i < res.Len(); i++ {
		t := types.Unalias(res.At(i).Type())
		if isErrorType(t) {
			continue
		}
		switch t.Underlying().(type) {
		case *types.Pointer, *types.Interface, *types.Struct:
			if fn.Signature.Recv() == nil {
				return "wrap" // constructor-like: the result may hold the resource
			}
		}
	}
	return "borrow"
}

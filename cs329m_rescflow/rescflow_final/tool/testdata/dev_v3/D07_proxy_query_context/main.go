// Adapted from shogo82148/go-sql-proxy conn.go (Conn.QueryContext), commit 9c1c7fb.
// Conn.QueryContext is unchanged. The proxy's hooks machinery is cut down to the
// three query hooks (preQuery / query / postQuery) with the same getHooks lookup;
// the wrapped driver.Conn is fakedb's own connection, reached through sql.Conn.Raw.
// main owns the returned driver.Rows and closes it, as database/sql would.

package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"os"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

// Conn adds hook points into "database/sql/driver".Conn.
type Conn struct {
	Conn  driver.Conn
	Proxy *Proxy
}

// Query executes a query that may return rows.
// NOT SUPPORTED: use QueryContext instead
func (conn *Conn) Query(query string, args []driver.Value) (driver.Rows, error) {
	panic("not supported")
}

// QueryContext executes a query that may return rows.
// It wil trigger PreQuery, Query, PostQuery hooks.
//
// If the original connection does not satisfy "database/sql/driver".QueryerContext nor "database/sql/driver".Queryer, it return ErrSkip error.
func (conn *Conn) QueryContext(c context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	queryer, qok := conn.Conn.(driver.Queryer)
	queryerCtx, qCtxOk := conn.Conn.(driver.QueryerContext)
	if !qok && !qCtxOk {
		return nil, driver.ErrSkip
	}

	var stmt = &Stmt{
		QueryString: query,
		Proxy:       conn.Proxy,
		Conn:        conn,
	}
	var ctx interface{}
	var err error
	var rows driver.Rows
	hooks := conn.Proxy.getHooks(c)
	if hooks != nil {
		defer func() { hooks.postQuery(c, ctx, stmt, args, rows, err) }()
		if ctx, err = hooks.preQuery(c, stmt, args); err != nil {
			return nil, err
		}
	}

	// call the original method.
	if queryerCtx != nil {
		rows, err = queryerCtx.QueryContext(c, stmt.QueryString, args) // RF:acquire R
	} else {
		select {
		default:
		case <-c.Done():
			return nil, c.Err()
		}
		dargs, err0 := namedValuesToValues(args)
		if err0 != nil {
			return nil, err0
		}
		rows, err = queryer.Query(stmt.QueryString, dargs) // RF:acquire R
	}
	if err != nil {
		return nil, err
	}

	if hooks != nil {
		if err = hooks.query(c, ctx, stmt, args, rows); err != nil {
			rows.Close() // RF:release R
			return nil, err
		}
	}

	return rows, nil
}

// ---- stand-ins for the rest of go-sql-proxy ----

type Stmt struct {
	Stmt        driver.Stmt
	QueryString string
	Proxy       *Proxy
	Conn        *Conn
}

type Proxy struct {
	hooks hooks
}

type contextHooksKey struct{}

func (p *Proxy) getHooks(ctx context.Context) hooks {
	if h, ok := ctx.Value(contextHooksKey{}).(hooks); ok {
		// Make the caller nil check easy.
		if h == (*HooksContext)(nil) {
			return nil
		}
		return h
	}
	return p.hooks
}

type hooks interface {
	preQuery(c context.Context, stmt *Stmt, args []driver.NamedValue) (interface{}, error)
	query(c context.Context, ctx interface{}, stmt *Stmt, args []driver.NamedValue, rows driver.Rows) error
	postQuery(c context.Context, ctx interface{}, stmt *Stmt, args []driver.NamedValue, rows driver.Rows, err error) error
}

type HooksContext struct {
	PreQuery  func(c context.Context, stmt *Stmt, args []driver.NamedValue) (interface{}, error)
	Query     func(c context.Context, ctx interface{}, stmt *Stmt, args []driver.NamedValue, rows driver.Rows) error
	PostQuery func(c context.Context, ctx interface{}, stmt *Stmt, args []driver.NamedValue, rows driver.Rows, err error) error
}

func (h *HooksContext) preQuery(c context.Context, stmt *Stmt, args []driver.NamedValue) (interface{}, error) {
	if h == nil || h.PreQuery == nil {
		return nil, nil
	}
	return h.PreQuery(c, stmt, args)
}

func (h *HooksContext) query(c context.Context, ctx interface{}, stmt *Stmt, args []driver.NamedValue, rows driver.Rows) error {
	if h == nil || h.Query == nil {
		return nil
	}
	return h.Query(c, ctx, stmt, args, rows)
}

func (h *HooksContext) postQuery(c context.Context, ctx interface{}, stmt *Stmt, args []driver.NamedValue, rows driver.Rows, err error) error {
	if h == nil || h.PostQuery == nil {
		return nil
	}
	return h.PostQuery(c, ctx, stmt, args, rows, err)
}

func namedValuesToValues(args []driver.NamedValue) ([]driver.Value, error) {
	var err error
	ret := make([]driver.Value, len(args))
	for _, arg := range args {
		if len(arg.Name) > 0 {
			err = errors.New("proxy: driver does not support the use of Named Parameters")
		}
		ret[arg.Ordinal-1] = arg.Value
	}
	return ret, err
}

// legacyConn exposes only the context-free driver.Queryer of the wrapped connection.
type legacyConn struct {
	driver.Conn
	inner driver.QueryerContext
}

func (l legacyConn) Query(query string, args []driver.Value) (driver.Rows, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, a := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return l.inner.QueryContext(context.Background(), query, nv)
}

// bareConn exposes neither Queryer nor QueryerContext.
type bareConn struct{ driver.Conn }

// ---- driver ----

func newHooks() *HooksContext {
	return &HooksContext{
		PreQuery: func(c context.Context, stmt *Stmt, args []driver.NamedValue) (interface{}, error) {
			fmt.Println("hook preQuery", stmt.QueryString)
			if mode == "prefail" {
				return nil, errors.New("pre-query rejected")
			}
			return "trace-1", nil
		},
		Query: func(c context.Context, ctx interface{}, stmt *Stmt, args []driver.NamedValue, rows driver.Rows) error {
			fmt.Println("hook query", ctx, rows != nil)
			if mode == "hookfail" {
				return errors.New("query hook failed")
			}
			return nil
		},
		PostQuery: func(c context.Context, ctx interface{}, stmt *Stmt, args []driver.NamedValue, rows driver.Rows, err error) error {
			fmt.Println("hook postQuery", ctx, "rows", rows != nil, "err", err != nil)
			return nil
		},
	}
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	db, err := sql.Open("fakedb", "")
	if err != nil {
		fmt.Println("open failed")
		os.Exit(1)
	}
	defer db.Close()
	sc, err := db.Conn(context.Background())
	if err != nil {
		fmt.Println("conn failed")
		return
	}
	defer sc.Close()

	proxy := &Proxy{hooks: newHooks()}
	if mode == "nohooks" {
		proxy.hooks = nil
	}
	c := context.Background()
	if mode == "ctxnil" {
		c = context.WithValue(c, contextHooksKey{}, (*HooksContext)(nil))
	}
	args := []driver.NamedValue{{Ordinal: 1, Value: int64(7)}}
	if mode == "named" {
		args[0].Name = "id"
	}
	if mode == "canceled" {
		cc, cancel := context.WithCancel(c)
		cancel()
		c = cc
	}

	err = sc.Raw(func(dc any) error {
		inner := dc.(driver.Conn)
		switch mode {
		case "legacy", "named", "canceled":
			inner = legacyConn{Conn: inner, inner: dc.(driver.QueryerContext)}
		case "noqueryer":
			inner = bareConn{Conn: inner}
		}
		pc := &Conn{Conn: inner, Proxy: proxy}
		rows, err := pc.QueryContext(c, "SELECT v FROM t WHERE id = ?", args)
		fmt.Println("query-returned rows", rows != nil, "err", err != nil, "skip", err == driver.ErrSkip)
		if err != nil {
			return err
		}
		dest := make([]driver.Value, len(rows.Columns()))
		for rows.Next(dest) != io.EOF {
			fmt.Println("row", dest[0])
		}
		return rows.Close()
	})
	fmt.Println("result-error", err != nil)
	fmt.Println("returned")
}

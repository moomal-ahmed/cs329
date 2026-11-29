// Package fakedb is a tiny in-process database/sql driver for RescFlow's transaction
// experiments. It stands in for a real database the way the input file stands in for a disk:
// every call that reaches the driver is printed, so a program's database-level behaviour
// (which transactions begin, commit and roll back, and in what order) is observable on
// stdout, exactly like the OS-level open/close trace for files.
//
// rescflow_rt::sql mirrors this driver and database/sql's own bookkeeping (for example,
// Rollback after Commit returns sql.ErrTxDone without reaching the driver), so a Go program
// and its Rust translation print the same lines.
//
// Fault injection (the counterpart of strace's inject=): RF_FAKEDB_FAIL is a comma-separated
// list of op:k, meaning "the k-th call of op fails"; ops are begin, exec, query, commit,
// rollback. A failing commit or rollback still ends the transaction, as real drivers do.
//
//	import _ "example.com/rescflow/internal/fakedb"
//	db, err := sql.Open("fakedb", "")
package fakedb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
)

func init() { sql.Register("fakedb", drv{}) }

var (
	mu     sync.Mutex
	counts = map[string]int{}
	nextTx int
	fails  = parseFails(os.Getenv("RF_FAKEDB_FAIL"))
)

func parseFails(s string) map[string]int {
	m := map[string]int{}
	for _, part := range strings.Split(s, ",") {
		op, k, ok := strings.Cut(strings.TrimSpace(part), ":")
		if !ok {
			continue
		}
		if n, err := strconv.Atoi(k); err == nil {
			m[op] = n
		}
	}
	return m
}

// step counts one call of op and reports whether it is the injected failure.
func step(op string) bool {
	counts[op]++
	return fails[op] == counts[op]
}

func logf(format string, a ...any) { fmt.Printf("[db] "+format+"\n", a...) }

type drv struct{}

func (drv) Open(string) (driver.Conn, error) { return &conn{}, nil }

type conn struct{}

func (c *conn) Prepare(q string) (driver.Stmt, error) { return &stmt{q: q}, nil }
func (c *conn) Close() error                          { return nil }
func (c *conn) Begin() (driver.Tx, error)             { return c.BeginTx(context.Background(), driver.TxOptions{}) }

func (c *conn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	mu.Lock()
	defer mu.Unlock()
	if step("begin") {
		logf("begin failed")
		return nil, errors.New("fakedb: begin failed")
	}
	nextTx++
	logf("begin T%d", nextTx)
	return &tx{id: nextTx}, nil
}

// ExecContext / QueryContext let database/sql skip Prepare.
func (c *conn) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	mu.Lock()
	defer mu.Unlock()
	if step("exec") {
		logf("exec failed: %s", q)
		return nil, errors.New("fakedb: exec failed")
	}
	logf("exec: %s%s", q, fmtArgs(args))
	return driver.RowsAffected(1), nil
}

func (c *conn) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	mu.Lock()
	defer mu.Unlock()
	if step("query") {
		logf("query failed: %s", q)
		return nil, errors.New("fakedb: query failed")
	}
	logf("query: %s%s", q, fmtArgs(args))
	return &rows{n: 2}, nil
}

func fmtArgs(args []driver.NamedValue) string {
	if len(args) == 0 {
		return ""
	}
	var p []string
	for _, a := range args {
		p = append(p, fmt.Sprint(a.Value))
	}
	return " [" + strings.Join(p, ", ") + "]"
}

type tx struct{ id int }

func (t *tx) Commit() error {
	mu.Lock()
	defer mu.Unlock()
	if step("commit") {
		logf("commit T%d failed", t.id)
		return errors.New("fakedb: commit failed")
	}
	logf("commit T%d", t.id)
	return nil
}

func (t *tx) Rollback() error {
	mu.Lock()
	defer mu.Unlock()
	if step("rollback") {
		logf("rollback T%d failed", t.id)
		return errors.New("fakedb: rollback failed")
	}
	logf("rollback T%d", t.id)
	return nil
}

type stmt struct{ q string }

func (s *stmt) Close() error  { return nil }
func (s *stmt) NumInput() int { return -1 }
func (s *stmt) Exec(args []driver.Value) (driver.Result, error) {
	return (&conn{}).ExecContext(context.Background(), s.q, named(args))
}
func (s *stmt) Query(args []driver.Value) (driver.Rows, error) {
	return (&conn{}).QueryContext(context.Background(), s.q, named(args))
}

func named(args []driver.Value) []driver.NamedValue {
	n := make([]driver.NamedValue, len(args))
	for i, a := range args {
		n[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return n
}

type rows struct{ i, n int }

func (r *rows) Columns() []string { return []string{"v"} }
func (r *rows) Close() error {
	mu.Lock()
	defer mu.Unlock()
	logf("rows closed")
	return nil
}
func (r *rows) Next(dest []driver.Value) error {
	if r.i >= r.n {
		return io.EOF
	}
	r.i++
	dest[0] = int64(r.i)
	return nil
}

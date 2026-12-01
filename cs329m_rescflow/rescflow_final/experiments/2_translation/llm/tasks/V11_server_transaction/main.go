// Adapted from go-goyave/goyave server.go (Server.Transaction). The GORM *gorm.DB is
// replaced by a minimal stand-in over database/sql that keeps GORM's chaining style:
// Begin returns a new handle carrying the transaction (or an Error), Rollback returns
// a handle whose Error field reports the outcome.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

// gormDB is a tiny stand-in for *gorm.DB.
type gormDB struct {
	sqlDB *sql.DB
	tx    *sql.Tx
	Error error
}

var errInvalidTransaction = errors.New("invalid transaction")

func (db *gormDB) Begin(opts ...*sql.TxOptions) *gormDB {
	var opt *sql.TxOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	tx, err := db.sqlDB.BeginTx(context.Background(), opt)
	return &gormDB{sqlDB: db.sqlDB, tx: tx, Error: err}
}

func (db *gormDB) Rollback() *gormDB {
	if db.tx == nil {
		return &gormDB{sqlDB: db.sqlDB, Error: errInvalidTransaction}
	}
	return &gormDB{sqlDB: db.sqlDB, Error: db.tx.Rollback()}
}

func (db *gormDB) Exec(query string, args ...any) *gormDB {
	if db.Error != nil {
		return db
	}
	var err error
	if db.tx != nil {
		_, err = db.tx.Exec(query, args...)
	} else {
		_, err = db.sqlDB.Exec(query, args...)
	}
	return &gormDB{sqlDB: db.sqlDB, tx: db.tx, Error: err}
}

type Server struct {
	db *gormDB
}

// Transaction makes it so all DB requests are run inside a transaction.
//
// Returns the rollback function. When you are done, call this function to
// complete the transaction and roll it back. This will also restore the original
// DB so it can be used again out of the transaction.
//
// This is used for tests. This operation is not concurrently safe.
func (s *Server) Transaction(opts ...*sql.TxOptions) func() {
	if s.db == nil {
		panic(errors.New("no database connection"))
	}
	ogDB := s.db
	s.db = s.db.Begin(opts...)
	return func() {
		err := s.db.Rollback().Error
		s.db = ogDB
		if err != nil {
			panic(err)
		}
	}
}

// testCase mimics a test that wraps its database work in s.Transaction().
func testCase(s *Server) {
	rollback := s.Transaction()
	defer rollback()
	fmt.Println("in transaction", s.db.tx != nil)
	res := s.db.Exec("INSERT INTO users (name) VALUES (?)", "alice")
	fmt.Println("insert err", res.Error != nil)
	res = s.db.Exec("UPDATE users SET name = ? WHERE id = ?", "bob", 1)
	fmt.Println("update err", res.Error != nil)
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
	s := &Server{db: &gormDB{sqlDB: db}}
	if mode == "nodb" {
		s.db = nil
	}
	testCase(s)
	fmt.Println("restored", s.db != nil && s.db.tx == nil)
	fmt.Println("returned")
}

// Adapted from timescale/timescaledb-parallel-copy pkg/csvcopy/db.go (CopyFromLines),
// commit 2ea6d92. pgx's stdlib.Conn / PgConn.CopyFrom are replaced by a stand-in that
// wraps the fakedb driver connection handed to conn.Raw: it parses the CSV lines and
// issues the COPY command through the driver (so fakedb prints it). main plays the
// caller's role from copyFromBatch: it acquires the *sql.Conn and defers its Close.

package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

// CopyFromLines bulk-loads data using the given copyCmd. lines must provide a
// set of complete lines of CSV data, including the end-of-line delimiters.
// Returns the number of rows inserted.
func CopyFromLines(ctx context.Context, conn *sql.Conn, lines io.Reader, copyCmd string) (int64, error) {
	var rowCount int64
	// pgx requires us to use the low-level API for a raw COPY FROM operation.
	err := conn.Raw(func(driverConn any) error {
		// Unfortunately there are three layers to unwrap here: the stdlib.Conn,
		// the pgx.Conn, and the pgconn.PgConn.
		pg := stdlibConn(driverConn).Conn().PgConn()

		result, err := pg.CopyFrom(ctx, lines, copyCmd)
		if err != nil {
			return err
		}

		rowCount = result.RowsAffected()
		return nil
	})
	return rowCount, err
}

// ---- stand-ins for pgx/v5 stdlib.Conn -> pgx.Conn -> pgconn.PgConn ----

type stdConn struct{ dc any }
type pgxConn struct{ dc any }
type pgConn struct{ dc any }

func stdlibConn(driverConn any) *stdConn { return &stdConn{dc: driverConn} }
func (c *stdConn) Conn() *pgxConn        { return &pgxConn{dc: c.dc} }
func (c *pgxConn) PgConn() *pgConn       { return &pgConn{dc: c.dc} }

type commandTag struct{ rows int64 }

func (t commandTag) RowsAffected() int64 { return t.rows }

// CopyFrom reads every CSV record from r, then sends the COPY statement (with the
// row count as its argument) to the server.
func (c *pgConn) CopyFrom(ctx context.Context, r io.Reader, sql string) (commandTag, error) {
	ex, ok := c.dc.(driver.ExecerContext)
	if !ok {
		return commandTag{}, errors.New("pgconn: connection does not support COPY")
	}
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	var n int64
	for {
		_, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return commandTag{}, fmt.Errorf("COPY data: %w", err)
		}
		n++
	}
	if _, err := ex.ExecContext(ctx, sql, []driver.NamedValue{{Ordinal: 1, Value: n}}); err != nil {
		return commandTag{}, err
	}
	return commandTag{rows: n}, nil
}

// ---- driver ----

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	ctx := context.Background()
	db, err := sql.Open("fakedb", "")
	if err != nil {
		fmt.Println("open failed")
		os.Exit(1)
	}
	defer db.Close()

	conn, err := db.Conn(ctx)
	if err != nil {
		fmt.Println("conn failed")
		return
	}
	defer conn.Close() //nolint:errcheck

	var lines io.Reader
	if mode == "badcsv" {
		lines = strings.NewReader("1,\"unterminated\n2,b\n")
	} else {
		f, err := os.Open(path)
		if err != nil {
			fmt.Println("input open failed")
			return
		}
		defer f.Close()
		lines = f
	}

	rowCount, err := CopyFromLines(ctx, conn, lines, "COPY metrics FROM STDIN WITH (FORMAT CSV)")
	fmt.Println("rows", rowCount)
	fmt.Println("result-error", err != nil)
	fmt.Println("returned")
}

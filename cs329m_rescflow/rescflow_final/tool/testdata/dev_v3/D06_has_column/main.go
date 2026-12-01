// Adapted from kenn-io/forge internal/db/migrations.go (hasColumn), commit 7fad08d.
// fakedb returns a single int column, while SQLite's PRAGMA table_info returns six.
// The adaptation scans the cid column from the driver and fills the other five
// fields from a stand-in table catalogue (pragmaTableInfo); in mode "wide" it uses
// the original six-destination Scan, which fails against the one-column result and
// exercises the Scan-error return. Query, deferred Close and the loop are unchanged.

package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

func hasColumn(
	db *sql.DB, tableName, columnName string,
) (bool, error) {
	rows, err := db.QueryContext(context.Background(), // RF:acquire R
		fmt.Sprintf(`PRAGMA table_info(%s)`, tableName),
	)
	if err != nil {
		return false, err
	}
	defer rows.Close() // RF:defer D1 R

	for rows.Next() {
		var (
			cid        int
			name       string
			columnType string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := scanTableInfo(rows, tableName,
			&cid, &name, &columnType, &notNull, &defaultVal, &pk,
		); err != nil {
			return false, err
		}
		if name == columnName {
			return true, nil
		}
	}

	return false, rows.Err()
}

// ---- stand-in for the remaining PRAGMA table_info columns ----

type columnInfo struct {
	name, columnType string
	notNull          int
	defaultVal       sql.NullString
	pk               int
}

// pragmaTableInfo maps table -> cid -> column description.
var pragmaTableInfo = map[string]map[int]columnInfo{
	"forge_workspaces": {
		1: {"id", "TEXT", 1, sql.NullString{}, 1},
		2: {"terminal_backend", "TEXT", 0, sql.NullString{String: "'tmux'", Valid: true}, 0},
	},
	"forge_sessions": {
		1: {"id", "TEXT", 1, sql.NullString{}, 1},
		2: {"workspace_id", "TEXT", 1, sql.NullString{}, 0},
	},
}

func scanTableInfo(rows *sql.Rows, table string, cid *int, name, columnType *string,
	notNull *int, defaultVal *sql.NullString, pk *int) error {
	if mode == "wide" {
		return rows.Scan(cid, name, columnType, notNull, defaultVal, pk)
	}
	if err := rows.Scan(cid); err != nil {
		return err
	}
	ci := pragmaTableInfo[table][*cid]
	*name, *columnType, *notNull, *defaultVal, *pk = ci.name, ci.columnType, ci.notNull, ci.defaultVal, ci.pk
	return nil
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

	table, column := "forge_workspaces", "terminal_backend"
	switch mode {
	case "first":
		column = "id"
	case "absent":
		table = "forge_sessions"
	}
	ok, err := hasColumn(db, table, column)
	fmt.Println("has-column", ok)
	fmt.Println("result-error", err != nil)
	fmt.Println("returned")
}

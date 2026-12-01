// Adapted from wakatime/wakatime-cli pkg/ai/sqlite_cursor.go (genericAISQLiteOrder).
package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

func aiSQLiteQuote(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// WITHOUT ROWID tables are stored in primary-key order. Explicitly order all
// other fallback scans as well so OFFSET resumes deterministically.
func genericAISQLiteOrder(ctx context.Context, db *sql.DB, table, rowID string) (string, []string, error) {
	if rowID != "" {
		return rowID, nil, nil
	}

	rows, err := db.QueryContext(ctx, "SELECT name FROM pragma_table_info(?) WHERE pk > 0 ORDER BY pk", table)
	if err != nil {
		return "", nil, err
	}

	var keys []string

	for rows.Next() {
		var key string
		var err error
		if mode == "badscan" {
			var extra string
			err = rows.Scan(&key, &extra)
		} else {
			err = rows.Scan(&key)
		}
		if err != nil {
			_ = rows.Close()
			return "", nil, err
		}

		keys = append(keys, key)
	}

	err = rows.Err()
	_ = rows.Close()

	if err != nil {
		return "", nil, err
	}

	columns := slices.Clone(keys)
	if len(columns) == 0 {
		// All rowid aliases can be shadowed even without a declared primary key.
		rows, err := db.QueryContext(ctx, "SELECT * FROM "+aiSQLiteQuote(table)+" LIMIT 0") // nolint:gosec
		if err != nil {
			return "", nil, err
		}

		columns, err = rows.Columns()
		_ = rows.Close()

		if err != nil {
			return "", nil, err
		}
	}

	for i, column := range columns {
		columns[i] = aiSQLiteQuote(column)
	}

	return strings.Join(columns, ", "), keys, nil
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
	rowID := ""
	if mode == "rowid" {
		rowID = "rowid"
	}
	order, keys, err := genericAISQLiteOrder(context.Background(), db, `chat "messages"`, rowID)
	fmt.Println("order", order)
	fmt.Println("keys", strings.Join(keys, ","), len(keys))
	fmt.Println("err", err != nil)
	fmt.Println("returned")
}

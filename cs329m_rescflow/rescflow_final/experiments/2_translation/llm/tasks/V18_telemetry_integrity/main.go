// Adapted from AlchemillaHQ/Sylve internal/db/telemetry.go (checkTelemetryDatabaseIntegrity).
// fakedb answers PRAGMA quick_check with the integers 1 and 2, which scan as the
// strings "1" and "2"; in mode "ok" a fixture maps them to SQLite's "ok" answer.
package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

var errTelemetryDatabaseCorrupt = errors.New("telemetry database is corrupt")

func scanResult(rows *sql.Rows, result *string) error {
	if err := rows.Scan(result); err != nil {
		return err
	}
	if mode == "ok" {
		*result = " OK "
	}
	return nil
}

func checkTelemetryDatabaseIntegrity(sqlDB *sql.DB) error {
	rows, err := sqlDB.Query("PRAGMA quick_check(1)")
	if err != nil {
		return fmt.Errorf("check telemetry database integrity: %w", err)
	}
	defer rows.Close()

	checked := false
	for rows.Next() {
		checked = true
		var result string
		if err := scanResult(rows, &result); err != nil {
			return fmt.Errorf("read telemetry database integrity result: %w", err)
		}
		if !strings.EqualFold(strings.TrimSpace(result), "ok") {
			return fmt.Errorf("%w: %s", errTelemetryDatabaseCorrupt, result)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("check telemetry database integrity: %w", err)
	}
	if !checked {
		return fmt.Errorf("%w: quick_check returned no result", errTelemetryDatabaseCorrupt)
	}
	return nil
}

func isTelemetryDatabaseCorruption(err error) bool {
	return errors.Is(err, errTelemetryDatabaseCorrupt)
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
	err = checkTelemetryDatabaseIntegrity(db)
	fmt.Println("integrity err", err != nil, "corrupt", isTelemetryDatabaseCorruption(err))
	if err != nil {
		fmt.Println(err)
	}
	fmt.Println("returned")
}

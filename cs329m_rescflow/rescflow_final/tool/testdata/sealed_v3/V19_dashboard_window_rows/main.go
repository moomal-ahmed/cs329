// Adapted from dataiku/kiji-proxy src/backend/pii/database.go
// (SQLitePIIMappingDB.DashboardWindowRows, scanMetricsSeedRows). fakedb returns one
// integer column per row; timestamp/model/detected_pii come from a fixture table.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

type LogEntry struct {
	PIIType    string  `json:"pii_type"`
	Confidence float64 `json:"confidence"`
}

type MetricsSeedRow struct {
	Timestamp   time.Time
	Model       string
	Types       []string
	Confidences []float64
}

type SQLitePIIMappingDB struct {
	db *sql.DB
}

type logFixture struct {
	timestamp string
	model     sql.NullString
	detected  string
}

var fixtures = map[int64]logFixture{
	1: {"2026-02-01 08:15:00", sql.NullString{String: "gpt-4o", Valid: true}, `[{"pii_type":"EMAIL","confidence":0.98},{"pii_type":"PHONE","confidence":0.7}]`},
	2: {"2026-02-02 19:40:00", sql.NullString{}, `[{"pii_type":"SSN","confidence":0.91}]`},
}

func scanLogRow(rows *sql.Rows, timestamp *string, model *sql.NullString, detected *string) error {
	var n int64
	var err error
	if mode == "badscan" {
		var extra int64
		err = rows.Scan(&n, &extra)
	} else {
		err = rows.Scan(&n)
	}
	if err != nil {
		return err
	}
	f := fixtures[n]
	*timestamp, *model, *detected = f.timestamp, f.model, f.detected
	return nil
}

// DashboardWindowRows returns the privacy-safe projection of every proxied
// ("request_masked") request at or after `since`, ordered oldest first. A zero
// `since` returns the full history.
func (s *SQLitePIIMappingDB) DashboardWindowRows(ctx context.Context, since time.Time) ([]MetricsSeedRow, error) {
	const base = `SELECT timestamp, model, detected_pii FROM logs WHERE direction = 'request_masked'`

	var (
		rows *sql.Rows
		err  error
	)
	if since.IsZero() {
		rows, err = s.db.QueryContext(ctx, base+` ORDER BY timestamp ASC`)
	} else {
		// Stored timestamps use SQLite datetime('now') (UTC "YYYY-MM-DD HH:MM:SS");
		// compare against the same fixed-width format so the string compare is
		// chronological.
		rows, err = s.db.QueryContext(ctx, base+` AND timestamp >= ? ORDER BY timestamp ASC`, since.UTC().Format("2006-01-02 15:04:05"))
	}
	if err != nil {
		return nil, fmt.Errorf("failed to query dashboard window rows: %w", err)
	}
	defer rows.Close()

	return scanMetricsSeedRows(rows)
}

// scanMetricsSeedRows scans rows of (timestamp, model, detected_pii) into the
// privacy-safe MetricsSeedRow projection.
func scanMetricsSeedRows(rows *sql.Rows) ([]MetricsSeedRow, error) {
	var out []MetricsSeedRow
	for rows.Next() {
		var timestamp string
		var model sql.NullString
		var detectedPIIJSON string

		if err := scanLogRow(rows, &timestamp, &model, &detectedPIIJSON); err != nil {
			return nil, fmt.Errorf("failed to scan metrics seed row: %w", err)
		}

		var detected []LogEntry
		if len(detectedPIIJSON) > 0 {
			if err := json.Unmarshal([]byte(detectedPIIJSON), &detected); err != nil {
				// Skip a malformed row rather than failing the whole query.
				continue
			}
		}

		types := make([]string, 0, len(detected))
		confs := make([]float64, 0, len(detected))
		for _, e := range detected {
			types = append(types, e.PIIType)
			confs = append(confs, e.Confidence)
		}

		parsedTime, err := time.Parse("2006-01-02 15:04:05", timestamp)
		if err != nil {
			fmt.Printf("[SQLiteDB] Skipping metrics seed row with unparseable timestamp %q\n", timestamp)
			continue
		}

		row := MetricsSeedRow{Timestamp: parsedTime, Types: types, Confidences: confs}
		if model.Valid {
			row.Model = model.String
		}
		out = append(out, row)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate metrics seed rows: %w", err)
	}
	return out, nil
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
	switch mode {
	case "badts":
		f := fixtures[2]
		f.timestamp = "02/02/2026 7pm"
		fixtures[2] = f
	case "badjson":
		f := fixtures[1]
		f.detected = "{not json"
		fixtures[1] = f
	}
	var since time.Time
	if mode == "since" {
		since = time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	}
	s := &SQLitePIIMappingDB{db: db}
	out, err := s.DashboardWindowRows(context.Background(), since)
	fmt.Println("rows", len(out), "err", err != nil)
	for _, r := range out {
		fmt.Println(r.Timestamp.Format(time.RFC3339), "model="+r.Model, strings.Join(r.Types, ","), r.Confidences)
	}
	fmt.Println("returned")
}

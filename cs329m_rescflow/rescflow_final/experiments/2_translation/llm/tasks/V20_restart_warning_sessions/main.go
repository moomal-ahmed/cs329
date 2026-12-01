// Adapted from clawbench-dev/clawbench internal/service/database.go
// (sessionsEndingOnRestartWarning). store.ReadDB() and the model config are
// package-level stand-ins; slog is replaced by fmt.
package main

import (
	"database/sql"
	"fmt"
	"os"
	"strings"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

// model stand-in.
var model = struct {
	ChatRestartResumeWindowMinutes    int
	DefaultRestartResumeWindowMinutes int
}{ChatRestartResumeWindowMinutes: 30, DefaultRestartResumeWindowMinutes: 120}

// store stand-in.
var readDB *sql.DB

type storeT struct{}

func (storeT) ReadDB() *sql.DB { return readDB }

var store storeT

func sessionsEndingOnRestartWarning() []string {
	windowMinutes := model.ChatRestartResumeWindowMinutes
	// A negative value is unrepresentable (PATCH rejects it); treat it as the
	// default rather than letting it invert the comparison.
	if windowMinutes < 0 {
		windowMinutes = model.DefaultRestartResumeWindowMinutes
	}

	query := `SELECT h.session_id FROM chat_history h JOIN (SELECT session_id, MAX(id) AS last_id FROM chat_history WHERE role = 'assistant' GROUP BY session_id) last ON last.session_id = h.session_id AND last.last_id = h.id JOIN chat_sessions s ON s.id = h.session_id AND s.archived = 0 WHERE h.content LIKE '%"reason":"restart"%' AND h.session_id IS NOT NULL AND h.session_id <> ''`
	args := []any{}
	if windowMinutes > 0 {
		query += " AND COALESCE(h.completed_at, h.created_at) > datetime('now', ?)"
		args = append(args, fmt.Sprintf("-%d minutes", windowMinutes))
	}
	rows, err := store.ReadDB().Query(query, args...)
	if err != nil {
		// A failed scan must not abort startup: the streaming=1 signal above is
		// already recorded, and this is the secondary path.
		fmt.Println("restart resume: could not scan restart warnings", err != nil)
		return nil
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var sessionID string
		var err error
		if mode == "badscan" {
			var extra string
			err = rows.Scan(&sessionID, &extra)
		} else {
			err = rows.Scan(&sessionID)
		}
		if err != nil {
			continue
		}
		out = append(out, sessionID)
	}
	if err := rows.Err(); err != nil {
		fmt.Println("restart resume: restart-warning scan was partial", err != nil)
		return nil
	}
	return out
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
	readDB = db
	switch mode {
	case "nowindow":
		model.ChatRestartResumeWindowMinutes = 0
	case "negative":
		model.ChatRestartResumeWindowMinutes = -5
	}
	ids := sessionsEndingOnRestartWarning()
	fmt.Println("sessions", len(ids), strings.Join(ids, ","))
	fmt.Println("returned")
}

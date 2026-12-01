// Adapted from wgpsec/redc mod/scheduler.go (TaskScheduler.ListAllTasksFromDB, ListTasks).
// fakedb returns a single integer column per row, so the row's column values are
// looked up in a small fixture table keyed by that integer (see scanTask).
package main

import (
	"database/sql"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

type ScheduledTask struct {
	ID             string
	CaseID         string
	CaseName       string
	Action         string
	ScheduledAt    time.Time
	CreatedAt      time.Time
	Status         string
	Error          string
	RepeatType     string
	RepeatInterval int
	CompletedAt    time.Time
	SSHCommand     string
	TaskResult     string
	NotifyEnabled  bool
}

type TaskScheduler struct {
	mu    sync.RWMutex
	db    *sql.DB
	tasks map[string]*ScheduledTask
}

// fixedNow stands in for time.Now.
var fixedNow = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

// taskFixture holds the column values of the scheduled_tasks rows, keyed by row number.
type taskFixture struct {
	id, caseID, caseName, action, scheduledAt, createdAt, status string
	errorStr                                                     sql.NullString
	repeatType                                                   string
	repeatInterval                                               int
	completedAt                                                  sql.NullString
	sshCommand, taskResult                                       string
	notify                                                       int
}

var fixtures = map[int64]taskFixture{
	1: {"t-1", "c-9", "web", "start", "2026-03-11T08:00:00Z", "2026-03-09T08:00:00Z", "pending",
		sql.NullString{}, "", 0, sql.NullString{}, "", "", 1},
	2: {"t-2", "c-9", "web", "stop", "2026-03-08T08:00:00Z", "2026-03-07T08:00:00Z", "failed",
		sql.NullString{String: "ssh timeout", Valid: true}, "daily", 86400,
		sql.NullString{String: "2026-03-08T08:05:00Z", Valid: true}, "uptime", "", 0},
}

// scanTask fills the Scan destinations from the fixture row selected by the single fakedb column.
func scanTask(rows *sql.Rows, id, caseID, caseName, action, scheduledAt, createdAt, status *string,
	errorStr *sql.NullString, repeatType *string, repeatInterval *int, completedAt *sql.NullString,
	sshCommand, taskResult *string, notify *int) error {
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
	*id, *caseID, *caseName, *action = f.id, f.caseID, f.caseName, f.action
	*scheduledAt, *createdAt, *status = f.scheduledAt, f.createdAt, f.status
	*errorStr, *repeatType, *repeatInterval, *completedAt = f.errorStr, f.repeatType, f.repeatInterval, f.completedAt
	*sshCommand, *taskResult, *notify = f.sshCommand, f.taskResult, f.notify
	return nil
}

// ListTasks returns the in-memory tasks, newest schedule first.
func (s *TaskScheduler) ListTasks() []*ScheduledTask {
	s.mu.RLock()
	defer s.mu.RUnlock()

	tasks := make([]*ScheduledTask, 0, len(s.tasks))
	for _, task := range s.tasks {
		tasks = append(tasks, task)
	}
	sort.Slice(tasks, func(i, j int) bool {
		return tasks[i].ScheduledAt.After(tasks[j].ScheduledAt)
	})
	return tasks
}

// ListAllTasksFromDB 从数据库读取所有任务（含历史，最近 7 天）
func (s *TaskScheduler) ListAllTasksFromDB() []*ScheduledTask {
	if s.db == nil {
		return s.ListTasks()
	}

	cutoff := fixedNow.Add(-7 * 24 * time.Hour).Format(time.RFC3339)
	rows, err := s.db.Query(`SELECT id, case_id, case_name, action, scheduled_at, created_at, status, error, COALESCE(repeat_type, 'once'), COALESCE(repeat_interval, 0), completed_at, COALESCE(ssh_command, ''), COALESCE(task_result, ''), COALESCE(notify_enabled, 0) FROM scheduled_tasks WHERE created_at > ? OR status = 'pending' ORDER BY scheduled_at DESC`, cutoff)
	if err != nil {
		return s.ListTasks()
	}
	defer rows.Close()

	var tasks []*ScheduledTask
	for rows.Next() {
		task := &ScheduledTask{}
		var scheduledAtStr, createdAtStr string
		var errorStr, completedAtStr sql.NullString
		var notifyInt int

		err := scanTask(rows,
			&task.ID, &task.CaseID, &task.CaseName, &task.Action,
			&scheduledAtStr, &createdAtStr, &task.Status, &errorStr,
			&task.RepeatType, &task.RepeatInterval, &completedAtStr,
			&task.SSHCommand, &task.TaskResult, &notifyInt,
		)
		if err != nil {
			continue
		}

		task.NotifyEnabled = notifyInt != 0
		task.ScheduledAt, _ = time.Parse(time.RFC3339, scheduledAtStr)
		task.CreatedAt, _ = time.Parse(time.RFC3339, createdAtStr)
		if errorStr.Valid {
			task.Error = errorStr.String
		}
		if completedAtStr.Valid {
			task.CompletedAt, _ = time.Parse(time.RFC3339, completedAtStr.String)
		}
		if task.RepeatType == "" {
			task.RepeatType = "once"
		}
		tasks = append(tasks, task)
	}
	return tasks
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
	s := &TaskScheduler{db: db, tasks: map[string]*ScheduledTask{
		"mem-1": {ID: "mem-1", Status: "pending", RepeatType: "once", ScheduledAt: fixedNow.Add(time.Hour)},
		"mem-2": {ID: "mem-2", Status: "done", RepeatType: "once", ScheduledAt: fixedNow.Add(-time.Hour)},
	}}
	if mode == "nodb" {
		s.db = nil
	}
	tasks := s.ListAllTasksFromDB()
	fmt.Println("tasks", len(tasks))
	for _, t := range tasks {
		fmt.Println(t.ID, t.Status, t.RepeatType, t.RepeatInterval, t.ScheduledAt.Format(time.RFC3339),
			"err="+t.Error, "completed="+fmt.Sprint(!t.CompletedAt.IsZero()), "notify="+fmt.Sprint(t.NotifyEnabled))
	}
	fmt.Println("returned")
}

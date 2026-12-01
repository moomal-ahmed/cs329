// Adapted from liweiyi88/onedump binlog/syncer.go (syncResult.save).
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var mode string

const SyncResultFile = "rf-v02-binlog-sync.log" // The default binlog sync result filename

type syncResult struct {
	FinishedAt time.Time `json:"finished_at"`
	Files      []string  `json:"files"`
	Ok         bool      `json:"ok"`
	Error      string    `json:"error"`
}

// fixedNow stands in for time.Now so the output is deterministic.
var fixedNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func newSyncResult(files []string, err error) *syncResult {
	var syncError string
	var ok bool
	if err != nil {
		syncError = err.Error()
	} else {
		ok = true
	}

	return &syncResult{
		Files:      files,
		Error:      syncError,
		FinishedAt: fixedNow,
		Ok:         ok,
	}
}

func (s *syncResult) save(dir string, logFile string) error {
	encoded, err := json.Marshal(s)

	if err != nil {
		return fmt.Errorf("fail to encode sync result to json, error: %v", err)
	}

	resultFile := filepath.Join(dir, SyncResultFile)

	if strings.TrimSpace(logFile) != "" {
		resultFile = logFile
	}

	// Ensure the directory for the result file exists
	if err := os.MkdirAll(filepath.Dir(resultFile), 0o755); err != nil {
		return fmt.Errorf("fail to create result log directory, error: %v", err)
	}

	syncFile, err := os.OpenFile(resultFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	fmt.Println("open", filepath.Base(resultFile), err == nil)
	if err != nil {
		return fmt.Errorf("fail to open sync result file, error: %v", err)
	}

	defer func() {
		err := syncFile.Close()
		fmt.Println("close", filepath.Base(resultFile), err == nil)
		if err != nil {
			fmt.Println("fail to close sync file", syncFile.Name(), err)
		}
	}()

	data := append(encoded, []byte("\n")...)
	_, err = syncFile.Write(data)

	return err
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	dir := filepath.Dir(path)
	logFile := ""
	var syncErr error
	switch mode {
	case "logfile":
		logFile = path + ".v02/custom.log"
		defer os.RemoveAll(path + ".v02")
	case "baddir":
		logFile = filepath.Join(path, "under-a-file.log")
	case "failed":
		syncErr = errors.New("upload interrupted")
	}
	target := filepath.Join(dir, SyncResultFile)
	if logFile != "" {
		target = logFile
	}
	defer os.Remove(target)

	res := newSyncResult([]string{"binlog.000002", "binlog.000001"}, syncErr)
	for i := 0; i < 2; i++ {
		err := res.save(dir, logFile)
		fmt.Println("save", i, "err", err != nil)
		if err != nil {
			fmt.Println(err)
		}
	}
	if data, err := os.ReadFile(target); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			fmt.Println("logged", line)
		}
	}
	fmt.Println("returned")
}

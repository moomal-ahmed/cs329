package main

import (
	"database/sql"
	"fmt"
	"os"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

func scenario(db *sql.DB) {
	t1, err := db.Begin() // RF:acquire T1
	if !recordBegin("T1", err) { return }
	defer t1.Rollback() // RF:defer D1 T1
	t2, err := db.Begin() // RF:acquire T2
	if !recordBegin("T2", err) { return }
	defer t2.Rollback() // RF:defer D2 T2
	_, err = t1.Exec("INSERT INTO a VALUES (?)", 1)
	if !execOK("T1", err) { return }
	_, err = t2.Exec("INSERT INTO b VALUES (?)", 2)
	if !execOK("T2", err) { return }
	if mode == "first" {
		reportEnd("T1", "commit", t1.Commit())
		return
	}
	reportEnd("T2", "commit", t2.Commit())
	reportEnd("T1", "commit", t1.Commit())
}

func main() {
	if len(os.Args) < 2 { panic("pass input file path") }
	if len(os.Args) > 2 { mode = os.Args[2] }
	db, err := sql.Open("fakedb", "")
	if err != nil { fmt.Println("open failed"); os.Exit(1) }
	defer db.Close()
	scenario(db)
	fmt.Println("returned")
}

func recordBegin(id string, err error) bool {
	fmt.Println("begin", id, err == nil)
	return err == nil
}
func execOK(id string, err error) bool {
	fmt.Println("exec", id, err == nil)
	return err == nil
}
func reportEnd(id, how string, err error) {
	fmt.Println(how, id, err == nil)
}

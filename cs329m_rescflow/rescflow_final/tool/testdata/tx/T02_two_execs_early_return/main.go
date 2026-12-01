package main

import (
	"database/sql"
	"fmt"
	"os"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

func scenario(db *sql.DB) {
	tx, err := db.Begin() // RF:acquire T
	if !recordBegin("T", err) { return }
	defer tx.Rollback() // RF:defer D1 T
	_, err = tx.Exec("UPDATE a SET bal = bal - ?", 5)
	if !execOK("debit", err) { return }
	_, err = tx.Exec("UPDATE a SET bal = bal + ?", 5)
	if !execOK("credit", err) { return }
	if mode == "abort" {
		fmt.Println("aborting")
		return
	}
	reportEnd("T", "commit", tx.Commit())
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

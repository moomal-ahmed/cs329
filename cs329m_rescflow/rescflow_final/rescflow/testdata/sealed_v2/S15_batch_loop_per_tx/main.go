package main

import (
	"database/sql"
	"fmt"
	"os"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

// writeBatch writes one batch in its own transaction.
func writeBatch(db *sql.DB, i int) error {
	tx, err := db.Begin() // RF:acquire T
	if !recordBegin("T", err) {
		return err
	}
	defer tx.Rollback() // RF:defer D1 T
	_, err = tx.Exec("INSERT INTO batch VALUES (?)", i)
	if !execOK("T", err) {
		return err
	}
	err = tx.Commit()
	reportEnd("T", "commit", err)
	return err
}

func scenario(db *sql.DB) error {
	failed := 0
	for i := 1; i <= 3; i++ {
		if err := writeBatch(db, i); err != nil {
			fmt.Println("batch", i, "failed")
			failed++
		}
	}
	fmt.Println("failed", failed)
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
	err = scenario(db)
	fmt.Println("result-error", err != nil)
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

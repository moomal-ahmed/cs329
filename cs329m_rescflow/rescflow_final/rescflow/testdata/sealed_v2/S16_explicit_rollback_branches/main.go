package main

import (
	"database/sql"
	"fmt"
	"os"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

// scenario ends the transaction explicitly on every branch, without defer.
func scenario(db *sql.DB) error {
	tx, err := db.Begin() // RF:acquire T
	if !recordBegin("T", err) {
		return err
	}
	_, err = tx.Exec("DELETE FROM sessions WHERE user_id = ?", 9)
	if !execOK("T", err) {
		reportEnd("T", "rollback", tx.Rollback())
		return err
	}
	_, err = tx.Exec("UPDATE users SET active = ? WHERE id = ?", false, 9)
	if !execOK("T", err) {
		reportEnd("T", "rollback", tx.Rollback())
		return err
	}
	err = tx.Commit()
	reportEnd("T", "commit", err)
	return err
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

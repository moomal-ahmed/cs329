package main

import (
	"database/sql"
	"fmt"
	"os"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

// sumRows borrows the transaction and owns the result set it opens.
func sumRows(tx *sql.Tx, id string) (int, error) {
	rows, err := tx.Query("SELECT v FROM t") // RF:acquire R
	fmt.Println("query", id, err == nil)
	if err != nil {
		return 0, err
	}
	defer rows.Close() // RF:defer D2 R
	total := 0
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return 0, err
		}
		total += v
	}
	return total, rows.Err()
}

func scenario(db *sql.DB) error {
	tx, err := db.Begin() // RF:acquire T
	if !recordBegin("T", err) {
		return err
	}
	defer tx.Rollback() // RF:defer D1 T
	total, err := sumRows(tx, "R")
	if err != nil {
		return err
	}
	fmt.Println("total", total)
	_, err = tx.Exec("INSERT INTO totals VALUES (?)", total)
	if !execOK("T", err) {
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

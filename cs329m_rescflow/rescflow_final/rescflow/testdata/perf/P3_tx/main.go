package main

import (
	"database/sql"
	"fmt"
	"os"

	_ "example.com/rescflow/internal/fakedb"
)

func one(db *sql.DB, v int) bool {
	tx, err := db.Begin()
	if err != nil {
		return false
	}
	defer tx.Rollback()
	_, err = tx.Exec("INSERT INTO t VALUES (?)", v)
	if err != nil {
		return false
	}
	return tx.Commit() == nil
}

func main() {
	db, err := sql.Open("fakedb", "")
	if err != nil {
		os.Exit(1)
	}
	defer db.Close()
	ok := 0
	for i := 0; i < 20000; i++ {
		if one(db, i) {
			ok++
		}
	}
	fmt.Println("ok", ok)
}

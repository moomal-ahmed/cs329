package main

import (
	"database/sql"
	"fmt"
	"os"

	_ "example.com/rescflow/internal/fakedb"
)

func transfer(db *sql.DB, amount int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE acct SET bal = bal - ?", amount); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE acct SET bal = bal + ?", amount); err != nil {
		return err
	}
	return tx.Commit()
}

func main() {
	db, err := sql.Open("fakedb", "")
	if err != nil {
		fmt.Println("open:", err)
		os.Exit(1)
	}
	defer db.Close()
	fmt.Println("transfer:", transfer(db, 5))
	r := db.QueryRow("SELECT 1")
	var v int
	fmt.Println("row:", r.Scan(&v), v)
}

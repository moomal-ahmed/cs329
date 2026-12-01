// Adapted from openilink/openilink-hub internal/store/sqlite/config.go
// (DB.ListConfigByPrefix, GetConfig). fakedb returns one integer column per row,
// so key and value are looked up in a fixture table keyed by that integer.
package main

import (
	"database/sql"
	"fmt"
	"os"
	"sort"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

type DB struct {
	*sql.DB
}

var fixtures = map[int64][2]string{
	1: {"smtp.host", "mail.example.org"},
	2: {"smtp.port", "587"},
}

func scanKV(rows *sql.Rows, k, v *string) error {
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
	*k, *v = fixtures[n][0], fixtures[n][1]
	return nil
}

func (db *DB) GetConfig(key string) (string, error) {
	var n int64
	err := db.QueryRow("SELECT value FROM system_config WHERE key = ?", key).Scan(&n)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return fixtures[n][1], err
}

func (db *DB) ListConfigByPrefix(prefix string) (map[string]string, error) {
	rows, err := db.Query("SELECT key, value FROM system_config WHERE key LIKE ?", prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := scanKV(rows, &k, &v); err != nil {
			return nil, err
		}
		result[k] = v
	}
	return result, rows.Err()
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	sqlDB, err := sql.Open("fakedb", "")
	if err != nil {
		fmt.Println("open failed")
		os.Exit(1)
	}
	defer sqlDB.Close()
	db := &DB{sqlDB}
	cfg, err := db.ListConfigByPrefix("smtp.")
	fmt.Println("list err", err != nil, "entries", len(cfg))
	keys := make([]string, 0, len(cfg))
	for k := range cfg {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Println(k, "=", cfg[k])
	}
	if mode == "get" {
		v, err := db.GetConfig("smtp.host")
		fmt.Println("get", v, err != nil)
	}
	fmt.Println("returned")
}

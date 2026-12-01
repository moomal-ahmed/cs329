// Adapted from vibe-coding-labs/JoyCode2Api pkg/store/store.go (Store.ListAccounts).
// fakedb returns one integer column per row; the ten account columns come from a
// fixture table keyed by that integer (see scanAccount). slog is replaced by fmt.
package main

import (
	"database/sql"
	"fmt"
	"os"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

type AccountInfo struct {
	UserID              string
	Nickname            string
	Remark              string
	APIToken            string
	IsDefault           bool
	DefaultModel        string
	CreatedAt           string
	CredentialValid     bool
	CredentialRefreshAt string
	CredentialCheckedAt string
	DisplayOrder        int
}

type Store struct {
	db *sql.DB
}

type accountFixture struct {
	userID, nickname, remark, token string
	isDef                           int
	model, created                  string
	valid                           bool
	refreshed                       string
	order                           int
}

var fixtures = map[int64]accountFixture{
	1: {"u-100", "main", "", "tok-a", 1, "gpt-4o", "2026-01-01 10:00:00", true, "2026-02-01 09:00:00", 1},
	2: {"u-200", "backup", "spare key", "tok-b", 0, "", "2026-01-05 11:30:00", false, "", 2},
}

func scanAccount(rows *sql.Rows, a *AccountInfo, isDef *int) error {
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
	a.UserID, a.Nickname, a.Remark, a.APIToken = f.userID, f.nickname, f.remark, f.token
	*isDef = f.isDef
	a.DefaultModel, a.CreatedAt, a.CredentialValid, a.CredentialRefreshAt, a.DisplayOrder = f.model, f.created, f.valid, f.refreshed, f.order
	return nil
}

func (s *Store) ListAccounts() ([]AccountInfo, error) {
	rows, err := s.db.Query("SELECT user_id, nickname, remark, api_token, is_default, default_model, created_at, credential_valid, credential_refreshed_at, COALESCE(display_order, 0) FROM accounts ORDER BY display_order, created_at")
	if err != nil {
		fmt.Println("store: list accounts query failed", "error", err)
		return nil, err
	}
	defer rows.Close()

	var accounts []AccountInfo
	for rows.Next() {
		var a AccountInfo
		var isDef int
		if err := scanAccount(rows, &a, &isDef); err != nil {
			fmt.Println("store: list accounts scan failed", "error", err != nil)
			return nil, err
		}
		a.IsDefault = isDef == 1
		a.CredentialCheckedAt = a.CredentialRefreshAt
		accounts = append(accounts, a)
	}
	return accounts, rows.Err()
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
	s := &Store{db: db}
	accounts, err := s.ListAccounts()
	fmt.Println("accounts", len(accounts), "err", err != nil)
	for _, a := range accounts {
		fmt.Printf("%s %q default=%v model=%q valid=%v checked=%q order=%d\n",
			a.UserID, a.Nickname, a.IsDefault, a.DefaultModel, a.CredentialValid, a.CredentialCheckedAt, a.DisplayOrder)
	}
	fmt.Println("returned")
}

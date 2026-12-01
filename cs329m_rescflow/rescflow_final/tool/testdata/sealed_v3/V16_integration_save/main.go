// Adapted from lucasdillmann/nginx-ignition internal/database/domain/integration/repository.go
// (repository.Save). The bun ORM transaction and its query builders are replaced by a
// small stand-in over *sql.Tx with Exists / Update / Insert helpers.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

type Integration struct {
	ID         int64
	Driver     string
	Enabled    bool
	Parameters map[string]any
}

type integrationModel struct {
	ID         int64
	Driver     string
	Enabled    bool
	Parameters string
}

func toModel(values *Integration) (*integrationModel, error) {
	if strings.TrimSpace(values.Driver) == "" {
		return nil, errors.New("integration driver is required")
	}
	params, err := json.Marshal(values.Parameters)
	if err != nil {
		return nil, err
	}
	return &integrationModel{
		ID:         values.ID,
		Driver:     strings.ToUpper(values.Driver),
		Enabled:    values.Enabled,
		Parameters: string(params),
	}, nil
}

// bunTx is a stand-in for bun.Tx.
type bunTx struct {
	*sql.Tx
}

type database struct {
	db *sql.DB
}

func (d *database) Begin() (*bunTx, error) {
	tx, err := d.db.Begin()
	if err != nil {
		return nil, err
	}
	return &bunTx{tx}, nil
}

// exists stands in for NewSelect().Model(...).Where(ByIDFilter, id).Exists(ctx):
// fakedb's first row holds 1, so only ID 1 exists.
func (t *bunTx) exists(ctx context.Context, id int64) (bool, error) {
	var found int64
	err := t.QueryRowContext(ctx, "SELECT id FROM integrations WHERE id = ?", id).Scan(&found)
	if err != nil {
		return false, err
	}
	return found == id, nil
}

func (t *bunTx) update(ctx context.Context, m *integrationModel) (sql.Result, error) {
	return t.ExecContext(ctx, "UPDATE integrations SET driver = ?, enabled = ?, parameters = ? WHERE id = ?", m.Driver, m.Enabled, m.Parameters, m.ID)
}

func (t *bunTx) insert(ctx context.Context, m *integrationModel) (sql.Result, error) {
	return t.ExecContext(ctx, "INSERT INTO integrations (id, driver, enabled, parameters) VALUES (?, ?, ?, ?)", m.ID, m.Driver, m.Enabled, m.Parameters)
}

type repository struct {
	database *database
}

func (r *repository) Save(ctx context.Context, values *Integration) error {
	transaction, err := r.database.Begin()
	if err != nil {
		return err
	}

	//nolint:errcheck
	defer transaction.Rollback()

	model, err := toModel(values)
	if err != nil {
		return err
	}

	exists, err := transaction.exists(ctx, values.ID)
	if err != nil {
		return err
	}

	if exists {
		_, err = transaction.update(ctx, model)
	} else {
		_, err = transaction.insert(ctx, model)
	}

	if err != nil {
		return err
	}

	return transaction.Commit()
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
	r := &repository{database: &database{db: db}}
	values := &Integration{ID: 1, Driver: "truenas", Enabled: true, Parameters: map[string]any{"url": "https://nas.local"}}
	switch mode {
	case "new":
		values.ID = 7
	case "invalid":
		values.Driver = "  "
	}
	err = r.Save(context.Background(), values)
	fmt.Println("save err", err != nil)
	if err != nil {
		fmt.Println(err)
	}
	fmt.Println("returned")
}

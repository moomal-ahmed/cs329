// Adapted from prometheus-community/pgbouncer_exporter collector.go (queryShowConfig),
// commit 42b4061. prometheus.Desc / MustNewConstMetric and slog are replaced by
// stand-ins; the function body is unchanged. fakedb always returns one int column,
// so against it the loop takes the "invalid number of columns" return on the first
// row; the 3- and 4-column Scan branches are kept but are not reachable here.

package main

import (
	"database/sql"
	"fmt"
	"os"
	"sort"
	"strconv"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

const namespace = "pgbouncer"

var (
	configMap = map[string]*(Desc){
		"max_client_conn": NewDesc(
			BuildFQName(namespace, "config", "max_client_connections"),
			"Config maximum number of client connections", nil, nil),
		"max_user_connections": NewDesc(
			BuildFQName(namespace, "config", "max_user_connections"),
			"Config maximum number of server connections per user", nil, nil),
	}
)

// Query SHOW CONFIG, which has a series of rows, not columns.
func queryShowConfig(ch chan<- Metric, db *sql.DB, logger *Logger) error {
	rows, err := db.Query("SHOW CONFIG;") // RF:acquire R
	if err != nil {
		return fmt.Errorf("error running SHOW CONFIG on database: %w", err)
	}
	defer rows.Close() // RF:defer D1 R

	columnNames, err := rows.Columns()
	numColumns := len(columnNames)
	if err != nil {
		return fmt.Errorf("error retrieving columns list from SHOW CONFIG: %w", err)
	}

	exposedConfig := make(map[string]bool)
	for configKey := range configMap {
		exposedConfig[configKey] = true
	}

	var key string
	var values sql.RawBytes
	var defaultValue sql.RawBytes
	var changeable string
	for rows.Next() {
		switch numColumns {
		case 3:
			if err = rows.Scan(&key, &values, &changeable); err != nil {
				return fmt.Errorf("error retrieving SHOW CONFIG rows: %w", err)
			}
		case 4:
			if err = rows.Scan(&key, &values, &defaultValue, &changeable); err != nil {
				return fmt.Errorf("error retrieving SHOW CONFIG rows: %w", err)
			}
		default:
			return fmt.Errorf("invalid number of SHOW CONFIG  columns: %d", numColumns)
		}

		if !exposedConfig[key] {
			continue
		}

		value, err := strconv.ParseFloat(string(values), 64)
		if err != nil {
			return fmt.Errorf("error parsing SHOW CONFIG column: %v, error: %w ", key, err)
		}
		if metric, ok := configMap[key]; ok {
			ch <- MustNewConstMetric(metric, GaugeValue, value)
		} else {
			logger.Debug("SHOW CONFIG unknown config", "config", key)
		}
	}
	return nil
}

// ---- stand-ins for prometheus client_golang and log/slog ----

type Desc struct{ fqName, help string }

func NewDesc(fqName, help string, _ []string, _ map[string]string) *Desc {
	return &Desc{fqName: fqName, help: help}
}

func BuildFQName(ns, subsystem, name string) string { return ns + "_" + subsystem + "_" + name }

type ValueType int

const GaugeValue ValueType = 2

type Metric struct {
	desc  *Desc
	value float64
}

func MustNewConstMetric(d *Desc, _ ValueType, v float64) Metric { return Metric{desc: d, value: v} }

type Logger struct{}

func (*Logger) Debug(msg string, kv ...any) { fmt.Println("log debug", msg, fmt.Sprint(kv...)) }

// ---- driver ----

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

	ch := make(chan Metric, 16)
	err = queryShowConfig(ch, db, &Logger{})
	close(ch)
	var names []string
	for m := range ch {
		names = append(names, fmt.Sprintf("%s=%g", m.desc.fqName, m.value))
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Println("metric", n)
	}
	fmt.Println("result-error", err != nil)
	if err != nil {
		fmt.Println("error", err)
	}
	fmt.Println("returned")
}

// Adapted from kiali/kiali prometheus/client.go (QueryFileReader.readFromFile),
// commit 8e0fcd0. prom_v1.API / model.Value / model.Vector and kiali's log package
// are replaced by stand-ins; readFromFile and Query keep the original bodies. The
// query log is generated next to the input. Several readers run concurrently under
// the RWMutex; log lines are buffered and printed sorted after Wait so output does
// not depend on goroutine order. A syntactically broken line is not exercised: the
// decoder's syntax error is sticky, More() keeps returning true, and the original
// loop never terminates (logging the same error forever).

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

var mode string

type QueryLogEntry struct {
	Query     string          `json:"query"`
	Timestamp string          `json:"timestamp"`
	Result    json.RawMessage `json:"result"`
	Warnings  []string        `json:"warnings"`
}

// QueryFileReader embeds prom_v1.API and reads queries from a log file
type QueryFileReader struct {
	API
	filePath string
	mutex    sync.RWMutex
}

// NewQueryFileReader creates a new QueryFileReader that reads from the provided file
func NewQueryFileReader(api API, filePath string) *QueryFileReader {
	return &QueryFileReader{
		API:      api,
		filePath: filePath,
	}
}

// Query implements the prom_v1.API Query method by reading from the log file
func (qfr *QueryFileReader) Query(_ context.Context, query string, _ time.Time) (Value, Warnings, error) {
	result, warnings, _, found := qfr.readFromFile(query)
	if found {
		return result, warnings, nil
	}

	return result, warnings, nil
}

// readFromFile reads the log file and searches for a matching query and timestamp
func (qfr *QueryFileReader) readFromFile(query string) (Value, Warnings, error, bool) {
	qfr.mutex.RLock()         // RF:acquire L
	defer qfr.mutex.RUnlock() // RF:defer D1 L

	file, err := os.Open(qfr.filePath) // RF:acquire F
	if err != nil {
		return Vector{}, Warnings{}, nil, false
	}
	defer file.Close() // RF:defer D2 F

	scanner := json.NewDecoder(file)

	for scanner.More() {
		var entry QueryLogEntry
		if err := scanner.Decode(&entry); err != nil {
			log.Errorf("unable to decode entry: %s", err)
			continue
		}

		if entry.Query == query {
			// Unmarshal the raw JSON back to model.Value
			// We only try model.Vector for now since that's
			// what the rest of the graph code expects.
			var result Value

			var vector Vector
			if err := json.Unmarshal(entry.Result, &vector); err == nil {
				result = vector
			} else {
				log.Errorf("Unsupported type %T: %s", entry.Result, err)
			}

			return result, entry.Warnings, nil, true
		}
	}

	return Vector{}, Warnings{}, nil, false
}

// ---- stand-ins for prometheus/common/model, prom_v1 and kiali/log ----

type API interface{}

type Warnings []string

type Value interface{ Type() string }

type Sample struct {
	Metric map[string]string `json:"metric"`
	Value  []interface{}     `json:"value"`
}

type Vector []*Sample

func (Vector) Type() string { return "vector" }

type bufferedLog struct {
	mu    sync.Mutex
	lines []string
}

var log bufferedLog

func (l *bufferedLog) Errorf(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, "log error "+fmt.Sprintf(format, a...))
}

// ---- driver ----

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	logPath := path + ".prom-graph-gather.log"
	defer os.Remove(logPath)
	var lines []string
	switch mode {
	case "badline":
		lines = append(lines, `{"query": 5, "timestamp": "t0"}`)
	}
	lines = append(lines,
		`{"query":"rate(a)","timestamp":"t1","result":[{"metric":{"app":"a"},"value":[1,"0.5"]},{"metric":{"app":"b"},"value":[1,"2"]}],"warnings":null}`,
		`{"query":"rate(m)","timestamp":"t2","result":{"resultType":"matrix"},"warnings":["partial"]}`,
	)
	if mode != "missing" {
		if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			panic(err)
		}
	}

	qfr := NewQueryFileReader(nil, logPath)
	queries := []string{"rate(a)", "rate(m)", "rate(zzz)", "rate(a)"}
	type res struct {
		v Value
		w Warnings
	}
	results := make([]res, len(queries))
	var wg sync.WaitGroup
	for i, q := range queries {
		wg.Add(1)
		go func(i int, q string) {
			defer wg.Done()
			v, w, _ := qfr.Query(context.Background(), q, time.Time{})
			results[i] = res{v, w}
		}(i, q)
	}
	wg.Wait()

	sort.Strings(log.lines)
	for _, l := range log.lines {
		fmt.Println(l)
	}
	for i, q := range queries {
		r := results[i]
		desc := "nil"
		if vec, ok := r.v.(Vector); ok {
			var parts []string
			for _, s := range vec {
				parts = append(parts, fmt.Sprintf("%s=%v", s.Metric["app"], s.Value[1]))
			}
			desc = fmt.Sprintf("vector[%s]", strings.Join(parts, ","))
		}
		fmt.Println("query", q, desc, "warnings", len(r.w))
	}
	fmt.Println("returned")
}

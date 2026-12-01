// Adapted from influxdata/telegraf testutil/accumulator.go (Accumulator.HasInt32Field, AddFields).
package main

import (
	"fmt"
	"os"
	"sort"
	"sync"
)

var mode string

type Metric struct {
	Measurement string
	Tags        map[string]string
	Fields      map[string]interface{}
}

type Accumulator struct {
	sync.Mutex

	Metrics []*Metric
	nMetrics uint64
}

func (a *Accumulator) AddFields(measurement string, fields map[string]interface{}, tags map[string]string) {
	a.Lock()
	defer a.Unlock()
	if tags == nil {
		tags = map[string]string{}
	}
	if len(fields) == 0 {
		return
	}
	fieldsCopy := make(map[string]interface{}, len(fields))
	for k, v := range fields {
		fieldsCopy[k] = v
	}
	a.nMetrics++
	a.Metrics = append(a.Metrics, &Metric{Measurement: measurement, Tags: tags, Fields: fieldsCopy})
}

// HasInt32Field returns true if the measurement has an Int value
func (a *Accumulator) HasInt32Field(measurement, field string) bool {
	a.Lock()
	defer a.Unlock()
	for _, p := range a.Metrics {
		if p.Measurement == measurement {
			for fieldname, value := range p.Fields {
				if fieldname == field {
					_, ok := value.(int32)
					return ok
				}
			}
		}
	}

	return false
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	acc := &Accumulator{}
	var wg sync.WaitGroup
	inputs := []struct {
		m string
		f map[string]interface{}
	}{
		{"cpu", map[string]interface{}{"usage": int32(42), "idle": float64(3.5)}},
		{"mem", map[string]interface{}{"used": int64(1024), "free": int32(7)}},
		{"disk", map[string]interface{}{}},
		{"net", map[string]interface{}{"drops": 5}},
	}
	for _, in := range inputs {
		wg.Add(1)
		go func(m string, f map[string]interface{}) {
			defer wg.Done()
			acc.AddFields(m, f, nil)
		}(in.m, in.f)
	}
	wg.Wait()
	queries := [][2]string{{"cpu", "usage"}, {"cpu", "idle"}, {"mem", "free"}, {"mem", "used"}, {"net", "drops"}, {"disk", "x"}, {"gpu", "temp"}}
	results := make([]bool, len(queries))
	for i, q := range queries {
		wg.Add(1)
		go func(i int, m, f string) {
			defer wg.Done()
			results[i] = acc.HasInt32Field(m, f)
		}(i, q[0], q[1])
	}
	wg.Wait()
	for i, q := range queries {
		fmt.Println("int32", q[0], q[1], results[i])
	}
	acc.Lock()
	names := []string{}
	for _, m := range acc.Metrics {
		names = append(names, m.Measurement)
	}
	n := acc.nMetrics
	acc.Unlock()
	sort.Strings(names)
	fmt.Println("metrics", n, names)
	fmt.Println("returned")
}

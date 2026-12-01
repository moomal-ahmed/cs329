// Adapted from turbolytics/sql-flow internal/simulate/simulate.go (sink.counts),
// commit b17ca8a. The Arrow table type is replaced by a minimal chunked Int64
// column stand-in; sink, WriteTable, Flush and counts keep the original bodies.
// Writers run concurrently (they never print); main reads counts after Wait.

package main

import (
	"context"
	"fmt"
	"os"
	"sync"
)

var mode string

// sink records every id it is handed, so a run can say what was published and
// what was published twice.
type sink struct {
	mu    sync.Mutex
	seen  map[int64]int
	total int
}

func newSink() *sink { return &sink{seen: map[int64]int{}} }

func (s *sink) WriteTable(_ context.Context, t Table) error {
	s.mu.Lock()         // RF:acquire L
	defer s.mu.Unlock() // RF:defer D1 L
	col := t.Column(0)
	for _, chunk := range col.Data().Chunks() {
		ids := chunk.(*Int64)
		for i := 0; i < ids.Len(); i++ {
			s.seen[ids.Value(i)]++
			s.total++
		}
	}
	return nil
}

func (s *sink) Flush(context.Context) error { return nil }

func (s *sink) counts() (total int, duplicated int) {
	s.mu.Lock()         // RF:acquire L
	defer s.mu.Unlock() // RF:defer D2 L
	for _, n := range s.seen {
		if n > 1 {
			duplicated += n - 1
		}
	}
	return s.total, duplicated
}

// ---- stand-in for apache/arrow-go Table / Column / Chunked / array.Int64 ----

type Array interface{ Len() int }

type Int64 struct{ vals []int64 }

func (a *Int64) Len() int          { return len(a.vals) }
func (a *Int64) Value(i int) int64 { return a.vals[i] }
func NewInt64(vs ...int64) *Int64  { return &Int64{vals: vs} }

type Chunked struct{ chunks []Array }

func (c *Chunked) Chunks() []Array { return c.chunks }

type Column struct{ data *Chunked }

func (c *Column) Data() *Chunked { return c.data }

type Table interface{ Column(i int) *Column }

type simpleTable struct{ cols []*Column }

func (t *simpleTable) Column(i int) *Column { return t.cols[i] }

func newTable(chunks ...Array) Table {
	return &simpleTable{cols: []*Column{{data: &Chunked{chunks: chunks}}}}
}

// ---- driver ----

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	s := newSink()
	ctx := context.Background()
	var wg sync.WaitGroup
	for w := int64(0); w < 4; w++ {
		wg.Add(1)
		go func(w int64) {
			defer wg.Done()
			start := w * 10
			if mode == "dup" {
				start = w * 5 // batches overlap: ids are published more than once
			}
			var a, b []int64
			for i := start; i < start+5; i++ {
				a = append(a, i)
			}
			for i := start + 5; i < start+10; i++ {
				b = append(b, i)
			}
			_ = s.WriteTable(ctx, newTable(NewInt64(a...), NewInt64(b...)))
			_ = s.Flush(ctx)
		}(w)
	}
	wg.Wait()
	total, duplicated := s.counts()
	fmt.Println("total", total)
	fmt.Println("duplicated", duplicated)
	fmt.Println("returned")
}

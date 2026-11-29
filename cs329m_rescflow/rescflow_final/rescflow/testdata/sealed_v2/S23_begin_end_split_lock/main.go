// Lock-program conventions: arg 1 is an input path (unused, kept for a uniform
// harness), arg 2 an optional mode. Lock/RLock lines are marked RF:acquire,
// explicit Unlock/RUnlock lines RF:release, deferred unlocks RF:defer. Goroutines
// never print; main prints the final state after wg.Wait(), then "returned".

package main

import (
	"fmt"
	"os"
	"sort"
	"sync"
)

var path, mode string

type Ledger struct {
	mu      sync.Mutex
	entries []string
	balance int
}

// Begin opens a batch; End must be called to close it.
func (l *Ledger) Begin() {
	l.mu.Lock() // RF:acquire L
}

func (l *Ledger) End() {
	l.mu.Unlock() // RF:release L
}

func (l *Ledger) post(e string, amt int) {
	l.entries = append(l.entries, e)
	l.balance += amt
}

func scenario() {
	l := &Ledger{}
	var wg sync.WaitGroup
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			l.Begin()
			l.post(fmt.Sprintf("debit-%d", w), -5)
			l.post(fmt.Sprintf("credit-%d", w), 20)
			l.End()
		}(w)
	}
	wg.Wait()
	l.Begin()
	entries := append([]string(nil), l.entries...)
	bal := l.balance
	l.End()
	sort.Strings(entries)
	fmt.Println("entries", len(entries), entries[0])
	fmt.Println("balance", bal)
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path = os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	scenario()
	fmt.Println("returned")
}

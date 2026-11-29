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

type Tracker struct {
	mu   sync.Mutex
	hits int
	seen []string
}

func (t *Tracker) Record(name string) {
	t.mu.Lock()         // RF:acquire L
	defer t.mu.Unlock() // RF:defer D1 L
	t.hits++
	t.seen = append(t.seen, name)
}

func (t *Tracker) Snapshot() (int, []string) {
	t.mu.Lock()         // RF:acquire L
	defer t.mu.Unlock() // RF:defer D2 L
	out := append([]string(nil), t.seen...)
	return t.hits, out
}

func scenario() {
	workers := 4
	if mode == "wide" {
		workers = 8
	}
	t := &Tracker{}
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 3; i++ {
				t.Record(fmt.Sprintf("w%d-%d", w, i))
			}
		}(w)
	}
	wg.Wait()
	hits, seen := t.Snapshot()
	sort.Strings(seen)
	fmt.Println("hits", hits)
	fmt.Println("seen", len(seen), seen[0], seen[len(seen)-1])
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

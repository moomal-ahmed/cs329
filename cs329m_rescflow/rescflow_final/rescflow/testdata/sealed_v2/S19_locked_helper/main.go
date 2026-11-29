// Lock-program conventions: arg 1 is an input path (unused, kept for a uniform
// harness), arg 2 an optional mode. Lock/RLock lines are marked RF:acquire,
// explicit Unlock/RUnlock lines RF:release, deferred unlocks RF:defer. Goroutines
// never print; main prints the final state after wg.Wait(), then "returned".

package main

import (
	"fmt"
	"os"
	"sync"
)

var path, mode string

type Queue struct {
	mu    sync.Mutex
	items []int
	total int
}

// pushLocked appends one item. The caller must hold q.mu.
func (q *Queue) pushLocked(v int) {
	q.items = append(q.items, v)
	q.total += v
}

func (q *Queue) Push(v int) {
	q.mu.Lock()         // RF:acquire L
	defer q.mu.Unlock() // RF:defer D1 L
	q.pushLocked(v)
}

func (q *Queue) PushAll(vs []int) {
	q.mu.Lock()         // RF:acquire L
	defer q.mu.Unlock() // RF:defer D2 L
	for _, v := range vs {
		q.pushLocked(v)
	}
}

func scenario() {
	q := &Queue{}
	var wg sync.WaitGroup
	for w := 1; w <= 3; w++ {
		wg.Add(2)
		go func(w int) {
			defer wg.Done()
			q.Push(w)
		}(w)
		go func(w int) {
			defer wg.Done()
			q.PushAll([]int{w * 10, w * 100})
		}(w)
	}
	wg.Wait()
	q.mu.Lock() // RF:acquire L
	n, total := len(q.items), q.total
	q.mu.Unlock() // RF:release L
	fmt.Println("items", n)
	fmt.Println("total", total)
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

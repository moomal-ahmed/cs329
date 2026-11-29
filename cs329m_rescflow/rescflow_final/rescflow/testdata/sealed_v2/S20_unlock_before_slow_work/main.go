// Lock-program conventions: arg 1 is an input path (unused, kept for a uniform
// harness), arg 2 an optional mode. Lock/RLock lines are marked RF:acquire,
// explicit Unlock/RUnlock lines RF:release, deferred unlocks RF:defer. Goroutines
// never print; main prints the final state after wg.Wait(), then "returned".

package main

import (
	"fmt"
	"os"
	"sync"
	"time"
)

var path, mode string

type Pool struct {
	mu    sync.Mutex
	next  int
	limit int
	done  int
	sum   int
}

func slowSquare(x int) int {
	time.Sleep(time.Millisecond)
	return x * x
}

// step claims a job under the lock, computes it unlocked, and records the result.
func (p *Pool) step() bool {
	p.mu.Lock() // RF:acquire L
	if p.next >= p.limit {
		p.mu.Unlock() // RF:release L
		return false
	}
	job := p.next
	p.next++
	p.mu.Unlock() // RF:release L

	r := slowSquare(job)

	p.mu.Lock() // RF:acquire L
	p.sum += r
	p.done++
	p.mu.Unlock() // RF:release L
	return true
}

func (p *Pool) Result() (int, int) {
	p.mu.Lock()         // RF:acquire L
	defer p.mu.Unlock() // RF:defer D1 L
	return p.done, p.sum
}

func scenario() {
	p := &Pool{limit: 10}
	if mode == "large" {
		p.limit = 40
	}
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p.step() {
			}
		}()
	}
	wg.Wait()
	done, sum := p.Result()
	fmt.Println("done", done)
	fmt.Println("sum", sum)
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

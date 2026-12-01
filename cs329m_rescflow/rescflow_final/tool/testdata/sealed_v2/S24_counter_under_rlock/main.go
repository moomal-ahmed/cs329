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

type Cache struct {
	mu     sync.RWMutex
	keys   []string
	vals   []int
	hits   int
	misses int
}

func (c *Cache) Put(k string, v int) {
	c.mu.Lock()         // RF:acquire L
	defer c.mu.Unlock() // RF:defer D1 L
	c.keys = append(c.keys, k)
	c.vals = append(c.vals, v)
}

// Get looks a key up under the read lock and tracks hit statistics.
func (c *Cache) Get(k string) (int, bool) {
	c.mu.RLock()         // RF:acquire R
	defer c.mu.RUnlock() // RF:defer D2 R
	for i, key := range c.keys {
		if key == k {
			c.hits++
			return c.vals[i], true
		}
	}
	c.misses++
	return 0, false
}

func scenario() {
	c := &Cache{}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c.Put(fmt.Sprintf("k%d", i), i*i)
		}(i)
	}
	wg.Wait()
	sum := 0
	wg.Add(1)
	go func() {
		defer wg.Done()
		for _, k := range []string{"k1", "k3", "k9", "k2", "k7"} {
			if v, ok := c.Get(k); ok {
				sum += v
			}
		}
	}()
	wg.Wait()
	fmt.Println("sum", sum)
	fmt.Println("hits", c.hits, "misses", c.misses)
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

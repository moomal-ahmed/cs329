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

type Config struct {
	mu      sync.RWMutex
	version int
	tags    []string
}

func (c *Config) AddTag(tag string) {
	c.mu.Lock()         // RF:acquire L
	defer c.mu.Unlock() // RF:defer D1 L
	c.tags = append(c.tags, tag)
	c.version++
}

func (c *Config) View() (int, int) {
	c.mu.RLock()         // RF:acquire R
	defer c.mu.RUnlock() // RF:defer D2 R
	return c.version, len(c.tags)
}

func scenario() {
	c := &Config{}
	readers := 3
	consistent := make([]bool, readers)
	var wg sync.WaitGroup
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				c.AddTag(fmt.Sprintf("t%d.%d", w, i))
			}
		}(w)
	}
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func(r int) {
			defer wg.Done()
			ok := true
			for i := 0; i < 20; i++ {
				v, n := c.View()
				ok = ok && v == n
			}
			consistent[r] = ok
		}(r)
	}
	wg.Wait()
	v, n := c.View()
	fmt.Println("version", v)
	fmt.Println("tags", n)
	fmt.Println("consistent", consistent[0] && consistent[1] && consistent[2])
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

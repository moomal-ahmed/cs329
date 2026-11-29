package main

import (
	"fmt"
	"sync"
)

type Counter struct {
	mu   sync.Mutex
	hits int
	last string
}

func (c *Counter) Hit(who string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hits++
	c.last = who
}

func (c *Counter) Snapshot() (int, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.last
}

func main() {
	c := &Counter{}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Hit("w")
		}()
	}
	wg.Wait()
	n, last := c.Snapshot()
	fmt.Println("hits", n, last)
}

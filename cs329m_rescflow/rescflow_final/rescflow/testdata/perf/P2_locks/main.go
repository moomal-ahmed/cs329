package main

import (
	"fmt"
	"sync"
)

type Counter struct {
	mu   sync.Mutex
	n    int
	keys []int
}

func (c *Counter) Inc(k int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	if k%1000 == 0 {
		c.keys = append(c.keys, k)
	}
}

func (c *Counter) Total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n + len(c.keys)
}

func main() {
	c := &Counter{}
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 250000; i++ {
				c.Inc(i)
			}
		}()
	}
	wg.Wait()
	fmt.Println("total", c.Total())
}

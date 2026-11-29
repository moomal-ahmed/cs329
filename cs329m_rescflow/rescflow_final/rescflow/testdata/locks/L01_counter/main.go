package main

import (
	"fmt"
	"sync"
)

type Counter struct {
	mu    sync.Mutex
	n     int
	names []string
	label string
}

func (c *Counter) Add(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	c.appendLocked(name)
}

func (c *Counter) appendLocked(name string) {
	c.names = append(c.names, name)
}

func (c *Counter) Count() int {
	c.mu.Lock()
	n := c.n
	c.mu.Unlock()
	return n
}

func (c *Counter) Peek() int { return c.n } // racy read

func main() {
	c := &Counter{label: "hits"}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Add(fmt.Sprint(i))
		}()
	}
	wg.Wait()
	fmt.Println(c.label, c.Count(), c.Peek())
}

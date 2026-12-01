package main

import (
	"fmt"
	"sync"
)

type Cache struct {
	mu   sync.RWMutex
	keys []string
	vals []int
}

func (c *Cache) Get(k string) (int, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for i, x := range c.keys {
		if x == k {
			return c.vals[i], true
		}
	}
	return 0, false
}

func (c *Cache) Put(k string, v int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keys = append(c.keys, k)
	c.vals = append(c.vals, v)
}

func main() {
	c := &Cache{}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Put(fmt.Sprint("k", i), i*10)
		}()
	}
	wg.Wait()
	v, ok := c.Get("k2")
	fmt.Println("k2", v, ok)
}

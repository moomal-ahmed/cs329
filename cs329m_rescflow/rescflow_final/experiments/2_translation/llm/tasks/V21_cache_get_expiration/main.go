// Adapted from fluxcd/source-controller internal/cache/cache.go (cache.GetExpiration,
// SetExpiration, IsExpired). time.Now is replaced by a fixed clock so output is deterministic.
package main

import (
	"fmt"
	"os"
	"sync"
	"time"
)

var mode string

// clock stands in for time.Now().UnixNano().
var clock int64 = 1_000_000_000_000

func nowNano() int64 { return clock }

type Item struct {
	Object     any
	Expiration int64
}

type cache struct {
	Items map[string]Item
	mu    sync.RWMutex
}

// SetExpiration sets the expiration for the given key.
// Does nothing if the key is not in the cache.
func (c *cache) SetExpiration(key string, expiration time.Duration) {
	c.mu.Lock()
	item, ok := c.Items[key]
	if ok {
		item.Expiration = nowNano() + int64(expiration)
		c.Items[key] = item
	}
	c.mu.Unlock()
}

// GetExpiration returns the expiration for the given key.
// Returns zero if the key is not in the cache or the item
// has already expired.
func (c *cache) GetExpiration(key string) time.Duration {
	c.mu.RLock()
	item, ok := c.Items[key]
	if !ok {
		c.mu.RUnlock()
		return 0
	}
	if item.Expiration > 0 {
		if item.Expiration < nowNano() {
			c.mu.RUnlock()
			return 0
		}
	}
	c.mu.RUnlock()
	return time.Duration(item.Expiration - nowNano())
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	c := &cache{Items: map[string]Item{
		"index-a": {Object: "a"},
		"index-b": {Object: "b"},
		"index-c": {Object: "c"},
	}}
	c.SetExpiration("index-a", 5*time.Minute)
	c.SetExpiration("index-b", -time.Second)
	c.SetExpiration("missing", time.Hour)
	if mode == "writers" {
		var wg sync.WaitGroup
		for i := 1; i <= 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				c.SetExpiration("index-c", time.Duration(10)*time.Minute)
			}()
		}
		wg.Wait()
	}
	keys := []string{"index-a", "index-b", "index-c", "missing"}
	results := make([]time.Duration, len(keys))
	var wg sync.WaitGroup
	for i, k := range keys {
		wg.Add(1)
		go func(i int, k string) {
			defer wg.Done()
			results[i] = c.GetExpiration(k)
		}(i, k)
	}
	wg.Wait()
	for i, k := range keys {
		fmt.Println(k, results[i])
	}
	fmt.Println("returned")
}

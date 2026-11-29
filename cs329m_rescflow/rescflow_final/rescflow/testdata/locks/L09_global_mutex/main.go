package main

import (
	"fmt"
	"sync"
)

var (
	mu    sync.Mutex
	total int
)

func add(v int) {
	mu.Lock()
	defer mu.Unlock()
	total += v
}

func main() {
	var wg sync.WaitGroup
	for i := 1; i <= 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			add(i)
		}()
	}
	wg.Wait()
	mu.Lock()
	fmt.Println("total", total)
	mu.Unlock()
}

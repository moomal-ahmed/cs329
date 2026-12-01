package main

import (
	"fmt"
	"sync"
)

type Queue struct {
	mu    sync.Mutex
	items []int
	done  int
}

func (q *Queue) Push(v int) {
	q.mu.Lock()
	q.items = append(q.items, v)
	q.mu.Unlock()
}

func (q *Queue) Drain() int {
	q.mu.Lock()
	items := q.items
	q.items = nil
	q.mu.Unlock()
	sum := 0
	for _, v := range items {
		sum += v * v // slow work outside the lock
	}
	q.mu.Lock()
	q.done += len(items)
	q.mu.Unlock()
	return sum
}

func main() {
	q := &Queue{}
	var wg sync.WaitGroup
	for i := 1; i <= 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q.Push(i)
		}()
	}
	wg.Wait()
	fmt.Println("sum", q.Drain())
}

package main

import (
	"fmt"
	"sync"
)

type Lazy struct {
	mu    sync.Mutex
	ready bool
	value int
}

func (l *Lazy) Get() int {
	if l.ready { // unsynchronized read
		return l.value
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.ready {
		l.value = 42
		l.ready = true
	}
	return l.value
}

func main() {
	l := &Lazy{}
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.Get()
		}()
	}
	wg.Wait()
	fmt.Println("value", l.Get())
}

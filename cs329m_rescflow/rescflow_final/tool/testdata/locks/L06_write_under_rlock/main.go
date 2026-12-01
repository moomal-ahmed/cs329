package main

import (
	"fmt"
	"sync"
)

type Stats struct {
	mu    sync.RWMutex
	reads int
	value int
}

func (s *Stats) Get() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	s.reads++ // write under a read lock
	return s.value
}

func (s *Stats) Set(v int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value = v
}

func main() {
	s := &Stats{}
	s.Set(3)
	fmt.Println("value", s.Get())
}

package main

import (
	"fmt"
	"sync"
)

type Gauge struct {
	mu sync.Mutex
	v  int
}

func (g *Gauge) Set(v int) {
	g.mu.Lock()
	g.v = v
	g.mu.Unlock()
}

func (g Gauge) Read() int { // value receiver: copies the mutex
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.v
}

func main() {
	g := &Gauge{}
	g.Set(7)
	fmt.Println("v", g.Read())
}

package main

import (
	"fmt"
	"sync"
)

type Registry struct {
	mu    sync.Mutex
	names []string
}

func (r *Registry) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.names)
}

func (r *Registry) Add(n string, mode string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if mode == "check" && r.Len() > 3 { // Len locks r.mu again
		return
	}
	r.names = append(r.names, n)
}

func main() {
	r := &Registry{}
	r.Add("a", "")
	r.Add("b", "")
	fmt.Println("len", r.Len())
}

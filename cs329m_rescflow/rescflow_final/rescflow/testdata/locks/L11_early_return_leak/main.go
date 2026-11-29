package main

import (
	"fmt"
	"os"
	"sync"
)

type Pool struct {
	mu   sync.Mutex
	free int
}

func (p *Pool) Take() bool {
	p.mu.Lock()
	if p.free == 0 {
		return false // returns with p.mu still locked
	}
	p.free--
	p.mu.Unlock()
	return true
}

func main() {
	p := &Pool{free: 1}
	fmt.Println("take", p.Take())
	if len(os.Args) > 2 && os.Args[2] == "twice" {
		fmt.Println("take", p.Take())
	}
}

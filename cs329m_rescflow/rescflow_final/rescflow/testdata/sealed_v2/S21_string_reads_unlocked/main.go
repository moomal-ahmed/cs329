// Lock-program conventions: arg 1 is an input path (unused, kept for a uniform
// harness), arg 2 an optional mode. Lock/RLock lines are marked RF:acquire,
// explicit Unlock/RUnlock lines RF:release, deferred unlocks RF:defer. Goroutines
// never print; main prints the final state after wg.Wait(), then "returned".

package main

import (
	"fmt"
	"os"
	"sync"
)

var path, mode string

type Server struct {
	mu    sync.Mutex
	name  string
	conns int
	up    bool
}

func (s *Server) Connect() {
	s.mu.Lock()         // RF:acquire L
	defer s.mu.Unlock() // RF:defer D1 L
	s.conns++
	s.up = true
}

func (s *Server) String() string {
	return fmt.Sprintf("%s conns=%d up=%v", s.name, s.conns, s.up)
}

func scenario() {
	s := &Server{name: "api"}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Connect()
		}()
	}
	if mode == "watch" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.String()
		}()
	}
	wg.Wait()
	fmt.Println(s.String())
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path = os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	scenario()
	fmt.Println("returned")
}

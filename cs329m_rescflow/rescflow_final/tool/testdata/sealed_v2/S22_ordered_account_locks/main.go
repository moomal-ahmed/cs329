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

type Account struct {
	mu      sync.Mutex
	balance int
}

type Bank struct {
	accts []*Account
}

// transfer locks both accounts in index order to avoid deadlock.
func (b *Bank) transfer(from, to, amt int) {
	lo, hi := from, to
	if lo > hi {
		lo, hi = hi, lo
	}
	b.accts[lo].mu.Lock()         // RF:acquire L1
	defer b.accts[lo].mu.Unlock() // RF:defer D1 L1
	b.accts[hi].mu.Lock()         // RF:acquire L2
	defer b.accts[hi].mu.Unlock() // RF:defer D2 L2
	b.accts[from].balance -= amt
	b.accts[to].balance += amt
}

func (b *Bank) balance(i int) int {
	b.accts[i].mu.Lock()         // RF:acquire L
	defer b.accts[i].mu.Unlock() // RF:defer D3 L
	return b.accts[i].balance
}

func scenario() {
	b := &Bank{}
	for i := 0; i < 3; i++ {
		b.accts = append(b.accts, &Account{balance: 100})
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b.transfer(i%3, (i+1)%3, 10*(i+1))
		}(i)
	}
	wg.Wait()
	fmt.Println("balances", b.balance(0), b.balance(1), b.balance(2))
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

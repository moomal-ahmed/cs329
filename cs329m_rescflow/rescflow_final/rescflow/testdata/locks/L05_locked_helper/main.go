package main

import (
	"fmt"
	"sync"
)

type Account struct {
	mu      sync.Mutex
	balance int
	history []int
}

func (a *Account) Deposit(v int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.applyLocked(v)
}

func (a *Account) Withdraw(v int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.balance < v {
		return false
	}
	a.applyLocked(-v)
	return true
}

func (a *Account) applyLocked(v int) {
	a.balance += v
	a.history = append(a.history, v)
}

func (a *Account) Balance() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.balance
}

func main() {
	a := &Account{}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.Deposit(5)
		}()
	}
	wg.Wait()
	fmt.Println("withdraw", a.Withdraw(20), "balance", a.Balance())
}

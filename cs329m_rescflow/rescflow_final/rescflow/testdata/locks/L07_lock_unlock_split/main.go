package main

import (
	"fmt"
	"sync"
)

type Batch struct {
	mu    sync.Mutex
	count int
}

func (b *Batch) Begin() { b.mu.Lock() }

func (b *Batch) End() { b.mu.Unlock() }

func (b *Batch) Add() {
	b.Begin()
	b.count++
	b.End()
}

func main() {
	b := &Batch{}
	b.Add()
	b.Add()
	b.Begin()
	fmt.Println("count", b.count)
	b.End()
}

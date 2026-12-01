// Adapted from kubernetes/client-go tools/cache/heap.go (Heap.Pop, Add, Close and the heapData container).
package main

import (
	"container/heap"
	"fmt"
	"os"
	"sort"
	"sync"
)

var mode string

const closedMsg = "heap is closed"

type KeyFunc func(obj interface{}) (string, error)
type LessFunc func(interface{}, interface{}) bool

type heapItem struct {
	obj   interface{}
	index int
}

type itemKeyValue struct {
	key string
	obj interface{}
}

type heapData struct {
	items    map[string]*heapItem
	queue    []string
	keyFunc  KeyFunc
	lessFunc LessFunc
}

func (h *heapData) Less(i, j int) bool {
	if i > len(h.queue) || j > len(h.queue) {
		return false
	}
	itemi, ok := h.items[h.queue[i]]
	if !ok {
		return false
	}
	itemj, ok := h.items[h.queue[j]]
	if !ok {
		return false
	}
	return h.lessFunc(itemi.obj, itemj.obj)
}

func (h *heapData) Len() int { return len(h.queue) }

func (h *heapData) Swap(i, j int) {
	h.queue[i], h.queue[j] = h.queue[j], h.queue[i]
	item := h.items[h.queue[i]]
	item.index = i
	item = h.items[h.queue[j]]
	item.index = j
}

func (h *heapData) Push(kv interface{}) {
	keyValue := kv.(*itemKeyValue)
	n := len(h.queue)
	h.items[keyValue.key] = &heapItem{keyValue.obj, n}
	h.queue = append(h.queue, keyValue.key)
}

func (h *heapData) Pop() interface{} {
	key := h.queue[len(h.queue)-1]
	h.queue = h.queue[0 : len(h.queue)-1]
	item, ok := h.items[key]
	if !ok {
		return nil
	}
	delete(h.items, key)
	return item.obj
}

type Heap struct {
	lock   sync.RWMutex
	cond   sync.Cond
	data   *heapData
	closed bool
}

func (h *Heap) Close() {
	h.lock.Lock()
	defer h.lock.Unlock()
	h.closed = true
	h.cond.Broadcast()
}

func (h *Heap) Add(obj interface{}) error {
	key, err := h.data.keyFunc(obj)
	if err != nil {
		return err
	}
	h.lock.Lock()
	defer h.lock.Unlock()
	if h.closed {
		return fmt.Errorf(closedMsg)
	}
	if _, exists := h.data.items[key]; exists {
		h.data.items[key].obj = obj
		heap.Fix(h.data, h.data.items[key].index)
	} else {
		heap.Push(h.data, &itemKeyValue{key, obj})
	}
	h.cond.Broadcast()
	return nil
}

// Pop waits until an item is ready. If multiple items are
// ready, they are returned in the order given by Heap.data.lessFunc.
func (h *Heap) Pop() (interface{}, error) {
	h.lock.Lock()
	defer h.lock.Unlock()
	for len(h.data.queue) == 0 {
		// When the queue is empty, invocation of Pop() is blocked until new item is enqueued.
		// When Close() is called, the h.closed is set and the condition is broadcast,
		// which causes this loop to continue and return from the Pop().
		if h.closed {
			return nil, fmt.Errorf("heap is closed")
		}
		h.cond.Wait()
	}
	obj := heap.Pop(h.data)
	if obj == nil {
		return nil, fmt.Errorf("object was removed from heap data")
	}

	return obj, nil
}

func NewHeap(keyFn KeyFunc, lessFn LessFunc) *Heap {
	h := &Heap{
		data: &heapData{
			items:    map[string]*heapItem{},
			queue:    []string{},
			keyFunc:  keyFn,
			lessFunc: lessFn,
		},
	}
	h.cond.L = &h.lock
	return h
}

type job struct {
	name     string
	priority int
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	h := NewHeap(
		func(o interface{}) (string, error) { return o.(job).name, nil },
		func(a, b interface{}) bool { return a.(job).priority < b.(job).priority },
	)
	jobs := []job{{"sync-a", 3}, {"sync-b", 1}, {"sync-c", 2}, {"sync-d", 5}}
	var wg sync.WaitGroup
	popped := make([]string, 0, len(jobs))
	var popMu sync.Mutex
	// A consumer blocks in Pop until producers enqueue.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < len(jobs); i++ {
			obj, err := h.Pop()
			if err != nil {
				return
			}
			popMu.Lock()
			popped = append(popped, obj.(job).name)
			popMu.Unlock()
		}
	}()
	for _, j := range jobs {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			_ = h.Add(j)
		}(j)
	}
	wg.Wait()
	sort.Strings(popped)
	fmt.Println("popped", popped)

	if mode == "ordered" {
		for _, j := range jobs {
			_ = h.Add(j)
		}
		for range jobs {
			obj, err := h.Pop()
			fmt.Println("pop", obj.(job).name, err != nil)
		}
	}
	if mode == "blocked" {
		// A Pop blocked on an empty heap is released by Close.
		var res error
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, res = h.Pop()
		}()
		h.Close()
		wg.Wait()
		fmt.Println("blocked pop err", res != nil, res)
	}
	h.Close()
	_, err := h.Pop()
	fmt.Println("pop after close err", err != nil)
	fmt.Println("add after close err", h.Add(job{"late", 0}) != nil)
	fmt.Println("returned")
}

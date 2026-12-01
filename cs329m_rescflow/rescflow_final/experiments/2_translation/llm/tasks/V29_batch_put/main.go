// Adapted from mercari/datastore boom/batch.go (Batch.Put, Batch.Exec). datastore.Batch,
// datastore.Key, MultiError and Boom's key extraction are small in-file stand-ins.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

var mode string

type Key struct {
	Kind string
	ID   int64
}

func (k Key) String() string { return fmt.Sprintf("%s/%d", k.Kind, k.ID) }

type MultiError []error

func (m MultiError) Error() string {
	var s []string
	for _, e := range m {
		s = append(s, e.Error())
	}
	sort.Strings(s)
	return strings.Join(s, "; ")
}

type BatchPutHandler func(key Key, err error) error

// dsBatch stands in for datastore.Batch: it queues puts and runs their handlers on Exec.
type dsBatch struct {
	m    sync.Mutex
	puts []queuedPut
}

type queuedPut struct {
	key Key
	src interface{}
	h   BatchPutHandler
}

func (b *dsBatch) Put(key Key, src interface{}, h BatchPutHandler) {
	b.m.Lock()
	defer b.m.Unlock()
	b.puts = append(b.puts, queuedPut{key, src, h})
}

func (b *dsBatch) Exec(ctx context.Context) error {
	b.m.Lock()
	puts := b.puts
	b.puts = nil
	b.m.Unlock()
	var merr MultiError
	for _, p := range puts {
		var err error
		if p.src.(*Entity).Name == "conflict" {
			err = errors.New("datastore: concurrent transaction")
		}
		if p.h != nil {
			if herr := p.h(p.key, err); herr != nil {
				merr = append(merr, herr)
			}
		} else if err != nil {
			merr = append(merr, err)
		}
	}
	if len(merr) > 0 {
		return merr
	}
	return nil
}

type Entity struct {
	Kind string
	ID   int64
	Name string
}

type Boom struct {
	Context context.Context
}

func (bm *Boom) extractKeys(src []interface{}) ([]Key, error) {
	keys := make([]Key, 0, len(src))
	for _, s := range src {
		e, ok := s.(*Entity)
		if !ok || e.Kind == "" {
			return nil, errors.New("boom: kind is missing")
		}
		keys = append(keys, Key{Kind: e.Kind, ID: e.ID})
	}
	return keys, nil
}

func (bm *Boom) setStructKey(src interface{}, key Key) error {
	e := src.(*Entity)
	if e.Name == "readonly" {
		return fmt.Errorf("boom: cannot set key on %s", key)
	}
	e.ID = key.ID
	return nil
}

type Batch struct {
	m  sync.Mutex
	bm *Boom
	b  *dsBatch

	earlyErrors []error
}

// Put Entity operation into the queue.
// This operation doesn't Put to Datastore immediately.
// If a h is provided, it passes the processing result to the handler, and treats the return value as the value of the result of Putting.
func (b *Batch) Put(src interface{}, h BatchPutHandler) {
	keys, err := b.bm.extractKeys([]interface{}{src})
	if err != nil {
		if h != nil {
			err = h(Key{}, err)
		}
		if err != nil {
			b.m.Lock()
			b.earlyErrors = append(b.earlyErrors, err)
			b.m.Unlock()
		}
		return
	}

	b.b.Put(keys[0], src, func(key Key, err error) error {
		if err != nil {
			if h != nil {
				err = h(key, err)
			}
			return err
		}

		err = b.bm.setStructKey(src, key)
		if err != nil {
			if h != nil {
				err = h(key, err)
			}
			if err != nil {
				b.m.Lock()
				b.earlyErrors = append(b.earlyErrors, err)
				b.m.Unlock()
			}
			return err
		}

		if h != nil {
			return h(key, nil)
		}

		return nil
	})
}

// Exec will perform all the processing that was queued.
func (b *Batch) Exec() error {
	err := b.b.Exec(b.bm.Context)

	b.m.Lock()
	defer b.m.Unlock()

	if merr, ok := err.(MultiError); ok {
		merr = append(merr, b.earlyErrors...)
		b.earlyErrors = nil
		if len(merr) == 0 {
			return nil
		}
		return merr
	} else if err != nil {
		return err
	} else if len(b.earlyErrors) != 0 {
		errs := b.earlyErrors
		b.earlyErrors = nil
		return MultiError(errs)
	}

	return nil
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	batch := &Batch{bm: &Boom{Context: context.Background()}, b: &dsBatch{}}
	entities := []*Entity{{Kind: "User", ID: 1, Name: "ann"}, {Kind: "User", ID: 2, Name: "bob"}}
	switch mode {
	case "nokind":
		entities = append(entities, &Entity{ID: 3, Name: "nokind"})
	case "conflict":
		entities = append(entities, &Entity{Kind: "User", ID: 4, Name: "conflict"})
	case "readonly":
		entities = append(entities, &Entity{Kind: "User", ID: 5, Name: "readonly"})
	case "swallow":
		entities = append(entities, &Entity{ID: 6, Name: "nokind"}, &Entity{Kind: "User", ID: 7, Name: "conflict"})
	}
	var hmu sync.Mutex
	handled := []string{}
	var h BatchPutHandler = func(key Key, err error) error {
		hmu.Lock()
		handled = append(handled, fmt.Sprintf("%s err=%v", key, err != nil))
		hmu.Unlock()
		if mode == "swallow" {
			return nil
		}
		return err
	}
	var wg sync.WaitGroup
	for _, e := range entities {
		wg.Add(1)
		go func(e *Entity) {
			defer wg.Done()
			batch.Put(e, h)
		}(e)
	}
	wg.Wait()
	err := batch.Exec()
	sort.Strings(handled)
	for _, s := range handled {
		fmt.Println("handled", s)
	}
	fmt.Println("exec err", err != nil)
	if err != nil {
		fmt.Println(err)
	}
	fmt.Println("second exec err", batch.Exec() != nil)
	fmt.Println("returned")
}

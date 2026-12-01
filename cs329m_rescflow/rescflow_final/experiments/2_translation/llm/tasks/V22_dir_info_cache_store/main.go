// Adapted from golang/tools internal/imports/mod_cache.go (DirInfoCache.Store, Load, ScanAndListen-style listener registration).
package main

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

var mode string

type directoryPackageStatus int

const (
	_ directoryPackageStatus = iota
	directoryScanned
	nameLoaded
	exportsLoaded
)

type directoryPackageInfo struct {
	status      directoryPackageStatus
	dir         string
	rootType    string
	packageName string
}

type cacheListener func(directoryPackageInfo)

type DirInfoCache struct {
	mu sync.Mutex
	// dirs stores information about packages in directories, keyed by absolute path.
	dirs      map[string]*directoryPackageInfo
	listeners map[*int]cacheListener
}

func NewDirInfoCache() *DirInfoCache {
	return &DirInfoCache{
		dirs:      make(map[string]*directoryPackageInfo),
		listeners: make(map[*int]cacheListener),
	}
}

// addListener registers a listener and returns a function that removes it.
func (d *DirInfoCache) addListener(l cacheListener) func() {
	cookie := new(int)
	d.mu.Lock()
	d.listeners[cookie] = l
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		delete(d.listeners, cookie)
		d.mu.Unlock()
	}
}

// Store stores the package info for dir.
func (d *DirInfoCache) Store(dir string, info directoryPackageInfo) {
	d.mu.Lock()
	// TODO(rfindley, golang/go#59216): should we overwrite an existing entry?
	// That seems incorrect as the cache should be idempotent.
	_, old := d.dirs[dir]
	d.dirs[dir] = &info
	var listeners []cacheListener
	for _, l := range d.listeners {
		listeners = append(listeners, l)
	}
	d.mu.Unlock()

	if !old {
		for _, l := range listeners {
			l(info)
		}
	}
}

// Load returns a copy of the directoryPackageInfo for absolute directory dir.
func (d *DirInfoCache) Load(dir string) (directoryPackageInfo, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	info, ok := d.dirs[dir]
	if !ok {
		return directoryPackageInfo{}, false
	}
	return *info, true
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	d := NewDirInfoCache()
	var seenMu sync.Mutex
	var seen []string
	record := func(tag string) cacheListener {
		return func(info directoryPackageInfo) {
			seenMu.Lock()
			seen = append(seen, tag+":"+info.dir)
			seenMu.Unlock()
		}
	}
	removeA := d.addListener(record("A"))
	removeB := d.addListener(record("B"))
	if mode == "reentrant" {
		// A listener that calls back into the cache: fine because Store releases d.mu first.
		d.addListener(func(info directoryPackageInfo) {
			if _, ok := d.Load(info.dir); ok {
				record("R")(info)
			}
		})
	}
	dirs := []string{"/go/src/fmt", "/go/src/os", "/mod/x/tools", "/go/src/fmt"}
	var wg sync.WaitGroup
	for i, dir := range dirs {
		wg.Add(1)
		go func(i int, dir string) {
			defer wg.Done()
			d.Store(dir, directoryPackageInfo{status: nameLoaded, dir: dir, rootType: "GOROOT", packageName: dir[strings.LastIndex(dir, "/")+1:]})
		}(i, dir)
	}
	wg.Wait()
	removeB()
	d.Store("/mod/y", directoryPackageInfo{status: directoryScanned, dir: "/mod/y", rootType: "Module"})
	removeA()
	d.Store("/mod/z", directoryPackageInfo{status: directoryScanned, dir: "/mod/z"})
	sort.Strings(seen)
	for _, s := range seen {
		fmt.Println("notified", s)
	}
	for _, dir := range []string{"/go/src/fmt", "/mod/z", "/nope"} {
		info, ok := d.Load(dir)
		fmt.Println("load", dir, ok, info.packageName, int(info.status))
	}
	fmt.Println("returned")
}

package main

import (
	"fmt"
	"os"
)

var path, mode string

// scenario keeps a safety-net deferred close, and in strict mode also
// closes explicitly so that the close error is reported.
func scenario() error {
	f, err := os.Open(path) // RF:acquire A
	if !recordOpen("A", f, err) {
		return err
	}
	defer closeFile("A", f) // RF:defer D1 A
	useFile("A", f)
	if mode == "strict" {
		return closeFile("A", f)
	}
	return nil
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path = os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	if mode == "missing" {
		path += ".missing"
	}
	err := scenario()
	fmt.Println("result-error", err != nil)
	fmt.Println("returned")
}

func recordOpen(id string, f *os.File, err error) bool {
	fmt.Println("acquire", id, err == nil)
	return err == nil
}

func closeFile(id string, f *os.File) error {
	err := f.Close()
	fmt.Println("close", id, err == nil)
	return err
}

func useFile(id string, f *os.File) {
	_, err := f.Stat()
	fmt.Println("use", id, err == nil)
}

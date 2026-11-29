package main

import (
	"fmt"
	"os"
)

var path, mode string

// scenario inspects the input, with a fast path for header-only checks.
func scenario() error {
	f, err := os.Open(path) // RF:acquire A
	if !recordOpen("A", f, err) {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if mode == "header" && st.Size() > 0 {
		useFile("A", f)
		return nil
	}
	useFile("A", f)
	return closeFile("A", f)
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

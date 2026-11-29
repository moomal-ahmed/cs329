package main

import (
	"bufio"
	"fmt"
	"os"
)

var path, mode string

// countLines borrows the file to scan it.
func countLines(id string, f *os.File) (int, error) {
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		n++
	}
	err := sc.Err()
	fmt.Println("use", id, err == nil)
	return n, err
}

func scenario() error {
	f, err := os.Open(path) // RF:acquire A
	if !recordOpen("A", f, err) {
		return err
	}
	defer closeFile("A", f) // RF:defer D1 A
	n, err := countLines("A", f)
	if err != nil {
		return err
	}
	fmt.Println("lines", n)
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

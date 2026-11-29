package main

import (
	"fmt"
	"os"
)

var path, mode string

// scenario always reads the primary file and, in pair mode, a companion file.
func scenario() (err error) {
	a, err := os.Open(path) // RF:acquire A
	if !recordOpen("A", a, err) {
		return err
	}
	defer closeFile("A", a) // RF:defer D1 A
	if mode == "pair" {
		b, err := os.Open(path) // RF:acquire B
		if !recordOpen("B", b, err) {
			return err
		}
		defer closeFile("B", b) // RF:defer D2 B
		useFile("B", b)
	}
	useFile("A", a)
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

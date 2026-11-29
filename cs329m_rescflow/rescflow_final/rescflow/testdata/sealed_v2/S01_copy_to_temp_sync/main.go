package main

import (
	"fmt"
	"io"
	"os"
)

var path, mode string

// scenario copies the input into a scratch file and makes the copy durable.
func scenario() (err error) {
	src, err := os.Open(path) // RF:acquire A
	if !recordOpen("A", src, err) {
		return err
	}
	defer closeFile("A", src)                    // RF:defer D1 A
	dst, err := os.CreateTemp("", "rf-sealed-*") // RF:acquire B
	if !recordOpen("B", dst, err) {
		return err
	}
	defer os.Remove(dst.Name())
	defer func() {
		if cerr := closeFile("B", dst); err == nil {
			err = cerr
		}
	}() // RF:defer D2 B
	n, err := io.Copy(dst, src)
	fmt.Println("copied", n, err == nil)
	if err != nil {
		return err
	}
	useFile("B", dst)
	return dst.Sync()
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

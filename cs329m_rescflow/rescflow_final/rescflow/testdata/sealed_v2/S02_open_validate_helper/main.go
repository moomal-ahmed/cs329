package main

import (
	"errors"
	"fmt"
	"os"
)

var path, mode string

// openNonEmpty hands back an open file only if it passes validation.
func openNonEmpty(p string) (*os.File, error) {
	f, err := os.Open(p) // RF:acquire A
	if !recordOpen("A", f, err) {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && st.Size() == 0 {
		err = errors.New("empty input")
	}
	if err == nil && mode == "reject" {
		err = errors.New("rejected by policy")
	}
	if err != nil {
		closeFile("A", f)
		return nil, err
	}
	return f, nil
}

func scenario() error {
	f, err := openNonEmpty(path)
	if err != nil {
		return err
	}
	defer closeFile("A", f) // RF:defer D1 A
	useFile("A", f)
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

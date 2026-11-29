package main

import (
	"fmt"
	"os"
)

var path string

func touch(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	_, err = f.Stat()
	return err == nil
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path = os.Args[1]
	ok := 0
	for i := 0; i < 100000; i++ {
		if touch(path) {
			ok++
		}
	}
	fmt.Println("ok", ok)
}

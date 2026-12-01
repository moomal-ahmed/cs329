// Adapted from nyaosorg/nyagos internal/commands/du.go (_du, cmdDiskUsed).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var mode string

func formatByHumanize(size int64) string {
	if size >= 1024*1024 {
		return fmt.Sprintf("%dM", size/(1024*1024))
	}
	if size >= 1024 {
		return fmt.Sprintf("%dK", size/1024)
	}
	return fmt.Sprintf("%dB", size)
}

func printDu1Line(out io.Writer, name string, size int64) {
	fmt.Fprintf(out, "%7s %s\n", formatByHumanize(size), name)
}

func closeFile(fd *os.File) error {
	err := fd.Close()
	fmt.Println("close", fd.Name(), err == nil)
	return err
}

// _du returns the sum (bytes) of path
func _du(path string, output func(string, int64) error, stderr io.Writer, blocksize int64) (int64, error) {
	fd, err := os.Open(path)
	fmt.Println("open", path, err == nil)
	if err != nil {
		return 0, err
	}
	stat, err := fd.Stat()
	if err != nil {
		return 0, err
	}
	if !stat.IsDir() {
		closeFile(fd)
		return ((stat.Size() + blocksize - 1) / blocksize) * blocksize, nil
	}
	files, err := fd.Readdir(-1)
	if err != nil {
		closeFile(fd)
		return 0, err
	}
	var diskuse int64
	dirs := make([]string, 0, len(files))
	for _, file1 := range files {
		if file1.IsDir() {
			dirs = append(dirs, file1.Name())
		} else {
			diskuse += ((file1.Size() + blocksize - 1) / blocksize) * blocksize
		}
	}
	if err := closeFile(fd); err != nil {
		return diskuse, err
	}
	for _, dir1 := range dirs {
		fullpath := filepath.Join(path, dir1)
		diskuse1, err := _du(fullpath, output, stderr, blocksize)
		if errors.Is(err, context.Canceled) {
			return diskuse, err
		}
		if err == nil {
			if err = output(fullpath, diskuse1); err == nil {
				diskuse += diskuse1
				continue
			} else if errors.Is(err, context.Canceled) {
				return diskuse1, err
			}
		}
		fmt.Fprintf(stderr, "%s: %s\n", fullpath, err)
	}
	return diskuse, nil
}

// cmdDiskUsed mirrors the caller: one _du per argument, printing a line per result.
func cmdDiskUsed(ctx context.Context, args []string, out io.Writer) (int, error) {
	output := func(name string, size int64) error {
		printDu1Line(out, name, size)
		return ctx.Err()
	}
	count := 0
	for _, arg1 := range args {
		if arg1 == "-s" {
			output = func(_ string, _ int64) error {
				return ctx.Err()
			}
			continue
		}
		size, err := _du(arg1, output, out, 4096)
		count++
		if err != nil {
			fmt.Fprintf(out, "%s: %s\n", arg1, err)
			if errors.Is(err, context.Canceled) {
				return 0, err
			}
			continue
		}
		printDu1Line(out, arg1, size)
	}
	return 0, nil
}

func makeTree(root string) {
	_ = os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "a.txt"), []byte("0123456789"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "b.txt"), []byte(strings.Repeat("x", 5000)), 0o644)
	_ = os.WriteFile(filepath.Join(root, "sub", "c.txt"), []byte("c"), 0o644)
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	args := []string{path}
	switch mode {
	case "missing":
		args = []string{path + ".missing"}
	case "dir", "summary", "cancel":
		root := path + ".du"
		makeTree(root)
		defer os.RemoveAll(root)
		args = []string{root}
		if mode == "summary" {
			args = []string{"-s", root}
		}
		if mode == "cancel" {
			cancel()
		}
	}
	code, err := cmdDiskUsed(ctx, args, os.Stdout)
	fmt.Println("code", code, "err", err != nil)
	fmt.Println("returned")
}

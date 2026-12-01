// Adapted from kenn-io/forge internal/pathidentity/canonical_linux.go
// (canonicalExistingFromProc), commit 7fad08d. The function is unchanged; main builds
// a stand-in for /proc/self/fd next to the input (one symlink per descriptor number)
// so the Readlink branch behaves the same on every platform.

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

var mode string

// CanonicalExisting returns the filesystem-reported path for an existing file.
func CanonicalExisting(path string, procFDDir string) (string, error) {
	return canonicalExistingFromProc(path, procFDDir)
}

func canonicalExistingFromProc(path, procFDDir string) (string, error) {
	file, err := os.Open(path) // RF:acquire F
	if err != nil {
		return "", err
	}
	defer file.Close() // RF:defer D1 F
	resolved, err := os.Readlink(fmt.Sprintf("%s/%d", procFDDir, file.Fd()))
	if err != nil {
		if os.IsNotExist(err) || os.IsPermission(err) {
			return path, nil
		}
		return "", fmt.Errorf("get path from file handle: %w", err)
	}
	return resolved, nil
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	procDir := path + ".proc"
	defer os.RemoveAll(procDir)
	if err := os.MkdirAll(procDir, 0o755); err != nil {
		panic(err)
	}
	for fd := 0; fd < 256; fd++ {
		entry := filepath.Join(procDir, strconv.Itoa(fd))
		var err error
		if mode == "badproc" {
			// regular files instead of links: Readlink fails with EINVAL
			err = os.WriteFile(entry, nil, 0o644)
		} else {
			err = os.Symlink("/canonical/"+filepath.Base(path), entry)
		}
		if err != nil {
			panic(err)
		}
	}

	target, fdDir := path, procDir
	switch mode {
	case "noproc":
		fdDir = path + ".noproc"
	case "missing":
		target = path + ".missing"
	}

	resolved, err := CanonicalExisting(target, fdDir)
	fmt.Println("result-error", err != nil)
	if err == nil {
		if resolved == target {
			fmt.Println("resolved input-path", filepath.Base(resolved))
		} else {
			fmt.Println("resolved", resolved)
		}
	}
	fmt.Println("returned")
}

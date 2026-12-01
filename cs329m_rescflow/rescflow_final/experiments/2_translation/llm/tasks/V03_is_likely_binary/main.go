// Adapted from clawbench-dev/clawbench internal/agentcore/tools/read.go (isLikelyBinary, imageMediaType).
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var mode string

// imageMediaType maps an extension to the media type the model APIs accept.
func imageMediaType(path string) (string, bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".gif":
		return "image/gif", true
	case ".webp":
		return "image/webp", true
	}
	return "", false
}

// isLikelyBinary sniffs the first block for a NUL byte, which is what
// `file(1)` effectively does for "text vs binary" and is enough to keep a
// binary blob out of the context window.
func isLikelyBinary(path string) bool {
	f, err := os.Open(path)
	fmt.Println("open", filepath.Base(path), err == nil)
	if err != nil {
		return false // let the read report the real error
	}
	defer func() {
		cerr := f.Close()
		fmt.Println("close", filepath.Base(path), cerr == nil)
	}()

	buf := make([]byte, 8000)
	n, err := f.Read(buf)
	if err != nil && n == 0 {
		return false
	}
	return strings.ContainsRune(string(buf[:n]), 0)
}

// classify mirrors the read tool's dispatch: images by extension, then the binary sniff.
func classify(path string) string {
	if mt, ok := imageMediaType(path); ok {
		return "image " + mt
	}
	if isLikelyBinary(path) {
		return "binary"
	}
	return "text"
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	switch mode {
	case "binary":
		bin := path + ".bin"
		_ = os.WriteFile(bin, []byte("ELF\x00\x01\x02header"), 0o644)
		defer os.Remove(bin)
		path = bin
	case "empty":
		empty := path + ".empty"
		_ = os.WriteFile(empty, nil, 0o644)
		defer os.Remove(empty)
		path = empty
	case "missing":
		path += ".missing"
	case "image":
		path = path + ".PNG"
	}
	fmt.Println("kind", classify(path))
	fmt.Println("returned")
}

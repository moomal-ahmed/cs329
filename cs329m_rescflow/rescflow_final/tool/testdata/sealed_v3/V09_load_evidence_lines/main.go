// Adapted from youki992/VscanPlus pkg/aiassist/kimi.go (loadEvidenceLines).
package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var mode string

func loadEvidenceLines(path string, maxLines int) []string {
	if path == "" {
		return []string{"(no output file configured)"}
	}
	f, err := os.Open(path)
	fmt.Println("open", filepath.Base(path), err == nil)
	if err != nil {
		return []string{fmt.Sprintf("(cannot read %s: %v)", filepath.Base(path), err)}
	}
	defer func() {
		cerr := f.Close()
		fmt.Println("close", filepath.Base(path), cerr == nil)
	}()

	s := bufio.NewScanner(f)
	lines := make([]string, 0, maxLines)
	for s.Scan() {
		lines = append(lines, s.Text())
		if len(lines) >= maxLines {
			break
		}
	}
	if len(lines) == 0 {
		return []string{"(output file has no lines yet)"}
	}
	return lines
}

// buildPrompt is a small stand-in for the caller that embeds the evidence in a prompt.
func buildPrompt(lines []string) string {
	var b strings.Builder
	b.WriteString("Evidence:\n")
	for i, l := range lines {
		fmt.Fprintf(&b, "%d. %s\n", i+1, strings.TrimSpace(l))
	}
	return b.String()
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	maxLines := 50
	switch mode {
	case "limit":
		maxLines = 2
	case "missing":
		path += ".missing"
	case "nopath":
		path = ""
	case "empty":
		path += ".empty"
		_ = os.WriteFile(path, nil, 0o644)
		defer os.Remove(path)
	}
	lines := loadEvidenceLines(path, maxLines)
	fmt.Print(buildPrompt(lines))
	fmt.Println("returned")
}

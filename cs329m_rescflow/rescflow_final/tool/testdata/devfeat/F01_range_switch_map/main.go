package main

import (
	"fmt"
	"os"
	"sort"
)

var mode string

func classify(n int) string {
	switch {
	case n < 0:
		return "neg"
	case n == 0:
		return "zero"
	}
	return "pos"
}

func scenario() error {
	f, err := os.Open(os.Args[1])
	if err != nil {
		return err
	}
	defer f.Close()
	counts := map[string]int{}
	words := []string{"a", "b", "a", "c", "b", "a"}
	for i, w := range words {
		if w == "c" && mode == "skip" {
			continue
		}
		counts[w]++
		counts["total"] += i
	}
	if v, ok := counts["b"]; ok {
		fmt.Println("b", v)
	}
	delete(counts, "c")
	var keys []string
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch k {
		case "a", "b":
			fmt.Println("letter", k, counts[k])
		case "total":
			if counts[k] > 100 {
				break
			}
			fmt.Println("sum", counts[k])
		default:
			fmt.Println("other", k)
		}
	}
	for i := range 3 {
		fmt.Println(classify(i - 1))
	}
	fmt.Println("missing", counts["zzz"], len(counts))
	return nil
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	err := scenario()
	fmt.Println("result-error", err != nil)
}

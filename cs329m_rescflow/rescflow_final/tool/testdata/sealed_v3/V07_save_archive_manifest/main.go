// Adapted from sorry510/go_binance_futures service/historicalmarket/archive_cache.go
// (PublicDataClient.saveArchiveManifest).
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var mode string

type PublicDataClient struct {
	cacheDir string
}

func (client *PublicDataClient) saveArchiveManifest(target, sha string, size int64) error {
	file, err := os.CreateTemp(client.cacheDir, ".bt3-manifest-*.part")
	fmt.Println("create part", err == nil)
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer func() {
		rerr := os.Remove(tmp)
		fmt.Println("remove part existed", rerr == nil)
	}()
	if _, err = fmt.Fprintf(file, "%s %d\n", sha, size); err != nil {
		cerr := file.Close()
		fmt.Println("close part", cerr == nil)
		return err
	}
	err = file.Close()
	fmt.Println("close part", err == nil)
	if err != nil {
		return err
	}
	return os.Rename(tmp, target+".sha256")
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("input missing")
		return
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	cache := path + ".cache"
	_ = os.MkdirAll(cache, 0o755)
	defer os.RemoveAll(cache)
	client := &PublicDataClient{cacheDir: cache}
	target := filepath.Join(cache, "BTCUSDT-trades-2026-01.zip")
	switch mode {
	case "badtarget":
		target = filepath.Join(cache, "nope", "archive.zip")
	case "nocache":
		client.cacheDir = filepath.Join(cache, "missing")
	}
	err = client.saveArchiveManifest(target, sha, int64(len(data)))
	fmt.Println("save err", err != nil)
	if got, rerr := os.ReadFile(target + ".sha256"); rerr == nil {
		fields := strings.Fields(string(got))
		fmt.Println("manifest size", fields[1], "sha-match", strings.EqualFold(fields[0], sha))
	}
	entries, _ := os.ReadDir(cache)
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	fmt.Println("cache entries", strings.Join(names, ","))
	fmt.Println("returned")
}

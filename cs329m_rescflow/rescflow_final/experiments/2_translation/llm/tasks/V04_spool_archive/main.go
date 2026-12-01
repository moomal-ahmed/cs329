// Adapted from skyelan1999/aide internal/server/archive_io.go (spoolArchiveReaderContext).
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

var mode string

type archiveContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *archiveContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Archive payloads are spooled to ordinary temporary files. Only metadata is
// retained in memory, so removing a size cap does not turn a large archive into
// a correspondingly large Go heap allocation.
func spoolArchiveReader(dir string, input io.Reader) (name string, size int64, err error) {
	return spoolArchiveReaderContext(context.Background(), dir, input)
}

func spoolArchiveReaderContext(ctx context.Context, dir string, input io.Reader) (name string, size int64, err error) {
	f, err := os.CreateTemp(dir, "payload-*")
	fmt.Println("create payload", err == nil)
	if err != nil {
		return "", 0, err
	}
	name = f.Name()
	defer func() {
		if err != nil {
			rerr := os.Remove(name)
			fmt.Println("remove payload", rerr == nil)
		}
	}()
	size, err = io.Copy(f, &archiveContextReader{ctx: ctx, r: input})
	closeErr := f.Close()
	fmt.Println("close payload", closeErr == nil)
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return "", 0, err
	}
	return name, size, nil
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	in, err := os.Open(path)
	if err != nil {
		fmt.Println("input missing")
		return
	}
	defer in.Close()
	dir := path + ".spool"
	_ = os.MkdirAll(dir, 0o755)
	defer os.RemoveAll(dir)

	var name string
	var size int64
	switch mode {
	case "cancel":
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		name, size, err = spoolArchiveReaderContext(ctx, dir, in)
	case "baddir":
		name, size, err = spoolArchiveReader(dir+"/missing", in)
	default:
		name, size, err = spoolArchiveReader(dir, in)
	}
	fmt.Println("spooled", size, "err", err != nil, "named", name != "")
	if name != "" {
		data, rerr := os.ReadFile(name)
		fmt.Println("readback", rerr == nil, strings.Count(string(data), "\n"), "lines")
	}
	entries, _ := os.ReadDir(dir)
	fmt.Println("left in spool dir", len(entries))
	fmt.Println("returned")
}
